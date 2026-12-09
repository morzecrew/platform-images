#!/usr/bin/env python3
"""Prints, as a JSON list, the bake targets a change between two commits affects.

Run from the repository root, with HEAD the change's head:

    affected-targets.py [--base REV] [--with LEG=TARGET ...] [--images-only]

A target is affected when any of these is true:

- it is new;
- its `bake --print` definition differs from the one at REV, which covers a
  version, argument, tag or description moved in docker-bake.hcl;
- a changed file lies under its context, under a local named context such as
  `shared`, or is its Dockerfile;
- a target it names as a `target:` context is affected.

`--with uv-builder=python-distroless` makes a leg affected when another target
is: for a leg whose extra tests build that target too.

Everything is affected when:

- REV is empty or unknown (a schedule, a dispatch, a first push);
- the bake file does not print at REV;
- a changed file is bake.yaml, this script, or the crypto census or its
  exceptions, which every bake leg runs on its image (S-0006/D-7).

`--images-only` drops that last reason, for publish.yaml: the pull request's
bake already ran those changes over every target, and an edit to the CI that
leaves an image's inputs alone republishes nothing.

A README.md or AGENTS.md is never a reason: they are documentation, and torve
rewrites the AGENTS.md projections across many images at once. See
S-0001/D-10.
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile

DOCS = {"README.md", "AGENTS.md"}

EVERYTHING = {
    ".github/workflows/bake.yaml",
    ".github/scripts/affected-targets.py",
    ".github/scripts/crypto-census.py",
    ".github/scripts/crypto-exceptions.json",
}


def run(*argv, cwd=None):
    return subprocess.run(argv, cwd=cwd, check=True, capture_output=True, text=True).stdout


def bake_print(cwd):
    return json.loads(run("docker", "buildx", "bake", "--print", cwd=cwd))["target"]


def under(path, root):
    root = os.path.normpath(root)
    return root == "." or path == root or path.startswith(root + "/")


def own_paths(target):
    """The repository paths a target's build reads: context, local named contexts, Dockerfile."""
    context = target.get("context", ".")
    paths = [context]
    for value in (target.get("contexts") or {}).values():
        if "://" not in value and not value.startswith("target:"):
            paths.append(value)
    dockerfile = target.get("dockerfile", "Dockerfile")
    paths.append(os.path.normpath(os.path.join(context, dockerfile)))
    return paths


def affected(head, base, changed, extra):
    hit = set()
    for name, target in head.items():
        if name not in base or base[name] != target:
            hit.add(name)
        elif any(under(f, p) for f in changed for p in own_paths(target)):
            hit.add(name)
    # A target: context, or a leg's extra build, pulls in what it depends on,
    # until nothing more moves.
    deps = {n: {v.removeprefix("target:") for v in (t.get("contexts") or {}).values() if v.startswith("target:")}
            for n, t in head.items()}
    for leg, other in extra:
        deps.setdefault(leg, set()).add(other)
    moved = True
    while moved:
        moved = False
        for name, needs in deps.items():
            if name in head and name not in hit and needs & hit:
                hit.add(name)
                moved = True
    return sorted(hit)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", default="")
    ap.add_argument("--with", dest="extra", action="append", default=[], metavar="LEG=TARGET")
    ap.add_argument("--images-only", action="store_true")
    args = ap.parse_args()
    extra = [tuple(e.split("=", 1)) for e in args.extra]

    head = bake_print(".")
    everything = sorted(head)

    def done(targets, why):
        print(f"{len(targets)} of {len(everything)} targets: {why}", file=sys.stderr)
        print(json.dumps(targets))

    if not args.base or subprocess.run(["git", "cat-file", "-e", args.base + "^{commit}"],
                                       capture_output=True).returncode != 0:
        return done(everything, "no base to compare with")

    # --no-renames: a file moved between contexts is a change to both, and a
    # rename record names only its destination. -z: a path git would quote,
    # such as a non-ASCII one, reaches the prefix match as itself.
    changed = [f for f in run("git", "diff", "--name-only", "--no-renames", "-z", args.base, "HEAD").split("\0")
               if f and os.path.basename(f) not in DOCS]
    if not args.images_only and EVERYTHING & set(changed):
        return done(everything, "changed " + ", ".join(sorted(EVERYTHING & set(changed))))

    with tempfile.TemporaryDirectory() as tmp:
        tree = os.path.join(tmp, "base")
        run("git", "worktree", "add", "--detach", "--quiet", tree, args.base)
        try:
            base = bake_print(tree)
        except (subprocess.CalledProcessError, json.JSONDecodeError, KeyError):
            return done(everything, "the bake file does not print at the base")
        finally:
            run("git", "worktree", "remove", "--force", tree)

    targets = affected(head, base, changed, extra)
    done(targets, " ".join(targets) or "none")


if __name__ == "__main__":
    main()
