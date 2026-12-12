# syntax=docker/dockerfile:1.29

# acme-dns (acme-dns/acme-dns, MIT): a DNS server with an HTTP API that answers
# ACME DNS-01 checks for the names delegated to it. Built here from the source
# of a release tag, plus patches/, because the latest release, v2.0.2, never
# renews its own API certificate while it runs, and the fix is on upstream's
# default branch alone (README.md). Upstream's image clones that branch, not
# the tag, so its tags name no fixed source either.
#
# Alpine, not distroless, and root, as upstream's image is: a bundle runs its
# health check and its register task with the image's sh, nslookup and wget,
# and binds 53 and 443 with NET_BIND_SERVICE under no-new-privileges, which a
# file capability would not survive. Its data volumes are root's already.

# renovate: datasource=github-releases depName=acme-dns/acme-dns extractVersion=^v(?<version>\d+\.\d+\.\d+)$
ARG ACME_DNS_VERSION=2.0.2
# The commit the tag names, here and in docker-bake.hcl, so a tag that moves is
# refused. By hand: `git ls-remote <repo> 'refs/tags/v<version>*'`, the ^{}
# line's commit for an annotated tag, else the tag's own line.
ARG ACME_DNS_COMMIT=4e5a69e5fb742dde4f755b7f56aee2aea76e19bf
# renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
ARG GO_VERSION=1.27.5
# renovate: datasource=docker depName=alpine versioning=docker
ARG ALPINE_VERSION=3.22

FROM golang:${GO_VERSION}-alpine AS build
ARG ACME_DNS_VERSION
ARG ACME_DNS_COMMIT

ADD --checksum=${ACME_DNS_COMMIT} https://github.com/acme-dns/acme-dns.git#v${ACME_DNS_VERSION} /src
WORKDIR /src
# Changes no release carries yet, each named in README.md; this step goes with
# the last of them. The tests of the package they touch run here, so an image
# whose patch breaks them is not built.
RUN --mount=type=bind,source=patches,target=/patches \
    apk add --no-cache patch >/dev/null \
    && for p in /patches/*.patch; do patch -p1 --no-backup-if-mismatch <"${p}" || exit 1; done
# Spec 0006 row 4: upstream's go.mod declares an old `go` line, and Go keeps that
# release's TLS defaults for its main module: hybrid ML-KEM key exchange off,
# SHA-1 TLS 1.2 handshake signatures allowed. A godebug block in go.mod is
# written into the binary's build info as its defaults. An operator's own
# GODEBUG replaces the runtime ENV below wholesale, but keeps these unless it
# names their keys.
RUN go mod edit -godebug=tlsmlkem=1 -godebug=tlssecpmlkem=1 -godebug=tlssha1=0
RUN CGO_ENABLED=0 go test ./pkg/api/ \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -buildid=" -o /out/acme-dns . \
    && mkdir -p /out/doc && cp LICENSE /out/doc/
# Refuse a binary the edit above did not reach: a future go.mod that defeats
# it fails here instead of shipping classical-only key exchange.
RUN go version -m /out/acme-dns >/tmp/buildinfo \
    && grep -q 'DefaultGODEBUG=.*tlsmlkem=1' /tmp/buildinfo \
    && ! grep -E 'DefaultGODEBUG=.*(tlsmlkem=0|tlssecpmlkem=0|tlssha1=1)' /tmp/buildinfo

FROM alpine:${ALPINE_VERSION}

# No Multipath TCP on 53/tcp and 443: Go 1.24+ listens with it by default, and
# on a kernel without the October 2026 fix an IPv4 MPTCP listener can be taken
# over remotely.
ENV GODEBUG=multipathtcp=0

# The CA bundle, for its ACME client and a health check's wget over HTTPS.
RUN apk add --no-cache ca-certificates \
    && mkdir -p /etc/acme-dns /var/lib/acme-dns
COPY --from=build /out/acme-dns /usr/local/bin/acme-dns
COPY --from=build /out/doc/ /usr/local/share/doc/acme-dns/

VOLUME ["/var/lib/acme-dns"]
EXPOSE 53/udp 53/tcp 443/tcp
# Reads /etc/acme-dns/config.cfg unless -c names another.
ENTRYPOINT ["/usr/local/bin/acme-dns"]
