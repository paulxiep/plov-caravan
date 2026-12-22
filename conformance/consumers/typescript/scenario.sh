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
#   5. The application as two projects with no role: one that can only call
#      Billing, and one that provides it, serving it in code or in an HTTP
#      server of its own.
#   6. `<caravan command> wagons --json` in each directory lists the Billing
#      provider, in the directory's language, and the Audit caller not at all.
#      In a directory holding only the descriptions and the generated modules
#      of each form, its bytes are those of the public Go packages
#      (`<consumer> . .`, conformance/consumers/go).
#   7. What generate decides, listed: a module's role is not changed by its
#      file name or a comment, a person's own billing.caravan.js beside the
#      description is refused and left as it was, and outputs go beside the
#      description by the path as given.
#
#   The application is orders/, written once, in TypeScript; strip.ts makes the
#   JavaScript of 3, 4 and 5 from it. In 2, 3 and 4, calls.ts calls Billing in
#   process and over the wire, where it checks the bytes of each request, and
#   topology.ts starts the application with only settings different: as one
#   process, as one that also serves Billing, as two, then with the provider
#   stopped, with it frozen, with its answers lost on the way back, with a
#   proxy that answers in its place with an error code of Billing's, and as one
#   process again. It checks the answers, where each call ran and what was
#   sent; in 5 it does so with the two projects, as two processes and with the
#   provider stopped. Given the directory of the Go SDK's consumer, 5 also runs
#   the Go application in all these ways, and pairs it with the projects here.
#
# Usage: scenario.sh <source tree> <caravan command> <consumer command> [go-sdk-out-dir]
# Needs node and pnpm, and network access to install the package's own
# development dependencies in step 1. Nothing is written in the source tree.
set -eu

TREE=$(cd "$1" && pwd)
CARAVAN=$2
CONSUMER=$3
GO_SDK_OUT=${4:-}
HERE=$TREE/conformance/consumers/typescript
# A signal leaves nothing behind either (but SIGKILL): once the command that is running has ended,
# the shell exits, and so removes the directory.
T=
trap 'test -z "$T" || rm -rf "$T"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 131' QUIT
trap 'exit 143' TERM
T=$(mktemp -d)
fail() { echo "FAIL: $*" >&2; exit 1; }

# 1. Build and pack.
mkdir "$T/package"
tar -C "$TREE/rpc/typescript" --exclude=node_modules --exclude=dist -cf - . | tar -C "$T/package" -xf -
(cd "$T/package" && pnpm install --frozen-lockfile --ignore-scripts && pnpm run build && pnpm pack --pack-destination "$T") > "$T/build.log" 2>&1 || { cat "$T/build.log" >&2; fail "the package does not build"; }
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
# The programs of this directory that check the rest are TypeScript run by Node: they type-check too.
"$TSC" --noEmit --strict --noUncheckedIndexedAccess --exactOptionalPropertyTypes --erasableSyntaxOnly --allowImportingTsExtensions --module esnext --moduleResolution bundler \
  --target esnext --lib esnext --typeRoots "$T/package/node_modules/@types" --types node "$HERE/expect-list.ts" "$HERE/observe.ts" "$HERE/strip.ts" "$HERE/topology.ts" || fail "the scenario's own programs do not type-check"

# A new directory of the given package type with the package installed from the tarball alone.
install() {
  mkdir "$1"
  printf '{ "name": "consumer", "private": true, "type": "%s" }\n' "$2" > "$1/package.json"
  (cd "$1" && pnpm add --offline --ignore-scripts --store-dir "$T/store" "$TARBALL" > /dev/null) || fail "the tarball does not install offline in $1"
  cp "$HERE/billing.interface.json" "$HERE/audit.interface.json" "$1/"
}
RPC="pnpm exec caravan-rpc"
# Files of this directory as JavaScript: strip js|mjs <output directory> <file.ts>...
strip() { (cd "$HERE" && node --disable-warning=ExperimentalWarning strip.ts "$@"); }

# 2. TypeScript.
TS=$T/typescript
install "$TS" module
cp "$HERE"/orders/* "$HERE/calls.ts" "$TS/"
cd "$TS"
$RPC check billing.interface.json audit.interface.json > "$T/out"
grep -q '^Billing@2\.0\.0 sha256:[0-9a-f]\{64\} billing\.interface\.json$' "$T/out" || fail "caravan-rpc check: $(cat "$T/out")"
$RPC format billing.interface.json | cmp - billing.interface.json || fail "caravan-rpc format changes an accepted description"
$RPC generate billing.interface.json
$RPC generate --caller audit.interface.json
$RPC generate --check billing.interface.json
$RPC generate --caller --check audit.interface.json
"$TSC" -p tsconfig.json || fail "the TypeScript application does not compile"
node dist/calls.js | grep -qx 'calls: ok' || fail "the compiled TypeScript does not call Billing in process and over the wire"
node "$HERE/topology.ts" same-build TypeScript "$TS" dist/main.js
echo "OK: TypeScript: the installed command generates, the application compiles strictly, and its emitted code runs"

# 3. JavaScript, with no compiler until the declarations are checked.
JS=$T/javascript
install "$JS" module
cd "$JS"
$RPC generate --js billing.interface.json
$RPC generate --js --caller audit.interface.json
$RPC generate --js --check billing.interface.json
test ! -e billing.caravan.ts || fail "--js wrote a TypeScript module"
strip js "$JS" calls.ts orders/main.ts orders/orders.ts orders/billing.ts
node calls.js | grep -qx 'calls: ok' || fail "the JavaScript does not call Billing in process and over the wire"
node "$HERE/topology.ts" same-build JavaScript "$JS" main.js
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
rm load.cjs
echo "OK: JavaScript: the application runs with no compiler, the .d.ts type-checks, and require loads the module"

# 4. JavaScript in a CommonJS package: .mjs and .d.mts. The entry, main.js, loads everything with
# require and provides Billing; the modules it loads use import, and one of them builds the client.
# Both must reach the one copy of the package for the application to work.
CJ=$T/commonjs
install "$CJ" commonjs
cd "$CJ"
$RPC generate --mjs billing.interface.json
$RPC generate --mjs --caller audit.interface.json
$RPC generate --mjs --check billing.interface.json
$RPC generate --mjs --caller --check audit.interface.json
test ! -e billing.caravan.js || fail "--mjs wrote a .js module"
strip mjs "$CJ" calls.ts orders/orders.ts orders/billing.ts
cat > start.mjs <<'JS'
import { client } from "caravan-rpc";
import { Billing } from "./billing.caravan.mjs";
import { startOrders } from "./orders.mjs";

export const start = () => startOrders(client(Billing));
JS
cat > main.js <<'JS'
const { provide, run } = require("caravan-rpc");
const { Billing } = require("./billing.caravan.mjs");
const { billing } = require("./billing.mjs");
const { start } = require("./start.mjs");

provide(Billing, billing);
run(start);
JS
node calls.mjs | grep -qx 'calls: ok' || fail "the .mjs modules do not call Billing in process and over the wire"
node "$HERE/topology.ts" same-build CommonJS "$CJ" main.js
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
rm -r dist check.cts tsconfig.json
echo "OK: CommonJS package: require loads the .mjs modules and the package, and a strict NodeNext .cts file compiles against the .d.mts and runs"

# The wagon list of a directory: list <directory> [<expected row>]...
list() {
  dir=$1
  shift
  # An exclusion that names nothing is allowed, so one set does for a project and for a directory of two.
  (cd "$dir" && "$CARAVAN" wagons --json --exclude node_modules --exclude dist \
    --exclude caller/node_modules --exclude caller/dist --exclude billing/node_modules .) > "$T/list" || fail "caravan wagons in $dir exits with $?"
  node "$HERE/expect-list.ts" "$@" < "$T/list"
}

# 5. Two projects, no role: a TypeScript caller with a JavaScript project that serves Billing in code,
# then with a CommonJS one that mounts it in a server of its own.
TWO=$T/two
mkdir "$TWO"
install "$TWO/caller" module
(cd "$TWO/caller" && $RPC generate --caller billing.interface.json)
cp "$HERE/orders/caller.ts" "$HERE/orders/orders.ts" "$HERE/orders/node.d.ts" "$HERE/orders/tsconfig.json" "$TWO/caller/"
"$TSC" -p "$TWO/caller/tsconfig.json" || fail "the application that only calls does not compile"
install "$TWO/billing" module
(cd "$TWO/billing" && $RPC generate --js billing.interface.json)
strip js "$TWO/billing" orders/serve.ts orders/billing.ts
MOUNT=$T/mounted
install "$MOUNT" commonjs
(cd "$MOUNT" && $RPC generate --mjs billing.interface.json)
strip mjs "$MOUNT" orders/mount.ts orders/billing.ts
# The entry of a CommonJS package loads what it uses with require.
sed -E 's/^import (\{.*\}) from (".*");$/const \1 = require(\2);/' "$MOUNT/mount.mjs" > "$MOUNT/mount.js"
rm "$MOUNT/mount.mjs"
node "$HERE/topology.ts" separate-roots "TypeScript caller, JavaScript serve([Billing])" "$TWO/caller" dist/caller.js "$TWO/billing" serve.js
node "$HERE/topology.ts" separate-roots "TypeScript caller, CommonJS mount([Billing])" "$TWO/caller" dist/caller.js "$MOUNT" mount.js /about
if [ -n "$GO_SDK_OUT" ]; then
  (cd "$GO_SDK_OUT" && sha256sum -c manifest.sha256)
  node "$HERE/topology.ts" same-build "Go" "$GO_SDK_OUT" bin/orders
  node "$HERE/topology.ts" separate-roots "Go caller, JavaScript serve([Billing])" "$GO_SDK_OUT" bin/orders-caller "$TWO/billing" serve.js
  node "$HERE/topology.ts" separate-roots "Go caller, CommonJS mount([Billing])" "$GO_SDK_OUT" bin/orders-caller "$MOUNT" mount.js /about
  node "$HERE/topology.ts" separate-roots "TypeScript caller, Go Serve(Billing)" "$TWO/caller" dist/caller.js "$GO_SDK_OUT" bin/billing-serve
  node "$HERE/topology.ts" separate-roots "TypeScript caller, Go Mount(Billing)" "$TWO/caller" dist/caller.js "$GO_SDK_OUT" bin/billing-mount /about
  (cd "$GO_SDK_OUT" && sha256sum -c manifest.sha256)
fi
list "$TWO/caller"
list "$TWO/billing" Billing javascript billing.caravan.js billing.interface.json
list "$TWO" Billing javascript billing/billing.caravan.js billing/billing.interface.json
echo "OK: two projects with no role: the list holds the provider's project once, and the caller's not at all"

# 6. The wagon list of each form, and its bytes against the public Go packages.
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

# 7. What generate decides, listed. A refusal changes nothing (compared with a copy).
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
