#!/usr/bin/env bash
# Smoke test for the geoip image. See images/geoip/README.md.
#
# No internet: the database is the program's test fixture,
# src/testdata/fixture.mmdb (documentation networks only), served as this
# month's file by a Python web server on loopback, with the container on the
# host's network. The program's own tests (run by the build) cover the
# lookups and the fetch; this covers the image: its user, its volume, its
# refusals, its summary, a fetch, its own zone1970.tab, the database kept
# across a restart, and no log line per request.
set -euo pipefail
IMAGE="${1:?usage: smoke.sh <image-ref>}"
ENGINE="${ENGINE:-podman}"
FIXTURE="$(cd "$(dirname "$0")" && pwd)/src/testdata/fixture.mmdb"
CTR="smoke-geoip-$$"
VOL="smoke-geoip-$$"
WORK="$(mktemp -d)"
# Below the ephemeral range (32768-60999), where an outgoing connection could
# hold a listener's port.
BASE=$((11000 + $$ % 20000))
WEB_PORT=${BASE}
PORT=$((BASE + 1))
MONTH="$(date -u +%Y-%m)"
PIDS=()
# A named volume, as a deployment mounts one: it starts owned as the image's
# directory is, which is what lets uid 65532 write to it under rootless.
RUN_ARGS=(--network host --read-only -e "GEOIP_PORT=${PORT}")

cleanup() {
	"${ENGINE}" rm -f "${CTR}" >/dev/null 2>&1 || true
	"${ENGINE}" volume rm -f "${VOL}" >/dev/null 2>&1 || true
	for pid in "${PIDS[@]}"; do kill "${pid}" 2>/dev/null || true; done
	rm -f "${WORK}/free/dbip-city-lite-${MONTH}.mmdb.gz" "${WORK}/httpd.log"
	rmdir "${WORK}/free" "${WORK}" 2>/dev/null || true
}
trap cleanup EXIT

fail() {
	echo "FAIL: $*"
	"${ENGINE}" logs "${CTR}" 2>&1 | tail -20 || true
	exit 1
}

expect_in() {
	# expect_in <label> <haystack> <needle>
	case "$2" in
	*"$3"*) echo "ok: $1" ;;
	*)
		echo "FAIL: $1 -- expected '$3'"
		printf '%s\n' "$2" | tail -20
		exit 1
		;;
	esac
}

where() { # where [curl args...]: the body, then the status on its own line
	curl --noproxy '*' -s -w '\n%{http_code}' --max-time 10 "$@" "http://127.0.0.1:${PORT}/where"
}

wait_log() { # wait_log <needle>
	for _ in $(seq 1 50); do
		case "$("${ENGINE}" logs "${CTR}" 2>&1)" in *"$1"*) return 0 ;; esac
		sleep 0.2
	done
	fail "no '$1' in the log"
}

# --- 1. the image -------------------------------------------------------------

VERSION="$("${ENGINE}" image inspect --format '{{index .Labels "org.opencontainers.image.version"}}' "${IMAGE}")"
[ -n "${VERSION}" ] || fail "no org.opencontainers.image.version label"
cfg="$("${ENGINE}" image inspect --format \
	'user={{.Config.User}} entrypoint={{.Config.Entrypoint}} cmd={{.Config.Cmd}} healthcheck={{.Config.Healthcheck}}' \
	"${IMAGE}")"
expect_in "runs as 65532:65532" "${cfg}" "user=65532:65532 "
expect_in "the entrypoint is the program, run by default" "${cfg}" "entrypoint=[/usr/local/bin/geoip] cmd=[run]"
expect_in "no baked HEALTHCHECK" "${cfg}" "healthcheck=<nil>"
"${ENGINE}" create --name "${CTR}" "${IMAGE}" >/dev/null
files="$("${ENGINE}" export "${CTR}" | tar -tvf -)"
"${ENGINE}" rm "${CTR}" >/dev/null
entry() { printf '%s\n' "${files}" | awk -v p="$1" '$NF == p'; }
expect_in "the program is present and root's" "$(entry usr/local/bin/geoip)" " 0/0 "
expect_in "the database's directory is 65532's" "$(entry var/lib/geoip/)" " 65532/65532 "
[ -n "$(entry usr/share/zoneinfo/zone1970.tab)" ] || fail "no zone1970.tab"
for f in bin/sh bin/busybox; do
	[ -z "$(entry "${f}")" ] || fail "${f} is in the image"
done
echo "ok: zone1970.tab, and no shell"

# --- 2. refusals --------------------------------------------------------------

refused() { # <label> <expected message> [run args...]
	local out rc=0
	out="$("${ENGINE}" run --rm "${RUN_ARGS[@]}" "${@:3}" "${IMAGE}" 2>&1)" || rc=$?
	[ "${rc}" = 78 ] || fail "$1: exit ${rc}, not 78: ${out}"
	expect_in "$1" "${out}" "$2"
}
refused "refuses a port that is not one" "GEOIP_PORT is not a port" -e GEOIP_PORT=0
refused "refuses a URL that is not http or https" "GEOIP_URL is not an http or https URL" -e GEOIP_URL=ftp://mirror.example/

# --- 3. no database yet: the address, no estimate -----------------------------

"${ENGINE}" run -d --name "${CTR}" "${RUN_ARGS[@]}" -e GEOIP_URL=http://127.0.0.1:9/free/ "${IMAGE}" >/dev/null
wait_log "trying again in 1m0s"
expect_in "with no database, the address and no estimate" "$(where)" \
	'{"where":1,"address":"127.0.0.1","family":4,"accept_language":"","estimated":null}'
"${ENGINE}" exec "${CTR}" /usr/local/bin/geoip healthcheck || fail "the healthcheck fails with no database"
echo "ok: with no database, it passes its healthcheck"
"${ENGINE}" rm -f "${CTR}" >/dev/null

# --- 4. a fetch, and answers --------------------------------------------------

mkdir -p "${WORK}/free"
gzip -c "${FIXTURE}" >"${WORK}/free/dbip-city-lite-${MONTH}.mmdb.gz"
python3 -m http.server "${WEB_PORT}" --bind 127.0.0.1 --directory "${WORK}" >"${WORK}/httpd.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 50); do
	(: <"/dev/tcp/127.0.0.1/${WEB_PORT}") 2>/dev/null && break
	sleep 0.2
done

"${ENGINE}" run -d --name "${CTR}" "${RUN_ARGS[@]}" -v "${VOL}:/var/lib/geoip" \
	-e GEOIP_URL="http://127.0.0.1:${WEB_PORT}/free/" -e GEOIP_TYPO=1 "${IMAGE}" >/dev/null
wait_log "took DB-IP Lite ${MONTH}"
logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
expect_in "summary names the version" "${logs}" "geoip = ${VERSION}"
expect_in "summary names the port" "${logs}" "GEOIP_PORT = ${PORT}"
expect_in "summary reads the image's zone1970.tab" "${logs}" "/usr/share/zoneinfo/zone1970.tab: zones for"
expect_in "warns about an unknown GEOIP_ name" "${logs}" "WARN: GEOIP_TYPO is set"
expect_in "fetched this month's file once" "$(cat "${WORK}/httpd.log")" \
	"\"GET /free/dbip-city-lite-${MONTH}.mmdb.gz HTTP/1.1\" 200"
before="$("${ENGINE}" logs "${CTR}" 2>&1 | wc -l)"

expect_in "IPv6: the estimate, its zone from the image's zone1970.tab" \
	"$(where -H 'X-Forwarded-For: 198.51.100.1, 2001:db8:a::1' -H 'Accept-Language: en-US,en;q=0.9')" \
	"{\"where\":1,\"address\":\"2001:db8:a::1\",\"family\":6,\"accept_language\":\"en-US,en;q=0.9\",\"estimated\":{\"country\":\"AQ\",\"region\":null,\"city\":\"Troll\",\"timezone\":\"Antarctica/Troll\",\"source\":\"DB-IP Lite ${MONTH}\"}}"
expect_in "IPv4: a country with no zone, an unknown timezone" "$(where -H 'X-Forwarded-For: 203.0.113.42')" \
	"\"address\":\"203.0.113.42\",\"family\":4,\"accept_language\":\"\",\"estimated\":{\"country\":\"XA\",\"region\":\"West Region\",\"city\":\"Alpha\",\"timezone\":null,"
expect_in "no record: every field unknown" "$(where -H 'X-Forwarded-For: 198.51.100.7')" \
	"\"estimated\":{\"country\":null,\"region\":null,\"city\":null,\"timezone\":null,\"source\":\"DB-IP Lite ${MONTH}\"}}"
expect_in "a last entry that is no address is refused" "$(where -H 'X-Forwarded-For: unknown')" $'\n400'
expect_in "another method is refused" "$(where -X POST)" $'\n405'
expect_in "a refusal is not cached either" \
	"$(curl --noproxy '*' -s -D - -o /dev/null --max-time 10 -X POST "http://127.0.0.1:${PORT}/where")" "Cache-Control: no-store"
headers="$(curl --noproxy '*' -s -D - -o /dev/null --max-time 10 "http://127.0.0.1:${PORT}/where")"
expect_in "not cached" "${headers}" "Cache-Control: no-store"
case "${headers}" in *Access-Control-*) fail "the image set a CORS header" ;; esac
echo "ok: no CORS header"

"${ENGINE}" exec "${CTR}" /usr/local/bin/geoip healthcheck || fail "the healthcheck fails on a running container"
echo "ok: the healthcheck passes"
after="$("${ENGINE}" logs "${CTR}" 2>&1)"
[ "$(printf '%s\n' "${after}" | wc -l)" = "${before}" ] || fail "requests were logged: $(printf '%s\n' "${after}" | tail -3)"
case "${after}" in *203.0.113.42* | *2001:db8:a::1* | *198.51.100*) fail "an address is in the log" ;; esac
echo "ok: nothing logged per request"
expect_in "PID 1 is geoip, as nonroot (65532)" "$("${ENGINE}" top "${CTR}" user args)" "/usr/local/bin/geoip run"

start=$(date +%s)
"${ENGINE}" stop -t 10 "${CTR}" >/dev/null
rc="$("${ENGINE}" inspect --format '{{.State.ExitCode}}' "${CTR}")"
[ "$(($(date +%s) - start))" -lt 5 ] || fail "stop took the kill, not SIGTERM"
[ "${rc}" = 0 ] || fail "stopped with exit ${rc}, not 0"
echo "ok: SIGTERM stops it at once, exit 0"
"${ENGINE}" rm "${CTR}" >/dev/null

# --- 5. kept across a restart -------------------------------------------------

fetches="$(grep -c 'GET /free/' "${WORK}/httpd.log")"
"${ENGINE}" run -d --name "${CTR}" "${RUN_ARGS[@]}" -v "${VOL}:/var/lib/geoip" \
	-e GEOIP_URL="http://127.0.0.1:${WEB_PORT}/free/" "${IMAGE}" >/dev/null
wait_log "holding DB-IP Lite ${MONTH}, kept in /var/lib/geoip"
expect_in "the kept database answers after a restart" "$(where -H 'X-Forwarded-For: 2001:db8:a::1')" '"timezone":"Antarctica/Troll"'
# Unless the month turned since the first fetch: then a fetch is due.
if [ "$(date -u +%Y-%m)" = "${MONTH}" ]; then
	[ "$(grep -c 'GET /free/' "${WORK}/httpd.log")" = "${fetches}" ] || fail "fetched again, holding this month's"
	echo "ok: holding this month's, it did not fetch again"
fi

echo "PASS: ${IMAGE}"
