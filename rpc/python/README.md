# caravan-rpc (Python)

Runtime SDK for the [Caravan](https://github.com/paulxiep/caravan) application-definition compiler.

**Status: 0.1.1 (Wire 2).** Requires Python `>=3.12` and `pydantic>=2.11,<3`. Functional runtime with `@wagon`, `provide`, `client`, settings-driven dispatch (inproc / HTTP / Lambda Function URL via SigV4), the [start-up contract](../../wire/startup-v2.md) (`run`, `serve`, `mount`, fail-closed tokens, refusals before any socket), strict Wire 2 codec, [interface descriptions](#interface-descriptions) (export, checks before serving and calling, declared errors), and Caravan-shipped resource adapters (BlobStore, MessageQueue) for S3 / Redis / RabbitMQ / SQS.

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
| `str` | JSON string | Strict; whole characters only (see below). |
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
| A class with a Pydantic core schema of its own, and `UUID`, `datetime`, `Path` and the like | What Pydantic writes for it | Its serializer runs once, and what it gives must follow the rules below: names that are the same once written (`1` and `"1"`), `NaN`, an infinity and an integer outside the safe range are refused. A model that the serializer returns writes its own `NaN` as its `ser_json_inf_nan` says, `null` unless set. |
| `Any` / unannotated | Any finite JSON value | Non-finite floats rejected; nested `bytes`, models, dataclasses, and collections encode via Wire 2 rules. |

Lists, maps and `| None` nest as deep as an interface description allows (about 250 levels; the exact number depends on where the type sits in the file): directly in a parameter or result, in a `TypedDict` field and in a field of a standard-library `@dataclass`. That depth is for an uninterrupted run of `list[...]`, `dict[str, ...]` and `| None` levels. An `Annotated[...]` inside the run is a boundary whose schema Pydantic builds by its own recursion, so where such boundaries repeat at short intervals (an `Annotated[...]` every 30 levels, say), building the schema is subject to Pydantic's own recursion limit, and past it the type is refused: `describe check` and `describe export` report that the codec cannot bind it because a type nests too deeply to be bound. A Pydantic `BaseModel` or a `pydantic.dataclasses.dataclass` is a separate boundary, and it is Pydantic's: such a class builds its schema when it is defined, before the SDK sees it, and Pydantic itself refuses a field nested very deeply by raising `RecursionError` from the class statement (`describe export` then reports that it cannot import the module). In the environment this SDK is tested in (Python 3.12, Pydantic 2.14), Pydantic stopped at about 165 nested levels. The two numbers measure different things: a description's limit of 256 counts JSON nesting in the description file, while Pydantic's counts nested Python type levels, so they do not compare one for one.

Every message follows three rules, checked on what the SDK reads and on what it writes ([`wire/wire-v2.md`](../../wire/wire-v2.md) §3, "JSON text"): a name is given once in each object; names and strings hold whole characters, so half of a surrogate pair (`"\ud800"`) is refused and never replaced; and at most 256 arrays and objects are open at once, the envelope included. A provider refuses such a request with `400` (`bad-request` when the text or its envelope is at fault, `bad-argument` inside `args`) without running the method. A caller refuses to send such arguments with `RpcContractError` (status `0`, `bad-argument`) and raises `RpcTransportError` for such an answer. A result or error that a method gives and no message can hold, a value that contains itself among them, is answered with `500 internal` and printed to standard error. A type that contains itself decodes to all 256 levels: the values of a message more than 32 levels deep are decoded on threads of its own, in the caller's context variables, so its validators must not rely on thread-local state. Where the process can start no more threads, a provider answers such a request with `500 internal` and prints the reason, and a caller raises `RpcTransportError`.

Application validation order:
1. Validate incoming Wire 2 type and bounds and decode into the declared Python representation (e.g., `bytes` validators receive decoded `bytes`, not base64 text; a `BeforeValidator(int)` cannot coerce JSON `"7"` into `7`).
2. Run Pydantic constraints and application validators (`BeforeValidator`, `WrapValidator`, `AfterValidator`, `@field_validator`, `@model_validator`). Exploring a union branch never reruns validators on already-accepted sibling fields.

## Interface descriptions

A wagon called from another code set, or by a caller with no Caravan SDK, can be described by one committed file: its methods, types, defaults, declared errors and version, in the exact byte form of the [interface description format](../../wire/interface.md). The file is the contract; the code is compared with it before the wagon is served or called remotely, and the wagon is then served and called as `<Interface>@<version>` (`Billing@1.0.0`). A wagon with no description is unchanged.

### Describing an interface

```python
# billing.py
from __future__ import annotations

from dataclasses import dataclass

from caravan_rpc import RpcDeclaredError, raises, wagon


@dataclass
class Invoice:
    id: str
    total_cents: int
    note: str | None = None


@dataclass
class Declined:
    reason: str


class CardDeclined(RpcDeclaredError[Declined]): ...


class NotFound(RpcDeclaredError): ...


@wagon(description="billing.interface.json")
class Billing:
    @raises(NotFound)
    def get(self, id: str) -> Invoice: ...

    @raises(CardDeclined, NotFound)
    def charge(self, id: str, retries: int = 0) -> None: ...
```

`description=` is a path relative to the directory of the module that holds the marker, as loaded (its `__file__`, else the file its import spec names; for a module loaded from no file, the file its code was compiled from), so it resolves the same from any working directory and from an installed package, and bytecode moved after it was compiled finds its description beside it; the name ends in `.interface.json`. Ship the file beside the module as package data. The description is read from the file system: a module imported from inside an archive does not find one there.

The file is read at start-up and by every caller, so it must be inside the installed package. With hatchling, everything in a package directory is included:

```toml
[build-system]
requires = ["hatchling>=1.27"]
build-backend = "hatchling.build"

[tool.hatch.build.targets.wheel]
packages = ["billing"]   # billing/__init__.py and billing/billing.interface.json
```

Build the wheel and list its contents to confirm the `.interface.json` file is there; an installed copy without it refuses to start with `description-invalid`. Only hatchling has been tried: with another build backend, include the file and check the wheel the same way.

The version lives only in the file. Write the file with the export command; the first export needs the version, a later one keeps the file's version unless `--version` gives a new one:

```bash
python -m caravan_rpc.describe export billing:Billing --version 1.0.0   # creates billing.interface.json
python -m caravan_rpc.describe export billing:Billing                   # after a change: keeps 1.0.0
python -m caravan_rpc.describe export billing:Billing --version 1.1.0   # a new version
python -m caravan_rpc.describe check billing:Billing                    # the difference, if any
python -m caravan_rpc.describe format --write billing.interface.json    # fix the byte form of a hand-edited file
```

Overlapping exports of one file leave what one of them run after the other would leave, from any environment on one system. `export`, `format --write` and `generate` take the lock that the Rust SDK's export and the conformance kit's formatter also take, by the rule in [`conformance/describe/README.md`](../../conformance/describe/README.md): an exclusive lock on `.caravan-description.lock` in the directory they write to, held from the first read of the description to its replacement and removed when the command ends (a command that is killed leaves it behind, empty and unlocked, and the next command uses and removes it; such a leftover belongs to the user who ran the command, so in a sticky directory with umask `077` other users' commands refuse to write until it is removed). Do not delete the lock file by hand while a command is running. A command that finds the lock held says so once on standard error (`describe: waiting for <lock file>: another process holds the lock`) and waits without a time limit. A command that cannot take the lock (the directory cannot be written, something other than a regular file has the lock file's name, the file system has no locks) still succeeds when it has nothing to write, and otherwise fails with exit `2` and `describe: cannot write <file>: the description lock <lock file> could not be taken (<reason>); nothing was written`. `generate` with `--out` the description's own directory does not copy the description over itself, and a command that replaces the description there waits until the caller is written from the bytes `generate` read; nor does `generate` put its description over a newer version, another interface's description or a file whose version cannot be read in `--out` (it writes nothing and exits `2`). `generate` reads its description once, and only a regular file (a pipe is refused: `cannot read <file>: not a regular file`), and decides everything before it renames anything: when either the copy or the caller module cannot be written, neither is. It renames the copy first and the module second; if the second rename fails or the command is interrupted before it, the copy is put back as it was (a new one is removed; where the file system makes no hard links, only its bytes and permission bits are put back) and the command exits `2` or ends as interrupted. A `generate` killed between its two renames leaves the new copy beside the old module: where every version's description has the same file name, the old caller refuses to connect (`description-mismatch`); where each version's has a name of its own, the old caller goes on working at its old version, its own description still beside it. Running `generate` again finishes either. A regenerated module is given a modification time at least a whole second later than the one it replaces (ahead of the clock only when the module is regenerated more than once within a second, by a second for each). A generated caller is always run from its source file: whatever Python loaded for it, its first statement after importing the SDK reads the module's own source file (the file the loaded module names; a loader is asked for source only where there is no such file, as in an archive), compiles it and runs it in the module's own namespace, so no declaration from bytecode cached for an earlier generation, of any kind and wherever it is kept, runs: the code Python loaded runs only up to that first statement (a deployment that ships bytecode only runs that bytecode). The cost is one extra read and compile of the module per import. A caller generated before this format is refused with `description-mismatch` before any request is sent, and the refusal says what the SDK found and the one step that ends it, naming every bytecode file in the module's cache directory that this interpreter would load for it, whoever wrote it (pytest's included): an older-format source is generated again and those files removed; a current one has those files removed, or, with none to remove, the loader whose own cache to clear named; with no source, the caller is generated again from its description. This is a one-time step, and the process is restarted after it. `importlib.reload` of a caller is not supported: restart the process after generating again, and likewise after an import of a caller that failed partway (its class is already recorded), as before this format. A `generate` that does not complete leaves whatever is at either name as it was, a symbolic link included; one that completes replaces a symbolic link there by a regular file. An export that keeps the file's version, and the formatter, also read the file again just before replacing it and start over if it changed. A description this process may not open for writing is not replaced (`cannot write`, exit `2`; a command with nothing to write succeeds without asking); a replaced one keeps its nine permission bits, and its new bytes never sit in a file with a permission bit the replaced file did not have; the new file belongs to the user who ran the command, in that user's group or the directory's, so whom those bits admit can differ. The copy `generate` writes never has a permission bit the description it was given does not have. What remains: a program other than those three tools (an editor, `git checkout`) that writes the file in the instant between that second read and the replacement, or at any time while an export given `--version` runs, has its write overwritten. The new bytes are written to a temporary file beside the description (a dot, random characters, `.tmp`) and renamed over it; a command that is killed can leave such temporary files behind, the description being the old or the new one, and the leftovers can be deleted. On Windows (not tested) the lock is taken the same way, but the lock file is not removed and stays in the directory; between a Windows host and a Linux container or WSL sharing one folder, whether their locks see each other has not been tested.

Which changes belong in a minor version is in [`wire/interface.md`](../../wire/interface.md) §9; the command does not judge it. Each command exits `0` when done, `1` when the file or the code is at fault (with the diagnostic, the difference or the refused form on standard error) and `2` on a usage error or a file it cannot read or write.

### Checking it in a test

```python
from billing import Billing

from caravan_rpc.testing import assert_description


def test_billing_agrees_with_its_description():
    assert_description(Billing)
```

`assert_description` makes the same comparison the SDK makes before serving: the description exported from the code, written in the exact form, against the file's bytes. It fails with a unified diff, or with the reader's diagnostic for a missing or invalid file.

### At start-up and in a caller

`run`, `serve`, `asgi.mount` and `make_lambda_handler` compare every served wagon, and every wagon the settings make remote, after the types are bound and before a port opens, a mount is ready or a handler is used (start-up checks 15 and 16, [`startup-v2.md`](../../wire/startup-v2.md) §4.3):

| Refusal | Means | Fix |
|---|---|---|
| `description-invalid` | The file is missing (not shipped), not in the exact form, has an unused entry, or describes another interface | Ship the file; `describe format --write` for a byte-form fault |
| `description-mismatch` | The code disagrees with the file, or uses a form a description cannot state | `describe check` shows the difference; export again, or change the code back |

The refusal is one line, `caravan-rpc: refused: description-mismatch: Billing`, and exit status `2`. Run `python -m caravan_rpc.describe check billing:Billing` to see what differs; a mount and the function adapter raise `StartupRefusal`, whose `__cause__` carries the same text.

A process that only calls is not refused: `client(Billing)` for a remote callee makes the same comparison and raises `RpcContractError` with `status` `0` and `code` `description-invalid` or `description-mismatch` before any request is sent. Each interface is compared once per process. A callee in the same process is not compared and sends no header.

### Declared errors

A declared error subclasses `RpcDeclaredError`, parameterized with the type of its details or left bare for none; its class name is its name on the wire. A method lists what it may raise with `@raises`. The message given when it is raised is the wire `message`:

```python
class BillingService:
    def get(self, id: str) -> Invoice:
        raise NotFound(f"no invoice {id}")

    def charge(self, id: str, retries: int = 0) -> None:
        raise CardDeclined("card declined", details=Declined(reason="insufficient funds"))
```

A listed error is answered `200`, `ok: false`, with `code` its class name, the message and the encoded details. One the method does not list is the author's bug and is answered as any other exception is: `code` the class name, `message` the error's text, no details, and the traceback on the provider's standard error.

A caller receives a typed error only where the interface says so, and the generic `RpcRemoteError` with the code, message and raw details otherwise (`wire/interface.md` §6). `details: null` is no details:

| What arrives | The caller raises |
|---|---|
| A code the method lists, declared without details, with no details | That error |
| A code the method lists, declared with details, with details that decode | That error, `details` decoded |
| A code the method lists, declared with details, with none or with details that do not decode | `RpcRemoteError` |
| A code the method lists, declared without details, with details | `RpcRemoteError`, raw details kept |
| A code the method does not list, or an unknown code | `RpcRemoteError` |

A declared error is an `RpcRemoteError`, so code written against the remote error keeps working:

```python
from caravan_rpc import RpcRemoteError, client

try:
    client(Billing).charge("inv-1")
except CardDeclined as error:
    print("declined:", error.details.reason)
except RpcRemoteError as error:
    print("failed:", error.code, error.message, error.details)
```

### What a description cannot state

Export refuses these, naming the method and parameter or the named type and field. They keep working on a wagon with no description.

| Refused | Write instead |
|---|---|
| A struct field default other than `None` (`w: int = 5`) | A required field, or `w: int \| None = None` |
| A field that may be left out but is not nullable (`v: str = None`; `TypedDict`: `NotRequired[str]`) | `v: str \| None = None`; `NotRequired[str \| None]` |
| A union other than "or null" (`int \| str`) | One type, or a struct with a field per case |
| Tuples, `NamedTuple`, sets, `frozenset` | `list[T]`, or a struct |
| `Any`, an unannotated parameter or result | A type; `-> None` for a method that returns nothing |
| `Literal[...]` | An `enum.Enum` |
| `datetime`, `date`, `time`, `timedelta`, `UUID`, anywhere | `str`, converted at the boundary |
| A parameter default not valid for its type (`n: int = "oops"`) | A valid default |
| `*args`, `**kwargs`; a generic model or dataclass; a `RootModel` | Named parameters; a concrete struct; its root type |

Structs are a Pydantic model, a dataclass or a `TypedDict`; an enum is described by its wire values; a type that contains itself is described by name.

### Fields that may be left out

A struct field is in one of three states, and the file states which:

| Python | In the file | On the wire |
|---|---|---|
| `z: str` | Required, never null | Present, with a value |
| `x: str \| None` (no default) | Required, may be null | Present, as a value or `null`; absent is `400 bad-argument` (in a result, an invalid-result error) |
| `y: str \| None = None`; `TypedDict`: `y: NotRequired[str \| None]` | May be left out | A value, `null` or absent; absent means `null` |

Absent and `null` are the same on the wire for a field that may be left out. What application code receives is each struct kind's own mapping, and no more is promised: a Pydantic model and a dataclass hold `None`; a `TypedDict` keeps the key absent (no `None` is filled in).

### Generating a caller

A process that calls a described interface it does not implement can generate a typed caller from the provider's description instead of writing the interface by hand:

```bash
python -m caravan_rpc.describe generate billing.interface.json --out billing_client
```

This writes `billing_client/billing_caller.py` (the interface's name in snake case, then `_caller`) and a copy of `billing.interface.json` beside it. Ship both; the description is package data. Generating again from the same file gives the same bytes. Every declaration in the module sits under `if _caravan._generated.enter(globals()):`, which runs the module from its source file (see [Describing an interface](#describing-an-interface)). The module holds:

| From the description | In the module |
|---|---|
| Name, version, digest | The literals `INTERFACE_NAME`, `INTERFACE_VERSION`, `INTERFACE_DIGEST` |
| A struct | A `TypedDict` keyed by the wire field names: `z: str`, `x: str \| None`, and `y: NotRequired[str \| None]` for a field that may be left out |
| An enum | An `enum.Enum` whose values are the wire values |
| A declared error | A subclass of `RpcDeclaredError[Details]` (`RpcDeclaredError[None]` without details) |
| The interface | A `typing.Protocol` with every method typed, parameters in their declared order with their defaults; a parameter without a default after one with a default is keyword-only |
| Its client | `connect(*, url=None, token=None, timeout=None)`: `client(Billing)`, typed as `Billing` |

Structs are `TypedDict`s because a value is then exactly the JSON object the wire carries: a field that may be left out stays absent rather than becoming `None`, and a struct default is written as it is in the file. The methods are synchronous.

```python
from billing_client.billing_caller import CardDeclined, NotFound, connect

billing = connect()

try:
    billing.get("inv-1")
except NotFound as error:
    print("not found:", error.message)

try:
    billing.charge("inv-1")  # retries is left out: the provider applies its default
except CardDeclined as error:
    if error.details is not None:
        print("declined:", error.details["reason"])
```

A generated caller can only call: the interface is declared, provided and served elsewhere. Neither can a class that inherits from it and carries no `@wagon` of its own be provided or served, whatever else it inherits from. To call, use the generated class itself. `provide(Billing, impl)` raises `TypeError` and registers nothing. `serve(Billing)`, `asgi.mount(app, Billing)` and `make_lambda_handler(Billing)` raise `TypeError` before a port opens, a route exists or anything is served. Settings that ask a process to serve it (a role, the serve command's `--interface`, the function adapter's `CARAVAN_RPC_LAMBDA_INTERFACE`) are refused with `no-provider`, since it can have no provider; the serve command and the function adapter construct no implementation for it. A process that serves other interfaces calls a generated caller's interface as any caller does. A hand-written class used only to call still declares the interface with `@wagon`, and can be provided and served like any wagon.

A generated caller is pinned to the description it was generated from. It sends `Billing@1.0.0`, taken from its literals. When its client is built for a remote callee, the shipped file's digest is compared with `INTERFACE_DIGEST`: a file that differs in any byte, its version alone included, raises `RpcContractError` with `code` `description-mismatch` and the instruction to generate again; a missing file raises `description-invalid`. Both come before any request is sent. To call another version, generate again from that version's description.

A wire name that is a reserved word gains a trailing underscore. The reserved words are Python's keywords and `self`, the name of every method's receiver: a method `import` is `import_`, a parameter `from` is `from_`, a parameter `self` is `self_`, a type `None` is `None_` (a reserved word already followed by underscores gains one more, so a parameter `self_` is `self__`). A named type or error with the interface's name gains one too. Each class keeps its wire name as `__name__`, and an escaped method or parameter is sent under its wire name; the module's docstring lists every escape. Struct fields are `TypedDict` keys and need no escape. A type whose lists and maps nest more than 32 deep is written as module-level aliases `_TYPE_<n>`, one per list or map, innermost first, because Python's parser refuses brackets nested 200 deep; each alias is the `list[...]` or `dict[...]` object itself. The SDK ships a `py.typed` marker, so a type checker reads the generated module and the SDK's annotations; generated modules pass `mypy --strict`.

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

- **Unreleased**:
  - **Breaking:** the `local` argument of `@wagon` is retired; `@wagon(local=...)` raises `TypeError`, and the `local-only` refusal is gone. Every wagon can be called across processes, and the settings decide where it runs (`inproc` keeps it in the process). To migrate: for `@wagon(local=False)`, leave the argument out. For an interface that must stay in its process, remove `@wagon` and use an ordinary class. To keep it a wagon, give it a wire-compatible contract and write `@wagon`.
  - **Breaking:** a caller generated from a description can only call. `provide`, `serve`, `asgi.mount` and `make_lambda_handler` given one raise `TypeError` before anything is registered or started; a role, the serve command or the function adapter's settings that name one are refused with `no-provider`. To migrate: provide and serve the interface class where it is declared.
- **0.1.1**: peer-mode self-call guard; `CARAVAN_BLOB_BACKEND` explicit marker; bytes serialized as base64 (was utf-8 default in pydantic, which crashed on binary payloads). SDK version bumped alongside Rust 0.1.1 for matching wire-protocol semantics.
- **0.1.0**: first functional release. `@wagon` / `provide` / `client` with `CARAVAN_RPC_PEERS` env-var dispatch; HTTP + Lambda SigV4 client dispatchers; `caravan_rpc.serve` peer CLI; `caravan_rpc.lambda_handler` for Function URL event v2.0; resource adapters.
- **0.0.1**: PyPI name reservation placeholder.

See [development_plan.md](https://github.com/paulxiep/caravan/blob/main/docs/development_plan.md) for the full milestone history.

## License

Apache-2.0. See [LICENSE](LICENSE).
