package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/filter"
	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/plan"
)

// firstReport is the first-sync report for a folder with the given files and
// a Drive folder with tree.
func firstReport(t *testing.T, files map[string]string, tree *gdrive.Tree) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := filter.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := localfs.Scan(dir, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	in := &inspection{root: config.Root{Name: "R", Remote: "CloudSync/R"}, local: dir, rootID: "root", scan: scan, tree: tree}
	in.planFirst()
	if n := len(in.plan.Of(plan.Upload)); n != len(files) {
		t.Errorf("%d uploads, want all %d files: the report must not change the plan", n, len(files))
	}
	var b bytes.Buffer
	printReport(&b, in, true, listLimit)
	return b.String()
}

func TestFirstReportElsewhere(t *testing.T) {
	const helloMD5 = "5d41402abc4b2a76b9719d911017c592" // of "hello"
	out := firstReport(t, map[string]string{"Report.pdf": "hello", "Maths&Stats/a.txt": "one"}, &gdrive.Tree{
		Files:   []gdrive.File{{Rel: "ReportV2.pdf", Size: 5, MD5: helloMD5}},
		Folders: []gdrive.File{{Rel: "Maths & Stats"}},
	})
	for _, want := range []string{
		"Same content under another path (here = in Drive) (1):\n  Report.pdf = ReportV2.pdf\n",
		"Folders with nearly the same name (here = in Drive) (1):\n  Maths&Stats/ = Maths & Stats/\n",
		"The first sync keeps both of each.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}

	out = firstReport(t, map[string]string{"a.txt": "one"}, &gdrive.Tree{})
	if strings.Contains(out, "Same content") || strings.Contains(out, "keeps both of each") {
		t.Errorf("report mentions doubles when there are none:\n%s", out)
	}
}

func TestPrintListCutOff(t *testing.T) {
	var b bytes.Buffer
	printList(&b, "Files", []string{"a", "b", "c"}, 2)
	if want := "\nFiles (3):\n  a\n  b\n  ... and 1 more (`cloudsync plan --all` lists them)\n"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}
