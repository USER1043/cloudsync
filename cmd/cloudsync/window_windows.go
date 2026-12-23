package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/gofrs/flock"
	"golang.org/x/sys/windows"

	"github.com/USER1043/cloudsync/internal/window"
)

const windowLockFile = "window.lock"

// canWindow reports whether a click on the icon can open the window.
func canWindow() bool { return window.Available() }

// openWindow opens the CloudSync window, or brings it to the front.
func openWindow(string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "window") // a scratch config is in the environment
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func activationToken() string { return "" }

func windowLock(p placement) *flock.Flock {
	return flock.New(filepath.Join(p.stateDir, windowLockFile))
}

// onlyWindow takes the lock that marks the window as open, until ctx ends. If another window has it, that one is brought to the front
// instead. `stop` and `update` close the window through quit.
func onlyWindow(ctx context.Context, p placement, _ string, present chan<- string, quit func()) (first bool, err error) {
	if err := os.MkdirAll(p.stateDir, 0o700); err != nil {
		return false, err
	}
	front := controlEventName(p, "window")
	lock := windowLock(p)
	ok, err := lock.TryLock()
	if err != nil {
		return false, err
	}
	if !ok {
		allowForeground()
		return false, setEvent(front)
	}
	context.AfterFunc(ctx, func() { lock.Unlock() })
	watchEvent(ctx, front, false, func() {
		select {
		case present <- "":
		default:
		}
	})
	watchEvent(ctx, controlEventName(p, "windowexit"), true, quit)
	return true, nil
}

// windowIsOpen reports whether a window holds its lock, and with it the
// program file.
func windowIsOpen(p placement) bool {
	lock := windowLock(p)
	ok, err := lock.TryLock()
	if ok {
		lock.Unlock()
	}
	return err == nil && !ok
}

// allowForeground lets the open window come to the front: Windows allows
// that only to the program the owner just clicked in, which can pass it on.
func allowForeground() {
	const anyProcess = ^uintptr(0)
	windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow").Call(anyProcess & 0xFFFFFFFF)
}
