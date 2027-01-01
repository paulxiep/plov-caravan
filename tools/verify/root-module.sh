#!/bin/sh
# The Go packages of the root module, checked together: vet, the tests with the race detector, no call to panic in
# their hand-written, non-test Go files, and no forbidden dependency of the packages that read a definition.
#
# Usage: sh tools/verify/root-module.sh <workspace> [modfile]
#   workspace  a copy of the repository; nothing outside it and the module file is written
#   modfile    where the alternate module file is written (default: /tmp/root-local.mod). A later step that builds
#              the command against this working copy's description reader passes the same path to -modfile.
#
# `./...` names every package of the root module, at any depth, so a package added later is vetted and tested with
# no edit here. The modules nested in the repository (the SDKs, the conformance tools, the description reader) are
# not part of it; their own steps check them.
#
# The tests run with the race detector in three calls of `go test`. The first has every package of the module but
# internal/resolve. Its tests take most of the time the Go tool gives one package, so they run in two calls of their
# own, each with that time: one without the tests whose names begin with TestFollowed, one with those alone.
# tools/verify/root-module-groups.sh makes the two and checks that together they ran every test of the package once.
#
# The root module requires the description reader at a pinned revision. Its packages are built against this working
# copy's conformance/wire instead, through an alternate module file written here and never committed, with no
# workspace file.
#
# The panic check is tools/verify/root-module-panic.sh, which reads the module's files by walking its directory and
# not by asking which packages build here; it says what it leaves aside. tools/verify/root-module-imports.sh then
# checks that the packages which read a definition depend on nothing that starts a process or opens a connection.
#
# It needs no network once the module's dependencies are in the module cache.
set -eu

WS="${1:?usage: root-module.sh <workspace> [modfile]}"
MODFILE="${2:-/tmp/root-local.mod}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"

cd "$WS"
test -f go.mod || { echo "FAIL: no go.mod in $WS" >&2; exit 1; }
test -d conformance/wire || { echo "FAIL: no conformance/wire in $WS" >&2; exit 1; }

cp go.mod "$MODFILE"
cp go.sum "${MODFILE%.mod}.sum"
go mod edit -replace github.com/paulxiep/caravan/conformance/wire=./conformance/wire "$MODFILE"

GOWORK=off go vet -modfile="$MODFILE" ./...

# The package whose tests run in two groups, and the name pattern of the second group.
GROUPED=github.com/paulxiep/caravan/internal/resolve
SLOW='^TestFollowed'
packages="$(GOWORK=off go list -modfile="$MODFILE" ./...)"
printf '%s\n' "$packages" | grep -qxF "$GROUPED" || { echo "FAIL: no package $GROUPED in $WS" >&2; exit 1; }
others="$(printf '%s\n' "$packages" | grep -vxF "$GROUPED")"
# An import path holds no space and no pattern of file names, so each is one argument.
GOWORK=off go test -race -modfile="$MODFILE" $others
sh "$HERE/root-module-groups.sh" . "$MODFILE" "$GROUPED" "$SLOW"

sh "$HERE/root-module-panic.sh" . "$MODFILE"
sh "$HERE/root-module-imports.sh" . "$MODFILE"
sh "$HERE/definition-consumer.sh" .
echo "OK: root module vetted and tested with the race detector; no call to panic in its non-test Go files"
