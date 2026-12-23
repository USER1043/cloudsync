package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/USER1043/cloudsync/internal/engine"
	"github.com/USER1043/cloudsync/internal/filter"
	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/reconcile"
	"github.com/USER1043/cloudsync/internal/state"
)

func (f *liveFixture) open(blocked ...blockedItem) openIssues {
	f.t.Helper()
	scan, err := localfs.Scan(f.local, f.m, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	o, err := findOpen(f.ctx, f.db, "R", scan, blocked)
	if err != nil {
		f.t.Fatal(err)
	}
	return o
}

func (f *liveFixture) mv(from, to string) {
	f.t.Helper()
	if err := os.Rename(filepath.Join(f.local, from), filepath.Join(f.local, to)); err != nil {
		f.t.Fatal(err)
	}
}

func TestOpenConflicts(t *testing.T) {
	f := newLiveFixture(t)
	// Two copies of one file are one decision; the other system's copies count.
	for _, rel := range []string{"D/r.docx", "D/r (conflict Linux 2026-10-27 1432).docx", "D/r (conflict Windows 2026-10-28 0900) 2.docx",
		"README", "README (conflict Linux 2026-10-27 1432)", "alone (conflict Linux 2026-10-27 1432).txt", "notes (conflict of interest).txt"} {
		f.write(rel, "x", f.old)
	}
	if got, want := f.open().conflicts, []string{"D/r.docx", "README"}; !slices.Equal(got, want) {
		t.Fatalf("conflicts = %q, want %q", got, want)
	}
	f.mv("README (conflict Linux 2026-10-27 1432)", "README mine") // keep both
	os.Remove(filepath.Join(f.local, "D/r.docx"))                  // keep the copies
	if got := f.open().conflicts; len(got) != 0 {
		t.Errorf("after deciding: %q, want none", got)
	}
}

func TestOpenRenames(t *testing.T) {
	f := newLiveFixture(t)
	c := reconcile.RenameConflict{From: "a.txt", Here: "b.txt", Drive: "c.txt"}
	for range 2 { // found again after an interrupted run: remembered once
		if err := addRenames(f.ctx, f.db, "R", []reconcile.RenameConflict{c}); err != nil {
			t.Fatal(err)
		}
	}
	f.write("b.txt", "x", f.old)
	if got := f.open().renamed; len(got) != 0 {
		t.Errorf("open before both names are here: %+v", got)
	}
	f.write("c.txt", "x", f.old)
	if got := f.open().renamed; len(got) != 1 || got[0] != c {
		t.Fatalf("renamed = %+v, want %+v", got, c)
	}
	f.mv("c.txt", "kept too.txt")
	if got := f.open().renamed; len(got) != 0 {
		t.Errorf("after deciding: %+v, want none", got)
	}
}

// Reminders come at every start, are not repeated by live passes, and go
// once their issue is dealt with.
func TestRemind(t *testing.T) {
	f := newLiveFixture(t)
	f.write("r.txt", "x", f.old)
	f.write("r (conflict Linux 2026-10-27 1432).txt", "y", f.old)
	o := f.open(describeIssues("in Drive, ", []filter.Issue{{Rel: "dup.txt", Reason: "same name twice"}})...)

	for start := range 2 {
		dm := &daemon{st: newStatusKeeper(t.TempDir())}
		if !dm.remind("R", o, true) {
			t.Error("remind failed")
		}
		w := dm.st.st.Warnings
		if len(w) != 2 || !w[0].Critical || !strings.Contains(w[0].Body, "in Drive, dup.txt: same name twice") || !strings.Contains(w[1].Body, "r.txt") {
			t.Fatalf("start %d: warnings %+v", start+1, w)
		}
		at := w[1].At
		dm.remind("R", o, false)
		if w := dm.st.st.Warnings; len(w) != 2 || !w[1].At.Equal(at) {
			t.Errorf("a live pass raised the reminders again: %+v", w)
		}
		dm.remind("R", openIssues{blocked: o.blocked}, false)
		if w := dm.st.st.Warnings; len(w) != 1 || w[0].Key != "blocked:R" {
			t.Errorf("after the conflict was resolved: %+v", w)
		}
	}
}

// A link is never synced and needs no decision, and one that replaced a
// synced file doesn't count as deleting it.
func TestLinksAreSkippedQuietly(t *testing.T) {
	f := newLiveFixture(t)
	f.synced("a.txt", "alpha", false)
	f.write("real.txt", "x", f.old)
	for _, rel := range []string{"a.txt", "new link"} {
		if err := os.Symlink(filepath.Join(f.local, "real.txt"), filepath.Join(f.local, rel)); err != nil {
			t.Skipf("cannot create symlinks here: %v", err)
		}
	}
	if o := f.open(); len(o.blocked) != 0 {
		t.Errorf("reminders for links: %q", o.blocked)
	}
	l, _ := f.plan(0)
	if got, want := opsOf(l.plan.Actions), []string{"upload real.txt"}; !slices.Equal(got, want) {
		t.Errorf("plan = %q, want %q", got, want)
	}
}

// A file that can't be downloaded keeps its warning through live passes,
// which don't see Drive, until it is gone from there.
func TestStuckDownloadKeepsWarning(t *testing.T) {
	f := newLiveFixture(t)
	run := &reconcile.Plan{Actions: []reconcile.Action{
		{Rel: "bad.pdf", Op: reconcile.Download, DriveID: "id1"}, {Rel: "up.txt", Op: reconcile.Upload}}}
	failed := []filter.Issue{{Rel: "bad.pdf", Reason: "blocked"}, {Rel: "up.txt", Reason: "locked"}}
	dm := &daemon{st: newStatusKeeper(t.TempDir()), stuck: map[string][]stuckFile{"R": stuckFrom(run, failed)}}
	if s := dm.stuck["R"]; len(s) != 1 || s[0].driveID != "id1" {
		t.Fatalf("stuck = %+v, want bad.pdf only (uploads are retried live)", s)
	}
	answer := func(file gdrive.File, err error) func(context.Context, string) (gdrive.File, error) {
		return func(context.Context, string) (gdrive.File, error) { return file, err }
	}
	pass := func() bool {
		dm.afterSync(f.ctx, "R", &engine.Result{}, f.db)
		w, ok := dm.st.find("failed:R")
		return ok && w.Body == "bad.pdf: blocked."
	}
	if !pass() || !pass() {
		t.Error("the warning went away although the file is still blocked")
	}
	dm.recheckStuck(f.ctx, f.db, "R", folder{dir: f.local}, answer(gdrive.File{}, errors.New("offline")))
	dm.recheckStuck(f.ctx, f.db, "R", folder{dir: f.local}, answer(gdrive.File{ID: "id1"}, nil))
	if !pass() {
		t.Error("the warning went away without the file being gone")
	}
	if free := dm.recheckStuck(f.ctx, f.db, "R", folder{dir: f.local}, answer(gdrive.File{Trashed: true}, nil)); !slices.Equal(free, []string{"bad.pdf"}) {
		t.Errorf("free = %q: a fresh copy put here would not be uploaded", free)
	}
	if dm.afterSync(f.ctx, "R", &engine.Result{}, f.db); pass() {
		t.Error("the warning stays after the file was deleted in Drive")
	}
}

func TestReminderCountsDown(t *testing.T) {
	dm := &daemon{st: newStatusKeeper(t.TempDir())}
	dm.remind("R", openIssues{conflicts: []string{"a", "b"}}, false)
	if _, ok := dm.st.find("conflict:R"); ok {
		t.Error("a live pass raised a reminder by itself")
	}
	dm.remind("R", openIssues{conflicts: []string{"a", "b"}}, true)
	dm.remind("R", openIssues{conflicts: []string{"b"}}, false)
	if w, _ := dm.st.find("conflict:R"); !strings.HasPrefix(w.Body, "b. ") {
		t.Errorf("after one was dealt with: %q", w.Body)
	}
}

// The owner downloads a blocked file from Drive's website into its place.
func TestStuckFilePutInPlace(t *testing.T) {
	f := newLiveFixture(t)
	const sum = "5d41402abc4b2a76b9719d911017c592" // of "hello"
	stat := func(context.Context, string) (gdrive.File, error) {
		return gdrive.File{ID: "id1", Size: 5, MD5: sum}, nil
	}
	dm := &daemon{stuck: map[string][]stuckFile{"R": {{filter.Issue{Rel: "bad.pdf"}, "id1"}}}}
	check := func() []string { return dm.recheckStuck(f.ctx, f.db, "R", folder{dir: f.local}, stat) }
	if got := check(); len(got) != 0 {
		t.Errorf("not there yet: placed %q", got)
	}
	f.write("bad.pdf", "other", f.old)
	if got := check(); len(got) != 0 {
		t.Errorf("a different file: placed %q", got)
	}
	f.write("bad.pdf", "hello", f.old)
	if got := check(); !slices.Equal(got, []string{"bad.pdf"}) || len(dm.stuck["R"]) != 1 {
		t.Errorf("placed %q, stuck %v", got, dm.stuck["R"])
	}
	if err := f.db.Put(f.ctx, state.Item{Root: "R", Rel: "bad.pdf", DriveID: "id1", MD5: sum, Size: 5}); err != nil {
		t.Fatal(err)
	}
	if check(); len(dm.stuck["R"]) != 0 {
		t.Error("still stuck after it was recorded")
	}
}
