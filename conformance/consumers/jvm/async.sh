#!/bin/sh
# The JVM SDK from Scala code that is asynchronous, with the network off: one sbt build (async/) with a program on
# plain Scala futures and one on Cats Effect. Both take the SDK's runtime and generator from the candidate file
# repository and run in processes of their own. Each program compares what it saw and prints a line only for what
# held; this script then compares the lines with the program's expected.txt, so a check that did not run fails too.
#
#   1. The generator, resolved by sbt, writes each program's Java file from its description.
#   2. futures: a provider and a caller written with Future, asJava and asScala, in one process and over HTTP on
#      loopback: collections, a nullable field, bytes, a record pattern, a void method, a declared error by type and
#      an ordinary exception. Cats Effect is not on its class path.
#   3. effects: a call is sent when its effect runs, once for each run, and not when the effect is built; cancelling
#      or timing out the effect closes the connection, as a relay between caller and server sees it; the caller's
#      cancel reaches a provider in the same process and not a remote one; trace context, deadlines and typed
#      failures; and a held call is answered while the server drains, before the provider's dispatcher closes.
#
# The controls are in the programs, beside the checks they belong to ("control:" lines), and in step 0 below for the
# comparison of the lines.
#
# Usage: sh conformance/consumers/jvm/async.sh <workspace> <prepared-dir> <candidate-repository>
#   workspace    a writable copy of the repository
#   prepared     what prepare.sh resolved; it is only read
#   candidate    the file repository with the runtime and the generator; it is only read
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
CAND="$3"
T=$(mktemp -d)
A=$T/async
fail() { echo "FAIL: $*" >&2; exit 1; }

# lines PROGRAM LOG: what the program printed as proved, without the prefix sbt gives a forked program's output
lines() { sed -n "s/^\(\[info\] \)\{0,1\}$1: /$1: /p" "$2"; }
# same_lines PROGRAM LOG EXPECTED: the program proved exactly the expected lines, in order
same_lines() { lines "$1" "$2" > "$T/seen.txt"; diff "$3" "$T/seen.txt" > "$T/lines.diff"; }

# 0. The comparison accepts the expected lines and refuses a log that lacks one or has one more.
printf '%s\n' 'p: one' 'p: two' > "$T/canned.txt"
printf '%s\n' '[info] running p.Main' '[info] p: one' 'p: two' '[info] p (measured): 3 ms' > "$T/canned.log"
same_lines p "$T/canned.log" "$T/canned.txt" || fail "the comparison refuses the lines it waits for"
grep -v two "$T/canned.log" > "$T/canned-short.log"
if same_lines p "$T/canned-short.log" "$T/canned.txt"; then fail "the comparison accepts a missing line"; fi
grep -qxF '< p: two' "$T/lines.diff" || fail "the comparison does not name the missing line"
{ cat "$T/canned.log"; echo 'p: three'; } > "$T/canned-long.log"
if same_lines p "$T/canned-long.log" "$T/canned.txt"; then fail "the comparison accepts a line nobody expects"; fi
echo "OK: the comparison of the lines refuses a missing and an unexpected line"

# 1. Generate, in a copy of the build, with sbt's caches in writable copies.
cp -R "$WS/conformance/consumers/jvm/async" "$A"
mkdir -p "$A/generator" "$A/effects/src/main/java/orders" "$T/cache-sbt"
cp "$WS/conformance/consumers/typescript/billing.interface.json" "$A/effects/src/main/java/orders/"
cp -a "$PREP/coursier" "$T/cache-coursier"
cp -a "$PREP/sbt/." "$T/cache-sbt/"
export COURSIER_CACHE="$T/cache-coursier"
run_sbt() { # run_sbt LOG COMMAND...
  log="$1"; shift
  (cd "$A" && sbt --server --batch --sbt-dir "$T/cache-sbt/global" --sbt-boot "$T/cache-sbt/boot" --sbt-cache "$T/cache-sbt/cache" \
    "-Dcandidate.repo=file://$CAND" "$@") > "$log" 2>&1
}
GEN="generator/runMain caravan.rpc.generator.Main generate"
CATALOG=$A/futures/src/main/java/catalog
ORDERS=$A/effects/src/main/java/orders
run_sbt "$T/generate.log" "$GEN $CATALOG/catalog.interface.json" "$GEN $ORDERS/billing.interface.json" \
  || { tail -60 "$T/generate.log" >&2; fail "sbt could not run the generator from the candidate repository"; }
test -s "$CATALOG/Catalog.java" && test -s "$ORDERS/Billing.java" || fail "the generator did not write Catalog.java and Billing.java"
echo "OK: the generator wrote Catalog.java for futures and Billing.java for effects"

# 2, 3. Each program compiles, runs and exits 0, and proved every line of its expected.txt.
prove() { # prove PROGRAM MAIN
  run_sbt "$T/$1.log" "$1/runMain $2" || { tail -60 "$T/$1.log" >&2; fail "$1 did not build and run"; }
  same_lines "$1" "$T/$1.log" "$A/$1/expected.txt" || { cat "$T/lines.diff" >&2; fail "$1 did not prove the lines of $1/expected.txt"; }
  cat "$T/seen.txt"
  lines "$1 (measured)" "$T/$1.log"
  echo "OK: $1 proved the $(wc -l < "$T/seen.txt") lines of its expected.txt"
}
prove futures catalog.Main
prove effects orders.Main
echo "OK: the asynchronous Scala consumers ran with no network, on the SDK from the candidate repository"
