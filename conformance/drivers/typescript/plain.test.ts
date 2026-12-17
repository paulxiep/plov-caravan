// The driver writes what the program got and fails on what JSON cannot hold.

import assert from "node:assert/strict";
import { test } from "node:test";
import { plain } from "./plain.ts";

test("values JSON holds are written as they are, bytes as base64", () => {
  assert.deepStrictEqual(plain({ a: [1, 2.5, "x", null, true], b: new Uint8Array([0xff, 0]) }), { a: [1, 2.5, "x", null, true], b: "/wA=" });
});

test("NaN, an infinity, undefined and what is no plain value fail, at any depth", () => {
  for (const value of [Number.NaN, Number.POSITIVE_INFINITY, undefined, 1n, () => 1, new Map(), { a: [{ b: Number.NaN }] }, [undefined], { a: undefined }]) {
    assert.throws(() => plain(value), /cannot hold/, String(value));
  }
});
