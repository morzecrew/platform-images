# Spec 0002 — Service images and the drift CI cannot see

- **Status:** ✅ Complete
- **Scope:** design; change feat(images). Moved from torve's `S-0002`.
- **Related:** depends on Spec 0001

---

## 1. Summary

Two new images, rustfs and pgbouncer, each admitted by route 2. Two repairs to what the bake publishes: Dockerfile `ARG` defaults that drifted from the bake with nothing to notice, and a python-distroless that stopped publishing its minor tag and copies bookworm libraries into a trixie runtime.

It is the first document torve serves on this repository. The four phases are sized for one night, and phases 1 and 2 share no file, so two workers can run them side by side.

## 2. Motivation

A scan of the morzecrew projects on 2026-10-21 found two services run from upstream images in two or more active projects, configured apart: RustFS in eis-backend and erp-backend, and edoburu's PgBouncer in eis-backend, erp-backend and the erp-standalone bundle. MinIO, which the bundle and morze-crm-backend still name, can no longer be pulled. The same scan found three projects pinned to `python-distroless:3.14`, a tag that has not moved since 2026-08-01, and two Dockerfiles whose `ARG` defaults no longer match what the bake builds.

## 3. Current state

Nine targets in `docker-bake.hcl`, none for object storage or connection pooling. `bake.yaml` builds and smoke-tests every target through the bake, which overrides every `ARG` default, so a drifted default is invisible to CI. python-distroless publishes only `3.14.8`. torve serves this repository at 0.6.0 with a nested Docker daemon per sandbox; `bake-smoke` builds and smoke-tests the targets a candidate touches and is blocking from this document on.

## 4. Goals / Non-goals

**Goals**

- rustfs and pgbouncer images a consumer can switch to by changing its `image:` line and renaming its environment.
- A CI check that fails when a Dockerfile's `ARG` default and the bake disagree.
- `python-distroless:3.14` moving again, and its copied libraries matching its runtime's Debian.

**Non-goals**

- Switching any consumer to the new images. That work lives in each consumer's repository.
- A Temporal image: three projects run it apart, but it is the largest of the candidates and deserves its own document.
- Creating buckets in the rustfs image: every consumer creates its own at startup (row 7).
- Accepting edoburu's unprefixed names in the pgbouncer image as aliases.
- An RFC under `rfcs/` for either image: this document is their design record.

## 5. Design

### 5.1 phases

| Phase | Owns | Runs beside |
|---|---|---|
| 1 | `.github/scripts/arg-defaults*.sh`, `bake.yaml`, flyway's and uv-builder's Dockerfiles | 2 |
| 2 | python-distroless, its bake target, the root README | 1 |
| 3 | `images/rustfs/`, the bake, cleanup, both READMEs | — |
| 4 | `images/pgbouncer/`, `shared/`, the bake, cleanup, both READMEs | — |

Phases 2, 3 and 4 all edit `docker-bake.hcl` and the READMEs, so the planner runs them one at a time. No phase waits on another by declaration.

### 5.2 judging

`bake-smoke` is the judge of every phase that touches an image: it builds each bake target the candidate touches on the task's nested daemon and runs its `smoke.sh`, as `bake.yaml` does. A phase's acceptance names only what that gate does not: the static checks over its new files, its test script, and the bake resolving its target.

### 5.3 env-contract

Both images follow Spec 0001 row 12 to Spec 0001 row 16: curated `<PREFIX>_*` keys with defaults, allowlisted `<PREFIX>_CONF__*` passthrough, `_FILE` for the credential, a redacted startup summary and no templating. rustfs departs from Spec 0001 row 16 in one place, recorded in row 6: a credential set both as a value and as a file is refused, as upstream refuses it, rather than the file winning.

## 6. Tests

- Phase 1: `.github/scripts/test-arg-defaults.sh` against fixtures, and the script itself against the tree.
- Phase 2: python-distroless's smoke test round-trips through `zlib`, `lzma` and `bz2`.
- Phases 3 and 4: each image's `smoke.sh` asserts the refusals as much as the happy path, as Spec 0001 row 11 asks; phase 4's renderer is covered by `shared/test/`.

## 7. Docs

Each image's README carries its environment table, its passthrough rules and its health check. The root README's images table and `images/README.md`'s admissions table get a row each.

## 8. Risks

- edoburu's tags move: the local `v1.25.1-p0` runs PgBouncer 1.25.2. row 9's smoke comparison of the label with `pgbouncer --version` catches it at build time, not at pull time.
- eis-backend gives Postgres `max_connections=30` and PgBouncer a pool of 30 plus a reserve of 10. The image keeps those defaults; the consumer's switch should size them against its database.

## 9. Alternatives

- Build PgBouncer from Alpine's package rather than taking edoburu's build. Rejected because edoburu's image is what every consumer runs today, already carries psql 18 for the smoke test, and tracks PgBouncer releases within days. The image replaces only its entrypoint, so moving to Alpine's package later changes one `FROM`.
- A floating `3.14` tag for python-distroless built from a minor-valued variable, as before 420566d. Rejected because Spec 0001 row 22 needs one exact patch driving both halves of the Python pair. Tagging the minor beside the patch, as uv-builder does, gives consumers the floating tag without letting the pair drift apart.
- Per-image bake files, so that adding an image no longer edits the shared `docker-bake.hcl`. Rejected because buildx replaces a group defined in two files rather than merging it (checked on buildx 0.36.1), so CI would have to name every target. At four phases a night the serial queue costs less than that restructure.

## 10. Questions torve left open

- **Q-1.** Should the pgbouncer image also accept edoburu's unprefixed names (`DB_HOST`, `POOL_MODE`, …) with a warning, as caddy accepts its legacy names, so a consumer can switch by changing only its `image:` line?

## 11. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

Each row's rationale, as torve recorded it:

- **Row 1.** Spec 0001 row 3 keeps the `ARG` default as a hand copy of the bake value, and Spec 0001 row 23 lets Renovate edit only the bake. On 2026-10-21 two copies had drifted: flyway's `CLICKHOUSE_JDBC_VERSION` was 0.10.0 against the bake's 0.11.0 after #81, and uv-builder's `UV_VERSION` was 0.13.1 against 0.13.4. Neither was caught, because the bake overrides both and every check builds through the bake. Cites Spec 0001 row 3, Spec 0001 row 23.
- **Row 2.** The target was tagged with its version variable while that variable held a minor. 420566d (2026-08-01) made it an exact patch for uv-builder's sake, and the `3.14` tag stopped moving as a side effect. bx-backend, tb-chat-analysis and backend-template still pin `3.14`. uv-builder kept its minor tag under Spec 0001 row 22, and #76 gave it the patch tag beside it. Cites Spec 0001 row 4, Spec 0001 row 22.
- **Row 3.** The stage is `debian:bookworm-slim`, hard-coded, so Renovate does not track it. The runtime is `al3xos/python-distroless:3.14.8-debian13`, which is trixie. Docker Hub tags Debian by number as well as by suite, so the stage can follow the runtime's own `DEBIAN_VERSION` with no mapping. Cites Spec 0001 row 22.
- **Row 4.** eis-backend `compose/compose.yml:276-288` checks `/health/live` and sends logs to stdout. erp-backend `compose/compose.yml:117-129` checks `/minio/health/live` and leaves upstream's `/logs`, so its server log never reaches `docker logs`. morzer's `test/dockerlab/dockerlab.go:55-58` records `minio/minio` going silent in September 2026 and `quay.io/minio/minio` refusing every pull by 2026-09-29. Cites Spec 0001 row 25.
- **Row 5.** Probed on the local `rustfs/rustfs:1.0.1`: the console listens on 9001 by default, and the image's `RUSTFS_OBS_LOG_DIRECTORY=/logs` sends everything but three entrypoint lines to a file in the container. No consumer publishes 9001. caddy already exports curated values into upstream's names (Spec 0001 row 12). Cites Spec 0001 row 1, Spec 0001 row 12, Spec 0001 row 15.
- **Row 6.** Upstream's `/entrypoint.sh` only warns on a missing or default credential and falls back to `rustfsadmin` (lines 24, 142-153). Its `_FILE` handling exits 1 when both a value and its file are set. That departs from Spec 0001 row 16, where the file wins: for a name upstream owns and makes mutually exclusive, the execution log's A21 already found that rule cannot hold. The binary also accepts `RUSTFS_ROOT_*` and `MINIO_ROOT_*`, which upstream's script never checks. Cites Spec 0001 row 16.
- **Row 7.** Every consumer creates its own bucket at startup: eis-backend through forze's `s3_bucket_lifecycle_step` (`app/src/wire/execution.py:100`), erp-backend the same (`:183`), morze-crm-backend through ormy. `/health/ready` reports storage, IAM and lock readiness, where `/health/live` reports only that the process answers. Both, and `/minio/health/live`, return 200 without auth. Cites Spec 0001 row 13, Spec 0001 row 18.
- **Row 8.** eis-backend `compose/compose.yml:76-104`, erp-backend `compose/compose.yml:40-69` and erp-standalone `bundle/compose.yml.tpl:48-77` differ only in the tag. The local `v1.25.1-p0` runs PgBouncer 1.25.2, so that upstream tag has moved under its consumers. Cites Spec 0001 row 25.
- **Row 9.** edoburu's `/entrypoint.sh` writes `pgbouncer.ini` and the userlist only when they are absent (lines 55, 89), so `docker restart` keeps the old configuration. It has no `_FILE` for the password, and it prints values into the ini unquoted and unvalidated. psycopg prepares a statement after five executions, and in transaction mode that works only while `max_prepared_statements` is non-zero. Both tags default it to 200, which no consumer writes down. Cites Spec 0001 row 12, Spec 0001 row 14, Spec 0001 row 16.
- **Row 10.** The consumers' health check falls back to `psql` with no password, which fails under scram-sha-256. Neither existing renderer writes an ini section: `pgconf` quotes values the way `postgresql.conf` does. Cites Spec 0001 row 13, Spec 0001 row 14, Spec 0001 row 17.

This spec was moved from torve's `.torve/specs/S-0002/` at commit 8b4bc48. Each row's amendment history stays in git there.
