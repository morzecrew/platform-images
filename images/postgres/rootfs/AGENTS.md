<!-- torve:managed images/postgres/rootfs — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/postgres/rootfs/`

### S-0001/D-14 — `ASSUMED` (Standing decisions)

A curated and a passthrough setting for one key, or two spellings of one name, abort startup naming both. The wire format is NUL-delimited and a value with a newline is refused. Values are read through `awk ENVIRON`, never `eval`.

- Paths: `shared/rootfs/lib/envconf.sh` `images/caddy/rootfs/entrypoint.sh` `images/postgres/rootfs/entrypoint.sh` `images/valkey/rootfs/entrypoint.sh`
- Consequence: no value can add configuration it does not name, and no ambiguity is resolved silently

### S-0001/D-19 — `ASSUMED` (Standing decisions)

`PG_EXTENSIONS` is checked against the five-column manifest, and an unknown name fails the build. The preload line and the `io.morze.postgres.extensions` label are generated from that one argument, the label in the Dockerfile. A variant is a tag suffix on one package, its set written literally in its target, and there are at most three variants with the default; the unsuffixed tag is cron and pgroonga.

- Paths: `images/postgres/Dockerfile` `images/postgres/rootfs/*extensions*` `images/postgres/test-extensions.sh` `docker-bake.hcl`
- Consequence: an image's extensions are what its label says, and adding one is a manifest line and a target

### S-0006/D-2 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it) — implementation: none

`images/postgres/rootfs/postgresql.conf` sets `ssl_groups = 'X25519MLKEM768:SecP384r1MLKEM1024:SecP256r1MLKEM768/X25519:prime256v1'`: the hybrid groups in OpenSSL's first tuple and the classical ones after the `/`, inert until a deployment turns `ssl` on. The key stays out of `allowlist.conf`. `images/postgres/README.md` documents it and shows a hybrid-only list.

- Paths: `images/postgres/rootfs/postgresql.conf` `images/postgres/README.md`
- Consequence: postgres, postgres-pgvector and postgres-cron negotiate a hybrid group with any client that lists one, at the cost of a HelloRetryRequest when that client sent only a classical key share. A client that lists no hybrid group connects with X25519 or P-256, and a deployment's own `ssl_groups` still overrides the baked one

<!-- /torve:managed -->
