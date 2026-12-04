<!-- torve:managed images/acme-dns — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/acme-dns/`

### S-0006/D-4 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it) — implementation: none

`images/acme-dns/Dockerfile`'s build stage runs `go mod edit -godebug=tlsmlkem=1 -godebug=tlssecpmlkem=1 -godebug=tlssha1=0` before `go build`. The build fails if `go version -m` shows `tlsmlkem=0`, `tlssecpmlkem=0` or `tlssha1=1` in the binary's `DefaultGODEBUG`. `images/acme-dns/README.md` names the edit and why it is there.

- Paths: `images/acme-dns/Dockerfile` `images/acme-dns/README.md`
- Consequence: acme-dns's HTTPS API and ACME client offer the three hybrid groups Go 1.27 offers by default, and an upstream `go.mod` that defeats the edit fails the build instead of shipping. It also refuses SHA-1 signatures in TLS 1.2 handshakes, as Go has done by default since 1.25

<!-- /torve:managed -->
