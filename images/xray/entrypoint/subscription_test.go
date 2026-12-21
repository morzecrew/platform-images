package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const subConfig = `{"inbounds": [{"port": 10808, "protocol": "socks"}],
 "outbounds": [{"tag": "dotdash-1-reality", "protocol": "vless",
   "settings": {"address": "relay.example.net", "port": 443, "id": "6e3c4bd2-5a4f-4b8e-9d1e-0f2a3b4c5d6e", "flow": "xtls-rprx-vision"},
   "streamSettings": {"network": "raw", "security": "reality", "realitySettings": {"password": "pbk-secret-value", "fingerprint": "chrome"}}},
  {"tag": "dns-out", "protocol": "dns"}],
 "routing": {"rules": []}}`

// A server that serves body with status at /<token>, and counts its requests.
func subServer(t *testing.T, status int, body string) (*httptest.Server, string, *int) {
	t.Helper()
	n := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*n++
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, srv.URL + "/0123456789abcdef0123456789abcdef", n
}

func urlFile(t *testing.T, u string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "subscription_url")
	if err := os.WriteFile(p, []byte(u+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFetchTakesTheOutbounds(t *testing.T) {
	_, u, _ := subServer(t, 200, subConfig)
	b, _, err := fetch(u, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), `[{"protocol":"vless",`) || !strings.HasSuffix(string(b), `{"protocol":"dns","tag":"dns-out"}]`) {
		t.Fatalf("outbounds: %s", b)
	}
	again, _, _ := fetch(u, nil)
	if string(again) != string(b) {
		t.Fatal("two fetches of one config differ")
	}
}

func TestFetchTakesWhatDotdashServes(t *testing.T) {
	body := `{"outbounds": [{"protocol": "vless", "tag": "a"}, {"protocol": "hysteria", "tag": "b"}, {"protocol": "dns", "tag": "dns-out"}]}`
	_, u, _ := subServer(t, 200, body)
	if _, _, err := fetch(u, nil); err != nil {
		t.Fatal(err)
	}
}

func TestFetchRefusesWithoutTheURL(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   string
	}{
		{404, "nope", "answered 404 Not Found"},
		{200, "dmxlc3M6Ly8=", "serves no Xray config"},
		{200, "", "serves nothing"},
		{200, `{"outbounds": []}`, "no outbounds"},
		{200, `{"outbounds": [{"tag": "x"}]}`, "outbound 1 has no protocol"},
		// Only what dotdash serves: a body that could route traffic elsewhere
		// is refused, its tag and protocol quoted.
		{200, `{"outbounds": [{"protocol": "vless"}, {"protocol": "freedom", "tag": "dotdash-x"}]}`,
			`outbound 2 ("dotdash-x") is "freedom", which a dotdash subscription never serves`},
		{200, `{"outbounds": [{"protocol": "blackhole"}]}`, `outbound 1 is "blackhole", which`},
		{200, `{"outbounds": [{"protocol": "socks", "tag": "a\nb"}]}`, `outbound 1 ("a\nb") is "socks", which`},
		{200, `{"outbounds": [{"protocol": "dns", "tag": "dotdash-x"}]}`, `outbound 1 ("dotdash-x") is "dns", which`},
		{200, `{"outbounds": [{"protocol": "dns"}]}`, `outbound 1 is "dns", which`},
		{200, strings.Repeat(" ", subMax+1), "serves more than"},
	} {
		_, u, _ := subServer(t, c.status, c.body)
		_, _, err := fetch(u, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d %.20q: %v, want %q", c.status, c.body, err, c.want)
		}
	}
	// A redirect is not followed, nor its Location quoted, parsable or not.
	for _, loc := range []string{"/0123456789abcdef/%zz", "/0123456789abcdef.json"} {
		redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", loc)
			w.WriteHeader(http.StatusFound)
		}))
		_, _, err := fetch(redir.URL+"/x", nil)
		redir.Close()
		if err == nil || err.Error() != "answered 302 Found" {
			t.Errorf("a redirect to %s: %v", loc, err)
		}
	}
	// Nor what a server puts in its reason phrase, or in a response so
	// malformed that Go quotes it.
	for _, answer := range []string{
		"HTTP/1.1 302 /0123456789abcdef/%zz\r\nContent-Length: 0\r\n\r\n",
		"/0123456789abcdef/%zz?fedcba9876543210\r\n\r\n",
	} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			if c, err := ln.Accept(); err == nil {
				_, _ = c.Read(make([]byte, 4096))
				_, _ = c.Write([]byte(answer))
				c.Close()
			}
		}()
		_, _, err = fetch("http://"+ln.Addr().String()+"/sub/0123456789abcdef?key=fedcba9876543210", nil)
		ln.Close()
		if err == nil || strings.Contains(err.Error(), "0123456789abcdef") || strings.Contains(err.Error(), "fedcba9876543210") {
			t.Errorf("answered %.20q: %v", answer, err)
		}
	}
	srv, u, _ := subServer(t, 200, subConfig)
	srv.Close()
	_, _, err := fetch(u, nil)
	if err == nil || strings.Contains(err.Error(), "0123456789abcdef") {
		t.Fatalf("an unreachable URL: %v", err)
	}
}

func TestFetchThroughTheProxy(t *testing.T) {
	via := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		via = r.URL.Host == "sub.example.net"
		_, _ = w.Write([]byte(subConfig))
	}))
	defer proxy.Close()
	p, _ := url.Parse(proxy.URL)
	if _, _, err := fetch("http://sub.example.net/0123", p); err != nil || !via {
		t.Fatalf("through the proxy: %v, via %v", err, via)
	}
}

// A body refused through the proxy is not fetched again directly, from
// outside the tunnel; a proxy that gives no body still falls back.
func TestARefusedBodyIsNotFetchedDirectly(t *testing.T) {
	refused := `{"outbounds": [{"protocol": "freedom", "tag": "dotdash-x"}]}`
	_, u, direct := subServer(t, 200, refused)
	proxy, _, _ := subServer(t, 200, refused)
	p, _ := url.Parse(proxy.URL)
	if _, _, err := getURL("f", u, p); err == nil || !strings.Contains(err.Error(), `is "freedom"`) || *direct != 0 {
		t.Fatalf("a refused body: %v, %d direct fetch(es)", err, *direct)
	}
	proxy.Close()
	if _, _, err := getURL("f", u, p); err == nil || *direct != 1 {
		t.Fatalf("a proxy that is down: %v, %d direct fetch(es)", err, *direct)
	}
	empty, _, _ := subServer(t, 200, "")
	p, _ = url.Parse(empty.URL)
	if _, _, err := getURL("f", u, p); err == nil || *direct != 2 {
		t.Fatalf("an empty body through the proxy: %v, %d direct fetch(es)", err, *direct)
	}
}

func TestSubscriptionResolvesAndRedacts(t *testing.T) {
	subs = map[string][]byte{}
	_, u, n := subServer(t, 200, subConfig)
	f := urlFile(t, u)
	res, err := subscription(f)
	if err != nil {
		t.Fatal(err)
	}
	if outs, _ := res.Value.([]any); len(outs) != 2 || res.Note != "2 outbound(s)" {
		t.Fatalf("value %v, note %q", res.Value, res.Note)
	}
	for _, want := range []string{u, "6e3c4bd2-5a4f-4b8e-9d1e-0f2a3b4c5d6e", "pbk-secret-value", "relay.example.net"} {
		if !slices.Contains(res.Secrets, want) {
			t.Errorf("not redacted: %s", want)
		}
	}
	for _, plain := range []string{"vless", "dotdash-1-reality", "xtls-rprx-vision", "chrome", "reality"} {
		if slices.Contains(res.Secrets, plain) {
			t.Errorf("redacted, though structure: %s", plain)
		}
	}
	// Resolved again, as the loop does once it has fetched: no second fetch.
	if _, err := subscription(f); err != nil || *n != 1 {
		t.Fatalf("resolved again: %v, %d fetches", err, *n)
	}
}

func TestSubscriptionMarksEverySocket(t *testing.T) {
	body := `{"outbounds": [
  {"tag": "a", "protocol": "vless", "streamSettings": {"network": "raw", "sockopt": {"tcpUserTimeout": 15000, "mark": 7}}},
  {"tag": "b", "protocol": "vless", "streamSettings": {"network": "xhttp", "xhttpSettings": {"path": "/p",
    "extra": {"downloadSettings": {"address": "cdn.example.net", "network": "xhttp"}}}}},
  {"tag": "c", "protocol": "hysteria", "streamSettings": {"network": "hysteria", "sockopt": null}},
  {"tag": "d", "protocol": "vless", "streamsettings": {"network": "raw", "SockOpt": {"Mark": 7,
    "customSockopt": [{"system": "linux", "level": "1", "opt": "36", "type": "int", "value": "7"}]}}},
  {"tag": "dns-out", "protocol": "dns"}]}`
	_, u, _ := subServer(t, 200, body)
	mark := func(v any, path ...string) any {
		for _, k := range path {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		return v
	}
	for _, m := range []int64{0, 11821} {
		subs, subMark = map[string][]byte{}, m
		res, err := subscription(urlFile(t, u))
		if err != nil {
			t.Fatal(err)
		}
		outs := res.Value.([]any)
		var want any = m
		for i, o := range outs {
			if i == 3 {
				continue // another spelling, below
			}
			if m == 0 && i == 0 {
				want = float64(7) // left as the subscription has it
			} else if m == 0 {
				want = nil
			}
			if got := mark(o, "streamSettings", "sockopt", "mark"); got != want {
				t.Errorf("mark %d, outbound %d: %v", m, i, got)
			}
		}
		if got := mark(outs[1], "streamSettings", "xhttpSettings", "extra", "downloadSettings", "sockopt", "mark"); m != 0 && got != want {
			t.Errorf("mark %d, downloadSettings: %v", m, got)
		}
		// Every spelling Xray's decoder takes is marked, and nothing that
		// sets a mark of its own is left.
		d := outs[3].(map[string]any)
		if so := mark(d, "streamsettings", "SockOpt").(map[string]any); m != 0 && (so["mark"] != want || so["Mark"] != nil || so["customSockopt"] != nil) {
			t.Errorf("mark %d, another spelling: %v", m, so)
		}
		if got := mark(outs[0], "streamSettings", "sockopt", "tcpUserTimeout"); got != float64(15000) {
			t.Errorf("mark %d: tcpUserTimeout %v", m, got)
		}
	}
	subMark = 0
	for _, c := range []struct{ mark, want string }{
		{"", ""}, {"11821", ""}, {"0x2e2d", ""}, {"2147483647", ""},
		{"0100", ""}, {"0080", ""}, {"0x", "XRAY_SUBSCRIPTION_MARK"}, {"0x-1", "XRAY_SUBSCRIPTION_MARK"},
		{"0", "XRAY_SUBSCRIPTION_MARK"}, {"-1", "XRAY_SUBSCRIPTION_MARK"}, {"2147483648", "XRAY_SUBSCRIPTION_MARK"}, {"dotdash", "XRAY_SUBSCRIPTION_MARK"},
	} {
		t.Setenv("XRAY_SUBSCRIPTION_MARK", c.mark)
		s, err := subscriptionSettings()
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%q: %v", c.mark, err)
		}
		if want := map[string]int64{"0x2e2d": 11821, "0100": 100, "0080": 80}[c.mark]; want != 0 && s.mark != want {
			t.Errorf("%s read as %d", c.mark, s.mark)
		}
	}
}

func TestSubscriptionFallsBackToTheCacheThenToNothing(t *testing.T) {
	subs = map[string][]byte{}
	// Made, when missing, by the first write.
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", filepath.Join(t.TempDir(), "cache"))
	_, u, _ := subServer(t, 200, subConfig)
	f := urlFile(t, u)
	if _, err := subscription(f); err != nil {
		t.Fatal(err)
	}
	writeCaches()
	if _, err := os.Stat(cacheFile(f)); err != nil {
		t.Fatal("no cache written:", err)
	}

	subs = map[string][]byte{}
	srv, gone, _ := subServer(t, 200, subConfig)
	srv.Close()
	if err := os.WriteFile(f, []byte(gone), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := subscription(f)
	if outs, _ := res.Value.([]any); err != nil || len(outs) != 2 {
		t.Fatalf("from the cache: %v, %v", res.Value, err)
	}

	subs = map[string][]byte{}
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", "")
	res, err = subscription(f)
	if outs, ok := res.Value.([]any); err != nil || !ok || len(outs) != 0 || res.Note != "no outbounds yet" {
		t.Fatalf("with nothing: %v, %q, %v", res.Value, res.Note, err)
	}
	if next(subSettings{interval: 3600e9}) != subRetry {
		t.Fatal("a subscription holding nothing is not retried sooner")
	}
}

// A start on the cache, its URL down, is fetched again every subRetry, not a
// whole interval later, until a fetch succeeds; then the interval is back.
func TestSubscriptionOnItsCacheIsRetriedTillAFetch(t *testing.T) {
	subs, subStale = map[string][]byte{}, map[string]bool{}
	defer func() { subs, subStale, subsDue = map[string][]byte{}, map[string]bool{}, time.Time{} }()
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", t.TempDir())
	srv, u, n := subServer(t, 200, subConfig)
	f := urlFile(t, u)
	if _, err := subscription(f); err != nil {
		t.Fatal(err)
	}
	writeCaches()

	subs = map[string][]byte{}
	gone, down, _ := subServer(t, 200, subConfig)
	gone.Close()
	if err := os.WriteFile(f, []byte(down), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := subscription(f); err != nil || res.Note != "2 outbound(s)" {
		t.Fatalf("from the cache: %q, %v", res.Note, err)
	}
	hour := subSettings{interval: time.Hour}
	subsDue = time.Now().Add(time.Hour) // as supervise sets it at start
	if next(hour) != subRetry {
		t.Fatal("a start on the cache is not retried sooner")
	}
	if restart, _ := refreshSubs(t.TempDir(), t.TempDir(), nil, hour); restart || next(hour) != subRetry {
		t.Fatal("a failed retry ended the retries")
	}

	// The URL answers, with what the cache holds: no restart, and the
	// subscription's own interval again.
	if err := os.WriteFile(f, []byte(u), 0o600); err != nil {
		t.Fatal(err)
	}
	before := *n
	if restart, _ := refreshSubs(t.TempDir(), t.TempDir(), nil, hour); restart || *n != before+1 {
		t.Fatalf("the retry: restart %v, %d fetches", restart, *n-before)
	}
	if d := next(hour); d < 59*time.Minute {
		t.Fatalf("after a fetch: next in %s, want the interval", d)
	}
	srv.Close()
}

// A subscription retried every subRetry doesn't take another, which holds its
// outbounds, along before that one's interval.
func TestRetryFetchesOnlyTheWaitingSubscription(t *testing.T) {
	_, waiting, nw := subServer(t, 200, subConfig)
	_, healthy, nh := subServer(t, 200, subConfig)
	w, h := urlFile(t, waiting), urlFile(t, healthy)
	subs = map[string][]byte{w: nil, h: []byte(`[]`)}
	defer func() { subs, subsDue = map[string][]byte{}, time.Time{} }()
	due := time.Now().Add(time.Hour)
	subsDue = due
	// Its outbounds changed, so the source would be resolved again: the test
	// stops at a source that isn't there.
	refreshSubs(filepath.Join(t.TempDir(), "none"), t.TempDir(), nil, subSettings{interval: time.Hour})
	if *nw != 1 || *nh != 0 || !subsDue.Equal(due) {
		t.Fatalf("waiting %d, healthy %d fetches; due moved %v", *nw, *nh, !subsDue.Equal(due))
	}
}

// A file of several URLs: each tried in turn, from the first on every fetch,
// and each redacted.
func TestSubscriptionTriesEachURLInTurn(t *testing.T) {
	subs, subStale = map[string][]byte{}, map[string]bool{}
	defer func() { subs, subStale, subsDue = map[string][]byte{}, map[string]bool{}, time.Time{} }()
	firstStatus, n1 := 503, 0
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n1++
		w.WriteHeader(firstStatus)
		_, _ = w.Write([]byte(subConfig))
	}))
	defer first.Close()
	_, second, n2 := subServer(t, 200, subConfig)
	u1 := first.URL + "/fedcba9876543210fedcba9876543210"
	f := urlFile(t, "# the preferred one first\n"+u1+"\n\n  "+second+"  ")

	// The first down: the second's outbounds.
	res, err := subscription(f)
	if outs, _ := res.Value.([]any); err != nil || len(outs) != 2 || n1 != 1 || *n2 != 1 {
		t.Fatalf("first down: %v, %v, %d and %d fetches", res.Value, err, n1, *n2)
	}
	for _, u := range []string{u1, second} {
		if !slices.Contains(res.Secrets, u) {
			t.Errorf("not redacted: %s", u)
		}
	}

	// The next fetch starts from the first again, which answers now.
	firstStatus = 200
	subsDue = time.Now()
	refreshSubs(t.TempDir(), t.TempDir(), nil, subSettings{interval: time.Hour})
	if n1 != 2 || *n2 != 1 {
		t.Fatalf("the refresh: %d fetches of the first, %d of the second, want 2 and 1", n1, *n2)
	}

	// All down, at start: the cache, and the error names no URL.
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", t.TempDir())
	writeCaches()
	subs = map[string][]byte{}
	first.Close()
	gone, down, _ := subServer(t, 200, subConfig)
	gone.Close()
	if err := os.WriteFile(f, []byte(u1+"\n"+down+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	us, _ := subscriptionURLs(f)
	if _, _, err := get(f, us, nil); err == nil || err.Error() != "none of its 2 URLs served a config" {
		t.Fatalf("all down: %v", err)
	}
	if res, err := subscription(f); err != nil || res.Note != "2 outbound(s)" || !subStale[f] {
		t.Fatalf("all down, from the cache: %q, %v", res.Note, err)
	}
}

func TestSubscriptionURLAndSettings(t *testing.T) {
	// One URL fails as it always has, with no line number.
	_, one, _ := subServer(t, 404, "")
	us, err := subscriptionURLs(urlFile(t, one))
	if err != nil || len(us) != 1 || us[0].url != one {
		t.Fatalf("one URL: %v, %v", us, err)
	}
	if _, _, err := get("f", us, nil); err == nil || err.Error() != "answered 404 Not Found" {
		t.Fatalf("one URL down: %v", err)
	}
	// A line refused is named by its number, never by what it holds.
	many := strings.Repeat("https://sub.example.net/0123456789abcdef\n", subMaxURLs+1)
	for _, c := range []struct{ file, want string }{
		{"ftp://x/y", "line 1: not an http or https URL"},
		{"# comment\nhttps://sub.example.net/0123456789abcdef\n\nsub.example.net/0123456789abcdef", "line 4: not an http or https URL"},
		{many, fmt.Sprintf("line %d: URL %d, where %d is the most", subMaxURLs+1, subMaxURLs+1, subMaxURLs)},
		{"\n# none\n", "does not hold an http or https URL"},
		// Plain http only to a loopback or private IP address, never a name.
		{"http://sub.example.net/0123456789abcdef", "line 1: an http URL whose host is not a loopback or private IP address; use https"},
		{"http://203.0.113.7:8088/0123456789abcdef", "line 1: an http URL whose host is not a loopback or private IP address; use https"},
		{"http://localhost:8088/0123456789abcdef", "line 1: an http URL whose host is not a loopback or private IP address; use https"},
		{"https://sub.example.net/0123456789abcdef\nhttp://[2001:db8::1]/0123456789abcdef", "line 2: an http URL whose host is not a loopback or private IP address; use https"},
	} {
		_, err := subscriptionURLs(urlFile(t, c.file))
		if err == nil || err.Error() != c.want || strings.Contains(err.Error(), "0123456789abcdef") {
			t.Errorf("%.30q: %v, want %q", c.file, err, c.want)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:8088/x", "http://10.1.0.4:8089/x", "http://172.17.0.1:8088/x",
		"http://192.168.1.2/x", "http://[::1]/x", "http://[fd00::2]/x", "https://203.0.113.7/x"} {
		if _, err := subscriptionURLs(urlFile(t, ok)); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, c := range []struct{ interval, proxy, want string }{
		{"1h", "", ""},
		{"1h", "socks5://127.0.0.1:10808", ""},
		{"500ms", "", "XRAY_SUBSCRIPTION_INTERVAL"},
		{"soon", "", "XRAY_SUBSCRIPTION_INTERVAL"},
		{"1h", "socks5://u:p@127.0.0.1:1", "login"},
		{"1h", "https://127.0.0.1:1", "XRAY_SUBSCRIPTION_PROXY"},
	} {
		t.Setenv("XRAY_SUBSCRIPTION_INTERVAL", c.interval)
		t.Setenv("XRAY_SUBSCRIPTION_PROXY", c.proxy)
		_, err := subscriptionSettings()
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s %s: %v", c.interval, c.proxy, err)
		}
	}
	t.Setenv("XRAY_SUBSCRIPTION_PROXY", "")
	for _, c := range []string{"/etc/xray", "/run", "/run/xray/cache"} {
		t.Setenv("XRAY_SUBSCRIPTION_CACHE", c)
		if _, err := subscriptionSettings(); err == nil || !strings.Contains(err.Error(), "overlaps") {
			t.Errorf("cache %s: %v", c, err)
		}
	}
}

func TestSubscriptionStartsThroughTheProxy(t *testing.T) {
	subs = map[string][]byte{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(subConfig))
	}))
	defer proxy.Close()
	subProxy, _ = url.Parse(proxy.URL)
	defer func() { subProxy = nil }()
	// Only the proxy reaches the address, which nothing here serves.
	res, err := subscription(urlFile(t, "http://10.255.255.1/0123"))
	if outs, _ := res.Value.([]any); err != nil || len(outs) != 2 {
		t.Fatalf("at start through the proxy: %v, %v", res.Value, err)
	}
}

// Nothing listens on XRAY_SUBSCRIPTION_PROXY at start, an inbound of this
// Xray: nothing is fetched, neither through it nor directly, and the first
// refresh waits for it.
func TestSubscriptionWaitsForItsOwnProxy(t *testing.T) {
	subs, subWait = map[string][]byte{}, false
	defer func() { subs, subWait, subProxy = map[string][]byte{}, false, nil }()
	_, u, n := subServer(t, 200, subConfig)
	file := urlFile(t, u)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	subProxy, _ = url.Parse("socks5h://" + l.Addr().String())
	_ = l.Close() // just before, so nothing else takes the port
	res, err := subscription(file)
	if outs, _ := res.Value.([]any); err != nil || len(outs) != 0 || *n != 0 || !subWait {
		t.Fatalf("at start, nothing on the proxy: %v, %v, %d requests, wait %v", res.Value, err, *n, subWait)
	}
}

func TestSubscriptionsSharingAFileNameAreRefusedWithACache(t *testing.T) {
	subs = map[string][]byte{}
	t.Setenv("XRAY_SUBSCRIPTION_CACHE", t.TempDir())
	_, u, _ := subServer(t, 200, subConfig)
	if _, err := subscription(urlFile(t, u)); err != nil {
		t.Fatal(err)
	}
	if _, err := subscription(urlFile(t, u)); err == nil || !strings.Contains(err.Error(), "rename one") {
		t.Fatalf("a second subscription_url: %v", err)
	}
}

// While a geodata file waits the refresh runs every 30 seconds, and the
// subscriptions are fetched only when their own interval comes round.
func TestRefreshKeepsTheSubscriptionsInterval(t *testing.T) {
	_, u, n := subServer(t, 200, subConfig)
	subs = map[string][]byte{urlFile(t, u): []byte(`[]`)}
	defer func() { subs, subsDue = map[string][]byte{}, time.Time{} }()
	subsDue = time.Now().Add(time.Hour)
	if refresh(t.TempDir(), t.TempDir(), nil, subSettings{interval: time.Hour}) || *n != 0 {
		t.Fatalf("fetched before its interval: %d requests", *n)
	}
}

// Once no geodata file waits, the timer comes back at the subscriptions' own
// due time rather than a full interval later.
func TestNextKeepsTheSubscriptionsDueTime(t *testing.T) {
	subs = map[string][]byte{"/run/secrets/s": []byte(`[]`)}
	defer func() { subs, subsDue = map[string][]byte{}, time.Time{} }()
	subsDue = time.Now().Add(10 * time.Minute)
	if d := next(subSettings{interval: time.Hour}); d > 10*time.Minute || d < 9*time.Minute {
		t.Fatalf("next: %s, want about 10m", d)
	}
}

// The early fetch: once per set of links down for linkDown, and again only
// once a link goes down after that fetch.
func TestEarlyFetchOncePerNewSetOfDownLinks(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tags := map[string]bool{"dotdash-1": true, "dotdash-relay-1": true, "dotdash-relay-1-hy2": true}
	up, down := linkStatus{Alive: true, Delay: 90}, linkStatus{}
	d := linkDowns{}
	fetched := t0 // the subscriptions' last fetch
	step := func(at time.Duration, obs map[string]linkStatus, want int) {
		t.Helper()
		if n := d.observe(t0.Add(at), obs, tags, fetched); n != want {
			t.Fatalf("at %s: %d, want %d", at, n, want)
		}
		if want > 0 {
			fetched = t0.Add(at)
		}
	}
	step(time.Minute, map[string]linkStatus{"dotdash-1": down, "dotdash-relay-1": up, "openflux": down}, 0)
	step(3*time.Minute+59*time.Second, map[string]linkStatus{"dotdash-1": down}, 0)
	// Down for linkDown: a new set, fetched for once.
	step(4*time.Minute, map[string]linkStatus{"dotdash-1": down}, 1)
	step(5*time.Minute, map[string]linkStatus{"dotdash-1": down, "dotdash-relay-1": up}, 0)
	// A restarted Xray's first read leaves a link out: what was seen holds.
	step(6*time.Minute, map[string]linkStatus{}, 0)
	// A link down since after the fetch: the set grew.
	step(7*time.Minute, map[string]linkStatus{"dotdash-1": down, "dotdash-relay-1": down}, 0)
	step(10*time.Minute, map[string]linkStatus{"dotdash-1": down, "dotdash-relay-1": down}, 2)
	step(20*time.Minute, map[string]linkStatus{"dotdash-1": down, "dotdash-relay-1": down}, 0)
	// Emptied, then filled again.
	step(21*time.Minute, map[string]linkStatus{"dotdash-1": up, "dotdash-relay-1": up}, 0)
	step(22*time.Minute, map[string]linkStatus{"dotdash-1": down}, 0)
	step(25*time.Minute, map[string]linkStatus{"dotdash-1": down}, 1)
	// A link gone from the subscriptions is forgotten.
	delete(tags, "dotdash-1")
	step(26*time.Minute, map[string]linkStatus{"dotdash-1": down}, 0)
	if _, kept := d["dotdash-1"]; kept {
		t.Fatal("a link gone from the subscriptions is still watched")
	}
}

// Links of one server go down within a probe's minute of each other: the
// first past linkDown fetches, and the others, down before that fetch, don't.
// Nor does a link down before a fetch at the interval.
func TestEarlyFetchSkipsLinksDownBeforeTheLastFetch(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tags := map[string]bool{"dotdash-relay-1": true, "dotdash-relay-1-hy2": true}
	d := linkDowns{}
	d.observe(t0, map[string]linkStatus{"dotdash-relay-1": {}}, tags, t0.Add(-time.Hour))
	d.observe(t0.Add(30*time.Second), map[string]linkStatus{"dotdash-relay-1-hy2": {}}, tags, t0.Add(-time.Hour))
	if n := d.observe(t0.Add(3*time.Minute), nil, tags, t0.Add(-time.Hour)); n != 1 {
		t.Fatalf("the first past linkDown: %d", n)
	}
	if n := d.observe(t0.Add(3*time.Minute+30*time.Second), nil, tags, t0.Add(3*time.Minute)); n != 0 {
		t.Fatalf("the second, down before that fetch: %d", n)
	}
	e := linkDowns{}
	e.observe(t0, map[string]linkStatus{"dotdash-relay-1": {}}, tags, t0.Add(-time.Hour))
	if n := e.observe(t0.Add(4*time.Minute), nil, tags, t0.Add(time.Minute)); n != 0 {
		t.Fatalf("down before the interval's fetch: %d", n)
	}
}

// The early fetch is on only with a subscription and XRAY_METRICS_URL, and
// watches the subscriptions' tags alone.
func TestEarlyFetchNeedsASubscriptionAndMetrics(t *testing.T) {
	t.Cleanup(func() { subs = map[string][]byte{} })
	subs = map[string][]byte{}
	t.Setenv("XRAY_METRICS_URL", "http://127.0.0.1:7893")
	if linkWatch() != nil {
		t.Fatal("on without a subscription")
	}
	subs = map[string][]byte{"/run/secrets/s": []byte(`[{"protocol":"vless","tag":"dotdash-1"},{"protocol":"dns","tag":"dns-out"}]`), "/run/secrets/w": nil}
	if u := linkWatch(); u == nil || u.String() != "http://127.0.0.1:7893/debug/vars" {
		t.Fatalf("with both: %v", u)
	}
	if tags := subTags(); len(tags) != 2 || !tags["dotdash-1"] || !tags["dns-out"] {
		t.Fatalf("tags: %v", tags)
	}
	for _, v := range []string{"", "127.0.0.1:7893"} {
		t.Setenv("XRAY_METRICS_URL", v)
		if linkWatch() != nil {
			t.Fatalf("on with XRAY_METRICS_URL=%q", v)
		}
	}
}

// Only an interval's fetch that got every subscription moves subsFetched: one
// that failed leaves a link that went down before it to the early fetch.
func TestOnlyAWholeFetchCountsForTheEarlyFetch(t *testing.T) {
	_, bad, _ := subServer(t, 500, "")
	_, u, _ := subServer(t, 200, subConfig)
	b, _, err := fetch(u, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { subs, subsDue, subsFetched = map[string][]byte{}, time.Time{}, time.Time{} }()
	subs, subsDue, subsFetched = map[string][]byte{urlFile(t, bad): b}, time.Time{}, time.Time{}
	if refreshSubs(t.TempDir(), t.TempDir(), nil, subSettings{interval: time.Hour}); !subsFetched.IsZero() {
		t.Fatal("a failed fetch counts")
	}
	subs, subsDue = map[string][]byte{urlFile(t, u): b}, time.Time{}
	if refreshSubs(t.TempDir(), t.TempDir(), nil, subSettings{interval: time.Hour}); subsFetched.IsZero() {
		t.Fatal("a whole fetch doesn't count")
	}
}
