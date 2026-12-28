package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/USER1043/cloudsync/internal/filter"
	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/reconcile"
)

// live runs a pass the way `cloudsync run` does between Drive listings: the
// state DB stands in for Drive.
func (fx *fixture) live(ctx context.Context, lookFirst bool) (*Result, error) {
	fx.t.Helper()
	m, _ := filter.New(filter.DefaultIgnore)
	scan, err := localfs.Scan(fx.local, m, nil)
	if err != nil {
		fx.t.Fatal(err)
	}
	base, err := fx.db.Items(context.Background(), "MyFiles")
	if err != nil {
		fx.t.Fatal(err)
	}
	tree := &gdrive.Tree{}
	for _, it := range base {
		if it.IsDir {
			if it.DriveID != "" { // else kept only here, as in treeFromBase
				tree.Folders = append(tree.Folders, gdrive.File{ID: it.DriveID, Rel: it.Rel})
			}
			continue
		}
		tree.Files = append(tree.Files, gdrive.File{ID: it.DriveID, Rel: it.Rel, MD5: it.MD5, Size: it.Size})
	}
	p := reconcile.Reconcile(reconcile.Input{Local: scan.Files, LocalDirs: scan.Dirs, Remote: tree.Files, RemoteDirs: tree.Folders, Base: base,
		Hash: func(rel string) (string, error) { return localfs.MD5File(fx.local + "/" + rel) }})
	return Sync(ctx, fx.drive, fx.db, Options{Root: "MyFiles", Local: fx.local, RootID: fx.rootID, Label: "Linux",
		Workers: 1, LookFirst: lookFirst}, scan, tree, p)
}

func TestInterruptedAsUploadFinishes(t *testing.T) {
	fx := synced(t, map[string]string{"a.txt": "alpha"})
	fx.write("big.bin", "the largest, so it goes first")
	fx.write("b.txt", "beta")
	ctx, cancel := context.WithCancel(context.Background())
	fx.drive.uploaded = cancel
	if _, err := fx.live(ctx, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	fx.drive.uploaded = nil
	if _, ok, _ := fx.db.Get(context.Background(), "MyFiles", "big.bin"); !ok {
		t.Fatal("the upload that finished was not recorded")
	}
	if _, ok := fx.drive.content(fx.rootID)["b.txt"]; ok {
		t.Error("another upload started after the interruption")
	}
	if res, err := fx.live(context.Background(), true); err != nil || res.Uploaded != 1 || len(res.Failed) != 0 {
		t.Fatalf("resumed: %+v, %v", res, err)
	}
	fx.settled(map[string]string{"a.txt": "alpha", "big.bin": "the largest, so it goes first", "b.txt": "beta"})
}

func TestLookFirst(t *testing.T) {
	// Drive got both files, but the replies were lost. One was edited since.
	fx := synced(t, map[string]string{"a.txt": "alpha"})
	fx.write("same.txt", "same")
	fx.write("edited.txt", "edited since")
	fx.drive.put(t, fx.rootID, "same.txt", "same", time.Now())
	fx.drive.put(t, fx.rootID, "edited.txt", "first", time.Now())
	uploads := len(fx.drive.uploads)
	res, err := fx.live(context.Background(), true)
	if err != nil || len(res.Failed) != 0 || res.Conflicts != 1 {
		t.Fatalf("result %+v, %v", res, err)
	}
	if n := len(fx.drive.uploads) - uploads; n != 1 {
		t.Errorf("%d uploads, want only the edited file's copy", n)
	}
	if n := len(fx.drive.tree(fx.rootID).Files); n != 4 {
		t.Errorf("Drive has %d files, want 4 and no duplicates", n)
	}
	if _, p := fx.resync(nil); len(p.Actions) != 0 {
		t.Errorf("the next run plans %+v", p.Actions)
	}
}

// The file was deleted in Drive and put there again, so its ID is new, and
// was then edited here (or fetched by hand) before a full sync saw that.
func TestUpdateOfReplacedFile(t *testing.T) {
	for _, c := range []struct {
		name, drive, here string
		conflicts, files  int
	}{
		{"same content", "new", "new", 0, 1},
		{"different content", "new", "mine", 1, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := synced(t, map[string]string{"a.txt": "old"})
			it, _, _ := fx.db.Get(context.Background(), "MyFiles", "a.txt")
			fx.drive.nodes[it.DriveID].trashed = true
			fx.drive.put(t, fx.rootID, "a.txt", c.drive, time.Now())
			fx.write("a.txt", c.here)
			res, err := fx.live(context.Background(), false)
			if err != nil || len(res.Failed) != 0 || res.Conflicts != c.conflicts {
				t.Fatalf("result %+v, %v", res, err)
			}
			if n := len(fx.drive.tree(fx.rootID).Files); n != c.files {
				t.Errorf("Drive has %d files, want %d", n, c.files)
			}
			if _, p := fx.resync(nil); len(p.Actions) != 0 {
				t.Errorf("the next run plans %+v", p.Actions)
			}
		})
	}
}
