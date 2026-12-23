#!/bin/sh
# Shared by callers.sh, provider.sh and stalled.sh, which source it with their own arguments: it builds what they
# run, once for a work folder, with the network off.
#
#   1. The runner is built from the working copy with the Go module cache the preparation filled.
#   2. The drivers are built from the candidate repository (the runtime and the generator come from there and from
#      nowhere else), and their own tests run. Each generated binding, the callers and the provider, is what the
#      generator writes (`--check`).
#
# The work folder is $DRIVERS_WORK when it is set (a script that runs several of the three shares one), a new
# one otherwise. A folder that holds the file `built` is not built again. The JDK is whichever `java`, `mvn` and
# JAVA_HOME the caller's environment has: the same scripts run on the default JDK and on the floor's.
#
# Usage: . conformance/drivers/jvm/common.sh <workspace> <prepared-dir> <candidate-repository>
#   workspace    a writable copy of the repository
#   prepared     what conformance/consumers/jvm/prepare.sh resolved; it is only read
#   candidate    the file repository with the runtime and the generator; it is only read
# Sets WS PREP CAND HERE T V D fail ids_of, and exports CANDIDATE_REPO DRIVER_CLASSES RUNTIME_JAR.
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
CAND="$3"
HERE=$WS/conformance/drivers/jvm
T=${DRIVERS_WORK:-$(mktemp -d)}
mkdir -p "$T/logs"
export CANDIDATE_REPO="$CAND"
fail() { echo "FAIL: $*" >&2; exit 1; }
ids_of() { grep -o '"id":"[^"]*"' "$1" | sed 's/^"id":"//; s/"$//'; }
V="--vectors $WS/conformance/vectors/wire-v2.json --versions $WS/conformance/vectors/versions.json"
D=$WS/conformance/testdata/descriptions
export DRIVER_CLASSES="$HERE/target/classes" RUNTIME_JAR="$HERE/target/generator/caravan-rpc-0.1.0.jar"

if [ ! -e "$T/built" ]; then
  test ! -e "$PREP/m2/build/caravanserai" || fail "the prepared Maven repository holds the SDK's own artifacts"

  # 1. The runner.
  cp -a "$PREP/gomod" "$T/gomod"
  (cd "$WS" && GOPROXY=off GOMODCACHE="$T/gomod" GOTOOLCHAIN=local GOWORK=off GOSUMDB=off GOFLAGS=-modcacherw go -C conformance build -o "$T/runner" ./runner) > "$T/runner-build.log" 2>&1 \
    || { cat "$T/runner-build.log" >&2; fail "the runner did not build offline"; }
  echo "OK: the runner built from the module cache with no network"

  # 2. The drivers.
  cd "$HERE"
  # The generator writes into folders that exist; they are the repository's ignored output folders.
  for c in caller_1_1_0 caller_1_2_0 caller_1_3_0 provider_1_2_0; do mkdir -p "src/main/java/conformance/generated/$c"; done
  mvn -B -ntp -s "$HERE/settings.xml" -Dmaven.repo.local="$T/m2" -Dmaven.repo.local.tail="$PREP/m2" test > "$T/mvn.log" 2>&1 || { tail -60 "$T/mvn.log" >&2; fail "the drivers did not build"; }
  grep -E 'Tests run: [0-9]+, Failures: 0, Errors: 0, Skipped: 0$' "$T/mvn.log" | tail -1
  GEN="$HERE/target/generator/caravan-rpc-generator-0.1.0.jar:$HERE/target/generator/caravan-rpc-0.1.0.jar"
  for c in 1.1.0 1.2.0 1.3.0; do
    n=$(printf '%s' "$c" | tr . _)
    test -s "$HERE/src/main/java/conformance/generated/caller_$n/Conformance.java" || fail "no generated caller for $c"
    java -classpath "$GEN" caravan.rpc.generator.Main generate --check --caller --package "conformance.generated.caller_$n" \
      --output "$HERE/src/main/java/conformance/generated/caller_$n" "$D/conformance-$c.interface.json" \
      || fail "the generated caller of $c is not what the generator writes"
  done
  test -s "$HERE/src/main/java/conformance/generated/provider_1_2_0/Conformance.java" || fail "no generated provider for 1.2.0"
  java -classpath "$GEN" caravan.rpc.generator.Main generate --check --package conformance.generated.provider_1_2_0 \
    --output "$HERE/src/main/java/conformance/generated/provider_1_2_0" "$D/conformance-1.2.0.interface.json" \
    || fail "the generated provider of 1.2.0 is not what the generator writes"
  echo "OK: the drivers built from the candidate repository on $(java -version 2>&1 | head -1); each generated binding is what the generator writes"
  touch "$T/built"
fi
