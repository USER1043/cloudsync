package main

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/godbus/dbus/v5"
)

// canShow: a click on a notification can open things here.
const canShow = true

// hasButtons: notifications have buttons, so a choice can be made on one.
const hasButtons = true

func canAsk() bool { return true }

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

// openPath opens a file, folder or web address in its usual program.
func openPath(path, token string) error { return launchApp(token, "xdg-open", path) }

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
