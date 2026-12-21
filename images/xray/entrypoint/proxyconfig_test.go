package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The text tasks/proxy-config.sh prints, for each kind of listen.
func TestProxyConfig(t *testing.T) {
	admin := "sudo "
	if runtime.GOOS == "windows" {
		admin = ""
	}
	pass := filepath.Join(t.TempDir(), "proxy_password")
	if err := os.WriteFile(pass, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XRAY_PROXY_PORT", "7890")
	t.Setenv("XRAY_PROXY_USER", "dotdash")
	t.Setenv("XRAY_PROXY_PASSWORD_FILE", pass)
	run := func(listen string, args ...string) (int, string, string) {
		t.Setenv("XRAY_PROXY_LISTEN", listen)
		var out, errw bytes.Buffer
		code := proxyConfigCmd(args, &out, &errw)
		return code, out.String(), errw.String()
	}

	code, out, _ := run("127.0.0.1", "print")
	want := "The port is on 127.0.0.1, for this machine alone, and asks for nothing:\nsocks5h://127.0.0.1:7890\nhttp://127.0.0.1:7890\n\nFor other devices: " + admin + "morzer config set listen=0.0.0.0, then run this again.\n"
	if code != 0 || out != want {
		t.Errorf("127.0.0.1: %d\n%s", code, out)
	}
	code, out, _ = run("0.0.0.0", "print", "192.0.2.10")
	if code != 0 || !strings.Contains(out, "socks5h://dotdash:s3cret@192.0.2.10:7890\nhttp://dotdash:s3cret@192.0.2.10:7890\n") ||
		!strings.Contains(out, "server 192.0.2.10, port 7890,\nusername dotdash, password s3cret.") ||
		!strings.HasSuffix(out, ":\n"+admin+"morzer secret rotate proxy_password\nThen run this again.\n") {
		t.Errorf("0.0.0.0 with an address: %d\n%s", code, out)
	}
	if _, out, _ = run("0.0.0.0", "print"); !strings.Contains(out, "@<this machine's address>:7890") {
		t.Errorf("0.0.0.0 alone:\n%s", out)
	}
	if _, out, _ = run("192.0.2.20", "print"); !strings.Contains(out, "@192.0.2.20:7890") {
		t.Errorf("one address:\n%s", out)
	}
	for _, addr := range []string{"2001:db8::10", "[2001:db8::10]"} {
		if _, out, _ = run("::", "print", addr); !strings.Contains(out, "@[2001:db8::10]:7890\n") ||
			!strings.Contains(out, "server 2001:db8::10, port 7890") {
			t.Errorf("IPv6 %s:\n%s", addr, out)
		}
	}
	if _, out, _ = run("::", "print"); !strings.Contains(out, "@<this machine's address>:7890") {
		t.Errorf(":: alone:\n%s", out)
	}
	if code, _, errw := run("127.0.0.1"); code != 2 || !strings.Contains(errw, "usage") {
		t.Errorf("no print: %d %s", code, errw)
	}
	t.Setenv("XRAY_PROXY_PASSWORD_FILE", filepath.Join(t.TempDir(), "none"))
	if code, _, _ := run("0.0.0.0", "print"); code != 1 {
		t.Errorf("no password file: %d", code)
	}
}
