# geoip

Answers `GET /where` with the address the request came from and an estimate
of where that address is: country, region, city and timezone, from DB-IP's
IP to City Lite database, which it fetches monthly. It keeps nothing and logs
nothing per request. uid 65532 on distroless, one static Go binary,
`/usr/local/bin/geoip`, which is the entrypoint. There is no shell.

| | |
|---|---|
| Image | `ghcr.io/morzecrew/geoip:0.1.1` |
| Tag | This repository's version of the program, moved by hand |
| User | `65532:65532` (`nonroot`), never root |
| Base | `gcr.io/distroless/static-debian13:nonroot` |
| Config | two settings, below |
| Writes | the database, in `/var/lib/geoip`: mount a volume there |
| Logs | stderr: the startup summary, and each fetch of the database and why one failed. Never an address, never a request. |

Admitted on neither route of the [admission rule](../README.md#which-images-belong-here):
one project uses it. See "Admissions on record" there.

## Why

dotdash-utils' privacy-check bundle serves a page that shows a browser what
a site learns of its location: the address each request arrives from, per
address family, and where that address seems to be, beside the browser's own
timezone and languages. A public checker would answer the same question, but
it would then see the exit, the browser and that someone is checking. This
image answers it on the bundle's own machine, from a database kept there.

## Usage

```yaml
services:
  geoip:
    image: ghcr.io/morzecrew/geoip:0.1.1
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    volumes:
      - geoip:/var/lib/geoip
    healthcheck:
      test: ["CMD", "/usr/local/bin/geoip", "healthcheck"]
      interval: 30s
      timeout: 5s

volumes:
  geoip:
```

It sits behind a reverse proxy on a network only the two share, and its port
is published nowhere: anything that reaches it may name any address in
`X-Forwarded-For`. In Caddy, which sets that header itself and drops a
client's, with the page's origin allowed to read the answer:

```caddyfile
v4.check.example.com, v6.check.example.com {
	header /where Access-Control-Allow-Origin https://check.example.com
	reverse_proxy /where geoip:8080
}
```

The image sets no CORS header: the proxy in front knows the page's origin.

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `GEOIP_PORT` | `8080` | The port `/where` is served on. |
| `GEOIP_URL` | `https://download.db-ip.com/free/` | Where `dbip-city-lite-YYYY-MM.mmdb.gz` is fetched from: DB-IP's, or a mirror of it. |

An unknown `GEOIP_*` name warns. There is no passthrough channel: the
program has nothing else to set. The fetch honours `HTTPS_PROXY` and
`NO_PROXY`.

## The answer

```json
{"where": 1, "address": "2001:db8:a::1", "family": 6,
 "accept_language": "en-US,en;q=0.9",
 "estimated": {"country": "AQ", "region": null, "city": "Troll",
               "timezone": "Antarctica/Troll", "source": "DB-IP Lite 2026-12"}}
```

- `where` is the answer's version.
- `address` is the last entry of `X-Forwarded-For`, the one the proxy in
  front set, or the peer's address when there is no such header. An
  IPv4-mapped IPv6 address is given as IPv4, and `family` is 4 or 6. A last
  entry that is not an address is refused with 400.
- `accept_language` is the request's `Accept-Language`, as sent, and empty
  when there was none.
- `estimated` is `null` until a database is held. With one, `source` names
  it and its month, and each of `country` (ISO 3166 code), `region`, `city`
  and `timezone` is `null` when unknown: an address with no record, or a
  record without it.

Each answer carries `Cache-Control: no-store`, a refusal included. Only
`GET /where` is served: any other path is 404 and any other method 405. A
query is ignored, and so is everything else the request carries.

## The database

DB-IP's [IP to City Lite](https://db-ip.com/db/lite.php), licensed
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Whatever shows its
estimates must credit it: "IP Geolocation by DB-IP", linking to
<https://db-ip.com>. `source` is there to say which month an estimate came
from, not to replace that credit.

- **Fetched** as `dbip-city-lite-YYYY-MM.mmdb.gz` from `GEOIP_URL` at start
  and whenever the month (UTC) is past the held file's, checked hourly. DB-IP
  publishes the month's file early on the 1st; until then, a machine with no
  database takes last month's. A failed try is retried after a minute,
  doubling to an hour. The machine calls out about once a month.
- **Taken** only once it unpacks to at most 1 GiB, opens as a
  `DBIP-City-Lite` database and passes a check of the whole file. Until
  then, the one held keeps answering.
- **Kept** in `/var/lib/geoip` as `dbip-city-lite-YYYY-MM.mmdb`, where its
  month is read, and checked again at each start. A new one replaces the old.
  Without a volume, a new container starts with no estimate until its first
  fetch.

## The timezone estimate

DB-IP's Lite records carry coordinates and no timezone. The estimate is a
zone from tzdata's `zone1970.tab`, which the floating base brings current
with each weekly rebuild: the record's country's only zone, or the one
nearest the record's coordinates among its several, or unknown with neither.
A country's zones are every line in the table that lists it, so the nearest
can be named for a neighbouring country's city that keeps the same clock.
Compare an estimate by its clock, not its name. It is the clock of the
nearest zone's city, which an address near a zone's edge may not keep.

## What it keeps

Nothing per request: no log line, no counter, no file. net/http's own log,
which names a peer when a handler fails, is discarded. The database is the
only file it writes.

## Refusals

Each exits 78:

- `GEOIP_PORT` that is not a port from 1 to 65535.
- `GEOIP_URL` that is not an http or https URL with a host.
- `/usr/share/zoneinfo/zone1970.tab` missing or unreadable: a build defect.

The healthcheck passes while `/where` answers 200 on `GEOIP_PORT`, with or
without a database: the address is worth answering without an estimate.
