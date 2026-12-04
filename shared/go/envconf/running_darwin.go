package envconf

import (
	"os/exec"
	"strings"
)

// macOS has no /proc: ps lists each process's arguments, the first of
// which is the path an entrypoint starts the server by.
func (im *Image) running() bool {
	out, _ := exec.Command("/bin/ps", "-axo", "command=").Output()
	for _, line := range strings.Split(string(out), "\n") {
		if line == im.Bin || strings.HasPrefix(line, im.Bin+" ") {
			return true
		}
	}
	return false
}
