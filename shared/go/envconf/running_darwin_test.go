package envconf

import (
	"os/exec"
	"testing"
)

func TestRunningOnDarwin(t *testing.T) {
	im := &Image{Bin: "/bin/sleep"}
	if im.running() {
		t.Skip("a /bin/sleep runs already")
	}
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if !im.running() {
		t.Fatal("running() does not see /bin/sleep")
	}
}
