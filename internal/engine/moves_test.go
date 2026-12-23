package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/USER1043/cloudsync/internal/winname"
)

func (fx *fixture) rename(from, to string) {
	fx.t.Helper()
	dst := filepath.Join(fx.local, filepath.FromSlash(to))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		fx.t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(fx.local, filepath.FromSlash(from)), dst); err != nil {
		fx.t.Fatal(err)
	}
}

// move renames or moves the Drive item at from, as the phone would.
func (f *fakeDrive) move(t *testing.T, rootID, from, to string) {
	t.Helper()
	id := f.find(rootID, from)
	if id == "" {
		t.Fatalf("no Drive item %s", from)
	}
	dir, name := splitRel(to)
	parent := rootID
	if dir != "" {
		if parent = f.find(rootID, dir); parent == "" {
			t.Fatalf("no Drive folder %s", dir)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nodes[id].parent, f.nodes[id].name = parent, name
}

// settled checks that both sides hold exactly want and that the next run
// has nothing to do.
func (fx *fixture) settled(want map[string]string) {
	fx.t.Helper()
	drive := fx.drive.content(fx.rootID)
	for rel, body := range want {
		if !fx.exists(rel) || fx.read(rel) != body {
			fx.t.Errorf("%s is missing or wrong here", rel)
		}
		if drive[rel] != body {
			fx.t.Errorf("Drive has %q at %s, want %q", drive[rel], rel, body)
		}
	}
	if len(drive) != len(want) {
		fx.t.Errorf("Drive has %v, want %v", drive, want)
	}
	if _, p := fx.resync(nil); len(p.Actions) != 0 {
		fx.t.Errorf("the next run plans %+v, want nothing", p.Actions)
	}
}

func TestMoveFileRenamedHere(t *testing.T) {
	fx := synced(t, map[string]string{"a.txt": "alpha", "keep.txt": "k"})
	id := fx.drive.find(fx.rootID, "a.txt")
	uploads := len(fx.drive.uploads)
	fx.rename("a.txt", "New/Sub/b.txt")

	res, _ := fx.resync(nil)
	if res.MovedInDrive != 1 || res.Uploaded+res.TrashedInDrive != 0 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	if fx.drive.find(fx.rootID, "New/Sub/b.txt") != id || len(fx.drive.uploads) != uploads {
		t.Error("the file was not moved in place in Drive")
	}
	fx.settled(map[string]string{"New/Sub/b.txt": "alpha", "keep.txt": "k"})
}

func TestMoveFolderRenamedHere(t *testing.T) {
	fx := synced(t, map[string]string{"Old/a.txt": "1", "Old/Sub/b.txt": "2", "Old/c.txt": "3"})
	id := fx.drive.find(fx.rootID, "Old")
	fx.rename("Old", "Deep/New")
	fx.write("Deep/New/extra.txt", "made after the rename")
	fx.write("Deep/New/More/d.txt", "in a new subfolder")
	fx.edit("Deep/New/c.txt", "3")
	fx.drive.put(t, fx.rootID, "Old/phone.jpg", "from the phone", time.Now())

	res, _ := fx.resync(nil)
	if res.MovedInDrive != 1 || res.Uploaded != 2 || res.Downloaded != 1 || res.TrashedInDrive != 0 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	if fx.drive.find(fx.rootID, "Deep/New") != id || fx.drive.dupes != 0 {
		t.Error("the folder was not moved in place in Drive")
	}
	fx.settled(map[string]string{"Deep/New/a.txt": "1", "Deep/New/Sub/b.txt": "2", "Deep/New/c.txt": "3",
		"Deep/New/extra.txt": "made after the rename", "Deep/New/More/d.txt": "in a new subfolder", "Deep/New/phone.jpg": "from the phone"})
}

func TestMoveRenamedInDrive(t *testing.T) {
	fx := synced(t, map[string]string{"Old/a.txt": "1", "Old/Sub/b.txt": "2", "x.txt": "3"})
	fx.write("Old/scratch.tmp", "ignored") // moves along with its folder
	fx.write("Old/new.txt", "made here")
	fx.edit("Old/a.txt", "1, edited here")
	fx.drive.move(t, fx.rootID, "Old", "New")
	fx.drive.move(t, fx.rootID, "x.txt", "New/y.txt")

	res, _ := fx.resync(nil)
	if res.Moved != 2 || res.Uploaded != 2 || res.Downloaded+res.Trashed != 0 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	if fx.exists("Old") || fx.exists("x.txt") || !fx.exists("New/scratch.tmp") {
		t.Error("the local folder was not moved whole")
	}
	fx.settled(map[string]string{"New/a.txt": "1, edited here", "New/Sub/b.txt": "2", "New/new.txt": "made here", "New/y.txt": "3"})
}

func TestMoveIntoMovedFolder(t *testing.T) {
	fx := synced(t, map[string]string{"C/c.txt": "c", "D/d.txt": "d"})
	fx.rename("C", "X")
	fx.rename("D", "X/E")
	res, _ := fx.resync(nil)
	if res.MovedInDrive != 2 || res.Folders != 0 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	fx.settled(map[string]string{"X/c.txt": "c", "X/E/d.txt": "d"})
}

func TestMoveKeepsDriveEdit(t *testing.T) {
	// The phone edits the file just before it is moved: the move goes ahead
	// and the next run downloads the edit.
	fx := synced(t, map[string]string{"a.txt": "alpha"})
	fx.rename("a.txt", "b.txt")
	res, _ := fx.resync(func() { fx.drive.edit(t, fx.rootID, "a.txt", "phone edit") })
	if res.MovedInDrive != 1 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	if res, _ := fx.resync(nil); res.Downloaded != 1 {
		t.Fatalf("next run %+v, want the edit downloaded", res)
	}
	fx.settled(map[string]string{"b.txt": "phone edit"})
}

func TestMoveRenamedInDriveMeanwhile(t *testing.T) {
	// Renamed on the phone too, after the listing: both names are kept.
	fx := synced(t, map[string]string{"a.txt": "alpha", "D/x.txt": "x"})
	fx.rename("a.txt", "here.txt")
	fx.rename("D", "Here")
	res, _ := fx.resync(func() {
		fx.drive.move(t, fx.rootID, "a.txt", "phone.txt")
		fx.drive.move(t, fx.rootID, "D", "Phone")
	})
	if len(res.Failed) != 2 || res.MovedInDrive != 0 {
		t.Fatalf("result %+v; want both moves refused", res)
	}
	if res, _ := fx.resync(nil); len(res.Failed) != 0 {
		t.Fatalf("next run %+v", res)
	}
	fx.settled(map[string]string{"here.txt": "alpha", "phone.txt": "alpha", "Here/x.txt": "x", "Phone/x.txt": "x"})
}

func TestMoveBeatsTrashMeanwhile(t *testing.T) {
	fx := synced(t, map[string]string{"D/x.txt": "x", "D/y.txt": "y"})
	fx.rename("D", "E")
	fx.resync(func() { fx.drive.trash(t, fx.rootID, "D") })
	fx.resync(nil)
	fx.settled(map[string]string{"E/x.txt": "x", "E/y.txt": "y"})
}

func TestMoveHereNeverOverwrites(t *testing.T) {
	fx := synced(t, map[string]string{"a.txt": "alpha", "D/x.txt": "x"})
	fx.drive.move(t, fx.rootID, "a.txt", "b.txt")
	fx.drive.move(t, fx.rootID, "D", "E")
	fx.drive.put(t, fx.rootID, "E/new.txt", "waits for the folder", time.Now())
	res, _ := fx.resync(func() { // saved after the scan
		fx.write("b.txt", "precious")
		fx.write("E/x.txt", "precious too")
	})
	if len(res.Failed) != 2 || res.Moved+res.Downloaded != 0 {
		t.Fatalf("result %+v; want both moves refused and nothing done at the new paths", res)
	}
	if fx.read("b.txt") != "precious" || fx.read("E/x.txt") != "precious too" || fx.read("a.txt") != "alpha" || fx.read("D/x.txt") != "x" {
		t.Error("a file was overwritten or moved")
	}
	// The next run keeps both versions of each as conflicts.
	if res, _ := fx.resync(nil); res.Conflicts != 2 || len(res.Failed) != 0 {
		t.Errorf("next run %+v, want two conflicts", res)
	}
}

func TestMoveInterruptedBeforeRecording(t *testing.T) {
	// Drive was moved but the state DB wasn't updated: the next run finds
	// the move on both sides and only records it.
	fx := synced(t, map[string]string{"D/x.txt": "x", "a.txt": "alpha"})
	fx.rename("D", "E")
	fx.rename("a.txt", "b.txt")
	fx.drive.move(t, fx.rootID, "D", "E")
	fx.drive.move(t, fx.rootID, "a.txt", "b.txt")
	res, p := fx.resync(nil)
	if p.Changes() || len(res.Failed) != 0 {
		t.Fatalf("plan %+v, result %+v; want only records", p.Actions, res)
	}
	fx.settled(map[string]string{"E/x.txt": "x", "b.txt": "alpha"})
}

func TestMoveGivesStandIn(t *testing.T) {
	// A file renamed in Drive to a name Windows can't store is renamed to a
	// stand-in here, and the state DB remembers it.
	fx := synced(t, map[string]string{"a.txt": "alpha"})
	fx.names = winname.New(nil)
	fx.names.Found("", "a.txt")
	fx.drive.move(t, fx.rootID, "a.txt", "a: b.txt")
	if res, _ := fx.resync(nil); res.Moved != 1 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	it, ok, _ := fx.db.Get(context.Background(), "MyFiles", "a: b.txt")
	if !ok || it.LocalName != "a： b.txt" || fx.read(it.LocalName) != "alpha" {
		t.Errorf("state %+v (found %v)", it, ok)
	}
}
