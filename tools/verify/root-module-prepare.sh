#!/bin/sh
# Fetch what tools/verify/root-module.sh needs from the network, once: the modules of the root module's build list,
# into a Go module cache under <prepared>. The check itself then runs with the network off.
#
# Usage: sh tools/verify/root-module-prepare.sh <workspace> <prepared>
#
# The module file is the one the check uses: the root module's, with the description reader replaced by this working
# copy's conformance/wire. It is written to a temporary directory and never committed.
set -eu

WS="${1:?usage: root-module-prepare.sh <workspace> <prepared>}"
P="${2:?usage: root-module-prepare.sh <workspace> <prepared>}"

cd "$WS"
export GOMODCACHE="$P/gomod" GOTOOLCHAIN=local GOWORK=off
mkdir -p "$GOMODCACHE"

T="$(mktemp -d)"
cp go.mod "$T/root-local.mod"
cp go.sum "$T/root-local.sum"
go mod edit -replace github.com/paulxiep/caravan/conformance/wire=./conformance/wire "$T/root-local.mod"
go mod download -modfile="$T/root-local.mod"
go list -modfile="$T/root-local.mod" -deps -test ./... > /dev/null
echo "OK: the root module's dependencies are in $GOMODCACHE"
