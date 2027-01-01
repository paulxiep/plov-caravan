#!/bin/sh
# Controls of tools/verify/zone-list.sh: it must fail when a name is taken out of the generated list, when one is
# added, and when the header names another release. Each changes the list in the workspace, requires the script's own
# closing line, and puts the list back.
#
# Usage: sh tools/verify/zone-list-controls.sh <workspace> <modfile>
#   workspace  a copy of the repository
#   modfile    the alternate module file tools/verify/root-module.sh wrote
set -eu

WS="${1:?usage: zone-list-controls.sh <workspace> <modfile>}"
MODFILE="${2:?usage: zone-list-controls.sh <workspace> <modfile>}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"

fail() { echo "FAIL: $*" >&2; exit 1; }

cd "$WS"
LIST=internal/resolve/zones/generated.txt
KEPT="$(mktemp)"
OUT="$(mktemp)"
cp "$LIST" "$KEPT"
# The list must be as it was afterwards, an interrupted run included: a shell runs its exit trap on a signal only
# when the signal is trapped too.
trap 'cp "$KEPT" "$LIST"; rm "$KEPT" "$OUT"' EXIT
trap 'exit 1' HUP INT TERM

run() { sh "$HERE/zone-list.sh" "$WS" "$MODFILE" > "$OUT" 2>&1; }

run || { cat "$OUT"; fail "control given: the list as it is did not pass"; }
grep -q "^OK: the [1-9][0-9]* time zones of $LIST are those the Go toolchain carries\$" "$OUT" \
  || { cat "$OUT"; fail "control given: the closing line is not the script's"; }
echo "OK: control 1, the list as it is, passes"

# refused <name> <difference> <sed command>: the list changed so fails, and the difference is printed.
refused() {
  sed "$3" "$KEPT" > "$LIST"
  if cmp -s "$KEPT" "$LIST"; then fail "control $1: the change did not take"; fi
  if run; then cat "$OUT"; fail "control $1: the changed list passed"; fi
  grep -qxF -- "$2" "$OUT" || { cat "$OUT"; fail "control $1: the difference was not printed"; }
  grep -q "^FAIL: $LIST is not what the Go toolchain gives" "$OUT" \
    || { cat "$OUT"; fail "control $1: the script did not fail for its own reason"; }
}

refused removed '> US/Eastern' '/^US\/Eastern$/d'
echo "OK: control 2, a name taken out, fails"
refused added '< US/Easton' 's/^US\/Eastern$/&\nUS\/Easton/'
echo "OK: control 3, a name added by hand, fails"
refused release "< $(sed -n '1s/release [0-9a-z]*/release 1999a/p' "$KEPT")" '1s/release [0-9a-z]*/release 1999a/'
echo "OK: control 4, a header with another release, fails"

echo "OK: the four controls of the list of time zones each have their own outcome and no other"
