//go:build windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The test binary stands in for Xray when XRAY_TEST_CHILD names a part:
// graceful ends on Ctrl+Break, stubborn never does, exec passes on through
// img.Exec. In TestMain, not init: Go on Windows delivers no console control
// event until package init is done.
func TestMain(m *testing.M) {
	mode := os.Getenv("XRAY_TEST_CHILD")
	switch mode {
	case "graceful", "stubborn":
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		fmt.Println("ready")
		if mode == "graceful" {
			<-c
			os.Exit(3)
		}
		time.Sleep(time.Hour)
		os.Exit(0)
	case "exec":
		img.Bin = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		img.Exec("/c", "exit 7")
	}
	os.Exit(m.Run())
}

// child starts the test binary as Xray is started, and waits for it to be
// ready for Ctrl+Break.
func child(t *testing.T, mode string) (*exec.Cmd, chan error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "XRAY_TEST_CHILD="+mode)
	cmd.SysProcAttr = childAttr()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
		_ = cmd.Process.Kill()
		t.Fatalf("the child said %q (%v)", line, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return cmd, done
}

func TestWindowsXrayBeside(t *testing.T) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		t.Fatal(err)
	}
	if img.Bin != filepath.Join(filepath.Dir(exe), "xray.exe") || ownGeo != filepath.Dir(exe) {
		t.Fatalf("xray %s and geodata %s, not beside %s", img.Bin, ownGeo, exe)
	}
}

// Ctrl+Break reaches Xray's own process group, not this one, and a kill
// follows once subStop has passed.
func TestWindowsStop(t *testing.T) {
	// As morzer's service runner does: Ctrl+Break needs a console.
	_, _, _ = syscall.NewLazyDLL("kernel32.dll").NewProc("AllocConsole").Call()

	cmd, done := child(t, "graceful")
	start := time.Now()
	stop(cmd, done)
	if code := cmd.ProcessState.ExitCode(); code != 3 || time.Since(start) >= subStop {
		t.Fatalf("graceful: exit %d after %v", code, time.Since(start))
	}

	cmd, done = child(t, "stubborn")
	start = time.Now()
	stop(cmd, done)
	if !cmd.ProcessState.Exited() || time.Since(start) < subStop {
		t.Fatalf("stubborn: %v after %v", cmd.ProcessState, time.Since(start))
	}
}

// The kill switch holds guests before Xray gets its Ctrl+Break, which takes the
// TUN's routes away.
func TestWindowsHoldBeforeStop(t *testing.T) {
	_, _, _ = syscall.NewLazyDLL("kernel32.dll").NewProc("AllocConsole").Call()
	cmd, done := child(t, "graceful")
	var asked string
	kill := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.URL.Path
		select {
		case <-done:
			t.Error("Xray was stopped before the kill switch answered")
		case <-time.After(300 * time.Millisecond):
		}
	}))
	defer kill.Close()
	t.Setenv("XRAY_KILLSWITCH", kill.Listener.Addr().String())
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	stop(cmd, done)
	if asked != "POST /hold" || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("asked %q, and Xray ended with %v", asked, cmd.ProcessState)
	}
}

// Windows has no exec: the server runs as a child, and its status is ours.
func TestWindowsExec(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "XRAY_TEST_CHILD=exec")
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("img.Exec: %v", err)
	}
}

// Geodata is copied into active/, never linked: the pinned file kept, the
// image's own for the other, and a fetched file over the one in use.
func TestWindowsGeodataCopied(t *testing.T) {
	own := t.TempDir()
	if err := os.WriteFile(filepath.Join(own, "geoip.dat"), []byte("own geoip"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer func(o string) { ownGeo = o }(ownGeo)
	ownGeo = own
	dir := geoSetup(t, "https://cdn.example/geosite.dat", "pinned data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), []byte("pinned data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := geodataPrepare(); err != nil || !geo[0].ready {
		t.Fatalf("prepare: %v, %+v", err, geo[0])
	}
	active := filepath.Join(dir, "active")
	copied := func(name, want string) {
		t.Helper()
		p := filepath.Join(active, name)
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("%s is not a file: %v, %v", p, fi, err)
		}
		if got := read(t, p); got != want {
			t.Fatalf("%s holds %q, not %q", p, got, want)
		}
	}
	copied("geosite.dat", "pinned data")
	copied("geoip.dat", "own geoip")

	tmp := filepath.Join(dir, ".geosite.dat-1")
	if err := os.WriteFile(tmp, []byte("new data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := install(geo[0], tmp); err != nil {
		t.Fatal(err)
	}
	copied("geosite.dat", "new data")
}

// The time zone and locale come from Windows, named through ICU, and an
// exit's IANA zone loads from the embedded tzdata.
func TestWindowsLocation(t *testing.T) {
	h := hostInfo("")
	if h.loc == nil || h.Timezone == "" || h.TimezoneError != "" || h.Locale == "" || h.LocaleOf != "system" {
		t.Fatalf("host: %+v", h)
	}
	t.Logf("time zone %s, locale %s", h.Timezone, h.Locale)
	if got := zoneSuggestion("Europe/Berlin"); got != `Set-TimeZone -Id "W. Europe Standard Time"` {
		t.Errorf("suggestion: %q", got)
	}
	if got := zoneSuggestion("Not/AZone"); got != "" {
		t.Errorf("suggestion for no zone: %q", got)
	}
	if _, err := time.LoadLocation("Asia/Tokyo"); err != nil {
		t.Errorf("no tzdata: %v", err)
	}
}

// A start fetches no subscription while its proxy, an inbound of this Xray,
// isn't up: Windows refuses a connection by an error number of its own.
func TestWindowsUnheard(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if unheard(addr) {
		t.Fatalf("%s is listened on, and was taken as unheard", addr)
	}
	_ = l.Close()
	if !unheard(addr) {
		t.Fatalf("nothing listens on %s, and it was not taken as unheard", addr)
	}
}
