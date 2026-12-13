# syntax=docker/dockerfile:1.29

# This repository's own program, so the version is ours, moved by hand with
# each change to it (images/geoip/README.md).
ARG GEOIP_VERSION=0.1.0
# renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
ARG GO_VERSION=1.27.5

# The shared module laid out where go.mod's replace expects it. The tests run
# here, against databases they build, so an image whose program fails them is
# not built.
FROM golang:${GO_VERSION}-alpine AS build
ARG GEOIP_VERSION

WORKDIR /src/images/geoip/src
COPY --from=shared go/ /src/shared/go/
COPY src/ ./
RUN CGO_ENABLED=0 go test ./... \
    && CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -buildid= -X main.version=${GEOIP_VERSION}" -o /out/geoip . \
    && mkdir -p /out/keep

# The base floats, so the weekly rebuild brings current its tzdata, whose
# zone1970.tab the timezone estimate reads, and its CA bundle, which the
# monthly fetch is checked against.
FROM gcr.io/distroless/static-debian13:nonroot

# No Multipath TCP on listeners: Go 1.24+ enables it by default, and on a
# kernel without the October 2026 fix an IPv4 MPTCP listener can be taken
# over remotely.
ENV GODEBUG=multipathtcp=0

COPY --from=build /out/geoip /usr/local/bin/geoip
# Where the database is kept: a volume mounted here starts owned by 65532.
COPY --from=build --chown=65532:65532 /out/keep /var/lib/geoip

# The program applies the same defaults to a variable set empty.
ENV GEOIP_PORT=8080 \
    GEOIP_URL=https://download.db-ip.com/free/

USER 65532:65532

ENTRYPOINT ["/usr/local/bin/geoip"]
CMD ["run"]
