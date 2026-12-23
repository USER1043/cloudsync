package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/godbus/dbus/v5"
)

// canShow: a click on a notification can open things here.
const canShow = true

// showFiles opens the folder of paths with them selected, in the desktop's
// file manager. token lets its window come to the front.
func showFiles(paths []string, token string) error {
	uris := make([]string, len(paths))
	for i, p := range paths {
		uris[i] = (&url.URL{Scheme: "file", Path: p}).String()
	}
	conn, err := dbus.ConnectSessionBus()
	if err == nil {
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second) // it may have to start
		defer cancel()
		err = conn.Object("org.freedesktop.FileManager1", "/org/freedesktop/FileManager1").
			CallWithContext(ctx, "org.freedesktop.FileManager1.ShowItems", 0, uris, token).Err
		if err == nil {
			return nil
		}
	}
	// A desktop without that service still opens the folder.
	return openPath(filepath.Dir(paths[0]), token)
}

// openPath opens a file or folder in its usual program. The program gets a
// systemd scope of its own: as a child of CloudSync's service it would be
// closed, with whatever is unsaved in it, when CloudSync stops.
func openPath(path, token string) error {
	args := []string{"xdg-open", path}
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

// showLog saves the end of the sync's journal as a text file and opens it.
func showLog(token string) error {
	p, err := place()
	if err != nil {
		return err
	}
	svc, err := newService(p)
	if err != nil {
		return err
	}
	path, err := svc.(*systemdUser).saveLog()
	if err != nil {
		return fmt.Errorf("saving the log: %w", err)
	}
	return openPath(path, token)
}
