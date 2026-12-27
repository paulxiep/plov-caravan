#!/bin/sh
# Controls of tools/verify/reader-fuzz.sh: the run must fail when a fuzz target fails, and when the target it is
# asked for does not exist. They run it on a small package with fuzz targets of its own, made in the workspace for
# these controls only and removed when they end, and each requires the script's own closing line.
#
# Usage: sh tools/verify/reader-fuzz-controls.sh <workspace> <modfile>
#   workspace  a copy of the repository
#   modfile    the alternate module file tools/verify/root-module.sh wrote
set -eu

WS="${1:?usage: reader-fuzz-controls.sh <workspace> <modfile>}"
MODFILE="${2:?usage: reader-fuzz-controls.sh <workspace> <modfile>}"
HERE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"

fail() { echo "FAIL: $*" >&2; exit 1; }

cd "$WS"
# A package of the module that exists for these controls only, removed when they end.
CONTROL=internal/zzfuzzcontrol
test ! -e "$CONTROL" || fail "$CONTROL exists already"
OUT="$(mktemp)"
# The package must not outlive the controls, an interrupted run included: a shell runs its exit trap on a signal
# only when the signal is trapped too.
trap 'rm -r "${WS:?}/${CONTROL:?}"; rm "$OUT"' EXIT
trap 'exit 1' HUP INT TERM
mkdir "$CONTROL"
printf 'package zzfuzzcontrol\n' > "$CONTROL/doc.go"
cat > "$CONTROL/control_test.go" <<'EOF'
package zzfuzzcontrol

import (
	"bytes"
	"testing"
)

// FuzzSound accepts every text.
func FuzzSound(f *testing.F) {
	f.Add([]byte("a"))
	f.Fuzz(func(t *testing.T, text []byte) {})
}

// FuzzFaulty fails on a text the engine has to find: none of its seeds holds the byte.
func FuzzFaulty(f *testing.F) {
	f.Add([]byte("a"))
	f.Fuzz(func(t *testing.T, text []byte) {
		if bytes.IndexByte(text, 'z') >= 0 {
			t.Fatal("a text with the byte z")
		}
	})
}
EOF

# run <target> <count>: the script on the control package; its output is left in $OUT.
run() { sh "$HERE/reader-fuzz.sh" "$WS" "$MODFILE" "./$CONTROL" "$1" "$2" > "$OUT" 2>&1; }

run FuzzSound 2000 || { cat "$OUT"; fail "control sound: a target that accepts every text did not pass"; }
grep -q '^OK: FuzzSound of ./internal/zzfuzzcontrol answered [0-9]* made-up texts without a failure$' "$OUT" \
  || { cat "$OUT"; fail "control sound: the closing line is not the script's"; }
echo "OK: control 1, a target that accepts every text, passes"

if run FuzzFaulty 2000000; then cat "$OUT"; fail "control faulty: a target that fails on a text passed"; fi
grep -q '^FAIL: FuzzFaulty of ./internal/zzfuzzcontrol failed on a text; it is printed above$' "$OUT" \
  || { cat "$OUT"; fail "control faulty: the script did not fail for its own reason"; }
grep -q '^--- ./internal/zzfuzzcontrol/testdata/fuzz/FuzzFaulty/' "$OUT" \
  || { cat "$OUT"; fail "control faulty: the text that failed was not printed"; }
echo "OK: control 2, a target that fails on a text the engine finds, fails, and the text is printed"

if run FuzzAbsent 2000; then cat "$OUT"; fail "control absent: a target that does not exist passed"; fi
grep -q '^FAIL: ./internal/zzfuzzcontrol has no fuzz target FuzzAbsent$' "$OUT" \
  || { cat "$OUT"; fail "control absent: the script did not fail for its own reason"; }
echo "OK: control 3, a target that does not exist, fails"

echo "OK: the three controls of the reader's fuzz run each have their own outcome and no other"
