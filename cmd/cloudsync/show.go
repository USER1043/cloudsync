package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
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

// subject is what a notification is about, and so what a click on it opens.
// It is kept in the status file with the warning, as on Windows the tray
// process shows the notifications.
type subject struct {
	What string `json:"what"` // one of the constants below
	Root string `json:"root,omitempty"`

	// The files of aboutFiles. Each group belongs together, such as a file
	// and its conflict copies, and is a problem while at least Need of its
	// files exist. A click shows every group that still is one.
	Need   int        `json:"need,omitempty"`
	Groups [][]string `json:"groups,omitempty"`
}

const (
	aboutFiles  = "files"  // shown in the file manager
	aboutLog    = "log"    // the log
	aboutHeld   = "held"   // the list of held deletes
	aboutChoice = "choice" // the window, or the files if it can't be shown
)

// maxGroups keeps the status file small; a click opens fewer than this.
const maxGroups = 100

func (s subject) label() string {
	switch s.What {
	case aboutFiles:
		return showFilesLabel
	case aboutLog:
		return openLogLabel
	case aboutHeld:
		return openListLabel
	}
	return "Show"
}

func (s subject) open(roots []config.Root, token string) error {
	switch s.What {
	case aboutLog:
		return showLog(token)
	case aboutHeld:
		return showHeld(roots, token)
	case aboutChoice:
		if canWindow() && openWindow(token) == nil {
			return nil
		}
	}
	local, err := folderNamed(roots, s.Root)
	if err != nil {
		return err
	}
	return showFiles(toShow(local, s.Need, s.Groups), token)
}

// about makes a click on m open s. logf hears of failures.
func about(m notify.Message, s subject, roots []config.Root, logf func(string, ...any)) notify.Message {
	if !canShow {
		return m
	}
	m.Subject = &s
	m.Action = s.label()
	m.Open = func(token string) {
		if err := s.open(roots, token); err != nil {
			logf("Couldn't open what a notification is about: %v", err)
		}
	}
	return m
}

// showing makes a click on m show files of root in the file manager; see
// subject for need and groups.
func (dm *daemon) showing(m notify.Message, root string, need int, groups [][]string) notify.Message {
	if !slices.ContainsFunc(dm.cfg.Roots, func(r config.Root) bool { return r.Name == root }) {
		return m
	}
	return about(m, subject{aboutFiles, root, need, groups[:min(len(groups), maxGroups)]}, dm.cfg.Roots, dm.logf)
}

// showingLog makes a click on m open the log.
func (dm *daemon) showingLog(m notify.Message) notify.Message {
	return about(m, subject{What: aboutLog}, dm.cfg.Roots, dm.logf)
}

// showingHeld makes a click on m open the list of held deletes.
func (dm *daemon) showingHeld(m notify.Message) notify.Message {
	return about(m, subject{What: aboutHeld}, dm.cfg.Roots, dm.logf)
}

func (dm *daemon) folder(root string) (folder, error) { return folderNamed(dm.cfg.Roots, root) }

// folderNamed returns the folder of the root with this name.
func folderNamed(roots []config.Root, name string) (folder, error) {
	for _, r := range roots {
		if r.Name == name {
			return openFolder(context.Background(), r)
		}
	}
	return folder{}, fmt.Errorf("no folder named %q is set up", name)
}

// maxShown is how many folders one click opens at most (as tabs, in KDE's
// file manager). The next ones show once some of these are dealt with.
const maxShown = 10

// toShow returns the paths to select: the files of every group that has at
// least need of them. If there is none, it is the nearest folder that
// exists around the first group's first file, which may not be here at all,
// for instance because it can't be downloaded.
func toShow(local folder, need int, groups [][]string) []string {
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	var show []string
	dirs := map[string]bool{}
	for _, g := range groups {
		var have []string
		for _, rel := range g {
			if p := local.abs(rel); exists(p) {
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
		return []string{local.dir}
	}
	dir := filepath.Dir(local.abs(groups[0][0]))
	for dir != local.dir && len(dir) > len(local.dir) && !exists(dir) {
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
