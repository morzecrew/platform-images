package envconf

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The server's image path, not its name: a ping.exe elsewhere is not it.
func TestWindowsRunning(t *testing.T) {
	ping := filepath.Join(os.Getenv("SystemRoot"), "System32", "PING.EXE")
	im := &Image{Bin: ping}
	if im.running() {
		t.Skip("a ping runs already")
	}
	cmd := exec.Command(ping, "-n", "30", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if !im.running() {
		t.Fatal("running() does not see", ping)
	}
	if (&Image{Bin: filepath.Join(t.TempDir(), "ping.exe")}).running() {
		t.Fatal("running() takes another ping.exe for the server")
	}
}
