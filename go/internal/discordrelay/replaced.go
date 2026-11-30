package discordrelay

import (
	"os"
	"time"
)

// Replaced reports that the file at path is no longer the one described by
// started and has been left alone long enough to be complete. A long-running
// process uses it to restart into a newly installed build of itself.
func Replaced(path string, started os.FileInfo) bool {
	now, err := os.Stat(path)
	if err != nil || (os.SameFile(started, now) && started.ModTime().Equal(now.ModTime())) {
		return false
	}
	return time.Since(now.ModTime()) > 2*time.Second
}
