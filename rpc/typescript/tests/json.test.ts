// The tokenizer: lossless, positioned, and total on any bytes.

import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { Diagnostic } from "../src/description/diagnostic.ts";
import { format, read } from "../src/description/reader.ts";
import { type JsonNode, lineColumn, parseJson } from "../src/json.ts";
import { sha256Hex } from "../src/sha256.ts";
import { decodeUtf8, encodeUtf8, firstInvalidUtf8 } from "../src/utf8.ts";
import { CANONICAL, readAnswer, seeded } from "./support.ts";

const bytes = (text: string): Uint8Array => new TextEncoder().encode(text);

function parsed(text: string, maxDepth = 256): JsonNode {
  const result = parseJson(bytes(text), { maxDepth });
  assert.ok(result.ok, "the text does not parse");
  return result.value;
}

test("numbers keep their spelling", () => {
  const node = parsed("[7.0, 7e0, -0, 1E+2, 7]");
  assert.equal(node.kind, "array");
  assert.deepEqual(
    node.items.map((item) => (item.kind === "number" ? [item.raw, item.value] : null)),
    [
      ["7.0", 7],
      ["7e0", 7],
      ["-0", -0],
      ["1E+2", 100],
      ["7", 7],
    ],
  );
});

test("every member is kept in order, a repeated key included", () => {
  const node = parsed('{"b": 1, "a": 2, "b": 3}');
  assert.equal(node.kind, "object");
  assert.deepEqual(
    node.members.map((m) => [m.key.value, m.value.kind === "number" ? m.value.value : null]),
    [
      ["b", 1],
      ["a", 2],
      ["b", 3],
    ],
  );
});

test("positions, depths and raw strings", () => {
  const text = '{\n  "k\\u00e9": ["é", {"x": null}]\n}';
  const node = parsed(text);
  assert.equal(node.kind, "object");
  const member = node.members[0]!;
  assert.deepEqual([member.key.start, member.key.end, member.key.raw, member.key.value], [4, 13, '"k\\u00e9"', "ké"]);
  assert.equal(node.depth, 1);
  const list = member.value;
  assert.equal(list.kind, "array");
  assert.equal(list.depth, 2);
  assert.equal(list.items[0]!.depth, 2);
  assert.equal(list.items[1]!.depth, 3);
  // "é" is two bytes, so the column after it counts both.
  assert.deepEqual(lineColumn(bytes(text), list.items[1]!.start), { line: 2, column: 21 });
  assert.deepEqual(lineColumn(bytes(text), text.length + 1), { line: 3, column: 2 });
});

test("half of a surrogate pair is kept and marked", () => {
  const lone = parsed('"\\ud800x"');
  assert.ok(lone.kind === "string" && lone.lone && lone.value === "\ud800x");
  const pair = parsed('"\\ud83d\\ude00"');
  assert.ok(pair.kind === "string" && !pair.lone && pair.value === "\u{1f600}");
});

test("syntax faults name the token where parsing fails", () => {
  const fault = (text: string, maxDepth = 256): number => {
    const result = parseJson(bytes(text), { maxDepth });
    assert.ok(!result.ok, `${text} parses`);
    return result.fault.offset;
  };
  assert.equal(fault("[1,]"), 3);
  assert.equal(fault('{"a": 1,}'), 8);
  assert.equal(fault("1e400"), 0);
  const kept = parseJson(bytes("-1e400"), { maxDepth: 1, outOfRange: "keep" });
  assert.ok(kept.ok && kept.value.kind === "number" && kept.value.value === -Infinity && kept.value.raw === "-1e400");
  assert.equal(fault('"a\tb"'), 2);
  assert.equal(fault("[[[]]]", 2), 2);
  assert.equal(fault("{} x"), 3);
  const invalid = new Uint8Array([0x22, 0xff, 0x22]);
  const result = parseJson(invalid, { maxDepth: 1 });
  assert.ok(!result.ok && result.fault.offset === 1);
});

test("UTF-8 and SHA-256 helpers", () => {
  const text = "aé€\u{1f600}";
  assert.equal(decodeUtf8(encodeUtf8(text)), text);
  assert.deepEqual(encodeUtf8(text), bytes(text));
  assert.equal(firstInvalidUtf8(new Uint8Array([0x61, 0xed, 0xa0, 0x80])), 1);
  assert.equal(firstInvalidUtf8(new Uint8Array([0xf0, 0x9f, 0x98])), 0);
  assert.equal(sha256Hex(new Uint8Array()), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
  assert.equal(sha256Hex(bytes("abc")), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
  const long = new Uint8Array(1000).fill(0x61);
  assert.equal(sha256Hex(long), "41edece42d63e8d9bf515a9ba6932e1c20cbc9f5a5d134645adb5db1b9737ea3");
});

// Arbitrary bytes, and valid files with bytes changed, never crash the tokenizer
// or the reader: each gives a value or one Diagnostic.
test("arbitrary bytes never crash the tokenizer or the reader", () => {
  const random = seeded(20261216);
  const seeds = readdirSync(join(CANONICAL, "accept")).map((name) => readFileSync(join(CANONICAL, "accept", name)));
  const alphabet = bytes(' \t\n\r{}[]:,"\\u0123456789abcdefABCDEF.-+eEtrufalsn') ;
  const pick = (n: number): number => Math.floor(random() * n);
  for (let round = 0; round < 3000; round += 1) {
    let input: Uint8Array;
    if (round % 3 === 0) {
      input = new Uint8Array(pick(64)).map(() => (random() < 0.7 ? alphabet[pick(alphabet.length)]! : pick(256)));
    } else {
      input = new Uint8Array(seeds[pick(seeds.length)]!);
      for (let edits = 1 + pick(4); edits > 0; edits -= 1) {
        const at = pick(input.length);
        const kind = pick(3);
        if (kind === 0) input[at] = random() < 0.5 ? alphabet[pick(alphabet.length)]! : pick(256);
        else if (kind === 1) input = new Uint8Array([...input.subarray(0, at), ...input.subarray(at + 1)]);
        else input = new Uint8Array([...input.subarray(0, at), alphabet[pick(alphabet.length)]!, ...input.subarray(at)]);
      }
    }
    const result = parseJson(input, { maxDepth: 256 });
    assert.equal(typeof result.ok, "boolean");
    for (const run of [read, format]) {
      try {
        run(input);
      } catch (caught) {
        if (!(caught instanceof Diagnostic)) throw new Error(`round ${round}: ${String(caught)}`, { cause: caught });
      }
    }
  }
  // Deep nesting is refused, not overflowed.
  const deep = bytes("[".repeat(100000));
  assert.ok(!parseJson(deep, { maxDepth: 256 }).ok);
  assert.throws(() => read(deep), Diagnostic);
});

test("the helper that reads answers in tests refuses what breaks a rule, a 503 included", () => {
  for (const text of [
    '{"ok":false,"error":{"code":"unavailable","code":"x","message":"m"}}',
    '{"ok":false,"error":{"code":"unavailable","message":"m","details":{"k":1,"\\u006b":2}}}',
    '{"ok":false,"error":{"code":"unavailable","message":"\\uD800"}}',
    '{"ok":true,"result":{"k\\udc00":1}}',
    `{"ok":true,"result":${"[".repeat(256)}${"]".repeat(256)}}`,
    '{"ok":true,',
  ]) {
    assert.throws(() => readAnswer(text), /answer/, text.slice(0, 40));
  }
  assert.deepStrictEqual(readAnswer('{"ok":true,"result":{"a":1,"A":2,"\\ud83d\\ude00":3}}'), { ok: true, result: { a: 1, A: 2, "\u{1f600}": 3 } });
});
