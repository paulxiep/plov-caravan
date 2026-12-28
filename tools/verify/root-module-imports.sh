#!/bin/sh
# The packages that read and judge a definition link nothing that starts a process or opens a connection.
#
# Usage: sh tools/verify/root-module-imports.sh <workspace> <modfile>
#   workspace  a copy of the repository
#   modfile    the alternate module file tools/verify/root-module.sh wrote
#
# A definition is data: reading one, checking its structure and holding it as Go values must need no network and no
# other program. So the whole dependency graph of the packages named below, the standard library included, is
# listed, and none of the packages named after them may appear in it. A package named here that does not exist is
# an error, so a rename cannot empty the check.
#
# The graph is listed once for each system named below, because a file that builds only for another system than the
# one this runs on has imports of its own.
set -eu

WS="${1:?usage: root-module-imports.sh <workspace> <modfile>}"
MODFILE="${2:?usage: root-module-imports.sh <workspace> <modfile>}"

PACKAGES='./schema ./definition ./internal/structure ./internal/load ./internal/display ./internal/bound ./internal/composefile ./internal/tree ./internal/edit ./internal/resolve'
FORBIDDEN='os/exec net/http crypto/tls'
SYSTEMS='linux windows darwin'

cd "$WS"
test -f "$MODFILE" || { echo "FAIL: no module file at $MODFILE" >&2; exit 1; }

found=0
for system in $SYSTEMS; do
  for package in $PACKAGES; do
    deps="$(GOOS="$system" GOWORK=off go list -modfile="$MODFILE" -deps "$package")"
    for forbidden in $FORBIDDEN; do
      if printf '%s\n' "$deps" | grep -qxF "$forbidden"; then
        echo "$package depends on $forbidden when built for $system"
        found=1
      fi
    done
  done
done
if [ "$found" -ne 0 ]; then
  echo "FAIL: a package that reads a definition depends on a package it must not" >&2
  exit 1
fi
echo "OK: $PACKAGES depend on none of: $FORBIDDEN (built for: $SYSTEMS)"
