# PostgreSQL images

Custom PostgreSQL Docker images for the Morze platform. Based on official `postgres` with **pg_cron** and **pgroonga** (PostgreSQL + full-text search).

## Contents

Every tag is the same PostgreSQL, the same base config
(`rootfs/postgresql.conf`) and the same **allowlist-based overrides** via
environment variables. They differ only in which extensions are installed, and
each image records its own set in the `io.morze.postgres.extensions` label:

| Tag | Extensions | For |
|---|---|---|
| `18.6` | pg_cron, pgroonga | The default. Unchanged meaning since before variants existed — pinning it gets you both, as it always did. |
| `18.6-pgvector` | pg_cron, pgroonga, **pgvector** | Vector search *as well as* cron and full-text, which no single image offered before: the choice used to be this image or `pgvector/pgvector`. |
| `18.6-cron` | pg_cron | Cron without pgroonga, for a service that was paying for the groonga apt source, package and image size to get scheduling. |

- [pg_cron](https://github.com/citusdata/pg_cron) — cron-style job scheduling inside Postgres
- [pgroonga](https://pgroonga.github.io/) — full-text search via Groonga
- [pgvector](https://github.com/pgvector/pgvector) — vector similarity search; `CREATE EXTENSION vector`

`pg_stat_statements` is in every tag and is not listed in the label: it ships
with the server rather than being selected (Spec 0001 row 19).

Which extensions are selectable is [`rootfs/extensions.manifest`](./rootfs/extensions.manifest),
and a name absent from it fails the build rather than quietly producing a smaller
image. Three variants including the default is the ceiling (Spec 0001 row 19)
— each is a full uncached rebuild every week, so a fourth request is a
conversation, not a line.

`POSTGRES_VERSION` in [`docker-bake.hcl`](../../docker-bake.hcl) sets the registry tag and `POSTGRES_IMAGE_TAG` in [`Dockerfile`](./Dockerfile).

## Building

From the repo root (see [images/README.md](../README.md)):

```bash
just bake postgres            # the default set
just bake postgres-pgvector   # one variant
just bake                     # every image, variants included
```

Images: `ghcr.io/morzecrew/postgres:18.6`, `:18.6-pgvector`, `:18.6-cron`.

## Configuration overrides

The image uses a custom entrypoint (`rootfs/entrypoint.sh` → `/usr/local/bin/entrypoint-merge.sh`) that:

1. Reads an **allowlist** of PostgreSQL parameter names from `/etc/postgresql/allowlist.conf` (copied from `rootfs/allowlist.conf` in the image).
2. Scans the environment for variables named `PG_CONF__<param>` (e.g. `PG_CONF__shared_buffers`, `PG_CONF__work_mem`). Names are normalized (case-insensitive, dashes → underscores).
3. Writes allowed overrides to `/etc/postgresql/conf.d/99-overrides.conf` and starts Postgres with the official entrypoint, so the main config plus overrides are applied.

### Environment variables

| Variable | Default | Description |
|----------|---------|-------------|
| `PG_CONF__<param>` | — | Override a Postgres setting. Param must be in the allowlist. Example: `PG_CONF__shared_buffers=256MB`. |
| `PG_CONF_ALLOWLIST_PATH` | `/etc/postgresql/allowlist.conf` | Path to the allowlist file (e.g. if you mount your own). |
| `PG_CONF_STRICT_MODE` | `fail` | `fail` = container fails to start if an override is not in the allowlist; `ignore` = skip with a warning. |

`PG_CONF_STRICT` and `PG_CONF_ALLOWLIST` are accepted as aliases for the two
control variables above, because they are the names the shared contract uses and
the ones the helper's own messages name (Spec 0001 row 13 keeps the longer
spellings as this image's published surface). Setting both spellings of one
control to **different** values refuses at startup rather than picking a winner.

Some parameters are **denylisted** and cannot be set through `PG_CONF__*` in
either strict mode. The list is `/etc/postgresql/denylist.conf` in the image
(`rootfs/denylist.conf` in this directory), which is also where the reasoning
per group lives; it covers the generated preload line, the include and file-path
settings this image's precedence rule depends on, the SQL-compatibility
switches, and `allow_alter_system`.

### A small instance

The baked config is sized for a service's main database: `shared_buffers=1GB`,
`maintenance_work_mem=256MB`, `min_wal_size=1GB` and `max_wal_size=4GB`, and
`max_connections=60`. For a small auxiliary database, override them; all five
are in the allowlist:

```yaml
environment:
  PG_CONF__shared_buffers: 128MB
  PG_CONF__maintenance_work_mem: 64MB
  PG_CONF__min_wal_size: 80MB
  PG_CONF__max_wal_size: 1GB
  PG_CONF__max_connections: "103"   # the clients' pools, plus 3 for superusers
```

The first four are upstream's own defaults. `max_connections` has no small
value: set it to the sum of the connection pools that use the database, which
for a multi-service client can be more than 60, plus 3. Postgres keeps the last
3 slots for superusers (`superuser_reserved_connections`), so at 100 the
roles without `SUPERUSER` get 97 between them.

`shm_size` does not belong in this list. `shared_buffers` is not allocated
from `/dev/shm`; Postgres puts dynamic shared memory there, mostly parallel
queries' working memory. Both this config and the baked one start under
Docker's 64 MB default.

### Memory a backend keeps

The image sets glibc's malloc thresholds in its environment:

```text
GLIBC_TUNABLES=glibc.malloc.mmap_threshold=131072:glibc.malloc.trim_threshold=131072
```

Without them a backend keeps the most memory its queries have ever allocated.
glibc's mmap threshold rises each time a large block is freed, so a later sort
or hash comes from the heap, and the heap is not returned to the system. Behind
a pooler the backends live for days and the high-water marks add up: on a
4 vCPU host with `shared_buffers=128MB` and `work_mem=16MB`, 16 busy clients
took Postgres to 6.8 GB of anonymous memory, and 2.6 GB with the thresholds
fixed at 128 KiB, at the same throughput
([#122](https://github.com/morzecrew/platform-images/issues/122)). The pooler's
size matters as much; see the pgbouncer image's
[pool size](../pgbouncer/README.md#pool-size).

`GLIBC_TUNABLES` is glibc's variable, so setting it replaces the whole value,
and an empty value gives glibc's defaults back.

### Secrets

Nothing to add here: the official entrypoint, which this image runs unchanged,
already reads `POSTGRES_PASSWORD_FILE` and upstream's other `_FILE` variables.
One difference from the [repo's secrets rule](../README.md#secrets): setting
both `POSTGRES_PASSWORD` and `POSTGRES_PASSWORD_FILE` is refused at startup
rather than letting the file win. The names are upstream's, so upstream's rule
stands (Spec 0001 row 16).

### TLS and hybrid key exchange

TLS is off until a deployment turns it on. The baked config already sets the
groups TLS 1.3 will offer (Spec 0006 row 2):

```ini
ssl_groups = 'X25519MLKEM768:SecP384r1MLKEM1024:SecP256r1MLKEM768/X25519:prime256v1'
```

Postgres's own default is `X25519:prime256v1`, which refuses a client offering
only hybrid groups. The `/` splits the list into two OpenSSL tuples:

- A client that lists any hybrid group gets one. It takes one round trip if the
  client sent that group's key share, which OpenSSL, Go and the JDK do by
  default, and two otherwise, because the server asks again with a
  HelloRetryRequest.
- A client that lists no hybrid group gets X25519 or P-256, with no retry.

Without the `/`, a client that lists X25519MLKEM768 but sends only an X25519
share is given X25519.

`ssl`, `ssl_cert_file`, `ssl_key_file` and `ssl_groups` are not in the
allowlist. Turn TLS on with a mounted fragment in `/etc/postgresql/conf.d/`.
That fragment, a `-c` flag or `ALTER SYSTEM` overrides the baked
`ssl_groups`, and a deployment that already sets its own keeps it. To require
hybrid, name only the hybrid groups and refuse TLS 1.2:

```ini
ssl = on
ssl_cert_file = '/run/secrets/server.crt'
ssl_key_file = '/run/secrets/server.key'
ssl_min_protocol_version = 'TLSv1.3'
ssl_groups = 'X25519MLKEM768:SecP384r1MLKEM1024:SecP256r1MLKEM768'
```

Both lines are needed. Hybrid groups exist only in TLS 1.3, and a TLS 1.2
client can still connect through a cipher that ignores `ssl_groups`, such as
RSA key exchange with an RSA certificate under the default `ssl_ciphers`.
Together they refuse every client that offers only classical key exchange, so
set them only once every client is known to offer hybrid. These do with their
defaults: libpq linked against OpenSSL 3.5 or later, pgJDBC on JDK 25, and
Python 3.15 on OpenSSL 3.5.

Hybrid key exchange protects the session keys against a later quantum attack
on recorded traffic. The certificate is still classical, so the server's
identity is not protected that way. The smoke test negotiates
X25519MLKEM768 with a hybrid-only client and with a client that shares only
X25519 first, and connects a classical-only client.

### The startup summary

Before the server starts, the entrypoint prints every setting any layer assigns,
with the layer that supplied it, to **stderr**:

```text
[envconf] postgres: effective non-default settings
[envconf]   source=baked        shared_buffers = 1GB                 (/etc/postgresql.conf)
[envconf]   source=baked        pg_stat_statements.max = 10000       (/etc/postgresql/conf.d/11-pg_stat_statements.conf)
[envconf]   source=mounted      temp_buffers = 12MB                  (/etc/postgresql/conf.d/50-tuning.conf)
[envconf]   source=env          work_mem = 64MB                      (PG_CONF__work_mem)
[envconf] precedence: baked < mounted < env
```

One row per setting: where a key is set by more than one layer, the row is the
value the server will use and the layer it came from. `source=baked` covers both
the bundled `postgresql.conf` and the fragments this image ships in `conf.d`;
`source=mounted` is anything else found there, which is how a fragment you
mounted is distinguished from one the build installed.

A `PG_*` variable that is neither a `PG_CONF__*` override nor one of the controls
above produces a warning naming it — a misspelled override that silently does
nothing is the failure this is here to prevent.

Two names are excluded because the base image sets them on every start:
`PG_MAJOR` and `PG_VERSION`. They belong to upstream, this image never reads
them as configuration, and a warning that fires on every container is how an
operator learns to ignore all of them. `PGDATA` is also upstream's and never
matches in the first place — the prefix checked is `PG_`, with the underscore.

## Layout

- `Dockerfile` — image build
- `rootfs/postgresql.conf` — bundled server config
- `rootfs/entrypoint.sh` — allowlist merge entrypoint
- `rootfs/allowlist.conf` — parameter names allowed for `PG_CONF__*` env overrides (also copied to `/etc/postgresql/allowlist.conf`)
