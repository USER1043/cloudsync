package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func exeName() string { return "cloudsync" }

// defaultExe is where `cloudsync start` installs the program: ~/.local/bin,
// which is on the PATH of most Linux desktops.
func defaultExe() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", exeName()), nil
}

func programFiles(p placement) []string { return []string{p.exe} }

func writeProgram(p placement, self string) error { return copyFile(self, p.exe, 0o755) }

// systemdUser runs `cloudsync run` as a systemd user service tied to the
// graphical session: it starts once the desktop is up (so the keyring and
// notifications are there) and stops at logout or shutdown, when systemd
// sends SIGTERM and waits for the last uploads. The tray icon is a second
// service, so the sync doesn't depend on it.
type systemdUser struct {
	p        placement
	unit     string // the sync, e.g. "cloudsync.service"
	trayUnit string // the tray icon, e.g. "cloudsync-tray.service"
	dir      string // where the unit files are
}

func newService(p placement) (service, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &systemdUser{p: p, unit: p.name + ".service", trayUnit: p.name + "-tray.service",
		dir: filepath.Join(dir, "systemd", "user")}, nil
}

// unitFile is the sync's service definition. TimeoutStopSec stays inside Fedora's
// 1 min for the whole user session; the flush gives up after 40 s.
func unitFile(p placement) string {
	return unitText(p, "CloudSync: keeps folders in sync with Google Drive", "run", fmt.Sprintf(`Restart=on-failure
RestartSec=30
# Stopped for something only you can fix (sign-in, Drive folder): don't loop.
RestartPreventExitStatus=%d
TimeoutStopSec=45
`, exitNeedsOwner))
}

// trayUnitFile is the tray icon's service definition. Exit in its menu ends
// it for good until the next login or `cloudsync start`.
func trayUnitFile(p placement) string {
	return unitText(p, "CloudSync tray icon", "tray", `Restart=on-failure
RestartSec=30
# Leave programs opened from the menu running.
KillMode=process
`)
}

func unitText(p placement, description, command, options string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `[Unit]
Description=%s
Documentation=https://github.com/USER1043/cloudsync
PartOf=graphical-session.target
After=graphical-session.target

[Service]
ExecStart=%s %s
`, description, systemdQuote(p.exe), command)
	keys := make([]string, 0, len(p.env))
	for k := range p.env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "Environment=%s\n", systemdQuote(k+"="+p.env[k]))
	}
	b.WriteString(options)
	b.WriteString(`
[Install]
WantedBy=graphical-session.target
`)
	return b.String()
}

// systemdQuote quotes a word for a unit file, where "%" and "\" are
// special too.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}

func (s *systemdUser) systemctl(args ...string) error {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(out.String()); msg != "" {
			return fmt.Errorf("systemctl --user %s: %s", strings.Join(args, " "), msg)
		}
		return fmt.Errorf("systemctl --user %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// installed reports whether the sync's unit file is there, whether or not it
// starts at login.
func (s *systemdUser) installed() bool {
	_, err := os.Stat(filepath.Join(s.dir, s.unit))
	return err == nil
}

// registered looks for the link `systemctl enable` makes, since the tray
// asks every second.
func (s *systemdUser) registered() bool {
	_, err := os.Lstat(filepath.Join(s.dir, "graphical-session.target.wants", s.unit))
	return err == nil
}

// writeUnits writes the unit files that are missing or out of date.
func (s *systemdUser) writeUnits() error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	changed := false
	for name, text := range map[string]string{s.unit: unitFile(s.p), s.trayUnit: trayUnitFile(s.p)} {
		path := filepath.Join(s.dir, name)
		if old, err := os.ReadFile(path); err == nil && string(old) == text {
			continue
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return s.systemctl("daemon-reload")
}

func (s *systemdUser) register() error {
	if err := s.writeUnits(); err != nil {
		return err
	}
	return s.setLogin(true)
}

func (s *systemdUser) unregister() error {
	if err := s.setLogin(false); err != nil {
		return err
	}
	for _, name := range []string{s.unit, s.trayUnit} {
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return s.systemctl("daemon-reload")
}

// launch starts the sync and the tray icon; either is left alone if it
// already runs. The sync works without the icon, so a failure there is no
// reason to report that CloudSync didn't start.
func (s *systemdUser) launch() error {
	if err := s.writeUnits(); err != nil {
		return err
	}
	_ = s.systemctl("reset-failed", s.trayUnit)
	_ = s.systemctl("start", s.trayUnit)
	return s.launchRun()
}

// halt stops the tray and the sync; systemctl waits until they have exited,
// flush and all.
func (s *systemdUser) halt() error {
	if !s.installed() {
		return nil
	}
	if _, err := os.Stat(filepath.Join(s.dir, s.trayUnit)); err == nil {
		if err := s.systemctl("stop", s.trayUnit); err != nil {
			return err
		}
	}
	return s.haltRun()
}

func (s *systemdUser) logHint() string { return "journalctl --user -u " + s.unit }

// refresh adds the tray to a setup from before it existed, and brings the
// unit files up to date.
func (s *systemdUser) refresh() error {
	if !s.installed() {
		return nil
	}
	if err := s.writeUnits(); err != nil {
		return err
	}
	if s.registered() {
		return s.setLogin(true)
	}
	return nil
}

// trayOwnsNotices is false: run shows the notifications itself, so they
// also work on a desktop without tray icons.
const trayOwnsNotices = false

const (
	hasTray  = true
	trayHint = "in the system tray, next to the clock"
)

// watchStopRequests isn't needed on Linux: systemd stops `run` with
// SIGTERM.
func watchStopRequests(context.Context, placement, func()) {}
