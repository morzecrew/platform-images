package main

// xray-entrypoint proxy-config print [address] prints what a device needs to
// use a dotdash client's proxy port, as the client's tasks/proxy-config.sh
// prints it where a shell runs: the SOCKS5 and HTTP proxy URLs, with
// XRAY_PROXY_USER and the password in XRAY_PROXY_PASSWORD_FILE once
// XRAY_PROXY_LISTEN is not 127.0.0.1, and the output is then a credential.
// address is where devices reach this machine, for a port on 0.0.0.0.

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
)

func proxyConfigCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || len(args) > 2 || args[0] != "print" {
		fmt.Fprintln(stderr, "usage: xray-entrypoint proxy-config print [address]")
		return 2
	}
	listen, port, user := img.Get("XRAY_PROXY_LISTEN"), img.Get("XRAY_PROXY_PORT"), img.Get("XRAY_PROXY_USER")
	if listen == "" || port == "" || user == "" {
		fmt.Fprintln(stderr, "proxy-config: set XRAY_PROXY_LISTEN, XRAY_PROXY_PORT and XRAY_PROXY_USER")
		return 1
	}
	// An administrator's terminal on Windows; sudo elsewhere.
	admin := "sudo "
	if runtime.GOOS == "windows" {
		admin = ""
	}
	if listen == "127.0.0.1" {
		fmt.Fprintf(stdout, `The port is on 127.0.0.1, for this machine alone, and asks for nothing:
socks5h://127.0.0.1:%[1]s
http://127.0.0.1:%[1]s

For other devices: %[2]smorzer config set listen=0.0.0.0, then run this again.
`, port, admin)
		return 0
	}
	// Published on one address, that is where devices connect; on 0.0.0.0,
	// only the operator knows which of this machine's addresses they reach.
	host := listen
	if len(args) == 2 {
		host = args[1]
	} else if listen == "0.0.0.0" || listen == "::" {
		host = "<this machine's address>"
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	b, err := os.ReadFile(img.Get("XRAY_PROXY_PASSWORD_FILE"))
	if err != nil {
		fmt.Fprintln(stderr, "proxy-config: XRAY_PROXY_PASSWORD_FILE:", err)
		return 1
	}
	pass := strings.TrimRight(string(b), "\r\n")
	// An IPv6 address in brackets in a URL.
	at := host + ":" + port
	if strings.Contains(host, ":") {
		at = "[" + host + "]:" + port
	}
	fmt.Fprintf(stdout, `For devices on the network (as secret as a password):
socks5h://%[1]s:%[2]s@%[6]s
http://%[1]s:%[2]s@%[6]s

Or, for an app that asks for them apart: server %[3]s, port %[4]s,
username %[1]s, password %[2]s.

A new password, which every device then needs:
%[5]smorzer secret rotate proxy_password
Then run this again.
`, user, pass, host, port, admin, at)
	return 0
}
