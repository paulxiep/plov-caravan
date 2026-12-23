#!/bin/sh
# The floor smoke: the JVM SDK on JDK 17, the oldest Java it supports, with the network off. Everything runs on
# the JDK 17 of the development image, which is the pinned Temurin 17 image's own JDK copied in (Dockerfile.dev),
# with `java`, JAVA_HOME and so Maven and sbt (a launcher script and a jar, which run on whichever JDK they are
# given) pointing at it. The artifacts under test are the ones the offline build of the SDK deployed.
#
#   1. The packaged generator and the consumers (scenario.sh): the generator runs from the candidate repository
#      under Maven and under sbt, the Java project and the Scala 3.10.1 project build and run, and a Java caller
#      calls a Scala provider in the same process (a local call). The application's own line names Java 17.
#   2. HTTP calls (callers.sh, provider.sh): the typed callers call the Go reference peer, with its scripted
#      faults, and the described server and the start-up fixture answer the runner's requests; the fixture's 26
#      process cases include the drain on a stop signal.
#   3. A stalled body ended at its deadline, and a graceful stop (stalled.sh).
#
# Usage: sh conformance/consumers/jvm/floor.sh <workspace> <prepared-dir> <candidate-repository>
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
CAND="$3"
fail() { echo "FAIL: $*" >&2; exit 1; }

export JAVA_HOME=/opt/jdk17
PATH="$JAVA_HOME/bin:$PATH"
export PATH
java -version 2>&1 | head -1
java -version 2>&1 | grep -qF 'openjdk version "17.' || fail "java is not a JDK 17"
mvn -v | grep -F 'Java version: 17.'
echo "OK: the floor runs on $(java -version 2>&1 | head -1)"

EXPECT_JAVA=17 sh "$WS/conformance/consumers/jvm/scenario.sh" "$WS" "$PREP" "$CAND"

DRIVERS_WORK=$(mktemp -d)
export DRIVERS_WORK
sh "$WS/conformance/drivers/jvm/callers.sh" "$WS" "$PREP" "$CAND"
sh "$WS/conformance/drivers/jvm/provider.sh" "$WS" "$PREP" "$CAND"
sh "$WS/conformance/drivers/jvm/stalled.sh" "$WS" "$PREP" "$CAND"
echo "OK: the floor smoke passed on JDK 17"
