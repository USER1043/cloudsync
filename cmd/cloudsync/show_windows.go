package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// canShow: a click on a notification can open things here.
const canShow = true

// hasButtons is false: the notifications of a tray icon have none, so a
// click opens the window for a choice.
const hasButtons = false

func canAsk() bool { return canWindow() }

var (
	shell32                  = windows.NewLazySystemDLL("shell32.dll")
	procILCreateFromPath     = shell32.NewProc("ILCreateFromPathW")
	procILFindLastID         = shell32.NewProc("ILFindLastID")
	procILFree               = shell32.NewProc("ILFree")
	procOpenFolderAndSelect  = shell32.NewProc("SHOpenFolderAndSelectItems")
	procAssocIsDangerousType = windows.NewLazySystemDLL("shlwapi.dll").NewProc("AssocIsDangerous")
)

// showFiles opens the folders of paths in Explorer with them selected. The
// token is for Wayland.
func showFiles(paths []string, _ string) error {
	var dirs []string
	in := map[string][]string{}
	for _, p := range paths {
		dir := filepath.Dir(p)
		if in[dir] == nil {
			dirs = append(dirs, dir)
		}
		in[dir] = append(in[dir], p)
	}
	// The shell works through COM, which is set up per thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil || errors.Is(err, windows.Errno(windows.S_FALSE)) {
		defer windows.CoUninitialize()
	}
	var errs []error
	for _, dir := range dirs {
		errs = append(errs, selectIn(dir, in[dir]))
	}
	return errors.Join(errs...)
}

func selectIn(dir string, paths []string) error {
	folder, err := itemID(dir)
	if err != nil {
		return err
	}
	defer procILFree.Call(folder)
	var items []uintptr
	for _, p := range paths {
		id, err := itemID(p)
		if err != nil {
			continue // gone meanwhile; the folder still helps
		}
		defer procILFree.Call(id)
		last, _, _ := procILFindLastID.Call(id)
		items = append(items, last)
	}
	var first uintptr
	if len(items) > 0 {
		first = uintptr(unsafe.Pointer(&items[0]))
	}
	r, _, _ := procOpenFolderAndSelect.Call(folder, uintptr(len(items)), first, 0)
	runtime.KeepAlive(items)
	if int32(r) < 0 {
		return fmt.Errorf("opening %s in Explorer: %w", dir, windows.Errno(uint32(r)))
	}
	return nil
}

// itemID returns the shell's ID list for path; free it with ILFree.
func itemID(path string) (uintptr, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	id, _, _ := procILCreateFromPath.Call(uintptr(unsafe.Pointer(p)))
	if id == 0 {
		return 0, fmt.Errorf("Explorer can't find %s", path)
	}
	return id, nil
}

// openPath opens a file, folder or web address in its usual program. A
// program or script is shown in its folder instead: opening it would run it.
func openPath(path, token string) error {
	if !strings.HasPrefix(path, "https://") && runs(path) {
		return showFiles([]string{path}, token)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, nil, p, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		if errors.Is(err, windows.ERROR_NO_ASSOCIATION) {
			return showFiles([]string{path}, token)
		}
		return fmt.Errorf("opening %s: %w", path, err)
	}
	return nil
}

// runs reports whether Windows treats files of path's type as dangerous to
// open, such as programs and scripts.
func runs(path string) bool {
	ext := filepath.Ext(path)
	if ext == "" {
		return false
	}
	p, err := windows.UTF16PtrFromString(ext)
	if err != nil {
		return true
	}
	r, _, _ := procAssocIsDangerousType.Call(uintptr(unsafe.Pointer(p)))
	return r != 0
}

// showLog opens the sync's log file.
func showLog(token string) error {
	p, err := place()
	if err != nil {
		return err
	}
	return openPath(filepath.Join(p.stateDir, logFileName), token)
}
