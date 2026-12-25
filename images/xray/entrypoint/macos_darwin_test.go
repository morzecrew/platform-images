package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// `scutil --dns` on macOS 26 with the temporary key in place, as CI's Mac
// printed it.
const scutilDNS = `DNS configuration

resolver #1
  nameserver[0] : 169.254.10.1
  flags    : Supplemental, Request A records
  reach    : 0x00000002 (Reachable)
  order    : 101800

resolver #2
  nameserver[0] : 192.168.64.1
  if_index : 7 (en0)
  flags    : Request A records
  reach    : 0x00020002 (Reachable,Directly Reachable Address)
  order    : 200000
`

func TestFirstResolver(t *testing.T) {
	if got := firstResolver(scutilDNS); got != "169.254.10.1" {
		t.Fatalf("firstResolver = %q", got)
	}
	if got := firstResolver("DNS configuration\n\nresolver #1\n  domain   : local\n  options  : mdns\n\nresolver #2\n  nameserver[0] : 10.0.0.1\n"); got != "" {
		t.Fatalf("a first resolver with no nameserver gave %q", got)
	}
	if got := firstResolver("No DNS configuration available\n"); got != "" {
		t.Fatalf("no resolver gave %q", got)
	}
}

func TestTunResolver(t *testing.T) {
	cfg := func(docs ...any) []*envconf.Config {
		var cs []*envconf.Config
		for _, d := range docs {
			cs = append(cs, &envconf.Config{Doc: d})
		}
		return cs
	}
	tun := func(gateway ...any) map[string]any {
		s := map[string]any{"name": "utun9"}
		if gateway != nil {
			s["gateway"] = gateway
		}
		return map[string]any{"inbounds": []any{map[string]any{"protocol": "tun", "settings": s}}}
	}
	other := map[string]any{"inbounds": []any{map[string]any{"protocol": "socks"}}, "outbounds": []any{}}
	tagged := func(tag, protocol string) map[string]any {
		return map[string]any{"inbounds": []any{map[string]any{"tag": tag, "protocol": protocol}}}
	}
	for _, c := range []struct {
		name    string
		configs []*envconf.Config
		want    string // "" for a refusal
	}{
		{"no gateway", cfg(other, tun()), "169.254.10.1"},
		{"an IPv4 gateway after an IPv6 one", cfg(tun("fd00::1/64", "10.7.0.1/30", "10.8.0.1/30")), "10.7.0.1"},
		{"only IPv6", cfg(tun("fd00::1/64")), ""},
		{"not a prefix", cfg(tun("10.7.0.1")), ""},
		{"no tun inbound", cfg(other), ""},
		{"a later file's untagged tun in place of an earlier one", cfg(tun("10.7.0.1/30"), tun("10.9.0.1/30")), "10.9.0.1"},
		{"two in one file", cfg(map[string]any{"inbounds": []any{tun()["inbounds"].([]any)[0], tun()["inbounds"].([]any)[0]}}), ""},
		{"TUN, as Xray reads any case", cfg(tagged("t", "TUN")), "169.254.10.1"},
		{"a later file's inbound in place of the tun", cfg(tagged("t", "tun"), tagged("t", "socks")), ""},
		{"a later file's tun in place of another inbound", cfg(tagged("t", "socks"), tagged("t", "tun")), "169.254.10.1"},
		{"a second tun with another tag", cfg(tagged("a", "tun"), tagged("b", "tun")), ""},
	} {
		got, err := tunResolver(c.configs)
		if c.want == "" && err == nil {
			t.Errorf("%s: %s, not a refusal", c.name, got)
		}
		if c.want != "" && (err != nil || got.String() != c.want) {
			t.Errorf("%s: %s, %v; want %s", c.name, got, err, c.want)
		}
	}
}

// The image's own copy is linked for a file active/ lacks, and a pinned file
// fetched later takes its place.
func TestOwnGeodata(t *testing.T) {
	old := ownGeo
	ownGeo = t.TempDir()
	t.Cleanup(func() { ownGeo = old })
	geoDir = t.TempDir()
	active := filepath.Join(geoDir, "active")
	for _, d := range []string{ownGeo, active} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"geoip.dat", "geosite.dat"} {
		if err := os.WriteFile(filepath.Join(ownGeo, n), []byte("own"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := linkOwnGeodata(active); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(geoDir, ".geoip.dat-1")
	if err := os.WriteFile(tmp, []byte("pinned"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := install(&geoFile{name: "geoip.dat"}, tmp); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]string{"geoip.dat": "pinned", "geosite.dat": "own"} {
		if b, err := os.ReadFile(filepath.Join(active, n)); err != nil || string(b) != want {
			t.Errorf("active/%s: %q, %v; want %q", n, b, err, want)
		}
	}
}

func TestSplitResolvers(t *testing.T) {
	got, err := splitResolvers(" TS.net.=100.100.100.100, corp.example=192.0.2.53 ")
	if err != nil || len(got) != 2 || got[0].domain != "ts.net" || got[0].addr.String() != "100.100.100.100" ||
		got[1].domain != "corp.example" || got[1].addr.String() != "192.0.2.53" {
		t.Fatalf("splitResolvers = %v, %v", got, err)
	}
	if got, err := splitResolvers(""); err != nil || got != nil {
		t.Fatalf("splitResolvers(\"\") = %v, %v", got, err)
	}
	long := strings.Repeat("a", 64) + ".example"
	for _, bad := range []string{"ts.net", "=100.100.100.100", "ts.net=host", `t"s=1.1.1.1`, "a b=1.1.1.1",
		"ts..net=1.1.1.1", long + "=1.1.1.1", "ts.net=fe80::1%en0", "ts.net=fe80::1%en0\nquit"} {
		if _, err := splitResolvers(bad); err == nil {
			t.Errorf("splitResolvers(%q) took it", bad)
		}
	}
}

// A Mac's /etc/localtime; Linux's is read from a mount, as TestHostZone lays
// out.
func TestHostZoneHere(t *testing.T) {
	target, err := os.Readlink("/etc/localtime")
	if err != nil {
		t.Fatal(err)
	}
	name, loc, err := hostZone("/")
	if err != nil || loc == nil || !strings.HasSuffix(target, "/"+name) || name == "" {
		t.Errorf("hostZone(/) = %q, %v, %v; /etc/localtime -> %s", name, loc, err, target)
	}
	locale, langs, err := consoleLocale()
	if err != nil && err.Error() != "no one is logged in at the console" {
		t.Errorf("the console user's locale: %v", err)
	}
	t.Logf("console locale %q, languages %q, %v", locale, langs, err)
}

func TestDefaultRoute(t *testing.T) {
	const head = "Routing tables\n\nInternet:\nDestination        Gateway            Flags               Netif Expire\n"
	for out, want := range map[string]bool{
		head + "default            192.168.64.1       UGScg                 en0       \n1                  169.254.10.1       UGSc              utun99       \n": true,
		head + "default            link#24            UCSg              utun99       \ndefault            192.168.64.1       UGScIg                en0       \n": true,
		head + "default            100.64.0.1         UGScg             utun4       \n":                                                                          false,
		head + "default            link#7             UCSI                  en0      !\n":                                                                        false,
		head + "127                127.0.0.1          UCS                   lo0       \n":                                                                        false,
		"": false,
	} {
		if got := defaultRoute(out); got != want {
			t.Errorf("defaultRoute = %v for\n%s", got, out)
		}
	}
	if !routed() {
		t.Error("this Mac has no default route")
	}
}
