#!/bin/sh
# The JVM provider side of the described run, with the network off: the described server of Conformance@1.2.0
# and the start-up fixture, both over the provider generated from that description and both started directly as
# `java -classpath <classes> conformance.driver.<Class>`, with no shell.
#
#   1. common.sh builds the runner and the drivers.
#   2. The runner's provider suite against the JVM server (`--server-cmd`): the provider cases of the described
#      run, the version rule and Step 5 before Step 6 among them, and the onward call of `echo_trace`.
#   3. Every start-up process case against the JVM fixture (`--startup-cmd`, the described identity sent): the
#      runner prints one PASS for each case, and the ids must be exactly the 26 `process` cases of startup.json.
#   4. Two wrong identities, a newer minor (1.3.0) and another major (2.0.0), must each fail the start-up cases
#      with `interface-mismatch`.
#   5. Control: a server run against the description of 1.3.0, which the server does not serve, must fail.
#
# With a fourth argument, the compiled drivers and the runtime jar are copied there for a later step that starts
# the JVM server without building it (`verify`'s check that a server answers a withheld body).
#
# Usage: sh conformance/drivers/jvm/provider.sh <workspace> <prepared-dir> <candidate-repository> [handover-dir]
set -eu

. "$(dirname "$0")/common.sh" "$@"
HANDOVER="${4:-}"
JAVA=$(command -v java)
CP="$DRIVER_CLASSES:$RUNTIME_JAR"
cd "$WS/conformance"

# 2. The provider suite.
"$T/runner" $V --description "$D/conformance-1.2.0.interface.json" --server-cmd "$JAVA -classpath $CP conformance.driver.Server" > "$T/server.out" 2> "$T/server.err" \
  || { cat "$T/server.out" "$T/server.err" >&2; fail "the described provider suite failed against the JVM server"; }
cat "$T/server.out"
grep -q '^PASS \[server-cmd' "$T/server.out" || fail "the runner printed no PASS for the JVM server"
echo "OK: the described provider suite passed against the JVM server"

# 3. The start-up process cases.
awk '/^  "process": \[/{p=1} /^  "sequence": \[/{p=0} p && /^      "id": /' "$WS/conformance/vectors/startup.json" | sed 's/^      "id": "//; s/",$//' > "$T/process-expected.txt"
test "$(wc -l < "$T/process-expected.txt")" -eq 26 || fail "startup.json does not hold 26 process cases"
"$T/runner" --startup-vectors "$WS/conformance/vectors/startup.json" --description "$D/conformance-1.2.0.interface.json" \
  --startup-cmd "$JAVA -classpath $CP conformance.driver.StartupFixture" > "$T/startup.out" 2> "$T/startup.err" \
  || { cat "$T/startup.out" "$T/startup.err" >&2; fail "the start-up cases failed against the JVM fixture"; }
sed -n 's/^PASS \[startup \(process-[^,]*\), described Conformance@1.2.0\]$/\1/p' "$T/startup.out" > "$T/process-ran.txt"
cmp "$T/process-expected.txt" "$T/process-ran.txt" || { diff "$T/process-expected.txt" "$T/process-ran.txt" >&2; fail "the runner did not pass exactly the 26 process cases"; }
echo "start-up process cases passed: $(tr '\n' ' ' < "$T/process-ran.txt")"
echo "OK: all $(wc -l < "$T/process-ran.txt") start-up process cases passed against the JVM fixture"

# 4. Two wrong identities.
sed 's/^  "version": "1\.2\.0"$/  "version": "2.0.0"/' "$D/conformance-1.2.0.interface.json" > "$T/conformance-2.0.0.interface.json"
grep -q '"version": "2\.0\.0"' "$T/conformance-2.0.0.interface.json"
for d in "$D/conformance-1.3.0.interface.json" "$T/conformance-2.0.0.interface.json"; do
  if "$T/runner" --startup-vectors "$WS/conformance/vectors/startup.json" --startup-wait 1s --description "$d" \
      --startup-cmd "$JAVA -classpath $CP conformance.driver.StartupFixture" > "$T/wrong-identity.log" 2>&1; then
    fail "the start-up cases passed with the identity of $d"
  fi
  grep -q 'interface-mismatch' "$T/wrong-identity.log" || { head -20 "$T/wrong-identity.log" >&2; fail "the wrong identity $(basename "$d") failed, but not with interface-mismatch"; }
  echo "OK: the identity of $(basename "$d") fails with interface-mismatch: $(grep -c '^FAIL' "$T/wrong-identity.log") cases FAIL, first: $(grep -m1 '^FAIL' "$T/wrong-identity.log" | cut -c1-170)"
done

# 5. Control: the same server started with a credential other than the runner's (`env` overrides the one the runner
#    sets), so it refuses the suite's authorized calls; the runner must fail, on a call and not on its own setup.
if "$T/runner" $V --description "$D/conformance-1.2.0.interface.json" --server-cmd "env CARAVAN_RPC_SHARED_SECRET=not-the-runners $JAVA -classpath $CP conformance.driver.Server" > "$T/control.out" 2> "$T/control.err"; then
  fail "the runner passed a JVM server that refuses its credential"
fi
grep -q '^FAIL \[server-cmd' "$T/control.err" || { cat "$T/control.err" >&2; fail "the runner failed the control, but not on a server call"; }
echo "OK: control: a JVM server with another credential fails the suite: $(grep -m1 '^FAIL' "$T/control.err" | cut -c1-200)"

if [ -n "$HANDOVER" ]; then
  mkdir -p "$HANDOVER/classes"
  cp -R "$DRIVER_CLASSES/." "$HANDOVER/classes/"
  cp "$RUNTIME_JAR" "$HANDOVER/caravan-rpc-0.1.0.jar"
  echo "OK: the compiled JVM drivers and the runtime are in $HANDOVER"
fi
