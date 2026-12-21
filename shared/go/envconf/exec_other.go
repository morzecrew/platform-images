//go:build !windows

package envconf

import (
	"fmt"
	"os"
	"syscall"
)

// Exec replaces this process with the server, given those arguments.
func (im *Image) Exec(args ...string) {
	err := syscall.Exec(im.Bin, append([]string{im.Bin}, args...), os.Environ())
	fmt.Fprintf(os.Stderr, "FATAL: exec %s: %v\n", im.Bin, err)
	os.Exit(1)
}
