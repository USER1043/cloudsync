package main

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/USER1043/cloudsync/internal/engine"
	"github.com/USER1043/cloudsync/internal/notify"
	"github.com/USER1043/cloudsync/internal/trash"
)

// Kinds of issue, which are also the first part of their warning's key.
const (
	issueConflict = "conflict" // edited in two places; Versions has the file and its copies
	issueRenamed  = "renamed"  // renamed in two places; Versions has both
	issueBlocked  = "blocked"  // can't sync until renamed, fixed or ignored
	issueFailed   = "failed"   // couldn't be synced
	issueHeld     = "held"     // deletes held by the guard; Count of them
)

// issue is one thing that waits for the owner, as the CloudSync window shows
// it. runStatus carries them, as warnings hold only text.
type issue struct {
	Kind     string        `json:"kind"`
	Root     string        `json:"root"`
	Rel      string        `json:"rel,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	DriveID  string        `json:"driveID,omitempty"`
	Count    int           `json:"count,omitempty"`
	Versions []fileVersion `json:"versions,omitempty"`
}

func (i issue) key() string { return i.Kind + ":" + i.Root }

// fileVersion is one of the files the owner chooses between. Size and ModTime
// tell whether it is still the one they were shown.
type fileVersion struct {
	Rel     string    `json:"rel"`
	Label   string    `json:"label"` // where it is from
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// recent is one file that was synced.
type recent struct {
	At   time.Time `json:"at"`
	Root string    `json:"root"`
	Rel  string    `json:"rel"`
	What string    `json:"what"`
}

// versionsOf looks at the files rels in local, leaving out missing ones.
func versionsOf(local string, rels []string) []fileVersion {
	var out []fileVersion
	for _, rel := range rels {
		fi, err := os.Lstat(filepath.Join(local, filepath.FromSlash(rel)))
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		label := "Google Drive" // a conflict leaves Drive's version under the file's own name
		if from, ok := engine.ConflictLabel(rel); ok {
			if label = from; from == osLabel() {
				label = "This laptop"
			}
		}
		out = append(out, fileVersion{Rel: rel, Label: label, Size: fi.Size(), ModTime: fi.ModTime()})
	}
	return out
}

// errChanged: the files aren't what the owner was shown.
var errChanged = errors.New("these files have changed since you were asked; look at them again and choose once more")

// choose carries out the owner's choice between versions, which are in
// local: keep names the one to keep, and the others go to the trash. An empty
// keep keeps all, giving conflict copies an ordinary name. If the kept one is
// a conflict copy it takes the file's own name, original.
//
// It works on the files as the owner would in the file manager, so the sync
// picks it up like any other change.
func choose(local, original string, seen []fileVersion, keep string) error {
	abs := func(rel string) string { return filepath.Join(local, filepath.FromSlash(rel)) }
	rels := make([]string, len(seen))
	for i, v := range seen {
		rels[i] = v.Rel
	}
	if len(seen) < 2 || (keep != "" && !slices.Contains(rels, keep)) {
		return errChanged
	}
	now := versionsOf(local, rels)
	if !slices.EqualFunc(now, seen, func(a, b fileVersion) bool {
		return a.Rel == b.Rel && a.Size == b.Size && a.ModTime.Equal(b.ModTime)
	}) {
		return errChanged
	}
	if keep == "" {
		for _, v := range seen {
			from, ok := engine.ConflictLabel(v.Rel)
			if !ok {
				continue
			}
			if err := renameNew(abs(v.Rel), abs(freeName(local, original, from))); err != nil {
				return err
			}
		}
		return nil
	}
	for _, rel := range rels {
		if rel != keep {
			if err := trash.Move(abs(rel)); err != nil {
				return fmt.Errorf("moving %s to %s: %w", rel, trashName(), err)
			}
		}
	}
	if _, isCopy := engine.ConflictLabel(keep); isCopy {
		return renameNew(abs(keep), abs(original))
	}
	return nil
}

// freeName returns an unused name like "notes (from Linux).docx".
func freeName(local, rel, from string) string {
	ext := path.Ext(rel)
	base := strings.TrimSuffix(rel, ext) + " (from " + from + ")"
	name := base + ext
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(local, filepath.FromSlash(name))); err != nil {
			return name
		}
		name = fmt.Sprintf("%s %d%s", base, i, ext)
	}
}

// renameNew renames a file without replacing another.
func renameNew(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return errChanged
	}
	return os.Rename(from, to)
}

// decider is daemon.decide, called from the window through the bus.
type decider func(kind, root, rel, keep string, seen []fileVersion) error

// decide carries out what the owner chose in the window or a notification.
func (dm *daemon) decide(kind, root, rel, keep string, seen []fileVersion) error {
	dm.decideMu.Lock()
	defer dm.decideMu.Unlock()
	local, err := dm.localPath(root)
	if err != nil {
		return err
	}
	// Only what CloudSync itself found may be acted on.
	i, ok := dm.st.issue(kind+":"+root, rel)
	if !ok || (kind != issueConflict && kind != issueRenamed) || (kind == issueRenamed && keep == "") {
		return errChanged
	}
	group := make([]string, len(i.Versions))
	for n, v := range i.Versions {
		group[n] = v.Rel
	}
	if kind == issueConflict {
		group = withCopies(local, rel) // another copy may have arrived
	}
	current := versionsOf(local, group)
	if !slices.EqualFunc(current, seen, func(a, b fileVersion) bool { return a.Rel == b.Rel }) { // these files and no others
		err = errChanged
	} else {
		err = choose(local, rel, seen, keep)
	}
	if err != nil {
		// Show them as they are now.
		if len(current) > 1 {
			i.Versions = versionsOf(local, group)
			dm.st.replaceIssue(i)
		}
		dm.logf("%s: %s: your choice was not carried out: %s", root, rel, describe(err))
		return err
	}
	if keep == "" {
		dm.logf("%s: %s: kept all versions, as you chose.", root, rel)
	} else {
		dm.logf("%s: %s: kept %s, as you chose; the other version is in %s.", root, rel, keep, trashName())
	}
	dm.st.dropIssue(kind+":"+root, rel)
	dm.answered(root, rel)
	return nil
}

// maxAsked is how many new conflicts get a question of their own at once.
// More of them share the ordinary reminder.
const maxAsked = 3

func askKey(root, rel string) string { return "ask:" + root + ":" + rel }

// ask puts the question for conflicts that were just found, one notification
// each, with the choices as buttons. It reports whether it did.
func (dm *daemon) ask(root string, conflicts []string) bool {
	local, err := dm.localPath(root)
	if err != nil || !canShow || len(conflicts) == 0 || len(conflicts) > maxAsked {
		return false
	}
	for _, rel := range conflicts {
		dm.askOne(root, local, rel)
	}
	return true
}

func (dm *daemon) askOne(root, local, rel string) {
	vs := versionsOf(local, withCopies(local, rel))
	if len(vs) < 2 {
		return
	}
	dm.askMu.Lock()
	if dm.asked == nil {
		dm.asked = map[string]bool{}
	}
	dm.asked[askKey(root, rel)] = true
	dm.askMu.Unlock()

	m := notify.Message{Key: askKey(root, rel), Critical: true, Title: "Which version of " + path.Base(rel) + " do you want?"}
	pick := func(keep string) func(string) {
		return func(token string) {
			if err := dm.decide(issueConflict, root, rel, keep, vs); err != nil {
				dm.askOne(root, local, rel)
			}
		}
	}
	lines := make([]string, len(vs)) // this computer's first
	for i, v := range vs {
		lines[len(vs)-1-i] = fmt.Sprintf("%s: %s, %s", v.Label, v.ModTime.Local().Format("2 Jan 15:04"), humanBytes(v.Size))
	}
	m.Body = strings.Join(lines, "\n")
	if len(vs) == 2 { // more don't fit on buttons; the window shows them all
		for i := len(vs) - 1; i >= 0; i-- { // this computer's first
			m.Buttons = append(m.Buttons, notify.Button{Label: "Keep " + vs[i].Label + "'s", Do: pick(vs[i].Rel)})
		}
		m.Buttons[0].Label = strings.Replace(m.Buttons[0].Label, "This laptop", "this laptop", 1)
		m.Buttons = append(m.Buttons, notify.Button{Label: "Keep both", Do: pick("")})
	}
	m.Action = "Show"
	m.Open = func(token string) {
		if err := openWindow(token); err != nil {
			dm.logf("Couldn't open the CloudSync window: %v", err)
			if err := showFiles(toShow(local, 2, [][]string{withCopies(local, rel)}), token); err != nil {
				dm.logf("Couldn't show the files of a notification: %v", err)
			}
		}
	}
	dm.alert(m)
}

// isAsked reports whether rel's question is still open.
func (dm *daemon) isAsked(root, rel string) bool {
	dm.askMu.Lock()
	defer dm.askMu.Unlock()
	return dm.asked[askKey(root, rel)]
}

// answered takes down rel's question.
func (dm *daemon) answered(root, rel string) {
	dm.askMu.Lock()
	was := dm.asked[askKey(root, rel)]
	delete(dm.asked, askKey(root, rel))
	dm.askMu.Unlock()
	if was {
		dm.resolve(askKey(root, rel))
	}
}

// settleAsked takes down the questions of root whose conflict is over, for
// instance because the owner sorted it out in the file manager.
func (dm *daemon) settleAsked(root string, open []string) {
	prefix := askKey(root, "")
	dm.askMu.Lock()
	var over []string
	for key := range dm.asked {
		if rel, ok := strings.CutPrefix(key, prefix); ok && !slices.Contains(open, rel) {
			over = append(over, rel)
		}
	}
	dm.askMu.Unlock()
	for _, rel := range over {
		dm.answered(root, rel)
	}
}

// noteIssues records root's open issues for the window.
func (dm *daemon) noteIssues(root string, o openIssues) {
	local, err := dm.localPath(root)
	if err != nil {
		return
	}
	var conflicts, renamed, blocked []issue
	for _, rel := range o.conflicts {
		conflicts = append(conflicts, issue{Kind: issueConflict, Root: root, Rel: rel,
			Versions: versionsOf(local, append([]string{rel}, o.copies[rel]...))})
	}
	for _, c := range o.renamed {
		vs := versionsOf(local, []string{c.Here, c.Drive})
		if len(vs) == 2 {
			vs[0].Label = "This laptop"
		}
		renamed = append(renamed, issue{Kind: issueRenamed, Root: root, Rel: c.From, Versions: vs})
	}
	for _, b := range o.blocked {
		blocked = append(blocked, issue{Kind: issueBlocked, Root: root, Rel: b.rel, Reason: strings.TrimPrefix(b.text, b.rel+": ")})
	}
	dm.st.setIssues(issueConflict+":"+root, conflicts)
	dm.st.setIssues(issueRenamed+":"+root, renamed)
	dm.st.setIssues(issueBlocked+":"+root, blocked)
}
