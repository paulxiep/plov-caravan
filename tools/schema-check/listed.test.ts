// Pins the counts and exit statuses of listed.ts on a small listing of its own.
// Run with `node --test listed.test.ts`.

import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import assert from "node:assert/strict";
import { countListed, ListingError } from "./listed.ts";

const root = mkdtempSync(join(tmpdir(), "listed-"));
after(() => {
  rmSync(root, { recursive: true, force: true });
});

function run(...args: string[]): { status: number | null; stdout: string; stderr: string } {
  const { status, stdout, stderr } = spawnSync(process.execPath, ["listed.ts", ...args], {
    cwd: import.meta.dirname,
    encoding: "utf8",
  });
  return { status, stdout, stderr };
}

function cli(text: string, ...prefixes: string[]): ReturnType<typeof run> {
  const file = join(root, "listing.json");
  writeFileSync(file, text);
  return run(file, ...prefixes);
}

const listing = {
  rows: [{ key: "a/one.json" }],
  files: {
    "a/one.json": { shows: "a/two.json" },
    "a/deep/two.json": {},
    "ab/three.json": {},
    "b/a/four.json": { "a/five.json": {} },
  },
};

describe("counts", () => {
  test("each prefix is counted, in the order given, at any depth", () => {
    const { status, stdout } = cli(JSON.stringify(listing), "b", "a", "c", "a/deep");
    assert.equal(status, 0);
    assert.equal(stdout, "b 1\na 2\nc 0\na/deep 1\n");
  });

  test("the layout of the text changes nothing", () => {
    const expected = countListed(JSON.stringify(listing), ["a", "ab", "b"]);
    assert.deepEqual(expected, [2, 1, 1]);
    for (const indent of [2, 4, "\t"]) {
      assert.deepEqual(countListed(JSON.stringify(listing, null, indent), ["a", "ab", "b"]), expected);
    }
  });

  test("no file listed is a count of zero", () => {
    assert.deepEqual(countListed('{"files": {}}', ["a"]), [0]);
  });
});

describe("a listing that cannot be counted exits 2", () => {
  test("text after the JSON value", () => {
    const { status, stdout, stderr } = cli(`${JSON.stringify(listing)}\n{}\n`, "a");
    assert.equal(status, 2);
    assert.equal(stdout, "");
    assert.match(stderr, /^listed: .*listing\.json is not JSON: /);
  });

  test("text that is not JSON", () => {
    for (const text of ["", "{", "files", "{'files': {}}"]) {
      assert.throws(() => countListed(text, ["a"]), ListingError, text);
    }
  });

  test("no files member", () => {
    const { status, stdout, stderr } = cli('{"rows": []}', "a");
    assert.equal(status, 2);
    assert.equal(stdout, "");
    assert.match(stderr, /has no "files" member that is an object/);
  });

  test("a files member that is not an object, or no object around it", () => {
    for (const text of ['{"files": ["a/one.json"]}', '{"files": null}', '{"files": "a/one.json"}', "[]", "null", "1"]) {
      assert.throws(() => countListed(text, ["a"]), /has no "files" member that is an object/, text);
    }
  });

  test("a listing that does not exist", () => {
    const { status, stderr } = run(join(root, "nowhere.json"), "a");
    assert.equal(status, 2);
    assert.match(stderr, /cannot read/);
  });

  test("no listing or no prefix", () => {
    assert.equal(run().status, 2);
    assert.equal(cli(JSON.stringify(listing)).status, 2);
  });
});
