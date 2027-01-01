// Pins what command.ts finds wrong, on a small set of fixtures of its own and a stand-in for the command.
// Run with `node --test command.test.ts`.

import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { after, describe, test } from "node:test";
import assert from "node:assert/strict";
import { judge, UsageError } from "./command.ts";

const roots: string[] = [];
after(() => {
  for (const root of roots) rmSync(root, { recursive: true, force: true });
});

interface Finding {
  readonly code: string;
  readonly pointer: string;
  readonly severity: string;
}

const warning: Finding = { code: "area.warns", pointer: "/resources/db", severity: "warning" };
const error: Finding = { code: "area.fails", pointer: "/entries/api", severity: "error" };
const later: Finding = { code: "area.fails", pointer: "/entries/web", severity: "error" };
const refusal: Finding = { code: "target.refuses", pointer: "/targets/cloud", severity: "error" };

const CLEAN = "schema/accept/clean.json";
const NO_TREE = "schema/accept/no-tree.json";
const WARNED = "valid/accept/warned/warned.json";
const RULES = "valid/accept/rules/rules.json";
const REFUSED = "valid/accept/refused/refused.json";
const MIXED = "valid/accept/mixed/mixed.json";
const REJECT = "schema/reject/wrong.json";
const VERSION = "schema/reject/caravan-number.json";

// A stand-in for the command. It prints what the folder `answers` holds for the name that the definition it finds
// states, exits as it says there, and leaves a list of the files and folders it found.
const STAND_IN = `#!/bin/sh
set -eu
test "$*" = "validate --json --config caravan.yaml"
name="$(sed -n 's/.*"name": *"\\([^"]*\\)".*/\\1/p' caravan.yaml)"
find . -mindepth 1 | LC_ALL=C sort > "ANSWERS/$name.found"
cat "ANSWERS/$name.out"
if [ -f "ANSWERS/$name.err" ]; then cat "ANSWERS/$name.err" >&2; fi
exit "$(cat "ANSWERS/$name.status")"
`;

function context(rules: readonly Finding[], refusals: readonly Finding[] = [], compose: string | null = "services.yaml", source: string | null = "tree"): object {
  const withTarget = (list: readonly Finding[]): object[] => list.map((one) => ({ ...one, target: null }));
  return {
    compose,
    source,
    reads: [],
    rules: withTarget(rules),
    rules_without_source: null,
    refusals: withTarget(refusals),
    refusals_without_source: null,
  };
}

// Corpus is a folder with one fixture for each outcome, all of them judged rightly until a test changes something.
class Corpus {
  readonly root = mkdtempSync(join(tmpdir(), "command-"));
  readonly caravan = join(this.root, "caravan");
  readonly testdata = join(this.root, "testdata");
  readonly rejected = join(this.root, "reject.golden.json");
  readonly files: Record<string, { shows: string; sha256: string }> = {};

  constructor() {
    roots.push(this.root);
    this.write("caravan", STAND_IN.replaceAll("ANSWERS", join(this.root, "answers")));
    chmodSync(this.caravan, 0o755);
    this.write("testdata/compose/services.yaml", "services: {}\n");
    this.write("testdata/source/tree/api/go.mod", "module api\n");
    this.write("testdata/expectations/README.md", "# Expectations\n");

    this.accepted(CLEAN, {}, [context([])]);
    this.accepted(NO_TREE, { compose: "deploy/dev.yaml", entries: { api: { path: "services/api" }, web: {} } }, [context([], [], "services.yaml", null)]);
    this.accepted(WARNED, {}, [context([warning])], [warning]);
    this.accepted(RULES, {}, [context([error, later]), context([error, later], [], null)], [error, later]);
    this.accepted(REFUSED, {}, [context([warning], [refusal])], [refusal, warning]);
    this.accepted(MIXED, {}, [context([error], [refusal])], [refusal, error]);
    this.fixture(REJECT, {});
    this.answers("wrong", [error]);
    this.fixture(VERSION, {});
    this.answers("caravan-number", [{ code: "definition.version-not-string", pointer: "/caravan", severity: "error" }]);
    this.write("reject.golden.json", JSON.stringify({ "wrong.json": [{ ...error, message: "m" }], "caravan-number.json": [error] }));
    this.list();
  }

  write(path: string, content: string): void {
    mkdirSync(dirname(join(this.root, path)), { recursive: true });
    writeFileSync(join(this.root, path), content);
  }

  // Writes a fixture, whose name the stand-in knows it by, and lists it.
  fixture(path: string, members: object): void {
    const content = JSON.stringify({ name: path.replace(/.*\/|\.json$/g, ""), ...members });
    this.write(`testdata/definition/${path}`, content);
    this.files[path] = { shows: "s", sha256: createHash("sha256").update(content).digest("hex") };
  }

  accepted(path: string, members: object, contexts: readonly object[], prints: readonly Finding[] = []): void {
    this.fixture(path, members);
    this.expects(path, contexts);
    this.answers(path.replace(/.*\/|\.json$/g, ""), prints);
  }

  expects(path: string, contexts: readonly object[]): void {
    this.write(`testdata/expectations/${path}`, JSON.stringify({ contexts }));
  }

  answers(name: string, prints: readonly Finding[], status = prints.some((one) => one.severity === "error") ? 1 : 0): void {
    this.write(`answers/${name}.out`, `${JSON.stringify({ diagnostics: prints.map((one) => ({ ...one, message: "m", line: 1 })) })}\n`);
    this.write(`answers/${name}.status`, String(status));
  }

  list(): void {
    this.write("testdata/definition/coverage.json", JSON.stringify({ rows: [], files: this.files }));
  }

  move(folder: string, from: string, to: string): void {
    mkdirSync(dirname(join(this.testdata, folder, to)), { recursive: true });
    renameSync(join(this.testdata, folder, from), join(this.testdata, folder, to));
  }

  remove(path: string): void {
    rmSync(join(this.testdata, path));
  }

  found(name: string): string[] {
    return readFileSync(join(this.root, "answers", `${name}.found`), "utf8").trimEnd().split("\n");
  }

  // The lines of what is wrong.
  async wrong(): Promise<readonly string[]> {
    return (await judge(this.caravan, this.testdata, this.rejected)).wrong;
  }
}

describe("a set of fixtures that is judged as written down", () => {
  test("is counted, by fixtures and by contexts", async () => {
    const corpus = new Corpus();
    assert.deepEqual(await judge(corpus.caravan, corpus.testdata, corpus.rejected), { fixtures: 8, projects: 9, wrong: [] });
  });

  test("gives one line and exit 0 at the command line, and a wrong one a line of its own and exit 1", () => {
    const corpus = new Corpus();
    const run = (): { status: number | null; stdout: string } =>
      spawnSync(process.execPath, ["command.ts", corpus.caravan, corpus.testdata, corpus.rejected], { cwd: import.meta.dirname, encoding: "utf8" });
    const sound = run();
    assert.equal(sound.stdout, "8 fixtures, 9 projects, 0 wrong\n");
    assert.equal(sound.status, 0);
    corpus.answers("clean", [], 1);
    const wrong = run();
    assert.equal(wrong.stdout, `FAIL ${CLEAN} context 0: expected the exit status 0; got 1\n8 fixtures, 9 projects, 1 wrong\n`);
    assert.equal(wrong.status, 1);
  });

  test("is written out as projects", async () => {
    const corpus = new Corpus();
    await corpus.wrong();
    assert.deepEqual(corpus.found("clean"), ["./api", "./api/go.mod", "./caravan.yaml", "./compose.yaml"]);
    // No tree: each path that the definition states is there, and the compose file is where it says.
    assert.deepEqual(corpus.found("no-tree"), ["./caravan.yaml", "./deploy", "./deploy/dev.yaml", "./services", "./services/api"]);
    assert.deepEqual(corpus.found("wrong"), ["./caravan.yaml"]);
  });
});

describe("the files", () => {
  // The projects that have the source tree, in the order in which they are told.
  const ON_THE_TREE = [`${CLEAN} context 0`, `${MIXED} context 0`, `${REFUSED} context 0`, `${RULES} context 0`, `${RULES} context 1`, `${WARNED} context 0`];
  const cases: readonly [string, (corpus: Corpus) => void, readonly (string | RegExp)[]][] = [
    ["a fixture that is not listed", (c) => (delete c.files[CLEAN], c.list()), [`${CLEAN}: coverage.json does not list it`]],
    [
      "a fixture that is listed and missing",
      (c) => (c.remove(`definition/${CLEAN}`), c.remove(`expectations/${CLEAN}`)),
      [`${CLEAN}: coverage.json lists it and there is no such file`],
    ],
    [
      "a fixture taken out with its entry, whose expectation stays",
      (c) => (c.remove(`definition/${CLEAN}`), delete c.files[CLEAN], c.list()),
      [`${CLEAN}: an expectation without a fixture`],
    ],
    [
      "a rejected fixture taken out with its entry, whose finding stays",
      (c) => (c.remove(`definition/${REJECT}`), delete c.files[REJECT], c.list()),
      [`${REJECT}: a finding is written down and there is no fixture`],
    ],
    [
      "two fixtures exchanged",
      (c) => (c.move("definition", CLEAN, "aside"), c.move("definition", NO_TREE, CLEAN), c.move("definition", "aside", NO_TREE)),
      [`${CLEAN}: its SHA-256 is not the one in coverage.json`, `${NO_TREE}: its SHA-256 is not the one in coverage.json`],
    ],
    ["an accepted fixture without an expectation", (c) => c.remove(`expectations/${CLEAN}`), [`${CLEAN}: it takes one expectation of the same path, and has none`]],
    [
      "an accepted fixture with two expectations",
      (c) => c.write(`testdata/expectations/schema/accept/Clean.old.json`, "{}"),
      [`${CLEAN}: it takes one expectation of the same path, and has schema/accept/Clean.old.json, ${CLEAN}`],
    ],
    ["an expectation of a rejected fixture", (c) => c.expects(REJECT, [context([])]), [`${REJECT}: an expectation without a fixture`]],
    ["a rejected fixture with no finding", (c) => c.write("reject.golden.json", "{}"), [`${REJECT}: 0 findings are written down for it, not one`]],
    ["an expectation with a member too many", (c) => c.expects(CLEAN, [{ ...context([]), more: 1 }]), [`${CLEAN}: a context has the members compose, more, reads, refusals, refusals_without_source, rules, rules_without_source, source`]],
    ["an expectation with no context", (c) => c.expects(CLEAN, []), [`${CLEAN}: the expectation has no context`]],
    // What the command would read must not be something else than what was counted and named.
    [
      "a source tree with a definition of its own",
      (c) => c.write("testdata/source/tree/caravan.yaml", "{}"),
      ON_THE_TREE.map((label) => new RegExp(`^${label}: the fixture cannot be written beside the source tree tree: EEXIST`)),
    ],
    [
      "a source tree with a file where the definition has its compose file",
      (c) => (c.fixture(CLEAN, { compose: "api/go.mod" }), c.list()),
      [`${CLEAN} context 0: the project has a api/go.mod already, which the command would read as its compose file`],
    ],
    [
      "a compose file that is stated to be the definition",
      (c) => (c.fixture(CLEAN, { compose: "caravan.yaml" }), c.list()),
      [`${CLEAN} context 0: the project has a caravan.yaml already, which the command would read as its compose file`],
    ],
    [
      "a compose file in a context that has none",
      (c) => (c.write("testdata/source/tree/compose.yml", "services: {}\n"), c.expects(CLEAN, [context([], [], null)]), c.expects(WARNED, [context([warning], [], null, null)])),
      ON_THE_TREE.filter((label) => !label.startsWith(WARNED)).map((label) => `${label}: the project has a compose.yml already, which the command would read as its compose file`),
    ],
    [
      "an entry whose path is the definition",
      (c) => (c.fixture(NO_TREE, { compose: "deploy/dev.yaml", entries: { api: { path: "caravan.yaml" } } }), c.list()),
      [new RegExp(`^${NO_TREE} context 0: a folder of the project cannot be made: EEXIST`)],
    ],
    [
      "an expectation with two members written as one",
      (c) => c.expects(CLEAN, [{ "compose,reads": null, refusals: [], refusals_without_source: null, rules: [], rules_without_source: null, source: null }]),
      [`${CLEAN}: a context has the members compose,reads, refusals, refusals_without_source, rules, rules_without_source, source`],
    ],
    ["a path that leaves the project", (c) => (c.fixture(CLEAN, { compose: "../compose.yaml" }), c.list()), [`${CLEAN} context 0: the path ../compose.yaml leaves the project`]],
  ];
  for (const [name, change, want] of cases) {
    test(name, async () => {
      const corpus = new Corpus();
      change(corpus);
      const wrong = await corpus.wrong();
      assert.equal(wrong.length, want.length, wrong.join("\n"));
      want.forEach((line, i) => (typeof line === "string" ? assert.equal(wrong[i], line) : assert.match(wrong[i] ?? "", line)));
    });
  }

  for (const place of ["infra/docker-compose.yaml", "infra/docker-compose.yml", "docker-compose.yaml", "docker-compose.yml", "compose.yaml", "compose.yml"]) {
    test(`a source tree with ${place}, which the command reads when none is stated`, async () => {
      const corpus = new Corpus();
      corpus.write(`testdata/source/tree/${place}`, "services: {}\n");
      assert.deepEqual(
        await corpus.wrong(),
        ON_THE_TREE.map((label) => `${label}: the project has a ${place} already, which the command would read as its compose file`),
      );
    });
  }

  for (const place of ["infra/compose.yaml", "infra/compose.yml"]) {
    test(`a source tree with ${place}, which the command reads only when it is stated`, async () => {
      const corpus = new Corpus();
      corpus.write(`testdata/source/tree/${place}`, "services: {}\n");
      assert.deepEqual(await corpus.wrong(), []);
      assert.ok(corpus.found("clean").includes(`./${place}`));
      corpus.fixture(CLEAN, { compose: place });
      corpus.list();
      assert.deepEqual(await corpus.wrong(), [`${CLEAN} context 0: the project has a ${place} already, which the command would read as its compose file`]);
    });
  }

  test("a fixture moved to the folder of another outcome with its entry and its expectation", async () => {
    const corpus = new Corpus();
    const to = "valid/accept/refused/rules.json";
    corpus.move("definition", RULES, to);
    corpus.move("expectations", RULES, to);
    const entry = corpus.files[RULES];
    assert.ok(entry);
    delete corpus.files[RULES];
    corpus.files[to] = entry;
    corpus.list();
    const told = 'the folder valid/accept/refused takes a refusal and no error of the rules; got error area.fails at "/entries/api", error area.fails at "/entries/web"';
    assert.deepEqual(await corpus.wrong(), [`${to} context 0: ${told}`, `${to} context 1: ${told}`]);
  });
});

describe("what the command prints", () => {
  const rules = `${RULES} context 0: `;
  const cases: readonly [string, string, readonly Finding[], RegExp][] = [
    ["a diagnostic too many", "clean", [warning], /^schema\/accept\/clean\.json context 0: rules: expected none; got warning area\.warns at "\/resources\/db"$/],
    ["a diagnostic too few", "rules", [error], /^valid\/accept\/rules\/rules\.json context 0: rules: expected .*\/entries\/web"; got error area\.fails at "\/entries\/api"$/],
    ["the same diagnostics in another order", "rules", [later, error], /rules: expected .*api".*web"; got .*web".*api"$/],
    ["another code", "warned", [{ ...warning, code: "area.other" }], /rules: expected .*; got warning area\.other at/],
    ["another pointer", "warned", [{ ...warning, pointer: "/resources" }], /rules: expected .*; got warning area\.warns at "\/resources"$/],
    ["another severity", "rules", [error, { ...later, severity: "warning" }], /rules: expected .*; got .*, warning area\.fails at "\/entries\/web"$/],
    ["a refusal too few", "mixed", [error], /refusals: expected error target\.refuses at "\/targets\/cloud"; got none$/],
  ];
  for (const [name, fixture, prints, want] of cases) {
    test(name, async () => {
      const corpus = new Corpus();
      corpus.answers(fixture, prints);
      const wrong = await corpus.wrong();
      assert.ok(wrong.length > 0);
      assert.match(wrong[0] ?? "", want);
    });
  }

  test("one diagnostic whose pointer reads like two", async () => {
    const corpus = new Corpus();
    corpus.answers("rules", [{ ...error, pointer: '/entries/api", error area.fails at "/entries/web' }]);
    const told = 'rules: expected error area.fails at "/entries/api", error area.fails at "/entries/web"; got error area.fails at "/entries/api\\", error area.fails at \\"/entries/web"';
    assert.deepEqual(await corpus.wrong(), [`${RULES} context 0: ${told}`, `${RULES} context 1: ${told}`]);
  });

  test("no pointer, for a diagnostic about the whole definition", async () => {
    const corpus = new Corpus();
    const whole = { code: "area.warns", severity: "warning" };
    corpus.accepted(WARNED, {}, [context([{ ...whole, pointer: "" }])]);
    corpus.write("answers/warned.out", JSON.stringify({ diagnostics: [whole] }));
    corpus.list();
    assert.deepEqual(await corpus.wrong(), []);
  });

  test("an exit status that does not fit", async () => {
    const corpus = new Corpus();
    corpus.answers("rules", [error, later], 0);
    assert.deepEqual((await corpus.wrong())[0], `${rules}expected the exit status 1; got 0`);
  });

  test("another finding for the version than the one written down by name", async () => {
    const corpus = new Corpus();
    corpus.answers("caravan-number", [error]);
    assert.deepEqual(await corpus.wrong(), [
      `${VERSION}: rules: expected error definition.version-not-string at "/caravan"; got error area.fails at "/entries/api"`,
    ]);
  });

  test("text that is not the list", async () => {
    for (const [out, want] of [
      ["", /did not print JSON/],
      ["{}", /what the command printed has the members $/],
      ['{"diagnostics": null}', /diagnostics is not a list/],
      ['{"diagnostics": [{"code": "a.b", "pointer": ""}]}', /the severity of a diagnostic is not text/],
    ] as const) {
      const corpus = new Corpus();
      corpus.write("answers/clean.out", out);
      const wrong = await corpus.wrong();
      assert.equal(wrong.length, 1);
      assert.match(wrong[0] ?? "", want);
    }
  });

  test("something on standard error", async () => {
    const corpus = new Corpus();
    corpus.write("answers/clean.err", "careful\n");
    assert.deepEqual(await corpus.wrong(), [`${CLEAN} context 0: the command wrote to standard error: careful`]);
  });
});

describe("a mixed fixture whose error of the rules only a run without a source tree has", () => {
  const path = "valid/accept/mixed/caller-language-from-source.json";
  test("takes its refusals alone, and nothing else", async () => {
    const corpus = new Corpus();
    corpus.accepted(path, {}, [context([], [refusal])], [refusal]);
    corpus.list();
    assert.deepEqual(await corpus.wrong(), []);
    corpus.accepted(path, {}, [context([error], [refusal])], [refusal, error]);
    assert.equal((await corpus.wrong()).length, 1);
  });
});

// An outcome that the expectation has too, so that the folder alone contradicts it.
describe("each folder limits the outcome of its fixtures", () => {
  const cases: readonly [string, readonly Finding[]][] = [
    [CLEAN, [warning]],
    [WARNED, []],
    [WARNED, [error]],
    [RULES, [warning]],
    [RULES, [error, refusal]],
    [REFUSED, [warning]],
    [REFUSED, [error, refusal]],
    [MIXED, [error]],
    [MIXED, [refusal]],
  ];
  for (const [path, prints] of cases) {
    test(`${path} with ${prints.map((one) => one.code).join(" and ") || "nothing"}`, async () => {
      const corpus = new Corpus();
      const of = (refusals: boolean): Finding[] => prints.filter((one) => one.code.startsWith("target.") === refusals);
      corpus.accepted(path, {}, [context(of(false), of(true))], prints);
      corpus.list();
      const wrong = await corpus.wrong();
      assert.equal(wrong.length, 1);
      assert.ok(wrong[0]?.startsWith(`${path} context 0: the folder `), wrong[0]);
    });
  }
});

describe("a check that cannot run", () => {
  test("has no command, no listing or no findings to read", async () => {
    const corpus = new Corpus();
    const { caravan, testdata, rejected, root } = corpus;
    await assert.rejects(judge(join(root, "nowhere"), testdata, rejected), UsageError);
    await assert.rejects(judge(root, testdata, rejected), UsageError);
    await assert.rejects(judge(rejected, testdata, rejected), UsageError);
    await assert.rejects(judge(caravan, root, rejected), UsageError);
    await assert.rejects(judge(caravan, testdata, caravan), UsageError);
  });

  test("exits 2", () => {
    for (const args of [[], ["caravan", "testdata"], ["nowhere", "nowhere", "nowhere"]]) {
      const { status, stdout } = spawnSync(process.execPath, ["command.ts", ...args], { cwd: import.meta.dirname, encoding: "utf8" });
      assert.equal(status, 2);
      assert.equal(stdout, "");
    }
  });
});
