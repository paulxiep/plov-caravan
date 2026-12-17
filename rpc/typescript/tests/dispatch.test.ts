// The dispatcher's own guarantees (wire/wire-v2.md §4): no body byte read
// before Step 6, no call on any refusal, one 401 for every authentication
// failure, one constant-time comparison per request, Step 5 as written, and
// what a provider throws mapped to its answer. The published vectors run
// against it from conformance/drivers/typescript.

import assert from "node:assert/strict";
import { describe, test } from "node:test";
import { runInNewContext } from "node:vm";
import { loadDist, readAnswer } from "./support.ts";
import { errorsModule, load, testHost, wagonProject } from "./wagons.ts";

type DispatchModule = typeof import("../src/dispatch.ts");
type Answer = Awaited<ReturnType<ReturnType<DispatchModule["createDispatcher"]>>>;

const dir = wagonProject();
const { Ledger, Declined, Missing } = await load<{
  Ledger: object;
  Declined: new (message: string, options: { details: unknown }) => Error;
  Missing: new (message?: string) => Error;
}>(dir, "ledger.caravan.ts");
const { createDispatcher, fetchHandler } = await loadDist<DispatchModule>("dispatch.js");
const { RpcRemoteError } = await errorsModule();

const hooks = (host: ReturnType<typeof testHost>["host"]) => ({ equal: host.equal, trace: host.trace, report: host.report });
const text = (answer: Answer): string => new TextDecoder().decode(answer.body);
const json = (answer: Answer): { ok: boolean; result?: unknown; error?: { code: string; message: string; details?: unknown } } => readAnswer(text(answer));

interface Setup {
  readonly token?: string;
  readonly shared?: string;
  readonly auth?: "bearer" | "none";
  readonly ready?: boolean;
  readonly provider?: object;
  readonly report?: (error: unknown) => void;
}

/** A dispatcher of Ledger, counting the provider's calls, body reads and comparisons. */
function setup(options: Setup = {}) {
  const { host, state } = testHost();
  const counts = { invoked: 0, reads: 0 };
  const provider = options.provider ?? {
    add: () => (counts.invoked += 1, { amount: 1, tags: [] }),
    clear: () => void (counts.invoked += 1),
    listAll: () => (counts.invoked += 1, []),
    touch: () => (counts.invoked += 1, 5),
  };
  const dispatch = createDispatcher({
    interfaces: [{ wagon: Ledger as never, ...(options.token === undefined ? {} : { token: options.token }) }],
    auth: options.auth ?? "bearer",
    ...(options.shared === undefined ? {} : { sharedToken: options.shared }),
    maxBodyBytes: 64,
    ready: () => options.ready ?? true,
    provider: () => provider,
    equal: host.equal,
    trace: host.trace,
    report: options.report ?? host.report,
  });
  const send = (request: { method?: string; path?: string; headers?: [string, string][]; body?: string; tooLarge?: boolean }): Promise<Answer> =>
    dispatch({
      method: request.method ?? "POST",
      path: request.path ?? "/_caravan/rpc/Ledger/clear",
      headers: request.headers ?? good(),
      readBody: async () => {
        counts.reads += 1;
        return request.tooLarge === true ? { tooLarge: true } : { tooLarge: false, bytes: new TextEncoder().encode(request.body ?? '{"args":{}}') };
      },
    });
  return { send, counts, state };
}

function good(overrides: Record<string, string | null> = {}): [string, string][] {
  const base: Record<string, string | null> = {
    "Content-Type": "application/json",
    "X-Caravan-Rpc-Version": "2",
    "X-Caravan-Rpc-Interface": "Ledger@1.2.0",
    Authorization: "Bearer secret",
    ...overrides,
  };
  return Object.entries(base).filter((e): e is [string, string] => e[1] !== null);
}

describe("refusals at Steps 1 to 5 read no body and call nothing", () => {
  const cases: [string, Parameters<ReturnType<typeof setup>["send"]>[0], Setup, number, string][] = [
    ["no wire version", { headers: good({ "X-Caravan-Rpc-Version": null }) }, {}, 400, "unsupported-version"],
    ["wire version 1", { headers: good({ "X-Caravan-Rpc-Version": "1" }) }, {}, 400, "unsupported-version"],
    ["no credential", { headers: good({ Authorization: null }) }, {}, 401, "unauthenticated"],
    ["a wrong credential", { headers: good({ Authorization: "Bearer wrong" }) }, {}, 401, "unauthenticated"],
    ["Basic", { headers: good({ Authorization: "Basic secret" }) }, {}, 401, "unauthenticated"],
    ["an empty bearer", { headers: good({ Authorization: "Bearer " }) }, {}, 401, "unauthenticated"],
    ["a repeated Authorization", { headers: [...good(), ["authorization", "Bearer secret"]] }, {}, 401, "unauthenticated"],
    ["not ready", {}, { ready: false }, 503, "unavailable"],
    ["an unknown interface, past a shared token", { path: "/_caravan/rpc/Other/clear" }, { shared: "secret" }, 404, "unknown-interface"],
    ["a path with three parts, past a shared token", { path: "/_caravan/rpc/Ledger/clear/x" }, { shared: "secret" }, 404, "unknown-interface"],
    ["an unknown method", { path: "/_caravan/rpc/Ledger/explode" }, {}, 404, "unknown-method"],
    ["a method in code, not on the wire", { path: "/_caravan/rpc/Ledger/listAll" }, {}, 404, "unknown-method"],
    ["GET on a call", { method: "GET" }, {}, 405, "bad-request"],
    ["no interface header", { headers: good({ "X-Caravan-Rpc-Interface": null }) }, {}, 400, "interface-mismatch"],
    ["a newer minor", { headers: good({ "X-Caravan-Rpc-Interface": "Ledger@1.3.0" }) }, {}, 400, "interface-mismatch"],
    ["another major", { headers: good({ "X-Caravan-Rpc-Interface": "Ledger@2.0.0" }) }, {}, 400, "interface-mismatch"],
    ["the bare name", { headers: good({ "X-Caravan-Rpc-Interface": "Ledger" }) }, {}, 400, "interface-mismatch"],
    ["another name", { headers: good({ "X-Caravan-Rpc-Interface": "Other@1.2.0" }) }, {}, 400, "interface-mismatch"],
    ["a version off the grammar", { headers: good({ "X-Caravan-Rpc-Interface": "Ledger@1.02.0" }) }, {}, 400, "interface-mismatch"],
    ["a version past 2^53-1", { headers: good({ "X-Caravan-Rpc-Interface": "Ledger@1.2.9007199254740992" }) }, {}, 400, "interface-mismatch"],
    ["health by POST", { path: "/_caravan/health" }, {}, 405, "bad-request"],
    ["health while not ready", { method: "GET", path: "/_caravan/health" }, { ready: false }, 503, "unavailable"],
  ];
  for (const [what, request, options, status, code] of cases) {
    test(what, async () => {
      const { send, counts } = setup({ token: "secret", ...options });
      const answer = await send({ ...request, tooLarge: true });
      assert.equal(answer.status, status);
      assert.deepStrictEqual(answer.headers, { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" });
      const error = json(answer).error!;
      assert.equal(error.code, code);
      assert.ok(!("details" in error));
      assert.deepStrictEqual(counts, { invoked: 0, reads: 0 });
    });
  }

  test("health, ready", async () => {
    const { send, counts } = setup();
    const answer = await send({ method: "GET", path: "/_caravan/health", headers: [] });
    assert.deepStrictEqual([answer.status, json(answer)], [200, { ok: true }]);
    assert.deepStrictEqual(counts, { invoked: 0, reads: 0 });
  });

  test("health is 503 while a served interface has no provider", async () => {
    const { host } = testHost();
    const dispatch = createDispatcher({ interfaces: [{ wagon: Ledger as never }], auth: "none", maxBodyBytes: 8, ready: () => true, provider: () => undefined, ...hooks(host) });
    const answer = await dispatch({ method: "GET", path: "/_caravan/health", headers: [], readBody: () => assert.fail("read") });
    assert.equal(answer.status, 503);
  });
});

describe("Step 6 and Step 7", () => {
  test("conflicting lengths are checked at Step 6 before reading the body", async () => {
    for (const [version, code] of [["Ledger@1.2.0", "bad-request"], ["Ledger@2.0.0", "interface-mismatch"]] as const) {
      const { send, counts } = setup({ token: "secret" });
      const headers = good({ "X-Caravan-Rpc-Interface": version, "Content-Length": "11" });
      headers.push(["content-length", "12"]);
      const answer = await send({ headers });
      assert.deepStrictEqual([answer.status, json(answer).error!.code], [400, code]);
      assert.deepStrictEqual(counts, { invoked: 0, reads: 0 });
    }
  });

  test("a valid length over the limit is 413 before the reader is called", async () => {
    const { send, counts } = setup({ token: "secret" });
    const answer = await send({ headers: good({ "Content-Length": "65", "Content-Type": "text/plain" }) });
    assert.deepStrictEqual([answer.status, json(answer).error!.code], [413, "payload-too-large"]);
    assert.deepStrictEqual(counts, { invoked: 0, reads: 0 });
  });

  test("size before media type: an oversized body with no JSON media type is 413", async () => {
    const { send, counts } = setup({ token: "secret" });
    const answer = await send({ headers: good({ "Content-Type": "text/plain" }), tooLarge: true });
    assert.deepStrictEqual([answer.status, json(answer).error!.code], [413, "payload-too-large"]);
    assert.deepStrictEqual(counts, { invoked: 0, reads: 1 });
  });

  const refused: [string, Parameters<ReturnType<typeof setup>["send"]>[0], number, string][] = [
    ["a body over the limit, read in full", { body: `{"args":{"x":"${"a".repeat(80)}"}}` }, 413, "payload-too-large"],
    ["text/plain", { headers: good({ "Content-Type": "text/plain" }) }, 400, "bad-request"],
    ["malformed JSON", { body: '{"args":' }, 400, "bad-request"],
    ["a byte-order mark", { body: '﻿{"args":{}}' }, 400, "bad-request"],
    ["an array", { body: "[]" }, 400, "bad-request"],
    ["no args", { body: "{}" }, 400, "bad-request"],
    ["args twice", { body: '{"args":{},"args":{}}' }, 400, "bad-request"],
    ["kwargs beside args", { body: '{"args":{},"kwargs":{}}' }, 400, "bad-request"],
    ["args an array", { body: '{"args":[]}' }, 400, "bad-request"],
    ["an unknown argument", { body: '{"args":{"x":1}}' }, 400, "bad-argument"],
    ["a missing argument", { path: "/_caravan/rpc/Ledger/touch", body: '{"args":{}}' }, 400, "bad-argument"],
    ["an argument of the wrong type", { path: "/_caravan/rpc/Ledger/touch", body: '{"args":{"id":1}}' }, 400, "bad-argument"],
    ["a number outside a double, which is valid JSON", { path: "/_caravan/rpc/Ledger/list_all", body: '{"args":{"limit":1e400}}' }, 400, "bad-argument"],
    ["an argument name with half a surrogate pair", { body: '{"args":{"\\ud800":1}}' }, 400, "bad-argument"],
    ["a field name with half a surrogate pair", { path: "/_caravan/rpc/Ledger/add", body: '{"args":{"entry":{"\\ud800":1}}}' }, 400, "bad-argument"],
    ["a map key with half a surrogate pair", { path: "/_caravan/rpc/Ledger/add", body: '{"args":{"entry":{"amount":1,"tags":[]},"labels":{"\\ud800":1}}}' }, 400, "bad-argument"],
  ];
  for (const [what, request, status, code] of refused) {
    test(`${what}: ${status} ${code}, nothing called`, async () => {
      const { send, counts } = setup({ token: "secret" });
      const answer = await send(request);
      assert.deepStrictEqual([answer.status, json(answer).error!.code], [status, code]);
      assert.deepStrictEqual(counts, { invoked: 0, reads: 1 });
    });
  }

  test("a body reader that fails is 400 bad-request", async () => {
    const { host } = testHost();
    const dispatch = createDispatcher({ interfaces: [{ wagon: Ledger as never }], auth: "none", maxBodyBytes: 8, ready: () => true, provider: () => ({}), ...hooks(host) });
    const answer = await dispatch({ method: "POST", path: "/_caravan/rpc/Ledger/clear", headers: good(), readBody: () => Promise.reject(new Error("reset")) });
    assert.deepStrictEqual([answer.status, json(answer).error!.code], [400, "bad-request"]);
  });
});

describe("authentication", () => {
  test("every 401 is the same bytes and headers, for a known interface and an unknown one", async () => {
    const { send } = setup({ token: "secret" });
    const answers = await Promise.all(
      ["/_caravan/rpc/Ledger/clear", "/_caravan/rpc/Other/clear", "/_caravan/rpc/Ledger/nothing", "/_caravan/rpc/x"].flatMap((path) =>
        [good({ Authorization: null }), good({ Authorization: "Bearer wrong" }), [...good(), ["Authorization", "Bearer secret"] as [string, string]]].map((headers) =>
          send({ path, headers }),
        ),
      ),
    );
    const first = answers[0]!;
    assert.equal(first.status, 401);
    for (const answer of answers) {
      assert.equal(answer.status, 401);
      assert.deepStrictEqual(answer.headers, first.headers);
      assert.deepStrictEqual(answer.body, first.body);
    }
  });

  for (const [what, options] of [
    ["the interface's own token", { token: "secret" }],
    ["the shared token", { shared: "secret" }],
    ["no token at all", {}],
  ] as const) {
    test(`equal is called exactly once per request, with ${what}`, async () => {
      for (const headers of [good(), good({ Authorization: null }), good({ Authorization: "Basic x" }), [...good(), ["Authorization", "Bearer secret"] as [string, string]]]) {
        for (const path of ["/_caravan/rpc/Ledger/clear", "/_caravan/rpc/Other/clear"]) {
          const { send, state } = setup(options);
          await send({ path, headers });
          assert.equal(state.compared, 1, `${path} ${JSON.stringify(headers)}`);
        }
      }
    });
  }

  test("the right credential is served; a shared token serves an unknown interface as far as Step 4", async () => {
    assert.equal((await setup({ token: "secret" }).send({})).status, 200);
    assert.equal((await setup({ shared: "secret" }).send({})).status, 200);
    assert.equal((await setup({ shared: "secret" }).send({ path: "/_caravan/rpc/Other/clear" })).status, 404);
    assert.equal((await setup({ token: "secret", shared: "other" }).send({ headers: good({ Authorization: "Bearer other" }) })).status, 401);
    assert.equal((await setup({ auth: "none" }).send({ headers: good({ Authorization: null }) })).status, 200);
  });
});

describe("Step 5", () => {
  for (const header of ["Ledger@1.2.0", "Ledger@1.0.0", "Ledger@1.2.7", "Ledger@1.1.9007199254740991"]) {
    test(`${header} is served`, async () => {
      assert.equal((await setup({ token: "secret" }).send({ headers: good({ "X-Caravan-Rpc-Interface": header }) })).status, 200);
    });
  }
  for (const header of ["", "Ledger", "Ledger@", "Ledger@1.3.0", "Ledger@0.2.0", "Ledger@1.2", "Ledger@1.2.0-rc1", "ledger@1.2.0", "Ledger@1.2.0@1.2.0", "serves", "provider", "M.n.p", "Ledger@1.2.0 ", "Ledger@1.3.0x"]) {
    test(`${JSON.stringify(header)} is refused, naming Ledger@1.2.0 once and never echoing the header`, async () => {
      const answer = await setup({ token: "secret" }).send({ headers: good({ "X-Caravan-Rpc-Interface": header === "" ? null : header }) });
      assert.equal(answer.status, 400);
      const { message } = json(answer).error!;
      const token = (word: string): RegExp => new RegExp(`(^|[^A-Za-z0-9@._+-])${word.replace(/[.+]/g, "\\$&")}($|[^A-Za-z0-9@._+-])`, "g");
      assert.equal(message.match(token("Ledger@1.2.0"))?.length, 1, message);
      if (header !== "" && header !== "Ledger@1.2.0 ") {
        const rest = message.replace("Ledger@1.2.0", " ");
        assert.equal(token(header).test(rest), false, message);
      }
    });
  }
});

describe("Step 8", () => {
  const call = async (provider: object, path = "/_caravan/rpc/Ledger/clear", body?: string) => {
    const reported: unknown[] = [];
    const answer = await setup({ auth: "none", provider, report: (e) => reported.push(e) }).send({ path, ...(body === undefined ? {} : { body }) });
    // What the caller cannot mend, the serving side is told.
    if (answer.status === 500) assert.equal(reported.length, 1);
    return { answer, error: json(answer).error, reported };
  };
  const base = { add() {}, clear() {}, listAll() {}, touch() {} };

  test("a result, by the description; a method that returns nothing answers null", async () => {
    const listed = await call({ ...base, listAll: async () => [{ amount: 1, tags: ["t"], note: null, extra: true }] }, "/_caravan/rpc/Ledger/list_all");
    assert.equal(text(listed.answer), '{"ok":true,"result":[{"amount":1,"note":null,"tags":["t"]}]}');
    const touched = await call({ ...base, touch: () => 5 }, "/_caravan/rpc/Ledger/touch", '{"args":{"id":"x"}}');
    assert.equal(text(touched.answer), '{"ok":true,"result":null}');
  });

  test("a provider that is a class with static methods is called as it is in process", async () => {
    class Provider {
      static add(): void {}
      static clear(): void {}
      static listAll(): unknown {
        return this === Provider ? [] : undefined;
      }
      static touch(): void {}
    }
    assert.equal(text((await call(Provider, "/_caravan/rpc/Ledger/list_all")).answer), '{"ok":true,"result":[]}');
  });

  test("a result that does not fit is 500 internal, and the report names the method and the fault", async () => {
    const { answer, error, reported } = await call({ ...base, listAll: () => [{ amount: "1", tags: [] }] }, "/_caravan/rpc/Ledger/list_all");
    assert.deepStrictEqual([answer.status, error!.code], [500, "internal"]);
    assert.equal((reported[0] as Error).message, `Ledger.listAll: ${error!.message}`);
  });

  test("a declared error the method lists, with its details", async () => {
    const { answer, reported } = await call({ ...base, add: () => Promise.reject(new Declined("no", { details: { reason: "r" } })) }, "/_caravan/rpc/Ledger/add", '{"args":{"entry":{"amount":1,"tags":[]}}}');
    assert.equal(text(answer), '{"ok":false,"error":{"code":"Declined","message":"no","details":{"reason":"r"}}}');
    assert.equal(reported.length, 0);
    const missing = await call({
      ...base,
      clear() {
        throw new Missing("gone");
      },
    });
    assert.equal(text(missing.answer), '{"ok":false,"error":{"code":"Missing","message":"gone"}}');
  });

  test("a declared error with details that do not fit is 500 internal", async () => {
    const { answer, error } = await call({ ...base, add: () => Promise.reject(new Declined("no", { details: { reason: 1 } })) }, "/_caravan/rpc/Ledger/add", '{"args":{"entry":{"amount":1,"tags":[]}}}');
    assert.deepStrictEqual([answer.status, error!.code], [500, "internal"]);
  });

  test("a declared error the method does not list is answered as an undeclared one, and reported", async () => {
    const thrown = new Declined("no", { details: { reason: "r" } });
    const { answer, reported } = await call({
      ...base,
      clear() {
        throw thrown;
      },
    });
    assert.equal(text(answer), '{"ok":false,"error":{"code":"Declined","message":"no"}}');
    assert.deepStrictEqual(reported, [thrown]);
  });

  test("sparse error details cannot become invalid JSON or lose an element", async () => {
    for (const details of [new Array(1), [1, , 3]]) {
      const result = await call({ ...base, clear() { throw new RpcRemoteError("X", "bad", { details }); } });
      assert.deepStrictEqual([result.answer.status, result.error!.code], [500, "internal"]);
    }
  });

  test("a throwing details getter still gives a complete internal error", async () => {
    const details = { get reason(): string { throw new Error("not loaded"); } };
    const typed = await call({ ...base, add() { throw new Declined("no", { details }); } },
      "/_caravan/rpc/Ledger/add", '{"args":{"entry":{"amount":1,"tags":[]}}}');
    const remote = await call({ ...base, clear() { throw new RpcRemoteError("X", "no", { details }); } });
    for (const result of [typed, remote]) assert.deepStrictEqual([result.answer.status, result.error!.code], [500, "internal"]);
  });

  test("each field of an error is read once, and what is checked is what is sent", async () => {
    // A getter that answers well the first time and with half a surrogate pair after.
    const reads: Record<string, number> = {};
    const once = (name: string, first: unknown, later: unknown) => ({
      get(): unknown {
        reads[name] = (reads[name] ?? 0) + 1;
        return reads[name] === 1 ? first : later;
      },
    });
    const remote = new RpcRemoteError("X", "m");
    Object.defineProperties(remote, { code: once("code", "Odd", "\ud800"), message: once("message", "fine", "\ud800"), details: once("details", { k: "v" }, { k: "\ud800" }) });
    const sent = await call({ ...base, clear() { throw remote; } });
    assert.equal(text(sent.answer), '{"ok":false,"error":{"code":"Odd","message":"fine","details":{"k":"v"}}}');
    assert.deepStrictEqual(reads, { code: 1, message: 1, details: 1 });

    const declared = new Declined("fine", { details: { reason: "r" } });
    const declaredReads: Record<string, number> = {};
    for (const name of ["code", "message", "details"]) {
      const first = name === "details" ? { reason: "r" } : name === "code" ? "Declined" : "fine";
      Object.defineProperty(declared, name, {
        get(): unknown {
          declaredReads[name] = (declaredReads[name] ?? 0) + 1;
          return declaredReads[name] === 1 ? first : name === "details" ? { reason: "\ud800" } : "\ud800";
        },
      });
    }
    const typed = await call({ ...base, add() { throw declared; } }, "/_caravan/rpc/Ledger/add", '{"args":{"entry":{"amount":1,"tags":[]}}}');
    assert.equal(text(typed.answer), '{"ok":false,"error":{"code":"Declined","message":"fine","details":{"reason":"r"}}}');
    assert.deepStrictEqual(declaredReads, { code: 1, message: 1, details: 1 });

    const plain = new Error("x");
    const plainReads: Record<string, number> = {};
    for (const name of ["name", "message"]) {
      Object.defineProperty(plain, name, {
        get(): unknown {
          plainReads[name] = (plainReads[name] ?? 0) + 1;
          return plainReads[name] === 1 ? `first-${name}` : "\ud800";
        },
      });
    }
    const other = await call({ ...base, clear() { throw plain; } });
    assert.equal(text(other.answer), '{"ok":false,"error":{"code":"first-name","message":"first-message"}}');
    assert.deepStrictEqual(plainReads, { name: 1, message: 1 });
  });

  test("a throwing method getter cannot reject dispatch", async () => {
    const provider = { ...base, get clear(): () => void { throw new Error("not loaded"); } };
    const result = await call(provider);
    assert.deepStrictEqual([result.answer.status, result.error!.code], [500, "internal"]);
  });

  test("an unpaired surrogate in a logical error never reaches the wire", async () => {
    for (const e of [new RpcRemoteError("X", "\ud800"), new RpcRemoteError("\udc00", "bad"), new Error("\ud800")]) {
      const result = await call({ ...base, clear() { throw e; } });
      assert.deepStrictEqual([result.answer.status, result.error!.code], [500, "internal"]);
    }
  });

  test("a remote error is answered as it is; an empty code is 500 internal", async () => {
    const remote = await call({
      ...base,
      clear() {
        throw new RpcRemoteError("ValidationFailed", "bad", { details: { field: "amount" } });
      },
    });
    assert.equal(text(remote.answer), '{"ok":false,"error":{"code":"ValidationFailed","message":"bad","details":{"field":"amount"}}}');
    const empty = await call({
      ...base,
      clear() {
        throw new RpcRemoteError("", "bad");
      },
    });
    assert.deepStrictEqual([empty.answer.status, empty.error!.code], [500, "internal"]);
  });

  test("anything else is 200 with its name and message, and reported; a report that throws changes nothing", async () => {
    const cases: [unknown, string, string][] = [
      [new TypeError("nope"), "TypeError", "nope"],
      [Object.assign(new Error("x"), { name: "" }), "Error", "x"],
      [runInNewContext("new TypeError('of another realm')"), "TypeError", "of another realm"],
      ["a string", "Error", "a value that is not an Error was thrown"],
    ];
    for (const [thrown, code, message] of cases) {
      const provider = {
        ...base,
        clear() {
          throw thrown;
        },
      };
      const { answer, reported } = await call(provider);
      assert.equal(text(answer), JSON.stringify({ ok: false, error: { code, message } }));
      assert.deepStrictEqual(reported, [thrown]);
      const loud = await setup({
        auth: "none",
        provider,
        report() {
          throw new Error("the report failed");
        },
      }).send({});
      assert.deepStrictEqual([loud.status, text(loud)], [answer.status, text(answer)]);
    }
  });
});

describe("fetchHandler", () => {
  const handler = (maxBodyBytes = 64) => {
    const { host } = testHost();
    let invoked = 0;
    const handle = fetchHandler(
      createDispatcher({
        interfaces: [{ wagon: Ledger as never, token: "secret" }],
        auth: "bearer",
        maxBodyBytes,
        ready: () => true,
        provider: () => ({ add() {}, clear: () => void (invoked += 1), listAll() {}, touch() {} }),
        ...hooks(host),
      }),
    );
    return { handle, invoked: () => invoked };
  };

  test("a Request in, a Response out", async () => {
    const { handle, invoked } = handler();
    const response = await handle(new Request("http://x/_caravan/rpc/Ledger/clear", { method: "POST", headers: good(), body: '{"args":{}}' }));
    assert.equal(response.status, 200);
    assert.equal(response.headers.get("x-caravan-rpc-version"), "2");
    assert.equal(new TextDecoder().decode(await response.arrayBuffer()), '{"ok":true,"result":null}');
    assert.equal(invoked(), 1);
  });

  test("a streamed body over the limit is 413 without reading it all", async () => {
    const { handle } = handler(16);
    let pulled = 0;
    const body = new ReadableStream<Uint8Array>({
      pull(controller) {
        pulled += 1;
        controller.enqueue(new Uint8Array(10).fill(0x20));
        if (pulled > 100) controller.close();
      },
    });
    const response = await handle(new Request("http://x/_caravan/rpc/Ledger/clear", { method: "POST", headers: good(), body, duplex: "half" } as RequestInit));
    assert.equal(response.status, 413);
    assert.ok(pulled < 10, `${pulled} chunks pulled`);
  });

  test("failed cancellation cannot turn an oversized request into a bad request", async () => {
    const { handle, invoked } = handler(16);
    let cancellations = 0;
    const body = new ReadableStream<Uint8Array>({
      start(controller) { controller.enqueue(new Uint8Array(17)); },
      cancel() {
        cancellations += 1;
        throw new Error("could not close the source");
      },
    });
    const headers = new Headers(good());
    headers.set("Content-Type", "text/plain");
    const request = new Request("http://x/_caravan/rpc/Ledger/clear", { method: "POST", headers, body, duplex: "half" } as RequestInit);
    const response = await handle(request);
    assert.equal(response.status, 413);
    assert.equal(readAnswer(new Uint8Array(await response.arrayBuffer())).error.code, "payload-too-large");
    assert.equal(cancellations, 1);
    assert.equal(request.body!.locked, false);
    assert.equal(invoked(), 0);
  });

  test("an oversized request is refused while a clone is still open", async () => {
    const { handle, invoked } = handler(16);
    const body = new ReadableStream<Uint8Array>({
      start(controller) { controller.enqueue(new Uint8Array(17)); },
    });
    const request = new Request("http://x/_caravan/rpc/Ledger/clear", { method: "POST", headers: good(), body, duplex: "half" } as RequestInit);
    const copy = request.clone();
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const stalled = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error("the refusal waited for the other copy")), 2000);
      });
      const response = await Promise.race([handle(request), stalled]);
      assert.equal(response.status, 413);
      assert.equal(request.body!.locked, false);
      assert.equal(invoked(), 0);
    } finally {
      clearTimeout(timer);
      await copy.body!.cancel();
    }
  });

  test("a read failure before the limit still gives 400 and releases the reader", async () => {
    const { handle, invoked } = handler(16);
    const body = new ReadableStream<Uint8Array>({
      start(controller) { controller.error(new Error("read failed")); },
    });
    const request = new Request("http://x/_caravan/rpc/Ledger/clear", { method: "POST", headers: good(), body, duplex: "half" } as RequestInit);
    const response = await handle(request);
    assert.equal(response.status, 400);
    assert.equal(readAnswer(new Uint8Array(await response.arrayBuffer())).error.code, "bad-request");
    assert.equal(request.body!.locked, false);
    assert.equal(invoked(), 0);
  });

  test("a repeated Authorization, which a Request joins, still fails", async () => {
    const { handle, invoked } = handler();
    const headers = new Headers(good());
    headers.append("Authorization", "Bearer secret");
    const response = await handle(new Request("http://x/_caravan/rpc/Ledger/clear", { method: "POST", headers, body: '{"args":{}}' }));
    assert.equal(response.status, 401);
    assert.equal(invoked(), 0);
  });
});
