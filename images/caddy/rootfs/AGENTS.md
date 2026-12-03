<!-- torve:managed images/caddy/rootfs — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/caddy/rootfs/`

### S-0001/D-14 — `ASSUMED` (Standing decisions)

A curated and a passthrough setting for one key, or two spellings of one name, abort startup naming both. The wire format is NUL-delimited and a value with a newline is refused. Values are read through `awk ENVIRON`, never `eval`.

- Paths: `shared/rootfs/lib/envconf.sh` `images/caddy/rootfs/entrypoint.sh` `images/postgres/rootfs/entrypoint.sh` `images/valkey/rootfs/entrypoint.sh`
- Consequence: no value can add configuration it does not name, and no ambiguity is resolved silently

### S-0001/D-18 — `ASSUMED` (Standing decisions)

No entrypoint renders configuration through a templating engine; each image uses its server's native expansion. xray's and mihomo's servers have none, so their entrypoints replace a JSON object that is exactly `{"$file": "<absolute path>"}` with the value that file yields, xray's also `{"$vlessDecryption": "<absolute path>"}`, `{"$vlessClients": "<absolute path>"}` or `{"$vlessClients": {"devices": "<absolute path>", "relays": "<absolute path>" or an array of relay/1 lines, "seed": "<absolute path>"}}`, `{"$hysteriaUsers": "<absolute path>"}` or `{"$hysteriaUsers": {"clients": "<absolute path>", "key": "<absolute path>"}}`, `{"$selfSigned": {"seed": "<absolute path>", "name": "<DNS name>"}}`, `{"$proxy": "<absolute path>"}`, `{"$accounts": "<absolute path>"}`, `{"$wireguard": "<absolute path>"}`, `{"$upstreams": "<absolute path>"}`, `{"$subscription": "<absolute path>"}`, `{"$gateway": {"servers": "<absolute path>", ...}}`, `{"$gatewayClients": "vless", "hysteria" or {"hysteria": "<absolute path>"}}` or `{"$canary": {"targets": "<absolute path>", "udp_target": "<host>:<port>"}}`, and substitute nothing else.

- Paths: `images/*/rootfs/entrypoint.sh` `images/caddy/rootfs/Caddyfile` `images/caddy/Dockerfile` `images/xray/entrypoint/main.go` `images/mihomo/entrypoint/main.go` `shared/go/envconf/resolve.go`
- Consequence: configuration is read by the server that owns it, with no second syntax in between

### S-0001/D-24 — `ASSUMED` (Standing decisions)

caddy's WAF includes CRS from `/opt/coraza/owasp-crs/*.conf` with upstream's setup example unmodified. Every WAF `Include` must match a file or startup refuses, and `overrides/` ships a placeholder. The Coraza body limit is derived from `CADDY_REQUEST_BODY_MAX_SIZE`.

- Paths: `images/caddy/rootfs/**` `images/caddy/Dockerfile`
- Consequence: the WAF never runs without its rules, and one body limit applies

<!-- /torve:managed -->
