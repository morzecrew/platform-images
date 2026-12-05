<!-- torve:managed images/mihomo — rendered from the corpus; do not edit by hand -->

## Decisions governing `images/mihomo/`

### S-0006/D-10 — `ASSUMED` (the images offer hybrid ML-KEM TLS, and CI checks it)

`images/mihomo/Dockerfile`'s runtime `ENV GODEBUG` is `multipathtcp=0` and sets no TLS key: mihomo runs its TLS through `metacubex/tls`, its fork of `crypto/tls`, which offers X25519MLKEM768, SecP256r1MLKEM768 and SecP384r1MLKEM1024 before the classical groups and reads no `GODEBUG`. The build info's `tlsmlkem=0` reaches only `crypto/tls`, which mihomo's own code uses for no handshake. `images/mihomo/smoke.sh` points a subscription provider at an OpenSSL 3.5 `s_server -trace`, with `GODEBUG=multipathtcp=0,tlsmlkem=0,tlssecpmlkem=0` set, and asserts the ClientHello offers all three hybrid groups with an X25519MLKEM768 key share. `images/mihomo/README.md` says hybrid comes from the fork, that `GODEBUG` cannot turn it off, that no setting requires it, and that `client-fingerprint` and a REALITY proxy's `support-x25519mlkem768` change what a proxy's hello offers.

- Paths: `images/mihomo/Dockerfile` `images/mihomo/smoke.sh` `images/mihomo/README.md`
- Consequence: mihomo's fetches, REST API and TLS clients offer hybrid groups whatever `GODEBUG` says, nothing requires them, and only a proxy's `client-fingerprint` or REALITY options change what its hello offers

### S-0008/D-6 — `ASSUMED` (proxy key exchanges are stated, and three are tested) — implementation: none

`images/xray/README.md` gains a "Key exchange" section, and `images/openflux/README.md` and `images/openvpn/README.md` gain one each, with the facts `docs` lists. `images/mihomo/README.md` adds that xray 26.x's REALITY server refuses a client without `support-x25519mlkem768: true`. Each separates key exchange from authentication, and none recommends REALITY's `show` outside a test.

- Paths: `images/xray/README.md` `images/mihomo/README.md` `images/openflux/README.md` `images/openvpn/README.md`
- Consequence: an operator configuring a proxy knows which settings keep hybrid and which drop it

<!-- /torve:managed -->
