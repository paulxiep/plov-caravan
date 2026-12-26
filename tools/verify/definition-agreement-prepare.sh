#!/bin/sh
# Fetches what tools/verify/definition-agreement.sh needs, so that it can then run with the network off: the
# packages of the validator in tools/schema-check, installed by its lockfile with install scripts off.
#
# Usage: sh tools/verify/definition-agreement-prepare.sh <workspace> <prepared>
#   workspace  a copy of the repository
#   prepared   a directory that outlives this run; <prepared>/schema-check/node_modules is replaced
#
# It needs the network, and it judges nothing.
set -eu

WS="${1:?usage: definition-agreement-prepare.sh <workspace> <prepared>}"
P="${2:?usage: definition-agreement-prepare.sh <workspace> <prepared>}"

cd "$WS"
test -f tools/schema-check/pnpm-lock.yaml || { echo "FAIL: no tools/schema-check/pnpm-lock.yaml in $WS" >&2; exit 1; }
test "pnpm@$(pnpm --version)" = "$(sed -n 's/.*"packageManager": *"\([^"]*\)".*/\1/p' tools/schema-check/package.json)" \
  || { echo "FAIL: pnpm is not the version tools/schema-check/package.json names" >&2; exit 1; }

pnpm -C tools/schema-check install --frozen-lockfile --ignore-scripts

if [ -e "$P/schema-check" ]; then
  rm -r "$P/schema-check"
fi
mkdir -p "$P/schema-check"
cp -a tools/schema-check/node_modules "$P/schema-check/node_modules"
echo "OK: the validator's packages are in $P/schema-check/node_modules"
