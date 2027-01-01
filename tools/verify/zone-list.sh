#!/bin/sh
# The list of the time zones a definition may name is what the pinned Go toolchain carries, byte for byte: a name
# added to it by hand, or taken out of it, fails.
#
# Usage: sh tools/verify/zone-list.sh <workspace> <modfile> [write]
#   workspace  a copy of the repository
#   modfile    the alternate module file tools/verify/root-module.sh wrote
#   write      print the list instead of checking it. After a change of toolchain, put what it prints in
#              internal/resolve/zones/generated.txt; a name the old list had and the new one lacks goes to
#              internal/resolve/zones/retained.txt
#
# internal/resolve/zones/generate makes the list from the toolchain's own files. The toolchain's version and the
# release of the IANA database are in the list's first line, so a change of either fails here until the list is
# written again. It needs no network.
set -eu

USAGE='usage: zone-list.sh <workspace> <modfile> [write]'
WS="${1:?$USAGE}"
MODFILE="${2:?$USAGE}"
MODE="${3:-check}"
LIST=internal/resolve/zones/generated.txt

fail() { echo "FAIL: $*" >&2; exit 1; }

case "$MODE" in check | write) ;; *) fail "$USAGE" ;; esac
cd "$WS"
test -f "$MODFILE" || fail "no module file at $MODFILE"

OUT="$(mktemp)"
trap 'rm "$OUT"' EXIT
GOWORK=off go run -modfile="$MODFILE" ./internal/resolve/zones/generate "$(go env GOROOT)" > "$OUT" \
  || fail "the list of time zones could not be made"
if [ "$MODE" = write ]; then
  cat "$OUT"
  exit 0
fi

test -f "$LIST" || fail "no list at $LIST"
if ! cmp -s "$OUT" "$LIST"; then
  diff "$LIST" "$OUT" || true
  fail "$LIST is not what the Go toolchain gives; the lines above marked < are the list's own"
fi
echo "OK: the $(grep -vc '^#' "$LIST") time zones of $LIST are those the Go toolchain carries"
