#!/bin/sh
# Resolve, with the network on, every third-party artifact the JVM build and the JVM consumers need, into one
# folder (a project volume). It builds no SDK artifact and needs none: the SDK's own sources are only read, to
# learn which plug-ins and test libraries its build asks for.
#
# Usage: sh conformance/consumers/jvm/prepare.sh <workspace> <prepared-dir>
#   workspace      a writable copy of the repository
#   prepared-dir   where the artifacts go; it is laid out as
#                    m2/         Maven local repository: plug-ins, test libraries, the exec plug-in
#                    coursier/   sbt's artifact cache: Scala 3.10.1, Cats Effect 3.7.1, sbt 2.1.3's own jars
#                    sbt/        sbt's global, boot and cache folders
#                    gomod/      Go module cache of the `caravan` command and its consumer program
#
# The step is the only one with the network on. The next steps mount the folder read-only.
set -eu

WS=$(cd "$1" && pwd)
P="$2"
mkdir -p "$P/m2" "$P/coursier" "$P/sbt"

# 1. The SDK's own build (rpc/jvm). `go-offline` resolves what the pom names; Surefire's JUnit Platform provider
#    and launcher, the clean plug-in and the deploy plug-in's dependencies are only resolved when their goal runs,
#    so each is asked for by name.
M="mvn -B -ntp -Dmaven.repo.local=$P/m2"
DEP=org.apache.maven.plugins:maven-dependency-plugin:3.11.0
(cd "$WS/rpc/jvm" && $M $DEP:go-offline)
(cd "$WS/rpc/jvm" && $M clean)
$M $DEP:get -Dartifact=org.apache.maven.surefire:surefire-junit-platform:3.7.0
$M $DEP:get -Dartifact=org.junit.platform:junit-platform-launcher:6.1.3
# The deploy plug-in's dependencies are loaded when the plug-in is. `help` loads it and deploys nothing: a
# `deploy` run would leave the candidate in this repository, and then no consumer would need the file repository.
(cd "$WS/rpc/jvm" && $M org.apache.maven.plugins:maven-deploy-plugin:3.2.0:help)

# 2. The stand-in Maven consumer: its test libraries and plug-ins, with the exec plug-in run once, since its own
#    dependencies are resolved when it runs.
# The consumers copy the generator beside the project (dependency:copy), print the dependency tree and run
# programs in processes of their own (exec:exec), each of which loads its own dependencies when it first runs.
ST="$WS/conformance/consumers/jvm/prepare/maven"
(cd "$ST" && $M $DEP:go-offline && $M verify \
    && $M $DEP:copy -Dartifact=org.junit.jupiter:junit-jupiter-api:6.1.3 -DoutputDirectory=target/copied \
    && $M $DEP:tree -DoutputFile=target/tree.txt \
    && $M exec:exec -Dexec.args=-version)

# 3. The stand-in sbt consumer, which downloads sbt 2.1.3's jars, Scala 3.10.1 and Cats Effect 3.7.1. `--server`
#    runs sbt in the foreground: the thin client waits for a background server that never starts in a container.
export COURSIER_CACHE="$P/coursier"
SBT="sbt --server --batch --sbt-dir $P/sbt/global --sbt-boot $P/sbt/boot --sbt-cache $P/sbt/cache"
(cd "$WS/conformance/consumers/jvm/prepare/sbt" && $SBT compile run gen/run)

# 4. The Go modules of the two programs the consumers' wagon-list check builds (the `caravan` command and the
#    consumer of the public packages), built here once and thrown away: only the module cache is kept.
GOTOOLS=$(mktemp -d)
sh "$WS/conformance/consumers/jvm/go-tools.sh" "$WS" "$GOTOOLS" "$P/gomod"
# The conformance runner the JVM drivers are run by (conformance/drivers/jvm/callers.sh) needs the modules of the
# conformance module too.
(cd "$WS" && GOMODCACHE="$P/gomod" GOTOOLCHAIN=local GOWORK=off GOSUMDB=off GOFLAGS=-modcacherw go -C conformance build -o "$GOTOOLS/runner" ./runner)


# The preparation must hold nothing of the SDK: the consumers' only source for it is the candidate repository.
test ! -e "$P/m2/build/caravanserai" || { echo "FAIL: the prepared Maven repository holds the SDK's own artifacts" >&2; exit 1; }

du -sh "$P/m2" "$P/coursier" "$P/sbt" "$P/gomod"
echo "OK: the third-party artifacts of the JVM build and consumers are in $P"
