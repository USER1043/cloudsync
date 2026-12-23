package main

import (
	"context"
	"path"
	"path/filepath"
	"runtime"

	"github.com/USER1043/cloudsync/internal/config"
	"github.com/USER1043/cloudsync/internal/state"
	"github.com/USER1043/cloudsync/internal/winname"
)

// folder is a synced folder on this computer, for the few places that work
// on its files directly instead of through the engine. Paths are true paths,
// as in Drive; on Windows some files are stored under a stand-in name.
type folder struct {
	dir   string
	names *winname.Map // nil except on Windows
}

// folderOf returns root's folder with its stand-in names from db.
func folderOf(ctx context.Context, db *state.DB, root config.Root) (folder, error) {
	dir, err := root.LocalPath()
	if err != nil {
		return folder{}, err
	}
	names, err := loadNames(ctx, db, root.Name)
	return folder{dir, names}, err
}

// openFolder is folderOf for callers that don't have the state DB open.
func openFolder(ctx context.Context, root config.Root) (folder, error) {
	if runtime.GOOS != "windows" { // no stand-in names to look up
		return folderOf(ctx, nil, root)
	}
	db, err := peekState()
	if err != nil {
		return folder{}, err
	}
	if db != nil {
		defer db.Close()
	}
	return folderOf(ctx, db, root)
}

// abs is where the file with the true path rel is.
func (f folder) abs(rel string) string {
	return filepath.Join(f.dir, filepath.FromSlash(f.names.Local(rel)))
}

// absNew is where a file that doesn't exist yet can be stored as rel.
func (f folder) absNew(rel string) string {
	if f.names == nil || f.names.StandIn(rel) != "" {
		return f.abs(rel)
	}
	return filepath.Join(f.abs(parent(rel)), winname.Encode(path.Base(rel)))
}

// parent is the folder of rel, "" for the synced folder itself.
func parent(rel string) string {
	if dir := path.Dir(rel); dir != "." {
		return dir
	}
	return ""
}
