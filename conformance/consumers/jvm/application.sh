#!/bin/sh
# Builds the Orders application of application/ once, with the network off, and assembles the programs that
# arrangements.sh then starts with different settings. The generator and the runtime come from the candidate file
# repository that sdk-offline.sh wrote, and from nowhere else. The script exits non-zero on the first thing that does
# not hold.
#
#   1. The generator writes a provider's binding and a caller's of the exact description of
#      conformance/consumers/typescript, and `generate --check` passes on both.
#   2. One sbt run compiles every program from the shared folders of application/ (build.sbt lists them), with
#      warnings as errors.
#   3. Each distribution is a folder with bin/<entry> and lib/*.jar. Its launcher names every jar of the class path and
#      becomes the JVM. <out>/manifest.sha256 holds the SHA-256 of every file.
#        java-scala    Orders in Java, Billing in Scala: provider and caller in one build
#        java-only     Orders and Billing in Java
#        scala-java    Orders in Scala, Billing in Java
#        caller        Orders in Java over a caller's binding
#        serve         Billing in Scala, served in code
#        mount         Billing in Java, mounted in an HTTP server with a route of its own
#        broken-*      java-only with one thing wrong each: the controls of arrangements.sh
#   4. java-only holds the application's jar and the runtime's and nothing of Scala, and caller holds no Billing
#      implementation. The same checks fail on java-scala and on serve, which do hold them.
#   5. The roles cannot be interchanged. Three sources that provide, mount and serve Billing compile over the provider's
#      binding, and over the caller's each fails with the compiler's message about its handle. The caller started with
#      the role serve:Billing is refused with the contract's line and status 2.
#   6. The answers the arrangements do not ask for: a wrong amount, an unknown route, a contract error of the SDK, and text
#      that JSON must escape, from Orders in Java and in Scala. A wrong amount gets the same 400 whether Billing is in the
#      process or at an address, before Billing runs and before any HTTP attempt.
#   7. Behind a proxy that answers 401, 404 and 503 with a well-formed error envelope but without the wire's version
#      header, a Java caller and a Scala caller get the category and the status, and an empty code. With the header the
#      same envelope's code is read, so it is the header's absence that empties it.
#
# Usage: sh conformance/consumers/jvm/application.sh <workspace> <prepared-dir> <candidate-repository> <out>
#   workspace    a writable copy of the repository
#   prepared     what prepare.sh resolved; it is only read
#   candidate    the file repository with the runtime and the generator; it is only read
#   out          where the distributions go; those an earlier run left there are replaced
set -eu

WS=$(cd "$1" && pwd)
PREP="$2"
CAND="$3"
mkdir -p "$4"
OUT=$(cd "$4" && pwd)
HERE=$WS/conformance/consumers/jvm/application
T=$(mktemp -d)
APP=$T/application
SERVER=
trap 'test -z "$SERVER" || kill -KILL "$SERVER"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

RUNTIME=$CAND/build/caravanserai/caravan-rpc/0.1.0/caravan-rpc-0.1.0.jar
GENERATOR=$CAND/build/caravanserai/caravan-rpc-generator/0.1.0/caravan-rpc-generator-0.1.0.jar
mkdir "$APP"
cp -R "$HERE/." "$APP/"
cp "$WS/conformance/consumers/typescript/billing.interface.json" "$APP/"

# ---- 1. The bindings
generate() { (cd "$APP" && java -classpath "$GENERATOR:$RUNTIME" caravan.rpc.generator.Main generate "$@" billing.interface.json); }
mkdir -p "$APP/bindings/provider/billing" "$APP/bindings/caller/billing"
generate --output bindings/provider/billing
generate --caller --output bindings/caller/billing
generate --check --output bindings/provider/billing
generate --check --caller --output bindings/caller/billing
echo "OK: the generator wrote a provider's binding and a caller's, and generate --check passes on both"

# ---- 2. The build. sbt writes into its caches, so it gets copies of the prepared ones.
cp -a "$PREP/coursier" "$T/cache-coursier"
cp -a "$PREP/sbt" "$T/cache-sbt"
(cd "$APP" && COURSIER_CACHE="$T/cache-coursier" sbt --server --batch --sbt-dir "$T/cache-sbt/global" --sbt-boot "$T/cache-sbt/boot" \
  --sbt-cache "$T/cache-sbt/cache" "-Dcandidate.repo=file://$CAND" stage) > "$T/sbt.log" 2>&1 || { tail -80 "$T/sbt.log" >&2; fail "the application does not build"; }
echo "OK: one sbt run compiled $(ls "$APP/target/stage" | wc -l) programs, offline, with warnings as errors"

# ---- 3. The distributions
# distribution NAME PROGRAM ENTRY MAIN-CLASS
distribution() {
  dir=$OUT/$1
  rm -rf "$dir"
  mkdir -p "$dir/bin" "$dir/lib"
  cp "$APP/target/stage/$2"/*.jar "$dir/lib/"
  classpath=
  for jar in "$dir"/lib/*.jar; do classpath="${classpath:+$classpath:}\$HERE/lib/$(basename "$jar")"; done
  sed -e "s|@CLASSPATH@|$classpath|" -e "s|@MAIN@|$4|" "$APP/launcher.sh" > "$dir/bin/$3"
  chmod 755 "$dir/bin/$3"
}
rm -f "$OUT/manifest.sha256"
distribution java-scala java-scala orders application.Main
distribution java-only java-only orders application.Main
distribution scala-java scala-java orders application.Main
distribution caller caller orders-caller caller.Main
distribution serve serve billing-serve serve.Main
distribution mount mount billing-mount mount.Main
distribution broken-self-call broken orders broken.SelfCall
distribution broken-hidden-self-call broken orders broken.HiddenSelfCall
distribution broken-fabricated-failure broken orders broken.FabricatedFailure
distribution broken-claimed-attempt broken orders broken.ClaimedAttempt
distribution broken-second-send broken orders broken.SecondSend
distribution broken-hidden-second-send broken orders broken.HiddenSecondSend
distribution broken-trusts-proxy broken orders broken.TrustsProxy
distribution broken-empty-signature broken orders broken.EmptySignature
distribution broken-doubled-deadline broken orders broken.DoubledDeadline
(cd "$OUT" && find java-scala java-only scala-java caller serve mount broken-* -type f | LC_ALL=C sort | xargs sha256sum) > "$T/manifest"
cp "$T/manifest" "$OUT/manifest.sha256"
echo "OK: 15 distributions, $(wc -l < "$OUT/manifest.sha256") files, in manifest.sha256"

# ---- 4. What is on a class path
# holds NAME PATTERN: the entries of the distribution's jars that match, if any; it fails when there is none.
holds() {
  for jar in "$OUT/$1"/lib/*.jar; do jar --list --file "$jar"; done > "$T/entries"
  test -s "$T/entries" || fail "the jars of $1 list nothing"
  grep -E "$2" "$T/entries" > "$T/held"
}
SCALA='^scala/|\.tasty$'
IMPLEMENTATION='^ledger/.*\.class$|^billing/Billing\$Provider\.class$'
ls "$OUT/java-only/lib"
test "$(ls "$OUT/java-only/lib" | wc -l)" -eq 2 || fail "java-only holds more than the application's jar and the runtime's"
cmp "$OUT/java-only/lib/caravan-rpc-0.1.0.jar" "$RUNTIME" || fail "java-only does not hold the candidate's runtime"
if holds java-only "$SCALA"; then head -5 "$T/held" >&2; fail "java-only holds something of Scala"; fi
holds java-scala "$SCALA" || fail "the check for Scala does not see it in java-scala"
echo "OK: java-only is the application's jar and the runtime's, with nothing of Scala; the same check finds $(wc -l < "$T/held") entries in java-scala"
if holds caller "$IMPLEMENTATION"; then cat "$T/held" >&2; fail "caller holds a Billing implementation, or what one implements"; fi
holds serve "$IMPLEMENTATION" || fail "the check for an implementation does not see it in serve"
echo "OK: caller holds no Billing implementation and no Billing.Provider; the same check finds in serve: $(tr '\n' ' ' < "$T/held")"

# ---- 5. The roles cannot be interchanged
# compile BINDING SOURCE: over the binding of that role, as an author's build would.
compile() {
  mkdir -p "$T/classes"
  javac --release 17 -Xlint:all -Werror -classpath "$RUNTIME" -d "$(mktemp -d "$T/classes/XXXXXX")" "$APP/bindings/$1/billing/Billing.java" "$APP/java/refused/$2.java" > "$T/javac.log" 2>&1
}
for source in Provide Mount Serve; do
  compile provider "$source" || { cat "$T/javac.log" >&2; fail "$source.java does not compile over the provider's binding"; }
  if compile caller "$source"; then fail "$source.java compiles over the caller's binding"; fi
  grep -qF 'Caller<Billing,Blocking> cannot be converted to Wagon<' "$T/javac.log" && grep -qx '1 error' "$T/javac.log" \
    || { cat "$T/javac.log" >&2; fail "$source.java fails over the caller's binding, but not for its handle alone"; }
  echo "$source.java: $(grep -m1 -oF 'Caller<Billing,Blocking> cannot be converted to Wagon<' "$T/javac.log")...>"
done
echo "OK: Billing is provided, mounted and served over the provider's binding, and none of the three compiles over the caller's"
STATUS=0
env -i PATH="$PATH" PORT=18301 CARAVAN_RPC_ROLE=serve:Billing CARAVAN_RPC_SHARED_SECRET=application-token \
  timeout 60 "$OUT/caller/bin/orders-caller" > "$T/refused.out" 2> "$T/refused.err" || STATUS=$?
test "$STATUS" -eq 2 || { cat "$T/refused.out" "$T/refused.err" >&2; fail "caller with the role serve:Billing ends with status $STATUS, not 2"; }
test ! -s "$T/refused.out" && test "$(cat "$T/refused.err")" = 'caravan-rpc: refused: no-provider: Billing' \
  || { cat "$T/refused.out" "$T/refused.err" >&2; fail "caller with the role serve:Billing is not refused with the contract's line alone"; }
echo "OK: caller with the role serve:Billing: status 2 and \"$(cat "$T/refused.err")\""

# ---- 6. The other answers of Orders
PORT=18302
# start NAME [SETTING=VALUE]: the distribution's Orders, until it answers.
start() {
  name=$1
  shift
  env -i PATH="$PATH" PORT=$PORT "$@" "$OUT/$name/bin/orders" > "$T/orders.log" 2>&1 &
  SERVER=$!
  tries=0
  until curl -s -o /dev/null "http://127.0.0.1:$PORT/"; do
    tries=$((tries + 1))
    test "$tries" -lt 300 && kill -0 "$SERVER" || { cat "$T/orders.log" >&2; fail "$name does not answer"; }
    sleep 0.1
  done
}
stop() { kill -TERM "$SERVER"; wait "$SERVER" || true; SERVER=; }
# answers PATH EXPECTED: the body and the status, byte for byte.
answers() {
  GOT=$(curl -s -X POST -w ' %{http_code} %{content_type}' "http://127.0.0.1:$PORT$1")
  test "$GOT" = "$2 application/json" || { cat "$T/orders.log" >&2; fail "$name: $1 gives $GOT, not $2 application/json"; }
}
# logged COUNT LINE: so many lines of the log begin with LINE.
logged() {
  LINES=$(grep -c "^$2" "$T/orders.log" || true)
  test "$LINES" -eq "$1" || { cat "$T/orders.log" >&2; fail "$name logged $LINES line(s) of $2, not $1"; }
}
# Not a number of cents: nothing, a fraction, the first integers beyond what JSON keeps exactly, and the ends of a long,
# of which the lower one has no absolute value.
refuses_amounts() {
  for amount in '' '&amount=2.5' '&amount=9007199254740992' '&amount=-9007199254740992' '&amount=9223372036854775807' '&amount=-9223372036854775808'; do
    answers "/charges?customer=c1$amount" '{"error":"amount is a number of cents"} 400'
  done
  logged 0 'billing: '
  logged 0 'orders-rpc: '
}
for orders in java-only scala-java; do
  start "$orders"
  refuses_amounts
  answers '/invoices' '{"error":"no such route"} 404'
  # A quote, a backslash, a control character, a letter beyond ASCII and a character of two UTF-16 units.
  answers '/charges?customer=c1&amount=1&currency=%22%5C%01%C3%A9%F0%9F%98%80' '{"id":"\"\\\u0001é\ud83d\ude00-1","amountCents":1} 200'
  # The largest and the smallest amount there are: Billing declines the one and takes the other.
  answers '/charges?customer=c1&amount=9007199254740991' '{"error":"CardDeclined","message":"the card was declined","details":{"reason":"c1 may spend 10000 cents"}} 402'
  answers '/charges?customer=c1&amount=-9007199254740991' '{"id":"EUR-2","amountCents":-9007199254740991} 200'
  logged 3 'billing: '
  stop
  # Its own address, given as Billing's, has no route of the wire: a 404, so a contract error and not an unavailable Billing.
  start "$orders" "CARAVAN_RPC_PEER_BILLING=http://127.0.0.1:$PORT"
  refuses_amounts
  answers '/charges?customer=c1&amount=1' '{"error":"internal error"} 500'
  grep -q 'caravan\.rpc\.RpcContractError' "$T/orders.log" || { cat "$T/orders.log" >&2; fail "$orders answers 500, but not to a contract error"; }
  logged 1 'orders-rpc: '
  stop
done
echo "OK: Orders in Java and in Scala answer 400 to a wrong amount wherever Billing is, 404 to an unknown route and 500 to a contract error, and escape what JSON must"

# ---- 7. A proxy's answer is not Billing's
cat > "$T/status.expected" <<'TEXT'
401, no version header: auth status=401 code=""
404, no version header: contract status=404 code=""
503, no version header: transport status=503 code=""
401, version header: auth status=401 code="CardDeclined"
404, version header: contract status=404 code="CardDeclined"
503, version header: transport status=503 code="CardDeclined"
TEXT
# status_check PROGRAM MAIN-CLASS
status_check() {
  jars=$(find "$APP/target/stage/$1" -name '*.jar' | tr '\n' ':')
  java -classpath "${jars%:}" "$2" > "$T/status.out" 2> "$T/status.err" || { cat "$T/status.out" "$T/status.err" >&2; fail "$2 failed"; }
  diff "$T/status.expected" "$T/status.out" >&2 || fail "$2 reads a proxy's answers otherwise"
}
status_check status-java status.JavaCaller
status_check status-scala status.ScalaCaller
sed 's/^/  /' "$T/status.expected"
echo "OK: a Java caller and a Scala caller take a proxy's 401, 404 and 503 by their status alone"
echo "OK: the application is built once and its distributions are in $OUT"
