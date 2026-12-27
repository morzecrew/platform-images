package main

// dotdash's canary, checking several targets from one Xray. A target is one
// machine checked as one group's device, <machine>@<group>: a server in its
// own group, a relay in each group it serves. The manager renders them into
// one secret, a canary/1 line each, and {"$canary": {...}} builds from it the
// inbounds, outbounds and routing that check every target on every transport
// its line names, as the canary's templates did for one target alone. Each
// check is an HTTP probe inbound, and a UDP one beside it where the
// transport carries UDP, on ports fixed by the target's place in the file,
// so the canary's measure service, which reads the same file, knows where
// each is without asking. Two rules that fail closed are built in, as for
// $gateway: the first outbound, Xray's default, is a blackhole, and the last
// rule blocks whatever no check took, so nothing a probe asks of an inbound
// without its own outbound falls through to a direct connection.

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// Target i's checks listen from canaryBase + canaryStride*i, each transport
// at its offset from there (canaryPaths), its CDN hosts from 40 and the
// door's from 70: canaryMaxHosts of each fit below the next target's base.
const (
	canaryBase     = 11000
	canaryStride   = 100
	canaryMaxLines = 50
	canaryMaxHosts = 30
	canaryCDNAt    = 40
	canaryDoorAt   = 70
)

// One canary/1 line: a target, and the transports to check it on.
type canaryLine struct {
	n                    int
	key, server, address string
	port                 int
	pbk, sid, enc, id    string
	xhttp                string // xhttp=: the path, "" for none
	xrPort               int    // xr=: XHTTP with REALITY on the xhttp= path, 0 for none
	kcpPort              int    // kcp=, 0 for none
	kcpHeader, kcpOpen   string
	kcpSeed              string
	hy2Port              int // hy2=, 0 for none
	hy2Auth, hy2Pin      string
	cdn                  []string
	door                 []canaryDoor
	cdnPath              string
}

// A host at a relay's door, and the path through it: its own, or cdnpath=.
type canaryDoor struct{ host, path string }

const canaryHead = "canary/1 <key> <server> <address> <port> <public key> <short id> <encryption> <id>"

var (
	// A path as a server's xhttp_path or a CDN's own: segments of the
	// characters a URL path takes unescaped.
	canaryPathRE = regexp.MustCompile(`^[A-Za-z0-9._~-]+(/[A-Za-z0-9._~-]+)*$`)
	// mKCP's header names as Xray 26's mkcp-legacy mask takes them, which are
	// dotdash's kcp_header values.
	kcpHeaders = []string{"none", "dtls", "srtp", "utp", "wechat", "wireguard"}
	kcpOpens   = []string{"none", "quic"}
	// The tokens a line may end in, each at most once.
	canaryTokens = []string{"xhttp", "xr", "kcp", "hy2", "cdn", "door", "cdnpath"}
)

// parseCanary reads canary/1 lines, as the manager renders a canary's targets
// secret and a server's canary-config or a relay's relay-entry prints one:
//
//	canary/1 <key> <server> <address> <port> <pbk> <sid> <enc> <id> [xhttp=<path>] [xr=<port>] [kcp=<port>,<header>,<open>,<seed>] [hy2=<port>,<auth>,<pin>] [cdn=<host>[,<host>...]] [door=<host>[/<path>][,...]] [cdnpath=<path>]
//
// Blank lines and # comments are skipped. The file is a credential, so a line
// it can't read is refused by its number and its key, never by what it
// holds; and, unlike a server/1 or relay/1 line, so is a token it doesn't
// know, since a canary that skipped one would report a transport it never
// checked as absent rather than say it can't read the line.
func parseCanary(s string) ([]canaryLine, error) {
	var out []canaryLine
	keys := map[string]int{}
	for i, raw := range strings.Split(s, "\n") {
		n, line := i+1, strings.TrimSpace(raw)
		if line == "" || line[0] == '#' {
			continue
		}
		if len(out) == canaryMaxLines {
			return nil, fmt.Errorf("line %d: target %d, where %d is the most", n, canaryMaxLines+1, canaryMaxLines)
		}
		l, err := parseCanaryLine(n, strings.Fields(line))
		if err != nil {
			return nil, err
		}
		if first, dup := keys[l.key]; dup {
			return nil, fmt.Errorf("line %d (%s): the key is the one on line %d", n, l.key, first)
		}
		keys[l.key] = n
		out = append(out, l)
	}
	return out, nil
}

func parseCanaryLine(n int, f []string) (canaryLine, error) {
	l := canaryLine{n: n}
	if f[0] != "canary/1" {
		return l, fmt.Errorf("line %d: %s", n, notTagged(f[0], "canary/1"))
	}
	if len(f) < 9 {
		return l, fmt.Errorf("line %d: %d fields, where a canary/1 line starts with the 9 of %s", n, len(f), canaryHead)
	}
	machine, group, ok := strings.Cut(f[1], "@")
	if !ok || !upstreamNameRE.MatchString(machine) || !upstreamGroupRE.MatchString(group) {
		return l, fmt.Errorf("line %d: the key is not <machine>@<group>, the machine 1 to 32 lowercase letters, digits and dashes, starting with a letter or digit, the group 1 to 16 lowercase letters and digits, starting with a letter", n)
	}
	l.key = f[1]
	// From here on the key names the line: the facts are keyed by it, and it
	// holds nothing a check needs kept secret.
	at := fmt.Sprintf("line %d (%s)", n, l.key)
	for i, v := range f {
		// Harmless here, where each value reaches Xray through Go's encoder,
		// but the canary's tasks read the same line and write its values into
		// JSON of their own, where one of these would end a string.
		if strings.ContainsAny(v, `"\{}`) || strings.ContainsFunc(v, unicode.IsControl) {
			return l, fmt.Errorf("%s: field %d holds a quote, a backslash, a brace or a control character, which no value may", at, i+1)
		}
	}
	l.server, l.address, l.pbk, l.sid, l.enc, l.id = f[2], f[3], f[5], f[6], f[7], f[8]
	var err error
	switch {
	case !validHost(l.server) || numericRE.MatchString(l.server):
		return l, fmt.Errorf("%s: the server is not a DNS name", at)
	case !validHost(l.address) && !isIPv6(l.address):
		return l, fmt.Errorf("%s: the address is not a DNS name, an IPv4 address or an IPv6 address", at)
	case !pbkRE.MatchString(l.pbk):
		return l, fmt.Errorf("%s: the public key is not 43 base64url characters", at)
	case !shortIDRE.MatchString(l.sid):
		return l, fmt.Errorf("%s: the short id is not 1 to 16 lowercase hex characters", at)
	case !encRE.MatchString(l.enc):
		return l, fmt.Errorf("%s: the encryption is neither none nor mlkem768x25519plus.<...>", at)
	case !uuidRE.MatchString(l.id):
		return l, fmt.Errorf("%s: the id is not a UUID, 8-4-4-4-12 hex digits", at)
	}
	if l.port, err = canaryPort(f[4]); err != nil {
		return l, fmt.Errorf("%s: the port is not a number from 1 to 65535", at)
	}
	seen := map[string]bool{}
	var door []string
	for _, opt := range f[9:] {
		k, v, ok := strings.Cut(opt, "=")
		switch {
		case !ok:
			return l, fmt.Errorf("%s: a word with no =, where only %s= tokens follow the id", at, strings.Join(canaryTokens, "=, "))
		case !slices.Contains(canaryTokens, k) && lineKeyRE.MatchString(k):
			return l, fmt.Errorf("%s: no token is named %s=", at, k)
		case !slices.Contains(canaryTokens, k):
			return l, fmt.Errorf("%s: a token whose key is none of %s", at, strings.Join(canaryTokens, ", "))
		case seen[k]:
			return l, fmt.Errorf("%s: %s= twice", at, k)
		}
		seen[k] = true
		var bad string
		switch k {
		case "xhttp", "cdnpath":
			if !validPath(strings.TrimPrefix(v, "/")) {
				bad = "is not a path of 1 to 128 of A-Z a-z 0-9 . _ ~ - in segments, with a leading / or without"
			}
			if k == "xhttp" {
				l.xhttp = v
			} else {
				l.cdnPath = v
			}
		case "xr":
			if l.xrPort, err = canaryPort(v); err != nil {
				bad = "is not a port from 1 to 65535"
			}
		case "kcp":
			p := strings.Split(v, ",")
			if len(p) != 4 {
				bad = "is not <port>,<header>,<open>,<seed>"
				break
			}
			l.kcpHeader, l.kcpOpen, l.kcpSeed = p[1], p[2], p[3]
			l.kcpPort, err = canaryPort(p[0])
			switch {
			case err != nil:
				bad = "has a port that is not one from 1 to 65535"
			case !slices.Contains(kcpHeaders, l.kcpHeader):
				bad = "has a header that is none of " + strings.Join(kcpHeaders, ", ")
			case !slices.Contains(kcpOpens, l.kcpOpen):
				bad = "has an opening that is neither none nor quic"
			case l.kcpSeed == "":
				bad = "has no seed"
			}
		case "hy2":
			p := strings.Split(v, ",")
			if len(p) != 3 {
				bad = "is not <port>,<auth>,<pin>"
				break
			}
			l.hy2Auth, l.hy2Pin = p[1], p[2]
			l.hy2Port, err = canaryPort(p[0])
			switch {
			case err != nil:
				bad = "has a port that is not one from 1 to 65535"
			case l.hy2Auth == "":
				bad = "has no password"
			case l.hy2Pin != "none" && !validPin(l.hy2Pin):
				bad = "has a pin that is neither none nor a SHA-256 in hex, colons allowed"
			}
		case "cdn":
			l.cdn = strings.Split(v, ",")
			switch {
			case len(l.cdn) > canaryMaxHosts:
				bad = fmt.Sprintf("holds more than %d hosts", canaryMaxHosts)
			case slices.ContainsFunc(l.cdn, func(h string) bool { return !validHost(h) }):
				bad = "is not DNS names or IPv4 addresses, comma-separated"
			}
		case "door":
			door = strings.Split(v, ",")
			switch {
			case len(door) > canaryMaxHosts:
				bad = fmt.Sprintf("holds more than %d hosts", canaryMaxHosts)
			case slices.ContainsFunc(door, func(d string) bool {
				h, p, hasPath := strings.Cut(d, "/")
				return !validHost(h) || hasPath && !validPath(p)
			}):
				bad = "is not DNS names or IPv4 addresses, each with a /<path> or without, comma-separated"
			}
		}
		if bad != "" {
			return l, fmt.Errorf("%s: %s= %s", at, k, bad)
		}
	}
	switch {
	case l.xrPort != 0 && l.xhttp == "":
		return l, fmt.Errorf("%s: xr= needs xhttp=, whose path it takes", at)
	case l.cdn != nil && l.cdnPath == "":
		return l, fmt.Errorf("%s: cdn= needs cdnpath=, the path through the CDN", at)
	}
	for j, d := range door {
		h, p, hasPath := strings.Cut(d, "/")
		switch {
		case hasPath:
			p = "/" + p
		case l.cdnPath == "":
			return l, fmt.Errorf("%s: door= host %d has no path of its own, and the line no cdnpath= to take", at, j)
		default:
			p = l.cdnPath
		}
		l.door = append(l.door, canaryDoor{h, p})
	}
	return l, nil
}

func validPath(p string) bool { return len(p) <= 128 && canaryPathRE.MatchString(p) }

func canaryPort(s string) (int, error) {
	p, err := strconv.ParseUint(s, 10, 16)
	if err == nil && p == 0 {
		err = errors.New("port 0")
	}
	return int(p), err
}

// validPin is a pin as Xray parses pinnedPeerCertSha256: hex, colons
// allowed, 32 bytes.
func validPin(s string) bool {
	b, err := hex.DecodeString(strings.ReplaceAll(s, ":", ""))
	return err == nil && len(b) == 32
}

// One check of a target: its name, its probe's port and its UDP inbound's
// as offsets from the target's base (udp 0: none), and its outbound.
type canaryPath struct {
	name      string
	http, udp int
	out       map[string]any
}

// paths are the target's checks, each outbound shaped exactly as the canary's
// templates shaped it for one target (dotdash's bundles/canary/templates),
// with the values those read from files taken from the line instead.
func (l canaryLine) paths() []canaryPath {
	vless := func(address string, port int) map[string]any {
		return map[string]any{"address": address, "port": port, "id": l.id, "encryption": l.enc}
	}
	reality := func() map[string]any {
		return map[string]any{"serverName": l.server, "fingerprint": "chrome", "password": l.pbk, "shortId": l.sid}
	}
	vision := func() map[string]any {
		s := vless(l.address, l.port)
		s["flow"] = "xtls-rprx-vision"
		return s
	}
	tls := func(name string) map[string]any {
		return map[string]any{"serverName": name, "alpn": []string{"h2"}, "fingerprint": "chrome"}
	}
	out := func(protocol string, settings, stream map[string]any) map[string]any {
		return map[string]any{"protocol": protocol, "settings": settings, "streamSettings": stream}
	}
	paths := []canaryPath{
		{"reality", 0, 10, out("vless", vision(), map[string]any{"network": "raw", "security": "reality", "realitySettings": reality()})},
		// The ClientHello re-wrapped in TLS records of 100-200 bytes, sent
		// apart: the plain way failing while this one gets through is a box
		// blocking the name by SNI that reassembles TCP but not TLS records.
		{"reality_split", 1, 0, out("vless", vision(), map[string]any{"network": "raw", "security": "reality", "realitySettings": reality(),
			"finalmask": map[string]any{"tcp": []any{map[string]any{"type": "fragment",
				"settings": map[string]any{"packets": "tlshello", "length": "100-200", "delay": "10-20"}}}}})},
	}
	if l.xhttp != "" {
		paths = append(paths, canaryPath{"xhttp", 2, 12, out("vless", vless(l.address, l.port), map[string]any{"network": "xhttp", "security": "tls",
			"tlsSettings":   tls(l.server),
			"xhttpSettings": map[string]any{"path": l.xhttp, "host": l.server, "mode": "auto"}})})
	}
	if l.xrPort != 0 {
		paths = append(paths, canaryPath{"xhttp_reality", 3, 13, out("vless", vless(l.address, l.xrPort), map[string]any{"network": "xhttp", "security": "reality",
			"realitySettings": reality(),
			"xhttpSettings":   map[string]any{"path": l.xhttp, "mode": "auto"}})})
	}
	if l.kcpPort != 0 {
		masks := []any{map[string]any{"type": "mkcp-legacy", "settings": map[string]any{"value": l.kcpSeed}}}
		if l.kcpHeader != "none" {
			masks = append(masks, map[string]any{"type": "mkcp-legacy", "settings": map[string]any{"header": l.kcpHeader}})
		}
		if l.kcpOpen == "quic" {
			// The first bytes of a QUIC Initial, so a box that lets QUIC
			// through and nothing else unknown lets the flow start.
			masks = append(masks, map[string]any{"type": "noise", "settings": map[string]any{"noise": []any{
				map[string]any{"type": "hex", "packet": "c300000001088394c8f03e5157080000449e00000002", "delay": "0-0"}}}})
		}
		paths = append(paths, canaryPath{"mkcp", 4, 14, out("vless", vless(l.address, l.kcpPort), map[string]any{"network": "kcp",
			"finalmask": map[string]any{"udp": masks}})})
	}
	if l.hy2Port != 0 {
		t := map[string]any{"serverName": l.server, "alpn": []string{"h3"}}
		if l.hy2Pin != "none" {
			t["pinnedPeerCertSha256"] = l.hy2Pin
		}
		paths = append(paths, canaryPath{"hysteria2", 5, 15, out("hysteria", map[string]any{"version": 2, "address": l.address, "port": l.hy2Port},
			map[string]any{"network": "hysteria", "security": "tls", "tlsSettings": t,
				"hysteriaSettings": map[string]any{"version": 2, "auth": l.hy2Auth}})})
	}
	// A relay's CDNs, shaped as devices' CDN links through it are: disguised
	// as the relay's CDN inbound expects.
	for j, h := range l.cdn {
		paths = append(paths, canaryPath{fmt.Sprintf("cdn/%d", j), canaryCDNAt + j, 0, out("vless", vless(h, 443), map[string]any{"network": "xhttp", "security": "tls",
			"tlsSettings": tls(h),
			"xhttpSettings": map[string]any{"path": l.cdnPath, "host": h, "mode": "packet-up",
				"uplinkHTTPMethod": "GET", "uplinkDataPlacement": "header", "uplinkChunkSize": 16384,
				"scMaxEachPostBytes": 8192, "scMinPostsIntervalMs": 10,
				"uplinkDataKey": "X-Part", "xPaddingBytes": "64-256", "xPaddingObfsMode": true, "xPaddingMethod": "tokenish",
				"xPaddingPlacement": "cookie", "xPaddingKey": "csrftoken", "sessionIDPlacement": "cookie", "sessionIDKey": "sessionid",
				"seqPlacement": "cookie", "seqKey": "seq"},
			"sockopt": map[string]any{"tcpUserTimeout": 15000}})})
	}
	// A CDN rented at the relay's door: plain, with the smaller uploads it
	// takes.
	for j, d := range l.door {
		paths = append(paths, canaryPath{fmt.Sprintf("door/%d", j), canaryDoorAt + j, 0, out("vless", vless(d.host, 443), map[string]any{"network": "xhttp", "security": "tls",
			"tlsSettings": tls(d.host),
			"xhttpSettings": map[string]any{"path": d.path, "host": d.host, "mode": "packet-up",
				"uplinkHTTPMethod": "GET", "uplinkDataPlacement": "header", "uplinkChunkSize": 4096,
				"scMaxEachPostBytes": 4096, "scMinPostsIntervalMs": 10},
			"sockopt": map[string]any{"tcpUserTimeout": 15000}})})
	}
	return paths
}

// blockAll is the outbound, tagged block, that drops all it is given: at once,
// and without logging where it was going. Freedom sends out whatever its
// firewall doesn't block, so the one rule has no condition.
func blockAll() map[string]any {
	return map[string]any{"tag": "block", "protocol": "freedom", "settings": map[string]any{
		"firewall": []any{map[string]any{"action": "block", "delay": 0, "logLevel": "none"}}}}
}

// canaryDoc is the config $canary stands for: per target and check, a probe
// inbound and a UDP one to udpHost:udpPort where the check has one, tagged
// <key>/<check> and <key>/<check>/udp, both routed to the check's outbound,
// out:<key>/<check>.
func canaryDoc(lines []canaryLine, udpHost string, udpPort int) map[string]any {
	inbounds := []any{}
	outbounds := []any{blockAll()}
	var rules []any
	for i, l := range lines {
		base := canaryBase + canaryStride*i
		for _, p := range l.paths() {
			tag := l.key + "/" + p.name
			from := []string{tag}
			inbounds = append(inbounds, map[string]any{"tag": tag, "listen": "0.0.0.0", "port": base + p.http, "protocol": "http"})
			if p.udp != 0 {
				// Xray refuses two inbounds of one tag.
				from = append(from, tag+"/udp")
				inbounds = append(inbounds, map[string]any{"tag": tag + "/udp", "listen": "0.0.0.0", "port": base + p.udp, "protocol": "dokodemo-door",
					"settings": map[string]any{"address": udpHost, "port": udpPort, "network": "udp"}})
			}
			p.out["tag"] = "out:" + tag
			outbounds = append(outbounds, p.out)
			rules = append(rules, map[string]any{"inboundTag": from, "outboundTag": "out:" + tag})
		}
	}
	rules = append(rules, map[string]any{"network": "tcp,udp", "outboundTag": "block"})
	return map[string]any{"inbounds": inbounds, "outbounds": outbounds, "routing": map[string]any{"rules": rules}}
}

// canary resolves {"$canary": {"targets": "<path>", "udp_target": "<host:port>"}}
// to a whole config: inbounds, outbounds and routing. A targets file that
// is empty or not there yet, as on a canary the manager has not reached,
// gives no inbound and the blackhole alone, so Xray starts and every check
// fails, which is what the canary then reports.
func canary(target any) (envconf.Resolution, error) {
	const form = `"$canary" takes an object of "targets", the absolute path of the canary/1 lines, and "udp_target", <host>:<port>`
	var r envconf.Resolution
	obj, ok := target.(map[string]any)
	if !ok {
		return r, errors.New(form)
	}
	for k := range obj {
		if k != "targets" && k != "udp_target" {
			return r, fmt.Errorf("%s, and this one also holds %q", form, k)
		}
	}
	file, _ := obj["targets"].(string)
	if !filepath.IsAbs(file) {
		return r, errors.New(`"targets" of "$canary" is an absolute path, as a string`)
	}
	udp, _ := obj["udp_target"].(string)
	host, p, err := net.SplitHostPort(udp)
	port, perr := canaryPort(p)
	if err != nil || perr != nil || !validHost(host) && !isIPv6(host) {
		return r, errors.New(`"udp_target" of "$canary" is not <host>:<port>, an IPv6 host in brackets, as a string`)
	}
	text := ""
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		if text, err = envconf.ReadSecret(file); err != nil {
			return r, fmt.Errorf("%s %v", file, err)
		}
	}
	lines, err := parseCanary(text)
	if err != nil {
		return r, fmt.Errorf("%s %v", file, err)
	}
	r.Value = canaryDoc(lines, host, port)
	var notes []string
	for _, l := range lines {
		r.Secrets = append(r.Secrets, l.id, l.sid, l.enc, l.pbk, strings.TrimPrefix(l.xhttp, "/"), l.kcpSeed, l.hy2Auth, strings.TrimPrefix(l.cdnPath, "/"))
		for _, d := range l.door {
			r.Secrets = append(r.Secrets, strings.TrimPrefix(d.path, "/"))
		}
		notes = append(notes, fmt.Sprintf("%s (%d)", l.key, len(l.paths())))
	}
	r.Note = fmt.Sprintf("%d target(s) from %s, each with its checks: %s", len(lines), file, strings.Join(notes, ", "))
	if len(lines) == 0 {
		r.Note = fmt.Sprintf("no target in %s yet: every check fails", file)
	}
	return r, nil
}

// canaryCheck holds $canary to a file's whole top level, alone, with no other
// file's outbounds or routing, which Xray would put before its blackhole or
// in place of its rules.
func canaryCheck(configs []*envconf.Config) error {
	_, err := wholeConfig(configs, "$canary", "its last rule blocks what no check took only while no other file adds an outbound or a routing", "outbounds", "routing")
	return err
}
