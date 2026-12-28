package engine

import (
	"context"
	"testing"
)

// keptFolder makes a fixture where Old was moved to General/Old in Drive but
// stayed here, because it holds an ignored file and General/Old was already
// here.
func keptFolder(t *testing.T) *fixture {
	t.Helper()
	fx := synced(t, map[string]string{"Old/a.txt": "1", "x.txt": "2"})
	fx.write("Old/node_modules/m.js", "ignored, never synced")
	fx.write("General/Old/node_modules/m.js", "ignored too")
	if _, err := fx.drive.EnsureFolder(context.Background(), fx.rootID, "General"); err != nil {
		t.Fatal(err)
	}
	fx.drive.move(t, fx.rootID, "Old", "General/Old")

	res, _ := fx.resync(nil)
	if len(res.Failed) != 0 || !fx.exists("Old/node_modules/m.js") || !fx.exists("General/Old/a.txt") {
		t.Fatalf("result %+v; want Old kept for its ignored file and a.txt moved", res)
	}
	return fx
}

func TestKeptFolderIsSettled(t *testing.T) {
	fx := keptFolder(t)
	if _, p := fx.resync(nil); len(p.Actions) != 0 {
		t.Errorf("the next run plans %+v, want nothing", p.Actions)
	}
	if _, err := fx.live(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if fx.drive.find(fx.rootID, "Old") != "" {
		t.Error("the folder deleted in Drive was created there again")
	}
}

// The kept folder's Drive ID belongs to General/Old now, so deleting the
// kept folder must not touch it, even when it is empty in Drive.
func TestKeptFolderDeletedHere(t *testing.T) {
	fx := keptFolder(t)
	id := fx.drive.find(fx.rootID, "General/Old")
	fx.drive.trash(t, fx.rootID, "General/Old/a.txt") // on the phone, since the last listing
	fx.remove("Old")

	if _, err := fx.live(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := fx.drive.find(fx.rootID, "General/Old"); got != id {
		t.Error("deleting Old here trashed General/Old in Drive")
	}
	if _, ok, _ := fx.db.Get(context.Background(), "MyFiles", "Old"); ok {
		t.Error("Old is gone on both sides but still has a record")
	}
}

func TestKeptFolderGetsNewFile(t *testing.T) {
	fx := keptFolder(t)
	fx.write("Old/new.txt", "3")

	if _, err := fx.live(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	got := fx.drive.content(fx.rootID)
	if got["Old/new.txt"] != "3" || got["General/Old/new.txt"] != "" {
		t.Errorf("Drive has %v, want new.txt in Old", got)
	}
	if _, p := fx.resync(nil); len(p.Actions) != 0 {
		t.Errorf("the next run plans %+v, want nothing", p.Actions)
	}
}

func TestKeptFolderMadeAgainInDrive(t *testing.T) {
	fx := keptFolder(t)
	id, _ := fx.drive.EnsureFolder(context.Background(), fx.rootID, "Old")
	fx.resync(nil)
	if it, ok, _ := fx.db.Get(context.Background(), "MyFiles", "Old"); !ok || it.DriveID != id {
		t.Errorf("record %+v, want the new Drive folder %s", it, id)
	}
}
