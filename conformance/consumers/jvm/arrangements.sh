#!/bin/sh
# One unchanged build, moved by settings alone. It starts the distributions application.sh assembled, builds nothing and
# writes nothing into them, so their folder can be mounted read-only. It needs `node` and `java` on the PATH, nothing
# else of a toolchain, and exits non-zero on the first thing that does not hold.
#
#   1. The files are those of manifest.sha256, and the JVM's own (its `java` and its lib/modules) are recorded. Both are
#      compared again after everything.
#   2. topology.ts same-build runs java-scala, java-only and scala-java in every arrangement its header lists: the same
#      answers whether Billing is in the process, also served, or in another one, and on a remote failure one attempt
#      and no local call. topology.ts separate-roots runs caller with serve, and with mount, whose own route /about
#      answers.
#   3. Controls: nine applications that answer as they should, or nearly, and are each wrong in one way. topology.ts must
#      refuse each with the diagnostic of that fault, and with none of the other eight's.
#        broken-self-call            calls Billing over HTTP at its own address, where it serves Billing itself
#        broken-hidden-self-call     the same, and prints no line for it
#        broken-fabricated-failure   answers the expected 502 without calling
#        broken-claimed-attempt      the same, and prints the line of an attempt
#        broken-second-send          sends a call again when its reply was lost
#        broken-hidden-second-send   tries again when no connection opened, and prints no line for it
#        broken-trusts-proxy         takes a proxy's 503 for an error Billing declares
#        broken-empty-signature      sends the signature as empty when its request has none, and does not leave it out
#        broken-doubled-deadline     waits twice as long as its settings say
#
# Usage: sh conformance/consumers/jvm/arrangements.sh <workspace> <distributions>
#   workspace       a copy of the repository; it is only read
#   distributions   the <out> of application.sh; it is only read
set -eu

WS=$(cd "$1" && pwd)
DIST=$(cd "$2" && pwd)
T=$(mktemp -d)
fail() { echo "FAIL: $*" >&2; exit 1; }
topology() { node "$WS/conformance/consumers/typescript/topology.ts" "$@"; }

# ---- 1. The build and the JVM
JVM=$(dirname "$(dirname "$(readlink -f "$(command -v java)")")")
jvm_files() { sha256sum "$JVM/bin/java" "$JVM/lib/modules"; }
manifest_holds() {
  (cd "$DIST" && sha256sum -c manifest.sha256) > "$T/manifest.log" 2>&1 || { grep -v ': OK$' "$T/manifest.log" >&2; fail "the distributions are not those of manifest.sha256 $1"; }
  (cd "$DIST" && find . -type f ! -path ./manifest.sha256 | sed 's|^\./||' | LC_ALL=C sort) > "$T/found"
  sed 's/^[0-9a-f]*  //' "$DIST/manifest.sha256" | cmp - "$T/found" || fail "the distributions hold a file that manifest.sha256 does not $1"
}
manifest_holds "before the runs"
jvm_files > "$T/jvm.before"
java -version 2>&1 | head -1
cat "$T/jvm.before"
echo "OK: $(wc -l < "$DIST/manifest.sha256") files as in manifest.sha256, sha256:$(sha256sum < "$DIST/manifest.sha256" | cut -d' ' -f1)"

# ---- 2. The arrangements
topology same-build java-scala "$DIST/java-scala" bin/orders --omits-defaults
topology same-build java-only "$DIST/java-only" bin/orders --omits-defaults
topology same-build scala-java "$DIST/scala-java" bin/orders --omits-defaults
topology separate-roots "caller and serve" "$DIST/caller" bin/orders-caller "$DIST/serve" bin/billing-serve --omits-defaults
topology separate-roots "caller and mount" "$DIST/caller" bin/orders-caller "$DIST/mount" bin/billing-mount /about --omits-defaults

# ---- 3. The controls
CHARGE='/charges?customer=c1&amount=250'
# diagnosed FAULT LOG: the log of topology.ts holds the diagnostic of the fault. Its lines are compared whole.
diagnosed() {
  case $1 in
    self-call) grep -qxF 'FAIL: same-build broken-self-call: Orders (main+serve) sent 5 request(s) in all, not 0' "$2" ;;
    hidden-self-call) grep -qxF "FAIL: same-build broken-hidden-self-call: main+serve: for $CHARGE, the kernel counted 1 connection(s) opened, not 0" "$2" ;;
    fabricated-failure) grep -qxF "FAIL: same-build broken-fabricated-failure: the provider stopped: for $CHARGE, Orders attempted HTTP 0 time(s), not 1" "$2" ;;
    claimed-attempt) grep -qxF "FAIL: same-build broken-claimed-attempt: the provider stopped: for $CHARGE, the kernel counted 0 connection(s) opened, not 1" "$2" ;;
    second-send) grep -qxF "FAIL: same-build broken-second-send: the reply dropped: for $CHARGE, Orders attempted HTTP 2 time(s), not 1" "$2" ;;
    hidden-second-send) grep -qxF "FAIL: same-build broken-hidden-second-send: the provider stopped: for $CHARGE, the kernel counted 2 connection(s) opened, not 1" "$2" ;;
    # The answer it gave is on the line after.
    trusts-proxy) grep -xF -A1 "FAIL: same-build broken-trusts-proxy: a spurious error code: $CHARGE gives" "$2" | grep -q '^  {"status":402,"type":"application/json","value":{"error":"CardDeclined",' ;;
    # The body it sent is on the line after.
    empty-signature) grep -xF -A1 "FAIL: same-build broken-empty-signature: two processes: for $CHARGE, the relay saw the body" "$2" | grep -q '^  {"args":{.*"signature":""[,}]' ;;
    # Twice the deadline of 1000 ms, less at most half a second between the call's beginning and its request.
    doubled-deadline) grep -xE "FAIL: same-build broken-doubled-deadline: the provider frozen: for [^ ]*, Orders held the connection for (1[5-9]|2[0-9])[0-9][0-9] ms with a deadline of 1000 ms" "$2" > "$T/doubled" ;;
    *) fail "no such fault: $1" ;;
  esac
}
FAULTS="self-call hidden-self-call fabricated-failure claimed-attempt second-send hidden-second-send trusts-proxy empty-signature doubled-deadline"
for fault in $FAULTS; do
  if topology same-build "broken-$fault" "$DIST/broken-$fault" bin/orders --omits-defaults > "$T/$fault.log" 2>&1; then cat "$T/$fault.log" >&2; fail "topology.ts passes broken-$fault"; fi
  diagnosed "$fault" "$T/$fault.log" || { cat "$T/$fault.log" >&2; fail "topology.ts refuses broken-$fault, but not for that fault"; }
  sed -n '/^FAIL: /,/^-----/{/^-----/!p;}' "$T/$fault.log" | cut -c1-200
done
# Each check above is a pattern that decides: it must not accept another fault's log with the names exchanged either.
for fault in $FAULTS; do
  for other in $FAULTS; do
    test "$fault" != "$other" || continue
    sed "s/broken-$other/broken-$fault/" "$T/$other.log" > "$T/exchanged.log"
    if diagnosed "$fault" "$T/exchanged.log"; then fail "the check for $fault accepts what $other causes"; fi
  done
done
echo "OK: controls: topology.ts refuses each of the nine wrong applications with its own diagnostic"

# ---- 1 again
manifest_holds "after the runs"
jvm_files | cmp - "$T/jvm.before" || fail "the JVM's own files changed"
echo "OK: the same build and the same JVM before and after every run"
