<!-- torve:managed images/postgres — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/postgres/`

### S-0001/D-19 — `ASSUMED` (Standing decisions)

`PG_EXTENSIONS` is checked against the five-column manifest, and an unknown name fails the build. The preload line and the `io.morze.postgres.extensions` label are generated from that one argument, the label in the Dockerfile. A variant is a tag suffix on one package, its set written literally in its target, and there are at most three variants with the default; the unsuffixed tag is cron and pgroonga.

- Paths: `images/postgres/Dockerfile` `images/postgres/rootfs/*extensions*` `images/postgres/test-extensions.sh` `docker-bake.hcl`
- Consequence: an image's extensions are what its label says, and adding one is a manifest line and a target

### S-0006/D-2 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it) — implementation: none

`images/postgres/rootfs/postgresql.conf` sets `ssl_groups = 'X25519MLKEM768:SecP384r1MLKEM1024:SecP256r1MLKEM768/X25519:prime256v1'`: the hybrid groups in OpenSSL's first tuple and the classical ones after the `/`, inert until a deployment turns `ssl` on. The key stays out of `allowlist.conf`. `images/postgres/README.md` documents it and shows a hybrid-only list.

- Paths: `images/postgres/rootfs/postgresql.conf` `images/postgres/README.md`
- Consequence: postgres, postgres-pgvector and postgres-cron negotiate a hybrid group with any client that lists one, at the cost of a HelloRetryRequest when that client sent only a classical key share. A client that lists no hybrid group connects with X25519 or P-256, and a deployment's own `ssl_groups` still overrides the baked one

### S-0006/D-3 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it) — implementation: none

`images/postgres/smoke.sh` turns TLS on in a container of its own with a throwaway self-signed certificate, made with the image's own `openssl`. It then runs `openssl s_client -starttls postgres -tls1_3` in that container and asserts three cases. A client offering only X25519MLKEM768 negotiates it. A client listing X25519 then X25519MLKEM768, which sends only an X25519 key share, also negotiates X25519MLKEM768. A client offering only X25519 completes a handshake.

- Paths: `images/postgres/smoke.sh`
- Consequence: a base image or config change that stops postgres offering hybrid, drops the tuple boundary, or stops it accepting a classical client, fails the smoke test

<!-- /torve:managed -->
