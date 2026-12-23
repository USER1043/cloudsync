package window

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	dwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procIsIconic                      = user32.NewProc("IsIconic")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procSendMessageW                  = user32.NewProc("SendMessageW")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procCreateIconFromResourceEx      = user32.NewProc("CreateIconFromResourceEx")
	procDwmSetWindowAttribute         = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wmDestroy    = 0x0002
	wmMove       = 0x0003
	wmSize       = 0x0005
	wmSetFocus   = 0x0007
	wmSetIcon    = 0x0080
	wmDpiChanged = 0x02E0
	wmQueue      = 0x8000 // WM_APP: run the queue

	wsOverlappedWindow = 0x00CF0000
	cwUseDefault       = 0x80000000
	swShow             = 5
	swRestore          = 9
	swpNoMove          = 0x0002
	swpNoZOrder        = 0x0004
	swpNoActivate      = 0x0010
	smCxIcon           = 11
	smCxSmIcon         = 49
	idcArrow           = 32512

	dwmDarkTitleBar = 20 // DWMWA_USE_IMMERSIVE_DARK_MODE

	width, height = 440, 620 // at 100% scale
)

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   windows.Handle
	icon       windows.Handle
	cursor     uintptr
	background windows.Handle
	menuName   *uint16
	className  *uint16
	iconSm     windows.Handle
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

// Available reports whether this computer can show the window: it needs the
// WebView2 runtime, which Windows 11 has built in.
func Available() bool {
	v, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	return err == nil && v != ""
}

// Window is an open window. It belongs to one thread, so its methods queue
// what they do for that thread.
type Window struct {
	hwnd uintptr
	view *edge.Chromium

	ready bool // the page's engine has started; used only by the window's thread

	mu     sync.Mutex
	queue  []func()
	closed bool
}

func (w *Window) post(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.queue = append(w.queue, f)
		procPostMessageW.Call(w.hwnd, wmQueue, 0, 0)
	}
}

func (w *Window) runQueue() {
	w.mu.Lock()
	todo := w.queue
	w.queue = nil
	w.mu.Unlock()
	for _, f := range todo {
		f()
	}
}

// Call runs the page's function name with a JSON value.
func (w *Window) Call(name, json string) {
	script := name + "(" + json + ")"
	w.post(func() { w.view.Eval(script) })
}

// Present brings the window to the front.
func (w *Window) Present(string) { w.post(w.present) }

func (w *Window) present() {
	if r, _, _ := procIsIconic.Call(w.hwnd); r != 0 {
		procShowWindow.Call(w.hwnd, swRestore)
	}
	procSetForegroundWindow.Call(w.hwnd)
}

// Close closes the window.
func (w *Window) Close() { w.post(func() { procDestroyWindow.Call(w.hwnd) }) }

func (w *Window) proc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if message == wmDestroy {
		procPostQuitMessage.Call(0)
		return 0
	}
	if w.ready {
		switch message {
		case wmQueue:
			w.runQueue()
			return 0
		case wmSize:
			w.view.Resize()
			return 0
		case wmMove:
			w.view.NotifyParentWindowPositionChanged()
		case wmSetFocus:
			w.view.Focus()
			return 0
		case wmDpiChanged: // moved to a display with another scale
			w.scale(uint32(wParam & 0xFFFF))
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

// scale sizes the window and its page for a display with this many dots per
// inch.
func (w *Window) scale(dpi uint32) {
	if dpi == 0 {
		dpi = 96
	}
	if c := w.view.GetController().GetICoreWebView2Controller3(); c != nil {
		// Not c.PutRasterizationScale: v1.0.23 passes the number's address.
		c.Vtbl.PutRasterizationScale.Call(uintptr(unsafe.Pointer(c)), uintptr(math.Float64bits(float64(dpi)/96)))
	}
	procSetWindowPos.Call(w.hwnd, 0, 0, 0, uintptr(width*dpi/96), uintptr(height*dpi/96), swpNoMove|swpNoZOrder|swpNoActivate)
	w.view.Resize()
}

// darkMode reports whether the owner chose dark apps in Windows' settings.
func darkMode() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

func (w *Window) setIcons(draw func(size int) []byte) {
	if draw == nil {
		return
	}
	for kind, metric := range []uintptr{smCxSmIcon, smCxIcon} { // ICON_SMALL, ICON_BIG
		size, _, _ := procGetSystemMetrics.Call(metric)
		if size == 0 {
			continue
		}
		bits := draw(int(size))
		h, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&bits[0])), uintptr(len(bits)), 1, 0x00030000, size, size, 0)
		if h != 0 {
			procSendMessageW.Call(w.hwnd, wmSetIcon, uintptr(kind), h)
		}
	}
}

// Run shows the window until it is closed or ctx is done. Only one window
// can be shown in a process's lifetime. If the page's engine fails, the
// process ends after telling the owner, as the engine can't be used again.
func Run(ctx context.Context, p Page) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !Available() {
		return errors.New("the WebView2 runtime isn't installed")
	}
	log.SetOutput(io.Discard) // the engine's package logs each start
	const perMonitorV2 = ^uintptr(3)
	procSetProcessDpiAwarenessContext.Call(perMonitorV2)
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, windows.Errno(windows.S_FALSE)) {
		return fmt.Errorf("setting up the window: %w", err)
	}
	defer windows.CoUninitialize()

	w := &Window{view: edge.NewChromium()}
	if err := w.create(p); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, w.Close)
	defer stop()

	w.view.DataPath = p.DataDir
	w.view.SetErrorCallback(func(err error) {
		text, _ := windows.UTF16PtrFromString(fmt.Sprintf("The CloudSync window can't be shown: %v.\n\nSyncing goes on. Right-click the CloudSync icon in the taskbar for its menu.", err))
		title, _ := windows.UTF16PtrFromString(p.Title)
		windows.MessageBox(0, text, title, windows.MB_ICONWARNING)
		os.Exit(1)
	})
	w.view.ProcessFailedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2ProcessFailedEventArgs) { w.Close() }
	var ready sync.Once
	w.view.MessageCallback = func(text string, _ *edge.ICoreWebView2, _ *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		if text == "ready" {
			ready.Do(func() { go p.Ready(w) })
		} else {
			go p.Message(text)
		}
	}
	w.view.Embed(w.hwnd) // returns once the engine runs
	w.ready = true

	if s, err := w.view.GetSettings(); err == nil {
		s.PutAreDefaultContextMenusEnabled(false)
		s.PutAreDevToolsEnabled(false)
		s.PutIsStatusBarEnabled(false)
		s.PutIsZoomControlEnabled(false)
		s.PutAreBrowserAcceleratorKeysEnabled(false) // F5 would lose the page
	}
	if darkMode() { // the page's own background, so opening doesn't flash
		w.view.SetBackgroundColour(0x1d, 0x21, 0x24, 255)
		on := int32(1)
		procDwmSetWindowAttribute.Call(w.hwnd, dwmDarkTitleBar, uintptr(unsafe.Pointer(&on)), unsafe.Sizeof(on))
	} else {
		w.view.SetBackgroundColour(0xf6, 0xf7, 0xf8, 255)
	}
	dpi, _, _ := procGetDpiForWindow.Call(w.hwnd)
	w.scale(uint32(dpi))
	w.view.NavigateToString(page)
	procShowWindow.Call(w.hwnd, swShow)
	w.view.Show() // the page started hidden, like its window
	w.present()
	w.view.Focus()
	w.runQueue() // what was asked while the engine started

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	return nil
}

// create makes the window, still hidden.
func (w *Window) create(p Page) error {
	var inst windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &inst); err != nil {
		return fmt.Errorf("finding the program's module: %w", err)
	}
	name, _ := windows.UTF16PtrFromString("CloudSyncWindow")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	wc := wndClassEx{wndProc: windows.NewCallback(w.proc), instance: inst, className: name, cursor: cursor}
	wc.size = uint32(unsafe.Sizeof(wc))
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("registering the window: %w", err)
	}
	title, err := windows.UTF16PtrFromString(p.Title)
	if err != nil {
		return err
	}
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow, cwUseDefault, cwUseDefault, width, height, 0, 0, uintptr(inst), 0)
	if hwnd == 0 {
		return fmt.Errorf("creating the window: %w", err)
	}
	w.hwnd = hwnd
	w.setIcons(p.Icon)
	return nil
}
