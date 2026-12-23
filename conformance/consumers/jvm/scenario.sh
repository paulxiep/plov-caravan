#!/bin/sh
# The JVM SDK from an author's position, with the network off. A Java project built by Maven and a Scala project
# built by sbt each depend on the SDK's runtime and take the generator from the candidate file repository that
# sdk-offline.sh wrote, and from nowhere else. Each prints one line per thing it proves, and the script exits
# non-zero on the first thing that does not hold.
#
#   1. Maven: the generator writes Billing.java from the exact description of conformance/consumers/typescript, a
#      Java provider and a Java caller call each other in process, and the author's dependency tree holds the
#      runtime and no Scala, effect-library or build-tool artifact.
#   2. sbt: a Scala provider is called from Java, and the Java files generated for every description of the
#      generator's fixtures, in both bindings, compile with Scala sources that use them.
#   3. `generate --check` passes right after generation, and after an edit below the marker it fails and writes
#      nothing.
#   4. `caravan wagons --json` on the generated trees lists the Java wagons, in the bytes the public Go packages
#      give (caravan.ListWagons and the encoder).
#   5. Controls: with the runtime's jar missing from a copy of the file repository, the Maven build fails resolving
#      it, and the sbt build, which resolves without it, fails compiling.
#
# Usage: sh conformance/consumers/jvm/scenario.sh <workspace> <prepared-dir> <candidate-repository>
#   workspace    a writable copy of the repository
#   prepared     what prepare.sh resolved; it is only read
#   candidate    the file repository with the runtime and the generator; it is only read
#   EXPECT_JAVA  optional: the feature version of the JDK the scenario must have run on (the floor smoke sets 17)
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
CAND="$3"
HERE=$WS/conformance/consumers/jvm
T=$(mktemp -d)
W=$T/work
W0=$T/generated
mkdir -p "$W" "$W0"
export CANDIDATE_REPO="$CAND"
fail() { echo "FAIL: $*" >&2; exit 1; }
# expect LOG TEXT...: the log has a line with the text
expect() { f="$1"; shift; grep -qF -- "$*" "$f" || { cat "$f" >&2; fail "expected \"$*\" in $f"; }; }

# What each control must see in the log of its failed build. Each check is a single grep that decides; it is tried
# first on two canned logs, so that a check that accepts any failure, or rejects the failure it waits for, stops
# the scenario before the real controls run.
#   Maven: the runtime's coordinates named in a resolution error, not just somewhere in the log.
#   sbt: sbt resolves without the jar, so the failure is the compiler's: a Scala "Not found" for the package
#        caravan, or javac's "package caravan.rpc does not exist", on a line sbt marks as an error.
maven_control_failed_on_the_runtime() {
  grep -qE "(Could not (find|resolve) artifact build\.caravanserai:caravan-rpc:jar:0\.1\.0|The following artifacts could not be resolved: build\.caravanserai:caravan-rpc:jar:0\.1\.0|Could not resolve dependencies for project .*build\.caravanserai:caravan-rpc:jar:0\.1\.0)" "$1" \
    && grep -qF 'BUILD FAILURE' "$1"
}
sbt_control_failed_in_the_compiler() {
  grep -qE '^\[error\].*(Not found: caravan( |$)|package caravan\.rpc does not exist)' "$1"
}
selftest_control_checks() {
  printf '%s\n' '[ERROR] Failed to execute goal on project maven-consumer: Could not resolve dependencies for project orders:maven-consumer:jar:0.1.0: Could not find artifact build.caravanserai:caravan-rpc:jar:0.1.0 in candidate (file:///tmp/x)' '[INFO] BUILD FAILURE' > "$T/canned-maven-expected.log"
  printf '%s\n' '[ERROR] Failed to execute goal on project maven-consumer: Could not find artifact org.junit.jupiter:junit-jupiter:jar:6.1.3 in central' '[ERROR] dependency: build.caravanserai:caravan-rpc:jar:0.1.0 (compile)' '[INFO] BUILD FAILURE' > "$T/canned-maven-unrelated.log"
  printf '%s\n' '[error] -- [E006] Not Found Error: /w/src/main/scala/orders/ScalaCaller.scala:3:17' '[error] 3 | import caravan.rpc.Caravan' '[error]   |        ^^^^^^^' '[error]   |        Not found: caravan' > "$T/canned-sbt-expected.log"
  printf '%s\n' 'unrelated build failure' '[error] Not found: cats' '[error] (root / update) sbt.librarymanagement.ResolveException: Error downloading org.scala-lang:scala3-library_3:3.10.1' '[error] ScalaCaller.scala: caravan mentioned here' > "$T/canned-sbt-unrelated.log"
  maven_control_failed_on_the_runtime "$T/canned-maven-expected.log" || fail "the Maven control check rejects the failure it waits for"
  if maven_control_failed_on_the_runtime "$T/canned-maven-unrelated.log"; then fail "the Maven control check accepts an unrelated failure"; fi
  sbt_control_failed_in_the_compiler "$T/canned-sbt-expected.log" || fail "the sbt control check rejects the failure it waits for"
  if sbt_control_failed_in_the_compiler "$T/canned-sbt-unrelated.log"; then fail "the sbt control check accepts an unrelated failure"; fi
  echo "OK: the control checks accept the expected failures (Maven, sbt) and reject unrelated ones"
}
selftest_control_checks

# The prepared artifacts are third-party only: if the SDK were among them, no control below would show anything.
test ! -e "$PREP/m2/build/caravanserai" || fail "the prepared Maven repository holds the SDK's own artifacts"

# 0. The Go programs of the wagon-list check, from a copy of the module cache the preparation filled.
cp -a "$PREP/gomod" "$T/gomod"
GOPROXY=off sh "$HERE/go-tools.sh" "$WS" "$T/bin" "$T/gomod" > "$T/go-tools.log" 2>&1 || { cat "$T/go-tools.log" >&2; fail "the Go tools did not build offline"; }
echo "OK: caravan and the wagon-list consumer built from the module cache with no network"

# The consumers are copied beside each other and the descriptions to generate from are put where the guide says.
for c in maven scala; do mkdir "$W/$c"; cp -R "$HERE/$c/." "$W/$c/"; done
BILLING=$WS/conformance/consumers/typescript/billing.interface.json
cp "$BILLING" "$W/maven/src/main/java/orders/"
cp "$BILLING" "$W/scala/src/main/java/orders/"
mkdir "$W/scala/src/main/java/names" "$W/scala/generator"
FIX=$WS/rpc/jvm/generator/src/test/resources/fixtures
cp "$FIX/names-billing.interface.json" "$W/scala/src/main/java/names/"

# ---- 1. Maven
MVN="mvn -B -ntp -s $W/maven/settings.xml -Dmaven.repo.local=$T/m2 -Dmaven.repo.local.tail=$PREP/m2"
cd "$W/maven"
$MVN generate-sources > "$T/mvn-generate.log" 2>&1 || { cat "$T/mvn-generate.log" >&2; fail "Maven could not generate"; }
test -s src/main/java/orders/Billing.java || fail "the generator wrote no Billing.java"
head -1 src/main/java/orders/Billing.java | grep -q '^// Generated by caravan-rpc' || fail "Billing.java does not begin with the generator's line"
$MVN exec:exec@check > "$T/mvn-check.log" 2>&1 || { cat "$T/mvn-check.log" >&2; fail "generate --check failed on the Maven tree right after generation"; }
echo "OK: generate --check passes on the Maven consumer's tree"

# --- the check fails, and writes nothing, after an edit below the marker
cp src/main/java/orders/Billing.java "$T/Billing.maven.good"
printf '\n// an author edit\n' >> src/main/java/orders/Billing.java
EDITED=$(sha256sum < src/main/java/orders/Billing.java)
if $MVN exec:exec@check > "$T/mvn-check-edited.log" 2>&1; then cat "$T/mvn-check-edited.log" >&2; fail "generate --check passed after an edit below the marker"; fi
grep -q 'differs' "$T/mvn-check-edited.log" || { cat "$T/mvn-check-edited.log" >&2; fail "the check does not say the file differs"; }
test "$(sha256sum < src/main/java/orders/Billing.java)" = "$EDITED" || fail "generate --check wrote to an edited file"
grep -m1 differs "$T/mvn-check-edited.log"
echo "OK: after an edit below the marker generate --check fails and writes nothing"
cp "$T/Billing.maven.good" src/main/java/orders/Billing.java

# ---- 1b. The two commands the generator hands an author, replayed by this script's own POSIX shell: a generated
# file's first line, run in the file's directory, and the command a diagnostic suggests, run where the generator ran.
# The package is an ordinary one, then one holding a literal "$", with a variable of that name set, so a word the
# shell expanded would change the package. Each command must write the same bytes to the same file and nothing else.
# Then the file of an older package is the generator's to write again, and a first line that contradicts the file's
# own marker makes it the author's, never replaced.
G=$T/replay
mkdir -p "$G/bin" "$G/tree"
GENJARS="$CAND/build/caravanserai/caravan-rpc-generator/0.1.0/caravan-rpc-generator-0.1.0.jar:$CAND/build/caravanserai/caravan-rpc/0.1.0/caravan-rpc-0.1.0.jar"
printf '%s\n' '#!/bin/sh' "exec java -classpath '$GENJARS' caravan.rpc.generator.Main \"\$@\"" > "$G/bin/caravan-rpc-generator"
chmod +x "$G/bin/caravan-rpc-generator"
replay() ( cd "$1" && PATH="$G/bin:$PATH" orders=EXPANDED sh -c "$2" ) # replay <directory> <command line>
for pkg in org.myorders 'org.b$orders'; do
  R="$G/tree/$(printf '%s' "$pkg" | tr -c 'a-z' '_')"
  mkdir -p "$R/inputs" "$R/outputs"
  cp "$BILLING" "$R/inputs/"
  F=$R/outputs/Billing.java
  replay "$R" "caravan-rpc-generator generate --package '$pkg' --output outputs inputs/billing.interface.json" > "$G/log" 2>&1 \
    || { cat "$G/log" >&2; fail "the generator did not write package $pkg"; }
  grep -qxF "package $pkg;" "$F" || fail "the file is not in package $pkg"
  cp "$F" "$G/good"
  HEADER=$(sed -n '1s|^// Generated by caravan-rpc. Do not edit; run: ||p' "$F")
  printf '// an edit\n' >> "$F"
  replay "$R/outputs" "$HEADER" > "$G/log" 2>&1 || { cat "$G/log" >&2; fail "the first line's command failed: $HEADER"; }
  cmp -s "$G/good" "$F" || { head -2 "$F" >&2; fail "the first line's command wrote other bytes: $HEADER"; }
  printf '// an edit\n' >> "$F"
  if replay "$R" "caravan-rpc-generator generate --check --package '$pkg' --output outputs inputs/billing.interface.json" > "$G/log" 2>&1; then
    fail "generate --check passed after an edit below the marker (package $pkg)"
  fi
  SUGGESTED=$(sed -n 's/.*run `\([^`]*\)`.*/\1/p' "$G/log")
  test -n "$SUGGESTED" || { cat "$G/log" >&2; fail "the diagnostic suggests no command"; }
  replay "$R" "$SUGGESTED" > "$G/log" 2>&1 || { cat "$G/log" >&2; fail "the diagnostic's command failed: $SUGGESTED"; }
  cmp -s "$G/good" "$F" || { head -2 "$F" >&2; fail "the diagnostic's command wrote other bytes: $SUGGESTED"; }
  test "$(find "$R" -type f | sort | tr '\n' ' ')" = "$R/inputs/billing.interface.json $R/outputs/Billing.java " \
    || { find "$R" -type f >&2; fail "a replayed command wrote another file"; }
  echo "OK: package $pkg: sh replayed the first line ($HEADER) and the diagnostic's command ($SUGGESTED) to the same bytes in outputs/Billing.java"
done
R=$G/tree/org_myorders
F=$R/outputs/Billing.java
replay "$R" "caravan-rpc-generator generate --package org.changed --output outputs inputs/billing.interface.json" > "$G/log" 2>&1 \
  || { cat "$G/log" >&2; fail "the generator did not write the file of an older package again"; }
grep -qxF 'package org.changed;' "$F" || fail "the file of an older package was not written in the new one"
sed '1s/ generate / generate --caller /' "$F" > "$G/contradictory"
printf '// an edit\n' >> "$G/contradictory"
cp "$G/contradictory" "$F"
if replay "$R" "caravan-rpc-generator generate --package org.changed --output outputs inputs/billing.interface.json" > "$G/log" 2>&1; then
  fail "the generator replaced a file whose first line contradicts its marker"
fi
grep -qF 'its first line is not the command its package line and marker give' "$G/log" || { cat "$G/log" >&2; fail "the refusal does not say why"; }
cmp -s "$G/contradictory" "$F" || fail "a refused file was changed"
echo "OK: the file of an older package is written again in the new one; a first line contradicting its marker is the author's and kept"

# ---- 2. sbt: generate, with the generator from the candidate repository
cp -a "$PREP/coursier" "$T/cache-coursier"
mkdir -p "$T/cache-sbt"
cp -a "$PREP/sbt/." "$T/cache-sbt/"
export COURSIER_CACHE="$T/cache-coursier"
SBT="sbt --server --batch --sbt-dir $T/cache-sbt/global --sbt-boot $T/cache-sbt/boot --sbt-cache $T/cache-sbt/cache -Dcandidate.repo=file://$CAND"
GEN="generator/runMain caravan.rpc.generator.Main generate"
S=$W/scala/src/main/java
GENERATE="$GEN $S/orders/billing.interface.json|$GEN $S/names/names-billing.interface.json"
CHECK="$GEN --check $S/orders/billing.interface.json|$GEN --check $S/names/names-billing.interface.json"
for f in "$FIX"/*.interface.json; do
  n=$(basename "$f" .interface.json)
  # The one description the format refuses is not a fixture to compile: the generator must refuse it.
  [ "$n" != duplicate-name ] || continue
  id=$(printf '%s' "$n" | tr -d -)
  for b in provider caller; do
    mkdir -p "$S/fixtures/$b/$id"
    cp "$f" "$S/fixtures/$b/$id/"
    opt=; [ "$b" = caller ] && opt=--caller
    GENERATE="$GENERATE|$GEN $opt --package ${b}_$id $S/fixtures/$b/$id/$n.interface.json"
    CHECK="$CHECK|$GEN --check $opt --package ${b}_$id $S/fixtures/$b/$id/$n.interface.json"
  done
done
# The commands go to sbt one argument each; none has a space inside a path, so the list splits on the bars.
run_sbt() { # run_sbt <bar-separated commands>; the log is $T/sbt.log
  (cd "$W/scala" && IFS='|'; set -f; set -- $1; unset IFS; $SBT "$@") > "$T/sbt.log" 2>&1
}
cd "$W/scala"
run_sbt "$GENERATE" || { tail -60 "$T/sbt.log" >&2; fail "sbt could not run the generator from the candidate repository"; }
test -s "$S/orders/Billing.java" && test -s "$S/names/Billing.java" || fail "the generator wrote no Billing.java for sbt"
n=$(find "$S/fixtures" -name '*.java' | wc -l)
test "$n" -gt 0 || fail "no fixture was generated"
echo "OK: the generator, resolved by sbt from the candidate repository, wrote $n fixture files, orders/Billing.java and names/Billing.java"
# A generator must refuse the description that has a name twice, and write nothing for it.
mkdir "$T/refused"
cp "$FIX/duplicate-name.interface.json" "$T/refused/"
if java -classpath "$CAND/build/caravanserai/caravan-rpc-generator/0.1.0/caravan-rpc-generator-0.1.0.jar:$CAND/build/caravanserai/caravan-rpc/0.1.0/caravan-rpc-0.1.0.jar" \
    caravan.rpc.generator.Main generate --package refused "$T/refused/duplicate-name.interface.json" > "$T/refused.log" 2>&1; then
  fail "the generator accepted duplicate-name.interface.json"
fi
test "$(ls "$T/refused")" = duplicate-name.interface.json || fail "a refused description left a file behind"
echo "OK: the generator refused duplicate-name.interface.json and wrote nothing"

# One Scala file that touches every fixture's handle, in both bindings.
mkdir -p "$W/scala/src/main/scala/fixtures"
{
  echo "package fixtures"; echo
  echo "/** The handle of every generated fixture, so that Scala compiles against each Java file. */"
  echo "object Touch:"
  echo "  val handles: List[AnyRef] = List("
  first=yes
  for j in $(find "$S/fixtures" -name '*.java' | sort); do
    pkg=$(sed -n 's/^package \(.*\);$/\1/p' "$j"); iface=$(basename "$j" .java)
    if [ -n "$first" ]; then first=; sep=" "; else sep=","; fi
    echo "   $sep $pkg.$iface.WAGON"
  done
  echo "  )"
} > "$W/scala/src/main/scala/fixtures/Touch.scala"

run_sbt "$CHECK" || { tail -40 "$T/sbt.log" >&2; fail "generate --check failed on the sbt consumer's tree right after generation"; }
echo "OK: generate --check passes on the sbt consumer's tree ($n fixture files and two Billing.java)"
cp "$S/orders/Billing.java" "$T/Billing.scala.good"
printf '\n// an author edit\n' >> "$S/orders/Billing.java"
EDITED=$(sha256sum < "$S/orders/Billing.java")
if run_sbt "$GEN --check $S/orders/billing.interface.json"; then fail "generate --check passed the sbt tree after an edit below the marker"; fi
grep -q 'differs' "$T/sbt.log" || { tail -30 "$T/sbt.log" >&2; fail "the check does not say the file differs"; }
test "$(sha256sum < "$S/orders/Billing.java")" = "$EDITED" || fail "generate --check wrote to an edited file"
echo "OK: after an edit below the marker generate --check fails and writes nothing (sbt tree)"
cp "$T/Billing.scala.good" "$S/orders/Billing.java"

# ---- 4a. the wagon list of the generated trees, before anything is built
cd "$W"
tar --exclude=target --exclude=.bsp -cf - maven scala | tar -C "$W0" -xf -
wagons_api() { for c in maven scala; do "$T/bin/consumer" "$W0/$c" .; done; }
wagons_api > "$T/wagons.api.json"
for c in maven scala; do (cd "$W0/$c" && "$T/bin/caravan" wagons --json .); done > "$T/wagons.cli.json"
cmp "$T/wagons.cli.json" "$T/wagons.api.json" || fail "caravan wagons --json and the public packages differ on the generated trees"
test "$(grep -c '"language":"java"' "$T/wagons.cli.json")" -ge 2 || fail "the java rows are missing"
grep -qF '"interface":"Billing"' "$T/wagons.cli.json" || fail "no Billing row"
echo "OK: caravan wagons --json on the generated trees equals caravan.ListWagons and the encoder"

# ---- 1 again, built: Maven compiles, tests, runs; the tree is the author's
cd "$W/maven"
$MVN package > "$T/mvn-package.log" 2>&1 || { tail -60 "$T/mvn-package.log" >&2; fail "the Maven consumer did not build"; }
expect "$T/mvn-package.log" "Tests run: 3, Failures: 0, Errors: 0, Skipped: 0"
$MVN exec:exec@run > "$T/mvn-run.log" 2>&1 || { tail -30 "$T/mvn-run.log" >&2; fail "the Maven consumer did not run"; }
expect "$T/mvn-run.log" "maven consumer: Orders called Billing: charge answered r1 250 EUR, 0 signature bytes, from Java; refunded r1"
grep -F "maven consumer:" "$T/mvn-run.log"
echo "OK: the Maven consumer's Orders called its Java Billing in process"
$MVN dependency:tree -Dscope=compile -DoutputFile="$T/tree-compile.txt" > "$T/mvn-tree.log" 2>&1 || { cat "$T/mvn-tree.log" >&2; fail "dependency:tree failed"; }
$MVN dependency:tree -DoutputFile="$T/tree-all.txt" > "$T/mvn-tree.log" 2>&1 || { cat "$T/mvn-tree.log" >&2; fail "dependency:tree failed"; }
cat "$T/tree-compile.txt"
test "$(wc -l < "$T/tree-compile.txt")" -eq 2 || fail "the compile-scope tree is not the project and the runtime alone"
grep -qF 'build.caravanserai:caravan-rpc:jar:0.1.0:compile' "$T/tree-compile.txt" || fail "the runtime is not in the tree"
if grep -qiE 'scala|cats|typelevel|sbt|caravan-rpc-generator' "$T/tree-all.txt"; then cat "$T/tree-all.txt" >&2; fail "the author's tree holds a Scala, effect-library, build-tool or generator artifact"; fi
echo "OK: the author's dependency tree holds the runtime, and no Scala, effect-library, build-tool or generator artifact ($(wc -l < "$T/tree-all.txt") lines with the test libraries)"

# ---- 2 again, built: Scala compiles every generated file and the Scala provider answers Java
cd "$W/scala"
run_sbt "root/compile|root/runMain orders.CallFromJava|root/runMain names.UseNames" || { tail -80 "$T/sbt.log" >&2; fail "the sbt consumer did not build and run"; }
expect "$T/sbt.log" "provider orders.LedgerBilling (Scala 3.10.1)"
# On the floor JDK (floor.sh sets EXPECT_JAVA) the caller line names the JDK the application ran on, and Maven ran on it too.
if [ -n "${EXPECT_JAVA:-}" ]; then
  expect "$T/sbt.log" "caller orders.CallFromJava (Java $EXPECT_JAVA)"
  mvn -v | grep -F "Java version: $EXPECT_JAVA." || fail "Maven did not run on Java $EXPECT_JAVA"
fi
expect "$T/sbt.log" "charge answered r1 250 EUR, 0 signature bytes, from Scala"
expect "$T/sbt.log" "declined charge threw CardDeclined (insufficient funds)"
expect "$T/sbt.log" "refunded r1; from Scala: r2 900 GBP, 0 signature bytes, from Scala"
expect "$T/sbt.log" "remote call: a peer that is not listening gave status 0, request written false"
expect "$T/sbt.log" "scala names: all called"
grep -F -e "in-process call: Wagon" -e "scala names: all called" "$T/sbt.log" | cut -c1-200
echo "OK: the Scala provider answered the Java caller in process, and the names fixture ran from Scala"

# ---- 4b. the wagon list of the built trees, with the build output left out. The record names the exclusions that
# applied, cleaned and sorted (wire/wagons.md §3); each record must hold exactly these three, and only that array is
# replaced by the empty one the generated trees' records have, so a missing, empty or extra entry fails.
EXCLUDED='"excluded":["generator/target","project/target","target"]'
for c in maven scala; do
  (cd "$W/$c" && "$T/bin/caravan" wagons --json --exclude target --exclude project/target --exclude generator/target .)
done > "$T/wagons.built.raw.json"
test "$(wc -l < "$T/wagons.built.raw.json")" -eq 2 || fail "the built trees did not give two records"
test "$(grep -cF "$EXCLUDED" "$T/wagons.built.raw.json")" -eq 2 || { cat "$T/wagons.built.raw.json" >&2; fail "a record of the built trees does not hold exactly $EXCLUDED"; }
sed 's|"excluded":\["generator/target","project/target","target"\]|"excluded":[]|' "$T/wagons.built.raw.json" > "$T/wagons.built.json"
cmp "$T/wagons.built.json" "$T/wagons.api.json" || fail "the wagon list of the built trees differs from the list of the generated trees"
echo "OK: caravan wagons --json with the three build folders excluded gives the same java rows, and each record names exactly those exclusions"

# ---- 5. controls: the runtime's jar missing from a copy of the repository
cp -a "$CAND" "$T/repo-without-runtime"
rm "$T/repo-without-runtime"/build/caravanserai/caravan-rpc/0.1.0/caravan-rpc-0.1.0.jar*
mkdir "$T/control" "$T/control/maven" "$T/control/scala"
tar -C "$W" --exclude=target --exclude=.bsp -cf - maven scala | tar -C "$T/control" -xf -
cd "$T/control/maven"
if CANDIDATE_REPO="$T/repo-without-runtime" mvn -B -ntp -s settings.xml -Dmaven.repo.local="$T/m2-control" -Dmaven.repo.local.tail="$PREP/m2" package > "$T/mvn-control.log" 2>&1; then
  cat "$T/mvn-control.log" >&2; fail "the Maven build passed without the runtime's jar"
fi
maven_control_failed_on_the_runtime "$T/mvn-control.log" || { cat "$T/mvn-control.log" >&2; fail "the Maven build failed, but not resolving the runtime's jar"; }
echo "OK: control: without the runtime's jar the Maven build fails resolving it"
mkdir "$T/control-cache-sbt" "$T/control-cache-coursier"
cp -a "$PREP/coursier/." "$T/control-cache-coursier/"
cp -a "$PREP/sbt/." "$T/control-cache-sbt/"
cd "$T/control/scala"
if COURSIER_CACHE="$T/control-cache-coursier" sbt --server --batch --sbt-dir "$T/control-cache-sbt/global" --sbt-boot "$T/control-cache-sbt/boot" --sbt-cache "$T/control-cache-sbt/cache" \
    "-Dcandidate.repo=file://$T/repo-without-runtime" root/compile > "$T/sbt-control.log" 2>&1; then
  tail -30 "$T/sbt-control.log" >&2; fail "the sbt build passed without the runtime's jar"
fi
sbt_control_failed_in_the_compiler "$T/sbt-control.log" || { tail -40 "$T/sbt-control.log" >&2; fail "the sbt build failed, but not by a compile error about the runtime"; }
echo "OK: control: without the runtime's jar the sbt build fails compiling"
echo "OK: the JVM consumers resolved the SDK from the candidate repository only, with no network"
