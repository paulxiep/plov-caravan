#!/bin/sh
# The Rust SDK from an SDK user's position: the crate beside this script, copied
# into a temporary directory outside both of the repository's Cargo workspaces
# and built against the SDK as a path dependency. Each step edits the copy,
# builds, and prints one line per thing it proves; the script exits non-zero on
# the first thing that does not hold.
#
#   1. It builds, and both wagons answer over HTTP.
#   2. A difference between the code and a description fails the build, naming
#      the file, the place in the file and the Rust item.
#   3. A change to a description alone reruns the check or the generation; an
#      untouched crate is not rebuilt.
#   4. The first export, from a crate whose description does not exist yet.
#   5. Binaries built with CARAVAN_EXPORT set, run with it absent, neither
#      serve nor call.
#   6. After an export build, an ordinary build checks again.
#   7. The packaged crate carries its descriptions, and what fails when it
#      does not.
#   8. The registered metadata, and that a crate cannot build one.
#
# Usage: scenario.sh <repository root>
# Needs cargo, curl and python3 (for a free port and a listener), and network
# access to crates.io.
set -eu

ROOT=$(cd "$1" && pwd)
HERE=$ROOT/conformance/consumers/rust
SDK=$ROOT/rpc/rust/caravan-rpc
MACROS=$ROOT/rpc/rust/caravan-rpc-macros
T=$(mktemp -d)
C=$T/crate
# A fresh target directory, unless SCENARIO_TARGET_DIR names one to share with
# other builds, whose compiled dependencies are then reused. Each copy of the
# crate lives in a new directory, so no artifact of the crate itself is there
# before this run builds it.
TARGET=${SCENARIO_TARGET_DIR:-$T/target}
TD=$TARGET/debug
export CARGO_TARGET_DIR="$TARGET" CARGO_TERM_COLOR=never
unset CARAVAN_EXPORT
SERVER=
LISTENER=
trap 'for p in $SERVER $LISTENER; do kill "$p" 2> /dev/null || true; done' EXIT

START=$(date +%s)

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# A step's heading, with the seconds since the script began.
step() {
  echo "--- $* [at $(($(date +%s) - START))s]"
}

# Show a log and fail.
fail_with() { # <log> <message>
  cat "$1" >&2
  fail "$2"
}

# Make the dependency on the SDK in the manifest <file> absolute.
point_at_sdk() { # <file>
  sed -i "s#path = \"../../../rpc/rust/caravan-rpc\"#path = \"$SDK\"#" "$1"
  grep -qF "path = \"$SDK\"" "$1" || fail "the dependency on the SDK in $1 was not rewritten"
}

# A copy of the crate at <dir>, its dependency on the SDK made absolute.
copy_crate() { # <dir>
  cp -R "$HERE" "$1"
  point_at_sdk "$1/Cargo.toml"
}

# Run cargo in <dir> with its output in <log>, with the settings in $WITH
# added to its environment; cargo's status is returned.
WITH=
cargo_in() { # <dir> <log> <cargo arguments>...
  dir=$1
  log=$2
  shift 2
  set +e
  # shellcheck disable=SC2086 # $WITH is a list of NAME=value words
  (cd "$dir" && env $WITH cargo "$@") > "$log" 2>&1
  status=$?
  set -e
  return "$status"
}

passes() { # <dir> <log> <cargo arguments>...
  dir=$1
  log=$2
  shift 2
  cargo_in "$dir" "$log" "$@" || fail_with "$log" "cargo $* failed in $dir"
}

fails() { # <dir> <log> <cargo arguments>...
  dir=$1
  log=$2
  shift 2
  if cargo_in "$dir" "$log" "$@"; then
    fail_with "$log" "cargo $* passed in $dir; it must fail"
  fi
}

# The log holds <text> exactly, as a fixed string.
says() { # <log> <text>
  grep -qF -- "$2" "$1" || fail_with "$1" "the output does not contain: $2"
}

# The log does not hold <text>.
never_says() { # <log> <text>
  if grep -qF -- "$2" "$1"; then
    fail_with "$1" "the output contains: $2"
  fi
}

# Apply a sed expression to <file> and require that it changed the file.
edit() { # <file> <sed expression>
  cp "$1" "$T/before-edit"
  sed -i "$2" "$1"
  if cmp -s "$T/before-edit" "$1"; then
    fail "the edit $2 changed nothing in $1"
  fi
}

# Put back the committed <path> of the crate in the copy.
restore() { # <path in the crate>
  cp "$HERE/$1" "$C/$1"
}

free_port() {
  python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'
}

copy_crate "$C"

step "1. The crate builds from outside the workspace and both wagons answer over HTTP"
passes "$C" "$T/1-build.log" build --bins --examples
echo "OK: built the hand-written described wagon, the generated trait and client, and the binaries"
PORT=$(free_port)
env CARAVAN_RPC_ROLE=serve:Orchard,Tally PORT="$PORT" CARAVAN_RPC_AUTH=none "$TD/server" > "$T/1-server.log" 2>&1 &
SERVER=$!
n=0
until curl -fs -o "$T/1-health.out" "http://127.0.0.1:$PORT/_caravan/health"; do
  n=$((n + 1))
  test "$n" -lt 200 || fail_with "$T/1-server.log" "the server did not become healthy"
  kill -0 "$SERVER" || fail_with "$T/1-server.log" "the server exited"
  sleep 0.1
done
"$TD/caller" "http://127.0.0.1:$PORT" > "$T/1-caller.log" 2>&1 || fail_with "$T/1-caller.log" "the caller failed"
cat "$T/1-caller.log"
says "$T/1-caller.log" "orchard grow: ok n1>n2>n3"
says "$T/1-caller.log" "orchard grow 9: TooDeep 9 levels is too deep (max_depth 4)"
says "$T/1-caller.log" 'orchard roster: ok {"name":"core","lead":{"handle":"ada","teams":[{"name":"infra","lead":null}],"badge":{"level":2}}}'
says "$T/1-caller.log" "tally take (count left out): ok 2 left"
says "$T/1-caller.log" "tally stock: ok 3"
says "$T/1-caller.log" "tally take 5: Insufficient only 3 plums left (available 3 plums)"
echo "OK: Orchard answered a result, a declared error with details and a cycle of types; Tally applied the default the caller left out and answered a declared error with details"
kill "$SERVER"
wait "$SERVER" || true
SERVER=
for b in mount function; do
  env CARAVAN_RPC_AUTH=none "$TD/$b" > "$T/1-$b.log" 2>&1 || fail_with "$T/1-$b.log" "$b failed"
  says "$T/1-$b.log" "$b: built"
done
echo "OK: an ordinary build mounts and builds the function handler"

step "2. A difference between the code and a description fails the build and names the file, the entry and the Rust item"
# drift <file in the crate> <sed expression> <what the build must say> <what it proves>
drift() {
  edit "$C/$1" "$2"
  fails "$C" "$T/2-drift.log" build --lib
  says "$T/2-drift.log" "$3"
  restore "$1"
  passes "$C" "$T/2-restored.log" build --lib
  echo "OK: $4: fails saying \"$3\"; restored, it builds"
}
drift src/shapes.rs 's/pub handle: String,/pub handle: i64,/' \
  'orchard.interface.json: $defs.Member.handle is string, but `Member.handle` is integer' \
  "a field's type changed in the code, inside the cycle Team -> Member -> Team"
drift src/orchard.interface.json '/^    "Team": {$/,/^      "type": "object"$/s/"type": "string"/"type": "integer"/' \
  'orchard.interface.json: $defs.Team.name is integer, but `Team.name` is string' \
  "a field's type changed in the file, inside the same cycle"
drift src/shapes.rs 's/pub teams: Vec<super::Team>,/pub teams: Vec<Badge>,/' \
  'orchard.interface.json: $defs.Member.teams[] refers to $defs.Team, but field `teams[]` of `Member` is `Badge`, not `Team`, the Rust type $defs.Team is bound to' \
  "the back edge of the cycle points at a different type"
drift src/shapes.rs 's/pub level: i64,/pub level: String,/' \
  'orchard.interface.json: $defs.Badge.level is integer, but `Badge.level` is string' \
  "a type no signature names (Badge, reached only through Member)"
drift src/lib.rs 's/#\[default = 2\] depth/#[default = 3] depth/' \
  'orchard.interface.json: methods.grow.params.depth has the default 2 in the file, but parameter `depth` defaults to 3 in Rust (`3`)' \
  "a parameter's default changed in the code"
drift src/orchard.interface.json '/^    "Limit": {$/,/^      "type": "object"$/s/"type": "integer"/"type": "string"/' \
  'orchard.interface.json: $defs.Limit.max_depth is string, but `Limit.max_depth` is integer' \
  "a field of a declared error's details changed in the file"
drift src/shapes.rs 's/^    pub max_depth: i64,$/    #[serde(rename = "limit")]\n    pub max_depth: i64,/' \
  'orchard.interface.json: $defs.Limit.max_depth is described, but `Limit` has no field with that wire name' \
  "a field of a declared error's details renamed on the wire in the code"

step "3. A change to a description alone rebuilds; an untouched crate does not"
passes "$C" "$T/3-fresh.log" build -v --lib
says "$T/3-fresh.log" "Fresh caravan-consumer v0.1.0"
never_says "$T/3-fresh.log" "Compiling caravan-consumer"
echo "OK: with nothing changed, cargo reports the crate Fresh and does not compile it"
edit "$C/src/orchard.interface.json" 's/"default": 2,/"default": 5,/'
fails "$C" "$T/3-changed.log" build -v --lib
says "$T/3-changed.log" "Dirty caravan-consumer v0.1.0 ($C): the file \`src/orchard.interface.json\` has changed"
says "$T/3-changed.log" "Compiling caravan-consumer v0.1.0"
says "$T/3-changed.log" 'orchard.interface.json: methods.grow.params.depth has the default 5 in the file, but parameter `depth` defaults to 2 in Rust (`2`)'
echo "OK: only orchard.interface.json changed: the same cargo build compiles the crate again and the check fails"
restore src/orchard.interface.json
passes "$C" "$T/3-reverted.log" build --lib
echo "OK: its content reverted, the build passes"
edit "$C/src/tally.interface.json" 's/"version": "1.0.0"/"version": "1.1.0"/'
passes "$C" "$T/3-version.log" build -v --bin metadata
says "$T/3-version.log" "Dirty caravan-consumer v0.1.0 ($C): the file \`src/tally.interface.json\` has changed"
says "$T/3-version.log" "Compiling caravan-consumer v0.1.0"
"$TD/metadata" > "$T/3-metadata.log"
says "$T/3-metadata.log" "Tally local_only=false version=1.1.0"
echo "OK: only tally.interface.json's version changed: the generated wagon now registers Tally at 1.1.0"
edit "$C/src/tally.interface.json" '/^  "methods": \[$/a\
    {\
      "name": "peek",\
      "params": [],\
      "result": {\
        "type": "integer"\
      }\
    },'
fails "$C" "$T/3-method.log" build --lib
says "$T/3-method.log" "error[E0046]"
says "$T/3-method.log" 'missing: `peek`'
echo "OK: a method added to tally.interface.json appears in the generated trait: the provider no longer implements it (E0046, missing \`peek\`)"
restore src/tally.interface.json
passes "$C" "$T/3-tally-reverted.log" build --lib
echo "OK: tally.interface.json reverted, the build passes"
# The first method of the file, stock, deleted: every line from the one after
# `"methods": [` through the first `    },`.
edit "$C/src/tally.interface.json" '/^  "methods": \[$/,/^    },$/{/^  "methods": \[$/!d;}'
fails "$C" "$T/3-removed.log" build --lib
says "$T/3-removed.log" "error[E0407]"
says "$T/3-removed.log" 'method `stock` is not a member of trait `tally::Tally`'
says "$T/3-removed.log" "error[E0599]"
says "$T/3-removed.log" 'no method named `stock` found'
echo "OK: a method removed from tally.interface.json leaves the generated trait: the provider's stock is not a member (E0407) and the caller's call to it no longer compiles (E0599)"
restore src/tally.interface.json
passes "$C" "$T/3-removed-reverted.log" build --lib
echo "OK: tally.interface.json reverted, the build passes"

step "4. The first export, from a crate whose description does not exist yet"
F=$T/first
copy_crate "$F"
rm "$F/src/orchard.interface.json"
fails "$F" "$T/4-missing.log" build
says "$T/4-missing.log" "cannot read interface description orchard.interface.json ($F/src/orchard.interface.json)"
says "$T/4-missing.log" "to create it, add an example whose main calls caravan_rpc::export::<dyn Orchard>(std::env::args().nth(1).as_deref())"
COMMAND=$(sed -n 's/.*, and run `\([^`]*\)`$/\1/p' "$T/4-missing.log")
test "$COMMAND" = "CARAVAN_EXPORT=1 cargo run --example export -- 1.0.0" ||
  fail_with "$T/4-missing.log" "the build printed the command \"$COMMAND\""
echo "OK: the ordinary build fails, names the missing file and prints: $COMMAND"
if (cd "$F" && CARAVAN_EXPORT=1 cargo run --example export) > "$T/4-noversion.log" 2>&1; then
  fail_with "$T/4-noversion.log" "the export without a version passed"
fi
says "$T/4-noversion.log" "$F/src/orchard.interface.json does not exist yet: the first export needs a version; call caravan_rpc::export::<dyn Orchard>(Some(\"1.0.0\")) (or the version you want)"
test ! -e "$F/src/orchard.interface.json" || fail "the refused export wrote the file"
echo "OK: the export without a version refuses, says the first export needs a version, and writes nothing"
(cd "$F" && sh -c "$COMMAND") > "$T/4-export.log" 2>&1 || fail_with "$T/4-export.log" "the printed command failed"
says "$T/4-export.log" "wrote $F/src/orchard.interface.json"
cmp "$F/src/orchard.interface.json" "$HERE/src/orchard.interface.json" ||
  fail "the first export differs from the committed description"
echo "OK: the printed command wrote the file, byte for byte the committed description"
passes "$F" "$T/4-after.log" build
echo "OK: the next ordinary build passes"
(cd "$F" && CARAVAN_EXPORT=1 cargo run --example export) > "$T/4-keep.log" 2>&1 || fail_with "$T/4-keep.log" "the later export failed"
cmp "$F/src/orchard.interface.json" "$HERE/src/orchard.interface.json" || fail "a later export without a version changed the file"
(cd "$F" && CARAVAN_EXPORT=1 cargo run --example export -- 1.1.0) > "$T/4-new.log" 2>&1 || fail_with "$T/4-new.log" "the export at 1.1.0 failed"
sed 's/^  "version": "1.0.0"$/  "version": "1.1.0"/' "$HERE/src/orchard.interface.json" > "$T/orchard-1.1.0.json"
if cmp -s "$T/orchard-1.1.0.json" "$HERE/src/orchard.interface.json"; then
  fail "the expected 1.1.0 description could not be made: its version line did not change"
fi
cmp "$F/src/orchard.interface.json" "$T/orchard-1.1.0.json" || fail "the export at 1.1.0 wrote something else"
passes "$F" "$T/4-after-new.log" build
echo "OK: a later export without a version keeps 1.0.0; with 1.1.0 it writes 1.1.0 and changes nothing else; the ordinary build passes"

step "5. Binaries built with CARAVAN_EXPORT set, run with it absent, neither serve nor call"
WITH=CARAVAN_EXPORT=1
passes "$C" "$T/5-build.log" build --bins
WITH=
SERVE_LINE='caravan-rpc: cannot serve: this executable was built with CARAVAN_EXPORT set (wagon Orchard); such a build only writes the interface description; build again without CARAVAN_EXPORT'
PORT=$(free_port)
set +e
env -u CARAVAN_EXPORT CARAVAN_RPC_ROLE=serve:Orchard,Tally PORT="$PORT" CARAVAN_RPC_AUTH=none \
  timeout 60 "$TD/server" > "$T/5-server.out" 2> "$T/5-server.err"
status=$?
set -e
test "$status" -eq 1 || fail_with "$T/5-server.err" "the server exited $status, not 1"
printf '%s\n' "$SERVE_LINE" > "$T/5-serve-line"
cmp -s "$T/5-server.err" "$T/5-serve-line" || fail_with "$T/5-server.err" "the server's standard error is not exactly the one line"
test ! -s "$T/5-server.out" || fail_with "$T/5-server.out" "the server wrote to standard output"
never_says "$T/5-server.err" "refused:"
set +e
curl -s -o "$T/5-health.out" "http://127.0.0.1:$PORT/_caravan/health"
status=$?
set -e
test "$status" -eq 7 || fail "curl to the server's port ended $status, not 7 (could not connect)"
echo "OK: the server exits 1 (not 2) with exactly the one line, no refused: line, and nothing listens on its port"

# A listener that counts the connections it accepts, for 4 seconds after it
# prints its port.
python3 -c '
import socket, sys
s = socket.socket()
s.bind(("127.0.0.1", 0))
s.listen(16)
print(s.getsockname()[1], flush=True)
s.settimeout(4)
n = 0
try:
    while True:
        c, _ = s.accept()
        n += 1
        c.close()
except socket.timeout:
    pass
print(n, flush=True)
' > "$T/5-listener.out" &
LISTENER=$!
n=0
until test -s "$T/5-listener.out"; do
  n=$((n + 1))
  test "$n" -lt 100 || fail "the listener did not start"
  sleep 0.1
done
LPORT=$(sed -n 1p "$T/5-listener.out")
# One connection of our own, to show that the listener counts.
curl -s -o "$T/5-listener-check.out" "http://127.0.0.1:$LPORT/" || true
if env -u CARAVAN_EXPORT "$TD/caller" "http://127.0.0.1:$LPORT" > "$T/5-caller.log" 2>&1; then
  fail_with "$T/5-caller.log" "the caller built for export reported success"
fi
cat "$T/5-caller.log"
# call_line <wagon>: what a call of <wagon> returns, as the caller prints it.
call_line() {
  echo "contract 0 export-build: caravan-rpc: cannot call: this executable was built with CARAVAN_EXPORT set (wagon $1); such a build only writes the interface description; build again without CARAVAN_EXPORT"
}
says "$T/5-caller.log" "orchard grow: $(call_line Orchard)"
says "$T/5-caller.log" "orchard roster: $(call_line Orchard)"
says "$T/5-caller.log" "tally take (count left out): $(call_line Tally)"
says "$T/5-caller.log" "tally take 5: $(call_line Tally)"
wait "$LISTENER" || fail "the listener failed"
LISTENER=
test "$(sed -n 2p "$T/5-listener.out")" = 1 || fail "the listener accepted $(sed -n 2p "$T/5-listener.out") connections; only our own was expected"
echo "OK: every remote call returns RpcError::Contract, status 0, code export-build, naming the wagon called, and the listener received no connection from the caller"
for b in mount function; do
  env -u CARAVAN_EXPORT CARAVAN_RPC_AUTH=none "$TD/$b" > "$T/5-$b.log" 2>&1 || fail_with "$T/5-$b.log" "$b failed"
  says "$T/5-$b.log" "$b: export build, wagon Orchard"
  says "$T/5-$b.log" "$SERVE_LINE"
  echo "OK: $b: build() returns BuildError::ExportBuild naming the wagon Orchard, displayed as the one line"
done

step "6. After an export build, an ordinary build checks again"
edit "$C/src/orchard.interface.json" '/^    "Team": {$/,/^      "type": "object"$/s/"type": "string"/"type": "integer"/'
WITH=CARAVAN_EXPORT=1
passes "$C" "$T/6-export.log" build --lib
WITH=
echo "OK: with CARAVAN_EXPORT=1 the crate builds although its description no longer matches (no checks)"
fails "$C" "$T/6-ordinary.log" build -v --lib
says "$T/6-ordinary.log" "Dirty caravan-consumer v0.1.0 ($C): the environment variable CARAVAN_EXPORT changed"
says "$T/6-ordinary.log" "Compiling caravan-consumer v0.1.0"
says "$T/6-ordinary.log" 'orchard.interface.json: $defs.Team.name is integer, but `Team.name` is string'
echo "OK: with nothing touched since, the ordinary build compiles the crate again because CARAVAN_EXPORT changed, and fails on the difference"
restore src/orchard.interface.json
passes "$C" "$T/6-reverted.log" build --lib
echo "OK: reverted, the ordinary build passes"

step "7. Packaging"
# unpack_and_build <crate file> <dir> <log>: unpack the package into <dir> and
# build it as a dependency of a crate that patches crates.io's caravan-rpc to
# this repository's SDK; cargo's status is returned.
unpack_and_build() {
  mkdir "$2" "$2/wrapper" "$2/wrapper/src"
  tar -xzf "$1" -C "$2"
  cat > "$2/wrapper/Cargo.toml" << EOF
[package]
name = "consumer-wrapper"
version = "0.0.0"
edition = "2024"
publish = false

[workspace]

[dependencies]
caravan-consumer = { path = "$2/caravan-consumer-0.1.0" }
caravan-rpc = "0.1.1"

[patch.crates-io]
caravan-rpc = { path = "$SDK" }
caravan-rpc-macros = { path = "$MACROS" }
EOF
  cat > "$2/wrapper/src/main.rs" << 'EOF'
fn main() {
    caravan_consumer::provide_all();
    for name in ["Orchard", "Tally"] {
        let version = caravan_rpc::wagon_metadata(name).and_then(|m| m.version);
        println!("{name} {}", version.unwrap_or("none"));
    }
}
EOF
  cargo_in "$2/wrapper" "$3" run
}
PACKAGE=$TARGET/package/caravan-consumer-0.1.0.crate
# cargo package verifies a package by building it, unpacked, against the SDK
# from crates.io, which does not have this repository's SDK yet; a [patch]
# given as configuration makes that build use this repository's SDK instead.
cat > "$T/patch.toml" << EOF
[patch.crates-io]
caravan-rpc = { path = "$SDK" }
caravan-rpc-macros = { path = "$MACROS" }
EOF
passes "$C" "$T/7-package.log" package --allow-dirty --config "$T/patch.toml"
says "$T/7-package.log" "Verifying caravan-consumer v0.1.0"
tar -tzf "$PACKAGE" > "$T/7-list"
says "$T/7-list" "caravan-consumer-0.1.0/src/orchard.interface.json"
says "$T/7-list" "caravan-consumer-0.1.0/src/tally.interface.json"
echo "OK: cargo package lists both descriptions and its verification build of the packaged crate passes"
unpack_and_build "$PACKAGE" "$T/unpacked" "$T/7-unpacked.log" || fail_with "$T/7-unpacked.log" "the unpacked package does not build"
says "$T/7-unpacked.log" "Orchard 1.0.0"
says "$T/7-unpacked.log" "Tally 1.0.0"
echo "OK: unpacked and used as a dependency of another crate, it builds and registers Orchard and Tally at 1.0.0"
edit "$C/Cargo.toml" 's#^include = \["src/\*\*/\*.rs", "src/\*.interface.json", "examples/\*.rs"\]$#include = ["src/**/*.rs", "examples/*.rs"]#'
fails "$C" "$T/7-package-without.log" package --allow-dirty --config "$T/patch.toml"
says "$T/7-package-without.log" "Verifying caravan-consumer v0.1.0"
says "$T/7-package-without.log" "cannot read interface description orchard.interface.json ($TARGET/package/caravan-consumer-0.1.0/src/orchard.interface.json)"
says "$T/7-package-without.log" "cannot read interface description tally.interface.json ($TARGET/package/caravan-consumer-0.1.0/src/tally.interface.json)"
says "$T/7-package-without.log" "error: failed to verify package tarball"
echo "OK: with the descriptions left out of include, cargo package itself fails: its verification build names each missing file"
passes "$C" "$T/7-package-unverified.log" package --no-verify --allow-dirty
tar -tzf "$PACKAGE" > "$T/7-list-without"
never_says "$T/7-list-without" ".interface.json"
if unpack_and_build "$PACKAGE" "$T/unpacked-without" "$T/7-unpacked-without.log"; then
  fail_with "$T/7-unpacked-without.log" "the package without its descriptions built"
fi
says "$T/7-unpacked-without.log" "cannot read interface description orchard.interface.json ($T/unpacked-without/caravan-consumer-0.1.0/src/orchard.interface.json)"
echo "OK: with --no-verify the package is written without them, and fails only when a crate that depends on it builds"
restore Cargo.toml
point_at_sdk "$C/Cargo.toml"

step "8. WagonMetadata from a consuming crate"
passes "$C" "$T/8-build.log" build --bin metadata
"$TD/metadata" > "$T/8-metadata.log"
cat "$T/8-metadata.log"
printf '%s\n' \
  "Bell local_only=false version=none" \
  "Cache local_only=true version=none" \
  "Orchard local_only=false version=1.0.0" \
  "Tally local_only=false version=1.0.0" > "$T/8-expected"
cmp -s "$T/8-metadata.log" "$T/8-expected" || fail_with "$T/8-metadata.log" "the metadata is not as expected"
echo "OK: an ordinary, a local, a hand-described and a generated wagon register, with the described ones' version"
cat > "$C/examples/metadata_literal.rs" << 'EOF'
fn main() {
    let _ = caravan_rpc::WagonMetadata {
        interface_name: "Bell",
        local_only: false,
        version: None,
    };
}
EOF
fails "$C" "$T/8-literal.log" build --example metadata_literal
says "$T/8-literal.log" "error[E0639]"
echo "OK: a struct expression for WagonMetadata does not compile in the consuming crate (E0639)"
rm "$C/examples/metadata_literal.rs"

echo "OK: the SDK behaved as documented for a crate outside its workspace"
