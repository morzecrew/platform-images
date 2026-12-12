# Caddy images

Custom Caddy Docker images for the Morze platform. Based on official `caddy` with **Coraza WAF** and **OWASP Core Rule Set** (CRS).

## Contents

**Tag `2.11.7`** — Caddy built with [coraza-caddy](https://github.com/corazawaf/coraza-caddy), CRS rules under `/opt/coraza/`, and a small **platform Caddyfile** (`rootfs/Caddyfile`).

- **Runtime injection** — site fragments as `*.caddy` under **`CADDY_CONFIG_DIR`** (default **`/etc/caddy/config.d`**), plus optional **global options** fragments under **`CADDY_SERVERS_DIR`** (default **`/etc/caddy/servers.d`**) merged into the top-level `{ }` block (see below).
- **Named snippets** — bundled patterns under **`CADDY_BUILTIN_SNIPPETS_DIR`** (default **`/etc/caddy/snippets`**) are **`import`ed at top level** in the base Caddyfile, so from **`CADDY_CONFIG_DIR`** you can compose the app with e.g. `import spa` and `import security_headers`. Add your own **`(name) { }`** definitions as `*.caddy` under **`CADDY_SNIPPET_DEFS_DIR`** (default **`/etc/caddy/snippet_defs.d`**); see [Snippets](#snippets-composable-patterns).
- **Health** — `GET {$CADDY_HEALTH_PATH}` (default **`/__platform_healthz`**) → `200` with body `ok`. The base Caddyfile handles this ahead of the **`CADDY_CONFIG_DIR`** fragments, so no fragment can shadow it; `request_body` and the WAF still run first, as they do for every request, and a plain probe scores well under the CRS threshold. Override the path with **`CADDY_HEALTH_PATH`**.

Coraza/CRS versions are **build args** in [`Dockerfile`](./Dockerfile); `CADDY_VERSION` matches the registry tag (see [`docker-bake.hcl`](../../docker-bake.hcl)).

## Building

From the repo root (see [images/README.md](../README.md)):

```bash
just bake caddy
```

Image: `ghcr.io/morzecrew/caddy:2.11.7`.

## Process and layout

- **User:** The image defines a **`caddy` account** and `chown`s `/etc/caddy`, `/docker-entrypoint.d`, `/srv`, `/config`, and `/data` so you can run the process **non-root** when you want (`docker run --user caddy`, Kubernetes `securityContext.runAsUser`, etc.). There is **no** `USER` in the Dockerfile, so the **default** is **root**—pick root or `caddy` to match your platform and volume permissions.
- **Capabilities:** the binary carries `cap_net_bind_service=p`, as upstream's does, with no effective bit, so it starts with every capability dropped (`cap_drop: ALL`, with or without `no-new-privileges`), as root or as `caddy`. The default `:8080` needs no capability. A port below 1024 then needs `net.ipv4.ip_unprivileged_port_start` lowered, as dotdash sets it to 0, or `NET_BIND_SERVICE` granted. As `caddy` under `no-new-privileges`, only the sysctl works: no_new_privs stops execve adding a file capability, effective bit or not.
- Listens on **`CADDY_EDGE_ADDRESS`** (default **`:8080`**); image `EXPOSE 8080`.
- Writable locations (typical volume mounts): **`/config`**, **`/data`**, **`/srv`** (e.g. static assets).
- **`/docker-entrypoint.d/*.sh`** — optional shell hooks sourced in lexical order before config validation (same idea as other official images).
- **`gettext`** is installed if you want `envsubst`-style templating in those hooks or sidecar steps; the stock entrypoint does not rewrite the Caddyfile.
- **Coraza** loads `/opt/coraza/config/coraza.conf`, the body limit, CRS's `crs-setup.conf` (upstream's template, unmodified), **`/opt/coraza/overrides/*.conf`** (a placeholder ships there; add files beside it), `SecRuleEngine` from **`CADDY_WAF_ENGINE`**, then the CRS rules in `/opt/coraza/owasp-crs/`. See [WAF](#waf-coraza-and-owasp-crs).

## Configuration

The entrypoint resolves the variables below, prints what it decided, runs `caddy adapt` on `/etc/caddy/Caddyfile`, which it never rewrites, then execs the main command. A Caddyfile of your own mounted in its place that is not formatted logs `Caddyfile input is not formatted` on every start: run `caddy fmt --overwrite` on it yourself.

### Environment variables

Every row below is a **curated** variable in the sense of the [environment configuration contract](../README.md#environment-configuration): a setting this image owns and documents. There is **no passthrough channel** — Caddy is configured by Caddyfile fragments (`CADDY_CONFIG_DIR`, `CADDY_SERVERS_DIR`), not by key-value directives, so a `CADDY_CONF__*` variable is not a setting and the entrypoint says so rather than ignoring it. Names owned by upstream (`CADDY_VERSION`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`) are passed through untouched.

| Variable | Default | Description |
|----------|---------|-------------|
| `CADDY_EDGE_ADDRESS` | `:8080` | Site block address (e.g. `:443` with TLS). |
| `CADDY_HEALTH_PATH` | `/__platform_healthz` | Path for the built-in liveness handler (`handle {$CADDY_HEALTH_PATH}` → `200` / `ok`). Must match Caddy’s path matcher form (leading slash). |
| `CADDY_REQUEST_BODY_MAX_SIZE` | `30MB` | The largest request body, for `request_body` and the WAF both: a body this size or larger gets `413`. Caddy's size syntax (`30MB`, `30MiB`). The WAF cannot go above 1 GiB, so a larger value, or `0`, still refuses at 1 GiB. |
| `CADDY_AUTO_HTTPS` | `auto_https off` | Global auto-HTTPS directive in the options block. `on` leaves Caddy's automatic HTTPS on, for a site serving a real domain; any other value is written into the options block as is (e.g. `auto_https disable_redirects`). |
| `CADDY_TEMPLATE_DIR` | `/etc/caddy/templates` | Reserved for custom templating workflows (not used by the default entrypoint). |
| `CADDY_CONFIG_DIR` | `/etc/caddy/config.d` | Directory for injected site fragments (`*.caddy`). The Caddyfile uses `import {$CADDY_CONFIG_DIR}/*.caddy` (with this default). |
| `CADDY_SERVERS_DIR` | `/etc/caddy/servers.d` | Fragments merged into the **global options** `{ }` block (`import {$CADDY_SERVERS_DIR}/*.caddy`), after `order coraza_waf after rate_limit`. |
| `CADDY_BUILTIN_SNIPPETS_DIR` | `/etc/caddy/snippets` | Glob `import {$CADDY_BUILTIN_SNIPPETS_DIR}/*.caddy` runs **between** the global `{ }` block and the site block so bundled **`(name) { }`** snippets are real definitions. Point elsewhere only if you replace the shipped tree. |
| `CADDY_SNIPPET_DEFS_DIR` | `/etc/caddy/snippet_defs.d` | Extra top-level snippet definitions (`*.caddy` containing `(myapp) { ... }`). Empty directory logs a harmless import warning. |
| `CADDY_WAF_ENGINE` | `On` | `On` refuses a request over the CRS threshold with `403`. `DetectionOnly` logs it and lets it through, for a first release behind CRS. Any other value refuses to start. See [WAF](#waf-coraza-and-owasp-crs). |
| `CADDY_WAF_SKIP_PATHS` | `none` | Space-separated path patterns, each starting with `/` (`/v1/realtime/* /v1/events`), where a `GET` skips the WAF. For event streams and other long-lived responses; any other method to those paths is still inspected. Wildcards are `*` and `?`; `/*`, an entry without a leading `/`, one using `[` or `\`, or a blank value refuses to start. See [Long-lived responses](#long-lived-responses). |

Setting a variable to the empty string means "use the image default", which is what Caddy's own `{$VAR:default}` form does.

#### The unprefixed names still work

This image published `EDGE_ADDRESS`, `CONFIG_DIR` and the rest before the `CADDY_<NAME>` rule existed. **Every one of them still works.** Set one and the entrypoint uses it, warns that it is deprecated, and names the replacement (`CADDY_WAF_ENGINE` came later and has no unprefixed name):

```text
WARN: EDGE_ADDRESS is deprecated; use CADDY_EDGE_ADDRESS. Starting with CADDY_EDGE_ADDRESS=:8081.
```

Setting **both** spellings to different values aborts startup naming both, rather than picking one silently — with one exception the image cannot detect. Because the canonical names are baked as `ENV`, a canonical value that happens to equal the image default is indistinguishable from one nobody set, so `CADDY_EDGE_ADDRESS=:8080` (the default) together with `EDGE_ADDRESS=:8081` does **not** abort: the alias wins, and the warning names the value it started with so the choice is visible even though it could not be refused. Any other combination of two different values refuses.

Migrating buys more than tidiness: a misspelled `CADDY_EDGE_ADRESS` is reported at startup, because a `CADDY_*` name that is not in the table above and not one of the contract's own control names (`CADDY_CONF__*`, `CADDY_CONF_STRICT`, `CADDY_CONF_ALLOWLIST`, any `*_FILE`) or upstream's `CADDY_VERSION` has nothing it could be. A misspelled `EDGE_ADRESS` cannot be — it is indistinguishable from any other variable in the container's environment — so it silently leaves the setting at its default, which is the failure this contract exists to prevent.

#### Startup summary

Before validating the config, the entrypoint prints every variable it read, on **stderr**:

```text
[envconf] caddy: effective configuration
[envconf]   source=env-or-default CADDY_EDGE_ADDRESS = :8080                 (CADDY_EDGE_ADDRESS)
[envconf]   source=env          CADDY_HEALTH_PATH = /healthz               (HEALTH_PATH)
[envconf]   source=baked        CADDY_SERVERS_DIR = /etc/caddy/servers.d
[envconf] precedence: image default < environment
```

`source=env-or-default` is not vagueness, it is the honest answer: the image sets these as `ENV`, so a value you supplied and the baked default are the same string in the container's environment and nothing can tell them apart. The two labels that *are* certain: `source=env` means an unprefixed name supplied it (the image sets none), and `source=baked` means the variable was absent or empty and the image default applied.

### Global / `servers` injection (`CADDY_SERVERS_DIR`)

Add `*.caddy` files here for directives allowed in the **global** Caddyfile options block—most notably [`servers { ... }`](https://caddyserver.com/docs/caddyfile/options) (`trusted_proxies`, `trusted_proxies_strict`, server names, listener-scoped options, etc.). Content is spliced **inside** the outer `{ }` next to `CADDY_AUTO_HTTPS` / `order`, **not** inside the site address block.

**Example** (`/etc/caddy/servers.d/10-trusted-proxies.caddy`) when Caddy sits behind another proxy or load balancer:

```caddy
servers {
  trusted_proxies static private_ranges
}
```

You can scope by listener if needed, e.g. `servers :8080 { ... }` (see Caddy global options docs). An empty glob only emits a warning.

Snippet **`(name) { }` definitions** are **not** loaded here (they are invalid inside the global options block). They are loaded via **`CADDY_BUILTIN_SNIPPETS_DIR`** and **`CADDY_SNIPPET_DEFS_DIR`**; see [Snippets](#snippets-composable-patterns).

Caddy expands `{$VAR}` and `{$VAR:default}` in the Caddyfile from the environment. The base file already sets **`encode zstd gzip`** on the site, for Caddy's default types except `text/event-stream` (see [Long-lived responses](#long-lived-responses)); add more `encode` only if you need different options.

### Injected site config (`CADDY_CONFIG_DIR`, default `/etc/caddy/config.d/*.caddy`)

Add one or more `.caddy` files under **`CADDY_CONFIG_DIR`** (volume, `COPY`, or derived image). The Caddyfile imports **`{$CADDY_CONFIG_DIR}/*.caddy`** (default `/etc/caddy/config.d`). Fragments are merged **inside** the same server block as Coraza and `encode`—in glob sort order, **after** the built-in **`CADDY_HEALTH_PATH`** handler and **before** the `501` fallback.

**Rules:**

- Use **site-level directives only** (`root`, `handle`, `reverse_proxy`, `file_server`, named matchers like `@api`, `header`, `try_files`, etc.).
- Do **not** open another listener block (no second `:80 { }` / duplicate of `{$CADDY_EDGE_ADDRESS}`).

If the glob matches **no** files, Caddy logs a warning and continues; traffic that does not match your handlers falls through to **`501`** with body **`No configuration injected`** (except **`CADDY_HEALTH_PATH`**, default **`/__platform_healthz`**).

**Example — Vite / SPA** (dist on `/srv`, uncached `config.json`, long-lived hashed assets, SPA fallback):

```caddy
root * /srv

@config path /config.json
header @config {
  Cache-Control "no-store, no-cache, must-revalidate, proxy-revalidate, max-age=0"
  Pragma "no-cache"
  Expires "0"
}

@assets {
  path /assets/*
  path *.js
  path *.css
  path *.svg
  path *.png
  path *.jpg
  path *.woff2
}

header @assets {
  Cache-Control "public, max-age=31536000, immutable"
}

try_files {path} /index.html

file_server
```

**Example — API reverse proxy:**

```caddy
handle /api/* {
  reverse_proxy localhost:8080
}
```

### Snippets (composable patterns)

The base **`Caddyfile`** loads snippet definitions **at top level** (after the global `{ }` block, before the site block):

```caddy
import {$CADDY_BUILTIN_SNIPPETS_DIR}/*.caddy
import {$CADDY_SNIPPET_DEFS_DIR}/*.caddy
```

That matches Caddy’s rule that **`(snippet_name) { ... }` must not sit inside** the global options `{ }` block **or** inside a site block—only as **top-level** siblings.

**In `CADDY_CONFIG_DIR`**, invoke by **snippet name** (same as upstream Caddyfile `import`). Snippets can take **arguments** (see [Snippets with arguments](https://caddyserver.com/docs/caddyfile/concepts#snippets-with-arguments)); e.g. **`no_cache`** expects a **matcher** as the first token: `import no_cache @config`.

```caddy
import security_headers
import spa

@config path /config.json
import no_cache @config

handle /api/* {
  reverse_proxy localhost:8080
}

handle /other/* {
  reverse_proxy backend:9090
}

handle /ws/* {
  reverse_proxy localhost:8081
}
```

Order your own `*.caddy` files with numeric prefixes if needed (`10-front.caddy`, `20-api.caddy`). Combine snippets with plain directives in the same files.

**Custom definitions:** add `snippet_defs.d/50-myapp.caddy`:

```caddy
(my_api) {
handle /v1/* {
  reverse_proxy {$API_UPSTREAM:localhost:3000}
}
}
```

Then in **`CADDY_CONFIG_DIR`**: `import my_api`.

**`trusted_proxies`:** the `servers { trusted_proxies ... }` directive belongs **only** in **`CADDY_SERVERS_DIR`**, not inside a site snippet. The shipped `trusted_proxies.caddy` under **`CADDY_BUILTIN_SNIPPETS_DIR`** is comments only; copy the inner `servers { ... }` into **`servers.d`**.

| File | Snippet name | Purpose |
|------|----------------|--------|
| `spa.caddy` | `spa` | `root`, `handle { try_files …; file_server }`; `{$WEB_ROOT:/srv}` |
| `security.caddy` | `security_headers` | Baseline security headers, strip `Server` |
| `cache_static.caddy` | `cache_static` | Long cache for common static extensions and `/assets/*` |
| `no_cache.caddy` | `no_cache` | No-cache headers on **`{args[0]}`** (pass a matcher, e.g. `import no_cache @config`) |
| `cors.caddy` | `cors_default` | CORS headers + `OPTIONS` → `204`; `{$CORS_ALLOW_ORIGIN:*}` |
| `logging_json.caddy` | `logging_json` | Access log to stdout as JSON |
| `rate_limit.caddy` | `rate_limit_api` | Example **`rate_limit`** zone — see [Rate limiting](#rate-limiting) |

### WAF (Coraza and OWASP CRS)

Every request passes [OWASP CRS](https://coreruleset.org/) at CRS's defaults: paranoia level 1, an inbound anomaly threshold of 5, outbound 4. A request over the threshold gets `403`:

```bash
curl -s -o /dev/null -w '%{http_code}\n' "http://localhost:8080/x?id=1'%20OR%20'1'='1"   # 403
```

`PUT`, `PATCH` and `DELETE` are allowed along with CRS's own `GET HEAD POST OPTIONS`; any other method gets `403` (rule 911100). An `overrides/` file that sets `tx.allowed_methods` or `tx.allowed_http_versions` wraps each entry in pipes, `|GET| |PUT|` and `|HTTP/1.1| |HTTP/2|`: since CRS 4.31 a space-separated list gets every request `403`.

**Upgrading.** Images built before [#69](https://github.com/morzecrew/platform-images/pull/69) (2026-10-18) did not load the CRS rules (their include named a directory that did not exist), so only `coraza.conf`'s own rules ran. An application moving to a newer tag meets CRS for the first time and should look for false positives in its own traffic, JSON bodies above all. The first images with CRS, built before [#77](https://github.com/morzecrew/platform-images/pull/77) (2026-10-20), also refused every `PUT`, `PATCH` and `DELETE`.

**Detection first.** `CADDY_WAF_ENGINE=DetectionOnly` runs the same rules and blocks nothing: a request CRS would refuse is logged, in the audit log on stdout, and passed on. Run a release that way, read what it would have refused, add the exclusions below, then go back to `On`. The startup summary shows the mode, and the entrypoint warns while it is `DetectionOnly`. A `SecRuleEngine` line in `overrides/` is ignored, with a warning: the variable is set after them.

**A WAF block is marked.** Its `403` carries `X-Waf-Blocked`, set to the transaction's `unique_id` in the audit log, and an empty body:

```text
HTTP/1.1 403 Forbidden
X-Waf-Blocked: wPHvsUzYpEEjklaO
```

An application's own `403` and any other error Caddy raises are left alone. A fragment's own `handle_errors` still writes the response, and the header is added to it.

**Tuning** goes in `/opt/coraza/overrides/*.conf`, which loads after `crs-setup.conf` and before the rules. Settings use CRS's `crs-setup.conf` variables; an exclusion has to be a runtime `ctl:` action, because `SecRuleRemoveById` only removes rules already loaded:

```apache
# Paranoia level 2.
SecAction "id:900000,phase:1,pass,t:none,nolog,setvar:tx.blocking_paranoia_level=2"
# Let uploads to /v1/files carry Expect: 100-continue.
SecRule REQUEST_URI "@beginsWith /v1/files" "id:1000,phase:1,pass,t:none,nolog,ctl:ruleRemoveById=920450"
```

That second one is worth knowing about: CRS refuses a request carrying `Expect` (rule 920450), and curl sends `Expect: 100-continue` with any body over 1 MiB. `curl -H 'Expect:'` drops it. The image's own rules use ids 200000 to 200199; pick yours elsewhere.

A path that takes binary uploads can skip body inspection altogether. The body limit there is `request_body`'s alone, and a proxied upload over it still gets `413`:

```apache
SecRule REQUEST_URI "@beginsWith /v1/ingest/files" "id:1001,phase:1,pass,t:none,nolog,ctl:requestBodyAccess=Off"
```

**Optional exclusions** for JSON APIs ship in `/opt/coraza/optional/`, off until copied into `overrides/`. Each one removes a check, and says which in its header:

| File | Allows | CRS rules |
|---|---|---|
| `ip-host.conf` | A numeric IP in `Host`, for a deployment with no DNS yet. Alone it scores 3, so one more warning (a bodiless `POST`, 920180) reaches the threshold. | 920350 |
| `mongo-operators.conf` | `$and`, `$like` and the other MongoDB operators, anywhere in the request, for an API whose filter grammar uses them. | 942290 |
| `password-fields.conf` | Anything in a top-level `password`, `current_password` or `new_password`, in JSON, a form or the query string. | every CRS rule, for those fields |

```dockerfile
FROM ghcr.io/morzecrew/caddy:2.11.7
RUN cp /opt/coraza/optional/ip-host.conf /opt/coraza/optional/password-fields.conf /opt/coraza/overrides/
```

Without a derived image, copy one out (`docker run --rm --entrypoint cat ghcr.io/morzecrew/caddy:2.11.7 /opt/coraza/optional/ip-host.conf`) and mount it at `/opt/coraza/overrides/ip-host.conf`. A copy on the host does not change when the image does.

**An `Include` that matches no file stops the container.** Coraza would skip it with an `empty glob result` warning and run without those rules, which is how earlier images served with no CRS. The entrypoint checks every WAF `Include` in the adapted config, fragments included, and refuses to start naming the glob. `overrides/` ships `00-placeholder.conf` for this reason: mount single files beside it, or mount a directory holding at least one `.conf`, even a comment-only one.

**The body limit** is `CADDY_REQUEST_BODY_MAX_SIZE`, for the WAF too. The WAF has to refuse an oversized body itself: one that runs into `request_body`'s cap while the WAF is reading it comes back as `500` rather than `413`. So the entrypoint sets the WAF's limit from the variable, and prints it before Caddy starts:

```text
WAF request body limit: 30000000 bytes (CADDY_REQUEST_BODY_MAX_SIZE=30MB)
```

### Long-lived responses

A response that stays open, such as a server-sent event stream for each browser tab, holds what the edge set up for it until it ends. Measured on 2.11.7, that was about 1 MB a stream ([#121](https://github.com/morzecrew/platform-images/issues/121)), from two sources:

- **Compression.** An encoder is held for the life of its response, about 0.5 MB with gzip. The base `encode` leaves `text/event-stream` out, so a stream is sent as is. Its match is Caddy's default list with `text/*` spelled out, because a response matcher cannot exclude one value; a `text/` type not on it is sent uncompressed. A response carrying `Cache-Control: no-transform` is never compressed either.
- **The WAF.** Coraza holds a transaction, about 0.75 MB, until the request ends. **`CADDY_WAF_SKIP_PATHS`** names the paths where a `GET` is not inspected at all: not the query string, not the headers. Keep it to the stream endpoints, and keep their input to what the application checks itself, such as a session cookie:

```yaml
environment:
  CADDY_WAF_SKIP_PATHS: /v1/realtime/*
```

**Memory is bounded by the container's limit.** Caddy sets `GOMEMLIMIT` to 90% of the container's memory limit when it starts, or of the host's memory when there is none, and logs `GOMEMLIMIT is updated`. Near it the Go runtime collects harder and returns freed memory to the system, so a container's limit is what bounds the heap a burst of connections leaves behind. Without a limit, that bound is 90% of the host. Set `GOMEMLIMIT` yourself to override it.

### Rate limiting

The binary includes **[mholt/caddy-ratelimit](https://github.com/mholt/caddy-ratelimit)** via **`xcaddy build`**. The Git commit is pinned with Docker build-arg **`MHOLT_RL_SHA`** (default **`16aecbbcb8ca07dc1c671e263379606ff9493c55`**), mirrored by **`MHOLT_RL_SHA`** in **[`docker-bake.hcl`](../../docker-bake.hcl)** so Bake and `docker build` stay aligned.

**Global directive order** in `rootfs/Caddyfile` is **`order coraza_waf after rate_limit`**, so **`rate_limit` runs before Coraza** when you add zones under **`CADDY_CONFIG_DIR`**. (Using **`order rate_limit before coraza_waf`** fails Caddyfile parsing for this directive pair in current Caddy — prefer **`coraza_waf after rate_limit`**.)

Use the module’s Caddyfile syntax (`rate_limit { zone ... { key, events, window } }` — see the [upstream README](https://github.com/mholt/caddy-ratelimit/blob/master/README.md)). The bundled snippet **`rate_limit.caddy`** defines **`(rate_limit_api)`**; from **`CADDY_CONFIG_DIR`** use `import rate_limit_api` (or inline the body).

**Check:** `caddy list-modules` should list **`http.handlers.rate_limit`** (use **`docker run --entrypoint caddy … list-modules`** if your entrypoint runs validation first).

### TLS and hybrid key exchange

When a site serves HTTPS, Caddy 2.11.9 offers the hybrid post-quantum group **X25519MLKEM768** by default, and still accepts a client that offers only classical groups. Caddy sets its own curve list, so it refuses a client that offers only **SecP256r1MLKEM768** or only **SecP384r1MLKEM1024**, even though Go 1.27 would offer both. The only way to change that is a Caddy release, not a setting in this image (Spec 0006 row 8). The smoke test negotiates X25519MLKEM768 with a client that offers nothing else.

The certificate chain stays classical, ACME-issued or not. Hybrid key exchange protects the session keys against a later quantum attack on recorded traffic. It does not protect the server's identity.

## Layout

- `Dockerfile` — multi-stage Coraza + CRS build, **`xcaddy`** with Coraza + **mholt/caddy-ratelimit** (`MHOLT_RL_SHA`), optional **`caddy` user** + ownership, **`CADDY_HEALTH_PATH`**, **`CADDY_CONFIG_DIR`** / **`CADDY_SERVERS_DIR`** / **`snippet_defs.d`**
- `rootfs/Caddyfile` — global `{ }` (`CADDY_AUTO_HTTPS`, **`order coraza_waf after rate_limit`**, **`import {$CADDY_SERVERS_DIR}/*.caddy`**) + top-level **`import {$CADDY_BUILTIN_SNIPPETS_DIR}/*.caddy`** + **`import {$CADDY_SNIPPET_DEFS_DIR}/*.caddy`** + templated site + **`CADDY_HEALTH_PATH`** handle (first) + **`import {$CADDY_CONFIG_DIR}/*.caddy`** + fallback
- `rootfs/entrypoint.sh` — `docker-entrypoint.d`, validate, exec
- `rootfs/waf/` — Coraza config copied to `/opt/coraza/config/`
- `rootfs/optional/` — opt-in CRS exclusions copied to `/opt/coraza/optional/`
- `rootfs/snippets/` — copied to `/etc/caddy/snippets/`
