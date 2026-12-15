#!/bin/sh
# Caravan's Go module from a user's position: this source tree, committed to a
# disposable repository that Go is told is github.com/paulxiep/caravan, then
# used the two ways a user does. Every module is resolved as for a user: no
# workspace file and no replace directive.
#
#   1. The root module's requirements download and match its go.sum, the
#      description reader (conformance/wire) included. The reader is pinned at
#      a revision a disposable repository does not have, so its archive is
#      built from this tree: go.sum accepts it only if the tree's reader is the
#      pinned one.
#   2. The program beside this script, in a module of its own, adds Caravan
#      with `go get`, imports only public packages, and lists wagons.
#   3. `go install .../cmd/caravan@<revision>` and `@latest`, the README's
#      line, each give a command whose `wagons --json` output and exit status
#      are the expected ones.
#
# Usage: scenario.sh <source tree>
# Needs go, git and python3, and network access to the public Go module proxy
# for the requirements of step 1. Nothing is written in the source tree.
set -eu

TREE=$(cd "$1" && pwd)
ROOT=github.com/paulxiep/caravan
READER=$ROOT/conformance/wire
T=$(mktemp -d)
trap 'chmod -R u+w "$T"; rm -rf "$T"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# The disposable repository. Line endings are normalized as a commit made from
# a Windows checkout normalizes them.
REPO=$T/caravan.git
git init -q --bare -b main "$REPO"
snapshot() { git --git-dir="$REPO" --work-tree="$TREE" -c core.autocrlf=input -c core.safecrlf=false "$@"; }
snapshot add -A
snapshot -c user.name=scenario -c user.email=scenario@example.org commit -q -m snapshot
REV=$(git --git-dir="$REPO" rev-parse HEAD)
mkdir "$T/checkout"
git --git-dir="$REPO" archive "$REV" | tar -x -C "$T/checkout"

# The reader's archive, at the version go.mod requires, on a file proxy. A
# module's archive also carries the repository's license.
PIN=$(sed -n "s|^[[:space:]]*$READER \(v[^ ]*\).*|\1|p" "$T/checkout/go.mod")
test -n "$PIN" || fail "the root go.mod does not require $READER"
PROXY=$T/proxy
mkdir -p "$PROXY/$READER/@v"
python3 -I - "$T/checkout" "$READER@$PIN" "$PROXY/$READER/@v/$PIN.zip" <<'PY'
import pathlib, sys, zipfile
checkout, prefix, out = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3]
reader = checkout / "conformance" / "wire"
with zipfile.ZipFile(out, "w") as z:
    for f in sorted(p for p in reader.rglob("*") if p.is_file()):
        z.writestr(f"{prefix}/{f.relative_to(reader).as_posix()}", f.read_bytes())
    z.writestr(f"{prefix}/LICENSE", (checkout / "LICENSE").read_bytes())
PY
cp "$T/checkout/conformance/wire/go.mod" "$PROXY/$READER/@v/$PIN.mod"
printf '{"Version":"%s"}\n' "$PIN" > "$PROXY/$READER/@v/$PIN.info"

export GOWORK=off GOFLAGS= GOTOOLCHAIN=local GOENV=off GOPRIVATE= GONOPROXY= GOSUMDB=off

# 1. Into an empty module cache, each archive checked against go.sum.
if ! (cd "$T/checkout" && GOMODCACHE=$T/verified GOFLAGS=-mod=readonly GOPROXY="file://$PROXY,https://proxy.golang.org" go mod download); then
  fail "the root module's requirements do not download as its go.sum states; if the checksum of $READER differs, conformance/wire was changed after the revision the root go.mod pins, and needs a new pin"
fi
# go mod download passes over a module whose line is missing; loading every package and test does not.
(cd "$T/checkout" && GOMODCACHE=$T/verified GOPROXY=off go list -mod=readonly -deps -test ./... > /dev/null) || fail "the root go.sum lacks a line Go needs"
echo "OK: the root module's requirements match its go.sum, the reader at $PIN included"

# From here Go resolves everything from what step 1 checked, and Caravan itself
# from the disposable repository: Git may use no other transport.
export GOMODCACHE=$T/modules GOPROXY="file://$PROXY,file://$T/verified/cache/download,direct"
export GIT_ALLOW_PROTOCOL=file GIT_CONFIG_COUNT=2 \
  GIT_CONFIG_KEY_0="url.file://$REPO.insteadOf" GIT_CONFIG_VALUE_0="https://$ROOT" \
  GIT_CONFIG_KEY_1=safe.directory GIT_CONFIG_VALUE_1='*'

CASES=$T/checkout/testdata/wagons/cases

# 2. The unrelated module.
cp -R "$T/checkout/conformance/consumers/go" "$T/consumer"
cd "$T/consumer"
go get "$ROOT@$REV"
if grep -n replace go.mod; then fail "the consumer needs a replace directive"; fi
go vet ./...
go test -count=1 ./...
go build -o "$T/bin/consumer" .
"$T/bin/consumer" "$CASES/roles-by-content/tree" > "$T/out"
head -n 1 "$CASES/roles-by-content/expected.json" | cmp - "$T/out" || fail "the consumer's record is not the expected one"
# Go refuses another module's internal packages too; this names them.
internal() { go list -f '{{range .Imports}}{{println .}}{{end}}{{range .TestImports}}{{println .}}{{end}}{{range .XTestImports}}{{println .}}{{end}}' ./... | grep "^$ROOT/\(.*/\)\{0,1\}internal/"; }
if internal; then fail "the consumer imports a package internal to Caravan"; fi
printf 'package main_test\n\nimport _ "%s/internal/diag"\n' "$ROOT" > planted_test.go
internal > /dev/null || fail "the check of the consumer's imports does not see an internal package"
echo "OK: an unrelated module builds and runs on Caravan's public packages, with no replace directive"

# 3. The README's line, by revision and by @latest.
cd "$T"
for version in "$REV" latest; do
  GOBIN=$T/bin/$version go install "$ROOT/cmd/caravan@$version"
  for case in "roles-by-content 0 . callers/billing mixed web" "root-missing 1 nowhere"; do
    set -- $case
    name=$1 want=$2
    shift 2
    code=0
    (cd "$CASES/$name/tree" && "$T/bin/$version/caravan" wagons --json "$@") > "$T/out" 2> "$T/err" || code=$?
    cmp "$CASES/$name/expected.json" "$T/out" || fail "caravan@$version: the output for $name is not the expected one"
    test "$code" -eq "$want" || fail "caravan@$version: exit status $code for $name, not $want"
    test ! -s "$T/err" || fail "caravan@$version: wagons --json wrote to standard error: $(head -n 1 "$T/err")"
  done
  echo "OK: go install $ROOT/cmd/caravan@$version, and its wagon lists are the expected ones"
done
