# Spec 0006 — the images offer hybrid ML-KEM TLS, and CI checks it

- **Status:** ✅ Complete
- **Scope:** design; change feat(images). Moved from torve's `S-0006`.
- **Related:** depends on Spec 0001; informed by Spec 0005

---

## 1. Summary

This document covers the images' post-quantum key exchange: each image that terminates or originates TLS offers the hybrid group X25519MLKEM768 by default and keeps classical groups as a fallback, and CI records what each built binary's TLS stack is.

Three images ship with hybrid off and are fixed: postgres, whose `ssl_groups` default names only classical groups; acme-dns, whose upstream `go.mod` turns hybrid off in a binary we build with Go 1.27.4; and mihomo, whose upstream binary turns it off and is fixed by the image's `GODEBUG`. bake.yaml gains a static census of every image leg. It writes one JSON report per target and runner, and it fails a leg whose Go binary has hybrid switched off without a dated exception. caddy and pgbouncer get handshake assertions in their smoke tests, and the READMEs state what is offered, what is refused and what cannot be required.

It offers hybrid key exchange. It never requires it, never authenticates with PQ signatures and never calls an image quantum-safe.

## 2. Motivation

The Morze cryptographic resilience program (proposals P1 and P2, 2026-12-04) asks this repository for a measured runtime baseline before any policy: which binary carries which TLS stack, and what each actually negotiates. Its own source table was written without running the images, and two of its claims were wrong when measured.

Measured at ea3ceef. The census read every ELF of all 19 published tags on linux/amd64 and linux/arm64. The handshakes ran on linux/amd64, in a throwaway internal Docker network, with OpenSSL 3.5.9 `s_client`/`s_server` from uv-builder as the independent peer:

- **postgres refuses hybrid.** Postgres 18 defaults `ssl_groups` to `X25519:prime256v1` (`postgres --describe-config`). The image links OpenSSL 3.5.9, but a client offering only X25519MLKEM768 gets `handshake failure`, and OpenSSL's default client is given X25519. With `ssl_groups = 'X25519MLKEM768:SecP384r1MLKEM1024:SecP256r1MLKEM768/X25519:prime256v1'`, each hybrid group is negotiated when a client offers it, and X25519-only and P-256-only clients still connect. The `/` matters: with the five groups in one list, a client that lists X25519MLKEM768 but sends a key share only for X25519 was given X25519. With the hybrids in their own first tuple, the server answered that client with a HelloRetryRequest and negotiated X25519MLKEM768. OpenSSL 3.5's own default list has the same shape.
- **acme-dns builds with hybrid off.** We build it with Go 1.27.4, but `go version -m` shows `DefaultGODEBUG=...tlsmlkem=0,tlssecpmlkem=0,tlssha1=1...`. Upstream's `go.mod` declares an old `go` line, and Go keeps that release's defaults for its main module. Its HTTPS API and its ACME client therefore offer only classical groups.
- **pgbouncer negotiates hybrid but cannot require it.** With the defaults, its client leg negotiated X25519MLKEM768, and its server leg reached a hybrid-only Postgres with `verify-full`. Setting `client_tls_ecdhcurve = X25519MLKEM768` stops 1.26.1 at startup with `invalid client_tls_ecdhecurve`.
- **Caddy offers X25519MLKEM768 only.** Caddy 2.11.9 is built with Go 1.27.4 and no TLS GODEBUG override. A client offering only SecP256r1MLKEM768 or only SecP384r1MLKEM1024 is refused, because Caddy sets its own curve list. Valkey refuses the same two groups: it leaves OpenSSL 3.5's default list in place, and that list holds no other hybrid.
- **The clients already offer hybrid.** python-distroless 3.15.2 (`ssl.OPENSSL_VERSION` 3.5.9, `SSLContext.set_groups`/`get_groups` present, `SSLSocket.group()` reporting `X25519MLKEM768`), npm-builder's node 24.23.0 (OpenSSL 3.5.9), libpq, and flyway's Temurin 25.0.5 with pgJDBC each reached the hybrid-only peer with their defaults. The JDK's handshake debug lists `X25519MLKEM768` first in its key share. The proposal had assumed flyway needed JDK 27.

None of this is visible in CI today. A base-image or toolchain bump could silently drop a binary back to classical-only, and nothing would say so.

## 3. Current state

- `docker-bake.hcl`'s `_attested` gives every image max-mode provenance and an SBOM (Spec 0001 row 5), and `publish.yaml` adds a signed GitHub attestation on each promoted index (Spec 0005). Neither names a TLS stack, a Go `DefaultGODEBUG` or a negotiated group.
- `.github/workflows/bake.yaml` builds each affected target on `ubuntu-24.04` and `ubuntu-24.04-arm`, loads its OCI export into Podman under its first tag and runs `images/<t>/smoke.sh`. No step reads the image's filesystem.
- `images/postgres/rootfs/postgresql.conf` is baked as `/etc/postgresql.conf` and sets no `ssl*` key. `allowlist.conf` lists no `ssl*` key either, so a deployment turns TLS on with a mounted fragment or `-c`. The README says nothing about TLS.
- `images/mihomo/Dockerfile` copies upstream's `/mihomo` binary unchanged, and its runtime stage sets `ENV GODEBUG=multipathtcp=0`.
- `images/acme-dns/Dockerfile` builds upstream at a pinned commit with `go build -trimpath` and sets `ENV GODEBUG=multipathtcp=0` in the runtime stage. Its build stage has `go` available.
- `images/pgbouncer/smoke.sh` pools a `postgres:18` sidecar and configures no TLS. `allowlist.conf` already admits `client_tls_*` and `server_tls_*`.
- `images/caddy/smoke.sh` runs plain HTTP. The image has no OpenSSL CLI and no curl, only busybox `ssl_client`.
- Static census facts at ea3ceef, the same on both architectures: OpenSSL 3.5.9 in every Alpine and Debian image, except 3.5.8 in pgbouncer (edoburu base). Go 1.27.4 with no TLS override in caddy, caddy-acmedns, caddy-l4, xray, proxy-warm, openflux and both entrypoints. Two exceptions: mihomo's upstream binary is Go 1.26.11 with `tlsmlkem=0,tlssecpmlkem=0,tls10server=1,tls3des=1,tlsrsakex=1,tlssha1=1`, and `gosu` in the three postgres targets is Go 1.24.6 with `tlsmlkem=0`. rustfs and uv use rustls 0.23.46 with aws-lc-rs. Python's `_ssl` links the image's `libssl.so.3` on both architectures.

## 4. Goals / Non-goals

**Goals**

- Every server this repository configures (postgres, acme-dns) offers X25519MLKEM768 by default, and still accepts a client that offers only classical groups. mihomo's standard-library TLS offers it too.
- Each bake leg writes one JSON report per target and runner, naming each binary's TLS stack as read from the image.
- A Go binary whose default turns X25519MLKEM768 off fails its bake leg, unless an exception names it, says why, and has not passed its review date.
- caddy's and pgbouncer's smoke tests fail if their defaults stop negotiating X25519MLKEM768.
- The READMEs say what each image offers, what it refuses and what it cannot require.

**Non-goals**

- Requiring hybrid. A hybrid-only group list breaks every classical client, and only the deployment knows when its clients are ready. Strictness belongs to the deployment's configuration, never to an image default or a tag.
- PQ authentication: ML-DSA certificates, PQ handshake signatures or PQ release signing. A hybrid handshake with a classical certificate protects confidentiality, not identity, and the READMEs say so.
- A global OpenSSL configuration (`openssl.cnf` `Groups`) to widen valkey's or pgbouncer's group list. It would change every OpenSSL user in the image, including `apk` and `psql`.
- Rebuilding mihomo's upstream binary, raising its defaults upstream, or patching Caddy, pgbouncer or Valkey to expose more groups.
- FIPS validation. Linking an implementation of FIPS 203 is not module validation.

## 5. Design

### 5.1 scope

| Phase | Owns | Settles |
|---|---|---|
| 1 | `images/postgres/` | row 2, row 3 |
| 2 | `images/acme-dns/` | row 4 |
| 3 | `.github/scripts/crypto-census.py`, its test and exceptions, `.github/workflows/bake.yaml`, `/README.md` | row 1, row 5, row 6, row 7 |
| 4 | `images/caddy/` | row 8 |
| 5 | `images/pgbouncer/` | row 9 |
| 6 | `images/mihomo/` | row 10 |

The phases share no file. Phase 3 waits on phase 2: a change to `bake.yaml` makes the planner build every target, and until acme-dns is built with hybrid on, the census fails its legs. No other phase waits on another. `bake-smoke` judges phases 1, 2, 4, 5 and 6 by building the touched target and running its smoke test. Phase 3's census reads every target only in the pull request's own bake run, so its acceptance is its fixture test.

### 5.2 what-offered-means

The README vocabulary separates four states for each protocol leg, as the proposal asks:

- **supported**: the linked library implements the group.
- **offered**: the image's default sends or accepts it.
- **negotiated**: a handshake in a test selected it.
- **required**: nothing else is accepted.

This document moves postgres, acme-dns and mihomo's standard-library TLS to *offered*, and asserts *negotiated* for postgres, caddy and pgbouncer in their smoke tests. No image is *required*. A leg nobody tested stays *unknown* in the README, never assumed from a library version.

### 5.3 postgres

`postgresql.conf` gains, beside the other baked defaults:

```ini
# Spec 0006 row 2: hybrid ML-KEM groups in their own first tuple, classical after the '/'. Inert until ssl = on.
ssl_groups = 'X25519MLKEM768:SecP384r1MLKEM1024:SecP256r1MLKEM768/X25519:prime256v1'
```

OpenSSL reads `/` as a tuple boundary (`SSL_CTX_set1_groups_list`). Within a tuple, the server prefers a group the client already sent a key share for. Across tuples, it prefers the earlier tuple even at the cost of a HelloRetryRequest. A client that lists any hybrid group therefore gets one: in one round trip if it sent that group's share, which OpenSSL, Go and the JDK do by default, and in two otherwise. A client that lists no hybrid group gets X25519 or P-256 with no retry.

The key stays out of `allowlist.conf`, as `ssl` itself does: a deployment that turns TLS on already writes a fragment, and can name its own `ssl_groups` there.

The smoke test turns TLS on in a container of its own, as its other sections each run one. It writes a throwaway self-signed key and certificate with the image's own `openssl`, sets `ssl_cert_file`, `ssl_key_file` and `ssl` through `ALTER SYSTEM`, and reloads, since all three are `sighup` keys. It then runs `openssl s_client -starttls postgres -tls1_3` in the container three times. With `-groups X25519MLKEM768`, it must print `Negotiated TLS1.3 group: X25519MLKEM768`. With `-groups X25519:X25519MLKEM768`, which sends only an X25519 key share, it must also print `Negotiated TLS1.3 group: X25519MLKEM768`; that case fails if the `/` is lost. With `-groups X25519`, it must complete a handshake. Then it removes the container.

### 5.4 acme-dns

In the build stage, after the patches and before `go build`:

```sh
go mod edit -godebug=tlsmlkem=1 -godebug=tlssecpmlkem=1 -godebug=tlssha1=0
```

and after it:

```sh
! go version -m /out/acme-dns | grep -E 'DefaultGODEBUG=.*(tlsmlkem=0|tlssecpmlkem=0|tlssha1=1)'
```

A `godebug` block in the main module's `go.mod` overrides the defaults its `go` line implies (Go 1.23+). Measured with Go 1.27.4 on a module declaring `go 1.22`: `DefaultGODEBUG` changed from `tlsmlkem=0,tlssecpmlkem=0` to `tlsmlkem=1,tlssecpmlkem=1`. It lives in the binary, unlike the runtime `ENV GODEBUG`, which an operator's own `GODEBUG` replaces wholesale. The second line fails the build if a future upstream `go.mod` defeats the first. `tlssha1=0` goes in the same edit (Q-2): upstream's old `go` line also allows SHA-1 signatures in TLS 1.2 handshakes, which Go has refused by default since 1.25 (RFC 9155). acme-dns's peers are Let's Encrypt and current ACME clients, and none of them needs SHA-1.

### 5.5 mihomo

mihomo's binary is copied from upstream's image, so its build info keeps upstream's defaults: `tlsmlkem=0,tlssecpmlkem=0`. The runtime stage's existing line becomes:

```dockerfile
ENV GODEBUG=multipathtcp=0,tlsmlkem=1,tlssecpmlkem=1
```

A runtime `GODEBUG` overrides a binary's defaults key by key, so mihomo's standard-library TLS offers the three hybrid groups. That covers its subscription and rule-provider fetches, DoH and the other HTTPS clients it builds on `crypto/tls`. Its proxy protocols run on their own TLS forks and key exchanges, and keep them. The legacy keys upstream turns on (`tls10server`, `tls3des`, `tlsrsakex`, `tlssha1`) stay as they are: Q-1 decided hybrid only, and changing them could break a peer this repository has not tested.

An operator who sets their own `GODEBUG` replaces the whole variable and loses all three keys, and the README says so. The census reads build info, not the environment, so mihomo keeps its row 6 exception, whose reason names this row. The smoke test asserts the image's `Config.Env` carries the three keys.

### 5.6 census

`.github/scripts/crypto-census.py ROOTFS --target T --platform P --out FILE [--exceptions FILE]` is Python standard library only, so it runs on both runner images with no toolchain. It walks the rootfs and skips symlinks. It reads every file that starts with the ELF magic, and runs nothing it finds.

```json
{
  "schema": "morze.crypto-capability.v1",
  "target": "acme-dns",
  "platform": "linux/arm64",
  "source_commit": "<GITHUB_SHA>",
  "image_id": "<podman image id>",
  "go": [{"path": "/usr/local/bin/acme-dns", "go": "go1.27.4",
          "main": "github.com/joohoi/acme-dns", "tls_godebug": {"tlsmlkem": "1", "tlssecpmlkem": "1"},
          "hybrid_kex_default": "on", "secp_hybrids_default": "on"}],
  "tls_libraries": [{"path": "/usr/lib/libcrypto.so.3", "banner": "OpenSSL 3.5.9"}],
  "ssl_linkers": ["/usr/sbin/openvpn"],
  "rust_tls_crates": {"/usr/bin/rustfs": ["rustls-0.23.46", "aws-lc-rs-1.19.0"]},
  "java": {"JAVA_VERSION": "25.0.5", "IMPLEMENTOR": "Eclipse Adoptium"},
  "policy": {"violations": [], "exceptions_applied": []}
}
```

The script finds Go binaries by parsing build info itself, as `debug/buildinfo` lays it out. The blob starts at a 16-byte-aligned offset with a 32-byte header:
- bytes 0–13: the magic `\xff Go buildinf:`;
- byte 14: the pointer size;
- byte 15: the flags;
- bytes 16–31: two pointers, used only by the pre-1.18 format.

When `flags & 0x02` is `0x02`, the inline format every Go 1.18+ binary writes, two varint-length-prefixed strings follow from offset 32: the version, then the module info, which `go version -m` prints. A magic at an unaligned offset, a header shorter than 32 bytes, the pointer format or a string running past the end of the file leaves the binary's facts `unknown`.

Go enables X25519MLKEM768 by default unless `tlsmlkem=0`, and SecP256r1MLKEM768 and SecP384r1MLKEM1024 unless `tlsmlkem=0` or `tlssecpmlkem=0` (`crypto/tls.defaultCurveEnabled`). The report keeps the two apart:
- `hybrid_kex_default`, the baseline group row 1 names, is `off` when `DefaultGODEBUG` has `tlsmlkem=0`;
- `secp_hybrids_default` is `off` when it has either key;
- both are `on` otherwise, and `unknown` when the build info cannot be read.

row 6's rule reads only the first. acme-dns's build (row 4) and mihomo's environment (row 10) turn on all three groups, which is a stronger requirement each states for itself.

OpenSSL and LibreSSL are named by their `OPENSSL_VERSION_TEXT` banner, and Rust crates by the registry paths their panic strings carry. The script records no verdict about quantum safety. `policy` holds only row 6's rule.

In bake.yaml, a step after the Podman load and before the smoke test does three things: `podman create` the target's first tag, `podman export` it into `${RUNNER_TEMP}`, and run the census. It uploads the JSON with `actions/upload-artifact`, pinned by SHA as the workflow's other actions are, under the name `crypto-capabilities-<target>-<runner>`. Because the census runs before the smoke step, a policy violation fails the leg before the smoke test starts. The report describes the image the smoke test then runs, as built in this job. It is bound to that image's ID, not to a pushed digest.

## 6. Tests

- `.github/scripts/test-crypto-census.sh` builds a fixture rootfs from synthetic files and checks the census against it. Each Go fixture is an ELF-magic file whose build-info blob is laid out as `debug/buildinfo` reads it: aligned magic, pointer size at 14, flags `0x02` at 15, and varint strings from 32. There are four of them: `tlsmlkem=0`, `tlssecpmlkem=0` alone, neither key, and a blob truncated inside its module string. Beside them sit a file holding the magic only at an unaligned offset, a file carrying an OpenSSL banner, a file carrying a rustls registry path and a JDK `release` file. The test asserts the JSON fields and the exit codes. `tlssecpmlkem=0` alone gives `hybrid_kex_default: on`, `secp_hybrids_default: off` and no violation. `tlsmlkem=0` gives a violation, unless an exception names the binary and its date has not passed. The truncated blob and the unaligned magic give `unknown`, never `on`. It runs in bake.yaml's plan job beside the other script tests.
- postgres's smoke test asserts a hybrid-only and a classical-only handshake against the image's default `ssl_groups`.
- acme-dns's build fails on a binary whose `DefaultGODEBUG` turns hybrid off, so `bake-smoke`'s build is its test.
- caddy's and pgbouncer's smoke tests assert a hybrid-only handshake against their defaults.
- mihomo's smoke test asserts the image's `GODEBUG` carries `multipathtcp=0`, `tlsmlkem=1` and `tlssecpmlkem=1`. No test drives a handshake from mihomo's standard-library clients.
- Not tested here, and stated as such in the READMEs: arm64 handshakes outside CI, OpenVPN's control channel, xray's and mihomo's proxy protocols, rustfs's TLS listener, uv's registry transport and valkey's TLS listener. Valkey's env contract does not expose TLS.

## 7. Docs

- `/README.md` gains a short "Post-quantum key exchange" section. It gives the four words of `what-offered-means`, a table of what each image offers by default as of this document, where the census artifact is, and why hybrid key exchange with a classical certificate is not PQ authentication.
- postgres's README documents `ssl_groups` and how to make it hybrid-only.
- acme-dns's README names the `go.mod` edit and why it is there.
- mihomo's README states which of its TLS the `GODEBUG` reaches, and that an operator's own `GODEBUG` must keep the three keys.
- caddy's README states the one hybrid group Caddy offers.
- pgbouncer's README states that hybrid is negotiated on both legs and cannot be required.

## 8. Out of scope

- **Binding the report to the promoted digest, and signing it.** The report describes the image bake.yaml built, not the digest publish.yaml pushes. Binding it to the index digest and attesting it belongs beside Spec 0005's attestation. A PQ signature on it waits for Morzer's release trust (the program's M2). Either would change once that trust exists.
- **A shared handshake harness** (P2's `shared/test/crypto/`): an ephemeral CA, hybrid-only and classical-only peers and the full acceptance matrix. Two smoke tests and a census are enough to catch a regression today. The harness is worth building when a second protocol, such as OpenVPN or rustfs, needs per-leg evidence.
- **Proxy protocols.** xray's REALITY and VLESS, mihomo's outbounds and openflux's DTLS use their own key exchanges. A Go version says nothing about them, and they need protocol-specific tests.
- **Widening Caddy's, valkey's or pgbouncer's groups.** The only routes are upstream changes or a global OpenSSL config, which `non_goals` refuses.

## 9. Risks

- Hybrid key shares make the ClientHello about 1.2 KB larger and the ServerHello about 1.1 KB larger. A middlebox that drops large handshakes would break postgres connections that worked before. OpenSSL clients already send the hybrid share by default, so the size risk is already live for them, and the server side adds only the ServerHello.
- A deployment that already sets `ssl_groups` keeps its own value, because a fragment or `-c` overrides the baked default. Nothing changes for it, and the README says so.
- The census reads strings, so a binary that carries an OpenSSL banner without linking it, such as node's bundled copy, is reported by banner and by its `NEEDED` list separately, and the reader must not merge the two.
- Someone reads "offers hybrid" as "quantum-safe". The README's four words, and its sentence on authentication, are there to stop that.
- An exception becomes permanent. Each exception carries a review date, and a date in the past fails the leg.

## 10. Alternatives

- Set `ENV GODEBUG=tlsmlkem=1,tlssecpmlkem=1` in acme-dns's runtime stage, beside `multipathtcp=0`. Rejected because An operator who sets their own `GODEBUG` replaces the whole variable and silently loses hybrid, and the census cannot see an environment variable. The `go.mod` edit lives in the binary's build info.
- `postgres`'s `ssl_groups` set to `X25519MLKEM768:X25519:prime256v1`, the one hybrid group OpenSSL's own defaults carry. Rejected because Accepting SecP384r1MLKEM1024 and SecP256r1MLKEM768 costs a classical client nothing, because the server only chooses among the groups the client offers. Measured, a client preferring SecP384r1MLKEM1024 got it, and X25519 and P-256 clients still connected.
- Find Go binaries and read their build info with `go version -m` on the runner. Rejected because It needs a Go toolchain on both runner images, or a setup step in every leg. Every binary here is Go 1.18 or later, and parsing the inline build-info format takes about twenty lines of standard-library Python.
- Add the census to each image's smoke test. Rejected because The census reads the filesystem, which is the same operation for every image. Running it once in the workflow covers every target, including ones whose smoke test nobody touches.

## 11. Questions torve left open

- **Q-1.** mihomo's upstream binary turns hybrid off and turns legacy TLS on (tls10server, 3des, rsakex, sha1). Should its image set `GODEBUG=tlsmlkem=1,tlssecpmlkem=1`, should the gap be raised upstream, or should the exception just stand with a review date? The owner decides; phase 3 lands with the exception.
- **Q-2.** acme-dns also carries `tlssha1=1`, which allows SHA-1 signatures in TLS 1.2 handshakes. Should the same `go mod edit` clear it? It is classical hardening, outside this document's scope, and the owner decides.

## 12. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

Each row's rationale, as torve recorded it:

- **Row 1.** A hybrid-only default breaks every client that is not ready, and only the deployment knows when its clients are. A label that says "PQ" invites the reading that authentication and every protocol leg are covered too, and they are not.
- **Row 2.** Postgres 18's own default, `X25519:prime256v1`, refuses a hybrid-only client even though the image links OpenSSL 3.5.9. Measured with the list above, every hybrid group was negotiated when offered, and X25519-only and P-256-only clients still connected. A client that listed X25519MLKEM768 but sent only an X25519 share got X25519MLKEM768 after one retry. With all five groups in one tuple, it got X25519. OpenSSL 3.5's own default list puts its hybrid group in a first tuple the same way. Cites row 1.
- **Row 3.** A config value proves nothing about negotiation. The handshake is the evidence, and the image already carries an OpenSSL 3.5 CLI to make it. Cites row 2, Spec 0001 row 11.
- **Row 4.** Upstream's old `go` line keeps Go's pre-1.24 TLS defaults for its main module, so a Go 1.27.4 build shipped with hybrid off. A `godebug` block in go.mod is written into the binary's build info, where an operator's own `GODEBUG` cannot silently drop it. Measured: with the block, a `go 1.22` module built with Go 1.27.4 carries `tlsmlkem=1,tlssecpmlkem=1`. SHA-1 went in the same edit (Q-2): no ACME server or client acme-dns talks to needs it (RFC 9155). Cites row 1.
- **Row 5.** The proposal asks for a measured inventory, keyed to what was built, before any policy. A reader that needs no toolchain runs on both runner images unchanged. Parsing Go's inline build info is about twenty lines. Cites row 1.
- **Row 6.** acme-dns shipped with hybrid off for as long as it has been built, and nothing noticed. An exception list without dates becomes a place gaps go to stay. Cites row 5.
- **Row 7.** The image the smoke test runs is the one to describe (Spec 0001 row 9: each architecture on its own native runner). Binding to the promoted digest belongs with Spec 0005's attestation, once there is trust to sign it with. Cites row 5, row 6, Spec 0001 row 9, Spec 0005.
- **Row 8.** Caddy sets its own curve list, so a Go version alone does not show what it offers. The image has no OpenSSL CLI, and a probe image the suite already pulls adds no new dependency. Cites row 1, Spec 0001 row 11.
- **Row 9.** Measured: hybrid was negotiated with the defaults on both legs, and naming the group is a fatal configuration error. A configuration that cannot be expressed must be documented, or it gets assumed. Cites row 1, Spec 0001 row 11.
- **Row 10.** Measured on 2026-12-05: with the image's `tlsmlkem=1`, with `multipathtcp=0` alone and with `tlsmlkem=0`, a subscription fetch's ClientHello offered the same three hybrid groups and an X25519MLKEM768 key share. In mihomo's tree only `transport/vless/vision/vision.go` imports `crypto/tls`, for a type switch, and `metacubex/tls` v0.1.9's `curvePreferences` reads no `GODEBUG`. The keys the first text set were inert. The owner settled Q-1 by leaving the binary upstream's, and that stands. Cites row 1, row 6.

This spec was moved from torve's `.torve/specs/S-0006/` at commit 8b4bc48. Each row's amendment history stays in git there.
