package app

import (
	"os"
	"sort"
	"strings"
)

func mkdirAll(path string) error { return os.MkdirAll(path, 0o755) }

func sortEntries(e []BrowseEntry) {
	sort.Slice(e, func(i, j int) bool { return strings.ToLower(e[i].Name) < strings.ToLower(e[j].Name) })
}
