# syntax=docker/dockerfile:1.29

# Stable releases only: upstream publishes its prereleases under the same
# version form, as image tags too, so the version comes from GitHub releases,
# where they are marked.
# renovate: datasource=github-releases depName=XTLS/Xray-core extractVersion=^v(?<version>.+)$
ARG XRAY_VERSION=26.12.22
# The commit the release tag names, here and in docker-bake.hcl, moved by hand
# with the version: the build refuses a tag that has moved. By hand:
# `git ls-remote https://github.com/XTLS/Xray-core.git 'refs/tags/v<version>*'`,
# the ^{} line's commit for an annotated tag, else the tag's own line.
ARG XRAY_COMMIT=cb0b20ee851d7fd68a903756b0c6ae3cd6486349
# The image index digest of ghcr.io/xtls/xray-core:${XRAY_VERSION}. Upstream
# rebuilds a tag when a prerelease is promoted and on a manual dispatch, and
# each build fetches its geodata from `latest`; the digest is what makes a
# rebuild here ship the same geoip.dat and geosite.dat. Moved with the version
# by .github/workflows/follow-digest.yaml -- see docker-bake.hcl.
ARG XRAY_IMAGE_DIGEST=sha256:79bff179bca033e4ffd65b44ff194561330e1514ebf55a9da44aadd6a195afb7
# renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
ARG GO_VERSION=1.27.5
# Wintun's prebuilt DLL for the windows payload, pinned by the sha256 of the
# zip wintun.net publishes it in, and moved by hand with the version.
ARG WINTUN_VERSION=0.14.1
ARG WINTUN_SHA256=07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51
# linux, or darwin or windows for the files a native service runs there
# (README.md, "On a Mac" and "On Windows"): the last stage is the one this
# names.
ARG TARGETOS

# The build stages run on the builder's own platform and cross-compile for
# the target's. A Linux image is built on a runner of its own platform, so
# for it the two are the same; upstream's image has no darwin manifest, and
# only its geodata is taken from it.
FROM --platform=$BUILDPLATFORM ghcr.io/xtls/xray-core:${XRAY_VERSION}@${XRAY_IMAGE_DIGEST} AS release

# The release's xray built from its tag's source as upstream builds its image
# (.github/docker/Dockerfile there: these flags, on the Go of the day), with
# patches/ applied to it and the modules it vendors. README.md says why.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS xray
ARG XRAY_VERSION
ARG XRAY_COMMIT
ARG TARGETOS
ARG TARGETARCH

# The digest must be the version's too, or the geodata is another release's:
# upstream's own binary says which release it is.
RUN --mount=type=bind,from=release,source=/usr/local/bin/xray,target=/release/xray \
    /release/xray version | grep -q "^Xray ${XRAY_VERSION} " \
    || { echo "XRAY_IMAGE_DIGEST is not ${XRAY_VERSION}'s (see docker-bake.hcl)" >&2; exit 1; }
ADD --checksum=${XRAY_COMMIT} https://github.com/XTLS/Xray-core.git#v${XRAY_VERSION} /src
WORKDIR /src
RUN --mount=type=bind,source=patches,target=/patches \
    apk add --no-cache patch >/dev/null \
    && go mod vendor \
    && for p in /patches/*.patch; do patch -p1 --no-backup-if-mismatch <"${p}" || exit 1; done \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o /out/xray -trimpath -buildvcs=false -gcflags="all=-l=4" -ldflags "-s -w -buildid=" ./main

# Upstream's release with that xray in place of its own; its geodata stays.
FROM release AS upstream
COPY --from=xray /out/xray /usr/local/bin/xray

# The entrypoint is Go, standard library only, because the runtime has no
# shell: resolving the config's file references in sh would need jq as well.
# Its generic half is shared/go, laid out where go.mod's replace expects it.
# Both halves' tests run here, so an image whose helper fails them is not
# built. They run on the builder, so a darwin build runs Linux's; CI runs
# darwin's on a Mac.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS entrypoint
ARG TARGETOS
ARG TARGETARCH

WORKDIR /src/images/xray/entrypoint
COPY --from=shared go/ /src/shared/go/
COPY entrypoint/ ./
RUN CGO_ENABLED=0 go test ./... github.com/morzecrew/platform-images/shared/go/... \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w -buildid=" -o /out/xray-entrypoint . \
    && mkdir -p /out/run/xray /out/run/gateway /out/var/lib/xray

# Upstream's own base, but not upstream's image: its two VOLUMEs and the
# placeholder configs under /usr/local/etc/xray, one of which sends the log to
# a file, cannot be removed from a FROM. The base floats, so the weekly rebuild
# brings its CA bundle and tzdata current; Xray and its geodata do not.
FROM gcr.io/distroless/static-debian13:nonroot AS linux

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

# The darwin manifest: the same three things at the same paths, and nothing
# else, for a native service to unpack and run as root (README.md, "On a
# Mac"). No user, ENV or entrypoint: the service sets its own.
FROM scratch AS darwin
COPY --from=upstream --chown=0:0 /usr/local/bin/xray /usr/local/bin/xray
COPY --from=upstream --chown=0:0 /usr/local/share/xray/ /usr/local/share/xray/
COPY --from=entrypoint --chown=0:0 /out/xray-entrypoint /usr/local/bin/xray-entrypoint

# Wintun's amd64 DLL and its licence, unmodified from the zip, which may be
# shipped only so: beside software that uses it through its API alone, as
# Xray's tun does.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS wintun
ARG WINTUN_VERSION
ARG WINTUN_SHA256
ADD --checksum=sha256:${WINTUN_SHA256} https://www.wintun.net/builds/wintun-${WINTUN_VERSION}.zip /wintun.zip
RUN mkdir /out \
    && unzip -p /wintun.zip wintun/bin/amd64/wintun.dll >/out/wintun.dll \
    && unzip -p /wintun.zip wintun/LICENSE.txt >/out/wintun-LICENSE.txt

# The windows payload's kill switch (README.md, "The kill switch"), a module of
# its own for golang.org/x/sys, which the entrypoint does without. What needs
# no Windows is tested here, the rest on Windows by CI.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS killswitch
WORKDIR /src
COPY killswitch/ ./
RUN go test ./... \
    && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -buildid=" -o /out/killswitch.exe .

# The windows manifest: the same files at the payload's root, where Xray on
# Windows looks for geodata and Wintun beside itself (README.md, "On
# Windows"). No user, ENV or entrypoint: the service sets its own.
FROM scratch AS windows
COPY --from=xray /out/xray /xray.exe
COPY --from=entrypoint /out/xray-entrypoint /xray-entrypoint.exe
COPY --from=killswitch /out/killswitch.exe /killswitch.exe
COPY --from=wintun /out/ /
COPY --from=upstream /usr/local/share/xray/ /

FROM ${TARGETOS}
