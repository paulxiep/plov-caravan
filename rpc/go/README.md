# Caravan Go SDK

Go Wire 2 RPC SDK and code generator for [Caravan](https://github.com/paulxiep/caravan) committed interface descriptions (`.interface.json`).

## Import path

```go
import caravanrpc "github.com/paulxiep/caravan/rpc/go"
```

The SDK lives at `rpc/go/` inside the Caravan monorepo and is versioned via Go's monorepo tag convention: `rpc/go/v<version>`.

## Code generation (`caravan-gen-go`)

Generate typed Go bindings from a committed `.interface.json` description:

```sh
# Provider + caller bindings (emits Wagon descriptor, client, and provider interface)
go run github.com/paulxiep/caravan/rpc/go/cmd/caravan-gen-go --package billing billing.interface.json

# Caller-only bindings (emits Caller descriptor and client interface only)
go run github.com/paulxiep/caravan/rpc/go/cmd/caravan-gen-go --caller --package billing billing.interface.json

# Verify generated files are up to date without writing
go run github.com/paulxiep/caravan/rpc/go/cmd/caravan-gen-go --check --package billing billing.interface.json
```

Generated files in the same directory share one Go package namespace. `caravan-gen-go` refuses package-level symbol collisions (such as two interfaces defining the same method name's `Args`/`Input` struct) across inputs in a single batch; separate invocations targeting the same directory do not inspect sibling `.go` files, so place descriptions with overlapping method, type, or error names in separate Go packages. Generated files are also bounded to 4 MiB (matching the wagon scanner limit).

## Calling and serving with the start-up contract

The Go SDK implements the Caravan RPC Start-up Contract (`wire/startup-v2.md`) for process runtimes:

```go
// Register an implementation for a generated Wagon descriptor.
if err := caravanrpc.Provide[billing.BillingProvider](billing.BillingWagon, myBillingImpl); err != nil {
	log.Fatal(err)
}

// Build a runtime client (dispatches locally or over Wire 2 HTTP per CARAVAN_RPC_PEER_* / CARAVAN_RPC_PEERS / active serving set).
client, err := caravanrpc.Client(billing.BillingWagon)
if err != nil {
	log.Fatal(err)
}

// Run the process role from CARAVAN_RPC_ROLE (none, serve:..., main+serve:..., peer-...).
if err := caravanrpc.Run(func(ctx *caravanrpc.MainContext) error {
	// Application main logic.
	return nil
}); err != nil {
	log.Fatal(err)
}
```

### Standalone serving and mounting

* **Standalone serving:** `caravanrpc.Serve(caravanrpc.WithWagons(billing.BillingWagon), caravanrpc.WithPort(0), caravanrpc.WithBeforeReady(...))` binds a Wire 2 HTTP listener, handles `SIGINT`/`SIGTERM` graceful draining (answering `503` while in-flight calls complete), and exits with status `2` on start-up refusals. Under `Run` with `main+serve:`, `main` receives a `*caravanrpc.MainContext`; opt into post-drain waiting deterministically before blocking via `ctx.WaitForMain()` or `ctx.OnCancel(func() { ...; ctx.WaitForMain() })`.
* **Mounting in an existing `net/http` server:** `mounted, err := caravanrpc.Mount(billing.BillingWagon)` returns a `*caravanrpc.Mounted` implementing `http.Handler`, with `Wrap(next)` to pass non-`/_caravan/` requests straight to your application handler, plus `Ready()`, `Draining()`, `SetReady`, `SetDraining`, `Drain`, and `Close()`.
* **Isolated runtimes:** `caravanrpc.NewRuntime(caravanrpc.WithSettings(...))` creates an isolated runtime with its own settings snapshot, descriptor registry, and serving ownership set (useful for tests and multi-tenant processes).

## Low-level HTTP helpers

For direct Wire 2 HTTP wiring without the start-up contract:

```go
// Provider side
handler, err := caravanrpc.NewHTTPHandler[billing.BillingProvider](
	billing.BillingWagon,
	myBillingImpl,
	caravanrpc.WithAuthBearer(token),
)

// Caller side (accepts either BillingWagon or --caller BillingCaller)
client, err := caravanrpc.DialHTTP(
	billing.BillingWagon,
	"http://127.0.0.1:8080",
	caravanrpc.WithBearerToken(token),
)
```

`NewHTTPHandler` fails closed to bearer authentication by default (`WithAuthBearer` or `WithAuthNone` configures Step 2 auth) and rejects `--caller`-only descriptors at compile time.

## License

Apache-2.0. See [LICENSE](../../LICENSE).
