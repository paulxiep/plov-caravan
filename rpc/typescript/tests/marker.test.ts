// The marker reader against the wagon list's TypeScript cases: a module the
// list gives a row, or whose only finding comes after its marker is read,
// reads as a marker with that role; every other file reads as none.

import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { readMarker } from "../src/generate/marker.ts";
import { encodeUtf8 } from "../src/utf8.ts";
import { REPOSITORY } from "./support.ts";

const CASES = join(REPOSITORY, "testdata", "wagons", "cases");

interface Finding {
  readonly code: string;
  readonly file?: string;
  readonly message: string;
}
interface Record_ {
  readonly root: string;
  readonly wagons: readonly { readonly file: string }[];
  readonly diagnostics: readonly Finding[];
}

// Findings the list gives only once the marker is read in full: about the
// form it states, the description it names, or the name.
const AFTER_THE_MARKER = new Set([
  "wagons.description-name",
  "wagons.description-outside-scan",
  "wagons.description-missing",
  "wagons.description-unreadable",
  "wagons.description-invalid",
  "wagons.name-invalid",
  "wagons.name-mismatch",
  "wagons.generated-stale",
]);
const afterTheMarker = (f: Finding): boolean =>
  AFTER_THE_MARKER.has(f.code) || f.message.includes("output form is") || f.message.includes("under a TypeScript name");

// The callers among the cases' modules: a caller that is current gives
// neither a row nor a finding, so the record cannot name it.
const CALLERS = new Set([
  "ts-nested-roots/app/inner/client.ts",
  "ts-roles/caller.ts",
  "ts-roles/ghost-caller.ts",
  "ts-stale/caller-digest.ts",
  "ts-stale/caller-version.ts",
  "ts-stale/current-caller.ts",
]);

// A module that names a description the reader refuses: the finding stands
// in the description, not in the module.
const FINDING_AT_THE_DESCRIPTION = new Set(["ts-description-faults/app/invalid.ts"]);

function files(dir: string, under = ""): string[] {
  return readdirSync(join(dir, under)).flatMap((name) => {
    const path = under === "" ? name : `${under}/${name}`;
    return statSync(join(dir, path)).isDirectory() ? files(dir, path) : [path];
  });
}

function records(dir: string): Record_[] {
  // One record per scanned root, each on its own line.
  return readFileSync(join(dir, "expected.json"), "utf8")
    .split("\n")
    .filter((line) => line !== "")
    .map((line) => JSON.parse(line) as Record_);
}

test("the marker reader reads each case's TypeScript module as the wagon list does", () => {
  let read = 0;
  let none = 0;
  for (const name of readdirSync(CASES).filter((n) => n.startsWith("ts-")).sort()) {
    const dir = join(CASES, name);
    const excluded = (JSON.parse(readFileSync(join(dir, "case.json"), "utf8")) as { exclude: string[] }).exclude;
    const rows = new Set<string>();
    const findings = new Map<string, Finding[]>();
    for (const record of records(dir)) {
      const at = (file: string): string => (record.root === "." ? file : `${record.root}/${file}`);
      for (const row of record.wagons) rows.add(at(row.file));
      for (const f of record.diagnostics) if (f.file !== undefined) findings.set(at(f.file), [...(findings.get(at(f.file)) ?? []), f]);
    }
    for (const file of files(join(dir, "tree"))) {
      if (!file.endsWith(".ts") || file.endsWith(".d.ts") || excluded.some((e) => file.startsWith(`${e}/`))) continue;
      const id = `${name}/${file}`;
      const marker = readMarker(readFileSync(join(dir, "tree", file)));
      const found = findings.get(file) ?? [];
      if (rows.has(file)) {
        assert.equal(marker?.role, "wagon", `${id}: the list gives a row`);
      } else if (found.length > 0 && found.every(afterTheMarker)) {
        assert.equal(marker?.role, CALLERS.has(id) ? "caller" : "wagon", `${id}: the list reads its marker`);
      } else if (found.length === 0 && CALLERS.has(id)) {
        assert.equal(marker?.role, "caller", `${id}: a current caller`);
      } else if (found.length === 0 && FINDING_AT_THE_DESCRIPTION.has(id)) {
        assert.equal(marker?.role, "wagon", `${id}: the list reads its marker, then the description`);
      } else {
        assert.equal(marker, undefined, `${id}: the list reads no marker`);
        none++;
        continue;
      }
      read++;
    }
  }
  // The cases hold both kinds; a reader that reads everything or nothing fails.
  assert.ok(read >= 30 && none >= 25, `${read} read, ${none} not`);
});

test("the marker's values, and a head that is not one", () => {
  const head = (text: string) => readMarker(encodeUtf8(text));
  const args = `"js", "a b.interface.json", "Billing", "1.4.0", "sha256:00"`;
  assert.deepEqual(head(`// x\nimport * as $ from "caravan-rpc/generated";\nconst $pin = $.caller(${args});\n`), {
    role: "caller",
    form: "js",
    description: "a b.interface.json",
    name: "Billing",
    version: "1.4.0",
    digest: "sha256:00",
  });
  // Escapes the grammar lists are read; a pair of \u escapes is one character.
  assert.equal(head(`import * as $ from 'caravan-rpc/generated'\nconst $pin = $.wagon('ts', '\\x41\\u{42}\\uD83D\\uDE00\\'', 'N', '1.0.0', 'd',)`)?.description, "AB\u{1F600}'");
  for (const text of [
    // Words in comments and strings are not the head.
    `// import * as $ from "caravan-rpc/generated"; const $pin = $.wagon(${args});\n`,
    `const s = "$.wagon(";\nimport * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon(${args});\n`,
    // A lone surrogate, an escape outside the list, an argument that is not one string.
    `import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon("ts", "\\uD800", "N", "1.0.0", "d");`,
    `import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon("ts", "\\0", "N", "1.0.0", "d");`,
    `import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon("ts", "a" + "b", "N", "1.0.0", "d");`,
    // Four arguments; a statement that goes on; a comment that is not closed.
    `import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon("ts", "a", "N", "1.0.0");`,
    `import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon(${args}) + 1;`,
    `import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon(${args})\ninstanceof X`,
    `/* import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon(${args});`,
  ]) {
    assert.equal(head(text), undefined, text);
  }
  // A string that is not valid UTF-8 counts as one with an escape outside the list: no marker.
  const head8 = (bytes: number[]): Uint8Array =>
    Uint8Array.from([...encodeUtf8('import * as $ from "caravan-rpc/generated";\nconst $pin = $.wagon("ts", "a'), ...bytes, ...encodeUtf8('.interface.json", "N", "1.0.0", "d");\n')]);
  assert.notEqual(readMarker(head8([0x62])), undefined);
  for (const bad of [[0xff], [0xc3], [0xed, 0xa0, 0x80], [0xc0, 0xaf]]) assert.equal(readMarker(head8(bad)), undefined, bad.join(" "));
});

test("the list's first test comes first: an import named only with an escape gives no marker", () => {
  const args = `"ts", "billing.interface.json", "Billing", "1.4.0", "sha256:00"`;
  const head = (name: string, after = ""): ReturnType<typeof readMarker> =>
    readMarker(encodeUtf8(`// x\nimport * as $ from "${name}";\nconst $pin = $.wagon(${args});\n${after}`));
  assert.equal(head("caravan-rpc/generated")?.role, "wagon");
  // The list reports nothing about such a file (wire/wagons.md §6.6, "First test"): no marker.
  assert.equal(head("caravan-rpc/\\x67enerated"), undefined);
  // A mention anywhere, even in a comment after the head, passes the first test; the grammar reads the escape.
  assert.equal(head("caravan-rpc/\\x67enerated", '// "caravan-rpc/generated"\n')?.role, "wagon");
  // The quotation marks around the mention must be equal.
  assert.equal(head("caravan-rpc/\\x67enerated", "// \"caravan-rpc/generated'\n"), undefined);
});
