package notify

import "fmt"

// State is how the tray icon looks: its colour and tooltip follow what the
// sync is doing.
type State int

const (
	StateOK        State = iota // in sync
	StateBusy                   // catching up or uploading
	StateAttention              // offline, slowed down, retrying, or files wait for the owner
	StateError                  // failing or needs the owner
	StatePaused                 // paused by the owner
	StateStopped                // sync isn't running
)

// Phase is what a running sync is doing, which decides what the menu offers.
type Phase int

const (
	PhaseOff      Phase = iota // not running
	PhaseStarting              // starting, or catching up with Drive
	PhaseIdle                  // everything is uploaded; nothing to do
	PhaseWaiting               // a change was seen and its upload starts in a moment, or a problem may be solved by now
	PhaseWorking               // uploading
	PhaseTrouble               // offline, failing or retrying: waiting to try again
	PhaseStopping              // uploading the last changes before it exits
)

// Folder is a synced folder, for "Open folder".
type Folder struct {
	Name      string
	Available bool // the folder exists on this computer
}

// Snapshot is what the tray menu shows and acts on, taken each time the
// menu opens.
type Snapshot struct {
	Status  string // greyed first line, e.g. "CloudSync: in sync"
	Running bool   // the sync process is running
	Paused  bool   // ... and paused by the owner
	Phase   Phase

	Folders []Folder

	StartAtLogin   bool
	CanChangeLogin bool // false if the installed program can't be found
	CanOpenLogFile bool // false if there is no log yet
}

// Controls are what the menu items do. Each runs on its own goroutine, so it
// may take a while. A nil callback leaves its item out of the menu.
type Controls struct {
	Snapshot func() Snapshot

	OpenWindow      func(token string) // also a left click on the icon (Linux)
	SyncNow         func()
	Pause, Resume   func()
	StartSync       func()
	StopSync        func()
	OpenFolder      func(i int)
	OpenLog         func()
	SetStartAtLogin func(on bool)
	Exit            func()
}

// Menu item ids. Folder i is idFolder+i. They start above 0, which the
// system uses for "nothing chosen".
const (
	idStatus = iota + 1
	idSyncNow
	idPauseResume
	idStartStop
	idLog
	idLogin
	idExit
	idWindow
	idFolder = 100
)

type menuItem struct {
	id        int
	label     string
	disabled  bool
	checked   bool
	separator bool
}

var sep = menuItem{separator: true}

// buildMenu lists the menu for s.
func buildMenu(c Controls, s Snapshot) []menuItem {
	var m []menuItem
	m = append(m, menuItem{id: idStatus, label: s.Status, disabled: true}, sep)

	if c.OpenWindow != nil {
		m = append(m, menuItem{id: idWindow, label: "Open CloudSync"}, sep)
	}
	// An item that can't be used says why, so a greyed item isn't a puzzle.
	item := func(id int, label, why string) menuItem {
		if why == "" {
			return menuItem{id: id, label: label}
		}
		return menuItem{id: id, label: label + " (" + why + ")", disabled: true}
	}

	if c.SyncNow != nil {
		// Only when there is something to do now: changes about to upload, a
		// retry that is waiting out its delay, or one pass while paused.
		why := ""
		switch {
		case !s.Running:
			why = "not running"
		case s.Paused:
		case s.Phase == PhaseIdle:
			why = "already up to date"
		case s.Phase == PhaseWorking:
			why = "syncing now"
		case s.Phase == PhaseStarting:
			why = "starting up"
		case s.Phase == PhaseStopping:
			why = "stopping"
		}
		m = append(m, item(idSyncNow, "Sync now", why))
	}
	switch {
	case s.Paused && c.Resume != nil:
		m = append(m, menuItem{id: idPauseResume, label: "Resume syncing"})
	case !s.Paused && c.Pause != nil:
		why := ""
		switch {
		case !s.Running:
			why = "not running"
		case s.Phase == PhaseStopping:
			why = "stopping"
		}
		m = append(m, item(idPauseResume, "Pause syncing", why))
	}
	switch {
	case s.Running && c.StopSync != nil:
		why := ""
		if s.Phase == PhaseStopping {
			why = "stopping"
		}
		m = append(m, item(idStartStop, "Stop sync", why))
	case !s.Running && c.StartSync != nil:
		m = append(m, menuItem{id: idStartStop, label: "Start sync"})
	}
	m = append(m, sep)

	if c.OpenFolder != nil {
		for i, f := range s.Folders {
			label := "Open folder"
			if len(s.Folders) > 1 {
				label = fmt.Sprintf("Open folder: %s", f.Name)
			}
			why := ""
			if !f.Available {
				why = "not found"
			}
			m = append(m, item(idFolder+i, label, why))
		}
	}
	if c.OpenLog != nil {
		why := ""
		if !s.CanOpenLogFile {
			why = "no log yet"
		}
		m = append(m, item(idLog, "Open log", why))
	}
	if c.SetStartAtLogin != nil {
		why := ""
		if !s.CanChangeLogin {
			why = "not installed"
		}
		it := item(idLogin, "Start at login", why)
		it.checked = s.StartAtLogin
		m = append(m, it)
	}
	m = append(m, sep)
	if c.Exit != nil {
		m = append(m, menuItem{id: idExit, label: "Exit"})
	}
	return tidy(m)
}

// tidy drops separators that open or close the menu or repeat.
func tidy(m []menuItem) []menuItem {
	var out []menuItem
	for _, it := range m {
		if it.separator && (len(out) == 0 || out[len(out)-1].separator) {
			continue
		}
		out = append(out, it)
	}
	if n := len(out); n > 0 && out[n-1].separator {
		out = out[:n-1]
	}
	return out
}

// choose runs what the item with this id does, and reports whether there
// was one. The callback runs on its own goroutine: the menu belongs to the
// window's message loop, which must not wait for a flush or a restart.
func choose(c Controls, s Snapshot, id int) bool {
	run := func(f func()) bool {
		if f == nil {
			return false
		}
		go f()
		return true
	}
	switch {
	case id == idWindow && c.OpenWindow != nil:
		return run(func() { c.OpenWindow("") })
	case id == idSyncNow:
		return run(c.SyncNow)
	case id == idPauseResume:
		if s.Paused {
			return run(c.Resume)
		}
		return run(c.Pause)
	case id == idStartStop:
		if s.Running {
			return run(c.StopSync)
		}
		return run(c.StartSync)
	case id == idLog:
		return run(c.OpenLog)
	case id == idLogin:
		if c.SetStartAtLogin == nil {
			return false
		}
		on := !s.StartAtLogin
		return run(func() { c.SetStartAtLogin(on) })
	case id == idExit:
		return run(c.Exit)
	case id >= idFolder && id-idFolder < len(s.Folders):
		if c.OpenFolder == nil {
			return false
		}
		i := id - idFolder
		return run(func() { c.OpenFolder(i) })
	}
	return false
}
