<!-- torve:managed images/caddy — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/caddy/`

### S-0001/D-18 — `ASSUMED` (Standing decisions)

No entrypoint renders configuration through a templating engine; each image uses its server's native expansion. xray's and mihomo's servers have none, so their entrypoints replace a JSON object that is exactly `{"$file": "<absolute path>"}` with the value that file yields, xray's also `{"$vlessDecryption": "<absolute path>"}`, `{"$vlessClients": "<absolute path>"}` or `{"$vlessClients": {"devices": "<absolute path>", "relays": "<absolute path>" or an array of relay/1 lines, "seed": "<absolute path>"}}`, `{"$hysteriaUsers": "<absolute path>"}` or `{"$hysteriaUsers": {"clients": "<absolute path>", "key": "<absolute path>"}}`, `{"$selfSigned": {"seed": "<absolute path>", "name": "<DNS name>"}}`, `{"$proxy": "<absolute path>"}`, `{"$accounts": "<absolute path>"}`, `{"$wireguard": "<absolute path>"}`, `{"$upstreams": "<absolute path>"}`, `{"$subscription": "<absolute path>"}`, `{"$gateway": {"servers": "<absolute path>", ...}}`, `{"$gatewayClients": "vless", "hysteria" or {"hysteria": "<absolute path>"}}` or `{"$canary": {"targets": "<absolute path>", "udp_target": "<host>:<port>"}}`, and substitute nothing else.

- Paths: `images/*/rootfs/entrypoint.sh` `images/caddy/rootfs/Caddyfile` `images/caddy/Dockerfile` `images/xray/entrypoint/main.go` `images/mihomo/entrypoint/main.go` `shared/go/envconf/resolve.go`
- Consequence: configuration is read by the server that owns it, with no second syntax in between

### S-0001/D-24 — `ASSUMED` (Standing decisions)

caddy's WAF includes CRS from `/opt/coraza/owasp-crs/*.conf` with upstream's setup example unmodified. Every WAF `Include` must match a file or startup refuses, and `overrides/` ships a placeholder. The Coraza body limit is derived from `CADDY_REQUEST_BODY_MAX_SIZE`.

- Paths: `images/caddy/rootfs/**` `images/caddy/Dockerfile`
- Consequence: the WAF never runs without its rules, and one body limit applies

### S-0006/D-8 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it) — implementation: none

`images/caddy/smoke.sh` runs caddy with a throwaway certificate and a minimal HTTPS site. It asserts that a client offering only X25519MLKEM768 negotiates it, using `openssl s_client` from the `postgres:18` image pgbouncer's smoke test already pulls, sharing caddy's network namespace. `images/caddy/README.md` states that Caddy 2.11.9 offers X25519MLKEM768 and refuses SecP256r1MLKEM768 and SecP384r1MLKEM1024.

- Paths: `images/caddy/smoke.sh` `images/caddy/README.md`
- Consequence: a Caddy release that drops hybrid from its curve list fails the smoke test, and a reader knows the high-assurance P-384 hybrid is not available at the edge

<!-- /torve:managed -->
