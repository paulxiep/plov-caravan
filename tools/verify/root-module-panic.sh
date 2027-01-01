#!/bin/sh
# No call to panic in the hand-written, non-test Go files of the root module.
#
# Usage: sh tools/verify/root-module-panic.sh <workspace> <modfile>
#   workspace  a copy of the repository
#   modfile    the alternate module file tools/verify/root-module.sh wrote
#
# The files are found by walking the module's directory, never by asking the Go tool for the packages it would
# build here: a file that builds only on another operating system is read too, also where its directory holds
# nothing else. internal/tools/panicscan does the walk and says in its own comment what it leaves aside. One
# directory is named here: internal/compiler, the earlier compiler, which is kept as it is while its replacement
# is built beside it.
#
# The checker is built first and then run, so that its own exit status is read: 1 for a call it found, anything
# else for a file it could not read.
set -eu

WS="${1:?usage: root-module-panic.sh <workspace> <modfile>}"
MODFILE="${2:?usage: root-module-panic.sh <workspace> <modfile>}"

cd "$WS"
test -f "$MODFILE" || { echo "FAIL: no module file at $MODFILE" >&2; exit 1; }

BIN="$(mktemp -d)"
GOWORK=off go build -modfile="$MODFILE" -o "$BIN/panicscan" ./internal/tools/panicscan

status=0
"$BIN/panicscan" -skip internal/compiler . || status=$?
rm -f "$BIN/panicscan"
case "$status" in
  0) ;;
  1) echo "FAIL: a call to panic in a non-test Go file of the root module" >&2; exit 1 ;;
  *) echo "FAIL: the panic check could not read the root module's Go files" >&2; exit 1 ;;
esac
