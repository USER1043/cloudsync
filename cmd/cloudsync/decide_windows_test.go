package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/state"
)

// Files stored under stand-in names are found by their true names.
func TestDecideStandIn(t *testing.T) {
	const (
		rel, relCopy     = "D/a:b.txt", "D/a:b (conflict Windows 2026-10-27 1432).txt"
		here, hereCopy   = "D/a：b.txt", "D/a：b (conflict Windows 2026-10-27 1432).txt"
		trashed, bothNew = "trash:a：b.txt", "D/a：b (from Windows).txt"
	)
	for _, c := range []struct{ name, keep, want string }{
		{"drive's", rel, here + "=drive; trash:" + filepath.Base(hereCopy) + "=laptop's"},
		{"laptop's", relCopy, here + "=laptop's; " + trashed + "=drive"},
		{"both", "", bothNew + "=laptop's; " + here + "=drive"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, dm, files := conflictFixture(t)
			os.RemoveAll(filepath.Join(f.local, "D"))
			f.write(here, "drive", f.old)
			f.write(hereCopy, "laptop's", f.old)
			db, err := state.Open(filepath.Join(os.Getenv("CLOUDSYNC_STATE_DIR"), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			for true_, local := range map[string]string{rel: here, relCopy: hereCopy} {
				if err := db.Put(f.ctx, state.Item{Root: "R", Rel: true_, DriveID: "id-" + true_, LocalName: filepath.Base(local)}); err != nil {
					t.Fatal(err)
				}
			}
			names, err := loadNames(f.ctx, db, "R")
			if err != nil {
				t.Fatal(err)
			}
			scan, err := localfs.Scan(f.local, f.m, names)
			if err != nil {
				t.Fatal(err)
			}
			o, err := findOpen(f.ctx, db, "R", scan, nil)
			if err != nil {
				t.Fatal(err)
			}
			db.Close()

			dm.remind("R", o, true)
			i, ok := dm.st.issue("conflict:R", rel)
			if !ok || len(i.Versions) != 2 {
				t.Fatalf("issue = %+v", i)
			}
			local, err := dm.folder("R")
			if err != nil {
				t.Fatal(err)
			}
			if got, want := toShow(local, 2, [][]string{{rel, relCopy}}), []string{filepath.Join(f.local, here), filepath.Join(f.local, hereCopy)}; !reflect.DeepEqual(got, want) {
				t.Errorf("shows %q, want %q", got, want)
			}
			if err := dm.decide(issueConflict, "R", rel, c.keep, i.Versions); err != nil {
				t.Fatal(err)
			}
			if got := files(); got != c.want {
				t.Errorf("files: %s\nwant   %s", got, c.want)
			}
		})
	}
}

func TestDecidePipe(t *testing.T) {
	p := placement{name: "cloudsync-test-" + filepath.Base(t.TempDir()) + "-" + t.Name(), stateDir: t.TempDir()}
	s := &startupEntry{p: p}
	if err := s.decide(issueConflict, "R", "a", "a", nil); err == nil || !strings.Contains(err.Error(), "isn't syncing now") {
		t.Errorf("with no sync running: %v", err)
	}
	f := newLiveFixture(t)
	f.write("a.txt", "x", f.old.Add(1234567*100)) // NTFS keeps 100 ns
	seen := versionsOf(folder{dir: f.local}, []string{"a.txt"})

	var got choice
	fail := error(nil)
	if err := serveDecide(t.Context(), p, func(kind, root, rel, keep string, seen []fileVersion) error {
		got = choice{kind, root, rel, keep, seen}
		return fail
	}); err != nil {
		t.Fatal(err)
	}
	for range 3 { // one after the other
		if err := s.decide(issueConflict, "R", `Ünï "x".txt`, "a.txt", seen); err != nil {
			t.Fatal(err)
		}
	}
	if got.Kind != issueConflict || got.Root != "R" || got.Rel != `Ünï "x".txt` || got.Keep != "a.txt" ||
		len(got.Seen) != 1 || !got.Seen[0].ModTime.Equal(seen[0].ModTime) || got.Seen[0].Size != 1 {
		t.Errorf("got %+v, sent %+v", got, seen)
	}
	fail = errChanged
	if err := s.decide(issueConflict, "R", "a", "", seen); err == nil || err.Error() != describe(errChanged) {
		t.Errorf("a refusal came back as %v", err)
	}
	if err := serveDecide(t.Context(), p, nil); err == nil {
		t.Error("a second process could take over the pipe")
	}
}

// What a click opens survives the trip through the status file.
func TestWarningSubject(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{Roots: []config.Root{{Name: "R", Path: dir}}}
	dm := &daemon{cfg: cfg, st: newStatusKeeper(dir)}
	dm.alert(dm.showing(openIssues{conflicts: []string{"a"}}.messages("R")[0], "R", 2, [][]string{{"a", "b"}}))
	w := readStatus(dir).Warnings
	if len(w) != 1 || w[0].About == nil || !reflect.DeepEqual(*w[0].About, subject{aboutFiles, "R", 2, [][]string{{"a", "b"}}}) {
		t.Fatalf("warnings = %+v", w)
	}
	if m := about(w[0].message(), *w[0].About, cfg.Roots, t.Logf); m.Open == nil {
		t.Error("a click opens nothing")
	}
}

func TestRuns(t *testing.T) {
	for name, want := range map[string]bool{"a.exe": true, "a.bat": true, "a.ps1": true, "a.lnk": true, "a.js": true,
		"a.txt": false, "a.pdf": false, "a.docx": false, "README": false} {
		if got := runs(name); got != want {
			t.Errorf("runs(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestOnlyWindow(t *testing.T) {
	p := placement{name: "cloudsync-test-" + filepath.Base(t.TempDir()) + "-" + t.Name(), stateDir: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	present, quit := make(chan string, 1), make(chan bool, 1)
	if first, err := onlyWindow(ctx, p, "", present, func() { quit <- true }); err != nil || !first {
		t.Fatalf("first: %v, %v", first, err)
	}
	if !windowIsOpen(p) {
		t.Error("the window doesn't count as open")
	}
	if first, err := onlyWindow(t.Context(), p, "", nil, nil); err != nil || first {
		t.Fatalf("second: %v, %v", first, err)
	}
	<-present
	if err := (&startupEntry{p: p}).halt(); err != nil {
		t.Fatal(err)
	}
	<-quit
	cancel()
	for windowIsOpen(p) { // so its folder can be removed
		time.Sleep(10 * time.Millisecond)
	}
}
