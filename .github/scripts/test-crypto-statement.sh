#!/usr/bin/env bash
# Checks crypto-statement.py against fixture JSON: an index with linux/amd64
# and linux/arm64 image manifests and their attestation manifests, each
# manifest's raw JSON, and census reports. See Spec 0007 row 3.
#
# Invoked as: test-crypto-statement.sh
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SCRIPT="${HERE}/crypto-statement.py"
WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

# Writes ${WORK}/index.json, ${WORK}/index3.json (with darwin/arm64 too), one
# manifest file per platform, named by its digest's hex, and the reports:
# <os>-<arch>.json for each platform, plus the bad ones the cases below use.
python3 -I - "${WORK}" <<'PY'
import hashlib, json, os, sys

work = sys.argv[1]
def write(name, data):
    with open(os.path.join(work, name), "wb" if isinstance(data, bytes) else "w") as f:
        f.write(data)

def report(platform, image_id, target="xray", violations=()):
    return {"schema": "morze.crypto-capability.v1", "target": target, "platform": platform, "image_id": image_id,
            "go": [{"path": "/usr/local/bin/xray", "hybrid_kex_default": "on"}],
            "policy": {"violations": list(violations), "exceptions_applied": [], "expired": []}}

entries = {}
for os_, arch in (("linux", "arm64"), ("linux", "amd64"), ("darwin", "arm64")):
    config = "sha256:" + hashlib.sha256(f"config {os_}/{arch}".encode()).hexdigest()
    raw = (json.dumps({"schemaVersion": 2, "config": {"digest": config}, "layers": []}) + "\n").encode()
    digest = "sha256:" + hashlib.sha256(raw).hexdigest()
    write(digest[7:], raw)
    write(f"{os_}-{arch}.json", json.dumps(report(f"{os_}/{arch}", config[7:])))
    entries[f"{os_}/{arch}"] = (digest, config, raw)
    with open(os.path.join(work, "platforms"), "a") as f:
        f.write(f"{os_}/{arch} {digest} {config}\n")

def attestation(digest):
    return {"digest": "sha256:" + hashlib.sha256(digest.encode()).hexdigest(),
            "platform": {"os": "unknown", "architecture": "unknown"},
            "annotations": {"vnd.docker.reference.type": "attestation-manifest", "vnd.docker.reference.digest": digest}}

def index(platforms):
    manifests = []
    for p in platforms:
        os_, arch = p.split("/")
        manifests.append({"digest": entries[p][0], "platform": {"os": os_, "architecture": arch}})
        manifests.append(attestation(entries[p][0]))
    return json.dumps({"schemaVersion": 2, "manifests": manifests})

# linux/arm64 listed first, so the predicate's order has to come from sorting.
write("index.json", index(["linux/arm64", "linux/amd64"]))
write("index3.json", index(["linux/arm64", "darwin/arm64", "linux/amd64"]))
amd64, arm64 = entries["linux/amd64"], entries["linux/arm64"]
write("extra.json", json.dumps(report("linux/riscv64", "0" * 64)))
write("twin.json", json.dumps(report("linux/amd64", amd64[1][7:])))
write("config.json", json.dumps(report("linux/amd64", arm64[1][7:])))
write("platform.json", json.dumps(report("linux/arm64", amd64[1][7:])))
write("target.json", json.dumps(report("linux/amd64", amd64[1][7:], target="mihomo")))
write("violation.json", json.dumps(report("linux/amd64", amd64[1][7:], violations=[
    {"path": "/usr/local/bin/xray", "reason": "its DefaultGODEBUG turns X25519MLKEM768 off, and no exception names it"}])))
# The same config digest in other bytes: only the hash check can refuse it.
write("tampered", amd64[2].replace(b"{", b"{ ", 1))
PY

while read -r platform digest config; do
	case "${platform}" in
	linux/amd64) AMD64="${digest}" AMD64_CONFIG="${config}" ;;
	linux/arm64) ARM64="${digest}" ;;
	darwin/arm64) DARWIN="${digest}" ;;
	esac
done <"${WORK}/platforms"
MANIFESTS=(--manifest "${AMD64}=${WORK}/${AMD64#sha256:}" --manifest "${ARM64}=${WORK}/${ARM64#sha256:}")

# run <name> <expected exit> [args...]: the statement is ${WORK}/out-<name>.json
run() {
	local name="$1" want="$2"
	shift 2
	local rc=0
	GITHUB_SHA=abc123 python3 -I "${SCRIPT}" --target xray --out "${WORK}/out-${name}.json" "$@" \
		>"${WORK}/${name}.out" 2>&1 || rc=$?
	[ "${rc}" = "${want}" ] || { cat "${WORK}/${name}.out" >&2; fail "${name}: exit ${rc}, expected ${want}"; }
	if [ "${want}" != 0 ]; then
		[ ! -e "${WORK}/out-${name}.json" ] || fail "${name}: a statement was written on failure"
		grep -q '^FAIL: Spec 0007 row 3: xray: ' "${WORK}/${name}.out" || fail "${name}: no FAIL line says why"
	fi
}

run ok 0 --index "${WORK}/index.json" "${MANIFESTS[@]}" \
	--report "${WORK}/linux-amd64.json" --report "${WORK}/linux-arm64.json"
python3 -I - "${WORK}/out-ok.json" "${AMD64}" "${AMD64_CONFIG}" "${ARM64}" <<'PY' || fail "ok: the predicate"
import json, sys
s = json.load(open(sys.argv[1]))
amd64, amd64_config, arm64 = sys.argv[2:]
assert set(s) == {"schema", "target", "source_commit", "platforms"}, s.keys()
assert (s["schema"], s["target"], s["source_commit"]) == ("morze.crypto-statement.v1", "xray", "abc123"), s
assert [p["platform"] for p in s["platforms"]] == ["linux/amd64", "linux/arm64"], "sorted, attestations skipped"
first = s["platforms"][0]
assert set(first) == {"platform", "manifest", "config", "report"}, first.keys()
assert (first["manifest"], first["config"]) == (amd64, amd64_config), first
assert first["report"]["image_id"] == amd64_config.removeprefix("sha256:"), "the whole report is carried"
assert s["platforms"][1]["manifest"] == arm64
PY
echo "ok: one report per manifest gives a predicate sorted by platform, attestation manifests skipped"

run missing 1 --index "${WORK}/index.json" "${MANIFESTS[@]}" --report "${WORK}/linux-amd64.json"
run extra 1 --index "${WORK}/index.json" "${MANIFESTS[@]}" \
	--report "${WORK}/linux-amd64.json" --report "${WORK}/linux-arm64.json" --report "${WORK}/extra.json"
run twice 1 --index "${WORK}/index.json" "${MANIFESTS[@]}" \
	--report "${WORK}/linux-amd64.json" --report "${WORK}/linux-arm64.json" --report "${WORK}/twin.json"
grep -q 'linux/amd64 .*: 2 reports match config' "${WORK}/twice.out" || fail "twice: not refused as two reports for one manifest"
for bad in config platform target violation; do
	run "${bad}" 1 --index "${WORK}/index.json" "${MANIFESTS[@]}" \
		--report "${WORK}/${bad}.json" --report "${WORK}/linux-arm64.json"
done
echo "ok: a missing, extra or doubled report, a config, platform or target mismatch, and a violation each refuse"

run no-manifest 1 --index "${WORK}/index.json" --manifest "${ARM64}=${WORK}/${ARM64#sha256:}" \
	--report "${WORK}/linux-amd64.json" --report "${WORK}/linux-arm64.json"
run tampered 1 --index "${WORK}/index.json" --manifest "${AMD64}=${WORK}/tampered" \
	--manifest "${ARM64}=${WORK}/${ARM64#sha256:}" --report "${WORK}/linux-amd64.json" --report "${WORK}/linux-arm64.json"
echo "ok: a manifest with no file, or a file that does not hash to its digest, refuses"

run darwin-missing 1 --index "${WORK}/index3.json" "${MANIFESTS[@]}" \
	--manifest "${DARWIN}=${WORK}/${DARWIN#sha256:}" --report "${WORK}/linux-amd64.json" --report "${WORK}/linux-arm64.json"
run darwin 0 --index "${WORK}/index3.json" "${MANIFESTS[@]}" --manifest "${DARWIN}=${WORK}/${DARWIN#sha256:}" \
	--report "${WORK}/linux-amd64.json" --report "${WORK}/linux-arm64.json" --report "${WORK}/darwin-arm64.json"
python3 -I -c "
import json, sys
assert [p['platform'] for p in json.load(open(sys.argv[1]))['platforms']] == ['darwin/arm64', 'linux/amd64', 'linux/arm64']
" "${WORK}/out-darwin.json" || fail "darwin: three platforms"
echo "ok: a three-platform index needs three reports"

echo "PASS: crypto statement"
