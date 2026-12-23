#!/bin/sh
# Build the two Go programs the JVM consumers' wagon-list check compares, from a working copy of the repository:
#   <out>/caravan    the `caravan` command, built as the verifier builds it (the root module with its
#                    description reader replaced by the working copy's);
#   <out>/consumer   conformance/consumers/go, which lists a directory through the public packages
#                    (caravan.ListWagons and the encoder) and prints the record.
#
# Usage: sh conformance/consumers/jvm/go-tools.sh <workspace> <out-dir> <module-cache>
# The module cache is filled by the first run, with the network on (prepare.sh), and only read by later ones,
# which set GOPROXY=off in their environment.
set -eu

WS=$(cd "$1" && pwd)
OUT="$2"
export GOMODCACHE="$3"
export GOTOOLCHAIN=local GOWORK=off GOSUMDB=off GOFLAGS=-modcacherw
mkdir -p "$OUT" "$GOMODCACHE"

M=$(mktemp -d)
cp "$WS/go.mod" "$M/root.mod"
cp "$WS/go.sum" "$M/root.sum"
(cd "$WS" && go mod edit -replace "github.com/paulxiep/caravan/conformance/wire=$WS/conformance/wire" "$M/root.mod" \
    && go build -modfile="$M/root.mod" -o "$OUT/caravan" ./cmd/caravan)

mkdir "$M/consumer"
cp -R "$WS/conformance/consumers/go/." "$M/consumer"
(cd "$M/consumer" \
    && go mod edit -require github.com/paulxiep/caravan@v0.0.0 \
        -replace "github.com/paulxiep/caravan=$WS" \
        -replace "github.com/paulxiep/caravan/conformance/wire=$WS/conformance/wire" \
    && go mod tidy && go build -o "$OUT/consumer" .)
