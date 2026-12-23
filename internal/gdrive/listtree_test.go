package gdrive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// treeClient serves a tree of 5 folders, each with 5 subfolders, each with a
// file. Folder "d3" also holds two files of the same name. bad, if set, is a
// folder Drive refuses to list.
func treeClient(t *testing.T, bad string, busiest *atomic.Int64) *Client {
	var busy atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := busy.Add(1)
		defer busy.Add(-1)
		for old := busiest.Load(); n > old && !busiest.CompareAndSwap(old, n); old = busiest.Load() {
		}
		id := strings.Split(r.URL.Query().Get("q"), "'")[1]
		time.Sleep(time.Duration(len(id)+int(id[len(id)-1])%5) * time.Millisecond) // answers arrive out of order
		w.Header().Set("Content-Type", "application/json")
		if id == bad {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":404,"message":"gone"}}`)
			return
		}
		var items []string
		add := func(id, name, mime string) {
			items = append(items, fmt.Sprintf(`{"id":%q,"name":%q,"mimeType":%q}`, id, name, mime))
		}
		if len(id) < 3 {
			for i := range 5 {
				add(fmt.Sprintf("%s%d", id, i), fmt.Sprintf("dir%d", i), folderMime)
			}
		}
		if len(id) == 3 {
			add("f"+id, "file.txt", "text/plain")
		}
		if id == "d3" {
			add("one", "same.txt", "text/plain")
			add("two", "same.txt", "text/plain")
		}
		fmt.Fprintf(w, `{"files":[%s]}`, strings.Join(items, ","))
	}))
	t.Cleanup(ts.Close)
	srv, err := drive.NewService(context.Background(), option.WithHTTPClient(ts.Client()), option.WithEndpoint(ts.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	return &Client{srv: srv}
}

func TestListTree(t *testing.T) {
	var busiest atomic.Int64
	c := treeClient(t, "", &busiest)
	first, err := c.ListTree(context.Background(), "d")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Folders) != 30 || len(first.Files) != 26 || len(first.Issues) != 1 {
		t.Errorf("%d folders, %d files, %d issues; want 30, 26, 1", len(first.Folders), len(first.Files), len(first.Issues))
	}
	if f := first.Files[len(first.Files)-1]; f.Rel != "dir4/dir4/file.txt" {
		t.Errorf("last file is %q", f.Rel)
	}
	for range 5 {
		again, err := c.ListTree(context.Background(), "d")
		if err != nil || !reflect.DeepEqual(first, again) {
			t.Fatalf("a second listing differs (err %v)", err)
		}
	}
	if n := busiest.Load(); n < 2 || n > listParallel {
		t.Errorf("%d requests at once, want 2 to %d", n, listParallel)
	}
}

func TestListTreeNeverPartial(t *testing.T) {
	var busiest atomic.Int64
	tree, err := treeClient(t, "d22", &busiest).ListTree(context.Background(), "d")
	if tree != nil || err == nil || !strings.Contains(err.Error(), `"/dir2/dir2"`) {
		t.Errorf("one folder failed: tree %v, err %v", tree, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tree, err = treeClient(t, "", &busiest).ListTree(ctx, "d")
	if tree != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: tree %v, err %v", tree, err)
	}
}

func TestSameNames(t *testing.T) {
	f := func(id, name, md5 string) *drive.File {
		return &drive.File{Id: id, Name: name, Md5Checksum: md5, Size: 5}
	}
	var tr Tree
	tr.sortOut([]*drive.File{f("1", "same", "x"), f("2", "same", "x"), f("3", "same", "x"),
		f("4", "mixed", "x"), f("5", "mixed", "x"), f("6", "mixed", "y"),
		f("7", "case", "x"), f("8", "Case", "x"),
		{Id: "9", Name: "dir", MimeType: folderMime}, {Id: "10", Name: "dir", MimeType: folderMime}}, "D")
	ids := func(fs []File) (out []string) {
		for _, f := range fs {
			out = append(out, f.ID)
		}
		return out
	}
	if got := ids(tr.Files); !slices.Equal(got, []string{"1", "4", "7", "8"}) {
		t.Errorf("files %q", got)
	}
	if got := ids(tr.Duplicates); !slices.Equal(got, []string{"2", "3"}) {
		t.Errorf("duplicates %q, want only names whose copies are all the same", got)
	}
	if len(tr.Issues) != 3 || len(tr.Folders) != 1 { // two of "mixed", one "dir"
		t.Errorf("issues %v, folders %v", tr.Issues, tr.Folders)
	}
	tr.Prefer(map[string]string{"D/same": "3", "D/mixed": "6"}) // the copy the state DB knows
	if got := ids(tr.Files); got[0] != "3" || got[1] != "4" {
		t.Errorf("after Prefer: files %q", got)
	}
	if got := ids(tr.Duplicates); !slices.Equal(got, []string{"2", "1"}) {
		t.Errorf("after Prefer: duplicates %q", got)
	}
}
