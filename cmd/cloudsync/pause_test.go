package main

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/USER1043/cloudsync/internal/watch"
)

func pauseDaemon(t *testing.T) *daemon {
	w, err := watch.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return &daemon{log: io.Discard, w: w, st: newStatusKeeper(t.TempDir()), ctl: make(chan ctlOp, 8), stopping: make(chan struct{}, 1),
		runCheck: func(context.Context) (bool, error) { return false, nil }}
}

func (dm *daemon) state() string {
	dm.st.mu.Lock()
	defer dm.st.mu.Unlock()
	return dm.st.st.State
}

func waitState(t *testing.T, dm *daemon, want string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); dm.state() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("state is %q, want %q", dm.state(), want)
		}
	}
}

// endLive ends the live loop; it is an error that needs the owner.
var endLive = &rootError{"end of test"}

func TestPauseInterruptsPass(t *testing.T) {
	dm := pauseDaemon(t)
	started := make(chan int)
	n := 0
	dm.runPass = func(ctx context.Context, settle time.Duration) (bool, bool, error) {
		n++
		started <- n
		switch n {
		case 1, 3: // an upload that takes for ever
			<-ctx.Done()
			return false, false, ctx.Err()
		case 4: // the shutdown's
			dm.control(ctlPause)
			if ctx.Err() != nil || settle != 0 {
				t.Errorf("a pause interrupted the last uploads before a shutdown (settle %v)", settle)
			}
			return false, false, endLive
		}
		return false, false, nil
	}
	done := make(chan error, 1)
	go func() { done <- dm.live(context.Background()) }()
	next := func(want int) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("pass %d, want %d", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("pass %d didn't start", want)
		}
	}

	next(1)
	dm.control(ctlPause)
	waitState(t, dm, statePaused)
	select {
	case <-started:
		t.Fatal("a pass ran while paused")
	case <-time.After(100 * time.Millisecond):
	}
	dm.control(ctlResume)
	next(2)
	waitState(t, dm, "in sync")
	dm.control(ctlSyncNow)
	next(3)
	dm.control(ctlPause)
	waitState(t, dm, statePaused)
	dm.stopping <- struct{}{}
	next(4)
	if err := <-done; !errors.Is(err, endLive) {
		t.Errorf("live ended with %v", err)
	}
}

func TestPauseInQueueStopsNextWork(t *testing.T) {
	dm := pauseDaemon(t)
	dm.control(ctlPause) // nothing is running yet
	if !dm.interruptible(context.Background(), func(ctx context.Context) {
		if ctx.Err() == nil {
			t.Error("work went ahead with a pause waiting")
		}
	}) {
		t.Error("not reported as interrupted")
	}
	done := make(chan error, 1)
	go func() { done <- dm.waitPaused(context.Background(), time.After(time.Millisecond)) }()
	waitState(t, dm, statePaused)
	dm.control(ctlResume)
	if err := <-done; err != nil || dm.paused {
		t.Errorf("after resuming: %v, paused %v", err, dm.paused)
	}
	if dm.interruptible(context.Background(), func(ctx context.Context) {}) {
		t.Error("still interrupted after resuming")
	}
}
