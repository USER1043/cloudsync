package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/godbus/dbus/v5"
)

// trayStartsSync: systemd starts the sync at login by itself, so it runs
// even on a desktop that shows no tray icons.
const trayStartsSync = false

// The tray asks `run` for things over the session bus, which only the
// owner's own programs can reach.
const (
	controlPath  = dbus.ObjectPath("/io/github/user1043/CloudSync")
	controlIface = "io.github.user1043.CloudSync"
)

// controlName is p's name on the session bus; a scratch config has its own.
func controlName(p placement) string {
	return controlIface + "." + strings.ReplaceAll(p.name, "-", "_")
}

var controlOps = map[string]ctlOp{"syncnow": ctlSyncNow, "pause": ctlPause, "resume": ctlResume}

type controlMethods struct{ send func(ctlOp) }

// Ask is called by the tray with a key of controlOps.
func (m controlMethods) Ask(what string) *dbus.Error {
	op, ok := controlOps[what]
	if !ok {
		return dbus.MakeFailedError(fmt.Errorf("unknown request %q", what))
	}
	m.send(op)
	return nil
}

// watchControl turns the tray's requests into ops for the live loop. Without
// a session bus there is no tray either.
func watchControl(ctx context.Context, p placement, send func(ctlOp)) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return
	}
	context.AfterFunc(ctx, func() { conn.Close() })
	if err := conn.Export(controlMethods{send}, controlPath, controlIface); err != nil {
		return
	}
	conn.RequestName(controlName(p), dbus.NameFlagDoNotQueue)
}

func (s *systemdUser) ask(what string) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Object(controlName(s.p), controlPath).Call(controlIface+".Ask", dbus.FlagNoAutoStart, what).Err
}

func (s *systemdUser) launchRun() error {
	// A unit that stopped because it needed the owner is "failed"; clear
	// that so it starts like new.
	_ = s.systemctl("reset-failed", s.unit)
	return s.systemctl("start", s.unit)
}

func (s *systemdUser) haltRun() error { return s.systemctl("stop", s.unit) }

func (s *systemdUser) canRegister() bool { return s.installed() }

// setLogin keeps the unit files, which "Start sync" needs either way.
func (s *systemdUser) setLogin(on bool) error {
	if on {
		return s.systemctl("enable", s.unit, s.trayUnit)
	}
	return s.systemctl("disable", s.unit, s.trayUnit)
}

func (s *systemdUser) canOpenLog() bool { return true }

// openLog saves the end of the sync's journal as a text file and opens it.
func (s *systemdUser) openLog() error {
	out, err := exec.Command("journalctl", "--user", "-u", s.unit, "-n", "3000", "--no-pager", "-o", "cat").Output()
	if err != nil {
		return fmt.Errorf("reading the journal: %w", err)
	}
	path := filepath.Join(s.p.stateDir, "log.txt")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		return err
	}
	return s.open(path)
}

func (s *systemdUser) open(path string) error {
	cmd := exec.Command("xdg-open", path)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// watchExit isn't needed: systemd stops the tray with SIGTERM.
func (s *systemdUser) watchExit(context.Context, func()) {}
