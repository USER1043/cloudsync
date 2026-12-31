package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/USER1043/cloudsync/internal/notify"
)

// ctlOp is something the tray asks the running sync to do.
type ctlOp int

const (
	ctlSyncNow ctlOp = iota + 1 // run a pass now
	ctlPause                    // stop watching and uploading until resumed
	ctlResume
)

const (
	// statePaused is runStatus.State while the owner has paused syncing.
	statePaused = "paused by you"
	// stateWaiting is when a change has been seen and its upload is about to
	// start, once the folder has been quiet a moment.
	stateWaiting = "changes waiting to upload"
)

// phaseOf says what the sync is up to, in the terms the tray menu needs to
// decide what can be clicked.
func phaseOf(st runStatus, running bool) notify.Phase {
	if !running {
		return notify.PhaseOff
	}
	switch st.State {
	case "in sync":
		if len(waiting(st)) > 0 {
			return notify.PhaseWaiting // a pass looks whether it is solved
		}
		return notify.PhaseIdle
	case statePaused:
		return notify.PhaseIdle
	case stateWaiting:
		return notify.PhaseWaiting
	case "uploading", stateFromDrive, "pausing":
		return notify.PhaseWorking
	case "offline", "slowed down by Google", "paused: Drive is full", "waiting for Google Drive", "failing", "retrying files that failed":
		return notify.PhaseTrouble
	case "stopping":
		return notify.PhaseStopping
	}
	return notify.PhaseStarting // "starting", "catching up with Drive", or not known yet
}

// stateFromDrive is runStatus.State while changes made in Drive are fetched.
const stateFromDrive = "getting changes from Drive"

// stateNeedsYou is runStatus.State after the sync stopped for something only
// the owner can fix; the warning under stoppedKey says what.
const (
	stateNeedsYou = "stopped: needs you"
	stoppedKey    = "stopped"
)

const trayLockFile = "tray.lock"

// lockTray takes the lock that marks `cloudsync tray` as running, so a second
// one doesn't add a second icon. ok is false if another holds it.
func lockTray(dir string) (unlock func(), ok bool, err error) {
	lock := flock.New(filepath.Join(dir, trayLockFile))
	ok, err = lock.TryLock()
	if err != nil || !ok {
		return nil, false, err
	}
	return func() { lock.Unlock() }, true, nil
}

// trayIsRunning reports whether a `cloudsync tray` holds its lock.
func trayIsRunning(dir string) bool {
	unlock, ok, err := lockTray(dir)
	if ok {
		unlock()
		return false
	}
	return err == nil
}

// readStatus reads the status file `run` keeps; a missing or unreadable one
// reads as empty.
func readStatus(dir string) runStatus {
	var st runStatus
	if data, err := os.ReadFile(filepath.Join(dir, statusFile)); err == nil {
		json.Unmarshal(data, &st)
	}
	return st
}

// control passes op to the loop that is running. It never waits: a full
// queue means the loop is busy and the owner is clicking impatiently. A pause
// also interrupts the sync in progress.
func (dm *daemon) control(op ctlOp) {
	dm.pauseMu.Lock()
	defer dm.pauseMu.Unlock()
	select {
	case dm.ctl <- op:
	default:
		return
	}
	if op == ctlPause {
		dm.pauseAsked = true
		if dm.interrupt != nil {
			dm.interrupt()
			dm.st.set("pausing", "")
		}
	}
}

// took notes that the loop has taken op from the queue.
func (dm *daemon) took(op ctlOp) {
	if op == ctlPause {
		dm.pauseMu.Lock()
		dm.pauseAsked = false
		dm.pauseMu.Unlock()
	}
}

// interruptible runs work, which a pause cuts short, and reports whether one
// did. A pause that is still in the queue does so right away.
func (dm *daemon) interruptible(ctx context.Context, work func(context.Context)) (interrupted bool) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dm.pauseMu.Lock()
	dm.interrupt = cancel
	if dm.pauseAsked {
		cancel()
	}
	dm.pauseMu.Unlock()
	work(wctx)
	dm.pauseMu.Lock()
	dm.interrupt = nil
	dm.pauseMu.Unlock()
	return wctx.Err() != nil && ctx.Err() == nil
}

// waiting returns the titles of the warnings that need the owner while the
// sync itself works: conflicts, held deletes and files that can't sync.
func waiting(st runStatus) []string {
	var titles []string
	for _, w := range st.Warnings {
		switch kind, _, _ := strings.Cut(w.Key, ":"); kind {
		case "conflict", "renamed", "blocked", "held", "failed", "ask":
			titles = append(titles, w.Title)
		}
	}
	return titles
}

// trayState is the colour the tray icon should have for the status that
// `cloudsync run` last wrote, given whether it is still running.
func trayState(st runStatus, running bool) notify.State {
	if !running {
		if st.State == stateNeedsYou {
			return notify.StateError
		}
		return notify.StateStopped
	}
	switch st.State {
	case "in sync":
		if len(waiting(st)) > 0 {
			return notify.StateAttention
		}
		return notify.StateOK
	case statePaused:
		return notify.StatePaused
	case "failing":
		return notify.StateError
	case "offline", "slowed down by Google", "paused: Drive is full", "waiting for Google Drive", "retrying files that failed":
		return notify.StateAttention
	}
	// starting, catching up with Drive, uploading, stopping
	return notify.StateBusy
}

// statusLine is the tray's one-line status, also its tooltip.
func statusLine(st runStatus, running bool) string {
	var s string
	if w := waiting(st); running && st.State == "in sync" && len(w) > 0 {
		st.Detail = w[0]
		if len(w) > 1 {
			st.Detail += fmt.Sprintf(", and %d more", len(w)-1)
		}
		st.State = "in sync, but needs you"
	}
	switch {
	case running && st.State != "":
		s = "CloudSync: " + st.State
	case running:
		s = "CloudSync: starting"
	case st.State == stateNeedsYou:
		s = "CloudSync: stopped, needs you"
	default:
		s = "CloudSync: not running"
	}
	if st.Detail != "" && (running || st.State == stateNeedsYou) {
		d := strings.Join(strings.Fields(st.Detail), " ")
		if r := []rune(d); len(r) > 70 {
			d = string(r[:69]) + "…"
		}
		s += " (" + d + ")"
	}
	return s
}

// warningDiff compares the warnings in the status file with those the tray
// has already shown (by key, with the time they were raised, which
// `warn` renews each time). It returns the ones to show now and the keys
// whose problem has gone, and updates shown.
func warningDiff(shown map[string]time.Time, now []warning) (fresh []warning, gone []string) {
	current := make(map[string]bool, len(now))
	// Oldest first, so several new ones appear in the order they happened.
	for i := len(now) - 1; i >= 0; i-- {
		w := now[i]
		current[w.Key] = true
		if at, ok := shown[w.Key]; !ok || !at.Equal(w.At) {
			shown[w.Key] = w.At
			fresh = append(fresh, w)
		}
	}
	for key := range shown {
		if !current[key] {
			delete(shown, key)
			gone = append(gone, key)
		}
	}
	return fresh, gone
}

// message turns a recorded warning back into a notification.
func (w warning) message() notify.Message {
	return notify.Message{Key: w.Key, Title: w.Title, Body: w.Body, Critical: w.Critical}
}

func (op ctlOp) String() string {
	switch op {
	case ctlSyncNow:
		return "sync now"
	case ctlPause:
		return "pause"
	case ctlResume:
		return "resume"
	}
	return fmt.Sprintf("ctlOp(%d)", int(op))
}
