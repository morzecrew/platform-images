#!/bin/sh
# Tests for shared/rootfs/lib/envconf.sh.
#
# These run the helper's functions directly, with no container and no server.
# That is the point: the properties most worth pinning here -- a newline
# refused, a tab surviving, a denylisted key rejected in *both* strict modes --
# are startup aborts, and provoking a startup abort through a running Valkey
# means asserting on a container that deliberately failed to start. Cheap to
# run means they run on every PR.
#
# Usage: sh shared/test/run.sh [-v]
set -eu

HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
HELPER="${HERE}/../rootfs/lib/envconf.sh"
TMP=$(mktemp -d)
VERBOSE="${1:-}"

# Counters live in files, not shell variables, because most cases are invoked
# as `out=$(run …)` and a command substitution is a subshell: a `FAIL++` there
# is discarded when it exits. The suite printed "failed 0" and exited 0 with
# cases visibly failing on stderr, which is the worst possible failure mode for
# a test runner. Every subshell shares ${TMP}.
: >"${TMP}/.pass"
: >"${TMP}/.fail"

cleanup() { rm -rf "${TMP}"; }
trap cleanup EXIT

[ -f "${HELPER}" ] || { echo "helper not found: ${HELPER}" >&2; exit 1; }

cat >"${TMP}/allow.conf" <<'EOF'
# comment, ignored
maxmemory-policy
notify-keyspace-events
timeout
databases
loglevel

requirepass !secret
tcp-keepalive
server_cpulist
EOF

cat >"${TMP}/deny.conf" <<'EOF'
include
rename-command
EOF

# Progress goes to stderr, never stdout. `run` captures the stdout of the case
# it wraps, so an `ok` line on stdout ends up inside the value the assertion
# then compares -- which is invisible without -v and breaks every capturing
# assertion with it.
ok() {
	echo x >>"${TMP}/.pass"
	if [ "${VERBOSE}" = "-v" ]; then
		echo "  ok   $1" >&2
	fi
}

bad() {
	echo x >>"${TMP}/.fail"
	echo "  FAIL $1" >&2
	[ -n "${2:-}" ] && echo "       $2" >&2 || true
}

# Each case runs in a subshell so a die() (which exits) cannot take the runner
# with it, and so globals set by one case cannot leak into the next.
run() {
	# run <name> <expected-status> <script>
	name="$1"
	want="$2"
	script="$3"
	out=$(
		set +e
		(
			# shellcheck disable=SC1090
			. "${HELPER}"
			envconf_load_allowlist "${TMP}/allow.conf"
			envconf_load_denylist "${TMP}/deny.conf"
			eval "${script}"
		) 2>&1
		echo "rc=$?"
	)
	got=${out##*rc=}
	body=${out%rc=*}
	if [ "${got}" = "${want}" ]; then
		ok "${name}"
		printf '%s' "${body}"
	else
		bad "${name}" "expected rc=${want}, got rc=${got}: ${body}"
		printf '%s' "${body}"
	fi
}

expect_contains() {
	# expect_contains <name> <haystack> <needle>
	case "$2" in
	*"$3"*) ok "$1" ;;
	*) bad "$1" "expected to contain '$3', got: $2" ;;
	esac
}

expect_equals() {
	if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "expected [$3], got [$2]"; fi
}

echo "envconf.sh"

# --- allowlist / denylist -------------------------------------------------

out=$(VALKEY_CONF__databases=8 run "allowed key is collected" 0 \
	'envconf_collect VALKEY | tr "\0" "|"')
expect_contains "  ...as key|value" "${out}" "databases|8|"

out=$(VALKEY_CONF__nope=1 run "unknown key aborts under strict=fail (default)" 1 \
	'envconf_collect VALKEY')
expect_contains "  ...names the variable" "${out}" "VALKEY_CONF__nope"

out=$(VALKEY_CONF__nope=1 VALKEY_CONF_STRICT=ignore \
	run "unknown key warns under strict=ignore" 0 'envconf_collect VALKEY')
expect_contains "  ...warns" "${out}" "WARN"

# The property most likely to regress in a rewrite: a denylisted
# key must abort in BOTH modes. strict=ignore governs the allowlist only.
out=$(VALKEY_CONF__include=/etc/evil.conf \
	run "denylisted key aborts under strict=fail" 1 'envconf_collect VALKEY')
expect_contains "  ...says denylisted" "${out}" "denylisted"

out=$(VALKEY_CONF__include=/etc/evil.conf VALKEY_CONF_STRICT=ignore \
	run "denylisted key aborts under strict=ignore TOO" 1 'envconf_collect VALKEY')
expect_contains "  ...says denylisted" "${out}" "denylisted"

run "an invalid strict mode aborts" 1 \
	'VALKEY_CONF_STRICT=maybe envconf_collect VALKEY' >/dev/null

run "a missing allowlist aborts" 1 \
	'envconf_load_allowlist /nonexistent/allow.conf' >/dev/null

# Padding check: 'max' must not match 'maxmemory-policy' by substring.
out=$(VALKEY_CONF__max=1 run "a prefix of an allowed key is not allowed" 1 \
	'envconf_collect VALKEY')
expect_contains "  ...names the variable" "${out}" "VALKEY_CONF__max"

# --- value safety (Spec 0001 row 14) -------------------------------------------

out=$(VALKEY_CONF__loglevel="a	b" run "a tab survives collection" 0 \
	'envconf_collect VALKEY | tr "\0" "|"')
expect_contains "  ...tab intact" "${out}" "loglevel|a	b|"

out=$(VALKEY_CONF__loglevel="one
two" run "a newline is refused" 1 'envconf_collect VALKEY')
expect_contains "  ...names the variable" "${out}" "VALKEY_CONF__loglevel"

out=$(VALKEY_CONF__loglevel="$(printf 'a\rb')" run "a carriage return is refused" 1 \
	'envconf_collect VALKEY')
expect_contains "  ...names the variable" "${out}" "VALKEY_CONF__loglevel"

# --- normalization --------------------------------------------------------

# Both spellings of the variable reach one allowlist entry, and what comes out
# is the allowlist's spelling -- not the normalized form. Rendering depends on
# this: valkey.conf wants `tcp-keepalive`, and `tcp_keepalive` is silently
# ignored by the server.
out=$(VALKEY_CONF__TCP_KEEPALIVE=60 run "uppercase input matches the allowlist" 0 \
	'envconf_collect VALKEY | tr "\0" "|"')
expect_contains "  ...emits the canonical spelling" "${out}" "tcp-keepalive|60|"

out=$(VALKEY_CONF__tcp_keepalive=60 run "underscore input matches the dashed entry" 0 \
	'envconf_collect VALKEY | tr "\0" "|"')
expect_contains "  ...emits the canonical spelling" "${out}" "tcp-keepalive|60|"

# The inverse mapping trap: valkey really does have directives with
# underscores, so a renderer that turned _ into - would corrupt these.
out=$(VALKEY_CONF__SERVER_CPULIST=0-3 run "an underscore directive keeps its underscores" 0 \
	'envconf_collect VALKEY | tr "\0" "|"')
expect_contains "  ...not dashed" "${out}" "server_cpulist|0-3|"

# A dashed variable name is not exotic -- keys normalize `-` to `_`, so it is
# an expected spelling -- and it is the case where `eval "v=\${$name}"` silently
# returns a wrong value: ${VALKEY_CONF__notify-keyspace-events} parses as
# "VALKEY_CONF__notify, defaulting to the literal keyspace-events".
# `env` is required to set it: a dashed name is not a valid shell assignment
# target, so it cannot be set as a prefix on a function call.
# Whether these can run at all depends on the shell. dash discards environment
# variables whose names are not valid shell identifiers when it spawns a child,
# so under dash the variable is gone before awk is reached -- nothing to do with
# the helper. busybox ash, which is what the Alpine-based images actually run,
# preserves them.
#
# Skipped rather than failed where the shell cannot carry the value, because a
# red test would be reporting on the test runner's shell rather than on the
# code. The image path is covered end to end by images/valkey/smoke.sh, which
# runs against busybox ash.
shell_keeps_dashed_names() {
	env "A-B=x" sh -c 'awk "BEGIN { exit !(\"A-B\" in ENVIRON) }"' 2>/dev/null
}

dashed() {
	env "VALKEY_CONF__notify-keyspace-events=$1" sh -c '
		. "$1"
		envconf_load_allowlist "$2"
		envconf_load_denylist "$3"
		envconf_collect VALKEY | tr "\0" "|"
	' _ "${HELPER}" "${TMP}/allow.conf" "${TMP}/deny.conf"
}

if shell_keeps_dashed_names; then
	out=$(dashed KEA)
	expect_equals "a dashed variable name yields its real value" \
		"${out}" "notify-keyspace-events|KEA|"

	out=$(dashed "")
	expect_equals "a dashed variable set to empty stays empty" \
		"${out}" "notify-keyspace-events||"
else
	echo "  skip dashed variable names -- this shell drops them before awk;" >&2
	echo "       covered against busybox ash by images/valkey/smoke.sh" >&2
fi

# --- channel collision (Spec 0001 row 14) --------------------------------------

out=$(VALKEY_CONF__maxmemory_policy=noeviction \
	run "passthrough colliding with a curated key aborts" 1 \
	'envconf_collect VALKEY "maxmemory_policy databases"')
expect_contains "  ...names the variable" "${out}" "VALKEY_CONF__maxmemory_policy"

out=$(VALKEY_CONF__loglevel=debug \
	run "a non-colliding passthrough is unaffected" 0 \
	'envconf_collect VALKEY "maxmemory_policy" | tr "\0" "|"')
expect_contains "  ...collected" "${out}" "loglevel|debug|"

# envconf_collect claims sorted output so two runs with the same environment
# render byte-identically. Nothing asserted it, and removing the sort survived
# a mutation run.
out=$(VALKEY_CONF__loglevel=a VALKEY_CONF__databases=1 VALKEY_CONF__timeout=2 \
	run "collect emits keys in sorted order" 0 'envconf_collect VALKEY | tr "\0" "|"')
expect_equals "  ...deterministic" "${out}" "databases|1|loglevel|a|timeout|2|"

# --- unknown curated names (Spec 0001 row 13) ----------------------------------

out=$(VALKEY_MAXMEMROY=1 run "a typo'd curated name warns" 0 \
	'envconf_warn_unknown VALKEY "VALKEY_MAXMEMORY"')
expect_contains "  ...names the variable" "${out}" "VALKEY_MAXMEMROY is set"

out=$(VALKEY_MAXMEMORY=1 run "a real curated name does not warn" 0 \
	'envconf_warn_unknown VALKEY "VALKEY_MAXMEMORY"')
expect_equals "  ...silent" "${out}" ""

# The ignore list is what answers the noise objection: a warning that fires on
# the image's own control variables teaches operators to ignore all of them.
out=$(VALKEY_CONF_STRICT=fail VALKEY_CONF_ALLOWLIST=/x VALKEY_CONF__loglevel=a \
	VALKEY_PASSWORD_FILE=/x run "control variables are not warned about" 0 \
	'envconf_warn_unknown VALKEY "VALKEY_MAXMEMORY"')
expect_equals "  ...silent" "${out}" ""

# A name the base image sets is not the operator's doing, and Spec 0001 row 12 says
# upstream names are never intercepted -- so the caller lists them too and they
# must not warn. Left out, this fires on every start of the real image.
out=$(VALKEY_VERSION=9.0.5 run "an upstream-defined name does not warn" 0 \
	'envconf_warn_unknown VALKEY "VALKEY_MAXMEMORY VALKEY_VERSION"')
expect_equals "  ...silent" "${out}" ""

# Not fatal: a real container's environment carries unrelated variables, and a
# fail-closed rule here would refuse to start over a sibling service's config.
run "an unknown name warns but does not abort" 0 \
	'VALKEY_NONSENSE=1 envconf_warn_unknown VALKEY "VALKEY_MAXMEMORY"' >/dev/null

# --- render ---------------------------------------------------------------

out=$(run "valkeyconf renders bare when it can" 0 \
	'printf "databases\0008\000" | envconf_render valkeyconf')
expect_contains "  ...bare" "${out}" "databases 8"

out=$(run "valkeyconf quotes a value with a space" 0 \
	'printf "loglevel\000a b\000" | envconf_render valkeyconf')
expect_contains "  ...quoted" "${out}" 'loglevel "a b"'

# \042 is a double quote; writing it literally would need escaping through both
# the single-quoted argument and eval, which is how the first attempt broke.
out=$(run "valkeyconf escapes a quote" 0 \
	'printf "loglevel\000a\042b\000" | envconf_render valkeyconf')
expect_contains "  ...escaped" "${out}" 'loglevel "a\"b"'

out=$(run "valkeyconf escapes a backslash" 0 \
	'printf "loglevel\000a\134b\000" | envconf_render valkeyconf')
expect_contains "  ...escaped" "${out}" 'loglevel "a\\b"'

out=$(run "valkeyconf quotes an empty value" 0 \
	'printf "loglevel\000\000" | envconf_render valkeyconf')
expect_contains "  ...quoted empty" "${out}" 'loglevel ""'

# Declared by the helper, deliberately unimplemented until they have a
# consumer. They must refuse loudly rather than emit nothing. `pgconf` moved to
# the implemented side with the postgres retrofit and is covered below.
run "keyvalue refuses, it has no consumer yet" 1 \
	'printf "a\000b\000" | envconf_render keyvalue' >/dev/null
run "an unknown format refuses" 1 \
	'printf "a\000b\000" | envconf_render nonsense' >/dev/null

# --- secrets (Spec 0001 row 16) ------------------------------------------------

printf 'from-file' >"${TMP}/secret"
printf 'with-newline\n' >"${TMP}/secret-nl"
chmod 000 "${TMP}/unreadable" 2>/dev/null || printf 'x' >"${TMP}/unreadable"
chmod 000 "${TMP}/unreadable"

out=$(run "plain variable is used when no _FILE" 0 \
	'VALKEY_PASSWORD=plain envconf_secret VALKEY_PASSWORD')
expect_equals "  ...value" "${out}" "plain"

out=$(VALKEY_PASSWORD=plain VALKEY_PASSWORD_FILE="${TMP}/secret" \
	run "_FILE beats the plain variable" 0 'envconf_secret VALKEY_PASSWORD')
expect_equals "  ...value" "${out}" "from-file"

# The X guard matters: `$(...)` strips trailing newlines, so without it this
# test passes whether or not the helper strips anything -- it was a surviving
# mutant before the guard was added.
out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-nl" sh -c '
	. "$1"
	v=$(envconf_secret VALKEY_PASSWORD; printf X)
	printf "[%s]" "${v%X}"
' _ "${HELPER}")
expect_equals "_FILE strips exactly one trailing newline" "${out}" "[with-newline]"

printf 'two-newlines\n\n' >"${TMP}/secret-nl2"
out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-nl2" sh -c '
	. "$1"
	v=$(envconf_secret VALKEY_PASSWORD; printf X)
	printf "[%s]" "${v%X}"
' _ "${HELPER}")
expect_equals "  ...only one, the rest is the file's business" "${out}" "[two-newlines
]"

# Root can read a 000 file, so this case would silently pass as a false green.
if [ "$(id -u)" = "0" ]; then
	echo "  skip unreadable _FILE aborts (running as root, chmod 000 is not a barrier)"
else
	out=$(VALKEY_PASSWORD=plain VALKEY_PASSWORD_FILE="${TMP}/unreadable" \
		run "an unreadable _FILE aborts, it does not fall back" 78 \
		'envconf_secret VALKEY_PASSWORD')
	expect_contains "  ...does not leak the fallback" "${out}" "not readable"
	case "${out}" in
	*plain*) bad "  ...must not print the plain value" "${out}" ;;
	*) ok "  ...does not print the plain value" ;;
	esac
fi

# A directory passes `-r`, and `cat` failing inside a command substitution is
# not an error the caller sees: the secret came back empty and the server
# started with it.
mkdir "${TMP}/secret-dir"
out=$(VALKEY_PASSWORD=plain VALKEY_PASSWORD_FILE="${TMP}/secret-dir" \
	run "a _FILE naming a directory aborts" 78 'envconf_secret VALKEY_PASSWORD')
expect_contains "  ...names the variable" "${out}" "VALKEY_PASSWORD_FILE"

printf 'pass\000word' >"${TMP}/secret-nul"
out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-nul" \
	run "a _FILE holding a NUL aborts, it is not silently shortened" 78 \
	'envconf_secret VALKEY_PASSWORD')
expect_contains "  ...says why" "${out}" "NUL"

# envfile-exec's limit, at the boundary: 64 KiB is a secret, one byte more is not.
head -c 65536 /dev/zero | tr '\000' a >"${TMP}/secret-64k"
head -c 65537 /dev/zero | tr '\000' a >"${TMP}/secret-64k1"
VALKEY_PASSWORD_FILE="${TMP}/secret-64k" \
	run "a 64 KiB _FILE is read" 0 'envconf_secret VALKEY_PASSWORD' >/dev/null
out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-64k1" \
	run "a _FILE over 64 KiB aborts" 78 'envconf_secret VALKEY_PASSWORD')
expect_contains "  ...says why" "${out}" "larger than 65536 bytes"

# Valid multi-byte text passes; each of the rest is a way bytes fail to be
# UTF-8 that a looser check lets through: a stray continuation byte, a
# sequence cut short at the end of the file, an overlong `/`, an encoded
# surrogate, and a code point above U+10FFFF.
printf 'p\303\244ss \342\202\254 \360\237\224\221\n' >"${TMP}/secret-utf8"
out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-utf8" \
	run "a multi-byte UTF-8 _FILE is read" 0 'envconf_secret VALKEY_PASSWORD')
expect_equals "  ...value" "${out}" "$(printf 'p\303\244ss \342\202\254 \360\237\224\221')"
for bytes in '\200' 'ab\303' '\300\257' '\355\240\200' '\364\220\200\200'; do
	printf "pass${bytes}" >"${TMP}/secret-bad-utf8"
	out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-bad-utf8" \
		run "a _FILE holding ${bytes} aborts as not UTF-8" 78 'envconf_secret VALKEY_PASSWORD')
	expect_contains "  ...says why" "${out}" "not valid UTF-8"
done

# Several defects at once get the reason envfile-exec gives: size, then NUL,
# then UTF-8, wherever in the file each one is.
for bytes in '\377' '\303('; do
	printf "${bytes}pass\000" >"${TMP}/secret-nul-bad-utf8"
	out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-nul-bad-utf8" \
		run "a _FILE with ${bytes} before a NUL aborts" 78 'envconf_secret VALKEY_PASSWORD')
	expect_contains "  ...naming the NUL" "${out}" "NUL"
done
{ printf '\000\377'; cat "${TMP}/secret-64k"; } >"${TMP}/secret-64k-nul"
out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-64k-nul" \
	run "a _FILE over 64 KiB with a NUL aborts" 78 'envconf_secret VALKEY_PASSWORD')
expect_contains "  ...naming the size" "${out}" "larger than 65536 bytes"

# Kubernetes secret volumes are symlinks into ..data.
ln -s "${TMP}/secret" "${TMP}/secret-link"
out=$(VALKEY_PASSWORD_FILE="${TMP}/secret-link" \
	run "a _FILE symlink is followed" 0 'envconf_secret VALKEY_PASSWORD')
expect_equals "  ...value" "${out}" "from-file"

# A secret rotated while it is being read, as the kubelet swaps ..data: this od
# reads the file, then replaces it with bytes the checks refuse. What comes
# back must be what was checked; a second open of the path returns the swap.
printf 'before-rotation' >"${TMP}/secret-rotated"
mkdir "${TMP}/shim"
cat >"${TMP}/shim/od" <<EOF
#!/bin/sh
$(command -v od) "\$@"
rc=\$?
printf 'after\000\377' >"${TMP}/secret-rotated"
exit \$rc
EOF
chmod +x "${TMP}/shim/od"
out=$(PATH="${TMP}/shim:${PATH}" VALKEY_PASSWORD_FILE="${TMP}/secret-rotated" \
	run "a _FILE rotated mid-read returns the bytes that were checked" 0 \
	'envconf_secret VALKEY_PASSWORD | od -An -c')
expect_equals "  ...value" "${out}" "$(printf 'before-rotation' | od -An -c)"

# --- summary --------------------------------------------------------------

out=$(run "summary prints value and origin" 0 \
	'printf "databases\0008\000baked\000/etc/valkey/valkey.conf\000" | envconf_summary VALKEY')
expect_contains "  ...value" "${out}" "databases = 8"
expect_contains "  ...source" "${out}" "source=baked"
expect_contains "  ...origin" "${out}" "/etc/valkey/valkey.conf"

out=$(run "summary redacts a !secret key from the allowlist" 0 \
	'printf "requirepass\000hunter2\000env\000VALKEY_PASSWORD\000" | envconf_summary VALKEY')
expect_contains "  ...redacted" "${out}" "requirepass = <redacted>"
case "${out}" in
*hunter2*) bad "  ...value must not appear" "${out}" ;;
*) ok "  ...value does not appear" ;;
esac

out=$(run "summary redacts by name pattern even if not marked" 0 \
	'printf "some_token\000abc123\000env\000X\000" | envconf_summary VALKEY')
case "${out}" in
*abc123*) bad "  ...value must not appear" "${out}" ;;
*) ok "  ...pattern-matched value does not appear" ;;
esac

out=$(run "summary redacts KEY as a whole segment" 0 \
	'printf "api_key\000abc123\000env\000X\000" | envconf_summary VALKEY')
case "${out}" in
*abc123*) bad "  ...value must not appear" "${out}" ;;
*) ok "  ...api_key redacted" ;;
esac

# A bare *KEY* substring match would redact this, and it is a real
# allowlisted valkey directive whose value an operator needs to read.
out=$(run "summary does NOT redact notify-keyspace-events" 0 \
	'printf "notify-keyspace-events\000KEA\000env\000X\000" | envconf_summary VALKEY')
expect_contains "  ...value shown" "${out}" "notify-keyspace-events = KEA"

out=$(run "summary does NOT redact tcp-keepalive" 0 \
	'printf "tcp-keepalive\000300\000env\000X\000" | envconf_summary VALKEY')
expect_contains "  ...value shown" "${out}" "tcp-keepalive = 300"

# One row per key, attributed to the layer that won -- the header says
# "effective settings", so a losing row is a false statement.
out=$(run "summary collapses an overridden key to one row" 0 \
	'printf "loglevel\000notice\000mounted\000/etc/f.conf\000loglevel\000debug\000env\000VALKEY_CONF__loglevel\000" | envconf_summary VALKEY')
expect_contains "  ...winner shown" "${out}" "loglevel = debug"
case "${out}" in
*notice*) bad "  ...the overridden value must not appear" "${out}" ;;
*) ok "  ...the overridden value does not appear" ;;
esac
# `source=mounted`, not bare "mounted" -- the precedence footer names every
# layer, so the loose match was matching its own explanation.
case "${out}" in
*"source=mounted"*) bad "  ...the losing source must not appear" "${out}" ;;
*) ok "  ...the losing source does not appear" ;;
esac

# A `_FILE` secret may hold a newline, and a curated value need not refuse one.
# Either must stay inside its own field, not slide into the next row's columns.
out=$(run "summary keeps its rows over a newline in a value" 0 \
	'printf "api_key\000abc\nzz9tail\000env\000X\000b\0002\000env\000y\000" | envconf_summary VALKEY')
case "${out}" in
*zz9tail*) bad "  ...the secret's second line must not appear" "${out}" ;;
*) ok "  ...the secret's second line does not appear" ;;
esac
expect_contains "  ...the next row is intact" "${out}" "b = 2"

# Distinct keys are all kept; the collapse is per key, not a last-wins filter.
out=$(run "summary keeps distinct keys" 0 \
	'printf "a\0001\000baked\000x\000b\0002\000env\000y\000" | envconf_summary VALKEY')
expect_contains "  ...first" "${out}" "a = 1"
expect_contains "  ...second" "${out}" "b = 2"

# The quoter is shared with the curated path; both must agree.
out=$(run "quoter wraps a value with spaces" 0 'envconf_quote_valkeyconf "two words"')
expect_equals "  ...quoted" "${out}" '"two words"'
out=$(run "quoter leaves a plain value bare" 0 'envconf_quote_valkeyconf simple')
expect_equals "  ...bare" "${out}" "simple"
out=$(run "quoter escapes an embedded quote" 0 'envconf_quote_valkeyconf "a\"b"')
expect_equals "  ...escaped" "${out}" '"a\"b"'

out=$(run "summary prints the precedence line" 0 \
	'printf "" | envconf_summary VALKEY')
expect_contains "  ...precedence" "${out}" "baked < mounted < env"

# An image whose layers are not baked/mounted/env says so. Both defaults are
# claims about the image, and both are false for `caddy`.
out=$(run "summary takes an alternate header and footer" 0 \
	'printf "" | envconf_summary caddy "" "effective configuration" "precedence: image default < environment"')
expect_contains "  ...header" "${out}" "caddy: effective configuration"
expect_contains "  ...footer" "${out}" "precedence: image default < environment"
case "${out}" in
*"non-default"*) bad "  ...must not print the default header" "${out}" ;;
*) ok "  ...the default header does not appear" ;;
esac
case "${out}" in
*"baked < mounted"*) bad "  ...must not print the default footer" "${out}" ;;
*) ok "  ...the default footer does not appear" ;;
esac

# An empty override is not an override: it falls back rather than printing a
# blank line where the header was.
out=$(run "an empty header override keeps the default" 0 \
	'printf "" | envconf_summary VALKEY "" ""')
expect_contains "  ...default header" "${out}" "effective non-default settings"

# --- the pgconf renderer ---------------------------------------------------

# Every value goes through printf's %s rather than into the format string:
# `printf "k\0200\0"` reads `\020` as an octal escape and silently emits one
# byte where two fields were meant.
out=$(run "pgconf renders parameter = 'value'" 0 \
	'printf "work_mem\0%s\0" "32MB" | envconf_render pgconf')
expect_contains "  ...quoted form" "${out}" "work_mem = '32MB'"

# Postgres accepts a quoted literal for every parameter type, and the shipped
# image already published this form -- the retrofit must not change it.
out=$(run "a numeric value is quoted too" 0 \
	'printf "max_connections\0%s\0" "200" | envconf_render pgconf')
expect_contains "  ...still quoted" "${out}" "max_connections = '200'"

out=$(run "a single quote is doubled" 0 \
	'printf "log_line_prefix\0%s\0" "it'"'"'s" | envconf_render pgconf')
expect_contains "  ...doubled, not escaped" "${out}" "log_line_prefix = 'it''s'"

# A backslash is literal in postgresql.conf; escaping it would change the value.
out=$(run "a backslash is left alone" 0 \
	'printf "log_line_prefix\0%s\0" "a\\b" | envconf_render pgconf')
expect_contains "  ...one backslash" "${out}" 'a\b'

out=$(run "a tab survives the NUL wire format" 0 \
	'printf "search_path\0%s\0" "$(printf "a\tb")" | envconf_render pgconf')
expect_contains "  ...tab intact" "${out}" "$(printf "search_path = 'a\tb'")"

out=$(run "keyvalue still refuses" 1 'printf "" | envconf_render keyvalue')
expect_contains "  ...names the reason" "${out}" "ships with its first consumer"

# --- the pgbouncerconf renderer --------------------------------------------

# PgBouncer's parser has no quoting -- section names are between `[` and `]`,
# `;` or `#` starts a comment, and everything after the `=` is the value -- so
# nothing is quoted and nothing is escaped. The form is what the server reads,
# not a convention this repo is free to improve on.
out=$(run "pgbouncerconf renders key = value" 0 \
	'printf "pool_mode\0%s\0" "transaction" | envconf_render pgbouncerconf')
expect_contains "  ...bare" "${out}" "pool_mode = transaction"

out=$(run "a value with a space is not quoted" 0 \
	'printf "server_reset_query\0%s\0" "DISCARD ALL" | envconf_render pgbouncerconf')
expect_contains "  ...as-is" "${out}" "server_reset_query = DISCARD ALL"

# `*` is the fallback database key and the image's own default DB_NAME, so a
# refusal that caught it would refuse the default configuration.
out=$(run "a value of * renders" 0 \
	'printf "dbname\0%s\0" "*" | envconf_render pgbouncerconf')
expect_contains "  ...star survives" "${out}" "dbname = *"

out=$(run "a tab survives the NUL wire format" 0 \
	'printf "listen_addr\0%s\0" "$(printf "127.0.0.1\t::1")" | envconf_render pgbouncerconf')
expect_contains "  ...tab intact" "${out}" "$(printf "listen_addr = 127.0.0.1\t::1")"

out=$(run "a value containing [ is refused" 1 \
	'printf "listen_addr\0%s\0" "[evil]" | envconf_render pgbouncerconf')
expect_contains "  ...names the key" "${out}" "listen_addr"
expect_contains "  ...says why" "${out}" "opens a section"

out=$(run "a value starting with %include is refused" 1 \
	'printf "auth_file\0%s\0" "%include /etc/passwd" | envconf_render pgbouncerconf')
expect_contains "  ...names the key" "${out}" "auth_file"
expect_contains "  ...says why" "${out}" "%include"

# The renderer is the only place this can be caught at all: `tr` makes the
# delimiter and an embedded newline the same byte, so what is visible is a
# stream that stops pairing, not the value that caused it. Which field is left
# unpaired depends on where the newline was, so the assertion is on the reason
# and not on a name.
out=$(run "a value holding a newline is refused" 1 \
	'printf "listen_addr\0%s\0" "$(printf "a\nb")" | envconf_render pgbouncerconf')
expect_contains "  ...says why" "${out}" "a value holding a newline"

# The refusals are a property of the value, not of this renderer: the image
# writes curated values into the same file by another road, and a database name
# is a key there rather than a value.
out=$(run "the ini value refusal is usable on its own" 1 \
	'envconf_refuse_ini_value PGBOUNCER_DB_NAME "[evil"')
expect_contains "  ...names the label" "${out}" "PGBOUNCER_DB_NAME"
run "an ordinary value passes the ini check" 0 \
	'envconf_refuse_ini_value PGBOUNCER_DB_HOST db.internal' >/dev/null
run "an empty value passes the ini check" 0 \
	'envconf_refuse_ini_value PGBOUNCER_DB_NAME ""' >/dev/null

# --- reading a postgresql.conf layer ---------------------------------------

cat >"${TMP}/pg.conf" <<'PGCONF'
# a comment
   # an indented comment

max_connections = 100
work_mem 32MB
shared_buffers='256MB'
lc_messages = 'en_US.utf8'              # locale for system error messages
log_line_prefix = '%m [%p] #not-a-comment'
weird_quotes = 'it''s fine'
Mixed_Case = on
cron.log_run = on
include_dir = '/etc/postgresql/conf.d'
PGCONF

out=$(run "scan emits quads for every assignment" 0 \
	'envconf_scan_pgconf "'"${TMP}"'/pg.conf" baked /etc/postgresql.conf | tr "\0" "\n"')
expect_contains "  ...plain key" "${out}" "max_connections"
# `=` is optional in Postgres's own parser.
expect_contains "  ...no equals sign needed" "${out}" "32MB"
expect_contains "  ...quoted value unquoted" "${out}" "256MB"
# A `#` inside quotes is data. The shipped file has exactly this case.
expect_contains "  ...hash inside quotes kept" "${out}" "%m [%p] #not-a-comment"
# ...and a trailing comment outside quotes is not.
expect_contains "  ...trailing comment dropped" "${out}" "en_US.utf8"
case "${out}" in
*"locale for system"*) bad "  ...comment text must not appear" "${out}" ;;
*) ok "  ...comment text does not appear" ;;
esac
expect_contains "  ...doubled quote collapsed" "${out}" "it's fine"
# Parameter names are case-insensitive to Postgres.
expect_contains "  ...key lowered" "${out}" "mixed_case"
expect_contains "  ...dotted GUC read" "${out}" "cron.log_run"
expect_contains "  ...source attributed" "${out}" "baked"

out=$(run "scan of a missing file is empty, not fatal" 0 \
	'envconf_scan_pgconf "'"${TMP}"'/nope.conf" baked x | wc -c')
expect_contains "  ...zero bytes" "${out}" "0"

# The summary's own dedupe decides which layer won, so the scan must report
# both occurrences rather than picking one.
printf 'work_mem = 4MB\nwork_mem = 8MB\n' >"${TMP}/dup.conf"
out=$(run "a key set twice in one file yields two quads" 0 \
	'envconf_scan_pgconf "'"${TMP}"'/dup.conf" baked x | tr "\0" "\n" | grep -c work_mem')
expect_contains "  ...two rows" "${out}" "2"

# --- newline refusal outside envconf_collect -------------------------------

# Spec 0001 row 14 for images that never call envconf_collect. `caddy` substitutes
# values into a Caddyfile, where a newline is a second directive rather than a
# corrupt record.
out=$(run "a newline-bearing value is refused by name" 1 \
	'envconf_refuse_newline CADDY_EDGE_ADDRESS "$(printf ":8080\nrespond 200")"')
expect_contains "  ...names the variable" "${out}" "CADDY_EDGE_ADDRESS contains a newline"

out=$(run "a carriage return is refused too" 1 \
	'envconf_refuse_newline X "$(printf "a\rb")"')
expect_contains "  ...says carriage return" "${out}" "carriage return"

run "an ordinary value passes" 0 'envconf_refuse_newline X ":8080"' >/dev/null
run "an empty value passes" 0 'envconf_refuse_newline X ""' >/dev/null

# --- the unknown-name warning's remediation --------------------------------

out=$(VALKEY_NOPE=1 run "unknown name warns with the passthrough remedy by default" 0 \
	'envconf_warn_unknown VALKEY "VALKEY_KNOWN"')
expect_contains "  ...points at the channel" "${out}" "VALKEY_CONF__<directive>"

# An image with no passthrough channel must not be told to use one.
out=$(CADDY_NOPE=1 run "the remediation is overridable" 0 \
	'envconf_warn_unknown CADDY "CADDY_KNOWN" "this image has no passthrough channel"')
expect_contains "  ...uses the image's text" "${out}" "this image has no passthrough channel"
case "${out}" in
*"CADDY_CONF__<directive>"*) bad "  ...must not offer the channel" "${out}" ;;
*) ok "  ...does not offer the channel" ;;
esac

# --- result ---------------------------------------------------------------

PASS=$(wc -l <"${TMP}/.pass" | tr -d ' ')
FAIL=$(wc -l <"${TMP}/.fail" | tr -d ' ')

echo
echo "passed ${PASS}, failed ${FAIL}"
[ "${FAIL}" -eq 0 ] || exit 1
