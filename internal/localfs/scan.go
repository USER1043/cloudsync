// Package localfs reads a local sync root.
package localfs

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
	"unicode/utf16"

	"github.com/USER1043/cloudsync/internal/filter"
	"github.com/USER1043/cloudsync/internal/winname"
)

// File is a regular file that CloudSync would sync.
type File struct {
	Rel     string // true path: slash-separated, relative to the sync root, as in Drive
	Size    int64
	ModTime time.Time
}

// Result is everything Scan found under a sync root.
type Result struct {
	Files    []File
	Dirs     []string       // folders that are synced, including empty ones
	Repos    []string       // folders skipped because they are git repositories
	Ignored  []string       // entries skipped by ignore rules; folders end in "/"
	TooLarge []File         // files over the size limit
	Links    []string       // symlinks, junctions, devices and sockets: never synced
	Issues   []filter.Issue // entries that cannot be synced as they are

	// Matcher is the scan's matcher plus every .cloudsyncignore found, for
	// applying the same rules to the Drive side.
	Matcher *filter.Matcher
}

// RootMissingError is a sync root folder that doesn't exist, usually
// because it was moved or renamed, or is on a drive that isn't connected.
// It is not a reason to delete anything: the files are elsewhere.
type RootMissingError struct{ Root string }

func (e *RootMissingError) Error() string { return "sync root " + e.Root + " does not exist" }

// Unwrap lets errors.Is(err, fs.ErrNotExist) see it.
func (e *RootMissingError) Unwrap() error { return fs.ErrNotExist }

// maxRelPath keeps root-relative paths short enough to stay within Windows'
// 260-character limit once the root folder is prefixed.
const maxRelPath = 240

// Scan walks root and sorts every entry into synced files, skipped git
// repositories, ignored entries and issues. Besides m's rules it applies any
// .cloudsyncignore files it finds. It reads metadata and ignore files only.
//
// Every path in the Result is a true path. On Windows, names (a Map of
// stand-ins) turns stand-in names on disk back into true names and learns
// which local names are taken; on Linux it is nil.
func Scan(root string, m *filter.Matcher, names *winname.Map) (*Result, error) {
	info, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &RootMissingError{Root: root}
	}
	if err != nil {
		return nil, fmt.Errorf("sync root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("sync root %s is not a folder", root)
	}

	m = m.Clone()
	if err := loadIgnoreFile(m, root, ""); err != nil {
		return nil, err
	}
	res := &Result{Matcher: m}
	trueDirs := map[string]string{".": ""} // local path of each folder -> its true path
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if p == root {
			return err
		}
		localRel := relPath(root, p)
		dir := trueDirs[path.Dir(localRel)]
		name := names.Found(dir, filepath.Base(p))
		rel := joinRel(dir, name)
		if err != nil {
			res.Issues = append(res.Issues, filter.Issue{Rel: rel, Reason: err.Error()})
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		isDir := d.IsDir()
		if m.Match(rel, isDir) {
			if isDir {
				res.Ignored = append(res.Ignored, rel+"/")
				return fs.SkipDir
			}
			res.Ignored = append(res.Ignored, rel)
			return nil
		}
		if !isDir && !d.Type().IsRegular() {
			// Windows junctions (links to folders) are "irregular", but so
			// may be a real file stored in an unusual way: report that one.
			if d.Type()&fs.ModeIrregular != 0 {
				if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
					res.Issues = append(res.Issues, filter.Issue{Rel: rel, Reason: "unusual kind of file; not synced"})
					return nil
				}
			}
			res.Links = append(res.Links, rel)
			return nil
		}
		if reason := checkPath(rel, name); reason != "" {
			res.Issues = append(res.Issues, filter.Issue{Rel: rel, Reason: reason})
			if isDir {
				return fs.SkipDir
			}
			return nil
		}

		if isDir {
			if isRepo(p) {
				res.Repos = append(res.Repos, rel)
				return fs.SkipDir
			}
			res.Dirs = append(res.Dirs, rel)
			trueDirs[localRel] = rel
			// Rules in this folder's .cloudsyncignore apply to everything below it,
			// which WalkDir visits next.
			return loadIgnoreFile(m, p, rel)
		}
		fi, err := d.Info()
		if err != nil {
			res.Issues = append(res.Issues, filter.Issue{Rel: rel, Reason: err.Error()})
			return nil
		}
		f := File{Rel: rel, Size: fi.Size(), ModTime: fi.ModTime()}
		if m.TooLarge(f.Size) {
			res.TooLarge = append(res.TooLarge, f)
			return nil
		}
		res.Files = append(res.Files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// checkPath returns why rel, whose last name is name, cannot be synced, or "".
func checkPath(rel, name string) string {
	if reason := filter.CheckName(name); reason != "" {
		return reason
	}
	if n := len(utf16.Encode([]rune(rel))); n > maxRelPath {
		return fmt.Sprintf("path is %d characters long; it must stay under %d for Windows", n, maxRelPath)
	}
	return ""
}

// loadIgnoreFile adds the rules of dir's .cloudsyncignore, if it has one, to
// m. rel is dir relative to the sync root. A broken rule stops the scan
// rather than risk syncing files the user meant to skip.
func loadIgnoreFile(m *filter.Matcher, dir, rel string) error {
	b, err := os.ReadFile(filepath.Join(dir, filter.IgnoreFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return m.AddFile(rel, b)
}

// isRepo reports whether dir is a git repository or worktree. Worktrees and
// submodules use a .git file rather than a folder, so either counts.
func isRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func relPath(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

// MD5File returns the hex MD5 of a file, the checksum Google Drive reports.
func MD5File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
