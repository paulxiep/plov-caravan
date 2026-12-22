#!/bin/sh
# Assert that the repository's ignore rules let every JVM source be committed and
# keep every JVM build output out of the tree.
#
# Usage: sh conformance/consumers/jvm/check-ignore.sh [repository [source-path...]]
#   repository     a working copy with its Git metadata (default: the current directory)
#   source-path    further paths that must NOT be ignored, checked like the built-in
#                  ones (a path you know is ignored shows the check failing)
#
# The paths below are representative: none needs to exist, and a path that does
# is judged by the rules alone (`git check-ignore --no-index`, which skips the
# index, so a tracked file does not hide a rule that would ignore it). Every path
# that is judged the wrong way is printed with the rule that decided it. It exits 1
# then, and prints one OK line and exits 0 otherwise. A missing repository or a
# failing git command stops the script with a non-zero status.
set -eu

repo="${1:-.}"
[ "$#" -eq 0 ] || shift
cd "$repo"
# The checkout may belong to another user (a read-only mount in a container).
git() { command git -c safe.directory="$(pwd)" "$@"; }
git rev-parse --git-dir > /dev/null

# Sources: Java, Scala, build files and fixtures that exist, or will, in the
# SDK, the conformance drivers and the consuming projects.
sources="
rpc/jvm/pom.xml
rpc/jvm/runtime/pom.xml
rpc/jvm/runtime/src/main/java/caravan/rpc/Caller.java
rpc/jvm/runtime/src/main/java/caravan/rpc/package-info.java
rpc/jvm/runtime/src/main/java/caravan/rpc/generated/Marker.java
rpc/jvm/runtime/src/test/java/caravan/rpc/CallerTest.java
rpc/jvm/runtime/src/main/resources/META-INF/services/caravan.rpc.Spi
rpc/jvm/generator/pom.xml
rpc/jvm/generator/src/main/java/caravan/rpc/generator/Main.java
rpc/jvm/generator/src/test/java/caravan/rpc/generator/GeneratorTest.java
rpc/jvm/generator/src/test/resources/fixtures/orders.interface.json
rpc/jvm/generator/src/test/resources/fixtures/Orders.java
conformance/drivers/jvm/pom.xml
conformance/drivers/jvm/src/main/java/conformance/Server.java
conformance/drivers/jvm/src/test/java/conformance/ServerTest.java
conformance/drivers/jvm/callers/conformance-1.2.0.interface.json
conformance/drivers/jvm/callers/Conformance.java
conformance/consumers/jvm/scenario.sh
conformance/consumers/jvm/check-ignore.sh
conformance/consumers/jvm/maven/pom.xml
conformance/consumers/jvm/maven/settings.xml
conformance/consumers/jvm/maven/src/main/java/orders/Main.java
conformance/consumers/jvm/maven/src/main/java/orders/Orders.java
conformance/consumers/jvm/maven/src/main/descriptions/orders.interface.json
conformance/consumers/jvm/maven/src/test/java/orders/OrdersTest.java
conformance/consumers/jvm/scala/build.sbt
conformance/consumers/jvm/scala/project/build.properties
conformance/consumers/jvm/scala/project/plugins.sbt
conformance/consumers/jvm/scala/src/main/scala/orders/Main.scala
conformance/consumers/jvm/scala/src/main/scala/orders/Orders.java
conformance/consumers/jvm/scala/src/main/descriptions/orders.interface.json
conformance/consumers/jvm/scala/src/test/scala/orders/OrdersSpec.scala
conformance/consumers/jvm/application.sh
conformance/consumers/jvm/arrangements.sh
conformance/consumers/jvm/application/build.sbt
conformance/consumers/jvm/application/launcher.sh
conformance/consumers/jvm/application/project/build.properties
conformance/consumers/jvm/application/java/orders/Orders.java
conformance/consumers/jvm/application/scala/orders/Orders.scala
conformance/consumers/jvm/async/build.sbt
conformance/consumers/jvm/async/project/build.properties
conformance/consumers/jvm/async/effects/expected.txt
conformance/consumers/jvm/async/effects/src/main/scala/orders/Main.scala
conformance/consumers/jvm/async/futures/src/main/java/catalog/catalog.interface.json
conformance/consumers/jvm/async/shared/src/main/scala/checks/Checks.scala
"

# Outputs: what Maven and sbt write while they build.
outputs="
rpc/jvm/target/
rpc/jvm/runtime/target/classes/caravan/rpc/Caller.class
rpc/jvm/runtime/target/runtime-0.1.0.jar
rpc/jvm/generator/target/surefire-reports/TEST-GeneratorTest.xml
conformance/drivers/jvm/target/classes/conformance/Server.class
conformance/consumers/jvm/maven/target/classes/orders/Main.class
conformance/consumers/jvm/scala/target/out/jvm/scala-3.9.0/orders/orders.jar
conformance/consumers/jvm/scala/project/target/config-classes/orders.class
conformance/consumers/jvm/scala/project/project/target/streams/compile
conformance/consumers/jvm/scala/project/project/build.properties
conformance/consumers/jvm/scala/.bsp/sbt.json
conformance/consumers/jvm/application/target/stage/java-only/java-only-0.1.0.jar
conformance/consumers/jvm/application/project/target/config-classes/orders.class
conformance/consumers/jvm/async/target/out/jvm/scala-3.10.1/effects/effects.jar
conformance/consumers/jvm/async/.bsp/sbt.json
"

bad=0
# judge KIND PATH: KIND is "source" or "output". Nothing here runs in a pipe, so
# `bad` and `exit` act on the script itself.
judge() {
    # -v prints "<file>:<line>:<pattern><TAB><path>" for an ignored path and
    # nothing otherwise. The exit status is 0 for ignored, 1 for not ignored and
    # 128 or more for an error, which must not be read as either answer.
    status=0
    rule="$(git check-ignore --no-index -v -- "$2")" || status=$?
    case "$1:$status" in
        source:0) printf 'IGNORED, must be committable: %s (rule %s)\n' "$2" "$(printf '%s' "$rule" | cut -f1)"; bad=1 ;;
        output:1) printf 'NOT IGNORED, must be build output: %s\n' "$2"; bad=1 ;;
        source:1 | output:0) ;;
        *) printf 'git check-ignore failed (status %s) on %s\n' "$status" "$2" >&2; exit 2 ;;
    esac
}

set -f # the lists are split on whitespace and no path in them is a pattern
nsrc=0; nout=0
for path in $sources "$@"; do judge source "$path"; nsrc=$((nsrc + 1)); done
for path in $outputs; do judge output "$path"; nout=$((nout + 1)); done

if [ "$bad" -ne 0 ]; then
    echo "FAIL: the ignore rules and the JVM paths disagree" >&2
    exit 1
fi
echo "OK: $nsrc representative JVM source paths are not ignored and $nout build output paths are (a sample of paths, not every file that will exist)"
