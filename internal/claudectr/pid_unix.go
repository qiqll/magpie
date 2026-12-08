//go:build unix

package claudectr

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// RunPID is the pid in its container of the run whose id is id, in the
// account's run folder runRoot; 0 when not known (not started, over). The
// folder is the container's to write: the file is read only when it is
// one, never through a link, and only a number is taken from it.
func RunPID(runRoot, id string) int {
	if !runIDRe.MatchString(id) {
		return 0
	}
	f, err := os.OpenFile(filepath.Join(runRoot, pidPrefix+id), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	b := make([]byte, 16)
	n, _ := f.Read(b)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b[:n])))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}
