package notify

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	service = "org.freedesktop.Notifications"
	objPath = "/org/freedesktop/Notifications"
	iface   = "org.freedesktop.Notifications"
	icon    = "folder-sync" // from the icon theme (Breeze has it)
)

// freedesktop sends notifications over the session bus.
type freedesktop struct {
	conn *dbus.Conn

	mu  sync.Mutex
	ids map[string]uint32 // notification ID per key, so a new one replaces it

	clicks map[uint32]map[string]func(token string) // per notification on screen, by action

	trayConn *dbus.Conn // the tray icon's own connection, once it has Controls
	tray     *trayItem
}

func newBackend() (backend, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("connecting to the session bus: %w", err)
	}
	return newFreedesktop(conn), nil
}

func newFreedesktop(conn *dbus.Conn) *freedesktop {
	f := &freedesktop{conn: conn, ids: map[string]uint32{}, clicks: map[uint32]map[string]func(string){}}
	// Without its signals notifications still show; clicks just do nothing.
	if conn.AddMatchSignal(dbus.WithMatchSender(service), dbus.WithMatchObjectPath(objPath), dbus.WithMatchInterface(iface)) == nil {
		signals := make(chan *dbus.Signal, 32)
		conn.Signal(signals)
		go f.listen(signals)
	}
	return f
}

// listen runs what a click opens, until the connection closes.
func (f *freedesktop) listen(signals <-chan *dbus.Signal) {
	tokens := map[uint32]string{} // sent just before the click they belong to
	for s := range signals {
		var id, reason uint32
		var text string
		switch s.Name {
		case iface + ".ActivationToken":
			if dbus.Store(s.Body, &id, &text) == nil && f.click(id, clickAction) != nil {
				tokens[id] = text
			}
		case iface + ".ActionInvoked":
			if dbus.Store(s.Body, &id, &text) != nil {
				continue
			}
			if do := f.click(id, text); do != nil {
				go do(tokens[id])
			}
			delete(tokens, id)
		case iface + ".NotificationClosed":
			if dbus.Store(s.Body, &id, &reason) == nil {
				f.mu.Lock()
				delete(f.clicks, id)
				f.mu.Unlock()
				delete(tokens, id)
			}
		}
	}
}

// clickAction is the action of a click on the notification itself.
const clickAction = "default"

func (f *freedesktop) click(id uint32, action string) func(string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clicks[id][action]
}

// markup escapes text for the body, which notification servers may read
// as simple HTML: a path with "&" or "<" would otherwise break it.
var markup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func (f *freedesktop) show(m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	urgency, expire := byte(1), int32(-1) // normal; the server's own timeout
	if m.Critical {
		urgency, expire = 2, 0 // critical; until dismissed
	}
	hints := map[string]dbus.Variant{"urgency": dbus.MakeVariant(urgency)}
	actions := []string{}
	var clicks map[string]func(string)
	if m.Open != nil {
		buttons := m.Buttons
		if len(buttons) == 0 {
			buttons = []Button{{m.Action, m.Open}}
		}
		actions, clicks = []string{clickAction, m.Action}, map[string]func(string){clickAction: m.Open}
		for i, b := range buttons {
			name := fmt.Sprintf("button%d", i)
			actions = append(actions, name, b.Label)
			clicks[name] = b.Do
		}
		if m.Critical {
			hints["resident"] = dbus.MakeVariant(true) // stay after a click, until dismissed
		}
	}
	var id uint32
	err := f.conn.Object(service, objPath).Call(iface+".Notify", 0,
		"CloudSync", f.ids[m.Key], icon, m.Title, markup.Replace(m.Body), actions, hints, expire).Store(&id)
	if err != nil {
		return fmt.Errorf("showing a notification: %w", err)
	}
	f.ids[m.Key] = id
	delete(f.clicks, id)
	if clicks != nil {
		f.clicks[id] = clicks
	}
	return nil
}

func (f *freedesktop) clear(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.ids[key]; ok {
		f.conn.Object(service, objPath).Call(iface+".CloseNotification", 0, id)
		delete(f.ids, key)
	}
}

// setControls adds the tray icon with its menu.
func (f *freedesktop) setControls(c Controls) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tray != nil {
		f.tray.mu.Lock()
		f.tray.controls = c
		f.tray.mu.Unlock()
		return nil
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("connecting to the session bus: %w", err)
	}
	t, err := newTrayItem(conn, c)
	if err != nil {
		conn.Close()
		return fmt.Errorf("adding the tray icon: %w", err)
	}
	f.trayConn, f.tray = conn, t
	return nil
}

func (f *freedesktop) setState(st State, text string) {
	f.mu.Lock()
	t := f.tray
	f.mu.Unlock()
	if t != nil {
		t.setState(st, text)
	}
}

func (f *freedesktop) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trayConn != nil {
		f.trayConn.Close()
	}
	// Nothing will answer a click from here on, so take those down.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for id := range f.clicks {
		f.conn.Object(service, objPath).CallWithContext(ctx, iface+".CloseNotification", dbus.FlagNoAutoStart, id)
	}
	f.conn.Close()
}
