package main

// The database: DB-IP's IP to City Lite, CC BY 4.0, fetched as
// dbip-city-lite-YYYY-MM.mmdb.gz from GEOIP_URL at start and whenever the
// month (UTC) is past the held file's, and kept in /var/lib/geoip under the
// name it was fetched as, which is where its month is read. A file is taken
// only once it opens as DBIP-City-Lite and verifies whole; until one is held,
// /where answers with no estimate. Its records carry no timezone: the
// estimate is a zone of the record's country in tzdata's zone1970.tab, its
// only one, or the one nearest the record's coordinates.

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morzecrew/platform-images/shared/go/envconf"
	"github.com/oschwald/maxminddb-golang/v2"
)

const (
	dbType       = "DBIP-City-Lite"
	fetchTimeout = 10 * time.Minute
)

// The most a database may hold, unpacked: DB-IP's is about 120 MiB. A
// variable for the tests.
var fetchMax int64 = 1 << 30

type geo struct {
	dir   string
	base  *url.URL
	zones map[string][]zone
	now   func() time.Time

	// A lookup holds mu for reading, so a database is closed only once no
	// lookup uses it.
	mu    sync.RWMutex
	db    *maxminddb.Reader
	month string // the held file's, YYYY-MM; empty while none is held
}

type estimate struct {
	Country  *string `json:"country"`
	Region   *string `json:"region"`
	City     *string `json:"city"`
	Timezone *string `json:"timezone"`
	Source   string  `json:"source"`
}

type names struct {
	En string `maxminddb:"en"`
}

type record struct {
	City struct {
		Names names `maxminddb:"names"`
	} `maxminddb:"city"`
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	Subdivisions []struct {
		Names names `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
	Location struct {
		Latitude  *float64 `maxminddb:"latitude"`
		Longitude *float64 `maxminddb:"longitude"`
	} `maxminddb:"location"`
}

// estimate is nil while no database is held. With one, a field the record
// does not give, or the whole record when there is none, is nil.
func (g *geo) estimate(a netip.Addr) *estimate {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.db == nil {
		return nil
	}
	e := &estimate{Source: "DB-IP Lite " + g.month}
	var r record
	if g.db.Lookup(a).Decode(&r) != nil {
		return e
	}
	e.Country, e.City = str(r.Country.ISOCode), str(r.City.Names.En)
	if len(r.Subdivisions) > 0 {
		e.Region = str(r.Subdivisions[0].Names.En)
	}
	e.Timezone = str(zoneFor(g.zones[r.Country.ISOCode], r.Location.Latitude, r.Location.Longitude))
	return e
}

func str(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// --- fetching and keeping ----------------------------------------------------

func fileName(month string) string { return "dbip-city-lite-" + month + ".mmdb" }

// load takes the newest database kept in dir that still opens, if any.
func (g *geo) load() {
	kept, _ := filepath.Glob(filepath.Join(g.dir, fileName("*")))
	for i := len(kept) - 1; i >= 0; i-- { // Glob sorts, so the newest is last
		month := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(kept[i]), "dbip-city-lite-"), ".mmdb")
		if _, err := time.Parse("2006-01", month); err != nil {
			continue
		}
		db, err := open(kept[i])
		if err != nil {
			log.Printf("%s: %v; not used", kept[i], err)
			continue
		}
		g.take(db, month)
		log.Printf("holding DB-IP Lite %s, kept in %s", month, g.dir)
		return
	}
}

// keep refreshes the database for as long as the program runs: hourly, so a
// new month is noticed within the hour, and calling out only then. A failed
// try is retried from a minute, doubling to an hour.
func (g *geo) keep() {
	wait := time.Minute
	for {
		if err := g.refresh(); err != nil {
			log.Printf("DB-IP Lite: %v; trying again in %s", err, wait)
			time.Sleep(wait)
			wait = min(2*wait, time.Hour)
			continue
		}
		wait = time.Minute
		time.Sleep(time.Hour)
	}
}

// refresh fetches this month's database when the held one is older. With
// none held, last month's is taken when this month's cannot be: early on the
// 1st, it is not out yet.
func (g *geo) refresh() error {
	now := g.now().UTC()
	this := now.Format("2006-01")
	g.mu.RLock()
	held := g.month
	g.mu.RUnlock()
	if held >= this {
		return nil
	}
	err := g.fetch(this)
	if err != nil && held == "" {
		last := now.AddDate(0, 0, -now.Day()).Format("2006-01")
		if g.fetch(last) != nil {
			return err
		}
		return fmt.Errorf("%v; holding %s's until it is out", err, last)
	}
	return err
}

// fetch downloads one month's database into dir, takes it once it opens
// and verifies, and removes every other one kept there.
func (g *geo) fetch(month string) error {
	u := g.base.JoinPath(fileName(month) + ".gz")
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %v", envconf.Shown(u), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", envconf.Shown(u), resp.Status)
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("%s: %v", envconf.Shown(u), err)
	}
	tmp, err := os.CreateTemp(g.dir, ".fetch-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once it is renamed
	n, err := io.Copy(tmp, io.LimitReader(zr, fetchMax+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return fmt.Errorf("%s: %v", envconf.Shown(u), err)
	case n > fetchMax:
		return fmt.Errorf("%s unpacks to more than %d MiB", envconf.Shown(u), fetchMax>>20)
	}
	db, err := open(tmp.Name())
	if err != nil {
		return fmt.Errorf("%s: %v; the one held is kept", envconf.Shown(u), err)
	}
	final := filepath.Join(g.dir, fileName(month))
	if err := os.Rename(tmp.Name(), final); err != nil {
		db.Close()
		return err
	}
	g.take(db, month)
	log.Printf("took DB-IP Lite %s from %s, kept in %s", month, envconf.Shown(u), g.dir)
	kept, _ := filepath.Glob(filepath.Join(g.dir, fileName("*")))
	for _, f := range kept {
		if f != final {
			os.Remove(f)
		}
	}
	return nil
}

// open opens a database and checks it whole, before any lookup reads it.
func open(path string) (*maxminddb.Reader, error) {
	db, err := maxminddb.Open(path)
	if err != nil {
		return nil, err
	}
	if t := db.Metadata.DatabaseType; t != dbType {
		db.Close()
		return nil, fmt.Errorf("a %q database, not %s", t, dbType)
	}
	if err := db.Verify(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (g *geo) take(db *maxminddb.Reader, month string) {
	g.mu.Lock()
	old := g.db
	g.db, g.month = db, month
	g.mu.Unlock()
	if old != nil {
		old.Close()
	}
}

// --- timezones ---------------------------------------------------------------

type zone struct {
	name     string
	lat, lon float64
	own      bool // the line lists the country first: its city is the country's
}

// parseZones reads zone1970.tab: per line, country codes separated by
// commas, ISO 6709 coordinates and a zone name, tab-separated. A line lists
// first the country of the city it is named for, then the others that keep
// its clock. A country's zones are its own, those whose line lists it first,
// or, when it is first on none, every zone whose line lists it. Without
// that, the nearest zone could be a neighbour's, named for a city across a
// border, where the country has a zone of its own with the same clock.
func parseZones(tab string) (map[string][]zone, error) {
	m := map[string][]zone{}
	for i, line := range strings.Split(tab, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			return nil, fmt.Errorf("line %d is not codes, coordinates and a zone", i+1)
		}
		lat, lon, ok := iso6709(f[1])
		if !ok {
			return nil, fmt.Errorf("line %d: %q is not ±DDMM[SS]±DDDMM[SS]", i+1, f[1])
		}
		for j, cc := range strings.Split(f[0], ",") {
			m[cc] = append(m[cc], zone{f[2], lat, lon, j == 0})
		}
	}
	for cc, zs := range m {
		if own := slices.DeleteFunc(slices.Clone(zs), func(z zone) bool { return !z.own }); len(own) > 0 {
			m[cc] = own
		}
	}
	if len(m) == 0 {
		return nil, fmt.Errorf("no zones")
	}
	return m, nil
}

func iso6709(s string) (lat, lon float64, ok bool) {
	i := strings.IndexAny(s[min(1, len(s)):], "+-") + 1
	if i == 0 {
		return 0, 0, false
	}
	lat, ok1 := degrees(s[:i], 2)
	lon, ok2 := degrees(s[i:], 3)
	return lat, lon, ok1 && ok2
}

// degrees reads a sign, d digits of degrees, minutes, and maybe seconds.
func degrees(s string, d int) (float64, bool) {
	if (len(s) != 1+d+2 && len(s) != 1+d+4) || (s[0] != '+' && s[0] != '-') {
		return 0, false
	}
	v, div := 0.0, 1.0
	for _, part := range []string{s[1 : 1+d], s[1+d : 3+d], s[3+d:]} {
		if part == "" {
			break
		}
		n, err := strconv.ParseUint(part, 10, 16)
		if err != nil {
			return 0, false
		}
		v += float64(n) / div
		div *= 60
	}
	if s[0] == '-' {
		v = -v
	}
	return v, true
}

// zoneFor is the country's only zone, or the one nearest the coordinates
// among its several, or "" with neither.
func zoneFor(zs []zone, lat, lon *float64) string {
	switch {
	case len(zs) == 1:
		return zs[0].name
	case len(zs) == 0, lat == nil, lon == nil:
		return ""
	}
	best, bestD := "", math.Inf(1)
	for _, z := range zs {
		if d := distance(*lat, *lon, z.lat, z.lon); d < bestD {
			best, bestD = z.name, d
		}
	}
	return best
}

// distance grows with the great-circle distance between two points
// (haversine), which is all the comparison needs.
func distance(lat1, lon1, lat2, lon2 float64) float64 {
	r := math.Pi / 180
	sl, so := math.Sin((lat2-lat1)*r/2), math.Sin((lon2-lon1)*r/2)
	return sl*sl + math.Cos(lat1*r)*math.Cos(lat2*r)*so*so
}
