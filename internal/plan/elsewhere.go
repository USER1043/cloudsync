package plan

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/USER1043/cloudsync/internal/gdrive"
)

// Group is a set of paths that look like the same file or folder under
// different names: some only on this computer, the others only in Drive.
type Group struct {
	Here  []string
	Drive []string
}

// SameContent finds files that p, a first-sync plan, would copy in both
// directions although their content is the same: an upload and a download of
// equal size and MD5. It only reports them, since copies can be deliberate.
//
// Empty files are left out, and only uploads the size of some download are
// hashed. The uploads that could not be read are returned as unread, with the
// reason as their Note.
func (p *Plan) SameContent(remote []gdrive.File, hash Hasher) (groups []Group, unread []Item) {
	type key struct {
		size int64
		md5  string
	}
	downloads := make(map[string]bool)
	for _, it := range p.Of(Download) {
		downloads[it.Rel] = true
	}
	inDrive := make(map[key][]string)
	sizes := make(map[int64]bool)
	for _, f := range remote {
		if downloads[f.Rel] && f.Size > 0 && f.MD5 != "" {
			k := key{f.Size, f.MD5}
			inDrive[k] = append(inDrive[k], f.Rel)
			sizes[f.Size] = true
		}
	}
	here := make(map[key][]string)
	for _, it := range p.Of(Upload) {
		if !sizes[it.Size] {
			continue
		}
		sum, err := hash(it.Rel)
		if err != nil {
			it.Note = err.Error()
			unread = append(unread, it)
			continue
		}
		k := key{it.Size, sum}
		here[k] = append(here[k], it.Rel)
	}
	return pair(here, inDrive), unread
}

// SimilarFolders finds folders that are only here and only in Drive, and
// whose paths differ only in case, spaces or punctuation. Folders inside a
// pair are left out. here and drive are all the folders of each side.
func SimilarFolders(here, drive []string) []Group {
	onlyHere, onlyDrive := without(here, drive), without(drive, here)
	groups := pair(onlyHere, onlyDrive)
	return slices.DeleteFunc(groups, func(g Group) bool {
		k := looseKey(g.Here[0])
		for i := strings.LastIndexByte(k, '/'); i >= 0; i = strings.LastIndexByte(k, '/') {
			k = k[:i]
			if len(onlyHere[k]) > 0 && len(onlyDrive[k]) > 0 {
				return true
			}
		}
		return false
	})
}

// without returns the paths of a that are not in b, by looseKey.
func without(a, b []string) map[string][]string {
	inB := make(map[string]bool, len(b))
	for _, rel := range b {
		inB[rel] = true
	}
	out := make(map[string][]string)
	for _, rel := range a {
		if !inB[rel] {
			k := looseKey(rel)
			out[k] = append(out[k], rel)
		}
	}
	return out
}

// looseKey is rel in lower case with only the letters and digits of each
// name. A name that has none stays as it is.
func looseKey(rel string) string {
	names := strings.Split(rel, "/")
	for i, name := range names {
		k := strings.Map(func(r rune) rune {
			// Marks are the vowel signs and accents of many scripts.
			if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, name)
		if k != "" {
			names[i] = k
		}
	}
	return strings.Join(names, "/")
}

// pair makes a Group of every key found on both sides, sorted by path.
func pair[K comparable](here, drive map[K][]string) []Group {
	var out []Group
	for k, h := range here {
		if d := drive[k]; len(d) > 0 {
			out = append(out, Group{Here: slices.Sorted(slices.Values(h)), Drive: slices.Sorted(slices.Values(d))})
		}
	}
	slices.SortFunc(out, func(a, b Group) int { return cmp.Compare(a.Here[0], b.Here[0]) })
	return out
}
