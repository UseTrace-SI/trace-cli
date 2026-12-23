//go:build !linux && !darwin

package engine

import (
	"os"
	"time"
)

// renameSetsChangeTime: a moved file keeps the time changeTime returns, so an
// old time does not say that the file was already there.
const renameSetsChangeTime = false

func changeTime(info os.FileInfo) time.Time { return info.ModTime() }
