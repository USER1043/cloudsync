package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"

	"github.com/godbus/dbus/v5"

	"github.com/USER1043/cloudsync/internal/window"
)

const windowIface = controlIface + ".Window"

// canWindow reports whether a click on the icon can open the window.
func canWindow() bool { return window.Available() }

// openWindow opens the CloudSync window, or brings it to the front.
func openWindow(token string) error {
	if !window.Available() {
		return errors.New("the window's libraries (WebKitGTK 4.1) aren't installed")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return launchApp(token, exe, "window")
}

// windowIsOpen is for Windows, where an open window holds the program file.
func windowIsOpen(placement) bool { return false }

func activationToken() string { return os.Getenv("XDG_ACTIVATION_TOKEN") }

type windowMethods struct{ present chan<- string }

// Present is called by a second `cloudsync window`.
func (m windowMethods) Present(token string) *dbus.Error {
	select {
	case m.present <- token:
	default:
	}
	return nil
}

// onlyWindow claims the window's name on the session bus, until ctx is done.
// If another window has it, that one is brought to the front instead.
func onlyWindow(ctx context.Context, p placement, token string, present chan<- string, _ func()) (first bool, err error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false, err
	}
	name := controlName(p) + ".Window"
	if err := conn.Export(windowMethods{present}, controlPath, windowIface); err != nil {
		conn.Close()
		return false, err
	}
	reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue)
	if err != nil {
		conn.Close()
		return false, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		defer conn.Close()
		return false, conn.Object(name, controlPath).Call(windowIface+".Present", dbus.FlagNoAutoStart, token).Err
	}
	context.AfterFunc(ctx, func() { conn.Close() })
	return true, nil
}

// decide passes the owner's choice to the running sync.
func (s *systemdUser) decide(kind, root, rel, keep string, seen []fileVersion) error {
	data, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	err = conn.Object(controlName(s.p), controlPath).Call(controlIface+".Decide", dbus.FlagNoAutoStart, kind, root, rel, keep, string(data)).Err
	var de dbus.Error
	if errors.As(err, &de) && len(de.Body) > 0 {
		if msg, ok := de.Body[0].(string); ok {
			return errors.New(msg)
		}
	}
	return err
}

// launchApp starts a program of the desktop. It gets a systemd scope of its
// own: as a child of CloudSync's service it would be closed, with whatever is
// unsaved in it, when CloudSync stops.
func launchApp(token string, args ...string) error {
	if _, err := exec.LookPath("systemd-run"); err == nil {
		args = append([]string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "--"}, args...)
	}
	cmd := exec.Command(args[0], args[1:]...)
	if token != "" {
		cmd.Env = append(os.Environ(), "XDG_ACTIVATION_TOKEN="+token, "DESKTOP_STARTUP_ID="+token)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
