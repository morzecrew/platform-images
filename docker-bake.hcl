# Set by publish CI; empty locally so `just bake` stays cache-stable and does
# not rebuild every layer on each invocation.
variable "GIT_REVISION" {
  default = ""
}

variable "BUILD_DATE" {
  default = ""
}

# <yyyymmdd>-<run_id>.<run_attempt>, set by publish CI. Empty locally, which
# suppresses the dated tag entirely -- see tag() below.
variable "BUILD_STAMP" {
  default = ""
}

# One line per image. Shown on the GHCR package page, so it lives here rather
# than only in the root README. Keys are quoted: bare hyphenated keys parse as
# subtraction.
#
# Indexed directly rather than through lookup() with a default: a target with no
# entry here must fail the build, not publish an empty description label. Bake
# evaluates every target on every invocation, so a missing row breaks `just
# bake` immediately and names the line, rather than surfacing on the GHCR page
# after a push. images/README.md lists the entry as an admission touchpoint and
# its removal as a retirement step.
variable "DESCRIPTIONS" {
  default = {
    "flyway"            = "Flyway with PostgreSQL and ClickHouse JDBC drivers, pinned."
    "caddy"             = "Caddy with Coraza WAF and OWASP CRS, env-configured with snippet and config directories."
    # Deliberately does not list extensions. Three tags share this package and
    # each installs a different set, so any list here is wrong for two of them --
    # measured: `:18.6-cron` advertised pgroonga it does not have and
    # `:18.6-pgvector` omitted the extension it exists for. The set each image
    # actually has is the `io.morze.postgres.extensions` label, generated from the
    # build arg (Spec 0001 row 19), and images/postgres/README.md has the
    # per-tag table for humans.
    "postgres"          = "PostgreSQL with allowlist-based config overrides via env; the installed extension set is in the io.morze.postgres.extensions label."
    "uv-builder"        = "uv-based Python build stage: sync, wheel, slim venv via build-uv-app."
    "npm-builder"       = "Node build stage for static assets: frozen npm install, project build, verified bundle to /srv via build-js-app."
    "python-distroless" = "Distroless Python runtime with libmagic and CA bundle."
    "valkey"            = "Valkey with a finite maxmemory, one persistence switch, file-first secrets, and env-generated config."
    "rustfs"            = "RustFS S3-compatible object storage: console off by default, both credentials required, env-configured."
    "pgbouncer"         = "PgBouncer with an entrypoint-generated config, file-first credentials, and allowlist-based overrides via env."
    "xray"              = "Xray-core, non-root on distroless: secrets as files referenced from its JSON config, and a healthcheck that probes egress."
    "mihomo"            = "mihomo, a client proxy, non-root on distroless: secrets as files referenced from its JSON config, pinned geodata, and a healthcheck that probes egress."
    "openvpn"           = "OpenVPN client whose kill switch holds from the first packet: default routes swapped for host routes to its servers before openvpn starts."
    "caddy-acmedns"     = "Upstream's Caddy with the acme-dns DNS module, for certificates, wildcards included, through a DNS-01 check delegated by one CNAME."
    "caddy-l4"          = "Upstream's Caddy with the layer4 module, to pass chosen TLS server names through untouched while the HTTP app serves the rest."
    "proxy-warm"        = "A SOCKS5 front for upstream proxies that keeps connections to them open and logged in, so a new connection's data leaves at once, not four round trips to the proxy later."
    "acme-dns"          = "acme-dns, the DNS-01 helper, built from a release tag's source with the fix that renews its own API certificate while it runs; root on Alpine, as upstream's image."
    "geoip"             = "The address a request came from and DB-IP Lite's estimate of its country, region, city and timezone, answered at /where; the database fetched monthly, nothing logged per request."
    "openflux"          = "OpenFlux's core, a tunnel over services a network still lets through, built from a release tag's source as uid 65532: an exit given an upstream proxy sends its UDP through it or not at all."
  }
}

# Two tag forms, both published:
#
#   :<version>                      mutable, repointed on every rebuild. Track
#                                   this to get CVE fixes without action.
#   :<version>-<BUILD_STAMP>        written once, never repointed. Pin this, or
#                                   pin the digest.
#
# BUILD_STAMP is empty for local builds, which emit the mutable tag alone -- a
# developer's `just bake postgres` should not mint dated tags. CI sets it to
# <yyyymmdd>-<run_id>.<run_attempt>. The attempt is not decoration: re-running a
# workflow reuses both run_id and run_number, so either alone would let a second
# attempt repoint a tag this file calls immutable.
#
# Neither tag is a substitute for the digest, which is the only true immutable
# reference. See Spec 0001 row 4.
function "tag" {
  params = [name, version]
  result = compact([
    "ghcr.io/morzecrew/${name}:${version}",
    BUILD_STAMP == "" ? "" : "ghcr.io/morzecrew/${name}:${version}-${BUILD_STAMP}",
  ])
}

# MIT covers the Dockerfiles and config here; bundled upstream software keeps
# its own license.
function "label" {
  params = [name, version]
  result = {
    "org.opencontainers.image.title"       = name
    "org.opencontainers.image.version"     = version
    "org.opencontainers.image.licenses"    = "MIT"
    "org.opencontainers.image.vendor"      = "Morze Technologies"
    "org.opencontainers.image.source"      = "https://github.com/morzecrew/platform-images"
    "org.opencontainers.image.description" = DESCRIPTIONS[name]
    "org.opencontainers.image.revision"    = GIT_REVISION
    "org.opencontainers.image.created"     = BUILD_DATE
  }
}

# Provenance and SBOM are inherited by every target below.
#
# mode=max over the default min: min records only the materials, and the
# question a consumer asks -- which build steps ran -- needs max. Both are
# emitted by buildx for free on --push, and neither can be applied
# retroactively to already-published tags.
#
# These are UNSIGNED attestations: evidence about what the build did, not proof
# (Spec 0001 row 5). The signed statement is a separate GitHub artifact attestation
# on each promoted index, made by publish.yaml (Spec 0005).
#
# Must be the `attest` list form. The `provenance = "mode=max"` / `sbom = true`
# shorthand is accepted without error by buildx 0.35 and then silently produces
# no attestation at all -- verified with `bake --print`, which shows no attest
# entry for it. A green build would have claimed coverage it did not have.
target "_attested" {
  attest = [
    "type=provenance,mode=max",
    "type=sbom",
  ]
}

# ....................... #

# renovate: datasource=docker depName=flyway/flyway versioning=docker
variable "FLYWAY_VERSION" {
  default = "13.15"
}

target "flyway" {
  inherits   = ["_attested"]
  context    = "./images/flyway"
  dockerfile = "Dockerfile"
  tags       = tag("flyway", FLYWAY_VERSION)
  labels     = label("flyway", FLYWAY_VERSION)
  contexts   = { shared = "./shared" }
  args = {
    FLYWAY_VERSION          = FLYWAY_VERSION
    # renovate: datasource=maven depName=org.postgresql:postgresql
    POSTGRES_JDBC_VERSION   = "42.7.15"
    # renovate: datasource=maven depName=com.clickhouse:clickhouse-jdbc
    CLICKHOUSE_JDBC_VERSION = "0.11.3"
  }
}

# ....................... #

# renovate: datasource=docker depName=caddy versioning=docker
variable "CADDY_VERSION" {
  default = "2.11.9"
}

target "caddy" {
  inherits   = ["_attested"]
  context    = "./images/caddy"
  dockerfile = "Dockerfile"
  tags       = tag("caddy", CADDY_VERSION)
  labels     = label("caddy", CADDY_VERSION)

  # The shared env-config helper reaches this build as a named context rather
  # than a copy under images/caddy/ (Spec 0001 row 17).
  contexts = {
    shared = "./shared"
  }

  args = {
    CADDY_VERSION        = CADDY_VERSION
    # renovate: datasource=github-releases depName=corazawaf/coraza-caddy
    CORAZA_CADDY_VERSION = "v2.6.2"
    # renovate: datasource=github-releases depName=coreruleset/coreruleset
    CRS_VERSION          = "v4.32.0"
    MHOLT_RL_SHA         = "16aecbbcb8ca07dc1c671e263379606ff9493c55"
  }
}

# ....................... #

# renovate: datasource=docker depName=postgres versioning=docker
variable "POSTGRES_VERSION" {
  default = "18.7"
}

# Three extension sets, three targets, one registry name (Spec 0001 row 19).
# The unsuffixed tag keeps its published meaning -- cron + pgroonga -- so nobody
# pinning `postgres:18.6` sees a change; variants take a suffix.
#
# The sets are written literally rather than through a bake variable. A variable
# is settable from the environment, so anything that exported
# POSTGRES_EXTENSIONS changed what `postgres:18.6` contained while the tag stayed
# put. Experimenting locally still works with
# `--set postgres.args.PG_EXTENSIONS=...`, which is explicit
# about being a one-off.
#
# `inherits` merges args per key with the child's value winning, so a variant
# declares only what it changes (measured on buildx 0.35).
#
# Ceiling is three including the default (Spec 0001 row 19), and this reaches it: each
# is a full --no-cache slot in the weekly rebuild, so a fourth request is the
# prompt to ask whether the answer is no.
target "postgres" {
  inherits   = ["_attested"]
  context    = "./images/postgres"
  contexts   = { shared = "./shared" }
  dockerfile = "Dockerfile"
  tags       = tag("postgres", POSTGRES_VERSION)
  labels     = label("postgres", POSTGRES_VERSION)
  args = {
    POSTGRES_IMAGE_TAG = POSTGRES_VERSION
    PG_EXTENSIONS      = "cron pgroonga"
  }
}

# The default set plus pgvector. The measured demand is not "vector instead of
# what this image has" but "vector as well": two projects left for
# pgvector/pgvector and gave up cron and pgroonga to get it.
#
# `image.version` stays the base version -- a variant is
# the same Postgres with a different extension set, and the tag is what says
# which set.
target "postgres-pgvector" {
  inherits = ["postgres"]
  tags     = tag("postgres", "${POSTGRES_VERSION}-pgvector")
  labels   = label("postgres", POSTGRES_VERSION)
  args     = { PG_EXTENSIONS = "cron pgroonga pgvector" }
}

# The default set minus pgroonga, for a consumer that wants cron and was paying
# for the groonga apt source, the package and the image size to get it
# (morze-erp-backend-v2). Needs no manifest row: omitting is subtraction.
target "postgres-cron" {
  inherits = ["postgres"]
  tags     = tag("postgres", "${POSTGRES_VERSION}-cron")
  labels   = label("postgres", POSTGRES_VERSION)
  args     = { PG_EXTENSIONS = "cron" }
}

# ....................... #

variable "BUILDER_DEBIAN_SUITE" {
  default = "trixie"
}

# renovate: datasource=docker depName=ghcr.io/astral-sh/uv versioning=docker
variable "UV_VERSION" {
  default = "0.14.0"
}

# Python comes from DISTROLESS_PYTHON_VERSION below, the exact patch both images
# build on. Tagged with the minor and with that patch: the patch tag is what
# lets a consumer pin the builder to the python-distroless it runs on. The minor
# stays first, because CI and publish.yaml read the repository from tags[0].
target "uv-builder" {
  inherits   = ["_attested"]
  context    = "./images/uv-builder"
  dockerfile = "Dockerfile"
  tags = concat(
    tag("uv-builder", regex("^[0-9]+\\.[0-9]+", DISTROLESS_PYTHON_VERSION)),
    tag("uv-builder", DISTROLESS_PYTHON_VERSION),
  )
  labels     = label("uv-builder", regex("^[0-9]+\\.[0-9]+", DISTROLESS_PYTHON_VERSION))
  args = {
    PYTHON_VERSION = DISTROLESS_PYTHON_VERSION
    DEBIAN_SUITE   = BUILDER_DEBIAN_SUITE
    UV_VERSION     = UV_VERSION
  }
}

# ....................... #

# The major is chosen against the Node release schedule, not by recency: 24 is
# the Active LTS line (EOL 2028-04-30). A Renovate proposal moving this to a
# Current-phase major is a downgrade in support, so it gets read rather than
# merged -- see Spec 0001 row 21.
# renovate: datasource=docker depName=node extractVersion=^(?<version>\d+)-trixie$
variable "BUILDER_NODE_VERSION" {
  default = "24"
}

variable "BUILDER_NODE_SUITE" {
  default = "trixie"
}

target "npm-builder" {
  inherits   = ["_attested"]
  context    = "./images/npm-builder"
  dockerfile = "Dockerfile"
  tags       = tag("npm-builder", BUILDER_NODE_VERSION)
  labels     = label("npm-builder", BUILDER_NODE_VERSION)
  args = {
    NODE_VERSION = BUILDER_NODE_VERSION
    DEBIAN_SUITE = BUILDER_NODE_SUITE
  }
}

# ....................... #

# Versions come from patch tags only: upstream points `X.Y-alpine` at a release
# candidate before X.Y.0 ships (`9.2-alpine` was `9.2.0-rc1-alpine`), so a
# minor appears here once it has a stable release.
# renovate: datasource=docker depName=valkey/valkey extractVersion=^(?<version>\d+\.\d+)\.\d+-alpine$
variable "VALKEY_VERSION" {
  default = "9.2"
}

target "valkey" {
  inherits   = ["_attested"]
  context    = "./images/valkey"
  dockerfile = "Dockerfile"
  tags       = tag("valkey", VALKEY_VERSION)
  labels     = label("valkey", VALKEY_VERSION)

  # The shared env-config helper reaches this build as a named context rather
  # than a copy under images/valkey/ (Spec 0001 row 17). Every image that
  # sources envconf.sh declares this line; an image that forgets it fails to
  # build rather than shipping a stale copy.
  contexts = {
    shared = "./shared"
  }

  args = {
    VALKEY_VERSION = VALKEY_VERSION
  }
}

# ....................... #

# Pinned by full patch, not by minor: upstream's floating tags move under a
# consumer, and this base image is the whole of what the image ships. The
# variable is passed straight through as the Dockerfile's ARG, so the pin and
# the build cannot drift apart.
# renovate: datasource=docker depName=rustfs/rustfs versioning=docker
variable "RUSTFS_VERSION" {
  default = "1.1.0"
}

# A thin image on purpose: three defaults changed, a credential check, and the
# env contract. It starts upstream's /entrypoint.sh rather than reimplementing
# it, so the data and log directories come from upstream and not from here.
target "rustfs" {
  inherits   = ["_attested"]
  context    = "./images/rustfs"
  dockerfile = "Dockerfile"
  tags       = tag("rustfs", RUSTFS_VERSION)
  labels     = label("rustfs", RUSTFS_VERSION)

  # The shared env-config helper, as a named context rather than a copy under
  # images/rustfs/ (Spec 0001 row 17).
  contexts = {
    shared = "./shared"
  }

  args = {
    RUSTFS_VERSION = RUSTFS_VERSION
  }
}

# ....................... #

# The one Python version for both uv-builder and python-distroless: uv-builder
# produces /opt/venv and python-distroless executes it, on every platform. It
# used to be two variables checked for matching major.minor, which still let
# the builder float to a newer patch than the runtime; one variable makes the
# pair the same build by construction (Spec 0001 row 22). A Renovate bump here
# moves both images, and python:<patch>-trixie exists before al3xos publishes
# the same patch, so the distroless registry sets the pace.
#
# The annotation below must stay directly above `variable`, with nothing but
# whitespace between: the custom manager in .github/renovate.json matches
# `# renovate: ...\s+variable "..."`, so a comment in the gap silently unhooks
# the variable from Renovate entirely. This one sat above these lines until
# 2026-08-18 and had never produced a bump.
# renovate: datasource=docker depName=al3xos/python-distroless extractVersion=^(?<version>.+)-debian13$
variable "DISTROLESS_PYTHON_VERSION" {
  default = "3.15.3"

  # A full patch, never a minor: "3.14" resolves to whatever each registry's
  # floating tag points at today, and the two registries move independently.
  # regexall rather than regex so a bad value gets this message, not an HCL
  # "pattern did not match" from the uv-builder tag expression.
  validation {
    condition     = length(regexall("^[0-9]+\\.[0-9]+\\.[0-9]+$", DISTROLESS_PYTHON_VERSION)) > 0
    error_message = "DISTROLESS_PYTHON_VERSION must be an exact major.minor.patch. uv-builder and python-distroless both build on it, and a floating minor lets them become different Pythons."
  }
}

variable "DISTROLESS_DEBIAN_VERSION" {
  default = "13"
}

# Tagged with the minor and with the exact patch, the minor first, as uv-builder
# is. The minor tag is back because a consumer pinning python-distroless:3.14
# gets the weekly rebuild again without an edit, while a consumer on the patch
# keeps it; the patch tag is what pins a runtime to the builder that made its
# venv. tags[0] stays the minor, so CI and publish.yaml keep reading the
# repository from it. The labels name the exact patch either way.
target "python-distroless" {
  inherits   = ["_attested"]
  context    = "./images/python-distroless"
  dockerfile = "Dockerfile"
  tags = concat(
    tag("python-distroless", regex("^[0-9]+\\.[0-9]+", DISTROLESS_PYTHON_VERSION)),
    tag("python-distroless", DISTROLESS_PYTHON_VERSION),
  )
  labels     = label("python-distroless", DISTROLESS_PYTHON_VERSION)
  args = {
    PYTHON_VERSION = DISTROLESS_PYTHON_VERSION
    DEBIAN_VERSION = DISTROLESS_DEBIAN_VERSION
  }
}

# ....................... #

# The tag names two things: PgBouncer's version, and edoburu's own packaging
# revision of it as a `-p<x>` suffix. The suffix is not something the upstream
# project publishes and not something `versioning=` can be pointed at, so the
# docker versioning compares the tags as edoburu writes them, and the model
# below is only what a consumer is choosing between.
# renovate: datasource=docker depName=edoburu/pgbouncer versioning=docker
variable "PGBOUNCER_VERSION" {
  default = "v1.26.2-p0"
}

# PgBouncer's own version, out of the tag: `v1.26.0-p0` -> `1.26.0`. That is
# what the image is tagged and labelled with, because it is the version of the
# pooler inside -- and what `pgbouncer --version` prints, which
# images/pgbouncer/smoke.sh compares against the label, so a tag whose edoburu
# suffix moved to another upstream release cannot pass unnoticed.
#
# Matched rather than captured: the pattern has no group, so it returns the
# match itself whichever of `regex`'s two conventions bake's HCL follows.
# A value with no dotted triple in it fails the build here, naming this
# function, rather than shipping a tag like `latest`.
function "pgbouncer_version" {
  params = [tag]
  result = regex("[0-9]+\\.[0-9]+\\.[0-9]+", tag)
}

target "pgbouncer" {
  inherits   = ["_attested"]
  context    = "./images/pgbouncer"
  dockerfile = "Dockerfile"
  tags       = tag("pgbouncer", pgbouncer_version(PGBOUNCER_VERSION))
  labels     = label("pgbouncer", pgbouncer_version(PGBOUNCER_VERSION))

  # The shared env-config helper reaches this build as a named context rather
  # than a copy under images/pgbouncer/ (Spec 0001 row 17). Every image that
  # sources envconf.sh declares this line; an image that forgets it fails to
  # build rather than shipping a stale copy.
  contexts = {
    shared = "./shared"
  }

  # The base image tag, passed under the name the Dockerfile gives it, so
  # .github/scripts/arg-defaults.sh compares the two and a Renovate bump that
  # touches only one of them fails the build (Spec 0002 row 1).
  args = {
    PGBOUNCER_IMAGE_TAG = PGBOUNCER_VERSION
  }
}

# ....................... #

# From GitHub releases, not from the image's tags: upstream publishes its
# prereleases as image tags of the same form, and only the releases API says
# which is which.
# renovate: datasource=github-releases depName=XTLS/Xray-core extractVersion=^v(?<version>.+)$
variable "XRAY_VERSION" {
  default = "26.12.22"
}

# xray built from the source of the commit the release tag names, with
# images/xray/patches applied, never automerged (.github/renovate.json):
# XRAY_COMMIT moves with the version, here and in the Dockerfile's default,
# and each patch is dropped once a release carries it. By hand:
#
#   git ls-remote https://github.com/XTLS/Xray-core.git 'refs/tags/v<version>*'
#
# Upstream's geodata, pinned by the index digest of
# ghcr.io/xtls/xray-core:${XRAY_VERSION}. Renovate moves the version and not the
# digest; .github/workflows/follow-digest.yaml then pushes the new version's
# digest onto its branch. Until it has, the build fails on the version
# upstream's binary names. By hand:
#
#   docker buildx imagetools inspect ghcr.io/xtls/xray-core:<version> \
#     --format '{{json .Manifest.Digest}}'
target "xray" {
  inherits   = ["_attested"]
  context    = "./images/xray"
  contexts   = { shared = "./shared" }
  dockerfile = "Dockerfile"
  tags       = tag("xray", XRAY_VERSION)
  labels     = label("xray", XRAY_VERSION)
  args = {
    XRAY_VERSION      = XRAY_VERSION
    XRAY_COMMIT       = "676eaf66f8f05d4d558ee7a74b4736623d3feeb9"
    XRAY_IMAGE_DIGEST = "sha256:9812e382e229e9ed63fd179bf1a4e3fe244c12ff3ae4fd8128745d79c87575ab"
    # renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
    GO_VERSION        = "1.27.5"
    # The windows payload's wintun.dll: the zip's sha256, as wintun.net
    # lists it, moved by hand with the version (images/xray/README.md).
    WINTUN_VERSION    = "0.14.1"
    WINTUN_SHA256     = "07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51"
  }
}

# ....................... #

# From GitHub releases, as for xray. Upstream's one prerelease,
# Prerelease-Alpha, is marked as one there, and its tag is not a version.
# renovate: datasource=github-releases depName=MetaCubeX/mihomo extractVersion=^v(?<version>.+)$
variable "MIHOMO_VERSION" {
  default = "1.19.35"
}

# Upstream's binary and geodata, pinned by the index digest of
# docker.io/metacubex/mihomo:v${MIHOMO_VERSION}, which is not on ghcr.io.
# Renovate moves the version and not the digest;
# .github/workflows/follow-digest.yaml then pushes the new version's digest
# onto its branch. Until it has, images/mihomo/smoke.sh fails on the version
# the label names. By hand:
#
#   docker buildx imagetools inspect docker.io/metacubex/mihomo:v<version> \
#     --format '{{json .Manifest.Digest}}'
target "mihomo" {
  inherits   = ["_attested"]
  context    = "./images/mihomo"
  contexts   = { shared = "./shared" }
  dockerfile = "Dockerfile"
  tags       = tag("mihomo", MIHOMO_VERSION)
  labels     = label("mihomo", MIHOMO_VERSION)
  args = {
    MIHOMO_VERSION      = MIHOMO_VERSION
    MIHOMO_IMAGE_DIGEST = "sha256:7f176a7a6d3f7b6a96aef3c3c811962c58e95e2508f30f6d5fc4a1d9f5936c40"
    # renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
    GO_VERSION          = "1.27.5"
  }
}

# ....................... #

# The Alpine release whose openvpn package the image ships, and that package's
# version, which is the tag. Alpine keeps one version per branch, so the
# Dockerfile refuses a package that has moved on; Renovate's Repology pull
# request then moves OPENVPN_VERSION. Repology's name holds the release, so
# moving ALPINE_VERSION means moving the depName below with it. Renovate
# cannot do that, so its alpine pull request never automerges, and docker
# versioning keeps it to a release such as 3.24, never a patch tag.
# renovate: datasource=docker depName=alpine versioning=docker
variable "ALPINE_VERSION" {
  default = "3.22"
}

# Repology spells Alpine's package revision too (2.6.23-r0); the tag and
# the build's check take the version alone.
# renovate: datasource=repology depName=alpine_3_22/openvpn versioning=loose extractVersion=^(?<version>\d+\.\d+\.\d+)
variable "OPENVPN_VERSION" {
  default = "2.6.23"
}

target "openvpn" {
  inherits   = ["_attested"]
  context    = "./images/openvpn"
  contexts   = { shared = "./shared" }
  dockerfile = "Dockerfile"
  tags       = tag("openvpn", OPENVPN_VERSION)
  labels     = label("openvpn", OPENVPN_VERSION)
  args = {
    ALPINE_VERSION  = ALPINE_VERSION
    OPENVPN_VERSION = OPENVPN_VERSION
  }
}

# Upstream's Caddy with caddy-dns/acmedns built in, for a DNS-01 check
# delegated to an acme-dns server (#161). It shares CADDY_VERSION with caddy,
# so the two move together; the module's version is its own argument.
target "caddy-acmedns" {
  inherits   = ["_attested"]
  context    = "./images/caddy-acmedns"
  dockerfile = "Dockerfile"
  tags       = tag("caddy-acmedns", CADDY_VERSION)
  labels     = label("caddy-acmedns", CADDY_VERSION)
  args = {
    CADDY_VERSION   = CADDY_VERSION
    # renovate: datasource=github-releases depName=caddy-dns/acmedns
    ACMEDNS_VERSION = "v0.7.0"
  }
}

# Upstream's Caddy with mholt/caddy-l4 built in, as a listener wrapper that
# passes chosen TLS server names through to a backend untouched (#170). It
# shares CADDY_VERSION with caddy; the module's version is its own argument.
target "caddy-l4" {
  inherits   = ["_attested"]
  context    = "./images/caddy-l4"
  dockerfile = "Dockerfile"
  tags       = tag("caddy-l4", CADDY_VERSION)
  labels     = label("caddy-l4", CADDY_VERSION)
  args = {
    CADDY_VERSION = CADDY_VERSION
    # renovate: datasource=github-releases depName=mholt/caddy-l4
    L4_VERSION    = "v0.1.3"
  }
}

# ....................... #

# This repository's own program (images/proxy-warm/src), so no Renovate
# annotation: the version moves by hand with each change to it.
variable "PROXY_WARM_VERSION" {
  default = "0.1.1"
}

target "proxy-warm" {
  inherits   = ["_attested"]
  context    = "./images/proxy-warm"
  contexts   = { shared = "./shared" }
  dockerfile = "Dockerfile"
  tags       = tag("proxy-warm", PROXY_WARM_VERSION)
  labels     = label("proxy-warm", PROXY_WARM_VERSION)
  args = {
    PROXY_WARM_VERSION = PROXY_WARM_VERSION
    # renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
    GO_VERSION         = "1.27.5"
  }
}

# ....................... #

# This repository's own program (images/geoip/src), so no Renovate
# annotation: the version moves by hand with each change to it.
variable "GEOIP_VERSION" {
  default = "0.1.1"
}

target "geoip" {
  inherits   = ["_attested"]
  context    = "./images/geoip"
  contexts   = { shared = "./shared" }
  dockerfile = "Dockerfile"
  tags       = tag("geoip", GEOIP_VERSION)
  labels     = label("geoip", GEOIP_VERSION)
  args = {
    GEOIP_VERSION = GEOIP_VERSION
    # renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
    GO_VERSION    = "1.27.5"
  }
}

# ....................... #

# OpenFlux's releases (images/openflux/README.md), never automerged
# (.github/renovate.json): the commit the tag names moves with the version,
# patches go once a release carries them, and the apps the exits serve must
# speak the new core. The nightly-* prereleases are not versions, and the
# pattern skips them. The commit, here and in the Dockerfile's default, by
# hand: the ^{} line's for an annotated tag, else the tag's own line.
#
#   git ls-remote https://github.com/p1neappleXpress/OpenFlux.git 'refs/tags/v<version>*'
# renovate: datasource=github-releases depName=p1neappleXpress/OpenFlux extractVersion=^v(?<version>\d+\.\d+\.\d+)$
variable "OPENFLUX_VERSION" {
  default = "0.17.1"
}

target "openflux" {
  inherits   = ["_attested"]
  context    = "./images/openflux"
  dockerfile = "Dockerfile"
  tags       = tag("openflux", OPENFLUX_VERSION)
  # OpenFlux is GPL-3.0-or-later, not this repository's MIT.
  labels     = merge(label("openflux", OPENFLUX_VERSION), { "org.opencontainers.image.licenses" = "GPL-3.0-or-later" })
  args = {
    OPENFLUX_VERSION = OPENFLUX_VERSION
    OPENFLUX_COMMIT  = "f492a1a33b7581ad8f88118f97e0b866adda3cdc"
    # renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
    GO_VERSION       = "1.27.5"
    ALPINE_VERSION   = ALPINE_VERSION
  }
}

# ....................... #

# acme-dns's releases (images/acme-dns/README.md), never automerged
# (.github/renovate.json): the commit the tag names moves with the version,
# and the patches go once a release carries them. The commit, here and in the
# Dockerfile's default, by hand: the ^{} line's for an annotated tag, else the
# tag's own line.
#
#   git ls-remote https://github.com/acme-dns/acme-dns.git 'refs/tags/v<version>*'
# renovate: datasource=github-releases depName=acme-dns/acme-dns extractVersion=^v(?<version>\d+\.\d+\.\d+)$
variable "ACME_DNS_VERSION" {
  default = "2.0.2"
}

target "acme-dns" {
  inherits   = ["_attested"]
  context    = "./images/acme-dns"
  dockerfile = "Dockerfile"
  tags       = tag("acme-dns", ACME_DNS_VERSION)
  labels     = label("acme-dns", ACME_DNS_VERSION)
  args = {
    ACME_DNS_VERSION = ACME_DNS_VERSION
    ACME_DNS_COMMIT  = "4e5a69e5fb742dde4f755b7f56aee2aea76e19bf"
    # renovate: datasource=docker depName=golang extractVersion=^(?<version>\d+\.\d+\.\d+)-alpine$
    GO_VERSION       = "1.27.5"
    ALPINE_VERSION   = ALPINE_VERSION
  }
}

# ....................... #

group "default" {
  targets = [
    "flyway", "caddy", "postgres", "postgres-pgvector", "postgres-cron",
    "uv-builder", "npm-builder", "python-distroless", "valkey", "rustfs", "pgbouncer",
    "xray", "mihomo", "openvpn", "caddy-acmedns", "caddy-l4", "proxy-warm", "openflux",
    "acme-dns", "geoip",
  ]
}
