package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/window"
)

// windowPoll is how often the window looks at the status file.
const windowPoll = 500 * time.Millisecond

// view is what the window's page draws (page.html's update).
type view struct {
	Title   string   `json:"title"`
	Detail  string   `json:"detail"`
	Colour  string   `json:"colour"` // a State's name in the page's colours
	Running bool     `json:"running"`
	Paused  bool     `json:"paused"`
	Issues  []issue  `json:"issues"`
	Recent  []recent `json:"recent"`
}

func viewOf(st runStatus, running bool) view {
	v := view{Running: running, Paused: running && st.State == statePaused, Issues: st.Issues, Recent: st.Recent,
		Colour: [...]string{"ok", "busy", "attention", "error", "paused", "stopped"}[trayState(st, running)]}
	line := strings.TrimPrefix(statusLine(st, running), "CloudSync: ")
	v.Title = strings.ToUpper(line[:1]) + line[1:]
	if n := len(st.Issues); running && st.State == "in sync" && n > 0 {
		v.Title = fmt.Sprintf("In sync, but %s", count(n, "thing needs you", "things need you"))
		v.Colour = "attention"
	} else if title, detail, ok := strings.Cut(v.Title, " ("); ok {
		v.Title, v.Detail = title, strings.TrimSuffix(detail, ")")
	}
	return v
}

// request is a click in the page.
type request struct {
	Op   string        `json:"op"`
	Kind string        `json:"kind"`
	Root string        `json:"root"`
	Rel  string        `json:"rel"`
	Keep string        `json:"keep"`
	Seen []fileVersion `json:"seen"`
}

// windowApp is `cloudsync window`: the window that a click on the tray icon
// opens. It is a process of its own, which ends when the window is closed,
// so its web engine takes no memory otherwise and can't take the sync or the
// icon down with it.
type windowApp struct {
	p   placement
	sys windowSystem
	cfg config.Config
	win *window.Window
}

// windowSystem is what the window needs from the OS; the first four are also
// the tray's (traySystem).
type windowSystem interface {
	ask(what string) error
	launchRun() error
	openLog() error
	open(path string) error
	decide(kind, root, rel, keep string, seen []fileVersion) error
}

func runWindow(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("window", flag.ContinueOnError)
	if err := fl.Parse(args); err != nil {
		return err
	}
	if !window.Available() {
		return errors.New("the CloudSync window can't be shown on this computer; use the tray icon's menu, or `cloudsync status`")
	}
	e, err := loadEnv()
	if err != nil {
		return err
	}
	p, err := place()
	if err != nil {
		return err
	}
	svc, err := newService(p)
	if err != nil {
		return err
	}
	sys, ok := svc.(windowSystem)
	if !ok {
		return errors.ErrUnsupported
	}
	a := &windowApp{p: p, sys: sys, cfg: e.cfg}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A second window only brings the first to the front.
	present := make(chan string, 4)
	first, err := onlyWindow(ctx, p, activationToken(), present)
	if err != nil || !first {
		return err
	}
	return window.Run(ctx, window.Page{
		Title: "CloudSync",
		Ready: func(w *window.Window) {
			a.win = w
			a.follow(ctx, present)
		},
		Message: a.message,
	})
}

// follow keeps the page up to date.
func (a *windowApp) follow(ctx context.Context, present <-chan string) {
	tick := time.NewTicker(windowPoll)
	defer tick.Stop()
	var last string
	for {
		data, err := json.Marshal(viewOf(readStatus(a.p.stateDir), runIsRunning(a.p.stateDir)))
		if err == nil && string(data) != last {
			last = string(data)
			a.win.Call("update", last)
		}
		select {
		case <-ctx.Done():
			return
		case token := <-present:
			a.win.Present(token)
		case <-tick.C:
		}
	}
}

// message carries out a click in the page and tells it how that went.
func (a *windowApp) message(text string) {
	var r request
	err := json.Unmarshal([]byte(text), &r)
	if err == nil {
		err = a.do(r)
	}
	reply := ""
	if err != nil {
		reply = describe(err)
		reply = strings.ToUpper(reply[:1]) + reply[1:] + "."
	}
	data, _ := json.Marshal(reply)
	if a.win != nil {
		a.win.Call("done", string(data))
	}
}

func (a *windowApp) do(r request) error {
	switch r.Op {
	case "syncnow", "pause", "resume":
		return a.sys.ask(r.Op)
	case "start":
		return a.sys.launchRun()
	case "log":
		return a.sys.openLog()
	case "held":
		return showHeld(a.cfg.Roots, "")
	case "close":
		a.win.Close()
		return nil
	case "folder":
		if len(a.cfg.Roots) == 0 {
			return errors.New("no folder is set up")
		}
		dir, err := a.cfg.Roots[0].LocalPath()
		if err != nil {
			return err
		}
		return a.sys.open(dir)
	case "decide":
		return a.sys.decide(r.Kind, r.Root, r.Rel, r.Keep, r.Seen)
	case "approve", "cancel":
		return a.answerDeletes(r.Op)
	}

	// The rest is about one issue, which must be one that CloudSync found.
	var i issue
	found := false
	for _, x := range readStatus(a.p.stateDir).Issues {
		if x.Kind == r.Kind && x.Root == r.Root && x.Rel == r.Rel {
			i, found = x, true
		}
	}
	if !found {
		return errors.New("that has been sorted out already")
	}
	local := ""
	for _, root := range a.cfg.Roots {
		if root.Name == i.Root {
			var err error
			if local, err = root.LocalPath(); err != nil {
				return err
			}
		}
	}
	if local == "" {
		return fmt.Errorf("no folder named %q is set up", i.Root)
	}
	rels, need := []string{i.Rel}, 1
	if len(i.Versions) > 0 {
		rels, need = nil, 2
		for _, v := range i.Versions {
			rels = append(rels, v.Rel)
		}
	}
	switch r.Op {
	case "show":
		return showFiles(toShow(local, need, [][]string{rels}), "")
	case "open":
		for _, rel := range rels {
			if err := openPath(filepath.Join(local, filepath.FromSlash(rel)), ""); err != nil {
				return err
			}
		}
		return nil
	case "drive":
		return openPath("https://drive.google.com/open?id="+url.QueryEscape(i.DriveID), "")
	}
	return fmt.Errorf("unknown request %q", r.Op)
}

// answerDeletes approves or cancels the held deletes, as `cloudsync deletes`
// does: it runs a full sync, which checks each of them again.
func (a *windowApp) answerDeletes(answer string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	out, err := exec.Command(exe, "deletes", answer, "--yes").CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return errors.New(strings.TrimPrefix(lines[len(lines)-1], "error: "))
	}
	return nil
}
