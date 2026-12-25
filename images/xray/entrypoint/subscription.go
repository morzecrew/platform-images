package main

// {"$subscription": path} and the loop that keeps it current: the outbounds
// of an Xray config a URL serves, as an app's "custom config" subscription
// does, from the first of the file's URLs to answer, fetched at start and
// again every XRAY_SUBSCRIPTION_INTERVAL, or early once its links went down,
// with Xray restarted on the result when it changed and `xray run -test`
// passes it.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

const (
	subTimeout = 30 * time.Second // one fetch, the body included
	subMax     = 4 << 20          // the most a subscription may serve
	subRetry   = 30 * time.Second // between fetches while one has given nothing yet, or only its cache
	subStop    = 10 * time.Second // for Xray to exit before it is killed
	subMaxURLs = 16               // the most URLs one file names
	// The early fetch: a link down this long has missed three of a client's
	// probes, a minute apart, so it is no moment's loss.
	linkDown = 3 * time.Minute
	linkPoll = 30 * time.Second // between reads of the observatory: half a probe's minute
)

// What each subscription holds now, by the path of the file naming its URLs:
// the outbounds array of the last good fetch (or of the cache), nil while
// there is none. The resolver reads it when set, and fetches only when not,
// which is at start.
var subs = map[string][]byte{}

// The subscriptions that started on their cache, the start's fetch having
// failed: fetched every subRetry, as one holding nothing is, until a fetch
// succeeds, so a start while the URL is down doesn't wait out the interval.
var subStale = map[string]bool{}

// XRAY_SUBSCRIPTION_PROXY, set by start before anything is resolved, so the
// first fetch goes the way every later one does.
var subProxy *url.URL

// XRAY_SUBSCRIPTION_MARK, set by start before anything is resolved: the
// firewall mark every socket a subscription's outbounds open carries, 0 for
// none.
var subMark int64

// Set at start when nothing listens on XRAY_SUBSCRIPTION_PROXY yet: it is an
// inbound of this Xray, which isn't running. The start then fetches nothing,
// neither through it nor directly, where a TUN's resolver isn't up either,
// and Xray starts on the cache or on no outbounds at once; the first refresh
// runs as Xray starts, waits for the inbound to listen, and fetches through
// it.
var subWait bool

// When the subscriptions are next fetched: the refresh runs every 30 seconds
// while a geodata file waits (geodata.go), and they keep their own interval.
var subsDue time.Time

// When every subscription was last fetched, at their interval, or fetched
// early, whether that got them or not: the early fetch counts the links down
// since. An interval's fetch that failed doesn't count.
var subsFetched time.Time

// The keys whose values are an outbound's structure, shown in Xray's
// messages; every other string a subscription's outbounds hold is redacted.
var subPlain = map[string]bool{"protocol": true, "network": true, "security": true, "flow": true,
	"fingerprint": true, "mode": true, "tag": true, "type": true}

// subscription resolves {"$subscription": path}: the outbounds array of the
// Xray config the first of the http or https URLs in that file to answer
// serves. A fetch that fails at start falls back to the copy in
// XRAY_SUBSCRIPTION_CACHE, and with none the array is empty, so Xray starts
// on the rest of the config alone; either way the URLs are fetched again
// every subRetry until one answers. Its errors never show a URL: its path is
// the credential.
func subscription(name string) (envconf.Resolution, error) {
	us, err := subscriptionURLs(name)
	if err != nil {
		return envconf.Resolution{}, err
	}
	if p := cacheFile(name); p != "" {
		for other := range subs {
			if other != name && cacheFile(other) == p {
				return envconf.Resolution{}, fmt.Errorf("has the file name of %s, and XRAY_SUBSCRIPTION_CACHE keeps one copy per file name: rename one of them", other)
			}
		}
	}
	body, seen := subs[name]
	if !seen {
		// The cache's copy, and when it was issued: no config issued
		// earlier is taken now.
		// Unpinned, there is no floor, so no unchecked config is written with
		// a signed one's time.
		cached, floor, cacheErr := readCache(name)
		if len(subPins) > 0 {
			subIssued[name] = floor
		}
		var issued int64
		if subProxy != nil && ownInbound(subProxy) && unheard(subProxy.Host) {
			subWait = true
			err = errors.New("fetched once Xray listens on XRAY_SUBSCRIPTION_PROXY, as it starts")
		} else {
			body, issued, err = get(name, us, subProxy)
		}
		if err == nil {
			takeIssued(name, issued)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "subscription: %s: %v\n", name, err)
			if cacheErr != nil {
				fmt.Fprintf(os.Stderr, "subscription: %s: the copy in XRAY_SUBSCRIPTION_CACHE is not used: %v\n", name, cacheErr)
			}
			if body = cached; body != nil {
				subStale[name] = true
				fmt.Fprintf(os.Stderr, "subscription: %s: starting on the copy in XRAY_SUBSCRIPTION_CACHE\n", name)
			}
		}
		subs[name] = body
	}
	var secrets []string
	for _, u := range us {
		secrets = append(secrets, u.url)
	}
	if body == nil {
		return envconf.Resolution{Value: []any{}, Secrets: secrets, Note: "no outbounds yet"}, nil
	}
	var outs []any
	if err := json.Unmarshal(body, &outs); err != nil {
		return envconf.Resolution{}, fmt.Errorf("holds no outbounds array: %v", err)
	}
	if subMark != 0 {
		for _, o := range outs {
			markSockets(o, subMark)
		}
	}
	return envconf.Resolution{Value: outs, Secrets: append(secretsOf(outs, ""), secrets...),
		Note: fmt.Sprintf("%d outbound(s)", len(outs))}, nil
}

// A URL a subscription's file names, and its line there, which a message
// names in its place.
type subURL struct {
	line int
	url  string
}

// subscriptionURLs reads the file's http or https URLs, one a line, in the
// order they are tried: one subscription served by several hosts, so one
// down or blocked leaves the others. Plain http is for a loopback or private
// IP address only: anywhere else, whoever is on the path could rewrite the
// body. Blank lines and # comments are skipped; a line it refuses is named
// by its number, never by what it holds.
func subscriptionURLs(name string) ([]subURL, error) {
	s, err := envconf.ReadSecret(name)
	if err != nil {
		return nil, err
	}
	var out []subURL
	for i, raw := range strings.Split(s, "\n") {
		n, line := i+1, strings.TrimSpace(raw)
		if line == "" || line[0] == '#' {
			continue
		}
		if len(out) == subMaxURLs {
			return nil, fmt.Errorf("line %d: URL %d, where %d is the most", n, subMaxURLs+1, subMaxURLs)
		}
		u, err := url.Parse(line)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("line %d: not an http or https URL", n)
		}
		if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && (ip == nil || !(ip.IsLoopback() || ip.IsPrivate())) {
			// A name is refused too: through XRAY_SUBSCRIPTION_PROXY, socks5h,
			// it resolves at the proxy, where its address can't be checked.
			return nil, fmt.Errorf("line %d: an http URL whose host is not a loopback or private IP address; use https", n)
		}
		out = append(out, subURL{n, line})
	}
	if len(out) == 0 {
		return nil, errors.New("does not hold an http or https URL")
	}
	return out, nil
}

// ownInbound tells whether the proxy can be an inbound of this Xray: on
// loopback. A proxy elsewhere that refuses is down, and the start falls back
// to fetching directly at once, as before.
func ownInbound(u *url.URL) bool {
	h := u.Hostname()
	ip := net.ParseIP(h)
	return h == "localhost" || (ip != nil && ip.IsLoopback())
}

// unheard tells whether nothing listens on the host:port: a connection there
// is refused, not merely slow, as a remote proxy that is down would be.
func unheard(host string) bool {
	c, err := net.DialTimeout("tcp", host, time.Second)
	if err != nil {
		// Windows' own number for it is WSAECONNREFUSED, 10061, which Go's
		// ECONNREFUSED isn't there.
		return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061))
	}
	_ = c.Close()
	return false
}

// get tries the URLs in turn, from the first, the preferred one, on every
// fetch, and returns the outbounds of the first to serve them. Each URL that
// fails is told by its line when there are several.
// With a pin, a config issued before the one name runs on is refused, as a
// URL that failed is: an older body a relay keeps serving is not taken back.
func get(name string, us []subURL, proxy *url.URL) ([]byte, int64, error) {
	try := func(at, u string) ([]byte, int64, error) {
		b, issued, err := getURL(at, u, proxy)
		if err == nil && len(subPins) > 0 && issued < subIssued[name] {
			return nil, 0, fmt.Errorf("serves a config issued at %d, before the one it runs on (%d)", issued, subIssued[name])
		}
		return b, issued, err
	}
	if len(us) == 1 {
		return try(name, us[0].url)
	}
	for _, u := range us {
		at := fmt.Sprintf("%s: line %d", name, u.line)
		b, issued, err := try(at, u.url)
		if err == nil {
			return b, issued, nil
		}
		fmt.Fprintf(os.Stderr, "subscription: %s: %v\n", at, err)
	}
	return nil, 0, fmt.Errorf("none of its %d URLs served a config", len(us))
}

// refusal is a body fetched and refused for what it holds. Fetched again
// directly it would come back the same, from outside the tunnel.
type refusal struct{ error }

// getURL fetches through proxy first when it is set, and directly when that
// got no body Xray could be given.
func getURL(name, u string, proxy *url.URL) ([]byte, int64, error) {
	if proxy != nil {
		b, issued, err := fetch(u, proxy)
		if _, refused := err.(refusal); err == nil || refused {
			return b, issued, err
		}
		fmt.Fprintf(os.Stderr, "subscription: %s: through XRAY_SUBSCRIPTION_PROXY: %v\n", name, err)
	}
	return fetch(u, nil)
}

// fetch GETs the URL, through proxy when it is set, and returns the outbounds
// array of the config it serves, re-encoded, so two fetches of one config
// compare equal. One round trip, no redirect followed: an http.Client's
// errors quote the URL, and a Location header it cannot parse, whatever that
// holds. What else a server or proxy can put in an error, a reason phrase or
// a malformed response quoted back, is left out or scrubbed of the URL's
// path, the credential.
func fetch(u string, proxy *url.URL) (_ []byte, issued int64, err error) {
	tr := &http.Transport{Proxy: nil, ForceAttemptHTTP2: true}
	if proxy != nil {
		tr.Proxy = http.ProxyURL(proxy)
	}
	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), subTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, errors.New("does not hold a URL Go can request")
	}
	req.Header.Set("Accept", "application/json")
	// Each part of the path and query, as sent and decoded, whichever of them
	// holds the credential and however much of it an error quotes.
	parts := strings.FieldsFunc(req.URL.EscapedPath()+"/"+req.URL.Path+"?"+req.URL.RawQuery,
		func(r rune) bool { return strings.ContainsRune("/?&=", r) })
	slices.SortFunc(parts, func(a, b string) int { return len(b) - len(a) }) // a part inside another goes after it
	defer func() {
		if err == nil {
			return
		}
		msg := err.Error()
		for _, p := range parts {
			if len(p) >= 4 {
				msg = strings.ReplaceAll(msg, p, "…")
			}
		}
		if _, refused := err.(refusal); refused {
			err = refusal{errors.New(msg)}
		} else {
			err = errors.New(msg)
		}
	}()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, 0, fmt.Errorf("could not be fetched (%v)", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("answered %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, subMax+1))
	switch {
	case err != nil:
		return nil, 0, fmt.Errorf("could not be read (%v)", err)
	case len(b) == 0:
		return nil, 0, errors.New("serves nothing")
	case len(b) > subMax:
		return nil, 0, refusal{fmt.Errorf("serves more than %d bytes", subMax)}
	}
	if b, issued, err = unwrap(u, b); err != nil {
		return nil, 0, refusal{err}
	}
	if b, err = outbounds(b); err != nil {
		return nil, 0, refusal{err}
	}
	return b, issued, nil
}

// The protocols a subscription's outbounds may use: what dotdash serves,
// VLESS and Hysteria2 (Xray's "hysteria"), and a dns outbound tagged
// dns-out. Anything else, a freedom, socks or blackhole outbound, would let
// whoever served the body route the client's traffic, so it is refused and
// Xray keeps what it has.
var subProtocols = map[string]bool{"vless": true, "hysteria": true}

// outbounds takes the "outbounds" of an Xray config: at least one, each an
// object with a protocol subProtocols allows, or dns tagged dns-out.
func outbounds(b []byte) ([]byte, error) {
	var c struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, errors.New("serves no Xray config: it is not a JSON object with an outbounds array")
	}
	if len(c.Outbounds) == 0 {
		return nil, errors.New("serves an Xray config with no outbounds")
	}
	for i, o := range c.Outbounds {
		p, _ := o["protocol"].(string)
		tag, _ := o["tag"].(string)
		switch {
		case p == "":
			return nil, fmt.Errorf("serves an Xray config whose outbound %d has no protocol", i+1)
		case subProtocols[p] || (p == "dns" && tag == "dns-out"):
		case tag == "":
			return nil, fmt.Errorf("outbound %d is %q, which a dotdash subscription never serves", i+1, p)
		default:
			return nil, fmt.Errorf("outbound %d (%q) is %q, which a dotdash subscription never serves", i+1, tag, p)
		}
	}
	return json.Marshal(c.Outbounds)
}

// markSockets gives an outbound the firewall mark: its streamSettings'
// sockopt, one made where it has none, and any downloadSettings an XHTTP link
// holds, in its xhttpSettings or their extra, which Xray dials with a sockopt
// of its own. A mark the subscription set is replaced, and its customSockopt,
// which could set one again, dropped: the machine's firewall tells this
// Xray's sockets apart by it. Xray reads its config with encoding/json, which
// takes a key in any case, so every spelling of these keys is marked.
func markSockets(o any, mark int64) {
	ob, ok := o.(map[string]any)
	if !ok {
		return
	}
	settle(ob, "streamSettings")
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				if s, ok := e.(map[string]any); ok && (strings.EqualFold(k, "streamSettings") || strings.EqualFold(k, "downloadSettings")) {
					for _, so := range settle(s, "sockopt") {
						for sk := range so {
							if strings.EqualFold(sk, "mark") || strings.EqualFold(sk, "customSockopt") {
								delete(so, sk)
							}
						}
						so["mark"] = mark
					}
				}
				walk(e)
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(ob)
}

// settle returns the objects m holds under name, in any case: one that holds
// something else instead, null included, is made an empty object, and with
// none, one is added under name itself.
func settle(m map[string]any, name string) []map[string]any {
	var out []map[string]any
	for k, v := range m {
		if !strings.EqualFold(k, name) {
			continue
		}
		o, ok := v.(map[string]any)
		if !ok {
			o = map[string]any{}
			m[k] = o
		}
		out = append(out, o)
	}
	if out == nil {
		o := map[string]any{}
		m[name] = o
		out = append(out, o)
	}
	return out
}

// secretsOf lists every string in v but those under a subPlain key.
func secretsOf(v any, key string) []string {
	var out []string
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			out = append(out, secretsOf(v[k], k)...)
		}
	case []any:
		for _, e := range v {
			out = append(out, secretsOf(e, key)...)
		}
	case string:
		if !subPlain[key] && len(v) >= 4 {
			out = append(out, v)
		}
	}
	return out
}

// The cache keeps each subscription's last outbounds Xray accepted, as
// <file name>.json in XRAY_SUBSCRIPTION_CACHE, for a start while the URL is
// unreachable. Unset, there is none.
func cacheFile(name string) string {
	dir := img.Get("XRAY_SUBSCRIPTION_CACHE")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, filepath.Base(name)+".json")
}

// readCache is the cache's copy of name's outbounds, and when the config they
// came in was issued: an object {"issued": <unix seconds>, "outbounds": [...]}
// for a signed one, the bare array otherwise, so 0. With a pin, an unsigned
// copy is not used: it was never checked. No cache, or none for name, is
// nil and no error.
func readCache(name string) ([]byte, int64, error) {
	p := cacheFile(name)
	if p == "" {
		return nil, 0, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, 0, nil
	}
	var signed struct {
		Issued    int64           `json:"issued"`
		Outbounds json.RawMessage `json:"outbounds"`
	}
	if json.Unmarshal(b, &signed) == nil && signed.Issued > 0 {
		b = signed.Outbounds
	} else if len(subPins) > 0 {
		return nil, 0, errors.New("it was not signed, and XRAY_SUBSCRIPTION_PIN is set")
	}
	if b, err = outbounds(append(append([]byte(`{"outbounds":`), b...), '}')); err != nil {
		return nil, 0, err
	}
	return b, signed.Issued, nil
}

// writeCaches keeps every subscription that holds outbounds. A failure is
// told and not fatal: the cache only helps a later start.
func writeCaches() {
	for name, b := range subs {
		p := cacheFile(name)
		if p == "" || b == nil {
			continue
		}
		if issued := subIssued[name]; issued > 0 {
			b = fmt.Appendf(nil, `{"issued": %d, "outbounds": %s}`, issued, b)
		}
		if err := replaceFile(p, b); err != nil {
			fmt.Fprintf(os.Stderr, "subscription: %s: XRAY_SUBSCRIPTION_CACHE could not be written (%v)\n", name, envconf.Cause(err))
		}
	}
}

// replaceFile writes p whole or not at all: a temporary file beside it,
// renamed over it. Its directory is made when missing, as a native service's
// is on Windows, inside the one folder it may write (README.md, "On Windows").
func replaceFile(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".subscription-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

// The loop's settings, checked before anything is fetched.
type subSettings struct {
	interval time.Duration
	proxy    *url.URL // nil: fetched directly
	pins     [][]byte
	mark     int64 // 0: none
}

func subscriptionSettings() (subSettings, error) {
	var s subSettings
	d, err := time.ParseDuration(img.Get("XRAY_SUBSCRIPTION_INTERVAL"))
	if err != nil || d < time.Second {
		return s, errors.New("XRAY_SUBSCRIPTION_INTERVAL is not a Go duration of 1s or more, such as 1h")
	}
	s.interval = d
	if p := img.Get("XRAY_SUBSCRIPTION_PROXY"); p != "" {
		u, err := url.Parse(p)
		if err != nil || u.Host == "" || !slices.Contains([]string{"socks5", "socks5h", "http"}, u.Scheme) {
			return s, errors.New("XRAY_SUBSCRIPTION_PROXY is not a socks5://, socks5h:// or http:// URL with a host and port")
		}
		// The environment shows in docker inspect.
		if u.User != nil {
			return s, errors.New("XRAY_SUBSCRIPTION_PROXY holds a login, which the environment would show: point it at an inbound that asks for none")
		}
		s.proxy = u
	}
	pins, err := parsePins(img.Get("XRAY_SUBSCRIPTION_PIN"))
	if err != nil {
		return s, err
	}
	s.pins = pins
	// Xray takes a mark as a signed 32-bit number.
	if m := img.Get("XRAY_SUBSCRIPTION_MARK"); m != "" {
		// Decimal, or hex after 0x: never octal, as base 0 would read 0100.
		base, digits := 10, m
		if strings.HasPrefix(m, "0x") || strings.HasPrefix(m, "0X") {
			base, digits = 16, m[2:]
		}
		v, err := strconv.ParseInt(digits, base, 32)
		if err != nil || v < 1 {
			return s, errors.New("XRAY_SUBSCRIPTION_MARK is not a firewall mark Xray takes: a number from 1 to 2147483647, decimal or 0x hex")
		}
		s.mark = v
	}
	if c := img.Get("XRAY_SUBSCRIPTION_CACHE"); c != "" &&
		(envconf.Overlap(c, img.Get("XRAY_SOURCE_DIR")) || envconf.Overlap(c, img.Get("XRAY_RUNTIME_DIR"))) {
		return s, fmt.Errorf("XRAY_SUBSCRIPTION_CACHE (%s) overlaps XRAY_SOURCE_DIR or XRAY_RUNTIME_DIR, whose files it would replace: point it at a directory of its own", c)
	}
	return s, nil
}

// supervise runs Xray on the runtime directory and, every interval (subRetry
// while a subscription holds nothing or only its cache, or a pinned geodata
// file is still to be fetched), fetches each subscription again, and each
// such file: through XRAY_SUBSCRIPTION_PROXY first when set, directly when
// that gets no body; a subscription refused for what it holds is not fetched
// again directly. When one changed, the whole source is resolved again and tested
// in a directory beside the running config; Xray restarts on it only if it
// passes, and the cache is written only then. A signal goes on to Xray, a
// refresh under way or not, and Xray's exit ends the container with its
// status. On Windows, Ctrl+Break reaches this process alone, and Xray is
// stopped as for a restart: Ctrl+Break, and a kill once subStop has passed.
func supervise(src, run string, extra []string, s subSettings) error {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	cmd, done, err := launch(run, extra)
	if err != nil {
		return err
	}
	subsDue = time.Now().Add(s.interval) // fetched at start
	first := next(s)
	if subWait {
		first = 0
	}
	timer := time.NewTimer(first)
	// The gateway's rounds, when the config has one (gateway_agent.go).
	var gwC <-chan time.Time
	gwTimer := time.NewTimer(gwFirstRound)
	if gw.api != "" {
		gwC = gwTimer.C
	}
	// The observatory's reads, for the early fetch: nil, never ready, while
	// it is off.
	var linkReads chan map[string]linkStatus
	downs := linkDowns{}
	if u := linkWatch(); u != nil {
		linkReads = make(chan map[string]linkStatus)
		go watchLinks(u, linkReads)
	}
	// Set while a refresh or a round runs, in the background so a signal is
	// not held up by a fetch. One runs at a time: each may resolve the source
	// and rewrite the runtime directory. Till it answers, subs and gw are its
	// alone.
	var refreshed, rounded chan bool
	// Not under a gateway, whose devices the runtime directory may be behind.
	var woke <-chan wake
	if len(subs) > 0 && gw.api == "" {
		woke = wakes()
	}
	for {
		// A wake waits for the refresh under way, which may be rewriting the
		// runtime directory.
		wake := woke
		if refreshed != nil {
			wake = nil
		}
		select {
		case w := <-wake:
			// The due time is on the clock that stood still, unless a refresh
			// has set it since.
			if subsDue.Add(-s.interval).Before(w.ended) {
				subsDue = subsDue.Add(-w.asleep)
			}
			// A refresh may have restarted Xray since, or have left a runtime
			// directory Xray can't start on.
			if launched.Before(w.ended) {
				slept := w.asleep.Round(time.Second)
				if _, err := testConfig(run, extra, running); err != nil {
					fmt.Fprintf(os.Stderr, "xray-entrypoint: the Mac slept for %v, and Xray keeps running, as it could not start again: %v\n", slept, err)
				} else {
					fmt.Fprintf(os.Stderr, "xray-entrypoint: the Mac slept for %v: restarting Xray, whose connections died meanwhile\n", slept)
					stop(cmd, done)
					if cmd, done, err = launch(run, extra); err != nil {
						return err
					}
					// A fetch due now waits for the new Xray to listen, as
					// the start's does.
					subWait = true
				}
			}
			timer.Reset(next(s))
		case sig := <-sigs:
			if runtime.GOOS == "windows" {
				stop(cmd, done)
			} else {
				_ = cmd.Process.Signal(sig)
				<-done
			}
			os.Exit(exitCode(cmd.ProcessState))
		case err := <-done:
			fmt.Fprintf(os.Stderr, "xray-entrypoint: Xray exited (%v)\n", err)
			os.Exit(exitCode(cmd.ProcessState))
		case <-timer.C:
			if rounded != nil {
				timer.Reset(time.Second)
				continue
			}
			refreshed = make(chan bool, 1)
			go func(c chan bool) { c <- refresh(src, run, extra, s) }(refreshed)
		case <-gwC:
			if refreshed != nil {
				gwTimer.Reset(time.Second)
				continue
			}
			rounded = make(chan bool, 1)
			go func(c chan bool) { c <- gatewayRound(src, run, extra) }(rounded)
		case obs := <-linkReads:
			// subs and subsDue are a refresh's while it runs: the read after
			// it is taken instead, so a fetch under way, or due, is not
			// doubled.
			if refreshed != nil || !time.Now().Before(subsDue) {
				continue
			}
			if n := downs.observe(time.Now(), obs, subTags(), subsFetched); n > 0 {
				fmt.Fprintf(os.Stderr, "subscription: %d link(s) down for %s: fetching the subscriptions early, once\n", n, linkDown)
				subsDue, subsFetched = time.Now(), time.Now()
				timer.Reset(0)
			}
		case restart := <-refreshed:
			refreshed = nil
			if restart {
				stop(cmd, done)
				if cmd, done, err = launch(run, extra); err != nil {
					return err
				}
			}
			timer.Reset(next(s))
		case restart := <-rounded:
			rounded = nil
			if restart {
				stop(cmd, done)
				if cmd, done, err = launch(run, extra); err != nil {
					return err
				}
			}
			gwTimer.Reset(gwNext())
		}
	}
}

// linkWatch is the metrics listener the early fetch reads: nil, and the
// early fetch off, without a subscription or XRAY_METRICS_URL.
func linkWatch() *url.URL {
	if len(subs) == 0 || img.Get("XRAY_METRICS_URL") == "" {
		return nil
	}
	u, err := metricsURL()
	if err != nil {
		fmt.Fprintf(os.Stderr, "subscription: %v: no early fetch\n", err)
	}
	return u
}

// watchLinks sends Xray's observatory to c every linkPoll. A read that fails,
// as while Xray restarts or before it listens, sends nothing.
func watchLinks(u *url.URL, c chan<- map[string]linkStatus) {
	for range time.Tick(linkPoll) {
		if obs, err := observatory(u); err == nil {
			c <- obs
		}
	}
}

// subTags is the tags of the subscriptions' outbounds: the links the early
// fetch watches, whatever else the observatory probes.
func subTags() map[string]bool {
	tags := map[string]bool{}
	for _, b := range subs {
		var outs []struct {
			Tag string `json:"tag"`
		}
		_ = json.Unmarshal(b, &outs)
		for _, o := range outs {
			tags[o.Tag] = true
		}
	}
	return tags
}

// linkDowns is when each subscription link was first seen down, since it was
// last seen up.
type linkDowns map[string]time.Time

// observe takes one read of the observatory and returns how many of the
// subscriptions' links (tags) are down for linkDown, when one of them went
// down after the subscriptions were last fetched, and 0 otherwise. So a set of
// links that stays down is fetched early for once, by whichever crossed
// linkDown first, and again only once a link goes down after that fetch: one
// added, or one back up and down again. A link the read leaves out, as before
// a restarted Xray's first probe, keeps what was seen of it.
func (d linkDowns) observe(now time.Time, obs map[string]linkStatus, tags map[string]bool, fetched time.Time) int {
	maps.DeleteFunc(d, func(t string, _ time.Time) bool { return !tags[t] })
	for k, s := range obs {
		t := cmp.Or(s.Tag, k)
		switch {
		case !tags[t]:
		case s.Alive:
			delete(d, t)
		case d[t].IsZero():
			d[t] = now
		}
	}
	n, fresh := 0, false
	for _, since := range d {
		if now.Sub(since) >= linkDown {
			n++
			fresh = fresh || since.After(fetched)
		}
	}
	if !fresh {
		return 0
	}
	return n
}

// exitCode is Xray's exit status as a shell gives it: 128+n after signal n.
func exitCode(ps *os.ProcessState) int {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

func next(s subSettings) time.Duration {
	if geoWaiting() || geoRestartDue {
		return min(subRetry, s.interval)
	}
	for name, b := range subs {
		if b == nil || subStale[name] {
			return min(subRetry, s.interval)
		}
	}
	// The subscriptions' own due time, which a geodata wait kept running.
	if d := time.Until(subsDue); len(subs) > 0 && d < s.interval {
		return max(d, time.Second)
	}
	return s.interval
}

// refresh fetches the subscriptions when their interval came round, then each
// pinned geodata file not there yet (geodata.go), and reports whether Xray is
// to restart: a subscription changed, or a file was fetched and passed, and
// the runtime directory holds the config `xray run -test` passed. Geodata
// comes second: a slow fetch doesn't hold the subscriptions up, and its test
// runs on the config Xray restarts on.
func refresh(src, run string, extra []string, s subSettings) bool {
	restart, intact := refreshSubs(src, run, extra, s)
	if !intact {
		// Neither a restart nor a geodata test on a broken runtime directory,
		// which would blame a good file.
		fmt.Fprintln(os.Stderr, "xray-entrypoint: XRAY_RUNTIME_DIR could not be put back; Xray keeps running on the config it loaded, and geodata waits")
		return false
	}
	if (refreshGeo(run, extra, s.proxy) || geoRestartDue) && !restart {
		// Kept till Xray starts on the files installed: they are ready, so
		// no later refresh would ask for it again.
		restart = geoRestart(src, run, extra)
		geoRestartDue = !restart
	}
	return restart
}

// A restart geodata asked for and a gateway's resolve held back, tried again
// every subRetry till one passes.
var geoRestartDue bool

// geoRestart says whether Xray may restart on a geodata file alone. With a
// gateway, the runtime directory holds the devices of the last resolve, and
// the agent has changed them since through Xray's API: a revoked device
// would get back in. So the source is resolved again on the gateway's
// devices and routes now, and Xray restarts only once that passes.
func geoRestart(src, run string, extra []string) bool {
	if gw.api == "" {
		return true
	}
	if ok, _, err := reload(src, run, extra); !ok {
		fmt.Fprintf(os.Stderr, "geodata: the config could not be resolved again on the gateway's devices (%v); Xray keeps running on the files it loaded\n", err)
		return false
	}
	return true
}

// refreshSubs fetches each subscription that is due, every one once their
// interval came round, and reports whether one changed and the runtime
// directory now holds the config resolved on it, and whether the runtime
// directory holds a whole config, the old one or the new.
func refreshSubs(src, run string, extra []string, s subSettings) (bool, bool) {
	if subWait && s.proxy != nil {
		// Xray is starting: its inbound listens within moments, and a fetch
		// before then would go directly, as the start's would have.
		for end := time.Now().Add(subRetry); unheard(s.proxy.Host) && time.Now().Before(end); {
			time.Sleep(200 * time.Millisecond)
		}
	}
	subWait = false
	// Before their interval, only those holding nothing or only their cache;
	// the rest keep their due time.
	all := !time.Now().Before(subsDue)
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(subs)), func(name string) bool {
		return !all && subs[name] != nil && !subStale[name]
	})
	if len(names) == 0 {
		return false, true
	}
	began := time.Now()
	if all {
		subsDue = began.Add(s.interval)
	}
	old := maps.Clone(subs)
	changed := false
	// When each config fetched was issued, taken once Xray runs on it.
	taken := map[string]int64{}
	take := func() (later bool) {
		for name, issued := range taken {
			later = takeIssued(name, issued) || later
		}
		return later
	}
	for _, name := range names {
		us, err := subscriptionURLs(name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "subscription: %s %v\n", name, err)
			continue
		}
		b, issued, err := get(name, us, s.proxy)
		if err != nil {
			fmt.Fprintf(os.Stderr, "subscription: %s: %v; Xray keeps what it has\n", name, err)
			continue
		}
		taken[name] = issued
		delete(subStale, name)
		if !bytes.Equal(b, subs[name]) {
			subs[name], changed = b, true
		}
	}
	if all && len(taken) == len(names) {
		subsFetched = began
	}
	if !changed {
		// A config issued later, with the same outbounds: the cache keeps
		// the later time.
		if take() {
			writeCaches()
		}
		return false, true
	}
	ok, intact, err := reload(src, run, extra)
	if !ok {
		fmt.Fprintf(os.Stderr, "subscription: %v; Xray keeps the config it runs\n", err)
		subs = old
		return false, intact
	}
	take()
	writeCaches()
	for _, c := range running {
		for _, r := range c.Refs {
			if r.Kind == "$subscription" {
				fmt.Fprintf(os.Stderr, "subscription: %s: %s; restarting Xray on it\n", r.File, r.Note)
			}
		}
	}
	return true, true
}

// reload resolves the source again and writes it to the runtime directory
// once `xray run -test` passes it in a directory beside the running config,
// for Xray to restart on. It reports whether the runtime directory holds
// it, and whether it holds a whole config, the old one or the new.
func reload(src, run string, extra []string) (bool, bool, error) {
	configs, err := resolveDir(src)
	if err != nil {
		return false, true, err
	}
	stage, err := os.MkdirTemp(run, ".next-")
	if err != nil {
		return false, true, fmt.Errorf("XRAY_RUNTIME_DIR is not writable (%v)", envconf.Cause(err))
	}
	defer os.RemoveAll(stage)
	if err := writeRuntime(stage, configs); err != nil {
		return false, true, err
	}
	if _, err := testConfig(stage, extra, configs); err != nil {
		return false, true, err
	}
	if err := writeRuntime(run, configs); err != nil {
		// The runtime directory is emptied before it is written: put back the
		// config Xray runs, which a later restart (geodata's) starts on.
		return false, writeRuntime(run, running) == nil, err
	}
	running = configs
	gatewayInstall()      // each caller restarts Xray on it,
	geoRestartDue = false // and on the geodata files installed
	return true, true, nil
}

// A sleep of the machine: how long, and when it was seen to have ended.
type wake struct {
	asleep time.Duration
	ended  time.Time
}

// When Xray was last started.
var launched time.Time

func launch(run string, extra []string) (*exec.Cmd, chan error, error) {
	cmd := exec.Command(img.Bin, append([]string{"run", "-confdir", run}, extra...)...)
	cmd.Stdout, cmd.Stderr, cmd.SysProcAttr = os.Stdout, os.Stderr, childAttr()
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("Xray could not be started (%v)", err)
	}
	launched = time.Now()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return cmd, done, nil
}

func stop(cmd *exec.Cmd, done chan error) {
	_ = interrupt(cmd.Process)
	select {
	case <-done:
	case <-time.After(subStop):
		_ = cmd.Process.Kill()
		<-done
	}
}
