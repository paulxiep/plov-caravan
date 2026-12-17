# caravan-rpc for TypeScript and JavaScript

The TypeScript and JavaScript SDK of [Caravan](https://github.com/paulxiep/caravan). A wagon's interface is stated once, in an [interface description](https://github.com/paulxiep/caravan/blob/main/wire/interface.md) (`billing.interface.json`); this package generates the TypeScript or JavaScript module that code uses for it, calls the wagon in process or over the wire, and serves it.

## What works now

| Works | Not in the package yet |
|---|---|
| `caravan-rpc check` and `caravan-rpc format`: read a description with every rule of the format, print its identity and digest, or the one diagnostic of its first fault | A function adapter: serving a wagon as a cloud function |
| `caravan-rpc generate`: the types, the declared errors and the wagon's value, as TypeScript, or as JavaScript (`.js` or `.mjs`) with its declarations; `--check` for CI | Calling a function address (`mode: "function"`), whose requests the platform must sign |
| `provide` and `client`: call a wagon in process, or over the wire ([Wire 2](https://github.com/paulxiep/caravan/blob/main/wire/wire-v2.md)) at the address the settings or the code give | |
| `run`, `serve` and `mount`: serve a wagon over HTTP, as the role setting says, in code, or in a server of your own | |
| Listing: `caravan wagons` lists the wagons a project's generated modules declare | |

A generated module carries its description's content and checks, as it loads, that the content is the description it was generated from.

Node 26 or later. The package is ES modules only, and so is every module it generates.

## Which form

Pick the form by the package that holds the module, that is, by its nearest `package.json`:

| That package | Generate | Files |
|---|---|---|
| TypeScript in an ES module package (`"type": "module"`) | `caravan-rpc generate` | `billing.caravan.ts` |
| JavaScript in an ES module package (`"type": "module"`, or no `"type"`) | `caravan-rpc generate --js` | `billing.caravan.js`, `billing.caravan.d.ts` |
| JavaScript or TypeScript in a CommonJS package (`"type": "commonjs"`, which `npm init` may write) | `caravan-rpc generate --mjs` | `billing.caravan.mjs`, `billing.caravan.d.mts` |

- **JavaScript under `"type": "commonjs"`.** Node reads a `.js` file there as CommonJS and refuses the `--js` module. A `.mjs` file is an ES module wherever it is: a CommonJS file loads it with `require("./billing.caravan.mjs")` (Node allows `require` of a module with no top-level `await`), and an ES module imports it.
- **TypeScript under `"type": "commonjs"`.** The compiler takes a `.ts` file there for CommonJS, and with `verbatimModuleSyntax` it refuses the `.ts` form's `import` and `export` (TS1295, TS1287). Generate `--mjs` and compile against the `.d.mts`: a `.cts` file, or a `.ts` file of that package, writes `import billing = require("./billing.caravan.mjs");` under `verbatimModuleSyntax`, or `import { Billing } from "./billing.caravan.mjs";` without it. The compiler does not copy a `.mjs` file: with `outDir`, copy the generated one there. Or set `"type": "module"`.
- `--mjs` writes the bytes `--js` writes, but for the first line, and its marker states the form `"js"`. Nothing is read from `package.json`: the form is the flag given, so editing a `package.json` never renames or replaces a generated module.

## Install

Until a release carries this version, build the package from a checkout and install its tarball:

```sh
cd rpc/typescript
pnpm install --frozen-lockfile --ignore-scripts
pnpm run build
pnpm pack                                   # writes caravan-rpc-0.0.1.tgz
cd /path/to/your/project
pnpm add /path/to/caravan-rpc-0.0.1.tgz
```

The package has no runtime dependency. For the TypeScript and `--js` forms the project is an ES module package: `pnpm add` in an empty directory writes a `package.json` without `"type": "module"`, so add it.

## Check and format a description

```sh
pnpm exec caravan-rpc check billing.interface.json audit.interface.json
# Billing@2.0.0 sha256:a51f7ec805674ad588dd1921a17bdf6ce0239d305e09189d994ed93101b30ac9 billing.interface.json
# Audit@1.0.0 sha256:a094a49678925e40dabf358725490f9fc3dba66bff064803e41e4eff1420a98e audit.interface.json

pnpm exec caravan-rpc format billing.interface.json > formatted.json
```

A refused file gives one diagnostic on standard error, as the conformance kit writes it:

```text
billing.interface.json:1:2: line-ending: lines end in LF only; remove the CR (the format command rewrites the file) (expected "\n")
```

`format` prints the exact bytes of a file whose only faults are in its byte form (a byte-order mark, CR LF line endings, indentation, key order and the like), and refuses any other file with its diagnostic.

**Git on Windows.** Git for Windows may check files out with CR LF line endings (`core.autocrlf`). A description in that form is refused, and `generate --check` calls a module in that form different. These lines in `.gitattributes` keep the descriptions and the generated modules as they are written; the third keeps `git status` from listing the file itself as modified:

```text
*.interface.json text eol=lf
*.caravan.* text eol=lf
.gitattributes text eol=lf
```

**No command of this package writes a description.** Every tool that writes one must hold an exclusive `flock` on the description lock ([`conformance/describe/README.md`](https://github.com/paulxiep/caravan/blob/main/conformance/describe/README.md)), which Node cannot take. To rewrite a file in place, use the conformance kit's `describe format --write <file>` or the Python SDK's `python -m caravan_rpc.describe format --write <file>`.

Exit status: `0` done, `1` a file is at fault, `2` a usage error or a file that cannot be read or written.

## Generate a module

```sh
pnpm exec caravan-rpc generate billing.interface.json            # billing.caravan.ts
pnpm exec caravan-rpc generate --js billing.interface.json       # billing.caravan.js and billing.caravan.d.ts
pnpm exec caravan-rpc generate --mjs billing.interface.json      # billing.caravan.mjs and billing.caravan.d.mts
pnpm exec caravan-rpc generate --caller audit.interface.json     # a module that can only call
pnpm exec caravan-rpc generate --check billing.interface.json    # in CI: writes nothing
```

The module is written beside its description and takes its name. Import it as any module of your project. Code that is compiled imports `"./billing.caravan.js"`, as below; when Node runs the `.ts` files itself, the import is `"./billing.caravan.ts"`. TypeScript resolves the import with `moduleResolution` set to `node16`, `nodenext` or `bundler`.

```ts
import { type BillingProvider, CardDeclined } from "./billing.caravan.js";

export const billing: BillingProvider = {
  charge({ customerId, amountCents, currency }) {
    if (amountCents > 10_000) throw new CardDeclined("declined", { details: { reason: "limit" } });
    return { amountCents, id: `${currency}-1` };
  },
  async refund() {},
};
```

In JavaScript, with `--js`, the `.d.ts` beside the module types the same names:

```js
import { CardDeclined } from "./billing.caravan.js";

/** @type {import("./billing.caravan.js").BillingProvider} */
export const billing = {
  charge({ customerId, amountCents, currency }) {
    if (amountCents > 10_000) throw new CardDeclined("declined", { details: { reason: "limit" } });
    return { amountCents, id: `${currency}-1` };
  },
  async refund() {},
};
```

The examples here use [this `billing.interface.json`](https://github.com/paulxiep/caravan/blob/main/conformance/consumers/typescript/billing.interface.json). For an interface `Billing` the module exports:

| Name | What it is |
|---|---|
| `Billing` (type) | What a caller calls: each method takes one object of named arguments and returns a `Promise`. A method with no parameters takes no argument; when every parameter has a default, the argument object may be left out |
| `BillingProvider` (type) | What a provider implements: each method receives its arguments with the defaults filled in, and returns the result or a promise of it. Absent from a caller's module |
| `Billing` (value) | The wagon, of type `Wagon<Billing, BillingProvider>`, or `Caller<Billing>` in a caller's module. A caller's value is not accepted where a wagon is needed |
| Each named type | A struct as an interface, an enum as a union of its strings |
| Each declared error | A class over `RpcDeclaredError`, whose `code` is the error's name on the wire and whose `details` are typed when the description declares them |

Types: `integer` and `number` are `number`, bytes are `Uint8Array`, a list is `T[]`, a map is `Record<string, T>`, a nullable type is `T | null`, a field that may be left out is `name?: T | null`, a method that returns nothing returns `void`. A defaulted parameter is `name?: T | undefined` for the caller (`undefined` counts as left out) and `name: T` for the provider.

Names. Methods, parameters and struct fields are written in their camelCase forms (`post_comment` is `postComment`, `parent_id` is `parentId`); the wire keeps the description's names. Escapes follow one rule:

- A method called `new` is written `"new"(…)` in the module's interface types, where `new(…)` would declare a constructor; code calls and implements it as `new`, as `client.new()` and `{ new() {} }`. Every other reserved or contextual word of JavaScript and TypeScript is written as it is.
- A method whose camelCase form is a member of `Object.prototype` (`constructor`, `hasOwnProperty`, `isPrototypeOf`, `propertyIsEnumerable`, `toLocaleString`, `toString`, `valueOf`) or `then` gets a trailing `_`: `to_string` is `toString_`. A camelCase form never ends in `_`, so the escaped name is never another method's.
- A named type or declared error called like the interface (`Billing`) or its provider type (`BillingProvider`) gets a trailing `_`, in a provider's and a caller's module alike.
- Parameters and fields keep their camelCase forms whatever they are: they are data.
- Where a named type or declared error is called `Promise`, `Record` or `Uint8Array`, the module refers to the built-in as `globalThis.Promise`, `globalThis.Record` or `globalThis.Uint8Array`.
- The module's own names begin with `$`, which no name in a description can.

`generate` writes deterministic bytes with LF line endings. Each file it writes begins with a line that states the command that writes it: the flags in one order (`--js` or `--mjs`, then `--caller`), then the description's file name as one word of a POSIX shell, quoted only when it must be, and written `./-…` when it begins with `-`:

```ts
// Generated by caravan-rpc. Do not edit; run: caravan-rpc generate --caller audit.interface.json
```

**Where it writes.** The module is written beside its description: its path is the description's path up to the file name, exactly as given and never normalized, followed by the output's file name. `api/..interface.json` (a stem of `.`) gives `api/..caravan.ts`; `link/../billing.interface.json` gives the file the system reaches by that path, following `link` and then `..`, as it does for the description itself. A description named twice in one run, by any path, is generated once.

**What it replaces.** Before it writes anything, `generate` looks once at every file beside the description that can stand for its module: `billing.caravan.ts`, `.js`, `.d.ts`, `.mjs`, `.d.mts`, and `billing.caravan.tsx` and `.mts`, which it never writes. What each is, is read from its whole first line and, for a module, from the marker its first two statements state (below), read by the grammar the wagon list reads it by; nothing else in the file decides. A file is one of:

| A file that is | When |
|---|---|
| generated, with a form and a role | its first line is the one this command writes from this description for a form and role whose files include this name, and, for a module, its marker reads and states the same form, role and description |
| compiled, with a role | a `.js` or `.mjs` file whose first line is the one for this description's TypeScript module, and whose marker reads with the form `"ts"`, that role and this description |
| not ours | its first line is no line this command writes from this description (also one written by an earlier version of this package, whose first line differs) |
| contradicted | its first line is one of them, but for another file name, or its marker cannot be read or does not agree |
| a link | a symbolic link, whatever it leads to: the wagon list follows none |
| stored under another name | the name opens a file its directory lists under another spelling, as a file system that ignores case or Unicode normalization allows: the wagon list matches names byte for byte and would not find it, so rename or delete it |
| a directory, or something else | not a file, and never opened |

A name is what its directory lists: each directory is listed once per run, and every file, the description included, is looked up there by its exact bytes before it is opened. A description named with another spelling than the one stored is refused, naming the stored one. A file that cannot be read stops only the forms it is in the way of, with status `2`.

Writing a form and role succeeds when each of its own files is absent or generated for that form and role, and no other file there is in its way. Another file is in the way of these forms, whatever it is, unless it is compiled output of the same role:

| File | In the way of | Why |
|---|---|---|
| `billing.caravan.ts` | `--js`, `--mjs` | a description has one module |
| `billing.caravan.js` | TypeScript, `--mjs` | the same |
| `billing.caravan.mjs` | TypeScript, `--js` | the same |
| `billing.caravan.d.ts` | none but `--js`, which writes it | TypeScript reads it for `./billing.caravan.js` only when no `.ts` or `.tsx` is there, and never for `./billing.caravan.mjs` |
| `billing.caravan.d.mts` | none but `--mjs`, which writes it | TypeScript reads it only for `./billing.caravan.mjs` |
| `billing.caravan.tsx` | TypeScript, `--js` | TypeScript resolves `./billing.caravan.js` to it before the `.d.ts`, and compiles it to `billing.caravan.js`, where the `.ts` module compiles to as well |
| `billing.caravan.mts` | `--mjs` | TypeScript resolves `./billing.caravan.mjs` to it before the `.d.mts`, and compiles it over the `.mjs` |

A file in the way of no form asked for is left as it is: a `.d.ts` that `tsc` writes beside the `.ts` module, for example. With `declaration`, `tsc` writes over a `billing.caravan.d.ts` that is there, whoever wrote it. Compiled output of the other role is in the way: Node would still load it.

Otherwise `generate` refuses and writes nothing, also when only one of several descriptions is refused. It names each file in the way, one line each, then gives one piece of advice for the description:

1. with `--check`, when writing what was asked would succeed: that command, which repairs a missing, stale or edited file;
2. otherwise, when the generated modules there state one form and role (or, with no module there, the declarations), and writing those would succeed: the command that keeps that module, with its `--check` form under `--check` when that module is already current, and the files in the way to move away or delete to replace it;
3. otherwise, no command: the files to move away or delete.

**Compiler output.** A `.js` or `.mjs` file beside the `.ts` module is passed over only when it carries that evidence. `generate` does not update it, and `--check` does not compare it with the module: build again after the module changes. `tsc` with ES module output (`"module": "nodenext"` in a `"type": "module"` package, or `"esnext"`) keeps the first line and the marker. Output for CommonJS, output with `removeComments`, and esbuild's transform lose them: such a file is refused, as not known to be compiled from the module. If a compiler wrote it, delete it and build into another directory (`outDir`); else move it away.

Also refused: two descriptions that would write one file; a description that is itself a link (generate beside the real file); a description whose file name holds a backslash, a colon, a control character or a line separator, or is not valid Unicode; a description, or a `.ts`, `.js` or `.mjs` module (one it would write, or one beside it), that the wagon list would not read (see Listing wagons). Links in the directories of a path are followed as the file system follows them (`link/../billing.interface.json` works).

A byte-order mark before the first line is ignored when the line is read, as a CR LF ending is; `--check` still reports such a file as different.

**How it writes.** A refusal, an invalid description, or a failure while the new files are prepared changes nothing: every file that changes is first written in full to a temporary file of its own beside it, with a short name that holds nothing of the destination's, and only when all are prepared are they renamed over their destinations; on a failure before the first rename, the temporary files of that run are removed. A failure during the final renames can leave some files new and some old: running the same command again completes it. A process killed while it writes can leave temporary files named `.caravan-rpc-<hex>.tmp` beside the outputs; they may be deleted.

`--check` writes nothing. It passes when every file of the form and role asked for is there with the bytes `generate` writes, and nothing else there is in the way. Otherwise it fails with status `1`, naming each file that is missing, was generated from other bytes of the description, is of the other role, differs in any other way, or is in the way, and gives the one piece of advice above.

## Call and provide a wagon

```ts
import { client, provide } from "caravan-rpc";
import { Billing, CardDeclined } from "./billing.caravan.js";

provide(Billing, {
  charge: ({ customerId, amountCents, currency }) => ({ amountCents, id: `${currency}-1` }),
  refund() {},
});

const billing = client(Billing);                     // or client(Billing, { url, token, timeoutMs })
const receipt = await billing.charge({ customerId: "c1", amountCents: 500 });
```

The same works from plain JavaScript. `client` returns a frozen object with one function per method, by its name in code; each works when taken off the object. Where a call goes is decided by the [start-up contract](https://github.com/paulxiep/caravan/blob/main/wire/startup-v2.md) (§8):

| The process has | A call of `Billing` |
|---|---|
| `client(Billing, { url })` | goes over the wire to `url`, whatever the settings say |
| `CARAVAN_RPC_PEER_BILLING`, or an `http` entry for `Billing` in `CARAVAN_RPC_PEERS` | goes over the wire to that address |
| an `inproc` entry, or no setting for `Billing` | runs the provider given to `provide` in this process; with none, it fails with `RpcContractError`, code `no-provider` |
| a `function` (or `lambda`) entry | fails with `RpcContractError`, code `function-unsupported`: this package cannot sign such a request. Nothing is sent and nothing runs locally |

- **Settings are read once**, from the environment, when the first client is built or serving begins; a later change is not seen. A later `provide` is seen by the next call. `client` runs the caller checks at once, against the wagons whose modules have loaded, and throws `StartupRefusal` (its `code`, `names` and `line`; never a value) for settings it cannot use.
- **Credentials.** Over the wire, a call sends `Authorization: Bearer` with the first of: the `token` argument, `CARAVAN_RPC_TOKEN_BILLING`, the entry's `tokenSetting`, `CARAVAN_RPC_SHARED_SECRET`. An empty `token` argument sends none. The deadline is `timeoutMs`, the entry's `timeout_ms`, or 30 seconds; it covers the whole call, from the request to the last byte of the answer. Node gives up on a connection that does not open after 10 seconds, so such a call fails then under a longer deadline; after a shorter one, the process can stay alive until those 10 seconds have passed.
- **Arguments.** An unknown name, or a missing argument that has no default, is refused before anything runs or is sent (`RpcContractError`, status `0`, code `bad-argument`); so is a value that does not fit the description, over the wire. `undefined` for a defaulted argument is the same as leaving it out. A declared argument may also come from a getter, of a class too. In process, values are passed as they are, with no copy: the provider receives a new argument object holding the caller's own values and the defaults, each default new on each call. See [what a split changes](#what-a-split-changes).
- **Values on the wire.** A struct is read field by field (an object with more properties, such as a database row, is accepted, and what it adds is not sent); a map is a plain object, never a `Map`; bytes are a `Uint8Array` (a `Buffer` too) and come back as a plain `Uint8Array`; integers are safe integers. Results come back as ordinary objects, as `JSON.parse` makes them; a field that may be left out and was is absent.
- **The three rules of JSON text** hold for every message in both directions, at every depth, error details included: a name is given once in its object (compared after its escapes are decoded, without normalization), every string and name is whole characters (half of a surrogate pair is refused, never replaced), and arrays and objects nest at most 256 deep, the message itself counted. The package counts these itself and reads a message whole before it uses any of it. A caller refuses an argument that breaks a rule before anything is sent (`RpcContractError`, status `0`, `bad-argument`); a provider answers a result, a code, a message or details that break one with a complete `500 internal` and reports it; a provider answers a request that breaks one with `400` (`bad-request` for the envelope, the text itself or a depth, `bad-argument` inside `args`) and runs nothing; a `200` answer that breaks one is an `RpcTransportError`, never a result or a remote error.
- **No retry, no redirect.** A call is sent once; a redirect is not followed. After an `RpcTransportError` the provider may have run the call, or may still run it: a deadline ends the wait, not the work.
- A method that returns nothing gives `undefined`, whatever the provider returned.

| Error | When |
|---|---|
| A declared error class (`CardDeclined`) | The provider answered an error the method lists, with details that fit its declaration |
| `RpcRemoteError` | Any other error the provider answered: its `code`, `message` and `details` as sent |
| `RpcContractError` | `400`, `404` or `413`, or a call refused before it was sent (`status` `0`) |
| `RpcAuthError` | `401`; it is an `RpcContractError` |
| `RpcTransportError` | No connection, the deadline, a redirect, a `5xx`, or an answer that breaks the wire contract |

**Trace context.** `withTraceContext({ traceparent, tracestate }, fn)` binds a W3C trace context for `fn` and everything it starts; every call over the wire sends it, and `currentTraceContext()` reads it. To pass on the trace of a request you serve, give its two headers, or `""` for one it does not have. A provider called in process sees the same context as one called over the wire.

**Other hosts.** `caravan-rpc/portable` names no Node module: `createRuntime(host)` gives `provide`, `client`, `mount` (its `fetch` form) and the trace functions for a host that brings its own settings, trace store, constant-time comparison and error report, and the global `fetch`.

## Serve a wagon

A process serves the wagons it has provided. Which ones, and where, is said by the settings of the [start-up contract](https://github.com/paulxiep/caravan/blob/main/wire/startup-v2.md) or in code:

```ts
import { client, mount, provide, run, serve } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";
import { billing } from "./billing.js";

provide(Billing, billing);

// One of these three:
await run(() => startOrders(client(Billing)));                        // the role setting decides
await serve([Billing], { port: 9100 });                             // serve in code
const caravan = mount([Billing]);                                   // routes in a server of your own
```

`run` does what `CARAVAN_RPC_ROLE` says, so one program is the application, the wagon's server, or both:

| `CARAVAN_RPC_ROLE` | `run(main)` |
|---|---|
| not set | runs `main` and gives what it returns or throws |
| `serve:Billing` | serves `Billing` and never runs `main` |
| `main+serve:Billing` | serves `Billing` beside `main`, at `CARAVAN_RPC_BIND_ADDR`: `PORT` is `main`'s |

With a role, `run` ends the process itself and its promise never resolves; put what `main` needs to clean up in `main`. With none, `run` takes no signal of the process: `main`'s `signal` never aborts, and the process stops as your own program does. `serve` does not end the process: it resolves once the server has drained, and your program goes on from there. Without an array of wagons, `serve` and `mount` serve the role's.

| Option | Of | Meaning |
|---|---|---|
| `port` | `serve` | the port to listen on, `0` for any free one; wins over `PORT`, `CARAVAN_RPC_BIND_ADDR` and the default, 8080 |
| `host` | `serve` | the host name or IP address to listen on; every address by default |
| `maxBodyBytes` | `serve` | the largest request body, in bytes; wins over `CARAVAN_RPC_MAX_BODY_BYTES` and the default, 4 MiB |
| `beforeReady` | `run`, `serve` | called with `{ address, port, draining, drain() }` once the port is bound, and waited for before any call is served |

- **Credentials.** A call must carry the token of `CARAVAN_RPC_TOKEN_BILLING`, or else `CARAVAN_RPC_SHARED_SECRET`. A wagon with neither is refused at the start; `CARAVAN_RPC_AUTH=none` serves without.
- **Refusals.** Settings that cannot be used end the process with status `2` and one line on standard error, before a port opens: `caravan-rpc: refused: token-missing: Billing`. `mount` throws `StartupRefusal` instead.
- **Local calls.** While a process serves an interface, its own clients call the provider in process.

### How a process stops

| What happens | What a process under `run` with a role does |
|---|---|
| The first `SIGTERM` or `SIGINT` | drains: health and new calls get `503`, calls in flight are completed, however long they take; then status `0`. `main`'s `signal` aborts |
| A second one | ends at once, with `143` or `130` |
| `main` returns | drains, status `0` |
| `main` fails | prints the error, drains, status `1` |

What the process has printed is written out before it ends, so a reader of its output that stalls holds it up until a second signal.

Under `serve` a stop signal drains the same way, and a second one ends the process; after the drain the process ends when nothing else of yours keeps it.

After a stop signal `run` does not wait for `main`. A `main` that has work to finish says so, before the stop or while it handles the abort; its failure then gives status `1`, unless it only passes on the interruption (`signal.reason`, or an error caused by it):

```ts
await run(async ({ signal, waitForMain }) => {
  waitForMain();
  while (!signal.aborted) await handleNextOrder();
  await flush();
});
```

### In a server of your own

```js
const caravan = mount([Billing]);

const listener = (req, res) => {
  if (!caravan.node(req, res)) app(req, res);
};
createServer(listener).on("checkContinue", listener).listen(8080);      // node:http, node:https

const handler = (request) => caravan.fetch(request) ?? app(request);   // a server that speaks fetch
```

The mount answers every path under `/_caravan/` and leaves any other request untouched. The port, the signals and the shutdown are the application's: `caravan.drain()` makes health and new calls answer `503` and leaves your connections open, `caravan.drain(false)` takes that back, `caravan.ready` and `caravan.draining` say which it is, and `caravan.close()` ends the mount for good.

- **Before a body parser.** Give a request to the mount before anything reads its body; a body already read is answered `400`.
- **`checkContinue`.** A client may send `Expect: 100-continue` and wait to be asked for its body. Without the `checkContinue` listener above, Node asks for it at once, also when the call is then refused.

### Limits

- **A blocked event loop delays everything.** A provider that computes for five seconds without a pause holds back every other call, the health answer and a stop signal, the second one too, for those five seconds.
- **A repeated `Content-Length`** is refused with `400` by Node's HTTP parser, also when its values agree. That parser answers what it cannot read itself, with `400`, `413` or `431` and no Caravan error body, as it answers an unknown `Expect` with `417` in a server of your own.
- **A client must keep its side of the connection open** until it has the answer: Node drops the answer of one that has closed it, though the call has run.
- A call refused while its body is still coming is answered at once, and the rest of the body is read and dropped for 2 seconds or 16 MiB, after which the connection is cut. A client that reads only once it has sent everything can then see a reset in place of the refusal.
- A request whose body brings no byte for 30 seconds fails with `400`. A client is disconnected when the system moves none of its answer for 30 seconds: one that has stopped reading, or that takes several megabytes at less than about 40 KB a second.

## Run it whole, or split

One entry point does for every arrangement. It provides the wagon, and hands the application its client:

```ts
// main.ts
import { client, provide, run } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";
import { billing } from "./billing.js";
import { startOrders } from "./orders.js";

provide(Billing, billing);
await run(() => startOrders(client(Billing)));
```

`startOrders(billing: Billing)` starts the application's own HTTP server on `PORT` and calls `billing.charge(…)`. It returns a promise that settles when that server closes: with a role such as `main+serve:Billing`, `main` returning is what ends the process.

In one process, with no settings:

```sh
PORT=8080 node dist/main.js
```

The same build as two services, each command in a terminal of its own:

```sh
CARAVAN_RPC_ROLE=serve:Billing PORT=9100 CARAVAN_RPC_SHARED_SECRET=change-me node dist/main.js
```

```sh
CARAVAN_RPC_PEER_BILLING=http://127.0.0.1:9100 PORT=8080 CARAVAN_RPC_SHARED_SECRET=change-me node dist/main.js
```

The first answers `http://127.0.0.1:9100/_caravan/health` with `200` once it serves. Nothing is built again and no code asks where Billing runs. A call can now fail on the way: handle `RpcTransportError`. With the first process stopped, a call fails with it, and never runs in the caller instead.

**Check the setting's name.** `CARAVAN_RPC_PEER_BILING` names no wagon of the process and is ignored, as the start-up contract says: Billing then runs in the caller, with no message.

To split across two projects, copy `billing.interface.json` to the one that calls and generate its module there with `--caller`. Its entry point provides nothing; the other project serves with `serve([Billing])` or `mount([Billing])`. Neither needs a role. The settings stay as above: the address for the caller, `PORT` for `serve`, and the same `CARAVAN_RPC_SHARED_SECRET` for both.

### What a split changes

The same code runs, and a call that keeps to the description gives the same values. These differ:

| | In one process | Split |
|---|---|---|
| A value the description does not allow (`1.5` for an integer, a `Date` for a string, a missing field, half a surrogate pair, 257 levels of nesting) | passes unchecked, as an argument, a result or an error's details | refused: `bad-argument` for an argument, `500 internal` for a result or an error |
| A property a struct does not declare | reaches the other side | is not sent. Do not return a database row that holds a secret |
| A result's fields | in the provider's order | in the description's: `JSON.stringify` of it gives other bytes for the same value |
| Arguments and results | the same objects: a change on one side is seen on the other, and a class instance stays one | plain copies |
| An error the method does not declare | the thrown value itself | `RpcRemoteError`, with its name as `code` and its message; a thrown value that is no error loses its text |
| A declared error | the thrown object, with its `cause` | a new one: `code`, message and `details` |
| A failure on the way | none | `RpcTransportError`, or `RpcAuthError` for a wrong token |
| Size and time | no limit; `timeoutMs` is not used | 4 MiB for a request by default, about 3 MiB of bytes, as base64 adds a third; 30 seconds by default |

Run your tests split as well as whole: the first two rows are mistakes that one process does not show.

A real application in this form is [`conformance/consumers/typescript/orders`](https://github.com/paulxiep/caravan/tree/main/conformance/consumers/typescript/orders), with its [`billing.interface.json`](https://github.com/paulxiep/caravan/blob/main/conformance/consumers/typescript/billing.interface.json) one directory up. To try it, put both in a new project with this package installed, generate, compile with the `tsconfig.json` there, and run the commands above. Then:

```sh
curl -X POST 'http://127.0.0.1:8080/charges?customer=c1&amount=250'
```

The repository's verifier does this from the package's tarball, in TypeScript, in JavaScript and in a CommonJS package. One build of each gives the same answers whole, split and as `main+serve:Billing`, every call is seen to run once in the right process, and with the provider stopped or frozen each call fails and runs nowhere else.

This example keeps receipts and the next receipt number in memory. Each run starts fresh. A restart or a move to another process loses earlier receipts and can reuse their numbers. To keep refunds working across deployments, store both in durable storage shared by all Billing instances.

## Listing wagons

A generated module's first two statements are its marker, which [`caravan wagons`](https://github.com/paulxiep/caravan/blob/main/wire/wagons.md) reads without parsing the rest of the file:

```ts
// Generated by caravan-rpc. Do not edit; run: caravan-rpc generate billing.interface.json
import * as $ from "caravan-rpc/generated";
const $pin = $.wagon("ts", "billing.interface.json", "Billing", "2.0.0", "sha256:a51f7ec8…");
```

A provider's module is one row, `typescript` for a `.ts` module and `javascript` for a `.js` or `.mjs` one; a caller's module (`$.caller`) is none. The list accepts an interface name of up to 128 characters and reads no description or module file of more than 4194304 bytes; it reports a longer name or a larger file instead of listing it. `generate` refuses both, with and without `--check`, and writes nothing; `check` and `format` accept such a description, which the interface format does not limit. A module embeds its description, so a description close to the size limit has a module over it. Exclude the directories of installed packages and compiled output:

```sh
caravan wagons --json --exclude node_modules --exclude dist .
```

`caravan-rpc/generated` is the entry point of generated modules only. Application code imports the generated module and `caravan-rpc`, not `caravan-rpc/generated`: a file that names `caravan-rpc/generated` without beginning as a generated module is listed as a warning.

## License

Apache-2.0. See [LICENSE](LICENSE).
