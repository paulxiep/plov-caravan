// The SDK's own listener over raw TCP: when a body is read, that every answer
// arrives whole, and what a drain waits for (wire/wire-v2.md §4,
// wire/startup-v2.md §9.1, §10).

import assert from "node:assert/strict";
import { after, describe, test } from "node:test";
import { answersIn, callWith, head, HEALTH, Raw, sleep, until } from "./raw.ts";
import { loadDist, readAnswer } from "./support.ts";
import { load, runtimeModule, testHost, wagonProject, testServer, wire } from "./wagons.ts";

type ListenerModule = typeof import("../src/node/listener.ts");
type ServingModule = typeof import("../src/serving.ts");
type Listener = Awaited<ReturnType<ListenerModule["openListener"]>>;
type Limits = NonNullable<Parameters<ListenerModule["openListener"]>[2]>;

const { openListener, LISTENER_LIMITS } = await loadDist<ListenerModule>("node/listener.js");
const { prepare } = await loadDist<ServingModule>("serving.js");
const { createRuntime, runtimeInternals } = await runtimeModule();
const { Ledger } = await load<{ Ledger: object }>(wagonProject(), "ledger.caravan.ts");

const SERVED = '{"ok":true,"result":null}';
const EMPTY = '{"args":{}}';
const HELD = '{"args":{"id":"held"}}';
const TOUCH = "/_caravan/rpc/Ledger/touch";
const LIMIT = 1_000;

const open: Listener[] = [];
after(async () => {
  for (const listener of open) listener.drain();
  await Promise.all(open.map((listener) => listener.closed));
});

interface Setup {
  readonly limits?: Partial<Limits>;
  readonly settings?: Record<string, string>;
  readonly starting?: boolean;
  readonly maxBodyBytes?: number;
  readonly big?: string;
}

/** A listener of Ledger on a free port. `touch` holds until `release`; every other method answers at once. */
async function start({ limits = {}, settings = {}, starting = false, maxBodyBytes = LIMIT, big = "" }: Setup = {}) {
  const { host, state } = testHost({ CARAVAN_RPC_SHARED_SECRET: "secret", ...settings });
  const runtime = createRuntime(host);
  const calls: string[] = [];
  const releases: (() => void)[] = [];
  runtime.provide(
    Ledger as never,
    {
      add: ({ entry }: { entry: unknown }) => (calls.push("add"), entry),
      clear: () => void calls.push("clear"),
      listAll: () => (calls.push("listAll"), [{ amount: 1, note: big, tags: [] }]),
      touch: () => (calls.push("touch"), new Promise<void>((done) => releases.push(done))),
    } as never,
  );
  const inner = runtimeInternals(runtime);
  const plan = prepare(inner, { by: "serve", wagons: [Ledger], listen: { port: 0, host: "127.0.0.1", maxBodyBytes } });
  const listener = await openListener(plan, host.report, { ...LISTENER_LIMITS, ...limits });
  open.push(listener);
  if (!starting) listener.serve();
  const release = (): void => {
    for (const done of releases.splice(0)) done();
  };
  return { listener, port: listener.port, calls, release, state };
}

const code = (body: string): string => readAnswer<{ error: { code: string } }>(body).error.code;

describe("no body is waited for before step 6", () => {
  const cases: [string, number, string, Parameters<typeof head>[0]][] = [
    ["step 1, no wire version", 400, "unsupported-version", { headers: { "X-Caravan-Rpc-Version": null } }],
    ["step 2, a wrong credential", 401, "unauthenticated", { headers: { Authorization: "Bearer wrong" } }],
    ["step 2, a repeated Authorization", 401, "unauthenticated", { headers: { Authorization: ["Bearer secret", "Bearer secret"] } }],
    ["step 4, an unknown interface", 404, "unknown-interface", { target: "/_caravan/rpc/Nothing/clear" }],
    ["step 4, an unknown method", 404, "unknown-method", { target: "/_caravan/rpc/Ledger/nothing" }],
    ["step 4, another HTTP method", 405, "bad-request", { method: "PUT" }],
    ["step 5, a newer minor version", 400, "interface-mismatch", { headers: { "X-Caravan-Rpc-Interface": "Ledger@1.3.0" } }],
  ];
  for (const [what, status, expected, options] of cases) {
    test(`${what}: ${status} whole while the body is withheld; a served call waits for its body`, async () => {
      const { port, calls } = await start();
      const control = await Raw.open(port, head({ headers: { "Content-Length": String(EMPTY.length) } }));
      const raw = await Raw.open(port, head({ ...options, headers: { "Content-Length": "500", ...options?.headers } }));
      const answer = await raw.answer();
      assert.equal(answer.status, status);
      assert.equal(code(answer.body), expected);
      assert.equal(answer.headers.get("content-type"), "application/json");
      assert.equal(answer.headers.get("x-caravan-rpc-version"), "2");
      assert.equal(control.received, "");
      assert.deepStrictEqual(calls, []);
      control.send(EMPTY);
      assert.equal((await control.answer()).body, SERVED);
      raw.socket.destroy();
      control.socket.destroy();
    });
  }

  test("step 3, starting: 503 for health and an authenticated call; served once ready", async () => {
    const { listener, port } = await start({ starting: true });
    const call = await Raw.open(port, head({ headers: { "Content-Length": "500" } }));
    assert.equal(code((await call.answer()).body), "unavailable");
    const health = await Raw.open(port, HEALTH);
    assert.equal((await health.answer()).status, 503);
    const anonymous = await Raw.open(port, head({ headers: { Authorization: null } }));
    assert.equal((await anonymous.answer()).status, 401);
    listener.serve();
    health.send(HEALTH);
    assert.deepStrictEqual((await health.answers(2)).map((a) => a.status), [503, 200]);
    for (const raw of [call, health, anonymous]) raw.socket.destroy();
  });

  test("a declared length over the limit: 413 with no byte of the body sent", async () => {
    const { port, calls } = await start();
    const raw = await Raw.open(port, head({ headers: { "Content-Length": String(LIMIT + 1) } }));
    assert.equal(code((await raw.answer()).body), "payload-too-large");
    assert.deepStrictEqual(calls, []);
    raw.socket.destroy();
  });

  test("a body of the limit exactly is served", async () => {
    const { port } = await start();
    const raw = await Raw.open(port, callWith(EMPTY.padEnd(LIMIT)));
    assert.equal((await raw.answer()).body, SERVED);
    raw.socket.destroy();
  });
});

describe("Expect", () => {
  const EXPECT = { Expect: "100-continue", "Content-Length": String(EMPTY.length) };

  test("a served call gets one 100 Continue, then its answer", async () => {
    const { port } = await start();
    const raw = await Raw.open(port, head({ headers: EXPECT }));
    assert.equal((await raw.answer()).status, 100);
    raw.send(EMPTY);
    const answers = await raw.answers(2);
    assert.deepStrictEqual(answers.map((a) => a.status), [100, 200]);
    assert.equal(answers[1]!.headers.get("connection"), "keep-alive");
    raw.socket.destroy();
  });

  for (const [what, status, headers] of [
    ["a wrong credential", 401, { ...EXPECT, Authorization: "Bearer wrong" }],
    ["a declared length over the limit", 413, { ...EXPECT, "Content-Length": String(LIMIT + 1) }],
  ] as const) {
    test(`${what}: ${status} and no 100 Continue`, async () => {
      const { port } = await start({ limits: { discardMs: 50 } });
      const raw = await Raw.open(port, head({ headers }));
      await raw.closed;
      assert.equal(raw.error, undefined);
      assert.ok(raw.received.startsWith(`HTTP/1.1 ${status} `), raw.received);
      assert.equal(raw.received.includes("100 Continue"), false);
    });
  }

  test("any other expectation is ignored", async () => {
    const { port } = await start();
    const raw = await Raw.open(port, callWith(EMPTY, { headers: { Expect: "a-miracle" } }));
    assert.equal((await raw.answer()).status, 200);
    raw.socket.destroy();
  });
});

describe("lengths and codings", () => {
  // Node's parser refuses these itself, with a body that is no wire envelope.
  for (const [what, headers, body] of [
    ["conflicting lengths", { "Content-Length": ["11", "12"] }, EMPTY],
    ["equal repeated lengths", { "Content-Length": ["11", "11"] }, EMPTY],
    ["a length and the chunked coding", { "Content-Length": "11", "Transfer-Encoding": "chunked" }, "b\r\n" + EMPTY + "\r\n0\r\n\r\n"],
  ] as const) {
    test(`${what}: 400, and the provider is never called`, async () => {
      const { port, calls } = await start();
      const raw = await Raw.open(port, head({ headers }) + body);
      await raw.closed;
      assert.ok(raw.received.startsWith("HTTP/1.1 400 "), raw.received);
      assert.equal(raw.received.split("HTTP/1.1 ").length, 2, raw.received);
      assert.deepStrictEqual(calls, []);
    });
  }

  test("a chunked body is served", async () => {
    const { port } = await start();
    const raw = await Raw.open(port, head({ headers: { "Transfer-Encoding": "chunked" } }) + '4\r\n{"ar\r\n');
    await sleep(20);
    raw.send('7\r\ngs":{}}\r\n0\r\n\r\n');
    assert.equal((await raw.answer()).body, SERVED);
    raw.socket.destroy();
  });

  test("a transfer coding beside chunked is not undone, so the body is refused", async () => {
    const { port, calls } = await start();
    const raw = await Raw.open(port, head({ headers: { "Transfer-Encoding": "gzip, chunked" } }) + `b\r\n${EMPTY}\r\n0\r\n\r\n`);
    assert.equal(code((await raw.answer()).body), "bad-request");
    assert.deepStrictEqual(calls, []);
    raw.socket.destroy();
  });

  test("a chunked body over the limit: 413 before it ends", async () => {
    const { port, calls } = await start();
    const raw = await Raw.open(port, head({ headers: { "Transfer-Encoding": "chunked" } }));
    raw.send(`${(LIMIT + 1).toString(16)}\r\n${" ".repeat(LIMIT + 1)}\r\n`);
    const answer = await raw.answer();
    assert.equal(code(answer.body), "payload-too-large");
    assert.deepStrictEqual(calls, []);
    raw.socket.destroy();
  });

  test("a body that stops short of its length: 400 when the client has gone quiet, and when it ends its side", async () => {
    const { port, calls } = await start({ limits: { readStallMs: 100, discardMs: 50 } });
    const quiet = await Raw.open(port, head({ headers: { "Content-Length": "11" } }) + '{"args"');
    const answer = await quiet.answer();
    assert.equal(code(answer.body), "bad-request");
    await quiet.closed;
    const ended = await Raw.open(port, head({ headers: { "Content-Length": "11" } }) + '{"args"');
    ended.socket.end();
    await ended.closed;
    assert.deepStrictEqual(calls, []);
  });

  test("a body that comes slowly, but comes, is not cut short", async () => {
    const { port } = await start({ limits: { readStallMs: 1_000 } });
    const raw = await Raw.open(port, head({ headers: { "Content-Length": String(EMPTY.length) } }));
    for (const char of EMPTY) {
      await sleep(120);
      raw.send(char);
    }
    assert.equal((await raw.answer()).body, SERVED);
    raw.socket.destroy();
  });
});

describe("answers", () => {
  test("a client that writes 12 MB before it reads still gets the whole refusal, and no reset", async () => {
    const { port } = await start();
    const size = 12 * 1024 * 1024;
    for (const [expected, headers] of [["unauthenticated", { Authorization: "Bearer wrong" }], ["payload-too-large", {}]] as const) {
      const raw = await Raw.open(port);
      raw.socket.pause();
      raw.send(head({ headers: { "Content-Length": String(size), ...headers } }));
      await new Promise<void>((done, failed) => {
        raw.socket.once("error", failed);
        raw.socket.write(Buffer.alloc(size, 32), () => done());
      });
      raw.socket.resume();
      assert.equal(code((await raw.answer()).body), expected);
      raw.send(callWith(EMPTY));
      assert.equal((await raw.answers(2))[1]!.status, 200);
      assert.equal(raw.error, undefined);
      raw.socket.destroy();
    }
  });

  test("a client that never stops sending has the whole answer at once, and is cut at the bound", async () => {
    for (const limits of [{ discardMs: 1_500 }, { discardMs: 60_000, discardBytes: 100_000 }]) {
      const { port } = await start({ limits });
      const raw = await Raw.open(port, head({ headers: { Authorization: "Bearer wrong", "Transfer-Encoding": "chunked" } }));
      const sending = setInterval(() => raw.send(`1000\r\n${" ".repeat(4096)}\r\n`), 5);
      const before = Date.now();
      assert.equal((await raw.answer()).status, 401);
      assert.ok(Date.now() - before < 1_000, "the answer does not wait for the discard");
      await raw.closed;
      clearInterval(sending);
      assert.ok(Date.now() - before < 5_000);
    }
  });

  test("a client that resets while its body is dropped harms no other", async () => {
    const { port } = await start();
    for (let i = 0; i < 5; i += 1) {
      const raw = await Raw.open(port, head({ headers: { Authorization: "Bearer wrong", "Content-Length": "5000" } }) + "x");
      await raw.answer();
      raw.socket.resetAndDestroy();
    }
    const raw = await Raw.open(port, callWith(EMPTY));
    assert.equal((await raw.answer()).status, 200);
    raw.socket.destroy();
  });

  test("a connection is used again after any answer, a refused body included", async () => {
    const { port } = await start();
    const raw = await Raw.open(port);
    const refused = { Authorization: "Bearer wrong" };
    const sent = [callWith(EMPTY), head({ headers: refused }), HEALTH, callWith(EMPTY, { headers: refused }), callWith(EMPTY)];
    for (const [i, text] of sent.entries()) {
      raw.send(text);
      await raw.answers(i + 1);
    }
    assert.deepStrictEqual((await raw.answers(5)).map((a) => [a.status, a.headers.get("connection")]), [200, 401, 200, 401, 200].map((each) => [each, "keep-alive"]));
    raw.socket.destroy();
  });

  // What is refused or answered without its body, its status and the request.
  const body = "x".repeat(LIMIT + 1);
  const refusals: [string, number, string][] = [
    ["a refused credential", 401, callWith(EMPTY, { headers: { Authorization: "Bearer wrong" } })],
    ["an unknown interface", 404, callWith(EMPTY, { target: "/_caravan/rpc/Other/clear" })],
    ["a length over the limit", 413, callWith(body)],
    ["a chunked body over the limit", 413, `${head({ headers: { "Transfer-Encoding": "chunked" } })}${body.length.toString(16)}\r\n${body}\r\n0\r\n\r\n`],
    ["an argument that does not fit", 400, callWith('{"args":{"no":1}}')],
    ["a health request with a body", 200, callWith(EMPTY, { method: "GET", target: "/_caravan/health", headers: {} })],
  ];
  for (const [what, expected, text] of refusals) {
    test(`${what}, and a call behind it in the same packet: the call runs once and is answered`, async () => {
      const { port, calls } = await start();
      const raw = await Raw.open(port, text + callWith(EMPTY));
      assert.deepStrictEqual((await raw.answers(2)).map((a) => a.status), [expected, 200]);
      assert.deepStrictEqual(calls, ["clear"]);
      raw.socket.destroy();
    });
  }

  test("behind an Expect that was never told to go on, a call is answered or does not run", async () => {
    const expect = { Expect: "100-continue" };
    const refused = callWith(EMPTY, { headers: { Authorization: "Bearer wrong", ...expect } });
    const health = HEALTH.replace("\r\n\r\n", "\r\nExpect: 100-continue\r\n\r\n");
    // In one packet, and with the body and the call behind it a little later.
    for (const [text, cut] of [[refused, 0], [refused, EMPTY.length], [health, 0]] as const) {
      const { port, calls } = await start();
      const all = callWith(EMPTY) + text + callWith(EMPTY);
      const at = cut === 0 ? all.length : all.length - callWith(EMPTY).length - cut;
      const raw = await Raw.open(port, all.slice(0, at));
      await sleep(50);
      raw.send(all.slice(at) === "" ? HEALTH : all.slice(at) + HEALTH);
      await Promise.race([raw.closed, raw.answers(5).catch(() => {})]);
      await sleep(50);
      const served = answersIn(raw.received).filter((a) => a.body === SERVED).length;
      assert.equal(served, calls.length, raw.received);
      raw.socket.destroy();
    }
  });

  test("nothing runs behind an answer that ends the connection", async () => {
    const { port, calls } = await start();
    // The client asked to be told to send its body, was refused, and sends it and a call all the same.
    const refused = callWith(EMPTY, { headers: { Authorization: "Bearer wrong", Expect: "100-continue" } });
    for (const pause of [0, 50]) {
      const raw = await Raw.open(port, refused.slice(0, -EMPTY.length));
      await sleep(pause);
      raw.send(EMPTY + callWith(EMPTY));
      assert.deepStrictEqual((await raw.answers(1)).map((a) => [a.status, a.headers.get("connection")]), [[401, "close"]]);
      await raw.closed;
    }
    assert.deepStrictEqual(calls, []);
  });

  test("pipelined requests are answered in their order, however long the first takes", async () => {
    const { port, release, calls } = await start({ limits: { writeStallMs: 600 } });
    const raw = await Raw.open(port, callWith(HELD, { target: TOUCH }) + HEALTH + callWith(EMPTY).repeat(20));
    await until("the held call", () => calls.includes("touch"));
    await sleep(900);
    assert.equal(raw.received, "");
    release();
    assert.deepStrictEqual((await raw.answers(22)).map((a) => a.status), Array(22).fill(200));
    raw.socket.destroy();
  });

  test("an absolute-form target, a query, a path that is not normalized", async () => {
    const { port } = await start();
    const status = async (text: string): Promise<number> => {
      const raw = await Raw.open(port, text);
      const answer = await raw.answer();
      raw.socket.destroy();
      return answer.status;
    };
    assert.equal(await status(callWith(EMPTY, { target: "http://elsewhere:1/_caravan/rpc/Ledger/clear?x=/a" })), 200);
    assert.equal(await status(callWith(EMPTY, { target: "/_caravan/x/../rpc/Ledger/clear" })), 404);
    assert.equal(await status(callWith(EMPTY, { target: "/_caravan/rpc/%4Cedger/clear" })), 404);
    assert.equal(await status(callWith(EMPTY, { target: "/other" })), 404);
  });

  test("HEAD: the headers and the length, no body, and the connection goes on", async () => {
    const { port } = await start();
    const raw = await Raw.open(port, "HEAD /_caravan/health HTTP/1.1\r\nHost: x\r\n\r\n");
    const answer = await raw.answer({ head: true });
    assert.equal(answer.status, 405);
    assert.ok(Number(answer.headers.get("content-length")) > 0);
    raw.send(HEALTH);
    await until("the next answer", () => raw.received.includes('{"ok":true}'));
    assert.equal(raw.received.split("\r\n\r\n").length, 3);
    raw.socket.destroy();
  });

  test("a large answer arrives whole", async () => {
    const big = "x".repeat(5_000_000);
    const { port } = await start({ big });
    const raw = await Raw.open(port, callWith(EMPTY, { target: "/_caravan/rpc/Ledger/list_all" }));
    const { body } = await raw.answer();
    assert.deepStrictEqual(readAnswer(body), { ok: true, result: [{ amount: 1, note: big, tags: [] }] });
    raw.socket.destroy();
  });

  test("a client that stops reading is cut once the answer makes no progress", async () => {
    const { port, calls } = await start({ big: "x".repeat(40_000_000), limits: { writeStallMs: 200 } });
    const raw = await Raw.open(port);
    raw.socket.pause();
    raw.send(callWith(EMPTY, { target: "/_caravan/rpc/Ledger/list_all" }));
    await until("the call", () => calls.includes("listAll"));
    await sleep(600);
    raw.socket.resume();
    await raw.closed;
    assert.ok(raw.received.length < 40_000_000);
  });
});

describe("the drain", () => {
  test("a held call completes while health and new calls get 503 on new connections; then the port is closed", async () => {
    const { listener, port, calls, release } = await start();
    const held = await Raw.open(port, callWith(HELD, { target: TOUCH }));
    await until("the held call", () => calls.includes("touch"));
    listener.drain();
    assert.equal(listener.draining, true);
    for (const text of [HEALTH, callWith(EMPTY)]) {
      const raw = await Raw.open(port, text);
      const answer = await raw.answer();
      assert.equal(answer.status, 503);
      assert.equal(answer.headers.get("connection"), "close");
      await raw.closed;
    }
    const anonymous = await Raw.open(port, callWith(EMPTY, { headers: { Authorization: null } }));
    assert.equal((await anonymous.answer()).status, 401);
    release();
    const answer = await held.answer();
    assert.equal(answer.body, SERVED);
    assert.equal(answer.headers.get("connection"), "close");
    await listener.closed;
    await assert.rejects(Raw.open(port), /ECONNREFUSED/);
    assert.deepStrictEqual(calls, ["touch"]);
  });

  test("a refused Expect between two calls in flight loses neither", async () => {
    const { listener, port, calls, release } = await start();
    const held = callWith(HELD, { target: TOUCH });
    const raw = await Raw.open(port, held + callWith(EMPTY, { headers: { Authorization: "Bearer wrong", Expect: "100-continue" } }) + held);
    await until("the held calls", () => calls.length === 2);
    listener.drain();
    release();
    await raw.closed;
    assert.deepStrictEqual((await raw.answers(4)).map((a) => a.status), [200, 100, 401, 200]);
  });

  test("pipelined calls in flight are all answered, and only the last answer ends the connection", async () => {
    const { listener, port, calls, release } = await start();
    const raw = await Raw.open(port, callWith(HELD, { target: TOUCH }).repeat(5));
    await until("the held calls", () => calls.length === 5);
    listener.drain();
    // One more, sent during the drain: refused, and now the last.
    raw.send(callWith(EMPTY));
    await sleep(100);
    release();
    await raw.closed;
    await listener.closed;
    assert.deepStrictEqual(
      (await raw.answers(6)).map((a) => [a.status, a.headers.get("connection")]),
      [...Array(5).fill([200, "keep-alive"]), [503, "close"]],
    );
    assert.equal(calls.length, 5);
  });

  test("a call whose body is still coming when the drain begins is served", async () => {
    const { listener, port } = await start();
    const raw = await Raw.open(port, head({ headers: { "Content-Length": String(EMPTY.length) } }) + EMPTY.slice(0, 3));
    await sleep(50);
    listener.drain();
    await sleep(50);
    raw.send(EMPTY.slice(3));
    assert.equal((await raw.answer()).body, SERVED);
    await listener.closed;
  });

  test("a continuous stream of new requests does not hold it", async () => {
    const { listener, port, release, calls } = await start({ limits: { closeMs: 200 } });
    const held = await Raw.open(port, callWith(HELD, { target: TOUCH }));
    await until("the held call", () => calls.includes("touch"));
    listener.drain();
    // Each withholds its body, so it lasts until its body is given up, and many overlap at every moment.
    const stream: Promise<number>[] = [];
    const opening = setInterval(() => {
      const request = Raw.open(port, head({ headers: { "Content-Length": "500" } }));
      stream.push(request.then(async (raw) => (await raw.answer()).status).catch(() => 0));
    }, 10);
    await until("new requests during the drain", () => stream.length > 50);
    release();
    assert.equal((await held.answer()).body, SERVED);
    const before = Date.now();
    await listener.closed;
    const took = Date.now() - before;
    clearInterval(opening);
    assert.ok(took < 1_500, `${took} ms`);
    const answered = await Promise.all(stream);
    // All but those that were still connecting when the listener closed.
    assert.ok(answered.filter((status) => status === 503).length > 25);
  });

  test("an idle connection, a silent one, a half-sent head and a withheld body do not hold it beyond the bound", async () => {
    const { listener, port } = await start({ limits: { closeMs: 200 } });
    const idle = await Raw.open(port, HEALTH);
    await idle.answer();
    const silent = await Raw.open(port);
    const half = await Raw.open(port, "POST /_caravan/rpc/Ledger/clear HTTP/1.1\r\nHost:");
    await sleep(30);
    listener.drain();
    const before = Date.now();
    await listener.closed;
    assert.ok(Date.now() - before < 3_000, `${Date.now() - before} ms`);
    await Promise.all([idle.closed, silent.closed, half.closed]);
  });

  test("a client that never reads its answer holds it no longer than the bound on progress", async () => {
    const { listener, port, calls } = await start({ big: "x".repeat(40_000_000), limits: { writeStallMs: 300, closeMs: 100 } });
    const raw = await Raw.open(port);
    raw.socket.pause();
    raw.send(callWith(EMPTY, { target: "/_caravan/rpc/Ledger/list_all" }));
    await until("the call", () => calls.includes("listAll"));
    listener.drain();
    const before = Date.now();
    await listener.closed;
    assert.ok(Date.now() - before < 4_000, `${Date.now() - before} ms`);
    raw.socket.destroy();
  });

  test("a call whose client has gone is still waited for", async () => {
    const { listener, port, calls, release } = await start({ limits: { closeMs: 50 } });
    const raw = await Raw.open(port, callWith(HELD, { target: TOUCH }));
    await until("the held call", () => calls.includes("touch"));
    raw.socket.resetAndDestroy();
    listener.drain();
    let closed = false;
    void listener.closed.then(() => (closed = true));
    await sleep(300);
    assert.equal(closed, false);
    release();
    await listener.closed;
  });

  test("a refusal whose client still sends is delivered whole during the drain", async () => {
    const { listener, port } = await start({ limits: { closeMs: 50 } });
    const size = 4_000_000;
    const raw = await Raw.open(port);
    raw.socket.pause();
    raw.send(head({ headers: { Authorization: "Bearer wrong", "Content-Length": String(size) } }));
    await sleep(50);
    listener.drain();
    await new Promise<void>((done, failed) => {
      raw.socket.once("error", failed);
      raw.socket.write(Buffer.alloc(size, 32), () => done());
    });
    raw.socket.resume();
    await raw.closed;
    assert.equal(raw.error, undefined);
    assert.equal(raw.received.startsWith("HTTP/1.1 401 "), true);
    await listener.closed;
  });

  test("drain twice is drain once; serve after it changes nothing", async () => {
    const { listener } = await start();
    listener.drain();
    listener.drain();
    listener.serve();
    assert.equal(listener.draining, true);
    await listener.closed;
  });
});

describe("binding", () => {
  test("an address in use: rejects with Node's error, and owned nothing", async () => {
    const { port } = await start();
    const { host } = testHost({ CARAVAN_RPC_SHARED_SECRET: "secret" });
    const runtime = createRuntime(host);
    const nothing = (): void => {};
    runtime.provide(Ledger as never, { add: nothing, clear: nothing, listAll: nothing, touch: nothing } as never);
    const inner = runtimeInternals(runtime);
    const plan = prepare(inner, { by: "serve", wagons: [Ledger], listen: { port, host: "127.0.0.1" } });
    const owned: boolean[] = [];
    const watched = {
      ...plan,
      own: () => {
        owned.push(true);
        return () => void owned.push(false);
      },
    };
    await assert.rejects(openListener(watched, host.report), (error: NodeJS.ErrnoException) => error.code === "EADDRINUSE");
    assert.deepStrictEqual(owned, []);
  });

  describe("whose a call is, beside a start that fails", () => {
    /** A runtime with the role `serve:Ledger`, a provider of its own and a live peer, and a port another server holds. */
    async function process(role = "serve:Ledger") {
      const taken = await start();
      const peer = await testServer((_, response) => wire(response, { ok: true, result: null }));
      after(() => peer.close());
      const { host } = testHost({ CARAVAN_RPC_SHARED_SECRET: "secret", CARAVAN_RPC_ROLE: role, CARAVAN_RPC_PEER_LEDGER: peer.url });
      const runtime = createRuntime(host);
      let local = 0;
      const nothing = (): void => {};
      runtime.provide(Ledger as never, { add: nothing, clear: () => void (local += 1), listAll: nothing, touch: nothing } as never);
      const client = () => runtime.client(Ledger as never) as { clear(): Promise<void> };
      const saved = client();
      const listen = (port: number): Promise<Listener> =>
        openListener(prepare(runtimeInternals(runtime), { by: "serve", wagons: [Ledger], listen: { port, host: "127.0.0.1" } }), host.report);
      return {
        runtime,
        listen,
        fail: () => assert.rejects(listen(taken.port), (error: NodeJS.ErrnoException) => error.code === "EADDRINUSE"),
        /** Where a client saved from the beginning and a new one call. */
        async callees(): Promise<string[]> {
          const callees: string[] = [];
          for (const each of [saved, client()]) {
            const before = [local, peer.requests.length] as const;
            await each.clear();
            callees.push(`${local - before[0]} local, ${peer.requests.length - before[1]} remote`);
          }
          return callees;
        },
      };
    }
    const LOCAL = ["1 local, 0 remote", "1 local, 0 remote"];
    const REMOTE = ["0 local, 1 remote", "0 local, 1 remote"];

    test("the role still decides after it; then a listener that is bound, until it closes", async () => {
      const { listen, fail, callees } = await process();
      assert.deepStrictEqual(await callees(), LOCAL);
      await fail();
      assert.deepStrictEqual(await callees(), LOCAL);
      const listener = await listen(0);
      assert.deepStrictEqual(await callees(), LOCAL);
      await fail();
      assert.deepStrictEqual(await callees(), LOCAL, "the listener that is bound still serves it");
      listener.drain();
      await listener.closed;
      assert.deepStrictEqual(await callees(), REMOTE, "nothing serves it any more");
      await fail();
      assert.deepStrictEqual(await callees(), REMOTE);
    });

    test("with no role the peer is called after it, until a listener is bound", async () => {
      const { listen, fail, callees } = await process("");
      assert.deepStrictEqual(await callees(), REMOTE);
      await fail();
      assert.deepStrictEqual(await callees(), REMOTE);
      const listener = await listen(0);
      assert.deepStrictEqual(await callees(), LOCAL);
      listener.drain();
      await listener.closed;
      assert.deepStrictEqual(await callees(), REMOTE);
    });

    test("a mount of the same interface keeps it, until it closes", async () => {
      const { runtime, fail, callees } = await process();
      const mount = runtime.mount([Ledger as never]);
      await fail();
      assert.deepStrictEqual(await callees(), LOCAL);
      mount.close();
      assert.deepStrictEqual(await callees(), REMOTE);
    });
  });

  test("an IPv6 address keeps its brackets in the address a hook sees", async () => {
    const { host } = testHost({ CARAVAN_RPC_SHARED_SECRET: "secret" });
    const runtime = createRuntime(host);
    const nothing = (): void => {};
    runtime.provide(Ledger as never, { add: nothing, clear: nothing, listAll: nothing, touch: nothing } as never);
    const plan = prepare(runtimeInternals(runtime), { by: "serve", wagons: [Ledger], listen: { port: 0, host: "[::1]" } });
    let listener: Listener;
    try {
      listener = await openListener(plan, host.report);
    } catch (caught) {
      // A container may have no IPv6: then the bind itself is what fails, with the address read as one.
      assert.ok(["EADDRNOTAVAIL", "EAFNOSUPPORT"].includes((caught as NodeJS.ErrnoException).code!), String(caught));
      return;
    }
    assert.equal(listener.address, `[::1]:${listener.port}`);
    listener.drain();
    await listener.closed;
  });

  test("a body limit above every countable length limits nothing", async () => {
    const { host } = testHost({ CARAVAN_RPC_SHARED_SECRET: "secret", CARAVAN_RPC_MAX_BODY_BYTES: "9".repeat(400) });
    const runtime = createRuntime(host);
    const nothing = (): void => {};
    runtime.provide(Ledger as never, { add: nothing, clear: nothing, listAll: nothing, touch: nothing } as never);
    const plan = prepare(runtimeInternals(runtime), { by: "serve", wagons: [Ledger], listen: { port: 0, host: "127.0.0.1" } });
    const listener = await openListener(plan, host.report);
    listener.serve();
    const raw = await Raw.open(listener.port, callWith(EMPTY));
    assert.equal((await raw.answer()).body, SERVED);
    listener.drain();
    await listener.closed;
  });
});
