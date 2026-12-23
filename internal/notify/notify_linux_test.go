package notify

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type posted struct {
	id      uint32
	actions []string
	hints   map[string]dbus.Variant
}

// noteServer stands in for the desktop's notification service.
type noteServer struct {
	last   *atomic.Uint32
	posted chan posted
	closed chan uint32
}

func (s noteServer) Notify(_ string, replaces uint32, _, _, _ string, actions []string, hints map[string]dbus.Variant, _ int32) (uint32, *dbus.Error) {
	id := replaces
	if id == 0 {
		id = s.last.Add(1)
	}
	s.posted <- posted{id, actions, hints}
	return id, nil
}

func (s noteServer) CloseNotification(id uint32) *dbus.Error {
	s.closed <- id
	return nil
}

func TestClick(t *testing.T) {
	connect := privateBus(t)
	desk := connect()
	srv := noteServer{new(atomic.Uint32), make(chan posted, 8), make(chan uint32, 8)}
	if err := desk.Export(srv, objPath, iface); err != nil {
		t.Fatal(err)
	}
	if _, err := desk.RequestName(service, 0); err != nil {
		t.Fatal(err)
	}
	f := newFreedesktop(connect())
	clicked := make(chan string, 8)
	opens := func(what string) func(string) { return func(token string) { clicked <- what + " " + token } }
	send := func(m Message) posted {
		t.Helper()
		if err := f.show(m); err != nil {
			t.Fatal(err)
		}
		return receive(t, srv.posted, "the notification")
	}
	emit := func(from *dbus.Conn, signal string, args ...any) {
		t.Helper()
		if err := from.Emit(objPath, iface+"."+signal, args...); err != nil {
			t.Fatal(err)
		}
	}

	a := send(Message{Key: "a", Title: "A", Critical: true, Action: "Show files", Open: opens("a")})
	if want := []string{"default", "Show files", "button0", "Show files"}; !slices.Equal(a.actions, want) {
		t.Errorf("actions = %q, want %q", a.actions, want)
	}
	if v, ok := a.hints["resident"]; !ok || v.Value() != true {
		t.Error("a critical message goes away when clicked")
	}
	b := send(Message{Key: "b", Title: "B", Action: "Open log", Open: opens("b")})
	plain := send(Message{Key: "c", Title: "C"})
	if len(plain.actions) != 0 {
		t.Errorf("a message that opens nothing has actions %q", plain.actions)
	}

	// Another program can't fake a click.
	emit(connect(), "ActionInvoked", a.id, "default")
	emit(desk, "ActionInvoked", plain.id, "default")
	emit(desk, "ActivationToken", a.id, "tok")
	emit(desk, "ActionInvoked", a.id, "default")
	if got := receive(t, clicked, "the click"); got != "a tok" {
		t.Errorf("clicked %q, want %q", got, "a tok")
	}
	emit(desk, "ActionInvoked", b.id, "button0")
	if got := receive(t, clicked, "the button"); got != "b " {
		t.Errorf("clicked %q, want %q", got, "b ")
	}

	// A message that replaces another brings its own click.
	send(Message{Key: "a", Title: "A2", Critical: true, Action: "Show files", Open: opens("a2")})
	emit(desk, "ActionInvoked", a.id, "default")
	if got := receive(t, clicked, "the click on the new message"); got != "a2 " {
		t.Errorf("clicked %q, want %q", got, "a2 ")
	}

	// Buttons each do their own thing.
	c := send(Message{Key: "q", Title: "Q", Open: opens("q"), Buttons: []Button{{"Mine", opens("mine")}, {"Both", opens("both")}}})
	emit(desk, "ActionInvoked", c.id, "button1")
	if got := receive(t, clicked, "the second button"); got != "both " {
		t.Errorf("clicked %q, want %q", got, "both ")
	}
	f.clear("q")
	receive(t, srv.closed, "the question to close")
	emit(desk, "NotificationClosed", c.id, uint32(3))

	// Closed ones are forgotten; the rest go when CloudSync does.
	emit(desk, "NotificationClosed", b.id, uint32(2))
	for end := time.Now().Add(5 * time.Second); f.click(b.id, clickAction) != nil; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a closed notification is still remembered")
		}
	}
	f.close()
	if id := receive(t, srv.closed, "the notification to close"); id != a.id {
		t.Errorf("closed %d, want %d", id, a.id)
	}
	if len(clicked) != 0 || len(srv.closed) != 0 {
		t.Errorf("%d extra clicks, %d extra closes", len(clicked), len(srv.closed))
	}
}
