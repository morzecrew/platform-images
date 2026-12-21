#!/usr/bin/env bash
# Checks crypto-census.py against a fixture rootfs built from synthetic files:
# Go build info laid out as debug/buildinfo reads it, an OpenSSL and a LibreSSL
# banner, an ELF that links libssl, a rustls registry path, a JDK release file
# two 64-bit Mach-O files and a PE file. See Spec 0006 row 5 (the facts), Spec 0006 row 6
# (the policy) and Spec 0007 row 1 and row 2 (--warn-expired, Mach-O and PE).
#
# Invoked as: test-crypto-census.sh
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SCRIPT="${HERE}/crypto-census.py"
WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

# One rootfs with every case, and a second with only the cases that must not
# be violations: tlssecpmlkem=0 alone, truncated and unaligned build info.
python3 -I - "${WORK}/full" "${WORK}/clean" <<'PY'
import os, struct, sys

full, clean = sys.argv[1], sys.argv[2]
ELF64 = b"\x7fELF\x02\x01\x01" + bytes(9)

def uvarint(n):
    out = b""
    while n >= 0x80:
        out += bytes([n & 0x7F | 0x80])
        n >>= 7
    return out + bytes([n])

def buildinfo(version, godebug, main, truncated=False):
    # The 32-byte build-info header, pointer size 8, flags 0x02 (inline), and
    # the two varint-prefixed strings from byte 32. The module info sits
    # between two 16-byte sentinels and ends in "\n". The main package sits
    # below the main module, as xray's ./main does.
    text = f"path\t{main}/cmd\nmod\t{main}\t(devel)\t\n"
    if godebug:
        text += f"build\tDefaultGODEBUG={godebug}\n"
    mod = b"\x30\x77\xaf\x0c\x92\x74\x08\x02\x41\xe1\xc1\x07\xe6\xd6\x18\xe6" + text.encode() \
        + b"\xf9\x32\x43\x31\x86\x18\x20\x72\x00\x82\x42\x10\x41\x16\xd8\xf2"
    blob = b"\xff Go buildinf:" + bytes([8, 0x02]) + bytes(16)
    # Truncated: the file ends five bytes inside the module string. What is
    # left still ends in the sentinel, so only the length check can refuse it.
    return blob + uvarint(len(version)) + version.encode() + uvarint(len(mod) + 5 * truncated) + mod

def go_elf(version, godebug, main, aligned=True, truncated=False, decoy=None):
    # An ELF header, then the build info at a 16-byte-aligned offset (or 3
    # past one). Only the "whole" decoy gives the file section headers, and
    # only the "sectionless" one program headers.
    data = bytearray(ELF64 + bytes(48 + 4096))
    if decoy == "broken":
        # The magic as a string in rodata, as debug/buildinfo's importers carry
        # it: aligned, with a header that reads, but no sentinels around its
        # second string. The real header follows it.
        data += b"\xff Go buildinf:" + bytes([8, 0x02]) + bytes(16) + uvarint(5) + b"go1.x" \
            + uvarint(40) + b"x" * 40
    elif decoy in ("whole", "sectionless"):
        # Another binary's build info, earlier in the file and parsing in full,
        # as one embedded with go:embed would be. It claims Go's defaults, and
        # only .go.buildinfo, or without section headers the writable PT_LOAD
        # segment, says which build info is this binary's.
        rodata = len(data)
        data += buildinfo(version, "", "example.com/embedded")
    data += bytes(-len(data) % 16)
    data += bytes(-len(data) % 16 + (0 if aligned else 3))
    start = len(data)
    data += buildinfo(version, godebug, main, truncated)
    if decoy == "whole":
        names = b"\x00.shstrtab\x00.go.buildinfo\x00"
        table = len(data)
        data += names + bytes(-(len(data) + len(names)) % 8)
        shoff = len(data)
        data += bytes(64)
        data += struct.pack("<IIQQQQIIQQ", 11, 1, 3, 0, start, table - start, 0, 0, 32, 0)
        data += struct.pack("<IIQQQQIIQQ", 1, 3, 0, 0, table, len(names), 0, 0, 1, 0)
        struct.pack_into("<Q", data, 0x28, shoff)
        struct.pack_into("<HHH", data, 0x3A, 64, 3, 2)
    if decoy == "sectionless":
        # A read-only, then a read-write PT_LOAD, as the linker lays them out.
        end = len(data)
        data += bytes(-len(data) % 8)
        phoff = len(data)
        data += struct.pack("<IIQQQQQQ", 1, 4, rodata, 0, 0, start - rodata, start - rodata, 16)
        data += struct.pack("<IIQQQQQQ", 1, 6, start, 0, 0, end - start, end - start, 16)
        struct.pack_into("<Q", data, 0x20, phoff)
        struct.pack_into("<HH", data, 0x36, 56, 2)
    return bytes(data)

def macho(godebug, main, section=True):
    # A 64-bit Mach-O: the header, one LC_SEGMENT_64 (__DATA) holding a
    # __go_buildinfo section_64, then an OpenSSL banner, which the census must
    # not read from a Mach-O. With the section, another binary's complete
    # build info sits earlier in the file and claims tlsmlkem=0, so only the
    # section says which is this binary's. Without it there is no load
    # command and no decoy, and the whole file is searched.
    cmd = 72 + 80 if section else 0
    data = bytearray(b"\xcf\xfa\xed\xfe" + struct.pack("<7I", 0x0100000C, 0, 2, int(section), cmd, 0, 0) + bytes(cmd))
    data += b"OpenSSL 3.5.9 30 Sep 2026\x00"
    data += bytes(-len(data) % 16)
    if section:
        data += buildinfo("go1.27.4", "tlsmlkem=0", "example.com/embedded")
        data += bytes(-len(data) % 16)
    start = len(data)
    real = buildinfo("go1.27.4", godebug, main)
    data += real
    if section:
        data[32 : 32 + cmd] = struct.pack("<II16sQQQQiiII", 0x19, cmd, b"__DATA", 0, 0, start, len(real), 3, 3, 1, 0) \
            + struct.pack("<16s16sQQ8I", b"__go_buildinfo", b"__DATA", 0, len(real), start, 4, 0, 0, 0, 0, 0, 0)
    return bytes(data)

def pe(godebug, main):
    # A PE file: the DOS header pointing at the PE header, one section, an
    # OpenSSL banner the census must not read from it, another binary's build
    # info claiming tlsmlkem=0, then this one's in the writable data section
    # the section table names.
    data = bytearray(b"MZ" + bytes(0x3A) + struct.pack("<I", 0x40))
    data += b"PE\x00\x00" + struct.pack("<HHIIIHH", 0x8664, 1, 0, 0, 0, 0, 0x22) + bytes(40)
    data += b"OpenSSL 3.5.9 30 Sep 2026\x00"
    data += bytes(-len(data) % 16)
    data += buildinfo("go1.27.4", "tlsmlkem=0", "example.com/embedded")
    data += bytes(-len(data) % 16)
    start = len(data)
    real = buildinfo("go1.27.4", godebug, main)
    data += real
    data[0x58 : 0x58 + 40] = struct.pack("<8sIIIIIIHHI", b".data", len(real), 0x1000, len(real), start, 0, 0, 0, 0, 0xC0000040)
    return bytes(data)

def linker():
    # A minimal ELF64 whose .dynamic names libssl.so.3 and libc.so.6.
    dynstr = b"\x00libssl.so.3\x00libc.so.6\x00"
    dynamic = struct.pack("<qQqQqQ", 1, 1, 1, 13, 0, 0)
    shoff = 96 + len(dynamic)
    header = ELF64 + struct.pack("<HHIQQQIHHHHHH", 2, 62, 1, 0, 0, shoff, 0, 64, 0, 0, 64, 3, 0)
    body = header + dynstr + bytes(96 - 64 - len(dynstr)) + dynamic
    sections = bytes(64)
    sections += struct.pack("<IIQQQQIIQQ", 0, 3, 0, 0, 64, len(dynstr), 0, 0, 1, 0)
    sections += struct.pack("<IIQQQQIIQQ", 0, 6, 0, 0, 96, len(dynamic), 1, 0, 8, 16)
    return body + sections

def write(root, path, data):
    full_path = os.path.join(root, path)
    os.makedirs(os.path.dirname(full_path), exist_ok=True)
    with open(full_path, "wb") as f:
        f.write(data)

both = {
    "usr/bin/go-secp-off": go_elf("go1.27.4", "tlssecpmlkem=0", "example.com/secp"),
    "usr/bin/go-default": go_elf("go1.27.4", "multipathtcp=0,x509usepolicies=0", "example.com/default"),
    "usr/bin/go-truncated": go_elf("go1.27.4", "tlsmlkem=0", "example.com/cut", truncated=True),
    "usr/bin/go-unaligned": go_elf("go1.27.4", "tlsmlkem=0", "example.com/skew", aligned=False),
}
only_full = {
    "usr/bin/go-mlkem-off": go_elf("go1.27.4", "multipathtcp=0,tlsmlkem=0", "example.com/off"),
    "usr/bin/go-old": go_elf("go1.23.4", "", "example.com/old"),
    "usr/bin/go-decoy": go_elf("go1.27.4", "tlsmlkem=0", "example.com/decoy", decoy="broken"),
    "usr/bin/go-embeds": go_elf("go1.27.4", "tlsmlkem=0", "example.com/embeds", decoy="whole"),
    "usr/bin/go-sectionless": go_elf("go1.27.4", "tlsmlkem=0", "example.com/bare", decoy="sectionless"),
    "usr/local/bin/go-macho": macho("tlssecpmlkem=0", "example.com/macho"),
    "usr/local/bin/go-macho-bare": macho("tlssecpmlkem=0", "example.com/macho-bare", section=False),
    "go-pe.exe": pe("tlssecpmlkem=0", "example.com/pe"),
    "usr/lib/libcrypto.so.3": ELF64 + bytes(64) + b"OpenSSL 3.5.9 30 Sep 2026\x00",
    "usr/lib/libtls.so": ELF64 + bytes(64) + b"LibreSSL 4.0.0\x00",
    "usr/bin/linker": linker(),
    "usr/bin/rusty": ELF64 + bytes(64)
        + b"/cargo/registry/src/index.crates.io-1949cf8c6b5b557f/rustls-0.23.46/src/conn.rs\x00",
    "usr/share/doc/notes.txt": b"\xff Go buildinf:" + bytes([8, 0x02]) + bytes(64),
    "opt/java/openjdk/release": b'JAVA_VERSION="25.0.5"\nIMPLEMENTOR="Eclipse Adoptium"\n',
}
for path, data in {**both, **only_full}.items():
    write(full, path, data)
for path, data in both.items():
    write(clean, path, data)
os.symlink("go-mlkem-off", os.path.join(full, "usr/bin/go-link"))
PY

exceptions() {
	# exceptions <file> <target:path:review_by>...
	local out="$1"
	shift
	python3 -I - "${out}" "$@" <<'PY'
import json, sys
rows = [arg.split(":") for arg in sys.argv[2:]]
json.dump({"exceptions": [{"target": t, "path": p, "reason": "fixture", "review_by": d} for t, p, d in rows]},
          open(sys.argv[1], "w"))
PY
}

# run <name> <expected exit> <rootfs> [census args...]: the report is
# ${WORK}/report-<name>.json, apart from the exceptions files a run may share a name with
run() {
	local name="$1" want="$2" rootfs="$3"
	shift 3
	local rc=0
	python3 -I "${SCRIPT}" "${rootfs}" --target t --platform linux/amd64 \
		--out "${WORK}/report-${name}.json" "$@" >"${WORK}/${name}.out" 2>&1 || rc=$?
	[ "${rc}" = "${want}" ] || { cat "${WORK}/${name}.out" >&2; fail "${name}: exit ${rc}, expected ${want}"; }
}

# check <name> <label> <python expression>: r is the report, go maps path to record
check() {
	python3 -I -c "
import json, sys
r = json.load(open(sys.argv[1]))
go = {g['path']: g for g in r['go']}
violations = sorted(v['path'] for v in r['policy']['violations'])
applied = sorted(e['path'] for e in r['policy']['exceptions_applied'])
expired = sorted(e['path'] for e in r['policy']['expired'])
sys.exit(0 if (${3}) else 1)" "${WORK}/report-${1}.json" || fail "${1}: ${2}"
}

# --- Spec 0006 row 5: the facts --------------------------------------------------

run facts 1 "${WORK}/full"
check facts "the header" "r['schema'] == 'morze.crypto-capability.v1' and r['target'] == 't' and r['platform'] == 'linux/amd64'"
check facts "tlsmlkem=0 turns both off" \
	"go['/usr/bin/go-mlkem-off'] | {} == dict(go['/usr/bin/go-mlkem-off'], hybrid_kex_default='off', secp_hybrids_default='off', go='go1.27.4', main='example.com/off', tls_godebug={'tlsmlkem': '0'})"
check facts "tlssecpmlkem=0 alone leaves X25519MLKEM768 on" \
	"go['/usr/bin/go-secp-off']['hybrid_kex_default'] == 'on' and go['/usr/bin/go-secp-off']['secp_hybrids_default'] == 'off'"
check facts "neither key: both on, and only tls and x509 keys are kept" \
	"go['/usr/bin/go-default']['hybrid_kex_default'] == 'on' and go['/usr/bin/go-default']['secp_hybrids_default'] == 'on' and go['/usr/bin/go-default']['tls_godebug'] == {'x509usepolicies': '0'}"
check facts "an aligned magic that does not parse is passed over for the real header" \
	"go['/usr/bin/go-decoy']['hybrid_kex_default'] == 'off' and go['/usr/bin/go-decoy']['main'] == 'example.com/decoy'"
check facts "only .go.buildinfo is read when the ELF has one" \
	"go['/usr/bin/go-embeds']['hybrid_kex_default'] == 'off' and go['/usr/bin/go-embeds']['main'] == 'example.com/embeds'"
check facts "without section headers, only the writable PT_LOAD segment is read" \
	"go['/usr/bin/go-sectionless']['hybrid_kex_default'] == 'off' and go['/usr/bin/go-sectionless']['main'] == 'example.com/bare'"
check facts "Go before 1.24 has no X25519MLKEM768" \
	"go['/usr/bin/go-old']['hybrid_kex_default'] == 'off' and go['/usr/bin/go-old']['secp_hybrids_default'] == 'off'"
for cut in truncated unaligned; do
	check facts "${cut} build info is unknown, never on" \
		"go['/usr/bin/go-${cut}']['hybrid_kex_default'] == 'unknown' and go['/usr/bin/go-${cut}']['secp_hybrids_default'] == 'unknown' and go['/usr/bin/go-${cut}']['go'] is None"
done
check facts "a Mach-O's __go_buildinfo section is read, not an earlier build info" \
	"go['/usr/local/bin/go-macho'] | {} == dict(go['/usr/local/bin/go-macho'], hybrid_kex_default='on', secp_hybrids_default='off', main='example.com/macho')"
check facts "a Mach-O without the section is searched whole" \
	"go['/usr/local/bin/go-macho-bare']['secp_hybrids_default'] == 'off' and go['/usr/local/bin/go-macho-bare']['main'] == 'example.com/macho-bare'"
check facts "a PE file's writable data section is read, not an earlier build info" \
	"go['/go-pe.exe'] | {} == dict(go['/go-pe.exe'], hybrid_kex_default='on', secp_hybrids_default='off', main='example.com/pe')"
check facts "a symlink and a file neither ELF, Mach-O nor PE are not read" "'/usr/bin/go-link' not in go and '/usr/share/doc/notes.txt' not in go and len(go) == 12"
check facts "the OpenSSL and LibreSSL banners, none read from a Mach-O or a PE file" \
	"sorted((x['path'], x['banner']) for x in r['tls_libraries']) == [('/usr/lib/libcrypto.so.3', 'OpenSSL 3.5.9'), ('/usr/lib/libtls.so', 'LibreSSL 4.0.0')]"
check facts "only the ELF whose NEEDED names libssl links it" "r['ssl_linkers'] == ['/usr/bin/linker']"
check facts "the rustls crate" "r['rust_tls_crates'] == {'/usr/bin/rusty': ['rustls-0.23.46']}"
check facts "the JDK release file" \
	"r['java'] == {'path': '/opt/java/openjdk/release', 'JAVA_VERSION': '25.0.5', 'IMPLEMENTOR': 'Eclipse Adoptium'}"
echo "ok: the census reports each fact, and unknown where build info cannot be read"

# --- Spec 0006 row 6: the policy -------------------------------------------------

check facts "without exceptions, each binary with hybrid off is a violation" \
	"violations == ['/usr/bin/go-decoy', '/usr/bin/go-embeds', '/usr/bin/go-mlkem-off', '/usr/bin/go-old', '/usr/bin/go-sectionless'] and applied == []"
grep -q 'FAIL: Spec 0006 row 6: t /usr/bin/go-mlkem-off' "${WORK}/facts.out" || fail "the violation is not printed"

exceptions "${WORK}/current.json" t:/usr/bin/go-mlkem-off:2999-12-31 t:/usr/bin/go-old:2999-12-31 \
	t:/usr/bin/go-decoy:2999-12-31 t:/usr/bin/go-embeds:2999-12-31 t:/usr/bin/go-sectionless:2999-12-31
run excepted 0 "${WORK}/full" --exceptions "${WORK}/current.json"
check excepted "current exceptions are applied" \
	"violations == [] and applied == ['/usr/bin/go-decoy', '/usr/bin/go-embeds', '/usr/bin/go-mlkem-off', '/usr/bin/go-old', '/usr/bin/go-sectionless']"

exceptions "${WORK}/expired.json" t:/usr/bin/go-mlkem-off:2000-01-01 t:/usr/bin/go-old:2999-12-31 \
	t:/usr/bin/go-decoy:2999-12-31 t:/usr/bin/go-embeds:2999-12-31 t:/usr/bin/go-sectionless:2999-12-31
run expired 1 "${WORK}/full" --exceptions "${WORK}/expired.json"
check expired "an exception past its date does not apply" \
	"violations == ['/usr/bin/go-mlkem-off'] and applied == ['/usr/bin/go-decoy', '/usr/bin/go-embeds', '/usr/bin/go-old', '/usr/bin/go-sectionless'] and expired == []"

exceptions "${WORK}/other.json" other:/usr/bin/go-mlkem-off:2999-12-31 other:/usr/bin/go-old:2999-12-31 \
	other:/usr/bin/go-decoy:2999-12-31 other:/usr/bin/go-embeds:2999-12-31 other:/usr/bin/go-sectionless:2999-12-31
run other 1 "${WORK}/full" --exceptions "${WORK}/other.json"
check other "an exception names its target" "violations == ['/usr/bin/go-decoy', '/usr/bin/go-embeds', '/usr/bin/go-mlkem-off', '/usr/bin/go-old', '/usr/bin/go-sectionless']"

run clean 0 "${WORK}/clean"
check clean "tlssecpmlkem=0 alone and unknown build info are not violations" "violations == [] and len(go) == 4"

exceptions "${WORK}/stale.json" t:/usr/bin/gone:2000-01-01
run stale 1 "${WORK}/clean" --exceptions "${WORK}/stale.json"
check stale "an exception past its date is a violation even when nothing matches it" "violations == ['/usr/bin/gone']"
echo "ok: hybrid off fails unless a current exception for the target names the binary"

# --- Spec 0007 row 1: --warn-expired -----------------------------------------------

run warned 0 "${WORK}/full" --exceptions "${WORK}/expired.json" --warn-expired
check warned "an exception past its date is recorded as expired, not a violation" \
	"violations == [] and expired == ['/usr/bin/go-mlkem-off'] and applied == ['/usr/bin/go-decoy', '/usr/bin/go-embeds', '/usr/bin/go-old', '/usr/bin/go-sectionless']"
grep -q 'WARN: Spec 0006 row 6: t /usr/bin/go-mlkem-off: its exception.s review date 2000-01-01 has passed' "${WORK}/warned.out" ||
	fail "the expired exception is not printed as WARN"
run warned-unnamed 1 "${WORK}/full" --exceptions "${WORK}/other.json" --warn-expired
check warned-unnamed "hybrid off with no exception still fails" \
	"violations == ['/usr/bin/go-decoy', '/usr/bin/go-embeds', '/usr/bin/go-mlkem-off', '/usr/bin/go-old', '/usr/bin/go-sectionless'] and expired == []"
run warned-stale 0 "${WORK}/clean" --exceptions "${WORK}/stale.json" --warn-expired
check warned-stale "an expired exception that matches nothing only warns" "violations == [] and expired == ['/usr/bin/gone']"
echo "ok: with --warn-expired an expired exception warns, and hybrid off with none still fails"

printf '{"exceptions": [{"target": "t", "path": "/x", "reason": "r"}]}' >"${WORK}/no-date.json"
run no-date 2 "${WORK}/clean" --exceptions "${WORK}/no-date.json"
printf '{"exceptions": [{"target": "t", "path": "/x", "reason": "r", "review_by": "soon"}]}' >"${WORK}/bad-date.json"
run bad-date 2 "${WORK}/clean" --exceptions "${WORK}/bad-date.json"
echo "ok: an exception without an ISO review date is refused"

echo "PASS: crypto census"
