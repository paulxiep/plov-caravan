#!/bin/sh
# The packages that read and judge a definition link nothing that starts a process or opens a connection.
# No package but the command reaches the earlier compiler.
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
#
# The earlier compiler is there for the command alone, until nothing needs it. So every package of the module,
# whatever its name, is listed with its dependencies, its tests left out, and only the command and the compiler's
# own packages may have one of those among them. The command has to have it, so that a compiler that was moved or
# renamed cannot empty the check.
set -eu

WS="${1:?usage: root-module-imports.sh <workspace> <modfile>}"
MODFILE="${2:?usage: root-module-imports.sh <workspace> <modfile>}"

PACKAGES='. ./internal/fate ./schema ./definition ./internal/structure ./internal/load ./internal/display ./internal/bound ./internal/measure ./internal/composefile ./internal/tree ./internal/edit ./internal/naming ./internal/resolve'
FORBIDDEN='os/exec net net/http crypto/tls'
SYSTEMS='linux windows darwin'
MODULE=github.com/paulxiep/caravan
COMMAND="$MODULE/cmd/caravan"
EARLIER="$MODULE/internal/compiler"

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

for system in $SYSTEMS; do
  # One line for each package: its path, then the path of each package it depends on.
  graph="$(GOOS="$system" GOWORK=off go list -modfile="$MODFILE" -f '{{.ImportPath}}{{range .Deps}} {{.}}{{end}}' ./...)"
  reaching="$(printf '%s\n' "$graph" | awk -v earlier="$EARLIER" '
    $1 == earlier || index($1, earlier "/") == 1 { next }
    { for (i = 2; i <= NF; i++) if ($i == earlier || index($i, earlier "/") == 1) { print $1; next } }')"
  printf '%s\n' "$reaching" | grep -qxF "$COMMAND" || { echo "FAIL: $COMMAND does not depend on $EARLIER when built for $system, so nothing was checked" >&2; exit 1; }
  for package in $reaching; do
    if [ "$package" != "$COMMAND" ]; then
      echo "$package depends on the earlier compiler when built for $system"
      found=1
    fi
  done
done
if [ "$found" -ne 0 ]; then
  echo "FAIL: a package other than the command depends on the earlier compiler" >&2
  exit 1
fi
echo "OK: only $COMMAND depends on $EARLIER (built for: $SYSTEMS)"
