<!-- torve:managed images/xray — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/xray/`

### S-0008/D-3 — `ASSUMED` (proxy key exchanges are stated, and three are tested) — implementation: none

`images/xray/smoke.sh` runs `xray tls ping -ip 127.0.0.1 <name>:<port>` inside the image against one of its own TLS inbounds, and asserts that its `TLS Post-Quantum key exchange:` line reads `true (X25519MLKEM768)`, whatever padding separates the two.

- Paths: `images/xray/smoke.sh`
- Consequence: an xray or Go update that stopped its TLS inbounds offering X25519MLKEM768 fails CI

### S-0008/D-4 — `ASSUMED` (proxy key exchanges are stated, and three are tested) — implementation: none

`images/xray/smoke.sh` has a REALITY section of its own: an inbound with throwaway keys and `"show": true`, whose target is `postgres:18`'s `openssl s_server -tls1_3 -alpn h2,http/1.1 -groups X25519MLKEM768:X25519` on loopback, and a client with fingerprint `chrome`. A request through it must succeed, and the inbound's log must contain `is using X25519MLKEM768 for TLS' communication: true`. Those keys are generated for this section alone, so the part of each auth key that `show` prints protects nothing else, and a failing check may print the log. The main REALITY rig and its Python target stay as they are.

- Paths: `images/xray/smoke.sh`
- Consequence: CI shows a REALITY session negotiating X25519MLKEM768 when its target offers it, which the Python target on the runner's OpenSSL 3.0 never could

### S-0008/D-6 — `ASSUMED` (proxy key exchanges are stated, and three are tested) — implementation: none

`images/xray/README.md` gains a "Key exchange" section, and `images/openflux/README.md` and `images/openvpn/README.md` gain one each, with the facts `docs` lists. `images/mihomo/README.md` adds that xray 26.x's REALITY server refuses a client without `support-x25519mlkem768: true`. Each separates key exchange from authentication, and none recommends REALITY's `show` outside a test.

- Paths: `images/xray/README.md` `images/mihomo/README.md` `images/openflux/README.md` `images/openvpn/README.md`
- Consequence: an operator configuring a proxy knows which settings keep hybrid and which drop it

<!-- /torve:managed -->
