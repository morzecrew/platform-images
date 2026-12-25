# xray

[Xray-core](https://github.com/XTLS/Xray-core) for a Compose bundle: uid 65532
on distroless, a read-only root, secrets read from files that its JSON config
references, and a healthcheck that sends a request out through Xray itself.

The binary is built here from the release tag's source, with upstream's Go
and flags and its patches ([Patches](#patches)). The geodata is upstream's,
copied unchanged out of `ghcr.io/xtls/xray-core` pinned by digest; [`XRAY_GEOIP` and
`XRAY_GEOSITE`](#geodata-from-a-url) fetch other geodata at run time. The image adds one static Go binary,
`/usr/local/bin/xray-entrypoint`, which is the entrypoint. There is no shell.
Beside the Linux images, the index holds the same files built for macOS and
Windows, for a service that runs them natively ([On a Mac](#on-a-mac), [On
Windows](#on-windows)).

| | |
|---|---|
| Image | `ghcr.io/morzecrew/xray:26.12.22` |
| Tag | Upstream's version, stable releases only |
| User | `65532:65532` (`nonroot`), never root |
| Base | `gcr.io/distroless/static-debian13:nonroot` |
| Config | every `*.json` in `XRAY_SOURCE_DIR` (`/etc/xray`), mounted read-only |
| Writes | only to `XRAY_RUNTIME_DIR` (`/run/xray`) |
| Logs | Xray's console log, which `docker logs` shows. No log file. |

Admitted on neither route of the [admission rule](../README.md#which-images-belong-here):
one project uses it. See "Admissions on record" there and
[#125](https://github.com/morzecrew/platform-images/issues/125).

## Usage

```yaml
services:
  xray:
    image: ghcr.io/morzecrew/xray:26.12.22
    read_only: true
    tmpfs:
      - /run/xray:uid=65532,gid=65532,mode=0700
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    ports:
      - "443:8443"            # inbounds listen on 1024 or above
    volumes:
      - ./xray:/etc/xray:ro   # the config, as *.json
    secrets: [vless_uuid, vless_seed, xhttp_path]
    environment:
      XRAY_HEALTHCHECK_PROXY: http://127.0.0.1:10809
    healthcheck:
      test: ["CMD", "/usr/local/bin/xray-entrypoint", "healthcheck"]
      interval: 60s
      timeout: 15s

secrets:
  vless_uuid: { file: ./secrets/vless_uuid }
  vless_seed: { file: ./secrets/vless_seed }
  xhttp_path: { file: ./secrets/xhttp_path }
```

- **Ports.** Xray runs as uid 65532 with no capabilities, so an inbound
  cannot listen below 1024. Listen on 8443 or 5353 and publish 443 or 53.
- **The tmpfs** must be writable by 65532. Docker mounts a bare `--tmpfs`
  owned by root, which the entrypoint refuses. Without `read_only` the image's
  own `/run/xray` is used and the tmpfs can be left out. Podman's
  `--read-only` already mounts a writable tmpfs on `/run`.
- **Secret files** must be readable by uid 65532: owned by it, or group- or
  world-readable. Unlike `pgbouncer` and `rustfs`, this image never starts as
  root, so it cannot read a file only root may read.

## The config, and file references

Xray reads no value from a file and expands no variable, so a secret can reach
it only inside its JSON config. Before Xray starts, the entrypoint reads every
file in `XRAY_SOURCE_DIR` and replaces each JSON object that is **exactly** one
of these. Everything else in the config stays as written.

| Object | Replaced with |
|---|---|
| `{"$file": "/abs/path"}` | the file's content as a JSON string, minus one trailing newline |
| `{"$vlessDecryption": "/abs/path"}` | the VLESS Encryption server key derived from the seed in the file (see below) |
| `{"$vlessClients": "/abs/path"}` | a VLESS inbound's `clients` array, one client per line of the file (see below) |
| `{"$vlessClients": {"devices": …, "relays": …, "seed": …}}` | the same, and one client per dotdash relay, its id derived from the seed (see below) |
| `{"$hysteriaUsers": "/abs/path"}` | a Hysteria2 inbound's `users` array, from the same file (see below) |
| `{"$hysteriaUsers": {"clients": …, "key": …}}` | the same, each device's password derived from its id under the key (see below) |
| `{"$selfSigned": {"seed": …, "name": …}}` | an element of `tlsSettings.certificates`: a certificate and key derived from the seed for the name, the same everywhere (see below) |
| `{"$proxy": "/abs/path"}` | a socks or http outbound's `settings`, split from the `[user:pass@]host:port` in the file (see below) |
| `{"$accounts": "/abs/path"}` | an http or socks inbound's `accounts`, one per `user:password` line of the file (see below) |
| `{"$wireguard": "/abs/path"}` | a wireguard outbound's `settings`, from the wg-quick client config in the file (see below) |
| `{"$upstreams": "/abs/path"}` | an `outbounds` array, one socks, http or wireguard outbound per line of the file (see below) |
| `{"$subscription": "/abs/path"}` | the `outbounds` array of the Xray config the first URL in the file to answer serves, kept current (see below) |
| `{"$gateway": {"servers": "/abs/path", …}}` | a whole config: a dotdash relay's inbounds, outbounds, routing and observatory to its server groups (see below) |
| `{"$gatewayClients": "vless"}`, `"hysteria"`, `{"hysteria": …}` | a device inbound's `clients` or `users`: the gateway's devices, with `{"hysteria": …}` their passwords derived under that key (see below) |
| `{"$canary": {"targets": "/abs/path", "udp_target": …}}` | a whole config: a dotdash canary's inbounds, outbounds and routing, checking each target its file names on each transport the target's line names (see below) |

```json
"settings": {
  "clients": [{"id": {"$file": "/run/secrets/vless_uuid"}}],
  "decryption": {"$vlessDecryption": "/run/secrets/vless_seed"}
},
"streamSettings": {
  "network": "xhttp",
  "xhttpSettings": {"path": {"$file": "/run/secrets/xhttp_path"}}
}
```

The input is valid JSON before and after, and a reference replaces one whole
value. There is no environment expansion, no expression and no substitution
inside a string, which is why this is not the templating the
[environment contract](../README.md#no-templating) rules out.

The resolved files are written to `XRAY_RUNTIME_DIR` under the same names, at
mode 0600 in a 0700 directory. The directory is emptied on every start, so a
source file removed since the last start is not merged in again. The source
directory is never written. The entrypoint then runs `xray run -test` on the
result and execs `xray run -confdir $XRAY_RUNTIME_DIR` as PID 1, or, when a
config holds a [`$subscription`](#a-subscriptions-outbounds), runs it as its
child and keeps the subscription current.

### Refusals

Each of these exits **78** before Xray starts. The message names the JSON
file, the JSON path and the referenced path, never a value.

- A referenced file that is missing, unreadable by uid 65532, not a regular
  file (a directory counts: Compose leaves one where a secret's source file is
  missing), over 64 KiB, not UTF-8, or holding a NUL byte. These are the
  checks the shared `_FILE` contract makes.
- An object holding `$file`, `$vlessDecryption`, `$vlessClients`,
  `$hysteriaUsers`, `$proxy`, `$accounts`, `$wireguard` or `$upstreams` and any other key, or a path that is not an absolute path in a string
  (`$vlessClients` also takes [an object](#a-servers-relays), and so does
  [`$hysteriaUsers`](#hysteria2-passwords-from-a-key); `$gateway`,
  `$gatewayClients`, [`$canary`](#a-dotdash-canarys-targets) and
  [`$selfSigned`](#a-certificate-from-a-seed) take no path, with their own
  checks). A near miss would otherwise reach Xray as a literal.
- A seed file that is not exactly 128 hex characters.
- A client list with a line it refuses (see below).
- A proxy file that is not one `[user:pass@]host:port` (see below).
- An accounts file with a line it refuses, or no account (see below).
- An `$accounts` anywhere but an `http` or `socks` inbound's
  `settings.accounts`, or in a `socks` inbound without `"auth": "password"`,
  where Xray would ignore the list and serve anyone.
- Any file in `XRAY_SOURCE_DIR` that is not a `.json` file, such as `.yaml`,
  `.toml` or `.jsonc`. Xray's `-confdir` would read those too, and nothing
  would have resolved them.
- A source file that is not valid JSON. **Comments are refused.** Xray's own
  loader accepts them, but this resolver does not.
- No `.json` file at all, or a source directory that cannot be read.
- A runtime directory uid 65532 cannot write, or one that overlaps the source
  directory once symlinks are resolved. Emptying it would delete the config or
  overwrite it with the resolved secrets.
- A config that `xray run -test` rejects. Xray's message is printed with every
  resolved value replaced by `<redacted>`, because Xray quotes the value it
  rejects (`invalid UUID: <the id>`).

## One VLESS client per device

`{"$vlessClients": "/run/secrets/vless_clients"}` resolves to a `clients`
array, so each device has its own id and one is revoked by deleting its line.
The file is UTF-8 text, one client per line:

```text
# <uuid> [name [desktop|mobile]]
3f2c1f0e-8a4b-4c1d-9e2f-0a1b2c3d4e5f
6b1d2c3e-4f5a-4b6c-8d7e-9f0a1b2c3d4e phone
9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d laptop desktop
```

```json
[{"id": "3f2c1f0e-8a4b-4c1d-9e2f-0a1b2c3d4e5f"}, {"id": "6b1d2c3e-4f5a-4b6c-8d7e-9f0a1b2c3d4e", "email": "phone"},
 {"id": "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d", "email": "laptop"}]
```

- The id and the optional name are separated by spaces or tabs. Whitespace
  around them, blank lines and lines starting with `#` are ignored.
- The id is lower-cased. The name becomes `email`, which Xray shows as the
  user's label in its logs and stats.
- A named line may end in the device's kind, `desktop` or `mobile`. Xray
  never sees it; the tools that make devices' links from the same file read
  it. Any other word there is refused, so a name with a space in it still is.
- A single bare UUID, as morzer's `uuid` generator writes one, is a list of one.
- The clients carry no `flow`. Set the inbound's `settings.flow`, which Xray
  gives every client without its own, so one file serves a REALITY + Vision
  inbound and an XHTTP one:

```json
"settings": {
  "clients": {"$vlessClients": "/run/secrets/vless_clients"},
  "flow": "xtls-rprx-vision",
  "decryption": "none"
}
```

`{"$hysteriaUsers": "/run/secrets/vless_clients"}` reads the same file, with
the same checks, as a Hysteria2 inbound's `users`: each device's UUID is its
`auth`, its name its `email`. One file then adds and revokes a device on
every inbound, VLESS and Hysteria2 alike, and a device's Hysteria2 link
carries the UUID its VLESS links do:

```json
"settings": {"version": 2, "users": {"$hysteriaUsers": "/run/secrets/vless_clients"}}
```

```json
[{"auth": "3f2c1f0e-8a4b-4c1d-9e2f-0a1b2c3d4e5f"}, {"auth": "6b1d2c3e-4f5a-4b6c-8d7e-9f0a1b2c3d4e", "email": "phone"}]
```

Each of these exits 78. The message names the line, never an id:

- An id that is not a UUID written as 8-4-4-4-12 hex digits. Xray itself maps
  any other string of 1 to 30 bytes to a UUIDv5, so a typo would become a
  different id that looks valid and locks its device out.
- A name that is not 1 to 64 of `A-Z a-z 0-9 . _ @ + -`.
- A line with more than two fields.
- An id or a name that appears twice, ignoring case. Xray compares emails
  ignoring case and refuses the second.
- Two ids that differ only in bytes 6 and 7, their third group. Xray zeroes
  those bytes before it looks an id up (and hands them to routing as
  `vlessRoute`), keeping the client listed last, so both devices would be
  logged and routed as that one. The message names both lines, with their
  names, any UUID in a name shown as `<uuid>`.
- No client at all once comments and blank lines are skipped.

The summary shows the count, not the ids, and the ids are redacted from
`xray run -test` output like every other resolved value.

### Hysteria2 passwords from a key

`$hysteriaUsers` also takes an object naming the clients file and a key. Each
device's `auth` is then a password derived from its id under that key, in
place of the id:

```json
"settings": {"version": 2, "users": {"$hysteriaUsers": {"clients": "/run/secrets/vless_clients", "key": "/run/secrets/hysteria2_key"}}}
```

- **The password** is the first 32 hex characters of
  `sha256("<key>:hysteria2:<id>")`, the key as its file holds it and the id
  lowercase, as dotdash derives a subscription token.
  [`hysteria2-auth`](#a-devices-hysteria2-password) prints one, and
  [`testdata/hysteria2.json`](entrypoint/testdata/hysteria2.json) holds the
  vectors.
- A Hysteria2 login is then good on the machines that hold that key alone,
  and is never the device's VLESS id: whoever reads it, as a machine that
  completes Hysteria2's TLS can, gets no VLESS login and no Hysteria2 login
  elsewhere. A new key moves every device to a new password.
- The key file holds 64 lowercase hex characters, the form morzer's `hex`
  generator writes, and nothing else; any other exits 78, as does an object
  with a key other than `clients` and `key`, or either not an absolute path.
- The summary names both files and counts the users. Ids and passwords are
  redacted.

### A server's relays

A dotdash server lets its relays in by ids it works out itself, so nobody
types a relay's id into `vless_clients`. `$vlessClients` takes an object for
that, in place of the path:

```json
"clients": {"$vlessClients": {"devices": "/run/secrets/vless_clients", "relays": "/run/secrets/relays", "seed": "/run/secrets/relay_seed"}}
```

It resolves to the clients `devices` lists, as the path form does, then one
client per `relay/1` line in `relays`: its id is the relay's id on this
server, its email `relay-<name>`. `relays` may also be the lines themselves,
an array of strings, as a template writes them out of a parameter (only the
`relay/1` ones, as a template can pick them by their first word):

```json
"relays": ["relay/1 r1 0123456789abcdef r1.example.net r1.example.net <pbk> <sid> <enc> xhttp=<path>"]
```

- **A relay/1 line** is what a relay's `relay-entry` prints:
  `relay/1 <name> <nonce> <host> <site> <pbk> <sid> <enc>`, then optional
  `key=value` fields in any order. Blank lines and `#` comments are skipped.
  The name is 1 to 24 of `A-Z a-z 0-9 . _ -`, unique ignoring case; the nonce
  16 lowercase hex characters; the host a DNS name, an IPv4 or an IPv6
  address; the site a DNS name, not an address; the public key 43 base64url characters; the
  short id 1 to 16 lowercase hex characters; the encryption `none` or
  `mlkem768x25519plus.<…>`; `xhttp=` 1 to 128 of `A-Z a-z 0-9 . _ ~ -`.
  `kcp=`, `hy2=`, `cdn=`, `cdnpath=`, `origin=` and `cdn-only` are the
  server's links' business and pass unread. A `key=` it doesn't know is left
  out with a warning naming the line, so a new optional field needs no new
  version.
- **The id** is the version 4 UUID made of the first 16 bytes of
  `sha256("<seed>:relay:<name>:<nonce>")`: byte 6 is `(b & 0x0f) | 0x40`,
  byte 8 `(b & 0x3f) | 0x80`. The seed is the server group's own, so a
  relay's ids on two groups are unrelated; the nonce is the relay's own, made
  once at its install, so a new relay that takes a removed one's name gets
  another id. Deleting a line revokes that relay; a new seed revokes them all.
  [`relay-id`](#a-relays-id) prints one, and
  [`testdata/relay-id.json`](entrypoint/testdata/relay-id.json) holds the
  vectors every implementation is tested against.
- With no `relay/1` line, the seed is not read.
- The summary names the files and counts the clients, relays included.

Each of these exits 78. The message names the file and the line, never what
is on the line, which is as sensitive as a device's link:

- A line whose first field is not `relay/1`: today's relay lines, which have
  no tag, a `server/1` line, or a version this image doesn't read.
- A head of fewer than 8 fields, or a field outside its shape above.
- Two lines with one name, ignoring case.
- A seed file that is not 64 lowercase hex characters, the form morzer's
  `hex` generator writes: the hash takes the text, so another case would make
  other ids.
- A relay's client name, `relay-<name>`, that a client in `devices` has,
  ignoring case, such as the line a relay had there before: rename that one,
  or drop it once the relay has its `relay/1` line.
- A derived id that differs from a client's only in bytes 6 and 7: give the
  relay another nonce.
- An object with a key other than `devices`, `relays` and `seed`, a
  `devices` or `seed` that is not an absolute path, or a `relays` that is
  neither an absolute path nor an array of one-line strings.

## An upstream proxy from one secret

`{"$proxy": "/run/secrets/upstream"}` resolves to the whole `settings` of a
`socks` or `http` outbound, so an upstream proxy is one secret file and
changing provider is one edit and one restart. The file holds one line:

```text
alice:s3cret@proxy.example:1080
```

```json
{"tag": "upstream", "protocol": "socks", "settings": {"$proxy": "/run/secrets/upstream"}}
```

```json
{"tag": "upstream", "protocol": "socks", "settings": {"address": "proxy.example", "port": 1080, "user": "alice", "pass": "s3cret"}}
```

Xray's flat form takes the same four keys for `socks` and `http`, so one file
serves either protocol.

- The line is `[user:pass@]host:port`. Without `user:pass@`, the object has
  only `address` and `port`.
- The user and password end at the **last** `@`, and the user at the first `:`
  before it, so a password may hold `:` and `@` as written:
  `alice:p@ss:w0rd@proxy.example:1080` is user `alice`, password `p@ss:w0rd`.
  A user cannot hold `:`.
- Nothing is percent-decoded. `%40` stays `%40`.
- The host is a DNS name, an IPv4 address, or an IPv6 address in brackets,
  `[2001:db8::1]:1080`. The brackets are not part of `address`. A name's
  labels are 1 to 63 bytes, and the name at most 253, as DNS takes them.
- The port is decimal, 1 to 65535, and becomes a JSON number.
- The summary shows `host:port`, which is not secret, so the log says where
  the outbound dials; for a line without credentials it shows `no
  credentials` instead, since `user:pass` that lost its `@host:port` reads as
  a host and a port, and the port would be the password. The user and
  password are redacted from `xray run -test` output like every other
  resolved value.

Each of these exits 78. The message names the file and what is wrong, never
the value or any part of it:

- A scheme, such as `socks5://` or `http://`. Write `user:pass@host:port`
  without it.
- Whitespace anywhere, a second line or a CRLF included.
- An `@` without both a user and a password before it.
- An empty host, an IPv6 address without brackets, brackets around anything
  else, or a host that is not a DNS name or an IPv4 address.
- No `@` and a host with no dot, such as `alice:1234`: most likely a user and
  a password that lost their `@host:port`, whose password would otherwise
  become a port that nothing redacts. A proxy that asks for no login is
  written with a dotted name or an address.
- A missing port, or one that is not a number from 1 to 65535.

## A proxy's logins from one secret

`{"$accounts": "/run/secrets/users"}` resolves to the `accounts` of an `http`
or `socks` inbound, so a proxy this image serves has one login per machine,
and one is revoked by deleting its line. The file holds one login per line:

```text
# <user>:<password> [# machine]
relay-1:0f3c9a7e5b2d4c6a8e1f0b3d5c7a9e2f   # relay-1.example.net
backup-host:Zx+3/q#9Lm=Tr8Wv2Kp7Yd4=
```

```json
{"protocol": "http", "settings": {"accounts": {"$accounts": "/run/secrets/users"}}},
{"protocol": "socks", "settings": {"auth": "password", "accounts": {"$accounts": "/run/secrets/users"}, "udp": false}}
```

```json
[{"user": "relay-1", "pass": "0f3c9a7e5b2d4c6a8e1f0b3d5c7a9e2f"}, {"user": "backup-host", "pass": "Zx+3/q#9Lm=Tr8Wv2Kp7Yd4="}]
```

Xray's two inbounds take the same `user` and `pass` keys, so one file serves
both.

- Whitespace around a line, blank lines and lines starting with `#` are
  ignored. After the login, whitespace and a `#` start a comment, such as the
  machine's name; Xray never sees it. A `#` with no whitespace before it is
  part of the password.
- The user is 1 to 64 of `a-z 0-9 . _ -`, starting with a letter or a digit,
  and appears once.
- The password is 20 to 255 visible ASCII characters, `!` to `~`, other than
  `:`. The user ends at the first colon, as HTTP Basic splits it, and 255
  bytes is the most a SOCKS5 login carries (RFC 1929).
- **A socks inbound needs `"auth": "password"`,** and the entrypoint refuses
  one without it: Xray would ask for no login, whatever `accounts` holds.
  With it, Xray refuses SOCKS4, which has no password, and takes HTTP proxy
  requests on the same port with the same accounts.
- The summary counts the accounts. Users and passwords are redacted from
  `xray run -test` output like every other resolved value.

Each of these exits 78. The message names the file and the line, never a
user or a password:

- More than one field before a comment, such as a password with a space.
- No colon, a user outside its shape, or a password outside its shape,
  each with its own message.
- A user that appears twice.
- No account at all once comments and blank lines are skipped. An `http`
  inbound with no account asks no one for a login, so an empty list would
  open the proxy to anyone who reaches it.

## A WireGuard upstream from one secret

`{"$wireguard": "/run/secrets/upstream"}` resolves to the whole `settings` of a
`wireguard` outbound, from the wg-quick client config a VPN provider or a
router exports, so a WireGuard upstream is one secret file as a proxy is:

```ini
[Interface]
PrivateKey = <base64>
Address = 10.34.0.3/32, fd30:2::3/128
DNS = 1.1.1.1

[Peer]
PublicKey = <base64>
Endpoint = vpn.example:51820
AllowedIPs = 0.0.0.0/0, ::/0
PersistentKeepalive = 25
```

```json
{"tag": "upstream", "protocol": "wireguard", "settings": {"$wireguard": "/run/secrets/upstream"}}
```

```json
{"tag": "upstream", "protocol": "wireguard", "settings": {"secretKey": "<base64>", "address": ["10.34.0.3/32", "fd30:2::3/128"], "peers": [{"publicKey": "<base64>", "endpoint": "vpn.example:51820", "allowedIPs": ["0.0.0.0/0", "::/0"], "keepAlive": 25}], "mtu": 1420, "noKernelTun": true}}
```

- `noKernelTun` is always set: Xray runs WireGuard on its own TCP/IP stack,
  which needs no capability, so the container keeps `cap_drop: ALL` and a
  read-only root.
- `[Interface]` takes `PrivateKey` and `Address` (both required) and `MTU`
  (1280 to 65535; 1420, wg-quick's default, when absent). `[Peer]`, one or
  more, takes `PublicKey`, `Endpoint` and `AllowedIPs` (all required: an
  outbound dials out), `PresharedKey` and `PersistentKeepalive` (seconds, or
  `off`).
- `DNS`, `ListenPort`, `Table`, `FwMark`, `SaveConfig` and the `PreUp`,
  `PostUp`, `PreDown` and `PostDown` scripts are accepted and left out: only
  wg-quick acts on them, and this container has no resolver, routes or
  scripts of the host's to change.
- Keys are matched ignoring case, as wg(8) matches them. `Address` and
  `AllowedIPs` may repeat, adding to the list, and take a bare address as a
  single host (`/32`, `/128`). `AllowedIPs` networks lose their host bits as
  wg(8) clears them; an `Address` keeps its own.
- The endpoint is a DNS name, an IPv4 address, or an IPv6 address in brackets,
  with a port from 1 to 65535. A name may end in the root's dot,
  `vpn.example.:51820`, and is passed on as written. Xray resolves a name
  itself, outside the tunnel.
- Xray's userspace stack does not carry a loopback destination through the
  tunnel. A peer's `AllowedIPs` decides what the outbound sends at all.
- The summary shows the peers' endpoints, which are not secret. The private
  key and any preshared key are redacted from `xray run -test` output like
  every other resolved value.

Each of these exits 78. The message names the file, the line and the key, and
never a value: a key's base64 is the secret itself.

- No `[Interface]`, a second one, or no `[Peer]`.
- A section other than `[Interface]` and `[Peer]`, or a key before any.
- A key wg-quick does not know in its section, such as a typo; an
  `[Interface]` key in a `[Peer]`.
- A key other than `Address` and `AllowedIPs` twice in one section.
- A missing required key, or an empty value.
- A key that is not 32 bytes of standard base64; an address or network that
  does not parse, or carries a zone; an endpoint that is not `host:port`; an
  MTU outside 1280 to 65535; a keepalive that is neither `off` nor a number.

## Any number of upstreams from one list

`{"$upstreams": "/run/secrets/upstreams"}` resolves to an `outbounds` array,
one outbound per line of the file, so every way out, whatever its kind and
however many, is one secret in order of preference:

```text
# [name=<name>] [group=<group>[,<group>]] [warm=<n>] | <url>
name=isp-a                     | socks5://alice:secret@proxy.example:1080
name=isp-b                     | https://bob:secret@203.0.113.9:8443
name=home group=upstream,ipv6  | wireguard://<private key>@vpn.example:51820?publickey=<base64>&address=10.34.0.3/32,fd30:2::3/128
name=vpn                       | openvpn://H4sIAAAAAAAAA…
name=isp-c6 group=ipv6         | socks5://carol:secret@[2001:db8::9]:1080
socks5://dave:secret@proxy2.example:1080
```

A line with no tags is its URL alone. Tags first keep each line's name in
view however long its URL runs; the older form, the URL first and its tags
after it, is still read.

It stands for an array, so it goes where an array goes. Put it in a file of its
own: Xray's `-confdir` puts a later file's outbounds before the earlier ones'
(unless its name holds `tail`) and keeps the earlier file's routing, so a
static config routes to tags it never spells out:

```json
{"outbounds": {"$upstreams": "/run/secrets/upstreams"}}
```

```json
{"outbounds": [
  {"tag": "upstream-0", "protocol": "http", "settings": {"address": "203.0.113.9", "port": 8443, "user": "bob", "pass": "secret"}, "streamSettings": {"security": "tls"}},
  {"tag": "upstream-b1", "protocol": "socks", "settings": {"address": "proxy.example", "port": 1080, "user": "alice", "pass": "secret"}},
  {"tag": "upstream-b2", "protocol": "wireguard", "settings": {"secretKey": "<base64>", "address": ["10.34.0.3/32", "fd30:2::3/128"], "peers": [{"publicKey": "<base64>", "endpoint": "vpn.example:51820", "allowedIPs": ["0.0.0.0/0", "::/0"]}], "mtu": 1420, "noKernelTun": true}},
  ...
]}
```

(That is with `XRAY_UPSTREAM_PIN=isp-b`, which put `isp-b` first.)

| A line's URL | Outbound |
|---|---|
| `socks5://[user:pass@]host:port`, or `socks://` | `socks` |
| `socks5+tls://[user:pass@]host:port` | `socks` over TLS |
| `http://[user:pass@]host:port` | `http` |
| `https://[user:pass@]host:port` | `http` over TLS |
| `wireguard://<private key>@host:port?<query>` | `wireguard`, as from a wg-quick file |
| `direct`, alone | `freedom`: this machine's own address, for a machine already on the network the traffic is to leave from, such as a home line. It takes `name=` and `group=`, not `warm=` |
| a word, such as `openvpn`, alone or as the scheme of `openvpn://<anything>` | the URL `XRAY_UPSTREAM_ALIASES` gives it, its port moved up one for each earlier line naming the word |

- **Tags.** A line's group is `upstream` unless `group=` names others, and a line
  in two groups becomes two outbounds. In each group the first line is tagged
  `<group>-0` and each later one `<group>-b<n>`, so a balancer's selector takes
  the first (`upstream-0`), the rest (`upstream-b`) or all (`upstream-`), with
  no prefix catching another line.
- **Order and pins.** Lines keep the file's order. `XRAY_UPSTREAM_PIN`, names
  separated by commas, moves each named line to the front of its groups,
  one per group, so the first can change with no edit to the secret.
- **Proxies.** After the scheme, a proxy is the same `[user:pass@]host:port`
  as [`$proxy`](#an-upstream-proxy-from-one-secret) takes, with the same
  checks: the userinfo ends at the last `@`, nothing is percent-decoded, and
  TLS takes the server name from the address.
- **WireGuard.** The share link's form: the private key before the `@`,
  percent-encoded or not, the peer's endpoint after it, and in the query
  `publickey` and `address` (both required), `mtu`, `presharedkey`,
  `keepalive` and `allowedips` (`0.0.0.0/0, ::/0` unless given). A `#name`
  an app adds is dropped. The line becomes the wg-quick file it stands for and
  passes [`$wireguard`](#a-wireguard-upstream-from-one-secret)'s checks.
- **Aliases.** `XRAY_UPSTREAM_ALIASES`, `<word>=<url>` pairs separated by spaces,
  names hops the deployment defines, such as the SOCKS port of a tunnel
  beside the container (`openvpn=socks5://vpn:1080`). A host there may lack a
  dot, as a service name does. An alias holds no login, because the
  environment is shown at start and by `docker inspect`. A line names the
  word alone, or as its scheme, with what follows for the hop to read, such
  as a tunnel's config, which this image never reads or shows. The k-th line
  naming a word, counting from 0 in the file's order, dials the alias's port
  plus k, so each tunnel of a sidecar such as the
  [openvpn image](../openvpn/README.md#several-tunnels-from-an-upstreams-list)
  has a port of its own. Pins change the outbounds' order, not the ports. A
  word may not be a scheme a line already has (`socks`, `socks5`, `http`,
  `https`, `wireguard`).
- **Warm.** A proxy line tagged `warm=<n>`, 1 to 16, is dialled at the SOCKS5
  hop `XRAY_UPSTREAM_ALIASES` names `warm` (`warm=socks5://warm:1080`), the
  k-th such line, counting from 0 in the file's order, at its port plus k,
  with no login and no TLS of its own. The hop is the
  [proxy-warm image](../proxy-warm/README.md), which reads the same list and
  keeps `n` connections to the line's proxy open, logged in for SOCKS5. A
  new connection's first data goes out with its CONNECT, before the proxy
  replies, with no greeting or login to wait for. Restart both after any
  change to the list, so the k-th port leads to the same line in each. The summary
  shows the proxy and the hop.
- `name=` is 1 to 32 lowercase letters, digits and dashes, starting with a
  letter or a digit; a group is 1 to 16 lowercase letters and digits, starting
  with a letter, and appears once on a line.
- The summary lists each outbound's tag, name, kind and endpoint, none of which
  is secret. Users, passwords and WireGuard keys are redacted from `xray run
  -test` output like every other resolved value.

Each of these exits 78. The message names the file and the line, and never
the URL:

- No line, after blank lines and `#` comments.
- A line that starts with neither a URL nor a word `XRAY_UPSTREAM_ALIASES`
  defines; a scheme other than those above.
- Tags before the URL that do not end in `|` and the URL; a tag other than
  `name=`, `group=` and `warm=`, one twice, or a name or group outside its
  pattern; a name on two lines.
- `warm=` outside 1 to 16, on a WireGuard line or a word's, or with no
  SOCKS5 hop named `warm` in `XRAY_UPSTREAM_ALIASES`; `warm` alone as a line,
  or as a scheme.
- A SOCKS5 user or password over 255 bytes, which the protocol cannot send.
- A proxy `$proxy` would refuse; a `wireguard://` URL with no key before its
  `@`, a query key not listed above or one twice, a line break or `#` in a
  value, or settings `$wireguard` would refuse.
- A pin no line is named, or two pins in one group; an alias that is not
  `<word>=<url>`, a word twice, a word that is a scheme, or a login in its
  URL; a line naming a word whose port would pass 65535.

## A subscription's outbounds

`{"$subscription": "/run/secrets/subscription_url"}` resolves to the
`outbounds` array of the Xray config an `http` or `https` URL in the file
serves, as an app's "custom config" subscription does. The rest of what that
config holds (its inbounds, routing, DNS) is not used: the local config keeps
those, and routes to the subscription's outbounds by tag, through a balancer
whose selector is their prefix. Put it in a file of its own, as
[`$upstreams`](#any-number-of-upstreams-from-one-list):

```json
{"outbounds": {"$subscription": "/run/secrets/subscription_url"}}
```

The file names one URL, or up to 16, one a line, for one subscription that
several hosts serve; blank lines and `#` comments are skipped:

```text
# the preferred host first
https://sub-a.example.net/<token>
https://sub-b.example.net/<token>
```

Plain `http` is accepted only when the host is a loopback or private IP
address, such as a test rig's; a name is refused, since through a `socks5h`
proxy it resolves where its address can't be checked. Anywhere else, use
`https`: whoever is on the path could rewrite the body.

A config is taken only when every outbound is `vless`, `hysteria` (Xray's
name for Hysteria2), or `dns` tagged `dns-out`, which is what dotdash serves.
Another outbound, such as `freedom`, `socks` or `blackhole`, would let
whoever serves the body route this Xray's traffic, so the fetch is refused
and Xray keeps what it has:

```text
subscription: /run/secrets/subscription_url: outbound 3 ("dotdash-x") is "freedom", which a dotdash subscription never serves; Xray keeps what it has
```

The URLs are fetched at start, and again every `XRAY_SUBSCRIPTION_INTERVAL`:
each fetch tries them in turn, from the first every time, as the preferred
one, and takes the first that serves a config. Each goes through
`XRAY_SUBSCRIPTION_PROXY` when it is set (an inbound of this Xray, so the
subscription comes through the tunnel where only the tunnel gets through) and
directly when that gets no body. A body refused for what it holds is not
fetched again directly, outside the tunnel: the next URL is tried. The file is read again on each fetch, so a URL
added there or taken out counts from the next one. When the outbounds
changed, the whole source is resolved again and tested with `xray run -test`
in a directory beside the running config. Xray restarts on it only if it
passes; otherwise it keeps the config it runs, and says so. With a
subscription, the entrypoint stays as Xray's parent: it passes `SIGTERM` and
`SIGINT` on, and Xray's own exit ends the container with Xray's status.

- **At start, before Xray listens.** When `XRAY_SUBSCRIPTION_PROXY` is on
  loopback and nothing listens there yet (a connection there is refused, as
  an inbound of this Xray's is before Xray runs), the start fetches nothing,
  neither through it nor directly, where a TUN's own resolver isn't up
  either. Xray starts at once on the cache below, or on no outbounds. The
  first refresh then waits for the inbound to listen, for 30 seconds at
  most, and fetches as any refresh does: through it, and directly when that
  gets no body, so a direct fetch can follow a wait that runs out. Xray restarts
  only when the outbounds fetched differ from those it runs and pass
  `xray run -test`. A proxy that is up, merely slow, or not on loopback is
  fetched through at start as before.
- **At start, unreachable.** When no URL answers: the copy in
  `XRAY_SUBSCRIPTION_CACHE`, the last outbounds `xray run -test` passed, kept
  as `<file name>.json` there (two subscriptions whose files share a name are
  refused). With no cache, the array is empty, so Xray starts on the rest of
  the config alone. Either way the URLs are tried every 30 seconds until one
  answers, and every interval from then on. A local config whose first
  outbound blocks fails closed until then.
- **What is accepted.** A `200` with at most 4 MiB of JSON, an object whose
  `outbounds` array holds at least one object with a `protocol`. A redirect is
  not followed. Anything else is a URL that failed: the next one is tried,
  and with none left Xray keeps what it has.
- **Signed.** With `XRAY_SUBSCRIPTION_PIN` set, a config is taken only
  when it comes signed by one of those keys for the token in the URL it came
  from, and issued no earlier than the config this subscription runs on
  ([below](#a-signed-subscription)). Without it, a signed config is taken out
  of its envelope unchecked, and a bare one as it is.
- **Nothing shown.** A URL's path is the credential: errors and the summary
  name the file, and a URL by its line, never the URL. A line that is not an
  `http` or `https` URL, or a 17th URL, is refused by its number. Every string
  in the outbounds, but their `protocol`, `network`, `security`, `flow`,
  `fingerprint`, `mode`, `tag` and `type`, is redacted from Xray's output.
- **Early, once, for links that went down.** With `XRAY_METRICS_URL` set
  as well, the entrypoint reads [Xray's observatory](#links) every 30
  seconds, and when a subscription's outbound has been down for 3 minutes,
  having gone down after the subscriptions were last fetched (a fetch at
  the interval that failed doesn't count), it fetches them all now rather
  than at the interval, as a refresh does: the same
  outbounds restart nothing, and changed ones restart Xray. Links a server
  changed come back within minutes. One that stays down costs that one fetch,
  and the next early one waits for a link to go down after it: another
  link, or one back up and down again. Outbounds the subscriptions don't
  serve are not counted, and a read that fails is skipped.

  ```text
  subscription: 2 link(s) down for 3m0s: fetching the subscriptions early, once
  ```

- **Marked.** With `XRAY_SUBSCRIPTION_MARK` set, every socket the
  subscription's outbounds open carries that firewall mark: it is set as
  each one's `streamSettings.sockopt.mark`, and an XHTTP link's
  `downloadSettings`' too, however the keys are spelt, over any mark the
  subscription names; its `customSockopt`, which could set one again, is
  dropped. A host's firewall can then tell this Xray's own connections from
  any other process's, as dotdash-client's kill switch does. Setting a mark takes
  `CAP_NET_ADMIN` or `CAP_NET_RAW`; without either, Xray skips that socket's
  other `sockopt` settings too, and says so at the info level.

### A signed subscription

A dotdash server whose group shares a signing key serves each device's
config in an envelope:

```json
{"dotdash_subscription": 1, "issued": 1700000000, "body": {"outbounds": []}, "key": "<base64>", "sig": "<base64>"}
```

The signature is hybrid: `sig` is an Ed25519 signature followed by an
ML-DSA-65 (FIPS 204) one, both over `dotdash-subscription-v1`, the token (the
URL's last path segment, 32 hex characters, without `.json`) and `issued`
(unix seconds), a line each, followed by `body`'s bytes exactly as served.
`key` is the two public keys, Ed25519's first. Both signatures must verify,
so a config can't be forged while either scheme holds, a quantum computer
included. The pin is the SHA-256 of `key`, in base64: 44 characters.
The token stops one device's config from being served to another; `issued`
stops an older one from coming back. A client that pins the key
(`XRAY_SUBSCRIPTION_PIN`) refuses a config that is unsigned, signed by
another key or for another token, or issued before the one it runs on, and
keeps what it has. The cache keeps when its config was issued, in the same
file (`{"issued": …, "outbounds": […]}`), written only once Xray runs on it;
without a cache, only memory does. With a pin, a cached copy that was not
signed (the bare array an unpinned client keeps) is not used. A refused
config is not fetched again directly; the next URL is tried.

The pin is a list, so a key rotates without a client cut off: add the new
key to the clients, switch the servers to it, then drop the old one.

`xray-entrypoint subscription-sign <key file> <token> <issued>` reads a
config on stdin and prints its envelope; `xray-entrypoint subscription-pin
<key file>` prints the key's pin. The key file holds 32 random bytes as 64
hex characters (`openssl rand -hex 32`), from which HKDF-SHA256 makes each
scheme's key. It is read from the file, so it never reaches a command line.

```sh
docker run --rm -v ./secrets/subscription_signing_key:/run/secrets/subscription_signing_key:ro \
  ghcr.io/morzecrew/xray:26.12.22 subscription-pin /run/secrets/subscription_signing_key
```

## A dotdash relay's gateway

A dotdash relay carries devices of several server groups, each with its own
servers and exit, and keeps each group's devices on that group's servers.
`$gateway` builds that from two secrets: `servers`, one `server/1` line per
group, as each server's `relay-config` prints it, and `via`, the relays this
one goes through, as `relay/1` lines. It stands for a whole config, so it is
alone in a file of its own; the device inbounds stay in the template's, their
clients and users from `$gatewayClients`:

```json
{"$gateway": {"servers": "/run/secrets/servers", "via": "/run/secrets/via", "serverLink": "reality", "ipv6": "allow",
              "probeURL": "https://www.gstatic.com/generate_204", "tunnelGroup": ""}}
```

```json
"inbounds": [{"tag": "devices", "port": 8443, "protocol": "vless",
              "settings": {"clients": {"$gatewayClients": "vless"}, "flow": "xtls-rprx-vision", "decryption": {"$vlessDecryption": "/run/secrets/vless_seed"}}, …},
             {"tag": "devices-hy2", "port": 8448, "protocol": "hysteria",
              "settings": {"version": 2, "users": {"$gatewayClients": "hysteria"}}, …}]
```

| Option | Default | |
|---|---|---|
| `servers` | required | The `server/1` lines. With none, the relay lets nobody in. |
| `via` | none | The `relay/1` lines of the relays this one goes through, in place of the servers. |
| `serverLink` | `reality` | `reality`: REALITY with Vision to each server. `xhttp-reality`: XHTTP with REALITY, on the port and path of a line's `xr=`; a line without `xr=` keeps REALITY. |
| `viaLink` | `reality` | `reality`: REALITY with Vision to each relay in `via`. `xhttp`: XHTTP through each one's own site, which needs its `xhttp=`. |
| `viaFingerprint` | `chrome` | The TLS hello of `viaLink` `xhttp`: `chrome`, `firefox`, `safari`, `edge`, `ios`, `android`, `random`, or `none` for Go's own. |
| `ipv6` | `allow` | `block`: an IPv6 destination goes nowhere. |
| `probeURL` | `https://www.gstatic.com/generate_204` | What the observatory fetches through each leg. |
| `tunnelGroup` | the first group | The group the `tunnel` inbound goes to, or several, comma-separated, such as `a,b`: then whichever of their legs answers fastest. One no line names is warned of and left out; with none left, the first group's. |
| `listen` | `0.0.0.0` | The address the `subscriptions` and `tunnel` inbounds listen on, such as the container's address on the network it shares with Caddy alone. |

**A server/1 line** is
`server/1 <name> <host>[,<host>…] <port> <pbk> <sid> <enc> <relay id>`, then
optional `xr=<port>,<path>` and `address=<ip>[,<ip>…]`, read as `relay/1`
lines are: blank lines and `#` comments skipped, any other line refused by
its number, an unknown `key=` left out with a warning. The name is the
group's, 1 to 16 lowercase letters and digits starting with a letter, unique;
it has no dash, because a balancer's selector is a prefix of its legs' tags.
The hosts are the group's servers, which share their keys: DNS names or IPv4
addresses. The relay id is this relay's id on them, as a server derives it
([`$vlessClients`](#a-servers-relays)). `address=` gives one IP per host, in
order, which the relay dials in place of the name.

**What it makes.**

- **Outbounds.** First `block`, a blackhole: Xray's default outbound. Then a
  leg per server, tagged `<group>-<n>`, as this relay's id on the group; or,
  with `via`, a leg per relay there instead, `<group>-v<n>`, on port 443, still
  as this relay's id on the group, which that relay's server lists for it.
- **Inbounds.** `subscriptions` (http, port 10810) and `tunnel` (http,
  port 10811), on `listen`, for the relay's Caddy on the project's network; and a
  `probe-<leg>` per leg (http, `127.0.0.1`, from port 10900 in the legs'
  order), for the agent.
- **A balancer per group**, tagged with its name, `leastPing` over its legs
  (selector `<group>-`), its `fallbackTag` its own first leg, and a
  `burstObservatory` over every group, probing each leg every 30 seconds.
- **With several tunnel groups, a balancer over them**, tagged
  `tunnel-groups` (its dash keeps it from a group's name), `leastPing` over
  every leg of theirs (selector `<group>-` for each, in `tunnelGroup`'s
  order), its `fallbackTag` the first group's first leg.
- **The rules**, in order, each tagged:

| `ruleTag` | Matches | Goes to |
|---|---|---|
| `ipv6` | `ip: ::/0` (`ipv6` `block` only) | `block` |
| `internal` | a device (`user: regexp:@`) asking for a `dotdash.internal` name | `block` |
| `probe-<leg>` | that leg's probe inbound | that leg |
| `tunnel` | the `tunnel` inbound | the tunnel group, or with several `tunnel-groups` |
| `sub-<group>-<digest>` | the `subscriptions` inbound, for `<prefix>.sub.dotdash.internal`, a prefix of the group's; the digest, of the prefixes, is how a replace is read back, as Xray lists a rule by its tag and outbound alone | the group |
| `users-<group>` | a device named `<device>@<group>` | the group |
| `block` | anything else (`network: tcp,udp`) | `block` |

Three of these fail closed, and no template can drop them: the default
outbound is a blackhole; a group whose legs are all down, or not probed yet,
falls back to its own first leg, never to that default and so never to
another group's server, as the tunnel's over several groups does to its first
group's; and the last rule blocks what no other took. A device reaches its
server as the relay, which may ask a server for its internal names:
`internal` keeps devices from asking.

**`$gatewayClients`** is `"vless"` in a VLESS inbound's `settings.clients`
or `"hysteria"` in a Hysteria2 inbound's `settings.users`: the gateway's
devices, each named `<device>@<group>`, none at the first start. The inbound's
`settings.flow` gives a VLESS client its flow, as for `$vlessClients`.
`{"hysteria": "/run/secrets/hysteria2_key"}` in a Hysteria2 inbound's
`settings.users` gives each device the password derived from its id under the
relay's own key, as [`$hysteriaUsers`'s object form](#hysteria2-passwords-from-a-key)
does on a server; the agent adds the devices it learns of by those passwords
too. The lists the relay fetches stay as they are.

### The agent

With a `$gateway`, the entrypoint stays Xray's parent and runs an agent, a
second after Xray starts and every `XRAY_GATEWAY_INTERVAL` from then on:

1. **Each group's list**, through each of its legs' probe inbounds:
   `GET http://list.sub.dotdash.internal/<list token>`, the token the first 32
   hex characters of `sha256("<relay id>:list")`. The server hands the name to
   its own Caddy, for relays alone. A list is
   ```text
   # dotdash relay list v1
   <id> [<name> [<first 12 hex of the device's subscription token>]]
   ```
   and a line that is not an entry is left out and counted. A list without
   that first line counts as none.
2. **The group's state.** `live` while one leg serves its list; `refused`
   while none does and one answers that there is none (404), which drops the
   group's devices: a server that no longer lists this relay must not keep
   letting them in through it; `down` otherwise, keeping the list it had,
   since its devices can't get through anyway; `starting` before the first
   round.
3. **The union**: every group's entries, each named `<name>@<group>` (an
   unnamed one `#<8 hex of the sha256 of its id>@<group>`), and each group's
   checker, `#check@<group>`, with a random id made at start, for a probe of
   the relay's own entries that needs no device's id. An id two entries
   share once bytes 6 and 7 are zeroed goes from every group, as does a name a
   group lists twice: one copied id must not take every group down, nor let
   a device in as another group's. A subscription prefix two groups share
   gets no route. Each is named in the status and the log.
4. **Xray's API.** Each device inbound's users are read back
   (`inbounduser`), and those that differ are removed (`rmu`) and added
   (`adu`, a VLESS client with the inbound's flow). When the prefixes
   changed, the routing is replaced (`adrules`), balancers and all; every
   round it is read back (`lsrules`): the rules' tags are the ones sent, the
   last to `block`. Rules that differ are replaced again; still different,
   Xray restarts on the config resolved again from the lists in memory, tested
   first as a subscription's is, and every device's connections drop. A restart
   whose config fails is tried again every round till it passes. Removing a
   device restarts nothing: Xray cuts its open connections, and only those.
5. **Each balancer's pick**, from one `bi -json` call for every group
   (`GetBalancerInfo`): the leg its override names when one is set, else
   the one `leastPing` picks on the observatory's last probes. A round that
   restarts Xray skips it.

The agent keeps the lists in memory, gone when the container stops: after a
start, each group's devices get in once its first round has its list. The
resolved config in `XRAY_RUNTIME_DIR` holds the devices of the last start or
restart, every id among them, till the next start empties it: on the
container's own layer or a volume, that is after a stop as well. Mount a
tmpfs there, as [Usage](#usage) does, for them to go with the container.

**The status.** After each round the agent writes `XRAY_GATEWAY_STATUS`, a
JSON file, whole, mode 0644, for the relay's tasks:

```json
{"round": "2026-11-27T12:00:00Z",
 "groups": [{"name": "a", "state": "live", "check": "<the checker's id>", "devices": 14, "digest": "3f9a1c2b",
             "listed": "2026-11-27T11:59:58Z", "picked": "a1.example.com",
             "legs": [{"tag": "a-0", "host": "a1.example.com", "probe": 10900, "state": "ok", "ms": 41},
                      {"tag": "a-1", "host": "a2.example.com", "probe": 10901, "state": "down", "error": "503 Service Unavailable"}]}],
 "dropped": ["phone@a, phone@b: one id, once bytes 6 and 7 are zeroed"]}
```

`round` is the last round that reached Xray's API, and `error` what stopped
a later one, which is tried again 5 seconds on. `digest` is the first 8 hex
characters of the sha256 of the list as served, `listed` when it was
fetched, `skipped` its lines left out. `picked` is the host of the leg the
group's balancer sends its devices down now, a server's or, with `via`, a
relay's. It is left out when Xray names none, as when no leg answered the
observatory yet: the balancer then routes by its fallback, the group's first
leg, which `picked` does not claim. It is also left out when the call fails,
which leaves the pick unknown, changes no routing and never fails the round,
and in a round that restarts Xray, read again the round after. The checkers'
ids let in only through
the relay's own entries. Its directory must be writable by 65532: a tmpfs
the tasks share, with a read-only root.

**`xray-entrypoint gateway-status`** prints it, a line per group, and exits
0 while the last round that reached Xray's API is at most two minutes old
(or two intervals): the relay's machinery works, whatever its groups' states.
A health check takes that; a group's state is for the tasks and the metrics.

```text
a                live     a1.example.com ok 41 ms, a2.example.com down (503 Service Unavailable); picked a1.example.com; 14 devices, digest 3f9a1c2b, list 42 s old
b                refused  b.example.com refused (no list for this relay (404))
c                down     c.example.com down (no answer (…)); 6 devices kept from the last list, digest 0d1e2f3a, list 240 s old
gateway: last round 12 s ago
```

**The log** says when a group changes state, how many devices a round added
and removed, what it dropped, and why Xray restarts, naming devices, never an
id or a token: `gateway: group b down: no leg answers (b.example.com: 503
Service Unavailable)`, `gateway: devices: 0 added, 1 removed`.

**What the rest of the config holds.** Xray merges `-confdir` files, a later
file's outbounds before the earlier ones' and its routing in place of theirs,
so no other file may hold `outbounds`, `routing`, `observatory` or
`burstObservatory`. The devices are added and removed through Xray's API, so
the config needs:

```json
"api": {"tag": "api", "listen": "127.0.0.1:10085", "services": ["HandlerService", "RoutingService"]}
```

Each of these exits 78. The message names the file and the line, never what
is on the line:

- A `servers` line whose first field is not `server/1`, such as a `relay/1`
  line; a head of fewer than 8 fields, or a field outside its shape; two lines
  with one name; an `xr=` that is not `<port>,<path>`; an `address=` that is
  not one IP per host.
- A `via` line `$vlessClients` would refuse; with `viaLink` `xhttp`, a line
  without `xhttp=`.
- An option not listed above, one that is not a string, or a value outside
  its list; no `servers`.
- `$gateway` anywhere but a file's top level, or in two files; `outbounds`,
  `routing`, `observatory` or `burstObservatory` in another file.
- No API on a loopback address with the two services, taking the file Xray
  takes it from: the last in name order.
- `$gatewayClients` with no `$gateway`; a word other than `vless` and
  `hysteria`; an object other than `{"hysteria": <absolute path>}`, or one
  whose key file is not 64 lowercase hex characters; anywhere but a VLESS
  inbound's `settings.clients` or a Hysteria2 inbound's `settings.users`
  (an object only there), of an inbound with a tag and a port.
- `XRAY_GATEWAY_INTERVAL` under a second; an `XRAY_GATEWAY_STATUS` that is
  not an absolute path, in a directory in or around `XRAY_SOURCE_DIR` or
  `XRAY_RUNTIME_DIR` (Xray would read it there as config), or whose
  directory 65532 cannot write.

## A dotdash canary's targets

A dotdash canary checks several targets from one Xray. A target is one
machine checked as one group's device, `<machine>@<group>`: a server in its
own group, a relay in each group it serves that has a server. The manager
renders them into one secret, `targets`, one `canary/1` line per target, and
a server's `canary-config` or a relay's `relay-entry` prints one for a canary
set up by hand. `$canary` builds from it a probe per target and transport. It
stands for a whole config, as `$gateway` does, so it is alone in a file of its
own; the log stays in the template's other file:

```json
{"$canary": {"targets": "/run/secrets/targets", "udp_target": "1.1.1.1:53"}}
```

| Option | | |
|---|---|---|
| `targets` | required | The `canary/1` lines, an absolute path. Empty, or not there yet, there is no check: Xray starts with no inbound, and every check fails. |
| `udp_target` | required | `<host>:<port>` (an IPv6 host in brackets) each UDP inbound forwards to, through its transport. |

**A canary/1 line** is
`canary/1 <key> <server> <address> <port> <pbk> <sid> <enc> <id>`, then
optional tokens in any order, each at most once:

| Field or token | |
|---|---|
| `key` | `<machine>@<group>`: the machine 1 to 32 lowercase letters, digits and dashes, starting with a letter or digit; the group 1 to 16 lowercase letters and digits, starting with a letter. Unique among the lines; the facts are keyed by it. |
| `server` | The name REALITY presents (SNI), a DNS name: a server's domain, a relay's site. |
| `address` | Where to connect: a DNS name, an IPv4 or an IPv6 address. |
| `port` | REALITY's TCP port. |
| `pbk`, `sid`, `enc`, `id` | REALITY's public key (43 base64url characters) and short id (1 to 16 lowercase hex), the VLESS encryption as devices' links carry it (`none` or `mlkem768x25519plus.…`), and the canary's VLESS id in the group. |
| `xhttp=<path>` | XHTTP over TLS to `address:port`, host and SNI `server`, on that path, with a leading `/` or without. |
| `xr=<port>` | XHTTP with REALITY on that TCP port, on the `xhttp=` path, which it needs. |
| `kcp=<port>,<header>,<open>,<seed>` | mKCP: `header` `none`, `dtls`, `srtp`, `utp`, `wechat` or `wireguard`, as Xray 26's `mkcp-legacy` mask names them; `open` `none` or `quic`; the seed. Xray refuses VLESS over mKCP with `enc` `none`. |
| `hy2=<port>,<auth>,<pin>` | Hysteria2, TLS SNI `server`, ALPN h3: the canary's password there, and the certificate's SHA-256 pin in hex (colons allowed), or `none`. |
| `cdn=<host>[,<host>…]` | A path through each CDN host, shaped as devices' CDN links through a relay are. Needs `cdnpath=`. |
| `door=<host>[/<path>][,…]` | A path through each CDN host at a relay's door, plain with 4 KiB uploads, on its own path where given, `cdnpath=` otherwise. |
| `cdnpath=<path>` | The CDN XHTTP path. |

At most 50 lines, and 30 `cdn` and 30 `door` hosts a line. Every value is a
token: no quote, backslash, brace, control character or whitespace.

**What it makes.** REALITY with Vision on `port` (`reality`), and the same
with its ClientHello split into TLS records of 100-200 bytes, 10-20 ms apart
(`reality_split`), are checked on every target; each token adds its
transport. Each outbound is shaped exactly as dotdash's canary templates
shaped it for one target, with the values they read from files taken from
the line. Target `i`, in line order from 0, listens from
`base = 11000 + 100 * i`, on `0.0.0.0`:

| Check | Probe (http) | UDP (dokodemo-door to `udp_target`) |
|---|---|---|
| `reality` | base + 0 | base + 10 |
| `reality_split` | base + 1 | |
| `xhttp` | base + 2 | base + 12 |
| `xhttp_reality` | base + 3 | base + 13 |
| `mkcp` | base + 4 | base + 14 |
| `hysteria2` | base + 5 | base + 15 |
| `cdn/<j>`, the `j`th `cdn=` host | base + 40 + j | |
| `door/<j>`, the `j`th `door=` host | base + 70 + j | |

A probe inbound is tagged `<key>/<check>`, its UDP inbound
`<key>/<check>/udp` (Xray refuses two inbounds of one tag), and the check's
outbound `out:<key>/<check>`; a rule sends both inbounds to it. The first
outbound is `block`, a blackhole, Xray's default, and the last rule blocks
everything else (`network: tcp,udp`), so nothing a probe asks falls through
to a direct connection. The summary counts the targets and each one's
checks, and the ids, short ids, keys, encryptions, paths, seeds and
passwords are redacted from Xray's output.

**Refusals.** Each of these exits 78. The message names the file, the line
by its number and, once it reads as one, its key, never another value: the file is a
credential.

- An option other than `targets` and `udp_target`, a `targets` that is not an
  absolute path, a `udp_target` that is not `<host>:<port>`; a `targets` file
  the `_FILE` checks refuse, other than one that is not there.
- A line whose first field is not `canary/1`; a head of fewer than 9 fields,
  or a field outside its shape; a value with a quote, backslash, brace or
  control character; a token it doesn't know, a word with no `=`, or a token
  twice; a token whose value is outside its shape; `xr=` without `xhttp=`,
  `cdn=` without `cdnpath=`, or a `door=` host with no path of its own and no
  `cdnpath=`; over 30 `cdn=` or `door=` hosts; two lines with one key; a 51st
  line.
- `$canary` anywhere but a file's top level, beside another key there (the
  log goes in a file of its own), or in two files; `outbounds` or `routing`
  in another file.

## Geodata from a URL

`XRAY_GEOIP` and `XRAY_GEOSITE` replace the image's `geoip.dat` and
`geosite.dat` with a file from a URL, pinned by its sha256, such as a
version of a list whose names (`geosite:<name>`) the image's lacks:

```sh
XRAY_GEOSITE="https://cdn.example/lists@2026.11.01/geosite.dat 3a7bd3e2360a3d29eea436fcfb7e44c735d117c42d1c1835420b6b9942dd4f1b"
XRAY_GEODATA_DIR=/var/lib/xray/geodata
```

A file is kept in `XRAY_GEODATA_DIR`, and Xray reads it from there: the
entrypoint sets `XRAY_LOCATION_ASSET`, which may not be set as well. A file
neither variable pins stays the image's own.

- **When it is fetched.** When the kept file is not the pinned one, every
  30 seconds once Xray runs, through `XRAY_SUBSCRIPTION_PROXY` first and
  directly when that fails, as a [subscription](#a-subscriptions-outbounds)
  is: so never around the tunnel before Xray runs, but directly once it runs
  and a fetch through the tunnel fails. Xray restarts on it once `xray run
  -test` passes the running config on it: the files fetched together are
  tested together, beside the files in use, and each alone when they fail. At start only when the config fails without it, as on a new
  machine or a lost volume, where Xray can't run to fetch it: then once,
  directly, tested the same way before it is kept.
- **When it is not fetched again.** A URL that serves a file of another
  sha256, or a larger one than below, and a file the test refuses: till a
  restart, as for a new pin, Xray keeps the one it has. Directly, after the
  tunnel failed, a wrong file is not final, as a block page may answer
  there; nor is a test that was killed rather than refused.
- **Until then.** Xray starts on the file kept for an earlier pin, or with
  none, on the image's own. A rule naming a list only the pinned file has
  fails that start unless the direct fetch above gets it, and the error then
  says so: behind a kill switch, pin the file first, and add such rules once
  its log says it was fetched. After that, the kept copy serves every start,
  with the URL unreachable or not.
- **What is accepted.** A `200`, redirects followed, of at most 256 MiB
  whose sha256 is the pinned one: connected to within 10 seconds, answering
  within 30, never a minute without data, and read within 10 minutes.
  Anything else is not kept, and a kept file is on disk before it is in use.
  A URL with a login or a query is refused at start, as the startup summary
  would show it.

## VLESS Encryption from one seed

Both halves of an ML-KEM-768 VLESS Encryption key pair derive from one 64-byte
seed. A seed file holds it as 128 hex characters, which a generator that writes
only text can produce, such as morzer's `hex` with length 128.

- **Server.** `{"$vlessDecryption": "/run/secrets/vless_seed"}` resolves to
  `mlkem768x25519plus.native.600s.<seed, base64url>`. This is the server half
  `xray vlessenc` prints for its ML-KEM-768 pair. `native` and `600s` are fixed.
- **Client.** `xray-entrypoint vless-encryption <absolute path>` prints the
  matching `mlkem768x25519plus.native.0rtt.<key>` line on stdout and nothing
  else. The key is the one `xray mlkem768 -i <seed>` prints as `Client:`. The
  seed is read from the file, so it never appears on a command line. The binary
  is static, so another image can run it from a read-only mount of this one.

```sh
docker run --rm -v ./secrets/vless_seed:/run/secrets/vless_seed:ro \
  ghcr.io/morzecrew/xray:26.12.22 vless-encryption /run/secrets/vless_seed
```

A bad seed file exits 78 here too.

## A relay's id

`xray-entrypoint relay-id <seed file> <name> <nonce>` prints a dotdash relay's
id on this server, [derived](#a-servers-relays) from the relay seed in the
file and the relay's name and nonce, plus a newline and nothing else, for the
server's tasks that print a relay its line. The seed is read from the file,
so it never shows on a command line.

```sh
docker run --rm -v ./secrets/relay_seed:/run/secrets/relay_seed:ro \
  ghcr.io/morzecrew/xray:26.12.22 relay-id /run/secrets/relay_seed r1 0123456789abcdef
```

A seed file that is not 64 lowercase hex characters exits 78; a name or a
nonce outside its shape, a missing argument, or a first argument that is
not an absolute path (and so may be the seed itself, which is not repeated)
exits 2. Where the relay fetches its device list is the first 32 hex
characters of `sha256("<relay id>:list")`, which the vectors carry too.

## A certificate from a seed

`{"$selfSigned": {"seed": "/run/secrets/hysteria2_seed", "name": "example.com"}}`,
an element of a TLS inbound's `certificates`, resolves to a certificate and its
key for that name, inline as Xray takes them (`certificate` and `key`, a PEM
line an element). Both derive from the seed and the name alone, so the same
pair gives the same certificate, byte for byte, on every machine and every
start, and its pin can be worked out wherever the seed is. Every server of a
group that shares a seed can print its siblings' pins from their names, and
devices pin the certificate in place of trusting a CA, so a key for the site's
name that another machine holds, such as a shared wildcard, can't stand in for
it.

```json
"streamSettings": {"network": "hysteria", "security": "tls",
  "tlsSettings": {"alpn": ["h3"], "rejectUnknownSni": true,
                  "certificates": [{"$selfSigned": {"seed": "/run/secrets/hysteria2_seed", "name": "example.com"}}]}}
```

- **The key** is ECDSA P-256: the scalar is
  `(HKDF-SHA256(seed, no salt, "selfSigned/1 key:<name>", 40 bytes) mod (n − 1)) + 1`,
  FIPS 186-5's way from extra bits to a key. Not Ed25519: Xray's Hysteria2
  client parrots Chrome's hello unless told not to, and that offers no
  Ed25519 signature, so the handshake would fail.
- **The certificate** is self-signed, X.509 v3: the name as its subject's CN
  and its one DNS SAN (Xray matches a hello with no SNI against an empty CN),
  a serial from the same HKDF under `"selfSigned/1 serial:<name>"`, valid from
  2026-01-01 to 9999-12-31 23:59:59 UTC (RFC 5280's "no well-defined
  expiration date"), for server auth, not a CA, signed with SHA-256 by RFC
  6979's deterministic ECDSA. There is nothing random in it.
- **The pin** is the SHA-256 of its DER in lowercase hex, the form Xray's
  `pinnedPeerCertSha256` and share links' `pinSHA256` take, which the summary
  shows. [`hysteria2-pin`](#a-certificates-pin) prints it.
  [`testdata/hysteria2.json`](entrypoint/testdata/hysteria2.json) holds the
  certificates a separate implementation made from the spec there, DER and
  all, which the image's build checks byte for byte, so a Go release that
  encoded one otherwise could not move a pin unseen.
- The seed is as secret as the private keys of every name it serves: share it
  only among machines that already trust each other, as a group's servers do.
  It is 64 lowercase hex characters, morzer's `hex` generator's form. The name
  is a DNS name, lowercased first, so either case gives the one certificate.
- The private key's lines are redacted from Xray's output.

Each of these exits 78: a seed file that is not 64 lowercase hex characters,
or fails the `$file` checks; a name that is not a DNS name (an address, a
wildcard, a trailing dot, or not a string); an object with a key other than
`seed` and `name`, or a `seed` that is not an absolute path.

### A certificate's pin

`xray-entrypoint hysteria2-pin <seed file> <name>` prints the pin of the
certificate `$selfSigned` makes from that seed for that name, plus a newline
and nothing else, for the tasks that print devices' links.

```sh
docker run --rm -v ./secrets/hysteria2_seed:/run/secrets/hysteria2_seed:ro \
  ghcr.io/morzecrew/xray:26.12.22 hysteria2-pin /run/secrets/hysteria2_seed example.com
```

### A device's Hysteria2 password

`xray-entrypoint hysteria2-auth <key file> <uuid>` prints the password
`$hysteriaUsers`'s and `$gatewayClients`'s object forms give that device
under that key, for its links. The id is lowercased first. It is an argument,
so it shows in the host's `ps` while the command runs; the derivation is one
`sha256sum` in a shell, which a task may run itself instead.

```sh
docker run --rm -v ./secrets/hysteria2_key:/run/secrets/hysteria2_key:ro \
  ghcr.io/morzecrew/xray:26.12.22 hysteria2-auth /run/secrets/hysteria2_key 3f2c1f0e-8a4b-4c1d-9e2f-0a1b2c3d4e5f
```

For both, a seed or key file that is not 64 lowercase hex characters exits
78; a name that is not a DNS name, an id that is not a UUID, a missing
argument, or a first argument that is not an absolute path (and so may be the
secret itself, which is not repeated) exits 2.

## REALITY public key

A REALITY server needs nothing from the image: its private key reaches Xray as
`"privateKey": {"$file": "/run/secrets/reality_key"}`. The file holds the
key as Xray's config takes it, 43 base64url characters.

Its clients need the public key, which Xray's client config calls `password`
(`publicKey` is the older alias) and share links carry as `pbk`.
`xray-entrypoint reality-password <absolute path>` prints it on stdout,
plus a newline and nothing else. It is the value `xray x25519 -i <key>` prints
as `Password (PublicKey)`. Unlike that command, it reads the key from a file,
so the key never shows in `/proc/<pid>/cmdline` or in the host's `ps`.

```sh
docker run --rm -v ./secrets/reality_key:/run/secrets/reality_key:ro \
  ghcr.io/morzecrew/xray:26.12.22 reality-password /run/secrets/reality_key
```

The file is decoded with the call Xray makes for `privateKey`, so any file the
server accepts gives the password its clients need. That decoding accepts 43
random characters whose last one has spare bits set, as a password generator
writes them, and skips line breaks. Anything else exits 78, naming the path:
a file that fails the `$file` checks, padding, the standard alphabet's `+` or
`/`, or a length other than 32 bytes, hex included.

Both commands take only an absolute path. Neither a seed nor a key can start
with `/`, so the secret pasted in place of its path, as `xray x25519 -i` takes
it, exits 2 with a usage line, and the argument is not repeated.

## Key exchange

What each protocol does for its session keys at Xray 26.12.22
([Spec 0008](../../.telltale/specs/0008-proxy-key-exchanges-are-stated-and-three-are-tested/design.md)), in the root README's
words. Key exchange is not authentication: a hybrid exchange under a classical
certificate or key leaves the peer's identity classical.

- **VLESS Encryption** (`mlkem768x25519plus`) is off unless `decryption` and
  `encryption` are set. Once on, it has no classical mode: every full handshake
  runs an ephemeral ML-KEM-768 and an ephemeral X25519. A client with `0rtt`
  reuses its last full handshake's key until the server's ticket expires, which
  the server draws from 50 to 100 % of its lifetime (`600s` here), so forward
  secrecy holds per ticket, not per connection. The server key authenticates:
  an X25519 key is classical, an ML-KEM-768 key is post-quantum, and the pair
  [from one seed](#vless-encryption-from-one-seed) is ML-KEM-768.
- **TLS and QUIC inbounds** (raw, XHTTP, WebSocket, gRPC and HTTPUpgrade with
  TLS, so Trojan and VLESS over them too, Hysteria2 and HTTP/3) offer
  X25519MLKEM768, SecP256r1MLKEM768 and SecP384r1MLKEM1024, and still accept
  a classical client. `"curvePreferences": ["X25519MLKEM768"]` in
  `tlsSettings` requires it, and then refuses X25519-only and P-256-only
  clients. The smoke test runs `xray tls ping` against a TLS inbound.
- **TLS clients** send the hello their `fingerprint` names. Unset, `chrome`,
  `firefox` and `safari` share X25519MLKEM768; `ios`, `edge` and `android`
  offer no hybrid group. `curvePreferences` reaches a client only with
  `"fingerprint": "unsafe"`, Go's own hello. A gateway's `viaFingerprint`
  takes any of these.
- **REALITY** uses the group the target chose for the client's hello, so its
  session is hybrid only through a target that negotiates X25519MLKEM768.
  `xray tls ping <target>` prints the group a Chrome hello gets from a target,
  the one a REALITY session through it will use. The server authenticates only
  a hello that shares X25519MLKEM768: `ios`, `edge` and `android` cannot
  connect, and neither can mihomo without `support-x25519mlkem768: true`.
  REALITY's own authentication is X25519 against the server's key, which is
  classical. `mldsa65Seed` on the server and `mldsa65Verify` on the client add
  an ML-DSA-65 signature: post-quantum authentication, with no change to the
  key exchange.
- **No key exchange (pre-shared key)**: Shadowsocks 2022 derives its session
  keys from the pre-shared key and VMess from the user id, so neither has
  forward secrecy. Trojan has no cryptography of its own, and takes the TLS or
  REALITY under it.
- **Classical**: WireGuard, Noise IK with X25519, whose optional
  `preSharedKey` is mixed in but is not a key exchange, and ECH keys from
  `xray tls ech`, which are DHKEM(X25519).

## Healthcheck

`xray-entrypoint healthcheck` sends one `GET XRAY_HEALTHCHECK_URL` through
`XRAY_HEALTHCHECK_PROXY`. It exits 0 on a 2xx within `XRAY_HEALTHCHECK_TIMEOUT`
and 1 otherwise, and prints the status or the error on stderr.

The proxy is an inbound your config declares on `127.0.0.1`, such as an `http`
inbound on `127.0.0.1:10809`. The probe then takes the same routing and
outbounds as client traffic, and nothing outside the container can use the
inbound. `http`, `https`, `socks5` and `socks5h` proxy URLs work.

- A redirect counts as a failure and is not followed. A captive portal or a
  block page answers with one more often than not.
- `XRAY_HEALTHCHECK_EXPECT` also checks where traffic leaves from. Point
  `XRAY_HEALTHCHECK_URL` at an IP-echo endpoint and set the expression to the
  exit IP you chose. A 2xx then passes only if the first 64 KiB of the body
  match it, and a mismatch prints the first 128 bytes of the body, which is the
  exit IP now in use:

  ```yaml
  XRAY_HEALTHCHECK_URL: https://api.ipify.org
  XRAY_HEALTHCHECK_EXPECT: '^203\.0\.113\.7\s*$'
  ```

  Anchor it: unanchored, `203\.0\.113\.7` also matches `203.0.113.71`. This
  fits a static exit IP. A rotating pool needs an ASN or country check, which
  the image does not make.
- With `XRAY_HEALTHCHECK_PROXY` unset, the check passes if Xray runs (as PID 1,
  or under the entrypoint with a subscription or a gateway) and the runtime config exists.
  A gateway's [`gateway-status`](#the-agent) also says its agent's rounds run.
  It says on stderr that egress was not probed.
- The image bakes no `HEALTHCHECK`, because the probe needs an inbound only
  your config can declare. Add the `healthcheck:` block shown under
  [Usage](#usage).

## Fetch

`xray-entrypoint fetch` makes one request through a proxy and reports how
much of the body came and how long it took. It is for a probe that measures
the tunnel itself, such as a freeze check or a speed test. The binary is
static, so a probe in another image with a shell can run it from a read-only
mount of this one.

```sh
xray-entrypoint fetch -proxy http://127.0.0.1:10809 [-read-timeout 10s] [-timeout 1m] [-upload <bytes> | -again] <url>
```

- **`-proxy`** is required: an `http`, `https`, `socks5` or `socks5h` URL.
  Without a proxy, the request would leave through the machine's own network,
  which is what such a probe must never measure.
- **The URL** is `http` or `https`. An `https` URL goes through the proxy by
  CONNECT, and its certificate is checked against the image's CA bundle. An
  `http` URL is sent to the proxy as is.
- **`-read-timeout`**: when nothing moves in either direction for this long,
  the request ends.
- **`-timeout`** caps the whole request.
- **`-upload N`** sends N zero bytes as a POST body instead of a GET. 0, the
  default, sends a GET.
- **`-again`**: after a whole body, the same GET is sent again on the
  connection the first request left open. Its time is printed as a third
  figure, `<bytes> <milliseconds> <again milliseconds>`. That time is one
  round trip through the proxy without a handshake, which is what a client
  that keeps its connections open waits for. The third figure is left off,
  with a note on stderr, when that request fails or needs a new connection.
  The exit code is still the first request's. `-again` can't be combined with
  `-upload`.

Redirects are not followed, and no compression is asked for, so the bytes
counted are the bytes sent. Whatever the outcome, `<bytes> <milliseconds>` is
printed on stdout: the bytes of the body received, and the time since the
request began. What ended the request goes to stderr. The exit code says how
it ended:

| Exit | |
|---|---|
| 0 | complete: a 2xx whose body arrived whole |
| 1 | nothing: no byte of a body, from no connection, a certificate that fails, a status other than 2xx, or no answer within `-read-timeout` |
| 2 | usage |
| 3 | cut short: some bytes, then the connection closed early, nothing came for `-read-timeout`, or `-timeout` was reached |

```sh
if out=$(/opt/xray/xray-entrypoint fetch -proxy http://reality:10809 "$url"); then
	bytes=${out% *} ms=${out#* }
fi
```

## Dial

`xray-entrypoint dial` times a plain TCP connect to a host and port: the
handshake alone, closed as soon as it completes, with nothing sent. It is
for a probe that measures its own hop to an entry machine, a server's or a
relay's address and port, rather than deriving it from a request through the
tunnel. As with `fetch`, the binary is static, so such a probe can run it
from a read-only mount of this image, at `/opt/xray` below.

```sh
xray-entrypoint dial [-timeout 3s] [-tries 3] <host>:<port>
```

- **The target** is a DNS name, an IPv4 address or an IPv6 address in
  brackets, `[2001:db8::1]:443`, its zone kept, `[fe80::1%eth0]:443`. A name
  is resolved once, before any connect, and the lookup is not counted. Its
  addresses are taken in Go's order (RFC 6724, a family with no route last),
  and the first that takes a connect is where each later try starts.
- **`-tries`** connects are made one after another, with no pause between
  them. The fastest is printed.
- **`-timeout`** caps each connect, and the lookup.

It connects directly, never through a proxy: `HTTP_PROXY`, `HTTPS_PROXY`
and `ALL_PROXY` are not read. On stdout it prints the milliseconds of the
fastest connect, a whole number. When none succeeds, it exits 1 and says why
on stderr, such as `dial: 192.0.2.1:443: no answer within 3s, 3 tries`. 2 is
a usage error.

```sh
ms=$(/opt/xray/xray-entrypoint dial "$host:$port") || ms=
```

## Links

`xray-entrypoint links` prints what Xray's observatory reports of each
outbound it probes, read from Xray's metrics listener at
`XRAY_METRICS_URL`. The config needs `"metrics": {"tag": "metrics",
"listen": "127.0.0.1:7893"}` and an `observatory` or `burstObservatory`.

```text
LINK                   STATE  PROBE
dotdash-relay-1-hy2    up     142 ms  fastest
dotdash-relay-1        up     155 ms
dotdash-relay-1-xhttp  down   -
```

- **Order.** Live outbounds first, fastest first, then the rest by name.
- **`fastest`** marks a live outbound with the least delay: what a
  `leastPing` balancer over all of them picks for a new connection, unless
  another ties with it, when the balancer may take that one.
- **`PROBE`** is a probe's time: one request through the outbound, its
  connection included, so more than a round trip. An `observatory` gives
  its last probe. A `burstObservatory` gives the average of the samples it
  keeps (`sampling`), and counts the outbound up while any of them got
  through; with `sampling: 1` that is the last probe.
- **A down outbound's reason** is shown from an `observatory`. A
  `burstObservatory` keeps none.
- **The listener is read-only**, but it also serves Go's `/debug/pprof`, so
  keep it on loopback or a private network.

It exits 1 and says why when `XRAY_METRICS_URL` is unset, the listener does
not answer, or nothing has been probed yet, as in the first minute.

## Location

`xray-entrypoint location` reports where traffic through a proxy exits,
for IPv4 and IPv6 apart, the host's timezone and locale, and whether the
host's timezone keeps the same clock as each exit's. It changes nothing:
it suggests the command that would set the timezone and runs none.

```text
IPv4 exit        203.0.113.42, XX (Region, City), Europe/Berlin (estimated)
IPv6 exit        not observed: api6.ipify.org through socks5h://127.0.0.1:7891: no answer within 10s
Host timezone    Europe/Riga
                 different from the IPv4 exit's: +02:00 here, +01:00 there
Locale           C.UTF-8 (system default)
To match         sudo timedatectl set-timezone Europe/Berlin
Changed          nothing
```

- **The lookups** go through `XRAY_EXIT_PROXY`, an `http`, `socks5` or
  `socks5h` inbound of this Xray, and never directly: it is required, and
  a lookup that fails is reported as `not observed` with its reason, not
  tried another way. `XRAY_EXIT_URL` and `XRAY_EXIT_URL6` answer the
  exit's address as text, which must be of their family;
  `XRAY_EXIT_INFO_URL` is asked `<url>/<address>/json` for `country`,
  `region`, `city` and `timezone`. Each is `https` or `none`, which skips
  it; each answer is at most 64 KiB, within 10 seconds, and a redirect is
  not followed.
- **The exit's place is estimated**: it is the lookup service's view of the
  address.
- **The host's timezone** on Windows is the one its clock keeps, named by
  its IANA name through Windows' ICU (Windows 10 1903 and later), else
  unnamed and still compared. Elsewhere it is `/etc/localtime`'s rules, under
  `XRAY_HOST_ROOT`. Its name is the link's target under `zoneinfo/`, or, for
  a plain file, the file under `/usr/share/zoneinfo` with the same bytes;
  without either, it is unnamed and still compared. A link that names a zone
  but leads out of reach, as NixOS's into `/nix/store` from a container,
  takes that zone's rules from the image's tzdata. In a container, mount
  the host's `/etc` and `/usr/share` read-only under one directory, such as
  `/host`, and set `XRAY_HOST_ROOT` to it.
- **The locale** is reported, not compared. On Linux it is `LANG` from
  `/etc/locale.conf` or `/etc/default/locale`, the system's default. On a
  Mac it is the console user's `AppleLocale` and `AppleLanguages`, read as
  that user, which needs root. On Windows it is the system's default locale.
- **The comparison**, per exit with a timezone: `same clock` when both zones
  give the same UTC offset at every hour of the next 365 days, which holds
  for aliases, `same now` when they agree only now, `different` otherwise.
  `Exits: mixed` says the IPv4 and IPv6 exits' zones keep different clocks.
- **To match** names the IPv4 exit's zone, else the IPv6 one's, in
  `timedatectl` on Linux, `systemsetup` on a Mac and `Set-TimeZone` on
  Windows, unless the host keeps its clock already. On Windows it is left
  out when ICU names no Windows zone for it.

`--json` prints the same as one object:

```json
{
  "location": 1,
  "ipv4": {"address": "203.0.113.42", "country": "XX", "region": "Region", "city": "City",
           "timezone": "Europe/Berlin", "estimated": true, "clock": "different", "offset": "+01:00"},
  "ipv6": {"error": "api6.ipify.org through socks5h://127.0.0.1:7891: no answer within 10s", "clock": "unknown"},
  "mixed": false,
  "host": {"timezone": "Europe/Riga", "offset": "+02:00", "locale": "C.UTF-8", "locale_of": "system"},
  "suggest": "sudo timedatectl set-timezone Europe/Berlin",
  "changed": "nothing"
}
```

An exit also has `skipped` for a `none` URL and `details_error` when its
address came but its details did not; the host, `timezone_error`,
`languages` on a Mac (`locale_of` is then `console user`) and
`locale_error`. Empty fields are left out.

It exits 0 whenever it reported, unknown parts included, and 1, saying why,
when `XRAY_EXIT_PROXY` is not a proxy URL or a lookup URL is neither
`https` nor `none`.

## Proxy settings

`xray-entrypoint proxy-config print [address]` prints what a device needs to
use a proxy port of this Xray: a SOCKS5 and an HTTP proxy URL, for
`XRAY_PROXY_PORT` on `XRAY_PROXY_LISTEN`. On `127.0.0.1` the port is for this
machine alone and asks for nothing. Otherwise each URL carries
`XRAY_PROXY_USER` and the password in `XRAY_PROXY_PASSWORD_FILE`, so the
output is as secret as the password; on `0.0.0.0` the host is `address`, or
a placeholder without it. It is the client's own `tasks/proxy-config.sh`, for
a native service on Windows, where no shell runs it. It exits 2 on other
arguments, and 1 when a setting is unset or the password cannot be read.

## On a Mac

The index holds a `darwin/arm64` manifest beside `linux/amd64` and
`linux/arm64`, for a service that runs Xray natively on macOS: a TUN in
Docker Desktop's VM routes the VM, not the Mac. Docker on a Mac still pulls
`linux/arm64` from the same index. The darwin manifest holds the image's
files at the same paths and nothing else, for the service to unpack and run
as root:

| Path | |
|---|---|
| `/usr/local/bin/xray` | the same Xray, patches and flags, built for darwin/arm64 |
| `/usr/local/bin/xray-entrypoint` | the entrypoint, built for darwin/arm64 |
| `/usr/local/share/xray/` | upstream's `geoip.dat` and `geosite.dat`, as in the Linux image |

It sets no user, environment or entrypoint: the service sets its own. Its
provenance and SBOM are attached as for the Linux images.

The manifest and its entry in the index both carry the annotation
`dev.morzer.payload: native`, so a service manager such as morzer's `launchd`
runtime can tell it from a container image
([morzer's contract](https://morzecrew.github.io/morzer/authoring/native-payloads/)).
The Linux entries carry neither, and Docker ignores it.

- **Unpacked anywhere.** The entrypoint runs the `xray` beside it, and Xray
  reads its geodata from `../share/xray` beside that: the entrypoint sets
  `XRAY_LOCATION_ASSET` there, or, with [`XRAY_GEOIP` or
  `XRAY_GEOSITE`](#geodata-from-a-url), links the file neither pins from
  there.
- **The directories.** `/run` does not exist on macOS: set
  `XRAY_RUNTIME_DIR`, such as `/var/run/xray`, and `XRAY_SOURCE_DIR`.
- **The TUN** is Xray's own: a `utunN` name, `169.254.10.2` to its peer
  `169.254.10.1` by default, `autoSystemRoutingTable` for the routes, and
  `autoOutboundsInterface` keeping Xray's own connections off the TUN. It
  needs root. Whenever Xray exits, macOS removes the utun and its routes.
- **After a sleep** of 30 seconds or more, with a
  [subscription](#a-subscriptions-outbounds), the entrypoint restarts Xray,
  once the Mac has a default route again. Xray's timers stand still while the
  Mac sleeps, and its servers and the routers between drop its connections:
  left running, it would send down dead ones for up to a minute. The
  restart also probes every link at once, and a subscription whose interval
  passed in the sleep is fetched. Apps' own connections through Xray are cut.
  A clock set forward by as much reads as a sleep.

  ```text
  xray-entrypoint: the Mac slept for 14m3s: restarting Xray, whose connections died meanwhile
  ```

### The system resolver

Xray's `autoSystemDnsToGateway` exists on Linux and FreeBSD only. On a Mac,
`XRAY_TUN_SYSTEM_DNS=1` does the same: while Xray runs, the system resolver
is the tun inbound's gateway, `169.254.10.1`, or the first IPv4 prefix in its
`gateway`. That address is the utun's peer, so the queries enter the TUN,
and a rule has to send them to a `dns` outbound, as on Linux:

```json
{"inboundTag": ["tun"], "port": 53, "outboundTag": "dns"}
```

Xray's own `dns` then needs servers given by address. With none, or with
`localhost`, Xray would ask the system resolver, which is now Xray.

Before it starts Xray, the entrypoint starts `scutil` and writes a temporary
entry through its stdin: `State:/Network/Service/<random id>/DNS`, with
`ServerAddresses`, `SupplementalMatchDomains` holding the empty domain,
which matches every name, and `SearchOrder` 1. configd orders that resolver
before the network's, and before another that matches every name too, such
as a mesh VPN's (its order is in the hundred thousands), and `scutil --dns`
lists it first. No IPv4 entry goes with it, so the primary
service and the default route stay as they are. configd removes a temporary
entry when the session that added it ends, and the one open end of `scutil`'s
stdin is passed to Xray across the exec: the session ends when Xray exits,
by a `kill -9` too, and the network's resolver is back.

- **Some domains to their own resolver** with `XRAY_TUN_SYSTEM_DNS_SPLIT`:
  `<domain>=<address>` pairs, by spaces or commas, such as
  `ts.net=100.100.100.100` for a mesh VPN's names. Each is one more
  temporary entry in the same session, matching its domain alone and kept
  out of the search list, so names under it go to that address however the
  orders compare, and it goes when Xray does. A domain is letters, digits and
  hyphens in labels of 1 to 63; an IPv6 address takes no zone. The address must be reachable around the TUN, as the mesh VPN's
  own interface makes its resolver.
- **Refused at start (78)** when not root, when the config has no tun
  inbound or more than one, when `XRAY_TUN_SYSTEM_DNS_SPLIT` is not pairs, or
  when the entry is not the first resolver within 5 seconds.
- **A variable, not the config,** because the same config serves the Linux
  image, where `autoSystemDnsToGateway` makes Xray refuse to start in a
  container without systemd-resolved, and whether the Mac's resolver
  changes is the service's call. On Linux it is an unknown name, with a
  warning.

## On Windows

The index holds a `windows/amd64` manifest too, for a Windows service that
runs Xray natively, such as morzer's `scm` runtime. It is marked a native
payload as the darwin one is, and its files are at its root, where a service
unpacks them:

| Path | |
|---|---|
| `/xray.exe` | the same Xray, patches and flags, built for windows/amd64 |
| `/xray-entrypoint.exe` | the entrypoint, built for windows/amd64 |
| `/killswitch.exe` | [the kill switch](#the-kill-switch), for a PC whose connections go through Xray's TUN |
| `/wintun.dll` | [Wintun](https://www.wintun.net/)'s amd64 DLL, which Xray's tun inbound loads from beside itself |
| `/wintun-LICENSE.txt` | Wintun's licence |
| `/geoip.dat`, `/geosite.dat` | upstream's geodata, as in the Linux image |

It sets no user, environment or entrypoint: the service sets its own. Its
provenance and SBOM are attached as for the Linux images.

- **Wintun** is the prebuilt, WireGuard-signed DLL from the official release,
  unmodified, as its licence allows it to be shipped: beside software that
  uses it through its API alone, as Xray does, with the licence beside it.
  The tun inbound itself needs Administrator rights.
- **Unpacked anywhere.** The entrypoint runs the `xray.exe` beside it, and
  Xray reads its geodata from beside itself. With [`XRAY_GEOIP` or
  `XRAY_GEOSITE`](#geodata-from-a-url), the files are copied, not linked:
  a symlink needs a privilege a service's account lacks.
- **Xray is a child.** Windows has no exec, so the entrypoint starts Xray
  in a process group of its own and waits on it. Stopped, it sends Xray
  Ctrl+Break, which Xray takes as an interrupt, and kills it 10 seconds
  later if it is still there; so does a restart on a new subscription. With
  `XRAY_KILLSWITCH`, it asks [the kill switch](#the-kill-switch) to hold guests
  before it does.
  The service's own Ctrl+Break reaches the entrypoint, which then stops Xray
  the same way.
- **The healthcheck** asks Windows whether `xray.exe` from beside the
  entrypoint runs, as it reads `/proc` on Linux.
- **The directories.** Set `XRAY_SOURCE_DIR`, and `XRAY_RUNTIME_DIR` to a
  directory the service's account may write.

### The kill switch

When Xray stops, its TUN, routes and DNS go with it, and the PC's own default
route would carry everything around it. `killswitch.exe` puts filters in the
Windows Filtering Platform that let nothing leave so. They stay whatever
becomes of Xray, of `killswitch.exe` and of the PC's power, until something
takes them out.

| Command | |
|---|---|
| `killswitch.exe run` | puts the filters in and holds, for a service to run as LocalSystem, restarted whenever it ends. Stopping it leaves them in |
| `killswitch.exe off` | takes them out, until `run` next starts |

| Variable | |
|---|---|
| `KILLSWITCH` | `off`: `run` takes the filters out, and holds |
| `BYPASS` | what goes around the TUN, one entry a line, `#` starting a comment: `tailscale`, for Tailscale's own `tailscaled.exe` and whatever goes to the tailnet (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`), or `app:<full path of an .exe>`. With a wrong entry, a program that is not there among them, nothing does |
| `KILLSWITCH_LISTEN` | an address, such as `127.0.0.1:7895`, that `run` answers HTTP on once the filters are in: `200` while they are, or are to be out, else `503` and why, a wrong entry in `BYPASS` included. `POST /hold` there holds guests until another Xray has the TUN |

**What they let through**, in either direction:

- whatever the `xray.exe` beside `killswitch.exe` sends or takes;
- loopback, and Xray's TUN, which must be named `dotdash`;
- DHCP, a virtual machine's question to this PC included, DHCPv6 and neighbour
  discovery;
- the local network: `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`,
  link-local, multicast and broadcast. DNS, port 53, to a resolver there is
  dropped, as to any other, but for a mesh VPN's `100.100.100.100`;
- what `BYPASS` names, but for its DNS.

They only ever take away: what Windows Firewall blocks stays blocked.

**How they are held:**

- Each rule is two filters. The persistent one holds from when Windows'
  filter engine starts, and the boot-time one from when its TCP/IP driver
  does, before any service, until then. Windows swaps the two at once.
- Every change is one transaction, all of it or none: a restart, another
  payload with another `xray.exe`, another `BYPASS`, or the TUN coming and
  going. So `run` may be killed at any moment.
- The TUN is let through by its adapter's LUID and its addresses together, as
  Windows may give a LUID away once its adapter is gone. The adapter is
  found by the GUID Xray gives it, and with the adapter gone, so is the rule.
- A connection open before them is checked again at its next packet, and
  ends there.
- When the filters can't be put in, `run` says why, exits with 1 and answers
  nothing on `KILLSWITCH_LISTEN`; the filters there were stay.

**What this PC shares its connection with**, its guests, goes through the TUN
while Xray runs, by IPv4 alone, and nowhere while it doesn't: WSL2 in its default
network mode, and a virtual machine on the Default Switch, a NAT or an internal
switch.

- Windows' NATs pass none of the layers that know a program, an address or a
  port. So guests' IP frames are dropped where they come in, by standing filters
  like the rest: on every adapter with a MAC address of Hyper-V's range,
  `00-15-5D`, and on a hotspot's, with the address `192.168.137.1`.
- One permit above them lets in guests' IPv4 on the virtual switches' adapters
  that are their gateway, while the TUN has the default route. It belongs to
  `killswitch.exe`'s own session, so it goes when `run` ends, however it does,
  and no boot starts with it.
- It goes before the TUN does. Killed or crashed, Xray is seen ending by its
  threads, the last of which closes what it held; from then until the filter
  engine has taken the permit out, some ms, two routes send what has none of its
  own nowhere. The entrypoint, before it stops Xray, asks by `POST /hold` on
  `KILLSWITCH_LISTEN`, which `XRAY_KILLSWITCH` names to it, and waits for the
  answer.
- In 260 kills and crashes of Xray on a Windows 11 virtual machine, 100 of them
  with every processor busy, with a guest sending 5000 datagrams a second, WSL2
  in 230 and a machine on the Default Switch in 30, none left by the PC's own
  network: 0 ms, where the smoke test fails above 10. With
  `killswitch.exe` killed in the same instant as Xray, Windows alone takes the
  permit out: in 1 of 25 such kills guests' traffic left, for 80 ms.
- While it is in, no filter tells where a guest's frame goes: Windows' routes do.
  What guests send to this PC's own networks leaves by them, their DNS to a
  resolver there included, and so does what they send wherever else a route
  nearer than the TUN's leads. A program's DNS and traffic of that kind is
  dropped.

**Held with Xray up too:**

- WSL2 in its `mirrored` mode: for up to half a second after a TUN starts,
  Windows sends what the guest sent into it by the PC's own network;
- a hotspot's devices: while Windows shares the PC's connection it sends Xray's
  own into the TUN, and nothing gets out at all, this PC's traffic included;
- what Windows routes with no NAT;
- a Windows container in process isolation, but to the local network: Windows
  takes its programs for this PC's, and they are not on the TUN's address.

WSL2 with this in `%UserProfile%\.wslconfig` is no guest, as its connections are
a Windows program's: it goes through the TUN and is held as any program is.

```ini
[wsl2]
networkingMode=virtioproxy
```

**What they can't hold** goes past Windows' own network stack, or by an adapter
they can't tell: a virtual machine on an external virtual switch, or on another
whose adapter was given a MAC address by hand, a hotspot turned on while `run`
is stopped, and a program with a driver of its own that writes frames to the
adapter.

**The way out with no `killswitch.exe`.** The filters outlive the payload.
In PowerShell as an administrator, with no network, the lines below take them
out. Should nothing get out still, restart Windows: `killswitch.exe` may have
died in the few ms its two routes to nowhere stand, and they go with a restart.

```powershell
Add-Type -Namespace Wfp -Name Api -MemberDefinition @'
[DllImport("fwpuclnt.dll")] public static extern uint FwpmEngineOpen0(IntPtr s, uint a, IntPtr i, IntPtr n, out IntPtr e);
[DllImport("fwpuclnt.dll")] public static extern uint FwpmFilterDeleteByKey0(IntPtr e, ref Guid k);
[DllImport("fwpuclnt.dll")] public static extern uint FwpmSubLayerDeleteByKey0(IntPtr e, ref Guid k);
[DllImport("fwpuclnt.dll")] public static extern uint FwpmProviderDeleteByKey0(IntPtr e, ref Guid k);
'@
$e = [IntPtr]::Zero
$null = [Wfp.Api]::FwpmEngineOpen0(0, 10, 0, 0, [ref]$e)
function Get-Key($n) { [guid]('b4f12f2c-{0:x4}-4e77-a00b-bde370e4a4cb' -f $n) }
256..511 | ForEach-Object { $k = Get-Key $_; $null = [Wfp.Api]::FwpmFilterDeleteByKey0($e, [ref]$k) }
$k = Get-Key 1; $null = [Wfp.Api]::FwpmSubLayerDeleteByKey0($e, [ref]$k)
$k = Get-Key 0; '{0:x}' -f [Wfp.Api]::FwpmProviderDeleteByKey0($e, [ref]$k)   # 0, or 80320005 when none was there
```

To see what is in, `netsh wfp show state` writes a file, where each of these
filters is named `dotdash kill switch: ...`.

## Environment

| Variable | Default | |
|---|---|---|
| `XRAY_SOURCE_DIR` | `/etc/xray` | Where the config is read from. Every file must be `.json`. |
| `XRAY_RUNTIME_DIR` | `/run/xray` | Where the resolved config is written. Emptied on every start, so it may not be the source, hold it or sit inside it, through a symlink or otherwise. |
| `XRAY_HEALTHCHECK_URL` | `https://www.gstatic.com/generate_204` | What the probe requests. `http` or `https`. |
| `XRAY_HEALTHCHECK_PROXY` | unset | The loopback inbound the probe goes through. Unset means liveness only. |
| `XRAY_HEALTHCHECK_TIMEOUT` | `10s` | A Go duration. Reading the body counts against it. |
| `XRAY_HEALTHCHECK_EXPECT` | unset | A regular expression in [Go's RE2 syntax](https://github.com/google/re2/wiki/Syntax) the response body must match. Unset means any 2xx passes and the body is not read. Ignored, with a warning at start, while `XRAY_HEALTHCHECK_PROXY` is unset. |
| `XRAY_UPSTREAM_ALIASES` | unset | `<word>=<url>` pairs, separated by spaces, that an [upstreams](#any-number-of-upstreams-from-one-list) line may name by its word. No login. |
| `XRAY_UPSTREAM_PIN` | unset | Names of upstreams lines, separated by commas, each moved to the front of its groups. |
| `XRAY_SUBSCRIPTION_INTERVAL` | `1h` | How often a [subscription](#a-subscriptions-outbounds) is fetched again. A Go duration, 1s or more. |
| `XRAY_SUBSCRIPTION_PROXY` | unset | A `socks5://`, `socks5h://` or `http://` inbound of this Xray a subscription, and pinned geodata, is fetched through, directly when that gets no body (a subscription refused for what it holds is not fetched again directly). No login. Unset means directly. |
| `XRAY_SUBSCRIPTION_PIN` | unset | Pins as `subscription-pin` prints them, separated by spaces, commas or newlines: a [subscription](#a-signed-subscription) is taken only signed by one of their keys. Unset means none is checked. |
| `XRAY_SUBSCRIPTION_MARK` | unset | A firewall mark, from 1 to 2147483647, decimal (a leading 0 is not octal) or `0x` hex, that every socket a [subscription](#a-subscriptions-outbounds)'s outbounds open carries. Unset means none is set. |
| `XRAY_SUBSCRIPTION_CACHE` | unset | A writable directory, outside `XRAY_SOURCE_DIR` and `XRAY_RUNTIME_DIR`, where each subscription's last accepted outbounds are kept, for a start while its URL is unreachable, such as `/var/lib/xray` with a volume on it: the image's is empty and 65532's, so a new volume there is writable. Made on the first write when missing. Unset means none. |
| `XRAY_GEOIP` | unset | `<url> <sha256>`: a [`geoip.dat`](#geodata-from-a-url) fetched in place of the image's. |
| `XRAY_GEOSITE` | unset | `<url> <sha256>`: a [`geosite.dat`](#geodata-from-a-url) fetched in place of the image's. |
| `XRAY_GATEWAY_INTERVAL` | `1m` | How often a [gateway's agent](#the-agent) fetches its groups' lists. A Go duration, 1s or more. |
| `XRAY_GATEWAY_STATUS` | `/run/gateway/status.json` | Where the agent writes its status, in a directory 65532 can write: the image's, or a tmpfs on it. |
| `XRAY_METRICS_URL` | unset | Xray's [metrics](#links) listener, such as `http://127.0.0.1:7893`, that `links` reads, and with a subscription the [early fetch](#a-subscriptions-outbounds). Unset means no early fetch. |
| `XRAY_KILLSWITCH` | unset | On Windows, the address [the kill switch](#the-kill-switch) listens on (`KILLSWITCH_LISTEN`), asked to hold this PC's guests before Xray is stopped. Unset means it is not asked. |
| `XRAY_EXIT_PROXY` | unset | The inbound [`location`](#location)'s lookups go through, such as `socks5h://127.0.0.1:7891`. Required by `location`. |
| `XRAY_EXIT_URL` | `https://api.ipify.org` | What `location` asks for the IPv4 exit's address, or `none`. |
| `XRAY_EXIT_URL6` | `https://api6.ipify.org` | What `location` asks for the IPv6 exit's address, or `none`. |
| `XRAY_EXIT_INFO_URL` | `https://ipinfo.io` | What `location` asks, as `<url>/<address>/json`, for an exit's place and timezone, or `none`. |
| `XRAY_HOST_ROOT` | `/` | Where the host's `/etc` and `/usr/share` are, for `location`'s timezone and locale: `/host` with them mounted at `/host/etc` and `/host/usr/share`. Not read on Windows. |
| `XRAY_PROXY_LISTEN` | unset | The address a proxy port listens on, for [`proxy-config`](#proxy-settings). Required by it. |
| `XRAY_PROXY_PORT` | unset | That port. Required by `proxy-config`. |
| `XRAY_PROXY_USER` | unset | Its login's user. Required by `proxy-config`. |
| `XRAY_PROXY_PASSWORD_FILE` | unset | The file holding that login's password, read by `proxy-config` when the port is not on `127.0.0.1`. |
| `XRAY_GEODATA_DIR` | unset | A writable directory, outside `XRAY_SOURCE_DIR` and `XRAY_RUNTIME_DIR`, where fetched geodata is kept, such as `/var/lib/xray/geodata` with a volume on `/var/lib/xray`. Needed by `XRAY_GEOIP` and `XRAY_GEOSITE`. |
| `XRAY_TUN_SYSTEM_DNS` | unset | macOS only: `1` makes the tun inbound's gateway the [system resolver](#the-system-resolver) while Xray runs. |
| `XRAY_TUN_SYSTEM_DNS_SPLIT` | unset | macOS only, with `XRAY_TUN_SYSTEM_DNS`: `<domain>=<address>` pairs whose names go to that address instead, such as `ts.net=100.100.100.100`. |

A value set to the empty string takes the default. A bad URL, timeout or
expression refuses at start (78), so it is found at deployment rather than as
an unhealthy container later.

The prefix is `XRAY`. Xray's own names (`XRAY_LOCATION_ASSET`,
`XRAY_BUF_READV`, `XRAY_JSON_STRICT` and the rest from `common/platform`) reach
Xray untouched. The image has **no passthrough channel**: Xray's settings live
in its config. A `XRAY_CONF__*` variable is reported at start, not applied. Any
other `XRAY_*` name neither the image nor Xray reads draws a warning.

### Startup summary

Printed on stderr before Xray starts. It shows the paths a value came from,
never the value:

```text
[envconf] xray: effective configuration
[envconf]   source=env-or-default XRAY_SOURCE_DIR = /etc/xray
[envconf]   source=env-or-default XRAY_RUNTIME_DIR = /run/xray
[envconf]   source=env-or-default XRAY_HEALTHCHECK_URL = https://www.gstatic.com/generate_204
[envconf]   source=env-or-default XRAY_HEALTHCHECK_PROXY = http://127.0.0.1:10809
[envconf]   source=env-or-default XRAY_HEALTHCHECK_TIMEOUT = 10s
[envconf]   source=env-or-default XRAY_HEALTHCHECK_EXPECT = (unset: any 2xx passes)
[envconf]   source=image          xray = Xray 26.10.31 (Xray, Penetrates Everything.) Custom (go1.27.3 linux/amd64)
[envconf]   source=config         /etc/xray/10-xray.json
[envconf]   source=file           inbounds[0].settings.clients[0].id <- /run/secrets/vless_uuid   (/etc/xray/10-xray.json)
[envconf]   source=file           inbounds[0].settings.decryption <- $vlessDecryption /run/secrets/vless_seed   (/etc/xray/10-xray.json)
[envconf]   source=file           inbounds[1].settings.clients <- $vlessClients /run/secrets/vless_clients (2 clients)   (/etc/xray/10-xray.json)
[envconf]   source=file           outbounds[1].settings <- $proxy /run/secrets/upstream proxy.example:1080   (/etc/xray/10-xray.json)
[envconf] precedence: image default < environment
```

A password in a URL, and every value in its query, is shown as `xxxxx`, here
and in the healthcheck's output.

## Other commands

Any first argument other than `run`, `healthcheck`, `fetch`, `dial`,
`vless-encryption`, `reality-password`, `relay-id`, `hysteria2-pin`,
`hysteria2-auth`, `gateway-status`, `links`, `location` or `proxy-config` goes straight to `xray`, so
upstream's tools work:

```sh
docker run --rm ghcr.io/morzecrew/xray:26.12.22 uuid
docker run --rm ghcr.io/morzecrew/xray:26.12.22 vlessenc
docker run --rm ghcr.io/morzecrew/xray:26.12.22 x25519
```

`run` with more arguments passes them to both `xray run -test` and `xray run`,
after `-confdir`.

## Patches

Applied in the order of their names to the release's source, with the modules
it uses vendored (`go mod vendor`) so a patch reaches them too, then built as
upstream builds its image (its `.github/docker/Dockerfile`: the same flags, on
`GO_VERSION`). Each is dropped once a release carries it.

| Patch | What |
| --- | --- |
| [`01-reality-rst.patch`](patches/01-reality-rst.patch) | REALITY passes its target's TCP reset on to the client, as the target sent it. In `github.com/xtls/reality`, as of the version 26.12.22 vendors. |
| [`02-freedom-dokodemo-rst.patch`](patches/02-freedom-dokodemo-rst.patch) | The same for a `dokodemo-door` handing TCP on through a `freedom` outbound, as a gate in front of REALITY does: a reset from the destination reaches the client as a reset. |
| [`03-unix-socket-stale.patch`](patches/03-unix-socket-stale.patch) | An inbound listening on a Unix socket takes over a socket file nothing listens on, one a killed Xray left, where the bind failed on it until the file was removed. A socket that still answers a connection stays, whoever holds it, and so does anything at the path that isn't a socket: the bind fails on them as before. The lock file (`<path>.lock`) now stays when Xray releases it, so every Xray locks the same inode and no two can hold the lock for one path. |
| [`04-hysteria-removed-user.patch`](patches/04-hysteria-removed-user.patch) | Removing a Hysteria2 user through the API closes the QUIC connections that logged in as it. Xray fails every request on one from then on but leaves it open, so the client kept using it and stayed shut out even once the user was added back. |
| [`05-darwin-user-timeout.patch`](patches/05-darwin-user-timeout.patch) | `tcpUserTimeout` works on macOS, where Xray ignored it: an outbound's TCP connection is given up once what it sent has gone unacknowledged that long, rounded up to a second, at the next retransmission after it, so up to about twice as late. |

## Versions

`XRAY_VERSION` in [`docker-bake.hcl`](../../docker-bake.hcl) is read from
GitHub releases rather than image tags, because upstream publishes its
prereleases as image tags of the same form. A new release is moved by hand,
and Renovate's pull request never merges on its own:

- `XRAY_COMMIT` moves with the version, in `docker-bake.hcl` and as the
  Dockerfile's default: `git ls-remote https://github.com/XTLS/Xray-core.git
  'refs/tags/v<version>*'`, the `^{}` line's commit for an annotated tag, else
  the tag's own. The build refuses a tag that no longer names it;
- each patch the release carries is dropped, and each other one must still
  apply, against the module version the release vendors.

The upstream image is pinned by digest, `XRAY_IMAGE_DIGEST`, because upstream
rebuilds a tag when a prerelease is promoted and on a manual dispatch, and each
build fetches its geodata from `latest`. The pin is what makes a rebuild here
ship the same `geoip.dat` and `geosite.dat`, which `geoip:private` routing
depends on. Renovate moves the version and not the digest, and
[`follow-digest.yaml`](../../.github/workflows/follow-digest.yaml) then pushes
the new version's digest onto its branch, in both `docker-bake.hcl` and the
`Dockerfile`. A digest is moved only with its version, and only while the
branch still has the old one, so a tag upstream rebuilds never moves the pin on
`main`, nor one already on the branch: the digest CI tested, or one pinned
there by hand, is the one that merges. Until the digest follows, the build
fails on the version upstream's binary names. If upstream has not published the image yet, the
workflow fails; rerun it once it has, or move the digest by hand:

```sh
docker buildx imagetools inspect ghcr.io/xtls/xray-core:<version> \
  --format '{{json .Manifest.Digest}}'
```

The distroless base is not pinned, so the weekly rebuild brings its CA bundle
and tzdata current.

`WINTUN_VERSION` and `WINTUN_SHA256` pin the zip
[wintun.net](https://www.wintun.net/) publishes the windows manifest's
`wintun.dll` in, by the sha256 it lists beside it. Renovate does not track
them; a new release is moved by hand, both values at once, in
`docker-bake.hcl` and as the Dockerfile's defaults.

## Layout

- `Dockerfile`: the upstream release pinned by digest, xray built from its
  tag's source with `patches/` in place of the release's own, the entrypoint
  build (its tests run there), and the distroless runtime, or for darwin or
  windows a stage from scratch with the same files, and Wintun's for
  windows. The build stages run on the builder and cross-compile.
- `patches/`: see [Patches](#patches).
- `entrypoint/`: `xray-entrypoint`, standard library only, and its tests,
  which cover every seed, client list, proxy and accounts refusal above, and each way
  a `fetch` can end, against a test server and proxy, and a `dial`, against a
  local listener, and check that every
  shape of a gateway's config keeps its three rules that fail closed, and
  that a canary's outbounds are its templates' and its ports the layout
  above. The resolver
  and its file checks, the summary and the healthcheck live in
  [`shared/go/envconf`](../../shared/go/envconf), with their tests, which
  mihomo uses too.
  `testdata/vlessenc.txt` is a key pair `xray vlessenc` printed on 26.10.31,
  which the derivation must reproduce. `testdata/relay-id.json` holds relay
  ids and list tokens a separate Python implementation computed: `relay-id`
  must reproduce them, and so must dotdash's server and manager, which test
  their own against a copy. `testdata/hysteria2.json` holds `$selfSigned`'s
  certificates, DER, key and pin, and Hysteria2 passwords, which another
  Python implementation computed from the spec it carries.
- `smoke.sh`: rootless Podman. Covers the references, the seeded key pair end
  to end, both client-side commands against upstream's own derivation, a socks
  and an http upstream with a password holding `:` and `@`, the healthcheck,
  `fetch` through the probe inbound and through a dead proxy, the refusals an
  operator is most likely to meet, and the absence of every secret from the
  output, an http and a socks inbound letting in each login of one
  `$accounts` list and refusing a client without one, and that Xray takes
  each shape of a gateway's config and every
  check of a canary's, and starts on a canary with no target; a Hysteria2
  client pinned to `hysteria2-pin`'s pin, with `hysteria2-auth`'s password,
  getting through to a `$selfSigned` certificate and `$hysteriaUsers`'s
  object form, while the device's UUID as its password, or the pin of the
  seed's certificate for another name, does not; then `smoke-gateway.sh`.
- `entrypoint/macos_darwin.go`: what the entrypoint does on a Mac, [On a
  Mac](#on-a-mac); `macos_other.go` holds its no-ops elsewhere.
- `entrypoint/windows.go`: what the entrypoint does on Windows, [On
  Windows](#on-windows); `posix.go` holds the same seams on Linux and macOS.
  `windows_test.go` runs only on Windows, as CI's job there does.
- `smoke-windows.ps1`: the windows manifest, unpacked, on Windows: its files,
  `wintun.dll`'s signature, Xray as the entrypoint's child, `generate_204`
  through a SOCKS inbound, and the healthcheck.
- `smoke-darwin.sh`: the darwin manifest, unpacked, as root on a disposable
  Mac, which CI's is. Xray's TUN up with its address and routes,
  `generate_204` answering 204 through it, `XRAY_TUN_SYSTEM_DNS`'s entry the
  first resolver and a lookup through it reaching the `dns` outbound,
  `XRAY_TUN_SYSTEM_DNS_SPLIT`'s resolver for its domain, then a `kill -9` of
  Xray, after which the utun, its routes and both entries are gone and the
  network's resolver answers again.
- `smoke-gateway.sh`: a gateway end to end, on loopback, with no image but
  this one: a relay in front of two stand-in server groups, each an Xray of
  this image letting the relay in by its derived id, with its own exit and,
  on the host, a Python stand-in for its internal endpoint. Each group's
  balancer is read to pick its leg. Devices of each group get in
  through the API by REALITY and Hysteria2 with no restart, reach their own
  group's exit and subscriptions, and are kept from the internal names; a
  device added gets in; an id two groups share is dropped from both; one
  removed while connected loses its open downloads, by both protocols, with no
  restart and nobody else's cut; a
  device gets in by Hysteria2 to an inbound of the relay's own certificate and
  key, pinned and by its derived password, and not by its UUID; a group
  whose server is down, also before the first round, or answers it has no
  list, gets nothing while the other is unaffected. Each refusal is checked
  to have reached the client, beside a request known to work. It needs the
  gateway's fixed ports, 10810, 10811 and 10900 up, free on loopback.
