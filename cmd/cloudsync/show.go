package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/notify"
)

// What clicking a notification opens. A click only ever shows things.

const (
	showFilesLabel = "Show files"
	openLogLabel   = "Open log"
	openListLabel  = "Show list"

	heldListName = "held-deletes.txt"
)

// showing makes a click on m show files of root in the file manager. Each
// group belongs together, such as a file and its conflict copies, and is a
// problem while at least need of its files exist. A click shows every group
// that still is one.
func (dm *daemon) showing(m notify.Message, root string, need int, groups [][]string) notify.Message {
	if !canShow {
		return m
	}
	local, err := dm.localPath(root)
	if err != nil {
		return m
	}
	m.Action = showFilesLabel
	m.Open = func(token string) {
		if err := showFiles(toShow(local, need, groups), token); err != nil {
			dm.logf("Couldn't show the files of a notification: %v", err)
		}
	}
	return m
}

// showingLog makes a click on m open the log.
func (dm *daemon) showingLog(m notify.Message) notify.Message {
	if canShow {
		m.Action = openLogLabel
		m.Open = func(token string) {
			if err := showLog(token); err != nil {
				dm.logf("Couldn't open the log: %v", err)
			}
		}
	}
	return m
}

// showingHeld makes a click on m open the list of held deletes.
func (dm *daemon) showingHeld(m notify.Message) notify.Message {
	if canShow {
		m.Action = openListLabel
		m.Open = func(token string) {
			if err := showHeld(dm.cfg.Roots, token); err != nil {
				dm.logf("Couldn't open the list of held deletes: %v", err)
			}
		}
	}
	return m
}

func (dm *daemon) localPath(root string) (string, error) {
	for _, r := range dm.cfg.Roots {
		if r.Name == root {
			return r.LocalPath()
		}
	}
	return "", fmt.Errorf("no root named %q", root)
}

// maxShown is how many folders one click opens at most (as tabs, in KDE's
// file manager). The next ones show once some of these are dealt with.
const maxShown = 10

// toShow returns the paths to select: the files of every group that has at
// least need of them. If there is none, it is the nearest folder that
// exists around the first group's first file, which may not be here at all,
// for instance because it can't be downloaded.
func toShow(local string, need int, groups [][]string) []string {
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	var show []string
	dirs := map[string]bool{}
	for _, g := range groups {
		var have []string
		for _, rel := range g {
			if p := filepath.Join(local, filepath.FromSlash(rel)); exists(p) {
				have = append(have, p)
			}
		}
		if len(have) < need {
			continue
		}
		if dir := filepath.Dir(have[0]); !dirs[dir] {
			if len(dirs) == maxShown {
				continue
			}
			dirs[dir] = true
		}
		show = append(show, have...)
	}
	if len(show) > 0 {
		return show
	}
	if len(groups) == 0 || len(groups[0]) == 0 {
		return []string{local}
	}
	dir := filepath.Dir(filepath.Join(local, filepath.FromSlash(groups[0][0])))
	for dir != local && len(dir) > len(local) && !exists(dir) {
		dir = filepath.Dir(dir)
	}
	return []string{dir}
}

// each puts every path in a group of its own.
func each(rels []string) [][]string {
	out := make([][]string, len(rels))
	for i, rel := range rels {
		out[i] = []string{rel}
	}
	return out
}

// showHeld saves the held deletes, as they are now, as a text file and
// opens it.
func showHeld(roots []config.Root, token string) error {
	dir, err := config.StateDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, heldListName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = listHeld(ctx, f, roots, -1)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return openPath(path, token)
}

// listHeld writes what the big-delete guard is holding and how to answer.
func listHeld(ctx context.Context, w io.Writer, roots []config.Root, limit int) error {
	db, err := peekState()
	if err != nil {
		return err
	}
	any := false
	if db != nil {
		defer db.Close()
		for _, root := range roots {
			ev, items, ok, err := db.PendingDeletes(ctx, root.Name)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			any = true
			fmt.Fprintf(w, "\n== %s: %d deletes held on %s since %s\n", root.Name, ev.Local+ev.Remote, ev.OS,
				time.Unix(ev.At, 0).Format("2006-01-02 15:04"))
			var here, drive []string
			for _, it := range items {
				rel := it.Rel
				if it.Dir {
					rel += "/"
				}
				if it.Here {
					here = append(here, rel)
				} else {
					drive = append(drive, rel)
				}
			}
			printList(w, "Deleted in Drive; would move to "+trashName()+" here", here, limit)
			printList(w, "Deleted here; would move to Drive's trash", drive, limit)
		}
	}
	if !any {
		fmt.Fprintln(w, "No deletes are waiting for you.")
		return nil
	}
	fmt.Fprintf(w, "\nTo let them go ahead: cloudsync deletes approve\nTo put the files back instead: cloudsync deletes cancel\n"+
		"Either way, everything else is synced at the same time.\n")
	return nil
}
