# Caravan Go SDK

Go Wire 2 RPC SDK and code generator for [Caravan](https://github.com/paulxiep/caravan) committed interface descriptions (`.interface.json`).

## Status & requirements

* **Go 1.26 or later** (`go 1.26` in `go.mod`).
* **Release status:** The tagged `rpc/go/v0.0.1` module is a namespace reservation placeholder. Wire 2 and the start-up contract are implemented in `rpc/go/` in this repository (unreleased); install from a Git revision or pseudo-version until the next `rpc/go/v*` tag is published.

| Works | Not in the package yet |
|---|---|
| `caravan-gen-go`: deterministic provider (`Wagon`) and `--caller` (`Caller`) bindings from `.interface.json`, plus `--check` for CI | A cloud function adapter (`runtime: "function"`) |
| `Provide`, `Client`, `Run`, `Serve`, and `Mount`: full [start-up contract](../../wire/startup-v2.md) for process runtimes | Calling a `function` callee (`mode: "function"`), which returns `*ContractError` (`function-unsupported`) |
| `NewHTTPHandler` and `DialHTTP`: direct [Wire 2](../../wire/wire-v2.md) HTTP server and client helpers | |
| `NewRuntime`: isolated runtimes with independent settings snapshots, registries, and serving sets | |
| `caravan wagons`: lists Go provider bindings (`MarkWagon`) while omitting `--caller` bindings (`MarkCaller`) | |

## Install

```sh
# Install the code generator from a repository revision
go install github.com/paulxiep/caravan/rpc/go/cmd/caravan-gen-go@<rev>

# Add the SDK to your Go module
go get github.com/paulxiep/caravan/rpc/go@<rev>
```

```go
import caravanrpc "github.com/paulxiep/caravan/rpc/go"
```

The SDK lives at `rpc/go/` inside the Caravan monorepo and is versioned via Go's monorepo tag convention: `rpc/go/v<version>`.

## Code generation (`caravan-gen-go`)

Generate typed Go bindings from committed `.interface.json` descriptions:

```sh
# Generate each role in its own directory. --package sets the Go package name.
mkdir -p orders caller
cp billing.interface.json orders/
cp billing.interface.json caller/

# Provider + caller bindings (emits BillingWagon, Billing, BillingProvider)
caravan-gen-go --package orders orders/billing.interface.json

# Caller-only bindings (emits BillingCaller and Billing; no BillingProvider)
caravan-gen-go --caller --package caller caller/billing.interface.json

# Verify generated files are up to date without writing (for CI)
caravan-gen-go --check --package orders orders/billing.interface.json
caravan-gen-go --caller --check --package caller caller/billing.interface.json
```

| Flag | Meaning |
|---|---|
| `--package <pkg>` | Go package name for generated files. When omitted, derived from the description's directory name (refused if not a valid Go package identifier). |
| `--caller` | Emit caller-only bindings (`<Name>Caller`). Caller descriptors cannot be passed to `Provide`, `Serve`, `Mount`, or `NewHTTPHandler` — enforced at compile time. |
| `--check` | Verify that every generated output exists with the exact bytes `caravan-gen-go` would write; writes nothing and exits non-zero on drift. |

### Portable filenames, overwrites, and line endings

* **Portable output filenames:** Every generated file is written beside its `.interface.json` as `<stem>.caravan.go`. When `<stem>` would be ignored by `go build` or rejected on Windows — for example stems starting with `_` or `.`, containing spaces, matching a Windows reserved device name (`nul`, `con`, ...), or ending in a Go `GOOS`/`GOARCH` suffix (`billing_windows`, `provider_arm64`, `audit_linux_amd64`) — `caravan-gen-go` sanitizes and prefixes the filename so every platform compiles the file unconditionally.
* **Overwrite refusals:** `caravan-gen-go` pre-flights every input before writing anything. It refuses symlinks, non-regular files, inputs or outputs over `4 MiB` (matching the wagon scanner limit), hand-written files without the `caravan-gen-go` provenance header, files generated for the opposite role (`--caller` vs provider), and package-level symbol collisions across inputs in the same batch. Separate invocations targeting the same directory do not inspect sibling `.go` files, so place descriptions with overlapping method, type, or error names in separate Go packages.
* **Git on Windows:** Keep `.interface.json` and generated `*.caravan.go` files in LF form so `--check` and `caravan wagons` see identical bytes across platforms:

```text
*.interface.json text eol=lf
*.caravan.go text eol=lf
.gitattributes text eol=lf
```

## Generated types, errors, and traces

For an interface `Billing` (see [`conformance/consumers/typescript/billing.interface.json`](../../conformance/consumers/typescript/billing.interface.json)), `caravan-gen-go` emits:

| Symbol | Purpose |
|---|---|
| `Billing` | Client interface: `Charge(ctx context.Context, args ChargeArgs) (Receipt, error)`, `Refund(ctx context.Context, args RefundArgs) error`. |
| `BillingProvider` | Provider interface (omitted under `--caller`): `Charge(ctx context.Context, in ChargeInput) (Receipt, error)`, `Refund(ctx context.Context, in RefundInput) error`. Defaults are already materialized on `ChargeInput`. |
| `BillingWagon` / `BillingCaller` | Typed descriptor value passed to `Provide`, `Client`, `Serve`, `Mount`, `DialHTTP`, or `NewHTTPHandler`. |
| Named types & enums | Structs (`Receipt`, `Decline`) and typed string enums with prefixed constants. |
| Declared errors | Exported error structs (`*CardDeclined`, `*NotFound`) matched with `errors.As`. |

* **Mechanical naming:** Wire `snake_case` names are converted mechanically to exported `PascalCase` (`customer_id` → `CustomerId`, `amount_cents` → `AmountCents`, `receipt_id` → `ReceiptId`). Wire JSON keeps the description's exact names.
* **Optional and nullable values:**
  * Nullable struct fields and return types use pointers (`*string`, `*[]byte`).
  * Defaulted non-nullable call parameters use `caravanrpc.Opt[T]`: leave unset to let the provider apply the schema default, or pass `caravanrpc.Some(v)` to send an explicit value (including `caravanrpc.Some("")` for an explicit empty string).
  * Defaulted nullable call parameters use `caravanrpc.OptNull[T]`: leave unset for the default, pass `caravanrpc.Null[T]()` to send JSON `null`, or pass `caravanrpc.Value(v)` to send a non-null value.
* **Error categories:**
  * Declared errors returned by a method decode to their generated pointer type (`*CardDeclined`, `*NotFound`) when listed on that method with matching details.
  * Undeclared HTTP `200` logical errors (or declared errors with mismatched details) decode to `*caravanrpc.RemoteError`.
  * HTTP `400`/`404`/`413` or client-side validation/unsupported-mode failures return `*caravanrpc.ContractError`.
  * HTTP `401` returns `*caravanrpc.AuthError`.
  * Network failures, deadlines, redirects, `5xx`, or malformed envelopes return `*caravanrpc.TransportError`.
* **W3C trace context:** Attach incoming headers with `ctx = caravanrpc.WithTraceContext(ctx, caravanrpc.TraceContext{Traceparent: ..., Tracestate: ...})` and read the active trace in a provider with `tc, ok := caravanrpc.TraceContextFrom(ctx)`. Both in-process calls and Wire 2 HTTP calls propagate the trace context identically.

## Run it whole, or split (`Orders → Billing 2.0.0`)

One binary handles every topology with zero source changes:

```go
// cmd/orders/main.go
if err := caravanrpc.Provide[orders.BillingProvider](orders.BillingWagon, orders.NewBilling()); err != nil {
	log.Fatal(err)
}

if err := caravanrpc.Run(func(ctx *caravanrpc.MainContext) error {
	ctx.WaitForMain()
	billing, err := caravanrpc.Client(orders.BillingWagon)
	if err != nil {
		return err
	}
	return serveOrdersHTTP(ctx, billing)
}); err != nil {
	log.Fatal(err)
}
```

* **One process (monolith):** no `CARAVAN_RPC_*` settings; `Client(orders.BillingWagon)` dispatches in-process with zero network I/O.
  ```sh
  PORT=8080 ./orders
  ```
* **Two processes from the same build:** start one instance serving `Billing` and one instance calling it over Wire 2 HTTP:
  ```sh
  CARAVAN_RPC_ROLE=serve:Billing PORT=9100 CARAVAN_RPC_SHARED_SECRET=change-me ./orders
  CARAVAN_RPC_PEER_BILLING=http://127.0.0.1:9100 PORT=8080 CARAVAN_RPC_SHARED_SECRET=change-me ./orders
  ```
* **Hybrid (`main+serve:`):** run `Orders` on `PORT` while also serving `Billing` on `CARAVAN_RPC_BIND_ADDR` (calls from `Orders` to `Billing` stay local while external callers hit `CARAVAN_RPC_BIND_ADDR`):
  ```sh
  CARAVAN_RPC_ROLE=main+serve:Billing CARAVAN_RPC_BIND_ADDR=127.0.0.1:9100 PORT=8080 CARAVAN_RPC_SHARED_SECRET=change-me ./orders
  ```
  Under `main+serve:`, `Run` passes a `*caravanrpc.MainContext` whose `Context` is cancelled on the first `SIGTERM`/`SIGINT`. Call `ctx.WaitForMain()` before blocking (or inside `ctx.OnCancel(...)`) so `Run` waits for `main` to finish graceful shutdown after the RPC listener drains.
* **Separate roots (`--caller`, `Serve`, `Mount`):**
  * A caller-only binary generates `billing.interface.json` with `--caller`, imports only the caller package, and calls `caravanrpc.Client(caller.BillingCaller)`. It holds no provider code.
  * A standalone provider binary calls `caravanrpc.Provide` + `caravanrpc.Serve(caravanrpc.WithWagons(orders.BillingWagon))` (no role required).
  * A provider sharing its own `net/http` server calls `mounted, err := caravanrpc.Mount(orders.BillingWagon)` and installs `mounted.Wrap(appMux)`. `Mounted` serves all `/_caravan/` paths, passes all other routes untouched to `appMux`, and exposes `Ready()`, `Draining()`, `SetReady`, `SetDraining`, `Drain`, and `Close()`.
* **Isolated runtimes:** `caravanrpc.NewRuntime(caravanrpc.WithSettings(...))` creates an isolated runtime with its own settings snapshot, descriptor registry, and serving ownership set (useful for tests and multi-tenant processes).

The [offline scenario](../../conformance/consumers/go-sdk/scenario.sh) installs the SDK and generates the missing bindings in a temporary copy of the [Orders and Billing example](../../conformance/consumers/go-sdk/consumer). It builds four binaries (`orders`, `orders-caller`, `billing-serve` and `billing-mount`). From the repository root with Docker running, use `docker compose -f compose.dev.yaml run --rm verify-go-sdk-offline` to build and test the example.

### What a split changes

| Aspect | In one process | Split over Wire 2 HTTP |
|---|---|---|
| Schema validation | Go types enforce structure; extra wire bounds (such as `±(2^53 - 1)` integers or non-finite floats) are not checked locally | Enforced on both sides: invalid arguments fail with `*ContractError` (`bad-argument`); invalid results fail with `500 internal` |
| Undeclared errors | Returned directly from the provider | Encoded as `500 internal` (logged on the server) and received by the caller as `*TransportError` |
| Declared errors | Returned directly from the provider | Reconstructed as a fresh `*CardDeclined` / `*NotFound` (or `*RemoteError` if unlisted on the method) |
| Transport & auth failures | None | `*TransportError` (connection refused, deadline, `5xx`) or `*AuthError` (`401`) |
| Size & time limits | Unbounded locally | `4 MiB` default request body limit (`CARAVAN_RPC_MAX_BODY_BYTES`); `30 s` default call deadline (`timeout_ms`) |
| Mutable slices / maps | Shared directly unless copied by the provider | Deep-copied across JSON serialization |

## Low-level HTTP helpers

For direct Wire 2 HTTP wiring without the start-up contract:

```go
// Provider side (fails closed to bearer auth by default; rejects --caller descriptors at compile time)
handler, err := caravanrpc.NewHTTPHandler[orders.BillingProvider](
	orders.BillingWagon,
	orders.NewBilling(),
	caravanrpc.WithAuthBearer(token),
)

// Caller side (accepts either BillingWagon or --caller BillingCaller)
client, err := caravanrpc.DialHTTP(
	orders.BillingWagon,
	"http://127.0.0.1:8080",
	caravanrpc.WithBearerToken(token),
)
```

## Listing wagons (`caravan wagons`)

Each generated Go file carries a package-level marker statement immediately after its imports (`_caravan.MarkWagon(...)` for providers, `_caravan.MarkCaller(...)` for `--caller`). Run `caravan wagons` to list all provider wagons in a repository, excluding vendored dependencies if present:

```sh
caravan wagons --json --exclude vendor .
```

> [!WARNING]
> Do not import or reference `github.com/paulxiep/caravan/rpc/go/generated` in hand-written `.go` files. That package is reserved exclusively for generated `*.caravan.go` files; any other file referencing it triggers a `wagons.marker-not-listed` warning from `caravan wagons`.

## License

Apache-2.0. See [LICENSE](../../LICENSE).
