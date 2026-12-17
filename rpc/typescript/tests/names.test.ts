// A name is what its directory lists. On a file system that looks names up
// ignoring case or Unicode normalization, a path can open a file the
// directory stores under another name; the wagon list matches names byte for
// byte and would not find it. These cases run generate in this process over
// such a file system (folding.ts), and over the real one for the controls.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import type { FileSystem } from "../src/cli/files.ts";
import { generate } from "../src/cli/generate.ts";
import { readMarker } from "../src/generate/marker.ts";
import { folding } from "./folding.ts";
import { PACKAGE, project, REPOSITORY, snapshot } from "./support.ts";

const CONSUMERS = join(REPOSITORY, "conformance", "consumers", "typescript");
const BILLING = join(CONSUMERS, "billing.interface.json");
const AUDIT = join(CONSUMERS, "audit.interface.json");
const FORMS = [
  { form: "ts", module: ".caravan.ts" },
  { form: "js", module: ".caravan.js" },
  { form: "mjs", module: ".caravan.mjs" },
] as const;
type Form = (typeof FORMS)[number]["form"];
const CHECKS = [false, true] as const;

const projects: string[] = [];
after(() => {
  for (const dir of projects) rmSync(dir, { recursive: true, force: true });
});
function fresh(description = "billing.interface.json"): string {
  const dir = project();
  projects.push(dir);
  copyFileSync(BILLING, join(dir, description));
  return dir;
}

/** Runs generate in `dir`, in this process, and asserts its status; a refusal or a check changes nothing. */
function run(dir: string, paths: readonly string[], form: Form, check: boolean, status: number, fs: FileSystem | "real" = folding()): string {
  const before = snapshot(dir);
  const said: string[] = [];
  const cwd = process.cwd();
  process.chdir(dir);
  let got: number;
  try {
    got = fs === "real" ? generate(paths, { form, caller: false, check }, (line) => said.push(line)) : generate(paths, { form, caller: false, check }, (line) => said.push(line), fs);
  } finally {
    process.chdir(cwd);
  }
  const text = said.join("\n");
  assert.equal(got, status, `${paths.join(" ")} --${form}${check ? " --check" : ""}: ${text}`);
  if (got !== 0 || check) assert.deepEqual(snapshot(dir), before, `${paths.join(" ")} changed a file`);
  return text;
}

describe("a description is named as its directory stores it", () => {
  test("one misspelled name: refused, naming the stored one, with or without the module there", () => {
    for (const { form } of FORMS) {
      for (const present of [false, true]) {
        const dir = fresh();
        if (present) run(dir, ["billing.interface.json"], form, false, 0);
        for (const check of CHECKS) {
          const said = run(dir, ["BILLING.interface.json"], form, check, 1);
          assert.match(said, /^BILLING\.interface\.json: the directory stores this file under another name, billing\.interface\.json; name it so$/m);
        }
      }
    }
  });

  test("both spellings together: refused, outputs absent and present", () => {
    for (const { form } of FORMS) {
      for (const present of [false, true]) {
        const dir = fresh();
        if (present) run(dir, ["billing.interface.json"], form, false, 0);
        for (const check of CHECKS) run(dir, ["billing.interface.json", "BILLING.interface.json"], form, check, 1);
        run(dir, ["billing.interface.json"], form, true, present ? 0 : 1);
      }
    }
  });

  test("the composed and decomposed spellings of an accented name", () => {
    const composed = "caf\u00e9.interface.json";
    const decomposed = "cafe\u0301.interface.json";
    for (const { form } of FORMS) {
      const dir = fresh(composed);
      for (const check of CHECKS) assert.match(run(dir, [decomposed], form, check, 1), /stores this file under another name/);
      // On a file system that keeps them apart, the other spelling is no file.
      run(dir, [decomposed], form, false, 2, "real");
      run(dir, [composed], form, false, 0);
      run(dir, [composed], form, true, 0);
    }
  });

  test("a directory spelled two ways is one directory: one description, done once, on the first run and the second", () => {
    for (const { form, module } of FORMS) {
      const dir = fresh();
      mkdirSync(join(dir, "api"));
      renameSync(join(dir, "billing.interface.json"), join(dir, "api", "billing.interface.json"));
      for (let pass = 0; pass < 2; pass++) {
        run(dir, ["api/billing.interface.json", "API/billing.interface.json"], form, false, 0);
        run(dir, ["API/billing.interface.json", "api/billing.interface.json"], form, true, 0);
      }
      assert.equal(readMarker(readFileSync(join(dir, "api", `billing${module}`)))?.description, "billing.interface.json");
      assert.deepEqual(readdirSync(dir).sort(), ["api", "node_modules", "package.json"]);
    }
  });

  test("on a file system that keeps case, two names that differ only in case are two descriptions", () => {
    for (const { form, module } of FORMS) {
      const dir = fresh();
      copyFileSync(AUDIT, join(dir, "BILLING.interface.json"));
      run(dir, ["billing.interface.json", "BILLING.interface.json"], form, false, 0, "real");
      run(dir, ["billing.interface.json", "BILLING.interface.json"], form, true, 0, "real");
      assert.equal(readMarker(readFileSync(join(dir, `billing${module}`)))?.name, "Billing");
      assert.equal(readMarker(readFileSync(join(dir, `BILLING${module}`)))?.name, "Audit");
    }
  });
});

describe("a file beside it is what its directory lists", () => {
  test("the exact bytes of the module under another spelling are refused, and so is a check", () => {
    for (const { form, module } of FORMS) {
      const dir = fresh();
      run(dir, ["billing.interface.json"], form, false, 0);
      const upper = module.replace(/\.(m?[jt]s)$/, (_, ext: string) => `.${ext.toUpperCase()}`);
      renameSync(join(dir, `billing${module}`), join(dir, `billing${upper}`));
      for (const check of CHECKS) {
        const said = run(dir, ["billing.interface.json"], form, check, 1);
        assert.match(said, new RegExp(`^billing\\${module}: the directory stores this file under another name, billing\\${upper}; the wagon list matches names byte for byte$`, "m"));
      }
    }
  });

  test("a directory: its own state, in the way only where the file would be", () => {
    for (const [at, form, status] of [
      ["billing.caravan.mts", "js", 0],
      ["billing.caravan.mts", "ts", 0],
      ["billing.caravan.mts", "mjs", 1],
      ["billing.caravan.js", "js", 1],
      ["billing.caravan.d.ts", "js", 1],
      ["billing.caravan.d.ts", "ts", 0],
    ] as const) {
      const dir = fresh();
      mkdirSync(join(dir, at));
      for (const check of CHECKS) {
        // A check of a form that would write passes only once the module is there.
        if (check && status === 0) run(dir, ["billing.interface.json"], form, false, 0);
        const said = run(dir, ["billing.interface.json"], form, check, status);
        if (status === 1) assert.match(said, new RegExp(`^${at.replaceAll(".", "\\.")}: a directory is there$`, "m"));
      }
    }
  });

  test("an unreadable file stops only the forms it is in the way of, with status 2", () => {
    for (const [at, form, status] of [
      ["billing.caravan.mts", "ts", 0],
      ["billing.caravan.d.mts", "js", 0],
      ["billing.caravan.mts", "mjs", 2],
      ["billing.caravan.ts", "ts", 2],
      ["billing.caravan.ts", "js", 2],
    ] as const) {
      const dir = fresh();
      writeFileSync(join(dir, at), "export {};\n");
      const fs = folding(new Set([at]));
      for (const check of CHECKS) {
        if (check && status === 0) run(dir, ["billing.interface.json"], form, false, 0, fs);
        const said = run(dir, ["billing.interface.json"], form, check, status, fs);
        if (status === 2) assert.match(said, new RegExp(`cannot read ${at.replaceAll(".", "\\.")}: EACCES`));
      }
    }
  });
});

test("a named pipe, as the description and beside it, is never opened", () => {
  const cli = join(PACKAGE, "dist", "cli", "main.js");
  const generateIn = (dir: string, args: readonly string[]) => spawnSync(process.execPath, [cli, "generate", ...args], { cwd: dir, timeout: 10_000 });
  const dir = fresh();
  assert.equal(spawnSync("mkfifo", [join(dir, "pipe.interface.json")]).status, 0);
  const description = generateIn(dir, ["pipe.interface.json"]);
  assert.equal(description.status, 1, `${description.signal ?? ""} ${description.stderr}`);
  assert.match(description.stderr.toString(), /pipe\.interface\.json: not a regular file/);
  assert.equal(spawnSync("mkfifo", [join(dir, "billing.caravan.tsx")]).status, 0);
  for (const [args, status] of [
    [["--mjs", "billing.interface.json"], 0],
    [["billing.interface.json"], 1],
    [["--js", "billing.interface.json"], 1],
  ] as const) {
    const result = generateIn(dir, args);
    assert.equal(result.status, status, `${args.join(" ")}: ${result.signal ?? ""} ${result.stderr}`);
    if (status === 1) assert.match(result.stderr.toString(), /billing\.caravan\.tsx: something other than a file, a directory or a link is there/);
  }
});
