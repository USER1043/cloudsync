package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
)

// trayStartsSync: the Startup entry runs the tray, which starts the sync.
const trayStartsSync = true

func (s *startupEntry) ask(what string) error { return setEvent(controlEventName(s.p, what)) }

func (s *startupEntry) canRegister() bool {
	_, err := os.Stat(backgroundExe(s.p))
	return err == nil
}

func (s *startupEntry) setLogin(on bool) error {
	if on {
		return s.register()
	}
	return s.unregister()
}

func (s *startupEntry) logFile() string { return filepath.Join(s.p.stateDir, logFileName) }

func (s *startupEntry) canOpenLog() bool {
	_, err := os.Stat(s.logFile())
	return err == nil
}

func (s *startupEntry) openLog() error { return s.open(s.logFile()) }

func (s *startupEntry) open(path string) error { return exec.Command("explorer.exe", path).Start() }

func (s *startupEntry) watchExit(ctx context.Context, exit func()) {
	watchEvent(ctx, controlEventName(s.p, "trayexit"), true, exit)
}
