package reconcile

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/state"
)

// RenameConflict is a file renamed differently on the two sides. Both names
// are kept (the local one uploads, the Drive one downloads), so the owner
// can choose.
type RenameConflict struct {
	From  string // the path both sides last agreed on
	Here  string // the local new name
	Drive string // Drive's new name
}

// A move is found from what each side keeps when a file is renamed:
//
//   - in Drive, a renamed or moved item keeps its ID, which the base records;
//   - here, it keeps its content: a base file gone from its path matches a
//     new local file of the same size and MD5, if that match is one-to-one.
//
// A move is carried out only when the other side still has the item at its
// old path and the new path is free there. Every other case is left to the
// usual rules, which then give the agreed results: renamed on one side and
// deleted on the other keeps the new name (the old path is forgotten, the
// new one copied), renamed differently on both sides keeps both names, and
// renamed onto a taken name becomes a conflict that keeps both copies.
//
// A folder whose synced files all moved to the same new folder, at the same
// paths inside it, moves as one.
//
// Each move is then applied to the other side's view and to the base, as if
// it had already happened, so the rules see the item at its new path and an
// edit made along with the rename is copied as usual.
func (r *rec) findMoves() {
	remote := r.remoteMoves()
	local := r.localMoves()

	var fileMoves []Action
	for _, from := range sortedKeys(r.bf) {
		b := r.bf[from]
		toR, inDrive := remote[from]
		toL, here := local[from]
		switch {
		case inDrive && here:
			if toR != toL {
				r.renameConflicts = append(r.renameConflicts, RenameConflict{From: from, Here: toL, Drive: toR})
			}
		case inDrive:
			if _, ok := r.lf[from]; ok && r.freeHere(toR) {
				fileMoves = append(fileMoves, Action{Rel: toR, From: from, Op: MoveLocal, DriveID: b.DriveID})
			}
		case here:
			if f, ok := r.rf[from]; ok && f.ID == b.DriveID && r.freeInDrive(toL) {
				fileMoves = append(fileMoves, Action{Rel: toL, From: from, Op: MoveRemote, DriveID: b.DriveID})
			}
		}
	}

	moves := r.folderMoves(fileMoves)
	for _, m := range moves {
		r.applyMove(m)
	}
	r.actions = append(r.actions, moves...)
}

// remoteMoves maps base paths to the Drive paths their Drive IDs are at now.
func (r *rec) remoteMoves() map[string]string {
	byID := make(map[string]state.Item, len(r.bf))
	for _, b := range r.bf {
		if b.DriveID != "" {
			byID[b.DriveID] = b
		}
	}
	out := map[string]string{}
	for rel, f := range r.rf {
		b, ok := byID[f.ID]
		if !ok || b.Rel == rel || r.inBase(rel) || r.skipped(rel) || r.skipped(b.Rel) {
			continue
		}
		out[b.Rel] = rel
	}
	return out
}

// localMoves maps base paths gone from here to the new local file with the
// same size and MD5, when exactly one of each matches.
func (r *rec) localMoves() map[string]string {
	type key struct {
		size int64
		md5  string
	}
	gone := map[key][]string{}
	sizes := map[int64]bool{}
	for rel, b := range r.bf {
		if _, ok := r.lf[rel]; ok || b.MD5 == "" || r.skipped(rel) {
			continue
		}
		k := key{b.Size, b.MD5}
		gone[k] = append(gone[k], rel)
		sizes[b.Size] = true
	}
	if len(gone) == 0 {
		return nil
	}
	fresh := map[key][]string{}
	for rel, l := range r.lf {
		if r.inBase(rel) || !sizes[l.Size] || r.skipped(rel) {
			continue
		}
		sum, err := r.hash(rel)
		if err != nil {
			continue // the usual rules report it
		}
		k := key{l.Size, sum}
		fresh[k] = append(fresh[k], rel)
	}
	out := map[string]string{}
	for k, from := range gone {
		if to := fresh[k]; len(from) == 1 && len(to) == 1 {
			out[from[0]] = to[0]
		}
	}
	return out
}

// folderMoves turns the file moves of a whole folder into one move of the
// folder, outermost folders first, and returns the moves left.
func (r *rec) folderMoves(files []Action) []Action {
	dirs := sortedKeys(r.bd)
	slices.SortFunc(dirs, func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")), cmp.Compare(a, b))
	})
	var out []Action
	var done []string // folders already moved as a whole
	for _, d := range dirs {
		if under(d, done) || r.skipped(d) {
			continue
		}
		b := r.bd[d]
		if b.DriveID == "" {
			continue
		}
		var op Op
		var to string // the new path; for a move here, worked out from its files
		switch rd, inDrive := r.rd[d]; {
		case r.ld[d] && !inDrive:
			// Gone from Drive's path but still here: moved in Drive, if its
			// ID is now elsewhere.
			f, ok := r.remoteDirByID(b.DriveID)
			if !ok || f.Rel == d || !r.freeHere(f.Rel) {
				continue
			}
			op, to = MoveLocal, f.Rel
		case !r.ld[d] && inDrive && rd.ID == b.DriveID:
			// Gone from here but still in Drive: moved here, if its files
			// moved together.
			op = MoveRemote
		default:
			continue
		}
		moved, ok := r.allMoved(d, op, &to, files)
		if !ok || to == "" || r.skipped(to) || to == d || strings.HasPrefix(to, d+"/") {
			continue
		}
		if op == MoveRemote && (!r.ld[to] || !r.freeInDrive(to) || r.inBase(to)) {
			continue
		}
		files = slices.DeleteFunc(files, func(a Action) bool { return strings.HasPrefix(a.From, d+"/") })
		out = append(out, Action{Rel: to, From: d, Op: op, Dir: true, DriveID: b.DriveID,
			Note: count(moved, "file", "files") + " inside"})
		done = append(done, d)
	}
	return append(out, files...)
}

// allMoved reports whether every base file under folder d has a move of
// kind op to the same new folder (*to, worked out from the moves if
// empty), and how many there are.
func (r *rec) allMoved(d string, op Op, to *string, files []Action) (int, bool) {
	byFrom := make(map[string]Action, len(files))
	for _, a := range files {
		byFrom[a.From] = a
	}
	n := 0
	for rel := range r.bf {
		suffix, ok := strings.CutPrefix(rel, d+"/")
		if !ok {
			continue
		}
		if r.skipped(rel) {
			if op == MoveRemote {
				// Left alone for a reason, such as a delete held for the
				// owner: moving the folder would take it along.
				return 0, false
			}
			continue
		}
		a, ok := byFrom[rel]
		if !ok || a.Op != op {
			return 0, false
		}
		dest, ok := strings.CutSuffix(a.Rel, "/"+suffix)
		if !ok || (*to != "" && dest != *to) {
			return 0, false
		}
		*to = dest
		n++
	}
	return n, true
}

func (r *rec) remoteDirByID(id string) (gdrive.File, bool) {
	for _, f := range r.rd {
		if f.ID == id {
			return f, true
		}
	}
	return gdrive.File{}, false
}

// applyMove changes the view of the side that hasn't moved yet, and the
// base, as if move m were done.
func (r *rec) applyMove(m Action) {
	if m.Op == MoveLocal {
		Rekey(r.lf, m.From, m.Rel, m.Dir, func(l localfs.File, rel string) localfs.File {
			r.orig[rel] = r.origOf(l.Rel)
			l.Rel = rel
			return l
		})
		if m.Dir {
			Rekey(r.ld, m.From, m.Rel, true, func(v bool, _ string) bool { return v })
		}
	} else {
		Rekey(r.rf, m.From, m.Rel, m.Dir, func(f gdrive.File, rel string) gdrive.File { f.Rel = rel; return f })
		if m.Dir {
			Rekey(r.rd, m.From, m.Rel, true, func(f gdrive.File, rel string) gdrive.File { f.Rel = rel; return f })
		}
	}
	setRel := func(b state.Item, rel string) state.Item { b.Rel = rel; return b }
	Rekey(r.bf, m.From, m.Rel, m.Dir, setRel)
	if m.Dir {
		Rekey(r.bd, m.From, m.Rel, true, setRel)
	}
}

// Rekey moves map entry from to to, and for a folder everything under it,
// with set updating each value for its new path.
func Rekey[V any](m map[string]V, from, to string, dir bool, set func(V, string) V) {
	for rel, v := range m {
		var dest string
		switch {
		case rel == from:
			dest = to
		case dir && strings.HasPrefix(rel, from+"/"):
			dest = to + rel[len(from):]
		default:
			continue
		}
		delete(m, rel)
		m[dest] = set(v, dest)
	}
}

// freeHere reports whether nothing here or in the base is at rel.
func (r *rec) freeHere(rel string) bool {
	_, file := r.lf[rel]
	return !file && !r.ld[rel] && !r.inBase(rel)
}

// freeInDrive reports whether nothing in Drive is at rel.
func (r *rec) freeInDrive(rel string) bool {
	_, file := r.rf[rel]
	_, dir := r.rd[rel]
	return !file && !dir
}

func (r *rec) inBase(rel string) bool {
	_, file := r.bf[rel]
	_, dir := r.bd[rel]
	return file || dir
}

// origOf is the path a local file had in the scan, before any move.
func (r *rec) origOf(rel string) string {
	if o, ok := r.orig[rel]; ok {
		return o
	}
	return rel
}

func under(rel string, dirs []string) bool {
	for _, d := range dirs {
		if strings.HasPrefix(rel, d+"/") {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	k := keys(m)
	slices.Sort(k)
	return k
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
