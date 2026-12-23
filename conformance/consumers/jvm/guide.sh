#!/bin/sh
# The two guides of rpc/jvm/README.md, run as written, with the network off. Every file and every command is taken
# from the README's own fenced blocks, each marked `<!-- guide:<guide> <name> -->`; this script adds only the
# repository's address, the prepared caches and the waiting that a person at two terminals does by eye. It exits
# non-zero on the first thing that does not hold.
#
#   1. The publishing command, run at the root of a copy of the checkout, writes a file repository whose runtime
#      and generator jars are the bytes of the candidate's. The guides then build from it.
#   2. Java with Maven, and 3. Scala with sbt, each from an empty folder: the generate and build commands succeed;
#      one process prints what the README shows; the same build serves Billing in one process and calls it from
#      another; the served process is the JVM itself (the start script `exec`s it) and exits 0 on SIGTERM; with
#      Billing stopped the caller prints what the README shows, and Billing has run once.
#   4. Controls, each on a copy of the README with one block of the Java guide edited: a provider that answers
#      something else fails on the output, and a start script without `exec` fails on the process.
#
# Usage: sh conformance/consumers/jvm/guide.sh <workspace> <prepared-dir> <candidate-repository>
#   workspace    a writable copy of the repository
#   prepared     what prepare.sh resolved; it is only read
#   candidate    the file repository with the runtime and the generator; it is only read
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
CAND="$3"
README=$WS/rpc/jvm/README.md
T=$(mktemp -d)
HEALTH=http://127.0.0.1:8081/_caravan/health
fail() { echo "FAIL: $*" >&2; exit 1; }

# names <readme> <guide>: the marked blocks of a guide, one name for each line, in the README's order.
names() { sed -n "s/^<!-- guide:$2 \(.*\) -->\$/\1/p" "$1"; }
# block <readme> <guide> <name> <file>: writes the one fenced block that follows the marker.
block() {
  mkdir -p "$(dirname "$4")"
  awk -v marker="<!-- guide:$2 $3 -->" '
    $0 == marker { found++; state = 1; next }
    state == 1 { if ($0 !~ /^```/) exit 1; state = 2; next }
    state == 2 && $0 == "```" { state = 0; next }
    state == 2 { print }
    END { if (found != 1 || state != 0) exit 1 }
  ' "$1" > "$4" || fail "the README has no single fenced block marked guide:$2 $3"
}

# Every marked block is used below, so a block added to the README without a step here is a failure.
FILES_java='pom.xml src/main/java/orders/LedgerBilling.java src/main/java/orders/Main.java start.sh'
FILES_scala='build.sbt project/build.properties src/main/scala/orders/LedgerBilling.scala src/main/scala/orders/Main.scala start.sh'
SHARED=src/main/java/orders/billing.interface.json
STEPS='generate build one-process one-process.out serve call call.out serve.out stopped.out'
check_markers() { # check_markers <readme>
  test "$(names "$1" repository)" = publish || fail "the README's repository blocks are not: publish"
  test "$(names "$1" shared)" = "$SHARED" || fail "the README's shared blocks are not: $SHARED"
  for g in java scala; do
    eval "files=\$FILES_$g"
    want=$(printf '%s\n' $files $STEPS | sort)
    have=$(names "$1" $g | sort)
    test "$want" = "$have" || fail "the marked blocks of the $g guide are not the ones this script runs: $(echo $have)"
  done
  test "$(grep -c '<!-- guide:' "$1")" -eq "$(sed -n 's/^<!-- guide:\(repository\|shared\|java\|scala\) .* -->$/x/p' "$1" | wc -l)" \
    || fail "the README holds a guide marker this script does not read"
}

# run <name>: a command block in the application's folder; its standard output is $B/<name>.got.
run() {
  (cd "$APP" && sh -eu "$B/$1") > "$B/$1.got" 2> "$B/$1.err" \
    || { cat "$B/$1.got" "$B/$1.err" >&2; fail "$GUIDE: the README's $1 command failed"; }
}
# shows <got> <block>: the program printed exactly what the README shows.
shows() {
  diff -u "$B/$2" "$1" > "$B/diff" || { cat "$B/diff" >&2; fail "$GUIDE: the output is not the README's $2"; }
  sed "s/^/  $GUIDE: /" "$1"
}

# guide <readme> <java|scala>, in a subshell of its own.
guide() {
  GUIDE=$2
  D=$(mktemp -d "$T/$GUIDE.XXXXXX")
  APP=$D/app
  B=$D/blocks
  mkdir "$APP" "$B"
  eval "files=\$FILES_$GUIDE"
  for f in $files; do block "$1" $GUIDE "$f" "$APP/$f"; done
  block "$1" shared "$SHARED" "$APP/$SHARED"
  for s in $STEPS; do block "$1" $GUIDE $s "$B/$s"; done

  export CARAVAN_REPO="$T/author/caravan-repo" # the one the publishing command wrote
  if [ $GUIDE = java ]; then
    export MAVEN_ARGS="-ntp -Dmaven.repo.local=$D/m2 -Dmaven.repo.local.tail=$PREP/m2"
  else
    cp -a "$PREP/coursier" "$D/coursier"
    cp -a "$PREP/sbt" "$D/sbt"
    export COURSIER_CACHE="$D/coursier"
    export SBT_OPTS="-Dsbt.global.base=$D/sbt/global -Dsbt.boot.directory=$D/sbt/boot -Dsbt.global.localcache=$D/sbt/cache"
  fi

  run generate
  run build
  echo "OK: $GUIDE: the README's generate and build commands succeed from an empty folder"
  run one-process
  shows "$B/one-process.got" one-process.out
  echo "OK: $GUIDE: one process: Orders called Billing as the README shows"

  if curl -s -o /dev/null "$HEALTH"; then fail "$GUIDE: something already answers at $HEALTH"; fi
  # The command is one line of settings and `sh start.sh`; `exec env` in front of it makes $server that very process,
  # so it is the JVM exactly when the start script hands its process over.
  (cd "$APP" && exec sh -c "exec env $(cat "$B/serve")") > "$B/serve.got" 2> "$B/serve.err" &
  server=$!
  # a start script that does not exec leaves the JVM as a child, which must not stay on the port
  trap 'kill -KILL $(cat /proc/$server/task/$server/children 2>/dev/null) $server 2>/dev/null || true' EXIT
  tries=0
  until test "$(curl -s -o /dev/null -w '%{http_code}' "$HEALTH")" = 200; do
    kill -0 $server 2>/dev/null || { cat "$B/serve.got" "$B/serve.err" >&2; fail "$GUIDE: the serving process ended before it was ready"; }
    tries=$((tries + 1))
    test $tries -lt 300 || { cat "$B/serve.err" >&2; fail "$GUIDE: Billing was not ready in 60 s"; }
    sleep 0.2
  done
  case $(tr '\0' '\n' < /proc/$server/cmdline | head -n 1) in
    java|*/java) ;;
    *) fail "$GUIDE: the started process is not the JVM: the start script did not exec it: $(tr '\0' ' ' < /proc/$server/cmdline)" ;;
  esac
  run call
  shows "$B/call.got" call.out
  shows "$B/serve.got" serve.out
  echo "OK: $GUIDE: two processes: the same build called Billing in another process, by settings only"

  kill -TERM $server
  status=0
  wait $server || status=$?
  trap - EXIT
  test $status -eq 0 || { cat "$B/serve.err" >&2; fail "$GUIDE: the serving process exited $status on SIGTERM, not 0"; }
  run call
  shows "$B/call.got" stopped.out
  cmp -s "$B/serve.out" "$B/serve.got" || fail "$GUIDE: Billing ran again after it was stopped"
  echo "OK: $GUIDE: with Billing stopped (it exited 0 on SIGTERM) the caller got what the README shows"
}

check_markers "$README"

# 1. Publishing, from a copy of the files the checkout holds, with a home folder of its own.
mkdir -p "$T/checkout/rpc" "$T/author"
cp -R "$WS/rpc/jvm" "$T/checkout/rpc/"
block "$README" repository publish "$T/publish"
(cd "$T/checkout" && HOME="$T/author" MAVEN_ARGS="-ntp -Dmaven.repo.local=$T/m2-publish -Dmaven.repo.local.tail=$PREP/m2" sh -eu "$T/publish") \
  > "$T/publish.log" 2>&1 || { tail -60 "$T/publish.log" >&2; fail "the README's publishing command failed"; }
for f in caravan-rpc/0.1.0/caravan-rpc-0.1.0.jar caravan-rpc-generator/0.1.0/caravan-rpc-generator-0.1.0.jar; do
  cmp "$T/author/caravan-repo/build/caravanserai/$f" "$CAND/build/caravanserai/$f" || fail "the published $f is not the candidate's"
done
echo "OK: the README's publishing command gives a file repository with the candidate's jar bytes"

# 2 and 3. The guides.
(guide "$README" java)
(guide "$README" scala)

# 4. Controls. control <what> <sed script> <reason the failure must state>
control() {
  sed "$2" "$README" > "$T/edited.md"
  if cmp -s "$README" "$T/edited.md"; then fail "control: $1: the edit changed nothing"; fi
  set +e
  (set -e; guide "$T/edited.md" java) > "$T/control.log" 2>&1
  status=$?
  set -e
  test $status -ne 0 || { cat "$T/control.log" >&2; fail "control: $1: the guide passed"; }
  grep -qF "$3" "$T/control.log" || { cat "$T/control.log" >&2; fail "control: $1: the guide failed, but not for: $3"; }
  echo "OK: control: $1: fails: $(grep -F "$3" "$T/control.log" | head -n 1)"
}
control "a provider that answers something else" 's/completedFuture("receipt for /completedFuture("bill for /' \
  "FAIL: java: the output is not the README's one-process.out"
control "a start script without exec" "s/^exec java -cp 'target/java -cp 'target/" \
  "FAIL: java: the started process is not the JVM"
echo "OK: both guides of rpc/jvm/README.md run as written"
