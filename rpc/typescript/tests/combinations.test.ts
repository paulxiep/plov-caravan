// Every file beside a description, in every state it can have, against every
// form, role and --check, run in this process on two directories that are
// reset for each run. The expected outcome is worked out here from the
// states' labels alone, never from the code under test.
//
// The runs see the directories through a file system that looks names up
// ignoring case and Unicode normalization (folding.ts), so a file can be
// stored under another spelling of its name: "misspelled" is the file stored
// as billing.CARAVAN.TS and so on, which the wagon list would not find.
// "directory" is a directory at the name.
//
// Covered: every pair of the seven files in all their states with the others
// absent (each file alone included), and the full product of the seven over
// a smaller set of states.
//
// For each run:
//   1. status 1 changes nothing; status 0 under --check changes nothing;
//   2. status 0 changes only the files asked for, and afterwards no other file
//      in the way of the form is there but compiler output of the same role
//      (declarations of another form are not in its way);
//   3. at most one command is printed, the one the rules of the advice give,
//      and running it on a copy exits 0 and changes no role of a module that
//      was there; advice that keeps the module there also names the files to
//      move away to get what was asked;
//   4. generate exits 0 exactly when nothing is in its way, and --check
//      exactly when, besides, every file asked for is current.

import assert from "node:assert/strict";
import { lstatSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, readlinkSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { generate } from "../src/cli/generate.ts";
import { read } from "../src/description/reader.ts";
import { generateModule } from "../src/generate/module.ts";
import { encodeUtf8 } from "../src/utf8.ts";
import { folding } from "./folding.ts";
import { REPOSITORY } from "./support.ts";

const NAME = "billing.interface.json";
const BILLING = readFileSync(join(REPOSITORY, "conformance", "consumers", "typescript", NAME));
// The same description with other bytes: a struct field renamed, so every file it gives differs.
const STALE = Buffer.from(BILLING.toString("utf8").replaceAll('"reason"', '"cause"'));

type Form = "ts" | "js" | "mjs";
type Role = "wagon" | "caller";
const FORMS: readonly Form[] = ["ts", "js", "mjs"];
const ROLES: readonly Role[] = ["wagon", "caller"];
const SIBLINGS = [".caravan.ts", ".caravan.js", ".caravan.d.ts", ".caravan.mjs", ".caravan.d.mts", ".caravan.tsx", ".caravan.mts"] as const;
type Sibling = (typeof SIBLINGS)[number];
const OUTPUTS: Record<Form, readonly Sibling[]> = { ts: [".caravan.ts"], js: [".caravan.js", ".caravan.d.ts"], mjs: [".caravan.mjs", ".caravan.d.mts"] };
// The form whose files each suffix is, for those the generator writes.
const FORM_OF: Partial<Record<Sibling, Form>> = { ".caravan.ts": "ts", ".caravan.js": "js", ".caravan.d.ts": "js", ".caravan.mjs": "mjs", ".caravan.d.mts": "mjs" };
// The forms each file is in the way of when it is not one of the form's own files (the compiler's
// part shown with tsc in outputs.test.ts): one module of a description, and TypeScript reads a
// declaration file only for the form that writes it.
const IN_THE_WAY_OF: Record<Sibling, readonly Form[]> = {
  ".caravan.ts": ["js", "mjs"],
  ".caravan.js": ["ts", "mjs"],
  ".caravan.d.ts": [],
  ".caravan.mjs": ["ts", "js"],
  ".caravan.d.mts": [],
  ".caravan.tsx": ["ts", "js"],
  ".caravan.mts": ["mjs"],
};
const MODULES: readonly Sibling[] = [".caravan.ts", ".caravan.js", ".caravan.mjs"];
const DECLARATIONS: readonly Sibling[] = [".caravan.d.ts", ".caravan.d.mts"];

type Label = "absent" | "link" | "misspelled" | "directory" | "wagon" | "caller" | "stale" | "edited" | "other" | "own" | "contradicted" | "compiled-wagon" | "compiled-caller";
const GENERATED: readonly Label[] = ["wagon", "caller", "stale", "edited", "other", "own", "contradicted"];
const STATES: Record<Sibling, readonly Label[]> = {
  ".caravan.ts": ["absent", "link", "misspelled", "directory", ...GENERATED],
  ".caravan.js": ["absent", "link", "misspelled", "directory", ...GENERATED, "compiled-wagon", "compiled-caller"],
  ".caravan.d.ts": ["absent", "link", "misspelled", "directory", ...GENERATED],
  ".caravan.mjs": ["absent", "link", "misspelled", "directory", ...GENERATED, "compiled-wagon", "compiled-caller"],
  ".caravan.d.mts": ["absent", "link", "misspelled", "directory", ...GENERATED],
  ".caravan.tsx": ["absent", "link", "misspelled", "directory", "own", "contradicted"],
  ".caravan.mts": ["absent", "link", "misspelled", "directory", "own", "contradicted"],
};
const SMALL: Record<Sibling, readonly Label[]> = {
  ".caravan.ts": ["absent", "wagon", "caller"],
  ".caravan.js": ["absent", "caller", "compiled-wagon", "misspelled"],
  ".caravan.d.ts": ["absent", "wagon", "caller"],
  ".caravan.mjs": ["absent", "wagon", "compiled-caller"],
  ".caravan.d.mts": ["absent", "caller", "own"],
  ".caravan.tsx": ["absent", "own"],
  ".caravan.mts": ["absent", "own"],
};

/** The files the generator writes for a form and role, from `bytes` named `name`, by suffix. */
function written(bytes: Uint8Array, name: string, form: Form, role: Role): Map<Sibling, Uint8Array> {
  const d = read(bytes);
  return new Map(generateModule(d, d.digest, name, { form, caller: role === "caller" }).map((f) => [f.suffix as Sibling, encodeUtf8(f.text)]));
}
const CURRENT = new Map(FORMS.flatMap((form) => ROLES.map((role) => [`${form} ${role}`, written(BILLING, NAME, form, role)] as const)));
const current = (form: Form, role: Role): Map<Sibling, Uint8Array> => CURRENT.get(`${form} ${role}`)!;

/** The bytes of a file in a state. */
function bytesOf(suffix: Sibling, label: Label): Uint8Array {
  const form = FORM_OF[suffix];
  const ts = (role: Role): Uint8Array => current("ts", role).get(".caravan.ts")!;
  switch (label) {
    case "own":
      return encodeUtf8('export const Billing = "other application code";\n');
    case "misspelled":
      // The bytes generate would write, under a name the wagon list does not match.
      return form === undefined ? bytesOf(suffix, "own") : current(form, "wagon").get(suffix)!;
    case "compiled-wagon":
    case "compiled-caller":
      // Compiler output keeps the first line and the marker of the TypeScript module.
      return ts(label === "compiled-wagon" ? "wagon" : "caller");
    case "contradicted": {
      if (form === undefined) return ts("wagon");
      const text = Buffer.from(current(form, "wagon").get(suffix)!).toString("utf8");
      // A module whose marker states the other role; declarations whose first line is a TypeScript module's.
      return encodeUtf8(suffix.includes(".d.") ? text.replace(/^[^\n]*/, Buffer.from(ts("wagon")).toString("utf8").split("\n")[0]!) : text.replace("$.wagon(", "$.caller("));
    }
    case "wagon":
    case "caller":
      return current(form!, label).get(suffix)!;
    case "stale":
      return written(STALE, NAME, form!, "wagon").get(suffix)!;
    case "edited":
      return Buffer.concat([current(form!, "wagon").get(suffix)!, Buffer.from("// edited\n")]);
    case "other":
      return written(BILLING, "other.interface.json", form!, "wagon").get(suffix)!;
    default:
      throw new Error(`no bytes for ${label}`);
  }
}

/** The role a state's label gives a file, if any. */
function roleOf(label: Label): Role | undefined {
  if (label === "caller" || label === "compiled-caller") return "caller";
  if (label === "wagon" || label === "stale" || label === "edited" || label === "other" || label === "compiled-wagon") return "wagon";
  return undefined;
}

type Configuration = ReadonlyMap<Sibling, Label>;

/** Whether nothing is in the way of writing form and role, from the labels. */
function fits(config: Configuration, form: Form, role: Role): boolean {
  return !SIBLINGS.some((suffix) => inTheWay(config, suffix, form, role));
}

/** Whether one file is in the way of writing form and role, from its label. */
function inTheWay(config: Configuration, suffix: Sibling, form: Form, role: Role): boolean {
  const label = config.get(suffix) ?? "absent";
  if (label === "absent") return false;
  // An output's path holds the generator's file of this role, or nothing; never compiler output.
  if (OUTPUTS[form].includes(suffix)) return GENERATED_ROLE[label] !== role;
  return IN_THE_WAY_OF[suffix].includes(form) && label !== `compiled-${role}`;
}

/** The labels of a generator's file of a role: the form and role it states. */
const GENERATED_ROLE: Partial<Record<Label, Role>> = { wagon: "wagon", caller: "caller", stale: "wagon", edited: "wagon" };

/**
 * The one command the advice must print, or undefined: the one asked for when
 * only --check fails; else the one that keeps the module the files state
 * (the module files, or the declarations when no module is there), when
 * writing it would succeed.
 */
function expectedCommand(config: Configuration, form: Form, role: Role, check: boolean): { form: Form; role: Role; check: boolean; keeps: boolean } | undefined {
  if (fits(config, form, role)) return check && !isCurrent(config, form, role) ? { form, role, check: false, keeps: false } : undefined;
  const states = (suffixes: readonly Sibling[]): string[] => [
    ...new Set(suffixes.flatMap((s) => {
      const r = GENERATED_ROLE[config.get(s) ?? "absent"];
      return r === undefined ? [] : [`${FORM_OF[s]} ${r}`];
    })),
  ];
  const modules = states(MODULES);
  const there = modules.length > 0 ? modules : states(DECLARATIONS);
  if (there.length !== 1) return undefined;
  const [f, r] = there[0]!.split(" ") as [Form, Role];
  if (!fits(config, f, r)) return undefined;
  return { form: f, role: r, check: check && isCurrent(config, f, r), keeps: true };
}

/** Whether every file of form and role is there and current, from the labels. */
const isCurrent = (config: Configuration, form: Form, role: Role): boolean => OUTPUTS[form].every((suffix) => config.get(suffix) === role);

const dirs: string[] = [];
after(() => {
  for (const dir of dirs) rmSync(dir, { recursive: true, force: true });
});
function newDir(): string {
  const dir = mkdtempSync(join(tmpdir(), "caravan-rpc-combinations-"));
  dirs.push(dir);
  writeFileSync(join(dir, NAME), BILLING);
  return dir;
}

function setUp(dir: string, config: Configuration): void {
  for (const name of readdirSync(dir)) if (name !== NAME) rmSync(join(dir, name), { recursive: true, force: true });
  for (const suffix of SIBLINGS) {
    const path = join(dir, `billing${suffix}`);
    const label = config.get(suffix) ?? "absent";
    if (label === "link") symlinkSync("nowhere", path);
    else if (label === "directory") mkdirSync(path);
    else if (label === "misspelled") writeFileSync(join(dir, `billing${suffix.toUpperCase()}`), bytesOf(suffix, label));
    else if (label !== "absent") writeFileSync(path, bytesOf(suffix, label));
  }
}

/** Every entry beside the description as it is, by its stored name: a link's target, a directory, or its bytes. */
function snapshot(dir: string): Map<string, string> {
  const out = new Map<string, string>();
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    const s = lstatSync(path);
    out.set(name, s.isSymbolicLink() ? `link to ${readlinkSync(path)}` : s.isDirectory() ? "directory" : readFileSync(path).toString("base64"));
  }
  return out;
}

const FILES = folding();

/** Runs generate in `dir`, in this process. */
function run(dir: string, form: Form, role: Role, check: boolean): { status: number; said: string[] } {
  const said: string[] = [];
  const cwd = process.cwd();
  process.chdir(dir);
  try {
    const status = generate([NAME], { form, caller: role === "caller", check }, (line) => said.push(line), FILES);
    return { status, said };
  } finally {
    process.chdir(cwd);
  }
}

/** The flags of a printed command, which names this description. */
function parse(command: string): { form: Form; role: Role; check: boolean } | undefined {
  const words = command.split(" ");
  if (words[0] !== "caravan-rpc" || words[1] !== "generate" || words.at(-1) !== NAME) return undefined;
  const flags = words.slice(2, -1);
  if (flags.some((f) => !["--js", "--mjs", "--caller", "--check"].includes(f))) return undefined;
  return { form: flags.includes("--mjs") ? "mjs" : flags.includes("--js") ? "js" : "ts", role: flags.includes("--caller") ? "caller" : "wagon", check: flags.includes("--check") };
}

/** The role a file now states by its first line, if the generator's first line. */
function roleNow(dir: string, suffix: Sibling): Role | undefined {
  const path = join(dir, `billing${suffix}`);
  try {
    if (lstatSync(path).isSymbolicLink()) return undefined;
    const line = readFileSync(path, "utf8").split("\n")[0]!;
    if (!line.startsWith("// Generated by caravan-rpc. Do not edit; run: caravan-rpc generate ")) return undefined;
    return line.includes(" --caller ") ? "caller" : "wagon";
  } catch {
    return undefined;
  }
}

function* pairs(): Generator<Configuration> {
  const seen = new Set<string>();
  for (const [i, a] of SIBLINGS.entries()) {
    for (const b of SIBLINGS.slice(i + 1)) {
      for (const la of STATES[a]) {
        for (const lb of STATES[b]) {
          const config = new Map<Sibling, Label>([[a, la], [b, lb]]);
          // A configuration with an absent file is also another pair's: run it once.
          const canonical = SIBLINGS.map((s) => config.get(s) ?? "absent").join(",");
          if (seen.has(canonical)) continue;
          seen.add(canonical);
          yield config;
        }
      }
    }
  }
}

function* product(): Generator<Configuration> {
  const walk = function* (i: number, config: Map<Sibling, Label>): Generator<Configuration> {
    if (i === SIBLINGS.length) {
      yield new Map(config);
      return;
    }
    for (const label of SMALL[SIBLINGS[i]!]) {
      config.set(SIBLINGS[i]!, label);
      yield* walk(i + 1, config);
    }
  };
  yield* walk(0, new Map());
}

test("every combination of the files beside a description", (t) => {
  const a = newDir();
  const b = newDir();
  const violations = new Map<string, string[]>();
  const violate = (rule: string, what: string): void => {
    const list = violations.get(rule) ?? [];
    list.push(what);
    violations.set(rule, list);
  };
  let runs = 0;
  let configurations = 0;
  let followed = 0;
  for (const source of [pairs, product]) {
    for (const config of source()) {
      configurations++;
      const name = SIBLINGS.filter((s) => (config.get(s) ?? "absent") !== "absent").map((s) => `${s}=${config.get(s)}`).join(" ") || "nothing";
      for (const form of FORMS) {
        for (const role of ROLES) {
          for (const check of [false, true]) {
            runs++;
            const id = `${name} | ${form} ${role}${check ? " --check" : ""}`;
            setUp(a, config);
            const before = snapshot(a);
            const { status, said } = run(a, form, role, check);
            const after = snapshot(a);
            const changed = [...new Set([...before.keys(), ...after.keys()])].filter((name) => before.get(name) !== after.get(name));
            // 1.
            if ((status === 1 || (status === 0 && check)) && changed.length > 0) violate("1. a refusal or a check changed a file", `${id}: ${changed.join(" ")}`);
            // 2.
            if (status === 0 && !check) {
              const outside = changed.filter((name) => !OUTPUTS[form].some((s) => name === `billing${s}`));
              if (outside.length > 0) violate("2. a file not asked for changed", `${id}: ${outside.join(" ")}`);
              for (const suffix of SIBLINGS) {
                const label = config.get(suffix) ?? "absent";
                if (OUTPUTS[form].includes(suffix)) {
                  if (after.get(`billing${suffix}`) !== Buffer.from(current(form, role).get(suffix)!).toString("base64")) violate("2. an output is not what generate writes", `${id}: ${suffix}`);
                } else if (label !== "absent" && label !== `compiled-${role}` && IN_THE_WAY_OF[suffix].includes(form)) {
                  violate("2. another file of the module is left", `${id}: ${suffix}=${label}`);
                }
              }
            }
            // 3.
            const commands = said.join("\n").match(/`caravan-rpc generate [^`]*`/g) ?? [];
            if (commands.length > 1) violate("3. more than one command", `${id}: ${commands.join(" ")}`);
            if (status === 1 && said.filter((line) => line.startsWith(`${NAME}: `)).length !== 1) violate("3. not one piece of advice", `${id}: ${said.join(" / ")}`);
            const expected = status === 1 ? expectedCommand(config, form, role, check) : undefined;
            const printed = commands.length === 1 ? parse(commands[0]!.slice(1, -1)) : undefined;
            if (JSON.stringify(printed) !== JSON.stringify(expected && { form: expected.form, role: expected.role, check: expected.check })) {
              violate("3. not the command expected", `${id}: printed ${commands.join(" ") || "none"}, expected ${JSON.stringify(expected)}`);
            }
            // Keeping the module that is there: also how to go on with what was asked, with no second command.
            if (expected?.keeps === true) {
              const away = SIBLINGS.filter((s) => inTheWay(config, s, form, role));
              const advice = said.find((line) => line.startsWith(`${NAME}: `)) ?? "";
              if (!advice.endsWith(`; to replace it, move away or delete ${away.map((s) => `billing${s}`).join(", ")}`)) violate("3. keeping without the way to what was asked", `${id}: ${advice}`);
            }
            if (commands.length === 1) {
              followed++;
              const command = parse(commands[0]!.slice(1, -1));
              if (command === undefined) {
                violate("3. a command that cannot be read", `${id}: ${commands[0]}`);
              } else {
                setUp(b, config);
                const ran = run(b, command.form, command.role, command.check);
                if (ran.status !== 0) violate("3. the command printed fails", `${id}: ${commands[0]} -> ${ran.status}`);
                for (const suffix of SIBLINGS) {
                  const was = roleOf(config.get(suffix) ?? "absent");
                  const now = roleNow(b, suffix);
                  if (was !== undefined && now !== undefined && was !== now) violate("3. the command printed changes a role", `${id}: ${commands[0]} turns ${suffix} from ${was} to ${now}`);
                }
              }
            }
            // 4.
            const ok = fits(config, form, role) && (!check || isCurrent(config, form, role));
            if ((status === 0) !== ok) violate("4. the status is not the expected one", `${id}: status ${status}, expected ${ok ? 0 : 1}: ${said.join(" / ")}`);
          }
        }
      }
    }
  }
  t.diagnostic(`${configurations} configurations, ${runs} runs, ${followed} printed commands followed`);
  const summary = [...violations].map(([rule, list]) => `${rule}: ${list.length}, first: ${list[0]}`);
  assert.deepEqual(summary, []);
});
