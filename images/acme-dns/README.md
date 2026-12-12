# acme-dns

[acme-dns](https://github.com/acme-dns/acme-dns): a small DNS server with an HTTP API that answers
ACME DNS-01 checks. A host delegates one zone to it by an NS record. Each registration then gets a name in
that zone whose TXT value the API sets. A certificate's `_acme-challenge` CNAME points at that name, so a
machine can take a wildcard certificate without holding the DNS host's credentials.

Built from the source of a release tag, pinned by its commit, plus [`patches/`](patches). v2.0.2, the
latest release, never renews its own API certificate while it runs: every renewal check fails with
`config returned for certificate [...] has nil cache`, until a restart renews it at start-up. The fix is
on upstream's default branch alone. Upstream's image is no stable alternative either, because it builds
whatever that branch holds, not the tag.

| | |
| --- | --- |
| Image | `ghcr.io/morzecrew/acme-dns:<acme-dns version>` |
| Base | `alpine:<release>`, which floats within the release, so the weekly rebuild keeps musl and the CA bundle current |
| Source | `acme-dns/acme-dns` at tag `v<version>`, refused if the tag no longer names `ACME_DNS_COMMIT`, plus [`patches/`](patches) |
| Runs as | root, as upstream's image does, so that it binds 53 and 443 with `NET_BIND_SERVICE` alone under `no-new-privileges`, where a file capability does not survive. A volume upstream's image left root's stays usable |
| Capability | `NET_BIND_SERVICE`, for 53 and 443; drop every other one |
| Configuration | `/etc/acme-dns/config.cfg`, read when no `-c` is given; mount it read-only |
| State | `/var/lib/acme-dns`, a volume, for the registrations' database and the API's certificate: point the config's `[database] connection` and `[api] acme_cache_dir` under it, or they go with the container |
| Tools | `sh`, `nslookup` and `wget` (busybox), and the CA bundle, for a health check and a register task run in the image |
| Entrypoint | the `acme-dns` binary itself, so arguments are its flags |
| Licence | MIT, as acme-dns. Its `LICENSE` is in `/usr/local/share/doc/acme-dns` |

## Usage

A drop-in for upstream's image: the same configuration file, paths and ports.

```sh
docker run -d --read-only --tmpfs /tmp --cap-drop ALL --cap-add NET_BIND_SERVICE \
  --security-opt no-new-privileges \
  -v /etc/acme-dns/config.cfg:/etc/acme-dns/config.cfg:ro -v acme-dns:/var/lib/acme-dns \
  -p 53:53/udp -p 53:53/tcp -p 443:443 \
  ghcr.io/morzecrew/acme-dns:2.0.2
```

A health check from inside the container, with the API under its certificate:

```sh
nslookup -type=soa auth.example.org 127.0.0.1 && wget -q -O /dev/null https://auth.example.org/health
```

## Patches

Changes that no release carries yet, applied in the order of their names. Each is dropped once a release
carries it.

| Patch | What | From |
| --- | --- | --- |
| [`01-certmagic-new-default.patch`](patches/01-certmagic-new-default.patch) | The API's certificate is managed through certmagic's default config and cache, so its renewal check finds the config it was issued under and renews it. Before, the check got a copy of the default config with no cache, refused it, and never renewed. | [acme-dns/acme-dns#410](https://github.com/acme-dns/acme-dns/pull/410) (merged on the default branch) |

### TLS defaults

Upstream's `go.mod` declares an old `go` line, and Go keeps that release's TLS defaults for the binary even
when a newer toolchain builds it. Built as upstream ships it, acme-dns's HTTPS API and its ACME client offer
no hybrid post-quantum key exchange (`tlsmlkem=0,tlssecpmlkem=0`), and its TLS 1.2 handshakes accept SHA-1
signatures (`tlssha1=1`). The build reverses all three before compiling (Spec 0006 row 4):

```sh
go mod edit -godebug=tlsmlkem=1 -godebug=tlssecpmlkem=1 -godebug=tlssha1=0
```

The setting is written into the binary's build info as its defaults. An operator's own `GODEBUG` replaces
the image's `multipathtcp=0` wholesale but keeps these unless it names them, and a runtime
`GODEBUG=tlsmlkem=0` still turns hybrid off, as it does for any Go program. Both ends then offer X25519MLKEM768, SecP256r1MLKEM768 and SecP384r1MLKEM1024, and still connect to
a peer that offers only classical groups. None of acme-dns's peers needs SHA-1: Let's Encrypt and current
ACME clients don't use it. After `go build`, the build reads the binary with `go version -m` and refuses
it if `DefaultGODEBUG` still turns hybrid off or allows SHA-1. A future upstream `go.mod` that defeats the
edit therefore fails the build rather than shipping. The certificate stays classical, so this protects the
session keys against a later quantum attack, not the server's identity.

## Environment

None of the image's own, and no passthrough: acme-dns reads its configuration file alone. The image sets
`GODEBUG=multipathtcp=0`, so its listeners take no Multipath TCP: Go 1.24+ listens with it by default, and on
a kernel without the October 2026 fix an IPv4 MPTCP listener can be taken over remotely.
