#!/bin/sh
# A stalled request body, and the stop, on a JVM server started as a process, with the network off.
#
#   1. The described server of Conformance@1.2.0 is started on a port with a shared secret.
#   2. StalledBody sends the head of an authorized call that announces a body and sends none of it; the listener's
#      stall limit is 30 seconds, so the connection must end between 25 and 40 seconds after the head, and a call
#      on a new connection straight after must be answered 200. The measured time is printed.
#   3. Control: the same check with bounds that exclude the 30 seconds (0 to 5000 ms) must fail.
#   4. SIGTERM ends the server gracefully: the drain, then exit status 0.
#
# Usage: sh conformance/drivers/jvm/stalled.sh <workspace> <prepared-dir> <candidate-repository>   (see common.sh)
set -eu

. "$(dirname "$0")/common.sh" "$@"
PORT=18091
TOKEN=stalled-body-secret
JAVA=$(command -v java)

(exec env PORT=$PORT CARAVAN_RPC_BIND_ADDR=127.0.0.1:$PORT CARAVAN_RPC_SHARED_SECRET=$TOKEN "$JAVA" -classpath "$DRIVER_CLASSES:$RUNTIME_JAR" conformance.driver.Server > "$T/stalled-server.out" 2> "$T/stalled-server.err") &
PID=$!
for i in $(seq 1 100); do
  grep -q '"event":"listening"' "$T/stalled-server.out" 2> /dev/null && break
  sleep 0.2
done
grep -q '"event":"listening"' "$T/stalled-server.out" || { cat "$T/stalled-server.err" >&2; fail "the server did not announce that it listens"; }
echo "the JVM server is up: $(cat "$T/stalled-server.out")"

"$JAVA" -classpath "$DRIVER_CLASSES" conformance.driver.StalledBody --port "$PORT" --token "$TOKEN" --min-ms 25000 --max-ms 40000 | tee "$T/stalled.out"
grep -q '^OK: the stalled body ended' "$T/stalled.out" || fail "the stalled body was not ended at the stall limit"

if "$JAVA" -classpath "$DRIVER_CLASSES" conformance.driver.StalledBody --port "$PORT" --token "$TOKEN" --min-ms 0 --max-ms 5000 > "$T/stalled-control.out"; then
  fail "the check passed with bounds that exclude the stall limit"
fi
echo "OK: control: with bounds of 0 to 5000 ms the same stall fails: $(sed -n 's/^stalled body: the connection ended after \([0-9]*\) ms.*/ended after \1 ms/p' "$T/stalled-control.out")"

START=$(date +%s)
kill -TERM "$PID"
STATUS=0
wait "$PID" || STATUS=$?
echo "the server was sent SIGTERM and ended with status $STATUS after $(( $(date +%s) - START )) s"
test "$STATUS" -eq 0 || { cat "$T/stalled-server.err" >&2; fail "the server did not end gracefully on SIGTERM"; }
echo "OK: the JVM server drained and ended with status 0 on SIGTERM"
