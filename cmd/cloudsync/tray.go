//go:build windows || linux

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/notify"
)

const (
	trayPoll    = time.Second
	trayLogName = "tray.log"
)

// traySystem is what the tray needs from the system's service: control of
// the sync alone, apart from the tray itself.
type traySystem interface {
	launchRun() error // start the sync, unless it is running
	haltRun() error   // stop it, letting it upload its last changes first
	ask(what string) error

	registered() bool // the sync and the tray start at login
	canRegister() bool
	setLogin(on bool) error

	canOpenLog() bool
	openLog() error
	open(path string) error // show a folder in the file manager

	watchExit(ctx context.Context, exit func()) // `stop` and `update` close the tray
}

// trayApp is `cloudsync tray`: the tray icon and its menu. It is a process
// of its own, so it stays when the sync is stopped and can start it again.
// It reads what the sync is doing from the status file and asks it to do
// things through the traySystem. On Windows it also starts the sync at login
// and shows its warnings as notifications.
type trayApp struct {
	p     placement
	sys   traySystem
	notes *notify.Notifier
	cfg   config.Config
	log   func(format string, args ...any)

	exit     chan struct{}
	exitOnce sync.Once

	shown map[string]time.Time // warnings already shown, by key
}

func runTray(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("tray", flag.ContinueOnError)
	cfgFile := fl.String("config", "", "use this config file")
	stateDir := fl.String("state-dir", "", "use this state folder")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fl.Arg(0))
	}
	if *cfgFile != "" {
		os.Setenv("CLOUDSYNC_CONFIG", *cfgFile)
	}
	if *stateDir != "" {
		os.Setenv("CLOUDSYNC_STATE_DIR", *stateDir)
	}
	p, err := place()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.stateDir, 0o700); err != nil {
		return err
	}
	unlock, ok, err := lockTray(p.stateDir)
	if err != nil {
		return err
	}
	if !ok {
		return nil // already showing its icon
	}
	defer unlock()

	svc, err := newService(p)
	if err != nil {
		return err
	}
	t := &trayApp{p: p, sys: svc.(traySystem), exit: make(chan struct{}), shown: map[string]time.Time{}}
	t.log = func(format string, args ...any) {
		f, err := os.OpenFile(filepath.Join(p.stateDir, trayLogName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format("2006-01-02 15:04:05")}, args...)...)
	}
	if e, err := loadEnv(); err == nil {
		t.cfg = e.cfg
	}

	if t.notes, err = notify.New(); err != nil {
		t.log("Couldn't add the tray icon: %v", err)
		return fmt.Errorf("adding the CloudSync tray icon: %w", err)
	}
	defer t.notes.Close()
	if err := t.notes.SetControls(t.controls()); err != nil {
		t.log("Couldn't add the tray icon: %v", err)
		return err
	}
	t.log("Tray started (%s).", buildVersion())

	t.sys.watchExit(ctx, t.close)
	if !trayOwnsNotices {
		// Why an earlier sync stopped was shown then.
		warningDiff(t.shown, readStatus(p.stateDir).Warnings)
	}
	if trayStartsSync {
		t.startSync()
	}
	t.poll()

	tick := time.NewTicker(trayPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.exit:
			t.log("Tray exited.")
			return nil
		case <-tick.C:
			t.poll()
		}
	}
}

func (t *trayApp) close() { t.exitOnce.Do(func() { close(t.exit) }) }

// startSync starts the sync if it isn't running.
func (t *trayApp) startSync() {
	if err := t.sys.launchRun(); err != nil {
		t.log("Couldn't start the sync: %v", err)
	}
}

// poll shows the sync's state in the icon, and its new warnings as
// notifications.
func (t *trayApp) poll() {
	st, running := readStatus(t.p.stateDir), runIsRunning(t.p.stateDir)
	t.notes.SetState(trayState(st, running), statusLine(st, running))
	if !trayOwnsNotices {
		// The sync shows its own, except the one that says why it stopped:
		// a click on it needs a process that is still there.
		var stopped []warning
		if !running && st.State == stateNeedsYou {
			stopped = slices.DeleteFunc(st.Warnings, func(w warning) bool { return w.Key != stoppedKey })
		}
		t.showWarnings(stopped)
		return
	}

	// A status file left by a sync that has since exited holds old warnings,
	// except the one that says why it stopped.
	warnings := st.Warnings
	if !running && st.State != stateNeedsYou {
		warnings = nil
	}
	t.showWarnings(warnings)
}

// showWarnings shows the warnings that are new since the last call, and takes
// down those that are gone.
func (t *trayApp) showWarnings(warnings []warning) {
	fresh, gone := warningDiff(t.shown, warnings)
	for _, key := range gone {
		t.notes.Clear(key)
	}
	for _, w := range fresh {
		m := w.message()
		if canShow && w.Key == stoppedKey {
			m.Action = openLogLabel
			m.Open = func(token string) {
				if err := showLog(token); err != nil {
					t.log("Couldn't open the log: %v", err)
				}
			}
		}
		if _, err := t.notes.Send(m); err != nil {
			t.log("Couldn't show a notification: %v", err)
		}
	}
}

// snapshot is what the menu shows when it opens.
func (t *trayApp) snapshot() notify.Snapshot {
	st, running := readStatus(t.p.stateDir), runIsRunning(t.p.stateDir)
	s := notify.Snapshot{
		Status:       statusLine(st, running),
		Running:      running,
		Paused:       running && st.State == statePaused,
		Phase:        phaseOf(st, running),
		StartAtLogin: t.sys.registered(), CanChangeLogin: t.sys.canRegister(),
		CanOpenLogFile: t.sys.canOpenLog(),
	}
	for _, root := range t.cfg.Roots {
		f := notify.Folder{Name: root.Name}
		if dir, err := root.LocalPath(); err == nil {
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				f.Available = true
			}
		}
		s.Folders = append(s.Folders, f)
	}
	return s
}

func (t *trayApp) controls() notify.Controls {
	ask := func(what string) func() {
		return func() {
			if err := t.sys.ask(what); err != nil {
				t.log("Couldn't ask the sync to %s: %v", what, err)
			}
		}
	}
	var open func(string)
	if canWindow() {
		open = func(token string) {
			if err := openWindow(token); err != nil {
				t.log("Couldn't open the window: %v", err)
			}
		}
	}
	return notify.Controls{
		Snapshot:   t.snapshot,
		OpenWindow: open,
		SyncNow:    ask("syncnow"),
		Pause:      ask("pause"),
		Resume:     ask("resume"),
		StartSync: func() {
			t.startSync()
		},
		StopSync: func() {
			if err := t.sys.haltRun(); err != nil {
				t.log("Couldn't stop the sync: %v", err)
			}
		},
		OpenFolder: func(i int) {
			if i < 0 || i >= len(t.cfg.Roots) {
				return
			}
			if dir, err := t.cfg.Roots[i].LocalPath(); err == nil {
				if err := t.sys.open(dir); err != nil {
					t.log("Couldn't open %s: %v", dir, err)
				}
			}
		},
		OpenLog: func() {
			if err := t.sys.openLog(); err != nil {
				t.log("Couldn't open the log: %v", err)
			}
		},
		SetStartAtLogin: func(on bool) {
			if err := t.sys.setLogin(on); err != nil {
				t.log("Couldn't change start at login: %v", err)
			}
		},
		Exit: func() {
			// Let the sync upload its last changes before the icon goes.
			if err := t.sys.haltRun(); err != nil {
				t.log("Couldn't stop the sync: %v", err)
			}
			deadline := time.Now().Add(flushTimeout + 20*time.Second)
			for runIsRunning(t.p.stateDir) && time.Now().Before(deadline) {
				time.Sleep(250 * time.Millisecond)
			}
			t.close()
		},
	}
}
