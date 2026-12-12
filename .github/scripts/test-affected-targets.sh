#!/usr/bin/env bash
# Checks affected-targets.py against a fixture repository: one commit as the
# base, then one change per case on top of it. See Spec 0001 row 10.
#
# Invoked as: test-affected-targets.sh
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SCRIPT="${HERE}/affected-targets.py"
WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT
cd "${WORK}"

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

# a reads shared; c builds on b through a target: context; d has neither.
mkdir -p images/a images/b images/c images/d shared .github/workflows
for t in a b c d; do echo "FROM scratch" > "images/${t}/Dockerfile"; done
echo x > shared/helper.sh
echo x > images/a/helper.conf
echo x > .github/workflows/bake.yaml
cat > docker-bake.hcl <<'HCL'
variable "B_VERSION" {
  default = "1.0"
}

group "default" {
  targets = ["a", "b", "c", "d"]
}

target "a" {
  context  = "./images/a"
  contexts = { shared = "./shared" }
}

target "b" {
  context = "./images/b"
  args    = { B_VERSION = B_VERSION }
}

target "c" {
  context  = "./images/c"
  contexts = { base = "target:b" }
}

target "d" {
  context = "./images/d"
}
HCL

git init -q -b main .
git -c user.name=t -c user.email=t@t commit -q --allow-empty -m empty
git add -A
git -c user.name=t -c user.email=t@t commit -q -m base
BASE="$(git rev-parse HEAD)"

# case <name> <expected JSON> <change command> [script args...]
case_() {
	local name="$1" want="$2" change="$3"
	shift 3
	git checkout -q --detach "${BASE}"
	eval "${change}"
	git add -A
	git -c user.name=t -c user.email=t@t commit -q --allow-empty -m "${name}"
	local got
	got="$(python3 "${SCRIPT}" "$@" 2>/dev/null)" || fail "${name}: the script failed"
	[ "${got}" = "${want}" ] || fail "${name}: want ${want}, got ${got}"
	echo "ok: ${name}"
}

case_ "an image's own file" '["a"]' 'echo y >> images/a/Dockerfile' --base "${BASE}"
case_ "shared reaches only its readers" '["a"]' 'echo y >> shared/helper.sh' --base "${BASE}"
case_ "a target: context follows its base" '["b", "c"]' 'echo y >> images/b/Dockerfile' --base "${BASE}"
case_ "a leg's extra build follows it" '["b", "c", "d"]' 'echo y >> images/b/Dockerfile' --base "${BASE}" --with d=b
case_ "a version moved in the bake file" '["b", "c"]' 'sed -i.bak "s/1.0/1.1/" docker-bake.hcl && rm docker-bake.hcl.bak' --base "${BASE}"
case_ "a file moved between contexts" '["a", "d"]' 'git mv images/a/helper.conf images/d/helper.conf' --base "${BASE}"
case_ "a path git would quote" '["a"]' 'echo y > images/a/café.conf' --base "${BASE}"
case_ "a README alone" '[]' 'echo y > images/a/README.md' --base "${BASE}"
case_ "an AGENTS.md projection alone" '[]' 'echo y > images/a/AGENTS.md && echo y > shared/AGENTS.md' --base "${BASE}"
case_ "a file no target reads" '[]' 'echo y > notes.txt' --base "${BASE}"
case_ "a new target" '["e"]' 'mkdir images/e && echo "FROM scratch" > images/e/Dockerfile && sed -i.bak "s/\"d\"\]/\"d\", \"e\"]/" docker-bake.hcl && rm docker-bake.hcl.bak && printf "target \"e\" {\n  context = \"./images/e\"\n}\n" >> docker-bake.hcl' --base "${BASE}"
case_ "a build workflow" '["a", "b", "c", "d"]' 'echo y >> .github/workflows/bake.yaml' --base "${BASE}"
# Spec 0006 row 7: every leg runs the census on its image, so an exception
# removed or a reader changed has to meet every image.
case_ "a census exception" '["a", "b", "c", "d"]' 'mkdir -p .github/scripts && echo y > .github/scripts/crypto-exceptions.json' --base "${BASE}"
# publish.yaml's plan: CI files are no reason, only an image's inputs are.
case_ "a build workflow, images only" '[]' 'echo y >> .github/workflows/bake.yaml' --base "${BASE}" --images-only
case_ "a census exception, images only" '[]' 'mkdir -p .github/scripts && echo y > .github/scripts/crypto-exceptions.json' --base "${BASE}" --images-only
case_ "an image's own file, images only" '["a"]' 'echo y >> images/a/Dockerfile && echo y >> .github/workflows/bake.yaml' --base "${BASE}" --images-only
case_ "the publish workflow" '[]' 'echo y > .github/workflows/publish.yaml' --base "${BASE}"
case_ "no base" '["a", "b", "c", "d"]' 'true'
case_ "no base, images only" '["a", "b", "c", "d"]' 'true' --images-only
case_ "an unknown base" '["a", "b", "c", "d"]' 'true' --base 0000000000000000000000000000000000000000
case_ "a base the bake file does not print at" '["a", "b", "c", "d"]' 'true' --base "$(git rev-parse "${BASE}^")"

echo "affected-targets: all cases pass"
