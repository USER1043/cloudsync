package main

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/reconcile"
	"github.com/USER1043/cloudsync/internal/trash"
)

var copyRel = "D/r (conflict " + osLabel() + " 2026-10-27 1432).docx"

// conflictFixture has one conflict, D/r.docx, known to a daemon, and a trash
// of its own.
func conflictFixture(t *testing.T) (*liveFixture, *daemon, func() string) {
	f := newLiveFixture(t)
	t.Setenv("CLOUDSYNC_STATE_DIR", t.TempDir()) // never the real stand-in names
	// The trash and the files are on one disk, as for real.
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	if osLabel() == "Windows" {
		trashFile = func(path string) error {
			dir := filepath.Join(data, "Trash", "files")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			return os.Rename(path, filepath.Join(dir, filepath.Base(path)))
		}
		t.Cleanup(func() { trashFile = trash.Move })
	}
	f.write("D/r.docx", "drive", f.old)
	f.write(copyRel, "laptop's", f.old.Add(time.Minute))
	dm := &daemon{log: io.Discard, st: newStatusKeeper(t.TempDir()), cfg: config.Config{Roots: []config.Root{{Name: "R", Path: f.local}}}}
	dm.remind("R", f.open(), true)
	// state lists the files with their contents, then what is in the trash.
	state := func() string {
		var out []string
		for _, dir := range []string{f.local, filepath.Join(data, "Trash", "files")} {
			filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					b, _ := os.ReadFile(p)
					rel, _ := filepath.Rel(dir, p)
					rel = filepath.ToSlash(rel)
					if dir != f.local {
						rel = "trash:" + rel
					}
					out = append(out, rel+"="+string(b))
				}
				return nil
			})
		}
		slices.Sort(out)
		return strings.Join(out, "; ")
	}
	return f, dm, state
}

func TestDecide(t *testing.T) {
	for _, c := range []struct{ name, keep, want string }{
		{"drive's", "D/r.docx", "D/r.docx=drive; trash:" + path.Base(copyRel) + "=laptop's"},
		{"laptop's", copyRel, "D/r.docx=laptop's; trash:r.docx=drive"},
		{"both", "", "D/r (from " + osLabel() + ").docx=laptop's; D/r.docx=drive"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, dm, state := conflictFixture(t)
			i, ok := dm.st.issue("conflict:R", "D/r.docx")
			if !ok || len(i.Versions) != 2 || i.Versions[0].Label != "Google Drive" || i.Versions[1].Label != "This laptop" {
				t.Fatalf("issue = %+v", i)
			}
			if err := dm.decide(issueConflict, "R", "D/r.docx", c.keep, i.Versions); err != nil {
				t.Fatal(err)
			}
			if got := state(); got != c.want {
				t.Errorf("files: %s\nwant   %s", got, c.want)
			}
			if o := f.open(); len(o.conflicts) != 0 || len(dm.st.st.Issues) != 0 {
				t.Errorf("still open: %+v, %+v", o.conflicts, dm.st.st.Issues)
			}
			// A second click on the same choice does nothing.
			if err := dm.decide(issueConflict, "R", "D/r.docx", c.keep, i.Versions); !errors.Is(err, errChanged) || state() != c.want {
				t.Errorf("again: %v; files %s", err, state())
			}
		})
	}
}

// Files that aren't as the owner saw them are left alone.
func TestDecideChanged(t *testing.T) {
	drive, laptop := "D/r.docx", copyRel
	for name, change := range map[string]func(f *liveFixture){
		"edited":       func(f *liveFixture) { f.write(drive, "drive, edited", time.Now()) },
		"copy edited":  func(f *liveFixture) { f.write(laptop, "laptop'S", time.Now()) },
		"gone":         func(f *liveFixture) { os.Remove(filepath.Join(f.local, drive)) },
		"another copy": func(f *liveFixture) { f.write("D/r (conflict Windows 2026-10-28 0900).docx", "third", f.old) },
	} {
		for _, keep := range []string{drive, laptop, ""} {
			f, dm, state := conflictFixture(t)
			i, _ := dm.st.issue("conflict:R", drive)
			change(f)
			before := state()
			if err := dm.decide(issueConflict, "R", drive, keep, i.Versions); !errors.Is(err, errChanged) {
				t.Errorf("%s, keep %q: err = %v, want errChanged", name, keep, err)
			}
			if after := state(); after != before {
				t.Errorf("%s, keep %q: files changed from %s to %s", name, keep, before, after)
			}
		}
	}
	// Only files CloudSync asked about can be chosen between.
	f, dm, state := conflictFixture(t)
	f.write("x.txt", "x", f.old)
	before := state()
	vs := versionsOf(folder{dir: f.local}, []string{drive, "x.txt"})
	for _, rel := range []string{drive, "x.txt", "../x.txt"} {
		if err := dm.decide(issueConflict, "R", rel, drive, vs); err == nil || state() != before {
			t.Errorf("decide(%q) with other files: err %v, files %s", rel, err, state())
		}
	}
}

func TestKeepAllOfThree(t *testing.T) {
	f, dm, state := conflictFixture(t)
	f.write("D/r (conflict "+osLabel()+" 2026-10-28 0900).docx", "third", f.old)
	dm.remind("R", f.open(), false)
	i, _ := dm.st.issue("conflict:R", "D/r.docx")
	if err := dm.decide(issueConflict, "R", "D/r.docx", "", i.Versions); err != nil {
		t.Fatal(err)
	}
	if got, want := state(), "D/r (from "+osLabel()+") 2.docx=third; D/r (from "+osLabel()+").docx=laptop's; D/r.docx=drive"; got != want {
		t.Errorf("files: %s\nwant   %s", got, want)
	}
}

func TestDecideRenamed(t *testing.T) {
	f, dm, state := conflictFixture(t)
	os.RemoveAll(filepath.Join(f.local, "D"))
	f.write("b.txt", "x", f.old)
	f.write("c.txt", "x", f.old)
	c := reconcile.RenameConflict{From: "a.txt", Here: "b.txt", Drive: "c.txt"}
	if err := addRenames(f.ctx, f.db, "R", []reconcile.RenameConflict{c}); err != nil {
		t.Fatal(err)
	}
	dm.remind("R", f.open(), false)
	i, _ := dm.st.issue("renamed:R", "a.txt")
	if err := dm.decide(issueRenamed, "R", "a.txt", "", i.Versions); err == nil {
		t.Error("keeping both needs a rename, which only the owner can choose")
	}
	if err := dm.decide(issueRenamed, "R", "a.txt", "c.txt", i.Versions); err != nil {
		t.Fatal(err)
	}
	if got, want := state(), "c.txt=x; trash:b.txt=x"; got != want {
		t.Errorf("files: %s, want %s", got, want)
	}
}

// A new conflict has a question of its own and isn't in the reminder too.
func TestAsk(t *testing.T) {
	if !canAsk() {
		t.Skip("no window here to choose in")
	}
	f, dm, _ := conflictFixture(t)
	dm.resolve("conflict:R")
	if !dm.ask("R", []string{"D/r.docx"}) {
		t.Fatal("not asked")
	}
	dm.remind("R", f.open(), true)
	if w := dm.st.st.Warnings; len(w) != 1 || w[0].Key != "ask:R:D/r.docx" || !strings.HasPrefix(w[0].Body, "This laptop: ") {
		t.Fatalf("warnings %+v", w)
	}
	if len(dm.st.st.Issues) != 1 {
		t.Errorf("the window shows %+v", dm.st.st.Issues)
	}
	os.Remove(filepath.Join(f.local, copyRel)) // sorted out in the file manager
	dm.remind("R", f.open(), false)
	if len(dm.st.st.Warnings) != 0 || len(dm.st.st.Issues) != 0 {
		t.Errorf("after deciding: %+v, %+v", dm.st.st.Warnings, dm.st.st.Issues)
	}
	if dm.ask("R", []string{"a", "b", "c", "d"}) {
		t.Error("asked about more than 3 at once")
	}
}

func TestView(t *testing.T) {
	st := runStatus{State: "in sync"}
	if v := viewOf(st, true); v.Title != "In sync" || v.Colour != "ok" || v.Detail != "" {
		t.Errorf("in sync: %+v", v)
	}
	st.Issues = []issue{{Kind: issueFailed}, {Kind: issueConflict}}
	if v := viewOf(st, true); v.Title != "In sync, but 2 things need you" || v.Colour != "attention" {
		t.Errorf("two issues: %+v", v)
	}
	if v := viewOf(runStatus{State: "uploading", Detail: "3 changes"}, true); v.Title != "Uploading" || v.Detail != "3 changes" || v.Colour != "busy" {
		t.Errorf("uploading: %+v", v)
	}
	if v := viewOf(runStatus{State: statePaused}, false); v.Title != "Not running" || v.Paused || v.Colour != "stopped" {
		t.Errorf("stopped: %+v", v)
	}
}
