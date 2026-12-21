#!/usr/bin/env python3
"""Static crypto census of one exported image rootfs. See Spec 0006 row 5 and row 6,
and Spec 0007 row 1 and row 2.

Reads files and runs none of them. Writes one `morze.crypto-capability.v1`
JSON document: each Go binary's TLS defaults as its build info records them,
the OpenSSL and LibreSSL banners each ELF carries, which ELFs link libssl or
libcrypto, the Rust TLS crates each names, and the JDK `release` file. From a
64-bit Mach-O or a PE file it reads Go build info alone. It states facts, never a verdict
about quantum safety.

Exits 1 when Spec 0006 row 6's policy finds a violation: a Go binary whose default turns
X25519MLKEM768 off and that no exception names, or an exception for this
target past its review date.
With --warn-expired, an exception past its review date is printed as WARN and
recorded under policy.expired instead, and still covers the binary it names.
Exits 2 on a bad argument or exceptions file.

usage: crypto-census.py ROOTFS --target T --platform P --out FILE
                        [--exceptions FILE] [--image-id ID] [--warn-expired]
"""

import argparse
import datetime
import json
import os
import re
import stat
import struct
import sys

GO_MAGIC = b"\xff Go buildinf:"
MACHO64 = b"\xcf\xfa\xed\xfe"  # MH_MAGIC_64, little-endian
PE = b"MZ"  # a Windows executable or DLL: its DOS header
OPENSSL = re.compile(rb"OpenSSL (\d+\.\d+\.\d+[a-z]?)(?:[-+][\w.]+)? +\d{1,2} [A-Z][a-z]{2} \d{4}")
LIBRESSL = re.compile(rb"LibreSSL (\d+\.\d+\.\d+)\x00")
CRATE = re.compile(
    rb"(?:index\.crates\.io|github\.com)-[0-9a-f]{16}/"
    rb"((?:rustls|rustls-webpki|rustls-post-quantum|aws-lc-rs|aws-lc-sys|aws-lc-fips-sys"
    rb"|ring|openssl|openssl-sys|native-tls|boring|boring-sys|s2n-tls)-\d+\.\d+\.\d+(?:-[\w.]+)?)/"
)
SSL_LIBRARY = re.compile(r"lib(ssl|crypto)\.so")


def uvarint(data, pos):
    """encoding/binary.Uvarint: (value, next position), or (None, pos)."""
    value = shift = 0
    while pos < len(data) and shift < 64:
        byte = data[pos]
        pos += 1
        value |= (byte & 0x7F) << shift
        if byte < 0x80:
            return value, pos
        shift += 7
    return None, pos


def go_buildinfo(data):
    """Go's build info, laid out as debug/buildinfo reads it: None when the
    file carries no magic, {} when no aligned copy of it parses, else
    {"go": version, "modinfo": text}.

    It searches where Go's reader does (go_section): the magic, a whole
    header or another binary's build info can sit elsewhere in the file, as a
    string or an embedded file, and claim defaults this binary does not have.
    The 32-byte header sits at a 16-byte-aligned offset: the magic,
    the pointer size at byte 14 and the flags at 15. With flags & 0x02, the
    inline format every Go 1.18+ binary writes, the version and the module info
    follow from byte 32 as varint-prefixed strings, the module info wrapped in
    two 16-byte sentinels. A copy that does not parse is passed over for the
    next."""
    if GO_MAGIC not in data:
        return None
    start, end = go_section(data)
    i = data.find(GO_MAGIC, start, end)
    while i >= 0:
        if i % 16 == 0:
            info = go_header(data, i)
            if info:
                return info
        i = data.find(GO_MAGIC, i + 1, end)
    return {}


def go_section(data):
    """The file range debug/buildinfo searches: the ELF's .go.buildinfo
    section, else its first PT_LOAD segment that is writable and not
    executable; a Mach-O's __go_buildinfo section; a PE file's first writable
    data section. The whole file only when the file has none of those, or its
    headers cannot be read."""
    if data[:2] == PE:
        try:
            for characteristics, offset, size in pe_sections(data):
                # IMAGE_SCN_CNT_INITIALIZED_DATA and IMAGE_SCN_MEM_WRITE
                if characteristics & 0x80000040 == 0x80000040:
                    return offset, offset + size
        except (struct.error, IndexError, ValueError):
            pass
        return 0, len(data)
    if data[:4] == MACHO64:
        try:
            for name, offset, size in macho_sections(data):
                if name == b"__go_buildinfo":
                    return offset, offset + size
        except (struct.error, IndexError, ValueError):
            pass
        return 0, len(data)
    try:
        _, _, sections, names = elf_sections(data)
        for section in sections:
            start = names + section[0]
            if data[start : data.index(b"\x00", start)] == b".go.buildinfo":
                return section[4], section[4] + section[5]
    except (struct.error, IndexError, ValueError):
        pass
    try:
        for kind, flags, offset, size in elf_segments(data):
            if kind == 1 and flags & 3 == 2:  # PT_LOAD; PF_W without PF_X
                return offset, offset + size
    except (struct.error, IndexError, ValueError):
        pass
    return 0, len(data)


def go_header(data, i):
    """The build info whose header starts at i, or None."""
    if len(data) - i < 32 or not data[i + 15] & 0x02:
        return None
    pos, fields = i + 32, []
    for _ in range(2):
        size, pos = uvarint(data, pos)
        if size is None or pos + size > len(data):
            return None
        fields.append(data[pos : pos + size])
        pos += size
    version, modinfo = fields
    if len(modinfo) < 33 or modinfo[-17:-16] != b"\n":
        return None
    return {"go": version.decode("utf-8", "replace"), "modinfo": modinfo[16:-16].decode("utf-8", "replace")}


def go_facts(path, info):
    """One Go binary's record. X25519MLKEM768 is on by default from Go 1.24
    unless DefaultGODEBUG has tlsmlkem=0; SecP256r1MLKEM768 and
    SecP384r1MLKEM1024 from Go 1.26 unless it has tlsmlkem=0 or
    tlssecpmlkem=0 (crypto/tls.defaultCurveEnabled)."""
    record = {"path": path, "go": None, "main": None, "tls_godebug": None,
              "hybrid_kex_default": "unknown", "secp_hybrids_default": "unknown"}
    if not info:
        return record
    godebug = {}
    for line in info["modinfo"].splitlines():
        field = line.split("\t")
        # `mod` is the main module; `path`, the main package, can sit below it.
        if field[0] == "mod" and len(field) > 1:
            record["main"] = field[1]
        elif field[0] == "build" and len(field) > 1 and field[1].startswith("DefaultGODEBUG="):
            pairs = field[1].removeprefix("DefaultGODEBUG=").split(",")
            godebug = {k: v for k, _, v in (pair.partition("=") for pair in pairs if pair)}
    record["go"] = info["go"]
    record["tls_godebug"] = {k: v for k, v in sorted(godebug.items()) if k.startswith(("tls", "x509"))}
    minor = re.search(r"\bgo1\.(\d+)", info["go"])
    if minor is None:
        return record
    minor = int(minor.group(1))
    mlkem_off = godebug.get("tlsmlkem") == "0"
    record["hybrid_kex_default"] = "off" if minor < 24 or mlkem_off else "on"
    secp_off = minor < 26 or mlkem_off or godebug.get("tlssecpmlkem") == "0"
    record["secp_hybrids_default"] = "off" if secp_off else "on"
    return record


def elf_sections(data):
    """An ELF's byte order, class, section headers and the file offset of its
    section-name table. Each header is a tuple whose fields 0, 1, 4, 5 and 6
    are its name offset, type, file offset, size and link. Raises
    struct.error, IndexError or ValueError on a file it cannot read."""
    if data[4] not in (1, 2) or data[5] not in (1, 2):
        raise ValueError("not an ELF class or byte order")
    e = "<" if data[5] == 1 else ">"
    if data[4] == 2:
        (shoff,) = struct.unpack_from(e + "Q", data, 0x28)
        shentsize, shnum, shstrndx = struct.unpack_from(e + "HHH", data, 0x3A)
        header = e + "IIQQQQIIQQ"
    else:
        (shoff,) = struct.unpack_from(e + "I", data, 0x20)
        shentsize, shnum, shstrndx = struct.unpack_from(e + "HHH", data, 0x2E)
        header = e + "IIIIIIIIII"
    sections = [struct.unpack_from(header, data, shoff + n * shentsize) for n in range(shnum)]
    names = sections[shstrndx][4] if shstrndx < len(sections) else 0
    return e, data[4], sections, names


def elf_segments(data):
    """An ELF's program headers as (type, flags, file offset, file size).
    Raises struct.error, IndexError or ValueError on a file it cannot read."""
    if data[4] not in (1, 2) or data[5] not in (1, 2):
        raise ValueError("not an ELF class or byte order")
    e = "<" if data[5] == 1 else ">"
    if data[4] == 2:
        (phoff,) = struct.unpack_from(e + "Q", data, 0x20)
        phentsize, phnum = struct.unpack_from(e + "HH", data, 0x36)
        rows = (struct.unpack_from(e + "IIQQQQQQ", data, phoff + n * phentsize) for n in range(phnum))
        return [(kind, flags, offset, size) for kind, flags, offset, _, _, size, _, _ in rows]
    (phoff,) = struct.unpack_from(e + "I", data, 0x1C)
    phentsize, phnum = struct.unpack_from(e + "HH", data, 0x2A)
    rows = (struct.unpack_from(e + "IIIIIIII", data, phoff + n * phentsize) for n in range(phnum))
    return [(kind, flags, offset, size) for kind, offset, _, _, size, _, flags, _ in rows]


def macho_sections(data):
    """A 64-bit little-endian Mach-O's sections as (name, file offset, size),
    read from its LC_SEGMENT_64 load commands. Raises struct.error, IndexError
    or ValueError on a file it cannot read."""
    if data[:4] != MACHO64:
        raise ValueError("not a 64-bit Mach-O")
    (ncmds,) = struct.unpack_from("<I", data, 16)
    sections, off = [], 32
    for _ in range(ncmds):
        cmd, cmdsize = struct.unpack_from("<II", data, off)
        if cmd == 0x19:  # LC_SEGMENT_64: 72 bytes, then 80 per section_64
            (nsects,) = struct.unpack_from("<I", data, off + 64)
            for n in range(nsects):
                at = off + 72 + n * 80
                (size,) = struct.unpack_from("<Q", data, at + 40)
                (offset,) = struct.unpack_from("<I", data, at + 48)
                sections.append((data[at : at + 16].rstrip(b"\x00"), offset, size))
        if cmdsize < 8:
            raise ValueError("a load command shorter than its header")
        off += cmdsize
    return sections


def pe_sections(data):
    """A PE file's sections as (characteristics, file offset, size), read from
    its section table. Raises struct.error, IndexError or ValueError on a file
    it cannot read."""
    (pe,) = struct.unpack_from("<I", data, 0x3C)
    if data[pe : pe + 4] != b"PE\x00\x00":
        raise ValueError("not a PE file")
    nsects, _, _, _, optional = struct.unpack_from("<HIIIH", data, pe + 6)
    table = pe + 24 + optional
    rows = (struct.unpack_from("<8sIIIIIIHHI", data, table + n * 40) for n in range(nsects))
    return [(row[9], row[4], row[3]) for row in rows]


def needed(data):
    """An ELF's DT_NEEDED names, read from its section headers; [] when it
    has none or they cannot be read."""
    try:
        e, elf_class, sections, _ = elf_sections(data)
        entry = e + ("qQ" if elf_class == 2 else "iI")
        names = []
        for section in sections:
            if section[1] != 6:  # SHT_DYNAMIC
                continue
            strtab = sections[section[6]][4]
            for off in range(section[4], section[4] + section[5], struct.calcsize(entry)):
                tag, value = struct.unpack_from(entry, data, off)
                if tag == 0:
                    break
                if tag == 1:  # DT_NEEDED
                    start = strtab + value
                    names.append(data[start : data.index(b"\x00", start)].decode("ascii", "replace"))
        return names
    except (struct.error, IndexError, ValueError):
        return []


def census(root):
    report = {"go": [], "tls_libraries": [], "ssl_linkers": [], "rust_tls_crates": {}, "java": None, "unreadable": []}
    for directory, dirs, files in os.walk(root):
        dirs.sort()
        for name in sorted(files):
            full = os.path.join(directory, name)
            path = "/" + os.path.relpath(full, root)
            try:
                if not stat.S_ISREG(os.lstat(full).st_mode):
                    continue
                with open(full, "rb") as f:
                    head = f.read(4)
                    if head in (b"\x7fELF", MACHO64) or head[:2] == PE:
                        data = head + f.read()
                    elif name == "release" and report["java"] is None:
                        text = (head + f.read(65536)).decode("utf-8", "replace")
                        fields = {k: v for k, _, v in (line.partition("=") for line in text.splitlines())}
                        if "JAVA_VERSION" in fields:
                            report["java"] = {"path": path} | {
                                k: v.strip('"') for k, v in fields.items()
                                if k in ("JAVA_VERSION", "JAVA_RUNTIME_VERSION", "IMPLEMENTOR")}
                        continue
                    else:
                        continue
            except OSError:
                report["unreadable"].append(path)
                continue
            info = go_buildinfo(data)
            if info is not None:
                report["go"].append(go_facts(path, info))
            if head == MACHO64 or head[:2] == PE:  # Spec 0007 row 2: Go build info alone
                continue
            banners = {"OpenSSL " + m.decode() for m in OPENSSL.findall(data)}
            banners |= {"LibreSSL " + m.decode() for m in LIBRESSL.findall(data)}
            report["tls_libraries"] += [{"path": path, "banner": b} for b in sorted(banners)]
            if any(SSL_LIBRARY.match(lib) for lib in needed(data)):
                report["ssl_linkers"].append(path)
            crates = sorted({m.decode() for m in CRATE.findall(data)})
            if crates:
                report["rust_tls_crates"][path] = crates
    return report


def load_exceptions(path):
    with open(path) as f:
        exceptions = json.load(f)["exceptions"]
    for e in exceptions:
        missing = {"target", "path", "reason", "review_by"} - e.keys()
        if missing:
            raise ValueError(f"an exception lacks {sorted(missing)}: {e}")
        e["review_by"] = datetime.date.fromisoformat(e["review_by"])
    return exceptions


def policy(target, go, exceptions, today, warn_expired=False):
    """Spec 0006 row 6. Only hybrid_kex_default is read: `unknown` is not `off`.
    An exception past its review date is a violation, or with warn_expired
    (Spec 0007 row 1) an entry under `expired`; either way it still names its
    binary, so that binary is not a second violation."""
    mine = [e for e in exceptions if e["target"] == target]
    past = [{"path": e["path"], "reason": f"its exception's review date {e['review_by']} has passed"}
            for e in mine if e["review_by"] < today]
    violations, expired = ([], past) if warn_expired else (past, [])
    applied = []
    for g in go:
        if g["hybrid_kex_default"] != "off":
            continue
        named = [e for e in mine if e["path"] == g["path"]]
        if not named:
            violations.append({"path": g["path"], "reason": "its DefaultGODEBUG turns X25519MLKEM768 off, and no exception names it"})
        elif named[0]["review_by"] >= today:
            applied.append({"path": g["path"], "reason": named[0]["reason"], "review_by": named[0]["review_by"].isoformat()})
    return {"violations": violations, "exceptions_applied": applied, "expired": expired}


def main():
    parser = argparse.ArgumentParser(description="Static crypto census of one exported image rootfs.")
    parser.add_argument("rootfs")
    parser.add_argument("--target", required=True)
    parser.add_argument("--platform", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--exceptions")
    parser.add_argument("--image-id")
    parser.add_argument("--warn-expired", action="store_true",
                        help="an exception past its review date warns instead of failing (Spec 0007 row 1)")
    args = parser.parse_args()
    if not os.path.isdir(args.rootfs):
        parser.error(f"{args.rootfs} is not a directory")
    try:
        exceptions = load_exceptions(args.exceptions) if args.exceptions else []
    except (OSError, ValueError, KeyError, TypeError) as error:
        parser.error(f"--exceptions {args.exceptions}: {error}")

    facts = census(args.rootfs)
    today = datetime.datetime.now(datetime.timezone.utc).date()
    report = {"schema": "morze.crypto-capability.v1", "target": args.target, "platform": args.platform,
              "source_commit": os.environ.get("GITHUB_SHA"), "image_id": args.image_id}
    report |= facts
    report["policy"] = policy(args.target, facts["go"], exceptions, today, args.warn_expired)
    with open(args.out, "w") as f:
        json.dump(report, f, indent=2)
        f.write("\n")

    for g in facts["go"]:
        print(f"go: {g['path']} {g['go'] or '?'} hybrid_kex_default={g['hybrid_kex_default']}"
              f" secp_hybrids_default={g['secp_hybrids_default']}")
    for e in report["policy"]["exceptions_applied"]:
        print(f"excepted: {e['path']} until {e['review_by']}: {e['reason']}")
    for e in report["policy"]["expired"]:
        print(f"WARN: Spec 0006 row 6: {args.target} {e['path']}: {e['reason']}")
    for v in report["policy"]["violations"]:
        print(f"FAIL: Spec 0006 row 6: {args.target} {v['path']}: {v['reason']}")
    return 1 if report["policy"]["violations"] else 0


if __name__ == "__main__":
    sys.exit(main())
