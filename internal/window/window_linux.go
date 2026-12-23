package window

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

const (
	gtkLib    = "libgtk-3.so.0"
	webkitLib = "libwebkit2gtk-4.1.so.0"
)

// Available reports whether this computer can show the window. It only looks
// for the libraries: loading them takes a lot of memory.
func Available() bool {
	for _, dir := range []string{"/usr/lib64", "/usr/lib", "/usr/lib/*-linux-gnu", "/usr/local/lib*"} {
		if m, _ := filepath.Glob(filepath.Join(dir, webkitLib)); len(m) > 0 {
			return true
		}
	}
	return false
}

// The functions used from GTK, GLib and WebKitGTK. Pointers are uintptr.
var (
	gtkInitCheck        func(argc, argv uintptr) bool
	gtkMain             func()
	gtkMainQuit         func()
	gtkWindowNew        func(kind int32) uintptr
	gtkWindowSetTitle   func(w uintptr, title string)
	gtkWindowSetSize    func(w uintptr, width, height int32)
	gtkWindowSetIcon    func(w uintptr, name string)
	gtkWindowSetStartup func(w uintptr, id string)
	gtkWindowPresent    func(w uintptr)
	gtkContainerAdd     func(w, child uintptr)
	gtkShowAll          func(w uintptr)
	gSetPrgname         func(name string)
	gIdleAdd            func(fn, data uintptr) uint32
	gSignalConnect      func(obj uintptr, signal string, fn, data, destroy uintptr, flags int32) uint64
	webViewNew          func() uintptr
	webViewManager      func(v uintptr) uintptr
	webViewLoadHTML     func(v uintptr, html string, base uintptr)
	webViewEval         func(v uintptr, script string, length int, world, source, cancel, done, data uintptr)
	managerRegister     func(m uintptr, name string) bool
	resultValue         func(r uintptr) uintptr
	valueString         func(v uintptr) string
)

func load() (err error) {
	defer func() { // purego panics if a function is missing
		if r := recover(); r != nil {
			err = fmt.Errorf("loading the window's libraries: %v", r)
		}
	}()
	gtk, err := purego.Dlopen(gtkLib, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	webkit, err := purego.Dlopen(webkitLib, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	for name, fn := range map[string]any{
		"gtk_init_check": &gtkInitCheck, "gtk_main": &gtkMain, "gtk_main_quit": &gtkMainQuit,
		"gtk_window_new": &gtkWindowNew, "gtk_window_set_title": &gtkWindowSetTitle,
		"gtk_window_set_default_size": &gtkWindowSetSize, "gtk_window_set_icon_name": &gtkWindowSetIcon,
		"gtk_window_set_startup_id": &gtkWindowSetStartup, "gtk_window_present": &gtkWindowPresent,
		"gtk_container_add": &gtkContainerAdd, "gtk_widget_show_all": &gtkShowAll,
		"g_set_prgname": &gSetPrgname, "g_idle_add": &gIdleAdd, "g_signal_connect_data": &gSignalConnect,
	} {
		purego.RegisterLibFunc(fn, gtk, name)
	}
	for name, fn := range map[string]any{
		"webkit_web_view_new": &webViewNew, "webkit_web_view_get_user_content_manager": &webViewManager,
		"webkit_web_view_load_html": &webViewLoadHTML, "webkit_web_view_evaluate_javascript": &webViewEval,
		"webkit_user_content_manager_register_script_message_handler": &managerRegister,
		"webkit_javascript_result_get_js_value":                       &resultValue, "jsc_value_to_string": &valueString,
	} {
		purego.RegisterLibFunc(fn, webkit, name)
	}
	return nil
}

// Window is an open window. GTK works on one thread only, so its methods
// queue what they do for that thread.
type Window struct {
	gtk, view uintptr
	idle      uintptr // C callback that runs the queue

	mu     sync.Mutex
	queue  []func()
	closed bool
}

func (w *Window) post(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.queue = append(w.queue, f)
		gIdleAdd(w.idle, 0)
	}
}

// Call runs the page's function name with a JSON value.
func (w *Window) Call(name, json string) {
	script := name + "(" + json + ")"
	w.post(func() { webViewEval(w.view, script, -1, 0, 0, 0, 0, 0) })
}

// Present brings the window to the front. Wayland allows that only with the
// token that came with the click.
func (w *Window) Present(token string) {
	w.post(func() {
		if token != "" {
			gtkWindowSetStartup(w.gtk, token)
		}
		gtkWindowPresent(w.gtk)
	})
}

// Close closes the window.
func (w *Window) Close() { w.post(func() { gtkMainQuit() }) }

// Run shows the window until it is closed or ctx is done. Only one window
// can be shown in a process's lifetime.
func Run(ctx context.Context, p Page) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := load(); err != nil {
		return err
	}
	gSetPrgname("cloudsync")
	if !gtkInitCheck(0, 0) {
		return errors.New("no desktop to show the window on")
	}
	w := &Window{gtk: gtkWindowNew(0), view: webViewNew()}
	w.idle = purego.NewCallback(func(uintptr) uintptr {
		w.mu.Lock()
		todo := w.queue
		w.queue = nil
		w.mu.Unlock()
		for _, f := range todo {
			f()
		}
		return 0 // once per g_idle_add
	})

	manager := webViewManager(w.view)
	var ready sync.Once
	gSignalConnect(manager, "script-message-received::cloudsync", purego.NewCallback(func(_, result, _ uintptr) uintptr {
		msg := valueString(resultValue(result))
		if msg == "ready" {
			ready.Do(func() { go p.Ready(w) })
		} else {
			go p.Message(msg)
		}
		return 0
	}), 0, 0, 0)
	if !managerRegister(manager, "cloudsync") {
		return errors.New("setting up the window's page failed")
	}
	gSignalConnect(w.gtk, "destroy", purego.NewCallback(func(_, _ uintptr) uintptr { gtkMainQuit(); return 0 }), 0, 0, 0)

	gtkWindowSetTitle(w.gtk, p.Title)
	gtkWindowSetIcon(w.gtk, "folder-sync")
	gtkWindowSetSize(w.gtk, 440, 620)
	gtkContainerAdd(w.gtk, w.view)
	webViewLoadHTML(w.view, page, 0)
	gtkShowAll(w.gtk)

	stop := context.AfterFunc(ctx, w.Close)
	defer stop()
	gtkMain()
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	return nil
}
