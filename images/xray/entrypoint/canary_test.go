package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// The values of a canary/1 line that are secret, each one no error may show.
var (
	cnPbk  = strings.Repeat("Q", 43)
	cnEnc  = "mlkem768x25519plus.native.0rtt.Zz"
	cnPin  = strings.Repeat("ab", 32)
	cnFull = []string{"xhttp=/0a1b2c", "xr=8444", "kcp=8445,dtls,quic,5eed5eed", "hy2=8448,4a7f00,AB:" + strings.Repeat("CD:", 30) + "EF",
		"cdn=c1.example.net,c2.example.net", "door=d.example.net/own/p4th,e.example.net", "cdnpath=cdnp4th"}
	cnSecrets = []string{clientA, cnPbk, "0a1b2c", "5eed5eed", "4a7f00", "cdnp4th", "own/p4th", "lv.example.com", "203.0.113.5"}
)

// One canary/1 line, as the manager renders it.
func canary1(key string, more ...string) string {
	return strings.Join(append([]string{"canary/1", key, "lv.example.com", "203.0.113.5", "443", cnPbk, "a1b2", cnEnc, clientA}, more...), " ")
}

func TestParseCanary(t *testing.T) {
	text := "# targets\n\n" + canary1("spb@lv", cnFull...) + "\n\t" +
		strings.Replace(canary1("lv-1@lv", "hy2=8448,4a7f00,none", "kcp=8445,none,none,5eed5eed", "door=d.example.net", "cdnpath=cdnp4th"), "203.0.113.5", "2001:db8::5", 1) + "\n"
	got, err := parseCanary(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("parsed %+v", got)
	}
	a, b := got[0], got[1]
	if a.n != 3 || a.key != "spb@lv" || a.server != "lv.example.com" || a.address != "203.0.113.5" || a.port != 443 || a.pbk != cnPbk ||
		a.sid != "a1b2" || a.enc != cnEnc || a.id != clientA || a.xhttp != "/0a1b2c" || a.xrPort != 8444 ||
		a.kcpPort != 8445 || a.kcpHeader != "dtls" || a.kcpOpen != "quic" || a.kcpSeed != "5eed5eed" ||
		a.hy2Port != 8448 || a.hy2Auth != "4a7f00" || a.hy2Pin != "AB:"+strings.Repeat("CD:", 30)+"EF" ||
		!slices.Equal(a.cdn, []string{"c1.example.net", "c2.example.net"}) || a.cdnPath != "cdnp4th" ||
		!slices.Equal(a.door, []canaryDoor{{"d.example.net", "/own/p4th"}, {"e.example.net", "cdnp4th"}}) {
		t.Errorf("the line with every token: %+v", a)
	}
	if b.n != 4 || b.address != "2001:db8::5" || b.hy2Pin != "none" || b.kcpHeader != "none" || b.xhttp != "" || b.cdn != nil ||
		!slices.Equal(b.door, []canaryDoor{{"d.example.net", "cdnp4th"}}) {
		t.Errorf("the second line: %+v", b)
	}
	var fifty []string
	for i := range canaryMaxLines {
		fifty = append(fifty, canary1(fmt.Sprintf("m%d@lv", i)))
	}
	if got, err := parseCanary(strings.Join(fifty, "\n")); err != nil || len(got) != canaryMaxLines {
		t.Errorf("fifty lines: %d, %v", len(got), err)
	}
	if got, err := parseCanary("# none yet\n\n"); err != nil || got != nil {
		t.Errorf("comments alone: %v, %v", got, err)
	}
}

func TestParseCanaryRefusals(t *testing.T) {
	ok := canary1("spb@lv")
	field := func(i int, v string) string {
		f := strings.Fields(ok)
		f[i] = v
		return strings.Join(f, " ")
	}
	var many []string
	for i := range canaryMaxHosts + 1 {
		many = append(many, fmt.Sprintf("c%d.example.net", i))
	}
	var lines []string
	for i := range canaryMaxLines + 1 {
		lines = append(lines, canary1(fmt.Sprintf("m%d@lv", i)))
	}
	for _, tc := range []struct{ name, text, want string }{
		{"a server/1 line", server1("lv", "lv.example.com", clientA), "line 1: a server/1 line, where canary/1 lines go"},
		{"no tag", "# x\n" + ok[9:], "line 2: not a canary/1 line"},
		{"canary/2", "canary/2" + ok[8:], "line 1: not a canary/1 line"},
		{"eight fields", strings.Join(strings.Fields(ok)[:8], " "), "line 1: 8 fields, where a canary/1 line starts with the 9"},
		{"a key with no group", field(1, "spb"), "line 1: the key is not <machine>@<group>"},
		{"a key in capitals", field(1, "SPB@lv"), "line 1: the key is not"},
		{"a group with a dash", field(1, "spb@l-v"), "line 1: the key is not"},
		{"a group starting with a digit", field(1, "spb@1v"), "line 1: the key is not"},
		{"a machine of 33", field(1, strings.Repeat("a", 33)+"@lv"), "line 1: the key is not"},
		{"two @", field(1, "spb@lv@ge"), "line 1: the key is not"},
		{"a quote", field(8, clientA+`"`), "line 1 (spb@lv): field 9 holds a quote, a backslash, a brace or a control character"},
		{"a backslash", ok + ` kcp=8445,dtls,none,5eed\5eed`, "line 1 (spb@lv): field 10 holds a quote"},
		{"a brace", ok + " cdnpath={cdnp4th}", "line 1 (spb@lv): field 10 holds a quote"},
		{"a control character", ok + " hy2=8448,4a7f00\x01,none", "line 1 (spb@lv): field 10 holds a quote"},
		{"a server that is an address", field(2, "192.0.2.1"), "line 1 (spb@lv): the server is not a DNS name"},
		{"an address that is none", field(3, "a..b"), "line 1 (spb@lv): the address is not"},
		{"port 0", field(4, "0"), "line 1 (spb@lv): the port is not a number from 1 to 65535"},
		{"port 65536", field(4, "65536"), "line 1 (spb@lv): the port is not"},
		{"a public key of 44", field(5, cnPbk+"Q"), "line 1 (spb@lv): the public key is not 43 base64url characters"},
		{"a short id of 17", field(6, strings.Repeat("a", 17)), "line 1 (spb@lv): the short id is not"},
		{"a short id in capitals", field(6, "A1B2"), "line 1 (spb@lv): the short id is not"},
		{"an encryption it doesn't know", field(7, "aes-128-gcm"), "line 1 (spb@lv): the encryption is neither none nor"},
		{"an id that is not a UUID", field(8, clientA[:35]), "line 1 (spb@lv): the id is not a UUID"},
		{"a token it doesn't know", ok + " future=1", "line 1 (spb@lv): no token is named future="},
		{"a token whose key is not one", ok + " Fut.ure=1", "line 1 (spb@lv): a token whose key is none of xhttp, xr, kcp, hy2, cdn, door, cdnpath"},
		{"a word with no =", ok + " cdn-only", "line 1 (spb@lv): a word with no ="},
		{"a token twice", ok + " xhttp=0a1b2c xhttp=0a1b2c", "line 1 (spb@lv): xhttp= twice"},
		{"an empty xhttp path", ok + " xhttp=", "line 1 (spb@lv): xhttp= is not a path"},
		{"an xhttp path with an empty segment", ok + " xhttp=0a//1b", "line 1 (spb@lv): xhttp= is not a path"},
		{"an xhttp path of 129", ok + " xhttp=/" + strings.Repeat("a", 129), "line 1 (spb@lv): xhttp= is not a path"},
		{"xr= port 0", ok + " xhttp=0a1b2c xr=0", "line 1 (spb@lv): xr= is not a port"},
		{"xr= without xhttp=", ok + " xr=8444", "line 1 (spb@lv): xr= needs xhttp="},
		{"kcp= of three", ok + " kcp=8445,dtls,none", "line 1 (spb@lv): kcp= is not <port>,<header>,<open>,<seed>"},
		{"kcp= port 0", ok + " kcp=0,dtls,none,5eed5eed", "line 1 (spb@lv): kcp= has a port that is not"},
		{"kcp= header wechat-video, which Xray 26 doesn't take", ok + " kcp=8445,wechat-video,none,5eed5eed", "line 1 (spb@lv): kcp= has a header that is none of none, dtls, srtp, utp, wechat, wireguard"},
		{"kcp= opening tcp", ok + " kcp=8445,dtls,tcp,5eed5eed", "line 1 (spb@lv): kcp= has an opening that is neither none nor quic"},
		{"kcp= with no seed", ok + " kcp=8445,dtls,none,", "line 1 (spb@lv): kcp= has no seed"},
		{"hy2= of two", ok + " hy2=8448,4a7f00", "line 1 (spb@lv): hy2= is not <port>,<auth>,<pin>"},
		{"hy2= port 65536", ok + " hy2=65536,4a7f00,none", "line 1 (spb@lv): hy2= has a port that is not"},
		{"hy2= with no password", ok + " hy2=8448,,none", "line 1 (spb@lv): hy2= has no password"},
		{"hy2= pin of 31 bytes", ok + " hy2=8448,4a7f00," + cnPin[2:], "line 1 (spb@lv): hy2= has a pin that is neither none nor a SHA-256"},
		{"hy2= pin not hex", ok + " hy2=8448,4a7f00," + strings.Repeat("zz", 32), "line 1 (spb@lv): hy2= has a pin that is neither"},
		{"cdn= of 31", ok + " cdnpath=cdnp4th cdn=" + strings.Join(many, ","), "line 1 (spb@lv): cdn= holds more than 30 hosts"},
		{"cdn= an empty host", ok + " cdnpath=cdnp4th cdn=c1.example.net,", "line 1 (spb@lv): cdn= is not DNS names or IPv4 addresses"},
		{"cdn= without cdnpath=", ok + " cdn=c1.example.net", "line 1 (spb@lv): cdn= needs cdnpath="},
		{"cdnpath= a slash alone", ok + " cdnpath=/", "line 1 (spb@lv): cdnpath= is not a path"},
		{"door= of 31", ok + " cdnpath=cdnp4th door=" + strings.Join(many, ","), "line 1 (spb@lv): door= holds more than 30 hosts"},
		{"door= an IPv6 host", ok + " door=2001:db8::1/p", "line 1 (spb@lv): door= is not DNS names or IPv4 addresses, each with a /<path> or without"},
		{"door= an empty path", ok + " door=d.example.net/", "line 1 (spb@lv): door= is not"},
		{"door= a host with no path, and no cdnpath=", ok + " door=d.example.net/p4th,e.example.net", "line 1 (spb@lv): door= host 1 has no path of its own, and the line no cdnpath="},
		{"the same key twice", ok + "\n" + canary1("spb@lv"), "line 2 (spb@lv): the key is the one on line 1"},
		{"51 lines", "# targets\n" + strings.Join(lines, "\n"), "line 52: target 51, where 50 is the most"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseCanary(tc.text)
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
				t.Fatalf("err = %v\nwant %q", err, tc.want)
			}
			for _, secret := range append(cnSecrets, "a1b2", "A1B2", cnEnc, cnPin[2:]) {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q quotes the line", err)
				}
			}
		})
	}
}

// norm is JSON with its keys in one order, so two documents compare as text.
func norm(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(m)
	return string(b)
}

// Each check's outbound is what dotdash's canary templates
// (bundles/canary/templates/*.json.tmpl) rendered for one target, its
// {"$file": ...} values in place: reality.json.tmpl's dotdash, dotdash-split,
// dotdash-cdn-<j> and dotdash-door-<j>, and each other template's dotdash.
func TestCanaryOutbounds(t *testing.T) {
	lines, err := parseCanary(canary1("spb@lv", cnFull...) + "\n" + canary1("lv-1@lv", "kcp=8445,none,none,5eed5eed", "hy2=8448,4a7f00,"+cnPin))
	if err != nil {
		t.Fatal(err)
	}
	doc := canaryDoc(lines, "1.1.1.1", 53)
	got := map[string]string{}
	for _, o := range doc["outbounds"].([]any) {
		got[o.(map[string]any)["tag"].(string)] = norm(t, o)
	}
	vless := `"address": "203.0.113.5", "port": 443, "id": "` + clientA + `", "encryption": "` + cnEnc + `"`
	reality := `"realitySettings": {"serverName": "lv.example.com", "fingerprint": "chrome", "password": "` + cnPbk + `", "shortId": "a1b2"}`
	cdn := func(h string) string {
		return `{"protocol": "vless",
			"settings": {"address": "` + h + `", "port": 443, "id": "` + clientA + `", "encryption": "` + cnEnc + `"},
			"streamSettings": {"network": "xhttp", "security": "tls",
			  "tlsSettings": {"serverName": "` + h + `", "alpn": ["h2"], "fingerprint": "chrome"},
			  "xhttpSettings": {"path": "cdnp4th", "host": "` + h + `", "mode": "packet-up",
			    "uplinkHTTPMethod": "GET", "uplinkDataPlacement": "header", "uplinkChunkSize": 16384,
			    "scMaxEachPostBytes": 8192, "scMinPostsIntervalMs": 10,
			    "uplinkDataKey": "X-Part", "xPaddingBytes": "64-256", "xPaddingObfsMode": true, "xPaddingMethod": "tokenish",
			    "xPaddingPlacement": "cookie", "xPaddingKey": "csrftoken", "sessionIDPlacement": "cookie", "sessionIDKey": "sessionid",
			    "seqPlacement": "cookie", "seqKey": "seq"},
			  "sockopt": {"tcpUserTimeout": 15000}}}`
	}
	door := func(h, path string) string {
		return `{"protocol": "vless",
			"settings": {"address": "` + h + `", "port": 443, "id": "` + clientA + `", "encryption": "` + cnEnc + `"},
			"streamSettings": {"network": "xhttp", "security": "tls",
			  "tlsSettings": {"serverName": "` + h + `", "alpn": ["h2"], "fingerprint": "chrome"},
			  "xhttpSettings": {"path": "` + path + `", "host": "` + h + `", "mode": "packet-up",
			    "uplinkHTTPMethod": "GET", "uplinkDataPlacement": "header", "uplinkChunkSize": 4096,
			    "scMaxEachPostBytes": 4096, "scMinPostsIntervalMs": 10},
			  "sockopt": {"tcpUserTimeout": 15000}}}`
	}
	want := map[string]string{
		"block": `{"tag": "block", "protocol": "freedom", "settings": {"firewall": [{"action": "block", "delay": 0, "logLevel": "none"}]}}`,
		"out:spb@lv/reality": `{"protocol": "vless",
			"settings": {` + vless + `, "flow": "xtls-rprx-vision"},
			"streamSettings": {"network": "raw", "security": "reality", ` + reality + `}}`,
		"out:spb@lv/reality_split": `{"protocol": "vless",
			"settings": {` + vless + `, "flow": "xtls-rprx-vision"},
			"streamSettings": {"network": "raw", "security": "reality", ` + reality + `,
			  "finalmask": {"tcp": [{"type": "fragment", "settings": {"packets": "tlshello", "length": "100-200", "delay": "10-20"}}]}}}`,
		"out:spb@lv/xhttp": `{"protocol": "vless",
			"settings": {` + vless + `},
			"streamSettings": {"network": "xhttp", "security": "tls",
			  "tlsSettings": {"serverName": "lv.example.com", "alpn": ["h2"], "fingerprint": "chrome"},
			  "xhttpSettings": {"path": "/0a1b2c", "host": "lv.example.com", "mode": "auto"}}}`,
		"out:spb@lv/xhttp_reality": `{"protocol": "vless",
			"settings": {` + strings.Replace(vless, "443", "8444", 1) + `},
			"streamSettings": {"network": "xhttp", "security": "reality", ` + reality + `,
			  "xhttpSettings": {"path": "/0a1b2c", "mode": "auto"}}}`,
		"out:spb@lv/mkcp": `{"protocol": "vless",
			"settings": {` + strings.Replace(vless, "443", "8445", 1) + `},
			"streamSettings": {"network": "kcp", "finalmask": {"udp": [
			  {"type": "mkcp-legacy", "settings": {"value": "5eed5eed"}},
			  {"type": "mkcp-legacy", "settings": {"header": "dtls"}},
			  {"type": "noise", "settings": {"noise": [{"type": "hex", "packet": "c300000001088394c8f03e5157080000449e00000002", "delay": "0-0"}]}}]}}}`,
		"out:spb@lv/hysteria2": `{"protocol": "hysteria",
			"settings": {"version": 2, "address": "203.0.113.5", "port": 8448},
			"streamSettings": {"network": "hysteria", "security": "tls",
			  "tlsSettings": {"serverName": "lv.example.com", "alpn": ["h3"], "pinnedPeerCertSha256": "AB:` + strings.Repeat("CD:", 30) + `EF"},
			  "hysteriaSettings": {"version": 2, "auth": "4a7f00"}}}`,
		"out:spb@lv/cdn/0":  cdn("c1.example.net"),
		"out:spb@lv/cdn/1":  cdn("c2.example.net"),
		"out:spb@lv/door/0": door("d.example.net", "/own/p4th"),
		"out:spb@lv/door/1": door("e.example.net", "cdnp4th"),
		"out:lv-1@lv/reality": `{"protocol": "vless",
			"settings": {` + vless + `, "flow": "xtls-rprx-vision"},
			"streamSettings": {"network": "raw", "security": "reality", ` + reality + `}}`,
		"out:lv-1@lv/reality_split": `{"protocol": "vless",
			"settings": {` + vless + `, "flow": "xtls-rprx-vision"},
			"streamSettings": {"network": "raw", "security": "reality", ` + reality + `,
			  "finalmask": {"tcp": [{"type": "fragment", "settings": {"packets": "tlshello", "length": "100-200", "delay": "10-20"}}]}}}`,
		// kcp_header none and kcp_open none: the seed alone.
		"out:lv-1@lv/mkcp": `{"protocol": "vless",
			"settings": {` + strings.Replace(vless, "443", "8445", 1) + `},
			"streamSettings": {"network": "kcp", "finalmask": {"udp": [{"type": "mkcp-legacy", "settings": {"value": "5eed5eed"}}]}}}`,
		"out:lv-1@lv/hysteria2": `{"protocol": "hysteria",
			"settings": {"version": 2, "address": "203.0.113.5", "port": 8448},
			"streamSettings": {"network": "hysteria", "security": "tls",
			  "tlsSettings": {"serverName": "lv.example.com", "alpn": ["h3"], "pinnedPeerCertSha256": "` + cnPin + `"},
			  "hysteriaSettings": {"version": 2, "auth": "4a7f00"}}}`,
	}
	if len(got) != len(want) {
		t.Errorf("%d outbounds, %d expected: %v", len(got), len(want), slices.Sorted(maps.Keys(got)))
	}
	for tag, w := range want {
		var v map[string]any
		if err := json.Unmarshal([]byte(w), &v); err != nil {
			t.Fatalf("%s: %v", tag, err)
		}
		v["tag"] = tag
		if w := norm(t, v); got[tag] != w {
			t.Errorf("%s\n got %s\nwant %s", tag, got[tag], w)
		}
	}
	// The pin none: no pin, as devices check it.
	lines, _ = parseCanary(canary1("lv-1@lv", "hy2=8448,4a7f00,none"))
	hy2 := canaryDoc(lines, "1.1.1.1", 53)["outbounds"].([]any)[3].(map[string]any)
	if tls := hy2["streamSettings"].(map[string]any)["tlsSettings"].(map[string]any); hy2["tag"] != "out:lv-1@lv/hysteria2" || len(tls) != 2 {
		t.Errorf("pin none: %v", hy2)
	}
}

// blockJSON is the outbound that drops everything. An edit to it can turn it
// into one that sends traffic out, so the tests hold it to the letter.
const blockJSON = `{"protocol":"freedom","settings":{"firewall":[{"action":"block","delay":0,"logLevel":"none"}]},"tag":"block"}`

// Target i's checks from 11000 + 100*i, in the layout the canary's measure
// service reads; each inbound routed to its own check's outbound, the first
// outbound a blackhole and the last rule a block.
func TestCanaryPorts(t *testing.T) {
	lines, err := parseCanary(canary1("spb@lv", cnFull...) + "\n" + canary1("spb@ge") + "\n" +
		canary1("ge-1@ge", "xhttp=0a1b2c", "hy2=8448,4a7f00,none", "cdn=c1.example.net,c2.example.net", "cdnpath=cdnp4th", "door=d.example.net"))
	if err != nil {
		t.Fatal(err)
	}
	doc := canaryDoc(lines, "2001:db8::53", 53)
	ports := map[string]string{}
	for _, in := range doc["inbounds"].([]any) {
		in := in.(map[string]any)
		ports[in["tag"].(string)] = fmt.Sprintf("%v %v", in["port"], in["protocol"])
		if in["listen"] != "0.0.0.0" {
			t.Errorf("%v listens on %v", in["tag"], in["listen"])
		}
		if in["protocol"] == "dokodemo-door" && fmt.Sprint(in["settings"]) != "map[address:2001:db8::53 network:udp port:53]" {
			t.Errorf("%v forwards to %v", in["tag"], in["settings"])
		}
	}
	want := map[string]string{
		"spb@lv/reality": "11000 http", "spb@lv/reality/udp": "11010 dokodemo-door",
		"spb@lv/reality_split": "11001 http",
		"spb@lv/xhttp":         "11002 http", "spb@lv/xhttp/udp": "11012 dokodemo-door",
		"spb@lv/xhttp_reality": "11003 http", "spb@lv/xhttp_reality/udp": "11013 dokodemo-door",
		"spb@lv/mkcp": "11004 http", "spb@lv/mkcp/udp": "11014 dokodemo-door",
		"spb@lv/hysteria2": "11005 http", "spb@lv/hysteria2/udp": "11015 dokodemo-door",
		"spb@lv/cdn/0": "11040 http", "spb@lv/cdn/1": "11041 http",
		"spb@lv/door/0": "11070 http", "spb@lv/door/1": "11071 http",
		"spb@ge/reality": "11100 http", "spb@ge/reality/udp": "11110 dokodemo-door",
		"spb@ge/reality_split": "11101 http",
		"ge-1@ge/reality":      "11200 http", "ge-1@ge/reality/udp": "11210 dokodemo-door",
		"ge-1@ge/reality_split": "11201 http",
		"ge-1@ge/xhttp":         "11202 http", "ge-1@ge/xhttp/udp": "11212 dokodemo-door",
		"ge-1@ge/hysteria2": "11205 http", "ge-1@ge/hysteria2/udp": "11215 dokodemo-door",
		"ge-1@ge/cdn/0": "11240 http", "ge-1@ge/cdn/1": "11241 http",
		"ge-1@ge/door/0": "11270 http",
	}
	if fmt.Sprint(ports) != fmt.Sprint(want) {
		t.Errorf("inbounds\n got %v\nwant %v", ports, want)
	}
	outs := doc["outbounds"].([]any)
	if first := norm(t, outs[0]); first != blockJSON {
		t.Errorf("the first outbound, Xray's default, is %v", first)
	}
	tags := map[string]bool{}
	for _, o := range outs[1:] {
		tags[o.(map[string]any)["tag"].(string)] = true
	}
	rules := doc["routing"].(map[string]any)["rules"].([]any)
	if last := rules[len(rules)-1].(map[string]any); fmt.Sprint(last) != "map[network:tcp,udp outboundTag:block]" {
		t.Errorf("the last rule is %v, not a block of everything", last)
	}
	routed := map[string]bool{}
	for _, r := range rules[:len(rules)-1] {
		r := r.(map[string]any)
		from := r["inboundTag"].([]string)
		if r["outboundTag"] != "out:"+from[0] || !tags["out:"+from[0]] || len(from) == 2 && from[1] != from[0]+"/udp" || len(r) != 2 {
			t.Errorf("rule %v sends a check elsewhere", r)
		}
		for _, f := range from {
			routed[f] = true
		}
		delete(tags, "out:"+from[0])
	}
	if len(routed) != len(want) || len(tags) != 0 {
		t.Errorf("routed %d of %d inbounds; outbounds no rule reaches: %v", len(routed), len(want), tags)
	}
}

// canarySource writes a canary's source, canary.json with $canary over the
// targets file (absent where targets is nil) and log.json beside it, as the
// bundle's template does; and resolves it.
func canarySource(t *testing.T, targets *string, files map[string]string) ([]*envconf.Config, string, error) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "targets")
	if targets != nil {
		write(t, file, *targets, 0o400)
	}
	write(t, filepath.Join(src, "canary.json"), `{"$canary": {"targets": "`+file+`", "udp_target": "1.1.1.1:53"}}`, 0o600)
	write(t, filepath.Join(src, "log.json"), `{"log": {"loglevel": "warning", "access": "none"}}`, 0o600)
	for name, content := range files {
		write(t, filepath.Join(src, name), strings.ReplaceAll(content, "TARGETS", file), 0o600)
	}
	configs, err := resolveDir(src)
	return configs, file, err
}

func TestCanaryResolves(t *testing.T) {
	text := "# targets\n" + canary1("spb@lv", cnFull...) + "\n" + canary1("lv-1@lv") + "\n"
	configs, file, err := canarySource(t, &text, nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := asJSON(t, configs[0])
	if len(doc) != 3 || doc["inbounds"] == nil || doc["outbounds"] == nil || doc["routing"] == nil {
		t.Errorf("$canary resolved to %v, not inbounds, outbounds and routing alone", slices.Sorted(maps.Keys(doc)))
	}
	if len(configs[0].Refs) != 1 || configs[0].Refs[0].Path != "" || configs[0].Refs[0].Note != "2 target(s) from "+file+", each with its checks: spb@lv (10), lv-1@lv (2)" {
		t.Errorf("refs %+v", configs[0].Refs)
	}
	for _, v := range []string{clientA, "a1b2", cnEnc, cnPbk, "0a1b2c", "5eed5eed", "4a7f00", "cdnp4th", "own/p4th"} {
		if !slices.Contains(configs[0].Values, v) {
			t.Errorf("%s is not redacted", v)
		}
	}
	// The whole shape of one line with every token: its inbounds in order,
	// its outbounds and its rules.
	var got []string
	for _, in := range doc["inbounds"].([]any)[:15] {
		in := in.(map[string]any)
		got = append(got, fmt.Sprintf("%v:%v", in["tag"], in["port"]))
	}
	for _, o := range doc["outbounds"].([]any)[:11] {
		got = append(got, fmt.Sprint(o.(map[string]any)["tag"]))
	}
	for _, r := range doc["routing"].(map[string]any)["rules"].([]any)[:11] {
		r := r.(map[string]any)
		got = append(got, fmt.Sprintf("%v>%v", r["inboundTag"], r["outboundTag"]))
	}
	want := []string{
		"spb@lv/reality:11000", "spb@lv/reality/udp:11010", "spb@lv/reality_split:11001", "spb@lv/xhttp:11002", "spb@lv/xhttp/udp:11012",
		"spb@lv/xhttp_reality:11003", "spb@lv/xhttp_reality/udp:11013", "spb@lv/mkcp:11004", "spb@lv/mkcp/udp:11014",
		"spb@lv/hysteria2:11005", "spb@lv/hysteria2/udp:11015", "spb@lv/cdn/0:11040", "spb@lv/cdn/1:11041", "spb@lv/door/0:11070", "spb@lv/door/1:11071",
		"block", "out:spb@lv/reality", "out:spb@lv/reality_split", "out:spb@lv/xhttp", "out:spb@lv/xhttp_reality", "out:spb@lv/mkcp",
		"out:spb@lv/hysteria2", "out:spb@lv/cdn/0", "out:spb@lv/cdn/1", "out:spb@lv/door/0", "out:spb@lv/door/1",
		"[spb@lv/reality spb@lv/reality/udp]>out:spb@lv/reality", "[spb@lv/reality_split]>out:spb@lv/reality_split",
		"[spb@lv/xhttp spb@lv/xhttp/udp]>out:spb@lv/xhttp", "[spb@lv/xhttp_reality spb@lv/xhttp_reality/udp]>out:spb@lv/xhttp_reality",
		"[spb@lv/mkcp spb@lv/mkcp/udp]>out:spb@lv/mkcp", "[spb@lv/hysteria2 spb@lv/hysteria2/udp]>out:spb@lv/hysteria2",
		"[spb@lv/cdn/0]>out:spb@lv/cdn/0", "[spb@lv/cdn/1]>out:spb@lv/cdn/1", "[spb@lv/door/0]>out:spb@lv/door/0", "[spb@lv/door/1]>out:spb@lv/door/1",
		"[lv-1@lv/reality lv-1@lv/reality/udp]>out:lv-1@lv/reality",
	}
	if !slices.Equal(got, want) {
		t.Errorf("shape\n got %q\nwant %q", got, want)
	}
	if rules := doc["routing"].(map[string]any)["rules"].([]any); len(rules) != 13 {
		t.Errorf("%d rules", len(rules))
	}

	// Empty, or not there yet: no check, and Xray still starts.
	empty := "# none yet\n"
	for name, targets := range map[string]*string{"empty": &empty, "missing": nil} {
		configs, file, err := canarySource(t, targets, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := norm(t, asJSON(t, configs[0])); got != `{"inbounds":[],"outbounds":[`+blockJSON+`],"routing":{"rules":[{"network":"tcp,udp","outboundTag":"block"}]}}` {
			t.Errorf("%s: %s", name, got)
		}
		if note := configs[0].Refs[0].Note; note != "no target in "+file+" yet: every check fails" {
			t.Errorf("%s: %s", name, note)
		}
	}
}

func TestCanaryRefusals(t *testing.T) {
	ok := canary1("spb@lv")
	bad := ok + "\n" + strings.Replace(canary1("lv-1@lv", "hy2=8448,4a7f00,none"), " 443 ", " 0 ", 1)
	canaryWith := func(opts string) map[string]string {
		return map[string]string{"canary.json": `{"$canary": {` + opts + `}}`}
	}
	for _, tc := range []struct {
		name    string
		targets string
		files   map[string]string
		want    string
	}{
		{"a malformed line", bad, nil, "canary.json: the top level: TARGETS line 2 (lv-1@lv): the port is not a number from 1 to 65535"},
		{"a path for $canary", ok, map[string]string{"canary.json": `{"$canary": "TARGETS"}`}, `"$canary" takes an object of "targets"`},
		{"an option it doesn't know", ok, canaryWith(`"targets": "TARGETS", "udp_target": "1.1.1.1:53", "profile": "mkcp"`), `"$canary" takes an object of "targets", the absolute path of the canary/1 lines, and "udp_target", <host>:<port>, and this one also holds "profile"`},
		{"no targets", ok, canaryWith(`"udp_target": "1.1.1.1:53"`), `"targets" of "$canary" is an absolute path`},
		{"a relative targets", ok, canaryWith(`"targets": "run/secrets/targets", "udp_target": "1.1.1.1:53"`), `"targets" of "$canary" is an absolute path`},
		{"no udp_target", ok, canaryWith(`"targets": "TARGETS"`), `"udp_target" of "$canary" is not <host>:<port>`},
		{"a udp_target with no port", ok, canaryWith(`"targets": "TARGETS", "udp_target": "1.1.1.1"`), `"udp_target" of "$canary" is not`},
		{"a udp_target on port 0", ok, canaryWith(`"targets": "TARGETS", "udp_target": "1.1.1.1:0"`), `"udp_target" of "$canary" is not`},
		{"an IPv6 udp_target unbracketed", ok, canaryWith(`"targets": "TARGETS", "udp_target": "2001:db8::53:53"`), `"udp_target" of "$canary" is not`},
		{"a directory for targets", ok, canaryWith(`"targets": "/", "udp_target": "1.1.1.1:53"`), "/ is a directory"},
		{"$canary beside log, which envconf refuses", ok, map[string]string{"canary.json": `{"log": {}, "$canary": {"targets": "TARGETS", "udp_target": "1.1.1.1:53"}}`}, `an object holding "$canary" holds nothing else, and this one also holds log`},
		{"$canary inside a config", ok, map[string]string{"canary.json": `{"x": {"$canary": {"targets": "TARGETS", "udp_target": "1.1.1.1:53"}}}`}, `x: $canary stands for a whole config: put it alone in a file of its own, as {"$canary": {...}}`},
		{"two of them", ok, map[string]string{"zz.json": `{"$canary": {"targets": "TARGETS", "udp_target": "1.1.1.1:53"}}`}, "zz.json: a second $canary"},
		{"routing in another file", ok, map[string]string{"zz.json": `{"routing": {"rules": []}}`}, "zz.json holds routing, which only $canary may: its last rule blocks"},
		{"an outbound in another file", ok, map[string]string{"log.json": `{"outbounds": [{"protocol": "freedom"}]}`}, "log.json holds outbounds, which only $canary may"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, file, err := canarySource(t, &tc.targets, tc.files)
			want := strings.ReplaceAll(tc.want, "TARGETS", file)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v\nwant %q", err, want)
			}
			for _, secret := range append(cnSecrets, "a1b2", cnEnc) {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q quotes the line", err)
				}
			}
		})
	}
}
