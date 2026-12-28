package plan

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
)

func TestSameContent(t *testing.T) {
	sums := map[string]string{
		"Report.pdf":     "report",
		"Old/slides.ppt": "slides",
		"a.jpg":          "photo",
		"b.jpg":          "photo",
		"other.txt":      "other",
		"both.txt":       "both",
		"copy.txt":       "both",
	}
	local := []localfs.File{
		{Rel: "Report.pdf", Size: 10},
		{Rel: "Old/slides.ppt", Size: 20},
		{Rel: "b.jpg", Size: 30},
		{Rel: "a.jpg", Size: 30},
		{Rel: "other.txt", Size: 10}, // same size as the report, different content
		{Rel: "empty.txt", Size: 0},
		{Rel: "unique.txt", Size: 99},
		{Rel: "locked.xlsx", Size: 20},
		{Rel: "both.txt", Size: 40},
		{Rel: "copy.txt", Size: 40}, // a copy of a file both sides have at the same path
		{Rel: "nosum.txt", Size: 50},
	}
	remote := []gdrive.File{
		{Rel: "ReportV2.pdf", Size: 10, MD5: "report"},
		{Rel: "New/slides.ppt", Size: 20, MD5: "slides"},
		{Rel: "z.jpg", Size: 30, MD5: "photo"},
		{Rel: "y.jpg", Size: 30, MD5: "photo"},
		{Rel: "blank.txt", Size: 0, MD5: "empty"},
		{Rel: "both.txt", Size: 40, MD5: "both"},
		{Rel: "unknown.txt", Size: 50}, // Drive gives no checksum
	}
	var hashed []string
	hash := func(rel string) (string, error) {
		hashed = append(hashed, rel)
		if rel == "locked.xlsx" {
			return "", errors.New("file is open in another program")
		}
		return sums[rel], nil
	}
	p := FirstSync(local, remote, hash)
	before := slices.Clone(p.Items)
	hashed = nil

	groups, unread := p.SameContent(remote, hash)
	want := []Group{
		{Here: []string{"Old/slides.ppt"}, Drive: []string{"New/slides.ppt"}},
		{Here: []string{"Report.pdf"}, Drive: []string{"ReportV2.pdf"}},
		{Here: []string{"a.jpg", "b.jpg"}, Drive: []string{"y.jpg", "z.jpg"}},
	}
	if !reflect.DeepEqual(groups, want) {
		t.Errorf("groups = %+v, want %+v", groups, want)
	}
	if len(unread) != 1 || unread[0].Rel != "locked.xlsx" || unread[0].Note == "" {
		t.Errorf("unread = %+v, want locked.xlsx with a reason", unread)
	}
	for _, rel := range []string{"empty.txt", "unique.txt", "both.txt", "copy.txt", "nosum.txt"} {
		if slices.Contains(hashed, rel) {
			t.Errorf("hashed %s, which has no possible match", rel)
		}
	}
	if !slices.Equal(p.Items, before) {
		t.Error("the report changed the plan")
	}
}

func TestSimilarFolders(t *testing.T) {
	tests := []struct {
		name        string
		here, drive []string
		want        []Group
	}{
		{"spaces and punctuation", []string{"Maths&Stats"}, []string{"Maths & Stats"},
			[]Group{{[]string{"Maths&Stats"}, []string{"Maths & Stats"}}}},
		{"case", []string{"notes"}, []string{"Notes"}, []Group{{[]string{"notes"}, []string{"Notes"}}}},
		{"inside a shared folder", []string{"Uni", "Uni/Sem-1"}, []string{"Uni", "Uni/Sem 1"},
			[]Group{{[]string{"Uni/Sem-1"}, []string{"Uni/Sem 1"}}}},
		{"only the outermost", []string{"A-B", "A-B/x", "A-B/x/y"}, []string{"A B", "A B/x", "A B/x/y"},
			[]Group{{[]string{"A-B"}, []string{"A B"}}}},
		{"several on one side", []string{"A_B", "A-B"}, []string{"A B"},
			[]Group{{[]string{"A-B", "A_B"}, []string{"A B"}}}},
		{"both sides have both", []string{"A-B", "A B"}, []string{"A-B", "A B"}, nil},
		{"both sides have one", []string{"A-B", "A B"}, []string{"A B"}, nil},
		{"different digits", []string{"Sem 1"}, []string{"Sem 2"}, nil},
		{"different parents", []string{"X/Notes"}, []string{"Y/Notes"}, nil},
		{"no letters", []string{"++"}, []string{"--"}, nil},
		{"vowel signs count", []string{"कि"}, []string{"का"}, nil},
		{"empty Drive", []string{"A"}, nil, nil},
	}
	for _, tt := range tests {
		if got := SimilarFolders(tt.here, tt.drive); !slices.EqualFunc(got, tt.want, func(a, b Group) bool { return reflect.DeepEqual(a, b) }) {
			t.Errorf("%s: got %+v, want %+v", tt.name, got, tt.want)
		}
	}
}
