<!-- torve:managed images/openvpn — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/openvpn/`

### S-0008/D-5 — `ASSUMED` (proxy key exchanges are stated, and three are tested) — implementation: none

`images/openvpn/smoke.sh`, in section 5, once the client has logged `Initialization Sequence Completed`, asserts that the server's log contains a `peer temporary key` line naming `X25519MLKEM768`. Neither end sets `tls-groups`.

- Paths: `images/openvpn/smoke.sh`
- Consequence: an openvpn or OpenSSL update that stopped the control channel negotiating hybrid with its defaults fails CI

### S-0008/D-6 — `ASSUMED` (proxy key exchanges are stated, and three are tested) — implementation: none

`images/xray/README.md` gains a "Key exchange" section, and `images/openflux/README.md` and `images/openvpn/README.md` gain one each, with the facts `docs` lists. `images/mihomo/README.md` adds that xray 26.x's REALITY server refuses a client without `support-x25519mlkem768: true`. Each separates key exchange from authentication, and none recommends REALITY's `show` outside a test.

- Paths: `images/xray/README.md` `images/mihomo/README.md` `images/openflux/README.md` `images/openvpn/README.md`
- Consequence: an operator configuring a proxy knows which settings keep hybrid and which drop it

<!-- /torve:managed -->
