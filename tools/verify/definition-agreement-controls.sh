#!/bin/sh
# Controls for tools/verify/definition-agreement.sh. Each makes one change to a copy of the fixtures or to the command,
# runs the check on that copy, and requires the outcome that change must have and no other. The workspace given is never
# edited. The command is built once, here, and handed to each run of the check.
#
# Usage: sh tools/verify/definition-agreement-controls.sh <workspace> [modfile]
#   modfile  as for the check; CARAVAN_BIN too names a command that is already built
#
# Eleven must fail, each for its own reason. Four on what the validator sees:
#   1. An accepted fixture is moved into a folder below schema/accept/, and its path in coverage.json follows it.
#      The validator reads one level and passes over it; the check must fail on the number judged.
#   2. An accepted fixture is replaced by a rejected one: the check must fail on the validator's verdict.
#   3. A fixture that is valid in structure is replaced by a rejected one: the same, for valid/accept/.
#   4. A fixture is added that coverage.json does not list: the check must fail on the number listed.
#
# Five on what it does not see, and the command does:
#   6. A fixture is moved from valid/accept/rules/ to valid/accept/refused/, and its path in coverage.json and its
#      expectation follow it: the check must fail on what the folder says of the command's diagnostics.
#   7. Two fixtures of one folder are exchanged: the check must fail on the SHA-256 of both.
#   8. A fixture is deleted and coverage.json still lists it: the check must fail on the number listed.
#   9. A fixture is deleted with its entry in coverage.json: the check must fail on the expectation that is left.
#  10. A fixture is replaced by another one of the same folder, under the same name: the check must fail on its SHA-256.
#
# Two on a command that is wrong itself, a stand-in that changes what the built one prints for a single fixture:
#  11. It prints a warning for a fixture that has no diagnostic: the check must fail naming that fixture.
#  12. It leaves out the first of the two refusals of a fixture, so that its exit status and its folder still fit: the
#      check must fail naming that fixture.
#
# One must pass:
#   5. coverage.json is laid out another way, which changes nothing it says: the blanks that begin each line are
#      doubled and one is added at its end, where no JSON string can be, so this works on any layout it has. The
#      check must end on the line it ends on for the unchanged fixtures, with the same numbers.
#
# It needs no network once the root module's dependencies are in the module cache.
set -eu

WS="${1:?usage: definition-agreement-controls.sh <workspace> [modfile]}"
MODFILE="${2:-}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"
T="$(mktemp -d)"

MOVED=schema/accept/trigger-http-port-highest.json
REJECTED=schema/reject/compose-absolute.json
VALID=valid/accept/refused/key-value-store.json
RULES=valid/accept/rules/access-not-allowed-database.json
TWICE=valid/accept/refused/across-code-sets-external.json

fail() { echo "FAIL: $*" >&2; exit 1; }

for f in "$MOVED" "$REJECTED" "$VALID" "$RULES" "$TWICE"; do
  test -f "$WS/testdata/definition/$f" || fail "controls: no fixture $f to work on"
done

# The command that each run of the check is handed.
COMMAND="${CARAVAN_BIN:-}"
if [ -z "$COMMAND" ]; then
  if [ -z "$MODFILE" ]; then
    MODFILE="$T/root-local.mod"
    cp "$WS/go.mod" "$MODFILE"
    cp "$WS/go.sum" "$T/root-local.sum"
    go mod edit -replace github.com/paulxiep/caravan/conformance/wire=./conformance/wire "$MODFILE"
  fi
  COMMAND="$T/caravan"
  (cd "$WS" && GOWORK=off go build -modfile="$MODFILE" -o "$COMMAND" ./cmd/caravan) || fail "controls: the command does not build"
fi
BUILT="$COMMAND"

# check <name>: runs the check on the copy, its output at $T/<name>.log.
check() { CARAVAN_BIN="$COMMAND" sh "$HERE/definition-agreement.sh" "$T/$1" > "$T/$1.log" 2>&1; }

# copy <name>: what the check reads, at $T/<name>. The validator's packages are linked, not copied.
copy() {
  mkdir -p "$T/$1/tools/schema-check" "$T/$1/testdata" "$T/$1/internal/structure"
  cp -a "$WS/schema" "$T/$1/schema"
  for f in definition expectations compose source; do
    cp -a "$WS/testdata/$f" "$T/$1/testdata/$f"
  done
  cp -a "$WS/internal/structure/testdata" "$T/$1/internal/structure/testdata"
  for f in "$WS"/tools/schema-check/*; do
    case "$f" in
      */node_modules) ln -s "$f" "$T/$1/tools/schema-check/node_modules" ;;
      *) cp -a "$f" "$T/$1/tools/schema-check/" ;;
    esac
  done
}

# must_fail <name> <the line the check must end on>
must_fail() {
  if check "$1"; then
    cat "$T/$1.log" >&2
    fail "control $1: the check passed"
  fi
  test "$(grep -c '^FAIL: ' "$T/$1.log")" -eq 1 || { cat "$T/$1.log" >&2; fail "control $1: the check did not fail exactly once"; }
  grep -qxF "FAIL: $2" "$T/$1.log" || { cat "$T/$1.log" >&2; fail "control $1: the check did not fail with: $2"; }
}

# wrong <name> <line>...: the command was found wrong in these lines, in this order, and in nothing else.
wrong() {
  name="$1"; shift
  printf 'FAIL %s\n' "$@" > "$T/$name.want"
  grep '^FAIL [^:]' "$T/$name.log" > "$T/$name.got" || true
  cmp -s "$T/$name.want" "$T/$name.got" || { cat "$T/$name.log" >&2; fail "control $name: the command was not found wrong in just this: $*"; }
}

# stand_in <name> <fixture> <sed script>: from now on the check is handed a command that prints what the built one
# prints, and for one fixture what the script makes of it. Its exit status is that of the built one.
stand_in() {
  COMMAND="$T/$1.command"
  printf '%s\n' "$3" > "$COMMAND.sed"
  cat > "$COMMAND" <<END
#!/bin/sh
cmp -s caravan.yaml "$T/$1/$D/$2" || exec "$BUILT" "\$@"
"$BUILT" "\$@" > "$COMMAND.out"
status=\$?
sed -f "$COMMAND.sed" "$COMMAND.out"
exit \$status
END
  chmod +x "$COMMAND"
}

# The numbers of the unchanged fixtures, which the expected lines hold.
count() { find "$WS/testdata/definition/$1" -type f -name '*.json' | wc -l | tr -d ' '; }
A="$(count schema/accept)"; R="$(count schema/reject)"; V="$(count valid/accept)"
F=$((A+R+V))
P=$((R+$(find "$WS/testdata/expectations" -type f -name '*.json' -exec cat {} + | grep -o '"compose"[[:blank:]]*:' | wc -l)))
D=testdata/definition
DISAGREES="the command disagrees with what is written down for $D"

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
check layout || { cat "$T/layout.log" >&2; fail "control layout: the check failed"; }
grep -qxF "OK: the independent validator accepts $A and $V fixtures of the definition and rejects $R, as listed; the built command says of all $F, in $P projects, what is written down" "$T/layout.log" \
  || { cat "$T/layout.log" >&2; fail "control layout: the check did not end with the numbers $A, $V, $R, $F and $P"; }
echo "OK: control 5, coverage.json laid out another way, passes with the same numbers"


# 6. A fixture moved to the folder of another outcome.
copy outcome
TO="valid/accept/refused/$(basename "$RULES")"
for d in definition expectations; do
  test ! -e "$T/outcome/testdata/$d/$TO" || fail "control outcome: there is a $TO already"
  mv "$T/outcome/testdata/$d/$RULES" "$T/outcome/testdata/$d/$TO"
done
C="$T/outcome/$D/coverage.json"
sed "s~\"$RULES\"~\"$TO\"~g" "$C" > "$C.new" && mv "$C.new" "$C"
test "$(grep -cF "\"$TO\": {" "$C")" -eq 1 || fail "control outcome: the edit did not take"
must_fail outcome "$DISAGREES"
wrong outcome "$TO context 0: the folder valid/accept/refused takes a refusal and no error of the rules; got error definition.access-not-allowed at \"/entries/worker/uses/0/access\""
echo "OK: control 6, a fixture moved to the folder of another outcome, fails on what the command says of it"

# 7. Two fixtures of one folder exchanged.
copy exchanged
mv "$T/exchanged/$D/$VALID" "$T/exchanged.json"
mv "$T/exchanged/$D/$TWICE" "$T/exchanged/$D/$VALID"
mv "$T/exchanged.json" "$T/exchanged/$D/$TWICE"
must_fail exchanged "$DISAGREES"
wrong exchanged "$TWICE: its SHA-256 is not the one in coverage.json" "$VALID: its SHA-256 is not the one in coverage.json"
echo "OK: control 7, two fixtures of one folder exchanged, fails on the SHA-256 of both"

# 8. A fixture deleted that coverage.json still lists.
copy deleted
rm "$T/deleted/$D/$VALID"
must_fail deleted "$D/valid/accept holds $((V-1)) fixtures and coverage.json lists $V"
echo "OK: control 8, a fixture deleted that coverage.json still lists, fails on the number listed"

# 9. A fixture deleted with its entry, which stands on a line of its own and is not the last.
copy orphaned
rm "$T/orphaned/$D/$VALID"
C="$T/orphaned/$D/coverage.json"
test "$(grep -cF "\"$VALID\": {" "$C")" -eq 1 || fail "control orphaned: coverage.json does not list $VALID on one line"
grep -vF "\"$VALID\": {" "$C" > "$C.new" && mv "$C.new" "$C"
must_fail orphaned "$DISAGREES"
wrong orphaned "$VALID: an expectation without a fixture"
echo "OK: control 9, a fixture deleted with its entry in coverage.json, fails on the expectation that is left"

# 10. A fixture replaced by another one of the same folder.
copy replaced
rm "$T/replaced/$D/$VALID"
cp "$T/replaced/$D/$TWICE" "$T/replaced/$D/$VALID"
must_fail replaced "$DISAGREES"
wrong replaced "$VALID: its SHA-256 is not the one in coverage.json"
echo "OK: control 10, a fixture replaced by another one of the same folder, fails on its SHA-256"

# 11. A command that prints a diagnostic too many.
copy more
stand_in more "$MOVED" 's/\[\]/[{"code":"definition.made-up","message":"m","severity":"warning"}]/'
must_fail more "$DISAGREES"
wrong more "$MOVED context 0: rules: expected none; got warning definition.made-up at \"\"" \
  "$MOVED context 0: the folder schema/accept takes no diagnostic; got warning definition.made-up at \"\""
echo "OK: control 11, a command that prints a diagnostic too many for one fixture, fails naming it"

# 12. A command that prints a diagnostic too few.
copy fewer
stand_in fewer "$TWICE" 's/\[{[^{}]*},/[/'
must_fail fewer "$DISAGREES"
LAST='error target.external at "/targets/local/seams/Billing"'
wrong fewer "$TWICE context 0: refusals: expected error target.across-code-sets at \"/targets/local/seams/Billing\", $LAST; got $LAST"
echo "OK: control 12, a command that prints a diagnostic too few for one fixture, fails naming it"

rm -r "$T"
echo "OK: of the twelve controls of the definition's agreement check, eleven fail for their own reason and one passes"
