#!/bin/sh
# Offline Go SDK consumer scenario: builds a disposable tagless bare Git
# repository from <git-history-dir> plus a snapshot commit of <workspace>,
# installs caravan-gen-go and requires github.com/paulxiep/caravan/rpc/go with
# GOPROXY=off, generates provider/caller/probe/platform bindings, and verifies
# runtime behavior, cross-platform Go file visibility, and compile-time caller
# safety.
#
# Usage: sh conformance/consumers/go-sdk/scenario.sh <workspace> <git-history-dir> [out-dir]
set -eu

TREE=$(cd "$1" && pwd)
HISTORY=$(cd "${2:-$TREE}" && pwd)
OUTDIR="${3:-}"
ROOT=github.com/paulxiep/caravan
WIRE_PIN="github.com/paulxiep/caravan/conformance/wire v0.0.0-20261218141838-379324c117f6"

T=$(mktemp -d)
trap 'chmod -R u+w "$T"; rm -rf "$T"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# 1. Disposable tagless bare Git repo from history + snapshot of workspace.
REPO=$T/caravan.git
git init -q --bare -b main "$REPO"
export GIT_ALLOW_PROTOCOL=file
git -c safe.directory="$HISTORY" -C "$HISTORY" bundle create "$T/history.bundle" HEAD
git --git-dir="$REPO" fetch -q --no-tags "$T/history.bundle" HEAD:refs/heads/main
snapshot() { git --git-dir="$REPO" --work-tree="$TREE" -c core.autocrlf=input -c core.safecrlf=false "$@"; }
snapshot add -A
snapshot -c user.name=scenario -c user.email=scenario@example.org commit -q --allow-empty -m snapshot
REV=$(git --git-dir="$REPO" rev-parse HEAD)
mkdir "$T/checkout"
git --git-dir="$REPO" archive "$REV" | tar -x -C "$T/checkout"

# 2. Strict offline environment.
export GOTOOLCHAIN=local GOWORK=off GOENV=off GOPROXY=off GOSUMDB=off GOFLAGS=
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0="url.file://$REPO.insteadOf"
export GIT_CONFIG_VALUE_0="https://$ROOT"
unset GONOPROXY || true

# 3. Negative control: without GOPRIVATE, both @REV and @latest fail with GOPROXY=off.
unset GOPRIVATE || true
for ver in "$REV" latest; do
  if GOMODCACHE=$T/mod-neg-$ver GOBIN=$T/bin-neg-$ver go install "$ROOT/rpc/go/cmd/caravan-gen-go@$ver" >"$T/neg.out" 2>&1; then
    fail "negative control: go install @$ver succeeded without GOPRIVATE"
  fi
  grep -q "module lookup disabled by GOPROXY=off" "$T/neg.out" || fail "negative control @$ver unexpected error: $(cat "$T/neg.out")"
done
echo "OK: negative control confirmed GOPROXY=off blocks lookup without GOPRIVATE"

# 4. Positive controls: install caravan-gen-go@REV and @latest in separate empty GOMODCACHEs.
export GOPRIVATE=$ROOT
for ver in "$REV" latest; do
  mkdir -p "$T/mod-$ver" "$T/bin-$ver"
  GOMODCACHE=$T/mod-$ver GOBIN=$T/bin-$ver go install "$ROOT/rpc/go/cmd/caravan-gen-go@$ver"
  test -x "$T/bin-$ver/caravan-gen-go" || fail "caravan-gen-go@$ver binary missing"
done
GEN="$T/bin-$REV/caravan-gen-go"
echo "OK: installed caravan-gen-go@$REV and @latest offline"

# 5. Prepare consumer module and go get rpc/go@REV with zero replace directives.
cp -R "$T/checkout/conformance/consumers/go-sdk/consumer" "$T/consumer"
mkdir -p "$T/consumer/orders" "$T/consumer/caller" "$T/consumer/platform" "$T/mod-consumer"
cp "$T/checkout/conformance/consumers/typescript/billing.interface.json" "$T/consumer/orders/billing.interface.json"
cp "$T/checkout/conformance/consumers/typescript/audit.interface.json" "$T/consumer/orders/audit.interface.json"
cp "$T/checkout/conformance/consumers/typescript/billing.interface.json" "$T/consumer/caller/billing.interface.json"

export GOMODCACHE=$T/mod-consumer
cd "$T/consumer"
go get "$ROOT/rpc/go@$REV"
if grep -n replace go.mod; then
  fail "consumer go.mod contains a replace directive"
fi
go list -m all | grep -qx "$WIRE_PIN" || fail "expected $WIRE_PIN in go list -m all; got: $(go list -m all)"

# 6. Generate orders (provider + caller), probe, and check idempotence (--check writes 0 bytes).
(cd "$T/consumer/orders" && "$GEN" --package orders billing.interface.json && "$GEN" --caller --package orders audit.interface.json)
(cd "$T/consumer/orders" && sha256sum *.caravan.go > "$T/orders.before")
(cd "$T/consumer/orders" && "$GEN" --check --package orders billing.interface.json && "$GEN" --check --caller --package orders audit.interface.json)
(cd "$T/consumer/orders" && sha256sum -c "$T/orders.before" >/dev/null)

(cd "$T/consumer/caller" && "$GEN" --caller --package caller billing.interface.json && "$GEN" --caller --check --package caller billing.interface.json)

(cd "$T/consumer/probe" && "$GEN" --package probe probe.interface.json && "$GEN" --check --package probe probe.interface.json)

# 7. Platform-sensitive stem generation and cross-platform GoFiles / IgnoredGoFiles checks.
BASE_IFACE="$T/checkout/conformance/consumers/typescript/audit.interface.json"
STEMS="billing_windows billing_linux provider_arm64 audit_linux_amd64 _windows _internal .hidden caravan nul"
i=0
for s in $STEMS; do
  i=$((i + 1))
  sed -e "s/\"name\": \"Audit\"/\"name\": \"Audit$i\"/" -e "s/\"name\": \"record\"/\"name\": \"record_$i\"/" "$BASE_IFACE" > "$T/consumer/platform/$s.interface.json"
  (cd "$T/consumer/platform" && "$GEN" --caller --package platform "$s.interface.json")
done
i=$((i + 1))
sed -e "s/\"name\": \"Audit\"/\"name\": \"Audit$i\"/" -e "s/\"name\": \"record\"/\"name\": \"record_$i\"/" "$BASE_IFACE" > "$T/consumer/platform/foo bar.interface.json"
(cd "$T/consumer/platform" && "$GEN" --caller --package platform "foo bar.interface.json")

check_platform_list() {
  goos=$1 goarch=$2
  GOOS=$goos GOARCH=$goarch go list -f '{{len .GoFiles}} {{len .IgnoredGoFiles}}' ./platform > "$T/plat.txt"
  read -r go_count ign_count < "$T/plat.txt"
  test "$go_count" -eq 10 || fail "$goos/$goarch: GoFiles=$go_count, want 10"
  test "$ign_count" -eq 0 || fail "$goos/$goarch: IgnoredGoFiles=$ign_count, want 0"
}
check_platform_list linux amd64
check_platform_list windows amd64
check_platform_list linux arm64

# Negative control: an unprefixed *_windows.caravan.go file lands in IgnoredGoFiles on linux/amd64.
printf 'package platform\n' > "$T/consumer/platform/billing_windows.caravan.go"
GOOS=linux GOARCH=amd64 go list -f '{{.IgnoredGoFiles}}' ./platform | grep -q "billing_windows.caravan.go" || fail "unprefixed billing_windows.caravan.go was not ignored on linux/amd64"
rm -f "$T/consumer/platform/billing_windows.caravan.go"
echo "OK: all 10 platform-sensitive stems visible across linux/amd64, windows/amd64, linux/arm64"

# 8. Dependency hygiene: contains conformance/wire, zero hcl/yaml/internal/wagons/internal/compiler,
# and cmd/orders-caller does not import example.org/gosdkconsumer/orders.
go list -deps ./cmd/orders-caller > "$T/caller-deps.txt"
if grep -qx "example.org/gosdkconsumer/orders" "$T/caller-deps.txt"; then
  fail "cmd/orders-caller unexpectedly depends on example.org/gosdkconsumer/orders"
fi
go list -deps ./... > "$T/deps.txt"
grep -qx "$ROOT/conformance/wire" "$T/deps.txt" || fail "consumer deps missing $ROOT/conformance/wire"
if grep -E '(hcl|yaml|internal/wagons|internal/compiler)' "$T/deps.txt"; then
  fail "consumer deps contain forbidden packages"
fi
echo "OK: dependency hygiene verified"

# 9. Vet, test, and build all four binaries once.
go vet ./...
go test -race -count=1 ./...
mkdir -p "$T/bin"
go build -o "$T/bin/orders" ./cmd/orders
go build -o "$T/bin/orders-caller" ./cmd/orders-caller
go build -o "$T/bin/billing-serve" ./cmd/billing-serve
go build -o "$T/bin/billing-mount" ./cmd/billing-mount
echo "OK: consumer go vet, go test -race, and four binary builds passed"

# 10. Compile-time negative controls: AuditCaller must fail in Provide, Serve (WithWagons), Mount, and NewHTTPHandler.
check_caller_refusal() {
  label=$1
  stmt=$2
  cat > "$T/consumer/neg_caller_serve_test.go" <<EOF
package consumer_test

import (
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"example.org/gosdkconsumer/orders"
)

func _() {
	$stmt
}
EOF
  if go test -c . >"$T/neg_build.out" 2>&1; then
    rm -f "$T/consumer/neg_caller_serve_test.go"
    fail "compile-time negative control ($label) unexpectedly compiled"
  fi
  grep -Eq "does not implement caravanrpc\.(Provider|Servable).*missing method" "$T/neg_build.out" || fail "unexpected compile error for $label: $(cat "$T/neg_build.out")"
  rm -f "$T/consumer/neg_caller_serve_test.go"
}
check_caller_refusal Provide '_ = caravanrpc.Provide[orders.Audit](orders.AuditCaller, nil)'
check_caller_refusal Serve '_ = caravanrpc.Serve(caravanrpc.WithWagons(orders.AuditCaller))'
check_caller_refusal Mount '_, _ = caravanrpc.Mount(orders.AuditCaller)'
check_caller_refusal NewHTTPHandler '_, _ = caravanrpc.NewHTTPHandler[orders.Audit](orders.AuditCaller, nil)'
echo "OK: compile-time negative controls rejected AuditCaller in Provide, Serve, Mount, and NewHTTPHandler"

# 11. Optional output directory for downstream topology and wagon scan verification.
if [ -n "$OUTDIR" ]; then
  rm -rf "$OUTDIR/bin" "$OUTDIR/orders" "$OUTDIR/caller" "$OUTDIR/stale" "$OUTDIR/manifest.sha256"
  mkdir -p "$OUTDIR/bin" "$OUTDIR/orders" "$OUTDIR/caller" "$OUTDIR/stale"
  cp "$T/bin/orders" "$T/bin/orders-caller" "$T/bin/billing-serve" "$T/bin/billing-mount" "$OUTDIR/bin/"
  cp "$T/consumer/orders/billing.interface.json" \
     "$T/consumer/orders/billing.caravan.go" \
     "$T/consumer/orders/audit.interface.json" \
     "$T/consumer/orders/audit.caravan.go" \
     "$T/consumer/orders/billing.go" \
     "$OUTDIR/orders/"
  cp "$T/consumer/caller/billing.interface.json" \
     "$T/consumer/caller/billing.caravan.go" \
     "$OUTDIR/caller/"
  cp -R "$T/consumer/orders/." "$OUTDIR/stale/"
  sed 's/"version": "2.0.0"/"version": "2.0.1"/' "$OUTDIR/stale/billing.interface.json" > "$OUTDIR/stale/billing.interface.json.tmp"
  mv "$OUTDIR/stale/billing.interface.json.tmp" "$OUTDIR/stale/billing.interface.json"
  (cd "$OUTDIR" && sha256sum bin/* orders/* caller/* stale/* > manifest.sha256)
  echo "OK: exported bin/, orders/, caller/, stale/, and manifest.sha256 to $OUTDIR"
fi
