# Caravan RPC Start-up Contract — Version 2

**Protocol identity:** `build.caravanserai.rpc`
**Wire major version:** `2`
**Status:** Authoritative for Wire 2 SDKs, for hosts that start a Caravan process, and for the start-up vectors.

[`wire-v2.md`](wire-v2.md) defines what crosses the wire. This document defines what a process does before and around it: which settings it reads, when it reads them, what it serves, where it listens, which credentials it demands, how a caller finds a callee, how it starts and stops, and how it refuses to start. The settings are part of the RPC protocol, so this document carries the protocol's major version.

---

## 1. Scope and readers

| Reader | Uses |
|---|---|
| An SDK (Go, JVM, Python, Rust, TypeScript) | Every section. The resolver's choices are fixed by the shared vectors (§12). |
| A host that starts a process (a compiler, Compose, a container platform, a function platform) | Settings (§3), roles (§5), binding (§6), authentication (§7), lifecycle and exit status (§9), refusal codes (§11). |
| A caller with no SDK | Names (§2); the caller's settings in §3 (`CARAVAN_RPC_PEER_<S>`, `CARAVAN_RPC_TOKEN_<S>`, `CARAVAN_RPC_SHARED_SECRET`); the caller's token order (§7.2); the request address (§8); and the wire itself (`wire-v2.md`). |

Not covered: the interface description format ([`interface.md`](interface.md)), the interface version rule (`wire-v2.md` §2 and Step 5), and how a host provisions credentials. How a description that is invalid or disagrees with the code refuses start-up is checks 15 and 16 (§4.3).

**Status by SDK.** The Go, JVM, Python, Rust and TypeScript SDKs follow this contract. The Rust SDK checks an interface description when the program is built, and the Go, JVM and TypeScript SDKs generate their modules from one, so checks 15 and 16 (§4.3) are Python's only. Check 17 is the JVM SDK's only. The Go, JVM and TypeScript SDKs have no serve command and no function adapter, and they refuse to call a `function` callee, whose request they cannot sign.

---

## 2. Names

An interface name matches `^[A-Z][A-Za-z0-9]*$`. Per-interface settings use its **setting suffix**: ASCII upper snake case, aware of acronyms.

* Insert `_` before an upper-case letter that follows a lower-case letter or a digit, or that follows an upper-case letter and precedes a lower-case letter; then upper-case every letter.

| Interface | Suffix |
|---|---|
| `Embedder` | `EMBEDDER` |
| `VectorReader` | `VECTOR_READER` |
| `LLMExtraction` | `LLM_EXTRACTION` |
| `HTTPClient`, `HttpClient` | `HTTP_CLIENT` (a collision) |
| `S3BlobStore` | `S3_BLOB_STORE` |
| `GetHTTPResponseCode` | `GET_HTTP_RESPONSE_CODE` |

Rules:

* **Collisions.** Two known interfaces with one suffix are refused with `setting-collision`, naming both. Two distinct wagons with the same interface name (for example two classes in different modules) are refused the same way, naming that interface.
* **Empty equals unset**, for every setting in this document.
* **Reserved names.** Every `CARAVAN_RPC_*` name, and `PORT` as the listen port, mean what this document says. Other names (for example a setting named by `tokenSetting`) belong to the application.

---

## 3. Settings

`<S>` is an interface's setting suffix (§2).

| Setting | Read by | Grammar | Default | Scope |
|---|---|---|---|---|
| `CARAVAN_RPC_ROLE` | every process | §5 | none: run `main` only | dispatch |
| `CARAVAN_RPC_PEER_<S>` | callers of `<I>` | an `http` or `https` base address: scheme, host, optional port, optional trailing `/`; no path, query or fragment; a bracketed host must be a valid IPv6 address | unset | dispatch |
| `CARAVAN_RPC_PEERS` | callers | a JSON object of interface name → entry (§8) | `{}` | dispatch |
| `CARAVAN_RPC_TOKEN_<S>` | callers and servers of `<I>` | visible ASCII, bytes `0x21`–`0x7E` (§7.4) | unset | dispatch |
| `CARAVAN_RPC_SHARED_SECRET` | callers and servers | visible ASCII, bytes `0x21`–`0x7E` (§7.4) | unset | dispatch |
| `CARAVAN_RPC_AUTH` | servers | `bearer`, `none` or `provider` | `bearer` (process), `provider` (function adapter) | dispatch |
| `PORT` | standalone servers | decimal `1`–`65535`, no leading zero | unset | dispatch |
| `CARAVAN_RPC_BIND_ADDR` | standalone servers | `host:port`; an IPv6 host in brackets (`[::]:9000`), and what is between the brackets must be a valid IPv6 address in RFC 4291 text form | unset | dispatch |
| `CARAVAN_RPC_MAX_BODY_BYTES` | servers | a positive decimal integer | `4194304` (4 MiB) | transport |
| `CARAVAN_RPC_LAMBDA_INTERFACE`, `CARAVAN_RPC_LAMBDA_IMPL`, `CARAVAN_RPC_LAMBDA_INTERFACE_MODULE` | the Python function adapter only | names an interface, `module:Class`, and a module | unset | adapter bootstrap |

Provider credential chains (for example the AWS credentials a function caller signs with) are outside the snapshot and may refresh.

---

## 4. Resolution

Each SDK has a **pure resolver**. It performs no I/O.

| Input | Meaning |
|---|---|
| `settings` | The process settings, read **once** (§4.1). |
| `runtime` | `process`, or `function` when the process entered through the SDK's function adapter (Python: `caravan_rpc.lambda_handler`). |
| `phase` | `client`: the caller checks, run at each `client(I)`. `serve`: the serving checks, run when serving begins (`run`, `serve`, mounting, the function adapter); they repeat the caller checks. |
| `registrations` | Every wagon known in that phase: `{interface, provided, version}`. A wagon is known when it is declared (for example `@wagon`), whether or not it is provided. |
| `explicit` | Arguments in code (§4.2). |
| `serving` | Phase `client` only: the interfaces the process serves now, or nothing before serving has begun (§8). |

The output is a **snapshot** or a **refusal** `{code, names}`.

### 4.1 Read once

The settings are read at the first of `run`, `serve`, mounting, the function adapter or `client()`, and never again. A later change to the environment is not seen by anything in that process. Registrations are read at each phase, so:

* a `provide` made after the first `client()` is served;
* a wagon declared after a client was built is checked at serve time: one whose setting suffix collides is refused then.

A function adapter's bootstrap settings (§3) say whether the process is a function at all. Checking for them does not read the settings.

*SDK note (Python):* importing `caravan_rpc.lambda_handler` reads nothing unless `CARAVAN_RPC_LAMBDA_INTERFACE` and `CARAVAN_RPC_LAMBDA_IMPL` are present. When they are, the import is the function's cold start: it reads the settings, runs the serving checks and, on a refusal, writes the refusal line (§9.3) and raises, so the import fails. A process that only imports the adapter's factory reads its settings at its own first `run`, `serve`, mount or `client()`.

### 4.2 Explicit arguments

Arguments in code win over settings **for their own object only**; they never change the snapshot.

| Argument | Wins over |
|---|---|
| `client(I, url=…)` | `PEER_<S>`, the table and self-dispatch (§8). |
| `client(I, token=…)` | the caller's token order (§7.2). A non-empty token follows the credential grammar (§7.4); an empty one sends no `Authorization` header. |
| `client(I, timeout=…)` | the table's `timeout_ms` and the 30 s default. |
| `serve(…, port=N)`, the serve command's `--port N` | `PORT` and `CARAVAN_RPC_BIND_ADDR`. Every listen setting that is set is still validated. |
| the serve command's `--host H` | the listen host only. Without `--port`, the port still follows §6's order (`PORT`, `CARAVAN_RPC_BIND_ADDR`'s port, `8080`). |
| the serve command's `--max-body-bytes N` | `CARAVAN_RPC_MAX_BODY_BYTES`. |

### 4.3 Check order

The checks run in this order; the first that fails refuses. The refusal names every setting or interface that fails that check, sorted and without repeats.

| # | Code | Phase | Names |
|---:|---|---|---|
| 1 | `role-invalid` | both | `CARAVAN_RPC_ROLE` |
| 2 | `setting-collision` | both | interfaces |
| 3 | `peers-invalid` | both | settings |
| 4 | `indirection-unset` | both | the indirected settings |
| 5 | `auth-invalid` | serve | `CARAVAN_RPC_AUTH` |
| 6 | `auth-provider-on-http` | serve | `CARAVAN_RPC_AUTH` |
| 7 | `bind-invalid` | serve, standalone | `PORT`, `CARAVAN_RPC_BIND_ADDR` |
| 8 | `bind-missing` | serve, standalone | `CARAVAN_RPC_BIND_ADDR` |
| 9 | `bind-conflict` | serve, standalone | `CARAVAN_RPC_BIND_ADDR`, `PORT` |
| 10 | `body-limit-invalid` | serve | `CARAVAN_RPC_MAX_BODY_BYTES` |
| 11 | `no-provider` | serve | interfaces |
| 12 | `token-missing` | serve | interfaces |
| 13 | `token-invalid` | both | settings, or `token` for the explicit argument |
| 14 | `type-unsupported` | serve (boot) | interfaces |
| 15 | `description-invalid` | serve (boot) | interfaces |
| 16 | `description-mismatch` | serve (boot) | interfaces |
| 17 | `signals-unavailable` | serve (boot), standalone | interfaces |

Checks 5–12 run only when something is served; a process with no role that serves nothing reads no serving setting. Check 13 applies the credential grammar (§7.4) to each selected, non-empty bearer credential: at the caller, the one each client being built would send, an explicit `token` argument included; at serve, each served interface's token, and the caller's for any explicit client. An SDK registers no provider for a generated caller (Go: `caravan-gen-go --caller`; Rust: `include_interface!("…", caller)`; Python: a class written by `describe generate`; TypeScript: `caravan-rpc generate --caller`), so a process that holds an interface only as a caller is refused by check 11 when its settings ask it to serve it. Check 14 is the SDK's type binding of every served interface and every split callee, run at boot after the resolver.

Checks 15 and 16 belong to an SDK that compares code with its description when the process starts (Python). An SDK that makes that comparison when the program is built (Rust) reports a disagreement as a build error and never emits these two codes; neither does one whose modules are generated directly from the description (Go, and TypeScript, whose generated modules also refuse to load when they do not match it).

They apply to every served interface and every split callee whose wagon names a committed interface description ([`interface.md`](interface.md)); a wagon with no description is not checked. They run at boot, after check 14 has bound the types and before a port opens, a mount is ready or a function adapter's handler is used:

* **15, `description-invalid`**: the description file is missing, is not in the exact form (any diagnostic of [`interface.md`](interface.md) §13, an unused entry included), or describes another interface.
* **16, `description-mismatch`**: the code disagrees with the file. The description derived from the code, written in the exact form, is compared with the file's bytes; any difference refuses.

The stderr line names the interfaces, as for every refusal (§9.3), for example `caravan-rpc: refused: description-mismatch: Billing`; it never carries the fault itself. Where the refusal is raised to the application (a mount, the function adapter), the fault (the diagnostic, or the difference) comes with it (Python: the `StartupRefusal`'s cause).

Check 17, **`signals-unavailable`**, belongs to an SDK that must install handlers to own the stop signals (§9.1) and may find it cannot (the JVM SDK: under `java -Xrs`, or in a run-time image without the `jdk.unsupported` module). It runs at boot, after check 16 and before the listener binds, for standalone serving that owns the stop signals (a role of `serve:` or `main+serve:`, or serving started in code), and refuses when a handler for `SIGTERM` or `SIGINT` cannot be installed, naming the served interfaces: `caravan-rpc: refused: signals-unavailable: Billing`. A mount, a function adapter and serving whose signals the application keeps (§9.2, "Signals and threads") install no handler and are never refused by it.

**A caller that never serves** is not refused. It makes the same comparison for a remote callee when it builds the client (`client(I)`), once per interface per process, and a failure there is a contract error carrying the same code (Python: `RpcContractError` with `status` `0` and `code` `description-invalid` or `description-mismatch`), not a refusal: the process keeps running and the client is not built. A local callee is not compared at the caller.

### 4.4 Snapshot

The snapshot's JSON form, which the vectors compare:

| Key | Holds |
|---|---|
| `role` | `{kind: "none" \| "serve" \| "main+serve", interfaces}` |
| `served` | the interfaces served, sorted |
| `bind` | `null`, or `{address: "host:port", from: "PORT" \| "CARAVAN_RPC_BIND_ADDR" \| "default" \| "explicit"}` |
| `auth` | `null`, or `{mode, from: "CARAVAN_RPC_AUTH" \| "default", served: {I: {from: <token setting>}}}` |
| `maxBodyBytes` | `null`, or `{value, from}` |
| `callees` | for every known wagon, how this process's plain `client(I)` reaches it (§8) |
| `clients` | for each explicit client, how that object reaches its callee |

A callee is `{mode: "local", reason: "self" | "inproc" | "unset"}`, or `{mode: "http", url, urlFrom, token: null | {from}, timeoutMs}`, or `{mode: "function", url, urlFrom, timeoutMs}`.

A callee's `token.from` is `"explicit"` for the explicit `token` argument, and otherwise the name of the setting the token comes from, except that a setting called `explicit` is written `"setting:explicit"`. Setting names never contain `:` (§8), so no two sources share a form.

---

## 5. Roles

| `CARAVAN_RPC_ROLE` | The process |
|---|---|
| unset or empty | runs `main` and serves nothing; `run(main)` returns or raises what `main` does |
| `serve:A[,B…]` | serves the named interfaces and never runs `main` |
| `main+serve:A[,B…]` | serves the named interfaces beside `main` |
| `peer-A` | an alias of `serve:A`, kept for hosts that already emit it |

Grammar: the exact lower-case prefixes above; names comma-separated, with no spaces, no empty name and no repeat; each name matches `^[A-Z][A-Za-z0-9]*$`. `peer-` takes exactly one name. Anything else is `role-invalid`.

Serving in code (`serve(A, B)`, the serve command, a mount) serves the interfaces it names, or the role's when it names none. Naming none with no role is `role-invalid`.

Under a function adapter, the adapter serves its own interface (the role's, when the adapter names none). The role is still parsed and validated (`role-invalid`), but interfaces it names that the adapter does not serve are neither served nor local. There is no listener to bind.

**Function adapter ownership.** A function adapter owns its interface while the handler it built is alive: from the moment the handler is built until it is discarded, the interface is in the active serving set (§8). Owners are counted, so two live handlers (or a handler and a listener or mount) keep the interface local until the last of them is gone.

**Providers.** A served route and a local client of the same interface call the same provider: the one registered for that interface when the call is made, not when serving began. Where an SDK lets a provider be replaced, the next call through a listener, a mount, a function adapter or a local client reaches the replacement. The serving checks still require a provider for every served interface when serving begins (`no-provider`).

---

## 6. Binding

Binding applies to a standalone process listener only. A mounted application (§10) and a function adapter bind nothing and read no listen setting.

| Case | Listen address |
|---|---|
| explicit port in code or `--port` | `0.0.0.0:<port>` (or the explicit host) |
| explicit host only (`--host`) | that host, with the port the next row would give |
| `serve:`, or serving in code | `0.0.0.0:$PORT`, else `CARAVAN_RPC_BIND_ADDR`, else `0.0.0.0:8080` |
| `main+serve:` | `CARAVAN_RPC_BIND_ADDR`, required (`bind-missing`); its port must differ from `PORT` when `PORT` is set (`bind-conflict`). `main` owns `PORT`. |

**Scope of validation.** An SDK-owned standalone listener validates every listen setting supplied, before binding, including lower-priority ones that a higher input overrides (an explicit port, or `PORT` over `CARAVAN_RPC_BIND_ADDR`): an invalid one is `bind-invalid`, before any socket opens. Nothing invalid is skipped silently. This includes `PORT` under `main+serve:`, where `main` owns `PORT` but the SDK still parses it to compare it with `CARAVAN_RPC_BIND_ADDR`. A mounted application keeps ownership of its listener: its listen settings are the application's and are neither read nor validated by the SDK.

---

## 7. Authentication

### 7.1 Modes and the server's token order

| Mode | Wire 2 Step 2 | Allowed |
|---|---|---|
| `bearer` | `Authorization: Bearer <token>` must equal the interface's token | anywhere |
| `none` | skipped | anywhere, when set explicitly |
| `provider` | the platform's caller identity must be present on the request | under a function adapter only; elsewhere `auth-provider-on-http` |

Defaults: `bearer` for a process (standalone or mounted), `provider` for a function adapter. An invalid value is `auth-invalid`.

**Fail-closed.** Under `bearer`, each served interface takes its token from `CARAVAN_RPC_TOKEN_<S>`, else `CARAVAN_RPC_SHARED_SECRET`. A server never reads a peer entry's `tokenSetting`. A served interface with neither is `token-missing`, naming it, before any socket opens.

**The shared fallback.** `CARAVAN_RPC_SHARED_SECRET` is the server's shared fallback token (Wire 2 Step 2) only when some served interface selects it. When every served interface's own token shadows it, the server does not read it: a request for an interface it does not serve gets the identical `401 unauthenticated`, whatever credential it carries.

**One `Authorization` field.** A request that carries the `Authorization` field more than once fails bearer authentication with the identical `401 unauthenticated`, whatever the values: joining repeated values with `, ` could otherwise produce a token that itself contains `, `. This holds on the standalone listener and on mounted routes.

### 7.2 The caller's token order

A caller sends, for an `http` callee, the first of:

1. the explicit `token` argument;
2. `CARAVAN_RPC_TOKEN_<S>`;
3. the peer entry's `tokenSetting`, read as the name of another setting;
4. `CARAVAN_RPC_SHARED_SECRET`;
5. nothing: no `Authorization` header.

A `function` callee sends no bearer token; the request is signed by the platform (AWS SigV4 for a Lambda Function URL).

The two orders are separate on purpose. A token reachable only through `tokenSetting` is sent by the caller, while a bearer server for the same interface refuses `token-missing`.

### 7.3 `provider` under a function adapter

`provider` trusts the platform's own authentication, checked **per request**. A Lambda Function URL event is admitted only when `requestContext.authorizer.iam` is present and non-empty; AWS sets it only when the URL's auth type is `AWS_IAM`. Without it, the adapter answers the identical `401 unauthenticated` on known and unknown interfaces, as Wire 2 Step 2 does for a missing bearer token.

Under a function adapter, explicit `bearer` needs a token as above (for a URL without IAM auth), and explicit `none` is honored.

### 7.4 The credential grammar

A credential is a token setting's value (`CARAVAN_RPC_TOKEN_<S>`, `CARAVAN_RPC_SHARED_SECRET`, or the setting a `tokenSetting` names) or the explicit `token` argument (§4.2).

**Caravan's grammar.** A selected, non-empty bearer credential consists only of the bytes `0x21` through `0x7E`, inclusive (visible ASCII). This is Caravan's own grammar: RFC 6750's `b64token` ([§2.1](https://www.rfc-editor.org/rfc/rfc6750#section-2.1)) is narrower, and Caravan still accepts punctuation such as `!` and `#`. The space, control characters, DEL (`0x7F`) and every non-ASCII character are outside it, and so is a value that is not valid UTF-8 in the process environment.

**Where it applies.** After an order selects the credential: the server's order (§7.1) for each served interface, and the caller's order (§7.2) for each client being built, an explicit `token` argument included. A credential outside the grammar is refused with `token-invalid`, which names the setting, or `token` for the explicit argument, never the value. The orders are unchanged, and these are not checked:

* a credential that is not selected: an earlier source wins, or the callee is local;
* an empty setting, which is unset (§2);
* an explicit empty `token` argument: it is selected and sends no `Authorization` header;
* a `function` callee, whose request the platform signs (§7.2).

The caller checks refuse when the client is built; the serving checks refuse before any socket opens. In a resolve (§12), the clients being built are the explicit clients, with or without arguments. JSON vectors cannot carry undecodable bytes, so each SDK tests that case with real environment bytes in a fresh process.

**Migration.** The grammar is an intentional compatibility break for some existing credentials. One that an SDK used to accept now refuses at start-up: for example a Latin-1 token such as one containing `é`, which the Python SDK sent and accepted as one byte, or a token containing a space, such as `a, Bearer b`.

---

## 8. Caller lookup

For a plain `client(I)`:

| Order | Source | Callee |
|---:|---|---|
| 1 | this process serves `I` | local, `reason: "self"`. A process never calls itself over the wire. Before serving begins, a process's role says what it will serve. Once serving has begun (a listener, a mount or a function adapter), the **active serving set** is authoritative, whatever the role says: an interface is local while some active owner serves it, and when the last owner stops (a listener closes, a function adapter's handler is discarded), it is no longer local. A role or `serve(A)` that names other interfaces does not make them local. A client's method picks its target when it is **called**, not when it is looked up, so a method saved before the serving set changed follows the current set. |
| 2 | `CARAVAN_RPC_PEER_<S>` | `http` at that address. The table entry's `tokenSetting` and `timeout_ms` still apply. |
| 3 | the `CARAVAN_RPC_PEERS` entry for `I` | per the entry, below |
| 4 | nothing | local, `reason: "unset"` |

Table entries:

| `mode` | Keys | Callee |
|---|---|---|
| `inproc` | `mode` | local, `reason: "inproc"` |
| `http` | `mode`; exactly one of `url` or `urlSetting`; optional `tokenSetting`, `timeout_ms` | `http` at `url`, or at the value of the setting `urlSetting` names |
| `function` | `mode`; exactly one of `url` or `function_url`; optional `timeout_ms` | `function` at that address |

* `lambda` is read as `function`, and `function_url` as `url`.
* `timeout_ms` is a positive integer; the default is 30000.
* `peers-invalid`: a table that is not a JSON object, a duplicate key, an entry key the mode does not allow, an unknown mode, a `urlSetting` or `tokenSetting` that does not match `[A-Za-z_][A-Za-z0-9_]*`, an address that is not a base address, an invalid `PEER_<S>`, or an invalid address named by `urlSetting`. The whole table is validated, even entries whose interface is not known and entries that `PEER_<S>` overrides.
* `indirection-unset`: a `urlSetting` or `tokenSetting` naming an unset or empty setting, for a known interface this process does not serve.
* A `PEER_<S>` for an interface the process does not know is ignored.

**Request address.** A base address names the same callee with or without its optional trailing `/`. A caller removes that `/`, if present, and then appends the absolute wire path (`wire-v2.md` §1): `http://billing:9000` and `http://billing:9000/` both give `http://billing:9000/_caravan/rpc/Billing/charge`.

---

## 9. Lifecycle

### 9.1 Standalone serving

| State | `/_caravan/health` | RPC |
|---|---|---|
| starting: bound, before the boot hook returns | `503` | `503` after authentication |
| ready | `200` | served |
| draining: after the first `SIGTERM` or `SIGINT` | `503` | new calls `503` after authentication; calls in flight complete |

* The SDK owns the listener and the signal handlers.
* After draining, with no call in flight, the process exits `0`.
* The **second delivered** stop signal exits at once with status **`128 + n`**, `n` being that second signal's number: `143` for `SIGTERM`, `130` for `SIGINT` (so `SIGTERM` then `SIGINT` exits `130`). The exact status is part of the contract and the process vectors check it.
* Delivered signals are counted apart from the drain. A drain that something else began (under `main+serve:`, `main` returning) is not a signal: a signal during it is the first, and the drain completes.
* An SDK may offer a hook that runs after the socket is bound and before ready (Go: `WithBeforeReady` / `WithRunBeforeReady`; Python: `before_ready(handle)`; TypeScript: the `beforeReady` option).

### 9.2 `main` and the role

| Role | `main` returns | `main` raises | stop signal |
|---|---|---|---|
| none | `run` returns its value | `run` raises it | the application's own handling |
| `serve:` | never runs | never runs | drain, exit `0` |
| `main+serve:` | drain, exit `0` | log, drain, exit `1` | start the drain, interrupt `main`, exit `0` once drained |

**Interrupting `main`.** Under `main+serve:`, the first stop signal starts the drain and interrupts `main`. If `main` handles the interruption and carries on, it keeps running while the server drains, until it returns or a second signal arrives, which exits at once (§9.1).

*SDK note (Python):* the interruption is an exception raised in the main thread, the way `KeyboardInterrupt` is; it derives from `BaseException`, so `except Exception` does not catch it.

*SDK note (TypeScript):* JavaScript cannot interrupt a running function, so `run` passes `main` an object `{ signal, waitForMain }`. The first stop signal aborts `signal`. A `main` that handles the interruption and carries on says so by calling `waitForMain()`, before the stop or while handling the abort; the process then also waits for it. Without that call the process exits `0` once drained, whatever `main` is doing: an ignored signal, or one `main` only looked at, does not keep the process alive.

*SDK note (Go):* Go schedules goroutines preemptively and cannot interrupt a running function synchronously, so `Run` passes `main` a `*MainContext` embedding `context.Context` with `WaitForMain()` and `OnCancel(fn func())`. The first stop signal cancels that context and runs every registered `OnCancel` callback before `Run` checks whether to wait for `main`. A `main` that wants `Run` to wait for its post-signal cleanup opts in deterministically before blocking — either by calling `WaitForMain()` upfront or by calling `WaitForMain()` inside an `OnCancel` callback; the process then also waits for `main` to return. Without either opt-in, the process exits `0` once drained, whatever `main` is doing.

*SDK note (JVM):* the interruption is `Thread.interrupt()` on the thread running `main`, and `run` passes `main` a `MainContext` with `waitForMain()` and `onStop(Runnable)`. The first stop signal begins every server's drain, then interrupts `main`, then runs every callback registered with `onStop`, on the stop's own thread, and only then does the process decide whether to wait for `main`: neither an interrupted `main` nor a callback can find the server still taking new calls. A `main` that wants the process to wait for its clean-up calls `waitForMain()` before the stop or inside an `onStop` callback; the process then also waits for `main` to return. A call made after that decision, from `main`'s own handling of the interruption for example, changes nothing: without a call in time, the process exits `0` once drained, whatever `main` is doing. A callback registered after the stop began runs at once, on the calling thread, and cannot reverse that decision. A `main` that ends by the interruption leaves the status `0`; one that is waited for and fails for another reason, a clean-up that fails as the interruption passes included, is logged and the process exits `1`. A server drained or closed from code under `main+serve:` ends that server only: it is no stop and no signal, `main` goes on, the next stop signal is the first and interrupts it, and its outcome decides the status; under `serve:`, with no `main`, it ends the process with `0`. A `main` that ends by throwing decides the status `1` as it ends: a signal that comes later changes nothing. The stop waits for every drain, for a `main` whose own end began it, and for each other `main` that asked. Inside the `main` or the before-ready hook of a run that serves, a second serving `run` on that thread raises an error before anything binds; runs on separate threads are independent. Once a stop is decided, a serving `run`, and a `serve` that owns the signals, raise an error and nothing binds. `main` may end before the server is ready: its outcome then begins the drain, and the before-ready hook is not waited for.

**Signals and threads.** An SDK can install signal handlers only where the platform lets it: in Python, in the main thread. Standalone serving started in another thread installs none; the host stops it through the serving handle (Python: `ServingHandle.drain()`), and the stop signals keep whatever handling the host gave them. The JVM SDK installs none for serving started in code with no process role whose author asks to keep the signals (`ServeOptions.withHostManagedSignals()`); the host drains or closes it through its `ServingHandle` and decides the exit.

### 9.3 Refusal

A refusal happens before any socket opens. The process writes **one line** to standard error and exits with status **`2`**:

```
caravan-rpc: refused: <code>: <name>[,<name>…]
```

A standalone server that cannot install its stop-signal handlers is refused this way (`signals-unavailable`, §4.3 check 17) rather than serve without them. *SDK note (JVM):* a JVM cannot handle a signal that was set to be ignored before it started. With `SIGTERM` ignored it is refused. With only `SIGINT` ignored it serves: that signal never reaches the process, and `SIGTERM` stops it. A shell without job control, as in a script, ignores `SIGINT` for what it starts with `&`.

Mounting and the function adapter return or raise the refusal to the application instead of exiting (Go: `*caravanrpc.StartupRefusal`, Python: `caravan_rpc.StartupRefusal`, TypeScript: `StartupRefusal`; the `Line` / `line` of each is the same text).

---

## 10. Mounted routes

Mounting adds the wire routes to an application that owns its own listener.

* `/_caravan/rpc/{Interface}/{method}` and `/_caravan/health` — every `/_caravan/` path — go to the Wire 2 core.
* Every other path, and the server's lifespan events, pass through to the application.
* The application owns the port, its routes and its shutdown. The SDK installs no signal handler and reads no listen setting.
* The SDK gives the application a handle with `ready` and `draining`. The routes are ready once mounted. They drain (health and new authenticated RPCs `503`, as in §9.1) while either of two separate inputs says so, and each is cleared only by what set it:
  * the **host's drain request**, set and cleared through the handle; a lifespan event never clears it;
  * the **lifespan drain**, set once no started lifespan is still running (the last running one has received the lifespan shutdown) and cleared when a lifespan startup completes.

  The handle's `draining` reports the combined state.
* **Ownership.** While a mount has an active owner, its interfaces are local to this process's clients (§8). Owners are counted, so when two mounts (or a mount and a listener) serve one interface it stays local until the last of them stops.
  * **One owner per lifespan.** A server may run one lifespan per event loop. Each lifespan owns the interfaces from its completed startup until it completes its shutdown, or until it ends by any other path. Stopping one lifespan leaves the others serving.
  * **The mount's own ownership** lasts from mounting until the first of: a lifespan startup completes (the lifespan owners take over), the application reports an explicit startup failure, or the mount is discarded. A server that runs no lifespan protocol therefore has the interfaces owned for as long as it keeps the mount. An application that fails on the lifespan without a startup reply leaves this ownership as it was, since servers read that as "lifespan unsupported" and keep serving.
  * After the last lifespan stops, the interfaces are not local again until another lifespan startup completes.
* Authentication is as in §7: `bearer` by default, fail-closed.
* Python: `caravan_rpc.asgi.mount(app, *interfaces)` returns one framework-free ASGI 3 middleware with a `.handle`; the mount is discarded when that middleware is garbage-collected. An `async def` wagon method is awaited on the application's own event loop; a plain `def` method runs in a worker thread.
* TypeScript: `mount(wagons)` returns an object with a `fetch` handler, a `node:http` request handler, `ready`, `draining`, `drain()` and `close()`. Each handler takes the `/_caravan/` paths and leaves every other request to the application. Node has no lifespan protocol, so the mount itself is the one owner, from mounting until `close()`.
* Go: `Mount(wagons...)` returns a `*Mounted` implementing `http.Handler` with `Wrap(next)`, `Matches(path)`, `Ready()`, `Draining()`, `SetReady(bool)`, `SetDraining(bool)`, `Drain(bool...)` and `Close()`. `ServeHTTP` handles every `/_caravan/` path and answers `404` for other paths without reading the body, while `Wrap(next)` delegates every other path directly to `next`. Go's `net/http` has no lifespan protocol, so the mount itself is the one owner, from mounting until `Close()`.
* JVM: `mount(wagons...)` returns a `Mounted`, a `com.sun.net.httpserver.HttpHandler` registered at `Mounted.CONTEXT` (`/_caravan/`), with `ready()`, `draining()`, `drain()`, `resume()` and `close()`. The JDK's HTTP server has no lifespan protocol, so the mount itself is the one owner, from mounting until `close()`.
* Paths are matched below the ASGI `root_path`: with `root_path` `/api`, the wire routes are `/api/_caravan/…`. `root_path` is removed from `path` only when `path` starts with it.
* A repeated request field is combined with `, ` as HTTP allows, never reduced to one of its values. A repeated `Authorization` fails bearer authentication (§7), and repeated `Content-Length` values must agree (`400 bad-request` otherwise); values that agree are accepted. The standalone listener does the same.
* **The HTTP layer's boundary.** An SDK's HTTP layer may reject a malformed request before wire dispatch with its own `400`, whose body need not be a wire error envelope: for example, an HTTP server that refuses conflicting `Content-Length` values while it parses the request. Before wire dispatch, the HTTP layer may also return its own `400` for repeated `Content-Length` values that agree, whether received as separate field lines or combined into one list. A request it passes on is checked by the wire core as above.

---

## 11. Refusal codes

| Code | Meaning |
|---|---|
| `role-invalid` | `CARAVAN_RPC_ROLE` does not parse, or serving was requested with nothing to serve. |
| `setting-collision` | Two known interfaces share a setting suffix. |
| `peers-invalid` | `CARAVAN_RPC_PEERS`, a `PEER_<S>`, or an address a `urlSetting` names is invalid. |
| `indirection-unset` | A `urlSetting` or `tokenSetting` names an unset or empty setting. |
| `auth-invalid` | `CARAVAN_RPC_AUTH` is not `bearer`, `none` or `provider`. |
| `auth-provider-on-http` | `provider` on a process listener, standalone or mounted. |
| `bind-invalid` | `PORT` or `CARAVAN_RPC_BIND_ADDR` is set and invalid. |
| `bind-missing` | `main+serve:` without `CARAVAN_RPC_BIND_ADDR`. |
| `bind-conflict` | `main+serve:` with `CARAVAN_RPC_BIND_ADDR` on `PORT`'s port. |
| `body-limit-invalid` | `CARAVAN_RPC_MAX_BODY_BYTES` is not a positive integer. |
| `no-provider` | A served interface has no implementation. |
| `token-missing` | A bearer-served interface has no token. |
| `token-invalid` | The selected, non-empty bearer credential is outside Caravan's grammar, the bytes `0x21`–`0x7E` (§7.4); a value that is not valid UTF-8 in the process environment is outside it. |
| `type-unsupported` | A served or split interface uses a type the SDK cannot bind to the wire. |
| `description-invalid` | A served or split interface's committed description is missing, not in the exact form, or for another interface. |
| `description-mismatch` | A served or split interface's code disagrees with its committed description. |
| `signals-unavailable` | A standalone server that owns the stop signals cannot install a handler for `SIGTERM` or `SIGINT`. A JVM started with only `SIGINT` ignored is not refused (§9.3). |

---

## 12. Vectors

[`conformance/vectors/startup.json`](../conformance/vectors/startup.json) holds the shared cases. It is strict: unknown fields, duplicate ids and unknown refusal codes are rejected.

| Key | Holds |
|---|---|
| `format` | `"build.caravanserai.rpc.startup-vectors"` |
| `wireVersion` | `2` |
| `casing` | `{interface, suffix}` |
| `resolve` | `{id, description, runtime, phase, serving?, settings, registrations, explicit?, expect}`. `serving`, in phase `client` only, lists the interfaces the process serves now; absent means serving has not begun (§8). `expect` is `{outcome: "snapshot", snapshot}`, where each top-level key given is compared deeply and keys not given are not compared, or `{outcome: "refusal", code, names}`. `explicit` holds `clients: {I: {url?, token?, timeout_ms?}}` (the clients being built, §7.4) and at most one of `serve: {interfaces?, port?, host?, maxBodyBytes?}` and `mount: {interfaces?}`. |
| `sequence` | `{id, description, runtime, settings, registrations, steps}`: several resolves in one process, in order. The settings are read at the first step, which is always a resolve, and never again. Each later step is one of `{"environment": {name: value}}` (the environment changes; an empty value unsets; every later resolve must ignore it), `{"register": [registration…]}` (adds a registration, or replaces the one with the same interface, as a later `provide` does) and `{"resolve": {phase, explicit?, expect}}`. A sequence includes a serve-phase resolve. An SDK runs it through its runtime layer, against the real environment. A JVM cannot change its own environment, so the JVM SDK runs it in a fresh child JVM started with real settings and changes the map `System.getenv()` returns (a test opened with `--add-opens java.base/java.util=ALL-UNNAMED`), reading the change back through `System.getenv` to show it took effect. |
| `process` | `{id, description, entry, args?, settings, steps, expect}`, run by the conformance runner against a start-up fixture. In a `cli` case's `args`, `{impl}` stands for the fixture's own implementation reference. |
| `pair` | `{id, description, provider: {settings}, caller: {settings}, expect: {observed: {authorization, status}, reported}}`, run by the conformance runner with a provider command and a caller command. |

Every SDK reads the `casing`, `resolve` and `sequence` cases directly and must make the same choices. A snapshot's nested shapes (§4.4) are validated strictly by the runner's parser, as the top-level keys are. The `process` and `pair` cases and their protocols are in [`conformance/startup-driver.md`](../conformance/startup-driver.md).
