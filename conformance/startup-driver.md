# Start-up process-driver protocol

The conformance runner checks the start-up contract ([`wire/startup-v2.md`](../wire/startup-v2.md)) by starting a **start-up fixture** once per process case in [`vectors/startup.json`](vectors/startup.json) and observing it from outside. The runner is only an observer: it starts the child, sends controls and signals, makes HTTP requests, and reads events, the exit status and standard error. Everything else is the SDK's own start-up path.

```
conformance-runner --startup-vectors vectors/startup.json --startup-cmd "<fixture command>" [--description <file>] [--startup-wait 10s]
```

`--startup-timeout` belongs to the Wire 2 modes and has no effect here.

`--description <file>` is for a provider that has a committed interface description and so serves `Conformance@<M.n.p>`, refusing the bare name. The file is read with the same strict reader as the Wire 2 modes and checked before any child starts; one that cannot be read, is malformed, or describes another interface exits `1` and starts nothing. See [Requests the runner sends](#requests-the-runner-sends) for what it changes. Given with nothing that uses it (the pair mode alone), it is a usage error and exits `2`.

The fixtures, by language:

| Language | Fixture command |
|---|---|
| Go | [`drivers/go/cmd/startup_fixture`](drivers/go/cmd/startup_fixture) (binary `conformance-go-startup`) |
| JVM | [`drivers/jvm/src/main/java/conformance/driver/StartupFixture.java`](drivers/jvm/src/main/java/conformance/driver/StartupFixture.java), started with `java -cp <classes> conformance.driver.StartupFixture` directly |
| Python | [`drivers/python/startup_fixture.py`](drivers/python/startup_fixture.py) |
| Rust | [`drivers/rust/src/bin/startup_fixture.rs`](drivers/rust/src/bin/startup_fixture.rs) (binary `conformance-rust-startup`) |
| TypeScript | [`drivers/typescript/startup_fixture.ts`](drivers/typescript/startup_fixture.ts), started with `node` directly |

The JVM fixture declares no `Unprovided` wagon. A JVM runtime learns a wagon only when it is provided or a client of it is built, and building a client runs the caller checks before `run`, so a refusal there would come from the fixture's own code and exit `1`. The case that names `Unprovided` still passes: the serving checks refuse an interface the runtime does not know as `no-provider`, the refusal that case expects.

## Invocation

For each case the runner starts a **fresh child**:

```
<fixture command> --entry <entry> [<case args>...]
```

| `entry` | The fixture |
|---|---|
| `run` | provides `Conformance` and calls the SDK's `run(main)`; the role setting decides what happens |
| `serve` | provides `Conformance` and serves it in code with no port argument |
| `cli` | runs the SDK's serve command with the case's `args` (the shape a compiler emits: `--interface Conformance --impl {impl} --port {port}`) |

The fixture also declares one more wagon so the refusal cases can name it: `Unprovided`, never provided.

`Conformance` is the reference interface of [`wire/wire-v2.md`](../wire/wire-v2.md) §6. The process cases use three of its methods: `ping` (the `rpc` observation), `async_echo` (the held call) and `echo_bytes` (`main`'s call). The fixture serves the reference implementation, changed only to hold `async_echo("held")`.

The fixture command is split on whitespace; there is no shell and no quoting. The runner appends `--entry <entry>` and the case's `args`. Signals and the exit status are those of the process the command starts, so the command must start the SDK process itself: run the interpreter or binary directly, not through a package-manager script or a shell wrapper.

On **every** entry, including `cli`, the fixture installs the SDK's before-ready hook ([`wire/startup-v2.md`](../wire/startup-v2.md) §9.1). The hook emits `listening` with the bound `address` and numeric `port`, then blocks until `release-ready`. An SDK needs such a hook to pass the process cases.

Under `main+serve:`, `main` may start before or after the server is ready; no case depends on the order.

### Implementation reference

In a `cli` case's `args`, the placeholder `{impl}` stands for the implementation the serve command should load. The runner passes it through unchanged; the fixture replaces it with its own reference in its SDK's form (the Python fixture uses `startup_fixture:FixtureConformance`). The Go, JVM, Rust, and TypeScript SDKs have no separate serve command, so their fixtures parse the same arguments, provide the implementation they name and serve it through the in-code serving path, as a host binary would. So every SDK's fixture runs the same cases.

### Environment

The child's environment is **only** the case's `settings` plus a minimal runtime set: `PATH` and `HOME` when the runner has them. The runner never adds a port, a listen address or a secret of its own.

### Ports

Settings and args may contain the placeholders `{port}` and `{port2}`; `{impl}` (above) is allowed in args only. The runner replaces each with a free TCP port it chose for this case. When a case expects no socket (`expect.bound` is `null`), the runner holds `{port}`, `{port2}` and `8080` open while the case runs, so a bind attempt fails visibly.

Runners on one host coordinate the ports they choose, so several can run at once. A case that holds `8080`, or expects its child to bind `8080`, waits while a case of another runner does the same. A runner reserves a port `p` by listening on `127.0.0.1` at `p + 1` (for `8080`, at `8081`) and greeting whoever connects.

**Port `8081` must be free.** A case that needs `8080` runs only once its runner holds `8081`; it never runs without it. While another program holds `8081`, the case waits for it until the case's wait (`--startup-wait`) runs out, then fails, saying that `8081` could not be reserved. When the program on `8081` answers with something other than a runner's greeting, the case fails at once, saying so. Either way the case's child is not started, and nothing in a case that has started is retried.

## Events (fixture → runner)

One JSON object per line on standard output, flushed at once, with a string `event`, under the JSON text rules of [`wire/wire-v2.md`](../wire/wire-v2.md) §3. Blank lines are ignored; events the runner does not know are logged and ignored; any other line fails the case.

| Event | Fields | When |
|---|---|---|
| `listening` | `address` (`"host:port"`), `port` (number) | the SDK has bound the socket and called the fixture's before-ready hook |
| `main-entered` | — | `main` started |
| `main-called` | `mode` (`"local"` or `"wire"`), `result` | `main` called `client(Conformance)` once; `mode` says whether the call stayed in process |
| `call-entered` | `method` | the held call (below) reached the implementation |

`main` emits `main-entered`, then calls `echo_bytes` with the bytes of `"pong"` on a plain `client(Conformance)` (no explicit address or token), then emits `main-called` with `result` the returned bytes decoded as UTF-8 and `mode` `"local"` when the implementation ran inside `main`'s own call (same thread or task), else `"wire"`. Decide `mode` from where the implementation actually ran, never from the settings. `main` then waits for `main-return` or `main-raise`.

Standard error is free text, except that a refusal is exactly one line `caravan-rpc: refused: <code>: <name>[,<name>…]`, the names sorted and comma-separated with no spaces ([`wire/startup-v2.md`](../wire/startup-v2.md) §9.3). No other standard-error line may begin `caravan-rpc: refused:`.

## Controls (runner → fixture)

One word per line on standard input. Vectors name steps; the fixture owns what each control does.

| Control | Effect |
|---|---|
| `release-ready` | the before-ready hook returns, so the server may become ready |
| `release-held` | the held call returns `"held"` |
| `main-return` | `main` returns |
| `main-raise` | `main` raises |

A control may arrive before the state it acts on (for example `main-raise` while `main` is still making its call): the fixture keeps it until it applies. Standard input closes when the case ends.

The **held call** is `Conformance.async_echo` with `text: "held"`: the fixture emits `call-entered` and does not return until `release-held`.

## Steps

When `expect.bound` is not `null`, the runner first waits for the `listening` event and checks its `port`; only then does it run step 1. Every HTTP step goes to `http://127.0.0.1:<that port>`. Each line the fixture writes is one JSON object, with each member once and nothing after it; an event the runner does not know is kept. A fixture writes `listening` at most once, and every `listening` line follows the rules of the [server-command protocol](#server-commands) (exactly `event`, `address` and `port`; the host `127.0.0.1` or `0.0.0.0`).

Each step has exactly one action key.

| Step | Runner action |
|---|---|
| `{"wait": <event>, "fields"?: {…}}` | the first event of that name the fixture has written since it started, whether before or after this step; if there is none yet, wait for it. Each field given must equal the event's field (JSON equality); a mismatch fails the case at once. A vector waits at most once for an event, and every event it waits on is written at most once per run |
| `{"control": <control>}` | write the control line |
| `{"signal": "SIGTERM" \| "SIGINT"}` | signal the child |
| `{"call": "held", "token": <token \| null>}` | start the held call in the background and wait for `call-entered` |
| `{"observe": "health", "status": N}` | `GET /_caravan/health` |
| `{"observe": "rpc", "token": <token \| null>, "status": N, "interface"?: I, "code"?: C}` | `POST /_caravan/rpc/<I>/ping` (default `Conformance`), with `Authorization: Bearer <token>` unless the token is `null`; `code`, if given, must be the error code |
| `{"observe": "held-call", "status": N}` | the held call's result; a `200` must be `{"ok": true, "result": "held"}` |

An absent `token` is read as `null`; vectors always write it.

Controls and signals act asynchronously in the child, so a `health` or `rpc` observation **polls** until it sees the expected status or the deadline passes. Every wait has the deadline `--startup-wait`. A held call is sent once and not retried, so a case observes the server ready (`200`) before it starts one. Because observations poll, a vector observes a passing state only while something holds it: the starting state before `release-ready`, the draining state while a held call is in flight. Every answer seen on the way, whatever its status, must be one Wire 2 allows: the response headers, the body its status calls for (the ready health body, or a whole success or error envelope with a code that belongs to the status) and the JSON text rules of [`wire/wire-v2.md`](../wire/wire-v2.md) §3. The first one that is not fails the case; a later good one does not make up for it.

### Requests the runner sends

All go to `http://127.0.0.1:<bound port>`, with redirects not followed. An observation allows 5 s per request; the held call allows three times `--startup-wait`.

| Request | Sent as |
|---|---|
| `health` observation | `GET /_caravan/health` |
| `rpc` observation | `POST /_caravan/rpc/<I>/ping`, body `{"args":{}}` |
| held call | `POST /_caravan/rpc/Conformance/async_echo`, body `{"args":{"text":"held"}}` |

Both POSTs send `Content-Type: application/json`, `X-Caravan-Rpc-Version: 2`, `X-Caravan-Rpc-Interface: <I>` (the bare interface name) and, unless the token is `null`, `Authorization: Bearer <token>`.

With `--description`, the header of every request for the interface `Conformance` (the `rpc` observation's `ping` and the held call) is the description's identity, `Conformance@<M.n.p>`, instead of the bare name. The URL path keeps the bare name, an observation of another interface (a vector's `interface`) still sends its bare name, and health is unchanged. The runner never retries with the bare name, and accepts only the answers it accepts without the flag: a provider of another major, or one that accepts only the bare name, fails the run. The result lines then name the identity, as in `PASS [startup-cmd, described Conformance@1.2.0]`.

### Vector rules

| Rule |
|---|
| `args` is given exactly for the `cli` entry; `{impl}` appears only in `args`; `{port}` and `{port2}` may appear anywhere |
| all four `expect` keys are present |
| a refusal case exits `2`, has `bound: null` and no steps; exit `2` appears only with a refusal |
| HTTP steps need a bound port |
| a step has exactly one action key |
| `fields` appears only on `wait`; `status` only on observations; `interface` and `code` only on `rpc` observations; `token` only on `rpc` observations and `call` |

## Expectations

Checked once the child has exited (it must exit within the deadline after the last step):

| Key | Check |
|---|---|
| `exit` | the exit status (`128 + n` for a child ended by signal `n`) |
| `mainEntered` | whether `main-entered` was emitted |
| `bound` | `null`: no `listening` event; otherwise the port the `listening` event reports (`"{port}"`, `"{port2}"` or a literal such as `"8080"`); checked before the steps, see above |
| `refusal` | `null`: no refusal line on standard error; otherwise `{code, names}` and exactly one matching line |

Every `401` body observed within one case must be identical, whether the interface is known or not and whatever the token.

### Exit status

| Status | Meaning |
|---|---|
| `0` | normal end, or a completed drain |
| `1` | `main` raised or failed (no role, or `main+serve:`) |
| `2` | a refusal, and nothing else |
| `128 + n` | a second stop signal; exiting with that status or dying by that signal are the same to the runner |

A fixture turns a failure of `run` into exit `1`: a language whose uncaught failure has another status (a Go panic exits `2`, a Rust panic `101`) must catch it and exit `1`. `2` is never used for anything but a refusal.

The child runs in its own process group. The runner kills the group on every path that leaves a case early, and again once the case ends, so nothing the fixture started outlives it. A grandchild that keeps the child's output pipes open cannot hold the case past the deadline.

## What a new SDK provides

A start-up fixture:

| # | Provides |
|---|---|
| 1 | One command the runner can start directly (no shell, no package-manager script), taking `--entry run\|serve\|cli` and, for `cli`, `--interface Conformance --impl <ref> --port <n>`, with `{impl}` meaning its own implementation |
| 2 | Signals that reach the SDK process, and the SDK's own exit status: `0`, `1` when `main` fails, `2` only on a refusal, `128 + n` on a second stop signal |
| 3 | `Conformance` (the reference implementation of [`wire/wire-v2.md`](../wire/wire-v2.md) §6) and the wagon `Unprovided` (never provided), in every entry |
| 4 | The SDK's before-ready hook on every entry; the hook emits `listening` with `address` and numeric `port`, then blocks until `release-ready` |
| 5 | The held call: `async_echo("held")` emits `call-entered` and returns `"held"` after `release-held` |
| 6 | In `main`: `main-entered`; a call to `echo_bytes` with the bytes of `"pong"` on a plain `client(Conformance)`; `main-called` with `result` (UTF-8) and `mode` decided from where the implementation actually ran; then a wait for `main-return` (return) or `main-raise` (raise) |
| 7 | Controls read line by line from standard input, each kept until it applies |
| 8 | Only JSON event lines on standard output, flushed per line; the refusal line, and nothing resembling it, on standard error |
| 9 | No route, setting, port or secret of its own: it reads only what the SDK reads |
| 10 | A pass of every process case: `conformance-runner --startup-vectors vectors/startup.json --startup-cmd "<fixture command>"` |
| 11 | For a provider with a committed interface description, a pass of the same cases with `--description <file>`: it serves `Conformance@<M.n.p>`. That it refuses the bare name, and every version it must, is checked by the described `--server-cmd` run, not by these cases |

A pair caller needs no SDK; what it provides is listed at the end of the next section.

## Pair cases

A pair case checks the other side of start-up: that a **caller** holding only the settings reaches a **provider** started from its own settings. The runner starts a provider and a caller as two fresh children, holds a recording relay in front of the provider, and asserts what the caller reported and what the relay saw.

```
conformance-runner --startup-vectors vectors/startup.json \
  --startup-provider-cmd "<provider command>" --startup-caller-cmd "<caller command>" [--startup-wait 10s]
```

Both commands are required, or neither; giving one alone exits 2. The runner prints `PASS [startup pair <id>]` per case, then a summary line `PASS [startup-pair]`. Commands are split on whitespace with no shell, so each command starts the process itself. `--startup-wait` bounds the provider's announcement and health wait together, and the caller's exit.

| Role | Command |
|---|---|
| Go provider | the binary `conformance-go-server` ([`drivers/go/cmd/server`](drivers/go/cmd/server)); it serves `Conformance` at `1.2.0` with its description |
| JVM provider | [`drivers/jvm/src/main/java/conformance/driver/Server.java`](drivers/jvm/src/main/java/conformance/driver/Server.java), started with `java -cp <classes> conformance.driver.Server` directly; it serves `Conformance` at `1.2.0` with its description |
| Python provider | [`drivers/python/server.py`](drivers/python/server.py); [`drivers/python/described/server.py`](drivers/python/described/server.py) serves `Conformance` at `1.2.0` with its description |
| Rust provider | the binary `conformance-rust-server` ([`drivers/rust/src/bin/server.rs`](drivers/rust/src/bin/server.rs)); the binary `conformance-rust-described-server` ([`drivers/rust/src/bin/described_server.rs`](drivers/rust/src/bin/described_server.rs)) serves `Conformance` at `1.2.0` with its description |
| TypeScript provider | [`drivers/typescript/server.ts`](drivers/typescript/server.ts), started with `node` directly; it serves `Conformance` at `1.2.0` with its description |
| Go caller | the binary `conformance-go-startup-caller` ([`drivers/go/cmd/startup_caller`](drivers/go/cmd/startup_caller)), which uses only the SDK and the settings |
| JVM caller | [`drivers/jvm/src/main/java/conformance/driver/StartupCaller.java`](drivers/jvm/src/main/java/conformance/driver/StartupCaller.java), started with `java -cp <classes> conformance.driver.StartupCaller` directly, which uses only the SDK and the settings |
| Python caller | [`drivers/python/startup_caller.py`](drivers/python/startup_caller.py), which uses only the SDK and the settings |
| TypeScript caller | [`drivers/typescript/startup_caller.ts`](drivers/typescript/startup_caller.ts), started with `node` directly, which uses only the SDK and the settings |
| Caller with no SDK | [`testdata/node_caller/caller.ts`](testdata/node_caller/caller.ts), which follows the public specification alone; [`strict.ts`](testdata/node_caller/strict.ts) beside it checks the wire's JSON rules |

The provider is any command that serves `Conformance` according to its settings and follows the [server-command protocol](#server-commands): it announces `listening` once it has bound its port. Each case gives it no role and no shared secret.

[`described-matrix.sh`](described-matrix.sh) holds the combinations that are run: the Go, JVM and TypeScript callers, each against the five providers that serve `Conformance` with its description, and checks that every pair case ran for each. `sh conformance/described-matrix.sh startup RUNNER VECTORS COMMANDS` runs them, given how each program is started.

### Cases

The `pair` section of [`vectors/startup.json`](vectors/startup.json) holds the cases:

```json
{
  "id": "pair-token-from-settings",
  "description": "…",
  "provider": {"settings": {"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}},
  "caller":   {"settings": {"CARAVAN_RPC_PEER_CONFORMANCE": "http://127.0.0.1:{peer}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}},
  "expect": {
    "observed": {"authorization": "Bearer t", "status": 200},
    "reported": {"outcome": "ok", "result": "pong"}
  }
}
```

| id | Caller settings | `observed` | `reported` |
|---|---|---|---|
| `pair-token-from-settings` | address and token `t` | `Bearer t`, `200` | `ok`, `"pong"` |
| `pair-token-wrong` | address and token `wrong` | `Bearer wrong`, `401` | `error`, `auth`, `401`, `unauthenticated` |
| `pair-token-absent` | address only | `null`, `401` | `error`, `auth`, `401`, `unauthenticated` |
| `pair-peer-trailing-slash` | address ending in `/`, and token `t` | `Bearer t`, `200` | `ok`, `"pong"` |

The relay checks the exact request path, so a caller that does not remove the trailing `/` before appending the wire path ([`wire/startup-v2.md`](../wire/startup-v2.md) §8, "Request address") fails the last case.

| Placeholder | Allowed in | Meaning |
|---|---|---|
| `{port}` | provider settings only; must appear in `PORT` or `CARAVAN_RPC_BIND_ADDR` | a free port the runner chose; the runner polls `GET http://127.0.0.1:{port}/_caravan/health` until it answers ready as Wire 2 defines it (`200` with `{"ok": true}`) |
| `{peer}` | caller settings only; must appear at least once | the port of a recording relay the runner holds in front of the provider |

### Caller protocol

The same for every caller, whether an SDK's or one with no SDK.

| Item | Rule |
|---|---|
| Arguments, input | none added by the runner; standard input is empty (reads give end-of-file) |
| Environment | the case's `caller.settings`, plus `PATH` and `HOME` |
| The call | exactly one: `Conformance.async_echo` with `text: "pong"` (wire body `{"args":{"text":"pong"}}`). No retry |
| Standard output | exactly one JSON line in the outcome vocabulary of [`wire/wire-v2.md`](../wire/wire-v2.md) §7, without `id`: `{"outcome":"ok","result":<json>}` or `{"outcome":"error","category":"auth\|contract\|remote\|transport","status":<HTTP status or 0>,"code":"<code or empty>","message":"<text>"}` |
| Standard error | free text |
| Exit | `0` once the line is written, whatever the outcome; `2` for unusable settings (no address, or settings refused before the call is made); anything else is a crash. There is no catch-all: an unexpected failure must crash, not be reported as `transport` |

### Assertions

The caller is never told what to expect. The runner asserts, in this order:

1. the caller exited `0` and wrote exactly one line (blank lines are ignored), which decodes strictly;
2. the relay saw exactly one exchange: `POST /_caravan/rpc/Conformance/async_echo`, with exactly the `Authorization` value in `expect.observed` (no `Authorization` field when it is `null`), the relayed body exactly `{"args":{"text":"pong"}}`, and a response with the status `observed.status` that is whole and one Wire 2 allows, as for every observed answer above, with the result `"pong"` when it is `200`;
3. each key given in `expect.reported` equals the line's (`message` is never compared).

The relay comes before the report, so a wrong request is named as the cause of a wrong outcome.

| Vector rule |
|---|
| `id`, `description`, `provider.settings`, `caller.settings`, `expect.observed` and `expect.reported` are all present; unknown keys are rejected. A vector file used only for process cases may leave out `pair`; when present it holds at least one case, and pair mode needs it |
| No required string is `null`: a settings value, `reported.category` and `reported.code` are JSON strings, and so are `category`, `code` and `message` on the caller's line |
| `observed.authorization` is always written: a string, or `null` for no field; `observed.status` is an HTTP status |
| `reported` is `{"outcome": "ok", "result": …}`, or `{"outcome": "error", "category", "status", "code"}` with `status` `0` or an HTTP status; it never carries `message` |

A provider that exits before it has announced `listening`, or before it is healthy, fails the case at once, with its exit status; one that exits later, before the case ends, fails it too. The runner kills both process groups on every path.

### What a pair caller provides

| # | Provides |
|---|---|
| 1 | Settings only: the address from `CARAVAN_RPC_PEER_CONFORMANCE` and the token from the settings, with no argument, no file and nothing taken from the provider |
| 2 | Exactly one call, `Conformance.async_echo` with `text: "pong"`, and no retry |
| 3 | Exactly one JSON line on standard output, in the outcome vocabulary above |
| 4 | Exit `0` once the line is written, whatever the outcome; `2` for unusable settings |
| 5 | No catch-all: an unexpected failure crashes instead of being reported as `transport` |

## Server commands

Every server the runner starts follows one protocol: the provider of a pair case (`--startup-provider-cmd`), the server of `--server-cmd`, and the server side of `--pair`. Before the runner opens any connection to the server's port, it waits for the server to say that it holds that port. While the server holds the port, no other process can listen there, so every request the runner sends reaches this server. An answer from another process that held the port first never counts for the server.

| Item | Rule |
|---|---|
| Listening | Once the SDK has bound the socket, from its before-ready hook ([`wire/startup-v2.md`](../wire/startup-v2.md) §9.1), the server writes `{"event": "listening", "address": "<host>:<port>", "port": <port>}` as its **first** line on standard output, flushes it, and goes on serving. The fixtures' `listening` event is the same line. |
| Port | `port` is a JSON integer, and equals the port the runner assigned; the `address` names the same port. The line is one JSON object with exactly the members `event`, `address` and `port`, each once, and nothing after it. |
| Address | `<host>:<port>`, the host `127.0.0.1` or `0.0.0.0` and the port in decimal: the runner connects to `127.0.0.1`. A server bound at `127.0.0.1` holds the port there against every other listener on every system; one bound at `0.0.0.0` does on Linux, while some other systems let a second program bind `127.0.0.1` beside it. Another loopback address (`127.0.0.2`, `::1`) is refused, because the runner's connections do not reach it. |
| Then | The runner polls `GET /_caravan/health` until the server answers ready, and only then runs the case. An answer on the way that Wire 2 does not allow fails it at once. |
| Standard output after the line | Free; the Wire 2 modes copy it to the runner's standard error. |
| Failure | A server that exits first, writes another line first, writes a line with other fields or another port or address, or writes nothing within the start-up wait (`--startup-timeout` for the Wire 2 modes, `--startup-wait` for pair cases), fails the case with that reason. There is no fallback. |

The Wire 2 modes give the server `PORT` and `CARAVAN_RPC_BIND_ADDR` (`127.0.0.1:<port>`) for the port the runner chose, `CARAVAN_RPC_SHARED_SECRET`, `CARAVAN_RPC_MAX_BODY_BYTES` and `CARAVAN_CONFORMANCE_DOWNSTREAM_URL`, beside the runner's own environment. The Go server (`conformance-go-server`), the Python servers ([`drivers/python/server.py`](drivers/python/server.py), [`drivers/python/described/server.py`](drivers/python/described/server.py)), the Rust servers (`conformance-rust-server`, `conformance-rust-described-server`), the TypeScript server ([`drivers/typescript/server.ts`](drivers/typescript/server.ts)), and the JVM server ([`drivers/jvm/src/main/java/conformance/driver/Server.java`](drivers/jvm/src/main/java/conformance/driver/Server.java)) each install a before-ready hook that writes the line.

**Changed for third-party server drivers.** Before this protocol, a server command only had to serve `Conformance`. A server driver written for the earlier runner now fails with "announced no listening": install the SDK's before-ready hook and write the line above from it. `--server-url`, which points the runner at a server it does not start, is unchanged.
