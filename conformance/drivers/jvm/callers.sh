#!/bin/sh
# The JVM typed caller drivers against the Go reference peer, with the network off. Each caller version of
# Conformance (1.1.0, 1.2.0, 1.3.0) has a driver over a binding that the build generates, with the candidate
# generator, from that version's description; the runner calls the Go reference peer through it, in the described
# run, scripted peer faults included.
#
#   1. common.sh builds the runner and the drivers.
#   2. For each caller version and each mode, the runner runs the driver as `--client-cmd`: `described`, the
#      calls any caller can make, and `typed`, with --typed-caller, which adds the calls that need a caller
#      decoding by its description and asserts each declared error's "declared". The run prints the ids of the
#      calls the driver answered; they must be exactly the ids the shared vector files give that version's call
#      set (expected_ids.py), in order, so no call is silently left out.
#   3. Controls: a driver whose answers are changed (a declared error reported as generic; the last call left out)
#      must make the runner fail, and the run must see it.
#
# Usage: sh conformance/drivers/jvm/callers.sh <workspace> <prepared-dir> <candidate-repository>   (see common.sh)
set -eu

. "$(dirname "$0")/common.sh" "$@"

# run_mode MODE VERSION ANSWER: the runner's verdict (its stdout, and its stderr in $T/runner.err) for one run.
run_mode() {
  mode="$1"; version="$2"; answer="$3"
  flag=; [ "$mode" != typed ] || flag=--typed-caller
  "$T/runner" $V --description "$D/conformance-1.2.0.interface.json" --caller-description "$D/conformance-$version.interface.json" $flag \
    --client-cmd "sh $HERE/run-driver.sh $version $T/logs/$mode-$version.jsonl $answer"
}

# 2. The runs.
for mode in described typed; do
  expect_mode=typed; [ "$mode" != described ] || expect_mode=untyped
  for c in 1.2.0 1.1.0 1.3.0; do
    run_mode "$mode" "$c" none > "$T/runner.out" 2> "$T/runner.err" || { cat "$T/runner.out" "$T/runner.err" >&2; fail "the runner failed the $mode run of the $c caller"; }
    python "$HERE/expected_ids.py" "$WS/conformance/vectors/wire-v2.json" "$WS/conformance/vectors/versions.json" "$c" "$expect_mode" > "$T/expected.txt"
    ids_of "$T/logs/$mode-$c.jsonl" > "$T/ran.txt"
    cmp "$T/expected.txt" "$T/ran.txt" || { diff "$T/expected.txt" "$T/ran.txt" | head -20 >&2; fail "the $mode run of $c did not answer exactly the calls of its set"; }
    n=$(wc -l < "$T/ran.txt")
    test "$n" -gt 0 || fail "no call ran"
    grep -c '^PASS' "$T/runner.out" > /dev/null || fail "the runner printed no PASS"
    echo "caller $c, $mode run: $(cat "$T/runner.out") -- $n calls answered, $n expected, the same ids in the same order"
    echo "  ids: $(tr '\n' ' ' < "$T/ran.txt")"
  done
done
echo "OK: the runner passed every caller version in both modes, and each driver answered exactly its call set"

# 3. Controls.
if run_mode typed 1.2.0 declared-generic > "$T/control.out" 2> "$T/control.err"; then
  cat "$T/control.out" >&2; fail "the runner passed a driver that reports declared errors as generic"
fi
grep -qE '^FAIL \[client-cmd.*declared' "$T/control.err" || { cat "$T/control.err" >&2; fail "the runner failed the control, but not on a declared error"; }
grep -m1 '^FAIL' "$T/control.err" | cut -c1-300
echo "OK: control: a driver that reports a declared error as generic fails the typed run"
if run_mode typed 1.2.0 drop-last > "$T/control.out" 2> "$T/control.err"; then
  cat "$T/control.out" >&2; fail "the runner passed a driver that left out its last call"
fi
grep -m1 '^FAIL' "$T/control.err" | cut -c1-300
python "$HERE/expected_ids.py" "$WS/conformance/vectors/wire-v2.json" "$WS/conformance/vectors/versions.json" 1.2.0 typed > "$T/expected.txt"
ids_of "$T/logs/typed-1.2.0.jsonl" > "$T/ran.txt"
if cmp -s "$T/expected.txt" "$T/ran.txt"; then fail "the id check did not see the call left out"; fi
echo "OK: control: a driver that leaves out its last call fails the runner, and the id check sees the subset"
