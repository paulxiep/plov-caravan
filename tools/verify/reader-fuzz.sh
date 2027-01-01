#!/bin/sh
# The definition's reader meets text nobody wrote a test for and still answers: a counted run of Go's fuzzing engine
# over its fuzz target, which starts from every fixture and requires, for each text it makes, no panic and the
# reader's own invariants.
#
# Usage: sh tools/verify/reader-fuzz.sh <workspace> <modfile> [package target count]
#   workspace  a copy of the repository; a text that fails is written below it, and printed
#   modfile    the alternate module file tools/verify/root-module.sh wrote
#   package    the package that holds the target (default: ./internal/load)
#   target     the fuzz target (default: FuzzDefinition)
#   count      how many texts to try (default: 200000)
#
# The run is counted, not timed, so a slow machine takes longer and tries as many. The engine chooses its texts by
# what the code does with them, so two runs do not try the same ones: a failure is a real text the reader fails on,
# and it is printed in the form `go test` reads back, to be kept as a fixture when the fault is fixed.
#
# A target that does not exist fails here; the go command alone would warn and pass. A run that tried fewer texts
# than asked fails too. It needs no network.
set -eu

WS="${1:?usage: reader-fuzz.sh <workspace> <modfile> [package target count]}"
MODFILE="${2:?usage: reader-fuzz.sh <workspace> <modfile> [package target count]}"
PACKAGE="${3:-./internal/load}"
TARGET="${4:-FuzzDefinition}"
COUNT="${5:-200000}"

fail() { echo "FAIL: $*" >&2; exit 1; }

cd "$WS"
test -f "$MODFILE" || fail "no module file at $MODFILE"
test -d "$PACKAGE" || fail "no package $PACKAGE in $WS"

listed="$(GOWORK=off go test -modfile="$MODFILE" -list "^$TARGET\$" "$PACKAGE")" \
  || fail "the tests of $PACKAGE do not build"
printf '%s\n' "$listed" | grep -qx -- "$TARGET" || fail "$PACKAGE has no fuzz target $TARGET"

LOG="$(mktemp)"
trap 'rm "$LOG"' EXIT
if ! GOWORK=off go test -modfile="$MODFILE" -run '^$' -fuzz "^$TARGET\$" -fuzztime "${COUNT}x" "$PACKAGE" > "$LOG" 2>&1; then
  cat "$LOG"
  if [ -d "$PACKAGE/testdata/fuzz/$TARGET" ]; then
    for text in "$PACKAGE/testdata/fuzz/$TARGET"/*; do
      echo "--- $text"
      cat "$text"
    done
  fi
  fail "$TARGET of $PACKAGE failed on a text; it is printed above"
fi

# The engine's last progress line says how many texts it ran.
tried="$(sed -n 's/^fuzz: elapsed: .*, execs: \([0-9][0-9]*\) .*/\1/p' "$LOG" | tail -n 1)"
[ -n "$tried" ] || { cat "$LOG"; fail "the run of $TARGET does not say how many texts it tried"; }
[ "$tried" -ge "$COUNT" ] || { cat "$LOG"; fail "$TARGET tried $tried texts, fewer than $COUNT"; }
echo "OK: $TARGET of $PACKAGE answered $tried made-up texts without a failure"
