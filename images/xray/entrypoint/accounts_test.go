package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// Throwaway passwords of the shapes an operator generates: hex, and
// base64 with its + / = and a # that a comment does not take.
const (
	passA = "0f3c9a7e5b2d4c6a8e1f0b3d5c7a9e2f"
	passB = "Zx+3/q#9Lm=Tr8Wv2Kp7Yd4="
)

// What the http and socks inbounds both take: the one list, comments and
// blank lines skipped, each machine's name after its login a comment.
func TestAccounts(t *testing.T) {
	dir := t.TempDir()
	list := write(t, filepath.Join(dir, "users"), "# <user>:<password> [# machine]\r\n\n  relay-1:"+passA+"   # relay-1.example.net\r\n\tsrv.a_b:"+passB+"\t#\n# old:"+passA+"\n", 0o400)
	src := write(t, filepath.Join(dir, "c.json"), `{"inbounds": [
		{"protocol": "http", "settings": {"accounts": {"$accounts": "`+list+`"}}},
		{"protocol": "socks", "settings": {"auth": "password", "accounts": {"$accounts": "`+list+`"}, "udp": false}}
	]}`, 0o600)
	c, err := resolveFile(src)
	if err != nil {
		t.Fatal(err)
	}
	accts := `[{"user":"relay-1","pass":"` + passA + `"},{"user":"srv.a_b","pass":"` + passB + `"}]`
	want := `{"inbounds":[{"protocol":"http","settings":{"accounts":` + accts + `}},{"protocol":"socks","settings":{"accounts":` + accts + `,"auth":"password","udp":false}}]}` + "\n"
	if string(c.Out) != want {
		t.Errorf("resolved\n got %s\nwant %s", c.Out, want)
	}
	wantRefs := []envconf.Ref{
		{Path: "inbounds[0].settings.accounts", Kind: "$accounts", File: list, Note: "(2 accounts)"},
		{Path: "inbounds[1].settings.accounts", Kind: "$accounts", File: list, Note: "(2 accounts)"},
	}
	if !slices.Equal(c.Refs, wantRefs) {
		t.Errorf("refs = %v, want %v", c.Refs, wantRefs)
	}
	if !slices.Equal(c.Values, []string{"relay-1", passA, "srv.a_b", passB, "relay-1", passA, "srv.a_b", passB}) {
		t.Errorf("values to redact = %q", c.Values)
	}
	var b bytes.Buffer
	img.Summary(&b, "Xray 26.11.9", []*envconf.Config{c})
	if line := "inbounds[0].settings.accounts <- $accounts " + list + " (2 accounts)   (" + src + ")"; !strings.Contains(b.String(), line) {
		t.Errorf("summary lacks %q:\n%s", line, b.String())
	}
	for _, s := range []string{passA, passB} {
		if strings.Contains(b.String(), s) {
			t.Errorf("summary carries a password:\n%s", b.String())
		}
	}

	// The bounds, every allowed character, and a list of one.
	user := "a" + strings.Repeat("z9._-", 12) + "abc"
	pass := strings.Repeat("!", 20)
	edge := write(t, filepath.Join(dir, "edge"), user+":"+pass+"\n", 0o400)
	r, err := accounts(edge)
	if err != nil || len(user) != 64 || r.Note != "(1 account)" || !slices.Equal(r.Value.([]account), []account{{user, pass}}) {
		t.Errorf("a 64-character user and a 20-character password: %+v, %v", r, err)
	}
	visible := ""
	for c := '!'; c <= '~'; c++ {
		if c != ':' {
			visible += string(c)
		}
	}
	long := strings.Repeat(visible, 3)[:255]
	if a, err := parseAccounts("0:" + long); err != nil || a[0].Pass != long {
		t.Errorf("a 255-byte password of every visible character but a colon: %v", err)
	}
}

// Each refusal names the file and the line, and the values carry fragments
// that must not appear in the error.
func TestAccountsRefusals(t *testing.T) {
	dir := t.TempDir()
	const secret = "s3cret-9c2e-7f3a-41bd-"
	for _, tc := range []struct{ name, content, want string }{
		{"a password with a space", "relay-1:" + secret + " x" + passA, "line 1: more than \"user:password\" before a comment"},
		{"a comment with no whitespace before its # is part of the password", "relay-1:sh0rt#c", "line 1: the password is shorter than 20 characters"},
		{"two logins on a line", "relay-1:" + passA + " relay-2:" + passB, "line 1: more than \"user:password\" before a comment"},
		{"a no-break space", "relay-1:" + secret + "\u00a0" + passA, "line 1: more than \"user:password\" before a comment"},
		{"no colon", "# a\nrelay-1" + secret, "line 2: no colon"},
		{"an empty user", ":" + passA + secret, "line 1: the user is not 1 to 64"},
		{"a user in capitals", "Relay-1:" + passA + secret, "line 1: the user is not 1 to 64"},
		{"a user starting with a dot", ".relay:" + passA + secret, "line 1: the user is not 1 to 64"},
		{"a user starting with a hyphen", "-relay:" + passA + secret, "line 1: the user is not 1 to 64"},
		{"a user with an @", "relay@1:" + passA + secret, "line 1: the user is not 1 to 64"},
		{"a user of 65 characters", strings.Repeat("r", 65) + ":" + passA + secret, "line 1: the user is not 1 to 64"},
		{"an empty password", "relay-1:", "line 1: the password is shorter than 20 characters"},
		{"a password of 19 characters", "relay-1:" + secret[:19], "line 1: the password is shorter than 20 characters"},
		{"a password of 256 bytes", "relay-1:" + strings.Repeat(secret, 12)[:256], "line 1: the password is longer than 255 bytes"},
		{"a password with a colon", "relay-1:" + secret + ":" + passA, "line 1: the password holds a colon or a character that is not visible ASCII"},
		{"a password that is not ASCII", "relay-1:" + secret + "\u00e9" + passA, "line 1: the password holds a colon or a character that is not visible ASCII"},
		{"a password with a control character", "relay-1:" + secret + "\x07" + passA, "line 1: the password holds a colon or a character that is not visible ASCII"},
		{"the same user twice", "relay-1:" + passA + secret + "\n\nrelay-1:" + passB + secret, "line 3: the user is the one on line 1"},
		{"only comments", "# relay-1:" + passA + secret + "\n\n", "lists no account"},
		{"empty", "", "lists no account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := write(t, filepath.Join(dir, "users"), tc.content, 0o600)
			src := write(t, filepath.Join(dir, "c.json"), `{"inbounds": [{"protocol": "http", "settings": {"accounts": {"$accounts": "`+list+`"}}}]}`, 0o600)
			_, err := resolveFile(src)
			if err == nil || !strings.Contains(err.Error(), "inbounds[0].settings.accounts: "+list+" "+tc.want) {
				t.Fatalf("err = %v\nwant %q", err, tc.want)
			}
			for _, s := range []string{"relay", "Relay", "rrrr", "s3cret", "9c2e", passA[:8], passB[:8], "sh0rt"} {
				if strings.Contains(err.Error(), s) {
					t.Errorf("error %q carries %q", err, s)
				}
			}
		})
	}
	src := write(t, filepath.Join(dir, "c.json"), `{"settings": {"accounts": {"$accounts": "/run/secrets/users", "user": "x"}}}`, 0o600)
	if _, err := resolveFile(src); err == nil || !strings.Contains(err.Error(), `an object holding "$accounts" holds nothing else, and this one also holds user`) {
		t.Errorf("beside another key: err = %v", err)
	}
	src = write(t, filepath.Join(dir, "c.json"), `{"settings": {"accounts": {"$accounts": "users"}}}`, 0o600)
	if _, err := resolveFile(src); err == nil || !strings.Contains(err.Error(), `"$accounts" must be an absolute path`) {
		t.Errorf("a relative path: err = %v", err)
	}
}

// A list Xray would ignore is refused before it starts: a socks inbound
// without "auth": "password" serves anyone, and a list anywhere but an http
// or socks inbound's settings.accounts asks no one for a login.
func TestAccountsPlacement(t *testing.T) {
	lists := t.TempDir()
	list := write(t, filepath.Join(lists, "users"), "relay-1:"+passA+"\n", 0o600)
	ref := `{"$accounts": "` + list + `"}`
	for _, tc := range []struct{ name, config, want string }{
		{"a socks inbound without auth", `{"inbounds": [{"protocol": "socks", "settings": {"accounts": ` + ref + `}}]}`, `inbounds[0].settings.accounts: a socks inbound with "$accounts" needs "auth": "password"`},
		{"a socks inbound with noauth", `{"inbounds": [{"protocol": "http", "settings": {"accounts": ` + ref + `}}, {"protocol": "socks", "settings": {"auth": "noauth", "accounts": ` + ref + `}}]}`, `inbounds[1].settings.accounts: a socks inbound with "$accounts" needs "auth": "password"`},
		{"another protocol", `{"inbounds": [{"protocol": "dokodemo-door", "settings": {"accounts": ` + ref + `}}]}`, `"$accounts" goes in an http or socks inbound, and this one's protocol is dokodemo-door`},
		{"an outbound", `{"outbounds": [{"protocol": "socks", "settings": {"accounts": ` + ref + `}}]}`, `outbounds[0].settings.accounts: "$accounts" goes in an http or socks inbound's settings.accounts`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "c.json"), tc.config, 0o600)
			if _, err := resolveDir(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v\nwant %q", err, tc.want)
			}
		})
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "c.json"), `{"inbounds": [{"protocol": "http", "settings": {"accounts": `+ref+`}}, {"protocol": "socks", "settings": {"auth": "password", "accounts": `+ref+`}}]}`, 0o600)
	if _, err := resolveDir(dir); err != nil {
		t.Fatal(err)
	}
}
