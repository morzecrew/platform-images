# Morze :: Platform Images

Docker definitions for сommon platform images. This repo holds Dockerfiles and config used to build and publish images to [ghcr.io/morzecrew](https://ghcr.io/morzecrew).

## Layout

Every image lives under `images/<name>/` with the **same shape**: a `Dockerfile` at the root of that folder, optional **`rootfs/`** for files that are copied into the image, and a `README.md`. See [images/README.md](./images/README.md) for the full convention.

Tags and build arguments are declared once in **[`docker-bake.hcl`](./docker-bake.hcl)**.

## Building

From the **repo root**. Requires [just](https://github.com/casey/just) and [Docker Buildx](https://docs.docker.com/build/).

```bash
just bake                 # all images (default group)
just bake postgres        # single image
just push postgres 18.6   # push an already-built local tag
just push uv-builder 3.14
```

**Publishing is CI's job, not a local command.** A merge to `main` that touches
`docker-bake.hcl`, `images/**` or `shared/**` publishes the images it affects:
an image whose directory, bake definition or shared files changed, and no
other, so its neighbours keep their digests. A change to CI alone,
`publish.yaml` included, selects no image. A merge compares with the last
successful publish a merge started, so an image a failed or superseded run
left behind goes out with the next merge. The weekly rebuild publishes every
image. A manual run of [publish.yaml](.github/workflows/publish.yaml),
refused on any ref but `main`, publishes the images its `targets` input names,
with any image a merge left behind, or every image when it names none. Pull requests build
and smoke-test the same set, plus the image another image's test builds
(uv-builder for python-distroless, caddy for npm-builder). Each of those
builds the image for `linux/amd64` and `linux/arm64`, each on a native runner,
pushes it by digest with no tag attached, smoke-tests that exact digest on its
own platform, and only then moves the tags to an index carrying both.

`just publish` still exists and **refuses by default**, because both of its
failure modes are silent: it skips that smoke gate, and on the default Buildx
driver it publishes no attestations while reporting success. Set
`I_KNOW_THIS_IS_UNGATED=1` if you genuinely mean to bypass both. `just push`
moves an already-built tag and is unaffected.

Pushing uses `gh auth token` for registry login to `ghcr.io`.

Tags follow bake defaults. The image name carries what is inside; bake variables set both the tag and matching build-args.

## Images

| Directory | Description |
|-----------|-------------|
| [postgres](./images/postgres) | PostgreSQL with allowlist-based config overrides via env. Three tags in one package: `18.6` (pg_cron + pgroonga), `18.6-pgvector`, `18.6-cron`. |
| [caddy](./images/caddy) | Caddy with Coraza WAF and OWASP CRS; env-templated base, `CADDY_CONFIG_DIR` / `CADDY_SERVERS_DIR`, top-level snippet imports (`CADDY_BUILTIN_SNIPPETS_DIR`, `CADDY_SNIPPET_DEFS_DIR`). |
| [flyway](./images/flyway) | Flyway with essential JDBC drivers, pinned versions. |
| [uv-builder](./images/uv-builder) | uv-based Python build stage: sync, wheel, slim venv (`build-uv-app`). |
| [npm-builder](./images/npm-builder) | Node build stage for static assets: frozen install, project build, verified bundle to `/srv` (`build-js-app`). |
| [python-distroless](./images/python-distroless) | Distroless Python runtime with libmagic and CA bundle for small final images. |
| [valkey](./images/valkey) | Valkey with a finite `maxmemory`, one persistence switch, file-first secrets, and env-generated config. |
| [rustfs](./images/rustfs) | RustFS S3-compatible object storage; console off by default, both credentials required, `RUSTFS_CONF__*` passthrough. |
| [pgbouncer](./images/pgbouncer) | PgBouncer with an entrypoint-generated config, file-first credentials, and allowlist-based overrides via env. |
| [xray](./images/xray) | Xray-core as uid 65532 on distroless; `{"$file": ...}` secret references resolved into its JSON config, and a healthcheck that probes egress through it. |
| [mihomo](./images/mihomo) | mihomo, a client proxy, as uid 65532 on distroless; `{"$file": ...}` secret references resolved into its config, pinned geodata, and a healthcheck that probes egress through it. |
| [openvpn](./images/openvpn) | An OpenVPN client whose kill switch holds from the first packet: before openvpn starts, the default routes give way to host routes to its servers, so nothing leaves the namespace except through the tunnel. Root with `NET_ADMIN` and `/dev/net/tun`; a healthcheck that passes only while traffic is routed into the tunnel. |
| [caddy-acmedns](./images/caddy-acmedns) | Upstream's Caddy with one module built in, caddy-dns/acmedns: a site takes its certificate, a wildcard included, through a DNS-01 check delegated by one CNAME to an acme-dns server, whatever hosts its DNS. Otherwise upstream's alpine image, unchanged. |
| [caddy-l4](./images/caddy-l4) | Upstream's Caddy with one module built in, mholt/caddy-l4: a listener wrapper passes chosen TLS server names through, untouched, to a backend that terminates TLS itself, while the HTTP app serves every other connection. The binary can be copied out for a Caddy run as a service. |
| [proxy-warm](./images/proxy-warm) | A SOCKS5 front for upstream proxies, as uid 65532 on distroless: connections to each kept open and logged in ahead of use, a client answered at once and its CONNECT sent with its first bytes, UDP associations kept ready once asked for. Lines from the xray image's upstreams list, tagged `warm=<n>`. |
| [openflux](./images/openflux) | OpenFlux's core, a tunnel whose client and exit meet on a room or document of a service a network still lets through, built from a release tag's source and pinned by its commit, as uid 65532 on Alpine. An exit given an upstream SOCKS5 proxy sends its UDP through it or not at all (a patch until a release carries it); one given none dials directly, as upstream's does. GPL-3.0-or-later. |
| [geoip](./images/geoip) | The address a request came from, and an estimate of its country, region, city and timezone from DB-IP's IP to City Lite database (CC BY 4.0), answered at `GET /where` behind a reverse proxy, as uid 65532 on distroless. The database is fetched monthly into a volume and checked whole before it is used; nothing is logged per request. |
| [acme-dns](./images/acme-dns) | acme-dns, the DNS server and HTTP API that answer ACME DNS-01 checks for a delegated zone, built from a release tag's source and pinned by its commit, with the fix that renews its own API certificate while it runs (a patch until a release carries it). Root on Alpine with `NET_BIND_SERVICE`, as upstream's image, and its `sh`, `nslookup` and `wget` for a bundle's health check. MIT. |

## Consuming these images

Every image is published for **`linux/amd64` and `linux/arm64`**; a pull resolves
the host's platform.

Every image publishes **two tags**:

| Tag | Behaviour | Use it when |
|---|---|---|
| `:<version>` | **Mutable.** Repointed on every rebuild, including the weekly one. | You want base-image CVE fixes without editing anything. |
| `:<version>-<yyyymmdd>-<run>` | **Immutable.** Written once, never repointed. | You need the bytes to stay put. |

**Neither is a substitute for the digest.** `@sha256:…` is the only truly
immutable reference; the dated tag is the ergonomic approximation of one.

**On the mutable tag, the bytes behind `:18.6` change even when nothing in this
repo changed.** That is deliberate: a Debian security fix inside an unchanged
upstream tag reaches you no other way. It is also exactly why the dated tag
exists — pin it if a moving base is not acceptable to you.

The rebuild runs **Mondays at 05:00 UTC**, uncached so that it actually picks up
a rebuilt base layer. Every publish — scheduled or not — builds the image, pushes
it **by digest with no tag attached**, starts it and runs that image's smoke
test, and only then points the tags at it. So a tag never moves to an image that
failed to start, and the bytes that were tested are the bytes you pull rather
than a rebuild that ought to be equivalent.

### Attestations

Images carry max-mode [SLSA provenance](https://slsa.dev/) and an SBOM from
BuildKit:

```bash
docker buildx imagetools inspect ghcr.io/morzecrew/postgres:18.6
```

These are **unsigned**. They record what the build did and are evidence, not
proof — anyone with push access to this repository could produce them.

Each published index also carries a **signed** SLSA provenance statement: a
GitHub artifact attestation, signed through Sigstore for `publish.yaml` on
`main` ([Spec 0005](.telltale/specs/0005-each-promoted-index-carries-signed-build-provenance/design.md)).
A digest pushed any other way has none. Check the digest you are about to pin:

```bash
gh attestation verify oci://ghcr.io/morzecrew/xray@sha256:… \
  --owner morzecrew \
  --signer-workflow morzecrew/platform-images/.github/workflows/publish.yaml \
  --source-ref refs/heads/main
```

It covers the index digest, the one you pin, not the per-platform manifests.
It proves where the digest came from, not that the code was sound: anyone who
can merge to `main` changes what the workflow builds. Digests published before
it was added carry no signed statement, and cannot be given one afterwards.

Build arguments are recorded in max-mode provenance, so never pass a secret as
one.

### Post-quantum key exchange

Each TLS leg of each image is described in four words
([Spec 0006](.telltale/specs/0006-the-images-offer-hybrid-ml-kem-tls-and-ci-checks-it/design.md)):

- **supported**: the linked TLS library implements the hybrid group;
- **offered**: the image's default sends or accepts it;
- **negotiated**: a handshake in this repository's tests selected it;
- **required**: nothing else is accepted.

A leg nobody has tested is **unknown**, never inferred from a library
version. A proxy leg with nothing to make hybrid takes one of two more words
([Spec 0008](.telltale/specs/0008-proxy-key-exchanges-are-stated-and-three-are-tested/design.md)):

- **no key exchange (pre-shared key)**: session keys come from a secret both
  ends already hold, so there is no forward secrecy either;
- **classical**: a key exchange with no hybrid option at the pinned version.

No image requires hybrid key exchange by default. Each TLS server still
accepts a peer that offers only classical groups, and requiring hybrid is the
deployment's setting. Two xray protocols an operator turns on are the
exception: VLESS Encryption has no classical mode, and a REALITY server
authenticates only a client that shares X25519MLKEM768.

| Image | Leg | By default | Evidence |
|---|---|---|---|
| postgres, all three tags | server, once `ssl = on` | offers X25519MLKEM768, SecP384r1MLKEM1024 and SecP256r1MLKEM768, then X25519 and P-256 | negotiated in its smoke test |
| pgbouncer | client and server legs | offers X25519MLKEM768, and cannot require it | client leg negotiated in its smoke test |
| caddy | HTTPS | offers X25519MLKEM768, and refuses the other two hybrids | negotiated in its smoke test |
| acme-dns | HTTPS API and ACME client | offers all three hybrid groups | its build info; the build fails without them |
| mihomo | fetches, the REST API and its TLS, Hysteria2 and TUIC clients, all through its fork `metacubex/tls` | offers all three hybrid groups whatever `GODEBUG` says, and cannot require them. A REALITY proxy offers X25519MLKEM768 only with `support-x25519mlkem768: true`, which xray 26.x's REALITY server needs | a subscription fetch's key share in its smoke test |
| python-distroless, npm-builder, flyway | clients | offer X25519MLKEM768 | measured for Spec 0006, not tested in CI |
| valkey | TLS, which its environment contract does not expose | offers X25519MLKEM768 | measured for Spec 0006, not tested in CI |
| xray | VLESS Encryption | off unless configured, and has no classical mode: every full handshake runs ML-KEM-768 with X25519. A 0-RTT resumption reuses its key until the ticket expires | its smoke test runs the seed pair end to end |
| xray | TLS and QUIC inbounds | offer all three hybrid groups, and `curvePreferences` can require them | `xray tls ping` negotiates X25519MLKEM768 in its smoke test; QUIC measured for Spec 0008, not tested in CI |
| xray | TLS clients | offer X25519MLKEM768 with no fingerprint and with `chrome`, `firefox` and `safari`, not with `ios`, `edge` or `android` | `chrome` in its smoke test; the others measured for Spec 0008 |
| xray | REALITY | negotiates X25519MLKEM768 when its target does. Only a client that shares X25519MLKEM768 authenticates | negotiated against an OpenSSL 3.5 target in its smoke test |
| xray | Shadowsocks 2022, VMess | no key exchange (pre-shared key) | its source |
| xray | WireGuard | classical | its source |
| openflux | its tunnel, `EncryptionKeyFile` | no key exchange (pre-shared key), and no encryption at all without a key | its source |
| openflux | WebRTC carriers, DTLS 1.2 | classical | its source |
| openflux | HTTPS carriers | offer all three hybrid groups | its build info; the services are third parties, so not tested |
| openvpn | control channel, and the data channel's keys derived from it | offers X25519MLKEM768, and `tls-groups` can require it. A static-key config (`secret`), deprecated in 2.6, has no TLS: no key exchange (pre-shared key) | negotiated in its smoke test; the static key measured for Spec 0008, not tested in CI |
| caddy-acmedns, caddy-l4, geoip, proxy-warm, rustfs, uv-builder | their TLS listeners and transports | unknown | not tested |

Every bake run uploads one report per target and runner, as the artifact
`crypto-capabilities-<target>-<runner>`. It names each Go binary's TLS
defaults as its build info records them, the OpenSSL and LibreSSL versions
each binary carries, which binaries link libssl or libcrypto, the Rust TLS
crates and the JDK. A Go binary whose default turns X25519MLKEM768 off fails
its leg, unless
[`.github/scripts/crypto-exceptions.json`](.github/scripts/crypto-exceptions.json)
names it with a reason and a review date that has not passed. A version string
is not proof that a binary links that library, and neither is proof of what a
handshake negotiates.

`publish.yaml` runs the same census on each digest it pushes, before
promotion: after the smoke test on linux, and on xray's darwin/arm64 and windows/amd64 files
before the Mac or Windows runs them. There an exception past its review date warns
instead of failing. Each promoted index then carries a second signed
statement ([Spec 0007](.telltale/specs/0007-each-promoted-index-carries-a-signed-tls-census/design.md)): one report per
platform, xray's darwin/arm64 and windows/amd64 included, each tied to its platform manifest by
the config digest. Check it, and read the Go defaults it records:

```bash
gh attestation verify oci://ghcr.io/morzecrew/xray@sha256:… \
  --owner morzecrew \
  --signer-workflow morzecrew/platform-images/.github/workflows/publish.yaml \
  --source-ref refs/heads/main \
  --predicate-type https://github.com/morzecrew/platform-images/crypto-statement/v1 \
  --format json >verified.json &&
  jq '.[0].verificationResult.statement.predicate.platforms[] | {platform, go: .report.go}' verified.json
```

The `&&` keeps a failed verification failing. The statement records what the
census read in each platform's files, not what a protocol negotiates on the
wire: the smoke tests show that, and they gate promotion, but they are not
signed. Its signature is Sigstore's, which is classical. Indexes promoted
before it was added carry none. The tags move before the statement is
signed, so if that job fails, the promoted index has no statement until the
failed job is re-run, which works for the seven days the run keeps its
reports.

Hybrid key exchange protects the session keys against an attacker who records
traffic now and breaks the classical exchange later. It is not post-quantum
authentication: the certificates and the handshake signatures are classical,
so a peer's identity has no such protection. Nothing here should be read as
quantum-safe.

## License

[MIT](./LICENSE) © Morze Technologies
