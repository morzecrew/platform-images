# Spec 0007 — each promoted index carries a signed TLS census

- **Status:** ✅ Complete
- **Scope:** design; change feat(ci). Moved from torve's `S-0007`.
- **Related:** depends on Spec 0001, Spec 0006; informed by Spec 0005

---

## 1. Summary

The crypto census that Spec 0006 put in bake.yaml also gates publish.yaml, and each promoted index gets a signed statement of what it found.

Each publish leg runs the census on the digest it pulled back and smoke-tested. A Go binary with hybrid key exchange switched off and no exception stops the leg before promote sees the digest, so a scheduled rebuild cannot promote it. An exception past its review date warns there instead of failing, because one failed leg holds back every image's rebuild; pull requests still fail on it. xray's darwin/arm64 manifest is read in its arm64 leg, from the files that leg already unpacks for the Mac. The attest job then builds one predicate per index from the legs' reports. It matches each report to a platform manifest by the manifest's config digest, and signs the predicate with `actions/attest` beside Spec 0005's provenance, under the predicate type `https://github.com/morzecrew/platform-images/crypto-statement/v1`. A consumer checks it with one `gh attestation verify` command.

The signature is Spec 0005's: Sigstore, bound to publish.yaml on main, and classical. What the census reads, its policy on pull requests and bake.yaml's report stay as Spec 0006 left them.

## 2. Motivation

Spec 0006 left this out of scope: "The report describes the image bake.yaml built, not the digest publish.yaml pushes. Binding it to the index digest and attesting it belongs beside Spec 0005's attestation."

Three gaps follow from that, measured on main at fbd9470:

- **Nothing reads what a scheduled rebuild promotes.** bake.yaml runs on pull requests. publish.yaml runs on pushes to main and weekly, and the weekly run builds with `--no-cache` to pick up rebuilt base layers (Spec 0001 row 8). `grep -c census .github/workflows/publish.yaml` is 0. A rebuild can change a binary's TLS defaults without any pull request: postgres's `gosu` comes from the base image, and mihomo is an upstream binary whose digest `follow-digest.yaml` moves.
- **The report is not evidence for the image a consumer pins.** It is an unsigned workflow artifact that expires. It describes an OCI export loaded into Podman on a pull request's runner, and nothing leads from a published digest to it.
- **xray's darwin manifest has no report at all.** Its index holds linux/amd64, linux/arm64 and darwin/arm64, and bake.yaml's census reads only the linux legs.

The pieces exist. Measured on 2026-12-05:

- For a digest pulled from ghcr.io, Podman's image ID equals the config digest in that platform manifest. acme-dns:2.0.2 on amd64 gave `0a7a2fc097c9…` both from `podman image inspect --format '{{.Id}}'` and from `imagetools inspect --raw` on the manifest. A report that records the image ID is therefore tied to its manifest by content.
- Called directly on xray's darwin/arm64 binaries, which are Mach-O 64-bit files (`cffaedfe`), the census's `go_buildinfo` reads them through its whole-file fallback, and both xray and xray-entrypoint report go1.27.4 with hybrid on. A census run never reaches them, because `census()` opens only ELF files.
- `actions/attest` at the pinned v4.2.2 takes `predicate-type` and `predicate-path`, up to 16 MB. `gh attestation verify` takes `--predicate-type`.

## 3. Current state

- `.github/workflows/publish.yaml` `build` runs one leg per target and linux architecture. Each leg builds with bake, pushed by digest with its tags cleared, then pulls that digest back with Podman and runs `images/<t>/smoke.sh` on it. Only then does it write the digest to the `digest-<arch>-<target>` artifact, retained one day. xray's arm64 leg also builds the darwin/arm64 manifest, unpacks it with BuildKit into `/tmp/xray-darwin/root`, and hands a tarball to the `darwin` job, the manifest's smoke test on macOS.
- `promote` runs only when every leg of `build` succeeded (`needs.build.result == 'success'`), and the build matrix keeps the default `fail-fast`, so one failed leg cancels the others and promotes nothing. promote checks each leg's SBOM and provenance and pushes each index with `imagetools create`. It outputs `subjects`, a list of target, name and index digest.
- `attest` runs one job per subject and signs SLSA provenance for the index with `actions/attest`, `push-to-registry: true` (Spec 0005). It has no checkout. Its permissions are `contents: read`, `packages: write`, `id-token: write` and `attestations: write`.
- bake.yaml's target legs run the census after the Podman load and upload `crypto-capabilities-<target>-<runner>` (Spec 0006 row 7). The report's fields are `schema` (`morze.crypto-capability.v1`), `target`, `platform`, `source_commit`, `image_id` and the findings, ending in `policy`. The census exits 1 on a violation, and Spec 0006 row 6 counts an exception past its review date as one.
- `.github/scripts/crypto-census.py` `census()` opens ELF files and a JDK `release` file and skips everything else. `go_section` returns the whole file for data it cannot read as ELF.
- cleanup-images' action keeps an index's referrers, which is how Spec 0005's bundle survives the weekly cleanup.

## 4. Goals / Non-goals

**Goals**

- Every platform manifest of every promoted index has a census report, and one signed statement whose subject is the index digest holds them all.
- No index is promoted with a Go binary whose default turns X25519MLKEM768 off and that no exception names. This holds for pushes and for scheduled rebuilds. An exception past its review date fails a pull request and only warns in publish (row 1).
- A consumer verifies the statement and reads the reports with one `gh attestation verify` command.

**Non-goals**

- A post-quantum signature on the statement. It waits for the program's release trust (M2), as Spec 0006 said.
- Changing what the census reads (Spec 0006 row 5), its policy on pull requests (Spec 0006 row 6), or bake.yaml's report (Spec 0006 row 7).
- Key exchanges outside TLS: xray's, mihomo's and openflux's proxy protocols are another document's.
- Verifying the statement at deploy time. That is a consumer's policy.

## 5. Design

### 5.1 scope

| Phase | Owns | Settles |
|---|---|---|
| 1 | `crypto-census.py` reads Mach-O and takes `--warn-expired`, `crypto-statement.py` assembles a predicate, and their tests | row 1 and row 2 (the census halves), row 3 |
| 2 | publish.yaml gates on the census and signs the statement, and README.md says how to verify it | row 1, row 2, row 4, row 5 |

### 5.2 publish-gate

The census moves to where promotion is decided. In each linux leg of publish.yaml's `build`, the step that has just run `smoke.sh` on `<repo>@<digest>` exports that image and runs the census on it, with the same exceptions file bake.yaml uses. A Go binary with hybrid off and no exception exits 1, so the leg fails before it writes the digest. promote needs every leg, so no index is pushed that run, and the tags keep naming the last good ones.

An exception past its review date is handled differently, with a new `--warn-expired` flag. In publish.yaml it prints a `WARN:` line and is recorded under `policy.expired`, and the leg passes. Failing would hold back the rebuild of every image, base-layer fixes included, over a date in a file. Pull requests that build the target still fail on it (Spec 0006 row 6), and Renovate's version updates build postgres and mihomo often. The owner chose this over failing (Q-1).

### 5.3 darwin

xray's darwin/arm64 manifest never runs on Linux, but its files are already on the arm64 runner: the leg unpacks them with BuildKit for the Mac. The census runs there, before the tarball is handed on. For it to see them, `census()` also opens Mach-O 64-bit files, and `go_section` looks for their `__go_buildinfo` section before it falls back to the whole file, as Go's reader does. The report's `image_id` is the darwin manifest's config digest, read with `imagetools inspect --raw`, since no Podman image exists for it.

### 5.4 statement

`.github/scripts/crypto-statement.py` turns one index and its legs' reports into one predicate:

```json
{"schema": "morze.crypto-statement.v1", "target": "xray", "source_commit": "<sha>",
 "platforms": [{"platform": "darwin/arm64", "manifest": "sha256:…", "config": "sha256:…", "report": {…}},
               {"platform": "linux/amd64", …}, {"platform": "linux/arm64", …}]}
```

It reads the index with `imagetools inspect --raw`, skips attestation manifests, and reads each remaining manifest's config digest. Each manifest needs exactly one report with the same platform, target and image ID. A missing report, a report that matches no manifest, two reports for one manifest, or a report whose policy lists a violation fails the job before anything is signed.

The attest job then signs it as `https://github.com/morzecrew/platform-images/crypto-statement/v1` with the subject the index digest, beside the provenance Spec 0005 already signs.

### 5.5 verification

```sh
gh attestation verify oci://ghcr.io/morzecrew/xray@sha256:… --owner morzecrew \
  --signer-workflow morzecrew/platform-images/.github/workflows/publish.yaml --source-ref refs/heads/main \
  --predicate-type https://github.com/morzecrew/platform-images/crypto-statement/v1 --format json \
  >verified.json &&
  jq '.[0].verificationResult.statement.predicate.platforms[] | {platform, go: .report.go}' verified.json
```

The `&&` keeps a failed verification failing: piped straight into `jq`, empty input would let the whole command exit 0.

The statement says what the census read in each platform's files: Go defaults, libssl links, banners, Rust crates, the JDK. It does not say what any protocol negotiates on the wire. The smoke tests show that, and they gate promotion, but they are not signed.

## 6. Tests

- `.github/scripts/test-crypto-statement.sh` builds fixture JSON: an index with two image manifests and their two attestation manifests, each manifest's raw JSON with a config digest, and one report per platform. It checks the happy path: a predicate sorted by platform, attestation manifests skipped, and each entry's manifest and config right. Then one case each, which must exit non-zero and write nothing: a missing report, an extra report, two reports for one manifest, a config mismatch, a platform mismatch, a target mismatch, and a report carrying a violation. A third, darwin/arm64 manifest checks that a three-platform index needs three reports. bake.yaml's plan job runs it beside `test-crypto-census.sh`.
- `test-crypto-census.sh` checks `--warn-expired`: an expired exception exits 0 with a `WARN:` line, records it under `policy.expired` and not under `violations`, and a hybrid-off binary with no exception still exits 1. Without the flag, the expired case still exits 1.
- `test-crypto-census.sh` gains Mach-O fixtures: a 64-bit Mach-O whose `__go_buildinfo` section holds a `tlsmlkem=0` header after an earlier, complete decoy, and one without the section, read through the whole-file fallback. Each must report its own defaults.
- After the first publish run, `gh attestation verify` with the predicate type succeeds for one linux-only index and for xray, and the predicate lists two and three platforms. This runs by hand, as Spec 0005's first verification did.

## 7. Docs

- `README.md`'s "Post-quantum key exchange" section says each promoted index carries the signed census statement and gives the verify command of `verification`. It says what the statement covers and what it does not, and that its signature is Sigstore's classical one.
- The new steps in publish.yaml carry comments citing their rows.

## 8. Out of scope

- **Signing bake.yaml's reports.** They describe images a pull request builds and nobody pulls.
- **One statement per platform manifest.** Consumers pin the index, and the predicate names each platform's manifest digest already.
- **Signing what the smoke tests negotiate.** Their handshakes gate promotion, but turning them into a predicate needs a shared handshake harness, which Spec 0006 left out of scope.

## 9. Risks

- A Go binary that turns hybrid off with no exception stops the whole run, not only its target, because promote needs every leg. That is the gate working, and the scheduled run's failure issue names it, but every image misses that week's rebuild until a pull request adds an exception or fixes the binary.
- With `--warn-expired`, an exception past its review date warns on the schedule and can sit there until a pull request builds its target. Today that is postgres, postgres-pgvector and postgres-cron for `gosu`, and mihomo, all dated 2027-06-04.
- If the attest step fails, an index stays promoted without its census statement until the failed job is re-run. The reports are kept seven days so that a re-run within a week can still find them.
- cleanup-images has to keep a second referrer of each index. That is checked with a dry run after the first publish run, as Spec 0005's was.
- The attest job gains a checkout and an artifact download, which adds seconds per target.

## 10. Alternatives

- Run the census in the attest job, on each platform manifest pulled back from the promoted index. Rejected because By then promote has already moved the tags, so a violation can no longer stop anything. The gate has to run before promote.
- Sign one statement per platform manifest. Rejected because Consumers pin the index. Three subjects for xray would triple the signing calls, and a verifier would have to pick the right platform's statement.
- Fail publish.yaml on an exception past its review date, as pull requests do. Rejected because promote needs every leg, so one expired date would hold back the rebuild of every image, base-layer fixes included, until a pull request moved it. Pull requests already fail on it. The owner chose to warn (Q-1).
- Attach the report to the image as a BuildKit attestation at build time. Rejected because BuildKit's attestations are unsigned (Spec 0001 row 5), and the census needs the built image, which a build step does not have.

## 11. Questions torve left open

- **Q-1.** row 1 has publish.yaml only warn about an exception past its review date, and leaves failing on it to pull requests. Should publish.yaml fail on it instead? Failing forces the review even when no pull request builds the target. But promote needs every leg, so it would hold back every image's rebuild, base-layer fixes included, until a pull request renewed or removed the exception. The recommendation was to warn, and the owner agreed.

## 12. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

Each row's rationale, as torve recorded it:

- **Row 1.** Promotion is where an image becomes something a consumer pulls, and pull requests do not cover rebuilds. A binary with hybrid off and no exception, which bake.yaml refuses, is refused by publish.yaml too. Expiry is a review reminder, not a finding about the image, and failing on it there would stop every image at once. Cites Spec 0006 row 6, Spec 0001 row 6, Spec 0001 row 8.
- **Row 2.** The darwin files are already on the arm64 runner, and Go puts its build info in a named section on Mach-O just as it does on ELF. A darwin-only reader elsewhere would duplicate the census. Cites Spec 0006 row 5, Spec 0001 row 9.
- **Row 3.** The config digest is content-addressed and is already in each report as Podman's image ID, so the binding needs no new field and does not trust artifact names. Cites Spec 0006 row 5.
- **Row 4.** The attest job already holds the only `id-token: write` and runs once per index after promote, which is when the index digest exists. Cites Spec 0005.
- **Row 5.** Spec 0006 row 1's wording rule applies to the statement too: it is evidence about binaries, and its signature is classical. Cites Spec 0006 row 1.

This spec was moved from torve's `.torve/specs/S-0007/` at commit 8b4bc48. Each row's amendment history stays in git there.
