<!-- torve:managed images/mihomo — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/mihomo/`

### S-0006/D-10 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it) — implementation: none

`images/mihomo/Dockerfile`'s runtime `ENV GODEBUG` is `multipathtcp=0,tlsmlkem=1,tlssecpmlkem=1`, and leaves the legacy TLS keys upstream's binary turns on as they are. `images/mihomo/smoke.sh` asserts the image's `Config.Env` carries all three keys. `images/mihomo/README.md` says the setting reaches mihomo's standard-library TLS, not its proxy protocols, and that an operator's own `GODEBUG` must keep the three keys.

- Paths: `images/mihomo/Dockerfile` `images/mihomo/smoke.sh` `images/mihomo/README.md`
- Consequence: mihomo's HTTPS fetches and DoH offer hybrid groups without rebuilding upstream's binary, and an operator `GODEBUG` that drops the keys silently turns it back off

<!-- /torve:managed -->
