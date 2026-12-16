// Every reserved and contextual word of JavaScript and TypeScript that is a
// legal wire name, as a method, a parameter and a field: the module of each
// form compiles, and so does code that uses both roles, a call, an object
// provider and a class that implements the provider type, with and without
// arguments; also for names that only map to a word (`new_` is `new`).

import assert from "node:assert/strict";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { after, test } from "node:test";
import type { Description } from "../src/description/model.ts";
import { write } from "../src/description/writer.ts";
import { methodName } from "../src/names.ts";
import { cli, project, strictConfig, tsc } from "./support.ts";

// ECMAScript's reserved words, those reserved in strict mode and in modules,
// its contextual words, and TypeScript's keywords and contextual words.
const WORDS = [
  ...["await", "break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete", "do", "else", "enum", "export"],
  ...["extends", "false", "finally", "for", "function", "if", "import", "in", "instanceof", "new", "null", "return", "super", "switch"],
  ...["this", "throw", "true", "try", "typeof", "var", "void", "while", "with", "yield"],
  ...["implements", "interface", "let", "package", "private", "protected", "public", "static"],
  ...["arguments", "eval", "undefined", "async", "of", "get", "set", "as", "from", "target", "meta", "accessor", "constructor", "prototype"],
  ...["abstract", "any", "asserts", "assert", "bigint", "boolean", "declare", "defer", "global", "infer", "intrinsic", "is", "keyof"],
  ...["module", "namespace", "never", "number", "object", "out", "override", "readonly", "require", "satisfies", "source", "string"],
  ...["symbol", "type", "unique", "unknown", "using", "then", "name", "length"],
];

const str = { kind: "string", nullable: false } as const;

/** A description whose every method, parameter and field is called by one of `names`. */
function described(name: string, names: readonly string[], args: boolean): Description {
  return {
    name,
    version: "1.0.0",
    methods: names.map((word) =>
      args
        ? {
            name: word,
            params: [
              { name: word, schema: str, hasDefault: false, default: null },
              { name: `${word}_flag`, schema: { kind: "boolean", nullable: false }, hasDefault: true, default: false },
            ],
            result: { kind: "ref", name: "Thing", nullable: false },
            errors: [],
          }
        : { name: word, params: [], errors: [] },
    ),
    errors: new Map(),
    types: args ? new Map([["Thing", { kind: "struct", fields: names.map((word) => ({ name: word, schema: str, required: true })) }]]) : new Map(),
  };
}

// The camelCase form, as the module writes it.
const camel = (wire: string): string => wire.replace(/_+([a-z0-9])/g, (_, c: string) => c.toUpperCase()).replace(/_+$/, "");

const dirs: string[] = [];
after(() => {
  for (const dir of dirs) rmSync(dir, { recursive: true, force: true });
});

const CASES = [
  { stem: "bare", description: described("Bare", WORDS, false), args: false },
  { stem: "args", description: described("Args", WORDS, true), args: true },
  // Wire names that are not the word, whose camelCase form is.
  { stem: "mapped", description: described("Mapped", ["new_", "delete__", "in_"], true), args: true },
  { stem: "mapped-bare", description: described("MappedBare", ["new_", "class_"], false), args: false },
];

for (const form of [
  { name: "ts", flags: [], ext: ".js" },
  { name: "js", flags: ["--js"], ext: ".js" },
  { name: "mjs", flags: ["--mjs"], ext: ".mjs" },
]) {
  test(`every word compiles as a method, a parameter and a field, in the ${form.name} form and both roles`, () => {
    const dir = project();
    dirs.push(dir);
    const files: string[] = [];
    for (const c of CASES) {
      for (const role of ["provider", "caller"]) {
        mkdirSync(join(dir, role), { recursive: true });
        writeFileSync(join(dir, role, `${c.stem}.interface.json`), write(c.description));
        const result = cli(dir, ["generate", ...form.flags, ...(role === "caller" ? ["--caller"] : []), join(role, `${c.stem}.interface.json`)]);
        assert.equal(result.status, 0, result.stderr);
      }
      const api = c.description.name;
      const methods = c.description.methods.map((m) => ({ code: methodName(m.name), param: camel(m.params[0]?.name ?? "") }));
      const q = (s: string): string => JSON.stringify(s);
      // Each method called dotted and by a quoted name; with arguments, each parameter named both ways too.
      const calls = methods.flatMap((m) =>
        c.args
          ? [`void client.${m.code}({ ${m.param}: "x" });`, `client[${q(m.code)}]({ ${q(m.param)}: "x" }).then((t) => t[${q(m.param)}]);`]
          : [`void client.${m.code}();`, `void client[${q(m.code)}]();`],
      );
      const body = (m: { code: string; param: string }): string =>
        c.args
          ? `${m.code}(args: { ${m.param}: string; ${q(`${m.param}Flag`)}: boolean }) { return { ...thing, ${q(m.param)}: args.${m.param} }; }`
          : `${m.code}() {}`;
      const fields = c.description.methods.map((m) => `${camel(m.name)}: ""`).join(", ");
      for (const role of ["provider", "caller"]) {
        const lines = [
          `import type * as P from "./${role}/${c.stem}.caravan${form.ext}";`,
          ...(c.args ? [`const thing: P.Thing = { ${fields} };`, "void thing;"] : []),
          `declare const client: P.${api};`,
          ...calls,
        ];
        if (role === "provider") {
          lines.push(`export const provider: P.${api}Provider = {`, ...methods.map((m) => `  ${body(m)},`), "};");
          lines.push(`export class Implementation implements P.${api}Provider {`, ...methods.map((m) => `  ${body(m)}`), "}");
        }
        const file = `use-${role}-${c.stem}.ts`;
        writeFileSync(join(dir, file), lines.join("\n") + "\n");
        files.push(file);
      }
    }
    strictConfig(dir, files);
    const result = tsc(dir);
    assert.equal(result.status, 0, result.stdout + result.stderr);
  });
}
