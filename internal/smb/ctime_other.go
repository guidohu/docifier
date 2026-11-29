//go:build !linux && !darwin

package smb

import (
	"os"
	"time"
)

func changeTime(os.FileInfo) time.Time { return time.Time{} }
