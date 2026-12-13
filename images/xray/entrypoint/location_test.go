package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// socksProxy is a SOCKS5 proxy that takes every CONNECT to example.com to
// target, closes one to closed.example once taken, and refuses any other. It returns its URL and the hosts asked for,
// as the client gave them.
func socksProxy(t *testing.T, target string) (*url.URL, func() []string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var asked []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b := make([]byte, 256)
				if _, err := io.ReadFull(c, b[:2]); err != nil {
					return
				}
				io.ReadFull(c, b[:b[1]])
				c.Write([]byte{5, 0})
				if _, err := io.ReadFull(c, b[:4]); err != nil {
					return
				}
				host := ""
				switch b[3] {
				case 3: // a name: socks5h
					io.ReadFull(c, b[:1])
					n := int(b[0])
					io.ReadFull(c, b[:n])
					host = string(b[:n])
				case 1:
					io.ReadFull(c, b[:4])
					host = net.IP(b[:4]).String()
				case 4:
					io.ReadFull(c, b[:16])
					host = net.IP(b[:16]).String()
				}
				io.ReadFull(c, b[:2])
				mu.Lock()
				asked = append(asked, host)
				mu.Unlock()
				if host == "closed.example" { // as Xray when its outbound gets nowhere
					c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				if host != "example.com" {
					c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0}) // host unreachable
					return
				}
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				go io.Copy(up, c)
				io.Copy(c, up)
			}()
		}
	}()
	u, _ := url.Parse("socks5h://" + ln.Addr().String())
	return u, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Sorted(slices.Values(asked))
	}
}

// lookupServer answers as the lookups do, on paths of example.com, and
// returns a client that goes through a proxy to it, and the hosts the
// proxy was asked for.
func lookupServer(t *testing.T) (*http.Client, string, func() []string) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v4":
			io.WriteString(w, "203.0.113.42\n")
		case "/v6":
			io.WriteString(w, "2001:db8::42")
		case "/info/203.0.113.42/json":
			io.WriteString(w, `{"ip": "203.0.113.42", "country": "XX", "region": "Region", "city": "City", "timezone": "Europe/Berlin"}`)
		case "/info/2001:db8::42/json":
			io.WriteString(w, `{"ip": "2001:db8::42", "country": "XY", "city": "Town\u001b[31m", "timezone": "Europe/Riga"}`)
		case "/big":
			w.Write(bytes.Repeat([]byte("1"), lookupMax+1))
		case "/evil/203.0.113.42/json":
			io.WriteString(w, `{"timezone": "Europe/Berlin; rm -rf ~"}`)
		default:
			http.Error(w, "no", http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)
	proxy, asked := socksProxy(t, srv.Listener.Addr().String())
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return &http.Client{
		Timeout: lookupTimeout,
		// A connection per lookup, so the proxy counts lookups.
		Transport: &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true},
	}, proxy.String(), asked
}

func urls(t *testing.T, v4, v6, info string) [3]*url.URL {
	var u [3]*url.URL
	for i, s := range []string{v4, v6, info} {
		if s != "" {
			p, err := url.Parse("https://example.com" + s)
			if err != nil {
				t.Fatal(err)
			}
			u[i] = p
		}
	}
	return u
}

// tzif is a TZif file of one fixed offset, which LoadLocationFromTZData
// takes: a host's /etc/localtime, without the system's tzdata.
func tzif(offset int32, abbr string) []byte {
	var b bytes.Buffer
	b.WriteString("TZif")
	b.Write(make([]byte, 16)) // version 1, reserved
	for _, n := range []uint32{0, 0, 0, 0, 1, uint32(len(abbr) + 1)} {
		binary.Write(&b, binary.BigEndian, n)
	}
	binary.Write(&b, binary.BigEndian, offset)
	b.Write([]byte{0, 0})
	b.WriteString(abbr + "\x00")
	return b.Bytes()
}

// hostRoot lays out a host's / with these files and links under a new
// directory, and returns it.
func hostRoot(t *testing.T, files map[string][]byte, links map[string]string) string {
	root := t.TempDir()
	for p, b := range files {
		os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755)
		if err := os.WriteFile(filepath.Join(root, p), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for p, target := range links {
		os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755)
		if err := os.Symlink(target, filepath.Join(root, p)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLocateBothFamilies(t *testing.T) {
	c, via, asked := lookupServer(t)
	riga := tzif(2*3600, "EET")
	root := hostRoot(t, map[string][]byte{
		"usr/share/zoneinfo/Etc/GMT-2": riga,
		"etc/locale.conf":              []byte("# system\nLANG=\"eo.UTF-8\"\n"),
	}, map[string]string{"etc/localtime": "../usr/share/zoneinfo/Etc/GMT-2"})
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	r := locate(c, via, urls(t, "/v4", "/v6", "/info"), root, now)

	if r.IPv4.Address != "203.0.113.42" || r.IPv4.Country != "XX" || r.IPv4.Timezone != "Europe/Berlin" || !r.IPv4.Estimated {
		t.Errorf("IPv4 exit: %+v", r.IPv4)
	}
	if r.IPv6.Address != "2001:db8::42" || r.IPv6.City != "Town[31m" || r.IPv6.Timezone != "Europe/Riga" {
		t.Errorf("IPv6 exit, its city's escape dropped: %+v", r.IPv6)
	}
	// A Mac reads its console user's locale, not the root's locale file.
	locale, localeLine := "eo.UTF-8", "Locale           eo.UTF-8 (system default)\n"
	if runtime.GOOS == "darwin" {
		locale, localeLine = r.Host.Locale, "Locale           "
	}
	if r.Host.Timezone != "Etc/GMT-2" || r.Host.Offset != "+02:00" || r.Host.Locale != locale {
		t.Errorf("host: %+v", r.Host)
	}
	// The IPv4 exit is +01:00 in January, the IPv6 one +02:00, and +03:00 in summer.
	if r.IPv4.Clock != clockDiffers || r.IPv6.Clock != clockSameNow || !r.Mixed {
		t.Errorf("clocks: IPv4 %s, IPv6 %s, mixed %v", r.IPv4.Clock, r.IPv6.Clock, r.Mixed)
	}
	suggest := "sudo timedatectl set-timezone Europe/Berlin"
	if runtime.GOOS == "darwin" {
		suggest = "sudo systemsetup -settimezone Europe/Berlin"
	}
	if r.Suggest != suggest {
		t.Errorf("suggest: %q", r.Suggest)
	}
	// Every lookup went through the proxy, by name.
	if got := strings.Join(asked(), " "); got != "example.com example.com example.com example.com" {
		t.Errorf("the proxy was asked for %q", got)
	}

	var b bytes.Buffer
	writeLocation(&b, r)
	for _, want := range []string{
		"IPv4 exit        203.0.113.42, XX (Region, City), Europe/Berlin (estimated)\n",
		"IPv6 exit        2001:db8::42, XY (Town[31m), Europe/Riga (estimated)\n",
		"Exits            mixed: the IPv4 and IPv6 exits' timezones keep different clocks\n",
		"Host timezone    Etc/GMT-2\n",
		"                 different from the IPv4 exit's: +02:00 here, +01:00 there\n",
		"                 same as the IPv6 exit's now (+02:00), but not all year\n",
		localeLine,
		"Changed          nothing\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in\n%s", want, b.String())
		}
	}
	j, _ := json.Marshal(r)
	if !strings.HasPrefix(string(j), `{"location":1,"ipv4":{"address":"203.0.113.42"`) || !strings.HasSuffix(string(j), `"changed":"nothing"}`) {
		t.Errorf("json: %s", j)
	}
}

func TestLocateFailures(t *testing.T) {
	c, via, asked := lookupServer(t)
	root := t.TempDir() // no /etc at all
	now := time.Now()

	// One family failing, the other's address alone (no details asked).
	r := locate(c, via, [3]*url.URL{urls(t, "/v4", "", "")[0], mustURL(t, "https://unreachable.example/")}, root, now)
	if r.IPv4.Address != "203.0.113.42" || r.IPv4.Estimated || r.IPv4.Clock != clockUnknown {
		t.Errorf("IPv4 exit: %+v", r.IPv4)
	}
	if !strings.HasPrefix(r.IPv6.Error, "unreachable.example through "+via+": ") || r.IPv6.Address != "" {
		t.Errorf("IPv6 exit: %+v", r.IPv6)
	}
	if got := strings.Join(asked(), " "); got != "example.com unreachable.example" {
		t.Errorf("the proxy was asked for %q: a failure is not retried", got)
	}
	if r.Host.TimezoneError != "/etc/localtime: no such file or directory" || r.Suggest != "" {
		t.Errorf("host: %+v, suggest %q", r.Host, r.Suggest)
	}
	var b bytes.Buffer
	writeLocation(&b, r)
	if !strings.Contains(b.String(), "IPv6 exit        not observed: unreachable.example through") ||
		!strings.Contains(b.String(), "Host timezone    unknown: /etc/localtime: no such file or directory\n") {
		t.Errorf("text:\n%s", b.String())
	}

	// An answer over 64 KiB, an answer of the wrong family, a status other
	// than 2xx, a timezone no shell should see, and a family skipped.
	r = locate(c, via, urls(t, "/big", "/v4", "/evil"), root, now)
	if !strings.HasSuffix(r.IPv4.Error, ": answered more than 64 KiB") {
		t.Errorf("an answer over 64 KiB: %+v", r.IPv4)
	}
	if r.IPv6.Error != `example.com answered "203.0.113.42", not an IPv6 address` {
		t.Errorf("an IPv4 address for IPv6: %+v", r.IPv6)
	}
	r = locate(c, via, urls(t, "/v4", "", "/evil"), root, now)
	if r.IPv4.DetailsError == "" || r.IPv4.loc != nil || r.Suggest != "" || !r.IPv6.Skipped {
		t.Errorf("a timezone with a shell's words: %+v, suggest %q, IPv6 %+v", r.IPv4, r.Suggest, r.IPv6)
	}
	r = locate(c, via, [3]*url.URL{mustURL(t, "https://closed.example/")}, root, now)
	if r.IPv4.Error != "closed.example through "+via+": closed with no answer: no way out through it" {
		t.Errorf("a proxy that takes the request and closes: %+v", r.IPv4)
	}
	r = locate(c, via, urls(t, "/v4", "", "/nothing"), root, now)
	if !strings.HasSuffix(r.IPv4.DetailsError, ": answered 503 Service Unavailable") || r.IPv4.Address == "" {
		t.Errorf("details failing: %+v", r.IPv4)
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLocationCmdRefuses(t *testing.T) {
	for _, c := range []struct{ env, value, want string }{
		{"XRAY_EXIT_PROXY", "", "XRAY_EXIT_PROXY must be the proxy"},
		{"XRAY_EXIT_PROXY", "127.0.0.1:7891", "XRAY_EXIT_PROXY must be the proxy"},
		{"XRAY_EXIT_URL", "http://api.example/", "XRAY_EXIT_URL is not an https:// URL or none"},
		{"XRAY_EXIT_INFO_URL", "ipinfo.example", "XRAY_EXIT_INFO_URL is not an https:// URL or none"},
	} {
		t.Run(c.env, func(t *testing.T) {
			t.Setenv("XRAY_EXIT_PROXY", "socks5h://127.0.0.1:1")
			t.Setenv(c.env, c.value)
			var out, errb bytes.Buffer
			if code := locationCmd(nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), c.want) || out.Len() > 0 {
				t.Errorf("%s=%q: exit %d, %q; want 1 and %q", c.env, c.value, code, errb.String(), c.want)
			}
		})
	}
}

func TestClock(t *testing.T) {
	load := func(name string) *time.Location {
		l, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	winter := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2027, 7, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		a, b string
		now  time.Time
		want string
	}{
		// Both change at the same instant, an hour apart all year.
		{"Europe/Riga", "Europe/Berlin", winter, clockDiffers},
		{"Europe/Riga", "Europe/Berlin", summer, clockDiffers},
		// An alias keeps the same clock.
		{"Asia/Kolkata", "Asia/Calcutta", winter, clockSame},
		{"Europe/Berlin", "Europe/Paris", summer, clockSame},
		// No daylight saving on one side: the same in winter only.
		{"Europe/Berlin", "Africa/Lagos", winter, clockSameNow},
		{"Europe/Berlin", "Africa/Lagos", summer, clockDiffers},
	} {
		if got := clock(load(c.a), load(c.b), c.now); got != c.want {
			t.Errorf("%s vs %s at %s: %s, want %s", c.a, c.b, c.now.Format(time.DateOnly), got, c.want)
		}
	}
	if got := clock(nil, load("UTC"), winter); got != clockUnknown {
		t.Errorf("without a side: %s", got)
	}
}

func TestHostZone(t *testing.T) {
	eet, cet := tzif(2*3600, "EET"), tzif(3600, "CET")
	files := map[string][]byte{
		"usr/share/zoneinfo/posix/Europe/Riga": eet, // a copy, skipped
		"usr/share/zoneinfo/EET":               eet, // no Area/City: after one
		"usr/share/zoneinfo/Europe/Riga":       eet,
		"usr/share/zoneinfo/Europe/Berlin":     cet,
	}
	for _, c := range []struct {
		name, link, want string
		plain            []byte
	}{
		{name: "relative link", link: "../usr/share/zoneinfo/Europe/Berlin", want: "Europe/Berlin"},
		{name: "absolute link", link: "/usr/share/zoneinfo/Europe/Riga", want: "Europe/Riga"},
		{name: "plain copy", plain: eet, want: "Europe/Riga"},
		{name: "plain, matching nothing", plain: tzif(-5*3600, "EST"), want: ""},
	} {
		f := map[string][]byte{}
		for k, v := range files {
			f[k] = v
		}
		links := map[string]string{}
		if c.plain != nil {
			f["etc/localtime"] = c.plain
		} else {
			links["etc/localtime"] = c.link
		}
		name, loc, err := hostZone(hostRoot(t, f, links))
		if err != nil || name != c.want || loc == nil {
			t.Errorf("%s: %q, %v, %v; want %q", c.name, name, loc, err, c.want)
		}
	}
	// A link that leads where the root does not reach, as NixOS's into
	// /nix/store under a container's mounts: the zone it names, by the
	// image's tzdata; one that names no zone either: unknown, and why.
	name, loc, err := hostZone(hostRoot(t, nil, map[string]string{"etc/localtime": "/etc/zoneinfo/Europe/Riga"}))
	if err != nil || name != "Europe/Riga" || loc == nil || loc.String() != "Europe/Riga" {
		t.Errorf("a link out of reach naming a zone: %q, %v, %v", name, loc, err)
	}
	_, _, err = hostZone(hostRoot(t, nil, map[string]string{"etc/localtime": "/nix/store/tzdata/localtime"}))
	if err == nil || err.Error() != "/nix/store/tzdata/localtime: no such file or directory" {
		t.Errorf("a link to nothing: %v", err)
	}
}

// On the Mac it runs on, the host's / is /, and /etc/localtime names its zone
// by its link.
func TestHostZoneHere(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("a Mac's /etc/localtime; Linux's is read from a mount, as TestHostZone lays out")
	}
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

func TestSystemLocale(t *testing.T) {
	for _, c := range []struct {
		files map[string][]byte
		want  string
	}{
		{map[string][]byte{"etc/default/locale": []byte("#  File generated by update-locale\nLANG=eo.UTF-8\n")}, "eo.UTF-8"},
		{map[string][]byte{"etc/locale.conf": []byte("LC_TIME=C\n"), "etc/default/locale": []byte("LANG='C.UTF-8'\n")}, "C.UTF-8"},
		{nil, "no LANG in /etc/locale.conf or /etc/default/locale"},
	} {
		got, err := systemLocale(hostRoot(t, c.files, nil))
		if err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%v: %q, want %q", c.files, got, c.want)
		}
	}
}

func TestDefaultsArray(t *testing.T) {
	got := defaultsArray("(\n    \"en\",\n    ru,\n    \"zh-Hans\"\n)\n")
	if strings.Join(got, " ") != "en ru zh-Hans" {
		t.Errorf("%q", got)
	}
	if got := defaultsArray(""); got != nil {
		t.Errorf("nothing: %q", got)
	}
}
