// Routes mounted in a server the application owns: node:http and fetch, the
// two drain inputs, ownership, and the bodies an application's server leaves
// unread (wire/startup-v2.md §10). The public API is used, over this process's
// own environment.

import assert from "node:assert/strict";
import { mkdirSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from "node:fs";
import { createServer, type RequestListener, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import { callWith, head, HEALTH, Raw, sleep } from "./raw.ts";
import { loadDist, PACKAGE, readAnswer, strictConfig, tsc } from "./support.ts";
import { errorsModule, load, runtimeModule, testHost, testServer, wagonProject, wire } from "./wagons.ts";

type Sdk = typeof import("../src/index.ts");
type Ledger = { clear(): Promise<void>; listAll(args?: object): Promise<unknown[]> };

const peer = await testServer((_, res) => wire(res, { ok: true, result: null }));
process.env["CARAVAN_RPC_SHARED_SECRET"] = "secret";
process.env["CARAVAN_RPC_PEER_LEDGER"] = peer.url;
delete process.env["CARAVAN_RPC_ROLE"];
// The listen settings are the application's: an invalid one is not read.
process.env["PORT"] = "not a port";

const { client, mount, provide } = await loadDist<Sdk>("index.js");
const { StartupRefusal } = await errorsModule();
const dir = wagonProject();
const { Ledger } = await load<{ Ledger: never }>(dir, "ledger.caravan.ts");
const { Audit } = await load<{ Audit: never }>(dir, "audit.caravan.ts");

let local = 0;
provide(Ledger, { add: ({ entry }: { entry: unknown }) => entry, clear: () => void (local += 1), listAll: () => [], touch() {} } as never);

const EMPTY = '{"args":{}}';
const servers: Server[] = [];
after(async () => {
  for (const server of servers) {
    server.closeAllConnections();
    server.close();
  }
  await peer.close();
});

async function listen(listener: RequestListener, events: readonly string[] = ["request"]): Promise<number> {
  const server = createServer();
  for (const event of events) server.on(event, listener);
  servers.push(server);
  await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
  return (server.address() as AddressInfo).port;
}

async function status(port: number, text: string): Promise<number> {
  const raw = await Raw.open(port, text);
  const answer = await raw.answer();
  raw.socket.destroy();
  return answer.status;
}

describe("a mount", () => {
  test("under node:http: the wire's routes are answered, any other path is the application's, untouched", async () => {
    const caravan = mount([Ledger]);
    const listeners: number[] = [];
    const port = await listen((req, res) => {
      const before = req.eventNames().length + res.eventNames().length;
      if (caravan.node(req, res)) return;
      listeners.push(req.eventNames().length + res.eventNames().length - before);
      req.on("data", () => {});
      req.on("end", () => res.end(`app ${req.url}`));
    });
    for (const path of ["/", "/_caravan", "/_caravanx/health", "/x/_caravan/health", "/?/_caravan/health"]) {
      const raw = await Raw.open(port, callWith("body", { target: path }));
      assert.equal((await raw.answer()).body, `app ${path}`);
      raw.socket.destroy();
    }
    assert.deepStrictEqual(listeners, [0, 0, 0, 0, 0]);
    assert.equal(await status(port, HEALTH), 200);
    assert.equal(await status(port, callWith(EMPTY)), 200);
    assert.equal(await status(port, callWith(EMPTY, { headers: { Authorization: null } })), 401);
    assert.equal(await status(port, callWith(EMPTY, { target: "/_caravan/anything" })), 404);
    caravan.close();
  });

  test("a request of the application behind a refused call, or behind one during a drain, is answered", async () => {
    const caravan = mount([Ledger]);
    const port = await listen((req, res) => void (caravan.node(req, res) || res.end("app")));
    for (const [expected, headers] of [[401, { Authorization: null }], [503, {}]] as const) {
      const raw = await Raw.open(port, callWith(EMPTY, { headers }) + callWith("", { target: "/app" }));
      const [first, second] = await raw.answers(2);
      assert.deepStrictEqual([first!.status, second!.body], [expected, "app"]);
      raw.socket.destroy();
      caravan.drain();
    }
    caravan.close();
  });

  test("as fetch: the same, and a request that is not its own is not read", async () => {
    const caravan = mount([Ledger]);
    const other = new Request("http://app/other", { method: "POST", body: "mine" });
    assert.equal(caravan.fetch(other), undefined);
    assert.equal(await other.text(), "mine");
    const call = (headers: Record<string, string>): Request =>
      new Request("http://app/_caravan/rpc/Ledger/clear", {
        method: "POST",
        body: EMPTY,
        headers: { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2", "X-Caravan-Rpc-Interface": "Ledger@1.2.0", ...headers },
      });
    const served = await caravan.fetch(call({ Authorization: "Bearer secret" }))!;
    assert.ok(served instanceof Response);
    assert.deepStrictEqual([served.status, await served.json()], [200, { ok: true, result: null }]);
    assert.equal((await caravan.fetch(call({}))!).status, 401);
    assert.equal((await caravan.fetch(new Request("http://app/_caravan/health"))!).status, 200);
    caravan.close();
  });

  test("repeated lengths agree as decimals, even when Fetch has combined them", async () => {
    const caravan = mount([Ledger]);
    try {
      for (const [values, status] of [
        [["11", "11"], 200],
        [["011, 11"], 200],
        [["11", "12"], 400],
        [["11, 12"], 400],
        [["11, "], 400],
        [["9007199254740992", "9007199254740993"], 400],
        [["9007199254740992", "9007199254740992"], 413],
      ] as const) {
        const headers = new Headers({
          Authorization: "Bearer secret",
          "Content-Type": "application/json",
          "X-Caravan-Rpc-Version": "2",
          "X-Caravan-Rpc-Interface": "Ledger@1.2.0",
        });
        for (const value of values) headers.append("Content-Length", value);
        const request = new Request("http://app/_caravan/rpc/Ledger/clear", { method: "POST", headers, body: EMPTY });
        const before = local;
        const response = await caravan.fetch(request)!;
        assert.equal(response.status, status, values.join(", "));
        assert.equal(local - before, status === 200 ? 1 : 0);
        assert.equal(request.bodyUsed, status === 200);
        if (status !== 200) {
          const result = readAnswer(new Uint8Array(await response.arrayBuffer()));
          assert.equal(result.error.code, status === 400 ? "bad-request" : "payload-too-large");
        }
      }
    } finally {
      caravan.close();
    }
  });

  test("drain, drain(false) and close, twice; its methods work when taken off it", async () => {
    const caravan = mount([Ledger]);
    const port = await listen((req, res) => void caravan.node(req, res));
    const { drain, close } = caravan;
    const state = (): unknown[] => [caravan.ready, caravan.draining];
    assert.deepStrictEqual(state(), [true, false]);
    drain();
    assert.deepStrictEqual(state(), [false, true]);
    const raw = await Raw.open(port, callWith(EMPTY));
    const answer = await raw.answer();
    // The connection is the application's.
    assert.deepStrictEqual([answer.status, answer.headers.get("connection")], [503, "keep-alive"]);
    raw.socket.destroy();
    drain(false);
    assert.deepStrictEqual(state(), [true, false]);
    assert.equal(await status(port, HEALTH), 200);
    assert.throws(() => drain("no" as never), TypeError);
    close();
    close();
    drain(false);
    assert.deepStrictEqual(state(), [false, true]);
    assert.equal(await status(port, HEALTH), 503);
    assert.equal(Object.isFrozen(caravan), true);
  });

  test("of two mounts, closing one, twice, keeps a saved method local; closing both sends it to the peer", async () => {
    const first = mount([Ledger]);
    const { clear } = client(Ledger) as Ledger;
    const second = mount([Ledger]);
    local = 0;
    peer.requests.length = 0;
    await clear();
    first.close();
    first.close();
    await clear();
    assert.deepStrictEqual([local, peer.requests.length], [2, 0]);
    // A drained mount still owns: draining is not leaving.
    second.drain();
    await clear();
    assert.deepStrictEqual([local, peer.requests.length], [3, 0]);
    second.close();
    await clear();
    assert.deepStrictEqual([local, peer.requests.length], [3, 1]);
  });

  test("it installs no signal handler, and refuses by throwing", () => {
    const before = process.listenerCount("SIGTERM") + process.listenerCount("SIGINT");
    mount([Ledger]).close();
    assert.equal(process.listenerCount("SIGTERM") + process.listenerCount("SIGINT"), before);
    assert.throws(() => mount(), (error) => error instanceof StartupRefusal && error.code === "role-invalid");
    for (const wagons of [Ledger, [{}], [undefined], [Audit], null]) assert.throws(() => mount(wagons as never), TypeError);
  });

  test("a body parser before the mount: 400 at once, not a wait", async () => {
    const caravan = mount([Ledger]);
    const port = await listen((req, res) => {
      req.on("data", () => {});
      req.on("end", () => caravan.node(req, res));
    });
    const raw = await Raw.open(port, callWith(EMPTY));
    assert.equal((await raw.answer({ ms: 1_000 })).status, 400);
    raw.socket.destroy();
    caravan.close();
  });

  test("Expect: with checkContinue passed to node, 100 Continue only when the body is wanted; without it, Node's own one", async () => {
    const caravan = mount([Ledger]);
    const listener: RequestListener = (req, res) => void caravan.node(req, res);
    const expecting = { Expect: "100-continue", "Content-Length": String(EMPTY.length) };
    const both = await listen(listener, ["request", "checkContinue"]);
    const refused = await Raw.open(both, head({ headers: { ...expecting, Authorization: null } }));
    assert.equal((await refused.answer()).status, 401);
    refused.socket.destroy();
    for (const port of [both, await listen(listener)]) {
      const raw = await Raw.open(port, head({ headers: expecting }));
      assert.equal((await raw.answer()).status, 100);
      raw.send(EMPTY);
      assert.deepStrictEqual((await raw.answers(2)).map((a) => a.status), [100, 200]);
      await sleep(20);
      assert.equal(raw.received.split("100 Continue").length, 2);
      raw.socket.destroy();
    }
    caravan.close();
  });
});

describe("a runtime's mount", () => {
  test("a fault of the host is reported and answered 500 internal, over fetch and node:http", async () => {
    const { createRuntime, runtimeInternals } = await runtimeModule();
    const { mountNode } = await loadDist<typeof import("../src/node/mount.ts")>("node/mount.js");
    const { host, state } = testHost({ CARAVAN_RPC_SHARED_SECRET: "secret" });
    const fault = new Error("no comparison today");
    const runtime = createRuntime({
      ...host,
      equal: () => {
        throw fault;
      },
    });
    runtime.provide(Ledger, { add() {}, clear() {}, listAll() {}, touch() {} } as never);
    const portable = runtime.mount([Ledger]);
    assert.equal("node" in portable, false);
    const request = new Request("http://app/_caravan/rpc/Ledger/clear", { method: "POST", headers: { "X-Caravan-Rpc-Version": "2" } });
    const answer = await portable.fetch(request)!;
    assert.equal(answer.status, 500);
    assert.equal(((await answer.json()) as { error: { code: string } }).error.code, "internal");
    const caravan = mountNode(runtimeInternals(runtime), [Ledger]);
    const port = await listen((req, res) => void caravan.node(req, res));
    assert.equal(await status(port, callWith(EMPTY)), 500);
    assert.deepStrictEqual(state.reported, [fault, fault]);
  });
});

describe("the types, strict and with skipLibCheck off", () => {
  const COMMON = `
import { client, mount, provide, run, serve, type MainControl, type Mount, type ServeOptions, type ServingHandle } from "caravan-rpc";
import { createRuntime, type Mount as PortableMount } from "caravan-rpc/portable";
import { Audit } from "./audit.caravan.ts";
import { Ledger } from "./ledger.caravan.ts";

const value: Promise<number> = run(async ({ signal, waitForMain }) => {
  waitForMain();
  signal.addEventListener("abort", () => {}, { once: true });
  signal.throwIfAborted();
  return signal.aborted ? 1 : 2;
});
const main = (control: MainControl): void => void control;
void run(main, { beforeReady: async (handle: ServingHandle) => void \`\${handle.address} \${handle.port} \${handle.draining}\` });
const options: ServeOptions = { port: 9100, host: "::", maxBodyBytes: 1, beforeReady: (handle) => handle.drain() };
void serve([Ledger], options);
void serve();
const caravan: Mount = mount([Ledger]);
const portable: PortableMount = caravan;
// @ts-expect-error a caller's module can only call
void serve([Audit]);
// @ts-expect-error an unknown option
void serve([Ledger], { hostname: "x" });
const states: boolean[] = [caravan.ready, caravan.draining];
caravan.drain();
caravan.drain(false);
caravan.close();
void [value, portable, states, client, provide, createRuntime];
`;
  const FETCH = `
const app = (request: Request): Response => new Response(request.url);
const handler = (request: Request): Response | Promise<Response> => caravan.fetch(request) ?? app(request);
const signalled = (control: MainControl): AbortSignal => control.signal;
void run(async ({ signal }) => { await fetch("http://orders", { signal }); });
void [handler, signalled];
`;
  const consumers: [string, object, string][] = [
    [
      "@types/node",
      { types: ["node"] },
      `${FETCH}
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { setTimeout as wait } from "node:timers/promises";
createServer((req: IncomingMessage, res: ServerResponse) => { if (!caravan.node(req, res)) res.end(); }).on("checkContinue", (req, res) => void caravan.node(req, res));
void run(async ({ signal }) => { await wait(5, undefined, { signal }); });
`,
    ],
    ["the dom library", { lib: ["esnext", "dom", "dom.iterable"] }, FETCH],
    ["neither", {}, "void caravan.fetch({ method: 'GET', url: 'http://a/', headers: { get: () => null, *[Symbol.iterator]() {} }, body: null })?.then((r) => r.status);\n"],
  ];
  for (const [what, changes, more] of consumers) {
    test(`a consumer with ${what}`, () => {
      const project = wagonProject();
      mkdirSync(join(project, "node_modules", "@types"));
      if (what === "@types/node") symlinkSync(join(PACKAGE, "node_modules", "@types", "node"), join(project, "node_modules", "@types", "node"), "dir");
      writeFileSync(join(project, "app.ts"), `${COMMON}${more}`);
      strictConfig(project, ["app.ts"], changes);
      const done = tsc(project);
      assert.equal(done.status, 0, done.stdout + done.stderr);
    });
  }

  test("the emitted types an author reaches name no Node type or module", () => {
    const files = readdirSync(join(PACKAGE, "dist"), { recursive: true, encoding: "utf8" }).filter((file) => file.endsWith(".d.ts") && !file.startsWith("cli"));
    assert.ok(files.includes(join("node", "process.d.ts")));
    for (const file of files) assert.doesNotMatch(readFileSync(join(PACKAGE, "dist", file), "utf8"), /["']node:|NodeJS\.|reference types=/, file);
  });
});
