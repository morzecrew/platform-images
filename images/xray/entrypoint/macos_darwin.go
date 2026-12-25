package main

// On a Mac the darwin manifest's files run as a native service, as root,
// unpacked wherever the service keeps them rather than at / (README.md, "On
// a Mac"). Xray is found beside this binary and its geodata in
// ../share/xray, as the image lays them out. XRAY_TUN_SYSTEM_DNS points the
// system resolver at the tun inbound's gateway for as long as Xray runs,
// which Xray's own autoSystemDnsToGateway does only on Linux and FreeBSD, and
// XRAY_TUN_SYSTEM_DNS_SPLIT leaves some domains to resolvers of their own.
// With a subscription, Xray is restarted when the Mac wakes.

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

func init() {
	if exe, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		img.Bin = filepath.Join(filepath.Dir(exe), "xray")
		ownGeo = filepath.Join(filepath.Dir(exe), "..", "share", "xray")
	}
	img.Settings = append(img.Settings, envconf.Setting{Name: "XRAY_TUN_SYSTEM_DNS"},
		envconf.Setting{Name: "XRAY_TUN_SYSTEM_DNS_SPLIT"})
}

// ownGeodata points Xray at the image's geodata when nothing else does.
func ownGeodata() error {
	if len(geo) > 0 || os.Getenv("XRAY_LOCATION_ASSET") != "" {
		return nil
	}
	return os.Setenv("XRAY_LOCATION_ASSET", ownGeo)
}

// systemDNS makes the tun inbound's gateway the system resolver, for as long
// as Xray runs: a temporary key, which configd removes when the scutil
// session that added it ends, and that session's stdin is held open by Xray
// alone, so it ends when Xray does, however it ends.
func systemDNS(configs []*envconf.Config) error {
	v := img.Get("XRAY_TUN_SYSTEM_DNS")
	if v == "" {
		return nil
	}
	if on, err := strconv.ParseBool(v); err != nil {
		return fmt.Errorf("XRAY_TUN_SYSTEM_DNS is %q, not 1 or 0", v)
	} else if !on {
		return nil
	}
	if os.Geteuid() != 0 {
		return errors.New("XRAY_TUN_SYSTEM_DNS needs root, as the tun inbound does")
	}
	gw, err := tunResolver(configs)
	if err != nil {
		return err
	}
	split, err := splitResolvers(img.Get("XRAY_TUN_SYSTEM_DNS_SPLIT"))
	if err != nil {
		return err
	}
	key := serviceKey()

	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd := exec.Command("/usr/sbin/scutil")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = r, os.Stderr, os.Stderr
	err = cmd.Start()
	r.Close()
	if err != nil {
		w.Close()
		return fmt.Errorf("XRAY_TUN_SYSTEM_DNS: scutil: %v", err)
	}
	// A supplemental resolver matching every name, "", with the lowest order,
	// so it is the first even beside another that matches every name, such as
	// a mesh VPN's. No IPv4 entity, so nothing about the primary service or
	// the default route changes. Each split domain gets a resolver of its own:
	// a name under it matches that domain, which is longer than "", and goes
	// there whatever the order. NoSearch keeps the domain out of the search
	// list, so a bare name such as "printer" never becomes printer.<domain>.
	fmt.Fprintf(w, "d.init\nd.add ServerAddresses * %s\nd.add SupplementalMatchDomains * \"\"\nd.add SearchOrder # 1\nadd %s temporary\n", gw, key)
	for _, r := range split {
		fmt.Fprintf(w, "d.init\nd.add ServerAddresses * %s\nd.add SupplementalMatchDomains * %s\nd.add SupplementalMatchDomainsNoSearch # 1\nd.add SearchOrder # 2\nadd %s temporary\n", r.addr, r.domain, serviceKey())
	}
	if err := firstResolverIs(gw.String(), 5*time.Second); err != nil {
		w.Close()
		return fmt.Errorf("XRAY_TUN_SYSTEM_DNS: %v", err)
	}
	// The only copy of the write end that survives the exec of Xray, and
	// that each Xray the entrypoint starts inherits.
	if _, err := syscall.Dup(int(w.Fd())); err != nil {
		w.Close()
		return fmt.Errorf("XRAY_TUN_SYSTEM_DNS: %v", err)
	}
	w.Close()
	fmt.Fprintf(os.Stderr, "xray-entrypoint: the system resolver is %s, the tun inbound's gateway, while Xray runs (%s)\n", gw, key)
	for _, r := range split {
		fmt.Fprintf(os.Stderr, "xray-entrypoint: names under %s go to %s\n", r.domain, r.addr)
	}
	return nil
}

// serviceKey is a temporary DNS entry's key, under a random service id.
func serviceKey() string {
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return fmt.Sprintf("State:/Network/Service/%X-%X-%X-%X-%X/DNS", id[0:4], id[4:6], id[6:8], id[8:10], id[10:])
}

type splitResolver struct {
	domain string
	addr   netip.Addr
}

// splitResolvers reads XRAY_TUN_SYSTEM_DNS_SPLIT: <domain>=<address> pairs,
// by spaces or commas, such as "ts.net=100.100.100.100". Each goes into
// scutil's stdin as written, so a domain is letters, digits and hyphens in
// labels of 1 to 63, and an address has no IPv6 zone, whose text netip takes
// as it comes, a newline included.
func splitResolvers(v string) ([]splitResolver, error) {
	var out []splitResolver
	for _, pair := range strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' }) {
		domain, a, _ := strings.Cut(pair, "=")
		domain = strings.Trim(strings.ToLower(domain), ".")
		addr, err := netip.ParseAddr(a)
		if err != nil || addr.Zone() != "" || !hostname(domain) {
			return nil, fmt.Errorf("XRAY_TUN_SYSTEM_DNS_SPLIT takes <domain>=<address> pairs, not %q", pair)
		}
		out = append(out, splitResolver{domain, addr.Unmap()})
	}
	return out, nil
}

// hostname is whether s is a DNS name of lower-case letters, digits and
// hyphens, in labels of 1 to 63 characters, 253 in all.
func hostname(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || strings.ContainsFunc(label, func(r rune) bool {
			return !(r == '-' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
		}) {
			return false
		}
	}
	return true
}

// tunResolver is the address Xray answers DNS on through the tun inbound on
// macOS: its gateway, the peer of the utun's point-to-point address, which
// is the first IPv4 prefix in `gateway`, else 169.254.10.1.
func tunResolver(configs []*envconf.Config) (netip.Addr, error) {
	// The inbounds Xray runs: the first file's, then each later file's in
	// place of the first with its tag, else after them (Config.Override).
	var inbounds []map[string]any
	tag := func(in map[string]any) string { t, _ := in["tag"].(string); return t }
	for i, c := range configs {
		doc, _ := c.Doc.(map[string]any)
		list, _ := doc["inbounds"].([]any)
		for _, x := range list {
			in, _ := x.(map[string]any)
			j := slices.IndexFunc(inbounds, func(e map[string]any) bool { return tag(e) == tag(in) })
			if i > 0 && j >= 0 {
				inbounds[j] = in
			} else {
				inbounds = append(inbounds, in)
			}
		}
	}
	var tuns []map[string]any
	for _, in := range inbounds {
		if p, _ := in["protocol"].(string); strings.EqualFold(p, "tun") {
			settings, _ := in["settings"].(map[string]any)
			tuns = append(tuns, settings)
		}
	}
	if len(tuns) != 1 {
		return netip.Addr{}, fmt.Errorf("XRAY_TUN_SYSTEM_DNS is set, and the config has %d tun inbounds, not one", len(tuns))
	}
	gateways, _ := tuns[0]["gateway"].([]any)
	if len(gateways) == 0 {
		return netip.MustParseAddr("169.254.10.1"), nil
	}
	for _, g := range gateways {
		s, _ := g.(string)
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Addr{}, fmt.Errorf("the tun inbound's gateway %q is not a prefix", s)
		}
		if p.Addr().Is4() {
			return p.Addr(), nil
		}
	}
	return netip.Addr{}, errors.New("the tun inbound's gateway has no IPv4 prefix, which macOS needs")
}

// firstResolverIs waits for `scutil --dns` to list addr first.
func firstResolverIs(addr string, wait time.Duration) error {
	var first string
	for end := time.Now().Add(wait); ; time.Sleep(200 * time.Millisecond) {
		out, _ := exec.Command("/usr/sbin/scutil", "--dns").Output()
		if first = firstResolver(string(out)); first == addr || time.Now().After(end) {
			break
		}
	}
	if first != addr {
		return fmt.Errorf("the first resolver is %q after %v, not %s", first, wait, addr)
	}
	return nil
}

// firstResolver is resolver #1's first nameserver in `scutil --dns`.
func firstResolver(out string) string {
	_, block, ok := strings.Cut(out, "\nresolver #1\n")
	if !ok {
		return ""
	}
	block, _, _ = strings.Cut(block, "\n\n")
	for _, line := range strings.Split(block, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "nameserver[0]" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

const (
	wakePoll = 2 * time.Second
	wakeMin  = 30 * time.Second // a shorter sleep leaves most connections alive
)

// wakes gives how long the Mac slept, after each sleep of wakeMin or more,
// once it has a default route again. Xray's timers stand still in a sleep,
// so on waking it goes on sending down connections its servers and the
// routers between have dropped, and trusts each link's last probe, for up to
// a minute; an Xray started now does neither, but one started before the
// Mac's network is back would find every link down.
func wakes() <-chan wake {
	c := make(chan wake)
	go func() {
		var w wake
		for last := time.Now(); ; {
			time.Sleep(wakePoll)
			now := time.Now()
			// What the wall clock counted and the monotonic one, which stops
			// in a sleep, did not. A clock set forward reads as a sleep too,
			// and costs one restart.
			if d := now.Round(0).Sub(last.Round(0)) - now.Sub(last); d >= wakeMin {
				w = wake{w.asleep + d, now}
			}
			last = now
			if w.asleep > 0 && routed() {
				// Not taken while a refresh runs: tried again, and the route
				// looked for again.
				select {
				case c <- w:
					w = wake{}
				default:
				}
			}
		}
	}()
	return c
}

func routed() bool {
	out, _ := exec.Command("/usr/sbin/netstat", "-rn", "-f", "inet").Output()
	return defaultRoute(string(out))
}

// defaultRoute is whether `netstat -rn -f inet` lists a default route by a
// gateway outside every utun, as Xray looks for its own connections'.
func defaultRoute(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "default" && strings.Contains(f[2], "G") && !strings.HasPrefix(f[3], "utun") {
			return true
		}
	}
	return false
}
