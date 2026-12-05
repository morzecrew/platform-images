package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runDial(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = dialCmd(args, &out, &errb)
	return code, out.String(), errb.String()
}

// listen accepts on addr, counting the connections, till the test ends.
func listen(t *testing.T, network, addr string) (net.Listener, chan struct{}) {
	t.Helper()
	l, err := net.Listen(network, addr)
	if err != nil {
		t.Skipf("no %s listener here: %v", network, err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan struct{}, 16)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
			got <- struct{}{}
		}
	}()
	return l, got
}

func TestDialConnects(t *testing.T) {
	// A proxy in every setting, which would refuse it: dial reads none.
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(k, "socks5://127.0.0.1:1")
	}
	l4, got4 := listen(t, "tcp4", "127.0.0.1:0")
	port := strconv.Itoa(l4.Addr().(*net.TCPAddr).Port)
	for _, c := range []struct {
		name, target string
		got          chan struct{}
	}{
		{"an IPv4 address", l4.Addr().String(), got4},
		// Whichever address localhost has first, the IPv4 one takes it.
		{"a name", "localhost:" + port, got4},
	} {
		code, out, stderr := runDial("-tries", "3", c.target)
		if _, err := strconv.ParseUint(strings.TrimSuffix(out, "\n"), 10, 64); code != 0 || err != nil || !strings.HasSuffix(out, "\n") {
			t.Fatalf("%s: exit %d, stdout %q, not one line of milliseconds: %s", c.name, code, out, stderr)
		}
		for i := range 3 {
			select {
			case <-c.got:
			case <-time.After(2 * time.Second):
				t.Fatalf("%s: %d connects reached the listener, not 3", c.name, i)
			}
		}
	}

	l6, got6 := listen(t, "tcp6", "[::1]:0")
	if code, out, stderr := runDial("-tries", "1", l6.Addr().String()); code != 0 || out == "" {
		t.Fatalf("an IPv6 address in brackets: exit %d, stdout %q: %s", code, out, stderr)
	}
	select {
	case <-got6:
	case <-time.After(2 * time.Second):
		t.Fatal("the IPv6 connect never reached the listener")
	}
}

func TestDialRefused(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	code, out, stderr := runDial(addr)
	if code != 1 || out != "" || stderr != "dial: "+addr+": connect: connection refused, 3 tries\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, stderr)
	}
}

// fullListener is a listener on loopback that never accepts, its backlog 0:
// once one connect fills it, the kernel drops the next one's SYN, and the
// connect waits for an answer that never comes.
func fullListener(t *testing.T) string {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", sa.(*syscall.SockaddrInet4).Port)
	for range 8 {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return addr
		}
		if err != nil {
			t.Skipf("this kernel answers a connect to a full backlog: %v", err)
		}
		t.Cleanup(func() { c.Close() })
	}
	t.Skip("this kernel never let the backlog fill")
	return ""
}

func TestDialTimeout(t *testing.T) {
	addr := fullListener(t)
	start := time.Now()
	code, out, stderr := runDial("-timeout", "300ms", "-tries", "2", addr)
	if code != 1 || out != "" || stderr != "dial: "+addr+": no answer within 300ms, 2 tries\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	if took := time.Since(start); took < 600*time.Millisecond || took > 3*time.Second {
		t.Errorf("two tries of 300ms took %s", took)
	}
}

// A label of 64 characters, which no DNS name has: Go refuses it without a
// query, so no resolver that answers every name can make it one.
func TestDialUnresolved(t *testing.T) {
	name := strings.Repeat("a", 64) + ".test"
	if code, out, stderr := runDial("-timeout", "2s", name+":443"); code != 1 || out != "" || !strings.HasPrefix(stderr, "dial: "+name+": ") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, stderr)
	}
}

func TestDialUsage(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"127.0.0.1:1", "127.0.0.1:2"},
		{"127.0.0.1"},
		{":443"},
		{"::1:443"},
		{"127.0.0.1:0"},
		{"127.0.0.1:65536"},
		{"127.0.0.1:https"},
		{"-tries", "0", "127.0.0.1:443"},
		{"-timeout", "0s", "127.0.0.1:443"},
		{"-bogus", "127.0.0.1:443"},
	} {
		if code, out, stderr := runDial(args...); code != 2 || out != "" || !strings.Contains(stderr, "usage: xray-entrypoint dial") {
			t.Errorf("%q: exit %d, stdout %q: %s", args, code, out, stderr)
		}
	}
}
