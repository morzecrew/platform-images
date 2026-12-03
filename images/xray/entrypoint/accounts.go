package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// One login as Xray's http and socks inbounds take it, under "accounts".
type account struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

// A user is a machine's name as a login, lowercase so two lines can't name
// one machine in two cases.
var accountUserRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// accounts resolves {"$accounts": path}: the accounts of an http or socks
// inbound, one "user:password" per line, so each machine has a login of its
// own and one is revoked by deleting its line. Both inbounds take the same
// array. Neither asks for a login once it has no account, so a list that
// comes to none is refused rather than opening the proxy to anyone.
func accounts(name string) (envconf.Resolution, error) {
	s, err := envconf.ReadSecret(name)
	if err != nil {
		return envconf.Resolution{}, err
	}
	list, err := parseAccounts(s)
	if err != nil {
		return envconf.Resolution{}, err
	}
	r := envconf.Resolution{Value: list, Note: fmt.Sprintf("(%d accounts)", len(list))}
	if len(list) == 1 {
		r.Note = "(1 account)"
	}
	for _, a := range list {
		r.Secrets = append(r.Secrets, a.User, a.Pass)
	}
	return r, nil
}

// The errors name a line, never a user or a password. A password is 20 to
// 255 visible ASCII characters other than a colon: the user ends at the
// first colon, as HTTP Basic splits it, 255 bytes is a SOCKS5 login's most
// (RFC 1929), and a whitespace or control character in one is a paste gone
// wrong more often than not. What follows the password, after whitespace,
// may only be a comment, such as the machine's name.
func parseAccounts(s string) ([]account, error) {
	var list []account
	userLine := map[string]int{}
	for i, line := range strings.Split(s, "\n") {
		n, line := i+1, strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) > 1 && !strings.HasPrefix(f[1], "#") {
			return nil, fmt.Errorf(`line %d: more than "user:password" before a comment, which starts with #, and a password holds no whitespace`, n)
		}
		user, pass, ok := strings.Cut(f[0], ":")
		switch {
		case !ok:
			return nil, fmt.Errorf(`line %d: no colon, where an account is "user:password"`, n)
		case !accountUserRE.MatchString(user):
			return nil, fmt.Errorf("line %d: the user is not 1 to 64 of a-z 0-9 . _ -, starting with a letter or a digit", n)
		case len(pass) < 20:
			return nil, fmt.Errorf("line %d: the password is shorter than 20 characters", n)
		case len(pass) > 255:
			return nil, fmt.Errorf("line %d: the password is longer than 255 bytes, a SOCKS5 login's most", n)
		case strings.IndexFunc(pass, func(r rune) bool { return r < '!' || r > '~' || r == ':' }) >= 0:
			return nil, fmt.Errorf("line %d: the password holds a colon or a character that is not visible ASCII", n)
		}
		if first, ok := userLine[user]; ok {
			return nil, fmt.Errorf("line %d: the user is the one on line %d", n, first)
		}
		userLine[user] = n
		list = append(list, account{User: user, Pass: pass})
	}
	if len(list) == 0 {
		return nil, errors.New("lists no account: every line is blank or a comment, and an inbound with no account asks no one for a login")
	}
	return list, nil
}

// The inbound an $accounts reference fills, as its path names it.
var accountsPathRE = regexp.MustCompile(`^inbounds\[(\d+)\]\.settings\.accounts$`)

// accountsCheck refuses a config whose accounts would not be asked for: a
// list outside an http or socks inbound's settings.accounts, or a socks
// inbound without "auth": "password", which Xray would serve to anyone with
// its accounts ignored. An http inbound asks for a login once it has one.
func accountsCheck(c *envconf.Config) error {
	for _, r := range c.Refs {
		if r.Kind != "$accounts" {
			continue
		}
		m := accountsPathRE.FindStringSubmatch(r.Path)
		if m == nil {
			return fmt.Errorf(`%s: %s: "$accounts" goes in an http or socks inbound's settings.accounts`, c.Src, r.Path)
		}
		i, _ := strconv.Atoi(m[1])
		in, _ := c.Doc.(map[string]any)["inbounds"].([]any)[i].(map[string]any)
		settings, _ := in["settings"].(map[string]any)
		switch in["protocol"] {
		case "http":
		case "socks":
			if settings["auth"] != "password" {
				return fmt.Errorf(`%s: %s: a socks inbound with "$accounts" needs "auth": "password" in its settings, or it asks no one for a login`, c.Src, r.Path)
			}
		default:
			return fmt.Errorf(`%s: %s: "$accounts" goes in an http or socks inbound, and this one's protocol is %v`, c.Src, r.Path, in["protocol"])
		}
	}
	return nil
}
