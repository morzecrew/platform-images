# Spec 0001 — Standing decisions

- **Status:** ✅ Complete
- **Scope:** convention. Moved from torve's `S-0001`.
- **Related:** none

---

## 1. Summary

The rules platform-images is governed by today, read from its RFCs, its execution log and the tree, as rows torve can hand a task.

Every row is ASSUMED until the owner grades it. Each row's rationale names its source and the grade that source gave it. The last question lists the rows whose RFC grade was LOCKED and whose boundary the history shows defended.

## 2. Motivation

torve hands a task the rows of accepted documents, graded and with paths. This repository's decisions live in the decision tables of nine RFCs and in a 3,300-line execution log, which torve cannot read as rows. A task minted today inherits nothing, and the silence check has no paths to watch.

## 3. Current state

`rfcs/` at 9c0d6f7: 0001, 0002, 0003, 0004 and 0006 complete, 0009 in progress, 0005 and 0007 drafts, and 0008 superseded. Each has a `| # | Grade | Decision |` table. `rfcs/EXECUTION-LOG.md` records every departure from those tables, wave by wave. Its classes are discovery, spec-gap, drift and irreducible, and each entry carries a proposed row the author ratifies by merging. Waves 10 to 14 have no reconciliation table, so what they settled is held in the tree with no RFC row. torve's gates check what needs no Docker daemon. `torve survey --last 40` replays the last 40 landings, and none fires a gate.

## 4. Goals / Non-goals

**Goals**

- Every rule an agent editing this tree must respect, as a row with the narrowest paths that hold it.
- The RFC rows that govern today's tree carried over, with their source and grade named.
- What waves 10 to 14 settled without a row, put in front of the owner.

**Non-goals**

- Grading: every row is ASSUMED, and LOCKED is the owner's call (Q-7).
- Retiring `rfcs/` or rewriting its tables: the RFCs stay the record of how each design was reached.
- The draft RFCs 0005 and 0007, and the superseded 0008 except its Python-pair coupling (row 22).
- Phasing: this document governs; work goes in later documents.

## 5. Design

### 5.1 sources

A row's rationale cites its source as `RFC NNNN row N`, meaning that RFC's decision table, which the RFCs also call "decision N". It cites an execution-log entry by the log's own id with the hyphen dropped: `D073` is the log's departure numbered 073 and `A48` its self-audit entry 48. torve reads a hyphenated `D-n` or `A-n` as this document's own row or amendment. The log's review (`R-n`) and earlier-wave (`W-n`) ids keep their hyphen. A row whose RFC grade differs from what the tree holds says so.

### 5.2 checks

The checks a row can name today are the ones a sandbox runs without a daemon:
- `sh shared/test/run.sh -v`, the env-config helper's suite;
- `docker buildx bake --print`, which resolves the bake file;
- `python3 .agents/skills/rfc-writer/scripts/rfc_index.py check`.

The smoke and extension tests build and run images. They become checks when torve's gates sandbox gets a Docker daemon.

## 6. Tests

None: this document records what the tree already holds, and its checks are the gates the repository already runs.

## 7. Out of scope

- The drafts RFC 0005 (OpenTelemetry Collector) and RFC 0007 (ClickHouse), which `images/README.md` records as refused on 2026-08-12.
- Dated-tag retention (RFC 0002 §8), which no row owns.

## 8. Risks

A row carried from an RFC may say what the RFC said while the tree has moved on. Where the tree and the RFC disagree, the row states the tree and its rationale names the disagreement; Q-1 to Q-6 are the ones that need the owner.

## 9. Questions torve left open

- **Q-1.** RFC 0001 row 4 (LOCKED) says `_FILE` covers every secret, while row 1 leaves `POSTGRES_PASSWORD` to upstream. The tree holds the narrowed form (row 16): image-owned and declared names only. Self-audit entry A21 has asked the author to narrow row 4 since 2026-08-17. Narrow it?
- **Q-2.** `ALTER SYSTEM` in postgres and `CONFIG REWRITE` in valkey form a fourth configuration layer that RFC 0001 row 3 (LOCKED) does not name (W-3, D045). Should postgres ship `-c allow_alter_system=off`?
- **Q-3.** Waves 10 to 14 have no reconciliation table. Several outcomes are held in the tree with no RFC row; this document carries them as row 9, row 10, row 16, row 22, row 23 and row 24: - arm64 everywhere (D057, D058); - the exit-78 `_FILE` contract (D063, D065, D071); - the two-layer `build-uv-app` (D067); - patch-tag-only Renovate (D073); - the WAF include guard (D074). Are these rows the reconciliation, or does each wave still owe its table?
- **Q-4.** RFC 0002 §4 and §8 still list arm64 as a non-goal, but the tree builds, smokes and publishes both platforms (row 9). Amend the RFC text, or let row 9 stand as the record?
- **Q-5.** Some docs contradict the tree. When docs and tree disagree, which wins? - `images/README.md` calls the D018 redaction and the D022 aliases "proposed",
  though the wave-5 reconciliation ratified them in #31.
- `images/README.md` says a missing `smoke.sh` goes silently unsmoked, though CI
  now fails on it.
- The schedule comment in `publish.yaml` contradicts that file's concurrency block. The draft states the tree. Should those docs be fixed in a follow-up document?
- **Q-6.** `rfcs/INDEX.md` lists 0005 and 0007 as drafts, while `images/README.md` records both images as refused on 2026-08-12. Mark them refused?
- **Q-7.** Which rows become LOCKED? The candidates are the rows whose RFC grade was LOCKED and whose boundary the execution log shows defended: - row 2, row 4, row 5, row 6 and row 8: admission, tags, attestations, the publish gate
  and registry mutation;
- row 12 to row 15: naming channels, allowlist, collisions and precedence; - row 19 to row 21: the postgres extensions, the valkey defaults and the npm-builder
  contract.
row 16 is LOCKED in its RFC but under review (Q-1). row 18 is LOCKED in its RFC but only held consistently, never defended.

## 10. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

Each row's rationale, as torve recorded it:

- **Row 1.** README §Layout and images/README.md touchpoints 1 and 9; RFC 0004 row 18 (ASSUMED). Defended: D042, where CI skipped variants and publish refused them; bake.yaml now fails on a missing script. images/README.md still says "silently unsmoked" and "omit rootfs, e.g. Flyway", both stale.
- **Row 2.** RFC 0002 row 16 (LOCKED). Defended: R-4 (stale docs), R-25 (one description wrong for two variants), A38 (a missing admissions row).
- **Row 3.** README §Layout; RFC 0004 row 17 and RFC 0009 row 9 (ASSUMED). Defended: D072, where six `ARG` defaults and READMEs lagged; R-7 led to D041. Nothing syncs the defaults.
- **Row 4.** RFC 0002 rows 1, 11 and 17 (LOCKED); row 6 superseded. Defended: D002 and then D009, `run_id` alone, caught by both reviewers on #27. README still writes the loose form `-<run>`.
- **Row 5.** RFC 0002 rows 2, 4 and 13 (LOCKED) and 15 (ASSUMED). Defended: row 13, where the shorthand was silently dropped; R-45, where promotion now asserts a mode=max `buildConfig` and an SPDX SBOM on each leg.
- **Row 6.** RFC 0002 rows 10 and 20 (LOCKED); log D058. Defended: D010 rejected the OCI-layout sketch; D060; R-45; R-46.
- **Row 7.** RFC 0002 row 22 (ASSUMED) and row 20's consequence. Defended: R-10, where the docs still advertised the old publish (#28).
- **Row 8.** RFC 0002 row 21 (ASSUMED) and rows 3, 8 and 12 (LOCKED). Defended: R-9, where separate groups left the cron offset covering one of four interleavings. publish.yaml's schedule comment still says the offset is the only thing (Q-5).
- **Row 9.** Execution-log D057 and D058 (discovery, ungraded). RFC 0002 §4 and §8 still list arm64 as a non-goal (Q-4). Defended: the arm64 leg found D060 and D061.
- **Row 10.** Execution-log D066 (drift: a `shared/`-only pull request ran nothing), R-44 (the required check never existed, so Renovate pull requests were merged by hand), A45 (a value interpolated into `run:`), R-50.
- **Row 11.** RFC 0002 rows 5 and 18 and RFC 0004 row 18 (ASSUMED). Defended: R-2, R-3, R-8 (found by sabotage), A22.
- **Row 12.** RFC 0001 rows 1 and 20 (LOCKED) and 22 (ASSUMED). Defended: D022, a conflict inside the RFC that the author decided at the plan gate.
- **Row 13.** RFC 0001 rows 2, 9 and 15 (LOCKED) and 10 and 24 (ASSUMED). Defended: A11 (drift: LOCKED row 9 was never built, then fixed).
- **Row 14.** RFC 0001 rows 11 and 12 (LOCKED) and 21 (ASSUMED); log D016. Defended: R-12 (drift: a newline in a caddy value added a server block); D016 (`eval` misread dashed names); the wave-5 sabotage pass, where removing the collision refusal fails the tests.
- **Row 15.** RFC 0001 rows 3, 8 and 13 (LOCKED) and 14, 16, 18 and 23 (ASSUMED). The tree departs from "one order in every image" for postgres and caddy (Q-2). Defended: A7, R-23 and D036, each drift fixed.
- **Row 16.** RFC 0001 row 4 (LOCKED, under review: Q-1) and RFC 0006 row 4 (LOCKED); log D063, D065, D071. Defended: D064 (drift: a directory gave an empty secret), R-48 (NUL), R-49 (FIFO race), R-51 (check-then-read race).
- **Row 17.** RFC 0001 rows 6 and 7 (ASSUMED); shared/README.md. Held consistently: caddy, flyway, postgres and valkey each declare the context.
- **Row 18.** RFC 0001 row 5 (LOCKED). Held consistently, never defended. caddy's Dockerfile installs `gettext` (envsubst) "for hooks", which is in tension with it.
- **Row 19.** RFC 0004 rows 1 to 4, 7, 10 and 13 (LOCKED) and 14, 16 and 17 (ASSUMED). Defended: A1, A2, R-7 (led to D041), D040 (the label lied under `--set`), R-25.
- **Row 20.** RFC 0006 rows 1, 2, 4 and 6 (LOCKED), 7 and 8 (ASSUMED), 9 and 10 (decided). Defended: A8 (a fragment bypassed the refusal).
- **Row 21.** RFC 0009 rows 1 to 4 and 11 (LOCKED) and 5 to 10 and 12 to 14 (ASSUMED); the RFC is in progress. Defended: R-28 and R-29 (a stale bundle shipped), A41 (Node automerge), D048 (the Node 22 premise was false), D052.
- **Row 22.** Execution-log D059, the Python half of RFC 0008 §5.4 kept through its supersession (ungraded). Defended: D059 measured a 3.14.8 builder against a 3.14.6 runtime. The bake's validation block rejects anything but an exact patch.
- **Row 23.** Execution-log A42 (a comment gap unhooked python-distroless), D072, D073 (drift: an RC shipped as valkey 9.2).
- **Row 24.** Execution-log D068 (drift: the WAF ran without CRS), D070 (drift: a second, smaller body cap), D074 (ungraded).
- **Row 25.** RFC 0003 rows 1, 2, 3, 6, 9 and 10 (LOCKED) and 4, 5, 11 and 12 (ASSUMED). Defended: A38 (a missing row), R-35 and A48 (the scan searched names that never existed), A47.

This spec was moved from torve's `.torve/specs/S-0001/` at commit 8b4bc48. Each row's amendment history stays in git there.
