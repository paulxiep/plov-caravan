// Pins the verdicts and exit statuses of check.ts on a tiny schema of its own.
// Run with `node --test check.test.ts`.

import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import assert from "node:assert/strict";
import { checkCorpus, UsageError } from "./check.ts";

const schema = JSON.stringify({
  $schema: "https://json-schema.org/draft/2020-12/schema",
  type: "object",
  additionalProperties: false,
  required: ["a"],
  properties: { a: { type: "integer" } },
});

const roots: string[] = [];
after(() => {
  for (const root of roots) {
    rmSync(root, { recursive: true, force: true });
  }
});

interface Corpus {
  readonly schema?: string;
  readonly accept: Record<string, string>;
  readonly reject: Record<string, string>;
}

// Writes a schema and a corpus under a fresh temporary folder.
function build(corpus: Corpus): { schemaPath: string; folder: string } {
  const root = mkdtempSync(join(tmpdir(), "schema-check-"));
  roots.push(root);
  const schemaPath = join(root, "schema.json");
  writeFileSync(schemaPath, corpus.schema ?? schema);
  const folder = join(root, "corpus");
  for (const verdict of ["accept", "reject"] as const) {
    mkdirSync(join(folder, verdict), { recursive: true });
    for (const [name, text] of Object.entries(corpus[verdict])) {
      writeFileSync(join(folder, verdict, name), text);
    }
  }
  return { schemaPath, folder };
}

function cli(schemaPath: string, folder: string): { status: number | null; stdout: string; stderr: string } {
  const run = spawnSync(process.execPath, ["check.ts", schemaPath, folder], {
    cwd: import.meta.dirname,
    encoding: "utf8",
  });
  return { status: run.status, stdout: run.stdout, stderr: run.stderr };
}

const good = { accept: { "one.json": '{"a": 1}' }, reject: { "two.json": '{"a": "x"}' } };

describe("verdicts", () => {
  test("a corpus whose files all answer as their folder says passes", () => {
    const { schemaPath, folder } = build(good);
    const report = checkCorpus(schemaPath, folder);
    assert.deepEqual(report.checked, { accept: 1, reject: 1 });
    assert.deepEqual(report.failures, []);
    const run = cli(schemaPath, folder);
    assert.equal(run.status, 0);
    assert.equal(run.stdout, "1 accept, 1 reject, 0 wrong\n");
  });

  test("a valid file in reject/ and an invalid one in accept/ are both listed", () => {
    const { schemaPath, folder } = build({
      accept: { "bad.json": '{"a": "x"}', "fine.json": '{"a": 1}' },
      reject: { "fine-too.json": '{"a": 2}', "bad-too.json": "{}" },
    });
    const run = cli(schemaPath, folder);
    assert.equal(run.status, 1);
    const lines = run.stdout.trimEnd().split("\n");
    assert.equal(lines.length, 3);
    assert.match(lines[0] ?? "", /^FAIL accept[\/]bad\.json: expected accept, refused by the schema/);
    assert.match(lines[1] ?? "", /^FAIL reject[\/]fine-too\.json: expected reject, accepted by the schema$/);
    assert.equal(lines[2], "2 accept, 2 reject, 2 wrong");
  });

  test("only .json files are read", () => {
    const { schemaPath, folder } = build({ ...good, accept: { ...good.accept, "notes.txt": "not json" } });
    assert.equal(cli(schemaPath, folder).status, 0);
  });
});

describe("a run that cannot be trusted exits 2", () => {
  test("wrong number of arguments", () => {
    const run = spawnSync(process.execPath, ["check.ts", "only-one"], { cwd: import.meta.dirname, encoding: "utf8" });
    assert.equal(run.status, 2);
  });

  test("a missing or empty folder", () => {
    const { schemaPath, folder } = build({ accept: good.accept, reject: {} });
    assert.equal(cli(schemaPath, folder).status, 2);
    assert.throws(() => checkCorpus(schemaPath, join(folder, "nowhere")), UsageError);
  });

  test("a fixture that is not JSON", () => {
    const { schemaPath, folder } = build({ accept: good.accept, reject: { "broken.json": "{" } });
    const run = cli(schemaPath, folder);
    assert.equal(run.status, 2);
    assert.match(run.stderr, /fixture is not JSON/);
  });

  test("a schema that does not compile", () => {
    const { schemaPath, folder } = build({ ...good, schema: '{"type": "nonsense"}' });
    const run = cli(schemaPath, folder);
    assert.equal(run.status, 2);
    assert.match(run.stderr, /schema does not compile/);
  });

  test("a schema keyword that ajv strict mode does not know", () => {
    const { schemaPath, folder } = build({ ...good, schema: '{"type": "object", "madeUpKeyword": 1}' });
    assert.equal(cli(schemaPath, folder).status, 2);
  });
});

describe("a folder with an expect.json", () => {
  function manifest(entries: Record<string, unknown>, files: Record<string, string>): { schemaPath: string; folder: string } {
    const { schemaPath, folder } = build({ accept: {}, reject: {} });
    rmSync(join(folder, "accept"), { recursive: true });
    rmSync(join(folder, "reject"), { recursive: true });
    for (const [name, text] of Object.entries(files)) writeFileSync(join(folder, name), text);
    writeFileSync(join(folder, "expect.json"), JSON.stringify(entries));
    return { schemaPath, folder };
  }

  test("entries with a schema verdict are checked and the others skipped", () => {
    const { schemaPath, folder } = manifest(
      { "a.json": { schema: "accept" }, "b.json": { schema: "reject" }, "c.json": { verdict: "accept" } },
      { "a.json": '{"a": 1}', "b.json": "{}", "c.json": "not read" },
    );
    const run = cli(schemaPath, folder);
    assert.equal(run.status, 0);
    assert.equal(run.stdout, "1 accept, 1 reject, 0 wrong\n");
  });

  test("a wrong verdict is listed and exits 1", () => {
    const { schemaPath, folder } = manifest(
      { "a.json": { schema: "reject" }, "b.json": { schema: "accept" } },
      { "a.json": '{"a": 1}', "b.json": "{}" },
    );
    const run = cli(schemaPath, folder);
    assert.equal(run.status, 1);
    assert.match(run.stdout, /^FAIL a\.json: expected reject, accepted by the schema$/m);
    assert.match(run.stdout, /^FAIL b\.json: expected accept, refused by the schema/m);
  });

  test("a listed file that is missing is an error", () => {
    const { schemaPath, folder } = manifest({ "gone.json": { schema: "accept" } }, {});
    const run = cli(schemaPath, folder);
    assert.equal(run.status, 2);
    assert.match(run.stderr, /cannot read/);
  });
});
