#!/usr/bin/env python3
"""Builds the crypto statement for one promoted index. See Spec 0007 row 3.

Reads the index's raw JSON, each platform manifest's raw JSON and the census
reports the publish legs uploaded. Every manifest that is not an attestation
manifest must match exactly one report on platform, target and image ID (the
manifest's config digest without `sha256:`), and that report's policy must
list no violation. Then writes the `morze.crypto-statement.v1` predicate,
sorted by platform. Otherwise prints why to stderr, exits 1 and writes nothing.

usage: crypto-statement.py --index FILE --manifest DIGEST=FILE... --report FILE...
                           --target T --out FILE
"""

import argparse
import hashlib
import json
import os
import sys


def statement(index, manifests, reports, target):
    """The predicate, or raises ValueError naming the first problem.
    manifests maps a digest to its raw bytes."""
    platforms, matched = [], set()
    for entry in index["manifests"]:
        if entry.get("annotations", {}).get("vnd.docker.reference.type") == "attestation-manifest":
            continue
        digest = entry["digest"]
        platform = f"{entry['platform']['os']}/{entry['platform']['architecture']}"
        if digest not in manifests:
            raise ValueError(f"{platform} {digest}: no --manifest for it")
        if "sha256:" + hashlib.sha256(manifests[digest]).hexdigest() != digest:
            raise ValueError(f"{platform} {digest}: its --manifest file does not hash to its digest")
        config = json.loads(manifests[digest])["config"]["digest"]
        mine = [n for n, r in enumerate(reports) if r.get("platform") == platform and r.get("target") == target
                and r.get("image_id") == config.removeprefix("sha256:")]
        if len(mine) != 1:
            raise ValueError(f"{platform} {digest}: {len(mine)} reports match config {config}, not one")
        report = reports[mine[0]]
        if report["policy"]["violations"]:
            raise ValueError(f"{platform} {digest}: its report lists violations {report['policy']['violations']}")
        matched.add(mine[0])
        platforms.append({"platform": platform, "manifest": digest, "config": config, "report": report})
    for n, r in enumerate(reports):
        if n not in matched:
            raise ValueError(f"a report matches no manifest: {r.get('target')} {r.get('platform')} {r.get('image_id')}")
    return {"schema": "morze.crypto-statement.v1", "target": target, "source_commit": os.environ.get("GITHUB_SHA"),
            "platforms": sorted(platforms, key=lambda p: p["platform"])}


def main():
    parser = argparse.ArgumentParser(description="The crypto statement for one promoted index.")
    parser.add_argument("--index", required=True)
    parser.add_argument("--manifest", action="append", default=[], metavar="DIGEST=FILE")
    parser.add_argument("--report", action="append", default=[], metavar="FILE")
    parser.add_argument("--target", required=True)
    parser.add_argument("--out", required=True)
    args = parser.parse_args()
    try:
        with open(args.index) as f:
            index = json.load(f)
        manifests = {}
        for arg in args.manifest:
            digest, _, path = arg.partition("=")
            with open(path, "rb") as f:
                manifests[digest] = f.read()
        reports = []
        for path in args.report:
            with open(path) as f:
                reports.append(json.load(f))
        predicate = statement(index, manifests, reports, args.target)
    except (OSError, ValueError, KeyError, TypeError) as error:
        print(f"FAIL: Spec 0007 row 3: {args.target}: {error}", file=sys.stderr)
        return 1
    with open(args.out, "w") as f:
        json.dump(predicate, f, indent=2)
        f.write("\n")
    for p in predicate["platforms"]:
        print(f"statement: {args.target} {p['platform']} {p['manifest']} config {p['config']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
