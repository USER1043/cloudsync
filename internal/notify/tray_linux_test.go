package notify

import (
	"bufio"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// privateBus starts a message bus of its own, so tests never touch the
// desktop's.
func privateBus(t *testing.T) func() *dbus.Conn {
	t.Helper()
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("no dbus-daemon here: %v", err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return func() *dbus.Conn {
		conn, err := dbus.Connect(strings.TrimSpace(addr))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
}

// panel stands in for the desktop's panel.
type panel struct{ items chan string }

func (p panel) RegisterStatusNotifierItem(name string) *dbus.Error {
	p.items <- name
	return nil
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func TestTrayItem(t *testing.T) {
	connect := privateBus(t)
	var paused atomic.Bool
	clicked := make(chan string, 8)
	c := Controls{
		Snapshot: func() Snapshot {
			return Snapshot{Status: "CloudSync: in sync", Running: true, Paused: paused.Load(), Phase: PhaseWaiting,
				Folders:      []Folder{{Name: "My_Files", Available: true}},
				StartAtLogin: true, CanChangeLogin: true}
		},
		OpenWindow: func(token string) { clicked <- "window " + token },
		SyncNow:    func() { clicked <- "sync now" },
		Pause:      func() { clicked <- "pause" }, Resume: func() { clicked <- "resume" },
		OpenLog:         func() { clicked <- "log" },
		SetStartAtLogin: func(on bool) { clicked <- map[bool]string{true: "login on", false: "login off"}[on] },
	}
	item, err := newTrayItem(connect(), c) // before there is a panel, as may happen at login
	if err != nil {
		t.Fatal(err)
	}

	desk := connect()
	p := panel{items: make(chan string, 4)}
	desk.Export(p, watcherPath, watcherName)
	if _, err := desk.RequestName(watcherName, 0); err != nil {
		t.Fatal(err)
	}
	name := receive(t, p.items, "the icon to register once the panel appeared")
	icon, menu := desk.Object(name, sniPath), desk.Object(name, menuPath)

	pixels := func() []pixmap {
		v, err := icon.GetProperty(sniIface + ".IconPixmap")
		if err != nil {
			t.Fatal(err)
		}
		var out []pixmap
		if err := dbus.Store([]any{v.Value()}, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := pixels()
	if len(before) != len(iconSizes) || len(before[0].Data) != 16*16*4 {
		t.Fatalf("%d icons, first %d bytes", len(before), len(before[0].Data))
	}

	layout := func() (uint32, []menuLayout) {
		var rev uint32
		var root menuLayout
		if err := menu.Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{}).Store(&rev, &root); err != nil {
			t.Fatal(err)
		}
		var items []menuLayout
		for _, ch := range root.Children {
			var it menuLayout
			if err := dbus.Store([]any{ch.Value()}, &it); err != nil {
				t.Fatal(err)
			}
			items = append(items, it)
		}
		return rev, items
	}
	id := func(items []menuLayout, label string) int32 {
		i := slices.IndexFunc(items, func(it menuLayout) bool { return it.Props["label"].Value() == label })
		if i < 0 {
			t.Fatalf("no menu item %q in %+v", label, items)
		}
		return items[i].ID
	}
	click := func(id int32) {
		if err := menu.Call(menuIface+".Event", 0, id, "clicked", dbus.MakeVariant(int32(0)), uint32(0)).Err; err != nil {
			t.Fatal(err)
		}
	}

	icon.Call(sniIface+".ProvideXdgActivationToken", 0, "tok")
	icon.Call(sniIface+".Activate", 0, int32(1), int32(1))
	if got := receive(t, clicked, "a left click"); got != "window tok" {
		t.Errorf("a left click did %q, want %q", got, "window tok")
	}

	rev, items := layout()
	if items[0].Props["enabled"].Value() != false || items[1].Props["type"].Value() != "separator" {
		t.Errorf("menu starts with %+v", items[:2])
	}
	for label, want := range map[string]string{"Sync now": "sync now", "Pause syncing": "pause", "Start at login": "login off"} {
		click(id(items, label))
		if got := receive(t, clicked, want); got != want {
			t.Errorf("clicking %q did %q, want %q", label, got, want)
		}
	}
	click(id(items, "Open log (no log yet)")) // greyed out: does nothing
	click(12345)

	// A change of state changes the icon and tooltip, and the panel is told.
	signals := make(chan *dbus.Signal, 16)
	desk.Signal(signals)
	desk.AddMatchSignal(dbus.WithMatchInterface(sniIface))
	desk.AddMatchSignal(dbus.WithMatchInterface(menuIface))
	paused.Store(true)
	item.setState(StatePaused, "CloudSync: paused by you")
	var got []string
	for range 3 {
		s := receive(t, signals, "a signal")
		got = append(got, s.Name[strings.LastIndex(s.Name, ".")+1:])
	}
	if want := []string{"NewIcon", "NewToolTip", "LayoutUpdated"}; !slices.Equal(got, want) {
		t.Errorf("signals %q, want %q", got, want)
	}
	if slices.Equal(pixels()[0].Data, before[0].Data) {
		t.Error("the icon looks the same when paused")
	}
	rev2, items := layout()
	if rev2 <= rev {
		t.Errorf("menu revision went from %d to %d", rev, rev2)
	}
	click(id(items, "Resume syncing"))
	if got := receive(t, clicked, "resume"); got != "resume" {
		t.Errorf("clicking Resume did %q", got)
	}

	// Every state shows its own icon, also one shown before (ISSUES.md #32).
	for _, st := range []State{StateOK, StateBusy, StateOK, StateAttention, StateBusy, StateOK} {
		item.setState(st, "CloudSync")
		if !slices.Equal(pixels()[0].Data, pixmaps(st)[0].Data) {
			t.Errorf("state %d shows the wrong icon", st)
		}
	}

	// A panel that restarts gets the icon again.
	desk.ReleaseName(watcherName)
	desk.RequestName(watcherName, 0)
	if again := receive(t, p.items, "the icon to register again"); again != name {
		t.Errorf("registered as %q, then %q", name, again)
	}
	if len(clicked) != 0 {
		t.Errorf("unexpected clicks: %q", <-clicked)
	}
}
