// What the wagon list cannot read: a name of more than 128 characters, a
// description or module of more than 4194304 bytes. `generate` refuses to
// write them, or to stand beside one, with and without --check, and writes
// nothing; `check` and `format` keep accepting such a description. The large
// descriptions are built in memory and the commands run in this process.

import assert from "node:assert/strict";
import { mkdirSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { after, describe, test } from "node:test";
import { generate } from "../src/cli/generate.ts";
import { read } from "../src/description/reader.ts";
import { generateModule } from "../src/generate/module.ts";
import { cli, project } from "./support.ts";

const LIMIT = 4194304;
const NAME_LIMIT = 128;
const FORMS = ["ts", "js", "mjs"] as const;
type Form = (typeof FORMS)[number];
const CALLERS = [false, true] as const;
const CHECKS = [false, true] as const;

const projects: string[] = [];
after(() => {
  for (const dir of projects) rmSync(dir, { recursive: true, force: true });
});
function fresh(): string {
  const dir = project();
  projects.push(dir);
  return dir;
}

/** A description in its accepted layout: one method with a parameter whose default is `pad`, so its size is set by `pad`. */
function description(name: string, pad: string): string {
  return `{\n  "format": "build.caravanserai.interface",\n  "methods": [\n    {\n      "name": "ping",\n      "params": [\n        {\n          "default": "${pad}",\n          "name": "x",\n          "schema": {\n            "type": "string"\n          }\n        }\n      ]\n    }\n  ],\n  "name": "${name}",\n  "schemaVersion": "0.1.0",\n  "version": "1.0.0"\n}\n`;
}

/** A description of exactly `size` bytes. */
function describedIn(size: number, name = "Sample"): string {
  return description(name, "x".repeat(size - description(name, "").length));
}

/** A description whose module of `form` and role is exactly `size` bytes: the pad is in the module once. */
function moduleOf(size: number, file: string, form: Form, caller: boolean): string {
  const described = read(Buffer.from(description("Sample", "")));
  const module = generateModule(described, described.digest, file, { form, caller }).find((f) => f.suffix === `.caravan.${form}`)!;
  return description("Sample", "x".repeat(size - Buffer.byteLength(module.text)));
}

/** Runs generate in `dir`, in this process, and asserts its status; a refusal leaves the directory as it was. */
function run(dir: string, path: string, form: Form, caller: boolean, check: boolean, status: number): string {
  const before = readdirSync(dir).sort();
  const said: string[] = [];
  const cwd = process.cwd();
  process.chdir(dir);
  let got: number;
  try {
    got = generate([path], { form, caller, check }, (line) => said.push(line));
  } finally {
    process.chdir(cwd);
  }
  const text = said.join("\n");
  const label = `${path} --${form}${caller ? " --caller" : ""}${check ? " --check" : ""}`;
  assert.equal(got, status, `${label}: ${text}`);
  if (got !== 0) assert.deepEqual(readdirSync(dir).sort(), before, `${label} wrote a file`);
  return text;
}

describe("an interface name of more than 128 characters", () => {
  test("is refused by every form and role, with and without --check, and writes nothing", () => {
    const fits = "A" + "b".repeat(NAME_LIMIT - 1);
    const over = fits + "b";
    for (const form of FORMS) {
      for (const caller of CALLERS) {
        const dir = fresh();
        writeFileSync(join(dir, "fits.interface.json"), description(fits, "x"));
        run(dir, "fits.interface.json", form, caller, true, 1);
        run(dir, "fits.interface.json", form, caller, false, 0);
        run(dir, "fits.interface.json", form, caller, true, 0);
        writeFileSync(join(dir, "over.interface.json"), description(over, "x"));
        for (const check of CHECKS) {
          const said = run(dir, "over.interface.json", form, caller, check, 1);
          assert.equal(said, "over.interface.json: the interface name is longer than 128 characters; the wagon list accepts at most 128");
        }
      }
    }
  });

  test("is accepted by check and format: the interface format has no such limit", () => {
    const dir = fresh();
    const over = description("A" + "b".repeat(NAME_LIMIT), "x");
    writeFileSync(join(dir, "over.interface.json"), over);
    assert.equal(cli(dir, ["check", "over.interface.json"]).status, 0);
    const formatted = cli(dir, ["format", "over.interface.json"]);
    assert.equal(formatted.status, 0);
    assert.equal(formatted.stdout.toString(), over);
  });
});

describe("a description of more than 4194304 bytes", () => {
  test("is refused at one byte over, naming it, its size and the limit; at the limit it is not", () => {
    for (const form of FORMS) {
      for (const caller of CALLERS) {
        const dir = fresh();
        writeFileSync(join(dir, "over.interface.json"), describedIn(LIMIT + 1));
        writeFileSync(join(dir, "big.interface.json"), describedIn(LIMIT));
        for (const check of CHECKS) {
          assert.equal(
            run(dir, "over.interface.json", form, caller, check, 1),
            `over.interface.json: the file is ${LIMIT + 1} bytes; the wagon list does not read a file larger than ${LIMIT} bytes`,
          );
          // Its module is larger than it: the module is what is refused, not the description.
          const said = run(dir, "big.interface.json", form, caller, check, 1);
          assert.match(said, new RegExp(`^big\\.caravan\\.${form}: the file is \\d+ bytes; the wagon list does not read a file larger than ${LIMIT} bytes$`));
        }
      }
    }
  });

  // format prints the whole file, which is more than the spawn helper's buffer holds.
  test("is accepted by check", () => {
    const dir = fresh();
    writeFileSync(join(dir, "over.interface.json"), describedIn(LIMIT + 1));
    assert.equal(cli(dir, ["check", "over.interface.json"]).status, 0);
  });
});

describe("a module of more than 4194304 bytes", () => {
  test("is written and checked at the limit, and refused at one byte over", () => {
    for (const form of FORMS) {
      for (const caller of CALLERS) {
        const dir = fresh();
        writeFileSync(join(dir, "fits.interface.json"), moduleOf(LIMIT, "fits.interface.json", form, caller));
        writeFileSync(join(dir, "over.interface.json"), moduleOf(LIMIT + 1, "over.interface.json", form, caller));
        run(dir, "fits.interface.json", form, caller, false, 0);
        assert.equal(statSync(join(dir, `fits.caravan.${form}`)).size, LIMIT);
        run(dir, "fits.interface.json", form, caller, true, 0);
        for (const check of CHECKS) {
          assert.equal(
            run(dir, "over.interface.json", form, caller, check, 1),
            `over.caravan.${form}: the file is ${LIMIT + 1} bytes; the wagon list does not read a file larger than ${LIMIT} bytes`,
          );
        }
      }
    }
  });

  test("beside the description is refused, with no command, wherever it came from; at the limit the usual refusal stands", () => {
    const dir = fresh();
    mkdirSync(join(dir, "app"));
    writeFileSync(join(dir, "app", "x.interface.json"), description("Sample", "x"));
    writeFileSync(join(dir, "app", "x.caravan.mjs"), "x".repeat(LIMIT));
    for (const check of CHECKS) {
      assert.match(run(dir, "app/x.interface.json", "ts", false, check, 1), /^app\/x\.caravan\.mjs: not written by caravan-rpc generate from x\.interface\.json; /m);
    }
    writeFileSync(join(dir, "app", "x.caravan.mjs"), "x".repeat(LIMIT + 1));
    for (const check of CHECKS) {
      assert.equal(
        run(dir, "app/x.interface.json", "ts", false, check, 1),
        `app/x.caravan.mjs: the file is ${LIMIT + 1} bytes; the wagon list does not read a file larger than ${LIMIT} bytes`,
      );
    }
    // A declarations file is not one the list opens.
    writeFileSync(join(dir, "app", "x.caravan.mjs"), "");
    writeFileSync(join(dir, "app", "x.caravan.d.ts"), "x".repeat(LIMIT + 1));
    assert.equal(readFileSync(join(dir, "app", "x.caravan.d.ts")).length, LIMIT + 1);
    assert.doesNotMatch(run(dir, "app/x.interface.json", "ts", false, true, 1), /the wagon list does not read/);
  });
});

describe("size limits on a command offered to keep the existing module", () => {
  const file = "sample.interface.json";
  const ts = "sample.caravan.ts";

  function provider(): string {
    const dir = fresh();
    writeFileSync(join(dir, file), description("Sample", ""));
    run(dir, file, "ts", false, false, 0);
    return dir;
  }

  test("the requested form fits, but the existing provider would grow past the limit", () => {
    const dir = provider();
    const before = readFileSync(join(dir, ts));
    writeFileSync(join(dir, file), moduleOf(LIMIT + 1, file, "ts", false));
    for (const form of FORMS) {
      for (const check of CHECKS) {
        const said = run(dir, file, form, form === "ts", check, 1);
        assert.match(said, /provider's/);
        assert.doesNotMatch(said, /run `/);
        assert.match(said, /sample\.caravan\.ts: the file is 4194305 bytes/);
        assert.ok(readFileSync(join(dir, ts)).equals(before));
      }
    }
  });

  test("keeping a current provider would leave oversized compiler output beside it", () => {
    const dir = provider();
    const js = join(dir, "sample.caravan.js");
    const head = readFileSync(join(dir, ts), "utf8").split("\n").slice(0, 3).join("\n");
    const compiled = Buffer.alloc(LIMIT + 1, 0x20);
    compiled.write(head);
    writeFileSync(js, compiled);
    for (const check of CHECKS) {
      const said = run(dir, file, "js", false, check, 1);
      assert.match(said, /provider's/);
      assert.doesNotMatch(said, /run `/);
      assert.match(said, /sample\.caravan\.js: the file is 4194305 bytes/);
      assert.ok(readFileSync(js).equals(compiled));
    }
    writeFileSync(js, compiled.subarray(0, LIMIT));
    const advice = run(dir, file, "js", false, true, 1);
    assert.match(advice, /run `caravan-rpc generate --check sample\.interface\.json`/);
    run(dir, file, "ts", false, true, 0);
  });
});
