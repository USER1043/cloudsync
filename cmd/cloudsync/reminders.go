package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"slices"
	"time"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/engine"
	"github.com/USER1043/cloudsync/internal/filter"
	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/notify"
	"github.com/USER1043/cloudsync/internal/reconcile"
	"github.com/USER1043/cloudsync/internal/state"
)

// metaRenamedTwice + root name holds the files renamed differently on the
// two sides, as JSON, until the owner has chosen a name for each.
const metaRenamedTwice = "renamed_twice:"

// openIssues is what waits for a decision by the owner in one root. It is
// worked out from the files as they are now, so an issue is over as soon as
// the owner has dealt with it, on either system, with nothing to tick off.
type openIssues struct {
	conflicts []string                   // files that have a "(conflict ...)" copy next to them
	renamed   []reconcile.RenameConflict // files that still exist under both their new names
	blocked   []blockedItem              // what can't sync until renamed, fixed or ignored

	copies map[string][]string // the conflict copies of each file in conflicts
}

// blockedItem is something that can't sync, and how to say so.
type blockedItem struct{ rel, text string }

func texts(items []blockedItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.text
	}
	return out
}

func rels(items []blockedItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.rel
	}
	return out
}

// withCopies returns rel and the conflict copies next to it.
func withCopies(local folder, rel string) []string {
	group := []string{rel}
	dir := parent(rel)
	entries, _ := os.ReadDir(local.abs(dir))
	names := local.names.Clone() // Found takes notes
	for _, e := range entries {
		other := path.Join(dir, names.Found(dir, e.Name()))
		if orig, ok := engine.ConflictOriginal(other); ok && orig == rel {
			group = append(group, other)
		}
	}
	return group
}

// findOpen looks for open issues in a scan of root. blocked lists problems
// the scan can't see, such as duplicate names in Drive.
func findOpen(ctx context.Context, db *state.DB, root string, scan *localfs.Result, blocked []blockedItem) (openIssues, error) {
	o := openIssues{copies: map[string][]string{}}
	have := make(map[string]bool, len(scan.Files))
	for _, f := range scan.Files {
		have[f.Rel] = true
	}
	for _, f := range scan.Files {
		if orig, ok := engine.ConflictOriginal(f.Rel); ok && have[orig] {
			if o.copies[orig] == nil {
				o.conflicts = append(o.conflicts, orig)
			}
			o.copies[orig] = append(o.copies[orig], f.Rel)
		}
	}
	twice, err := loadRenames(ctx, db, root)
	if err != nil {
		return o, err
	}
	for _, c := range twice {
		if have[c.Here] && have[c.Drive] {
			o.renamed = append(o.renamed, c)
		}
	}
	o.blocked = append(describeIssues("", scan.Issues), blocked...)
	return o, nil
}

func describeIssues(prefix string, list []filter.Issue) []blockedItem {
	var out []blockedItem
	for _, is := range list {
		out = append(out, blockedItem{is.Rel, prefix + is.Rel + ": " + is.Reason})
	}
	return out
}

func loadRenames(ctx context.Context, db *state.DB, root string) ([]reconcile.RenameConflict, error) {
	v, ok, err := db.Meta(ctx, metaRenamedTwice+root)
	if err != nil || !ok {
		return nil, err
	}
	var cs []reconcile.RenameConflict
	if err := json.Unmarshal([]byte(v), &cs); err != nil {
		return nil, fmt.Errorf("reading the files renamed in two places: %w", err)
	}
	return cs, nil
}

func saveRenames(ctx context.Context, db *state.DB, root string, cs []reconcile.RenameConflict) error {
	data, err := json.Marshal(cs)
	if err != nil {
		return err
	}
	return db.SetMeta(ctx, metaRenamedTwice+root, string(data))
}

// addRenames remembers files found renamed differently on the two sides.
func addRenames(ctx context.Context, db *state.DB, root string, found []reconcile.RenameConflict) error {
	if len(found) == 0 {
		return nil
	}
	cs, err := loadRenames(ctx, db, root)
	if err != nil {
		return err
	}
	known := make(map[reconcile.RenameConflict]bool)
	for _, c := range cs {
		known[c] = true
	}
	for _, c := range found {
		if !known[c] {
			cs = append(cs, c)
		}
	}
	return saveRenames(ctx, db, root, cs)
}

// messages returns one notification per kind of issue, with an empty Body
// for a kind that has none.
func (o openIssues) messages(root string) []notify.Message {
	msgs := []notify.Message{
		{Key: "conflict:" + root, Title: "Edited in two places: choose a version"},
		{Key: "renamed:" + root, Title: "Renamed in two places: choose a name"},
		{Key: "blocked:" + root, Title: "Some files can't sync until you fix them"},
	}
	if len(o.conflicts) > 0 {
		msgs[0].Body = named(o.conflicts, "file", root) + ". Delete the version you don't want, or rename the \"(conflict ...)\" copy to keep both."
	}
	if len(o.renamed) > 0 {
		msgs[1].Body = named(renamedTwice(o.renamed), "file", root) + ". Delete the one you don't want, or rename either to keep both."
	}
	if len(o.blocked) > 0 {
		msgs[2].Body = named(texts(o.blocked), "item", root) + ". Rename, fix or add to .cloudsyncignore."
	}
	for i := range msgs {
		msgs[i].Critical = true // stays on screen until dismissed
	}
	return msgs
}

// remind takes down the reminders of root whose issues are over and, if
// show is set, shows the others. It reports whether all of those were shown.
func (dm *daemon) remind(root string, o openIssues, show bool) bool {
	dm.noteIssues(root, o)
	dm.settleAsked(root, o.conflicts)
	// The ones with a question of their own aren't repeated here.
	o.conflicts = slices.DeleteFunc(slices.Clone(o.conflicts), func(rel string) bool { return dm.isAsked(root, rel) })
	ok := true
	var conflicts, renamed [][]string
	for _, rel := range o.conflicts {
		conflicts = append(conflicts, append([]string{rel}, o.copies[rel]...))
	}
	for _, c := range o.renamed {
		renamed = append(renamed, []string{c.Here, c.Drive})
	}
	msgs := o.messages(root)
	msgs[0] = dm.showing(msgs[0], root, 2, conflicts)
	msgs[1] = dm.showing(msgs[1], root, 2, renamed)
	msgs[2] = dm.showing(msgs[2], root, 1, each(rels(o.blocked)))
	for _, m := range msgs {
		switch {
		case m.Body == "":
			dm.resolve(m.Key)
		case show:
			ok = dm.alert(m) && ok
		default:
			// One of several was dealt with: say how many are left.
			if w, found := dm.st.find(m.Key); found && w.Title == m.Title && w.Body != m.Body {
				dm.alert(m)
			}
		}
	}
	return ok
}

// stuckFile is a file the catch-up couldn't download. A live pass doesn't
// see Drive, so it can't retry it: it waits for the next catch-up.
type stuckFile struct {
	filter.Issue
	driveID string
}

// stuckFrom returns the downloads of run that failed.
func stuckFrom(run *reconcile.Plan, failed []filter.Issue) []stuckFile {
	ids := make(map[string]string)
	for _, a := range run.Actions {
		if a.Op == reconcile.Download {
			ids[a.Rel] = a.DriveID
		}
	}
	var out []stuckFile
	for _, f := range failed {
		if id := ids[f.Rel]; id != "" {
			out = append(out, stuckFile{f, id})
		}
	}
	return out
}

// recheckStuck forgets root's stuck files that are settled: gone from Drive,
// or recorded as in sync. The owner can settle one by downloading it from
// Drive's website into place. Paths that a live pass can take up again are
// returned as placed: such files, and those that are gone from Drive. Without an answer from Drive they all stay.
func (dm *daemon) recheckStuck(ctx context.Context, db *state.DB, root string, local folder,
	stat func(context.Context, string) (gdrive.File, error)) (placed []string) {
	if len(dm.stuck[root]) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dm.stuck[root] = slices.DeleteFunc(dm.stuck[root], func(s stuckFile) bool {
		f, err := stat(ctx, s.driveID)
		if err != nil {
			return false
		}
		if f.Trashed {
			placed = append(placed, s.Rel) // a new copy here, if any, can go up
			return true
		}
		if it, ok, err := db.Get(ctx, root, s.Rel); err == nil && ok && it.DriveID == s.driveID && it.MD5 == f.MD5 {
			return true
		}
		path := local.abs(s.Rel)
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() && fi.Size() == f.Size {
			if sum, err := localfs.MD5File(path); err == nil && sum == f.MD5 {
				placed = append(placed, s.Rel)
			}
		}
		return false
	})
	return placed
}

// remindLocal shows root's open issues from what this computer knows
// without asking Drive.
func (dm *daemon) remindLocal(ctx context.Context, root config.Root) {
	fail := func(err error) { dm.logf("%s: couldn't look for issues waiting for you: %s", root.Name, describe(err)) }
	db, err := peekState()
	if err != nil {
		fail(err)
		return
	}
	if db == nil {
		return
	}
	defer db.Close()
	if done, err := firstSyncDone(ctx, db, root.Name); err != nil || !done {
		return
	}
	dm.afterSync(ctx, root.Name, &engine.Result{}, db) // held deletes
	o, err := dm.scanOpen(ctx, db, root, nil)
	if err != nil {
		fail(err)
		return
	}
	dm.remind(root.Name, o, true)
}

// scanOpen scans root and returns its open issues.
func (dm *daemon) scanOpen(ctx context.Context, db *state.DB, root config.Root, blocked []blockedItem) (openIssues, error) {
	local, err := root.LocalPath()
	if err != nil {
		return openIssues{}, err
	}
	names, err := loadNames(ctx, db, root.Name)
	if err != nil {
		return openIssues{}, err
	}
	scan, err := localfs.Scan(local, dm.m, names)
	if err != nil {
		return openIssues{}, err
	}
	return findOpen(ctx, db, root.Name, scan, blocked)
}
