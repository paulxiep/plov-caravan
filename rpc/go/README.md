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

## Calling and serving over HTTP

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
