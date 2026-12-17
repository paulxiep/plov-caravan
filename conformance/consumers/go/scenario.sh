#!/bin/sh
# Caravan's Go module from a user's position: this source tree, committed to a
# disposable repository that Go is told is github.com/paulxiep/caravan, then
# used the two ways a user does. Every module is resolved as for a user: no
# workspace file and no replace directive.
#
#   1. The program beside this script, in a module of its own, adds Caravan
#      with `go get`, imports only public packages, and lists wagons.
#   2. `go install .../cmd/caravan@<revision>` and `@latest`, the README's
#      line, each give a command whose `wagons --json` output and exit status
#      are the expected ones.
#
# Usage: scenario.sh <source tree> [checkout with Git history]
# Needs go, git and access to the public Go proxy for third-party modules.
# Both inputs are read-only. Compose supplies the history separately because
# the build directory contains only the candidate files.
set -eu

TREE=$(cd "$1" && pwd)
HISTORY=$(cd "${2:-$TREE}" && pwd)
ROOT=github.com/paulxiep/caravan
T=$(mktemp -d)
trap 'chmod -R u+w "$T"; rm -rf "$T"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# Give the candidate a branch of its own, even in a detached checkout. Go
# can then resolve sibling modules at their actual revisions in its history.
REPO=$T/caravan.git
git init -q --bare -b main "$REPO"
export GIT_ALLOW_PROTOCOL=file
# The runner owns the read-only checkout. Read it directly with a command-scoped
# exception. A fetch from the checkout starts a separate Git process that checks
# ownership of .git independently. Fetch from our own temporary bundle instead.
git -c safe.directory="$HISTORY" -C "$HISTORY" bundle create "$T/history.bundle" HEAD
git --git-dir="$REPO" fetch -q --no-tags "$T/history.bundle" HEAD:refs/heads/main
snapshot() { git --git-dir="$REPO" --work-tree="$TREE" -c core.autocrlf=input -c core.safecrlf=false "$@"; }
snapshot add -A
snapshot -c user.name=scenario -c user.email=scenario@example.org commit -q --allow-empty -m snapshot
REV=$(git --git-dir="$REPO" rev-parse HEAD)
mkdir "$T/checkout"
git --git-dir="$REPO" archive "$REV" | tar -x -C "$T/checkout"

# Resolve Caravan locally and use the public proxy for third-party modules.
export GOWORK=off GOFLAGS= GOTOOLCHAIN=local GOENV=off GOMODCACHE=$T/modules
export GOPROXY=https://proxy.golang.org GOPRIVATE=$ROOT
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$REPO.insteadOf" GIT_CONFIG_VALUE_0="https://$ROOT"
(cd "$T/checkout" && go list -mod=readonly -deps -test ./... > /dev/null)

CASES=$T/checkout/testdata/wagons/cases

# 1. The unrelated module.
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

# 2. The README's line, by revision and by @latest.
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
