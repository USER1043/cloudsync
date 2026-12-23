package reconcile

import (
	"slices"
	"testing"
	"time"

	"github.com/USER1043/cloudsync/internal/gdrive"
	"github.com/USER1043/cloudsync/internal/localfs"
	"github.com/USER1043/cloudsync/internal/state"
)

func bdirID(rel, id string) state.Item { return state.Item{Rel: rel, DriveID: id, IsDir: true} }

func TestReconcileMoves(t *testing.T) {
	t1 := t0.Add(time.Hour)
	tests := []struct {
		name       string
		local      []localfs.File
		localDirs  []string
		remote     []gdrive.File
		remoteDirs []gdrive.File
		base       []state.Item
		hash       map[string]string // local content by scan path
		want       string
		conflicts  int
	}{
		// Files.
		{name: "renamed here",
			local: []localfs.File{lfile("b", "v1", t0)}, remote: []gdrive.File{rfile("a", "id", "v1")},
			base: []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"b": "v1"},
			want: "a->b=move in Drive\n"},
		{name: "renamed in Drive",
			local: []localfs.File{lfile("a", "v1", t0)}, remote: []gdrive.File{rfile("b", "id", "v1")},
			base: []state.Item{base("a", "id", "v1", t0)},
			want: "a->b=move here\n"},
		{name: "renamed in Drive, edited here: move, then upload the edit",
			local: []localfs.File{lfile("a", "v2 longer", t1)}, remote: []gdrive.File{rfile("b", "id", "v1")},
			base: []state.Item{base("a", "id", "v1", t0)},
			want: "a->b=move here\nb=upload(id)\n"},
		{name: "renamed in Drive, touched here: hashed at its old path",
			local: []localfs.File{lfile("a", "v1", t1)}, remote: []gdrive.File{rfile("b", "id", "v1")},
			base: []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"a": "v1"},
			want: "a->b=move here\nb=record\n"},
		{name: "renamed here, edited in Drive: move, then download the edit",
			local: []localfs.File{lfile("b", "v1", t0)}, remote: []gdrive.File{rfile("a", "id", "v2")},
			base: []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"b": "v1"},
			want: "a->b=move in Drive\nb=download(id)\n"},
		{name: "renamed in Drive, deleted here: the rename wins",
			remote: []gdrive.File{rfile("b", "id", "v1")},
			base:   []state.Item{base("a", "id", "v1", t0)},
			want:   "a=forget\nb=download(id)\n"},
		{name: "renamed here, deleted in Drive: the rename wins",
			local: []localfs.File{lfile("b", "v1", t0)},
			base:  []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"b": "v1"},
			want: "a=forget\nb=upload\n"},
		{name: "renamed differently on both sides: both names kept",
			local: []localfs.File{lfile("c", "v1", t0)}, remote: []gdrive.File{rfile("b", "id", "v1")},
			base: []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"c": "v1"},
			want: "a=forget\nb=download(id)\nc=upload\n", conflicts: 1},
		{name: "renamed the same way on both sides",
			local: []localfs.File{lfile("b", "v1", t0)}, remote: []gdrive.File{rfile("b", "id", "v1")},
			base: []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"b": "v1"},
			want: "a=forget\nb=record\n"},
		{name: "renamed here onto a name taken in Drive: no move, both copies kept",
			local:  []localfs.File{lfile("b", "v1", t0)},
			remote: []gdrive.File{rfile("a", "id", "v1"), rfile("b", "id2", "other")},
			base:   []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"b": "v1"},
			want: "a=trash in Drive(id)\nb=conflict\n"},
		{name: "renamed in Drive onto a name taken here: no move, both copies kept",
			local:  []localfs.File{lfile("a", "v1", t0), lfile("b", "other", t0)},
			remote: []gdrive.File{rfile("b", "id", "v1")},
			base:   []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"b": "other"},
			want: "a=trash here\nb=conflict\n"},
		{name: "two identical files gone, one new: ambiguous, no move",
			local:  []localfs.File{lfile("d", "v1", t0)},
			remote: []gdrive.File{rfile("a", "ida", "v1"), rfile("c", "idc", "v1")},
			base:   []state.Item{base("a", "ida", "v1", t0), base("c", "idc", "v1", t0)}, hash: map[string]string{"d": "v1"},
			want: "a=trash in Drive(ida)\nc=trash in Drive(idc)\nd=upload\n"},
		{name: "renamed and edited here before a scan: not recognised",
			local: []localfs.File{lfile("b", "v2", t1)}, remote: []gdrive.File{rfile("a", "id", "v1")},
			base: []state.Item{base("a", "id", "v1", t0)}, hash: map[string]string{"b": "v2"},
			want: "a=trash in Drive(id)\nb=upload\n"},

		// Folders.
		{name: "folder renamed here: one move",
			local:     []localfs.File{lfile("E/x", "vx", t0), lfile("E/y", "vy", t0)},
			localDirs: []string{"E"},
			remote:    []gdrive.File{rfile("D/x", "idx", "vx"), rfile("D/y", "idy", "vy")}, remoteDirs: []gdrive.File{rdir("D", "dD")},
			base: []state.Item{bdirID("D", "dD"), base("D/x", "idx", "vx", t0), base("D/y", "idy", "vy", t0)},
			hash: map[string]string{"E/x": "vx", "E/y": "vy"},
			want: "D->E=move in Drive\n"},
		{name: "folder renamed here with a new file in it",
			local:     []localfs.File{lfile("E/x", "vx", t0), lfile("E/z", "new", t0)},
			localDirs: []string{"E"},
			remote:    []gdrive.File{rfile("D/x", "idx", "vx")}, remoteDirs: []gdrive.File{rdir("D", "dD")},
			base: []state.Item{bdirID("D", "dD"), base("D/x", "idx", "vx", t0)},
			hash: map[string]string{"E/x": "vx"},
			want: "D->E=move in Drive\nE/z=upload\n"},
		{name: "folder with a subfolder renamed here: one move",
			local:     []localfs.File{lfile("E/S/x", "vx", t0)},
			localDirs: []string{"E", "E/S"},
			remote:    []gdrive.File{rfile("D/S/x", "idx", "vx")}, remoteDirs: []gdrive.File{rdir("D", "dD"), rdir("D/S", "dS")},
			base: []state.Item{bdirID("D", "dD"), bdirID("D/S", "dS"), base("D/S/x", "idx", "vx", t0)},
			hash: map[string]string{"E/S/x": "vx"},
			want: "D->E=move in Drive\n"},
		{name: "folder renamed in Drive: one move",
			local: []localfs.File{lfile("D/x", "vx", t0)}, localDirs: []string{"D"},
			remote: []gdrive.File{rfile("E/x", "idx", "vx")}, remoteDirs: []gdrive.File{rdir("E", "dD")},
			base: []state.Item{bdirID("D", "dD"), base("D/x", "idx", "vx", t0)},
			want: "D->E=move here\n"},
		{name: "empty folder renamed in Drive",
			localDirs: []string{"D"}, remoteDirs: []gdrive.File{rdir("E", "dD")},
			base: []state.Item{bdirID("D", "dD")},
			want: "D->E=move here\n"},
		{name: "folder renamed here, one file deleted: files move one by one",
			local:     []localfs.File{lfile("E/x", "vx", t0)},
			localDirs: []string{"E"},
			remote:    []gdrive.File{rfile("D/x", "idx", "vx"), rfile("D/y", "idy", "vy")}, remoteDirs: []gdrive.File{rdir("D", "dD")},
			base: []state.Item{bdirID("D", "dD"), base("D/x", "idx", "vx", t0), base("D/y", "idy", "vy", t0)},
			hash: map[string]string{"E/x": "vx"},
			want: "D=trash in Drive(dD)\nD/y=trash in Drive(idy)\nE=create folder in Drive\nD/x->E/x=move in Drive\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := hasher(tc.hash)
			p := Reconcile(Input{Local: tc.local, LocalDirs: tc.localDirs, Remote: tc.remote, RemoteDirs: tc.remoteDirs,
				Base: tc.base, Hash: h})
			if got := summary(p); got != tc.want {
				t.Errorf("plan:\n%s\nwant:\n%s", got, tc.want)
			}
			if len(p.RenameConflicts) != tc.conflicts {
				t.Errorf("rename conflicts = %+v, want %d", p.RenameConflicts, tc.conflicts)
			}
		})
	}
}

// A folder holding a delete that waits for the owner is not moved whole:
// that would take the held file along, away from its hold.
func TestFolderMoveLeavesSkippedFiles(t *testing.T) {
	h, _ := hasher(map[string]string{"E/x": "vx"})
	p := Reconcile(Input{
		Local: []localfs.File{lfile("E/x", "vx", t0)}, LocalDirs: []string{"E"},
		Remote:     []gdrive.File{rfile("D/x", "idx", "vx"), rfile("D/held", "idh", "vh")},
		RemoteDirs: []gdrive.File{rdir("D", "dD")},
		Base:       []state.Item{bdirID("D", "dD"), base("D/x", "idx", "vx", t0), base("D/held", "idh", "vh", t0)},
		Skip:       func(rel string) bool { return rel == "D/held" },
		Hash:       h,
	})
	for _, a := range p.Actions {
		if (a.Dir && a.From != "") || a.Rel == "D/held" || a.Rel == "E/held" {
			t.Errorf("unexpected action %v %s -> %s", a.Op, a.From, a.Rel)
		}
	}
	if m := p.Of(MoveRemote); len(m) != 1 || m[0].Rel != "E/x" {
		t.Errorf("moves in Drive = %+v, want only E/x", m)
	}
}

// Moves are not deletes: renaming a big folder doesn't trip the guard.
func TestMovesDontTripGuard(t *testing.T) {
	var local []localfs.File
	var remote []gdrive.File
	base := []state.Item{bdirID("Old", "dOld")}
	hash := map[string]string{}
	for i := range 200 {
		c := string(rune('A'+i%26)) + string(rune('a'+i/26))
		local = append(local, lfile("New/"+c, c, t0))
		remote = append(remote, rfile("Old/"+c, "id"+c, c))
		base = append(base, state.Item{Rel: "Old/" + c, DriveID: "id" + c, Size: int64(len(c)), MD5: c, LocalMTime: t0.UnixNano()})
		hash["New/"+c] = c
	}
	h, _ := hasher(hash)
	p := Reconcile(Input{Local: local, LocalDirs: []string{"New"}, Remote: remote, RemoteDirs: []gdrive.File{rdir("Old", "dOld")},
		Base: base, Hash: h})
	if got := summary(p); got != "Old->New=move in Drive\n" {
		t.Fatalf("plan:\n%s", got)
	}
	if p.Held(DefaultGuard) {
		t.Error("the guard held a folder rename")
	}
	if i := slices.IndexFunc(p.Actions, func(a Action) bool { return a.Note != "200 files inside" }); i >= 0 {
		t.Errorf("note = %q", p.Actions[i].Note)
	}
}
