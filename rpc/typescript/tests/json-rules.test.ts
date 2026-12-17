// The three rules of JSON text (wire/wire-v2.md §3), in both roles: names given
// once, whole characters, at most 256 arrays and objects open at once. A
// described type that holds itself (`Link`) gives a value of any depth, so every
// path that reads or writes one is run at 255, 256 and 257 with real typed values.

import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import type { Description, Type } from "../src/description/model.ts";
import { write } from "../src/description/writer.ts";
import { cli, loadDist, project, readAnswer } from "./support.ts";
import { errorsModule, load, testHost, testServer, type TestServer } from "./wagons.ts";

type DispatchModule = typeof import("../src/dispatch.ts");
type Answer = Awaited<ReturnType<ReturnType<DispatchModule["createDispatcher"]>>>;
interface Link {
  label?: string | null;
  next?: Link | null;
}
type Method = (args?: unknown) => Promise<unknown>;

const t = (kind: "integer" | "string", nullable = false): Type => ({ kind, nullable });
const link = (nullable: boolean): Type => ({ kind: "ref", name: "Link", nullable });

/** `Chain`: a struct that holds itself, a map, a string, and a declared error whose details are that struct. */
const CHAIN: Description = {
  name: "Chain",
  version: "1.0.0",
  types: new Map([
    [
      "Link",
      {
        kind: "struct",
        fields: [
          { name: "label", schema: t("string", true), required: false },
          { name: "next", schema: link(true), required: false },
        ],
      },
    ],
  ]),
  errors: new Map([["Broken", { details: link(false) }]]),
  methods: [
    { name: "walk", params: [{ name: "link", schema: link(false), hasDefault: false, default: null }], result: link(false), errors: ["Broken"] },
    { name: "table", params: [{ name: "table", schema: { kind: "map", values: t("integer"), nullable: false }, hasDefault: false, default: null }], result: { kind: "map", values: t("integer"), nullable: false }, errors: [] },
    { name: "say", params: [{ name: "text", schema: t("string"), hasDefault: false, default: null }], result: t("string"), errors: [] },
    { name: "fail", params: [], errors: ["Broken"] },
  ],
};

const dir = project();
writeFileSync(join(dir, "chain.interface.json"), write(CHAIN));
const generated = cli(dir, ["generate", "chain.interface.json"]);
assert.equal(generated.status, 0, generated.stderr);
const { Chain, Broken } = await load<{ Chain: object; Broken: new (message: string, options: { details: unknown }) => Error & { details: unknown } }>(dir, "chain.caravan.ts");
const { createDispatcher } = await loadDist<DispatchModule>("dispatch.js");
const sdk = await loadDist<typeof import("../src/index.ts")>("index.js");
const { RpcContractError, RpcRemoteError, RpcTransportError } = await errorsModule();

// ----- values and texts of a given depth -----

/** A `Link` of `count` structs one inside another. */
function chain(count: number): Link {
  let value: Link = {};
  for (let i = 1; i < count; i += 1) value = { next: value };
  return value;
}

/** The JSON text of `chain(count)`. */
const chainText = (count: number): string => `${'{"next":'.repeat(count - 1)}{}${"}".repeat(count - 1)}`;

/** How many structs one inside another `value` holds. */
function links(value: unknown): number {
  let count = 0;
  for (let at = value as Link | null | undefined; at !== undefined && at !== null; at = at.next) count += 1;
  return count;
}

/** Nested single-element arrays, `count` of them: plain JSON of no declared type. */
const nest = (count: number): unknown => (count === 1 ? [] : [nest(count - 1)]);
const nestText = (count: number): string => `${"[".repeat(count)}${"]".repeat(count)}`;

// Where the outermost struct or array stands decides how many fit: the request's
// argument is the third container ({"args":{"link":…}}), the result the second,
// and error details the third ({"ok":false,"error":{"details":…}}).
const REQUEST = 3;
const RESULT = 2;
const DETAILS = 3;
/** How many containers of one kind a message of exactly `depth` holds when the first stands at `first`. */
const fitting = (depth: number, first: number): number => depth - first + 1;

// ----- the server -----

const utf8 = new TextEncoder();
const text = (answer: Answer): string => new TextDecoder().decode(answer.body);
const envelope = (answer: Answer): { ok: boolean; result?: unknown; error?: { code: string; message: string; details?: unknown } } => readAnswer(text(answer));

const HEADERS: [string, string][] = [
  ["Content-Type", "application/json"],
  ["X-Caravan-Rpc-Version", "2"],
  ["X-Caravan-Rpc-Interface", "Chain@1.0.0"],
];

/** A dispatcher of Chain over `provider`, counting its calls and what it reports. */
function serve(provider: object) {
  const { host, state } = testHost();
  const calls = { invoked: 0 };
  const counted = Object.fromEntries(
    Object.entries(provider).map(([name, fn]) => [
      name,
      (...args: unknown[]) => {
        calls.invoked += 1;
        return (fn as (...a: unknown[]) => unknown)(...args);
      },
    ]),
  );
  const dispatch = createDispatcher({
    interfaces: [{ wagon: Chain as never }],
    auth: "none",
    maxBodyBytes: 1 << 20,
    ready: () => true,
    provider: () => counted,
    equal: host.equal,
    trace: host.trace,
    report: host.report,
  });
  const send = (method: string, body: string | Uint8Array): Promise<Answer> =>
    dispatch({ method: "POST", path: `/_caravan/rpc/Chain/${method}`, headers: HEADERS, readBody: async () => ({ tooLarge: false, bytes: typeof body === "string" ? utf8.encode(body) : body }) });
  return { send, calls, reported: state.reported };
}

const echo = { walk: ({ link }: { link: Link }) => link, table: ({ table }: { table: unknown }) => table, say: ({ text }: { text: string }) => text };

describe("server: nesting is counted, 256 is read and 257 refused", () => {
  for (const depth of [255, 256]) {
    test(`a request ${depth} deep reaches the provider whole and its echo is answered`, async () => {
      const { send, calls } = serve({ walk: ({ link }: { link: Link }) => (assert.equal(links(link), fitting(depth, REQUEST)), link) });
      const answer = await send("walk", `{"args":{"link":${chainText(fitting(depth, REQUEST))}}}`);
      assert.equal(answer.status, 200);
      assert.equal(text(answer), `{"ok":true,"result":${chainText(fitting(depth, REQUEST))}}`);
      assert.equal(calls.invoked, 1);
    });
  }

  test("a request 257 deep is 400 bad-request, and nothing is called", async () => {
    const { send, calls } = serve(echo);
    const answer = await send("walk", `{"args":{"link":${chainText(fitting(257, REQUEST))}}}`);
    assert.deepStrictEqual([answer.status, envelope(answer).error!.code], [400, "bad-request"]);
    assert.equal(calls.invoked, 0);
  });

  test("257 anywhere is 400 bad-request: in an argument no method has, a name that repeats before it", async () => {
    const { send, calls } = serve(echo);
    for (const body of [
      `{"args":{"nope":${nestText(255)}}}`,
      `{"args":{"text":"a","text":"b","nope":${nestText(255)}}}`,
      `{"args":{},"args":{"nope":${nestText(255)}}}`,
    ]) {
      const answer = await send("say", body);
      assert.deepStrictEqual([answer.status, envelope(answer).error!.code], [400, "bad-request"], body.slice(0, 40));
    }
    assert.equal(calls.invoked, 0);
  });

  for (const depth of [255, 256]) {
    test(`a result ${depth} deep is answered whole`, async () => {
      const { send } = serve({ walk: () => chain(fitting(depth, RESULT)) });
      const answer = await send("walk", `{"args":{"link":{}}}`);
      assert.equal(text(answer), `{"ok":true,"result":${chainText(fitting(depth, RESULT))}}`);
    });
  }

  test("a result 257 deep is a complete 500 internal, reported, and no part of it is sent", async () => {
    const { send, reported } = serve({ walk: () => chain(fitting(257, RESULT)) });
    const answer = await send("walk", `{"args":{"link":{}}}`);
    assert.deepStrictEqual([answer.status, envelope(answer).ok, envelope(answer).error!.code], [500, false, "internal"]);
    assert.ok(!text(answer).includes("\"ok\":true"));
    assert.equal(reported.length, 1);
    assert.match((reported[0] as Error).message, /nests deeper than 256/);
  });

  for (const depth of [255, 256]) {
    test(`declared error details ${depth} deep are answered whole`, async () => {
      const details = chain(fitting(depth, DETAILS));
      const { send } = serve({ fail: () => Promise.reject(new Broken("m", { details })) });
      const answer = await send("fail", '{"args":{}}');
      assert.equal(text(answer), `{"ok":false,"error":{"code":"Broken","message":"m","details":${chainText(fitting(depth, DETAILS))}}}`);
    });

    test(`the details of an error of no declared kind, ${depth} deep, are answered whole`, async () => {
      const { send } = serve({ fail: () => Promise.reject(new RpcRemoteError("Other", "m", { details: nest(fitting(depth, DETAILS)) })) });
      const answer = await send("fail", '{"args":{}}');
      assert.equal(text(answer), `{"ok":false,"error":{"code":"Other","message":"m","details":${nestText(fitting(depth, DETAILS))}}}`);
    });
  }

  test("details 257 deep, declared or not, are a complete 500 internal, reported", async () => {
    for (const thrown of [new Broken("m", { details: chain(fitting(257, DETAILS)) }), new RpcRemoteError("Other", "m", { details: nest(fitting(257, DETAILS)) })]) {
      const { send, reported } = serve({ fail: () => Promise.reject(thrown) });
      const answer = await send("fail", '{"args":{}}');
      assert.deepStrictEqual([answer.status, envelope(answer).ok, envelope(answer).error!.code], [500, false, "internal"]);
      assert.equal(envelope(answer).error!.details, undefined);
      assert.equal(reported.length, 1);
      assert.match((reported[0] as Error).message, /nests deeper than 256/);
    }
  });
});

describe("server: the earliest fault wins, and a name or a character is judged inside args too", () => {
  const cases: [string, string, string | Uint8Array, number, string][] = [
    // Step 6, bad-request: the text, then the envelope.
    ["a repeated argument, then a syntax fault", "say", '{"args":{"text":"a","text":"b"}', 400, "bad-request"],
    ["a repeated argument, then a nest 257 deep", "say", `{"args":{"text":"a","text":"b","nope":${nestText(255)}}}`, 400, "bad-request"],
    ["a repeated argument, then bytes that are no UTF-8", "say", Uint8Array.of(...utf8.encode('{"args":{"text":"a","text":"b","nope":"'), 0xff, ...utf8.encode('"}}')), 400, "bad-request"],
    ["a repeated argument, then text after the envelope", "say", '{"args":{"text":"a","text":"b"}} x', 400, "bad-request"],
    ["bytes that are a surrogate written as UTF-8", "say", Uint8Array.of(...utf8.encode('{"args":{"text":"'), 0xed, 0xa0, 0x80, ...utf8.encode('"}}')), 400, "bad-request"],
    ["args given twice", "say", '{"args":{"text":"a"},"args":{"text":"a"}}', 400, "bad-request"],
    ["args given twice, one spelled with an escape", "say", '{"args":{"text":"a"},"\\u0061rgs":{"text":"a"}}', 400, "bad-request"],
    ["half a surrogate pair in a name of the envelope", "say", '{"args":{"text":"a"},"x\\ud800":1}', 400, "bad-request"],
    ["half a surrogate pair as the envelope's only name", "say", '{"\\udc00":{}}', 400, "bad-request"],
    // Step 7, bad-argument: faults inside args.
    ["an argument given twice with one value", "say", '{"args":{"text":"a","text":"a"}}', 400, "bad-argument"],
    ["an argument given twice, one spelled with an escape", "say", '{"args":{"text":"a","\\u0074ext":"b"}}', 400, "bad-argument"],
    ["a name given twice inside an unknown argument", "say", '{"args":{"text":"a","nope":{"k":1,"k":2}}}', 400, "bad-argument"],
    ["half a surrogate pair inside an unknown argument", "say", '{"args":{"text":"a","nope":"\\ud800"}}', 400, "bad-argument"],
    ["half a surrogate pair as an argument's name", "say", '{"args":{"\\ud800":"a"}}', 400, "bad-argument"],
    ["a name given twice in a struct", "walk", '{"args":{"link":{"label":"a","label":"b"}}}', 400, "bad-argument"],
    ["a name given twice in a struct, one level down", "walk", '{"args":{"link":{"next":{"label":"a","label":"a"}}}}', 400, "bad-argument"],
    ["a name given twice in a map", "table", '{"args":{"table":{"k":1,"k":1}}}', 400, "bad-argument"],
    ["a pair and the character it stands for as two names", "table", '{"args":{"table":{"\ud83d\ude00":1,"\\ud83d\\ude00":2}}}', 400, "bad-argument"],
    ["a high half with no low half", "say", '{"args":{"text":"\\ud800"}}', 400, "bad-argument"],
    ["a high half, upper case, with no low half", "say", '{"args":{"text":"\\uD800"}}', 400, "bad-argument"],
    ["a name given twice among 40", "table", `{"args":{"table":{${Array.from({ length: 40 }, (_, i) => `"k${i}":${i}`).join(",")},"k17":0}}}`, 400, "bad-argument"],
    ["a low half alone", "say", '{"args":{"text":"\\udc00"}}', 400, "bad-argument"],
    ["a high half before an escape that is no low half", "say", '{"args":{"text":"\\ud800\\u0041"}}', 400, "bad-argument"],
    ["the halves in the wrong order", "say", '{"args":{"text":"\\ude00\\ud83d"}}', 400, "bad-argument"],
    ["half a surrogate pair in a map key", "table", '{"args":{"table":{"a\\ud800":1}}}', 400, "bad-argument"],
    ["half a surrogate pair in a name of a struct", "walk", '{"args":{"link":{"\\ud800":1}}}', 400, "bad-argument"],
  ];
  for (const [what, method, body, status, code] of cases) {
    test(`${what}: ${status} ${code}, nothing called`, async () => {
      const { send, calls } = serve(echo);
      const answer = await send(method, body);
      assert.deepStrictEqual([answer.status, envelope(answer).error?.code], [status, code], text(answer));
      assert.equal(calls.invoked, 0);
      assert.ok(!text(answer).includes("\ufffd"), "the answer holds a replacement character");
    });
  }
});

describe("server: names and characters that look alike are kept apart and kept whole", () => {
  test("names that differ in case, in normalization, in an escaped backslash, are different names", async () => {
    const { send } = serve(echo);
    // \u00e9 and e + combining acute; n and N; A, and a backslash followed by u0041; a\ and a\\.
    const body = '{"args":{"table":{"n":1,"N":2,"\\u00e9":3,"e\\u0301":4,"A":5,"\\\\u0041":6,"a\\\\":7,"a\\\\\\\\":8}}}';
    const answer = await send("table", body);
    assert.equal(answer.status, 200, text(answer));
    assert.deepStrictEqual(envelope(answer).result, { n: 1, N: 2, "\u00e9": 3, "e\u0301": 4, A: 5, "\\u0041": 6, "a\\": 7, "a\\\\": 8 });
  });

  test("a true U+FFFD, a valid pair, an escaped backslash and brackets in strings are read and written as they are", async () => {
    const { send } = serve(echo);
    for (const value of ["\ufffd", "\ud83d\ude00", "\\ud800", '"]}{[', "\\\\", "a\u0000b"]) {
      const answer = await send("say", `{"args":{"text":${JSON.stringify(value)}}}`);
      assert.deepStrictEqual([answer.status, envelope(answer).result], [200, value]);
    }
    // The same characters, written as escapes and raw.
    for (const body of ['{"args":{"text":"\\ufffd"}}', '{"args":{"text":"\ufffd"}}']) {
      assert.equal(envelope(await send("say", body)).result, "\ufffd");
    }
    assert.equal(envelope(await send("say", '{"args":{"text":"\\ud83d\\ude00"}}')).result, "\ud83d\ude00");
    const keys = await send("table", `{"args":{"table":{"\ufffd":1,"\\ud83d\\ude00":2,"]}":3,"\\\\ud800":4}}}`);
    assert.deepStrictEqual(envelope(keys).result, { "\ufffd": 1, "\ud83d\ude00": 2, "]}": 3, "\\ud800": 4 });
    // A deep-looking string holds no container.
    assert.equal(envelope(await send("say", `{"args":{"text":"${"[".repeat(300)}"}}`)).result, "[".repeat(300));
  });
});

describe("server: nothing that breaks a rule is written", () => {
  const broken: [string, object, RegExp][] = [
    ["a result string", { say: () => "a\ud800" }, /half of a surrogate pair/],
    ["a result string, a low half", { say: () => "\udc00" }, /half of a surrogate pair/],
    ["a map key of a result", { table: () => ({ "k\ud800": 1 }) }, /half of a surrogate pair/],
    ["a string in a struct of a result", { walk: () => ({ next: { label: "\ud800" } }) }, /half of a surrogate pair/],
    ["a number that is no integer", { table: () => ({ k: 1.5 }) }, /integer/],
  ];
  for (const [what, provider, reason] of broken) {
    test(`${what}: a complete 500 internal, reported, none of it sent`, async () => {
      const method = Object.keys(provider)[0]!;
      const { send, reported } = serve(provider);
      const body = method === "say" ? '{"args":{"text":"a"}}' : method === "walk" ? '{"args":{"link":{}}}' : '{"args":{"table":{}}}';
      const answer = await send(method, body);
      assert.deepStrictEqual([answer.status, envelope(answer).ok, envelope(answer).error!.code], [500, false, "internal"]);
      assert.ok(!text(answer).includes("\ufffd"), text(answer));
      assert.equal(reported.length, 1);
      assert.match((reported[0] as Error).message, reason);
    });
  }

  const errors: [string, () => unknown][] = [
    ["a code", () => new RpcRemoteError("X\ud800", "m")],
    ["a message", () => new RpcRemoteError("X", "m\udc00")],
    ["a string in details", () => new RpcRemoteError("X", "m", { details: { k: "\ud800" } })],
    ["a name in details", () => new RpcRemoteError("X", "m", { details: { "k\ud800": 1 } })],
    ["a string in details, deep inside", () => new RpcRemoteError("X", "m", { details: [[{ k: ["\ud800"] }]] })],
    ["a declared error's string in its details", () => new Broken("m", { details: { label: "\ud800" } })],
    ["a declared error's message", () => new Broken("m\ud800", { details: {} })],
  ];
  for (const [what, make] of errors) {
    test(`${what} of an error: a complete 500 internal, reported, none of it sent`, async () => {
      const { send, reported } = serve({ fail: () => Promise.reject(make()) });
      const answer = await send("fail", '{"args":{}}');
      assert.deepStrictEqual([answer.status, envelope(answer).ok, envelope(answer).error!.code], [500, false, "internal"]);
      assert.ok(!text(answer).includes("\ufffd") && !text(answer).includes('"X"'), text(answer));
      assert.ok(reported.length >= 1);
    });
  }
});

// ----- the caller -----

const servers: TestServer[] = [];
after(async () => {
  for (const s of servers) await s.close();
});

/** A server that answers every request with `body` and 200. */
async function answering(body: string | Uint8Array, status = 200): Promise<TestServer> {
  const s = await testServer((_, res) => {
    res.writeHead(status, { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" });
    res.end(typeof body === "string" ? body : Buffer.from(body));
  });
  servers.push(s);
  return s;
}

const connect = (url: string) => sdk.client(Chain as never, { url } as never) as Readonly<Record<string, Method>>;
const transport = (status: number) => (e: unknown): boolean => e instanceof RpcTransportError && e.status === status;
const failed = (promise: Promise<unknown>): Promise<unknown> => promise.then(() => assert.fail("resolved"), (e: unknown) => e);

describe("caller: nesting is counted, 256 is read and 257 refused", () => {
  for (const depth of [255, 256]) {
    test(`a result ${depth} deep is read whole`, async () => {
      const s = await answering(`{"ok":true,"result":${chainText(fitting(depth, RESULT))}}`);
      assert.equal(links(await connect(s.url)["walk"]!({ link: {} })), fitting(depth, RESULT));
    });

    test(`declared error details ${depth} deep give the declared error`, async () => {
      const s = await answering(`{"ok":false,"error":{"code":"Broken","message":"m","details":${chainText(fitting(depth, DETAILS))}}}`);
      const caught = await failed(connect(s.url)["fail"]!());
      assert.ok(caught instanceof Broken);
      assert.equal(links(caught.details), fitting(depth, DETAILS));
    });

    test(`details of no declared kind, ${depth} deep, give a remote error that holds them`, async () => {
      const s = await answering(`{"ok":false,"error":{"code":"Other","message":"m","details":${nestText(fitting(depth, DETAILS))}}}`);
      const caught = await failed(connect(s.url)["fail"]!());
      assert.ok(caught instanceof RpcRemoteError && !(caught instanceof Broken));
      assert.deepStrictEqual(caught.details, nest(fitting(depth, DETAILS)));
    });
  }

  test("a result, a declared error's details and other details, 257 deep: transport, status 200", async () => {
    for (const body of [
      `{"ok":true,"result":${chainText(fitting(257, RESULT))}}`,
      `{"ok":false,"error":{"code":"Broken","message":"m","details":${chainText(fitting(257, DETAILS))}}}`,
      `{"ok":false,"error":{"code":"Other","message":"m","details":${nestText(fitting(257, DETAILS))}}}`,
      `{"ok":true,"result":{},"x":${nestText(256)}}`,
    ]) {
      const s = await answering(body);
      await assert.rejects(connect(s.url)["fail"]!(), transport(200), body.slice(0, 40));
    }
  });

  test("a body past the limit of any status keeps its status: the status decides", async () => {
    const deep = nestText(300);
    const s400 = await answering(`{"ok":false,"error":{"code":"c","message":"m","details":${deep}}}`, 400);
    await assert.rejects(connect(s400.url)["fail"]!(), (e) => e instanceof RpcContractError && e.status === 400);
    const s500 = await answering(`{"ok":false,"error":{"code":"c","message":"m","details":${deep}}}`, 500);
    await assert.rejects(connect(s500.url)["fail"]!(), transport(500));
  });
});

/** Arguments that are valid for each method. */
const CALLS: Record<string, unknown> = { say: { text: "a" }, table: { table: {} }, walk: { link: {} }, fail: undefined };

describe("caller: a 200 answer that breaks a rule is transport, never a result, never an error", () => {
  const faults: [string, string, string][] = [
    ["ok given twice", "say", '{"ok":true,"ok":true,"result":"x"}'],
    ["result given twice", "say", '{"ok":true,"result":"x","result":"y"}'],
    ["error given twice", "fail", '{"ok":false,"error":{"code":"A","message":"m"},"error":{"code":"B","message":"m"}}'],
    ["code given twice, once escaped", "fail", '{"ok":false,"error":{"code":"A","message":"m","\\u0063ode":"B"}}'],
    ["a name of a struct given twice", "walk", '{"ok":true,"result":{"label":"a","label":"b"}}'],
    ["a name of a map given twice", "table", '{"ok":true,"result":{"k":1,"k":1}}'],
    ["a name of the details given twice", "fail", '{"ok":false,"error":{"code":"Other","message":"m","details":{"a":1,"a":2}}}'],
    ["a name of a declared error's details given twice", "fail", '{"ok":false,"error":{"code":"Broken","message":"m","details":{"next":{},"next":{}}}}'],
    ["a repeated name, then a syntax fault", "say", '{"ok":true,"ok":true,"result":'],
    ["a repeated name, then a nest 257 deep", "say", `{"ok":true,"ok":true,"result":"x","y":${nestText(256)}}`],
    ["half a surrogate pair in a result", "say", '{"ok":true,"result":"\\ud800"}'],
    ["half a surrogate pair, upper case, in a result", "say", '{"ok":true,"result":"\\uD800"}'],
    ["a name given twice among 40 in a result", "table", `{"ok":true,"result":{${Array.from({ length: 40 }, (_, i) => `"k${i}":${i}`).join(",")},"k17":0}}`],
    ["the halves in the wrong order", "say", '{"ok":true,"result":"\\ude00\\ud83d"}'],
    ["half a surrogate pair in a map key", "table", '{"ok":true,"result":{"k\\ud800":1}}'],
    ["half a surrogate pair in a string of a struct", "walk", '{"ok":true,"result":{"label":"\\udc00"}}'],
    ["half a surrogate pair in a code", "fail", '{"ok":false,"error":{"code":"A\\ud800","message":"m"}}'],
    ["half a surrogate pair in a message", "fail", '{"ok":false,"error":{"code":"A","message":"\\ud800"}}'],
    ["half a surrogate pair in details", "fail", '{"ok":false,"error":{"code":"Other","message":"m","details":["\\ud800"]}}'],
    ["half a surrogate pair in the name of details", "fail", '{"ok":false,"error":{"code":"Other","message":"m","details":{"k\\ud800":1}}}'],
    ["half a surrogate pair in a declared error's details", "fail", '{"ok":false,"error":{"code":"Broken","message":"m","details":{"label":"\\ud800"}}}'],
    ["half a surrogate pair in a name of the envelope", "say", '{"ok":true,"result":"x","k\\ud800":1}'],
  ];
  for (const [what, method, body] of faults) {
    test(`${what}`, async () => {
      const s = await answering(body);
      await assert.rejects(connect(s.url)[method]!(CALLS[method]), transport(200));
      assert.equal(s.requests.length, 1, "retried");
    });
  }

  test("bytes that are no UTF-8, in a result and in a name", async () => {
    for (const bytes of [
      Uint8Array.of(...utf8.encode('{"ok":true,"result":"'), 0xff, ...utf8.encode('"}')),
      Uint8Array.of(...utf8.encode('{"ok":true,"result":{"'), 0xc0, 0x80, ...utf8.encode('":1}}')),
      Uint8Array.of(...utf8.encode('{"ok":true,"result":"'), 0xed, 0xa0, 0x80, ...utf8.encode('"}')),
    ]) {
      const s = await answering(bytes);
      await assert.rejects(connect(s.url)["say"]!({ text: "a" }), transport(200));
    }
  });

  // The body of a status other than 200 that breaks a rule anywhere is no envelope: no code, and nothing repaired.
  const forty = `${Array.from({ length: 40 }, (_, i) => `"k${i}":${i}`).join(",")},"k17":0`;
  const brokenBodies: [string, string][] = [
    ["a name given twice in the error", '{"ok":false,"error":{"code":"A","code":"B","message":"m"}}'],
    ["a name given twice in details", '{"ok":false,"error":{"code":"A","message":"m","details":{"k":1,"k":2}}}'],
    ["a name given twice among 40", `{"ok":false,"error":{"code":"A","message":"m","details":{${forty}}}}`],
    ["a name given twice in an unknown member", '{"ok":false,"error":{"code":"A","message":"m"},"extra":{"k":1,"\\u006b":2}}'],
    ["half a pair in the message", '{"ok":false,"error":{"code":"A","message":"\\ud800"}}'],
    ["half a pair, upper case, in the code", '{"ok":false,"error":{"code":"\\uD800","message":"m"}}'],
    ["half a pair in details", '{"ok":false,"error":{"code":"A","message":"m","details":["\\udc00"]}}'],
    ["half a pair in an unknown member", '{"ok":false,"error":{"code":"A","message":"m"},"extra":"\\uD83D"}'],
    ["half a pair in the name of an unknown member", '{"ok":false,"error":{"code":"A","message":"m"},"e\\uDC00":1}'],
    ["257 levels", `{"ok":false,"error":{"code":"A","message":"m","details":${"[".repeat(255)}${"]".repeat(255)}}}`],
  ];
  for (const [what, body] of brokenBodies) {
    test(`a 400 with ${what}: contract error, no code, the text kept as it is`, async () => {
      const s = await answering(body, 400);
      const caught = await failed(connect(s.url)["say"]!({ text: "a" }));
      assert.ok(caught instanceof RpcContractError && caught.status === 400 && caught.code === "");
      assert.ok(body.startsWith(caught.message.replace(/\u2026$/, "")) && (body.length <= 500 ? caught.message === body : caught.message.endsWith("\u2026")));
    });
  }

  test("a status other than 200 that keeps the rules gives its code and message; another status keeps its category", async () => {
    const kept = await answering('{"ok":false,"error":{"code":"A","message":"m","details":{"k":1}}}', 400);
    const caught = await failed(connect(kept.url)["say"]!({ text: "a" }));
    assert.ok(caught instanceof RpcContractError && caught.code === "A" && caught.message === "m");
    const s = await answering(brokenBodies[0]![1], 500);
    await assert.rejects(connect(s.url)["say"]!({ text: "a" }), transport(500));
  });

  test("a status other than 200 whose body is no UTF-8 gives neither code nor text", async () => {
    const body = Uint8Array.of(...utf8.encode('{"ok":false,"error":{"code":"A","message":"'), 0xff, ...utf8.encode('"}}'));
    const s = await answering(body, 400);
    const caught = await failed(connect(s.url)["say"]!({ text: "a" }));
    assert.ok(caught instanceof RpcContractError && caught.status === 400 && caught.code === "");
    assert.ok(caught.message.isWellFormed() && !caught.message.includes("\ufffd"), caught.message);
  });

  test("a long text is cut at 500 without splitting a pair, and is not repaired", async () => {
    // The pair would stand across the cut, at units 499 and 500.
    for (const lead of [499, 498]) {
      const page = `${"x".repeat(lead)}\u{1f600}${"y".repeat(100)}`;
      const s = await answering(page, 404);
      const caught = await failed(connect(s.url)["say"]!({ text: "a" }));
      assert.ok(caught instanceof RpcContractError);
      assert.ok(caught.message.isWellFormed());
      assert.ok(caught.message.endsWith("…") && caught.message.length <= 501);
      assert.ok(page.startsWith(caught.message.slice(0, -1)));
    }
  });

  test("names, case, normalization, U+FFFD, a pair, an escaped backslash and brackets are read as they are", async () => {
    const result = { n: 1, N: 2, "\u00e9": 3, "e\u0301": 4, "\ufffd": 5, "\ud83d\ude00": 6, "\\ud800": 7, "]}": 8 };
    const s = await answering('{"ok":true,"result":{"n":1,"N":2,"\\u00e9":3,"e\\u0301":4,"\\ufffd":5,"\\ud83d\\ude00":6,"\\\\ud800":7,"]}":8}}');
    assert.deepStrictEqual(await connect(s.url)["table"]!({ table: {} }), result);
    const text = await answering('{"ok":true,"result":"\\ud83d\\ude00\\ufffd\\\\ud800]}["}');
    assert.equal(await connect(text.url)["say"]!({ text: "a" }), "\ud83d\ude00\ufffd\\ud800]}[");
    const details = await answering('{"ok":false,"error":{"code":"Other","message":"m","details":{"n":1,"N":2,"in":{"n":5},"s":["\\ud83d\\ude00","\\ufffd","\\\\ud800"]}}}');
    const caught = await failed(connect(details.url)["fail"]!());
    assert.ok(caught instanceof RpcRemoteError);
    assert.deepStrictEqual(caught.details, { n: 1, N: 2, in: { n: 5 }, s: ["\ud83d\ude00", "\ufffd", "\\ud800"] });
  });
});

describe("caller: an argument that breaks a rule is refused before anything is sent", () => {
  /** A server that must never be reached. */
  const silent = async (): Promise<TestServer> => answering('{"ok":true,"result":"x"}');
  const contract = (e: unknown): boolean => e instanceof RpcContractError && e.status === 0 && e.code === "bad-argument";

  test("half a surrogate pair in a string, a name of a map, a string of a struct; 257 deep", async () => {
    const s = await silent();
    const client = connect(s.url);
    const calls: [string, unknown][] = [
      ["say", { text: "\ud800" }],
      ["say", { text: "ok \udc00" }],
      ["table", { table: { "k\ud800": 1 } }],
      ["walk", { link: { label: "\ud800" } }],
      ["walk", { link: { next: { next: { label: "a\udc00b" } } } }],
      ["walk", { link: chain(fitting(257, REQUEST)) }],
    ];
    for (const [method, args] of calls) await assert.rejects(client[method]!(args), contract, method);
    assert.equal(s.requests.length, 0, "a request was sent");
  });

  test("256 deep is sent whole, and a refused call is not retried and changes the next call", async () => {
    const s = await silent();
    const client = connect(s.url);
    await assert.rejects(client["walk"]!({ link: chain(fitting(257, REQUEST)) }), contract);
    assert.equal(s.requests.length, 0);
    await assert.rejects(client["walk"]!({ link: chain(fitting(256, REQUEST)) }), transport(200)); // its answer is a string, not a Link
    assert.equal(s.requests.length, 1);
    assert.equal(s.requests[0]!.body, `{"args":{"link":${chainText(fitting(256, REQUEST))}}}`);
    assert.equal(sdk.currentTraceContext().traceparent, "");
  });

  test("a provider in this process is not called for a refused call, and no request goes out", async () => {
    const s = await silent();
    let invoked = 0;
    sdk.provide(Chain as never, { say: () => (invoked += 1, "x"), walk: () => (invoked += 1, {}), table: () => (invoked += 1, {}), fail: () => void (invoked += 1) } as never);
    await assert.rejects(connect(s.url)["say"]!({ text: "\ud800" }), contract);
    assert.deepStrictEqual([invoked, s.requests.length], [0, 0]);
  });
});
