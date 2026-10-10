package storage

import (
	"sort"
	"strings"
)

// MountRef is one folder of a set of folders: the name it is shown under
// (when there are several) and the identity of the tree it really is.
type MountRef struct {
	Name     string
	Identity string
}

// NewRemap returns a function that turns a path in the tree made from the
// old set of folders into the path of the same file in the tree made from the
// new set, so what was stored with the old paths (the search index, the review
// queue, undo history, past corrections) survives adding, removing and
// renaming folders. A folder counts as the same one when its Identity is the
// same, whatever its name. ok is false for a path in a folder that is gone.
//
// A set of one folder is not prefixed (that is how a single folder is used);
// from two on, each folder's paths start with its name. "." and "" both mean
// the top.
func NewRemap(oldSet, newSet []MountRef) func(path string) (string, bool) {
	prefix := func(set []MountRef, i int) string {
		if len(set) == 1 {
			return ""
		}
		return set[i].Name
	}
	newIndex := map[string]int{}
	for j, m := range newSet {
		newIndex[m.Identity] = j
	}
	type rule struct{ from, to string }
	var rules []rule
	for i, m := range oldSet {
		if j, ok := newIndex[m.Identity]; ok {
			rules = append(rules, rule{prefix(oldSet, i), prefix(newSet, j)})
		}
	}
	// Longest prefix first, so "a/b" is not taken for a path in "a".
	sort.SliceStable(rules, func(i, j int) bool { return len(rules[i].from) > len(rules[j].from) })

	return func(path string) (string, bool) {
		if path == "." {
			path = ""
		}
		for _, r := range rules {
			var rest string
			switch {
			case r.from == "":
				rest = path
			case path == r.from:
				rest = ""
			case strings.HasPrefix(path, r.from+"/"):
				rest = path[len(r.from)+1:]
			default:
				continue
			}
			if rest == "" {
				return r.to, true
			}
			return Join(r.to, rest), true
		}
		return "", false
	}
}
