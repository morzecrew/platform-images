package envconf

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
)

// Exec runs the server, given those arguments, and exits with its status:
// Windows has no exec. The server is in this process's console group, so
// Ctrl+C and Ctrl+Break reach it as they reach this process, which only
// waits for it to end.
func (im *Image) Exec(args ...string) {
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	cmd := exec.Command(im.Bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: start %s: %v\n", im.Bin, err)
		os.Exit(1)
	}
	_ = cmd.Wait()
	os.Exit(cmd.ProcessState.ExitCode())
}
