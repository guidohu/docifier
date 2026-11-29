//go:build unix

package store

import (
	"fmt"
	"os"
	"syscall"
)

// ownerOf describes who owns path and its permissions, e.g.
// "uid 0, gid 0 (drwxr-xr-x)", or "" if that cannot be found out.
func ownerOf(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("uid %d, gid %d (%s)", sys.Uid, sys.Gid, st.Mode().Perm()|st.Mode().Type())
}
