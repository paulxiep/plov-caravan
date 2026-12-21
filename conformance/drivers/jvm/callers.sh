#!/bin/sh
# The JVM typed caller drivers against the Go reference peer, with the network off. Each caller version of
# Conformance (1.1.0, 1.2.0, 1.3.0) has a driver over a binding that the build generates, with the candidate
# generator, from that version's description; the runner calls the Go reference peer through it, in the described
# run, scripted peer faults included.
#
#   1. The runner is built from the working copy with the Go module cache the preparation filled.
#   2. The drivers are built from the candidate repository (the runtime and the generator come from there and from
#      nowhere else), and their own tests run. Each generated caller is what the generator writes (`--check`).
#   3. For each caller version and each mode, the runner runs the driver as `--client-cmd`: `described`, the
#      calls any caller can make, and `typed`, with --typed-caller, which adds the calls that need a caller
#      decoding by its description and asserts each declared error's "declared". The run prints the ids of the
#      calls the driver answered; they must be exactly the ids the shared vector files give that version's call
#      set (expected_ids.py), in order, so no call is silently left out.
#   4. Controls: a driver whose answers are changed (a declared error reported as generic; the last call left out)
#      must make the runner fail, and the run must see it.
#
# Usage: sh conformance/drivers/jvm/callers.sh <workspace> <prepared-dir> <candidate-repository>
#   workspace    a writable copy of the repository
#   prepared     what conformance/consumers/jvm/prepare.sh resolved; it is only read
#   candidate    the file repository with the runtime and the generator; it is only read
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
CAND="$3"
HERE=$WS/conformance/drivers/jvm
T=$(mktemp -d)
mkdir "$T/logs"
export CANDIDATE_REPO="$CAND"
fail() { echo "FAIL: $*" >&2; exit 1; }

test ! -e "$PREP/m2/build/caravanserai" || fail "the prepared Maven repository holds the SDK's own artifacts"

# 1. The runner.
cp -a "$PREP/gomod" "$T/gomod"
(cd "$WS" && GOPROXY=off GOMODCACHE="$T/gomod" GOTOOLCHAIN=local GOWORK=off GOSUMDB=off GOFLAGS=-modcacherw go -C conformance build -o "$T/runner" ./runner) > "$T/runner-build.log" 2>&1 \
  || { cat "$T/runner-build.log" >&2; fail "the runner did not build offline"; }
echo "OK: the runner built from the module cache with no network"

# 2. The drivers.
cd "$HERE"
# The generator writes into folders that exist; they are the repository's ignored output folders.
for c in 1_1_0 1_2_0 1_3_0; do mkdir -p "src/main/java/conformance/generated/caller_$c"; done
mvn -B -ntp -s "$HERE/settings.xml" -Dmaven.repo.local="$T/m2" -Dmaven.repo.local.tail="$PREP/m2" test > "$T/mvn.log" 2>&1 || { tail -60 "$T/mvn.log" >&2; fail "the drivers did not build"; }
grep -E 'Tests run: [0-9]+, Failures: 0, Errors: 0, Skipped: 0$' "$T/mvn.log" | tail -1
GEN="$HERE/target/generator/caravan-rpc-generator-0.1.0.jar:$HERE/target/generator/caravan-rpc-0.1.0.jar"
for c in 1.1.0 1.2.0 1.3.0; do
  n=$(printf '%s' "$c" | tr . _)
  test -s "$HERE/src/main/java/conformance/generated/caller_$n/Conformance.java" || fail "no generated caller for $c"
  java -classpath "$GEN" caravan.rpc.generator.Main generate --check --caller --package "conformance.generated.caller_$n" \
    --output "$HERE/src/main/java/conformance/generated/caller_$n" "$WS/conformance/testdata/descriptions/conformance-$c.interface.json" \
    || fail "the generated caller of $c is not what the generator writes"
done
echo "OK: the drivers built from the candidate repository; each generated caller is what the generator writes"
export DRIVER_CLASSES="$HERE/target/classes" RUNTIME_JAR="$HERE/target/generator/caravan-rpc-0.1.0.jar"

V="--vectors $WS/conformance/vectors/wire-v2.json --versions $WS/conformance/vectors/versions.json"
D=$WS/conformance/testdata/descriptions

# run_mode MODE VERSION ANSWER: the runner's verdict (its stdout, and its stderr in $T/runner.err) for one run.
run_mode() {
  mode="$1"; version="$2"; answer="$3"
  flag=; [ "$mode" != typed ] || flag=--typed-caller
  "$T/runner" $V --description "$D/conformance-1.2.0.interface.json" --caller-description "$D/conformance-$version.interface.json" $flag \
    --client-cmd "sh $HERE/run-driver.sh $version $T/logs/$mode-$version.jsonl $answer"
}
ids_of() { grep -o '"id":"[^"]*"' "$1" | sed 's/^"id":"//; s/"$//'; }

# 3. The runs.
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

# 4. Controls.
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
