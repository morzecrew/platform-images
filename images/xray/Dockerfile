# syntax=docker/dockerfile:1.29

# Stable releases only: upstream publishes its prereleases under the same
# version form, as image tags too, so the version comes from GitHub releases,
# where they are marked.
# renovate: datasource=github-releases depName=XTLS/Xray-core extractVersion=^v(?<version>.+)$
ARG XRAY_VERSION=26.11.9
# The image index digest of ghcr.io/xtls/xray-core:${XRAY_VERSION}. Upstream
# rebuilds a tag when a prerelease is promoted and on a manual dispatch, and
# each build fetches its geodata from `latest`; the digest is what makes a
# rebuild here ship the same geoip.dat and geosite.dat. Moved with the version
# by .github/workflows/follow-digest.yaml -- see docker-bake.hcl.
ARG XRAY_IMAGE_DIGEST=sha256:9812e382e229e9ed63fd179bf1a4e3fe244c12ff3ae4fd8128745d79c87575ab
# renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
ARG GO_VERSION=1.27.4

FROM ghcr.io/xtls/xray-core:${XRAY_VERSION}@${XRAY_IMAGE_DIGEST} AS upstream

# The entrypoint is Go, standard library only, because the runtime has no
# shell: resolving the config's file references in sh would need jq as well.
# Its generic half is shared/go, laid out where go.mod's replace expects it.
# Both halves' tests run here, so an image whose helper fails them is not
# built.
FROM golang:${GO_VERSION}-alpine AS entrypoint

WORKDIR /src/images/xray/entrypoint
COPY --from=shared go/ /src/shared/go/
COPY entrypoint/ ./
RUN CGO_ENABLED=0 go test ./... github.com/morzecrew/platform-images/shared/go/... \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -buildid=" -o /out/xray-entrypoint . \
    && mkdir -p /out/run/xray /out/run/gateway /out/var/lib/xray

# Upstream's own base, but not upstream's image: its two VOLUMEs and the
# placeholder configs under /usr/local/etc/xray, one of which sends the log to
# a file, cannot be removed from a FROM. The base floats, so the weekly rebuild
# brings its CA bundle and tzdata current; Xray and its geodata do not.
FROM gcr.io/distroless/static-debian13:nonroot

# No Multipath TCP on listeners: Go 1.24+ enables it by default, and on a
# kernel without the October 2026 fix an IPv4 MPTCP listener can be taken
# over remotely. Xray turns it off itself since 26.10.31; nothing else here does.
ENV GODEBUG=multipathtcp=0

COPY --from=upstream --chown=0:0 /usr/local/bin/xray /usr/local/bin/xray
COPY --from=upstream --chown=0:0 /usr/local/share/xray/ /usr/local/share/xray/
COPY --from=entrypoint /out/xray-entrypoint /usr/local/bin/xray-entrypoint
# Writable without a tmpfs. With a read-only root, mount one here.
COPY --from=entrypoint --chown=65532:65532 --chmod=0700 /out/run/xray /run/xray
# Where a gateway's agent writes its status (XRAY_GATEWAY_STATUS), for a
# tmpfs shared with the tasks that read it.
COPY --from=entrypoint --chown=65532:65532 --chmod=0755 /out/run/gateway /run/gateway
# Empty, for a volume to keep state in, such as XRAY_SUBSCRIPTION_CACHE: a
# new volume takes this directory's owner, so 65532 can write to it.
COPY --from=entrypoint --chown=65532:65532 --chmod=0700 /out/var/lib/xray /var/lib/xray

# The entrypoint applies the same defaults to a variable set empty.
# XRAY_HEALTHCHECK_PROXY is unset on purpose: the probe needs an inbound only
# the operator's config can declare.
ENV XRAY_SOURCE_DIR=/etc/xray \
    XRAY_RUNTIME_DIR=/run/xray \
    XRAY_HEALTHCHECK_URL=https://www.gstatic.com/generate_204 \
    XRAY_HEALTHCHECK_TIMEOUT=10s \
    XRAY_SUBSCRIPTION_INTERVAL=1h

USER 65532:65532

ENTRYPOINT ["/usr/local/bin/xray-entrypoint"]
CMD ["run"]
