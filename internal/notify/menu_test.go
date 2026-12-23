package notify

import (
	"encoding/binary"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fullControls() Controls {
	nop := func() {}
	return Controls{
		Snapshot: func() Snapshot { return Snapshot{} },
		SyncNow:  nop, Pause: nop, Resume: nop, StartSync: nop, StopSync: nop,
		OpenFolder: func(int) {}, OpenLog: nop, SetStartAtLogin: func(bool) {}, Exit: nop,
	}
}

func labels(m []menuItem) []string {
	var out []string
	for _, it := range m {
		if it.separator {
			out = append(out, "-")
		} else {
			out = append(out, it.label)
		}
	}
	return out
}

func find(m []menuItem, label string) (menuItem, bool) {
	for _, it := range m {
		if it.label == label {
			return it, true
		}
	}
	return menuItem{}, false
}

func TestBuildMenuRunning(t *testing.T) {
	s := Snapshot{Status: "CloudSync: in sync", Running: true, Phase: PhaseWaiting,
		Folders:      []Folder{{Name: "MyFiles", Available: true}},
		StartAtLogin: true, CanChangeLogin: true, CanOpenLogFile: true}
	m := buildMenu(fullControls(), s)
	want := []string{"CloudSync: in sync", "-", "Sync now", "Pause syncing", "Stop sync", "-",
		"Open folder", "Open log", "Start at login", "-", "Exit"}
	if got := labels(m); !slices.Equal(got, want) {
		t.Errorf("menu = %q\nwant   %q", got, want)
	}
	if it, _ := find(m, "CloudSync: in sync"); !it.disabled {
		t.Error("the status line should be greyed")
	}
	if it, _ := find(m, "Start at login"); !it.checked || it.disabled {
		t.Errorf("Start at login = %+v", it)
	}
}

// TestMenuEnabling checks, for each thing the sync can be doing, which of the
// action items can be clicked, and that a greyed one says why.
func TestMenuEnabling(t *testing.T) {
	type enabled struct{ syncNow, pause, stop, start, resume bool }
	for _, tc := range []struct {
		name string
		s    Snapshot
		want enabled
	}{
		{"not running", Snapshot{Phase: PhaseOff}, enabled{start: true}},
		{"starting up", Snapshot{Running: true, Phase: PhaseStarting}, enabled{pause: true, stop: true}},
		{"all uploaded", Snapshot{Running: true, Phase: PhaseIdle}, enabled{pause: true, stop: true}},
		{"change waiting", Snapshot{Running: true, Phase: PhaseWaiting}, enabled{syncNow: true, pause: true, stop: true}},
		{"uploading", Snapshot{Running: true, Phase: PhaseWorking}, enabled{pause: true, stop: true}},
		{"offline or retrying", Snapshot{Running: true, Phase: PhaseTrouble}, enabled{syncNow: true, pause: true, stop: true}},
		{"stopping", Snapshot{Running: true, Phase: PhaseStopping}, enabled{}},
		{"paused", Snapshot{Running: true, Paused: true, Phase: PhaseIdle}, enabled{syncNow: true, resume: true, stop: true}},
	} {
		m := buildMenu(fullControls(), tc.s)
		check := func(prefix string, want bool) {
			t.Helper()
			var got, found bool
			for _, it := range m {
				if strings.HasPrefix(it.label, prefix) {
					found, got = true, !it.disabled
					if it.disabled && !strings.Contains(it.label, "(") {
						t.Errorf("%s: %q is greyed without saying why", tc.name, it.label)
					}
				}
			}
			if want && !found {
				t.Errorf("%s: no %q item", tc.name, prefix)
			} else if got != want {
				t.Errorf("%s: %q enabled = %v, want %v", tc.name, prefix, got, want)
			}
		}
		check("Sync now", tc.want.syncNow)
		check("Stop sync", tc.want.stop)
		if tc.s.Paused {
			check("Resume syncing", tc.want.resume)
		} else {
			check("Pause syncing", tc.want.pause)
		}
		if !tc.s.Running {
			check("Start sync", tc.want.start)
		}
	}
}

func TestBuildMenuStoppedHasNoStopOrResume(t *testing.T) {
	m := buildMenu(fullControls(), Snapshot{Phase: PhaseOff})
	for _, l := range []string{"Stop sync", "Resume syncing"} {
		if _, ok := find(m, l); ok {
			t.Errorf("a stopped sync still offers %q: %q", l, labels(m))
		}
	}
	if it, ok := find(m, "Start sync"); !ok || it.disabled {
		t.Errorf("Start sync = %+v, %v", it, ok)
	}
}

func TestBuildMenuGreysWhatIsMissing(t *testing.T) {
	m := buildMenu(fullControls(), Snapshot{Running: true, Phase: PhaseIdle,
		Folders: []Folder{{Name: "A", Available: true}, {Name: "B", Available: false}}})
	if it, ok := find(m, "Open folder: A"); !ok || it.disabled {
		t.Errorf("Open folder: A = %+v, %v", it, ok)
	}
	if it, ok := find(m, "Open folder: B (not found)"); !ok || !it.disabled {
		t.Errorf("a missing folder should be greyed: %q", labels(m))
	}
	if it, ok := find(m, "Open log (no log yet)"); !ok || !it.disabled {
		t.Errorf("no log file should grey Open log: %q", labels(m))
	}
	if it, ok := find(m, "Start at login (not installed)"); !ok || !it.disabled {
		t.Errorf("an uninstalled program should grey Start at login: %q", labels(m))
	}
}

func TestBuildMenuMissingCallbacks(t *testing.T) {
	// A tray with only an Exit item has no stray separators.
	m := buildMenu(Controls{Exit: func() {}}, Snapshot{Status: "x"})
	if got, want := labels(m), []string{"x", "-", "Exit"}; !slices.Equal(got, want) {
		t.Errorf("menu = %q, want %q", got, want)
	}
}
func TestChoose(t *testing.T) {
	var syncNow, pause, resume, stop, start, folder, login atomic.Int32
	var gotFolder, gotLogin atomic.Int32
	c := Controls{
		SyncNow: func() { syncNow.Add(1) }, Pause: func() { pause.Add(1) }, Resume: func() { resume.Add(1) },
		StopSync: func() { stop.Add(1) }, StartSync: func() { start.Add(1) },
		OpenFolder: func(i int) { folder.Add(1); gotFolder.Store(int32(i)) },
		SetStartAtLogin: func(on bool) {
			login.Add(1)
			if on {
				gotLogin.Store(1)
			}
		},
	}
	running := Snapshot{Running: true, Folders: []Folder{{Name: "A"}, {Name: "B"}}}
	for _, id := range []int{idSyncNow, idPauseResume, idStartStop, idFolder + 1, idLogin} {
		if !choose(c, running, id) {
			t.Errorf("item %d did nothing", id)
		}
	}
	choose(c, Snapshot{Running: true, Paused: true}, idPauseResume)
	choose(c, Snapshot{}, idStartStop)
	if choose(c, running, idFolder+5) || choose(c, running, 999) {
		t.Error("an unknown item did something")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) &&
		syncNow.Load()+pause.Load()+resume.Load()+stop.Load()+start.Load()+folder.Load()+login.Load() < 7 {
		time.Sleep(5 * time.Millisecond)
	}
	if syncNow.Load() != 1 || pause.Load() != 1 || resume.Load() != 1 || stop.Load() != 1 || start.Load() != 1 {
		t.Errorf("calls: syncNow %d pause %d resume %d stop %d start %d",
			syncNow.Load(), pause.Load(), resume.Load(), stop.Load(), start.Load())
	}
	if folder.Load() != 1 || gotFolder.Load() != 1 {
		t.Errorf("folder calls %d, index %d", folder.Load(), gotFolder.Load())
	}
	if login.Load() != 1 || gotLogin.Load() != 1 {
		t.Errorf("login toggled %d times, on=%d (it was off, so it should turn on)", login.Load(), gotLogin.Load())
	}
}

func TestIconBits(t *testing.T) {
	states := []State{StateOK, StateBusy, StateAttention, StateError, StatePaused, StateStopped}
	for _, size := range []int{16, 24, 32} {
		for _, st := range states {
			b := IconBits(st, size)
			maskRow := (size + 31) / 32 * 4
			if want := 40 + size*size*4 + maskRow*size; len(b) != want {
				t.Fatalf("size %d state %d: %d bytes, want %d", size, st, len(b), want)
			}
			if h := binary.LittleEndian.Uint32(b[8:]); h != uint32(size*2) {
				t.Errorf("size %d state %d: height field %d, want %d (colour plus mask)", size, st, h, size*2)
			}
			alpha := func(x, y int) byte { return b[40+((size-1-y)*size+x)*4+3] }
			if alpha(0, 0) != 0 {
				t.Errorf("size %d state %d: corner alpha %d, want 0", size, st, alpha(0, 0))
			}
			// The symbol is white inside a coloured cloud (or the cloud's
			// outline, for the hollow stopped one): both must be there.
			var white, coloured int
			img := iconImage(st, size)
			for y := 0; y < size; y++ {
				for x := 0; x < size; x++ {
					c := img.NRGBAAt(x, y)
					switch {
					case c.A < 255:
					case c.R == 255 && c.G == 255 && c.B == 255:
						white++
					default:
						coloured++
					}
				}
			}
			if coloured == 0 || (st != StateStopped && white == 0) {
				t.Errorf("size %d state %d: %d white and %d coloured pixels", size, st, white, coloured)
			}
		}
	}
	// Every state looks different.
	seen := map[string]State{}
	for _, st := range states {
		k := string(IconBits(st, 32))
		if other, dup := seen[k]; dup {
			t.Errorf("states %d and %d have the same icon", other, st)
		}
		seen[k] = st
	}
}
