//go:build linux || darwin

package smb

import (
	"os"
	"syscall"
	"time"
)

// changeTime is the file's inode change time, which (unlike the
// modification time) an SMB client cannot set.
func changeTime(info os.FileInfo) time.Time {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}
	}
	return ctime(st)
}
