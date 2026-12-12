# Spec 0008 — proxy key exchanges are stated, and three are tested

- **Status:** ✅ Complete
- **Scope:** design; change feat(images). Moved from torve's `S-0008`.
- **Related:** depends on Spec 0001, Spec 0006

---

## 1. Summary

Spec 0006 left the proxy protocols "unknown" in the README, because a Go version says nothing about a protocol that does its own key exchange. They have now been measured, and this document writes down what each leg does, using Spec 0006's words plus two more: **no key exchange (pre-shared key)** and **classical**.

Three legs get a test in CI, because the README's claim about them can regress:

- xray's TLS inbound negotiates X25519MLKEM768, checked with `xray tls ping` inside the image.
- xray's REALITY session uses X25519MLKEM768 when its target does, checked against an OpenSSL 3.5 target.
- openvpn's control channel negotiates X25519MLKEM768 between two of the image's own containers, checked in the server's log.

VLESS Encryption is hybrid by construction and already runs end to end in xray's smoke test. mihomo's fetch is tested by Spec 0006 row 10 as amended.

Nothing changes how an image behaves. The new words say where hybrid is absent, and the README still never calls a leg quantum-safe.

## 2. Motivation

`README.md` lists "xray, mihomo, openflux | proxy protocols | unknown | not tested", and openvpn among the TLS legs nobody tested. These were measured on 2026-12-05 on linux/amd64, with the published images and an OpenSSL 3.5.9 peer, and read at the pinned sources:

- **xray 26.11.9, VLESS Encryption.** Every full handshake runs ephemeral ML-KEM-768 plus X25519, and there is no classical mode (`proxy/vless/encryption/client.go` L133-L177). A 0-RTT resumption reuses the cached key until the ticket expires, which the server draws from 50 to 100 % of its configured lifetime. The image's `$vlessDecryption` seed makes the server key ML-KEM-768 too. `xray vlessenc` prints "Ephemeral key exchange is Post-Quantum safe anyway", which Spec 0006 row 1 does not let the README repeat.
- **xray TLS and QUIC inbounds.** Go 1.27.4 `crypto/tls`. Each of the three hybrids was negotiated when a client offered it alone. A client that sent only an X25519 share got X25519MLKEM768 after a HelloRetryRequest, and X25519-only and P-256-only clients still connected. `curvePreferences` restricts the list.
- **xray TLS clients.** The uTLS fingerprint decides. Unset (Chrome), `chrome`, `firefox` and `safari` shared X25519MLKEM768. `ios`, `edge` and `android` offered no hybrid, and `randomized` varied per connection. `curvePreferences` reaches a client only with `fingerprint: "unsafe"`.
- **xray REALITY.** The session uses the group the target chose. Against a target offering X25519MLKEM768 both ends logged `is using X25519MLKEM768 for TLS' communication: true`, and against an X25519-only target they logged `false`. The server authenticates only a ClientHello that carries an X25519MLKEM768 share (`XTLS/REALITY` tls.go at 4bb46b2afd8b: "reject outdated/strange Client Hello that doesn't have X25519MLKEM768"), so an `ios` client never connected. REALITY's own authentication is X25519, and ML-DSA-65 (`mldsa65Seed`/`mldsa65Verify`) is optional PQ authentication. xray's smoke test uses the runner's Python `ssl` as the REALITY target, which links the runner's OpenSSL 3.0 and has no ML-KEM, so CI tests a classical session today.
- **xray, no key exchange of their own.** Shadowsocks 2022 derives session keys from a pre-shared key, and VMess from the user id. WireGuard is Noise IK with X25519, and its pre-shared key is the only extra knob. ECH keys are DHKEM(X25519).
- **mihomo 1.19.34.** Its TLS, Hysteria2 and TUIC clients offered all three hybrids, through its `metacubex/tls` fork (Spec 0006 row 10 as amended). `chrome`, `firefox` and `safari` fingerprints offer X25519MLKEM768, and `ios`, `android`, `edge` and others do not. `random` picks once per process. A REALITY proxy strips X25519MLKEM768 unless `reality-opts.support-x25519mlkem768: true`, and xray 26.11.9's REALITY server then refuses it. Measured: refused with the default, connected and used X25519MLKEM768 with `true`.
- **openflux 0.17.1.** The tunnel has no key exchange. The secret goes through scrypt to AES-256-GCM keys, and upstream claims no forward secrecy. Encryption is optional, and without a key file the tunnel is unencrypted. The WebRTC carriers use pion/dtls v3.1.9, which is DTLS 1.2 with X25519, P-256 and P-384 only. The HTTPS carriers use Go 1.27.4 `crypto/tls`, so they offer hybrid by default, though only to third-party services that cannot be tested offline.
- **openvpn 2.6.23, OpenSSL 3.5.9.** OpenVPN sets groups only when `tls-groups` is given (`ssl.c` L716-L721), so OpenSSL 3.5's defaults apply. Between two of the image's containers the server logged `peer temporary key: 768 bits X25519MLKEM768`. A hybrid-only server took the default client, and a classical-only client failed against it. Data-channel keys come from the TLS session (`TLS_export=1`), so they follow its key exchange. The client logs no group for a hybrid handshake, so the server's log is the evidence.

## 3. Current state

- `README.md`'s "Post-quantum key exchange" table has a row "xray, mihomo, openflux | proxy protocols | unknown | not tested", and openvpn sits in the row of untested TLS legs. Spec 0006 row 1 fixes its words: supported, offered, negotiated, required, unknown.
- `images/xray/smoke.sh` runs the image's `$vlessDecryption`/`vless-encryption` pair end to end, and checks the client line against `xray mlkem768 -i`. Its REALITY inbound's target is a Python `ssl` server on the runner (around line 487). No step reads a negotiated group.
- `images/openvpn/smoke.sh` section 3 builds a rig of two networks, with this image's openvpn as the server (`--verb 3`), created but not started. Section 4 checks the client with the server down, and section 5 starts the server and waits for the client's `Initialization Sequence Completed`. No section reads a group.
- `images/xray/README.md`, `images/openflux/README.md` and `images/openvpn/README.md` say nothing about key exchange. `images/mihomo/README.md` describes the fork, fingerprints and `support-x25519mlkem768` (Spec 0006 row 10 as amended).
- The caddy, pgbouncer and mihomo smoke tests already use `postgres:18`'s OpenSSL 3.5 as their TLS peer. The runners' own OpenSSL 3.0 has no ML-KEM.

## 4. Goals / Non-goals

**Goals**

- Every proxy leg in the README table says what its key exchange is, in Spec 0006's words or the two this document adds, with no leg left "unknown" that was measured.
- The three claims that a dependency bump could silently break are asserted in CI: xray's TLS inbound, xray's REALITY session against a hybrid target, and openvpn's control channel.
- An operator reading an image's README learns which settings keep hybrid and which drop it: fingerprints, REALITY targets, mihomo's `support-x25519mlkem768`, `tls-groups`, and openflux's optional encryption.

**Non-goals**

- Changing any image's defaults or configuration surface. Every setting named here is already passed through.
- Requiring hybrid anywhere (Spec 0006 row 1).
- Patching upstream protocols: a PQ key exchange for Shadowsocks 2022, WireGuard, pion/dtls or openflux's tunnel.
- PQ authentication: REALITY's ML-DSA-65 is documented, not turned on.
- Testing every mihomo outbound, or arm64 handshakes, which run the same code.

## 5. Design

### 5.1 scope

| Phase | Owns | Settles |
|---|---|---|
| 1 | the root README's table and the xray, mihomo, openflux and openvpn READMEs | row 1, row 2, row 6 |
| 2 | xray's smoke test: the TLS inbound and REALITY checks | row 3, row 4 |
| 3 | openvpn's smoke test: the control channel's group | row 5 |

### 5.2 words

Spec 0006 row 1's words describe a leg that has a key exchange which can be hybrid. Two kinds of leg have nothing to make hybrid, and calling them "unknown" says something false about the measurement:

- **no key exchange (pre-shared key)**: session keys come from a secret both ends already hold. That covers Shadowsocks 2022, VMess, openflux's tunnel, and openvpn's `tls-crypt` layer. None has forward secrecy, and the README says so.
- **classical**: a key exchange with no hybrid option at the pinned version. That covers WireGuard, openflux's WebRTC DTLS, ECH, and REALITY's own authentication.

"Unknown" stays for legs nobody measured, and the table keeps saying which those are.

### 5.3 xray-checks

The TLS inbound check needs no sidecar. `xray tls ping -ip 127.0.0.1 <name>:<port>` runs inside the image against one of the smoke test's own TLS inbounds. Its `TLS Post-Quantum key exchange:` line, padded by a tab writer, must read `true (X25519MLKEM768)`. Measured: it reads `false (X25519)` against an X25519-only server. It is a Chrome hello from uTLS, so it also exercises the client side.

The REALITY check gets a section of its own, so the main REALITY rig keeps its Python target and none of its assertions move. A second REALITY inbound with throwaway keys and `"show": true` takes as its target an OpenSSL 3.5 `s_server -tls1_3 -alpn h2,http/1.1 -groups X25519MLKEM768:X25519` from `postgres:18`, on loopback. A target without ALPN makes every REALITY handshake fail. A client through it must connect, and the inbound's log must say `is using X25519MLKEM768 for TLS' communication: true`.

`show` prints the first 16 bytes of each connection's auth key. Here that key comes from keys generated for this section alone, which protect nothing else, so the log may be printed when the check fails. `show` is used here only, and the README does not recommend it.

### 5.4 openvpn-check

The rig's server is already this image's openvpn on OpenSSL 3.5.9, and its client offers OpenSSL's default groups. Once the client logs `Initialization Sequence Completed`, the server's log must name `X25519MLKEM768` on its `peer temporary key` line. The check reads the server, because the client prints no group for a hybrid handshake.

## 6. Tests

- `images/xray/smoke.sh`: `xray tls ping` against a TLS inbound prints `true (X25519MLKEM768)`. A REALITY inbound whose target is an OpenSSL 3.5 server offering X25519MLKEM768 carries a request, and its log says `is using X25519MLKEM768 for TLS' communication: true`.
- `images/openvpn/smoke.sh`: after the client connects, the server's log names X25519MLKEM768.
- Each new assertion is shown to fail once before it lands. A `-groups X25519` target turns the REALITY line to `false`, `tls-groups X25519` on the server removes X25519MLKEM768 from its log, and a TLS inbound with `curvePreferences: ["X25519"]` makes `tls ping` print `false`.

## 7. Docs

- `README.md`: the "Post-quantum key exchange" table gets one row per measured proxy leg, the two new words, and openvpn out of the untested row.
- `images/xray/README.md`: a "Key exchange" section covering VLESS Encryption (always hybrid, the 0-RTT window, the seed pair's ML-KEM server key), TLS and QUIC inbounds (`curvePreferences` to require), which fingerprints offer hybrid, REALITY's dependence on its target (`xray tls ping <target>` shows the group a Chrome hello gets) and its classical authentication with optional ML-DSA-65, and the legs with none.
- `images/mihomo/README.md`: that xray 26.x's REALITY server refuses a client without `support-x25519mlkem768: true`.
- `images/openflux/README.md`: the tunnel has no key exchange and no forward secrecy, encryption is optional, and the WebRTC carriers' DTLS is classical.
- `images/openvpn/README.md`: OpenSSL 3.5's defaults offer hybrid, `tls-groups` can require it, data-channel keys follow the control channel, and `tls-crypt` is a pre-shared key, not a key exchange.

## 8. Out of scope

- **A shared handshake harness.** Each check here needs a different probe: `xray tls ping`, REALITY's own log, openvpn's server log. A shared helper would share only the `postgres:18` line. It is worth building when two smoke tests need the same probe.
- **A mihomo client against the xray REALITY server in CI.** It crosses two images' smoke tests. The README states the setting, and Spec 0006 row 10's fetch check covers mihomo's TLS stack.
- **QUIC client hellos** (xray's and mihomo's Hysteria2 and TUIC). Reading a QUIC Initial needs a decoder that no image carries. Those clients were measured, but they are documented, not tested.

## 9. Risks

- A REALITY target picked by an operator may not do hybrid, and then the session is classical however the client is set. The README says how to check a target with `xray tls ping`.
- `postgres:18` floats. If a future Debian OpenSSL changed its trace or group names, the REALITY target would stop offering the group, and the check would fail loudly, not pass.
- The openvpn check depends on OpenVPN's log wording (`peer temporary key`), which a 2.7 upgrade may change. The check then fails and names the line it wanted.

## 10. Alternatives

- Move xray's main REALITY target to the OpenSSL 3.5 sidecar. Rejected because Every REALITY assertion in the smoke test would then depend on a pulled image and on ALPN behaving the same. A section of its own changes nothing that already passes.
- Build the shared handshake harness Spec 0006 deferred. Rejected because No two checks here use the same probe, so it would hold one `docker run` line. out_of_scope says when it becomes worth it.
- Keep "unknown" for legs with no key exchange. Rejected because They were measured, and "unknown" invites a reader to assume they might be hybrid. A pre-shared key has nothing to make hybrid, and saying so is the useful fact.

## 11. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

Each row's rationale, as torve recorded it:

- **Row 1.** "Unknown" for a measured pre-shared-key protocol is false, and it invites the guess that the protocol might be hybrid. Cites Spec 0006 row 1.
- **Row 2.** Measured on 2026-12-05 against the published images and the pinned sources, as `motivation` records. Cites Spec 0006 row 1, Spec 0006 row 10.
- **Row 3.** The probe ships in the image and needs no sidecar, and it is the same check the README offers operators. Cites Spec 0006 row 1.
- **Row 4.** REALITY's group is the target's, so only a hybrid target tests it, and a section of its own leaves every passing assertion alone. Cites Spec 0006 row 1.
- **Row 5.** OpenVPN logs the group only on the server for a hybrid handshake, and the rig's server is already this image. Cites Spec 0006 row 1.
- **Row 6.** Each of these choices is the operator's, through settings the images already pass through. Cites Spec 0006 row 1.

This spec was moved from torve's `.torve/specs/S-0008/` at commit 8b4bc48. Each row's amendment history stays in git there.
