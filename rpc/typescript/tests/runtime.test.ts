// The runtime: calls in process, providers, the settings read once, the
// serving set, the caller's arguments in code, and how each client reaches
// its callee (wire/startup-v2.md §4, §5, §8).

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import { errorsModule, load, runtimeModule, testHost, testServer, type TestServer, wagonProject, wire } from "./wagons.ts";

type Method = (args?: unknown) => Promise<unknown>;
type Client = Readonly<Record<string, Method>>;
interface LedgerModule {
  readonly Ledger: object;
  readonly Declined: new (message: string, options: { details: { reason: string } }) => Error;
  readonly Missing: new (message?: string) => Error;
}

const dir = wagonProject();
const { Ledger, Declined, Missing } = await load<LedgerModule>(dir, "ledger.caravan.ts");
const { Audit } = await load<{ Audit: object }>(dir, "audit.caravan.ts");
const { createRuntime, runtimeInternals } = await runtimeModule();
const { RpcContractError, RpcRemoteError, RpcTransportError, StartupRefusal } = await errorsModule();

// Loose views: the typed calls are the type test's.
type Runtime = ReturnType<typeof createRuntime>;
const provide = (rt: Runtime, wagon: object, provider: unknown): void => rt.provide(wagon as never, provider as never);
const connect = (rt: Runtime, wagon: object, options?: object): Client => rt.client(wagon as never, options as never) as Client;

const servers: TestServer[] = [];
after(async () => {
  for (const s of servers) await s.close();
});
async function server(respond: Parameters<typeof testServer>[0]): Promise<TestServer> {
  const s = await testServer(respond);
  servers.push(s);
  return s;
}
const entryAnswer = (_: unknown, res: Parameters<typeof wire>[0]): void => wire(res, { ok: true, result: { amount: 1, tags: [] } });

function contractError(code: string, pattern?: RegExp) {
  return (e: unknown): boolean => e instanceof RpcContractError && e.status === 0 && e.code === code && (pattern === undefined || pattern.test(e.message));
}

/** A provider recording each call: its arguments and `this`. */
function recorder() {
  const calls: { method: string; args: unknown; self: unknown }[] = [];
  const provider = {
    add(this: unknown, args: { entry: unknown }) {
      calls.push({ method: "add", args, self: this });
      return args.entry;
    },
    clear(this: unknown) {
      calls.push({ method: "clear", args: undefined, self: this });
    },
    async listAll(this: unknown, args: unknown) {
      calls.push({ method: "listAll", args, self: this });
      return [];
    },
    touch(this: unknown, args: unknown) {
      calls.push({ method: "touch", args, self: this });
      return 5;
    },
  };
  return { calls, provider };
}

describe("in process", () => {
  const rt = createRuntime(testHost().host);
  const { calls, provider } = recorder();
  provide(rt, Ledger, provider);
  const ledger = connect(rt, Ledger);

  test("the client is a frozen plain object with one function per method, by its name in code", () => {
    assert.deepStrictEqual(Object.keys(ledger), ["add", "clear", "listAll", "touch"]);
    assert.ok(Object.isFrozen(ledger));
    assert.equal(Object.getPrototypeOf(ledger), Object.prototype);
  });

  test("values pass as they are, a Map and a class instance included; the argument object is new, with fresh defaults", async () => {
    calls.length = 0;
    class Row {
      amount = 1;
      tags = ["t"];
    }
    const entry = new Row();
    const labels = new Map([["x", 1]]);
    const args = { entry, labels };
    assert.equal(await ledger["add"]!(args), entry);
    const received = calls[0]!.args as Record<string, unknown>;
    assert.notEqual(received, args);
    assert.equal(received["entry"], entry);
    assert.equal(received["labels"], labels);
    assert.equal(received["memo"], "none");
    await ledger["add"]!({ entry });
    const first = calls[1]!.args as { labels: Record<string, number> };
    first.labels["b"] = 2;
    await ledger["add"]!({ entry });
    assert.deepStrictEqual((calls[2]!.args as { labels: unknown }).labels, { a: 1 });
  });

  test("an argument the provider mutates is the caller's own value", async () => {
    const tags = ["mine"];
    const mutating = { ...provider, add: (a: { entry: { tags: string[] } }) => (a.entry.tags.push("theirs"), a.entry) };
    const rt2 = createRuntime(testHost().host);
    provide(rt2, Ledger, mutating);
    await connect(rt2, Ledger)["add"]!({ entry: { amount: 1, tags } });
    assert.deepStrictEqual(tags, ["mine", "theirs"]);
  });

  test("undefined for a defaulted argument is leaving it out; null is a value, not checked in process", async () => {
    calls.length = 0;
    await ledger["add"]!({ entry: {}, memo: undefined });
    await ledger["add"]!({ entry: {}, memo: null });
    assert.equal((calls[0]!.args as { memo: unknown }).memo, "none");
    assert.equal((calls[1]!.args as { memo: unknown }).memo, null);
  });

  test("provider methods are called with this as the provider; a detached method works", async () => {
    calls.length = 0;
    const { listAll } = ledger;
    await listAll!();
    assert.equal(calls[0]!.self, provider);
    assert.deepStrictEqual(calls[0]!.args, { limit: 10 });
  });

  test("a method that returns nothing gives undefined whatever the provider returned", async () => {
    assert.equal(await ledger["touch"]!({ id: "x" }), undefined);
    assert.equal(await ledger["clear"]!(), undefined);
  });

  test("a value or a promise is accepted; a throw, synchronous or not, rejects with the same error object", async () => {
    const thrown = new Declined("no", { details: { reason: "r" } });
    const rt2 = createRuntime(testHost().host);
    provide(rt2, Ledger, {
      ...provider,
      add() {
        throw thrown;
      },
      async listAll() {
        throw thrown;
      },
      touch: () => Promise.resolve(7),
    });
    const client = connect(rt2, Ledger);
    await assert.rejects(client["add"]!({ entry: {} }), (e) => e === thrown);
    await assert.rejects(client["listAll"]!(), (e) => e === thrown);
    assert.equal(await client["touch"]!({ id: "x" }), undefined);
  });

  test("an unknown or a missing argument is a contract error, status 0, before anything runs", async () => {
    calls.length = 0;
    await assert.rejects(ledger["add"]!({ entry: {}, colour: 1 }), contractError("bad-argument", /^Ledger\.add: unknown argument "colour"/));
    await assert.rejects(ledger["add"]!({}), contractError("bad-argument", /^Ledger\.add: entry: a required argument is missing/));
    await assert.rejects(ledger["touch"]!(), contractError("bad-argument", /id: a required argument is missing/));
    assert.equal(calls.length, 0);
  });
});

describe("provide", () => {
  test("a caller, a value that is no wagon, and a provider lacking a method are type errors", () => {
    const rt = createRuntime(testHost().host);
    assert.throws(() => provide(rt, Audit, { record() {} }), /Audit comes from a caller's module, which can only call/);
    assert.throws(() => provide(rt, {}, {}), (e) => e instanceof TypeError && /provide\(\) takes the wagon/.test(e.message));
    assert.throws(() => provide(rt, Ledger, null), /the provider of Ledger is not an object/);
    const { provider } = recorder();
    const { listAll, ...lacking } = provider;
    assert.equal(typeof listAll, "function");
    assert.throws(() => provide(rt, Ledger, lacking), (e) => e instanceof TypeError && e.message.endsWith("the provider of Ledger has no method listAll"));
  });

  test("providing again replaces; a client built before reaches the replacement", async () => {
    const rt = createRuntime(testHost().host);
    const ledger = connect(rt, Ledger);
    await assert.rejects(ledger["clear"]!(), contractError("no-provider", /Ledger has no provider in this process.*CARAVAN_RPC_PEER_LEDGER/));
    const first = recorder();
    provide(rt, Ledger, first.provider);
    await ledger["clear"]!();
    const second = recorder();
    provide(rt, Ledger, second.provider);
    await ledger["clear"]!();
    assert.equal(first.calls.length, 1);
    assert.equal(second.calls.length, 1);
  });

  test("a value that is no wagon is no client either", () => {
    const rt = createRuntime(testHost().host);
    assert.throws(() => connect(rt, {}), /client\(\) takes the wagon or caller/);
    for (const url of [1, "ftp://h", "http://h/path", "http://h?q", "http://[::g]", "http://h:0", "billing:9000"]) {
      assert.throws(() => connect(rt, Ledger, { url }), (e) => e instanceof TypeError && /the url option is not a base address/.test(e.message));
    }
    for (const timeoutMs of [0, -1, Number.NaN, Infinity, "5"]) {
      assert.throws(() => connect(rt, Ledger, { timeoutMs }), (e) => e instanceof TypeError && /the timeoutMs option is not a positive number/.test(e.message));
    }
    assert.throws(() => connect(rt, Ledger, { token: 12345 }), (e) => e instanceof TypeError && e.message === "caravan-rpc: the token option is not a string");
    for (const url of ["http://h", "https://h:443/", "http://[::1]:9000", "http://10.0.0.1"]) assert.doesNotThrow(() => connect(rt, Ledger, { url }));
    assert.throws(() => connect(rt, Ledger, { timeout: 5 }), /unknown client option "timeout"/);
  });
});

describe("settings and the serving set", () => {
  test("the settings are read once: a change after the first client is not seen; a provide after it is", async () => {
    const remote = await server(entryAnswer);
    const settings: Record<string, string> = {};
    const { host, state } = testHost(settings);
    const rt = createRuntime(host);
    const first = connect(rt, Ledger);
    settings["CARAVAN_RPC_PEER_LEDGER"] = remote.url;
    const second = connect(rt, Ledger);
    await assert.rejects(second["clear"]!(), contractError("no-provider"));
    const { calls, provider } = recorder();
    provide(rt, Ledger, provider);
    await first["clear"]!();
    await second["clear"]!();
    assert.equal(calls.length, 2);
    assert.equal(remote.requests.length, 0);
    assert.equal(state.reads, 1);
  });

  test("a method saved before the serving set changed goes local, and remote again when the last owner stops", async () => {
    const remote = await server((_, res) => wire(res, { ok: true, result: null }));
    const rt = createRuntime(testHost({ CARAVAN_RPC_PEER_LEDGER: remote.url }).host);
    const { calls, provider } = recorder();
    provide(rt, Ledger, provider);
    const { clear } = connect(rt, Ledger);
    await clear!();
    assert.equal(remote.requests.length, 1);
    const { own } = runtimeInternals(rt);
    const releaseOne = own(["Ledger"]);
    const releaseTwo = own(["Ledger"]);
    await clear!();
    assert.deepStrictEqual([remote.requests.length, calls.length], [1, 1]);
    releaseOne();
    releaseOne();
    await clear!();
    assert.deepStrictEqual([remote.requests.length, calls.length], [1, 2]);
    releaseTwo();
    await clear!();
    assert.deepStrictEqual([remote.requests.length, calls.length], [2, 2]);
  });

  test("an explicit url wins over the serving set and the settings; an explicit token, an empty one included, wins over the settings", async () => {
    const remote = await server((_, res) => wire(res, { ok: true, result: null }));
    const settings = { CARAVAN_RPC_TOKEN_LEDGER: "from-setting", CARAVAN_RPC_PEER_LEDGER: "http://127.0.0.1:9" };
    const rt = createRuntime(testHost(settings).host);
    provide(rt, Ledger, recorder().provider);
    runtimeInternals(rt).own(["Ledger"]);
    await connect(rt, Ledger, { url: `${remote.url}/` })["clear"]!();
    await connect(rt, Ledger, { url: remote.url, token: "explicit" })["clear"]!();
    await connect(rt, Ledger, { url: remote.url, token: "" })["clear"]!();
    assert.deepStrictEqual(
      remote.requests.map((r) => [r.url, r.headers.authorization]),
      [
        ["/_caravan/rpc/Ledger/clear", "Bearer from-setting"],
        ["/_caravan/rpc/Ledger/clear", "Bearer explicit"],
        ["/_caravan/rpc/Ledger/clear", undefined],
      ],
    );
  });

  test("a table timeout above what a timer holds is held to it, not fired at once", async () => {
    const remote = await server((_, res) => setTimeout(() => wire(res, { ok: true, result: null }), 50));
    const peers = `{"Ledger":{"mode":"http","url":"${remote.url}","timeout_ms":100000000000000000000}}`;
    const rt = createRuntime(testHost({ CARAVAN_RPC_PEERS: peers }).host);
    assert.equal(await connect(rt, Ledger)["clear"]!(), undefined);
    assert.equal(await connect(rt, Ledger, { url: remote.url, timeoutMs: 2 ** 40 })["clear"]!(), undefined);
  });

  test("an explicit timeoutMs is the deadline", async () => {
    const slow = await server((_, res) => setTimeout(() => wire(res, { ok: true, result: null }), 2000));
    const rt = createRuntime(testHost().host);
    const started = Date.now();
    await assert.rejects(connect(rt, Ledger, { url: slow.url, timeoutMs: 100 })["clear"]!(), (e) => e instanceof RpcTransportError && /within 100 ms/.test(e.message));
    assert.ok(Date.now() - started < 1500);
  });

  for (const mode of ["function", "lambda"]) {
    test(`a ${mode} entry: no request is made and the local provider never runs`, async () => {
      const remote = await server(entryAnswer);
      const peers = JSON.stringify({ Ledger: { mode, url: remote.url } });
      const rt = createRuntime(testHost({ CARAVAN_RPC_PEERS: peers }).host);
      const { calls, provider } = recorder();
      provide(rt, Ledger, provider);
      await assert.rejects(connect(rt, Ledger)["clear"]!(), contractError("function-unsupported", /cannot sign/));
      assert.deepStrictEqual([remote.requests.length, calls.length], [0, 0]);
    });
  }

  test("a dead peer: a transport error, and the local provider never runs", async () => {
    const dead = await server(entryAnswer);
    await dead.close();
    const rt = createRuntime(testHost({ CARAVAN_RPC_PEER_LEDGER: dead.url }).host);
    const { calls, provider } = recorder();
    provide(rt, Ledger, provider);
    await assert.rejects(connect(rt, Ledger)["clear"]!(), (e) => e instanceof RpcTransportError && e.status === 0 && e.message.includes("(ECONNREFUSED)") && e.message.includes(dead.url) && e.cause instanceof Error);
    assert.equal(calls.length, 0);
  });

  // A process that also provides the interface must not answer for a peer that fails, however it fails.
  for (const [what, respond, status] of [
    ["no answer before the deadline", () => {}, 0],
    ["503", (_, res) => wire(res, { ok: false, error: { code: "unavailable", message: "draining" } }, 503), 503],
    ["500", (_, res) => wire(res, { ok: false, error: { code: "internal", message: "broken" } }, 500), 500],
    ["401", (_, res) => wire(res, { ok: false, error: { code: "unauthenticated", message: "no" } }, 401), 401],
    ["a reset connection", (_, res) => void res.destroy(), 0],
  ] as const satisfies readonly (readonly [string, Parameters<typeof testServer>[0], number])[]) {
    test(`a peer that gives ${what}: the call fails after one request, and the local provider never runs`, async () => {
      const remote = await server(respond);
      const peers = JSON.stringify({ Ledger: { mode: "http", url: remote.url, timeout_ms: 300 } });
      const rt = createRuntime(testHost({ CARAVAN_RPC_PEERS: peers }).host);
      const { calls, provider } = recorder();
      provide(rt, Ledger, provider);
      const kind = status === 401 ? RpcContractError : RpcTransportError;
      await assert.rejects(connect(rt, Ledger)["clear"]!(), (e) => e instanceof kind && e.status === status);
      assert.deepStrictEqual([remote.requests.length, calls.length], [1, 0]);
    });
  }

  test("an argument that does not fit is refused before anything is sent", async () => {
    const remote = await server(entryAnswer);
    const rt = createRuntime(testHost().host);
    const ledger = connect(rt, Ledger, { url: remote.url });
    await assert.rejects(ledger["add"]!({ entry: { amount: 1.5, tags: [] } }), contractError("bad-argument", /^Ledger\.add: entry\.amount: expected an integer/));
    await assert.rejects(ledger["add"]!({ entry: { amount: 1, tags: [] }, colour: 1 }), contractError("bad-argument", /unknown argument "colour"/));
    await assert.rejects(ledger["add"]!({ entry: { amount: 1, tags: [] }, labels: new Map() }), contractError("bad-argument", /^Ledger\.add: labels: expected a plain object/));
    assert.equal(remote.requests.length, 0);
  });

  test("a refusal is thrown by client() at once, and names no value", () => {
    const rt = createRuntime(testHost({ CARAVAN_RPC_ROLE: "serve:", CARAVAN_RPC_PEER_LEDGER: "ftp://secret-host" }).host);
    assert.throws(
      () => connect(rt, Ledger),
      (e) => e instanceof StartupRefusal && e.code === "role-invalid" && e.line === "caravan-rpc: refused: role-invalid: CARAVAN_RPC_ROLE" && !String(e.stack).includes("secret"),
    );
    const bad = createRuntime(testHost({ CARAVAN_RPC_PEER_LEDGER: "ftp://secret-host" }).host);
    assert.throws(() => connect(bad, Ledger), (e) => e instanceof StartupRefusal && e.code === "peers-invalid" && !e.message.includes("secret"));
    const token = createRuntime(testHost({ CARAVAN_RPC_PEER_LEDGER: "http://h", CARAVAN_RPC_TOKEN_LEDGER: "two words" }).host);
    assert.throws(() => connect(token, Ledger), (e) => e instanceof StartupRefusal && e.code === "token-invalid" && !e.message.includes("two words"));
    assert.throws(() => connect(createRuntime(testHost().host), Ledger, { url: "http://h", token: "a b" }), (e) => e instanceof StartupRefusal && e.code === "token-invalid");
  });
});

describe("served calls", () => {
  test("a dispatcher reaches the provider registered when each call is made, with the request's trace context bound", async () => {
    const { host } = testHost();
    const rt = createRuntime(host);
    const seen: unknown[] = [];
    const answer = (tag: string) => ({
      ...recorder().provider,
      clear() {
        seen.push([tag, rt.currentTraceContext()]);
      },
    });
    provide(rt, Ledger, answer("first"));
    const dispatch = runtimeInternals(rt).dispatcher({ interfaces: [{ wagon: Ledger as never }], auth: "none", maxBodyBytes: 1024, ready: () => true });
    const request = () => ({
      method: "POST",
      path: "/_caravan/rpc/Ledger/clear",
      headers: [
        ["Content-Type", "application/json"],
        ["X-Caravan-Rpc-Version", "2"],
        ["X-Caravan-Rpc-Interface", "Ledger@1.2.0"],
        ["traceparent", "00-aa-bb-01"],
      ] as const,
      readBody: async () => ({ tooLarge: false as const, bytes: new TextEncoder().encode('{"args":{}}') }),
    });
    assert.equal((await dispatch(request())).status, 200);
    provide(rt, Ledger, answer("second"));
    assert.equal((await dispatch(request())).status, 200);
    assert.deepStrictEqual(seen, [
      ["first", { traceparent: "00-aa-bb-01", tracestate: "" }],
      ["second", { traceparent: "00-aa-bb-01", tracestate: "" }],
    ]);
  });

  test("a declared error crosses the wire as its class, a remote one as the generic error", async () => {
    const remote = await server((request, res) => {
      if (request.url!.endsWith("/clear")) wire(res, { ok: false, error: { code: "Missing", message: "gone" } });
      else wire(res, { ok: false, error: { code: "Declined", message: "no", details: { reason: "limit" } } });
    });
    const ledger = connect(createRuntime(testHost().host), Ledger, { url: remote.url });
    await assert.rejects(ledger["clear"]!(), (e) => e instanceof Missing && (e as unknown as { message: string }).message === "gone");
    await assert.rejects(ledger["add"]!({ entry: { amount: 1, tags: [] } }), (e) => e instanceof Declined && (e as unknown as { details: unknown }).details !== undefined);
    // touch lists no error: the generic remote error, with the details as sent.
    await assert.rejects(ledger["touch"]!({ id: "x" }), (e) => e instanceof RpcRemoteError && e.code === "Declined" && !(e instanceof Declined));
  });
});

describe("in a process of its own", () => {
  const node = (cwd: string, file: string, env: Record<string, string> = {}): { status: number | null; stdout: string; stderr: string } => {
    const done = spawnSync(process.execPath, [file], { cwd, env: { PATH: process.env["PATH"] ?? "", ...env }, encoding: "utf8", timeout: 20000 });
    return { status: done.status, stdout: done.stdout, stderr: done.stderr };
  };

  test("provide and call from plain JavaScript", () => {
    writeFileSync(
      join(dir, "plain.mjs"),
      [
        'import { client, provide, RpcContractError } from "caravan-rpc";',
        'import { Ledger, Missing } from "./mjs/ledger.caravan.mjs";',
        "provide(Ledger, {",
        "  add({ entry, labels, memo }) { return { ...entry, note: `${memo}:${labels.a}` }; },",
        '  clear() { throw new Missing("empty"); },',
        "  listAll({ limit }) { return [{ amount: limit, tags: [] }]; },",
        "  touch() {},",
        "});",
        "const ledger = client(Ledger);",
        "const added = await ledger.add({ entry: { amount: 2, tags: [] } });",
        "const listed = await ledger.listAll();",
        "const cleared = await ledger.clear().catch((e) => e instanceof Missing && e.message);",
        "const refused = await ledger.add({ entry: {}, extra: 1 }).catch((e) => e instanceof RpcContractError && e.code);",
        "const options = [{ url: 'ftp://h' }, { token: 7 }, { timeoutMs: -1 }].map((o) => { try { client(Ledger, o); return 'built'; } catch (e) { return e instanceof TypeError; } });",
        "console.log(JSON.stringify([added, listed, cleared, refused, options]));",
        "",
      ].join("\n"),
    );
    const done = node(dir, "plain.mjs");
    assert.equal(done.status, 0, done.stderr);
    assert.deepStrictEqual(JSON.parse(done.stdout), [{ amount: 2, tags: [], note: "none:1" }, [{ amount: 10, tags: [] }], "empty", "bad-argument", [true, true, true]]);
  });

  test("the Node entry reads the environment once", () => {
    writeFileSync(
      join(dir, "once.mjs"),
      [
        'import { client, provide } from "caravan-rpc";',
        'import { Ledger } from "./mjs/ledger.caravan.mjs";',
        "let runs = 0;",
        "provide(Ledger, { add() {}, clear() { runs += 1; }, listAll() {}, touch() {} });",
        "client(Ledger);",
        'process.env.CARAVAN_RPC_PEER_LEDGER = "http://127.0.0.1:9";',
        "await client(Ledger).clear();",
        "console.log(runs);",
        "",
      ].join("\n"),
    );
    const done = node(dir, "once.mjs");
    assert.equal(done.status, 0, done.stderr);
    assert.equal(done.stdout.trim(), "1");
  });

  test("two modules of one interface are two wagons: setting-collision at the next client; a client built before keeps working", () => {
    writeFileSync(
      join(dir, "collision.mjs"),
      [
        'import { client, StartupRefusal } from "caravan-rpc";',
        'import { Ledger } from "./mjs/ledger.caravan.mjs";',
        "const ledger = client(Ledger);",
        'await import("./ledger.caravan.ts");',
        "const late = await ledger.clear().catch((e) => e.code);",
        "let built; try { client(Ledger); } catch (e) { built = e instanceof StartupRefusal && e.line; }",
        "console.log(JSON.stringify([late, built]));",
        "",
      ].join("\n"),
    );
    const done = node(dir, "collision.mjs");
    assert.equal(done.status, 0, done.stderr);
    assert.deepStrictEqual(JSON.parse(done.stdout), ["no-provider", "caravan-rpc: refused: setting-collision: Ledger"]);
  });
});
