#!/bin/sh
# A definition loaded from a user's position: testdata/consumer, a program that imports Caravan's public packages
# alone, is built in a module of its own outside the repository. It loads one definition of the current format, and is
# told that one without a version states none.
#
# Usage: sh tools/verify/definition-consumer.sh <workspace>
#   workspace  a copy of the repository; nothing in it is written
#
# The module's go.mod replaces Caravan and its description reader with the workspace. It needs no network once the
# root module's dependencies are in the module cache.
set -eu

WS="$(cd "${1:?usage: definition-consumer.sh <workspace>}" && pwd -P)"
ROOT=github.com/paulxiep/caravan
T="$(mktemp -d)"
trap 'rm -r "$T"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

export GOWORK=off GOFLAGS=-mod=mod
cp "$WS/testdata/consumer/main.go" "$T/main.go"
cp "$WS/go.sum" "$T/go.sum"
cd "$T"
go mod init example.org/consumer 2> /dev/null
go mod edit -go=1.26 -require "$ROOT@v0.0.0" -replace "$ROOT=$WS" -replace "$ROOT/conformance/wire=$WS/conformance/wire"

go vet .
go build -o consumer .
# Go refuses another module's internal packages too; this names them.
if go list -f '{{join .Imports "\n"}}' . | grep "^$ROOT/\(.*/\)\{0,1\}internal/"; then
  fail "the consumer imports a package internal to Caravan"
fi

./consumer "$WS/testdata/load/definitions/shop.yaml" > current.txt || { cat current.txt >&2; fail "the definition does not load"; }
echo 'shop has 2 entries, from line 3 of caravan.yaml' | cmp - current.txt || fail "the definition is not the expected one"

code=0
./consumer "$WS/testdata/load/definitions/version-absent.yaml" > absent.txt || code=$?
test "$code" -eq 1 || { cat absent.txt >&2; fail "exit status $code for a definition without a version, not 1"; }
grep -qF '[definition.version-missing]' absent.txt || { cat absent.txt >&2; fail "the missing version is not said"; }
echo "OK: a module outside Caravan loads a definition through its public packages alone"
