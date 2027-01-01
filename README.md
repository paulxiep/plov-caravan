# Caravan

[![RPC Wire Conformance](https://github.com/paulxiep/caravan/actions/workflows/rpc-conformance.yml/badge.svg)](https://github.com/paulxiep/caravan/actions/workflows/rpc-conformance.yml)
[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
[![PyPI: caravan-rpc](https://img.shields.io/pypi/v/caravan-rpc.svg)](https://pypi.org/project/caravan-rpc/)
[![crates.io: caravan-rpc](https://img.shields.io/crates/v/caravan-rpc.svg)](https://crates.io/crates/caravan-rpc)

**An application-definition compiler for reversible backend topology.**

A caravan is a group of services. Sometimes they travel together in one process; sometimes they split apart and head to separate destinations. Which shape they take is a YAML decision per target, and the source code does not change between formations.

Today, choosing between a monolith and microservices is a quarters-long architectural commitment: it locks in tooling, on-call structure, and deploy topology, and reversing the decision means rewriting code. Caravan makes that choice reversible—**monolith or microservices is a YAML decision, not a code change.**

An application is a graph of components connected through the `caravan-rpc` SDK at each inter-component **seam**. From one `caravan.yaml`, Caravan projects that graph onto any point in three orthogonal dimensions with application source code unchanged:

- **Packaging:** Which components share a process. Each seam dispatches per target as an in-process call (`inproc`), an isolated container peer (Docker Compose service or AWS Fargate task), or an AWS Lambda function (Function URL with SigV4).
- **Placement:** Where each deployable unit runs—local Docker Compose, cloud long-running containers, or cloud serverless functions.
- **Composition:** What each resource seam binds to—local OSS engines (Postgres, Redis, MinIO, RabbitMQ, OpenSearch) or cloud-managed services (RDS, ElastiCache, S3, SQS, OpenSearch). Local services and cloud resources can mix in the same target.

`caravan validate` checks a `caravan.yaml`, its compose file and its source tree, and `caravan spec --target=<name>` prints what one target gets. `compile`, `up` and `down`, which turn a target into Docker Compose overrides or Terraform/OpenTofu HCL and apply it, are not available in this build.

## Table of Contents

- [Why Caravan](#why-caravan)
- [Quickstart](#quickstart)
- [RPC Wire 2 & Conformance Kit](#rpc-wire-2--conformance-kit)
- [Repository Layout](#repository-layout)
- [Development & Verification](#development--verification)
- [Packages](#packages)
- [Reference Applications](#reference-applications)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [License](#license)

## Why Caravan

- **Debug in one process, deploy as many.** Collapse remote seams back into `inproc` for local development—set breakpoints end-to-end, step across boundaries, and run fast unit tests without mocks or multi-service log juggling. Flip one YAML line per target to redeploy the same code as separate services.
- **Reversible service boundaries.** Start as a single process, split a hot seam the day it earns independent scaling or isolation, and recombine if your assumptions change—without rewriting call sites or transport plumbing.
- **Check before you deploy.** `caravan validate` reads the definition, the compose file and the source tree and reports what is wrong with its file, line and column, including what Caravan does not support on a target. It only reads: nothing is built, written or started.
- **Orthogonal resource backends.** Built-in resource seams (`BlobStore`, `MessageQueue`) decouple application code from infrastructure choices—for example, flipping between Redis Streams and RabbitMQ locally or S3/SQS in AWS via YAML alone.

## Quickstart

### 1. Install the SDKs and CLI

> **Release status:** The published `0.1.1` packages on PyPI and crates.io still speak the earlier PoC **Wire 1** protocol. **Wire 2 is not yet released to package registries**—install from this repository (`path` or `git`) to use the Wire 2 SDKs shown below, or stay on `0.1.1` for Wire 1 compatibility.

```bash
# Python SDK (Python >= 3.12, Pydantic v2) — Wire 2 (unreleased, from source):
pip install ./rpc/python
# Or directly from GitHub:
pip install "caravan-rpc @ git+https://github.com/paulxiep/caravan.git#subdirectory=rpc/python"

# Published 0.1.1 release on PyPI (Wire 1):
pip install "caravan-rpc==0.1.1"
```

```toml
# Rust SDK (Cargo.toml) — Wire 2 (unreleased, from git/source):
[dependencies]
caravan-rpc = { git = "https://github.com/paulxiep/caravan", features = ["client", "server"] }

# Published 0.1.1 release on crates.io (Wire 1):
# caravan-rpc = { version = "0.1.1", features = ["client", "server"] }
```

```bash
# TypeScript and JavaScript SDK (Node >= 26) — Wire 2 (unreleased, from a checkout):
cd rpc/typescript
pnpm install --frozen-lockfile --ignore-scripts && pnpm run build && pnpm pack
cd /path/to/your/project
pnpm add /path/to/caravan-rpc-0.0.1.tgz
```

```bash
# Go SDK (Go >= 1.26) — Wire 2 (unreleased, from a Git revision):
go install github.com/paulxiep/caravan/rpc/go/cmd/caravan-gen-go@<rev>
go get github.com/paulxiep/caravan/rpc/go@<rev>
```

```bash
# JVM SDK for Java and Scala (Java >= 17), Wire 2 (unreleased, from a checkout): one Maven command puts the runtime and
# the generator into a file repository your build reads; the guide in rpc/jvm/README.md has the commands.
#   build.caravanserai:caravan-rpc:0.1.0   build.caravanserai:caravan-rpc-generator:0.1.0
```

```bash
# Caravan CLI (Go >= 1.26)
go install github.com/paulxiep/caravan/cmd/caravan@latest
# Or build from a local clone:
go build -o caravan ./cmd/caravan
```

### 2. Wrap a seam with the three-point SDK contract

User code interacts with Caravan through three primitives: **`wagon`** (declare the interface), **`provide`** (register the implementation), and **`client`** (invoke the seam). When `CARAVAN_RPC_PEERS` is unset, `client(...)` is inert and dispatches directly in-process with zero network overhead.

**Python (`@wagon`):**

```python
from pydantic import BaseModel
from caravan_rpc import wagon, provide, client

class ExtractionResult(BaseModel):
    vendor: str
    total: float

@wagon
class LLMExtraction:
    def extract(self, ocr_text: str, file_bytes: bytes) -> ExtractionResult: ...

class GeminiExtractor:
    def extract(self, ocr_text: str, file_bytes: bytes) -> ExtractionResult:
        return ExtractionResult(vendor="gemini", total=42.0)

provide(LLMExtraction, GeminiExtractor())

# Dispatches inproc, HTTP, or SigV4 Lambda per CARAVAN_RPC_PEERS
result = client(LLMExtraction).extract("Invoice #1042", b"%PDF-1.7...")
```

**Rust (`#[wagon]`):**

```rust
use std::sync::Arc;
use caravan_rpc::{wagon, provide, client, RpcError};

#[wagon]
pub trait Embedder: Send + Sync {
    fn embed(&self, text: &str) -> Result<Vec<f32>, RpcError>;
}

struct LocalEmbedder;
impl Embedder for LocalEmbedder {
    fn embed(&self, text: &str) -> Result<Vec<f32>, RpcError> {
        Ok(vec![text.len() as f32])
    }
}

fn setup() {
    provide::<dyn Embedder>(Arc::new(LocalEmbedder));
    let embedder = client::<dyn Embedder>();
    let _vec = embedder.embed("hello caravan");
}
```

**TypeScript and JavaScript (an interface description):** the interface is stated in `billing.interface.json`, and `caravan-rpc generate` writes the module the code imports (`--js` for plain JavaScript).

```ts
import { client, provide, run } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";

provide(Billing, {
  charge: ({ amountCents, currency }) => ({ amountCents, id: `${currency}-1` }),
  async refund() {},
});

await run(async () => {
  const receipt = await client(Billing).charge({ customerId: "c1", amountCents: 250 });
});
```

**Go (an interface description):** `caravan-gen-go --package orders billing.interface.json` generates typed Go bindings (`BillingWagon`, `Billing`, `BillingProvider`) from the same `.interface.json` description.

```go
import (
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"example.org/app/orders"
)

_ = caravanrpc.Provide[orders.BillingProvider](orders.BillingWagon, orders.NewBilling())
_ = caravanrpc.Run(func(ctx *caravanrpc.MainContext) error {
	billing, err := caravanrpc.Client(orders.BillingWagon)
	if err != nil {
		return err
	}
	_, err = billing.Charge(ctx, orders.ChargeArgs{CustomerId: "c1", AmountCents: 250})
	return err
})
```

**Java and Scala (an interface description):** the generator (`caravan.rpc.generator.Main generate billing.interface.json`) writes one file, `Billing.java`, from the same description. Java implements and calls it as below; Scala compiles the same file and converts `Future` at the edge.

```java
import caravan.rpc.CallContext;
import caravan.rpc.Caravan;

Caravan rpc = Caravan.create();
rpc.provide(Billing.WAGON, new LedgerBilling());   // implements Billing.Provider
rpc.run(context -> {
  Billing billing = rpc.client(Billing.WAGON);
  billing.charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250)).join();
  return null;
});
```

For Rust containers reusing the same binary image, wrap your entrypoint in `caravan_rpc::run(main)` so `CARAVAN_RPC_ROLE` decides whether the binary runs the application, serves an interface over HTTP, or both. `run` always uses the process runtime, even under AWS Lambda; a Lambda entrypoint uses `caravan_rpc::function::FunctionAdapter`. `run_or_serve`, kept for older code, delegates to `run` and keeps one older rule: when `AWS_LAMBDA_RUNTIME_API` is set, a `serve:` or `peer-<Interface>` role serves through the function adapter. All five SDKs follow the [start-up contract](wire/startup-v2.md) described below. See [`rpc/python/README.md`](rpc/python/README.md), [`rpc/rust/caravan-rpc/README.md`](rpc/rust/caravan-rpc/README.md), [`rpc/typescript/README.md`](rpc/typescript/README.md), [`rpc/go/README.md`](rpc/go/README.md), and [`rpc/jvm/README.md`](rpc/jvm/README.md) for full SDK guides.

In Python, `run(main)` does what `CARAVAN_RPC_ROLE` says: unset runs `main` in process, `serve:<Interface>` serves it, and `main+serve:<Interface>` serves it beside `main`; `peer-<Interface>` is kept as an alias of `serve:<Interface>`. `serve(...)` serves in code, `caravan_rpc.asgi.mount(app, ...)` adds the wire routes to an ASGI application, and `python -m caravan_rpc.serve` is a thin adapter over the same serving path. Serving is fail-closed: a process without a token for each served interface prints one `caravan-rpc: refused: ...` line and exits `2` before opening a socket. In Rust the same operations are `caravan_rpc::run(main)`, `Serve`, `mount::Mount` (explicit routes for a host axum router) and `function::FunctionAdapter`. In TypeScript and JavaScript they are `run(main)`, `serve([Billing])` and `mount([Billing])`; in Go they are `caravanrpc.Run(main)`, `caravanrpc.Serve(...)` and `caravanrpc.Mount(...)` (wrapping a `net/http` handler); on the JVM they are `rpc.run(main)`, `rpc.serve(...)` and `rpc.mount(Billing.WAGON)` (a handler for the JDK's `HttpServer`). See [`rpc/typescript/README.md`](rpc/typescript/README.md), [`rpc/go/README.md`](rpc/go/README.md) and [`rpc/jvm/README.md`](rpc/jvm/README.md). The settings, roles, binding, authentication and refusals are specified in the [start-up contract](wire/startup-v2.md).

### 3. Declare targets in `caravan.yaml` and check them

```yaml
caravan: "0.1"
name: my-app
default_target: dev-monolith

entries:
  processing:
    language: rust
    path: services/processing

seams:
  Embedder:
    provider: processing

targets:
  dev-monolith:
    runtime: docker-compose
    # a wagon that is not listed stays inproc

  dev-split:
    runtime: docker-compose
    seams: { Embedder: container }
```

The two targets differ in where the wagon runs, not in the application code. Each entry that runs as a container needs a service of the same name in the project's compose file:

```yaml
services:
  processing:
    build: { context: ., dockerfile: services/processing/Dockerfile }
```

The compose file is the one that the key `compose` of the definition names. Without that key it is looked for beside the definition, as `infra/docker-compose.yaml`, `docker-compose.yaml` or `compose.yaml`, each also with `.yml`.

```bash
caravan validate                        # Check every target, with the compose file and the source tree (also: caravan check)
caravan validate --target=dev-split     # Check one target
caravan spec --target=dev-split         # Print what the target gets, as JSON
caravan wagons --exclude target .       # List the wagons your Go, Java, Python, Rust, TypeScript and JavaScript source declares
```

`compile`, `up` and `down` are not available in this build. The keys that `spec` printed in earlier releases are gone, and its output may change until the next version.

A Go program runs the same check with `caravan.LoadDefinition` and `caravan.Validate`. The caller reads the files, and one call checks one target:

```go
text, err := os.ReadFile("caravan.yaml")
if err != nil {
	log.Fatal(err)
}
def, found := caravan.LoadDefinition(caravan.Document{Name: "caravan.yaml", Bytes: text})
if def == nil {
	log.Fatal(found.Text())
}
compose, err := os.ReadFile("compose.yaml")
if err != nil {
	log.Fatal(err)
}
found, err = caravan.Validate(context.Background(), caravan.Inputs{
	Definition: def,
	Target:     "dev-split",
	Compose:    &caravan.Document{Name: "compose.yaml", Bytes: compose},
	Source:     os.DirFS("."),
})
if err != nil {
	log.Fatal(err)
}
fmt.Print(found.Text())
```

Two complete projects to copy are in [`examples/`](examples): [`smallest`](examples/smallest/caravan.yaml), with one process, and [`db-and-queue`](examples/db-and-queue/caravan.yaml), with two processes, a Postgres database and a queue. Every key is in the [definition reference](docs/definition-reference.md).

## RPC Wire 2 & Conformance Kit

> **Unreleased in package registries:** Wire 2 is implemented in this repository (`wire/`, `conformance/`, `rpc/`) and is **not yet published** to any registry. Published `0.1.1` packages speak Wire 1; Wire 2 is not wire-compatible with Wire 1, so both sides of a split seam must use the same wire version.

Split seams in this repository speak **Caravan RPC Wire 2** (`build.caravanserai.rpc`, major version `2`), authoritatively specified in [`wire/wire-v2.md`](wire/wire-v2.md):

- **Endpoints & Envelopes:** `POST /_caravan/rpc/{Interface}/{method}` with named `{"args": {...}}` requests and `{"ok": true, "result": ...}` or `{"ok": false, "error": {"code", "message", "details"?}}` responses, plus unauthenticated `GET /_caravan/health`.
- **Canonical 8-Step Server Precedence:** Wire version (`400 unsupported-version`) → constant-time Bearer auth (`401 unauthenticated`, leaking zero interface names) → readiness/drain (`503 unavailable`) → interface/method lookup (`404`) → interface version header (`400 interface-mismatch`) → bounded `4 MiB` streaming body read (`413`) and envelope syntax (`400 bad-request`) → strict argument decoding (`400 bad-argument`) → panic-safe invocation (`200` or `500 internal`).
- **4-Category Error Model:** Typed `Remote` (HTTP `200`, `ok: false`), `Contract` (`400`/`404`/`413`), `Auth` (`401`), and `Transport` (`5xx`, timeout, network/malformed envelope) errors, with 30-second default client deadlines and zero automatic retries or redirects.
- **Start-up Contract:** [`wire/startup-v2.md`](wire/startup-v2.md) specifies the settings a process reads (once), its role, listen address, fail-closed per-interface tokens, caller lookup, drain on `SIGTERM`/`SIGINT`, and the start-up refusal codes (one stderr line, exit status `2`).
- **Cross-Language Value Fidelity & Tracing:** Safe integers within `±(2^53 - 1)`, finite IEEE-754 floats, strict RFC 4648 padded base64 for binary payloads at any nesting depth, closed structs with canonical `^[a-z][a-z0-9_]*$` field names, declared string enums, and automatic W3C `traceparent` / `tracestate` propagation across hops.

The [`conformance/`](conformance/) kit validates every SDK and external implementation without sharing runtime code:

- **`conformance/wire`**: Standalone, zero-dependency Go stdlib Wire 2 package.
- **`conformance/vectors/wire-v2.json`**: Declarative test suite covering health, 8-step precedence, value bounds, base64, optional defaults, structured errors, timeouts, fault injection, and 2-hop trace forwarding.
- **`conformance/vectors/startup.json`**: Shared start-up cases: setting-name casing, the language-neutral resolve matrix every SDK reads directly, process cases the runner's `--startup-cmd` mode runs against an SDK's start-up fixture, and pair cases its `--startup-provider-cmd` / `--startup-caller-cmd` mode runs with a provider process and a caller process ([driver protocol](conformance/startup-driver.md)).
- **`conformance/runner` & `conformance/peer`**: Go reference peer, fault injector, and CLI runner supporting `--self-test`, `--server-cmd`, `--client-cmd`, and live `--pair` runs. Every server the runner starts announces `listening` once it has bound its port ([server-command protocol](conformance/startup-driver.md#server-commands)).
- **25-Way Cross-SDK Matrix:** Verified in CI across all 25 directed client × server pairs of Go, the JVM, Python, Rust and TypeScript, in 65 runs that also cover an older and a newer caller, with 60 start-up cases over 3 callers and 5 providers ([`conformance/described-matrix.sh`](conformance/described-matrix.sh)), alongside an independent stdlib-only external driver proof (`conformance/testdata/independent_driver`).

## Repository Layout

| Path | Purpose |
|---|---|
| [`cmd/caravan`](cmd/caravan) | Go CLI (`validate` or `check`, `spec`, `wagons`) |
| [`definition`](definition), [`schema`](schema) | The definition format: its Go types, its JSON Schema and the table of setting names |
| [`internal/resolve`](internal/resolve) | The rules of a definition, and what each target gets |
| [`internal/compiler`](internal/compiler) | The earlier compiler: YAML lex, parse, normalize, and per-target resolution pipeline |
| [`internal/compiler/emit`](internal/compiler/emit) | Docker Compose override, Terraform/OpenTofu HCL, IAM, and manifest-patch emitters |
| [`wire/wire-v2.md`](wire/wire-v2.md) | Authoritative Caravan RPC Wire 2 specification and driver protocol |
| [`wire/startup-v2.md`](wire/startup-v2.md) | Start-up contract: settings, roles, binding, authentication modes, lifecycle and refusal codes |
| [`conformance/wire`](conformance/wire) | Standalone zero-dependency Go Wire 2 codec, server, and client package |
| [`conformance/`](conformance) | Reference peer, declarative `vectors/wire-v2.json`, runner, independent driver, Go, JVM, Python, Rust and TypeScript drivers, and the projects of an SDK user (`consumers/`) |
| [`rpc/go`](rpc/go) | Go `caravan-rpc` SDK and `caravan-gen-go` generator (`Provide`, `Client`, `Run`, `Serve`, `Mount`, `NewHTTPHandler`, `DialHTTP`) |
| [`rpc/jvm`](rpc/jvm) | JVM SDK for Java and Scala, Java 17 and later: `caravan-rpc` (the runtime, with no dependency) and `caravan-rpc-generator` (one Java file from an interface description); calls wagons in process or over the wire, and serves them (`run`, `serve`, `mount`) |
| [`rpc/python`](rpc/python) | Python `caravan-rpc` SDK (`@wagon`, `provide`, `client`, HTTP & AWS Lambda handlers, resource adapters) |
| [`rpc/rust`](rpc/rust) | Rust `caravan-rpc` + `caravan-rpc-macros` workspace (`#[wagon]` proc-macro, Axum/Lambda server, sync/async clients, `trybuild` tests, WASM-safe `--no-default-features`) |
| [`rpc/typescript`](rpc/typescript) | TypeScript and JavaScript SDK for Node: checks interface descriptions, generates modules from them, calls wagons in process or over the wire, and serves them (`run`, `serve`, `mount`) |
| `rpc/{dotnet,elixir,ruby}` | Reserved SDK package namespaces (`0.0.1` placeholders) |
| [`docs/`](docs) | Architecture, thesis, IR, HCL walkthrough, and cloud/language mapping references |

## Development & Verification

The full verification suite runs inside a pinned Linux container (`Dockerfile.dev` + `compose.dev.yaml`) containing Go, Python 3.12, Rust, Node 26 (with pnpm), and JDK 27 and 17 (with Maven and sbt), with the host checkout mounted read-only:

```bash
# Run the complete verification gate (Go wire + conformance + Python + Rust + TypeScript + JVM + the SDK pairings + start-up pair cases + compiler tests)
docker compose -f compose.dev.yaml run --build --rm verify

# If it fails: print the logs of the services, before the clean-up removes them (the command above prints only the
# output of `verify`, and not why a service that it waits for failed)
docker compose -f compose.dev.yaml logs --no-color --timestamps

# Run the JVM SDK as process 1 of a container with no capability, and read the exit status of every stop signal
# (it uses the volume the verification filled, so it runs before the clean-up; it only drives the docker CLI)
sh conformance/jvm-process-one.sh caravan-dev

# Clean up containers, named volumes, and locally built verification images
docker compose -f compose.dev.yaml down -v --rmi local

# Assert that nothing of the project remains
sh conformance/assert-teardown.sh caravan-dev verify jvm-process-one
```

These are the exact same commands executed by GitHub Actions in [`.github/workflows/rpc-conformance.yml`](.github/workflows/rpc-conformance.yml). The JVM check runs on the host because nothing in Compose can read the exit status of another service's process 1 (a service sees only whether another succeeded) and no service has the Docker socket. It needs a POSIX shell and the `docker` CLI (Git Bash on Windows works).

Use a full Git checkout for verification. The Go tests run the compiler and wagon list against the current `conformance/wire` sources. The install test builds the current CLI and an external consumer with the dependencies declared in `go.mod`. Go reads the declared wire revision from local Git history. Editing wire by itself requires no change to the root dependency.

To run individual component suites directly on your host:

```bash
# Compiler & Go conformance modules
go test ./internal/...
go -C conformance/wire test -race ./...
go -C conformance test -race ./...

# Python SDK
ruff check rpc/python conformance/drivers/python
pytest -v rpc/python/tests

# Rust SDK (all feature combinations + trybuild compile-pass/fail tests)
cargo check --manifest-path rpc/rust/Cargo.toml -p caravan-rpc --no-default-features
cargo test --manifest-path rpc/rust/Cargo.toml --workspace
```

## Packages

| Registry | Package | Published | Published Wire | Repository Status |
|---|---|---|---|---|
| PyPI | [`caravan-rpc`](https://pypi.org/project/caravan-rpc/) | `0.1.1` | Wire 1 | Wire 2 implemented in [`rpc/python`](rpc/python/README.md) (unreleased) |
| crates.io | [`caravan-rpc`](https://crates.io/crates/caravan-rpc) | `0.1.1` | Wire 1 | Wire 2 implemented in [`rpc/rust/caravan-rpc`](rpc/rust/caravan-rpc/README.md) (unreleased) |
| crates.io | [`caravan-rpc-macros`](https://crates.io/crates/caravan-rpc-macros) | `0.1.1` | Wire 1 | Wire 2 proc-macro companion crate in `rpc/rust` (unreleased) |
| npm | `caravan-rpc` | `0.0.1` | — | Wire 2 implemented in [`rpc/typescript`](rpc/typescript/README.md) (unreleased); `0.0.1` is a placeholder |
| Go | `github.com/paulxiep/caravan/rpc/go` | `v0.0.1` | — | Wire 2 implemented in [`rpc/go`](rpc/go/README.md) (unreleased); `v0.0.1` is a placeholder |
| Maven Central | `build.caravanserai:caravan-rpc`, `build.caravanserai:caravan-rpc-generator` | none | — | Wire 2 implemented in [`rpc/jvm`](rpc/jvm/README.md) (unreleased) |

Published `0.1.1` releases remain on Wire 1 until the next versioned release is tagged and published; until then, use a source or git dependency to run Wire 2.

## Reference Applications

Caravan's seam contract and multi-target emit/apply pipeline have been validated on two full applications across local Docker Compose and AWS (Fargate, Lambda Function URLs, RDS, S3, SQS):

- **[`code-rag`](https://github.com/paulxiep/code-rag)** (8-crate Rust workspace, 4 seams × 4 targets): produced 20/20 byte-identical query results between `dev-monolith` (all in-process) and `dev-split-light` (Embedder over HTTP), and deployed cleanly to AWS Fargate (`prod-monolith` and multi-task `staging-fargate` via Cloud Map).
- **[`invoice-parse`](https://github.com/paulxiep/invoice-parse)** (Python + Rust polyglot pipeline, 3–4 seams × 4 targets): validated in-process vs. HTTP peer splits, one-line Redis Streams ↔ RabbitMQ queue composition flips, and mixed AWS deployments combining Fargate tasks, a SigV4-authenticated Lambda Function URL seam, and managed RDS/S3/SQS.

## Documentation

- **Authoritative Wire & SDK Docs:**
  - [Caravan RPC Wire 2 Specification](wire/wire-v2.md)
  - [Caravan RPC Start-up Contract](wire/startup-v2.md)
  - [Python SDK Guide](rpc/python/README.md)
  - [Rust SDK Guide](rpc/rust/caravan-rpc/README.md)
  - [TypeScript SDK Guide](rpc/typescript/README.md)
  - [Go SDK Guide](rpc/go/README.md)
  - [JVM SDK Guide (Java and Scala)](rpc/jvm/README.md)
- **The definition format:**
  - [Definition reference](docs/definition-reference.md): every key of `caravan.yaml`, what each target supports, the settings a process receives, every diagnostic, and what became of the keys of the earlier format
  - [JSON Schema](schema/definition.json), which an editor can check a file with
- **Design & Scoping References:**
  - [Thesis](docs/thesis.md) · [Development Plan](docs/development_plan.md) · [IR Data Model](docs/ir.md)
  - [HCL Walkthrough](docs/hcl_walkthrough.md) · [Earlier YAML design (PoC)](docs/poc_yaml_spec.md) · [Resource Groups Mapping](docs/poc_groups_to_code.md) · [Historical PoC RPC Spec (Wire 1)](docs/poc_rpc_sdk.md)
  - Cloud catalogues: [AWS](docs/aws_service_groups.md) · [GCP](docs/gcp_service_groups.md) · [Azure](docs/azure_service_groups.md) · [Cross-Provider Mapping](docs/cloud_providers.md)
  - Language ecosystem mappings: [Python](docs/mapping_aws_to_python.md) · [Rust](docs/mapping_aws_to_rust.md) · [TypeScript](docs/mapping_aws_to_typescript.md) · [Go](docs/mapping_aws_to_go.md)

## Contributing

Contributions, bug reports, and design discussions are welcome. Please read [`CONTRIBUTING.md`](CONTRIBUTING.md) before opening a pull request.

Contributors are asked to sign our Contributor License Agreement ([`CLA-individual.md`](CLA-individual.md) for individuals or [`CLA-corporate.md`](CLA-corporate.md) for organizations) before changes can be merged.

## License

Caravan and its `caravan-rpc` SDK packages are licensed under the [Apache License 2.0](LICENSE).
