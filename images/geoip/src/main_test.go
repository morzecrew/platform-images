package main

import (
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite testdata/fixture.mmdb")

// Documentation networks only, and user-assigned country codes but one: AQ,
// which names no country, has several zones in zone1970.tab, and lets
// smoke.sh check an estimate against the image's own table.
func fixtureRecords() map[string]map[string]any {
	place := func(cc, region, city string, at ...float64) map[string]any {
		r := map[string]any{"country": map[string]any{"iso_code": cc}}
		if region != "" {
			r["subdivisions"] = []any{map[string]any{"names": map[string]any{"en": region}}}
		}
		if city != "" {
			r["city"] = map[string]any{"names": map[string]any{"en": city}}
		}
		if len(at) == 2 {
			r["location"] = map[string]any{"latitude": at[0], "longitude": at[1]}
		}
		return r
	}
	return map[string]map[string]any{
		"203.0.113.0/24":  place("XA", "West Region", "Alpha", 10, -19),
		"192.0.2.0/24":    place("XA", "", "Gamma"),
		"2001:db8:1::/48": place("XB", "Isle", "Beta", 50, 1),
		"2001:db8:a::/48": place("AQ", "", "Troll", -72, 2.5),
	}
}

// XB keeps two zones, one listed first under XD, which is nearer Beta: its
// clock is the one Beta keeps. XC is listed only beside XB.
const testZones = `# codes	coordinates	TZ	comments
XA	+1000-02000	Test/West
XA	+1000+02000	Test/East	the east
XB,XC	+5500+00500	Test/Isle
XD,XB	+5000+00100	Test/Neighbour
AQ	-720041+0023206	Antarctica/Troll	Troll
AQ	-7824+10654	Antarctica/Vostok	Vostok
`

func testGeo(t *testing.T) *geo {
	t.Helper()
	zones, err := parseZones(testZones)
	if err != nil {
		t.Fatal(err)
	}
	return &geo{dir: t.TempDir(), zones: zones, now: func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) }}
}

// held is a geo holding the fixture as December 2026's database.
func held(t *testing.T) *geo {
	t.Helper()
	g := testGeo(t)
	if err := os.WriteFile(filepath.Join(g.dir, fileName("2026-12")), mmdb(t, dbType, fixtureRecords()), 0o644); err != nil {
		t.Fatal(err)
	}
	g.load()
	if g.month != "2026-12" {
		t.Fatalf("holding %q after load, not 2026-12", g.month)
	}
	return g
}

func TestFixture(t *testing.T) {
	want := mmdb(t, dbType, fixtureRecords())
	if *update {
		if err := os.WriteFile("testdata/fixture.mmdb", want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile("testdata/fixture.mmdb")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("testdata/fixture.mmdb is not what the test builds (%v): go test -run TestFixture -update", err)
	}
}

func get200(t *testing.T, g *geo, remote string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/where", nil)
	r.RemoteAddr = remote
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Add(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func TestWhere(t *testing.T) {
	g := held(t)
	est := func(fields string) string {
		return `{"where":1,` + fields + `,"source":"DB-IP Lite 2026-12"}}` + "\n"
	}
	for _, c := range []struct {
		name, remote string
		header       []string
		want         string
	}{
		{"IPv4, the zone nearest among several", "10.0.0.2:4000", []string{"X-Forwarded-For", "203.0.113.42", "Accept-Language", "en-US,en;q=0.9"},
			est(`"address":"203.0.113.42","family":4,"accept_language":"en-US,en;q=0.9","estimated":{"country":"XA","region":"West Region","city":"Alpha","timezone":"Test/West"`)},
		{"IPv6, the nearest zone listing the country, listed first under another; the last X-Forwarded-For entry", "10.0.0.2:4000", []string{"X-Forwarded-For", "203.0.113.42, 2001:db8:1::5"},
			est(`"address":"2001:db8:1::5","family":6,"accept_language":"","estimated":{"country":"XB","region":"Isle","city":"Beta","timezone":"Test/Neighbour"`)},
		{"the last of several headers", "10.0.0.2:4000", []string{"X-Forwarded-For", "198.51.100.1", "X-Forwarded-For", "2001:db8:a::1"},
			est(`"address":"2001:db8:a::1","family":6,"accept_language":"","estimated":{"country":"AQ","region":null,"city":"Troll","timezone":"Antarctica/Troll"`)},
		{"a mapped IPv4 address is IPv4", "10.0.0.2:4000", []string{"X-Forwarded-For", "::ffff:203.0.113.7"},
			est(`"address":"203.0.113.7","family":4,"accept_language":"","estimated":{"country":"XA","region":"West Region","city":"Alpha","timezone":"Test/West"`)},
		{"several zones and no coordinates: unknown", "10.0.0.2:4000", []string{"X-Forwarded-For", "192.0.2.10"},
			est(`"address":"192.0.2.10","family":4,"accept_language":"","estimated":{"country":"XA","region":null,"city":"Gamma","timezone":null`)},
		{"no record", "10.0.0.2:4000", []string{"X-Forwarded-For", "198.51.100.7"},
			est(`"address":"198.51.100.7","family":4,"accept_language":"","estimated":{"country":null,"region":null,"city":null,"timezone":null`)},
		{"no header: the peer", "[2001:db8:1::9%eth0]:5555", nil,
			est(`"address":"2001:db8:1::9","family":6,"accept_language":"","estimated":{"country":"XB","region":"Isle","city":"Beta","timezone":"Test/Neighbour"`)},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := get200(t, g, c.remote, c.header...)
			if w.Code != 200 || w.Body.String() != c.want {
				t.Fatalf("%d %s\nwant %s", w.Code, w.Body, c.want)
			}
			if h := w.Header(); h.Get("Cache-Control") != "no-store" || h.Get("Content-Type") != "application/json" || h.Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("headers %v", h)
			}
		})
	}
}

func TestWhereRefuses(t *testing.T) {
	g := testGeo(t)
	w := get200(t, g, "10.0.0.2:4000", "X-Forwarded-For", "203.0.113.42")
	if want := `{"where":1,"address":"203.0.113.42","family":4,"accept_language":"","estimated":null}` + "\n"; w.Body.String() != want {
		t.Fatalf("with no database: %s", w.Body)
	}
	if w := get200(t, g, "10.0.0.2:4000", "X-Forwarded-For", "203.0.113.42, unknown"); w.Code != 400 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("a last entry that is no address: %d, Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
	}
	for _, c := range []struct {
		method, target string
		code           int
	}{{"POST", "/where", 405}, {"GET", "/", 404}, {"GET", "/where/x", 404}, {"GET", "/where?x=1", 200}} {
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest(c.method, c.target, nil))
		if w.Code != c.code {
			t.Errorf("%s %s: %d, not %d", c.method, c.target, w.Code, c.code)
		}
		if cc := w.Header().Values("Cache-Control"); len(cc) != 1 || cc[0] != "no-store" {
			t.Errorf("%s %s: Cache-Control %q, not no-store once", c.method, c.target, cc)
		}
	}
}

// Nothing is logged per request: not by the handler, and not by net/http,
// whose own log names a request's peer when its handler panics.
func TestNothingLogged(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	g := held(t)
	buf.Reset()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer(g)
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	base := "http://" + ln.Addr().String()
	for _, r := range []struct{ method, path, xff string }{
		{"GET", "/where", "203.0.113.42"}, {"GET", "/where?a;b", ""}, {"GET", "/where", "nonsense"},
		{"POST", "/where", ""}, {"GET", "/elsewhere", ""},
	} {
		req, _ := http.NewRequest(r.method, base+r.path, nil)
		if r.xff != "" {
			req.Header.Set("X-Forwarded-For", r.xff)
		}
		resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if c, err := net.Dial("tcp", ln.Addr().String()); err == nil {
		fmt.Fprint(c, "NOT HTTP\r\n\r\n")
		c.Read(make([]byte, 512))
		c.Close()
	}
	if buf.Len() != 0 {
		t.Fatalf("requests were logged:\n%s", buf.String())
	}
	if srv.ErrorLog == nil || srv.ErrorLog.Writer() != io.Discard {
		t.Fatal("net/http's own log is not discarded")
	}
}

func gz(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.Write(b)
	w.Close()
	return out.Bytes()
}

func TestRefresh(t *testing.T) {
	good := gz(mmdb(t, dbType, fixtureRecords()))
	for _, c := range []struct {
		name  string
		kept  string            // the month kept in the directory beforehand
		files map[string][]byte // the server's, by month
		now   time.Time
		err   string // in the error, or none
		month string // held after
		hits  int
	}{
		{"nothing held: this month's", "", map[string][]byte{"2026-12": good, "2026-11": good}, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), "", "2026-12", 1},
		{"nothing held, this month's not out: last month's", "", map[string][]byte{"2026-12": good[:0], "2026-11": good}, time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC), "404 Not Found; holding 2026-11's", "2026-11", 2},
		{"in January, last December's", "", map[string][]byte{"2026-12": good}, time.Date(2027, 1, 1, 1, 0, 0, 0, time.UTC), "404", "2026-12", 2},
		{"last month's held, this month's not out", "2026-11", nil, time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC), "404 Not Found", "2026-11", 1},
		{"last month's held, this month's out", "2026-11", map[string][]byte{"2026-12": good}, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), "", "2026-12", 1},
		{"this month's held: no call", "2026-12", map[string][]byte{"2026-12": good}, time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC), "", "2026-12", 0},
		{"not a database", "2026-11", map[string][]byte{"2026-12": gz([]byte("not a database"))}, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), "the one held is kept", "2026-11", 1},
		{"another database", "2026-11", map[string][]byte{"2026-12": gz(mmdb(t, "GeoLite2-City", fixtureRecords()))}, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), `a "GeoLite2-City" database, not DBIP-City-Lite`, "2026-11", 1},
		{"not gzip", "2026-11", map[string][]byte{"2026-12": mmdb(t, dbType, fixtureRecords())}, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), "gzip: invalid header", "2026-11", 1},
		{"a truncated download", "2026-11", map[string][]byte{"2026-12": good[:len(good)-10]}, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), "unexpected EOF", "2026-11", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				month := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/free/dbip-city-lite-"), ".mmdb.gz")
				if b, ok := c.files[month]; ok && len(b) > 0 {
					w.Write(b)
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()
			g := testGeo(t)
			g.base, _ = url.Parse(srv.URL + "/free")
			g.now = func() time.Time { return c.now }
			if c.kept != "" {
				os.WriteFile(filepath.Join(g.dir, fileName(c.kept)), mmdb(t, dbType, fixtureRecords()), 0o644)
				g.load()
			}
			err := g.refresh()
			if (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
				t.Fatalf("error %v, want %q", err, c.err)
			}
			if g.month != c.month || int(hits.Load()) != c.hits {
				t.Fatalf("holding %q after %d calls, want %q after %d", g.month, hits.Load(), c.month, c.hits)
			}
			// Only the held file is left, nothing half-written beside it.
			left, _ := os.ReadDir(g.dir)
			if len(left) != 1 || left[0].Name() != fileName(c.month) {
				t.Fatalf("left in the directory: %v", left)
			}
			if w := get200(t, g, "10.0.0.2:4000", "X-Forwarded-For", "203.0.113.42"); !strings.Contains(w.Body.String(), `"source":"DB-IP Lite `+c.month+`"`) {
				t.Fatalf("after: %s", w.Body)
			}
		})
	}
}

// A failed fetch names its URL with the query and the password redacted.
func TestFetchErrorRedacted(t *testing.T) {
	g := testGeo(t)
	g.base, _ = url.Parse("http://mirror:s3cret-pass@127.0.0.1:1/free/?token=s3cret-token")
	err := g.fetch("2026-12")
	if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("error %v", err)
	}
}

func TestRefreshTooLarge(t *testing.T) {
	defer func(m int64) { fetchMax = m }(fetchMax)
	fetchMax = 100
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(gz(mmdb(t, dbType, fixtureRecords())))
	}))
	defer srv.Close()
	g := testGeo(t)
	g.base, _ = url.Parse(srv.URL)
	if err := g.refresh(); err == nil || !strings.Contains(err.Error(), "unpacks to more than") {
		t.Fatalf("error %v", err)
	}
	if left, _ := os.ReadDir(g.dir); len(left) != 0 {
		t.Fatalf("left in the directory: %v", left)
	}
}

func TestLoadSkipsABadFile(t *testing.T) {
	g := testGeo(t)
	os.WriteFile(filepath.Join(g.dir, fileName("2026-11")), mmdb(t, dbType, fixtureRecords()), 0o644)
	os.WriteFile(filepath.Join(g.dir, fileName("2026-12")), []byte("torn"), 0o644)
	// What a fetch left when a stop cut it short.
	os.WriteFile(filepath.Join(g.dir, ".fetch-123"), []byte("half"), 0o644)
	g.load()
	if g.month != "2026-11" {
		t.Fatalf("holding %q, not 2026-11", g.month)
	}
	if _, err := os.Stat(filepath.Join(g.dir, ".fetch-123")); !os.IsNotExist(err) {
		t.Fatalf("a torn fetch is left: %v", err)
	}
}

func TestZones(t *testing.T) {
	z, err := parseZones(testZones)
	if err != nil {
		t.Fatal(err)
	}
	if len(z["XA"]) != 2 || len(z["XB"]) != 2 || len(z["XD"]) != 1 || len(z["XC"]) != 1 || z["XC"][0].name != "Test/Isle" {
		t.Fatalf("%v", z)
	}
	troll := z["AQ"][0]
	if math.Abs(troll.lat-(-72-0.0/60-41.0/3600)) > 1e-9 || math.Abs(troll.lon-(2+32/60.0+6/3600.0)) > 1e-9 {
		t.Fatalf("Troll at %v %v", troll.lat, troll.lon)
	}
	for _, bad := range []string{"", "# only a comment\n", "XA\t+1000-020\tTest/West\n", "XA\t+1000-02000\n", "XA\t1000-02000\tTest/West\n"} {
		if _, err := parseZones(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	// Across the antimeridian, east is nearer than its longitude says.
	far := []zone{{"Test/Near", 0, 170}, {"Test/Far", 0, -175}}
	lat, lon := 0.0, -179.0
	if got := zoneFor(far, &lat, &lon); got != "Test/Far" {
		t.Fatalf("nearest %s", got)
	}
}

func TestSettings(t *testing.T) {
	// Empty is unset, so the defaults hold whatever the caller's environment.
	t.Setenv("GEOIP_PORT", "")
	t.Setenv("GEOIP_URL", "")
	c, err := load()
	if err != nil || c.port != "8080" || c.url.String() != "https://download.db-ip.com/free/" {
		t.Fatalf("defaults: %v %v", c, err)
	}
	for _, s := range [][2]string{{"GEOIP_PORT", "0"}, {"GEOIP_PORT", "65536"}, {"GEOIP_PORT", "http"}, {"GEOIP_URL", "ftp://mirror.example/"}, {"GEOIP_URL", "/free/"}} {
		t.Run(s[0]+"="+s[1], func(t *testing.T) {
			t.Setenv(s[0], s[1])
			if _, err := load(); err == nil || !strings.Contains(err.Error(), s[0]) {
				t.Fatalf("error %v", err)
			}
		})
	}
}
