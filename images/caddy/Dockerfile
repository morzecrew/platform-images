# syntax=docker/dockerfile:1.29

# ....................... #

# renovate: datasource=docker depName=caddy versioning=docker
ARG CADDY_VERSION="2.11.9"
# renovate: datasource=github-releases depName=corazawaf/coraza-caddy
ARG CORAZA_CADDY_VERSION="v2.6.2"
# renovate: datasource=github-releases depName=coreruleset/coreruleset
ARG CRS_VERSION="v4.32.0"
ARG MHOLT_RL_SHA="16aecbbcb8ca07dc1c671e263379606ff9493c55"

# ....................... #
# Build with Coraza WAF + mholt/caddy-ratelimit

FROM caddy:${CADDY_VERSION}-builder AS builder

ARG CORAZA_CADDY_VERSION
ARG MHOLT_RL_SHA

RUN xcaddy build \
    --with "github.com/corazawaf/coraza-caddy/v2@${CORAZA_CADDY_VERSION}" \
    --with "github.com/mholt/caddy-ratelimit@${MHOLT_RL_SHA}"

# ....................... #
# Get CRS rules

FROM caddy:${CADDY_VERSION}-builder AS crs

ARG CRS_VERSION

RUN set -eux; \
    # Only retrieve and extract rule set if not existing due to cache layer
    if [ ! -d "/var/tmp/owasp-crs" ]; \
    then \
    # Get rule set archive
    wget -q -O "/var/tmp/crs-${CRS_VERSION}.tar.gz" "https://github.com/coreruleset/coreruleset/archive/refs/tags/${CRS_VERSION}.tar.gz"; \
    # Extract rule set
    mkdir /var/tmp/owasp-crs; \
    tar x -z \
    --strip-components=1 \
    -f "/var/tmp/crs-${CRS_VERSION}.tar.gz" \
    -C /var/tmp/owasp-crs \
    ; \
    fi; \
    # Create directory structure for Coraza
    mkdir -p \
    # Main configuration directory
    /opt/coraza/config \
    # Additional rules directory (not used yet)
    /opt/coraza/rules \
    # User configuration directory
    /opt/coraza/config.d \
    # User rule directory
    /opt/coraza/rules.d \
    # Rule/configuration overrides
    /opt/coraza/overrides \
    /opt/coraza/plugins \
    ; \
    # Copy rule set into rules dir
    cp -r /var/tmp/owasp-crs/rules /opt/coraza/owasp-crs; \
    # Copy CRS setup file into config dir
    cp /var/tmp/owasp-crs/crs-setup.conf.example /opt/coraza/config/crs-setup.conf

# ....................... #
# Runtime

FROM caddy:${CADDY_VERSION}-alpine

# No Multipath TCP on listeners: Go 1.24+ enables it by default, and on a
# kernel without the October 2026 fix an IPv4 MPTCP listener can be taken
# over remotely. Xray turns it off itself since 26.10.31; nothing else here does.
ENV GODEBUG=multipathtcp=0

RUN apk add --no-cache gettext

COPY --from=builder /usr/bin/caddy /usr/bin/caddy
COPY --from=crs /opt/coraza /opt/coraza

# The builder leaves the binary cap_net_bind_service=ep. With the effective
# bit set, execve refuses it where the capability is not granted, as under
# cap_drop ALL ("operation not permitted", exit 255). Upstream's image gives
# it +p alone: a low port where the capability is granted, a start anywhere.
RUN setcap cap_net_bind_service=+p /usr/bin/caddy

# Named bake context, not a copy under images/caddy/ (Spec 0001 row 17).
COPY --from=shared rootfs/lib/envconf.sh /usr/local/lib/envconf.sh

COPY rootfs/waf/ /opt/coraza/config/
COPY rootfs/overrides/ /opt/coraza/overrides/
COPY rootfs/optional/ /opt/coraza/optional/
COPY rootfs/snippets/ /etc/caddy/snippets/
COPY rootfs/Caddyfile /etc/caddy/Caddyfile
COPY rootfs/entrypoint.sh /entrypoint.sh

RUN addgroup -S caddy && adduser -S -G caddy caddy \
    && chmod +x /entrypoint.sh \
    && mkdir -p \
    /etc/caddy/config.d \
    /etc/caddy/servers.d \
    /etc/caddy/snippets \
    /etc/caddy/snippet_defs.d \
    /etc/caddy/templates \
    /docker-entrypoint.d \
    /srv \
    /config/caddy \
    /data/caddy \
    && chown -R caddy:caddy \
    /etc/caddy \
    /docker-entrypoint.d \
    /srv \
    /config \
    /data

# Canonical spelling is CADDY_<NAME> (Spec 0001 row 12). The unprefixed
# names this image published first still work -- entrypoint.sh maps them and
# warns -- but they are deliberately not ENV here: a legacy name present in
# `environ` because the image set it is indistinguishable from one an operator
# set, and the alias handling has to tell those apart.
#
# entrypoint.sh carries the same defaults, because knowing the baked value is
# what lets the summary say who set what. smoke.sh asserts the two agree.
ENV CADDY_EDGE_ADDRESS=":8080" \
    CADDY_REQUEST_BODY_MAX_SIZE="30MB" \
    CADDY_HEALTH_PATH="/__platform_healthz" \
    CADDY_AUTO_HTTPS="auto_https off" \
    CADDY_TEMPLATE_DIR="/etc/caddy/templates" \
    CADDY_CONFIG_DIR="/etc/caddy/config.d" \
    CADDY_SERVERS_DIR="/etc/caddy/servers.d" \
    CADDY_BUILTIN_SNIPPETS_DIR="/etc/caddy/snippets" \
    CADDY_SNIPPET_DEFS_DIR="/etc/caddy/snippet_defs.d" \
    CADDY_WAF_ENGINE="On" \
    CADDY_WAF_SKIP_PATHS="none"

EXPOSE 8080

ENTRYPOINT ["/entrypoint.sh"]
CMD ["caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"]
