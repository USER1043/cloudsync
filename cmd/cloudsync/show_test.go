package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/notify"
)

// A click shows every problem that is still there.
func TestToShow(t *testing.T) {
	f := newLiveFixture(t)
	const c1, c2 = "D/a (conflict Linux 2026-10-27 1432).txt", "b (conflict Linux 2026-10-27 1432).txt"
	for _, rel := range []string{"D/a.txt", c1, "b.txt", c2} {
		f.write(rel, "x", f.old)
	}
	o := f.open()
	var groups [][]string
	for _, rel := range o.conflicts {
		g := append([]string{rel}, o.copies[rel]...)
		groups = append(groups, g)
		if got := withCopies(folder{dir: f.local}, rel); !slices.Equal(got, g) {
			t.Errorf("withCopies(%q) = %q, want %q", rel, got, g)
		}
	}
	check := func(when string, need int, groups [][]string, want ...string) {
		t.Helper()
		for i := range want {
			want[i] = filepath.Join(f.local, want[i])
		}
		if got := toShow(folder{dir: f.local}, need, groups); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	check("two conflicts", 2, groups, "D/a.txt", c1, "b.txt", c2)
	os.Remove(filepath.Join(f.local, c1))
	check("one decided", 2, groups, "b.txt", c2)
	os.Remove(filepath.Join(f.local, "b.txt"))
	check("all decided", 2, groups, "D")
	check("not on this computer", 1, each([]string{"D/gone.pdf"}), "D")
	check("nor its folder", 1, each([]string{"X/Y/gone.pdf"}), "")
	check("nothing", 1, nil, "")

	var many []string
	for i := range maxShown + 3 {
		rel := fmt.Sprintf("many/%02d/f.txt", i)
		f.write(rel, "x", f.old)
		many = append(many, rel)
	}
	check("many folders", 1, each(many), slices.Clone(many[:maxShown])...)
}

func TestMessagesCanBeClicked(t *testing.T) {
	if !canShow {
		t.Skip("clicks do nothing here yet")
	}
	dm := &daemon{cfg: config.Config{Roots: []config.Root{{Name: "R", Path: t.TempDir()}}}}
	for _, m := range []notify.Message{
		dm.showing(notify.Message{}, "R", 1, nil), dm.showingLog(notify.Message{}), dm.showingHeld(notify.Message{}),
	} {
		if m.Open == nil || m.Action == "" {
			t.Errorf("message %+v opens nothing", m)
		}
	}
	if m := dm.showing(notify.Message{}, "unknown", 1, nil); m.Open != nil {
		t.Error("files of an unknown root can be opened")
	}
}

func TestListHeld(t *testing.T) {
	t.Setenv("CLOUDSYNC_STATE_DIR", t.TempDir())
	roots := []config.Root{{Name: "R"}}
	var b strings.Builder
	if err := listHeld(t.Context(), &b, roots, -1); err != nil || !strings.Contains(b.String(), "No deletes are waiting") {
		t.Errorf("nothing held: %q, %v", b.String(), err)
	}
}

func TestNamed(t *testing.T) {
	long := strings.Repeat("folder/", 12) + "a.txt"
	for _, c := range []struct {
		items []string
		want  string
	}{
		{[]string{"a.txt"}, "a.txt"},
		{[]string{"a.txt", "b.txt"}, "a.txt, b.txt"},
		{[]string{long}, long}, // a single one is always named
		{[]string{long, "b.txt", "c.txt"}, "3 files in R"},
	} {
		if got := named(c.items, "file", "R"); got != c.want {
			t.Errorf("named(%q) = %q, want %q", c.items, got, c.want)
		}
	}
}
