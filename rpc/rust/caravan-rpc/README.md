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

## Interface descriptions

A wagon called from another code set, or by a caller with no Caravan SDK, can be described by one committed file: its methods, types, defaults, declared errors and version, in the exact byte form of the [interface description format](../../../wire/interface.md). The file is the contract. Every build compares the trait, and every type it reaches, with the file, and the wagon is then served and called as `<Interface>@<version>` (`Billing@1.0.0`). A wagon with no description is unchanged.

### Describing an interface

```rust
// src/lib.rs
use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Invoice {
    pub id: String,
    pub total_cents: i64,
    #[serde(default)]
    pub note: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Declined {
    pub reason: String,
}

#[derive(Debug, WagonError)]
pub enum GetError {
    NotFound { message: String },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum ChargeError {
    CardDeclined { message: String, details: Declined },
    NotFound { message: String },
    Other(RpcError),
}

#[wagon(description = "billing.interface.json")]
pub trait Billing: Send + Sync {
    fn get(&self, id: String) -> Result<Invoice, GetError>;
    fn charge(&self, id: String, #[default = 0] retries: i64) -> Result<(), ChargeError>;
}
```

`description = "…"` is a string literal, a path relative to the directory of the source file that holds the attribute, as `include_str!` resolves its path; here `src/billing.interface.json`. The build reads the file, so it must be in the published crate: if `Cargo.toml` lists `include`, list the file there too.

Every struct and enum the trait names, directly or inside another type, derives `WireShape` beside Serde's derives. The wire also carries `bool`, integers, `f32`, `f64`, `String`, bytes (`caravan_rpc::Bytes` anywhere; `Vec<u8>` and the borrowed `&[u8]` only in a parameter or a result, written so there, alone or inside `Option`, `Vec` and the two maps), `Vec<T>`, `HashMap<String, T>`, `BTreeMap<String, T>`, `Option<T>` and `Box<T>`. `WireShape` reads Serde's attributes, so what the file states is what Serde's derives write. It cannot read a `Serialize` or `Deserialize` written by hand or by another derive, so beside `WireShape` derive both with Serde's own derives. It refuses what would make the file and the wire differ or change a value's shape on the wire:

| Refused | Write instead |
|---|---|
| A generic struct or enum; a tuple struct; an enum with data | One concrete struct with named fields; an enum of unit variants (a set of strings) |
| `#[serde(default)]` on a field that is not `Option<T>`, `default = "path"`, a container `#[serde(default)]` | `#[serde(default)]` on each `Option<T>` field that may be absent (absent means `None`) |
| `skip_serializing_if` other than `"Option::is_none"` beside `#[serde(default)]` on an `Option<T>` | That form, or none |
| `flatten`, `skip`, `tag`, `untagged`, `transparent`, `with` (other than the SDK's base64 adapters) and other attributes that change the shape | A plain field |
| A `Vec<u8>` that Serde would write as a list of integers: a field, anything inside a field (`Vec<Vec<u8>>`, a map of them), a declared error's details, and a parameter or result that reaches it through `Box` or a type alias | `caravan_rpc::Bytes`; for a field written `Vec<u8>` or `Option<Vec<u8>>` (`Vec`, `Option` and `u8` may be written by their std paths; not through a type alias), also `#[serde(with = "caravan_rpc::codec::base64_bytes")]` or `option_base64_bytes`, written with that full path |
| `#[wire(name = "…")]` on a field or an enum value | `#[serde(rename = "…")]`; `rename_all` on the container works too |

### Writing the file: the first export and later ones

The version lives only in the file. The file is written from the code by an example that calls `caravan_rpc::export`:

```rust
// examples/export.rs
fn main() {
    let version = std::env::args().nth(1);
    match caravan_rpc::export::<dyn billing::Billing>(version.as_deref()) {
        Ok(path) => println!("wrote {}", path.display()),
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(1);
        }
    }
}
```

Before the file exists, an ordinary build fails and says how to create it:

```text
error: cannot read interface description billing.interface.json (/workspace/billing/src/billing.interface.json): No such file or directory (os error 2); to create it, add an example whose main calls caravan_rpc::export::<dyn Billing>(std::env::args().nth(1).as_deref()) (with the trait's path in your crate; an example sees the items of a library target, not of a binary, so the trait is in a library; the 1.0.0 in the command is the version to publish), and run `CARAVAN_EXPORT=1 cargo run --example export -- 1.0.0`
```

Run the example in an export build, with `CARAVAN_EXPORT` set. The first export needs the version; a later one keeps the file's version unless it is given a new one:

```bash
CARAVAN_EXPORT=1 cargo run --example export -- 1.0.0   # creates src/billing.interface.json
CARAVAN_EXPORT=1 cargo run --example export            # after a change: keeps 1.0.0
CARAVAN_EXPORT=1 cargo run --example export -- 1.1.0   # a new version
cargo build                                            # an ordinary build checks the code against the file again
```

Without a version and with no file, the export writes nothing and says `the first export needs a version`; a version that is not three components of ASCII digits (`1.1`) is refused. With a file there and no version given, the export keeps the version the file states in its top-level `"version"` string; when it cannot read one (the file is not JSON, or has no `"version"` string, or has two), it writes nothing and says why. An export given a version writes that version over the file's, so give one only to publish it. An export that fails, for any reason, leaves an existing file as it was. Which changes belong in a minor version is in [`wire/interface.md`](../../../wire/interface.md) §9; the export does not judge it.

The export writes a temporary file beside the destination and renames it into place, so the destination holds the old description or the new one and never part of one. Once the file is replaced, its modification time is set to the time of the replacement, so a build that started while the export was writing sees the new description as changed. If the destination is a symbolic link, the rename replaces the link itself with a regular file, and the file the link pointed to keeps its old bytes. The new file takes the nine permission bits (read, write and execute for owner, group and others) of the file it replaces; a first export gets the process's default. The temporary file is created with mode `0600` and given those bits before anything is written to it, so the description's bytes never sit in a file with a permission bit the replaced file did not have. The new file belongs to the user who ran the export, in that user's group or the directory's as the system decides, so the guarantee is about the bits and not about who they admit. A description this process may not open for writing (a read-only file, for example) is not replaced: an export that would change it fails with `cannot write <path>: <the system's error>` and changes nothing, and one that would write the bytes the file already holds succeeds as before. An export that is killed while it writes can leave its temporary file (`.caravan-export.<…>.tmp`) and the lock file described next (`.caravan-description.lock`) beside the destination; the description is then the old one or the new one, the leftover temporary file can be deleted, and the next export takes the lock file and removes it.

Exports to one description file that run at the same time leave the file one of them would leave had they run one after the other: a version one export publishes is not undone by another that keeps the file's version. From before its first read of the file to the replacement of the file, an export holds an exclusive lock on `.caravan-description.lock` in the description's directory: the directory part of the path as given (`.` when there is none), made, when it does not exist, only by an export that is about to write the file, which then takes the lock there and reads the file again under it; an export that refuses creates nothing. A path whose file name is `.caravan-description.lock` is refused: that name is the lock's. The system resolves links and `..` as it opens that file, so every spelling of one directory reaches one lock, and two descriptions in one directory take turns; nothing in the environment chooses it. When another process holds the lock, the export prints one line on standard error, `<lock file>: another process holds this description lock; waiting until it is released`, and waits, with no time limit, until it is released. The export removes the lock file when it is done, however it ends, and the system releases the lock if the export's process ends: an export that is killed leaves the lock file, empty and unlocked, and the next export takes it and removes it. On Windows, where none of this has been run, the lock file stays in the directory. The Python SDK's `export`, `format --write` and `generate` and the conformance kit's `format --write` take the same lock, by the rule stated in [`conformance/describe/README.md`](../../../conformance/describe/README.md), so the same holds between any two of those commands running on one system, whatever their environment variables, users or containers. Do not delete the lock file by hand while an export is running. An export given no version also reads the file again just before it replaces it, and starts over when the file has changed, so a program that writes the file without that lock is caught too, unless it keeps changing the file, in which case the export writes nothing and says so.

When the lock cannot be taken (the lock file cannot be created or opened, something other than an empty regular file is at its name, or the system refuses the lock), an export changes nothing: if the file already holds the bytes it would write, it succeeds as before; otherwise it fails with `cannot write <path>: the description lock <lock file> could not be taken (<the system's reason>); nothing was written`. It never writes without the lock, it never opens a directory, a FIFO or a socket found at the lock file's name, and it never removes a file with bytes in it found there. A destination that leads to something other than a regular file (a FIFO, for example) is refused without being opened: `cannot read <path>: not a regular file`.

What remains: a writer that does not take the lock (an editor, `git checkout`, another tool) and writes the file between an export's second read and its rename has its write replaced; so does any such write, at any time, when the export was given a version, as if that export had run after it. A symbolic link or a hard link to the description placed in another directory is under that directory's lock, and an export through it replaces that link or name with a regular file and leaves the description alone.

**An export build only writes the file.** A build with `CARAVAN_EXPORT` set to any non-empty value (`0` included) skips the checks, because the file may be missing or stale, and marks each described wagon it compiles. An executable built that way refuses to serve, before it binds, and to call, before it sends; it is not a start-up refusal:

```text
caravan-rpc: cannot serve: this executable was built with CARAVAN_EXPORT set (wagon Billing); such a build only writes the interface description; build again without CARAVAN_EXPORT
```

`run` prints that line and exits `1`; `Serve::run` and `FunctionAdapter::run` return it as an error; `Mount::build()` and `FunctionAdapter::build()` return `BuildError::ExportBuild { wagon, .. }` before they read a setting or prepare anything, and its `Display` is that line. A call returns `RpcError::Contract` with `status` `0`, code `export-build` and the same text with `cannot call`. Build again with the variable unset or empty; the build tracks the variable and the file, so changing either one alone rebuilds and checks again.

### When the code and the file differ

The build fails, at the attribute or at the signature that reaches the difference, naming the file, the place in the file and the Rust item:

```text
error[E0080]: evaluation panicked: billing.interface.json: $defs.Invoice.total_cents is integer, but `Invoice.total_cents` is string
error[E0080]: evaluation panicked: billing.interface.json: $defs.Invoice.note may be absent, but `Invoice.note` must be present (it has no #[serde(default)])
error: billing.interface.json: methods.charge.params.retries has the default 0 in the file, but parameter `retries` defaults to 1 in Rust (`1`)
```

A difference in a type no signature names directly, or inside a type that contains itself, is found the same way. If the code is right, export again; if the file is right, change the code back. A file that is not a valid description fails with the reader's diagnostic, `<file>:<line>:<column>: <rule>: <message>`; when the fault is in the byte form (a byte-order mark, a line ending, the indentation, the key order), the build names the description formatters: the conformance kit's `describe format --write <file>` (in a checkout of this repository, `cd conformance/describe && go run . format --write <file>`) and the Python SDK's `python -m caravan_rpc.describe format --write <file>`. A formatter rewrites a file whose only faults are of the byte form into the accepted form, as it is, keeping everything it states, its version included; it refuses a file with any other fault and names that fault. The build also names the export with no version, which does something else: it writes the description of the code as it is now, at the file's version, and that is the published file only if the code has not changed since. For a file that exists, the build never prints a command with a version in it.

### Fields that may be left out

A struct field is in one of three states, and a described wagon enforces them: the generated server handler refuses an argument without a required field with `400 bad-argument`, and the generated client reports a result without one as a transport error with status `200` (a result that does not decode), at any depth.

| Rust | In the file | On the wire |
|---|---|---|
| `z: String` | Required, never null | Present, with a value |
| `x: Option<String>` | Required, may be null | Present, as a value or `null`; absent is `400 bad-argument` (in a result, a decoding error) |
| `#[serde(default)] y: Option<String>` | May be left out | A value, `null` or absent; absent means `None` |

`#[serde(default, skip_serializing_if = "Option::is_none")]` leaves a `None` off the wire, which means the same. A wagon with no description keeps accepting a missing `Option<T>` field, as it always has.

### Declared errors

A method that declares errors returns an enum with `#[derive(WagonError)]`: one variant per declared error, `Name { message: String }` without details or `Name { message: String, details: T }` with them, and one catch-all variant holding `RpcError`, whatever its name (`Other(RpcError)` above). The variant's name is the error's name on the wire. A method that declares none returns `RpcError`. The derive implements `Display` (the message), `std::error::Error` and `From<RpcError>`.

The provider writes the message:

```rust
struct Books;

impl Billing for Books {
    fn get(&self, id: String) -> Result<Invoice, GetError> {
        Err(GetError::NotFound {
            message: format!("no invoice {id}"),
        })
    }

    fn charge(&self, id: String, retries: i64) -> Result<(), ChargeError> {
        if retries > 3 {
            return Err(ChargeError::NotFound {
                message: format!("gave up on {id}"),
            });
        }
        Err(ChargeError::CardDeclined {
            message: "card declined".to_string(),
            details: Declined {
                reason: "insufficient funds".to_string(),
            },
        })
    }
}
```

A declared variant is answered `200`, `ok: false`, with `code` its name, `message` its message and `details` its details encoded. The catch-all sends the error it holds: a remote error with exactly its code, message and details (so a provider can answer any code), and any other error with its code and message and no details.

A caller receives a declared variant only where the description says so, and the catch-all with the remote error's code, message and raw details otherwise ([`wire/interface.md`](../../../wire/interface.md) §6). Details decode by their type's own presence rules, the ones `#[derive(WireShape)]` states: an `Option<T>` field without `#[serde(default)]` must be present. That holds for the error enum of a wagon without a description too, whose arguments Serde alone decodes. Details are decoded from the text that arrived, so an integer sent as `-0` is the integer zero, as it is in an argument or a result. `details: null` is no details:

| What arrives | The caller gets |
|---|---|
| A code the method lists, declared without details, with no details | That variant, with the message |
| A code the method lists, declared with details, with details that decode | That variant, with the message and the details |
| A code the method lists, declared with details, with none or with details that do not decode | The catch-all, `RpcError::Remote` |
| A code the method lists, declared without details, with details | The catch-all, raw details kept |
| A code the method does not list, or an unknown code | The catch-all |
| An error that is not a remote one (transport, contract, auth) | The catch-all, holding it |

```rust
let billing = client_with::<dyn Billing>(ClientOptions::new().url(url))?;
match billing.charge("inv-1".to_string(), 0) {
    Ok(()) => println!("charged"),
    Err(ChargeError::CardDeclined { message, details }) => {
        println!("{message}: {}", details.reason)
    }
    Err(ChargeError::NotFound { message }) => println!("not found: {message}"),
    Err(ChargeError::Other(error)) => println!("failed: {error}"),
}
```

### Parameter defaults

A parameter with `#[default = …]` may be left out by a caller; the provider then applies the default. The build compares each default with the file's, as JSON values (for an `f64` parameter `1.0` is the file's `1`). The forms it reads are literals (integers, floats, `true`/`false`), `None`, `Some(…)` of a form, a string as `"x"`, `"x".to_string()`, `"x".to_owned()`, `"x".into()`, `String::from("x")` or `String::new()`, a list as `Vec::new()`, `vec![…]`, `[…]` or `&[…]` of forms, an empty map as `HashMap::new()` or `BTreeMap::new()`, and `b"…"` for bytes; any other value, a struct, an enum value or a map with entries included, is written as JSON with `#[default(json = "…")]`. Anything else fails the build with the list of forms.

The provider of a described wagon applies the value the file records, decoded as the argument itself would be. So a borrowed parameter (`&str`, `&[T]`, `&T`, `Option<&str>`) and a `Box<T>` take every form an owned parameter does, the JSON form included.

The forms are read as written, not evaluated: the build compares the value it reads with the file's, and the provider applies the file's value. A name to which the surrounding code gives another meaning (a local `vec!`, a function called `Some`, a `use … as`) therefore either fails the build or changes nothing: the value applied is the file's. A default written in Rust is accepted only when it is a value of the parameter's type as Rust would read it, or one of the forms above written for a string, a list, bytes or an empty map (either map constructor, for either map type), inside `Some`, for a `Box` or for a borrow. Type arguments written on a constructor (`Vec::<T>::new()`, `HashMap::<K, V>::new()`) are not compared with the parameter's type: the value is empty whatever they are. An `Option` parameter takes `None` or `Some(…)`, one `Some` for each `Option`: `5` is refused for an `Option<i64>`. A literal's suffix must be the parameter's type (`5u8` is refused for an `i64`), an unsigned type takes no `-`, and an enum value or a struct is written in the JSON form. An integer literal without a suffix is accepted for an `f32` or `f64` parameter, as the JSON form accepts the same digits.

In the JSON form a `number` default may use any JSON spelling (`1.50`, `1e2`, `10000000000000000`). An `integer` default is written as digits: `1.0` and `1e2`, and the Rust literal `3.0`, are refused for an integer parameter, at every depth.

A default must also be a value of the parameter's Rust type, at every depth: the file's `integer` is wider than `u8`, so a default of `300` for a `u8` parameter, or for a `u8` field inside a struct or a list, fails the build with the value, where it sits and the range of the type. A number default is the double nearest the number written, in both forms, and that double is what the file records and the provider applies: for an `f64`, `9007199254740993` is recorded and applied as `9007199254740992`. For an `f32` that double must be one an `f32` holds exactly (`0.5`, not `0.1`; `16777216`, not `16777217`), or the build and the export refuse the default, saying it would be rounded. A default of negative zero (`-0.0`) is refused, because the file writes zero as `0`. For a `Vec<u8>`, `&[u8]` or `caravan_rpc::Bytes` parameter the default is the bytes (`Vec::new()`, `vec![72, 105]`, `b"Hi"`) or, in the JSON form, their base64 (`#[default(json = "\"SGk=\"")]`). The Rust forms work at any depth the signature spells (`Vec<Vec<u8>>`, `Option<&[u8]>`); through a type alias of `caravan_rpc::Bytes` (`type B = caravan_rpc::Bytes;`), `b"…"` works as the parameter, inside `Some` and as an element of a list (`vec![b"Hi"]` for a `Vec<B>`), and the JSON form works everywhere; a list form there is a list, which `B` does not take. A list form at a type written `Bytes` alone (`caravan_rpc::Bytes` imported, or a type of your own of that name) is bytes where that type is bytes and a list where it is a list, whatever its values: `vec![72, 105]` is `"SGk="` for `caravan_rpc::Bytes` and `[72, 105]` for a `type Bytes = Vec<i64>`. The export applies the same rules, and refuses to write a file whose default is not a value of its type.

```rust
#[wagon(description = "search.interface.json")]
pub trait Search: Send + Sync {
    fn find(
        &self,
        query: String,
        #[default = 10] limit: i64,
        #[default = None] cursor: Option<String>,
        #[default = "title".to_string()] order: String,
        #[default(json = r#"["title", "author"]"#)] fields: Vec<String>,
    ) -> Result<Vec<String>, RpcError>;
}
```

A trait method sends every argument. To leave one out, use the generated wire client's call builder (see "Calling" below):

```rust
let wire = client_with::<BillingHttpClient>(ClientOptions::new().url(url))?;
let sent = wire.charge_call("inv-1".to_string()).send(); // `retries` is left out: the provider applies 0
```

### Wire names Rust cannot spell

A method's or parameter's wire name is its Rust name, with `r#` dropped (`fn r#type` is `type`). Four names cannot be written even as raw identifiers: `self`, `super` and `crate` as a method, parameter or field, and `Self` as a type, an error or the interface. State them with an attribute; Rust code, the call builders included, keeps the Rust name:

```rust
#[wagon(description = "names.interface.json")]
pub trait Names: Send + Sync {
    #[wire(name = "self")]
    fn self_(&self) -> Result<String, RpcError>;
    fn put(&self, #[wire(name = "self")] self_: i64, from_: String) -> Result<(), RpcError>;
    fn keep(&self, self_: i64) -> Result<(), RpcError>;
}
```

The wire carries `self` for the method and for `put`'s first parameter, and `from_` and `keep`'s `self_` as they are written: nothing is un-escaped, so an unannotated `self_` is the wire name `self_`. A struct field takes `#[serde(rename = "self")]`; a struct or enum `#[wire(name = "Self")]`, a declared error's variant `#[wire(name = "Self")]`, and the trait `#[wagon(description = "…", name = "Self")]`. For a parameter named `send` that has a default, the call builder's setter is `._send(value)`, and `.send()` dispatches; a required parameter is an argument of the `<method>_call` constructor whatever its name.

`#[wire(name = "…")]` on a method is read on a wagon with a description. On a wagon without one, a method's attributes are left to the compiler, as they always were: an attribute macro of any name works there, and `#[wire(name = …)]` with no such macro in scope is rustc's `cannot find attribute`. On a parameter it is read on every wagon.

### Type visibility

A nested wire type must be visible to the wagon's check and at least as visible as the type that holds it. A `pub` type can live in a private module. A `pub(crate)` or private type inside a `pub` wire type fails the build with rustc's own error at the field's type:

```text
error[E0446]: crate-private type `B` in public interface
error[E0446]: private type `Leaf` in public interface
```

Make the nested type as visible as its holder.

### The interface header and the version rule

A described caller sends `X-Caravan-Rpc-Interface: Billing@1.0.0`. A provider at `1.0.0` serves a caller at the same major version and the same or an older minor version; the patch is ignored. It refuses everything else at Step 5 of [`wire/wire-v2.md`](../../../wire/wire-v2.md) §4, before reading the body, with `400 interface-mismatch` and a message that names its own identity:

| The caller sends | The provider at `Billing@1.0.0` answers |
|---|---|
| `Billing@1.0.0`, `Billing@1.0.3` | The call |
| `Billing@1.1.0` | `incompatible caller version 1.1.0; provider serves Billing@1.0.0` |
| `Billing@2.0.0` | `incompatible caller version 2.0.0; provider serves Billing@1.0.0` |
| `Billing`, another name | `interface mismatch: provider serves Billing@1.0.0` |
| `Billing@1.0`, any other text after `@` | `caller version is not M.n.p; provider serves Billing@1.0.0` |
| no header | `missing X-Caravan-Rpc-Interface header; provider serves Billing@1.0.0` |

```bash
curl -s -X POST http://127.0.0.1:8080/_caravan/rpc/Billing/get \
  -H 'Content-Type: application/json' -H 'X-Caravan-Rpc-Version: 2' \
  -H 'X-Caravan-Rpc-Interface: Billing@1.1.0' -d '{"args":{"id":"inv-1"}}'
# {"ok":false,"error":{"code":"interface-mismatch","message":"incompatible caller version 1.1.0; provider serves Billing@1.0.0"}}
```

A version is three components of ASCII digits, no leading zero on a component of more than one digit, each at most `9007199254740991`. A Rust caller receives the refusal as `RpcError::Contract` with `status` `400` (for a method with declared errors, inside the catch-all).

### Generating code from a description: `include_interface!`

A crate that calls, or implements, an interface someone else described does not write the trait by hand. It takes the provider's published file, unchanged, and generates the code from it with one line in a module:

```rust
// src/lib.rs
pub mod billing {
    caravan_rpc::include_interface!("billing.interface.json");
}
```

The code this generates declares the interface: it may provide and serve it, as a hand-written `#[wagon]` trait may, even if this crate only calls it. Code that only calls an interface declared elsewhere writes `caller`:

```rust
pub mod billing {
    caravan_rpc::include_interface!("billing.interface.json", caller);
}
```

A caller can only call. It is generated and checked against the file in the same way, registers the interface with the file's version, and has the client, the call builders and the outbound transport; it has no server handler and does not implement `caravan_rpc::Servable`, so `provide`, `Serve::interface`, `Mount::interface` and `FunctionAdapter::interface` do not compile for it. A role that names it is refused `no-provider`. A trait written by hand with `#[wagon]` is always a declaration; `#[wagon(caller)]` is refused.

The path is a string literal relative to the source file that holds the call (here `src/billing.interface.json`); an absolute path is refused. The build tracks the file, so replacing it alone rebuilds the crate, and code that no longer agrees with it fails to compile. The macro expands, inside that module, to:

- each named struct, deriving `Debug`, `Clone`, `PartialEq`, Serde's `Serialize` and `Deserialize`, and `WireShape`, with `pub` fields in the file's (sorted) order; each enum also derives `Copy`, `Eq` and `Hash`. The types are `bool`, `i64`, `f64`, `String`, `caravan_rpc::Bytes`, `Vec<T>`, `BTreeMap<String, T>` and `Option<T>`; a field that may be left out is `#[serde(default, skip_serializing_if = "Option::is_none")] Option<T>` and is left off the wire when `None`, and a required field that may be null is `Option<T>`, sent as `null`. `Option<Box<T>>` appears only where a struct would otherwise contain itself;
- for each method that lists errors, an error enum `<Method>Error` (`ChargeError`) with `#[derive(WagonError)]`, one variant per listed error and the catch-all `Other(RpcError)`; a method that lists none returns `Result<T, RpcError>`;
- the described trait, every method an `async fn`, with the file's defaults. `#[wagon]` then gives it the client, the call builders and the server handler, exactly as for a hand-written described trait.

A provider implements the generated trait:

```rust
use billing::{Billing, ChargeError, Declined, GetError, Invoice};

struct Books;

#[async_trait::async_trait]
impl Billing for Books {
    async fn charge(&self, id: String, retries: i64) -> Result<(), ChargeError> {
        Err(ChargeError::CardDeclined {
            message: format!("card declined for {id} after {retries} retries"),
            details: Declined {
                reason: "insufficient funds".to_string(),
            },
        })
    }

    async fn get(&self, id: String) -> Result<Invoice, GetError> {
        Ok(Invoice {
            id,
            total_cents: 1250,
            note: None,
        })
    }
}
```

A caller uses the generated client, and the call builders to leave a defaulted argument out:

```rust
let billing = client_with::<dyn Billing>(ClientOptions::new().url(url))?;
let invoice = billing.get("inv-1".to_string()).await?;
println!("{} {}", invoice.id, invoice.total_cents);

let wire = client_with::<billing::BillingHttpClient>(ClientOptions::new().url(url))?;
match wire.charge_call("inv-1".to_string()).send().await {
    // `retries` was left out: the provider applied the file's default, 0.
    Err(ChargeError::CardDeclined { message, details }) => {
        println!("{message}: {}", details.reason)
    }
    Err(ChargeError::NotFound { message }) => println!("not found: {message}"),
    Err(ChargeError::Other(error)) => println!("failed: {error}"),
    Ok(()) => println!("charged"),
}
```

A generated item takes its wire name when Rust allows it and states the wire name in an attribute when it does not:

| In the file | In Rust |
|---|---|
| A method, parameter or field that is a keyword (`type`, `match`) | A raw identifier: `r#type`, `r#match` |
| A method, parameter or field `self`, `super` or `crate` | `self_`, `super_`, `crate_`, with `#[wire(name = "…")]` or `#[serde(rename = "…")]` (another `_` while the spelling is taken in its scope) |
| A type `Self`, a type named like an item of Rust's prelude (`Option`, `Box`, `Send`, …), `HashMap` or `BTreeMap`, the interface's own name, or an item `#[wagon]` adds (`BillingHttpClient`, `BillingChargeCall`) | `_` appended (`Self_`, `Option_`, `HashMap_`, `Billing_`), with `#[wire(name = "…")]` |
| An enum value (`fast`, `macro_rules`, `a-b`) | A PascalCase variant with `#[serde(rename = "…")]`: `Fast`, `MacroRules`, `AB` |
| The catch-all of an error enum, when the file declares an error `Other` | `Other_(RpcError)` |

The generator reads only a file in the exact byte form a provider's export writes. Any other file fails the build with the reader's diagnostic and `include_interface! generates code from the provider's description: use the .interface.json file the provider published, unchanged`. A description nested deeper than the Rust limit below is refused, naming the method and the parameter or result.

### Limits

- **One interface name per executable.** An executable cannot hold two described wagons with the same interface name, even if it calls only one of them, so two versions of one interface cannot be generated (or written) into one binary. Building a client refuses with `caravan-rpc: refused: setting-collision: Billing` (`client_with` returns it), and serving prints that line and exits `2`. Two different interfaces in one executable are fine.
- **Messages.** Each name appears once in its object, no text holds an unpaired surrogate, and at most 256 arrays and objects are open at once, the envelope included ([`wire/wire-v2.md`](../../../wire/wire-v2.md) §3, "JSON text"): an argument and an error's details nest at most 254 deep, a result 255. The rules hold for what is sent too. Two map keys that serialize to one name, or a value nested too deep, fail the call as `RpcError::Contract` (status `0`, `bad-argument`) before anything is sent; in a provider's answer they give the caller `500 internal` and write a line starting `caravan-rpc:` to the provider's standard error, as every `internal` error does.
- **Names serde_json keeps for itself.** An object whose first name is `$serde_json::private::RawValue` or `$serde_json::private::Number` has a hidden meaning to serde_json when any crate of your program turns on its `raw_value` or `arbitrary_precision` feature: where your type is `serde_json::Value` (or holds one), such an object then does not arrive as it was sent. With `arbitrary_precision` on, a `serde_json::Value` that holds a number cannot be sent as an argument or a result either. The SDK turns on neither; in an error's untyped details every name is a name.
- **Stack.** Where the system reports how much stack a thread has left (Linux, macOS and Windows do, WASM does not), the SDK reads and writes every message the wire allows as long as one level of your type, an array or object with all it holds without a `Box` or a `Vec`, takes at most 256 KiB of stack (a struct of 100 `Option<String>` fields takes 54 KiB without optimization and 17 KiB with it), moving to a larger stack on the same thread when the thread's own may not be enough. Your own recursion over a deep value (a derived `Debug`, `Clone` or `PartialEq` calls itself once per level too) uses the stack it is called on, and overflowing that ends the process. The larger stack comes from the `stacker` crate, which compiles a small assembly file: building for a target needs a C compiler for it, for musl too.
- **Defaults.** A parameter default whose JSON text nests more than 100 levels of `[…]` and `{…}` is refused by the build: `#[default(json = "…")]` cannot hold it. For a recursive struct that holds its children in a list, each level of the struct is two levels of JSON, so the limit is reached at 51 structs.

**Depth of typed bindings.** Along any path that starts at a parameter, a result or an error's details and follows the fields of the structs it reaches, each list, map and nullable level counts one and each struct entered counts one; a described wagon's types may nest at most 30. The limit applies to `#[wagon(description = "…")]` and to `include_interface!`; a wagon without a description is not counted. A description nested deeper stays a valid description, and other SDKs may bind it; this SDK refuses it before rustc evaluates the type:

```text
error: ../descriptions/depth-31-param.interface.json: method `take`, parameter `value`: the type nests 31 levels, counting each list, map and nullable level and each struct it enters, and Rust typed bindings support at most 30 along one path; the description is valid, but deeper than this SDK supports
```

The number is set below the Rust compiler's own limit on nested types under default settings: the server handler holds decoded arguments across an `await`, and rustc proves them `Send` one level at a time against its default recursion limit. A `Box` written by hand between levels is not counted and uses the compiler's allowance too: more than three extra boxes on a path at the limit can fail to compile with rustc's own overflow error.

The export applies the same count before it writes: for types that nest 31 levels it stops with the same sentence, naming the interface and where the path starts, creates no file, and leaves an existing file as it was. So an export never writes a description its own crate's next build refuses for depth. Types nested far deeper can stop the export build itself, with rustc's recursion-limit error (`E0275` or `E0320`) at the `#[wagon]` attribute; under default compiler settings that begins at about 32 levels for nested maps and later for other shapes (past 40 for nested lists, past 120 for structs that hold one another directly), and nothing is written then either.

The count never comes out lower than the longest path, but for one unusual shape it can come out higher. A group of structs that refer to each other holds more paths than can be searched one by one once the group is large and densely connected (about a dozen structs that each refer to all the others). Past a fixed number of search steps the SDK counts such a group by an upper bound instead, and a description whose longest path is within 30 can then be refused, with a message that says the count is a bound:

```text
the recursive types $defs.S000, $defs.S001, $defs.S002 and 11 more hold too many paths to count one by one, and by a bound on them, a path from here may nest 31 levels, counting each list, map and nullable level and each struct it enters, where Rust typed bindings support at most 30; the description is valid, but this SDK cannot show that it is within its limit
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

For a wagon without a description, `#[default = …]` is a Rust expression of the parameter's type (for a borrowed parameter, of the borrowed type), placed unchanged where the argument is left out and evaluated there, with the names in scope where it is written. `#[default(json = "…")]` is decoded at each call that leaves the argument out, as an argument is: a value the type cannot hold (`1e300` for an `f32`, `300` for a `u8`) answers `500 internal` with the reason, and `-0.0` is negative zero.

A `#[wagon]` trait may declare any supertrait and `where` clause its generated clients satisfy, such as `Send`, `Sync`, `'static`, `std::any::Any`, `Unpin` or a marker trait with a blanket implementation; a supertrait they do not implement, such as `Debug`, fails the build with rustc's errors naming the generated clients, `<Trait>HttpClient` among them. A method may have a `where` clause, except a bound `Self: Sized`, which the macro refuses: the provider is served as `dyn Trait`, on which such a method cannot be called.

The wire client's transport is private to a generated module. The module that declares the trait, and its descendants, can call the client's hidden dispatch only to the bound interface, after its caller checks, for one of the trait's own methods (with an argument map the server validates), which the trait's methods already allow; they cannot reach the transport, name another interface or name an undeclared method, and code outside the declaring module and its descendants cannot call the dispatch at all.

A credential follows Caravan's grammar, checked when it is the one selected: the `CARAVAN_RPC_TOKEN_<I>`, `tokenSetting` target or `CARAVAN_RPC_SHARED_SECRET` the client would send, or an explicit `ClientOptions::token`, must consist only of the bytes `0x21` through `0x7E` (visible ASCII; wider than RFC 6750's `b64token`, so `!` and `#` are kept). One outside it, or not valid UTF-8 in the environment, refuses the client when it is built with `token-invalid`, naming only the setting, or `token` for the explicit argument. An empty setting is unset, and an explicit empty token still sends no `Authorization` header. A `tokenSetting` may name any setting whose name matches `[A-Za-z_][A-Za-z0-9_]*`, one called `explicit` included: the SDK tells it apart from the explicit argument by type.

An interface that must stay in its process (one that returns borrowed values, say `fn peek(&self) -> &str`, or holds process-local state) is an ordinary Rust trait, without `#[wagon]`: Caravan neither provides, serves nor calls it, and the application wires it up as it would any trait. `client`, `client_with` and `try_client` answer for `#[wagon]` traits only: for any other type `client_with` returns `ClientError::NotAWagon`, `client` panics with its message, and `try_client` returns `None`.

A call that stays in process while nothing provides the interface returns an error that says so: `Billing has no provider in this process: provide one where Billing is declared, or name a remote one in CARAVAN_RPC_PEER_BILLING`.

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

let mounted = Mount::new().interface::<dyn Embedder>().build()?; // a start-up refusal comes back as BuildError::Refused (match it to read its code), not an exit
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

### Moving from an earlier build

The SDK reads and writes every message under the [JSON text rules of the wire](../../../wire/wire-v2.md), and some public types changed with that. A `#[wagon]` application that names none of these compiles as it did.

| Public item | Earlier | Now | What to change |
|---|---|---|---|
| `codec::decode_request_envelope` | gives `BTreeMap<String, Box<RawValue>>` | gives `BTreeMap<String, Box<str>>` | `&*args["x"]` for `args["x"].get()` |
| `server::ArgsMap`, so also the arguments a hand-written `server::MethodHandler` gets | a map to `Box<RawValue>` | a map to `Box<str>` | `serde_json::from_str(&args["n"])` for `serde_json::from_str(args["n"].get())` |
| `codec::ParsedOkEnvelope::ResultRaw` | holds a `Box<RawValue>` | holds a `Box<str>` | `&*raw` for `raw.get()` |
| `codec::CodecError` | two variants | a third, `NoMemory(String)`: the value needs more stack than the thread has, and the system has no memory for more | a `match` that names every variant needs `CodecError::NoMemory(message) => …`: a failure of this process, not of the value |
| `serde_json`'s `raw_value` feature | turned on by the SDK for the whole program | not turned on by the `client` feature, or with neither; the libraries behind `server` still turn it on | an application whose own types use `serde_json::value::RawValue` turns it on itself, whatever features it uses: `serde_json = { version = "1", features = ["raw_value"] }` |
| `serde_json`'s `unbounded_depth` feature | off | turned on by the SDK for the whole program | nothing: it only adds `Deserializer::disable_recursion_limit` |
| the `stacker` crate | not used | a dependency | building needs a C compiler for the target (see "Stack" under [Limits](#limits)) |

These are public but hidden from the documentation, for the code `#[wagon]` writes. Code that calls them by hand changes too:

| Hidden item | Earlier | Now | What to change |
|---|---|---|---|
| `errors::CallFailure::into_parts` | the details are an `Option<Box<RawValue>>` | an `Option<Box<str>>` | `details.as_deref()` for `details.as_ref().map(|d| d.get())` |
| `startup::Remote::dispatch_sync`, `dispatch_async` | give a `Box<RawValue>` | give a `Box<str>` | `&*reply` for `reply.get()` |
| `errors::WireErrorEncoder`, with `EncodeStructuredWireError` and `EncodeDisplayWireError` | borrow the error | borrow it mutably, to move its details out | `(&mut &mut WireErrorEncoder(&mut e)).__caravan_encode_wire_error()` for `(&&WireErrorEncoder(&e)).__caravan_encode_wire_error()` |
| `WireError::__caravan_take_details` | none | a method with a default | nothing: a hand-written `WireError` stays as it is |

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

- **Unreleased**: follows the [start-up contract](../../../wire/startup-v2.md): `run`, `Serve`, `mount::Mount`, `function::FunctionAdapter`, `client_with`; settings read once; fail-closed serving; `run_or_serve` delegates to `run`. **Breaking:** the entry points that bypassed the contract's checks are removed (see "Migrating from the unchecked entry points"). Interface descriptions: `#[wagon(description = "…")]`, `#[derive(WireShape)]`, `#[derive(WagonError)]`, `#[wire(name = "…")]`, `caravan_rpc::export` and `include_interface!` (see "Interface descriptions"). `Mount::build()` and `FunctionAdapter::build()` return `BuildError`, not a bare `StartupRefusal`; read a refusal's `code`, `names` or `line()` through `BuildError::Refused(r)` or `.refusal()`. **Breaking:** `WagonMetadata` is `#[non_exhaustive]` and gained `version`; it can no longer be built with a struct expression outside the crate (read its fields instead).
  - **Breaking:** every message follows the wire's JSON text rules, and arguments, results and details are handed over as `Box<str>`, not `Box<RawValue>`. `CodecError` has a new variant, and `serde_json`'s `raw_value` is no longer turned on for you (see "Moving from an earlier build").
  - **Breaking:** `#[wagon(local)]` and `#[wagon(identity)]` are retired and fail the build: every wagon can be called across processes. For an interface that must stay in its process, remove `#[wagon]` and use an ordinary trait; to keep it a wagon, give it a wire-compatible contract and write `#[wagon]`. `WagonMetadata` no longer has `local_only`, the `local-only` refusal is gone, `ClientError::NoProvider` is gone (a type that is not a `#[wagon]` trait is `ClientError::NotAWagon`), and a plain trait can no longer be provided.
  - **Breaking:** `provide`, `Serve::interface`, `mount::Mount::interface` and `function::FunctionAdapter::interface` require the new bound `caravan_rpc::Servable`, which holds for `dyn Trait` of a `#[wagon]` trait and of `include_interface!` without `caller`, and cannot be implemented by hand. A generic helper over `provide` writes `T: ?Sized + caravan_rpc::Servable + Send + Sync + 'static`; one over a serving type writes `T: ?Sized + caravan_rpc::Servable + 'static`.
  - `include_interface!("…", caller)` generates a caller of an interface declared elsewhere: it can only call (see "Generating code from a description").
- **0.1.1**: peer-mode self-call guard; `CARAVAN_BLOB_BACKEND` explicit marker; `try_client::<T>()` skips the HTTP factory when serving as `peer-<T>`. SDK version bumped alongside Python 0.1.1 for matching wire-protocol semantics.
- **0.1.0**: first functional release. `#[wagon]` proc-macro, axum HTTP adapter, Lambda Function URL client + server (M7), resource adapters (M4-cloud), `run_or_serve` entry contract (M2 Path B).
- **0.0.x**: crates.io name reservation placeholders.

See [development_plan.md](https://github.com/paulxiep/caravan/blob/main/docs/development_plan.md) for the full milestone history.

## License

Apache-2.0. See [LICENSE](LICENSE).
