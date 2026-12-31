package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/state"
)

func TestConcerns(t *testing.T) {
	base := []state.Item{
		{Rel: "Docs", DriveID: "docs", IsDir: true},
		{Rel: "Docs/a.txt", DriveID: "a", MD5: "m1"},
		{Rel: "top.txt", DriveID: "top", MD5: "m2"},
		{Rel: "Kept", IsDir: true}, // only here
	}
	in := func(id string) []string { return []string{id} }
	for _, c := range []struct {
		name string
		ch   gdrive.Change
		want bool
	}{
		{"own upload", gdrive.Change{ID: "a", Name: "a.txt", MD5: "m1", Parents: in("docs")}, false},
		{"own file at the top", gdrive.Change{ID: "top", Name: "top.txt", MD5: "m2", Parents: in("root")}, false},
		{"own folder", gdrive.Change{ID: "docs", Name: "Docs", Folder: true, Parents: in("root")}, false},
		{"edited", gdrive.Change{ID: "a", Name: "a.txt", MD5: "new", Parents: in("docs")}, true},
		{"renamed", gdrive.Change{ID: "a", Name: "b.txt", MD5: "m1", Parents: in("docs")}, true},
		{"moved", gdrive.Change{ID: "a", Name: "a.txt", MD5: "m1", Parents: in("root")}, true},
		{"moved out", gdrive.Change{ID: "a", Name: "a.txt", MD5: "m1", Parents: in("elsewhere")}, true},
		{"deleted", gdrive.Change{ID: "a", Gone: true}, true},
		{"folder renamed", gdrive.Change{ID: "docs", Name: "Papers", Folder: true, Parents: in("root")}, true},
		{"new file", gdrive.Change{ID: "n", Name: "n.txt", MD5: "x", Parents: in("docs")}, true},
		{"new folder at the top", gdrive.Change{ID: "n", Name: "New", Folder: true, Parents: in("root")}, true},
		{"new elsewhere", gdrive.Change{ID: "n", Name: "n.txt", MD5: "x", Parents: in("elsewhere")}, false},
		{"without a folder", gdrive.Change{ID: "n", Name: "shared.txt", MD5: "x"}, false},
		{"own delete", gdrive.Change{ID: "gone", Gone: true, Parents: in("docs")}, false},
		{"Google Doc", gdrive.Change{ID: "g", Name: "Notes", Native: true, Parents: in("docs")}, false},
		{"root as it was", gdrive.Change{ID: "root", Name: "MyFiles", Folder: true, Parents: in("up")}, false},
		{"root renamed", gdrive.Change{ID: "root", Name: "Old", Folder: true, Parents: in("up")}, true},
		{"root deleted", gdrive.Change{ID: "root", Gone: true, Name: "MyFiles"}, true},
	} {
		if got := concerns([]gdrive.Change{c.ch}, base, "root", "MyFiles"); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Sync now and Resume also look at Drive, after the local changes; a pause
// interrupts that, and a failure needing the owner ends the loop.
func TestLiveChecksDrive(t *testing.T) {
	dm := pauseDaemon(t)
	events := make(chan string, 8)
	dm.runPass = func(context.Context, time.Duration) (bool, bool, error) {
		events <- "pass"
		return false, false, nil
	}
	n := 0
	dm.runCheck = func(ctx context.Context) (bool, error) {
		n++
		events <- "check"
		switch n {
		case 1:
			dm.st.set(stateFromDrive, "R")
			return true, nil
		case 2:
			<-ctx.Done()
			return false, nil
		}
		return false, endLive
	}
	done := make(chan error, 1)
	go func() { done <- dm.live(context.Background()) }()
	next := func(want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("%s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s", want)
		}
	}
	next("pass")
	dm.control(ctlSyncNow)
	next("pass")
	next("check")
	next("pass") // for changes made during the check
	waitState(t, dm, "in sync")
	dm.control(ctlSyncNow)
	next("pass")
	next("check")
	dm.control(ctlPause)
	waitState(t, dm, statePaused)
	dm.control(ctlResume)
	next("pass")
	next("check")
	if err := <-done; !errors.Is(err, endLive) {
		t.Errorf("live ended with %v", err)
	}
}

func TestNoDriveCheckDuringShutdown(t *testing.T) {
	dm := pauseDaemon(t) // without a Drive client: a request would panic
	stopped := false
	dm.stopCheck = func() { stopped = true }
	dm.endChecks()
	if !stopped {
		t.Error("the check in progress went on")
	}
	if synced, err := dm.checkDrive(context.Background()); synced || err != nil {
		t.Errorf("checked anyway: %v, %v", synced, err)
	}
}
