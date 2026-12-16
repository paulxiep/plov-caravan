// The codec, both ways, for every type of the description format, and at each
// edge the wire states (wire/wire-v2.md §3, wire/interface.md §4 to §6).

import assert from "node:assert/strict";
import { describe, test } from "node:test";
import { runInNewContext } from "node:vm";
import { CodecFault, decodeBase64, encodeBase64, type MethodCodec, WagonCodec } from "../src/codec.ts";
import type { Description, Type } from "../src/description/model.ts";
import { read } from "../src/description/reader.ts";
import { write } from "../src/description/writer.ts";
import { type JsonNode, type JsonObject, parseJson } from "../src/json.ts";

const t = (kind: "boolean" | "integer" | "number" | "string" | "bytes", nullable = false): Type => ({ kind, nullable });
const ref = (name: string, nullable = false): Type => ({ kind: "ref", name, nullable });
const listOf = (items: Type, nullable = false): Type => ({ kind: "list", items, nullable });
const mapOf = (values: Type, nullable = false): Type => ({ kind: "map", values, nullable });

const SHAPES: Description = {
  name: "Shapes",
  version: "1.0.0",
  types: new Map([
    ["Decline", { kind: "struct", fields: [{ name: "reason", schema: t("string"), required: true }] }],
    ["Kind", { kind: "enum", values: ["fast", "safe"] }],
    ["Node", { kind: "struct", fields: [{ name: "children", schema: listOf(ref("Node")), required: true }] }],
    [
      "Record",
      {
        kind: "struct",
        fields: [
          { name: "blob", schema: t("bytes"), required: true },
          { name: "child", schema: ref("Record", true), required: false },
          { name: "count", schema: t("integer"), required: true },
          { name: "flag", schema: t("boolean"), required: true },
          { name: "items", schema: listOf(t("integer")), required: true },
          { name: "kind", schema: ref("Kind"), required: true },
          { name: "maybe", schema: t("string", true), required: true },
          { name: "note_text", schema: t("string", true), required: false },
          { name: "ratio", schema: t("number"), required: true },
          { name: "table", schema: mapOf(t("string")), required: true },
          { name: "text", schema: t("string"), required: true },
        ],
      },
    ],
  ]),
  errors: new Map([
    ["Declined", { details: ref("Decline") }],
    ["Gone", {}],
  ]),
  methods: [
    { name: "echo", params: [{ name: "record", schema: ref("Record"), hasDefault: false, default: null }], result: ref("Record"), errors: ["Declined", "Gone"] },
    {
      name: "numbers",
      params: [
        { name: "whole", schema: t("integer"), hasDefault: false, default: null },
        { name: "real", schema: t("number"), hasDefault: false, default: null },
      ],
      result: t("number"),
      errors: [],
    },
    {
      name: "options",
      params: [
        { name: "first_name", schema: t("string"), hasDefault: false, default: null },
        { name: "labels", schema: listOf(t("string")), hasDefault: true, default: ["x"] },
        { name: "blob", schema: t("bytes"), hasDefault: true, default: "QQ==" },
        { name: "tag", schema: t("string", true), hasDefault: true, default: null },
        { name: "table", schema: mapOf(t("integer")), hasDefault: true, default: { a: 1 } },
      ],
      result: mapOf(t("string")),
      errors: [],
    },
    { name: "nothing", params: [], errors: [] },
    { name: "tree", params: [{ name: "node", schema: ref("Node"), hasDefault: false, default: null }], result: ref("Node"), errors: [] },
  ],
};

const codec = new WagonCodec(read(write(SHAPES)));
const method = (name: string): MethodCodec => codec.methods.get(name)!;

function parse(text: string | Uint8Array): JsonNode {
  const parsed = parseJson(typeof text === "string" ? new TextEncoder().encode(text) : text, { maxDepth: 256 });
  if (!parsed.ok) throw new Error(`test JSON: ${parsed.fault.reason}`);
  return parsed.value;
}

/** The arguments a provider receives from the request a caller encodes. */
function roundTrip(m: MethodCodec, args: unknown): Record<string, unknown> {
  const body = parse(m.encodeRequest(args)) as JsonObject;
  return m.decodeArguments(body.members[0]!.value as JsonObject);
}

const argsOf = (text: string): JsonObject => parse(`{"args":${text}}`) as JsonObject;
const decodeArgs = (m: MethodCodec, text: string): Record<string, unknown> => m.decodeArguments(argsOf(text).members[0]!.value as JsonObject);
const fault = (fn: () => unknown, reason: RegExp): void => {
  assert.throws(fn, (e: unknown) => e instanceof CodecFault && reason.test(e.message));
};

const RECORD = {
  blob: new Uint8Array([0xff, 0x00, 0xfe, 0x80]),
  count: -9007199254740991,
  flag: true,
  items: [1, 2, 3],
  kind: "safe",
  maybe: null,
  noteText: "hi",
  ratio: 0.25,
  table: { a: "1", b: "2" },
  text: "héllo",
  child: { blob: new Uint8Array(), count: 9007199254740991, flag: false, items: [], kind: "fast", maybe: "m", ratio: -1.5, table: {}, text: "" },
};

describe("every type both ways", () => {
  test("a struct holding every type, a nested omittable struct and camelCase fields", () => {
    const got = roundTrip(method("echo"), { record: RECORD });
    assert.deepStrictEqual(got, { record: RECORD });
    const wire = new TextDecoder().decode(method("echo").encodeRequest({ record: RECORD }));
    assert.match(wire, /"note_text":"hi"/);
    assert.match(wire, /"blob":"\/wD\+gA=="/);
  });

  test("a result, both ways", () => {
    const m = method("echo");
    assert.deepStrictEqual(m.decodeResult(parse(m.encodeResult(RECORD))), RECORD);
  });

  test("bytes decode to a plain Uint8Array; a Buffer and a Uint8Array of another realm encode", () => {
    const got = roundTrip(method("echo"), { record: { ...RECORD, blob: Buffer.from([1, 2]) } });
    const blob = (got["record"] as { blob: Uint8Array }).blob;
    assert.equal(Object.getPrototypeOf(blob), Uint8Array.prototype);
    assert.deepStrictEqual([...blob], [1, 2]);
    const foreign = runInNewContext("new Uint8Array([7])") as Uint8Array;
    assert.deepStrictEqual([...(roundTrip(method("echo"), { record: { ...RECORD, blob: foreign } })["record"] as { blob: Uint8Array }).blob], [7]);
  });

  test("the encoder writes base64 as RFC 4648 does", () => {
    for (const [bytes, text] of [[[], ""], [[0x66], "Zg=="], [[0x66, 0x6f], "Zm8="], [[0x66, 0x6f, 0x6f], "Zm9v"], [[0xff, 0xff, 0xfe], "///+"]] as const) {
      assert.equal(encodeBase64(Uint8Array.from(bytes)), text);
      assert.deepStrictEqual([...decodeBase64(text)!], [...bytes]);
    }
  });

  test("base64 of every length up to 300 is Buffer's, and reads back", () => {
    for (let length = 0; length <= 300; length += 1) {
      const bytes = Uint8Array.from({ length }, (_, i) => (i * 167 + length * 31) & 255);
      const text = encodeBase64(bytes);
      assert.equal(text, Buffer.from(bytes).toString("base64"));
      assert.deepStrictEqual(decodeBase64(text), bytes);
    }
  });
});

describe("numbers", () => {
  const numbers = method("numbers");
  test("7.0 and 7e0 are numbers, not integers", () => {
    assert.deepStrictEqual(decodeArgs(numbers, '{"whole":7,"real":7.0}'), { whole: 7, real: 7 });
    assert.deepStrictEqual(decodeArgs(numbers, '{"whole":7,"real":7e0}'), { whole: 7, real: 7 });
    fault(() => decodeArgs(numbers, '{"whole":7.0,"real":1}'), /^whole: expected an integer/);
    fault(() => decodeArgs(numbers, '{"whole":7e0,"real":1}'), /^whole: expected an integer/);
  });

  test("-0 is kept, as an integer and as a number", () => {
    const body = new TextDecoder().decode(numbers.encodeRequest({ whole: -0, real: -0 }));
    assert.equal(body, '{"args":{"whole":-0,"real":-0}}');
    const got = roundTrip(numbers, { whole: -0, real: -0 });
    assert.ok(Object.is(got["whole"], -0) && Object.is(got["real"], -0));
    assert.ok(Object.is(numbers.decodeResult(parse("-0")), -0));
  });

  test("the integer bounds", () => {
    assert.deepStrictEqual(roundTrip(numbers, { whole: 9007199254740991, real: 1 }), { whole: 9007199254740991, real: 1 });
    assert.deepStrictEqual(roundTrip(numbers, { whole: -9007199254740991, real: 1 }), { whole: -9007199254740991, real: 1 });
    fault(() => numbers.encodeRequest({ whole: 9007199254740992, real: 1 }), /^whole: expected an integer .*, got a number beyond the safe integers/);
    fault(() => numbers.encodeRequest({ whole: -9007199254740992, real: 1 }), /^whole: expected an integer/);
    fault(() => numbers.encodeRequest({ whole: 1.5, real: 1 }), /^whole: expected an integer .*, got a number with a fraction/);
    fault(() => decodeArgs(numbers, '{"whole":9007199254740992,"real":1}'), /^whole: expected an integer/);
    fault(() => decodeArgs(numbers, '{"whole":-9007199254740992,"real":1}'), /^whole: expected an integer/);
  });

  test("a number is finite", () => {
    for (const real of [Number.NaN, Infinity, -Infinity]) fault(() => numbers.encodeRequest({ whole: 1, real }), /^real: expected a finite number, got (NaN|-?Infinity)$/);
    assert.equal(parseJson(new TextEncoder().encode('{"args":{"whole":1,"real":1e400}}'), { maxDepth: 256 }).ok, false);
  });

  test("a boolean, a string and an integer are not each other", () => {
    fault(() => decodeArgs(numbers, '{"whole":"1","real":1}'), /^whole: expected an integer/);
    fault(() => decodeArgs(numbers, '{"whole":true,"real":1}'), /^whole: expected an integer/);
    fault(() => numbers.encodeRequest({ whole: 1n, real: 1 }), /^whole: expected an integer.*a bigint/);
  });
});

describe("base64", () => {
  const blobOf = (text: string): unknown => (decodeArgs(method("options"), `{"first_name":"n","blob":${JSON.stringify(text)}}`)["blob"] as Uint8Array);
  test("padded standard base64 with zero pad bits", () => {
    assert.deepStrictEqual([...(blobOf("/wD+gA==") as Uint8Array)], [0xff, 0x00, 0xfe, 0x80]);
    assert.deepStrictEqual([...(blobOf("QQ==") as Uint8Array)], [0x41]);
    assert.deepStrictEqual([...(blobOf("") as Uint8Array)], []);
  });
  for (const [what, text] of [
    ["unpadded", "QQ"],
    ["URL-safe", "-_8="],
    ["spaced", "QQ =="],
    ["with a line break", "QUJD\nREVG"],
    ["non-zero pad bits", "QR=="],
    ["non-zero pad bits of one pad", "QUJ="],
    ["padding in the middle", "QQ==QQ=="],
    ["too much padding", "Q==="],
  ]) {
    test(`${what} is refused`, () => fault(() => blobOf(text!), /^blob: expected bytes/));
  }
});

describe("presence", () => {
  const echo = method("echo");
  const wireRecord = (fields: Record<string, unknown>): string =>
    JSON.stringify({ record: { blob: "", count: 1, flag: true, items: [], kind: "fast", ratio: 1, table: {}, text: "", ...fields } });

  test("a required nullable field: null is a value, absent is refused", () => {
    assert.equal((decodeArgs(echo, wireRecord({ maybe: null }))["record"] as Record<string, unknown>)["maybe"], null);
    fault(() => decodeArgs(echo, wireRecord({})), /^record\.maybe: a required field is missing/);
    fault(() => echo.encodeRequest({ record: { ...RECORD, maybe: undefined } }), /^record\.maybe: a required field is missing/);
  });

  test("an omittable field: absent stays absent, null stays null, undefined is left out", () => {
    const absent = decodeArgs(echo, wireRecord({ maybe: null }))["record"] as Record<string, unknown>;
    assert.ok(!("noteText" in absent) && !("child" in absent));
    const nulled = decodeArgs(echo, wireRecord({ maybe: null, note_text: null }))["record"] as Record<string, unknown>;
    assert.ok("noteText" in nulled);
    assert.equal(nulled["noteText"], null);
    const sent = new TextDecoder().decode(echo.encodeRequest({ record: { ...RECORD, noteText: undefined, child: null } }));
    assert.ok(!sent.includes("note_text"));
    assert.ok(sent.includes('"child":null'));
  });

  test("an unknown or a repeated key is refused", () => {
    fault(() => decodeArgs(echo, wireRecord({ maybe: null, extra: 1 })), /^record: unknown field "extra"/);
    fault(() => decodeArgs(echo, `{"record":{"blob":"","blob":"","count":1,"flag":true,"items":[],"kind":"fast","maybe":null,"ratio":1,"table":{},"text":""}}`), /appears twice/);
    fault(() => decodeArgs(echo, '{"record":{},"record":{}}'), /appears twice/);
    fault(() => decodeArgs(echo, '{"record":{},"other":1}'), /unknown argument "other"/);
    fault(() => decodeArgs(method("options"), '{"first_name":"a","table":{"k":1,"k":2}}'), /^table: the key "k" appears twice/);
  });

  test("a wider object is accepted, and what it adds is not sent", () => {
    const row = { ...RECORD, id: 7, createdAt: new Date(0) };
    const sent = new TextDecoder().decode(echo.encodeRequest({ record: row }));
    assert.ok(!sent.includes("createdAt") && !sent.includes('"id"'));
    assert.deepStrictEqual(roundTrip(echo, { record: row }), { record: RECORD });
  });

  test("a struct read through a class's getters", () => {
    class Kind {
      get kind(): string {
        return "fast";
      }
    }
    const { kind, ...rest } = RECORD;
    assert.equal(kind, "safe");
    const value = Object.assign(new Kind(), rest);
    assert.equal((roundTrip(echo, { record: value })["record"] as { kind: string }).kind, "fast");
  });
});

describe("maps", () => {
  const options = method("options");
  test("__proto__, constructor and toString are keys like any other, own members as JSON.parse makes them", () => {
    const text = '{"__proto__":1,"constructor":2,"toString":3}';
    const got = decodeArgs(options, `{"first_name":"a","table":${text}}`)["table"] as Record<string, number>;
    const expected = JSON.parse(text) as Record<string, number>;
    assert.deepStrictEqual(got, expected);
    assert.equal(Object.getPrototypeOf(got), Object.prototype);
    assert.deepStrictEqual(Object.keys(got), ["__proto__", "constructor", "toString"]);
    const sent = new TextDecoder().decode(options.encodeRequest({ firstName: "a", table: expected }));
    assert.ok(sent.includes(`"table":${text}`));
  });

  test("a plain object of any realm, a null-prototype one included", () => {
    const bare = Object.assign(Object.create(null) as Record<string, number>, { a: 1 });
    assert.deepStrictEqual(roundTrip(options, { firstName: "a", table: bare })["table"], { a: 1 });
    const foreign = runInNewContext("({ b: 2 })") as Record<string, number>;
    assert.deepStrictEqual(roundTrip(options, { firstName: "a", table: foreign })["table"], { b: 2 });
  });

  test("a Map, an array, a class instance and an undefined value are refused, never sent as an empty map", () => {
    class Table {
      a = 1;
    }
    for (const table of [new Map([["a", 1]]), [1], new Table(), runInNewContext("new Map()")]) {
      fault(() => options.encodeRequest({ firstName: "a", table }), /^table: expected a plain object for a map/);
    }
    fault(() => options.encodeRequest({ firstName: "a", table: { a: undefined } }), /^table\["a"\]: a value is missing/);
  });
});

describe("strings, enums, recursion and limits", () => {
  test("half a surrogate pair is never sent, nor read", () => {
    fault(() => method("options").encodeRequest({ firstName: "\ud800" }), /^firstName: the string holds half of a surrogate pair/);
    fault(() => method("options").encodeRequest({ firstName: "a", table: { "\udc00": 1 } }), /half of a surrogate pair/);
    fault(() => decodeArgs(method("options"), '{"first_name":"\\ud800"}'), /^first_name: the string holds half/);
  });

  test("an enum takes its members only", () => {
    fault(() => method("echo").encodeRequest({ record: { ...RECORD, kind: "slow" } }), /^record\.kind: expected one of "fast", "safe"/);
  });

  test("a type that holds itself, three deep", () => {
    const deep = { ...RECORD, child: { ...RECORD, child: { ...RECORD, child: null } } };
    assert.deepStrictEqual(roundTrip(method("echo"), { record: deep }), { record: deep });
  });

  test("a value that holds itself is refused", () => {
    const looped: Record<string, unknown> = { ...RECORD };
    looped["child"] = looped;
    fault(() => method("echo").encodeRequest({ record: looped }), /^record\.child: the value contains itself/);
    const list: unknown[] = [];
    list.push({ children: list });
    fault(() => method("tree").encodeRequest({ node: { children: list } }), /contains itself/);
  });

  test("nesting: 256 deep is sent, 257 is refused", () => {
    // The argument's object is at depth 3 ({"args":{"node":{...}}}); each level adds an array and an object.
    const chain = (levels: number): { children: unknown[] } => {
      let node: { children: unknown[] } = { children: [] };
      for (let i = 0; i < levels; i += 1) node = { children: [node] };
      return node;
    };
    const tree = method("tree");
    const body = tree.encodeRequest({ node: chain(126) });
    assert.equal(parseJson(body, { maxDepth: 256 }).ok, true);
    assert.deepStrictEqual(roundTrip(tree, { node: chain(126) }), { node: chain(126) });
    fault(() => tree.encodeRequest({ node: chain(127) }), /nests deeper than 256/);
  });
});

describe("arguments", () => {
  const options = method("options");
  test("defaults are fresh on each call: a mutated default is not seen by the next", () => {
    const first = options.localArguments({ firstName: "a" });
    assert.deepStrictEqual(first, { firstName: "a", labels: ["x"], blob: new Uint8Array([0x41]), tag: null, table: { a: 1 } });
    (first["labels"] as string[]).push("mutated");
    (first["table"] as Record<string, number>)["b"] = 2;
    (first["blob"] as Uint8Array)[0] = 0;
    const second = options.localArguments({ firstName: "a" });
    assert.deepStrictEqual(second, { firstName: "a", labels: ["x"], blob: new Uint8Array([0x41]), tag: null, table: { a: 1 } });
    const decoded = decodeArgs(options, '{"first_name":"a"}');
    (decoded["labels"] as string[]).push("mutated");
    assert.deepStrictEqual(decodeArgs(options, '{"first_name":"a"}')["labels"], ["x"]);
  });

  test("in process: a new object of the caller's own values; undefined is left out; null is a value", () => {
    const labels = ["mine"];
    const args = { firstName: "a", labels, tag: undefined };
    const got = options.localArguments(args);
    assert.notEqual(got, args);
    assert.equal(got["labels"], labels);
    assert.equal(got["tag"], null);
    assert.equal(options.localArguments({ firstName: "a", tag: null })["tag"], null);
  });

  test("declared argument getters supply required and defaulted values on both paths", () => {
    class Args {
      get firstName(): string { return "A"; }
      get labels(): string[] { return ["supplied"]; }
    }
    const args = new Args();
    const local = options.localArguments(args);
    assert.equal(local["firstName"], "A");
    assert.deepStrictEqual(local["labels"], ["supplied"]);
    assert.deepStrictEqual(roundTrip(options, args), local);
    const hidden = Object.defineProperty({ firstName: "A" }, "tag", { value: "present" });
    assert.equal(options.localArguments(hidden)["tag"], "present");
    assert.deepStrictEqual(roundTrip(options, hidden), options.localArguments(hidden));
  });

  test("an unknown name, a missing argument, a wire name and arguments that are no object are refused", () => {
    fault(() => options.localArguments({ firstName: "a", colour: 1 }), /^unknown argument "colour"/);
    fault(() => options.localArguments({ first_name: "a" }), /^unknown argument "first_name"/);
    fault(() => options.localArguments({}), /^firstName: a required argument is missing/);
    fault(() => options.localArguments({ firstName: undefined }), /^firstName: a required argument is missing/);
    fault(() => options.localArguments(undefined), /^firstName: a required argument is missing/);
    fault(() => options.localArguments("a"), /the arguments are a string/);
    fault(() => options.encodeRequest({ firstName: "a", colour: 1 }), /^unknown argument "colour"/);
    assert.deepStrictEqual(method("nothing").localArguments(undefined), {});
  });

  test("a defaulted argument left out is not sent; one given is", () => {
    assert.equal(new TextDecoder().decode(options.encodeRequest({ firstName: "a", tag: undefined })), '{"args":{"first_name":"a"}}');
    assert.equal(new TextDecoder().decode(options.encodeRequest({ firstName: "a", tag: null })), '{"args":{"first_name":"a","tag":null}}');
  });

  test("null for an argument that is not nullable is refused, defaulted or not", () => {
    fault(() => decodeArgs(options, '{"first_name":"a","labels":null}'), /^labels: null is not allowed/);
    fault(() => options.encodeRequest({ firstName: null }), /^firstName: null is not allowed/);
  });
});

describe("results and declared errors", () => {
  test("a method that returns nothing: null whatever the provider returned, and only null back", () => {
    assert.equal(method("nothing").encodeResult(42), "null");
    assert.equal(method("nothing").decodeResult(parse("null")), undefined);
    fault(() => method("nothing").decodeResult(parse("1")), /^result: a method that returns nothing has the result null/);
  });

  test("a result that does not fit is a fault", () => {
    fault(() => method("echo").decodeResult(parse('{"blob":""}')), /^result\./);
    fault(() => method("echo").encodeResult({ ...RECORD, count: "1" }), /^result\.count: expected an integer/);
  });

  test("details: decoded by the declaration, or refused", () => {
    assert.deepStrictEqual(codec.decodeDetails("Declined", parse('{"reason":"r"}')), { ok: true, details: { reason: "r" } });
    assert.deepStrictEqual(codec.decodeDetails("Declined", parse('{"reason":1}')), { ok: false });
    assert.deepStrictEqual(codec.decodeDetails("Declined", undefined), { ok: false });
    assert.deepStrictEqual(codec.decodeDetails("Declined", parse("null")), { ok: false });
    assert.deepStrictEqual(codec.decodeDetails("Gone", undefined), { ok: true, details: undefined });
    assert.deepStrictEqual(codec.decodeDetails("Gone", parse("null")), { ok: true, details: undefined });
    assert.deepStrictEqual(codec.decodeDetails("Gone", parse("{}")), { ok: false });
    assert.deepStrictEqual(codec.decodeDetails("Other", undefined), { ok: false });
    assert.equal(codec.encodeDetails("Declined", { reason: "r" }), '{"reason":"r"}');
    assert.equal(codec.encodeDetails("Gone", undefined), undefined);
    fault(() => codec.encodeDetails("Gone", { a: 1 }), /declared without details/);
    fault(() => codec.encodeDetails("Declined", { reason: 1 }), /^details\.reason: expected a string/);
  });

  test("lists", () => {
    assert.equal(method("echo").lists("Declined"), true);
    assert.equal(method("numbers").lists("Declined"), false);
    assert.equal(method("options").name, "options");
    assert.equal(codec.identity, "Shapes@1.0.0");
  });
});

test("a field called as a member of every object is data: left out when it is, whatever the object inherits", () => {
  const fields = ["constructor", "has_own_property", "is_prototype_of", "property_is_enumerable", "to_locale_string", "to_string", "value_of"];
  const codec = new WagonCodec(
    read(
      write({
        name: "Odd",
        version: "1.0.0",
        types: new Map([
          ["All", { kind: "struct", fields: fields.map((name) => ({ name, schema: t("integer", true), required: false })) }],
          ["Needs", { kind: "struct", fields: [{ name: "value_of", schema: t("integer"), required: true }] }],
        ]),
        errors: new Map(),
        methods: [
          { name: "all", params: [{ name: "v", schema: ref("All"), hasDefault: false, default: null }], result: ref("All"), errors: [] },
          { name: "needs", params: [{ name: "v", schema: ref("Needs"), hasDefault: false, default: null }], errors: [] },
        ],
      }),
    ),
  );
  const all = codec.methods.get("all")!;
  assert.equal(all.encodeResult({}), "{}");
  assert.equal(all.encodeResult(new (class Row {})()), "{}");
  assert.equal(all.encodeResult({ valueOf: 1, toString: null }), '{"to_string":null,"value_of":1}');
  assert.equal(all.encodeResult(new (class Row { get valueOf(): never { return 2 as never; } })()), '{"value_of":2}');
  assert.throws(() => codec.methods.get("needs")!.encodeRequest({ v: {} }), /^CodecFault: v\.valueOf: a required field is missing$/);
  assert.throws(() => all.encodeResult({ valueOf: () => 1 }), /got a function/);
});
