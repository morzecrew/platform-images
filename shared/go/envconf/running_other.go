//go:build !darwin && !windows

package envconf

import (
	"bytes"
	"os"
	"path/filepath"
)

// The server runs as PID 1, or as the child of an entrypoint that stays to
// supervise it: any process of the container's will do.
func (im *Image) running() bool {
	cmdlines, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range cmdlines {
		if b, err := os.ReadFile(p); err == nil && bytes.HasPrefix(b, []byte(im.Bin+"\x00")) {
			return true
		}
	}
	return false
}
