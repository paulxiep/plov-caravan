# caravan-rpc (Python)

Runtime SDK for the [Caravan](https://github.com/paulxiep/caravan) application-definition compiler.

**Status: 0.1.1 (Wire 2).** Requires Python `>=3.12` and `pydantic>=2.11,<3`. Functional runtime with `@wagon`, `provide`, `client`, settings-driven dispatch (inproc / HTTP / Lambda Function URL via SigV4), the [start-up contract](../../wire/startup-v2.md) (`run`, `serve`, `mount`, fail-closed tokens, refusals before any socket), strict Wire 2 codec, and Caravan-shipped resource adapters (BlobStore, MessageQueue) for S3 / Redis / RabbitMQ / SQS.

## What is Caravan?

Caravan is an application-definition compiler. The same source code deploys across **packaging** (inproc / container / lambda) × **placement** (compose / Fargate / Lambda) × **composition** (oss-local / cloud-managed) axes by yaml-line changes alone — no source-code edits.

Read the [thesis](https://github.com/paulxiep/caravan/blob/main/docs/thesis.md) and the [PoC RPC SDK spec](https://github.com/paulxiep/caravan/blob/main/docs/poc_rpc_sdk.md).

## Install

```bash
pip install caravan-rpc>=0.1.1
```

Optional extras (each pulls in its backend client only when needed):

```bash
pip install "caravan-rpc[aws,redis,rabbit,lambda]>=0.1.1"
# aws    — boto3 for S3BlobStore + SqsQueue.
# redis  — redis-py for RedisStreamQueue.
# rabbit — pika for RabbitMQQueue.
# lambda — botocore SigV4 signer for Lambda Function URL client dispatch.
# all    — convenience meta-extra.
```

## Three-point structural contract

User code interacts with Caravan through three SDK entry points; everything else is compiler-managed:

```python
from caravan_rpc import wagon, provide, client

# 1. @wagon declares an interface as a Caravan seam — a synchronous
#    abstraction boundary that yaml can flip between inproc / HTTP /
#    Lambda dispatch per target.
@wagon
class LLMExtraction:
    def extract(self, ocr_text: str, file_bytes: bytes) -> InvoiceExtraction: ...

# 2. provide() registers a concrete impl at process startup.
class GeminiExtractor:
    def extract(self, ocr_text, file_bytes):
        ...

provide(LLMExtraction, GeminiExtractor())

# 3. client() dispatches a call — inproc, HTTP, or Lambda per the
#    `CARAVAN_RPC_PEERS` env var the compiler emits per target.
def run(pdf_bytes: bytes, ocr_text: str):
    extractor = client(LLMExtraction)
    return extractor.extract(ocr_text, pdf_bytes)
```

## Wire 2 codec and supported Python types

All remote calls (HTTP and Lambda Function URL) use the Wire 2 envelope (`{"args": {...}}` / `{"ok": true, "result": ...}` / `{"ok": false, "error": {...}}`) with header `X-Caravan-Rpc-Version: 2`. The declared `@wagon` parameter and return annotations determine the wire encoding recursively:

| Python type | Wire 2 JSON representation | Notes |
|---|---|---|
| `None` / `type(None)` | `null` | Required nullable parameters must be present; omitted optional parameters take the `@wagon` interface default. |
| `bool` | JSON boolean | Strict (`1`/`0` rejected). |
| `int` | JSON integer | Strict (`bool` and strings rejected); safe range `±(2^53 - 1)`. |
| `float` | Finite JSON number | `int` and `float` accepted (`bool` rejected); `NaN` and `±Infinity` rejected. |
| `str` | JSON string | Strict. |
| `bytes` | Canonical RFC 4648 padded base64 string | Decoded to `bytes` recursively at any nesting depth; non-canonical padding and URL-safe alphabets rejected. |
| `list[T]`, `tuple[...]`, `set[T]`, `frozenset[T]`, `collections.deque[T]`, `NamedTuple` | JSON array | Elements encoded and decoded recursively against their declared element/field types. |
| `dict[str, T]` | JSON object | String keys required; values encoded and decoded recursively. |
| `TypedDict` (stdlib and `typing_extensions`) | JSON object | Declared keys only (`Required`, `NotRequired`, `ReadOnly`, and `total` enforced). |
| `@dataclass` (stdlib and `pydantic.dataclasses.dataclass`) | JSON object | Closed Wire 2 struct supporting mutable, `frozen=True`, and `slots=True` dataclasses. Canonical wire field names must match `^[a-z][a-z0-9_]*$` (invalid keys such as `shortLabel` raise `ContractBindingError` at bind time; a valid alias such as `short_label` round-trips). Only declared wire-visible fields (`init=True`, not `Field(exclude=True)` / `Annotated[..., Field(exclude=True)]`) cross the wire in both directions; supplying undeclared, `init=False`, `InitVar`, or excluded keys fails with `400 bad-argument`, while omitting them runs native Python/Pydantic defaults, dependent factories, and initializers once. Required `InitVar`s and excluded fields without defaults raise `ContractBindingError` at bind time. |
| `pydantic.BaseModel` (including generics) | JSON object | Closed Wire 2 struct. Canonical wire field names must match `^[a-z][a-z0-9_]*$` (invalid keys raise `ContractBindingError` at bind time). Only declared non-excluded fields cross the wire in both directions: supplying `Field(exclude=True)` or undeclared keys fails with `400 bad-argument` even when `extra="allow"` is set locally, while omitting excluded fields runs native Pydantic default validation and dependent factories once. Field aliases (`Field(alias=...)`) use one canonical wire name symmetrically and map to the Python field name for custom initializers. For extensible data, declare an explicit map field such as `labels: dict[str, str]`. |
| `pydantic.RootModel[T]` | Wire 2 representation of `T` | Serializes and deserializes its root value directly (not wrapped in `{"root": ...}`). |
| `enum.Enum` / `StrEnum` / `IntEnum` | JSON string | String-valued enum members use their string value; non-string enums (such as `IntEnum`) use the declared member name. Non-string wire inputs (such as JSON integers) are rejected with `400 bad-argument`. |
| `Literal[...]` | Exact Wire 2 primitive | Exact type and value match (`True` does not match `1`). |
| `T \| None`, unions (`A \| B`) | Wire 2 representation of matched branch | Concrete branches are tried in declaration order against the original wire value; `Any` is the fallback. Independent of cache history, nesting, and transport. |
| `Annotated[T, ...]`, PEP 695 `type Alias = ...`, `NewType` | Wire 2 representation of `T` | Incoming wire type/bounds are checked and decoded to the declared Python type before application validators run. |
| `Any` / unannotated | Any finite JSON value | Non-finite floats rejected; nested `bytes`, models, dataclasses, and collections encode via Wire 2 rules. |

Application validation order:
1. Validate incoming Wire 2 type and bounds and decode into the declared Python representation (e.g., `bytes` validators receive decoded `bytes`, not base64 text; a `BeforeValidator(int)` cannot coerce JSON `"7"` into `7`).
2. Run Pydantic constraints and application validators (`BeforeValidator`, `WrapValidator`, `AfterValidator`, `@field_validator`, `@model_validator`). Exploring a union branch never reruns validators on already-accepted sibling fields.

## Start-up: settings, roles and serving

How a process reads its settings, what it serves, where it listens and when it refuses to start is the [start-up contract](../../wire/startup-v2.md), shared by every Caravan SDK and checked by the shared vectors in [`conformance/vectors/startup.json`](../../conformance/vectors/startup.json). The settings are read once, at the first `client()`, `run`, `serve`, mount or `make_lambda_handler(I)`; a later change to the environment is not seen.

### Calling: `client(I)`

A plain `client(I)` finds its callee in this order:

1. this process serves `I` → the local implementation (a process never calls itself over the wire);
2. `CARAVAN_RPC_PEER_<I>` → HTTP at that base address (`<I>` in upper snake case: `LLMExtraction` → `LLM_EXTRACTION`);
3. the `CARAVAN_RPC_PEERS` entry for `I`;
4. otherwise → the local implementation.

`CARAVAN_RPC_PEERS` is a JSON map the compiler emits per deploy unit:

```json
{
  "LLMExtraction":      {"mode": "http", "url": "http://llm-extractor:8080", "timeout_ms": 60000},
  "OCRText":            {"mode": "inproc"},
  "Billing":            {"mode": "http", "urlSetting": "BILLING_URL", "tokenSetting": "BILLING_TOKEN"},
  "ValidateExtraction": {"mode": "function", "url": "https://...lambda-url.ap-southeast-1.on.aws/"}
}
```

- `inproc` → a call to `client(I).method` goes straight to the registered impl in process.
- `http` → a callable that POSTs to `/_caravan/rpc/<iface>/<method>`. The bearer token is the first of: `client(I, token=...)`, `CARAVAN_RPC_TOKEN_<I>`, the entry's `tokenSetting`, `CARAVAN_RPC_SHARED_SECRET`.
- `function` (`lambda` and `function_url` are read as aliases) → a SigV4-signed POST to the Lambda Function URL (requires the `[lambda]` extra).

`client(I).method` picks its target each time it is called, so a method saved before this process starts or stops serving `I` follows the change. An invalid table, or a `urlSetting`/`tokenSetting` naming an unset setting, is a refusal at `client()` (`caravan_rpc.StartupRefusal`), not a failure at the first call. `client(I, url=..., token=..., timeout=...)` still works and wins over the settings for that client only.

A wagon that must never be split is declared `@wagon(local=True)`: settings that would make it remote, or a role that would serve it, are refused.

### Serving: `run`, `serve` and `mount`

```python
from caravan_rpc import provide, run

provide(LLMExtraction, GeminiExtractor())

def main():
    ...  # the application

run(main)
```

`run(main)` does what `CARAVAN_RPC_ROLE` says:

| `CARAVAN_RPC_ROLE` | `run(main)` |
|---|---|
| unset | runs `main` and returns or raises what it does |
| `serve:A[,B]` | serves `A` (and `B`) on `PORT`, else `CARAVAN_RPC_BIND_ADDR`, else `0.0.0.0:8080`; never runs `main` |
| `main+serve:A[,B]` | serves on `CARAVAN_RPC_BIND_ADDR` beside `main`; exits `0` when `main` returns, `1` when it raises |
| `peer-A` | an alias of `serve:A`, kept for hosts that already emit it |

`serve(A, port=None)` serves in code without a role. Both drain on `SIGTERM`/`SIGINT`: health and new calls answer `503`, calls in flight complete, then the process exits `0`.

Serving is **fail-closed**: each served interface needs `CARAVAN_RPC_TOKEN_<I>` or `CARAVAN_RPC_SHARED_SECRET`, unless `CARAVAN_RPC_AUTH=none` is set explicitly. A misconfigured process opens no socket; it prints one line and exits `2`:

```
caravan-rpc: refused: token-missing: LLMExtraction
```

A credential follows Caravan's grammar: the selected, non-empty one must consist only of the bytes `0x21` through `0x7E` (visible ASCII; wider than RFC 6750's `b64token`, so `!` and `#` are kept). That covers a server token, the token a client would send (`CARAVAN_RPC_TOKEN_<I>`, a `tokenSetting` target, `CARAVAN_RPC_SHARED_SECRET`) and an explicit `client(I, token=...)`. One outside it, or not valid UTF-8 in the environment, is refused with `token-invalid`, naming only the setting, or `token` for the argument: a server before it binds, a client when it is built. A credential that is not selected is not checked, an empty setting is unset, and `token=""` still sends no `Authorization` header.

**Migration: an intentional compatibility break.** Some credentials this SDK used to accept now refuse at start-up: a Latin-1 token such as one containing `é`, which the SDK sent and accepted as the one byte `0xE9`, and a token containing a space, such as `a, Bearer b` (which two joined `Authorization` fields could also spell). Replace such a credential with a visible-ASCII one, for example its base64 or hex form, on the callers and the server together. See `wire/startup-v2.md` §7.4.

An ASGI application that owns its own port mounts the wire routes instead:

```python
from caravan_rpc.asgi import mount

app = mount(app, LLMExtraction)   # /_caravan/* goes to the wire; everything else to the app
app.handle.set_draining()         # the application owns shutdown; only it clears this request
```

The middleware is framework-free ASGI 3. An `async def` wagon method is awaited on the application's own event loop.

While the mount serves an interface, this process's clients call it locally:

- the mount itself owns it from `mount()` until the first lifespan startup completes, the application sends `lifespan.startup.failed`, or the middleware is garbage-collected, so keep a reference for as long as it serves (a server with lifespan disabled serves for that long);
- then each lifespan (one per event loop) owns it from its completed startup until its shutdown completes, so stopping one loop leaves the others serving; after the last stops, clients go to the configured peer.

The routes answer `503` while the host's drain request (`handle.set_draining()`) or the lifespan drain (no started lifespan still running) is on. A lifespan startup clears only the lifespan drain; the host's request stays until the host clears it.

### The serve command: `python -m caravan_rpc.serve`

```
python -m caravan_rpc.serve --interface LLMExtraction \
    --impl invoice_processing.extraction:GeminiExtractor \
    --port 8080
```

The command is an adapter over the same serving path: it imports the impl, calls `provide()`, then serves as `serve(I, port=8080)` would. An explicit `--port` wins over `PORT`; tokens, auth mode and body limit come from the start-up contract.

### Function URLs: `caravan_rpc.lambda_handler`

The Lambda entry point serves one interface (`CARAVAN_RPC_LAMBDA_INTERFACE`, `CARAVAN_RPC_LAMBDA_IMPL`). Its default auth mode, `provider`, admits a request only when the Function URL event carries the platform's IAM caller identity (auth type `AWS_IAM`); any other request gets the same `401` as a missing bearer token. `CARAVAN_RPC_AUTH=bearer` and `none` keep their meaning.

Importing `caravan_rpc.lambda_handler` reads nothing unless `CARAVAN_RPC_LAMBDA_INTERFACE` and `CARAVAN_RPC_LAMBDA_IMPL` are both set. When they are, the import is the function's cold start: it reads the settings, runs the serving checks, and a refusal (or a malformed bootstrap setting) fails the import. A process that only imports `make_lambda_handler` keeps its settings unread until its own first `client()`, `run`, `serve`, mount or `make_lambda_handler(I)` call; `make_lambda_handler(I)` reads them (if nothing has yet) and runs the serving checks, so the environment can change only before then.

A handler from `make_lambda_handler(I)` serves and owns `I` only, while it is alive: this process's `client(I)` calls run in process until the last such handler is garbage-collected, and then follow the settings again. The handler and a local `client(I)` call the same implementation, the one provided when the call is made.

**Migration:** `make_lambda_handler` no longer accepts `wire_server=`. Register the implementation with `provide(I, impl)`, configure authentication through the start-up settings (`CARAVAN_RPC_AUTH` and the tokens), then call `make_lambda_handler(I)`. `max_body_bytes=` is unchanged.

## Resource adapters

Caravan-shipped impls of common resource seams (`BlobStore`, `MessageQueue`):

```python
from caravan_rpc.resources import auto_register_resources, BlobStore
from caravan_rpc import client

def main():
    with open("config/app.yaml") as f:
        cfg = yaml.safe_load(f)
    auto_register_resources(yaml_fallback=cfg)

    blob = client(BlobStore)
    blob.put("input.pdf", pdf_bytes)
```

Backend selection is driven by explicit Caravan-emitted markers:

- `CARAVAN_BLOB_BACKEND=s3` + `S3_BUCKET` set → `S3BlobStore` (real AWS or MinIO via `S3_ENDPOINT_URL`).
- `CARAVAN_BLOB_BACKEND=local-fs` → `LocalFsBlobStore` rooted at the path from `yaml_fallback.blob_storage.base_path` (default `/data/blobs`).
- Marker unset → consult `yaml_fallback`. Non-caravan local-dev path.

`CARAVAN_BLOB_BACKEND=s3` with no `S3_BUCKET` loud-fails at startup (catches the "user forgot to populate `.env.hybrid` from `tofu output`" footgun).

`MessageQueue` selects on `QUEUE_URL` scheme: `redis://` → `RedisStreamQueue`, `amqp://` → `RabbitMQQueue`, `https://` → `SqsQueue`.

## Versions

- **0.1.1**: peer-mode self-call guard; `CARAVAN_BLOB_BACKEND` explicit marker; bytes serialized as base64 (was utf-8 default in pydantic, which crashed on binary payloads). SDK version bumped alongside Rust 0.1.1 for matching wire-protocol semantics.
- **0.1.0**: first functional release. `@wagon` / `provide` / `client` with `CARAVAN_RPC_PEERS` env-var dispatch; HTTP + Lambda SigV4 client dispatchers; `caravan_rpc.serve` peer CLI; `caravan_rpc.lambda_handler` for Function URL event v2.0; resource adapters.
- **0.0.1**: PyPI name reservation placeholder.

See [development_plan.md](https://github.com/paulxiep/caravan/blob/main/docs/development_plan.md) for the full milestone history.

## License

Apache-2.0. See [LICENSE](LICENSE).
