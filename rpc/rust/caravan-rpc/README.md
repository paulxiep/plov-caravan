# caravan-rpc (Rust)

Runtime SDK for the [Caravan](https://github.com/paulxiep/caravan) application-definition compiler.

**Status: 0.1.1 (Wire 2).** Functional runtime with `#[wagon]` proc-macro, settings-driven dispatch (in process / HTTP / Lambda Function URL via SigV4), the [start-up contract](../../../wire/startup-v2.md) (`run`, `Serve`, mounting into axum, the function adapter, fail-closed tokens, refusals before any socket), and Caravan-shipped resource adapters (BlobStore, MessageQueue) for S3 / Redis / RabbitMQ / SQS.

## What is Caravan?

Caravan is an application-definition compiler. The same source code deploys across **packaging** (inproc / container / lambda) × **placement** (compose / Fargate / Lambda) × **composition** (oss-local / cloud-managed) axes by yaml-line changes alone — no source-code edits.

Read the [thesis](https://github.com/paulxiep/caravan/blob/main/docs/thesis.md) and the [PoC RPC SDK spec](https://github.com/paulxiep/caravan/blob/main/docs/poc_rpc_sdk.md).

## Install

```toml
[dependencies]
caravan-rpc = "0.1.1"
```

Optional feature gates (off by default for WASM-friendly builds):

```toml
caravan-rpc = { version = "0.1.1", features = ["client", "server"] }
# Resource-adapter extras (each pulls in its backend libs only when enabled):
# resources-aws    — boto-like S3BlobStore + SqsQueue via aws-sdk-rust
# resources-redis  — RedisStreamQueue via redis crate
# resources-rabbit — RabbitMQQueue via lapin
# resources-all    — convenience meta-feature
```

## Three-point structural contract

User code interacts with Caravan through three SDK entry points; everything else is compiler-managed:

```rust
use std::sync::Arc;
use caravan_rpc::{wagon, provide, client};

// 1. `#[wagon]` declares a trait as a Caravan seam — a synchronous
//    abstraction boundary that yaml can flip between inproc / HTTP /
//    Lambda dispatch per target.
#[wagon]
#[async_trait::async_trait]
pub trait Embedder: Send + Sync {
    async fn embed(&self, text: String) -> Result<Vec<f32>, EmbedError>;
}

// 2. `provide` registers a concrete impl at process startup.
struct FastEmbedImpl { /* ... */ }

#[async_trait::async_trait]
impl Embedder for FastEmbedImpl {
    async fn embed(&self, text: String) -> Result<Vec<f32>, EmbedError> { /* ... */ }
}

fn register(state: &mut AppState) {
    provide::<dyn Embedder>(Arc::new(FastEmbedImpl::new()));
}

// 3. `client` dispatches a call — inproc, HTTP, or Lambda per the
//    `CARAVAN_RPC_PEERS` env var the compiler emits per target.
async fn lookup(query: &str) {
    let embedder = client::<dyn Embedder>();
    let v = embedder.embed(query.into()).await;
}
```

## Start-up: settings, roles and serving

How a process reads its settings, what it serves, where it listens and when it refuses to start is the [start-up contract](../../../wire/startup-v2.md), shared by every Caravan SDK and checked by the shared vectors in [`conformance/vectors/startup.json`](../../../conformance/vectors/startup.json). The settings are read once, at the first `client()`, `run`, `Serve`, mount or function adapter build; a later change to the environment is not seen.

### Calling: `client::<dyn I>()`

A client for a `#[wagon]` trait finds its callee in this order:

1. this process serves `I` → the local implementation (a process never calls itself over the wire);
2. `CARAVAN_RPC_PEER_<I>` → HTTP at that base address (`<I>` in upper snake case: `LLMExtraction` → `LLM_EXTRACTION`);
3. the `CARAVAN_RPC_PEERS` entry for `I`;
4. otherwise → the local implementation.

`CARAVAN_RPC_PEERS` is a JSON map the compiler emits per deploy unit:

```json
{
  "Embedder":           {"mode": "http", "url": "http://embedder:8080", "timeout_ms": 60000},
  "Reranker":           {"mode": "inproc"},
  "Billing":            {"mode": "http", "urlSetting": "BILLING_URL", "tokenSetting": "BILLING_TOKEN"},
  "ValidateExtraction": {"mode": "function", "url": "https://...lambda-url.ap-southeast-1.on.aws/"}
}
```

- `inproc` → calls go straight to the provided impl in process.
- `http` → POSTs to `/_caravan/rpc/<iface>/<method>`. The bearer token is the first of: `ClientOptions::token`, `CARAVAN_RPC_TOKEN_<I>`, the entry's `tokenSetting`, `CARAVAN_RPC_SHARED_SECRET`.
- `function` (`lambda` and `function_url` are read as aliases) → a SigV4-signed POST to the Lambda Function URL.

The client picks its target each time a method is called, so a client saved before this process starts or stops serving `I` follows the change, and an in-process call goes to the provider registered when the call is made. `client()` needs no provider yet: a `provide` made after it is served, and an in-process call made while none is registered returns an error naming the missing provider. `try_client()` keeps its optional-seam meaning: `None` when a call made now would stay in process with no provider registered. An invalid table, or a `urlSetting`/`tokenSetting` naming an unset setting, is a refusal when the client is built: `client` and `try_client` panic with the refusal line, and `client_with` returns it as `ClientError::Refused`. Explicit arguments win over the settings for one client:

```rust
use caravan_rpc::{client_with, ClientOptions};

let embedder = client_with::<dyn Embedder>(
    ClientOptions::new().url("http://embedder:8080").token("t").timeout(Duration::from_secs(5)),
)?;
```

A trait method sends every argument. To leave an optional (`#[default = ...]`) argument off the wire, ask `client_with` for the trait's generated wire client, `<Trait>HttpClient`, and use its call builders. It runs the same caller checks; it calls a remote callee only (`ClientError::NotRemote` when the calls would stay in process):

```rust
#[wagon]
pub trait Search: Send + Sync {
    fn find(&self, query: String, #[default = 10] limit: i64) -> Result<Vec<String>, RpcError>;
}

let search = client_with::<SearchHttpClient>(ClientOptions::new().url("http://search:8080"))?;
let hits = search.find_call("rust".into()).send()?; // `limit` is not sent; the server's default applies
```

The wire client's transport is private to a generated module. The module that declares the trait, and its descendants, can call the client's hidden dispatch only to the bound interface, after its caller checks, for one of the trait's own methods (with an argument map the server validates), which the trait's methods already allow; they cannot reach the transport, name another interface or name an undeclared method, and code outside the declaring module and its descendants cannot call the dispatch at all.

A credential follows Caravan's grammar, checked when it is the one selected: the `CARAVAN_RPC_TOKEN_<I>`, `tokenSetting` target or `CARAVAN_RPC_SHARED_SECRET` the client would send, or an explicit `ClientOptions::token`, must consist only of the bytes `0x21` through `0x7E` (visible ASCII; wider than RFC 6750's `b64token`, so `!` and `#` are kept). One outside it, or not valid UTF-8 in the environment, refuses the client when it is built with `token-invalid`, naming only the setting, or `token` for the explicit argument. An empty setting is unset, and an explicit empty token still sends no `Authorization` header. A `tokenSetting` may name any setting whose name matches `[A-Za-z_][A-Za-z0-9_]*`, one called `explicit` included: the SDK tells it apart from the explicit argument by type.

A wagon that must never be split is declared `#[wagon(local)]`: settings that would make it remote, or a role that would serve it, are refused.

**Local-only traits are the exception to call-time selection.** A `#[wagon(local)]` trait may return borrowed values (`fn peek(&self) -> &str`), which no proxy can forward, so its client is the provider itself: the one registered when the client is built. Build it after `provide` (before, `client` panics and `client_with` returns `ClientError::NoProvider`), and build a new one to reach a provider that replaced it; a client saved before the replacement keeps the old provider. Every `#[wagon]` trait keeps the full call-time guarantee above.

### Serving: `run`, `Serve` and the roles

```rust
#[tokio::main]
async fn main() -> Result<(), AppError> {
    caravan_rpc::provide::<dyn Embedder>(Arc::new(FastEmbedImpl::new()));
    caravan_rpc::run(|| async {
        run_chat_server().await // the application
    })
    .await
}
```

`run(main)` does what `CARAVAN_RPC_ROLE` says:

| `CARAVAN_RPC_ROLE` | `run(main)` |
|---|---|
| unset | runs `main` and returns what it returns |
| `serve:A[,B]` | serves `A` (and `B`) on `PORT`, else `CARAVAN_RPC_BIND_ADDR`, else `0.0.0.0:8080`; never runs `main` |
| `main+serve:A[,B]` | serves on `CARAVAN_RPC_BIND_ADDR` beside `main`; drains, then exits `0` when `main` returns `Ok`, `1` when it returns an error or panics (while building its future or while it runs) |
| `peer-A` | an alias of `serve:A`, kept for hosts that already emit it |

`Serve::new().interface::<dyn A>().run().await` serves in code without a role (`.port(..)`, `.host(..)` and `.max_body_bytes(..)`, which must be positive, are explicit arguments that win over the settings). `Runner::new().before_ready(hook)` and `Serve::before_ready(hook)` run `hook` with the `ServingHandle` after the socket is bound and before the server reports ready.

Both drain on `SIGTERM`/`SIGINT`: health and new calls answer `503`, calls in flight complete, then the process exits `0`. A second stop signal exits at once with `128 + n`. In `main+serve`, the first signal also ends `main` (its future is dropped).

Serving is **fail-closed**: each served interface needs `CARAVAN_RPC_TOKEN_<I>` or `CARAVAN_RPC_SHARED_SECRET`, unless `CARAVAN_RPC_AUTH=none` is set explicitly; the one selected must follow the credential grammar above (`token-invalid` otherwise, before binding). A shared secret that every served interface's own token shadows is not read at all. A misconfigured process opens no socket; it prints one line and exits `2`:

```
caravan-rpc: refused: token-missing: Embedder
```

`run_or_serve(main)` is kept for applications written before the start-up contract; it delegates to `run`. It keeps one older rule that `run` does not have: under the Lambda runtime (`AWS_LAMBDA_RUNTIME_API` set), a `serve:` or `peer-` role serves through the function adapter instead of binding TCP. Any other role, `main+serve:` included, takes `run`'s process path. **This Lambda detection lives only in `run_or_serve`:** `run` never chooses the function runtime from the environment, and a new application enters a function through `caravan_rpc::function::FunctionAdapter`.

### Mounting into an axum application

An axum application that owns its own port mounts the wire routes instead:

```rust
use caravan_rpc::mount::Mount;

let mounted = Mount::new().interface::<dyn Embedder>().build()?; // a refusal is returned, not an exit
let app = axum::Router::new()
    .route("/", get(home))   // the application's own route
    .fallback(not_found)     // and its own fallback
    .merge(mounted.routes()); // or .nest("/api", ...)
let handle = mounted.handle(); // handle.set_draining(true) when the application shuts down
```

`routes()` adds explicit routes for every `/_caravan/` path and no fallback, so the application's routes and fallback keep answering beside them. The application owns the port, its signals and its shutdown: the SDK installs no signal handler and reads no listen setting. While the mount (or any router holding its routes) is alive, this process's clients call the mounted interfaces locally. The routes answer `503` while the application's drain request is on; only the application clears it.

### Function URLs: `caravan_rpc::function`

```rust
caravan_rpc::provide::<dyn ValidateExtraction>(Arc::new(Validator));
caravan_rpc::function::FunctionAdapter::new()
    .interface::<dyn ValidateExtraction>()
    .run() // lambda_http::run; a refusal exits 2
    .await?;
```

A function never binds, so listen settings are neither read nor validated. Its default auth mode, `provider`, admits a request only when the Function URL event carries the platform's IAM caller identity (auth type `AWS_IAM`, `requestContext.authorizer.iam`); any other request gets the same `401` as a missing bearer token. `CARAVAN_RPC_AUTH=bearer` and `none` keep their meaning. Building a `FunctionAdapter` reads nothing; `build()` (or `run()`) is the cold start that reads the settings and runs the serving checks. The built `FunctionHandler` owns its interfaces while it is alive. `max_body_bytes(0)` panics: a body limit must be positive. Entering through this adapter is what makes the process a function: `run(main)` is a process entry whatever the environment says.

### Migrating credentials to the grammar

The credential grammar is an **intentional compatibility break** for some existing credentials, which now refuse at start-up in both SDKs: a Latin-1 token such as one containing `é` (the Python SDK used to send and accept it as the one byte `0xE9`; this SDK could not send it and never accepted it), and a token containing a space, such as `a, Bearer b` (the Python SDK accepted it as one `Authorization` field). Replace such a credential with a visible-ASCII one, for example its base64 or hex form, on the callers and the server together. See `wire/startup-v2.md` §7.4.

### Migrating from the unchecked entry points

Every server and client now goes through the start-up contract's checks; the entry points that went around them are removed:

| Removed | Use instead |
|---|---|
| the generated `build_<trait>_rpc_router(impl)` and `build_<trait>_router(impl)`, `RpcRouter::into_axum_router[_with_handle]`, `RpcRouter::with_auth_mode` / `with_max_body_bytes` / `with_version`, `server::serve_forever`, `server::ProviderSource`, `server::AuthMode`, `server::parse_max_body_bytes_from_env`, `server::DEFAULT_MAX_BODY_BYTES`, `HttpServerFactory::build_*_from_registry` | serve with `Serve`, `mount::Mount`, `function::FunctionAdapter` or `run` / `run_or_serve`; settings give the auth mode, tokens and body limit |
| `<Trait>HttpClient::new(url)`, `from_peer`, `with_token`, `with_optional_token`, `with_timeout`, `with_interface_header`; `HttpAdapterFactory::construct(peer)` / `construct_with`; the `dispatch` module | `client_with::<dyn Trait>(ClientOptions { url, token, timeout })`, or `client_with::<TraitHttpClient>(...)` for call builders |
| `peers::peer_for`, `peers::parse_from_env`, `peers::shared_secret`, the per-thread peer-table override (`__set_table_override_for_tests`) | the settings (`CARAVAN_RPC_PEER_<I>`, `CARAVAN_RPC_PEERS`), read once; `peers::parse` still parses a table's text |
| `__clear_registry_for_tests` | a fresh process per test that needs a clean registry or serving state (the settings are read once per process anyway); a later `provide` replaces a provider |

A served route always calls the provider registered for its interface when the call is made, so register providers with `provide` before serving begins (`no-provider` otherwise).

## Resource adapters

Caravan-shipped impls of common resource seams (gated by feature flags so users only pull in the backends they need):

```rust
use caravan_rpc::resources::{auto_register_resources, BlobStore};
use caravan_rpc::client;

fn main() -> anyhow::Result<()> {
    let fallback = std::fs::read_to_string("config/app.yaml")?;
    let cfg: serde_yaml::Value = serde_yaml::from_str(&fallback)?;
    caravan_rpc::resources::auto_register_resources(Some(&cfg))?;

    // Use the registered impl through the normal client() path.
    let blob = client::<dyn BlobStore>();
    blob.put("input.pdf", &bytes)?;
    Ok(())
}
```

Backend selection is driven by explicit Caravan-emitted markers:

- `CARAVAN_BLOB_BACKEND=s3` + `S3_BUCKET` set → `S3BlobStore` (real AWS or MinIO via `S3_ENDPOINT_URL`).
- `CARAVAN_BLOB_BACKEND=local-fs` → `LocalFsBlobStore` rooted at `LOCAL_FS_BLOB_PATH` (or yaml fallback `blob_storage.base_path`).
- Marker unset → consult `yaml_fallback`. Non-caravan local-dev path.

`CARAVAN_BLOB_BACKEND=s3` with no `S3_BUCKET` loud-fails at startup (catches the "user forgot to populate `.env.hybrid` from `tofu output`" footgun).

## Versions

- **Unreleased**: follows the [start-up contract](../../../wire/startup-v2.md): `run`, `Serve`, `mount::Mount`, `function::FunctionAdapter`, `client_with`; settings read once; fail-closed serving; `run_or_serve` delegates to `run`. **Breaking:** the entry points that bypassed the contract's checks are removed (see "Migrating from the unchecked entry points").
- **0.1.1**: peer-mode self-call guard; `CARAVAN_BLOB_BACKEND` explicit marker; `try_client::<T>()` skips the HTTP factory when serving as `peer-<T>`. SDK version bumped alongside Python 0.1.1 for matching wire-protocol semantics.
- **0.1.0**: first functional release. `#[wagon]` proc-macro, axum HTTP adapter, Lambda Function URL client + server (M7), resource adapters (M4-cloud), `run_or_serve` entry contract (M2 Path B).
- **0.0.x**: crates.io name reservation placeholders.

See [development_plan.md](https://github.com/paulxiep/caravan/blob/main/docs/development_plan.md) for the full milestone history.

## License

Apache-2.0. See [LICENSE](LICENSE).
