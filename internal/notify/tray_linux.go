package notify

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

// The tray icon on Linux is a StatusNotifierItem: an object on the session
// bus that the desktop's panel reads the icon, tooltip and menu from. KDE
// Plasma, Cinnamon, XFCE and others show these; GNOME needs its
// AppIndicator extension. The menu is a second object, a "dbusmenu".
const (
	sniIface    = "org.kde.StatusNotifierItem"
	sniPath     = dbus.ObjectPath("/StatusNotifierItem")
	watcherName = "org.kde.StatusNotifierWatcher"
	watcherPath = dbus.ObjectPath("/StatusNotifierWatcher")
	menuIface   = "com.canonical.dbusmenu"
	menuPath    = dbus.ObjectPath("/MenuBar")
)

// iconSizes are the sizes offered; the panel picks the one that fits.
var iconSizes = []int{16, 22, 24, 32, 44, 48, 64}

type pixmap struct {
	W, H int32
	Data []byte // ARGB, 32 bits, network byte order
}

type tooltip struct {
	Icon   string
	Pixmap []pixmap
	Title  string
	Text   string
}

func pixmaps(st State) []pixmap {
	out := make([]pixmap, len(iconSizes))
	for i, size := range iconSizes {
		img := iconImage(st, size)
		data := make([]byte, 0, size*size*4)
		for p := 0; p < len(img.Pix); p += 4 {
			data = append(data, img.Pix[p+3], img.Pix[p], img.Pix[p+1], img.Pix[p+2])
		}
		out[i] = pixmap{W: int32(size), H: int32(size), Data: data}
	}
	return out
}

// trayItem is the icon and its menu.
type trayItem struct {
	conn  *dbus.Conn
	name  string // our name on the bus, unique per icon
	props *prop.Properties

	mu       sync.Mutex
	controls Controls
	state    State
	text     string
	icons    map[State][]pixmap
	snap     Snapshot
	items    []menuItem // the menu as last given to the panel
	revision uint32
	token    string // from ProvideXdgActivationToken
}

// newTrayItem puts the icon in the panel. conn must be its own connection:
// the panel drops the icon when it closes.
func newTrayItem(conn *dbus.Conn, c Controls) (*trayItem, error) {
	t := &trayItem{conn: conn, name: fmt.Sprintf("%s-%d-1", sniIface, os.Getpid()),
		controls: c, state: StateBusy, text: "CloudSync", icons: map[State][]pixmap{}, revision: 1}
	t.icons[t.state] = pixmaps(t.state)
	t.snap, t.items = t.build()

	// The library writes later icons into the slice it is given, so it gets a
	// copy, not the one kept in t.icons.
	first := slices.Clone(t.icons[t.state])
	val := func(v any) *prop.Prop { return &prop.Prop{Value: v, Emit: prop.EmitTrue} }
	var err error
	t.props, err = prop.Export(conn, sniPath, prop.Map{sniIface: {
		"Category": val("ApplicationStatus"), "Id": val("cloudsync"), "Title": val("CloudSync"),
		"Status": val("Active"), "WindowId": val(int32(0)),
		"IconName": val(""), "IconPixmap": val(first), "IconThemePath": val(""),
		"OverlayIconName": val(""), "OverlayIconPixmap": val([]pixmap{}),
		"AttentionIconName": val(""), "AttentionIconPixmap": val([]pixmap{}), "AttentionMovieName": val(""),
		"ToolTip":    val(tooltip{Pixmap: []pixmap{}, Title: t.text}),
		"ItemIsMenu": val(c.OpenWindow == nil), "Menu": val(menuPath), // without a window a left click opens the menu too
	}})
	if err != nil {
		return nil, err
	}
	menuProps, err := prop.Export(conn, menuPath, prop.Map{menuIface: {
		"Version": val(uint32(3)), "TextDirection": val("ltr"), "Status": val("normal"), "IconThemePath": val([]string{}),
	}})
	if err != nil {
		return nil, err
	}
	item, menu := itemMethods{t}, menuMethods{t}
	for _, e := range []struct {
		v     any
		path  dbus.ObjectPath
		iface string
	}{
		{item, sniPath, sniIface},
		{menu, menuPath, menuIface},
		{introspect.NewIntrospectable(describe(sniPath, sniIface, item, t.props,
			introspect.Signal{Name: "NewIcon"}, introspect.Signal{Name: "NewToolTip"})), sniPath, "org.freedesktop.DBus.Introspectable"},
		{introspect.NewIntrospectable(describe(menuPath, menuIface, menu, menuProps,
			introspect.Signal{Name: "LayoutUpdated", Args: []introspect.Arg{{Name: "revision", Type: "u"}, {Name: "parent", Type: "i"}}})),
			menuPath, "org.freedesktop.DBus.Introspectable"},
	} {
		if err := conn.Export(e.v, e.path, e.iface); err != nil {
			return nil, err
		}
	}
	if r, err := conn.RequestName(t.name, dbus.NameFlagDoNotQueue); err != nil {
		return nil, err
	} else if r != dbus.RequestNameReplyPrimaryOwner {
		return nil, fmt.Errorf("the name %s is taken", t.name)
	}

	// Register now, and again whenever a panel (re)appears: at login this
	// may run before the panel does.
	if err := conn.AddMatchSignal(dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, watcherName)); err != nil {
		return nil, err
	}
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)
	go func() {
		for s := range signals { // closed with the connection
			if s.Name != "org.freedesktop.DBus.NameOwnerChanged" || len(s.Body) != 3 {
				continue
			}
			if owner, _ := s.Body[2].(string); owner != "" {
				t.register()
			}
		}
	}()
	t.register()
	return t, nil
}

// register tells the panel about the icon. Without a panel there is nobody
// to tell; the NameOwnerChanged signal says when there is.
func (t *trayItem) register() {
	t.conn.Object(watcherName, watcherPath).Call(watcherName+".RegisterStatusNotifierItem", dbus.FlagNoAutoStart, t.name)
}

func describe(path dbus.ObjectPath, iface string, methods any, p *prop.Properties, signals ...introspect.Signal) *introspect.Node {
	return &introspect.Node{Name: string(path), Interfaces: []introspect.Interface{
		introspect.IntrospectData, prop.IntrospectData,
		{Name: iface, Methods: introspect.Methods(methods), Properties: p.Introspection(iface), Signals: signals},
	}}
}

// build works out the menu for how things are now.
func (t *trayItem) build() (Snapshot, []menuItem) {
	var s Snapshot
	if t.controls.Snapshot != nil {
		s = t.controls.Snapshot()
	}
	return s, buildMenu(t.controls, s)
}

// refresh rebuilds the menu and reports whether it changed.
func (t *trayItem) refresh() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	snap, items := t.build()
	changed := !slices.Equal(items, t.items)
	t.snap, t.items = snap, items
	if changed {
		t.revision++
	}
	return changed
}

// setState changes the icon's look and tooltip, and keeps the menu current:
// panels may show the menu they have without asking first.
func (t *trayItem) setState(st State, text string) {
	t.mu.Lock()
	newIcon, newText := st != t.state, text != t.text
	t.state, t.text = st, text
	if _, ok := t.icons[st]; !ok {
		t.icons[st] = pixmaps(st)
	}
	icon := t.icons[st]
	t.mu.Unlock()
	if newIcon {
		t.props.SetMust(sniIface, "IconPixmap", icon)
		t.conn.Emit(sniPath, sniIface+".NewIcon")
	}
	if newText {
		t.props.SetMust(sniIface, "ToolTip", tooltip{Pixmap: []pixmap{}, Title: text})
		t.conn.Emit(sniPath, sniIface+".NewToolTip")
	}
	if t.refresh() {
		t.mu.Lock()
		rev := t.revision
		t.mu.Unlock()
		t.conn.Emit(menuPath, menuIface+".LayoutUpdated", rev, int32(0))
	}
}

// itemMethods are the clicks the panel reports: a left click opens the
// window. The panel shows the menu by itself.
type itemMethods struct{ t *trayItem }

// ProvideXdgActivationToken comes just before a click; the token lets the
// window come to the front.
func (m itemMethods) ProvideXdgActivationToken(token string) *dbus.Error {
	m.t.mu.Lock()
	defer m.t.mu.Unlock()
	m.t.token = token
	return nil
}

func (m itemMethods) Activate(x, y int32) *dbus.Error {
	m.t.mu.Lock()
	defer m.t.mu.Unlock()
	if open := m.t.controls.OpenWindow; open != nil {
		go open(m.t.token)
	}
	m.t.token = ""
	return nil
}

func (itemMethods) SecondaryActivate(x, y int32) *dbus.Error           { return nil }
func (itemMethods) ContextMenu(x, y int32) *dbus.Error                 { return nil }
func (itemMethods) Scroll(delta int32, orientation string) *dbus.Error { return nil }

// menuMethods is the menu's side of the dbusmenu protocol. Item 0 is the
// menu itself. Separators have no id of their own, so they get
// idSeparator plus their position.
type menuMethods struct{ t *trayItem }

const idSeparator = 1 << 20

type menuLayout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type itemProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

type menuEvent struct {
	ID   int32
	Kind string
	Data dbus.Variant
	Time uint32
}

func dbusID(i int, it menuItem) int32 {
	if it.separator {
		return int32(idSeparator + i)
	}
	return int32(it.id)
}

func dbusProps(it menuItem) map[string]dbus.Variant {
	p := map[string]dbus.Variant{}
	if it.separator {
		p["type"] = dbus.MakeVariant("separator")
		return p
	}
	// "_" marks a shortcut letter, unless doubled.
	p["label"] = dbus.MakeVariant(strings.ReplaceAll(it.label, "_", "__"))
	p["enabled"] = dbus.MakeVariant(!it.disabled)
	if it.id == idLogin {
		on := int32(0)
		if it.checked {
			on = 1
		}
		p["toggle-type"], p["toggle-state"] = dbus.MakeVariant("checkmark"), dbus.MakeVariant(on)
	}
	return p
}

func (m menuMethods) GetLayout(parent, depth int32, names []string) (uint32, menuLayout, *dbus.Error) {
	m.t.mu.Lock()
	defer m.t.mu.Unlock()
	if parent != 0 { // no submenus
		return m.t.revision, menuLayout{ID: parent, Props: map[string]dbus.Variant{}, Children: []dbus.Variant{}}, nil
	}
	root := menuLayout{Props: map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}, Children: []dbus.Variant{}}
	if depth != 0 {
		for i, it := range m.t.items {
			root.Children = append(root.Children, dbus.MakeVariant(
				menuLayout{ID: dbusID(i, it), Props: dbusProps(it), Children: []dbus.Variant{}}))
		}
	}
	return m.t.revision, root, nil
}

func (m menuMethods) GetGroupProperties(ids []int32, names []string) ([]itemProps, *dbus.Error) {
	m.t.mu.Lock()
	defer m.t.mu.Unlock()
	out := []itemProps{}
	for i, it := range m.t.items {
		if id := dbusID(i, it); len(ids) == 0 || slices.Contains(ids, id) {
			out = append(out, itemProps{ID: id, Props: dbusProps(it)})
		}
	}
	return out, nil
}

func (m menuMethods) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	list, _ := m.GetGroupProperties([]int32{id}, nil)
	if len(list) == 1 {
		if v, ok := list[0].Props[name]; ok {
			return v, nil
		}
	}
	return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("menu item %d has no %q", id, name))
}

func (m menuMethods) Event(id int32, kind string, _ dbus.Variant, _ uint32) *dbus.Error {
	if kind == "clicked" {
		m.t.mu.Lock()
		c, s, items := m.t.controls, m.t.snap, m.t.items
		m.t.mu.Unlock()
		// The panel greys these out; a stale menu might not.
		if i := slices.IndexFunc(items, func(it menuItem) bool { return !it.separator && int32(it.id) == id }); i >= 0 && !items[i].disabled {
			choose(c, s, int(id))
		}
	}
	return nil
}

func (m menuMethods) EventGroup(events []menuEvent) ([]int32, *dbus.Error) {
	for _, e := range events {
		m.Event(e.ID, e.Kind, e.Data, e.Time)
	}
	return []int32{}, nil
}

func (m menuMethods) AboutToShow(id int32) (bool, *dbus.Error) { return m.t.refresh(), nil }

func (m menuMethods) AboutToShowGroup(ids []int32) (updates, unknown []int32, err *dbus.Error) {
	if m.t.refresh() {
		return []int32{0}, []int32{}, nil
	}
	return []int32{}, []int32{}, nil
}
