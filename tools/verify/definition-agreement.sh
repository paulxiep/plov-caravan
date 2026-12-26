#!/bin/sh
# The independent validator's verdict on the definition's fixtures: schema/definition.json, judged by the validator
# in tools/schema-check, against every fixture testdata/definition/coverage.json lists.
#
# Usage: sh tools/verify/definition-agreement.sh <workspace>
#   workspace  a copy of the repository in which tools/schema-check has its packages installed
#
# The Go check judges the same files in the tests of internal/structure, which also compare the files' names, places
# and contents with coverage.json. What this script adds is the second, unrelated validator, and the proof that it
# judged the same set: for each of the three kinds of fixture, the number the validator reports must equal the
# number of files found below that folder at any depth, and the number coverage.json lists. The validator reads one
# level of a folder, so a fixture moved into a folder below would be passed over in silence; the counts catch that.
#
#   schema/accept/   the validator accepts each
#   schema/reject/   the validator rejects each
#   valid/accept/**  valid in structure and found wrong by a later check: the validator accepts each. They lie one
#                    folder down, so they are copied to one folder with an expectation file that names each.
#
# It needs no network.
set -eu

WS="${1:?usage: definition-agreement.sh <workspace>}"

cd "$WS"
CORPUS=testdata/definition
SCHEMA=schema/definition.json
CHECK=tools/schema-check/check.ts
LISTED=tools/schema-check/listed.ts

fail() { echo "FAIL: $*" >&2; exit 1; }

test -f "$SCHEMA" || fail "no $SCHEMA in $WS"
test -f "$CORPUS/coverage.json" || fail "no $CORPUS/coverage.json in $WS"
test -d tools/schema-check/node_modules || fail "the validator's packages are not installed in tools/schema-check"

# found <folder>: the .json files below it, at any depth.
found() { find "$CORPUS/$1" -type f -name '*.json' | wc -l | tr -d ' '; }
# listed <folder>: the files coverage.json lists below it, whatever the layout of its text.
counts="$(node "$LISTED" "$CORPUS/coverage.json" schema/accept schema/reject valid/accept)" \
  || fail "cannot count the files $CORPUS/coverage.json lists"
listed() { printf '%s\n' "$counts" | sed -n "s~^$1 ~~p"; }

accept="$(found schema/accept)"
reject="$(found schema/reject)"
valid="$(found valid/accept)"
for pair in "schema/accept:$accept" "schema/reject:$reject" "valid/accept:$valid"; do
  folder="${pair%%:*}"; count="${pair##*:}"
  [ "$count" -gt 0 ] || fail "no fixture below $CORPUS/$folder"
  [ "$(listed "$folder")" -eq "$count" ] \
    || fail "$CORPUS/$folder holds $count fixtures and coverage.json lists $(listed "$folder")"
done

OUT="$(mktemp -d)"

# The two folders the structure alone decides.
node "$CHECK" "$SCHEMA" "$CORPUS/schema" > "$OUT/schema.out" || { cat "$OUT/schema.out"; fail "the validator disagrees on $CORPUS/schema"; }
cat "$OUT/schema.out"
grep -qx "$accept accept, $reject reject, 0 wrong" "$OUT/schema.out" \
  || fail "the validator did not judge the $accept and $reject fixtures of $CORPUS/schema"

# The fixtures that are valid in structure.
mkdir "$OUT/valid"
manifest="{"; sep=""; n=0
for f in $(find "$CORPUS/valid/accept" -type f -name '*.json' | LC_ALL=C sort); do
  n=$((n+1)); b="$n-$(basename "$f")"
  cp "$f" "$OUT/valid/$b"
  manifest="$manifest$sep\"$b\":{\"schema\":\"accept\"}"; sep=","
done
printf '%s}\n' "$manifest" > "$OUT/valid/expect.json"
node "$CHECK" "$SCHEMA" "$OUT/valid" > "$OUT/valid.out" || { cat "$OUT/valid.out"; fail "the validator disagrees on $CORPUS/valid/accept"; }
cat "$OUT/valid.out"
grep -qx "$valid accept, 0 reject, 0 wrong" "$OUT/valid.out" \
  || fail "the validator did not judge the $valid fixtures of $CORPUS/valid/accept"

rm -r "$OUT"
echo "OK: the independent validator accepts $accept and $valid fixtures of the definition and rejects $reject, as listed"
