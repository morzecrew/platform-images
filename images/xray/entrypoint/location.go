package main

// xray-entrypoint location reports where traffic through a proxy exits, for
// IPv4 and IPv6 apart, the host's timezone and locale, and whether the
// host's timezone keeps the same clock as each exit's. It looks the exit up
// through XRAY_EXIT_PROXY and never directly, and changes nothing: it
// suggests the command that would set the timezone and runs none.

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

const (
	lookupTimeout = 10 * time.Second
	lookupMax     = 64 << 10
)

// The verdicts of comparing two timezones.
const (
	clockSame    = "same_clock" // the same UTC offset at every hour of the next 365 days
	clockSameNow = "same_now"   // the same offset now, not all year
	clockDiffers = "different"
	clockUnknown = "unknown"
)

// A timezone name, as a suggested command may carry it: Area/City and the
// like, nothing a shell would read as more than one word.
var zoneName = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)

type exitReport struct {
	Address      string `json:"address,omitempty"`
	Error        string `json:"error,omitempty"`
	Skipped      bool   `json:"skipped,omitempty"`
	Country      string `json:"country,omitempty"`
	Region       string `json:"region,omitempty"`
	City         string `json:"city,omitempty"`
	Timezone     string `json:"timezone,omitempty"`
	DetailsError string `json:"details_error,omitempty"`
	Estimated    bool   `json:"estimated,omitempty"`
	Clock        string `json:"clock"`
	Offset       string `json:"offset,omitempty"`
	loc          *time.Location
}

type hostReport struct {
	Timezone      string   `json:"timezone,omitempty"`
	Offset        string   `json:"offset,omitempty"`
	TimezoneError string   `json:"timezone_error,omitempty"`
	Locale        string   `json:"locale,omitempty"`
	Languages     []string `json:"languages,omitempty"`
	LocaleOf      string   `json:"locale_of,omitempty"`
	LocaleError   string   `json:"locale_error,omitempty"`
	loc           *time.Location
}

type locationReport struct {
	Location int        `json:"location"`
	IPv4     exitReport `json:"ipv4"`
	IPv6     exitReport `json:"ipv6"`
	Mixed    bool       `json:"mixed"`
	Host     hostReport `json:"host"`
	Suggest  string     `json:"suggest,omitempty"`
	Changed  string     `json:"changed"`
}

func locationCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("location", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: xray-entrypoint location [--json]")
		return 2
	}
	// Required: without it a lookup would leave by this machine's own
	// network, around the proxy whose exit it is asking about.
	proxy, err := url.Parse(img.Get("XRAY_EXIT_PROXY"))
	if err != nil || proxy.Host == "" || !slices.Contains([]string{"http", "socks5", "socks5h"}, proxy.Scheme) {
		fmt.Fprintln(stderr, "location: XRAY_EXIT_PROXY must be the proxy every lookup goes through, such as socks5h://127.0.0.1:7891")
		return 1
	}
	var urls [3]*url.URL
	for i, name := range []string{"XRAY_EXIT_URL", "XRAY_EXIT_URL6", "XRAY_EXIT_INFO_URL"} {
		v := img.Get(name)
		if v == "none" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			fmt.Fprintf(stderr, "location: %s is not an https:// URL or none\n", name)
			return 1
		}
		urls[i] = u
	}
	c := &http.Client{
		Timeout:   lookupTimeout,
		Transport: &http.Transport{Proxy: http.ProxyURL(proxy)},
		// As the healthcheck: a redirect is the answer, not a step towards it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	r := locate(c, envconf.Shown(proxy), urls, img.Get("XRAY_HOST_ROOT"), time.Now())
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.Encode(r)
	} else {
		writeLocation(stdout, r)
	}
	return 0
}

// locate makes the report: urls are the IPv4 exit's, the IPv6 exit's and
// the details' lookups, nil for none; root is where the host's / is.
func locate(c *http.Client, via string, urls [3]*url.URL, root string, now time.Time) locationReport {
	r := locationReport{Location: 1, Changed: "nothing"}
	var wg sync.WaitGroup
	wg.Go(func() { r.IPv4 = lookupExit(c, via, urls[0], urls[2], false) })
	wg.Go(func() { r.IPv6 = lookupExit(c, via, urls[1], urls[2], true) })
	wg.Go(func() { r.Host = hostInfo(root) })
	wg.Wait()

	if r.Host.loc != nil {
		r.Host.Offset = now.In(r.Host.loc).Format("-07:00")
	}
	for _, e := range []*exitReport{&r.IPv4, &r.IPv6} {
		e.Clock = clock(r.Host.loc, e.loc, now)
		if e.loc != nil {
			e.Offset = now.In(e.loc).Format("-07:00")
		}
	}
	r.Mixed = r.IPv4.loc != nil && r.IPv6.loc != nil && clock(r.IPv4.loc, r.IPv6.loc, now) != clockSame
	// The IPv4 exit's zone, else the IPv6 one's: one command to run.
	for _, e := range []*exitReport{&r.IPv4, &r.IPv6} {
		if e.loc == nil {
			continue
		}
		if e.Clock != clockSame {
			r.Suggest = "sudo timedatectl set-timezone " + e.Timezone
			if runtime.GOOS == "darwin" {
				r.Suggest = "sudo systemsetup -settimezone " + e.Timezone
			}
		}
		break
	}
	return r
}

// lookupExit asks addrURL for the exit's address, which must be of the
// family asked for, then infoURL/<address>/json for where it is.
func lookupExit(c *http.Client, via string, addrURL, infoURL *url.URL, want6 bool) exitReport {
	e := exitReport{}
	if addrURL == nil {
		e.Skipped = true
		return e
	}
	b, err := lookup(c, via, addrURL)
	if err != nil {
		e.Error = err.Error()
		return e
	}
	fam := "IPv4"
	if want6 {
		fam = "IPv6"
	}
	a, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if a = a.Unmap(); err != nil || a.Is6() != want6 {
		e.Error = fmt.Sprintf("%s answered %q, not an %s address", addrURL.Host, clean(string(b)), fam)
		return e
	}
	e.Address = a.String()
	if infoURL == nil {
		return e
	}
	var info struct{ Country, Region, City, Timezone string }
	if b, err = lookup(c, via, infoURL.JoinPath(e.Address, "json")); err == nil {
		err = json.Unmarshal(b, &info)
	}
	if err != nil {
		e.DetailsError = err.Error()
		return e
	}
	e.Country, e.Region, e.City, e.Timezone = clean(info.Country), clean(info.Region), clean(info.City), clean(info.Timezone)
	e.Estimated = e.Country+e.Region+e.City+e.Timezone != ""
	if e.Timezone != "" {
		if !zoneName.MatchString(e.Timezone) || e.Timezone == "Local" {
			e.DetailsError = fmt.Sprintf("%q is not a timezone's name", e.Timezone)
		} else if e.loc, err = time.LoadLocation(e.Timezone); err != nil {
			e.DetailsError = fmt.Sprintf("%s is not a timezone this machine knows", e.Timezone)
		}
	}
	return e
}

// lookup is one GET through the proxy: a 2xx's body, at most 64 KiB, within
// 10 seconds. A failure is the reason, never a retry by another way.
func lookup(c *http.Client, via string, u *url.URL) ([]byte, error) {
	fail := func(err error) error {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			err = fmt.Errorf("no answer within %s", lookupTimeout)
		} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
			// Xray's socks inbound takes the request, then closes when its
			// outbound gets nowhere: a reset where data was still unread, as
			// macOS reports it.
			err = errors.New("closed with no answer: no way out through it")
		} else if ue := (*url.Error)(nil); errors.As(err, &ue) {
			err = ue.Err // which repeats the whole URL otherwise
		}
		return fmt.Errorf("%s through %s: %v", u.Host, via, err)
	}
	resp, err := c.Get(u.String())
	if err != nil {
		return nil, fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fail(errors.New("answered " + resp.Status))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, lookupMax+1))
	if err != nil {
		return nil, fail(err)
	}
	if len(b) > lookupMax {
		return nil, fail(errors.New("answered more than 64 KiB"))
	}
	return b, nil
}

// clean keeps a lookup's text printable and short: it reaches a terminal.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
	if r := []rune(s); len(r) > 64 {
		s = string(r[:64]) + "..."
	}
	return s
}

// clock compares two timezones by their UTC offsets, now and at every hour
// of the next 365 days: aliases and the same rules agree, daylight saving
// on one side only does not.
func clock(a, b *time.Location, now time.Time) string {
	if a == nil || b == nil {
		return clockUnknown
	}
	offset := func(t time.Time, l *time.Location) int { _, o := t.In(l).Zone(); return o }
	if offset(now, a) != offset(now, b) {
		return clockDiffers
	}
	for h := range 365 * 24 {
		if t := now.Add(time.Duration(h+1) * time.Hour); offset(t, a) != offset(t, b) {
			return clockSameNow
		}
	}
	return clockSame
}

// hostInfo reads the host's timezone and locale, with its / at root.
func hostInfo(root string) hostReport {
	h := hostReport{}
	var err error
	if h.Timezone, h.loc, err = hostZone(root); err != nil {
		h.TimezoneError = err.Error()
	}
	if runtime.GOOS == "darwin" {
		h.LocaleOf = "console user"
		h.Locale, h.Languages, err = consoleLocale()
	} else {
		h.LocaleOf = "system"
		h.Locale, err = systemLocale(root)
	}
	if err != nil {
		h.LocaleOf, h.LocaleError = "", err.Error()
	}
	return h
}

// hostZone reads the rules of root's /etc/localtime, and names them by the
// link's target under zoneinfo/, or, for a plain file, by the file under
// /usr/share/zoneinfo with the same bytes. Unnamed is not an error. A link
// that names a zone but leads where root does not reach, such as NixOS's
// into /nix/store, takes that zone's rules from this image's tzdata.
func hostZone(root string) (string, *time.Location, error) {
	p, target, err := underRoot(root, "/etc/localtime")
	name := ""
	if i := strings.LastIndex(target, "zoneinfo/"); i >= 0 && zoneName.MatchString(target[i+9:]) {
		name = target[i+9:]
	}
	var b []byte
	if err == nil {
		if b, err = os.ReadFile(p); err != nil {
			err = fmt.Errorf("/etc/localtime: %w", unwrapPath(err))
		}
	}
	if err != nil {
		if name != "" && target != "" {
			if loc, lerr := time.LoadLocation(name); lerr == nil {
				return name, loc, nil
			}
		}
		return "", nil, err
	}
	if name == "" {
		name = sameBytes(filepath.Join(root, "usr/share/zoneinfo"), b)
	}
	loc, err := time.LoadLocationFromTZData(name, b)
	if err != nil {
		return "", nil, fmt.Errorf("/etc/localtime: %w", err)
	}
	return name, loc, nil
}

// underRoot follows path's links as the host would, its / at root, and
// gives the file it ends at, here, and the first link's target, which an
// error keeps.
// ponytail: only the last element's links are followed under root; a link
// higher up, such as /etc itself, is followed by the kernel from this
// process's /, which is the host's natively and wrong only in a container.
func underRoot(root, path string) (string, string, error) {
	first := ""
	for range 40 {
		p := filepath.Join(root, path)
		fi, err := os.Lstat(p)
		if err != nil {
			return "", first, fmt.Errorf("%s: %w", path, unwrapPath(err))
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			return p, first, nil
		}
		t, err := os.Readlink(p)
		if err != nil {
			return "", first, fmt.Errorf("%s: %w", path, unwrapPath(err))
		}
		if first == "" {
			first = t
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(path), t)
		}
		path = t
	}
	return "", first, fmt.Errorf("%s: too many links", path)
}

// unwrapPath drops a path error's path, which here is under root, not the
// host's.
func unwrapPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// sameBytes names the zone file under dir with exactly these bytes: an
// Area/City name first, then by name. posix/ and right/ are copies.
// ponytail: an alias with the same bytes, such as Asia/Calcutta for
// Asia/Kolkata, may come first; only a localtime that is no link to a
// zoneinfo/ file gets here.
func sameBytes(dir string, b []byte) string {
	var names []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // what can't be read can't match
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			if rel == "posix" || rel == "right" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !zoneName.MatchString(rel) {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() != int64(len(b)) {
			return nil
		}
		if c, err := os.ReadFile(p); err == nil && bytes.Equal(c, b) {
			names = append(names, rel)
		}
		return nil
	})
	for _, n := range names {
		if strings.Contains(n, "/") {
			return n
		}
	}
	if len(names) > 0 {
		return names[0]
	}
	return ""
}

// systemLocale is LANG from the system's locale file, systemd's or
// Debian's: the default, not any user's.
func systemLocale(root string) (string, error) {
	for _, f := range []string{"/etc/locale.conf", "/etc/default/locale"} {
		p, _, err := underRoot(root, f)
		if err != nil {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("%s: %w", f, unwrapPath(err))
		}
		for line := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "LANG="); ok {
				return clean(strings.Trim(v, `"'`)), nil
			}
		}
	}
	return "", errors.New("no LANG in /etc/locale.conf or /etc/default/locale")
}

// consoleLocale is the macOS console user's AppleLocale and AppleLanguages,
// read as that user, as their apps read them.
func consoleLocale() (string, []string, error) {
	fi, err := os.Stat("/dev/console")
	if err != nil {
		return "", nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid == 0 {
		return "", nil, errors.New("no one is logged in at the console")
	}
	uid := strconv.FormatUint(uint64(st.Uid), 10)
	read := func(key string) (string, error) {
		out, err := exec.Command("/bin/launchctl", "asuser", uid, "/usr/bin/sudo", "-n", "-u", "#"+uid,
			"/usr/bin/defaults", "read", "-g", key).Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			err = fmt.Errorf("defaults read -g %s: %s", key, clean(strings.TrimSpace(string(ee.Stderr))))
		}
		return string(out), err
	}
	locale, err := read("AppleLocale")
	langs, err2 := read("AppleLanguages")
	if err != nil && err2 != nil {
		return "", nil, err
	}
	return clean(strings.TrimSpace(locale)), defaultsArray(langs), nil
}

// defaultsArray reads the array `defaults read` prints, ("en", ru).
func defaultsArray(s string) []string {
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "("), ")")
	var out []string
	for f := range strings.SplitSeq(s, ",") {
		if f = strings.Trim(strings.TrimSpace(f), `"`); f != "" {
			out = append(out, clean(f))
		}
	}
	return out
}

func writeLocation(w io.Writer, r locationReport) {
	line := func(label, text string) { fmt.Fprintf(w, "%-17s%s\n", label, text) }
	fams := []struct {
		name string
		e    exitReport
	}{{"IPv4", r.IPv4}, {"IPv6", r.IPv6}}
	for _, f := range fams {
		line(f.name+" exit", exitText(f.e))
	}
	if r.Mixed {
		line("Exits", "mixed: the IPv4 and IPv6 exits' timezones keep different clocks")
	}
	switch h := r.Host; {
	case h.loc == nil:
		line("Host timezone", "unknown: "+h.TimezoneError)
	case h.Timezone == "":
		line("Host timezone", "unnamed, "+h.Offset+" now")
	default:
		line("Host timezone", h.Timezone)
	}
	for _, f := range fams {
		if f.e.Address == "" || r.Host.loc == nil {
			continue
		}
		whose := "the " + f.name + " exit's"
		switch f.e.Clock {
		case clockSame:
			line("", fmt.Sprintf("same clock as %s (%s)", whose, f.e.Offset))
		case clockSameNow:
			line("", fmt.Sprintf("same as %s now (%s), but not all year", whose, f.e.Offset))
		case clockDiffers:
			line("", fmt.Sprintf("different from %s: %s here, %s there", whose, r.Host.Offset, f.e.Offset))
		default:
			line("", "unknown against "+whose+": its timezone is not known")
		}
	}
	switch h := r.Host; {
	case h.LocaleError != "":
		line("Locale", "unknown: "+h.LocaleError)
	case h.LocaleOf == "system":
		line("Locale", h.Locale+" (system default)")
	default:
		text := h.Locale
		if len(h.Languages) > 0 {
			text += ", languages " + strings.Join(h.Languages, ", ")
		}
		line("Locale", strings.TrimPrefix(text, ", ")+" (the console user's)")
	}
	if r.Suggest != "" {
		line("To match", r.Suggest)
	}
	line("Changed", r.Changed)
}

func exitText(e exitReport) string {
	switch {
	case e.Skipped:
		return "not looked up"
	case e.Error != "":
		return "not observed: " + e.Error
	}
	parts := []string{e.Address}
	where := e.Country
	if place := strings.Join(slices.DeleteFunc([]string{e.Region, e.City}, func(s string) bool { return s == "" }), ", "); place != "" {
		where = strings.TrimSpace(where + " (" + place + ")")
	}
	for _, p := range []string{where, e.Timezone} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	text := strings.Join(parts, ", ")
	if e.Estimated {
		text += " (estimated)"
	}
	if e.DetailsError != "" {
		text += "; details unknown: " + e.DetailsError
	}
	return text
}
