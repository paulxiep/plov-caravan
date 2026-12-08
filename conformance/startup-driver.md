# Start-up process-driver protocol

The conformance runner checks the start-up contract ([`wire/startup-v2.md`](../wire/startup-v2.md)) by starting a **start-up fixture** once per process case in [`vectors/startup.json`](vectors/startup.json) and observing it from outside. The runner is only an observer: it starts the child, sends controls and signals, makes HTTP requests, and reads events, the exit status and standard error. Everything else is the SDK's own start-up path.

```
conformance-runner --startup-vectors vectors/startup.json --startup-cmd "<fixture command>" [--startup-wait 10s]
```

The Python fixture is [`drivers/python/startup_fixture.py`](drivers/python/startup_fixture.py); the Rust fixture is [`drivers/rust/src/bin/startup_fixture.rs`](drivers/rust/src/bin/startup_fixture.rs) (binary `conformance-rust-startup`).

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

The fixture also declares two more wagons so the refusal cases can name them: `LocalLedger`, local-only and provided, and `Unprovided`, never provided.

### Implementation reference

In a `cli` case's `args`, the placeholder `{impl}` stands for the implementation the serve command should load. The runner passes it through unchanged; the fixture replaces it with its own reference in its SDK's form (the Python fixture uses `startup_fixture:FixtureConformance`). The Rust SDK has no separate serve command, so its fixture parses the same arguments, provides the implementation they name and serves it through the in-code serving path, as a Rust host binary would. So every SDK's fixture runs the same cases.

### Environment

The child's environment is **only** the case's `settings` plus a minimal runtime set: `PATH` and `HOME` when the runner has them. The runner never adds a port, a listen address or a secret of its own.

### Ports

Settings and args may contain the placeholders `{port}` and `{port2}`; `{impl}` (above) is allowed in args only. The runner replaces each with a free TCP port it chose for this case. When a case expects no socket (`expect.bound` is `null`), the runner holds `{port}`, `{port2}` and `8080` open while the case runs, so a bind attempt fails visibly.

## Events (fixture → runner)

One JSON object per line on standard output, with an `event` key. Any other line on standard output is a protocol error.

| Event | Fields | When |
|---|---|---|
| `listening` | `address` (`"host:port"`), `port` (number) | the SDK has bound the socket and called the fixture's before-ready hook |
| `main-entered` | — | `main` started |
| `main-called` | `mode` (`"local"` or `"wire"`), `result` | `main` called `client(Conformance)` once; `mode` says whether the call stayed in process |
| `call-entered` | `method` | the held call (below) reached the implementation |

Standard error is free text, except that a refusal is exactly one line `caravan-rpc: refused: <code>: <names>`.

## Controls (runner → fixture)

One word per line on standard input. Vectors name steps; the fixture owns what each control does.

| Control | Effect |
|---|---|
| `release-ready` | the before-ready hook returns, so the server may become ready |
| `release-held` | the held call returns `"held"` |
| `main-return` | `main` returns |
| `main-raise` | `main` raises |

The **held call** is `Conformance.async_echo` with `text: "held"`: the fixture emits `call-entered` and does not return until `release-held`.

## Steps

Each step has exactly one action key.

| Step | Runner action |
|---|---|
| `{"wait": <event>, "fields"?: {…}}` | wait for the next such event; any field given must match |
| `{"control": <control>}` | write the control line |
| `{"signal": "SIGTERM" \| "SIGINT"}` | signal the child |
| `{"call": "held", "token": <token \| null>}` | start the held call in the background and wait for `call-entered` |
| `{"observe": "health", "status": N}` | `GET /_caravan/health` |
| `{"observe": "rpc", "token": <token \| null>, "status": N, "interface"?: I, "code"?: C}` | `POST /_caravan/rpc/<I>/ping` (default `Conformance`), with `Authorization: Bearer <token>` unless the token is `null`; `code`, if given, must be the error code |
| `{"observe": "held-call", "status": N}` | the held call's result; a `200` must be `{"ok": true, "result": "held"}` |

Controls and signals act asynchronously in the child, so a `health` or `rpc` observation **polls** until it sees the expected status or the deadline passes. Every wait has the deadline `--startup-wait`. A held call is sent once and not retried, so a case observes the server ready (`200`) before it starts one.

## Expectations

Checked once the child has exited (it must exit within the deadline after the last step):

| Key | Check |
|---|---|
| `exit` | the exit status (`128 + n` for a child ended by signal `n`) |
| `mainEntered` | whether `main-entered` was emitted |
| `bound` | `null`: no `listening` event; otherwise the port the `listening` event reports (`"{port}"`, `"{port2}"` or a literal such as `"8080"`) |
| `refusal` | `null`: no refusal line on standard error; otherwise `{code, names}` and exactly one matching line |

Every `401` body observed within one case must be identical, whether the interface is known or not and whatever the token.

The child runs in its own process group. The runner kills the group on every path that leaves a case early, and again once the case ends, so nothing the fixture started outlives it. A grandchild that keeps the child's output pipes open cannot hold the case past the deadline.
