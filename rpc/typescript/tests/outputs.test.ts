// What generate decides about the files it finds and where it writes: the
// role of a module there, the paths it writes to, the run as a whole, and
// the forms. Each case runs the built command and compares the SHA-256 of
// every file before and after.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, linkSync, mkdirSync, readdirSync, readFileSync, rmSync, symlinkSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import { IoError, replaceAll } from "../src/cli/files.ts";
import { write } from "../src/description/writer.ts";
import type { Description } from "../src/description/model.ts";
import { readMarker } from "../src/generate/marker.ts";
import { cli, PACKAGE, project, REPOSITORY, snapshot, strictConfig, tsc } from "./support.ts";

const CONSUMERS = join(REPOSITORY, "conformance", "consumers", "typescript");
const BILLING = join(CONSUMERS, "billing.interface.json");
const AUDIT = join(CONSUMERS, "audit.interface.json");

const FORMS = [
  { flags: [] as string[], module: ".caravan.ts", declarations: undefined },
  { flags: ["--js"], module: ".caravan.js", declarations: ".caravan.d.ts" },
  { flags: ["--mjs"], module: ".caravan.mjs", declarations: ".caravan.d.mts" },
] as const;

const projects: string[] = [];
after(() => {
  for (const dir of projects) rmSync(dir, { recursive: true, force: true });
});

function fresh(): string {
  const dir = project();
  projects.push(dir);
  return dir;
}

/** The SHA-256 of every file below `dir`, node_modules left out, by path. */
function hashes(dir: string): Map<string, string> {
  return new Map([...snapshot(dir)].map(([path, { bytes }]) => [path, createHash("sha256").update(Buffer.from(bytes, "base64")).digest("hex")]));
}

/** Runs the command; asserts its status, and that a run that did not succeed changed no file. */
function run(dir: string, args: readonly string[], status: number): string {
  const before = hashes(dir);
  const result = cli(dir, args);
  assert.equal(result.status, status, `${args.join(" ")}: ${result.stderr}`);
  if (status !== 0) assert.deepEqual(hashes(dir), before, `${args.join(" ")} changed a file`);
  return result.stderr;
}

const roleAt = (path: string): string | undefined => readMarker(readFileSync(path))?.role;

describe("a module's role is read from its marker, never from other text", () => {
  test("a description named like a call: a caller's module stays a caller's, a provider's a provider's", () => {
    for (const form of FORMS) {
      for (const [name, first, second] of [
        ["$.wagon(.interface.json", ["--caller"], []],
        ["$.caller(.interface.json", [], ["--caller"]],
      ] as const) {
        const dir = fresh();
        copyFileSync(BILLING, join(dir, name));
        run(dir, ["generate", ...form.flags, ...first, name], 0);
        const module = join(dir, name.replace(".interface.json", form.module));
        const role = first.length > 0 ? "caller" : "wagon";
        assert.equal(roleAt(module), role);
        const said = run(dir, ["generate", ...form.flags, ...second, name], 1);
        assert.match(said, role === "caller" ? /a caller's module is there\n/ : /a provider's module is there\n/);
        assert.match(said, role === "caller" ? /: to keep the module that is there, run `caravan-rpc generate .*--caller '/ : /: to keep the module that is there, run `caravan-rpc generate [^`]*'`/);
        assert.equal(roleAt(module), role);
        run(dir, ["generate", ...form.flags, ...first, "--check", name], 0);
      }
    }
  });

  test("a comment inside the marker's call does not change the role; one in the head that names the other does not either", () => {
    for (const form of FORMS) {
      const dir = fresh();
      copyFileSync(BILLING, join(dir, "billing.interface.json"));
      run(dir, ["generate", ...form.flags, "--caller", "billing.interface.json"], 0);
      const module = join(dir, `billing${form.module}`);
      writeFileSync(module, readFileSync(module, "utf8").replace("$.caller(", "$./* consumer */caller("));
      assert.equal(roleAt(module), "caller");
      assert.match(run(dir, ["generate", ...form.flags, "billing.interface.json"], 1), /a caller's module is there/);
      // As a caller's, it is the generator's: generating again restores it.
      run(dir, ["generate", ...form.flags, "--caller", "billing.interface.json"], 0);
      run(dir, ["generate", ...form.flags, "--caller", "--check", "billing.interface.json"], 0);

      // A provider's module with a comment that names a caller's call.
      unlinkSync(module);
      if (form.declarations !== undefined) unlinkSync(join(dir, `billing${form.declarations}`));
      run(dir, ["generate", ...form.flags, "billing.interface.json"], 0);
      const lines = readFileSync(module, "utf8").split("\n");
      lines.splice(1, 0, "// a caller's module would say $.caller(\"ts\"");
      writeFileSync(module, lines.join("\n"));
      assert.equal(roleAt(module), "wagon");
      assert.match(run(dir, ["generate", ...form.flags, "--caller", "billing.interface.json"], 1), /a provider's module is there/);
      run(dir, ["generate", ...form.flags, "billing.interface.json"], 0);
      run(dir, ["generate", ...form.flags, "--check", "billing.interface.json"], 0);
    }
  });

  test("declarations: the first line says the role, and both files must pass", () => {
    for (const form of FORMS.slice(1)) {
      const dir = fresh();
      copyFileSync(BILLING, join(dir, "billing.interface.json"));
      run(dir, ["generate", ...form.flags, "--caller", "billing.interface.json"], 0);
      unlinkSync(join(dir, `billing${form.module}`));
      const said = run(dir, ["generate", ...form.flags, "billing.interface.json"], 1);
      assert.match(said, new RegExp(`billing\\${form.declarations}: declarations for a caller's module are there\n`));
      assert.match(said, new RegExp(`billing\\.interface\\.json: to keep the module that is there, run \`caravan-rpc generate ${form.flags[0]} --caller billing\\.interface\\.json\``));
      run(dir, ["generate", ...form.flags, "--caller", "billing.interface.json"], 0);
    }
  });

  test("a module whose first line and marker disagree, or whose marker cannot be read, is not replaced", () => {
    for (const form of FORMS) {
      const dir = fresh();
      copyFileSync(BILLING, join(dir, "billing.interface.json"));
      run(dir, ["generate", ...form.flags, "billing.interface.json"], 0);
      const module = join(dir, `billing${form.module}`);
      const text = readFileSync(module, "utf8");
      for (const variant of [
        text.replace("$.wagon(", "$.caller("),
        text.replace("$.wagon(", "$.wagon(`"),
        text.replace('"billing.interface.json"', '"other.interface.json"'),
        text.replace(/\$\.wagon\("(ts|js)"/, (_, f: string) => `$.wagon("${f === "ts" ? "js" : "ts"}"`),
      ]) {
        assert.notEqual(variant, text);
        writeFileSync(module, variant);
        for (const role of [[], ["--caller"]]) {
          assert.match(run(dir, ["generate", ...form.flags, ...role, "billing.interface.json"], 1), /its first line says caravan-rpc generate wrote it from billing\.interface\.json, but its marker cannot be read or does not agree/);
          assert.match(run(dir, ["generate", ...form.flags, ...role, "--check", "billing.interface.json"], 1), /but its marker cannot be read or does not agree/);
        }
      }
      // A file the generator did not write, and one written by an earlier first line.
      for (const variant of ["export const mine = 1;\n", text.replace(/^[^\n]*/, "// Generated by caravan-rpc from billing.interface.json.")]) {
        writeFileSync(module, variant);
        const said = run(dir, ["generate", ...form.flags, "billing.interface.json"], 1);
        assert.match(said, /: not written by caravan-rpc generate from billing\.interface\.json/);
        assert.match(said, new RegExp(`billing\\.interface\\.json: move away or delete billing\\${form.module}`));
      }
    }
  });
});

describe("outputs go beside the description, by the path as given", () => {
  // Generates, checks, generates again and checks again; returns the files there.
  function generateTwice(dir: string, flags: readonly string[], paths: readonly string[]): string[] {
    run(dir, ["generate", ...flags, ...paths], 0);
    run(dir, ["generate", ...flags, "--check", ...paths], 0);
    const once = hashes(dir);
    run(dir, ["generate", ...flags, ...paths], 0);
    run(dir, ["generate", ...flags, "--check", ...paths], 0);
    assert.deepEqual(hashes(dir), once);
    return [...once.keys()].sort();
  }
  const outputs = (stem: string, form: (typeof FORMS)[number]): string[] =>
    form.declarations === undefined ? [stem + form.module] : [stem + form.module, stem + form.declarations];

  test("a stem of `.`: dot/api/..interface.json gives dot/api/..caravan.ts", () => {
    for (const form of FORMS) {
      const dir = fresh();
      mkdirSync(join(dir, "dot", "api"), { recursive: true });
      copyFileSync(BILLING, join(dir, "dot", "api", "..interface.json"));
      const files = generateTwice(dir, form.flags, ["dot/api/..interface.json"]);
      assert.deepEqual(files, ["dot/api/..interface.json", ...outputs("dot/api/.", form), "package.json"].sort());
    }
  });

  test("sub.interface.json and sub/..interface.json are two descriptions with two modules", () => {
    for (const form of FORMS) {
      const dir = fresh();
      mkdirSync(join(dir, "sub"));
      copyFileSync(AUDIT, join(dir, "sub.interface.json"));
      copyFileSync(BILLING, join(dir, "sub", "..interface.json"));
      const files = generateTwice(dir, form.flags, ["sub.interface.json", "sub/..interface.json"]);
      assert.deepEqual(files, ["package.json", "sub.interface.json", "sub/..interface.json", ...outputs("sub", form), ...outputs("sub/.", form)].sort());
      assert.match(readFileSync(join(dir, `sub${form.module}`), "utf8"), /"Audit"/);
      assert.match(readFileSync(join(dir, "sub", `.${form.module}`), "utf8"), /"Billing"/);
    }
  });

  test("through a link and `..`: the file system follows them in order, as for the description", () => {
    for (const form of FORMS) {
      const dir = fresh();
      mkdirSync(join(dir, "real", "child"), { recursive: true });
      mkdirSync(join(dir, "through"));
      symlinkSync("../real/child", join(dir, "through", "link"));
      copyFileSync(BILLING, join(dir, "real", "billing.interface.json"));
      const files = generateTwice(dir, form.flags, ["through/link/../billing.interface.json"]);
      assert.deepEqual(files, ["package.json", "real/billing.interface.json", "through/link", ...outputs("real/billing", form)].sort());
    }
  });

  test("one description named twice is generated once; two that would write one file are refused", () => {
    const dir = fresh();
    mkdirSync(join(dir, "b"));
    symlinkSync(".", join(dir, "same"));
    copyFileSync(BILLING, join(dir, "a.interface.json"));
    copyFileSync(AUDIT, join(dir, "b", "a.interface.json"));
    run(dir, ["generate", "a.interface.json", "./a.interface.json", "same/a.interface.json", "b/../a.interface.json"], 0);
    run(dir, ["generate", "--check", "a.interface.json", "same/a.interface.json"], 0);
    // b/a.caravan.ts is a hard link to a.caravan.ts: both descriptions would write that file.
    linkSync(join(dir, "a.caravan.ts"), join(dir, "b", "a.caravan.ts"));
    assert.match(run(dir, ["generate", "a.interface.json", "b/a.interface.json"], 1), /b\/a\.caravan\.ts: both a\.interface\.json and b\/a\.interface\.json would be written to this one file/);
  });
});

describe("a run writes every file or none", () => {
  test("a long name: the temporary files' names are short", () => {
    for (const form of FORMS) {
      const dir = fresh();
      const stem = "a".repeat(225);
      copyFileSync(BILLING, join(dir, `${stem}.interface.json`));
      const before = hashes(dir);
      run(dir, ["generate", ...form.flags, `${stem}.interface.json`], 0);
      assert.deepEqual([...hashes(dir).keys()].sort(), [...before.keys(), ...outputs(stem, form)].sort());
    }
    function outputs(stem: string, form: (typeof FORMS)[number]): string[] {
      return form.declarations === undefined ? [stem + form.module] : [stem + form.module, stem + form.declarations];
    }
  });

  test("a failure while preparing the second file leaves every output as it was, and no temporary file", () => {
    const dir = fresh();
    copyFileSync(AUDIT, join(dir, "audit.interface.json"));
    // A description whose module is far larger than the file size limit below.
    const large: Description = {
      name: "Large",
      version: "1.0.0",
      methods: Array.from({ length: 10000 }, (_, i) => ({ name: `method_${i}`, params: [], errors: [] })),
      errors: new Map(),
      types: new Map(),
    };
    writeFileSync(join(dir, "large.interface.json"), write(large));
    for (const form of FORMS) {
      const paths = ["audit.interface.json", "large.interface.json"];
      run(dir, ["generate", ...form.flags, ...paths], 0);
      // Edited outputs: generate would rewrite every one.
      for (const stem of ["audit", "large"]) {
        for (const suffix of [form.module, form.declarations]) {
          if (suffix !== undefined) writeFileSync(join(dir, stem + suffix), readFileSync(join(dir, stem + suffix), "utf8") + "// edited\n");
        }
      }
      const before = hashes(dir);
      const cliPath = join(PACKAGE, "dist", "cli", "main.js");
      // 512 blocks of 512 bytes: the Audit files fit, the Large module does not.
      const result = spawnSync("sh", ["-c", 'ulimit -f 512 && exec "$0" "$@"', process.execPath, cliPath, "generate", ...form.flags, ...paths], { cwd: dir });
      assert.equal(result.status, 2, result.stderr.toString());
      assert.match(result.stderr.toString(), /cannot write large\.caravan\.(ts|js|mjs): EFBIG/);
      assert.deepEqual(hashes(dir), before);
      for (const stem of ["audit", "large"]) {
        for (const suffix of [form.module, form.declarations]) if (suffix !== undefined) unlinkSync(join(dir, stem + suffix));
      }
    }
  });
});

describe("forms", () => {
  test("--mjs writes .mjs and .d.mts: the bytes of --js but for the first line", () => {
    const dir = fresh();
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    for (const role of [[], ["--caller"]]) {
      run(dir, ["generate", "--js", ...role, "billing.interface.json"], 0);
      const js = [".caravan.js", ".caravan.d.ts"].map((s) => readFileSync(join(dir, `billing${s}`), "utf8"));
      for (const s of [".caravan.js", ".caravan.d.ts"]) unlinkSync(join(dir, `billing${s}`));
      run(dir, ["generate", "--mjs", ...role, "billing.interface.json"], 0);
      const mjs = [".caravan.mjs", ".caravan.d.mts"].map((s) => readFileSync(join(dir, `billing${s}`), "utf8"));
      for (const [i, text] of mjs.entries()) {
        const [first, ...rest] = text.split("\n");
        const [jsFirst, ...jsRest] = js[i]!.split("\n");
        assert.equal(first, jsFirst!.replace("--js", "--mjs"));
        assert.deepEqual(rest, jsRest);
      }
      assert.equal(readMarker(readFileSync(join(dir, "billing.caravan.mjs")))?.form, "js");
      for (const s of [".caravan.mjs", ".caravan.d.mts"]) unlinkSync(join(dir, `billing${s}`));
    }
    run(dir, ["generate", "--js", "--mjs", "billing.interface.json"], 2);
  });

  test("the first line states the command: flags in one order, the name as one shell word", () => {
    const dir = fresh();
    for (const [name, word] of [
      ["billing.interface.json", "billing.interface.json"],
      ["-x.interface.json", "./-x.interface.json"],
      ["it's a.interface.json", "'it'\\''s a.interface.json'"],
      ["$.wagon(.interface.json", "'$.wagon(.interface.json'"],
    ]) {
      copyFileSync(BILLING, join(dir, name!));
      const variants: [readonly string[], string][] = [
        [[], ""],
        [["--caller", "--mjs"], "--mjs --caller "],
        [["--caller", "--js"], "--js --caller "],
      ];
      for (const [flags, written] of variants) {
        run(dir, ["generate", ...flags, "--", name!], 0);
        const ext = flags.includes("--mjs") ? ".caravan.mjs" : flags.includes("--js") ? ".caravan.js" : ".caravan.ts";
        const path = join(dir, name!.replace(".interface.json", ext));
        assert.equal(readFileSync(path, "utf8").split("\n")[0], `// Generated by caravan-rpc. Do not edit; run: caravan-rpc generate ${written}${word}`);
        // The command the line states, run as a shell runs it, writes the same file.
        const before = readFileSync(path);
        unlinkSync(path);
        const line = before.toString("utf8").split("\n")[0]!.replace("// Generated by caravan-rpc. Do not edit; run: caravan-rpc ", "");
        const shell = spawnSync("sh", ["-c", `exec "$0" "$1" ${line}`, process.execPath, join(PACKAGE, "dist", "cli", "main.js")], { cwd: dir });
        assert.equal(shell.status, 0, shell.stderr.toString());
        assert.deepEqual(readFileSync(path), before);
        for (const s of [ext, ".caravan.d.ts", ".caravan.d.mts"]) rmSync(join(dir, name!.replace(".interface.json", s)), { force: true });
      }
    }
  });

  test("only one module of a description: .ts, .js or .mjs", () => {
    for (const [have, want] of [
      [FORMS[0], FORMS[1]],
      [FORMS[0], FORMS[2]],
      [FORMS[1], FORMS[0]],
      [FORMS[1], FORMS[2]],
      [FORMS[2], FORMS[0]],
      [FORMS[2], FORMS[1]],
    ] as const) {
      const dir = fresh();
      copyFileSync(BILLING, join(dir, "billing.interface.json"));
      run(dir, ["generate", ...have.flags, "--caller", "billing.interface.json"], 0);
      const language = have.module === ".caravan.ts" ? "TypeScript" : "JavaScript";
      const said = run(dir, ["generate", ...want.flags, "billing.interface.json"], 1);
      assert.match(said, new RegExp(`billing\\${have.module}: a caller's ${language} module of this description is there, and only one may be\n`));
      assert.match(said, new RegExp(`billing\\.interface\\.json: to keep the module that is there, run \`caravan-rpc generate ${[...have.flags, "--caller"].join(" ")} billing\\.interface\\.json\`; to replace it, move away or delete billing\\${have.module}\n$`));
    }
  });
});

/** A project with the Billing description and a tsconfig.json that compiles billing.caravan.ts in place. */
function compiledInPlace(options: Record<string, unknown>, type = "module"): string {
  const dir = fresh();
  writeFileSync(join(dir, "package.json"), `{ "type": "${type}" }\n`);
  copyFileSync(BILLING, join(dir, "billing.interface.json"));
  run(dir, ["generate", "billing.interface.json"], 0);
  strictConfig(dir, ["billing.caravan.ts"]);
  const config = JSON.parse(readFileSync(join(dir, "tsconfig.json"), "utf8")) as { compilerOptions: Record<string, unknown> };
  Object.assign(config.compilerOptions, { noEmit: false, allowImportingTsExtensions: false, verbatimModuleSyntax: false }, options);
  writeFileSync(join(dir, "tsconfig.json"), JSON.stringify(config));
  const compiled = tsc(dir);
  assert.equal(compiled.status, 0, compiled.stdout);
  return dir;
}

describe("compiler output beside the TypeScript module", () => {
  test("ES module output keeps the first line and the marker: passed over for the same role only", () => {
    // In place, with declarations: generate, build, generate, check, build again.
    const dir = compiledInPlace({ declaration: true });
    assert.equal(readMarker(readFileSync(join(dir, "billing.caravan.js")))?.form, "ts");
    const declarations = readFileSync(join(dir, "billing.caravan.d.ts"));
    run(dir, ["generate", "billing.interface.json"], 0);
    run(dir, ["generate", "--check", "billing.interface.json"], 0);
    const again = tsc(dir);
    assert.equal(again.status, 0, again.stdout);
    assert.deepEqual(readFileSync(join(dir, "billing.caravan.d.ts")), declarations);
    copyFileSync(join(dir, "billing.caravan.js"), join(dir, "billing.caravan.mjs"));
    run(dir, ["generate", "billing.interface.json"], 0);
    run(dir, ["generate", "--check", "billing.interface.json"], 0);
    // As a caller's, the provider's compiler output would still be what Node loads.
    const caller = run(dir, ["generate", "--caller", "billing.interface.json"], 1);
    assert.match(caller, /billing\.caravan\.js: compiled from a provider's TypeScript module of this description, not a caller's\n/);
    assert.match(caller, /billing\.caravan\.mjs: compiled from a provider's TypeScript module of this description, not a caller's\n/);
    assert.match(caller, /billing\.interface\.json: to keep the module that is there, run `caravan-rpc generate billing\.interface\.json`; to replace it, move away or delete billing\.caravan\.ts, billing\.caravan\.js, billing\.caravan\.mjs\n$/);
    // JavaScript is never written over compiler output.
    const js = run(dir, ["generate", "--js", "billing.interface.json"], 1);
    assert.match(js, /billing\.caravan\.ts: a provider's TypeScript module of this description is there, and only one may be\n/);
    assert.match(js, /billing\.caravan\.js: compiled from a provider's TypeScript module of this description\n/);
  });

  test("a left-over declaration file of --js beside a provider's .ts: kept by command when a caller's is asked for", () => {
    const dir = fresh();
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    run(dir, ["generate", "--js", "--caller", "billing.interface.json"], 0);
    rmSync(join(dir, "billing.caravan.js"));
    run(dir, ["generate", "billing.interface.json"], 0);
    const said = run(dir, ["generate", "--caller", "billing.interface.json"], 1);
    assert.equal(said, "billing.caravan.ts: a provider's module is there\nbilling.interface.json: to keep the module that is there, run `caravan-rpc generate billing.interface.json`; to replace it, move away or delete billing.caravan.ts\n");
  });

  test("output that lost the evidence is refused: CommonJS, removeComments", () => {
    for (const [options, type, file] of [
      [{}, "commonjs", "billing.caravan.js"],
      [{ removeComments: true }, "module", "billing.caravan.js"],
    ] as const) {
      const dir = compiledInPlace(options, type);
      for (const check of [[], ["--check"]]) {
        const said = run(dir, ["generate", ...check, "billing.interface.json"], 1);
        assert.match(said, new RegExp(`${file.replaceAll(".", "\\.")}: not written by caravan-rpc generate from billing\\.interface\\.json`), JSON.stringify(options));
        assert.match(said, new RegExp(`billing\\.interface\\.json: move away or delete ${file.replaceAll(".", "\\.")}`));
        if (file.endsWith(".js")) {
          assert.match(said, /it is not known to be compiled from this description's TypeScript module/);
          assert.match(said, /if a compiler wrote billing\.caravan\.js, delete it and build into another directory \(outDir\)\n$/);
        }
        assert.doesNotMatch(said, /run `/);
      }
    }
    // Built into another directory, nothing is left beside the module.
    const dir = compiledInPlace({ outDir: "out", declaration: true });
    run(dir, ["generate", "billing.interface.json"], 0);
    run(dir, ["generate", "--check", "billing.interface.json"], 0);
  });

  // The compiler decides which forms a .tsx, .mts or another form's declaration
  // file is in the way of: TypeScript resolves "./x.js" to x.tsx before x.d.ts
  // and compiles x.tsx to x.js, where x.ts compiles to as well; it resolves
  // "./x.mjs" to x.mts and compiles x.mts to x.mjs. Each form's import resolves
  // to its own files with the other forms' declarations beside them. A file in
  // the way of no form asked for may stay beside it, untouched.
  test(".tsx, .mts and declarations of another form: refused only for the forms whose import or output TypeScript gives them", () => {
    const cases = [
      { form: FORMS[0], other: ".caravan.tsx", takes: true },
      { form: FORMS[1], other: ".caravan.tsx", takes: true },
      { form: FORMS[2], other: ".caravan.tsx", takes: false },
      { form: FORMS[0], other: ".caravan.mts", takes: false },
      { form: FORMS[1], other: ".caravan.mts", takes: false },
      { form: FORMS[2], other: ".caravan.mts", takes: true },
      { form: FORMS[0], other: ".caravan.d.ts", takes: false },
      { form: FORMS[0], other: ".caravan.d.mts", takes: false },
      { form: FORMS[1], other: ".caravan.d.mts", takes: false },
      { form: FORMS[2], other: ".caravan.d.ts", takes: false },
    ] as const;
    for (const { form, other, takes } of cases) {
      const id = `${form.module} with ${other}`;
      const dir = fresh();
      copyFileSync(BILLING, join(dir, "billing.interface.json"));
      run(dir, ["generate", ...form.flags, "billing.interface.json"], 0);
      const beside = other.includes(".d.") ? "export declare const Billing: number;\n" : "export const Billing = 1;\n";
      writeFileSync(join(dir, `billing${other}`), beside);
      // What the compiler does: the import's type is the other file's number, or the files compile over each other.
      const specifier = form.module === ".caravan.mjs" ? "./billing.caravan.mjs" : "./billing.caravan.js";
      writeFileSync(join(dir, "app.ts"), `import { Billing } from "${specifier}";\nexport const n: number = Billing;\n`);
      const base = { module: "nodenext", target: "esnext", strict: true, types: [], lib: ["esnext"], jsx: "react-jsx" };
      writeFileSync(join(dir, "tsconfig.json"), JSON.stringify({ compilerOptions: { ...base, noEmit: true }, files: ["app.ts"] }));
      const resolved = tsc(dir).status === 0;
      writeFileSync(join(dir, "tsconfig.json"), JSON.stringify({ compilerOptions: { ...base, outDir: "out", declaration: true }, files: [form.module === ".caravan.ts" ? "billing.caravan.ts" : "app.ts", `billing${other}`] }));
      const emitted = tsc(dir);
      const overwritten = /error TS5056/.test(emitted.stdout);
      assert.equal(resolved || overwritten, takes, `${id}: resolved ${resolved}, TS5056 ${overwritten}: ${emitted.stdout}`);
      rmSync(join(dir, "app.ts"));
      rmSync(join(dir, "tsconfig.json"));
      rmSync(join(dir, "out"), { recursive: true, force: true });
      for (const check of [[], ["--check"]]) {
        const said = run(dir, ["generate", ...form.flags, ...check, "billing.interface.json"], takes ? 1 : 0);
        if (takes) assert.match(said, new RegExp(`billing\\${other}: TypeScript `), id);
      }
      assert.equal(readFileSync(join(dir, `billing${other}`), "utf8"), beside, id);
    }
  });
});

describe("the review's reproductions", () => {
  const OWN = 'export const Billing = "other application code";\n';

  test("a person's own .js or .mjs beside the module asked for: generation and check refused, nothing changed", () => {
    for (const [want, own] of [
      [FORMS[0], ".caravan.js"],
      [FORMS[0], ".caravan.mjs"],
      [FORMS[2], ".caravan.js"],
      [FORMS[1], ".caravan.mjs"],
    ] as const) {
      for (const before of ["nothing", "the module"]) {
        const dir = fresh();
        copyFileSync(BILLING, join(dir, "billing.interface.json"));
        if (before === "the module") run(dir, ["generate", ...want.flags, "billing.interface.json"], 0);
        writeFileSync(join(dir, `billing${own}`), OWN);
        for (const check of [[], ["--check"]]) {
          const said = run(dir, ["generate", ...want.flags, ...check, "billing.interface.json"], 1);
          assert.match(said, new RegExp(`billing\\${own}: not written by caravan-rpc generate from billing\\.interface\\.json; it is not known to be compiled`));
        }
        assert.equal(readFileSync(join(dir, `billing${own}`), "utf8"), OWN);
      }
    }
  });

  test("malformed evidence, and compiler output of another description, are refused", () => {
    const dir = fresh();
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    copyFileSync(BILLING, join(dir, "other.interface.json"));
    run(dir, ["generate", "billing.interface.json"], 0);
    run(dir, ["generate", "other.interface.json"], 0);
    const ts = readFileSync(join(dir, "billing.caravan.ts"), "utf8");
    for (const [what, text] of [
      ["the marker states the other role", ts.replace("$.wagon(", "$.caller(")],
      ["the marker states JavaScript", ts.replace('$.wagon("ts"', '$.wagon("js"')],
      ["no marker", ts.replace('import * as $ from "caravan-rpc/generated";', "")],
      ["the marker names another description", ts.replace('"billing.interface.json"', '"other.interface.json"')],
      ["another description's module", readFileSync(join(dir, "other.caravan.ts"), "utf8")],
    ]) {
      for (const suffix of [".caravan.js", ".caravan.mjs"]) {
        writeFileSync(join(dir, `billing${suffix}`), text!);
        for (const check of [[], ["--check"]]) {
          assert.match(run(dir, ["generate", ...check, "billing.interface.json"], 1), /it is not known to be compiled from this description's TypeScript module/, `${what} ${suffix}`);
        }
        rmSync(join(dir, `billing${suffix}`));
      }
    }
  });

  test("--check repairs: one command, which succeeds and keeps the role", () => {
    for (const form of FORMS.slice(1)) {
      const dir = fresh();
      copyFileSync(BILLING, join(dir, "billing.interface.json"));
      run(dir, ["generate", ...form.flags, "--caller", "billing.interface.json"], 0);
      rmSync(join(dir, `billing${form.declarations!}`));
      const said = run(dir, ["generate", ...form.flags, "--check", "billing.interface.json"], 1);
      const commands = said.match(/`caravan-rpc generate [^`]*`/g) ?? [];
      assert.deepEqual(commands, [`\`caravan-rpc generate ${form.flags[0]} --caller billing.interface.json\``], said);
      run(dir, commands[0]!.slice("`caravan-rpc ".length, -1).split(" "), 0);
      assert.equal(roleAt(join(dir, `billing${form.module}`)), "caller");
      run(dir, ["generate", ...form.flags, "--caller", "--check", "billing.interface.json"], 0);
    }
    // A current TypeScript provider, checked as JavaScript: the check of the module that is there.
    const dir = fresh();
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    run(dir, ["generate", "billing.interface.json"], 0);
    const said = run(dir, ["generate", "--js", "--check", "billing.interface.json"], 1);
    assert.deepEqual(said.match(/`caravan-rpc generate [^`]*`/g), ["`caravan-rpc generate --check billing.interface.json`"]);
    run(dir, ["generate", "--check", "billing.interface.json"], 0);
  });
});

test("an unknown command is a usage error, also one named like a member of Object.prototype", () => {
  const dir = fresh();
  for (const name of ["constructor", "valueOf", "toString", "hasOwnProperty", "__proto__", "nonsense"]) {
    const result = cli(dir, [name]);
    assert.equal(result.status, 2, name);
    assert.ok(result.stderr.startsWith(`caravan-rpc: no command ${name}\n\nUsage:\n`), result.stderr);
  }
});

describe("links, which the wagon list does not follow", () => {
  const LINK = /a link is there, and the wagon list follows none\n[^\n]*: move away or delete /;

  test("a link at an output's path is refused, whatever it leads to, and nothing changes", () => {
    for (const form of FORMS) {
      for (const suffix of [form.module, form.declarations]) {
        if (suffix === undefined) continue;
        for (const target of ["current", "different", "dangling", "directory"]) {
          for (const check of [[], ["--check"]]) {
            const dir = fresh();
            copyFileSync(BILLING, join(dir, "billing.interface.json"));
            run(dir, ["generate", ...form.flags, "billing.interface.json"], 0);
            mkdirSync(join(dir, "elsewhere"));
            const at = join(dir, `billing${suffix}`);
            if (target === "current") copyFileSync(at, join(dir, "elsewhere", "file"));
            if (target === "different") writeFileSync(join(dir, "elsewhere", "file"), "export {};\n");
            if (target === "directory") mkdirSync(join(dir, "elsewhere", "file"));
            unlinkSync(at);
            symlinkSync("elsewhere/file", at);
            const said = run(dir, ["generate", ...form.flags, ...check, "billing.interface.json"], 1);
            assert.match(said, LINK, `${suffix} ${target} ${check.join("")}`);
            assert.doesNotMatch(said, /run `/);
          }
        }
      }
    }
  });

  test("a description that is a link is refused: generate beside the real file", () => {
    for (const check of [[], ["--check"]]) {
      const dir = fresh();
      mkdirSync(join(dir, "real"));
      copyFileSync(BILLING, join(dir, "real", "billing.interface.json"));
      symlinkSync("real/billing.interface.json", join(dir, "billing.interface.json"));
      assert.match(run(dir, ["generate", ...check, "billing.interface.json"], 1), /billing\.interface\.json: a link is there, and the wagon list follows none; generate beside the real file/);
    }
  });

  test("a link where another source module of the stem would be is refused", () => {
    const dir = fresh();
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    symlinkSync("nowhere", join(dir, "billing.caravan.mjs"));
    assert.match(run(dir, ["generate", "billing.interface.json"], 1), /billing\.caravan\.mjs: a link is there/);
  });
});

describe("a command is suggested only when it would succeed", () => {
  // A JavaScript module of one role beside declarations of the other.
  function mixed(form: (typeof FORMS)[number]): string {
    const dir = fresh();
    for (const [sub, role] of [["caller", ["--caller"]], ["provider", []]] as const) {
      mkdirSync(join(dir, sub));
      copyFileSync(BILLING, join(dir, sub, "billing.interface.json"));
      run(dir, ["generate", ...form.flags, ...role, `${sub}/billing.interface.json`], 0);
    }
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    copyFileSync(join(dir, "caller", `billing${form.module}`), join(dir, `billing${form.module}`));
    copyFileSync(join(dir, "provider", `billing${form.declarations!}`), join(dir, `billing${form.declarations!}`));
    return dir;
  }

  test("a JavaScript module and declarations of different roles: no command, move them away", () => {
    for (const form of FORMS.slice(1)) {
      const dir = mixed(form);
      for (const args of [[], ["--caller"], ["--check"], ["--caller", "--check"]]) {
        const said = run(dir, ["generate", ...form.flags, ...args, "billing.interface.json"], 1);
        assert.match(said, /: move away or delete billing\.caravan\./, args.join(" "));
        assert.doesNotMatch(said, /run `/, args.join(" "));
      }
    }
  });

  test("a second source module is kept by command only when nothing else is in the way", () => {
    const dir = fresh();
    mkdirSync(join(dir, "m"));
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    copyFileSync(BILLING, join(dir, "m", "billing.interface.json"));
    run(dir, ["generate", "--caller", "billing.interface.json"], 0);
    run(dir, ["generate", "--mjs", "m/billing.interface.json"], 0);
    copyFileSync(join(dir, "m", "billing.caravan.mjs"), join(dir, "billing.caravan.mjs"));
    const said = run(dir, ["generate", "--js", "billing.interface.json"], 1);
    assert.match(said, /billing\.caravan\.ts: a caller's TypeScript module of this description is there, and only one may be\n/);
    assert.match(said, /billing\.caravan\.mjs: a provider's JavaScript module of this description is there, and only one may be\n/);
    assert.doesNotMatch(said, /run `/);
  });
});

test("a byte-order mark before the first line: the module is still the generator's, and --check reports it", () => {
  for (const form of FORMS) {
    const dir = fresh();
    copyFileSync(BILLING, join(dir, "billing.interface.json"));
    run(dir, ["generate", ...form.flags, "billing.interface.json"], 0);
    for (const suffix of [form.module, form.declarations]) {
      if (suffix === undefined) continue;
      const at = join(dir, `billing${suffix}`);
      writeFileSync(at, Buffer.concat([Buffer.from([0xef, 0xbb, 0xbf]), readFileSync(at)]));
    }
    assert.match(run(dir, ["generate", ...form.flags, "--check", "billing.interface.json"], 1), /not what generate writes/);
    run(dir, ["generate", ...form.flags, "billing.interface.json"], 0);
    run(dir, ["generate", ...form.flags, "--check", "billing.interface.json"], 0);
  }
});

test("replaceAll: a rename that fails leaves the earlier files new, the later ones old, and no temporary file", () => {
  for (const failing of [1, 2, 5]) {
    const dir = fresh();
    const names = ["one", "two", "three", "four", "five"];
    for (const name of names) {
      if (name === names[failing - 1]) mkdirSync(join(dir, name, "inside"), { recursive: true });
      else writeFileSync(join(dir, name), "old\n");
    }
    assert.throws(() => replaceAll(names.map((name) => ({ directory: `${dir}/`, name, bytes: Buffer.from("new\n") }))), IoError);
    for (const [i, name] of names.entries()) {
      if (i === failing - 1) continue;
      assert.equal(readFileSync(join(dir, name), "utf8"), i < failing - 1 ? "new\n" : "old\n", `rename ${failing}: ${name}`);
    }
    assert.deepEqual(readdirSync(dir).filter((name) => name.endsWith(".tmp")), [], `rename ${failing}`);
  }
});
