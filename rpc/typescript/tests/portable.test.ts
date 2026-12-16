// What the package promises about types and hosts: an author's code is
// checked against `provide` and `client` with no host types; Node's globals
// fit the Web types the portable code declares; and nothing the portable
// entry or a generated module loads names a Node module or a Node type.

import assert from "node:assert/strict";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { describe, test } from "node:test";
import type { WebGlobals, WebRequest, WebResponse } from "../src/web.ts";
import { PACKAGE, strictConfig, tsc } from "./support.ts";
import { wagonProject } from "./wagons.ts";

// Checked by the package's type check, which has Node's types: Node's globals are assignable to the declared ones.
export const nodeGlobals: WebGlobals<AbortSignal, ReadableStream<Uint8Array>> = {
  fetch, ReadableStream, AbortController, Response, URL, setTimeout, clearTimeout,
};
export const nodeRequest = (request: Request): WebRequest => request;
export const nodeResponse = (response: Response): WebResponse => response;

describe("types an author meets", () => {
  test("provide refuses a caller and an incomplete provider; defaults are optional to a caller and present to a provider", () => {
    const dir = wagonProject();
    writeFileSync(
      join(dir, "app.ts"),
      [
        'import { client, provide, type ClientOptions } from "caravan-rpc";',
        'import { Audit } from "./audit.caravan.ts";',
        'import { Ledger, type Entry } from "./ledger.caravan.ts";',
        "",
        "provide(Ledger, {",
        "  add({ entry, labels, memo }): Entry {",
        "    const present: [Record<string, number>, string] = [labels, memo];",
        "    void present;",
        "    return entry;",
        "  },",
        "  clear() {},",
        "  listAll: async ({ limit }) => [{ amount: limit, tags: [] }],",
        "  touch() {},",
        "});",
        "// @ts-expect-error a caller's module can only call",
        'provide(Audit, { record() {} });',
        "// @ts-expect-error a provider lacks a method",
        "provide(Ledger, { clear() {} });",
        "",
        "const options: ClientOptions = { url: \"http://billing:9000\", token: \"t\", timeoutMs: 100 };",
        "const ledger = client(Ledger, options);",
        "const added: Promise<Entry> = ledger.add({ entry: { amount: 1, tags: [] } });",
        "void ledger.add({ entry: { amount: 1, tags: [] }, memo: undefined, labels: { a: 2 } });",
        "void ledger.listAll();",
        "// @ts-expect-error entry has no default",
        "void ledger.add({});",
        "// @ts-expect-error an unknown argument",
        "void ledger.add({ entry: { amount: 1, tags: [] }, colour: 1 });",
        "const cleared: Promise<void> = ledger.clear();",
        'void client(Audit).record({ line: "x" });',
        "void added;",
        "void cleared;",
        "",
      ].join("\n"),
    );
    strictConfig(dir, ["app.ts"]);
    const done = tsc(dir);
    assert.equal(done.status, 0, done.stdout + done.stderr);
  });
});

describe("the portable code", () => {
  // Every file a module of dist/ imports statically, from `entry` on: its .js and its .d.ts.
  function reachable(entry: string): string[] {
    const seen = new Set<string>();
    const visit = (file: string): void => {
      if (seen.has(file) || !existsSync(file)) return;
      seen.add(file);
      for (const match of readFileSync(file, "utf8").matchAll(/(?:from|import)\s*["'](\.[^"']+)["']/g)) {
        const target = resolve(dirname(file), match[1]!);
        visit(target);
        visit(target.replace(/\.js$/, ".d.ts"));
      }
    };
    for (const suffix of [".js", ".d.ts"]) visit(join(PACKAGE, "dist", entry + suffix));
    return [...seen].sort();
  }

  for (const entry of ["portable", "generated"]) {
    test(`nothing reachable from dist/${entry}.js names a Node module or a Node type, or reaches index.js`, () => {
      const files = reachable(entry);
      assert.ok(files.length > 4, files.join(", "));
      for (const file of files) {
        assert.ok(!file.endsWith("/index.js") && !file.endsWith("/index.d.ts"), file);
        const text = readFileSync(file, "utf8");
        // Every module it names is one of the package's own.
        for (const [, specifier] of text.matchAll(/(?:\bfrom|\bimport)\s*\(?\s*["']([^"']+)["']/g)) assert.ok(specifier!.startsWith("./") || specifier!.startsWith("../"), `${file}: ${specifier}`);
        assert.doesNotMatch(text, /\bNodeJS\.|reference types=/, file);
      }
    });
  }
});
