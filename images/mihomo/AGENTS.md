<!-- torve:managed images/mihomo — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/mihomo/`

### S-0006/D-10 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it)

`images/mihomo/Dockerfile`'s runtime `ENV GODEBUG` is `multipathtcp=0,tlsmlkem=1,tlssecpmlkem=1`, and leaves the legacy TLS keys upstream's binary turns on as they are. `images/mihomo/smoke.sh` asserts the image's `Config.Env` carries all three keys. `images/mihomo/README.md` says the setting reaches mihomo's standard-library TLS, not its proxy protocols, and that an operator's own `GODEBUG` must keep the three keys.

- Paths: `images/mihomo/Dockerfile` `images/mihomo/smoke.sh` `images/mihomo/README.md`
- Consequence: mihomo's HTTPS fetches and DoH offer hybrid groups without rebuilding upstream's binary, and an operator `GODEBUG` that drops the keys silently turns it back off

### S-0008/D-6 — `ASSUMED` (proxy key exchanges are stated, and three are tested) — implementation: none

`images/xray/README.md` gains a "Key exchange" section, and `images/openflux/README.md` and `images/openvpn/README.md` gain one each, with the facts `docs` lists. `images/mihomo/README.md` adds that xray 26.x's REALITY server refuses a client without `support-x25519mlkem768: true`. Each separates key exchange from authentication, and none recommends REALITY's `show` outside a test.

- Paths: `images/xray/README.md` `images/mihomo/README.md` `images/openflux/README.md` `images/openvpn/README.md`
- Consequence: an operator configuring a proxy knows which settings keep hybrid and which drop it

<!-- /torve:managed -->
