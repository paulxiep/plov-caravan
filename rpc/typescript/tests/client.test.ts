// One call over the wire (wire/wire-v2.md §5): one request, no redirect
// followed, one deadline over the headers and the whole body, every envelope
// violation a transport error, the trace context of each call its own, and
// nothing left to keep the process alive once the call settles.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import { loadDist } from "./support.ts";
import { errorsModule, load, testServer, type TestServer, wagonProject, wire } from "./wagons.ts";

type Method = (args?: unknown) => Promise<unknown>;
type Client = Readonly<Record<string, Method>>;

const dir = wagonProject();
const { Ledger, Declined } = await load<{ Ledger: object; Declined: new (...a: never[]) => Error }>(dir, "ledger.caravan.ts");
const sdk = await loadDist<typeof import("../src/index.ts")>("index.js");
const { RpcAuthError, RpcContractError, RpcRemoteError, RpcTransportError } = await errorsModule();
const connect = (url: string, options: object = {}): Client => sdk.client(Ledger as never, { url, ...options } as never) as Client;

const servers: TestServer[] = [];
after(async () => {
  for (const s of servers) await s.close();
});
async function server(respond: Parameters<typeof testServer>[0]): Promise<TestServer> {
  const s = await testServer(respond);
  servers.push(s);
  return s;
}

/** A server that answers every request with these bytes and headers. */
const raw = (status: number, body: string, headers: Record<string, string> = { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" }) =>
  server((_, res) => {
    res.writeHead(status, headers);
    res.end(body);
  });

/** A server that answers 413 as soon as the headers arrive, with no byte of the body read. */
async function earlyRefusal(): Promise<{ url: string; hits: () => number }> {
  let hits = 0;
  const early = createServer((_, res) => {
    hits += 1;
    wire(res, { ok: false, error: { code: "payload-too-large", message: "too large" } }, 413);
  });
  await new Promise<void>((done) => early.listen(0, "127.0.0.1", done));
  after(() => void (early.closeAllConnections(), early.close()));
  return { url: `http://127.0.0.1:${(early.address() as AddressInfo).port}`, hits: () => hits };
}

const transport = (status: number, pattern?: RegExp) => (e: unknown): boolean =>
  e instanceof RpcTransportError && e.status === status && (pattern === undefined || pattern.test(e.message));

describe("the request", () => {
  test("one POST with the Wire 2 headers, the identity, the credential and the arguments by their wire names", async () => {
    const s = await server((_, res) => wire(res, { ok: true, result: { amount: 3, tags: ["t"] } }));
    assert.deepStrictEqual(await connect(s.url, { token: "tok" })["add"]!({ entry: { amount: 3, tags: ["t"], note: undefined }, memo: "m" }), { amount: 3, tags: ["t"] });
    assert.equal(s.requests.length, 1);
    const [request] = s.requests;
    assert.equal(request!.method, "POST");
    assert.equal(request!.url, "/_caravan/rpc/Ledger/add");
    assert.equal(request!.headers["content-type"], "application/json");
    assert.equal(request!.headers["x-caravan-rpc-version"], "2");
    assert.equal(request!.headers["x-caravan-rpc-interface"], "Ledger@1.2.0");
    assert.equal(request!.headers["authorization"], "Bearer tok");
    assert.equal(request!.headers["content-length"], String(request!.body.length));
    assert.equal(request!.headers["transfer-encoding"], undefined);
    assert.equal(request!.headers["traceparent"], undefined);
    assert.equal(request!.body, '{"args":{"entry":{"amount":3,"tags":["t"]},"memo":"m"}}');
  });

  test("421 cannot replay a POST even when a second request would succeed", async () => {
    let hits = 0;
    const s = await server((_, res) => {
      hits += 1;
      if (hits > 1) return wire(res, { ok: true, result: null });
      res.writeHead(421, { "Content-Type": "application/json" });
      res.end('{"ok":false,"error":{"code":"misdirected","message":"wrong peer"}}');
    });
    const outcome = await connect(s.url)["clear"]!().catch((error: unknown) => error);
    assert.equal(s.requests.length, 1);
    assert.ok(transport(421)(outcome));
  });

  for (const field of ["code", "message"]) {
    test(`an unpaired surrogate in error.${field} is a transport error`, async () => {
      const error = { code: "Declined", message: "failed", [field]: "\ud800" };
      const s = await raw(200, JSON.stringify({ ok: false, error }));
      await assert.rejects(connect(s.url)["clear"]!(), transport(200));
    });
  }

  for (const status of [404, 503]) {
    test(`a ${status} whose error text holds half a surrogate pair keeps its category, gives no code and repairs nothing`, async () => {
      const body = '{"ok":false,"error":{"code":"c\\ud800","message":"m\\ud800"}}';
      const s = await raw(status, body);
      const outcome = (await connect(s.url)["clear"]!().catch((error: unknown) => error)) as Error & { status: number; code: string };
      assert.ok(status === 404 ? outcome instanceof RpcContractError : outcome instanceof RpcTransportError);
      assert.ok(outcome.message.includes(body));
      assert.deepStrictEqual([outcome.status, outcome.code, outcome.message.isWellFormed()], [status, "", true]);
    });
  }

  test("a large request answered 413 before its body is read: one request, a contract error", async () => {
    const s = await earlyRefusal();
    await assert.rejects(connect(s.url)["touch"]!({ id: "x".repeat(4_000_000) }), (e) => e instanceof RpcContractError && e.status === 413 && e.code === "payload-too-large");
    assert.equal(s.hits(), 1);
  });

  test("a refusal is made once: one request each, never retried", async () => {
    const s = await raw(500, '{"ok":false,"error":{"code":"internal","message":"boom"}}');
    await assert.rejects(connect(s.url)["clear"]!(), transport(500, /HTTP 500: boom/));
    await assert.rejects(connect(s.url)["clear"]!(), (e) => e instanceof RpcTransportError && e.code === "internal");
    assert.equal(s.requests.length, 2);
  });

  for (const status of [301, 302, 303, 307, 308]) {
    test(`a ${status} redirect is not followed: one request, a transport error`, async () => {
      const s = await server((request, res) => {
        res.writeHead(status, { Location: `${request.url}?again` });
        res.end();
      });
      await assert.rejects(connect(s.url)["clear"]!(), transport(status, /redirect/));
      assert.equal(s.requests.length, 1);
    });
  }
});

test("an answer that is no envelope gives the beginning of its text as the message", async () => {
  const s = await raw(404, `<html>${"x".repeat(100_000)}`);
  await assert.rejects(connect(s.url)["clear"]!(), (e) => e instanceof RpcContractError && e.status === 404 && e.message.startsWith("<html>xxx") && e.message.length === 501);
});

describe("the deadline", () => {
  test("headers that arrive late", async () => {
    const s = await server((_, res) => setTimeout(() => wire(res, { ok: true, result: null }), 1500));
    const started = Date.now();
    await assert.rejects(connect(s.url, { timeoutMs: 200 })["clear"]!(), transport(0, /no complete answer from http:\/\/\S+ within 200 ms/));
    assert.ok(Date.now() - started < 1000);
  });

  test("a body that stalls after the headers, under the same deadline", async () => {
    const s = await server((_, res) => {
      res.writeHead(200, { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2", "Content-Length": "100" });
      res.write('{"ok":true,');
    });
    const started = Date.now();
    await assert.rejects(connect(s.url, { timeoutMs: 300 })["clear"]!(), transport(0, /within 300 ms/));
    assert.ok(Date.now() - started < 1500);
  });

  test("headers at 60% of the deadline and the body at 120%: one deadline, not one per phase", async () => {
    const s = await server((_, res) => {
      setTimeout(() => {
        res.writeHead(200, { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" });
        res.write('{"ok":true,');
        setTimeout(() => res.end('"result":null}'), 300);
      }, 300);
    });
    await assert.rejects(connect(s.url, { timeoutMs: 500 })["clear"]!(), transport(0));
  });

  test("after a call settles the process can exit: no timer or connection holds it", () => {
    const script = join(dir, "exit.mjs");
    writeFileSync(
      script,
      [
        'import { createServer } from "node:http";',
        'import { client } from "caravan-rpc";',
        'import { Ledger } from "./mjs/ledger.caravan.mjs";',
        "const server = createServer((req, res) => req.resume().on('end', () => {",
        "  res.writeHead(200, { 'Content-Type': 'application/json', 'X-Caravan-Rpc-Version': '2' });",
        "  res.end('{\"ok\":true,\"result\":null}');",
        "}));",
        "server.listen(0, '127.0.0.1', async () => {",
        "  await client(Ledger, { url: `http://127.0.0.1:${server.address().port}`, timeoutMs: 60000 }).clear();",
        "  server.close();",
        "  console.log('settled');",
        "});",
        "",
      ].join("\n"),
    );
    const started = Date.now();
    const done = spawnSync(process.execPath, [script], { cwd: dir, encoding: "utf8", timeout: 20000 });
    assert.equal(done.status, 0, done.stderr);
    assert.equal(done.stdout.trim(), "settled");
    assert.ok(Date.now() - started < 10000, "the process stayed alive after the call");
  });
});

describe("the answer", () => {
  const bad200: [string, string, Record<string, string> | undefined][] = [
    ["no version header", '{"ok":true,"result":null}', { "Content-Type": "application/json" }],
    ["version 1", '{"ok":true,"result":null}', { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "1" }],
    ["no content type", '{"ok":true,"result":null}', { "X-Caravan-Rpc-Version": "2" }],
    ["text/plain", '{"ok":true,"result":null}', { "Content-Type": "text/plain", "X-Caravan-Rpc-Version": "2" }],
    ["malformed JSON", '{"ok":true,', undefined],
    ["invalid UTF-8", '{"ok":true,"result":"\xff"}', undefined],
    ["a number past a double", '{"ok":false,"error":{"code":"x","message":"m","details":1e400}}', undefined],
    ["an array", "[]", undefined],
    ["no ok", '{"result":null}', undefined],
    ["ok null", '{"ok":null}', undefined],
    ["ok a number", '{"ok":1,"result":null}', undefined],
    ["ok true without result", '{"ok":true}', undefined],
    ["ok true with an extra key", '{"ok":true,"result":null,"extra":1}', undefined],
    ["a repeated key", '{"ok":true,"ok":true,"result":null}', undefined],
    ["ok false without error", '{"ok":false}', undefined],
    ["error not an object", '{"ok":false,"error":"x"}', undefined],
    ["error with an unknown key", '{"ok":false,"error":{"code":"x","message":"m","extra":1}}', undefined],
    ["an empty code", '{"ok":false,"error":{"code":"","message":"m"}}', undefined],
    ["a code that is no string", '{"ok":false,"error":{"code":1,"message":"m"}}', undefined],
    ["no message", '{"ok":false,"error":{"code":"x"}}', undefined],
    ["a null message", '{"ok":false,"error":{"code":"x","message":null}}', undefined],
    ["details with a repeated key", '{"ok":false,"error":{"code":"x","message":"m","details":{"a":1,"a":2}}}', undefined],
    ["a result for a method that returns nothing", '{"ok":true,"result":1}', undefined],
  ];
  for (const [what, body, headers] of bad200) {
    test(`200 with ${what}: transport, status 200`, async () => {
      const s = await server((_, res) => {
        res.writeHead(200, headers ?? { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" });
        res.end(Buffer.from(body, "latin1"));
      });
      await assert.rejects(connect(s.url)["clear"]!(), transport(200));
    });
  }

  test("a result that does not fit the description: transport, status 200", async () => {
    const s = await raw(200, '{"ok":true,"result":{"amount":1.5,"tags":[]}}');
    await assert.rejects(connect(s.url)["add"]!({ entry: { amount: 1, tags: [] } }), transport(200, /entry|result\.amount/));
  });

  test("a media type with parameters is accepted", async () => {
    const s = await raw(200, '{"ok":true,"result":null}', { "Content-Type": "Application/JSON ; charset=utf-8", "X-Caravan-Rpc-Version": "2" });
    assert.equal(await connect(s.url)["clear"]!(), undefined);
  });

  test("401 is an auth error, even with a body that is no JSON", async () => {
    const s = await raw(401, "nope", {});
    await assert.rejects(connect(s.url)["clear"]!(), (e) => e instanceof RpcAuthError && e.status === 401 && e.code === "unauthenticated" && e.message === "nope");
  });

  for (const status of [400, 404, 413]) {
    test(`${status} is a contract error with the answer's code and message`, async () => {
      const s = await raw(status, `{"ok":false,"error":{"code":"c${status}","message":"m"}}`);
      await assert.rejects(connect(s.url)["clear"]!(), (e) => e instanceof RpcContractError && !(e instanceof RpcAuthError) && e.status === status && e.code === `c${status}` && e.message === "m");
    });
  }

  test("503 is a transport error", async () => {
    const s = await raw(503, '{"ok":false,"error":{"code":"unavailable","message":"later"}}');
    await assert.rejects(connect(s.url)["clear"]!(), (e) => e instanceof RpcTransportError && e.status === 503 && e.code === "unavailable");
  });

  test("declared errors as interface.md §6 lists them", async () => {
    const cases: [string, string, "declared" | "generic", unknown][] = [
      ["add", '{"code":"Declined","message":"m","details":{"reason":"r"}}', "declared", { reason: "r" }],
      ["add", '{"code":"Declined","message":"m"}', "generic", undefined],
      ["add", '{"code":"Declined","message":"m","details":null}', "generic", undefined],
      ["add", '{"code":"Declined","message":"m","details":{"reason":1}}', "generic", { reason: 1 }],
      ["clear", '{"code":"Missing","message":"m"}', "declared", undefined],
      ["clear", '{"code":"Missing","message":"m","details":{"a":1}}', "generic", { a: 1 }],
      ["clear", '{"code":"Declined","message":"m","details":{"reason":"r"}}', "generic", { reason: "r" }],
      ["clear", '{"code":"Other","message":"m"}', "generic", undefined],
    ];
    for (const [method, error, kind, details] of cases) {
      const s = await raw(200, `{"ok":false,"error":${error}}`);
      const args = method === "add" ? { entry: { amount: 1, tags: [] } } : undefined;
      const caught = await connect(s.url)[method]!(args).then(
        () => assert.fail("resolved"),
        (e: unknown) => e,
      );
      assert.ok(caught instanceof RpcRemoteError, error);
      assert.equal(caught.message, "m");
      assert.equal(caught.constructor.name !== "RpcRemoteError", kind === "declared", error);
      assert.deepStrictEqual(caught.details, details, error);
    }
    const s = await raw(200, '{"ok":false,"error":{"code":"Declined","message":"m","details":{"reason":"r"}}}');
    await assert.rejects(connect(s.url)["add"]!({ entry: { amount: 1, tags: [] } }), (e) => e instanceof Declined);
  });
});

describe("the trace context", () => {
  test("each call sends its own: two concurrent calls with different contexts do not mix", async () => {
    // The first of each pair waits longest, so the calls interleave.
    const s = await server((request, res) => setTimeout(() => wire(res, { ok: true, result: null }), request.body.includes('1"') ? 150 : 30));
    const a = { traceparent: "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", tracestate: "a=1" };
    const b = { traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", tracestate: "" };
    const ledger = connect(s.url);
    const pair = async (tag: string, context: typeof a): Promise<void> => {
      await Promise.all([ledger["touch"]!({ id: `${tag}1` }), ledger["touch"]!({ id: `${tag}2` })]);
      assert.deepStrictEqual(sdk.currentTraceContext(), context);
      await ledger["touch"]!({ id: `${tag}3` });
    };
    await Promise.all([sdk.withTraceContext(a, () => pair("a", a)), sdk.withTraceContext(b, () => pair("b", b))]);
    const sent = Object.fromEntries(s.requests.map((r) => [(JSON.parse(r.body) as { args: { id: string } }).args.id, [r.headers["traceparent"], r.headers["tracestate"]]]));
    assert.deepStrictEqual(sent, {
      a1: [a.traceparent, "a=1"],
      a2: [a.traceparent, "a=1"],
      a3: [a.traceparent, "a=1"],
      b1: [b.traceparent, undefined],
      b2: [b.traceparent, undefined],
      b3: [b.traceparent, undefined],
    });
    assert.deepStrictEqual(sdk.currentTraceContext(), { traceparent: "", tracestate: "" });
  });

  test("a trace context is two strings", () => {
    assert.throws(() => sdk.withTraceContext({ traceparent: 1 } as never, () => 0), TypeError);
  });
});
