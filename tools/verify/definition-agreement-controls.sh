#!/bin/sh
# Controls for tools/verify/definition-agreement.sh. Each makes one change to a copy of the fixtures, runs the check
# on that copy, and requires the outcome that change must have and no other. The workspace given is never edited.
#
# Usage: sh tools/verify/definition-agreement-controls.sh <workspace>
#
# Four must fail, each for its own reason:
#   1. An accepted fixture is moved into a folder below schema/accept/, and its path in coverage.json follows it.
#      The validator reads one level and passes over it; the check must fail on the number judged.
#   2. An accepted fixture is replaced by a rejected one: the check must fail on the validator's verdict.
#   3. A fixture that is valid in structure is replaced by a rejected one: the same, for valid/accept/.
#   4. A fixture is added that coverage.json does not list: the check must fail on the number listed.
#
# One must pass:
#   5. coverage.json is laid out another way, which changes nothing it says: the blanks that begin each line are
#      doubled and one is added at its end, where no JSON string can be, so this works on any layout it has. The
#      check must end on the line it ends on for the unchanged fixtures, with the same numbers.
#
# It needs no network.
set -eu

WS="${1:?usage: definition-agreement-controls.sh <workspace>}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"
T="$(mktemp -d)"

MOVED=schema/accept/trigger-http-port-highest.json
REJECTED=schema/reject/compose-absolute.json
VALID=valid/accept/refused/key-value-store.json

fail() { echo "FAIL: $*" >&2; exit 1; }

for f in "$MOVED" "$REJECTED" "$VALID"; do
  test -f "$WS/testdata/definition/$f" || fail "controls: no fixture $f to work on"
done

# copy <name>: what the check reads, at $T/<name>. The validator's packages are linked, not copied.
copy() {
  mkdir -p "$T/$1/tools/schema-check" "$T/$1/testdata"
  cp -a "$WS/schema" "$T/$1/schema"
  cp -a "$WS/testdata/definition" "$T/$1/testdata/definition"
  for f in "$WS"/tools/schema-check/*; do
    case "$f" in
      */node_modules) ln -s "$f" "$T/$1/tools/schema-check/node_modules" ;;
      *) cp -a "$f" "$T/$1/tools/schema-check/" ;;
    esac
  done
}

# must_fail <name> <the line the check must end on>
must_fail() {
  if sh "$HERE/definition-agreement.sh" "$T/$1" > "$T/$1.log" 2>&1; then
    cat "$T/$1.log" >&2
    fail "control $1: the check passed"
  fi
  test "$(grep -c '^FAIL: ' "$T/$1.log")" -eq 1 || { cat "$T/$1.log" >&2; fail "control $1: the check did not fail exactly once"; }
  grep -qxF "FAIL: $2" "$T/$1.log" || { cat "$T/$1.log" >&2; fail "control $1: the check did not fail with: $2"; }
}

# The numbers of the unchanged fixtures, which the expected lines hold.
count() { find "$WS/testdata/definition/$1" -type f -name '*.json' | wc -l | tr -d ' '; }
A="$(count schema/accept)"; R="$(count schema/reject)"; V="$(count valid/accept)"
D=testdata/definition

# 1. A fixture moved a folder down.
copy nested
mkdir "$T/nested/$D/schema/accept/nested"
mv "$T/nested/$D/$MOVED" "$T/nested/$D/schema/accept/nested/"
C="$T/nested/$D/coverage.json"
test "$(grep -cF "\"$MOVED\"" "$C")" -ge 1 || fail "control nested: coverage.json does not name $MOVED"
sed "s~\"$MOVED\"~\"schema/accept/nested/$(basename "$MOVED")\"~g" "$C" > "$C.new" && mv "$C.new" "$C"
test "$(grep -cF "\"$MOVED\"" "$C")" -eq 0 || fail "control nested: the edit did not take"
must_fail nested "the validator did not judge the $A and $R fixtures of $D/schema"
grep -qx "$((A-1)) accept, $R reject, 0 wrong" "$T/nested.log" || { cat "$T/nested.log" >&2; fail "control nested: the validator did not pass over exactly one fixture"; }
echo "OK: control 1, a fixture moved a folder down, fails on the number the validator judged"

# 2. An accepted fixture replaced by a rejected one.
copy verdict
cp "$T/verdict/$D/$REJECTED" "$T/verdict/$D/$MOVED"
must_fail verdict "the validator disagrees on $D/schema"
grep -q "^FAIL accept/$(basename "$MOVED"): expected accept" "$T/verdict.log" || { cat "$T/verdict.log" >&2; fail "control verdict: the validator did not name the fixture"; }
echo "OK: control 2, an accepted fixture replaced by a rejected one, fails on the validator's verdict"

# 3. A fixture valid in structure replaced by a rejected one.
copy valid
cp "$T/valid/$D/$REJECTED" "$T/valid/$D/$VALID"
must_fail valid "the validator disagrees on $D/valid/accept"
grep -q "$(basename "$VALID"): expected accept" "$T/valid.log" || { cat "$T/valid.log" >&2; fail "control valid: the validator did not name the fixture"; }
echo "OK: control 3, a fixture valid in structure replaced by a rejected one, fails on the validator's verdict"

# 4. A fixture coverage.json does not list.
copy unlisted
cp "$T/unlisted/$D/$REJECTED" "$T/unlisted/$D/schema/reject/zz-unlisted.json"
must_fail unlisted "$D/schema/reject holds $((R+1)) fixtures and coverage.json lists $R"
echo "OK: control 4, a fixture coverage.json does not list, fails on the number listed"

# 5. coverage.json laid out another way.
copy layout
C="$T/layout/$D/coverage.json"
sed -e 's/^\([[:blank:]]*\)/\1\1/' -e 's/$/ /' "$C" > "$C.new"
if cmp -s "$C" "$C.new"; then fail "control layout: the edit did not take"; fi
mv "$C.new" "$C"
sh "$HERE/definition-agreement.sh" "$T/layout" > "$T/layout.log" 2>&1 || { cat "$T/layout.log" >&2; fail "control layout: the check failed"; }
grep -qxF "OK: the independent validator accepts $A and $V fixtures of the definition and rejects $R, as listed" "$T/layout.log" \
  || { cat "$T/layout.log" >&2; fail "control layout: the check did not end with the numbers $A, $V and $R"; }
echo "OK: control 5, coverage.json laid out another way, passes with the same numbers"

rm -r "$T"
echo "OK: of the five controls of the definition's agreement check, four fail for their own reason and one passes"
