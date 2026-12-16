// Pins the findings and exit statuses of wagons-bytes.ts on small cases of its own.
// Run with `node --test wagons-bytes.test.ts`.

import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import assert from "node:assert/strict";
import { canonical, checkCases, CODES, UsageError } from "./wagons-bytes.ts";

const roots: string[] = [];
after(() => {
  for (const root of roots) rmSync(root, { recursive: true, force: true });
});

const HEAD = '{"diagnostics":[%D],"excluded":[],"format":"build.caravanserai.wagons","root":"%R","schemaVersion":"0.1.0","wagons":[%W]}';

function record(diagnostics = "", wagons = "", root = "."): string {
  return HEAD.replace("%D", diagnostics).replace("%W", wagons).replace("%R", root);
}

function diagnostic(code: string, line: number, severity = "error", message = "m"): string {
  return `{"code":"${code}","column":1,"file":"a.py","line":${line},"message":"${message}","severity":"${severity}"}`;
}

function row(file: string, line: number): string {
  return `{"description":null,"file":"${file}","interface":"A","language":"python","line":${line}}`;
}

const ALL_CONSTRUCTED = "# Cases\n\n## Cases the test constructs\n\n" + CODES.map((code) => `- \`${code}\``).join("\n") + "\n";

interface Case {
  readonly expected: string;
  readonly caseJson?: string;
  readonly tree?: boolean;
}

function build(cases: Record<string, Case>, readme = ALL_CONSTRUCTED): { folder: string; readme: string } {
  const root = mkdtempSync(join(tmpdir(), "wagons-bytes-"));
  roots.push(root);
  const folder = join(root, "cases");
  for (const [name, c] of Object.entries(cases)) {
    mkdirSync(join(folder, name), { recursive: true });
    if (c.tree !== false) mkdirSync(join(folder, name, "tree"));
    writeFileSync(join(folder, name, "case.json"), c.caseJson ?? '{"dir": ["."], "exclude": [], "shows": "x"}\n');
    writeFileSync(join(folder, name, "expected.json"), c.expected);
  }
  const readmePath = join(root, "README.md");
  writeFileSync(readmePath, readme);
  return { folder, readme: readmePath };
}

function findings(cases: Record<string, Case>, readme?: string): readonly string[] {
  const built = build(cases, readme);
  return checkCases(built.folder, built.readme).findings;
}

describe("canonical", () => {
  test("sorts keys by UTF-16 code units and writes no whitespace", () => {
    assert.equal(canonical({ b: [1, "é"], a: null, "\u{10000}": true, "": false }), '{"a":null,"b":[1,"é"],"\u{10000}":true,"":false}');
  });
  test("spells numbers as ECMAScript does", () => {
    assert.equal(canonical([1.0, 1e21, 0.1, -0]), "[1,1e+21,0.1,0]");
  });
});

describe("findings", () => {
  test("a canonical, sorted, covered corpus has none", () => {
    assert.deepEqual(findings({ ok: { expected: record(diagnostic("wagons.name-invalid", 1), row("a.py", 1)) + "\n" } }), []);
  });

  test("whitespace, a missing final line feed and a carriage return are each found", () => {
    const spaced = findings({ s: { expected: record().replace(",", ", ") + "\n" } });
    assert.ok(spaced.some((f) => f.includes("not its RFC 8785 serialization")));
    assert.ok(findings({ n: { expected: record() } }).some((f) => f.includes("does not end in a line feed")));
    assert.ok(findings({ r: { expected: record() + "\r\n" } }).some((f) => f.includes("carriage return")));
  });

  test("unsorted keys are found", () => {
    const swapped = '{"excluded":[],"diagnostics":[],"format":"build.caravanserai.wagons","root":".","schemaVersion":"0.1.0","wagons":[]}';
    assert.ok(findings({ k: { expected: swapped + "\n" } }).some((f) => f.includes("RFC 8785")));
  });

  test("rows and diagnostics out of order are found", () => {
    const rows = findings({ w: { expected: record("", row("b.py", 1) + "," + row("a.py", 9)) + "\n" } });
    assert.ok(rows.some((f) => f.includes("wagons[1] is out of order")));
    const slashAfterDot = findings({ p: { expected: record("", row("a/b.py", 1) + "," + row("a.py", 1)) + "\n" } });
    assert.ok(slashAfterDot.some((f) => f.includes("wagons[1] is out of order")));
    const diags = findings({ d: { expected: record(diagnostic("wagons.name-invalid", 5) + "," + diagnostic("wagons.name-invalid", 2)) + "\n" } });
    assert.ok(diags.some((f) => f.includes("diagnostics[1] is out of order")));
    const fileless = '{"code":"wagons.root-unreadable","message":"m","severity":"error"}';
    assert.ok(findings({ f: { expected: record(diagnostic("wagons.name-invalid", 1) + "," + fileless) + "\n" } }).some((f) => f.includes("out of order")));
    assert.deepEqual(findings({ g: { expected: record(fileless + "," + diagnostic("wagons.name-invalid", 1)) + "\n" } }), []);
  });

  test("exclusions out of byte order or repeated are found", () => {
    const excluding = (list: string): string => record().replace('"excluded":[]', `"excluded":[${list}]`) + "\n";
    assert.deepEqual(findings({ o: { expected: excluding('"a.b","a/b","b","é"') } }), []);
    for (const list of ['"a/b","a.b"', '"b","b"', '"\u{10000}","￿"']) {
      assert.ok(findings({ x: { expected: excluding(list) } }).some((f) => f.includes("excluded[1] is out of order or repeated")), list);
    }
  });

  test("an unknown code and a wrong severity are found", () => {
    assert.ok(findings({ c: { expected: record(diagnostic("wagons.made-up", 1)) + "\n" } }).some((f) => f.includes("not one of the sixteen")));
    assert.ok(findings({ s: { expected: record(diagnostic("wagons.marker-not-listed", 1, "error")) + "\n" } }).some((f) => f.includes('not "warning"')));
    assert.ok(findings({ e: { expected: record(diagnostic("wagons.name-mismatch", 1, "warning")) + "\n" } }).some((f) => f.includes('not "error"')));
    assert.ok(findings({ g: { expected: record(diagnostic("wagons.generated-stale", 1, "warning")) + "\n" } }).some((f) => f.includes('not "error"')));
  });

  test("a code used by no case and not named in the README section is found", () => {
    const readme = ALL_CONSTRUCTED.replace("- `wagons.name-mismatch`\n", "") + "\n## Elsewhere\n\n`wagons.name-mismatch`\n";
    const found = findings({ ok: { expected: record() + "\n" } }, readme);
    assert.deepEqual(found, ["wagons.name-mismatch is used by no case and not named under \"## Cases the test constructs\" in the README"]);
    assert.deepEqual(findings({ ok: { expected: record(diagnostic("wagons.name-mismatch", 1)) + "\n" } }, readme), []);
  });

  test("one record per directory, each with its own root", () => {
    const two = '{"dir": [".", "app"], "exclude": [], "shows": "x"}\n';
    assert.deepEqual(findings({ t: { caseJson: two, expected: record() + "\n" + record("", "", "app") + "\n" } }), []);
    assert.ok(findings({ t: { caseJson: two, expected: record() + "\n" } }).some((f) => f.includes("1 record(s) for 2")));
    assert.ok(findings({ t: { caseJson: two, expected: record() + "\n" + record() + "\n" } }).some((f) => f.includes("root is")));
  });

  test("a malformed case.json or a missing tree is found", () => {
    assert.ok(findings({ c: { caseJson: '{"dir": [], "exclude": [], "shows": "x"}', expected: record() + "\n" } }).some((f) => f.includes("dir is not")));
    assert.ok(findings({ c: { caseJson: '{"dir": ["."], "exclude": [], "shows": "x", "extra": 1}', expected: record() + "\n" } }).some((f) => f.includes("unknown member")));
    assert.ok(findings({ c: { tree: false, expected: record() + "\n" } }).some((f) => f.includes("no tree/")));
  });
});

describe("the command", () => {
  function cli(...args: string[]): number | null {
    return spawnSync(process.execPath, ["wagons-bytes.ts", ...args], { cwd: import.meta.dirname, encoding: "utf8" }).status;
  }
  test("exits 0, 1 and 2", () => {
    const good = build({ ok: { expected: record() + "\n" } });
    assert.equal(cli(good.folder, good.readme), 0);
    const bad = build({ bad: { expected: record() } });
    assert.equal(cli(bad.folder, bad.readme), 1);
    assert.equal(cli("only-one"), 2);
    assert.equal(cli(join(good.folder, "nowhere"), good.readme), 2);
    assert.throws(() => checkCases(join(good.folder, "nowhere"), good.readme), UsageError);
  });
});
