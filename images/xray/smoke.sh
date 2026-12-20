#!/usr/bin/env bash
# Smoke test for the xray image. See images/xray/README.md.
#
# Rootless Podman. The secret files are created by this script's uid and shown
# to the container as uid 65532's through `--userns keep-id`, which is what a
# host where they belong to 65532 looks like from inside, without a chown this
# uid cannot do. Host networking, so the egress probe's target is an HTTP server
# this script runs on loopback and the test needs no internet.
# The JSON below spells "$file" literally, in single quotes on purpose.
# shellcheck disable=SC2016
set -euo pipefail
IMAGE="${1:?usage: smoke.sh <image-ref>}"
ENGINE="${ENGINE:-podman}"
CTR="smoke-xray-$$"
WORK="$(mktemp -d)"
# Below the ephemeral range (32768-60999), where an outgoing connection could
# hold a listener's port, and above the fixed ports this test and the
# entrypoint listen on: 10085 to 10811, $gateway's from 10900 and $canary's
# from 11000 to 15999. smoke-gateway.sh takes the ports from 22100.
BASE=$((16000 + $$ % 6000))
VLESS_PORT=${BASE}
PROBE_PORT=$((BASE + 1))
TARGET_PORT=$((BASE + 2))
SEED_PORT=$((BASE + 3))
CLIENTS_PORT=$((BASE + 4))
PROBE_A_PORT=$((BASE + 5))
PROBE_B_PORT=$((BASE + 6))
TLS_PORT=$((BASE + 7))
UP_SOCKS_PORT=$((BASE + 8))
UP_HTTP_PORT=$((BASE + 9))
PROBE_SOCKS_PORT=$((BASE + 10))
PROBE_HTTP_PORT=$((BASE + 11))
WG_PORT=$((BASE + 12))
PROBE_WG_PORT=$((BASE + 13))
PROBE_UP0_PORT=$((BASE + 14))
PROBE_UP1_PORT=$((BASE + 15))
PROBE_UP2_PORT=$((BASE + 16))
PROBE_R_PORT=$((BASE + 17))
HY2_PORT=$((BASE + 18))
PROBE_H_PORT=$((BASE + 19))
PROBE_HU_PORT=$((BASE + 20))
PROBE_HP_PORT=$((BASE + 21))
ACCT_SOCKS_PORT=$((BASE + 22))
ACCT_HTTP_PORT=$((BASE + 23))
SUB_VLESS_PORT=$((BASE + 24))
HTTPD_PID=""
TLSD_PID=""
ALL_OUTPUT=""

cleanup() {
	# One name a call: given a name that does not exist, podman 4.9 removes
	# none of the others and still exits 0.
	local ctr
	for ctr in "${CTR}" "${CTR}-refusal" "${CTR}-kx" "${CTR}-target" "${CTR}-uds" "${CTR}-uds2"; do
		"${ENGINE}" rm -f "${ctr}" >/dev/null 2>&1 || true
	done
	[ -z "${HTTPD_PID}" ] || kill "${HTTPD_PID}" 2>/dev/null || true
	[ -z "${TLSD_PID}" ] || kill "${TLSD_PID}" 2>/dev/null || true
	"${ENGINE}" volume rm -f "${CTR}-state" >/dev/null 2>&1 || true
	"${ENGINE}" volume rm -f "${CTR}-geo" >/dev/null 2>&1 || true
	rm -rf "${WORK}"
}
trap cleanup EXIT

fail() {
	echo "FAIL: $*"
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

expect_not_in() {
	# expect_not_in <label> <haystack> <needle>
	case "$2" in
	*"$3"*)
		echo "FAIL: $1 -- '$3' must not appear"
		printf '%s\n' "$2" | tail -20
		exit 1
		;;
	*) echo "ok: $1" ;;
	esac
}

# shellcheck disable=SC2054 # the commas are the option's own
RUN_ARGS=(--network host --userns keep-id:uid=65532,gid=65532)

# The config every case starts from:
#
# - a VLESS + XHTTP inbound whose id, decryption and path are $file references;
# - a VLESS inbound whose decryption is a $vlessDecryption reference;
# - a loopback HTTP inbound for the probe, routed to a VLESS outbound that
#   connects to the second inbound with the encryption `vless-encryption`
#   printed for the same seed, so a 2xx from the probe proves the pair;
# - a VLESS + REALITY inbound whose clients are a $vlessClients reference and
#   whose flow, Vision, is the inbound's "settings.flow". Two more probe
#   inbounds connect to it through Vision, one as each client, so a 2xx from
#   either proves that client and the flow Xray gave it, and a third as a
#   dotdash relay, with the id relay-id derives for it, which only the
#   object form of $vlessClients lets in. Its REALITY target is a TLS server
#   this script runs on loopback;
# - a socks and an http inbound that ask for a user and a password, each the
#   upstream of an outbound of the same kind whose settings are a $proxy
#   reference, and a probe inbound routed to each outbound, so a 2xx from
#   either proves the address, the port and the credentials split from one file;
# - a wireguard inbound standing in for a WireGuard server, and an outbound
#   whose settings are a $wireguard reference to a wg-quick file that names it
#   as the peer. A probe routed to that outbound asks for 192.0.2.1, which
#   only the tunnel routes; the inbound hands it to a direct outbound that
#   redirects it to the target, since Xray's userspace stack will not carry a
#   loopback destination through the tunnel. A 2xx proves the pair;
# - a Hysteria2 inbound whose certificate is a $selfSigned reference and whose
#   users are $hysteriaUsers's object form, each device's password derived
#   under a key. Three probes connect to it: pinned to the pin hysteria2-pin
#   printed, with the first client's password hysteria2-auth printed, so a 2xx
#   proves the certificate served and the password; with the client's UUID as
#   its password; and pinned to the certificate the same seed gives another
#   name. Neither of the last two may get through;
# - a socks and an http inbound whose accounts are one $accounts list, which
#   the direct outbound below takes to the target, so a 2xx through either
#   with a login of the list proves the list, and a 407 or a refusal without
#   one that neither opened to anyone;
# - a direct outbound, allowed to reach loopback, where the probe's target is.
#   Xray's default blocks private addresses for a proxied user;
# - geoip and geosite rules, so -test fails if Xray cannot find and load the
#   copied geodata where it looks by default.
#
#   config <dir> [id-json] [seeded-decryption-json] [clients-json] [socks-settings-json] [wireguard-settings-json] [certificate-json] [accounts-json]
config() {
	local id="${2:-}" seeded="${3:-}" clients="${4:-}" upstream="${5:-}" wireguard="${6:-}" certificate="${7:-}" accounts="${8:-}"
	[ -n "${accounts}" ] || accounts='{"$accounts": "/run/secrets/proxy_accounts"}'
	[ -n "${certificate}" ] || certificate="{\"\$selfSigned\": {\"seed\": \"/run/secrets/hy2_seed\", \"name\": \"${HY2_NAME}\"}}"
	[ -n "${id}" ] || id='{"$file": "/run/secrets/vless_uuid"}'
	[ -n "${seeded}" ] || seeded='{"$vlessDecryption": "/run/secrets/vless_seed"}'
	[ -n "${clients}" ] || clients='{"$vlessClients": "/run/secrets/vless_clients"}'
	[ -n "${upstream}" ] || upstream='{"$proxy": "/run/secrets/proxy_socks"}'
	[ -n "${wireguard}" ] || wireguard='{"$wireguard": "/run/secrets/wg_conf"}'
	local reality_client='{"serverName": "reality.test", "password": {"$file": "/run/secrets/reality_password"}, "shortId": "", "fingerprint": "chrome"}'
	local account='{"user": {"$file": "/run/secrets/proxy_user"}, "pass": {"$file": "/run/secrets/proxy_pass"}}'
	hy2_client() { # <tag> <auth-json> <pin>
		printf '{"tag": "%s", "protocol": "hysteria", "settings": {"version": 2, "address": "127.0.0.1", "port": %s}, "streamSettings": {"network": "hysteria", "security": "tls", "tlsSettings": {"serverName": "%s", "alpn": ["h3"], "pinnedPeerCertSha256": "%s"}, "hysteriaSettings": {"version": 2, "auth": %s}}}' \
			"$1" "${HY2_PORT}" "${HY2_NAME}" "$3" "$2"
	}
	mkdir -p "$1"
	cat >"$1/10-xray.json" <<-EOF
		{
		  "inbounds": [
		    {"tag": "vless", "listen": "127.0.0.1", "port": ${VLESS_PORT}, "protocol": "vless",
		     "settings": {"clients": [{"id": ${id}}],
		                  "decryption": {"\$file": "/run/secrets/vless_decryption"}},
		     "streamSettings": {"network": "xhttp",
		                        "xhttpSettings": {"path": {"\$file": "/run/secrets/xhttp_path"}}}},
		    {"tag": "seeded", "listen": "127.0.0.1", "port": ${SEED_PORT}, "protocol": "vless",
		     "settings": {"clients": [{"id": {"\$file": "/run/secrets/vless_uuid"}}],
		                  "decryption": ${seeded}}},
		    {"tag": "probe", "listen": "127.0.0.1", "port": ${PROBE_PORT}, "protocol": "http"},
		    {"tag": "clients", "listen": "127.0.0.1", "port": ${CLIENTS_PORT}, "protocol": "vless",
		     "settings": {"clients": ${clients}, "decryption": "none", "flow": "xtls-rprx-vision"},
		     "streamSettings": {"network": "raw", "security": "reality",
		                        "realitySettings": {"target": "127.0.0.1:${TLS_PORT}", "serverNames": ["reality.test"],
		                                            "privateKey": {"\$file": "/run/secrets/reality_key"}, "shortIds": [""]}}},
		    {"tag": "probe-a", "listen": "127.0.0.1", "port": ${PROBE_A_PORT}, "protocol": "http"},
		    {"tag": "probe-b", "listen": "127.0.0.1", "port": ${PROBE_B_PORT}, "protocol": "http"},
		    {"tag": "probe-r", "listen": "127.0.0.1", "port": ${PROBE_R_PORT}, "protocol": "http"},
		    {"tag": "upstream-socks", "listen": "127.0.0.1", "port": ${UP_SOCKS_PORT}, "protocol": "socks",
		     "settings": {"auth": "password", "accounts": [${account}]}},
		    {"tag": "upstream-http", "listen": "127.0.0.1", "port": ${UP_HTTP_PORT}, "protocol": "http",
		     "settings": {"accounts": [${account}]}},
		    {"tag": "probe-socks", "listen": "127.0.0.1", "port": ${PROBE_SOCKS_PORT}, "protocol": "http"},
		    {"tag": "probe-http", "listen": "127.0.0.1", "port": ${PROBE_HTTP_PORT}, "protocol": "http"},
		    {"tag": "wg-peer", "listen": "127.0.0.1", "port": ${WG_PORT}, "protocol": "wireguard",
		     "settings": {"secretKey": {"\$file": "/run/secrets/wg_peer_key"},
		                  "peers": [{"publicKey": "${WG_CLIENT_PUB}", "allowedIPs": ["10.34.0.3/32"]}]}},
		    {"tag": "probe-wg", "listen": "127.0.0.1", "port": ${PROBE_WG_PORT}, "protocol": "http"},
		    {"tag": "probe-up0", "listen": "127.0.0.1", "port": ${PROBE_UP0_PORT}, "protocol": "http"},
		    {"tag": "probe-up1", "listen": "127.0.0.1", "port": ${PROBE_UP1_PORT}, "protocol": "http"},
		    {"tag": "probe-up2", "listen": "127.0.0.1", "port": ${PROBE_UP2_PORT}, "protocol": "http"},
		    {"tag": "hy2", "listen": "127.0.0.1", "port": ${HY2_PORT}, "protocol": "hysteria",
		     "settings": {"version": 2, "users": {"\$hysteriaUsers": {"clients": "/run/secrets/vless_clients", "key": "/run/secrets/hy2_key"}}},
		     "streamSettings": {"network": "hysteria", "security": "tls",
		                        "tlsSettings": {"alpn": ["h3"], "rejectUnknownSni": true, "certificates": [${certificate}]},
		                        "hysteriaSettings": {"version": 2}}},
		    {"tag": "probe-h", "listen": "127.0.0.1", "port": ${PROBE_H_PORT}, "protocol": "http"},
		    {"tag": "probe-hu", "listen": "127.0.0.1", "port": ${PROBE_HU_PORT}, "protocol": "http"},
		    {"tag": "probe-hp", "listen": "127.0.0.1", "port": ${PROBE_HP_PORT}, "protocol": "http"},
		    {"tag": "accounts-socks", "listen": "127.0.0.1", "port": ${ACCT_SOCKS_PORT}, "protocol": "socks",
		     "settings": {"auth": "password", "accounts": ${accounts}, "udp": false}},
		    {"tag": "accounts-http", "listen": "127.0.0.1", "port": ${ACCT_HTTP_PORT}, "protocol": "http",
		     "settings": {"accounts": ${accounts}}}
		  ],
		  "outbounds": [
		    {"tag": "direct", "protocol": "freedom", "settings": {"finalRules": [{"action": "allow"}]}},
		    {"tag": "to-seeded", "protocol": "vless",
		     "settings": {"vnext": [{"address": "127.0.0.1", "port": ${SEED_PORT},
		                             "users": [{"id": {"\$file": "/run/secrets/vless_uuid"},
		                                        "encryption": {"\$file": "/run/secrets/vless_encryption"}}]}]}},
		    {"tag": "to-a", "protocol": "vless",
		     "settings": {"vnext": [{"address": "127.0.0.1", "port": ${CLIENTS_PORT},
		                             "users": [{"id": {"\$file": "/run/secrets/vless_uuid"}, "encryption": "none", "flow": "xtls-rprx-vision"}]}]},
		     "streamSettings": {"network": "raw", "security": "reality", "realitySettings": ${reality_client}}},
		    {"tag": "to-b", "protocol": "vless",
		     "settings": {"vnext": [{"address": "127.0.0.1", "port": ${CLIENTS_PORT},
		                             "users": [{"id": {"\$file": "/run/secrets/vless_uuid_b"}, "encryption": "none", "flow": "xtls-rprx-vision"}]}]},
		     "streamSettings": {"network": "raw", "security": "reality", "realitySettings": ${reality_client}}},
		    {"tag": "to-socks", "protocol": "socks", "settings": ${upstream}},
		    {"tag": "to-http", "protocol": "http", "settings": {"\$proxy": "/run/secrets/proxy_http"}},
		    {"tag": "to-target", "protocol": "freedom",
		     "settings": {"redirect": "127.0.0.1:${TARGET_PORT}", "finalRules": [{"action": "allow"}]}},
		    {"tag": "to-wg", "protocol": "wireguard", "settings": ${wireguard}},
		    {"tag": "to-r", "protocol": "vless",
		     "settings": {"vnext": [{"address": "127.0.0.1", "port": ${CLIENTS_PORT},
		                             "users": [{"id": {"\$file": "/run/secrets/relay_id"}, "encryption": "none", "flow": "xtls-rprx-vision"}]}]},
		     "streamSettings": {"network": "raw", "security": "reality", "realitySettings": ${reality_client}}},
		    $(hy2_client to-h '{"$file": "/run/secrets/hy2_auth"}' "${HY2_PIN}"),
		    $(hy2_client to-hu '{"$file": "/run/secrets/vless_uuid"}' "${HY2_PIN}"),
		    $(hy2_client to-hp '{"$file": "/run/secrets/hy2_auth"}' "${HY2_OTHER_PIN}")
		  ],
		  "routing": {"rules": [
		    {"inboundTag": ["probe"], "outboundTag": "to-seeded"},
		    {"inboundTag": ["probe-a"], "outboundTag": "to-a"},
		    {"inboundTag": ["probe-b"], "outboundTag": "to-b"},
		    {"inboundTag": ["probe-r"], "outboundTag": "to-r"},
		    {"inboundTag": ["probe-socks"], "outboundTag": "to-socks"},
		    {"inboundTag": ["probe-http"], "outboundTag": "to-http"},
		    {"inboundTag": ["probe-wg"], "outboundTag": "to-wg"},
		    {"inboundTag": ["wg-peer"], "outboundTag": "to-target"},
		    {"inboundTag": ["probe-up0"], "outboundTag": "upstream-0"},
		    {"inboundTag": ["probe-up1"], "outboundTag": "upstream-b1"},
		    {"inboundTag": ["probe-up2"], "outboundTag": "upstream-b2"},
		    {"inboundTag": ["probe-h"], "outboundTag": "to-h"},
		    {"inboundTag": ["probe-hu"], "outboundTag": "to-hu"},
		    {"inboundTag": ["probe-hp"], "outboundTag": "to-hp"},
		    {"ip": ["geoip:private"], "outboundTag": "direct"},
		    {"domain": ["geosite:private"], "outboundTag": "direct"}
		  ]}
		}
	EOF
}

# --- 1. the image -------------------------------------------------------------

VERSION="$("${ENGINE}" image inspect --format '{{index .Labels "org.opencontainers.image.version"}}' "${IMAGE}")"
[ -n "${VERSION}" ] || fail "no org.opencontainers.image.version label"

cfg="$("${ENGINE}" image inspect --format \
	'user={{.Config.User}} entrypoint={{.Config.Entrypoint}} cmd={{.Config.Cmd}} volumes={{.Config.Volumes}} healthcheck={{.Config.Healthcheck}}' \
	"${IMAGE}")"
expect_in "runs as 65532:65532" "${cfg}" "user=65532:65532 "
expect_in "the entrypoint is the helper, run by default" "${cfg}" "entrypoint=[/usr/local/bin/xray-entrypoint] cmd=[run]"
expect_in "no VOLUME from upstream" "${cfg}" "volumes=map[]"
expect_in "no baked HEALTHCHECK" "${cfg}" "healthcheck=<nil>"

"${ENGINE}" create --name "${CTR}" "${IMAGE}" >/dev/null
files="$("${ENGINE}" export "${CTR}" | tar -tvf -)"
"${ENGINE}" rm "${CTR}" >/dev/null
for f in usr/local/bin/xray usr/local/bin/xray-entrypoint \
	usr/local/share/xray/geoip.dat usr/local/share/xray/geosite.dat; do
	line="$(printf '%s\n' "${files}" | awk -v f="${f}" '$NF == f')"
	expect_in "${f} is present and root's" "${line}" " 0/0 "
done
for f in usr/local/etc/xray var/log/xray bin/sh bin/busybox; do
	if printf '%s\n' "${files}" | awk '{ print $NF }' | grep -qx "${f}/\?"; then
		fail "${f} is in the image"
	fi
done
echo "ok: no upstream placeholder configs, log directory or shell"

# --- 2. passthrough -----------------------------------------------------------

out="$("${ENGINE}" run --rm "${IMAGE}" version)"
expect_in "xray is the version the label names" \
	"${out}" "Xray ${VERSION} ("
uuid="$("${ENGINE}" run --rm "${IMAGE}" uuid)"
printf '%s' "${uuid}" | grep -Eqx '[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}' ||
	fail "uuid printed '${uuid}'"
echo "ok: uuid passes through to xray"
decryption="$("${ENGINE}" run --rm "${IMAGE}" vlessenc | sed -n 's/^"decryption": "\(.*\)"$/\1/p' | head -1)"
[ -n "${decryption}" ] || fail "vlessenc printed no decryption"
echo "ok: vlessenc passes through to xray"

# --- 3. secrets as files, read-only root --------------------------------------

mkdir -p "${WORK}/secrets" "${WORK}/www"
printf '%s\n' "${uuid}" >"${WORK}/secrets/vless_uuid"
printf '%s\n' "${decryption}" >"${WORK}/secrets/vless_decryption"
XHTTP_PATH="/xh-smoke-$$-path"
printf '%s\n' "${XHTTP_PATH}" >"${WORK}/secrets/xhttp_path"
SEED="$(python3 -c 'import os; print(os.urandom(64).hex())')"
SEED_B64="$(python3 -c 'import base64, sys; print(base64.urlsafe_b64encode(bytes.fromhex(sys.argv[1])).decode().rstrip("="))' "${SEED}")"
printf '%s\n' "${SEED}" >"${WORK}/secrets/vless_seed"
printf '%s\n' "${SEED:0:127}" >"${WORK}/secrets/seed_127"
printf '%s\n' "${SEED:0:127}g" >"${WORK}/secrets/seed_not_hex"
# A REALITY private key as morzer's password generator writes one: 43 random
# characters of the base64url alphabet. The last is picked with its 2 spare
# bits set, the form strict decoding would refuse.
REALITY_KEY="$(python3 -c 'import secrets, string
a = string.ascii_uppercase + string.ascii_lowercase + string.digits + "-_"
print("".join(secrets.choice(a) for _ in range(42)) + secrets.choice([c for i, c in enumerate(a) if i % 4]))')"
printf '%s\n' "${REALITY_KEY}" >"${WORK}/secrets/reality_key"
printf '%s\n' "${REALITY_KEY:0:42}" >"${WORK}/secrets/reality_42"
printf '%s\n' "${REALITY_KEY:0:42}+" >"${WORK}/secrets/reality_std"
printf '%s\n' "${REALITY_KEY}=" >"${WORK}/secrets/reality_padded"
ID_B="$("${ENGINE}" run --rm "${IMAGE}" uuid)"
printf '%s\n' "${ID_B}" >"${WORK}/secrets/vless_uuid_b"
# Two devices as an operator keeps them: a comment, a blank line, a tab, and a
# name on the second.
printf '# <uuid> [name [desktop|mobile]]\n\n%s\n\t%s\tphone mobile\n' "${uuid}" "${ID_B}" >"${WORK}/secrets/vless_clients"
# Client lists section 9 refuses, each naming the line at fault.
printf '# devices\n%s phone spare\n' "${uuid}" >"${WORK}/secrets/clients_three_fields"
printf '%s\n%s\n' "${uuid}" "${ID_B:0:35}g" >"${WORK}/secrets/clients_not_uuid"
printf '%s ph/one\n' "${uuid}" >"${WORK}/secrets/clients_bad_name"
printf '%s\n\n%s phone\n' "${uuid}" "${uuid^^}" >"${WORK}/secrets/clients_same_id"
printf '%s phone\n%s Phone\n' "${uuid}" "${ID_B}" >"${WORK}/secrets/clients_same_name"
# The first id but for bytes 6 and 7, which Xray zeroes before it looks one up.
ID_67="${uuid:0:14}ffff${uuid:18}"
printf '%s phone@a\n%s phone@b\n' "${uuid}" "${ID_67}" >"${WORK}/secrets/clients_bytes_67"
printf '# nobody yet\n\n' >"${WORK}/secrets/clients_none"
# A server's relay seed and its relays, as a vector of
# testdata/relay-id.json has them: the image's relay-id must print the id a
# separate implementation computed there.
read -r RELAY_SEED RELAY_NAME RELAY_NONCE RELAY_VECTOR_ID < <(python3 -c 'import json, sys
v = json.load(open(sys.argv[1]))["vectors"][1]
print(v["seed"], v["name"], v["nonce"], v["id"])' "$(dirname "$0")/entrypoint/testdata/relay-id.json")
printf '%s\n' "${RELAY_SEED}" >"${WORK}/secrets/relay_seed"
RELAY_LINE="relay/1 ${RELAY_NAME} ${RELAY_NONCE} relay.test relay.test $(printf 'P%.0s' $(seq 43)) 0a1b none xhttp=0a1b2c"
printf '# One relay per line, as its relay-entry task prints it\n%s\n' "${RELAY_LINE}" >"${WORK}/secrets/relays"
# Hysteria2's seed and key, as vectors of testdata/hysteria2.json have them:
# the image's hysteria2-pin and hysteria2-auth must print what a separate
# implementation computed there. HY2_OTHER_PIN is the same seed's certificate
# for another name, as a sibling server's.
read -r HY2_SEED HY2_NAME HY2_PIN HY2_OTHER_PIN HY2_KEY HY2_VECTOR_ID HY2_VECTOR_AUTH < <(python3 -c 'import json, sys
v = json.load(open(sys.argv[1]))
c, o, a = v["certificates"][1], v["certificates"][2], v["auth"][1]
assert c["seed"] == o["seed"] and c["name"] != o["name"]
print(c["seed"], c["name"], c["pin"], o["pin"], a["key"], a["id"], a["auth"])' "$(dirname "$0")/entrypoint/testdata/hysteria2.json")
printf '%s\n' "${HY2_SEED}" >"${WORK}/secrets/hy2_seed"
printf '%s\n' "${HY2_KEY}" >"${WORK}/secrets/hy2_key"
# Refused: a relay line of today's format, with no tag.
printf 'relay.test relay.test %s 0a1b none\n' "$(printf 'P%.0s' $(seq 43))" >"${WORK}/secrets/relays_legacy"
# An upstream's user and password, which its inbounds read as two files and
# its outbounds as one line each. The password holds ":" and "@", which only
# a split at the last @ and the first colon before it gets right.
PROXY_USER="smoke-proxy-$$"
PROXY_PASS="p:ss@w0rd-$$-$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
printf '%s\n' "${PROXY_USER}" >"${WORK}/secrets/proxy_user"
printf '%s\n' "${PROXY_PASS}" >"${WORK}/secrets/proxy_pass"
printf '%s:%s@127.0.0.1:%s\n' "${PROXY_USER}" "${PROXY_PASS}" "${UP_SOCKS_PORT}" >"${WORK}/secrets/proxy_socks"
printf '%s:%s@127.0.0.1:%s\n' "${PROXY_USER}" "${PROXY_PASS}" "${UP_HTTP_PORT}" >"${WORK}/secrets/proxy_http"
# Proxy lines section 9 refuses. The last is the credentials alone, which an
# error that quoted what it could not parse would print; its password has no
# "@", which would make its tail the host.
printf 'socks5://%s:%s@127.0.0.1:%s\n' "${PROXY_USER}" "${PROXY_PASS}" "${UP_SOCKS_PORT}" >"${WORK}/secrets/proxy_scheme"
printf '%s:%s@127.0.0.1\n' "${PROXY_USER}" "${PROXY_PASS}" >"${WORK}/secrets/proxy_no_port"
PROXY_PASS_LONE="lone-$$-$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
printf '%s:%s\n' "${PROXY_USER}" "${PROXY_PASS_LONE}" >"${WORK}/secrets/proxy_no_host"
# A proxy's logins, one per machine, as an operator keeps them: a comment, a
# blank line, and a machine's name after a login. Section 11 refuses the
# second file, whose password is a character short.
ACCT_PASS_A="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
ACCT_PASS_B="$(python3 -c 'import secrets; print(secrets.token_urlsafe(24))')"
printf '# <user>:<password> [# machine]\n\nrelay-1:%s   # relay-1.example.net\n\tbackup.host:%s\n' \
	"${ACCT_PASS_A}" "${ACCT_PASS_B}" >"${WORK}/secrets/proxy_accounts"
printf 'relay-1:%s\n' "${ACCT_PASS_A:0:19}" >"${WORK}/secrets/accounts_short"
# A WireGuard client and the server it dials, both throwaway pairs made for
# this test with `xray wg`. The client's file is a provider's export: a DNS
# line and a script that only wg-quick acts on, which the image leaves out.
WG_CLIENT_KEY="oIpcMCCSlSlYsS8UPcsW+bi2w2wILV0or2aUaUQXqlw="
WG_CLIENT_PUB="pCLEa9XB7e6OThnu46sfdcPzajL24OmQTNFc2bZellM="
WG_PEER_KEY="yPTzGPLjKqW8iLpBIj8v2DdbYUXgAytIa6TJAGdWZUQ="
WG_PEER_PUB="n9B5/K4lyBiSMOPwJLFU1FwOCO8G5b2svYz0pQAbEEA="
printf '%s\n' "${WG_PEER_KEY}" >"${WORK}/secrets/wg_peer_key"
wg_conf() { # <endpoint-line>
	printf '[Interface]\nPrivateKey = %s\nAddress = 10.34.0.3/32\nDNS = 1.1.1.1\nPostUp = true\n\n[Peer]\nPublicKey = %s\n%sAllowedIPs = 192.0.2.0/24\n' \
		"${WG_CLIENT_KEY}" "${WG_PEER_PUB}" "$1"
}
wg_conf "Endpoint = 127.0.0.1:${WG_PORT}
" >"${WORK}/secrets/wg_conf"
# Section 7 refuses this one: a client with nowhere to dial.
wg_conf "" >"${WORK}/secrets/wg_no_endpoint"
# One list of three ways out, the http one pinned first (XRAY_UPSTREAM_PIN), so
# they are upstream-0 (http), upstream-b1 (socks) and upstream-b2 (wireguard).
# The WireGuard line's private key is percent-encoded, as apps share it.
WG_CLIENT_KEY_URL="$(python3 -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=""))' "${WG_CLIENT_KEY}")"
printf '%s\n' "# the ways out, in order" \
	"socks5://${PROXY_USER}:${PROXY_PASS}@127.0.0.1:${UP_SOCKS_PORT} name=isp-socks" \
	"http://${PROXY_USER}:${PROXY_PASS}@127.0.0.1:${UP_HTTP_PORT}    name=isp-http" \
	"wireguard://${WG_CLIENT_KEY_URL}@127.0.0.1:${WG_PORT}?publickey=${WG_PEER_PUB}&address=10.34.0.3/32&allowedips=192.0.2.0/24 name=home" \
	>"${WORK}/secrets/upstreams"
# Section 7 refuses this one: a scheme Xray has no outbound for, with the
# credentials in it, which an error must not quote.
printf 'ss://%s:%s@127.0.0.1:8388\n' "${PROXY_USER}" "${PROXY_PASS}" >"${WORK}/secrets/upstreams_ss"
chmod 0400 "${WORK}/secrets/"*
mkdir "${WORK}/secrets/a_directory"
touch "${WORK}/www/generate_204"
head -c 100000 /dev/zero >"${WORK}/www/down"
printf '203.0.113.7\n' >"${WORK}/www/ip"
SECRETS=("${uuid}" "${uuid^^}" "${ID_67}" "${ID_B}" "${decryption}" "${XHTTP_PATH}" "${SEED}" "${SEED_B64}" "${REALITY_KEY}" "${RELAY_SEED}" "${RELAY_VECTOR_ID}"
	"${PROXY_USER}" "${PROXY_PASS}" "${PROXY_PASS_LONE}" "${PROXY_PASS##*@}" "${WG_CLIENT_KEY}" "${WG_PEER_KEY}"
	"${ACCT_PASS_A}" "${ACCT_PASS_A:0:19}" "${ACCT_PASS_B}")

# client_value <command> <path> [args...]: one of the helper's client-side
# subcommands, with the secrets mounted.
client_value() {
	"${ENGINE}" run --rm "${RUN_ARGS[@]}" -v "${WORK}/secrets:/run/secrets:ro" \
		"${IMAGE}" "$@"
}
encryption="$(client_value vless-encryption /run/secrets/vless_seed)"
client="$("${ENGINE}" run --rm "${IMAGE}" mlkem768 -i "${SEED_B64}" | sed -n 's/^Client: //p')"
[ -n "${client}" ] || fail "xray mlkem768 -i printed no Client line"
[ "${encryption}" = "mlkem768x25519plus.native.0rtt.${client}" ] ||
	fail "vless-encryption printed '${encryption:0:60}...', not the Client key of xray mlkem768 -i for the same seed"
echo "ok: vless-encryption is the Client key xray mlkem768 -i derives from the seed"
printf '%s\n' "${encryption}" >"${WORK}/secrets/vless_encryption"
chmod 0400 "${WORK}/secrets/vless_encryption"

# client_refuses <command> <file> [args...]: exit 78, naming the path.
client_refuses() {
	local rc=0 out
	out="$(client_value "$1" "/run/secrets/$2" "${@:3}" 2>&1)" || rc=$?
	ALL_OUTPUT+="${out}"
	[ "${rc}" = 78 ] || fail "$1 on $2: exited ${rc}, expected 78: ${out}"
	expect_in "$1 refuses $2 (78)" "${out}" "/run/secrets/$2 "
}
for bad in seed_127 seed_not_hex a_directory; do
	client_refuses vless-encryption "${bad}"
done
relay_id="$("${ENGINE}" run --rm "${RUN_ARGS[@]}" -v "${WORK}/secrets:/run/secrets:ro" \
	"${IMAGE}" relay-id /run/secrets/relay_seed "${RELAY_NAME}" "${RELAY_NONCE}")"
[ "${relay_id}" = "${RELAY_VECTOR_ID}" ] || fail "relay-id printed another id than testdata/relay-id.json holds"
echo "ok: relay-id prints the id of testdata/relay-id.json"
printf '%s\n' "${relay_id}" >"${WORK}/secrets/relay_id"
chmod 0400 "${WORK}/secrets/relay_id"
client_refuses relay-id seed_127 "${RELAY_NAME}" "${RELAY_NONCE}"

for _ in 1 2; do
	pin="$(client_value hysteria2-pin /run/secrets/hy2_seed "${HY2_NAME}")"
	[ "${pin}" = "${HY2_PIN}" ] || fail "hysteria2-pin printed ${pin}, not the pin testdata/hysteria2.json holds"
done
echo "ok: hysteria2-pin prints the pin of testdata/hysteria2.json, run after run"
[ "$(client_value hysteria2-auth /run/secrets/hy2_key "${HY2_VECTOR_ID^^}")" = "${HY2_VECTOR_AUTH}" ] ||
	fail "hysteria2-auth printed another password than testdata/hysteria2.json holds"
echo "ok: hysteria2-auth prints the password of testdata/hysteria2.json"
# The first client's password, which the pinned Hysteria2 client logs in with.
HY2_AUTH="$(client_value hysteria2-auth /run/secrets/hy2_key "${uuid}")"
printf '%s\n' "${HY2_AUTH}" >"${WORK}/secrets/hy2_auth"
chmod 0400 "${WORK}/secrets/hy2_auth"
SECRETS+=("${HY2_SEED}" "${HY2_KEY}" "${HY2_AUTH}")
client_refuses hysteria2-pin seed_127 "${HY2_NAME}"
client_refuses hysteria2-auth seed_127 "${uuid}"

password="$(client_value reality-password /run/secrets/reality_key)"
ALL_OUTPUT+="${password}"
public="$("${ENGINE}" run --rm "${IMAGE}" x25519 -i "${REALITY_KEY}" | sed -n 's/^Password (PublicKey): //p')"
[ -n "${public}" ] || fail "xray x25519 -i printed no Password (PublicKey) line"
[ "${password}" = "${public}" ] ||
	fail "reality-password printed '${password}', not the public key xray x25519 -i derives: '${public}'"
echo "ok: reality-password is the public key xray x25519 -i derives from the private key"
# What the REALITY clients below connect with, so a handshake also proves it.
printf '%s\n' "${password}" >"${WORK}/secrets/reality_password"
chmod 0400 "${WORK}/secrets/reality_password"
for bad in reality_42 reality_std reality_padded a_directory; do
	client_refuses reality-password "${bad}"
done
# The key pasted where its path belongs, as `xray x25519 -i` takes it.
rc=0
out="$("${ENGINE}" run --rm "${IMAGE}" reality-password "${REALITY_KEY}" 2>&1)" || rc=$?
ALL_OUTPUT+="${out}"
[ "${rc}" = 2 ] || fail "reality-password given the key itself: exited ${rc}, expected 2"
expect_in "reality-password refuses the key itself as an argument (2)" "${out}" "not an absolute path"
config "${WORK}/conf"
# A second file whose outbounds are the list: Xray's -confdir merges them with
# the first file's, so a static config can route to tags it never spells out.
printf '{"outbounds": {"$upstreams": "/run/secrets/upstreams"}}\n' >"${WORK}/conf/20-upstreams.json"

python3 -m http.server "${TARGET_PORT}" --bind 127.0.0.1 --directory "${WORK}/www" \
	>"${WORK}/httpd.log" 2>&1 &
HTTPD_PID=$!
for _ in $(seq 1 50); do
	curl -fs -o /dev/null "http://127.0.0.1:${TARGET_PORT}/" && break
	sleep 0.2
done

# The REALITY inbound's target, which must speak TLS 1.3: a TLS server with a
# throwaway certificate on loopback, so the test needs no internet.
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
	-keyout "${WORK}/tls.key" -out "${WORK}/tls.crt" -subj /CN=reality.test \
	-addext subjectAltName=DNS:reality.test 2>/dev/null
python3 - "${WORK}" "${TLS_PORT}" >"${WORK}/tlsd.log" 2>&1 <<'PY' &
import socket, ssl, sys, threading
work, port = sys.argv[1], int(sys.argv[2])
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain(work + "/tls.crt", work + "/tls.key")
ctx.set_alpn_protocols(["h2", "http/1.1"])
srv = socket.create_server(("127.0.0.1", port))
def serve(conn):
    try:
        with ctx.wrap_socket(conn, server_side=True) as tls:
            tls.recv(1)
    except OSError:
        pass
while True:
    threading.Thread(target=serve, args=(srv.accept()[0],), daemon=True).start()
PY
TLSD_PID=$!
for _ in $(seq 1 50); do
	(: <"/dev/tcp/127.0.0.1/${TLS_PORT}") 2>/dev/null && break
	sleep 0.2
done

# mode=1777 rather than an owner: Docker's uid= is not Podman's, and Podman's
# U is not in every version CI may have. The entrypoint's chmod to 0700 then
# fails quietly, as it does on any tmpfs another uid owns.
"${ENGINE}" run -d --name "${CTR}" "${RUN_ARGS[@]}" --read-only --tmpfs /run/xray:rw,mode=1777 \
	-v "${WORK}/conf:/etc/xray:ro" -v "${WORK}/secrets:/run/secrets:ro" \
	-e XRAY_HEALTHCHECK_PROXY="http://127.0.0.1:${PROBE_PORT}" \
	-e XRAY_HEALTHCHECK_URL="http://127.0.0.1:${TARGET_PORT}/generate_204" \
	-e XRAY_CONF__loglevel=debug -e XRAY_SMOKE_TYPO=1 \
	-e XRAY_LOCATION_CERT=/usr/local/bin \
	-e XRAY_UPSTREAM_PIN=isp-http \
	"${IMAGE}" >/dev/null

logs=""
for _ in $(seq 1 30); do
	logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
	case "${logs}" in *"Xray ${VERSION} started"*) break ;; esac
	sleep 1
done
ALL_OUTPUT+="${logs}"
expect_in "Xray starts on the resolved config" "${logs}" "Xray ${VERSION} started"
expect_in "it reads the runtime directory" "${logs}" "Reading config: &{Name:/run/xray/10-xray.json"

top="$("${ENGINE}" top "${CTR}" user args | tr -s ' ')"
expect_in "PID 1 is xray, as nonroot (65532)" "${top}" "nonroot /usr/local/bin/xray run -confdir /run/xray"

expect_in "summary header" "${logs}" "[envconf] xray: effective configuration"
expect_in "summary footer" "${logs}" "[envconf] precedence: image default < environment"
expect_in "summary names the version" "${logs}" "xray = Xray ${VERSION} ("
expect_in "summary names the source file" "${logs}" "source=config         /etc/xray/10-xray.json"
expect_in "summary maps the id" "${logs}" \
	"inbounds[0].settings.clients[0].id <- /run/secrets/vless_uuid   (/etc/xray/10-xray.json)"
expect_in "summary maps the decryption" "${logs}" \
	"inbounds[0].settings.decryption <- /run/secrets/vless_decryption"
expect_in "summary maps the path" "${logs}" \
	"inbounds[0].streamSettings.xhttpSettings.path <- /run/secrets/xhttp_path"
expect_in "summary maps the seeded decryption" "${logs}" \
	"inbounds[1].settings.decryption <- \$vlessDecryption /run/secrets/vless_seed"
expect_in "XRAY_CONF__* is reported, not applied" "${logs}" \
	"WARN: XRAY_CONF__loglevel is set, but this image has no XRAY_CONF__ passthrough channel"
expect_in "an unknown XRAY_* name warns" "${logs}" "WARN: XRAY_SMOKE_TYPO is set but neither"
expect_not_in "Xray's own names do not warn" "${logs}" "XRAY_LOCATION_CERT"
expect_in "summary counts the client list" "${logs}" \
	"inbounds[3].settings.clients <- \$vlessClients /run/secrets/vless_clients (2 clients)   (/etc/xray/10-xray.json)"
expect_in "summary shows where the socks upstream is" "${logs}" \
	"outbounds[4].settings <- \$proxy /run/secrets/proxy_socks 127.0.0.1:${UP_SOCKS_PORT}   (/etc/xray/10-xray.json)"
expect_in "summary shows where the http upstream is" "${logs}" \
	"outbounds[5].settings <- \$proxy /run/secrets/proxy_http 127.0.0.1:${UP_HTTP_PORT}   (/etc/xray/10-xray.json)"
expect_in "summary counts the accounts" "${logs}" \
	"inbounds[21].settings.accounts <- \$accounts /run/secrets/proxy_accounts (2 accounts)   (/etc/xray/10-xray.json)"
expect_in "summary shows the WireGuard peer's endpoint" "${logs}" \
	"outbounds[7].settings <- \$wireguard /run/secrets/wg_conf 127.0.0.1:${WG_PORT}   (/etc/xray/10-xray.json)"
expect_in "summary lists the upstreams by tag, name and endpoint, the pinned one first" "${logs}" \
	"outbounds <- \$upstreams /run/secrets/upstreams upstream-0 (isp-http) http 127.0.0.1:${UP_HTTP_PORT}, upstream-b1 (isp-socks) socks 127.0.0.1:${UP_SOCKS_PORT}, upstream-b2 (home) wireguard 127.0.0.1:${WG_PORT}   (/etc/xray/20-upstreams.json)"
expect_in "summary shows the certificate's seed, name and pin" "${logs}" \
	"inbounds[16].streamSettings.tlsSettings.certificates[0] <- \$selfSigned /run/secrets/hy2_seed for ${HY2_NAME}, pin ${HY2_PIN}   (/etc/xray/10-xray.json)"
expect_in "summary counts the Hysteria2 users and names their key" "${logs}" \
	"inbounds[16].settings.users <- \$hysteriaUsers /run/secrets/vless_clients, their passwords derived under /run/secrets/hy2_key (2 clients)   (/etc/xray/10-xray.json)"

# --- 4. one client per device -------------------------------------------------

# via <port>: the status of a GET to the target through that probe inbound.
via() {
	curl --noproxy '' -s -o /dev/null -w '%{http_code}' --max-time 10 \
		-x "http://127.0.0.1:$1" "http://127.0.0.1:${TARGET_PORT}/generate_204" || true
}
[ "$(via "${PROBE_A_PORT}")" = 200 ] || fail "the first client did not connect over REALITY + Vision"
[ "$(via "${PROBE_B_PORT}")" = 200 ] || fail "the named client did not connect over REALITY + Vision"
echo "ok: both clients in the list connect through one REALITY + Vision inbound"

[ "$(via "${PROBE_H_PORT}")" = 200 ] || fail "the Hysteria2 client pinned to hysteria2-pin's pin, with hysteria2-auth's password, did not get through"
echo "ok: a Hysteria2 client pinned to hysteria2-pin's pin, with hysteria2-auth's password, gets through"
code="$(via "${PROBE_HU_PORT}")"
[ "${code}" != 200 ] || fail "the device's UUID logs in to Hysteria2 where the passwords are derived"
echo "ok: the device's UUID is refused as its Hysteria2 password (${code})"
code="$(via "${PROBE_HP_PORT}")"
[ "${code}" != 200 ] || fail "a client pinned to the certificate of another name got through"
echo "ok: a client pinned to the seed's certificate for another name is refused (${code})"

# Revoked by deleting its line and restarting. What is left is a bare UUID and
# a newline, which is how morzer's uuid generator writes the file.
rm -f "${WORK}/secrets/vless_clients"
printf '%s\n' "${uuid}" >"${WORK}/secrets/vless_clients"
chmod 0400 "${WORK}/secrets/vless_clients"
"${ENGINE}" restart "${CTR}" >/dev/null
for _ in $(seq 1 30); do
	logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
	[ "$(printf '%s\n' "${logs}" | grep -c "Xray ${VERSION} started")" -ge 2 ] && break
	sleep 1
done
ALL_OUTPUT+="${logs}"
expect_in "a single bare UUID is a list of one" "${logs}" "/run/secrets/vless_clients (1 client)"
code="$(via "${PROBE_B_PORT}")"
[ "${code}" != 200 ] || fail "the revoked client still connects"
echo "ok: the revoked client is refused (${code})"
[ "$(via "${PROBE_A_PORT}")" = 200 ] || fail "the client left in the list no longer connects"
echo "ok: the client left in the list still connects"
code="$(via "${PROBE_R_PORT}")"
[ "${code}" != 200 ] || fail "a relay's derived id connects with no relays given"
echo "ok: a relay's derived id is refused while the clients are the file alone (${code})"

# A server's relays: the same inbound's clients from the devices, its relays
# and its relay seed, so the relay's derived id gets in.
config "${WORK}/conf" "" "" '{"$vlessClients": {"devices": "/run/secrets/vless_clients", "relays": "/run/secrets/relays", "seed": "/run/secrets/relay_seed"}}'
"${ENGINE}" restart "${CTR}" >/dev/null
for _ in $(seq 1 30); do
	logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
	[ "$(printf '%s\n' "${logs}" | grep -c "Xray ${VERSION} started")" -ge 3 ] && break
	sleep 1
done
ALL_OUTPUT+="${logs}"
expect_in "summary counts the devices and the relays" "${logs}" \
	"inbounds[3].settings.clients <- \$vlessClients /run/secrets/vless_clients and 1 relay(s) from /run/secrets/relays, their ids from /run/secrets/relay_seed (2 clients)"
[ "$(via "${PROBE_R_PORT}")" = 200 ] || fail "the relay did not connect with the id derived for it"
[ "$(via "${PROBE_A_PORT}")" = 200 ] || fail "the device no longer connects beside a relay"
echo "ok: a relay's derived id and the device both connect through the object form"

# --- 5. an upstream proxy from one secret -------------------------------------

[ "$(via "${PROBE_SOCKS_PORT}")" = 200 ] || fail "the socks outbound did not get through its upstream"
[ "$(via "${PROBE_HTTP_PORT}")" = 200 ] || fail "the http outbound did not get through its upstream"
echo "ok: a socks and an http outbound reach their upstreams with the credentials split from one line"
# The upstreams refuse a client without the credentials, so the 2xx above
# proves the outbounds sent them.
code="$(curl --noproxy '' -s -o /dev/null -w '%{http_code}' --max-time 10 \
	-x "http://127.0.0.1:${UP_HTTP_PORT}" "http://127.0.0.1:${TARGET_PORT}/generate_204" || true)"
[ "${code}" = 407 ] || fail "the http upstream answered ${code} to a client without credentials, not 407"
if curl --noproxy '' -s -o /dev/null --max-time 10 \
	-x "socks5://127.0.0.1:${UP_SOCKS_PORT}" "http://127.0.0.1:${TARGET_PORT}/generate_204"; then
	fail "the socks upstream let a client without credentials through"
fi
echo "ok: both upstreams refuse a client without the credentials"
code="$(curl --noproxy '' -s -o /dev/null -w '%{http_code}' --max-time 10 \
	-x "http://127.0.0.1:${PROBE_WG_PORT}" "http://192.0.2.1/generate_204" || true)"
[ "${code}" = 200 ] || fail "the wireguard outbound did not get through its peer (${code})"
echo "ok: a wireguard outbound from one wg-quick file reaches its peer and through it the target"
[ "$(via "${PROBE_UP0_PORT}")" = 200 ] || fail "upstream-0, the pinned http line, did not get through its upstream"
[ "$(via "${PROBE_UP1_PORT}")" = 200 ] || fail "upstream-b1, the socks line, did not get through its upstream"
code="$(curl --noproxy '' -s -o /dev/null -w '%{http_code}' --max-time 10 \
	-x "http://127.0.0.1:${PROBE_UP2_PORT}" "http://192.0.2.1/generate_204" || true)"
[ "${code}" = 200 ] || fail "upstream-b2, the wireguard:// line, did not get through its peer (${code})"
echo "ok: one \$upstreams list makes an http, a socks and a wireguard outbound, in a second file Xray merges, the pinned line first"
# acct <proxy> [user:password]: the status a request through the proxy gets,
# 000 when it gets none.
acct() {
	curl --noproxy '' -s -o /dev/null -w '%{http_code}' --max-time 10 -x "$1" ${2:+--proxy-user "$2"} \
		"http://127.0.0.1:${TARGET_PORT}/generate_204" || true
}
[ "$(acct "http://127.0.0.1:${ACCT_HTTP_PORT}" "relay-1:${ACCT_PASS_A}")" = 200 ] || fail "the first login did not get through the http inbound"
[ "$(acct "http://127.0.0.1:${ACCT_HTTP_PORT}" "backup.host:${ACCT_PASS_B}")" = 200 ] || fail "the second login did not get through the http inbound"
[ "$(acct "socks5h://127.0.0.1:${ACCT_SOCKS_PORT}" "relay-1:${ACCT_PASS_A}")" = 200 ] || fail "the first login did not get through the socks inbound"
[ "$(acct "socks5h://127.0.0.1:${ACCT_SOCKS_PORT}" "backup.host:${ACCT_PASS_B}")" = 200 ] || fail "the second login did not get through the socks inbound"
echo "ok: each login of one \$accounts list gets through an http and a socks inbound"
[ "$(acct "http://127.0.0.1:${ACCT_HTTP_PORT}")" = 407 ] || fail "the http inbound let a client without a login through"
[ "$(acct "http://127.0.0.1:${ACCT_HTTP_PORT}" "relay-1:${ACCT_PASS_B}")" = 407 ] || fail "the http inbound took another line's password"
[ "$(acct "socks5h://127.0.0.1:${ACCT_SOCKS_PORT}")" = 000 ] || fail "the socks inbound let a client without a login through"
[ "$(acct "socks5h://127.0.0.1:${ACCT_SOCKS_PORT}" "relay-1:${ACCT_PASS_B}")" = 000 ] || fail "the socks inbound took another line's password"
[ "$(acct "socks4a://127.0.0.1:${ACCT_SOCKS_PORT}")" = 000 ] || fail "the socks inbound took SOCKS4, which has no password"
echo "ok: both refuse a client without a login, with another line's password, and SOCKS4"
logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
ALL_OUTPUT+="${logs}"

# --- 6. the healthcheck -------------------------------------------------------

hc() { "${ENGINE}" exec "$@" "${CTR}" /usr/local/bin/xray-entrypoint healthcheck 2>&1; }

out="$(hc)" || fail "healthcheck through the probe inbound: ${out}"
ALL_OUTPUT+="${out}"
expect_in "healthcheck exits 0 on a 2xx through the probe inbound and the seeded pair" "${out}" "200 OK"
expect_in "the request reached the target" "$(cat "${WORK}/httpd.log")" '"GET /generate_204 HTTP/1.1" 200'

started=$(date +%s)
rc=0
out="$(hc -e XRAY_HEALTHCHECK_URL=http://192.0.2.1/ -e XRAY_HEALTHCHECK_TIMEOUT=3s)" || rc=$?
elapsed=$(($(date +%s) - started))
[ "${rc}" = 1 ] || fail "unroutable URL: healthcheck exited ${rc}: ${out}"
[ "${elapsed}" -le 6 ] || fail "unroutable URL: healthcheck took ${elapsed}s against a 3s timeout"
echo "ok: an unroutable URL exits 1 within the timeout (${elapsed}s)"

rc=0
out="$(hc -e XRAY_HEALTHCHECK_PROXY=http://127.0.0.1:1)" || rc=$?
[ "${rc}" = 1 ] || fail "dead proxy: healthcheck exited ${rc}: ${out}"
echo "ok: the probe goes through the proxy (a dead one fails a reachable URL)"

# #133: the body against XRAY_HEALTHCHECK_EXPECT. /ip answers with a fixed
# address, as an IP-echo endpoint would.
ip=(-e XRAY_HEALTHCHECK_URL="http://127.0.0.1:${TARGET_PORT}/ip")
out="$(hc "${ip[@]}" -e XRAY_HEALTHCHECK_EXPECT='^203\.0\.113\.7\s*$')" || fail "the expected exit IP: ${out}"
expect_in "a body matching XRAY_HEALTHCHECK_EXPECT passes" "${out}" "matches XRAY_HEALTHCHECK_EXPECT"
rc=0
out="$(hc "${ip[@]}" -e XRAY_HEALTHCHECK_EXPECT='^198\.51\.100\.9\s*$')" || rc=$?
[ "${rc}" = 1 ] || fail "a changed exit IP: healthcheck exited ${rc}: ${out}"
expect_in "a changed exit IP exits 1 and shows the body" "${out}" \
	'does not match XRAY_HEALTHCHECK_EXPECT: "203.0.113.7\n"'

out="$(hc -e XRAY_HEALTHCHECK_PROXY=)" || fail "liveness: ${out}"
expect_in "without a proxy it checks liveness and says egress was not probed" \
	"${out}" "egress was not probed"

# fetch: one request through a proxy, printed as "<bytes> <milliseconds>",
# the exit code saying how it ended (fetchcmd.go's tests cover the stalls).
fetch() { "${ENGINE}" exec "${CTR}" /usr/local/bin/xray-entrypoint fetch "$@"; }
out="$(fetch -proxy "http://127.0.0.1:${PROBE_PORT}" "http://127.0.0.1:${TARGET_PORT}/down")" ||
	fail "fetch through the probe inbound: ${out}"
[ "${out%% *}" = 100000 ] || fail "fetch through the probe inbound printed '${out}', not 100000 bytes"
expect_in "fetch's request reached the target" "$(cat "${WORK}/httpd.log")" '"GET /down HTTP/1.1" 200'
echo "ok: fetch through the probe inbound counts the whole body (${out})"
rc=0
out="$(fetch -proxy http://127.0.0.1:1 "http://127.0.0.1:${TARGET_PORT}/down" 2>/dev/null)" || rc=$?
[ "${rc}" = 1 ] && [ "${out%% *}" = 0 ] || fail "fetch through a dead proxy: exited ${rc}, printed '${out}'"
rc=0
out="$(fetch "http://127.0.0.1:${TARGET_PORT}/down" 2>&1)" || rc=$?
[ "${rc}" = 2 ] || fail "fetch without -proxy: exited ${rc}: ${out}"
echo "ok: fetch goes only through a proxy: a dead one exits 1, none at all 2"

"${ENGINE}" rm -f "${CTR}" >/dev/null

# --- 7. a subscription ----------------------------------------------------------

# $subscription: the outbounds of the Xray config a URL serves, fetched again
# every XRAY_SUBSCRIPTION_INTERVAL. The probe port goes to a balancer of the
# subscription's tags. A subscription may only hold VLESS, Hysteria2 and a
# dns-out outbound, so its first config has one VLESS outbound to this Xray's
# own VLESS inbound, which goes on to the target; its second, one VLESS
# outbound to a port nothing listens on; its third, one Xray refuses; its
# fourth, a freedom outbound, which the fetcher refuses. The file's first URL
# is down, so each fetch goes on to its second.
SUB_TOKEN="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
SUB_ID="$(cat /proc/sys/kernel/random/uuid)"
SECRETS+=("${SUB_TOKEN}")
serve() { printf '{"outbounds": [%s]}\n' "$1" >"${WORK}/www/${SUB_TOKEN}.json"; }
vless() { printf '{"tag": "%s", "protocol": "vless", "settings": {"address": "127.0.0.1", "port": %s, "id": "%s", "encryption": "none"}}' "$1" "$2" "${SUB_ID}"; }
serve "$(vless sub-a "${SUB_VLESS_PORT}")"
printf 'http://127.0.0.1:1/%s.json\n# a spare\nhttp://127.0.0.1:%s/%s.json\n' "${SUB_TOKEN}" "${TARGET_PORT}" "${SUB_TOKEN}" \
	>"${WORK}/secrets/subscription_url"
mkdir -p "${WORK}/sub"
cat >"${WORK}/sub/10-local.json" <<EOF
{"inbounds": [{"listen": "127.0.0.1", "port": ${PROBE_PORT}, "protocol": "http"},
   {"listen": "127.0.0.1", "port": ${SUB_VLESS_PORT}, "protocol": "vless", "tag": "sub-in",
    "settings": {"clients": [{"id": "${SUB_ID}"}], "decryption": "none"}}],
 "outbounds": [{"tag": "block", "protocol": "blackhole"},
   {"tag": "to-target", "protocol": "freedom", "settings": {"redirect": "127.0.0.1:${TARGET_PORT}", "finalRules": [{"action": "allow"}]}}],
 "routing": {"balancers": [{"tag": "sub", "selector": ["sub-"]}],
   "rules": [{"type": "field", "inboundTag": ["sub-in"], "outboundTag": "to-target"},
     {"type": "field", "network": "tcp", "balancerTag": "sub"}]}}
EOF
printf '{"outbounds": {"$subscription": "/run/secrets/subscription_url"}}\n' >"${WORK}/sub/20-sub.json"

# run_sub <log needle>: the container on the subscription config, until the needle is in its log.
# The cache is a new named volume on the image's /var/lib/xray, which 65532 can write to.
run_sub() {
	"${ENGINE}" run -d --name "${CTR}" "${RUN_ARGS[@]}" --read-only --tmpfs /run/xray:rw,mode=1777 \
		-v "${WORK}/sub:/etc/xray:ro" -v "${WORK}/secrets:/run/secrets:ro" -v "${CTR}-state:/var/lib/xray" \
		-e XRAY_SUBSCRIPTION_INTERVAL=2s -e XRAY_SUBSCRIPTION_CACHE=/var/lib/xray "${IMAGE}" >/dev/null
	wait_sub "$1"
}
wait_sub() {
	for _ in $(seq 1 30); do
		logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
		case "${logs}" in *"$1"*) return 0 ;; esac
		sleep 1
	done
	printf '%s\n' "${logs}" | tail -20
	fail "no '$1' in the log"
}

run_sub "Xray ${VERSION} started"
expect_in "the summary names the subscription and its outbounds, not the URL" "${logs}" \
	"outbounds <- \$subscription /run/secrets/subscription_url 1 outbound(s)"
expect_in "the URL that is down is named by its line" "${logs}" \
	"subscription: /run/secrets/subscription_url: line 1: could not be fetched"
[ "$(via "${PROBE_PORT}")" = 200 ] || fail "the subscription's VLESS outbound did not reach the target"
echo "ok: a \$subscription's outbound, from its second URL, carries the balancer's traffic"
out="$(hc -e XRAY_HEALTHCHECK_PROXY=)" || fail "liveness under the entrypoint: ${out}"
echo "ok: liveness passes with Xray the entrypoint's child"

serve "$(vless sub-b 1)"
wait_sub "1 outbound(s); restarting Xray on it"
sleep 1
[ "$(via "${PROBE_PORT}")" != 200 ] || fail "the changed subscription did not take the working outbound away"
echo "ok: a changed subscription restarts Xray on its outbounds"

serve '{"tag": "sub-c", "protocol": "vless", "streamSettings": {"network": "nonsense"}}'
wait_sub "Xray keeps the config it runs"
[ "$(via "${PROBE_PORT}")" != 200 ] || fail "a refused subscription changed what Xray runs"
[ "$("${ENGINE}" inspect -f '{{.State.Running}}' "${CTR}")" = true ] || fail "Xray stopped after a refused subscription"
echo "ok: a subscription xray run -test refuses leaves Xray on the config it runs"

serve '{"tag": "sub-d", "protocol": "freedom"}'
wait_sub 'outbound 1 ("sub-d") is "freedom", which a dotdash subscription never serves'
wait_sub "Xray keeps what it has"
[ "$("${ENGINE}" inspect -f '{{.State.Running}}' "${CTR}")" = true ] || fail "Xray stopped after a subscription the fetcher refused"
echo "ok: a subscription with an outbound dotdash never serves is refused, and Xray keeps what it has"
ALL_OUTPUT+="$("${ENGINE}" logs "${CTR}" 2>&1)"
"${ENGINE}" rm -f "${CTR}" >/dev/null

# Unreachable at start: the copy in the cache, the last one Xray accepted.
printf 'http://127.0.0.1:1/%s.json\n' "${SUB_TOKEN}" >"${WORK}/secrets/subscription_url"
run_sub "Xray ${VERSION} started"
expect_in "unreachable at start, it starts on the cached copy" "${logs}" "starting on the copy in XRAY_SUBSCRIPTION_CACHE"
expect_in "the copy is the last config Xray accepted" "${logs}" "prepend outbound with tag: sub-b"
ALL_OUTPUT+="${logs}"
"${ENGINE}" rm -f "${CTR}" >/dev/null

# --- 8. geodata from a URL ---------------------------------------------------

# XRAY_GEOSITE: a geosite.dat of one list, SMOKETEST, which the image's own
# lacks, so a rule naming it passes only on the fetched file. Hand-made in
# geosite.dat's protobuf form: GeoSiteList{GeoSite{"SMOKETEST", Domain{Domain,
# "smoke.test"}}}.
printf '\x0a\x1b\x0a\x09SMOKETEST\x12\x0e\x08\x02\x12\x0asmoke.test' >"${WORK}/geosite-smoke.dat"
GEO_SHA="$(sha256sum "${WORK}/geosite-smoke.dat" | cut -d' ' -f1)"
mkdir -p "${WORK}/geo"
# geo_config [rule]: a probe inbound to a direct outbound, and with an argument
# a rule naming SMOKETEST.
geo_config() {
	local rule=""
	[ -z "${1:-}" ] || rule='{"type": "field", "domain": ["geosite:smoketest"], "outboundTag": "direct"},'
	cat >"${WORK}/geo/10-geo.json" <<EOF
{"inbounds": [{"listen": "127.0.0.1", "port": ${PROBE_PORT}, "protocol": "http"}],
 "outbounds": [{"tag": "direct", "protocol": "freedom", "settings": {"finalRules": [{"action": "allow"}]}}],
 "routing": {"rules": [${rule} {"type": "field", "network": "tcp", "outboundTag": "direct"}]}}
EOF
}
# run_geo <state> <log needle>: the container, its XRAY_GEODATA_DIR on the
# named volume or the tmpfs <state> names, until the needle is in its log.
run_geo() {
	local state=(-v "${CTR}-geo:/var/lib/xray")
	# shellcheck disable=SC2054 # the commas are the option's own
	[ "$1" = volume ] || state=(--tmpfs /var/lib/xray:rw,mode=1777)
	"${ENGINE}" run -d --name "${CTR}" "${RUN_ARGS[@]}" --read-only --tmpfs /run/xray:rw,mode=1777 \
		-v "${WORK}/geo:/etc/xray:ro" "${state[@]}" -e XRAY_SUBSCRIPTION_INTERVAL=2s \
		-e XRAY_GEOSITE="http://127.0.0.1:${TARGET_PORT}/geosite-smoke.dat ${GEO_SHA}" \
		-e XRAY_GEODATA_DIR=/var/lib/xray/geodata "${IMAGE}" >/dev/null
	wait_sub "$2"
}

# Not served at start: Xray starts on the image's own, and restarts on the
# pinned file once it is.
rm -f "${WORK}/www/geosite-smoke.dat"
geo_config
run_geo volume "Xray ${VERSION} started"
expect_in "nothing kept, it starts on the image's own" "${logs}" \
	"geosite.dat: starting on the image's own, and fetching the pinned one once Xray runs"
wait_sub "geosite.dat: its URL answered 404 Not Found; Xray keeps the one it has"
cp "${WORK}/geosite-smoke.dat" "${WORK}/www/geosite-smoke.dat"
wait_sub "geosite.dat: fetched, its sha256 the pinned one, and the running config passes on it"
for _ in $(seq 1 30); do
	logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
	[ "$(printf '%s\n' "${logs}" | grep -c "Xray ${VERSION} started")" -ge 2 ] && break
	sleep 1
done
[ "$(printf '%s\n' "${logs}" | grep -c "Xray ${VERSION} started")" -ge 2 ] || fail "Xray did not restart on the fetched geosite.dat"
echo "ok: a pinned geosite.dat fetched once Xray runs restarts Xray on it"
"${ENGINE}" rm -f "${CTR}" >/dev/null

# Kept: a rule naming its list starts on the copy, with the URL gone.
rm -f "${WORK}/www/geosite-smoke.dat"
geo_config rule
run_geo volume "Xray ${VERSION} started"
expect_not_in "the kept copy is not fetched again" "${logs}" "answered 404"
[ "$(via "${PROBE_PORT}")" = 200 ] || fail "the probe did not get out on the fetched geosite.dat"
echo "ok: a rule naming a list only the fetched geosite.dat has starts on the kept copy"
"${ENGINE}" rm -f "${CTR}" >/dev/null

# Neither kept nor served: the rule can't pass, and the refusal says why.
run_geo tmpfs "FATAL"
expect_in "a rule naming a list not fetched yet is refused, and why" "${logs}" \
	"another geosite.dat than the pinned one, not fetched yet"
ALL_OUTPUT+="${logs}"
"${ENGINE}" rm -f "${CTR}" >/dev/null

# Not kept but served, as on a new machine: the start fetches it directly,
# once, tests it and runs on it.
cp "${WORK}/geosite-smoke.dat" "${WORK}/www/geosite-smoke.dat"
run_geo tmpfs "Xray ${VERSION} started"
expect_in "a new machine fetches the pinned file at start when the config needs it" "${logs}" \
	"fetching the pinned ones directly, once"
[ "$(via "${PROBE_PORT}")" = 200 ] || fail "the probe did not get out on the geosite.dat fetched at start"
echo "ok: a rule naming a list of the pinned file starts on an empty XRAY_GEODATA_DIR"
ALL_OUTPUT+="${logs}"
"${ENGINE}" rm -f "${CTR}" >/dev/null

# --- 9. a dotdash relay's gateway ---------------------------------------------

# A relay's config as its template writes it: $gateway alone in a file, and
# the device inbounds, the API and the online counts beside it. With no
# network: what is proved here is that Xray takes every shape the generator
# makes; section 13 carries traffic through one.
# gw_config <dir> <gateway options>
gw_config() {
	mkdir -p "$1"
	printf '{"$gateway": {"servers": "/run/secrets/gw_servers"%s}}\n' "${2:+, $2}" >"$1/gateway.json"
	cat >"$1/xray.json" <<-EOF
		{"log": {"loglevel": "warning"},
		 "api": {"tag": "api", "listen": "127.0.0.1:10085", "services": ["HandlerService", "RoutingService", "StatsService"]},
		 "stats": {}, "policy": {"levels": {"0": {"statsUserOnline": true}}},
		 "inbounds": [{"tag": "devices", "listen": "0.0.0.0", "port": 8443, "protocol": "vless",
		   "settings": {"clients": {"\$gatewayClients": "vless"}, "flow": "xtls-rprx-vision", "decryption": {"\$vlessDecryption": "/run/secrets/vless_seed"}},
		   "streamSettings": {"network": "raw", "security": "reality", "realitySettings": {"target": "127.0.0.1:${TLS_PORT}", "serverNames": ["relay.test"],
		     "privateKey": {"\$file": "/run/secrets/reality_key"}, "shortIds": [""]}}},
		  {"tag": "devices-xhttp", "listen": "0.0.0.0", "port": 8080, "protocol": "vless",
		   "settings": {"clients": {"\$gatewayClients": "vless"}, "decryption": "none"},
		   "streamSettings": {"network": "xhttp", "xhttpSettings": {"path": "/x", "mode": "auto"}}}]}
	EOF
}
# gw_run <label> <conf-dir> [what]: Xray starts on it.
gw_run() {
	"${ENGINE}" run -d --name "${CTR}" --network none --userns keep-id:uid=65532,gid=65532 --read-only --tmpfs /run/xray:rw,mode=1777 \
		-v "$2:/etc/xray:ro" -v "${WORK}/secrets:/run/secrets:ro" "${IMAGE}" >/dev/null
	for _ in $(seq 1 30); do
		logs="$("${ENGINE}" logs "${CTR}" 2>&1)"
		case "${logs}" in *"Xray ${VERSION} started"* | *FATAL*) break ;; esac
		sleep 1
	done
	ALL_OUTPUT+="${logs}"
	expect_in "Xray starts on ${3:-a gateway}: $1" "${logs}" "Xray ${VERSION} started"
	"${ENGINE}" rm -f "${CTR}" >/dev/null
}
GW_ID_B="$("${ENGINE}" run --rm "${IMAGE}" uuid)"
SECRETS+=("${GW_ID_B}")
server1() { # <name> <hosts> <id> [fields...]
	printf 'server/1 %s %s 443 %s 0a1b %s %s' "$1" "$2" "${password}" "${encryption}" "$3"
	shift 3
	[ $# = 0 ] || printf ' %s' "$@"
	printf '\n'
}
{
	echo "# server/1 lines, as each server's relay-config prints them"
	server1 a a1.test,a2.test "${uuid}" xr=8444,0a1b2c address=127.0.0.1,127.0.0.2
	server1 b b.test "${GW_ID_B}"
} >"${WORK}/secrets/gw_servers"
printf '%s\n' "relay/1 y 0123456789abcdef y.test y.test ${password} 0a1b ${encryption} xhttp=0a1b2c" \
	"relay/1 z fedcba9876543210 z.test z.test ${password} 0a1b ${encryption} xhttp=0a1b2c" >"${WORK}/secrets/gw_via"
printf '# none yet\n' >"${WORK}/secrets/gw_idle"
# Refused: a group whose name has a dash, which another's selector would take.
server1 a-b a.test "${uuid}" >"${WORK}/secrets/gw_dash"
chmod 0400 "${WORK}/secrets/gw_"*

gw_config "${WORK}/gw-reality"
gw_run "two groups, one cloned, REALITY with Vision" "${WORK}/gw-reality"
expect_in "summary counts the groups and their legs" "${logs}" \
	"the top level <- \$gateway 2 group(s), each with its legs: a (2), b (1); 0 via hop(s)   (/etc/xray/gateway.json)"
expect_in "summary counts the gateway's devices" "${logs}" \
	"inbounds[0].settings.clients <- \$gatewayClients (0 clients now; the agent keeps them current)"
gw_config "${WORK}/gw-xr" '"serverLink": "xhttp-reality", "ipv6": "block", "tunnelGroup": "b"'
gw_run "XHTTP with REALITY to one group, ipv6 block" "${WORK}/gw-xr"
gw_config "${WORK}/gw-via" '"via": "/run/secrets/gw_via", "viaLink": "xhttp", "viaFingerprint": "none"'
gw_run "through two relays, by XHTTP" "${WORK}/gw-via"
gw_config "${WORK}/gw-via-reality" '"via": "/run/secrets/gw_via", "tunnelGroup": "b,a"'
gw_run "through two relays, by REALITY, the tunnel through both groups" "${WORK}/gw-via-reality"
mkdir -p "${WORK}/gw-idle" && cp "${WORK}/gw-reality/"*.json "${WORK}/gw-idle/"
sed -i 's#/run/secrets/gw_servers#/run/secrets/gw_idle#' "${WORK}/gw-idle/gateway.json"
gw_run "idle, with no server yet" "${WORK}/gw-idle"
expect_in "an idle relay says it lets nobody in" "${logs}" "no group yet: every device is refused"

# --- 10. a dotdash canary's targets -------------------------------------------

# A canary's config as its template writes it: $canary alone in a file, the
# log beside it. With no network, as for the gateway: what is proved here is
# that Xray takes every check $canary makes, of every transport and option a
# line can name, and starts on a canary with no target yet.
# cn_config <dir> <targets file>
cn_config() {
	mkdir -p "$1"
	printf '{"$canary": {"targets": "%s", "udp_target": "1.1.1.1:53"}}\n' "$2" >"$1/canary.json"
	printf '{"log": {"loglevel": "warning", "access": "none"}}\n' >"$1/log.json"
}
CN_SEED="cnseed$$" CN_AUTH="cnauth$$" CN_PATH="cnpath$$" CN_CDN="cncdn$$" CN_DOOR="cndoor$$"
SECRETS+=("${CN_SEED}" "${CN_AUTH}" "${CN_PATH}" "${CN_CDN}" "${CN_DOOR}")
canary1() { # <key> <address> <encryption> [tokens...]
	printf 'canary/1 %s r.test %s 443 %s 0a1b %s %s' "$1" "$2" "${password}" "$3" "${uuid}"
	shift 3
	[ $# = 0 ] || printf ' %s' "$@"
	printf '\n'
}
{
	echo "# canary/1 lines, as the manager renders them"
	canary1 spb@lv 192.0.2.5 "${encryption}" "xhttp=/${CN_PATH}" xr=8444 "kcp=8445,dtls,quic,${CN_SEED}" "hy2=8448,${CN_AUTH},${HY2_PIN}" \
		cdn=c1.test,c2.test "cdnpath=${CN_CDN}" "door=d.test/${CN_DOOR},e.test"
	canary1 spb@ge 2001:db8::5 "${encryption}" "kcp=8445,wechat,none,${CN_SEED}" "hy2=8448,${CN_AUTH},none"
	canary1 ge-1@ge g.test none "xhttp=${CN_PATH}" "door=d.test/${CN_DOOR}"
} >"${WORK}/secrets/cn_targets"
printf '# none yet\n' >"${WORK}/secrets/cn_empty"
# Refused: a line whose port is 0, which the error names by its number and key.
{
	canary1 spb@lv 192.0.2.5 none
	canary1 lv-1@lv 192.0.2.6 none | sed 's/ 443 / 0 /'
} >"${WORK}/secrets/cn_bad"
chmod 0400 "${WORK}/secrets/cn_"*

cn_config "${WORK}/cn" /run/secrets/cn_targets
gw_run "three targets, every transport, CDN and door" "${WORK}/cn" "a canary"
expect_in "summary counts the targets and their checks" "${logs}" \
	"the top level <- \$canary 3 target(s) from /run/secrets/cn_targets, each with its checks: spb@lv (10), spb@ge (4), ge-1@ge (4)   (/etc/xray/canary.json)"
cn_config "${WORK}/cn-empty" /run/secrets/cn_empty
gw_run "no target yet" "${WORK}/cn-empty" "a canary"
expect_in "an empty canary says every check fails" "${logs}" "no target in /run/secrets/cn_empty yet: every check fails"
cn_config "${WORK}/cn-absent" /run/secrets/cn_absent
gw_run "a targets file not there yet" "${WORK}/cn-absent" "a canary"

# --- 11. refusals -------------------------------------------------------------

# refuse <label> <needle> <conf-dir> [run args...]: exit 78, needle in output.
# Bounded, so a case that starts Xray instead fails rather than hangs.
refuse() {
	local label="$1" needle="$2" conf="$3" rc=0 out
	shift 3
	out="$(timeout 60 "${ENGINE}" run --rm --name "${CTR}-refusal" "${RUN_ARGS[@]}" \
		-v "${conf}:/etc/xray:ro" -v "${WORK}/secrets:/run/secrets:ro" \
		"$@" "${IMAGE}" 2>&1)" || rc=$?
	"${ENGINE}" rm -f "${CTR}-refusal" >/dev/null 2>&1 || true
	ALL_OUTPUT+="${out}"
	[ "${rc}" = 78 ] || {
		printf '%s\n' "${out}" | tail -20
		fail "${label}: exited ${rc}, expected 78"
	}
	expect_in "refused (78): ${label}" "${out}" "${needle}"
}

config "${WORK}/missing" '{"$file": "/run/secrets/absent"}'
refuse "a missing file" \
	"/etc/xray/10-xray.json: inbounds[0].settings.clients[0].id: /run/secrets/absent does not exist" \
	"${WORK}/missing"

config "${WORK}/directory" '{"$file": "/run/secrets/a_directory"}'
refuse "a directory at the referenced path" \
	"inbounds[0].settings.clients[0].id: /run/secrets/a_directory is a directory" \
	"${WORK}/directory"

config "${WORK}/relative" '{"$file": "rel/path"}'
refuse "a relative path" \
	'inbounds[0].settings.clients[0].id: "$file" must be an absolute path' "${WORK}/relative"

config "${WORK}/other-key" '{"$file": "/x", "other": 1}'
refuse "\$file beside another key" \
	'inbounds[0].settings.clients[0].id: an object holding "$file" holds nothing else, and this one also holds other' \
	"${WORK}/other-key"

config "${WORK}/yaml"
printf 'log:\n  loglevel: debug\n' >"${WORK}/yaml/20-log.yaml"
refuse "a .yaml file in the source directory" "/etc/xray/20-log.yaml is not a .json file" "${WORK}/yaml"

printf '%s\n' "x" >"${WORK}/locked"
chmod 0000 "${WORK}/locked"
refuse "a file uid 65532 cannot read" "/run/secrets/vless_uuid is not readable by uid 65532" \
	"${WORK}/conf" -v "${WORK}/locked:/run/secrets/vless_uuid:ro"

# Xray quotes the id it rejects. It must not reach the log.
BAD_ID="smoke-secret-not-a-uuid-$$-0123456789"
printf '%s\n' "${BAD_ID}" >"${WORK}/bad_id"
chmod 0400 "${WORK}/bad_id"
refuse "a config xray run -test rejects" "invalid UUID: <redacted>" \
	"${WORK}/conf" -v "${WORK}/bad_id:/run/secrets/vless_uuid:ro"
SECRETS+=("${BAD_ID}")

config "${WORK}/short-seed" "" '{"$vlessDecryption": "/run/secrets/seed_127"}'
refuse "a seed of 127 hex characters" \
	"inbounds[1].settings.decryption: /run/secrets/seed_127 does not hold a seed" "${WORK}/short-seed"

# label:file:message, the message after the path. ids must not be in any.
for case in "a name with a space:three_fields:line 2: the field after the name is not desktop or mobile" \
	"an id that is not a UUID:not_uuid:line 2: the id is not a UUID" \
	"a name outside the allowed characters:bad_name:line 1: the name is not 1 to 64" \
	"the same id twice, in another case:same_id:line 3: the id is the one on line 1" \
	"the same name twice, in another case:same_name:line 2: the name is the one on line 1" \
	"ids that differ only in bytes 6 and 7:bytes_67:line 2 (phone@b): the id differs from line 1's (phone@a) only in bytes 6 and 7" \
	"only comments and blank lines:none:lists no client"; do
	label="${case%%:*}" rest="${case#*:}"
	file="clients_${rest%%:*}" needle="${rest#*:}"
	config "${WORK}/${file}" "" "" "{\"\$vlessClients\": \"/run/secrets/${file}\"}"
	refuse "a client list with ${label}" \
		"inbounds[3].settings.clients: /run/secrets/${file} ${needle}" "${WORK}/${file}"
done

config "${WORK}/hy2_address" "" "" "" "" "" '{"$selfSigned": {"seed": "/run/secrets/hy2_seed", "name": "192.0.2.1"}}'
refuse "a certificate from a seed for an address" \
	'inbounds[16].streamSettings.tlsSettings.certificates[0]: "name" of "$selfSigned" is not a DNS name' "${WORK}/hy2_address"
config "${WORK}/hy2_short" "" "" "" "" "" '{"$selfSigned": {"seed": "/run/secrets/seed_127", "name": "example.com"}}'
refuse "a certificate from a seed of 127 hex characters" \
	"inbounds[16].streamSettings.tlsSettings.certificates[0]: /run/secrets/seed_127 does not hold a seed: 64 lowercase hex characters" "${WORK}/hy2_short"

config "${WORK}/relays_legacy" "" "" '{"$vlessClients": {"devices": "/run/secrets/vless_clients", "relays": "/run/secrets/relays_legacy", "seed": "/run/secrets/relay_seed"}}'
refuse "a relay line with no relay/1 tag" \
	"inbounds[3].settings.clients: /run/secrets/relays_legacy line 1: not a relay/1 line" "${WORK}/relays_legacy"

mkdir -p "${WORK}/gw-dash" && cp "${WORK}/gw-reality/"*.json "${WORK}/gw-dash/"
sed -i 's#/run/secrets/gw_servers#/run/secrets/gw_dash#' "${WORK}/gw-dash/gateway.json"
refuse "a server line whose group name has a dash" \
	"/etc/xray/gateway.json: the top level: /run/secrets/gw_dash line 1: the name is not 1 to 16 lowercase letters and digits" "${WORK}/gw-dash"
mkdir -p "${WORK}/gw-routing" && cp "${WORK}/gw-reality/"*.json "${WORK}/gw-routing/"
printf '{"routing": {"rules": [{"network": "tcp,udp", "outboundTag": "direct"}]}, "outbounds": [{"tag": "direct", "protocol": "freedom"}]}\n' >"${WORK}/gw-routing/zz.json"
refuse "a gateway beside a file of its own routing" "/etc/xray/zz.json holds outbounds, which only \$gateway may" "${WORK}/gw-routing"
mkdir -p "${WORK}/gw-online" && cp "${WORK}/gw-reality/"*.json "${WORK}/gw-online/"
sed -i 's#"statsUserOnline": true#"statsUserUplink": true#' "${WORK}/gw-online/xray.json"
refuse "a gateway without online counts" '"policy": {"levels": {"0": {"statsUserOnline": true}}}' "${WORK}/gw-online"

cn_config "${WORK}/cn-bad" /run/secrets/cn_bad
refuse "a canary line whose port is 0" \
	"/etc/xray/canary.json: the top level: /run/secrets/cn_bad line 2 (lv-1@lv): the port is not a number from 1 to 65535" "${WORK}/cn-bad"
cn_config "${WORK}/cn-routing" /run/secrets/cn_targets
printf '{"outbounds": [{"tag": "direct", "protocol": "freedom"}]}\n' >"${WORK}/cn-routing/zz.json"
refuse "a canary beside a file of its own outbounds" "/etc/xray/zz.json holds outbounds, which only \$canary may" "${WORK}/cn-routing"
mkdir -p "${WORK}/cn-log"
printf '{"log": {"loglevel": "warning"}, "$canary": {"targets": "/run/secrets/cn_targets", "udp_target": "1.1.1.1:53"}}\n' >"${WORK}/cn-log/canary.json"
refuse "a canary beside the log in one object" 'an object holding "$canary" holds nothing else, and this one also holds log' "${WORK}/cn-log"

# label:file:message, as above. Neither the user nor the password may be in any.
for case in "a scheme:scheme:holds a URL. Write user:pass@host:port, without the scheme" \
	"no port:no_port:does not hold [user:pass@]host:port: it does not end in a host, a colon and a port" \
	"the credentials and no host:no_host:does not hold [user:pass@]host:port: there is no @, and a host with no dot"; do
	label="${case%%:*}" rest="${case#*:}"
	file="proxy_${rest%%:*}" needle="${rest#*:}"
	config "${WORK}/${file}" "" "" "" "{\"\$proxy\": \"/run/secrets/${file}\"}"
	refuse "a proxy line with ${label}" \
		"outbounds[4].settings: /run/secrets/${file} ${needle}" "${WORK}/${file}"
done

config "${WORK}/wg_no_endpoint" "" "" "" "" '{"$wireguard": "/run/secrets/wg_no_endpoint"}'
refuse "a wg-quick file whose peer has no Endpoint" \
	"outbounds[7].settings: /run/secrets/wg_no_endpoint the [Peer] on line 7 has no Endpoint" "${WORK}/wg_no_endpoint"

config "${WORK}/upstreams_ss"
printf '{"outbounds": {"$upstreams": "/run/secrets/upstreams_ss"}}\n' >"${WORK}/upstreams_ss/20-upstreams.json"
refuse "an upstreams line whose scheme Xray has no outbound for" \
	"/etc/xray/20-upstreams.json: outbounds: /run/secrets/upstreams_ss line 1: its scheme is not socks5" "${WORK}/upstreams_ss"
refuse "a pin no upstreams line is named" \
	'XRAY_UPSTREAM_PIN names "nowhere", which no line has as its name' "${WORK}/conf" -e XRAY_UPSTREAM_PIN=nowhere

refuse "a subscription proxy with a login, which the environment would show" \
	"XRAY_SUBSCRIPTION_PROXY holds a login" "${WORK}/conf" -e XRAY_SUBSCRIPTION_PROXY=socks5://u:p@127.0.0.1:1
refuse "a subscription cache in the source directory, whose files it would replace" \
	"XRAY_SUBSCRIPTION_CACHE (/etc/xray) overlaps" "${WORK}/conf" -e XRAY_SUBSCRIPTION_CACHE=/etc/xray

config "${WORK}/accounts-short" "" "" "" "" "" "" '{"$accounts": "/run/secrets/accounts_short"}'
refuse "an accounts list with a password a character short" \
	"inbounds[20].settings.accounts: /run/secrets/accounts_short line 1: the password is shorter than 20 characters" \
	"${WORK}/accounts-short"

# RE2 has no lookahead. Found at deployment, not as an unhealthy container.
refuse "a healthcheck expression that does not compile" \
	"XRAY_HEALTHCHECK_EXPECT is not a regular expression in Go's RE2 syntax" \
	"${WORK}/conf" -e 'XRAY_HEALTHCHECK_EXPECT=^(?!10\.)'

# Docker's read_only. Podman's --read-only also mounts a tmpfs on /run, which
# the image works with.
refuse "a read-only root without a tmpfs" "XRAY_RUNTIME_DIR is /run/xray, which is not writable by uid 65532" \
	"${WORK}/conf" --read-only --read-only-tmpfs=false

# --- 12. no secret anywhere ---------------------------------------------------

for s in "${SECRETS[@]}"; do
	case "${ALL_OUTPUT}" in
	*"${s}"*) fail "a secret value appears in the output" ;;
	esac
done
echo "ok: no secret value in any log, summary or refusal"

# --- 13. a dotdash relay's gateway, end to end --------------------------------

# Stand-in servers and devices around a relay, on loopback: smoke-gateway.sh.
ENGINE="${ENGINE}" bash "$(dirname "$0")/smoke-gateway.sh" "${IMAGE}"

# --- 14. hybrid key exchange --------------------------------------------------

# Spec 0008 row 3 and row 4, in a container of their own: a VLESS + TLS inbound for
# `xray tls ping`, and a VLESS + REALITY inbound with "show" on, whose target is
# an OpenSSL 3.5 server offering X25519MLKEM768, reached through a chrome
# client. postgres:18's OpenSSL, as the caddy and mihomo smoke tests use; the
# runner's OpenSSL 3.0 has no ML-KEM. A REALITY session uses the group its
# target chose, and a target without ALPN fails every REALITY handshake. The
# keys and the id are made here and protect nothing else, so the auth key
# "show" prints a part of may reach the output when a check fails.
KX_TLS_PORT=$((BASE + 24))
KX_REALITY_PORT=$((BASE + 25))
KX_TARGET_PORT=$((BASE + 26))
KX_PROBE_PORT=$((BASE + 27))
"${ENGINE}" run -d --name "${CTR}-target" --network host --entrypoint sh postgres:18 -c \
	"openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=reality.test -keyout /k -out /c 2>/dev/null &&
	tail -f /dev/null | openssl s_server -accept 127.0.0.1:${KX_TARGET_PORT} -cert /c -key /k -tls1_3 -alpn h2,http/1.1 -groups X25519MLKEM768:X25519 -www" >/dev/null
keys="$("${ENGINE}" run --rm "${IMAGE}" x25519)"
kx_private="$(printf '%s\n' "${keys}" | sed -n 's/^PrivateKey: //p')"
kx_public="$(printf '%s\n' "${keys}" | sed -n 's/^Password (PublicKey): //p')"
[ -n "${kx_private}" ] && [ -n "${kx_public}" ] || fail "xray x25519 printed no key pair"
kx_id="$(python3 -c 'import uuid; print(uuid.uuid4())')"
mkdir -p "${WORK}/kx"
cat >"${WORK}/kx/10-xray.json" <<-EOF
	{
	  "inbounds": [
	    {"tag": "kx-tls", "listen": "127.0.0.1", "port": ${KX_TLS_PORT}, "protocol": "vless",
	     "settings": {"clients": [{"id": "${kx_id}"}], "decryption": "none"},
	     "streamSettings": {"network": "raw", "security": "tls",
	                        "tlsSettings": {"certificates": [{"\$selfSigned": {"seed": "/run/secrets/hy2_seed", "name": "${HY2_NAME}"}}]}}},
	    {"tag": "kx-reality", "listen": "127.0.0.1", "port": ${KX_REALITY_PORT}, "protocol": "vless",
	     "settings": {"clients": [{"id": "${kx_id}"}], "decryption": "none"},
	     "streamSettings": {"network": "raw", "security": "reality",
	                        "realitySettings": {"show": true, "target": "127.0.0.1:${KX_TARGET_PORT}", "serverNames": ["reality.test"],
	                                            "privateKey": "${kx_private}", "shortIds": [""]}}},
	    {"tag": "kx-probe", "listen": "127.0.0.1", "port": ${KX_PROBE_PORT}, "protocol": "http"}
	  ],
	  "outbounds": [
	    {"tag": "direct", "protocol": "freedom", "settings": {"finalRules": [{"action": "allow"}]}},
	    {"tag": "to-kx", "protocol": "vless",
	     "settings": {"vnext": [{"address": "127.0.0.1", "port": ${KX_REALITY_PORT},
	                             "users": [{"id": "${kx_id}", "encryption": "none"}]}]},
	     "streamSettings": {"network": "raw", "security": "reality",
	                        "realitySettings": {"serverName": "reality.test", "password": "${kx_public}", "shortId": "", "fingerprint": "chrome"}}}
	  ],
	  "routing": {"rules": [{"inboundTag": ["kx-probe"], "outboundTag": "to-kx"}]}
	}
EOF
for _ in $(seq 1 60); do
	case "$("${ENGINE}" logs "${CTR}-target" 2>&1)" in *ACCEPT*) break ;; esac
	sleep 1
done
"${ENGINE}" run -d --name "${CTR}-kx" "${RUN_ARGS[@]}" --read-only --tmpfs /run/xray:rw,mode=1777 \
	-v "${WORK}/kx:/etc/xray:ro" -v "${WORK}/secrets:/run/secrets:ro" "${IMAGE}" >/dev/null
logs=""
for _ in $(seq 1 30); do
	logs="$("${ENGINE}" logs "${CTR}-kx" 2>&1)"
	case "${logs}" in *"Xray ${VERSION} started"*) break ;; esac
	sleep 1
done
expect_in "the key exchange rig starts" "${logs}" "Xray ${VERSION} started"

# Two handshakes: the first, without SNI, does not verify the certificate, so
# it is the one a self-signed inbound completes. A tab writer pads its line.
ping="$("${ENGINE}" run --rm --network host "${IMAGE}" tls ping -ip 127.0.0.1 "${HY2_NAME}:${KX_TLS_PORT}" 2>&1)"
pq="$(printf '%s\n' "${ping}" | sed -n 's/^TLS Post-Quantum key exchange:[[:space:]]*//p')"
[ "${pq%%$'\n'*}" = "true (X25519MLKEM768)" ] ||
	fail "xray tls ping did not negotiate X25519MLKEM768 with a TLS inbound: ${pq%%$'\n'*}"
echo "ok: xray tls ping negotiates X25519MLKEM768 with a TLS inbound"

[ "$(via "${KX_PROBE_PORT}")" = 200 ] || fail "the chrome client did not get through REALITY to the target"
expect_in "the REALITY session uses X25519MLKEM768, the group its target chose" \
	"$("${ENGINE}" logs "${CTR}-kx" 2>&1)" "is using X25519MLKEM768 for TLS' communication: true"

# A Unix socket a killed Xray left (patches/03-unix-socket-stale.patch): the
# next Xray to listen there takes the address over, where it failed on the
# file for good.
mkdir -p "${WORK}/uds" "${WORK}/sock"
cat >"${WORK}/uds/10-xray.json" <<-EOF
	{
	  "inbounds": [{"tag": "uds", "listen": "/sock/x.sock", "protocol": "vless",
	                "settings": {"clients": [{"id": "${kx_id}"}], "decryption": "none"},
	                "streamSettings": {"network": "xhttp", "xhttpSettings": {"path": "/x"}}}],
	  "outbounds": [{"protocol": "freedom"}]
	}
EOF
for run in first second; do
	"${ENGINE}" run -d --name "${CTR}-uds" "${RUN_ARGS[@]}" --read-only --tmpfs /run/xray:rw,mode=1777 \
		-v "${WORK}/uds:/etc/xray:ro" -v "${WORK}/sock:/sock" "${IMAGE}" >/dev/null
	logs=""
	for _ in $(seq 1 30); do
		logs="$("${ENGINE}" logs "${CTR}-uds" 2>&1)"
		case "${logs}" in *"Xray ${VERSION} started"* | *"Failed to start"*) break ;; esac
		sleep 1
	done
	expect_in "the ${run} Xray listens on the Unix socket" "${logs}" "Xray ${VERSION} started"
	[ -S "${WORK}/sock/x.sock" ] || fail "the ${run} Xray made no socket at /sock/x.sock"
	"${ENGINE}" kill -s KILL "${CTR}-uds" >/dev/null
	"${ENGINE}" rm -f "${CTR}-uds" >/dev/null
	[ -S "${WORK}/sock/x.sock" ] || fail "a killed Xray left no socket behind, so this checks nothing"
done
echo "ok: an Xray listens on a Unix socket a killed one left behind"

# A live socket stays. With its lock file gone (the lock the patch would
# otherwise lean on), a second Xray finds the first one's socket answering, so
# it leaves it, and its bind fails as before; a socket taken over would have
# let the second one start.
"${ENGINE}" run -d --name "${CTR}-uds" "${RUN_ARGS[@]}" --read-only --tmpfs /run/xray:rw,mode=1777 \
	-v "${WORK}/uds:/etc/xray:ro" -v "${WORK}/sock:/sock" "${IMAGE}" >/dev/null
for _ in $(seq 1 30); do
	case "$("${ENGINE}" logs "${CTR}-uds" 2>&1)" in *"Xray ${VERSION} started"*) break ;; esac
	sleep 1
done
rm -f "${WORK}/sock/x.sock.lock"
"${ENGINE}" run -d --name "${CTR}-uds2" "${RUN_ARGS[@]}" --read-only --tmpfs /run/xray:rw,mode=1777 \
	-v "${WORK}/uds:/etc/xray:ro" -v "${WORK}/sock:/sock" "${IMAGE}" >/dev/null
logs=""
for _ in $(seq 1 30); do
	logs="$("${ENGINE}" logs "${CTR}-uds2" 2>&1)"
	case "${logs}" in *"Xray ${VERSION} started"* | *"address already in use"*) break ;; esac
	sleep 1
done
expect_in "a second Xray leaves a live socket and fails its bind" "${logs}" "address already in use"
expect_in "the first Xray is still running" "$("${ENGINE}" logs "${CTR}-uds" 2>&1)" "Xray ${VERSION} started"
"${ENGINE}" rm -f "${CTR}-uds" "${CTR}-uds2" >/dev/null
echo "ok: an Xray leaves a Unix socket that still answers"

echo "PASS: xray smoke (${IMAGE})"
