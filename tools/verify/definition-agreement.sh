#!/bin/sh
# Two verdicts on the definition's fixtures that owe nothing to the Go tests: that of the independent validator in
# tools/schema-check, which judges each against schema/definition.json, and that of the built command, whose
# diagnostics are compared with what is written down for each.
#
# Usage: sh tools/verify/definition-agreement.sh <workspace> [modfile]
#   workspace  a copy of the repository in which tools/schema-check has its packages installed
#   modfile    the alternate module file the command is built with, as tools/verify/root-module.sh writes it (default:
#              one written here the same way, in a temporary directory)
#
#   CARAVAN_BIN  an environment variable: the absolute path of a command that is already built. Nothing is built then,
#                and no module file is needed. The controls of this check set it, and no step that verifies the
#                repository does.
#
# The Go tests judge the same files: those of internal/structure also compare the files' names, places and contents
# with coverage.json. What this script adds is a second opinion, and the proof that it was given on the same set.
#
# The validator: for each of the three kinds of fixture, the number it reports must equal the number of files found
# below that folder at any depth, and the number coverage.json lists. The validator reads one level of a folder, so a
# fixture moved into a folder below would be passed over in silence; the counts catch that.
#
#   schema/accept/   the validator accepts each
#   schema/reject/   the validator rejects each
#   valid/accept/**  valid in structure and found wrong by a later check: the validator accepts each. They lie one
#                    folder down, so they are copied to one folder with an expectation file that names each.
#
# The command: to the validator the folders below valid/accept/ are all the same, and so are two files of one folder.
# tools/schema-check/command.ts sees those apart. It requires each fixture to have the bytes coverage.json states,
# runs `caravan validate --json` in a project made from each context of its expectation in testdata/expectations, and
# compares the diagnostics and the exit status with the expectation and with the folder; a rejected fixture must have
# the one finding internal/structure/testdata/reject.golden.json gives it. The number of fixtures and projects it
# judged must equal the number counted here.
#
# It needs no network once the root module's dependencies are in the module cache.
set -eu

WS="${1:?usage: definition-agreement.sh <workspace> [modfile]}"
MODFILE="${2:-}"

cd "$WS"
CORPUS=testdata/definition
SCHEMA=schema/definition.json
CHECK=tools/schema-check/check.ts
LISTED=tools/schema-check/listed.ts
COMMAND=tools/schema-check/command.ts
EXPECTATIONS=testdata/expectations
REJECTED=internal/structure/testdata/reject.golden.json

fail() { echo "FAIL: $*" >&2; exit 1; }

test -f "$SCHEMA" || fail "no $SCHEMA in $WS"
test -f "$CORPUS/coverage.json" || fail "no $CORPUS/coverage.json in $WS"
test -d "$EXPECTATIONS" || fail "no $EXPECTATIONS in $WS"
test -f "$REJECTED" || fail "no $REJECTED in $WS"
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

# The command, built from this workspace against its own description reader.
CARAVAN="${CARAVAN_BIN:-}"
if [ -z "$CARAVAN" ]; then
  if [ -z "$MODFILE" ]; then
    MODFILE="$OUT/root-local.mod"
    cp go.mod "$MODFILE"
    cp go.sum "$OUT/root-local.sum"
    go mod edit -replace github.com/paulxiep/caravan/conformance/wire=./conformance/wire "$MODFILE"
  fi
  CARAVAN="$OUT/caravan"
  GOWORK=off go build -modfile="$MODFILE" -o "$CARAVAN" ./cmd/caravan || fail "the command does not build"
fi

# A rejected fixture is one project, and an accepted one is a project for each context of its expectation.
fixtures=$((accept+reject+valid))
contexts="$(find "$EXPECTATIONS" -type f -name '*.json' -exec cat {} + | grep -o '"compose"[[:blank:]]*:' | wc -l | tr -d ' ')"
projects=$((reject+contexts))
status=0
node "$COMMAND" "$CARAVAN" testdata "$REJECTED" > "$OUT/command.out" || status=$?
cat "$OUT/command.out"
[ "$status" -le 1 ] || fail "the command could not be tried on $CORPUS"
[ "$status" -eq 0 ] || fail "the command disagrees with what is written down for $CORPUS"
grep -qx "$fixtures fixtures, $projects projects, 0 wrong" "$OUT/command.out" \
  || fail "the command was not tried on the $fixtures fixtures of $CORPUS in $projects projects"

rm -r "$OUT"
echo "OK: the independent validator accepts $accept and $valid fixtures of the definition and rejects $reject, as listed; the built command says of all $fixtures, in $projects projects, what is written down"
