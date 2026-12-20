#!/bin/sh
# Build and test the JVM SDK (rpc/jvm) with the network off, and put the candidate artifacts into a file
# repository for the consumers.
#
# Usage: sh conformance/consumers/jvm/sdk-offline.sh <workspace> <prepared-dir> <repository-dir>
#   workspace        a writable copy of the repository
#   prepared-dir     what prepare.sh resolved; it is only read
#   repository-dir   where the candidate is deployed, as a Maven file repository (build.caravanserai:caravan-rpc
#                    and :caravan-rpc-generator, with the parent pom); it is written
#
# Maven runs with `-o`, each build in a new, empty local repository of its own over the prepared one, which it reads as a
# "tail": the prepared folder is never written and each run starts from the same state. The runs:
#   1. the Java 17 floor: clean verify, with the JDK 17 at /opt/jdk17 (the artifacts are Java 17 bytecode);
#   2. the build on the default JDK: clean deploy to the file repository, which runs the tests again and gives
#      the jar bytes the consumers get (without `-o`, which forbids a deploy; the network is off anyway);
#   3. a control: with one third-party artifact removed from a copy of the prepared folder, the build fails
#      resolving it, so step 2 does not pass by finding artifacts somewhere else.
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
REPO="$3"
mkdir -p "$REPO"
SDK="$WS/rpc/jvm"

mvn_offline() {
    # $1 prepared folder; the rest are Maven arguments
    prepared="$1"; shift
    mvn -B -ntp -o -Dmaven.repo.local=$(mktemp -d) -Dmaven.repo.local.tail="$prepared/m2" "$@"
}

# Maven refuses to deploy in offline mode, even to a folder. The deploy run therefore leaves out `-o`: the
# service has no network, so nothing is fetched, and a missing artifact still fails the build.
mvn_deploy() {
    prepared="$1"; shift
    mvn -B -ntp -Dmaven.repo.local=$(mktemp -d) -Dmaven.repo.local.tail="$prepared/m2" "$@"
}

echo "== 1. Java 17 floor"
(export JAVA_HOME=/opt/jdk17 PATH=/opt/jdk17/bin:$PATH; cd "$SDK" && mvn_offline "$PREP" clean verify)

echo "== 2. default JDK: verify and deploy the candidate"
(cd "$SDK" && mvn_deploy "$PREP" -DaltDeploymentRepository="candidate::file://$REPO" clean deploy)
for f in caravan-rpc-parent/0.1.0/caravan-rpc-parent-0.1.0.pom caravan-rpc/0.1.0/caravan-rpc-0.1.0.jar \
         caravan-rpc-generator/0.1.0/caravan-rpc-generator-0.1.0.jar; do
    test -s "$REPO/build/caravanserai/$f" || { echo "FAIL: $f is not in the file repository" >&2; exit 1; }
done

echo "== 3. control: a prepared artifact missing"
CONTROL=$(mktemp -d)
mkdir "$CONTROL/m2"
cp -a "$PREP/m2/." "$CONTROL/m2/"
rm -r "$CONTROL/m2/org/junit/jupiter/junit-jupiter-api"
if (cd "$SDK" && mvn -B -ntp -o -Dmaven.repo.local=$(mktemp -d) -Dmaven.repo.local.tail="$CONTROL/m2" clean test-compile) > /tmp/control.log 2>&1; then
    cat /tmp/control.log >&2
    echo "FAIL: the build passed with junit-jupiter-api missing from the prepared artifacts" >&2
    exit 1
fi
grep -F 'junit-jupiter-api' /tmp/control.log | grep -m 1 -E 'Could not (resolve|find)|not (be )?(resolved|found)|offline'
echo "OK: the SDK builds and passes on Java 17 and the default JDK with no network, and not without its artifacts"
