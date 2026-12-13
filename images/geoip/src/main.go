// geoip answers GET /where with the address the request came from and DB-IP
// Lite's estimate of where that address is: country, region, city and
// timezone. It keeps nothing and logs nothing per request.
//
//	geoip [run]        serve /where on GEOIP_PORT
//	geoip healthcheck  check that /where answers
//
// It sits behind a reverse proxy, which sets X-Forwarded-For. The database is
// fetched monthly into /var/lib/geoip (geo.go). The contract is in
// images/geoip/README.md.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
)

// Set at build time to the image's version.
var version = "dev"

const (
	keepDir = "/var/lib/geoip"
	zoneTab = "/usr/share/zoneinfo/zone1970.tab"
)

var settings = []struct{ name, def string }{
	{"GEOIP_PORT", "8080"},
	{"GEOIP_URL", "https://download.db-ip.com/free/"},
}

// get returns a setting, or its default when it is unset or empty.
func get(name string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	for _, s := range settings {
		if s.name == name {
			return s.def
		}
	}
	panic("not a setting: " + name)
}

func main() {
	log.SetFlags(0)
	args := os.Args[1:]
	switch {
	case len(args) == 1 && args[0] == "healthcheck":
		os.Exit(healthcheck())
	case len(args) == 0, len(args) == 1 && args[0] == "run":
		if err := run(); err != nil {
			fmt.Fprintln(os.Stderr, "FATAL:", err)
			os.Exit(envconf.ExConfig)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: geoip [run] | geoip healthcheck")
		os.Exit(64)
	}
}

type config struct {
	port string
	url  *url.URL
}

func load() (*config, error) {
	c := &config{port: get("GEOIP_PORT")}
	if p, err := strconv.ParseUint(c.port, 10, 16); err != nil || p == 0 {
		return nil, errors.New("GEOIP_PORT is not a port from 1 to 65535")
	}
	u, err := url.Parse(get("GEOIP_URL"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("GEOIP_URL is not an http or https URL")
	}
	c.url = u
	return c, nil
}

func run() error {
	warnUnknown()
	c, err := load()
	if err != nil {
		return err
	}
	tab, err := os.ReadFile(zoneTab)
	if err != nil {
		return err
	}
	zones, err := parseZones(string(tab))
	if err != nil {
		return fmt.Errorf("%s: %v", zoneTab, err)
	}
	ln, err := net.Listen("tcp", ":"+c.port)
	if err != nil {
		return err
	}
	summary(os.Stderr, c, zones)
	g := &geo{dir: keepDir, base: c.url, zones: zones, now: time.Now}
	g.load()
	go g.keep()
	go newServer(g).Serve(ln)
	// PID 1 gets no default action for a signal: without this, a stop
	// would wait for the kill.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	<-sigs
	return nil
}

// newServer serves g with net/http's own log discarded: it would otherwise
// write a line about some requests, naming their peer.
func newServer(g *geo) *http.Server {
	// A request is a GET with no body, so the whole of it, and of the
	// answer, fits a short deadline: a slow client holds nothing for long.
	return &http.Server{
		Handler:      g,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		ErrorLog:     log.New(io.Discard, "", 0),
	}
}

func warnUnknown() {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		known := false
		for _, s := range settings {
			known = known || s.name == name
		}
		if strings.HasPrefix(name, "GEOIP_") && !known {
			fmt.Fprintf(os.Stderr, "WARN: %s is set but this image does not read it. Check the spelling against images/geoip/README.md.\n", name)
		}
	}
}

func summary(w io.Writer, c *config, zones map[string][]zone) {
	fmt.Fprintln(w, "[envconf] geoip: effective configuration")
	fmt.Fprintf(w, "[envconf]   source=%-14s GEOIP_PORT = %s\n", "env-or-default", c.port)
	fmt.Fprintf(w, "[envconf]   source=%-14s GEOIP_URL = %s\n", "env-or-default", envconf.Shown(c.url))
	fmt.Fprintf(w, "[envconf]   source=%-14s geoip = %s\n", "image", version)
	fmt.Fprintf(w, "[envconf]   source=%-14s %s: zones for %d country codes\n", "image", zoneTab, len(zones))
	fmt.Fprintln(w, "[envconf] precedence: image default < environment")
}

// --- /where ------------------------------------------------------------------

type answer struct {
	Where          int       `json:"where"`
	Address        string    `json:"address"`
	Family         int       `json:"family"`
	AcceptLanguage string    `json:"accept_language"`
	Estimated      *estimate `json:"estimated"`
}

// ServeHTTP answers GET /where. It reads the request's address and its
// Accept-Language, nothing else, and logs nothing. No answer is cached, a
// refusal included.
func (g *geo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path != "/where" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	a, ok := clientAddr(r)
	if !ok {
		http.Error(w, "no client address", http.StatusBadRequest)
		return
	}
	ans := answer{Where: 1, Address: a.String(), Family: 6, AcceptLanguage: r.Header.Get("Accept-Language"), Estimated: g.estimate(a)}
	if a.Is4() {
		ans.Family = 4
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ans)
}

// clientAddr is the last X-Forwarded-For entry, the one the proxy in front
// set, or the peer's address when there is no such header.
func clientAddr(r *http.Request) (netip.Addr, bool) {
	if v := r.Header.Values("X-Forwarded-For"); len(v) > 0 {
		last := v[len(v)-1]
		last = last[strings.LastIndexByte(last, ',')+1:]
		a, err := netip.ParseAddr(strings.TrimSpace(last))
		return a.Unmap().WithZone(""), err == nil
	}
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	return ap.Addr().Unmap().WithZone(""), err == nil
}

func healthcheck() int {
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + get("GEOIP_PORT") + "/where")
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck: /where answered", resp.Status)
		return 1
	}
	return 0
}
