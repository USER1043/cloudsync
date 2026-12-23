package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/USER1043/cloudsync/internal/gdrive"
)

type statTrash struct {
	files   map[string]gdrive.File
	trashed []string
	refuse  bool
}

func (d *statTrash) Stat(_ context.Context, id string) (gdrive.File, error) { return d.files[id], nil }

func (d *statTrash) Trash(_ context.Context, id string) error {
	if d.refuse {
		return errors.New("not yours")
	}
	d.trashed = append(d.trashed, id)
	return nil
}

func TestTrashDuplicates(t *testing.T) {
	file := func(id, md5 string) gdrive.File { return gdrive.File{ID: id, Rel: "a.pdf", MD5: md5, Size: 5} }
	gone := file("one", "x")
	gone.Trashed = true
	for _, c := range []struct {
		name     string
		one, two gdrive.File // as they are now; "one" is the copy in use
		refuse   bool
		want     []string
		issues   int
	}{
		{"identical", file("one", "x"), file("two", "x"), false, []string{"two"}, 0},
		{"extra edited since", file("one", "x"), file("two", "y"), false, nil, 0},
		{"used one gone since", gone, file("two", "x"), false, nil, 0},
		{"Drive refuses", file("one", "x"), file("two", "x"), true, nil, 1},
	} {
		d := &statTrash{files: map[string]gdrive.File{"one": c.one, "two": c.two}, refuse: c.refuse}
		tree := &gdrive.Tree{Files: []gdrive.File{file("one", "x")}, Duplicates: []gdrive.File{file("two", "x")}}
		if err := trashDuplicates(t.Context(), io.Discard, tree, d); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(d.trashed, c.want) || len(tree.Issues) != c.issues {
			t.Errorf("%s: trashed %q, issues %v", c.name, d.trashed, tree.Issues)
		}
	}
}
