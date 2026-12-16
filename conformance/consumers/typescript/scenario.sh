#!/bin/sh
# The TypeScript package from a user's position: built and packed from this
# source tree, then installed from its tarball alone, offline and with
# lifecycle scripts off, into new directories outside the tree. Each output
# form gets a directory of its own, so that a .ts file cannot hide a broken
# .d.ts.
#
#   1. The package is built and packed from a copy of rpc/typescript. The
#      tarball holds the built files, the README, the license and the
#      manifest, and no source.
#   2. TypeScript: the installed caravan-rpc checks and formats the
#      descriptions and generates a provider's and a caller's module. The
#      application imports them as "./billing.caravan.js", is compiled with a
#      compiler that is not among its dependencies, and its emitted code runs.
#   3. JavaScript in an ES module package: the same modules, generated with
#      --js. The application runs with no compiler, a .ts file is type-checked
#      against the .d.ts alone, and a .cjs file loads a generated module with
#      require.
#   4. JavaScript in a package whose "type" is "commonjs": the modules,
#      generated with --mjs, are loaded with require from a .js file, and a
#      strict NodeNext .cts file is compiled against the .d.mts and run.
#   5. `<caravan command> wagons --json` in each directory lists the Billing
#      provider, in the directory's language, and the Audit caller not at all.
#      In a directory holding only the descriptions and the generated modules
#      of each form, its bytes are those of the public Go packages
#      (`<consumer> . .`, conformance/consumers/go).
#   6. What generate decides, listed: a module's role is not changed by its
#      file name or a comment, a person's own billing.caravan.js beside the
#      description is refused and left as it was, and outputs go beside the
#      description by the path as given.
#
#   In 2, 3 and 4 the application also provides Billing and calls it with
#   caravan-rpc: in process (the default applied, the declared error caught
#   by its class), and over the wire against a node:http server of its own
#   that checks the request. One more application file in each (app) is
#   started twice with only settings different: as the server of Billing
#   (CARAVAN_RPC_ROLE=serve:Billing on a free port), then as its caller. The
#   receipt names the process that answered; SIGTERM ends the server with
#   status 0, and the same call then fails instead of running in the caller.
#
# Usage: scenario.sh <source tree> <caravan command> <consumer command>
# Needs node and pnpm, and network access to install the package's own
# development dependencies in step 1. Nothing is written in the source tree.
set -eu

TREE=$(cd "$1" && pwd)
CARAVAN=$2
CONSUMER=$3
HERE=$TREE/conformance/consumers/typescript
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# 1. Build and pack.
mkdir "$T/package"
tar -C "$TREE/rpc/typescript" --exclude=node_modules --exclude=dist -cf - . | tar -C "$T/package" -xf -
(cd "$T/package" && pnpm install --frozen-lockfile --ignore-scripts > /dev/null && pnpm run build > /dev/null && pnpm pack --pack-destination "$T" > /dev/null)
TARBALL=$(ls "$T"/caravan-rpc-*.tgz)
TSC=$T/package/node_modules/.bin/tsc
tar -tzf "$TARBALL" | sort > "$T/contents"
if grep -v -E '^package/(dist/.+\.(js|d\.ts)|README\.md|LICENSE|package\.json)$' "$T/contents"; then
  fail "the tarball holds more than the built files, the README, the license and the manifest"
fi
for f in package/dist/generated.js package/dist/generated.d.ts package/dist/cli/main.js; do
  grep -qx "$f" "$T/contents" || fail "the tarball lacks $f"
done
echo "OK: built and packed $(basename "$TARBALL"), $(wc -l < "$T/contents") files and no source"

# A new directory of the given package type with the package installed from the tarball alone.
install() {
  mkdir "$1"
  printf '{ "name": "consumer", "private": true, "type": "%s" }\n' "$2" > "$1/package.json"
  (cd "$1" && pnpm add --offline --ignore-scripts --store-dir "$T/store" "$TARBALL" > /dev/null) || fail "the tarball does not install offline in $1"
  cp "$HERE/billing.interface.json" "$HERE/audit.interface.json" "$1/"
}
RPC="pnpm exec caravan-rpc"

# One application file started twice with only settings different: as the server of Billing
# (role serve:Billing, a free port), then as its caller (the server's address). The receipt names
# the process that answered. SIGTERM ends the server with status 0, and the same call then fails
# instead of running in the caller's own process.
over_the_wire() {
  cd "$1"
  shift
  port=$(node -e 'const s = require("node:net").createServer().listen(0, "127.0.0.1", () => { console.log(s.address().port); s.close(); })')
  env CARAVAN_RPC_ROLE=serve:Billing CARAVAN_RPC_SHARED_SECRET=app-secret PORT="$port" "$@" > "$T/server.out" 2>&1 &
  pid=$!
  up=no
  for _ in $(seq 100); do
    kill -0 "$pid" 2> /dev/null || break
    if node -e 'fetch(process.argv[1]).then((r) => process.exit(r.status === 200 ? 0 : 1), () => process.exit(1))' "http://127.0.0.1:$port/_caravan/health"; then
      up=yes
      break
    fi
    sleep 0.2
  done
  test "$up" = yes || { kill "$pid" 2> /dev/null || :; cat "$T/server.out"; fail "the application does not serve Billing with CARAVAN_RPC_ROLE=serve:Billing"; }
  caller() { env CARAVAN_RPC_PEER_BILLING="http://127.0.0.1:$port" CARAVAN_RPC_SHARED_SECRET=app-secret "$@"; }
  caller "$@" > "$T/call.out" || { kill "$pid" 2> /dev/null || :; fail "the application's call to the server fails"; }
  grep -qx "receipt EUR-$pid" "$T/call.out" || { kill "$pid" 2> /dev/null || :; fail "the receipt is not the server process's: $(cat "$T/call.out")"; }
  kill -TERM "$pid"
  wait "$pid" || fail "the server does not exit 0 on SIGTERM"
  if caller "$@" > "$T/call.out" 2> "$T/call.err"; then fail "the call succeeds with the server stopped: $(cat "$T/call.out")"; fi
  ! grep -q receipt "$T/call.out" || fail "the call ran locally with the server stopped"
}

# 2. TypeScript.
TS=$T/typescript
install "$TS" module
cp "$HERE/ts/main.ts" "$HERE/ts/app.ts" "$HERE/ts/node-http.d.ts" "$HERE/ts/node-process.d.ts" "$HERE/ts/tsconfig.json" "$TS/"
cd "$TS"
$RPC check billing.interface.json audit.interface.json > "$T/out"
grep -q '^Billing@1\.4\.0 sha256:[0-9a-f]\{64\} billing\.interface\.json$' "$T/out" || fail "caravan-rpc check: $(cat "$T/out")"
$RPC format billing.interface.json | cmp - billing.interface.json || fail "caravan-rpc format changes an accepted description"
$RPC generate billing.interface.json
$RPC generate --caller audit.interface.json
$RPC generate --check billing.interface.json
$RPC generate --caller --check audit.interface.json
"$TSC" -p tsconfig.json || fail "the TypeScript application does not compile"
node dist/main.js | grep -qx 'typescript consumer: ok' || fail "the compiled TypeScript application does not run"
over_the_wire "$TS" node dist/app.js
echo "OK: TypeScript: the installed command generates, the application compiles strictly, its emitted code runs, and one file serves and calls Billing across two processes"

# What the JavaScript applications of steps 3 and 4 do with the package, written into each after
# its imports: provide Billing and call it in process (the default applied, the declared error
# caught by its class), then call it over the wire against a node:http server that checks the request.
cat > "$T/calls.part" <<'JS'
const check = (condition, what) => { if (!condition) throw new Error(what); };
provide(Billing, {
  charge({ customerId, amountCents, currency }) {
    if (amountCents > 10000) throw new CardDeclined("declined", { details: { reason: `limit for ${customerId}` } });
    return { amountCents, id: `${currency}-1` };
  },
  async refund() {},
});
const local = client(Billing);
check((await local.charge({ customerId: "c1", amountCents: 250 })).id === "EUR-1", "an in-process call applies the default");
const caught = await local.charge({ customerId: "c2", amountCents: 20000 }).catch((error) => error);
check(caught instanceof CardDeclined && caught.details.reason === "limit for c2", "the in-process error is caught by its class");
const server = createServer((request, response) => {
  let body = "";
  request.on("data", (chunk) => (body += chunk)).on("end", () => {
    const h = request.headers;
    const ok = request.method === "POST" && request.url === "/_caravan/rpc/Billing/charge" && h["content-type"] === "application/json" &&
      h["x-caravan-rpc-version"] === "2" && h["x-caravan-rpc-interface"] === "Billing@1.4.0" && h["authorization"] === "Bearer consumer-token" &&
      body === '{"args":{"customer_id":"c1","amount_cents":250}}';
    response.writeHead(ok ? 200 : 500, { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" });
    response.end(ok ? '{"ok":true,"result":{"amount_cents":250,"id":"EUR-9"}}' : '{"ok":false,"error":{"code":"unexpected","message":"an unexpected request"}}');
  });
});
await new Promise((done) => server.listen(0, "127.0.0.1", done));
const remote = client(Billing, { url: `http://127.0.0.1:${server.address().port}`, token: "consumer-token" });
const receipt = await remote.charge({ customerId: "c1", amountCents: 250 }).finally(() => server.close());
check(receipt.amountCents === 250 && receipt.id === "EUR-9", "the remote receipt decodes");
JS

# What the JavaScript applications of steps 3 and 4 run as a server and as its caller, written after
# their imports: the shape of ts/app.ts.
cat > "$T/app.part" <<'JS'
provide(Billing, {
  charge: ({ amountCents, currency }) => ({ amountCents, id: `${currency}-${process.pid}` }),
  async refund() {},
});
run(async () => {
  const receipt = await client(Billing).charge({ customerId: "c1", amountCents: 250 });
  console.log(`receipt ${receipt.id}`);
});
JS

# 3. JavaScript, with no compiler until the declarations are checked.
JS=$T/javascript
install "$JS" module
cd "$JS"
$RPC generate --js billing.interface.json
$RPC generate --js --caller audit.interface.json
$RPC generate --js --check billing.interface.json
test ! -e billing.caravan.ts || fail "--js wrote a TypeScript module"
{
  cat <<'JS'
import { createServer } from "node:http";
import { client, provide } from "caravan-rpc";
import { Audit } from "./audit.caravan.js";
import { Billing, CardDeclined } from "./billing.caravan.js";

const tag = (value) => Object.prototype.toString.call(value);
if (tag(Billing) !== "[object Wagon]" || tag(Audit) !== "[object Caller]") throw new Error("the values are not a wagon and a caller");
const declined = new CardDeclined("declined", { details: { reason: "limit" } });
if (declined.code !== "CardDeclined" || declined.details.reason !== "limit" || !(declined instanceof Error)) {
  throw new Error("the declared error is not as generated");
}
JS
  cat "$T/calls.part"
  echo 'console.log("javascript consumer: ok");'
} > main.js
node main.js | grep -qx 'javascript consumer: ok' || fail "the JavaScript application does not run, or does not call Billing in process and over the wire"
cat > check.ts <<'TS'
import { Billing, type BillingProvider, CardDeclined } from "./billing.caravan.js";

export const provider: BillingProvider = {
  charge: ({ amountCents, currency }) => ({ amountCents, id: currency }),
  refund() {},
};
export const wagon: typeof Billing = Billing;
export const declined = new CardDeclined("declined", { details: { reason: "limit" } });
// @ts-expect-error the details are typed by the declarations
export const wrong = new CardDeclined("declined", { details: { reason: 1 } });
TS
printf '{ "compilerOptions": { "strict": true, "exactOptionalPropertyTypes": true, "noEmit": true, "module": "nodenext", "target": "esnext", "lib": ["esnext"], "types": [], "skipLibCheck": false }, "files": ["check.ts"] }\n' > tsconfig.json
"$TSC" -p tsconfig.json || fail "a .ts file does not type-check against the generated .d.ts"
rm check.ts tsconfig.json
cat > load.cjs <<'CJS'
const { Billing } = require("./billing.caravan.js");
if (Object.prototype.toString.call(Billing) !== "[object Wagon]") throw new Error("require gave no wagon");
console.log("require: ok");
CJS
node load.cjs | grep -qx 'require: ok' || fail "a .cjs file cannot require a generated module"
rm load.cjs main.js
printf '%s\n' 'import { client, provide, run } from "caravan-rpc";' 'import { Billing } from "./billing.caravan.js";' | cat - "$T/app.part" > app.js
over_the_wire "$JS" node app.js
rm app.js
echo "OK: JavaScript: the application runs with no compiler and serves and calls Billing across two processes, the .d.ts type-checks, and require loads the module"

# 4. JavaScript in a CommonJS package: .mjs and .d.mts.
CJ=$T/commonjs
install "$CJ" commonjs
cd "$CJ"
$RPC generate --mjs billing.interface.json
$RPC generate --mjs --caller audit.interface.json
$RPC generate --mjs --check billing.interface.json
$RPC generate --mjs --caller --check audit.interface.json
test ! -e billing.caravan.js || fail "--mjs wrote a .js module"
{
  cat <<'JS'
const { createServer } = require("node:http");
const { client, provide } = require("caravan-rpc");
const { Billing, CardDeclined } = require("./billing.caravan.mjs");
const { Audit } = require("./audit.caravan.mjs");

const tag = (value) => Object.prototype.toString.call(value);
if (tag(Billing) !== "[object Wagon]" || tag(Audit) !== "[object Caller]") throw new Error("the values are not a wagon and a caller");
if (new CardDeclined("declined", { details: { reason: "limit" } }).code !== "CardDeclined") throw new Error("the declared error is not as generated");
(async () => {
JS
  cat "$T/calls.part"
  echo '})().then(() => console.log("commonjs consumer: ok"), (error) => { console.error(error); process.exitCode = 1; });'
} > main.js
node main.js | grep -qx 'commonjs consumer: ok' || fail "a .js file of a CommonJS package cannot require the .mjs modules and caravan-rpc, or does not call Billing"
cat > check.cts <<'TS'
import billing = require("./billing.caravan.mjs");
import audit = require("./audit.caravan.mjs");

const provider: billing.BillingProvider = {
  charge: ({ amountCents, currency }) => ({ amountCents, id: currency }),
  refund() {},
};
const tag = (value: unknown): string => Object.prototype.toString.call(value);
if (tag(billing.Billing) !== "[object Wagon]" || tag(audit.Audit) !== "[object Caller]") throw new Error("the values are not a wagon and a caller");
// @ts-expect-error the details are typed by the declarations
const wrong = new billing.CardDeclined("declined", { details: { reason: 1 } });
void provider;
void wrong;
console.log("cts consumer: ok");
TS
cat > tsconfig.json <<'JSON'
{
  "compilerOptions": {
    "strict": true,
    "noUncheckedIndexedAccess": true,
    "exactOptionalPropertyTypes": true,
    "noImplicitOverride": true,
    "noImplicitReturns": true,
    "noUnusedLocals": true,
    "noUnusedParameters": true,
    "verbatimModuleSyntax": true,
    "module": "nodenext",
    "target": "esnext",
    "lib": ["esnext", "dom"],
    "types": [],
    "skipLibCheck": false,
    "outDir": "dist"
  },
  "files": ["check.cts"]
}
JSON
"$TSC" -p tsconfig.json || fail "a strict NodeNext .cts file does not compile against the .d.mts"
(cd dist && cp ../billing.caravan.mjs ../audit.caravan.mjs . && node check.cjs) | grep -qx 'cts consumer: ok' || fail "the compiled .cts file does not run"
rm -r dist check.cts tsconfig.json main.js
printf '%s\n' 'const { client, provide, run } = require("caravan-rpc");' 'const { Billing } = require("./billing.caravan.mjs");' | cat - "$T/app.part" > app.js
over_the_wire "$CJ" node app.js
rm app.js
echo "OK: CommonJS package: require loads the .mjs modules, one file serves and calls Billing across two processes, and a strict NodeNext .cts file compiles against the .d.mts and runs"

# 5. The wagon list of each directory, and its bytes against the public Go packages.
list() {
  dir=$1
  shift
  (cd "$dir" && "$CARAVAN" wagons --json --exclude node_modules --exclude dist .) > "$T/list" || fail "caravan wagons in $dir exits with $?"
  node "$HERE/expect-list.ts" "$@" < "$T/list"
}
list "$TS" Billing typescript billing.caravan.ts billing.interface.json
list "$JS" Billing javascript billing.caravan.js billing.interface.json
list "$CJ" Billing javascript billing.caravan.mjs billing.interface.json
for form in typescript:ts javascript:js commonjs:mjs; do
  from=$T/${form%%:*} ext=${form#*:}
  clean=$T/clean-$ext
  mkdir "$clean"
  cp "$from"/*.interface.json "$from"/*.caravan.* "$clean/"
  (cd "$clean" && "$CARAVAN" wagons --json .) > "$T/command.json" || fail "caravan wagons in the clean $ext directory exits with $?"
  (cd "$clean" && "$CONSUMER" . .) > "$T/consumer.json" || fail "the Go consumer in the clean $ext directory exits with $?"
  cmp "$T/command.json" "$T/consumer.json" || fail "the $ext list differs from the public Go packages' bytes"
  language=javascript
  test "$ext" != ts || language=typescript
  node "$HERE/expect-list.ts" Billing "$language" "billing.caravan.$ext" billing.interface.json < "$T/command.json"
done
echo "OK: for each form, the list of the generated modules is the public Go packages' list, byte for byte"

# 6. What generate decides, listed. A refusal changes nothing (compared with a copy).
R=$T/decisions
mkdir "$R"
# The installed command, run outside any package.
BIN=$CJ/node_modules/.bin/caravan-rpc
generated() { (cd "$1" && shift && "$BIN" generate "$@") > "$T/said" 2>&1; }
listed() { (cd "$1" && "$CARAVAN" wagons --json .) > "$T/list" || fail "caravan wagons in $1 exits with $?"; }
refused() {
  dir=$1
  shift
  cp -R "$dir" "$T/before"
  ! generated "$dir" "$@" || fail "generate $* was not refused"
  diff -r "$T/before" "$dir" > /dev/null || fail "a refused generate $* changed a file"
  rm -r "$T/before"
}
# A caller's module named like a provider's call, and one with a comment in its call.
for flags in "" --js --mjs; do
  d=$R/name$flags
  mkdir "$d"
  cp "$HERE/billing.interface.json" "$d/\$.wagon(.interface.json"
  generated "$d" $flags --caller "\$.wagon(.interface.json" || fail "generate $flags --caller: $(cat "$T/said")"
  refused "$d" $flags "\$.wagon(.interface.json"
  grep -q "a caller's module is there" "$T/said" || fail "generate $flags: $(cat "$T/said")"
  listed "$d"
  node "$HERE/expect-list.ts" < "$T/list"
  d=$R/comment$flags
  mkdir "$d"
  cp "$HERE/billing.interface.json" "$d/"
  generated "$d" $flags --caller billing.interface.json || fail "generate $flags --caller: $(cat "$T/said")"
  ext=${flags#--}
  module=$d/billing.caravan.${ext:-ts}
  sed 's|\$\.caller(|$./* consumer */caller(|' "$module" > "$T/edited" && cat "$T/edited" > "$module"
  refused "$d" $flags billing.interface.json
  listed "$d"
  node "$HERE/expect-list.ts" < "$T/list"
done
echo "OK: a caller's module stays a caller's whatever its file name or comments, and the list holds no provider"
# A person's own billing.caravan.js beside the description: Node would load it in place of
# the TypeScript module, so generate and its check are refused, and nothing is listed.
d=$R/own-js
mkdir "$d"
cp "$HERE/billing.interface.json" "$d/"
printf '%s\n' 'export const Billing = "other application code";' > "$d/billing.caravan.js"
cp "$d/billing.caravan.js" "$T/own.js"
for check in "" --check; do
  refused "$d" $check billing.interface.json
  grep -q "billing.caravan.js: not written by caravan-rpc generate from billing.interface.json" "$T/said" || fail "generate $check: $(cat "$T/said")"
done
cmp "$T/own.js" "$d/billing.caravan.js" || fail "a refused generate changed the person's billing.caravan.js"
test ! -e "$d/billing.caravan.ts" || fail "a refused generate wrote billing.caravan.ts"
listed "$d"
node "$HERE/expect-list.ts" < "$T/list"
echo "OK: a person's own billing.caravan.js beside the description is refused and left as it was, and the list holds no row"
# Outputs beside the description, by the path as given: a stem of ".", two descriptions
# that a normalized path would send to one file, and a path through a link and "..".
for flags in "" --js --mjs; do
  ext=${flags#--}
  ext=${ext:-ts}
  language=javascript
  test "$ext" != ts || language=typescript
  d=$R/paths$flags
  mkdir -p "$d/dot/api" "$d/sub" "$d/real/child" "$d/through"
  ln -s ../real/child "$d/through/link"
  cp "$HERE/billing.interface.json" "$d/dot/api/..interface.json"
  cp "$HERE/audit.interface.json" "$d/sub.interface.json"
  cp "$HERE/billing.interface.json" "$d/sub/..interface.json"
  cp "$HERE/billing.interface.json" "$d/real/billing.interface.json"
  for pass in first second; do
    generated "$d" $flags dot/api/..interface.json sub.interface.json sub/..interface.json through/link/../billing.interface.json || fail "generate $flags ($pass): $(cat "$T/said")"
    generated "$d" $flags --check dot/api/..interface.json sub.interface.json sub/..interface.json through/link/../billing.interface.json || fail "generate $flags --check ($pass): $(cat "$T/said")"
  done
  test ! -e "$d/dot/api.caravan.$ext" && test ! -e "$d/through/billing.caravan.$ext" || fail "generate $flags wrote outside a description's directory"
  listed "$d"
  node "$HERE/expect-list.ts" \
    Billing "$language" "dot/api/..caravan.$ext" dot/api/..interface.json \
    Billing "$language" "real/billing.caravan.$ext" real/billing.interface.json \
    Audit "$language" "sub.caravan.$ext" sub.interface.json \
    Billing "$language" "sub/..caravan.$ext" sub/..interface.json < "$T/list"
done
echo "OK: outputs go beside the description by the path as given, and the list holds one row for each provider"
