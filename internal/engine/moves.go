package engine

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/USER1043/cloudsync/internal/filter"
	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/reconcile"
)

func isMove(a reconcile.Action) bool {
	return a.Op == reconcile.MoveLocal || a.Op == reconcile.MoveRemote
}

// notMoved holds the new paths of moves that failed. The plan's other
// actions there assume the move, so they wait for the next run too.
type notMoved []string

func (n notMoved) has(rel string) bool {
	return slices.ContainsFunc(n, func(to string) bool { return rel == to || strings.HasPrefix(rel, to+"/") })
}

func (n notMoved) actions(acts []reconcile.Action) []reconcile.Action {
	if len(n) == 0 {
		return acts
	}
	return slices.DeleteFunc(slices.Clone(acts), func(a reconcile.Action) bool { return n.has(a.Rel) })
}

func (n notMoved) paths(rels []string) []string {
	if len(n) == 0 {
		return rels
	}
	return slices.DeleteFunc(slices.Clone(rels), n.has)
}

// moveFolders carries out the plan's folder moves, one at a time and
// outermost new paths first, so a folder moved into another moved folder
// finds it in place. It returns the moves that failed.
func (s *run) moveFolders(acts []reconcile.Action) (notMoved, error) {
	var moves []reconcile.Action
	for _, a := range acts {
		if isMove(a) && a.Dir {
			moves = append(moves, a)
		}
	}
	slices.SortStableFunc(moves, func(a, b reconcile.Action) int {
		return cmp.Compare(strings.Count(a.Rel, "/"), strings.Count(b.Rel, "/"))
	})
	var failed notMoved
	for _, a := range moves {
		if s.ctx.Err() != nil {
			return failed, s.ctx.Err()
		}
		if failed.has(a.Rel) {
			failed = append(failed, a.Rel)
			continue
		}
		var err error
		if a.Op == reconcile.MoveLocal {
			err = s.moveLocal(a)
		} else {
			// The parents are needed now; makeFolders records them later.
			need := make(map[string]bool)
			for p := path.Dir(a.Rel); p != "."; p = path.Dir(p) {
				need[p] = true
			}
			if err := s.makeDriveFolders(need); err != nil {
				return failed, err
			}
			err = s.moveRemote(a)
		}
		if !s.moveDone(a, err) {
			failed = append(failed, a.Rel)
		}
	}
	return failed, nil
}

// moveFiles carries out the plan's file moves: the ones here in order, the
// ones in Drive opt.Workers at a time, since each takes a request or two. It
// returns the moves that failed.
func (s *run) moveFiles(acts []reconcile.Action) notMoved {
	var failed notMoved
	var remote []reconcile.Action
	for _, a := range acts {
		switch {
		case !isMove(a) || a.Dir:
		case a.Op == reconcile.MoveRemote:
			remote = append(remote, a)
		case s.ctx.Err() != nil:
			return failed
		default:
			if !s.moveDone(a, s.moveLocal(a)) {
				failed = append(failed, a.Rel)
			}
		}
	}

	sem := make(chan struct{}, s.opt.Workers)
	var wg sync.WaitGroup
	for _, a := range remote {
		sem <- struct{}{}
		if s.ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			err := s.moveRemote(a)
			s.mu.Lock()
			defer s.mu.Unlock()
			if !s.moveDone(a, err) {
				failed = append(failed, a.Rel)
			}
		}()
	}
	wg.Wait()
	return failed
}

// moveDone counts and logs a finished move, and reports whether it worked.
// Callers hold mu when moves run in parallel.
func (s *run) moveDone(a reconcile.Action, err error) bool {
	name := a.From + " -> " + a.Rel
	if err != nil {
		reason := s.opt.Explain(err)
		s.res.Failed = append(s.res.Failed, filter.Issue{Rel: a.Rel, Reason: "could not move it from " + a.From + ": " + reason})
		fmt.Fprintf(s.opt.Log, "FAILED %v %s: %s\n", a.Op, name, reason)
		return false
	}
	if s.opt.Synced != nil {
		s.opt.Synced(a.Rel, a.Op)
	}
	if a.Op == reconcile.MoveLocal {
		s.res.Moved++
		fmt.Fprintf(s.opt.Log, "moved here %s\n", name)
	} else {
		s.res.MovedInDrive++
		fmt.Fprintf(s.opt.Log, "moved in Drive %s\n", name)
	}
	return true
}

// moveLocal renames the local file or folder a.From to a.Rel, as was done in
// Drive. It never replaces anything: if something has appeared at the new
// path since the scan, both stay where they are for the next run.
func (s *run) moveLocal(a reconcile.Action) error {
	src := s.abs(a.From)
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if fi.IsDir() != a.Dir {
		return errors.New("changed here after the scan")
	}
	for i, c := range a.Rel { // the folders above it, outermost first
		if c == '/' {
			s.opt.Names.Assign(a.Rel[:i])
		}
	}
	s.opt.Names.Move(a.From, a.Rel)
	dst := s.abs(a.Rel)
	// On Windows a rename that only changes letter case finds the file itself.
	if there, err := os.Lstat(dst); err == nil && !os.SameFile(fi, there) {
		return errors.New("something else now exists at the new path; both were left untouched")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	reconcile.Rekey(s.local, a.From, a.Rel, a.Dir, func(f localfs.File, rel string) localfs.File { f.Rel = rel; return f })
	// If this fails, the next run finds the item moved on both sides and
	// only records it.
	return s.db.Move(s.dbCtx, s.opt.Root, a.From, a.Rel, s.opt.Names.StandIn(a.Rel))
}

// moveRemote moves the Drive file or folder a.DriveID from a.From to a.Rel,
// as was done here. An edit made in Drive meanwhile moves along, and a later
// run downloads it. If the item was renamed, moved or deleted in Drive
// meanwhile, Drive is left as it is and the old path is forgotten: the next
// run then uploads the local version under its new name, so both are kept.
func (s *run) moveRemote(a reconcile.Action) error {
	fromDir, fromName := splitRel(a.From)
	toDir, name := splitRel(a.Rel)
	s.mu.Lock()
	fromID, ok := s.folders[fromDir]
	toID, ok2 := s.folders[toDir]
	want := s.remote[a.From].MD5
	s.mu.Unlock()
	if !ok || !ok2 {
		return errors.New("its Drive folder is not in the Drive listing")
	}
	f, err := s.r.Move(s.ctx, a.DriveID, fromID, fromName, toID, name, want)
	if errors.Is(err, gdrive.ErrChanged) && !f.Trashed && f.MD5 != want {
		f, err = s.r.Move(s.ctx, a.DriveID, fromID, fromName, toID, name, f.MD5)
	}
	if errors.Is(err, gdrive.ErrChanged) {
		if err := s.db.DeleteTree(s.dbCtx, s.opt.Root, a.From); err != nil {
			return err
		}
		return errors.New("it was renamed, moved or deleted in Drive at the same time; the next sync uploads it under its new name")
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	setRel := func(f gdrive.File, rel string) gdrive.File { f.Rel = rel; return f }
	reconcile.Rekey(s.remote, a.From, a.Rel, a.Dir, setRel)
	if a.Dir {
		reconcile.Rekey(s.folders, a.From, a.Rel, true, func(id, _ string) string { return id })
	}
	s.mu.Unlock()
	return s.db.Move(s.dbCtx, s.opt.Root, a.From, a.Rel, s.opt.Names.StandIn(a.Rel))
}
