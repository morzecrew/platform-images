#!/usr/bin/env bash
# Smoke test for the acme-dns image. See images/acme-dns/README.md.
#
# No internet and no ACME CA, so the API runs without TLS here and the patch's
# own effect, the API certificate renewed while acme-dns runs, can't be shown
# offline: the build runs the patched package's tests instead. What is shown:
# - it serves as a hardened service runs it: a read-only root, every
#   capability dropped but NET_BIND_SERVICE, no new privileges, binding 53
#   and 443 from /etc/acme-dns/config.cfg with no arguments;
# - the zone answers over DNS, its SOA and the A record the config names;
# - the API answers /health, registers a name under the zone, and a TXT value
#   it is sent with that registration's credentials is answered over DNS;
# - the tools a bundle's health check and register task use are in the image
#   (sh, nslookup, wget, the CA bundle), and the build's are not (no Go
#   toolchain, no patch, no source tree);
# - Multipath TCP is off, and the licence travels with the binary.
set -euo pipefail
IMAGE="${1:?usage: smoke.sh <image-ref>}"
ENGINE="${ENGINE:-podman}"
CTR="smoke-acme-dns-$$"
WORK="$(mktemp -d)"
ZONE=auth.example.test
cleanup() {
	"${ENGINE}" rm -f -v "${CTR}" >/dev/null 2>&1 || true
	rm -rf "${WORK}"
}
trap cleanup EXIT
fail() {
	echo "FAIL: $*" >&2
	"${ENGINE}" logs "${CTR}" 2>&1 | tail -20 >&2 || true
	exit 1
}
in_ctr() { "${ENGINE}" exec "${CTR}" "$@"; }

cat >"${WORK}/config.cfg" <<EOF
[general]
listen = "0.0.0.0:53"
protocol = "both"
domain = "${ZONE}"
nsname = "ns.${ZONE}"
nsadmin = "hostmaster.${ZONE}"
records = [
  "${ZONE}. A 192.0.2.53",
  "${ZONE}. NS ns.${ZONE}.",
]
debug = false

[database]
engine = "sqlite"
connection = "/var/lib/acme-dns/acme-dns.db"

[api]
ip = "0.0.0.0"
disable_registration = false
port = "443"
tls = "none"
acme_cache_dir = "/var/lib/acme-dns/api-certs"
notification_email = ""
corsorigins = ["*"]
use_header = false
header_name = "X-Forwarded-For"

[logconfig]
loglevel = "info"
logtype = "stdout"
logformat = "text"
EOF
chmod a+r "${WORK}/config.cfg"

"${ENGINE}" run -d --name "${CTR}" --read-only --tmpfs /tmp \
	--cap-drop ALL --cap-add NET_BIND_SERVICE --security-opt no-new-privileges \
	-v "${WORK}/config.cfg:/etc/acme-dns/config.cfg:ro" "${IMAGE}" >/dev/null
for _ in $(seq 1 30); do
	in_ctr wget -q -O /dev/null "http://127.0.0.1:443/health" 2>/dev/null && break
	sleep 1
done
in_ctr wget -q -O /dev/null "http://127.0.0.1:443/health" || fail "the API does not answer /health"
echo "ok: it serves from /etc/acme-dns/config.cfg, hardened, binding 53 and 443"

in_ctr nslookup -type=soa "${ZONE}" 127.0.0.1 | grep -q "hostmaster" || fail "the zone's SOA is not answered"
in_ctr nslookup "${ZONE}" 127.0.0.1 | grep -q "192.0.2.53" || fail "the zone's A record is not answered"
echo "ok: the zone answers its SOA and A record over DNS"

reg=$(in_ctr wget -q -O- --post-data= "http://127.0.0.1:443/register") || fail "the API refuses a registration"
field() { printf '%s' "${reg}" | sed -n "s/.*\"$1\":\"\([^\"]*\)\".*/\1/p"; }
user=$(field username) key=$(field password) sub=$(field subdomain) full=$(field fulldomain)
[ "${full}" = "${sub}.${ZONE}" ] || fail "a registration is not under the zone: ${reg}"
txt=smoke-value-0123456789abcdefghijklmnopqrstu
[ "${#txt}" = 43 ] || fail "the smoke's TXT value is not 43 characters"
in_ctr wget -q -O /dev/null --header "X-Api-User: ${user}" --header "X-Api-Key: ${key}" \
	--post-data "{\"subdomain\":\"${sub}\",\"txt\":\"${txt}\"}" "http://127.0.0.1:443/update" ||
	fail "the API refuses an update with the registration's credentials"
in_ctr nslookup -type=txt "${full}" 127.0.0.1 | grep -q "${txt}" || fail "the updated TXT value is not answered"
# busybox wget says the status of a refusal on stderr; 401 alone is a refusal,
# where a 500 or a dropped connection is a failure of the API.
wrong=$(in_ctr wget -q -O /dev/null --header "X-Api-User: ${user}" --header "X-Api-Key: wrong" \
	--post-data "{\"subdomain\":\"${sub}\",\"txt\":\"${txt}\"}" "http://127.0.0.1:443/update" 2>&1) &&
	fail "the API takes an update with a wrong key"
printf '%s\n' "${wrong}" | grep -q 'HTTP/1.1 401' || fail "a wrong key got no 401: ${wrong}"
echo "ok: it registers under the zone, answers a TXT value sent with the credentials, and refuses a wrong key"

in_ctr test -s /etc/ssl/certs/ca-certificates.crt || fail "the image has no CA bundle"
for t in sh nslookup wget; do in_ctr sh -c "command -v ${t}" >/dev/null || fail "the image has no ${t}"; done
for t in go patch; do in_ctr sh -c "command -v ${t}" >/dev/null && fail "the image carries the build's ${t}"; done
in_ctr test -e /src && fail "the image carries the source tree"
echo "ok: sh, nslookup, wget and the CA bundle are here, and the build's toolchain is not"

env=$("${ENGINE}" image inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "${IMAGE}")
printf '%s\n' "${env}" | grep -qx 'GODEBUG=multipathtcp=0' || fail "GODEBUG does not turn Multipath TCP off"
in_ctr test -s /usr/local/share/doc/acme-dns/LICENSE || fail "the licence is not in /usr/local/share/doc/acme-dns"
echo "ok: Multipath TCP is off, and the licence is in the image"
