#!/usr/bin/env bash
# Smoke test for xray's darwin manifest, unpacked, on a Mac. See
# images/xray/README.md, "On a Mac".
#
# As root: Xray's TUN takes the routes of the whole machine and
# XRAY_TUN_SYSTEM_DNS its resolver, and after a kill -9 of Xray both must be
# gone. Run it on a disposable Mac, as CI does, never on your own.
set -euo pipefail
ROOT="$(cd "${1:?usage: smoke-darwin.sh <directory the darwin manifest is unpacked in>}" && pwd -P)"
[ "$(id -u)" -eq 0 ] || { echo "smoke-darwin.sh: needs root, for the utun" >&2; exit 2; }
BIN="${ROOT}/usr/local/bin"
TUN=utun99
GW=169.254.10.1
WORK="$(mktemp -d)"
PID=""
WEB=""
AHEAD=""

cleanup() {
	[ -z "${PID}" ] || kill -9 "${PID}" 2>/dev/null || true
	[ -z "${WEB}" ] || kill "${WEB}" 2>/dev/null || true
	[ -z "${AHEAD}" ] || step -2M
	rm -rf "${WORK}"
}
step() { date "$(date -v"$1" +%m%d%H%M%Y.%S)" >/dev/null; }
trap cleanup EXIT

fail() {
	echo "FAIL: $*" >&2
	[ ! -f "${WORK}/xray.log" ] || { echo "--- the entrypoint's and Xray's output" >&2; cat "${WORK}/xray.log" >&2; }
	exit 1
}
pass() { echo "ok: $*"; }

first_resolver() {
	scutil --dns | awk '/^resolver #1$/ { f = 1 } f && /nameserver\[0\]/ { print $3; exit } f && /^$/ { exit }'
}

route_if() { route -n get "$1" | awk '/interface:/ { print $2 }'; }

resolves() {
	dscacheutil -flushcache
	killall -HUP mDNSResponder
	dscacheutil -q host -a name "$1" | grep -q '^ip_address: '
}

# The image's files and nothing else, built for this Mac.
files="$(cd "${ROOT}" && find . -type f | sort)"
want="$(printf '%s\n' ./usr/local/bin/xray ./usr/local/bin/xray-entrypoint ./usr/local/share/xray/geoip.dat ./usr/local/share/xray/geosite.dat)"
[ "${files}" = "${want}" ] || fail "the manifest holds"$'\n'"${files}"
for b in xray xray-entrypoint; do
	file "${BIN}/${b}" | grep -q 'Mach-O 64-bit executable arm64' || fail "${b} is $(file -b "${BIN}/${b}")"
done
# Xray is found beside the entrypoint, not at /usr/local/bin.
"${BIN}/xray-entrypoint" version | grep -q '^Xray ' || fail "xray-entrypoint version"
pass "two arm64 binaries and the geodata; the entrypoint runs the Xray beside it"

BASE="$(first_resolver)"
[ -n "${BASE}" ] && [ "${BASE}" != "${GW}" ] || fail "the first resolver before Xray is '${BASE}'"
PHYS="$(route_if default)"

# The geoip rule has Xray read geoip.dat at start, from ../share/xray.
# 0.0.0.0/0, which Xray splits into 1/8 to 128/1, and not 0/1 and 128/1: the
# kernel finds the default route a socket bound to an interface falls back
# to by looking up 0.0.0.0, and 0/1 would answer for it with the utun, so
# Xray's own connections would have no route.
mkdir "${WORK}/etc"
cat >"${WORK}/etc/config.json" <<EOF
{
  "log": {"loglevel": "warning", "access": "${WORK}/access.log"},
  "dns": {"servers": ["1.1.1.1"]},
  "inbounds": [{"tag": "tun", "protocol": "tun", "port": 0, "settings": {
    "name": "${TUN}", "autoSystemRoutingTable": ["0.0.0.0/0"]}}],
  "outbounds": [{"tag": "direct", "protocol": "freedom"}, {"tag": "dns", "protocol": "dns"}],
  "routing": {"rules": [
    {"inboundTag": ["tun"], "port": 53, "outboundTag": "dns"},
    {"ip": ["geoip:private"], "outboundTag": "direct"}
  ]}
}
EOF
env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin \
	XRAY_SOURCE_DIR="${WORK}/etc" XRAY_RUNTIME_DIR="${WORK}/run" XRAY_TUN_SYSTEM_DNS=1 \
	XRAY_TUN_SYSTEM_DNS_SPLIT=split.test=192.0.2.53 \
	"${BIN}/xray-entrypoint" run >"${WORK}/xray.log" 2>&1 &
PID=$!
for _ in $(seq 40); do
	ifconfig "${TUN}" >/dev/null 2>&1 && break
	kill -0 "${PID}" 2>/dev/null || fail "the entrypoint exited"
	sleep 0.5
done
ifconfig "${TUN}" >/dev/null 2>&1 || fail "${TUN} is not up after 20 seconds"
sleep 1

case "$(ps -p "${PID}" -o command=)" in
"${BIN}/xray run "*) ;;
*) fail "pid ${PID} is '$(ps -p "${PID}" -o command=)', not the Xray it execs" ;;
esac
grep -q "the system resolver is ${GW}" "${WORK}/xray.log" || fail "no takeover in the entrypoint's output"
ifconfig "${TUN}" | grep -q "inet 169.254.10.2 --> ${GW} netmask 0xfffffffc" || fail "${TUN}: $(ifconfig "${TUN}")"
for a in 1.1.1.1 100.64.0.1 203.0.113.1; do
	[ "$(route_if "${a}")" = "${TUN}" ] || fail "${a} is routed to $(route_if "${a}"): $(netstat -rn -f inet)"
done
pass "${TUN} is up as 169.254.10.2 --> ${GW}, and the IPv4 internet is routed to it"

out="$(curl -sS -o /dev/null -w '%{http_code} %{remote_ip}' --max-time 15 https://www.gstatic.com/generate_204)" || fail "curl: ${out}"
[ "${out% *}" = 204 ] || fail "generate_204 answered ${out}"
grep -q "accepted tcp:${out#* }:443 \[tun >> direct\]" "${WORK}/access.log" || fail "the request did not cross ${TUN}"
pass "generate_204 answers 204 through ${TUN}"

[ "$(first_resolver)" = "${GW}" ] || fail "the first resolver is $(first_resolver): $(scutil --dns | head -20)"
: >"${WORK}/access.log"
resolves www.example.com || fail "the system resolver does not resolve www.example.com"
grep -q "accepted udp:${GW}:53 \[tun -> dns\]" "${WORK}/access.log" || fail "the lookup did not cross ${TUN}"
pass "the system resolver is ${GW}, and a lookup through it crosses ${TUN} to the dns outbound"

split_resolver() { # XRAY_TUN_SYSTEM_DNS_SPLIT's: a resolver for split.test at 192.0.2.53
	scutil --dns | awk '/^resolver #/ { d = n = 0 } /domain +: split\.test$/ { d = 1 } /nameserver\[0\] : 192\.0\.2\.53$/ { n = 1 } d && n { f = 1 } END { exit !f }'
}
split_resolver || fail "no resolver for split.test at 192.0.2.53: $(scutil --dns | head -40)"
pass "names under split.test have a resolver of their own, 192.0.2.53"

# The scutil session the entrypoint started, now Xray's child.
SCUTIL="$(pgrep -P "${PID}" -x scutil)" || fail "no scutil session under Xray"
kill -9 "${PID}"
wait "${PID}" 2>/dev/null || true
PID=""
tun_gone() { ! ifconfig "${TUN}" >/dev/null 2>&1; }
routes_gone() { ! netstat -rn -f inet | awk -v t="${TUN}" '$4 == t { f = 1 } END { exit !f }'; }
for _ in $(seq 20); do
	tun_gone && routes_gone && [ "$(first_resolver)" = "${BASE}" ] && ! kill -0 "${SCUTIL}" 2>/dev/null && break
	sleep 0.5
done
tun_gone || fail "${TUN} outlived Xray"
routes_gone || fail "routes on ${TUN} outlived Xray"
[ "$(route_if 203.0.113.1)" = "${PHYS}" ] || fail "203.0.113.1 is routed to $(route_if 203.0.113.1), not ${PHYS}"
[ "$(first_resolver)" = "${BASE}" ] || fail "the first resolver after Xray is $(first_resolver), not ${BASE}"
! scutil --dns | grep -q "${GW}" || fail "${GW} is still a resolver"
! split_resolver || fail "split.test's resolver outlived Xray"
! kill -0 "${SCUTIL}" 2>/dev/null || fail "Xray's scutil session (${SCUTIL}) outlived it"
resolves www.example.org || fail "nothing resolves after Xray"
pass "after kill -9: ${TUN}, its routes and the resolver are gone, and ${BASE} resolves again"

# A wake restarts Xray, under a subscription, where the entrypoint stays its
# parent. No runner can sleep: its clock is set two minutes forward instead,
# which reads the same, the wall clock ahead of the one that stops in a sleep.
mkdir "${WORK}/www" "${WORK}/sub"
printf '{"outbounds": [{"tag": "sub-a", "protocol": "vless", "settings": {"address": "127.0.0.1", "port": 1, "id": "%s", "encryption": "none"}}]}\n' \
	"$(uuidgen | tr '[:upper:]' '[:lower:]')" >"${WORK}/www/sub.json"
printf 'http://127.0.0.1:18080/sub.json\n' >"${WORK}/url"
cat >"${WORK}/sub/config.json" <<EOF
{"log": {"loglevel": "warning"},
 "inbounds": [{"tag": "probe", "listen": "127.0.0.1", "port": 17891, "protocol": "socks"}],
 "outbounds": {"\$subscription": "${WORK}/url"}}
EOF
python3 -m http.server 18080 --bind 127.0.0.1 --directory "${WORK}/www" >/dev/null 2>&1 &
WEB=$!
listens() { nc -z 127.0.0.1 "$1" >/dev/null 2>&1; }
await() { # <what it waits for> <command...>: for 30 seconds
	local what="$1"
	shift
	for _ in $(seq 60); do
		"$@" && return
		sleep 0.5
	done
	fail "no ${what} after 30 seconds"
}
await "web server" listens 18080
env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin XRAY_SOURCE_DIR="${WORK}/sub" XRAY_RUNTIME_DIR="${WORK}/run2" \
	"${BIN}/xray-entrypoint" run >"${WORK}/xray.log" 2>&1 &
PID=$!
await "Xray on the subscription" listens 17891
before="$(pgrep -P "${PID}" -x xray)" || fail "no Xray under the entrypoint"
sleep 5
[ "$(pgrep -P "${PID}" -x xray)" = "${before}" ] || fail "Xray was restarted with no sleep"
step +2M
AHEAD=1
woken() { grep -q 'the Mac slept for [12]m' "${WORK}/xray.log"; }
await "restart on a wake" woken
restarted() { local p; p="$(pgrep -P "${PID}" -x xray)" && [ "${p}" != "${before}" ] && listens 17891; }
await "new Xray" restarted
after="$(pgrep -P "${PID}" -x xray)"
step -2M
AHEAD=""
sleep 5
[ "$(pgrep -P "${PID}" -x xray)" = "${after}" ] || fail "a clock set back restarted Xray"
kill "${PID}"
wait "${PID}" 2>/dev/null || true
PID=""
pass "a wake restarts Xray once, and nothing else does"

# tcpUserTimeout on macOS (patches/05-darwin-user-timeout.patch): two
# connections to one server, pf dropping every packet to and from it, and
# only the one whose outbound sets 3 seconds is given up.
mkdir "${WORK}/uto"
cat >"${WORK}/uto/config.json" <<EOF
{"log": {"loglevel": "warning"},
 "inbounds": [
   {"tag": "with", "listen": "127.0.0.1", "port": 17892, "protocol": "dokodemo-door", "settings": {"address": "127.0.0.1", "port": 18081}},
   {"tag": "without", "listen": "127.0.0.1", "port": 17893, "protocol": "dokodemo-door", "settings": {"address": "127.0.0.1", "port": 18081}}],
 "outbounds": [
   {"tag": "plain", "protocol": "freedom", "settings": {"finalRules": [{"action": "allow"}]}},
   {"tag": "timed", "protocol": "freedom", "settings": {"finalRules": [{"action": "allow"}]}, "streamSettings": {"sockopt": {"tcpUserTimeout": 3000}}}],
 "routing": {"rules": [{"inboundTag": ["with"], "outboundTag": "timed"}]}}
EOF
"${BIN}/xray" run -confdir "${WORK}/uto" >"${WORK}/xray.log" 2>&1 &
PID=$!
await "Xray with tcpUserTimeout" listens 17893
PFTOKEN="$(pfctl -E 2>&1 | sed -n 's/^Token : //p')"
gave_up="$(python3 - <<'EOF'
import socket, subprocess, time

srv = socket.create_server(("127.0.0.1", 18081))
srv.settimeout(10)
conns = []
for port in (17892, 17893):
    c = socket.create_connection(("127.0.0.1", port), 5)
    c.sendall(b"a")
    # Xray retries the dial of the probe that waited for its port: that
    # connection sends nothing, and is passed over.
    while (s := srv.accept()[0]).recv(1) != b"a":
        s.close()
    s.sendall(b"b")
    assert c.recv(1) == b"b"
    conns.append((c, s))
subprocess.run(["pfctl", "-q", "-a", "com.apple/smoke", "-f", "-"], check=True,
               input=b"block drop quick proto tcp from any to any port 18081\nblock drop quick proto tcp from any port 18081 to any\n")
for c, _ in conns:
    c.sendall(b"x")
start = time.time()


def closed(c, wait):
    c.settimeout(wait)
    try:
        return c.recv(1) == b""
    except TimeoutError:
        return False
    except ConnectionError:
        return True


timed = closed(conns[0][0], 30)
took = time.time() - start
print(f"{'closed' if timed else 'open'} {took:.0f} {'closed' if closed(conns[1][0], 1) else 'open'}")
EOF
)" || true
pfctl -q -a com.apple/smoke -F rules 2>/dev/null || true
[ -z "${PFTOKEN}" ] || pfctl -q -X "${PFTOKEN}" 2>/dev/null || true
read -r timed took plain <<<"${gave_up}"
[ "${timed}" = closed ] && [ "${took}" -ge 2 ] && [ "${plain}" = open ] ||
	fail "tcpUserTimeout 3000: the connection with it is '${timed}' after ${took:-?} s, the one without '${plain}'"
kill "${PID}"
wait "${PID}" 2>/dev/null || true
PID=""
pass "a dead connection is given up after tcpUserTimeout (${took} s for 3), and one without it is not"
