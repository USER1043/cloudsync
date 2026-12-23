package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/engine"
	"github.com/USER1043/cloudsync/internal/filter"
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
	blocked   []string                   // what can't sync until renamed, fixed or ignored
}

// findOpen looks for open issues in a scan of root. blocked lists problems
// the scan can't see, such as duplicate names in Drive.
func findOpen(ctx context.Context, db *state.DB, root string, scan *localfs.Result, blocked []string) (openIssues, error) {
	var o openIssues
	have := make(map[string]bool, len(scan.Files))
	for _, f := range scan.Files {
		have[f.Rel] = true
	}
	seen := make(map[string]bool)
	for _, f := range scan.Files {
		if orig, ok := engine.ConflictOriginal(f.Rel); ok && have[orig] && !seen[orig] {
			seen[orig] = true
			o.conflicts = append(o.conflicts, orig)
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

func describeIssues(prefix string, list []filter.Issue) []string {
	var out []string
	for _, is := range list {
		out = append(out, prefix+is.Rel+": "+is.Reason)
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
	const (
		again  = " CloudSync reminds you at every start until then; "
		status = again + "`cloudsync status` lists them all."
	)
	msgs := []notify.Message{
		{Key: "conflict:" + root, Title: "Edited in two places: choose a version"},
		{Key: "renamed:" + root, Title: "Renamed in two places: choose a name"},
		{Key: "blocked:" + root, Title: "Some files can't sync until you fix them"},
	}
	if n := len(o.conflicts); n > 0 {
		msgs[0].Body = fmt.Sprintf("%s in %s: %s. Compare each with its \"(conflict ...)\" copy, then delete the one you don't want, "+
			"or rename the copy to keep both.", count(n, "file", "files"), root, listed(o.conflicts, 3)) + status
	}
	if n := len(o.renamed); n > 0 {
		msgs[1].Body = fmt.Sprintf("%s in %s: %s. Delete the one you don't want, or rename either to keep both.",
			count(n, "file", "files"), root, listed(renamedTwice(o.renamed), 3)) + status
	}
	if n := len(o.blocked); n > 0 {
		msgs[2].Body = fmt.Sprintf("%s in %s: %s. Rename or fix them, or add them to .cloudsyncignore.",
			count(n, "item", "items"), root, listed(o.blocked, 3)) + again + "`cloudsync plan` lists them all."
	}
	for i := range msgs {
		msgs[i].Critical = true // stays on screen until dismissed
	}
	return msgs
}

// remind takes down the reminders of root whose issues are over and, if
// show is set, shows the others. It reports whether all of those were shown.
func (dm *daemon) remind(root string, o openIssues, show bool) bool {
	ok := true
	for _, m := range o.messages(root) {
		switch {
		case m.Body == "":
			dm.resolve(m.Key)
		case show:
			ok = dm.alert(m) && ok
		}
	}
	return ok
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
func (dm *daemon) scanOpen(ctx context.Context, db *state.DB, root config.Root, blocked []string) (openIssues, error) {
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
