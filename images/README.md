# Image layout

Every image under `images/<name>/` follows the same rules:

| Path | Purpose |
|------|---------|
| `Dockerfile` | Build definition; build context is always this directory (`images/<name>/`). |
| `README.md` | What the image is for and how to configure it at runtime. |
| `rootfs/` | Optional. Static files that are `COPY`’d into the image (configs, scripts, bundled assets). Omit when the Dockerfile has nothing to copy besides layers (e.g. Flyway). |

**Registry names** match the directory name under `images/` (e.g. `postgres`, `caddy`, `flyway`, `uv-builder`, `python-distroless`). **Tags** are version strings from bake variables (e.g. `18.4`, `2.11.3`, `12.7`, `3.14`, `3.14.5`); the same variables usually feed both `tags` and `args` in [`docker-bake.hcl`](../docker-bake.hcl). Distroless Python tags must remain valid for upstream `al3xos` bases (see [python-distroless](./python-distroless/README.md)).

Build from the **repository root**:

```bash
just bake               # all images
just bake flyway        # one target
just push postgres 18   # push an already-built local tag
```

`just` is a thin wrapper around `docker buildx bake -f docker-bake.hcl` (`just push` uses `docker push` separately).

**Publishing happens in CI**, not from a shell — see
[Consuming these images](../README.md#consuming-these-images). `just publish`
refuses unless `I_KNOW_THIS_IS_UNGATED=1`, because it bypasses the smoke gate
and, on the default Buildx driver, silently publishes without attestations.

## Environment configuration

Every image that takes runtime configuration from the environment follows this
contract. It is normative: image READMEs link here rather than restating it.

> **Status.** Partially shipped, and which part depends on the image.
>
> - **`valkey`** implements all of it, through the shared helper at
>   [`shared/rootfs/lib/envconf.sh`](../shared/rootfs/lib/envconf.sh): two
>   channels, allowlist and denylist, collision refusal, value safety,
>   `_FILE` secrets, and the startup summary. Redaction matches `KEY` as a
>   whole segment, because a substring match would hide
>   `notify-keyspace-events`, a real allowlisted directive (Spec 0001 row 15).
> - **`rustfs`** implements the whole contract through the shared helper: two
>   channels, allowlist and denylist, collision refusal, `_FILE` secrets and the
>   startup summary. Its curated channel is deliberately three settings, because
>   upstream owns every `RUSTFS_*` name and the image only changes what those
>   three default to; everything else is passthrough against an allowlist of
>   upstream's own setting names. One check the contract does not require:
>   startup aborts on a missing or default credential, which upstream only warns
>   about.
> - **`pgbouncer`** implements all of it, through the same helper, which gained
>   an ini renderer for the purpose (`pgbouncerconf`, beside `valkeyconf` and
>   `pgconf`). Two deltas, both stated in
>   [`images/pgbouncer/rootfs/denylist.conf`](pgbouncer/rootfs/denylist.conf):
>   the value-safety refusal covers `[` and a leading `%include` as well as a
>   newline, because all three are ways a value in an ini file stops being a
>   value; and the denylist is wider than the six names that decision requires,
>   adding `auth_ident_file`, `syslog` and the three peering names.
> - **`postgres`** implements the passthrough channel, the allowlist, a denylist
>   file and the startup summary, through the same helper. It is
>   the one image that attributes **every** value to the file or variable it came
>   from, because it is the one whose layers are all enumerable. It has no
>   curated channel: every setting is either a `PG_CONF__*` override or comes
>   from a config file. Its two control variables keep their published spellings
>   — `PG_CONF_STRICT_MODE` and `PG_CONF_ALLOWLIST_PATH` — with the contract's
>   `PG_CONF_STRICT` and `PG_CONF_ALLOWLIST` accepted as aliases (Spec 0001 row 13).
> - **`caddy`** emits the summary and warns about unknown `CADDY_*` names.
>   It has **no passthrough channel** — Caddy is configured by
>   Caddyfile fragments, not key-value directives — so a `CADDY_CONF__*`
>   variable is reported rather than applied. Its curated names are the
>   `CADDY_*` spellings; the unprefixed names it published first still work and
>   warn (Spec 0001 row 12).
> - **`python-distroless`** ships `envfile-exec`, the opt-in launcher that
>   gives application images `<NAME>_FILE` for the names they declare (see
>   [Application images](#application-images)). It has no other runtime
>   configuration.
> - **`flyway`** resolves `FLYWAY_URL_FILE`, `FLYWAY_USER_FILE` and
>   `FLYWAY_PASSWORD_FILE` through the shared helper, then hands every argument
>   to upstream's `flyway`. Nothing else here applies to it: it is a CLI.
> - **`xray`** has six curated names, warns about unknown `XRAY_*` names
>   without touching Xray's own, reports `XRAY_CONF__*` rather than applying
>   it. One delta: an `XRAY_*_FILE` name warns too, because the image reads no
>   `_FILE` variable and a secret reaches Xray only through its config. It
>   prints the summary with caddy's header and footer. It does not use
>   the shared helper, because its runtime has no shell: its entrypoint is a Go
>   binary, built on the Go side of the same contract,
>   [`shared/go/envconf`](../shared/go/envconf). Its secrets are files its JSON
>   config references, checked as a `_FILE` is and refused with exit 78. See
>   [No templating](#no-templating).
> - **`mihomo`** does what `xray` does, through the same Go package, with six
>   curated names and `$file` as its one reference. mihomo's own names are
>   `CLASH_*` and `SAFE_PATHS`, outside the prefix, and pass through, except
>   the three that would replace the image's config, which are refused.
> - **`openvpn`** has one curated name, `OPENVPN_CONFIG`, and warns about an
>   unknown `OPENVPN_*` name, through the shared helper. It has no passthrough
>   channel and no `_FILE` variable: openvpn is configured by one client config
>   file, mounted as a secret, and its startup summary shows that file, the
>   servers resolved from it and the kill switch's routes.
> - **`caddy-acmedns`** has neither channel and no entrypoint. It is upstream's
>   image with one module built in, configured by its Caddyfile alone, which
>   reads the environment through Caddy's own `{$VAR}` expansion.
> - **`caddy-l4`** is the same: upstream's image with one module built in,
>   configured by its Caddyfile alone.
> - **`proxy-warm`** has three curated names and warns about an unknown
>   `PROXY_WARM_*` one, with no passthrough channel: it is this repository's
>   own program, with nothing else to set. It reads its one file, the
>   upstreams list, with the shared Go helper's checks, refuses with exit 78,
>   and prints the summary with caddy's header and footer.
> - **`geoip`** has two curated names and warns about an unknown `GEOIP_*`
>   one, with no passthrough channel and no `_FILE` variable: it is this
>   repository's own program, with no secret and nothing else to set. It
>   refuses with exit 78 and prints the summary with caddy's header and
>   footer.
>
> Where an image's behaviour and this section disagree, this section is the
> target and the image is the gap. Each image's own README states what it
> actually does.

### Two channels

| Channel | Form | Meaning |
|---|---|---|
| **Curated** | `<PREFIX>_<NAME>` | A setting the image owns and documents in its own README. May be composed — one variable driving several upstream settings. |
| **Passthrough** | `<PREFIX>_CONF__<key>` | One upstream setting, verbatim. `<key>` is normalised (lowercase, `-` → `_`) for *matching* and must appear in that image's allowlist. |
| **Upstream** | whatever upstream defined | Never intercepted, never redefined. |

`<PREFIX>` is one token per image, declared in its README — `PG`, `CADDY`,
`VALKEY`, `CH`. The double underscore is what keeps the passthrough channel
unambiguous, and it already ships in `postgres` as `PG_CONF__*`.

**The allowlist is the authority on spelling.** Normalisation decides whether a
variable *matches* an entry; what gets written into the config file is the
entry's own spelling. The inverse mapping is not safe to compute — valkey has
both `maxmemory-policy` and `server_cpulist`, so `_` → `-` would corrupt the
second — which is why the allowlist file carries the exact upstream spelling and
`VALKEY_CONF__MAXMEMORY_POLICY`, `VALKEY_CONF__maxmemory-policy` and
`VALKEY_CONF__maxmemory_policy` all render as `maxmemory-policy`.

**A curated name and a passthrough key may not target the same setting.** Each
image declares which upstream key(s) each curated name writes; if a passthrough
key targets a setting a curated variable also wrote, **startup aborts naming
both**. Picking a winner would mean an operator who set both silently gets the
other one.

### Allowlist, never denylist

The passthrough channel is policed by an allowlist file in the image — one key
per line, `#` comments ignored. A key that is not on it **aborts startup** by
default (`<PREFIX>_CONF_STRICT=fail`); `ignore` downgrades that to a warning and
a skip. A missing allowlist file always aborts: that is a build defect, not a
runtime condition.

An allowlist rather than a denylist because every upstream release adds settings,
and a denylist permits them all by silence. The cost is real and accepted: a new
upstream setting needs an allowlist edit before operators can use it.

**The allowlist is a guard rail against typos and drift, not a security
boundary.** `<PREFIX>_CONF_ALLOWLIST` and `<PREFIX>_CONF_STRICT` are themselves
environment variables, so anyone who can set the container's environment can
widen it.

An unrecognised `<PREFIX>_*` name that is neither curated nor `_CONF__` **warns
but does not abort** — a real container's environment is full of unrelated
variables. The image's own control variables (`<PREFIX>_CONF_STRICT`,
`<PREFIX>_CONF_ALLOWLIST`, and any `<NAME>_FILE`) are excluded from that warning,
because a warning that fires on the mechanism's own knobs trains operators to
ignore all of them.

### Precedence

**Baked default → mounted config file → environment.** One order, in every
image, printed at startup.

### Secrets

`<NAME>_FILE` takes precedence over `<NAME>` for every secret, unless an image's
README says it refuses the two set at once, as `rustfs` does. An unreadable
`<NAME>_FILE` **aborts** rather than falling back to the plain variable —
silently starting with the wrong credential is worse than not starting.

Note the limit of what this buys: a secret supplied through the plain variable is
still visible in `docker inspect` output and crash dumps. The `_FILE` form is
what avoids that, and an image README says so where it matters.

A `<NAME>_FILE` that is missing, unreadable, not a regular file, over 64 KiB,
not UTF-8 or holding a NUL byte aborts with exit 78 (`EX_CONFIG`), naming the
variable and the path but never the content. A directory counts: it is what
Compose leaves at the mount point when a secret's source file does not exist.
`valkey`, `flyway` and the application launcher below share these checks and
this exit code; `postgres` keeps upstream's own `_FILE` handling.

#### Application images

An application built on `python-distroless` owns its setting names, and no image
here can know them, so the image cannot curate them the way `valkey` curates
`VALKEY_PASSWORD`. The application declares them instead, and the launcher
resolves those:

```dockerfile
ENV ENVFILE_NAMES="POSTGRES__PASSWORD AUTH__ACCESS_SECRET_KEY_B64"
ENTRYPOINT ["/usr/local/bin/envfile-exec", "/opt/venv/bin/app"]
```

**Undeclared `*_FILE` variables are left alone.** Plenty of real ones are paths
that must stay paths — `SSL_CERT_FILE`, `AWS_CONFIG_FILE`,
`AWS_WEB_IDENTITY_TOKEN_FILE` — and expanding every `*_FILE` would hand boto a
credential where it expects a filename. Declaring names is the allowlist stance
applied to secrets. The contract, the summary line and the exit codes are in
[python-distroless's README](python-distroless/README.md#secrets-from-files-envfile-exec).

### Startup summary

Every image prints its effective non-default settings to **stderr** before
exec'ing the server — diagnostic output about configuration, not application
logging, and `docker logs` / `podman logs` capture both streams anyway:

```text
[envconf] postgres: effective non-default settings
[envconf]   source=baked        shared_preload_libraries = pg_cron,pg_stat_statements  (/etc/postgresql/conf.d/10-extensions.conf)
[envconf]   source=mounted      temp_buffers = 12MB      (/etc/postgresql/conf.d/50-tuning.conf)
[envconf]   source=env          work_mem = 64MB          (PG_CONF__work_mem)
[envconf] precedence: baked < mounted < env
```

Values are redacted for keys the allowlist marks `!secret` and for anything
matching `*PASSWORD*`, `*TOKEN*`, `*SECRET*`, `*KEY*` (as a whole segment) or
`*HEADERS*`. **The key is still printed** — only the value is replaced, because a
row that hides which setting was configured answers nothing:

```text
[envconf]   source=env          requirepass = <redacted>   (VALKEY_PASSWORD_FILE=/run/pw)
```

That example is `valkey`'s because `postgres` has no redacting key: nothing in
its allowlist matches those patterns.

**`source=` attribution is required only of images that generate a config file**
from layers they can enumerate. An image whose defaults are Dockerfile `ENV`
prints `source=env-or-default`, because the process environment cannot
distinguish a baked default from an operator-supplied value. The effective value
and the redaction are required of every image; inventing attribution an image
cannot compute would be printing a guess.

The header and the precedence footer are the summarising image's claims, not
the helper's: an image with no config file and no mounted layer says
`effective configuration` over `precedence: image default < environment`, because
printing "non-default settings" above a list of defaults, under the names of
layers it does not have, would be two false sentences per start (`caddy` is the
case; Spec 0001 row 15).

### No templating

No image in this repo renders its configuration through a templating engine.
Each uses its own native expansion — Caddy's `{$VAR}`, a generated conf file, or
the upstream server's own env support. A candidate image that cannot be
configured without `envsubst` is re-examined before it is accepted.

`xray` was the first image whose server has no expansion at all: Xray reads no
value from a file or the environment. Its entrypoint replaces a JSON object
that is exactly `{"$file": "<absolute path>"}` with that file's content,
`{"$vlessDecryption": "<absolute path>"}` with the key derived from the seed
in it, `{"$vlessClients": "<absolute path>"}` with the clients it lists,
`{"$proxy": "<absolute path>"}` with the upstream proxy it names,
`{"$wireguard": "<absolute path>"}` with the WireGuard peer its wg-quick file
describes, `{"$upstreams": "<absolute path>"}` with an outbound for each
upstream it lists, or `{"$subscription": "<absolute path>"}` with the outbounds
of the Xray config the URL in it serves, fetched again on an interval, and
substitutes nothing else. The config is valid JSON before and after
and has no second syntax. See [its README](xray/README.md#the-config-and-file-references).

`mihomo` is the second such image: inside its config, mihomo too reads no
value from a file or the environment. It takes one JSON file, which mihomo
reads as YAML, and replaces only `{"$file": "<absolute path>"}`, with the
resolver xray uses. See
[its README](mihomo/README.md#the-config-and-file-references).

The decisions behind this section are Spec 0001 row 12 to Spec 0001 row 18.

## Which images belong here

> **Admission, route 1 — duplication.** An image lands here when the same
> Dockerfile has been hand-rolled in **two or more** projects. One project keeps
> its own Dockerfile.
>
> **Admission, route 2 — drift.** An image also lands here when **two or more**
> projects run the same upstream image *without* a Dockerfile, and their pinned
> versions or their configuration have diverged. The image's contribution is
> then the defaults, not the packaging.
>
> **Retirement.** An image that no project has used for a year is deleted, not
> maintained.

The reason is cost, not taste. Every image is a permanent subscription to
somebody else's CVE feed, and adding one is nine edits, not one:

| # | Touchpoint |
|---|---|
| 1 | `images/<name>/` — `Dockerfile`, `README.md`, optional `rootfs/` |
| 2 | Version variable with its Renovate annotation in [`docker-bake.hcl`](../docker-bake.hcl) |
| 3 | Bake target with `tag()` / `label()` / args, inheriting `_attested` |
| 4 | `default` group membership |
| 5 | `PACKAGES` in [`cleanup-images.yaml`](../.github/workflows/cleanup-images.yaml) |
| 6 | Images table row in the [root README](../README.md) |
| 7 | A `DESCRIPTIONS` entry in [`docker-bake.hcl`](../docker-bake.hcl) |
| 8 | Env-config allowlist and README section — see [Environment configuration](#environment-configuration) |
| 9 | `images/<name>/smoke.sh` — run against the built image by [`bake.yaml`](../.github/workflows/bake.yaml) |

**Items 4 and 5 fail silently.** A missing `default` entry means the image is
never built by `just bake`; a missing `PACKAGES` entry means its untagged
versions accumulate in GHCR forever. Neither produces a red check.

Item 7 used to be the third of those. A missing `DESCRIPTIONS` entry now
**fails the build** rather than publishing an empty
`org.opencontainers.image.description` — see Spec 0001 row 2.

Item 9 is a script taking one argument, the image reference, exiting non-zero on
failure. It runs under rootless Podman, so it asserts what rootless is what
breaks: UID mapping, volume ownership, port binds. `bake.yaml` discovers it by
path, so an image without one is silently unsmoked — that much is still on the
author to remember.

### Admissions on record

| Image | Route | Evidence | Decided |
|---|---|---|---|
| `valkey` | 2 (drift) | 14 projects running a cache/queue on four distinct upstream references — `redis:7-alpine` (floating), `redis:7.2.3-alpine`, `redis:8.0.3-alpine`, `valkey/valkey:9.0` — with one migration to Valkey already begun and no shared image to land on. | 2026-08-12, **admitted** |
| `pgbouncer` | 2 (drift) | Two projects run `edoburu/pgbouncer` on different tags — `v1.25.1-p0` in eis-backend, `v1.26.0-p0` in erp-backend — with environment blocks copied byte-for-byte between them and into the erp-standalone bundle, so one pooler's settings are maintained in three places and there is no shared image to land on. See `eis-backend` `compose/compose.yml:76-104`, `erp-backend` `compose/compose.yml:40-69`, and decision D-8 of the specification. | 2026-10-21, **admitted** |
| `npm-builder` | 1 | Five projects hand-roll a Node build stage, and they diverge: two use `npm install` rather than `npm ci`, none has a dependency cache mount, one is on end-of-life `node:16`, and two ship byte-identical copies of the same file. | 2026-08-12, **admitted** (as a builder and runtime pair; re-cut to the builder alone after its gate measurement) |
| Node runtime / `node-distroless` | — | Proposed as the other half of the builder pair. No Morze project executes Node in production — all five build static assets and serve them from nginx or Caddy — so the runtime would have been maintained for nobody. See Spec 0001 row 21. | 2026-08-12, **refused** |
| OpenTelemetry Collector | — | One repository uses it. Route 1 needs two hand-rolled Dockerfiles and route 2 needs two projects that have diverged; one project satisfies neither. | 2026-08-12, **refused** |
| ClickHouse | — | Two compose services, but the deployed instances are managed (Yandex MDB), so the image would be curating config for something we do not run. | 2026-08-12, **refused** |
| `rustfs` | 2 (drift) | Two backends run `rustfs/rustfs:1.0.1` and have already fallen out of step: one probes a health path the other does not, and one has moved the server's log off stdout, so the same upstream reference is configured two ways for the same job. The fallback is closed rather than merely unadopted — MinIO no longer publishes an image, so there is no shared upstream reference to land on. See Spec 0002 row 4. | 2026-10-21, **admitted** |
| `xray` | neither | One project, the dotdash bundle, needs Xray-core, so neither route is met. Admitted on the owner's call, because the fallback was a render job in that bundle, which would carry the same file resolution without a reviewed image. See [#125](https://github.com/morzecrew/platform-images/issues/125). | 2026-11-07, **admitted** (owner's call) |
| `mihomo` | neither | One project, dotdash, needs mihomo: its planned client bundle, and its CI's compatibility smoke test, whose `images` check refuses a `ghcr.io/morzecrew/*` digest without provenance. Pulling `docker.io/metacubex/mihomo` there would also meet Docker Hub's rate limit. Filed by the owner as a maintainer's call, like `xray`. See [#140](https://github.com/morzecrew/platform-images/issues/140). | 2026-11-09, **admitted** (owner's call) |
| `openvpn` | neither | One project, dotdash, needs an OpenVPN client for its OpenVPN upstream, which Xray cannot carry. A spike showed a stock client container leaks on a fresh start while its server is down, so the kill switch belongs in a reviewed image rather than in the bundle. Filed as a maintainer's call, like `xray` and `mihomo`. See [#144](https://github.com/morzecrew/platform-images/issues/144). | 2026-11-10, **admitted** (owner's call) |
| `caddy-acmedns` | neither | One project, dotdash, needs Caddy with a DNS provider module to take wildcard certificates, which keep its servers' and relays' hostnames out of the Certificate Transparency logs. The owner's DNS host has no Caddy module, so the DNS-01 check is delegated by CNAME to acme-dns, which needs `caddy-dns/acmedns`. `caddy` is a different image (Coraza, CRS, a platform Caddyfile), not one to add a module to. Filed as a maintainer's call, like `xray`, `mihomo` and `openvpn`. See [#161](https://github.com/morzecrew/platform-images/issues/161). | 2026-11-13, **admitted** (owner's call) |
| `caddy-l4` | neither | One project, dotdash, on machines whose own Caddy already holds 80 and 443 for other sites. Its REALITY inbound can't be terminated by a proxy in front, so the edge must pass its names through as raw TCP by the ClientHello's server name, which needs `mholt/caddy-l4` as a listener wrapper. Not a variant of `caddy-acmedns`: the edge has no use for the DNS module, nor a node's own Caddy for layer4. Filed as a maintainer's call, like `caddy-acmedns`. See [#170](https://github.com/morzecrew/platform-images/issues/170). | 2026-11-15, **admitted** (owner's call) |
| `proxy-warm` | neither | One project, dotdash, whose gate leaves through upstream proxies that take a login and are a round trip of tens of milliseconds away. Xray handshakes with them step by step, four round trips before a new connection's data leaves; a front that keeps connections logged in ahead of use cuts that to none. No existing proxy keeps such connections ready, so the program is this repository's own. Filed as a maintainer's call, like `caddy-l4`. See [#180](https://github.com/morzecrew/platform-images/issues/180). | 2026-11-19, **admitted** (owner's call) |
| `openflux` | neither | One project, dotdash, needs OpenFlux's core as a last-resort way in for devices on networks that let through only some services: an exit per device on its servers, and the client in dotdash-client. Upstream publishes unsigned binaries and no image, and its exit sends UDP around its upstream proxy until a release carries OpenFluxTeam/OpenFlux#12 and #13, so the image is built from a release tag's source, pinned by its commit, with that patch. Filed as a maintainer's call, like `proxy-warm`. See [#193](https://github.com/morzecrew/platform-images/issues/193). | 2026-11-24, **admitted** (owner's call) |
| `acme-dns` | neither | One project, dotdash, whose servers and relays take wildcard certificates through acme-dns (dotdash-utils' acme-dns bundle). Its latest release, v2.0.2, never renews its own API certificate while it runs, and the fix, acme-dns/acme-dns#410, is on the default branch alone, which upstream's image builds instead of the tag. Once that certificate expires, every certificate taken through it stops renewing. Built from the tag's source with that patch, like `openflux`. Filed as a maintainer's call. See [#212](https://github.com/morzecrew/platform-images/issues/212). | 2026-12-01, **admitted** (owner's call) |
| `geoip` | neither | One project, dotdash-utils, whose privacy-check bundle shows a browser the address its requests come from and where that address seems to be, answered on the bundle's own machine so that no third party sees who checks. No upstream image answers a request with its own address's estimate and logs nothing per request, and DB-IP's records carry no timezone, which the estimate needs, so the program is this repository's own. Proposed in that repository's [spec 0001](https://github.com/morzecrew/dotdash-utils/blob/main/.telltale/specs/0001-browser-privacy-checker/design.md), whose row 6 leans to it, and filed as a maintainer's call. See [#252](https://github.com/morzecrew/platform-images/pull/252). | 2026-12-13, **admitted** (owner's call) |

A refusal is recorded rather than left implicit, because the next person to want
one of these will otherwise re-derive the case from scratch — and because the
evidence has a shelf life. A second OTel consumer changes that row.

**Why two routes.** Route 1 counts duplicated Dockerfiles, which is the right
evidence for a *packaging* image — somebody had to write a build, twice. It is
the wrong evidence for a *curation* image, whose whole contribution is defaults:
nobody writes a Dockerfile to run Valkey, they write a `command:` line, so a
curation image that is badly needed generates no duplicated Dockerfiles at all.
Route 2 measures what that need actually looks like from outside — the same
upstream image pinned differently in different places, or configured differently
for the same job.

Clarifications that keep both routes from being argued away:

- **"Hand-rolled in two projects" means the Dockerfiles exist**, not that two
  projects would benefit. Anticipated reuse is the failure this bar catches — it
  is how a repo acquires images maintained for nobody.
- **Route 2 needs the divergence, not just the count.** Ten projects running the
  same pinned image, configured the same way, are not drifting — they are fine,
  and an image would add a hop for nothing. What route 2 admits is the case
  where they have already fallen out of step.
- **Neither route admits an image nobody runs yet.** Both count deployed
  projects. An image for infrastructure the stack does not have is speculative
  under either route, and the right way in is to have a first consumer, not a
  looser rule.
- **A pair counts as one admission.** `uv-builder` + `python-distroless` are one
  decision about Python, not two about images.

### The annual review

Once a year, each image is checked against two questions, both answered from
consuming repositories rather than GHCR pull counts — a scheduled CI job pulling
an image is a pull count, not a user.

**1. Does a live project reference this tag?** No, for a year, means retire.

**2. Does a live project *reimplement* this image?** A project that hand-rolls a
Dockerfile for something already published here is not breaking a rule — it is
telling you the published image did not fit. The useful output is *why*, and the
fix is usually ours. Worked example, found 2026-08-12:
`morze-erp-backend-v2` builds its own `postgres:18.1` with pg_cron and no
pgroonga, because this repo's `postgres` bundles both and it wanted one. That is
demand for a build-arg variant, not an adoption problem — and a second project,
`morze-crm-backend-v2`, copied our Dockerfile near-verbatim while pinning a
version behind ours.

Outcomes are keep or retire. There is no "keep for now"; that is the state that
produces images nobody has used since 2024. An image whose only consumer is this
repo is retired even if it builds cleanly.

**The review opens itself.** [`annual-image-review.yaml`](../.github/workflows/annual-image-review.yaml)
runs on 8 January and opens an issue carrying both questions, the image list
read from `docker-bake.hcl`, and a scan of which repositories reference each
tag — with this repository excluded from its own results, since it references
every image it publishes. A calendar promise is not a mechanism (Spec 0001 row 25).

Two things about that scan are worth knowing before you trust a row:

- **It is a starting point, not the answer.** It greps the org for
  `ghcr.io/morzecrew/<image>`, so it misses consumers that pull by digest, build
  the reference from a variable, or live outside the organisation, and it cannot
  tell a live project from an abandoned one.
- **It needs `ORG_READ_TOKEN`.** `GITHUB_TOKEN` cannot search other
  repositories. Without that secret the issue says the scan did not run, rather
  than showing an empty column that reads as "nobody uses it".

  Configure it as a **repository secret** on this repo (`Settings → Secrets and
  variables → Actions`). It needs read access to the organisation's
  repositories for GitHub's code-search API — a classic PAT with `repo` is the
  form known to work; whether a fine-grained token is sufficient for code search
  has not been tested here. Check it before January rather than after:

  ```bash
  gh api -X GET search/code -f q='"ghcr.io/morzecrew/uv-builder" org:morzecrew' \
    --jq '.total_count'
  ```

  A non-zero count from a repository other than this one means the token can see
  what the review needs. `0` with a valid token means the scan will report
  "none found" — which is a real answer, not a broken one.

The review can also be run **on demand** from the Actions tab
(`workflow_dispatch`), which is how you re-run it after re-enabling a disabled
schedule. Its `dry_run` input prints the generated issue body to the log and
opens nothing, which is the safe way to see what January will say.

### Retiring an image

Deletion has to be mechanical or it will not happen:

1. Announce in the image's README that the tag is frozen, with a date.
2. Remove the bake target, its variable, its `default` group entry, and its
   `DESCRIPTIONS` row — the last is not optional bookkeeping: `DESCRIPTIONS` is
   indexed directly, so a stale row is harmless but a missing one fails every
   bake invocation, and leaving retirement half-done here is how the map drifts
   out of step with the targets.
3. Remove the row from the root README images table.
4. Delete `images/<name>/`.
5. **Leave `<name>` in `PACKAGES`** — the published package still exists and its
   untagged children still need collecting. Remove it only if the package itself
   is deleted.
6. Decide the published package's fate explicitly, below.

Steps 2–4 are one PR. Git history keeps the Dockerfile, so retirement costs
nothing irreversible — which is the argument that makes it easy to agree to.

**The published GHCR package** does not disappear with the directory. Choose per
image and record it in the PR:

- **Freeze** (default) — the package stays, tags stop moving, the last published
  image keeps working. It receives no further CVE fixes, and the frozen README
  says so in those words.
- **Delete** — for an image with no external consumers, where a broken pull is a
  better signal than a silently stale one.

Freeze is the default because this is a public registry and a deleted tag breaks
builds we cannot see.

See Spec 0001 row 25.
