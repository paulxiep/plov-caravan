// The generator: for every accepted description, the TypeScript module and the
// JavaScript module with its declarations, each as a provider's and a caller's,
// compile strictly, export the same types and carry the same contract.

import assert from "node:assert/strict";
import { copyFileSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { basename, join } from "node:path";
import { pathToFileURL } from "node:url";
import { after, before, describe, test } from "node:test";
import type { Description, JsonValue, Type } from "../src/description/model.ts";
import { read } from "../src/description/reader.ts";
import { write } from "../src/description/writer.ts";
import { generateModule } from "../src/generate/module.ts";
import type * as Wagons from "../src/wagon.ts";
import { acceptedDescriptions, cli, loadDist, project, snapshot, strictConfig, tsc } from "./support.ts";

const VARIANTS = [
  { dir: "ts", flags: [] },
  { dir: "js", flags: ["--js"] },
  { dir: "ts-caller", flags: ["--caller"] },
  { dir: "js-caller", flags: ["--js", "--caller"] },
] as const;

const deepList = (n: number): Type => (n === 0 ? { kind: "integer", nullable: false } : { kind: "list", items: deepList(n - 1), nullable: false });
const deepValue = (n: number): JsonValue => (n === 0 ? 1 : [deepValue(n - 1)]);

// Descriptions whose names collide with what a module uses: the interface's
// own names, built-ins, Object.prototype and `then`, and a map default with
// the keys `__proto__`, "2" and "10"; and lists nested as deep as the format allows.
const str = { kind: "string", nullable: false } as const;
const ref = (name: string, nullable = false) => ({ kind: "ref", name, nullable }) as const;
const COLLISIONS: Description[] = [
  {
    name: "Billing",
    version: "2.0.0",
    methods: [
      { name: "constructor", params: [], result: ref("Billing"), errors: ["Error"] },
      {
        name: "get",
        params: [
          { name: "limit", schema: { kind: "integer", nullable: false }, hasDefault: true, default: 20 },
          { name: "query", schema: str, hasDefault: false, default: null },
        ],
        result: ref("Promise", true),
        errors: [],
      },
      { name: "has_own_property", params: [{ name: "constructor", schema: str, hasDefault: false, default: null }], errors: [] },
      {
        name: "then",
        params: [
          {
            name: "value",
            schema: { kind: "map", values: { kind: "integer", nullable: false }, nullable: false },
            hasDefault: true,
            default: Object.assign(Object.create(null), { ["__proto__"]: 1, "10": 2, "2": 3 }),
          },
        ],
        result: ref("Record"),
        errors: ["BillingProvider"],
      },
      { name: "to_string", params: [], result: { kind: "bytes", nullable: false }, errors: [] },
      {
        name: "value_of",
        params: [{ name: "flag", schema: { kind: "boolean", nullable: true }, hasDefault: true, default: null }],
        result: ref("Uint8Array"),
        errors: [],
      },
    ],
    errors: new Map([
      ["BillingProvider", { details: ref("Billing") }],
      ["Error", {}],
    ]),
    types: new Map([
      ["Billing", { kind: "struct", fields: [{ name: "then", schema: str, required: true }] }],
      ["Promise", { kind: "struct", fields: [{ name: "constructor", schema: { ...str, nullable: true }, required: false }] }],
      ["Record", { kind: "enum", values: ["10", "2", "__proto__"] }],
      [
        "Uint8Array",
        {
          kind: "struct",
          fields: [
            { name: "data", schema: { kind: "bytes", nullable: false }, required: true },
            { name: "kinds", schema: { kind: "map", values: ref("Record"), nullable: false }, required: true },
            { name: "next", schema: ref("Uint8Array", true), required: true },
          ],
        },
      ],
    ]),
  },
  ...["Promise", "Record", "Uint8Array"].map(
    (name): Description => ({
      name,
      version: "1.0.0",
      methods: [
        {
          name: "get",
          params: [],
          result: { kind: "map", values: { kind: "bytes", nullable: true }, nullable: true },
          errors: [],
        },
      ],
      errors: new Map(),
      types: new Map(),
    }),
  ),
  // A list parameter nested as deep as the format allows, with a default as
  // deep (the parameter's schema opens at depth 6), and one 48 deep.
  {
    name: "Deep",
    version: "1.0.0",
    methods: [48, 250].map((n) => ({
      name: `nested_${n}`,
      params: [{ name: "value", schema: deepList(n), hasDefault: true, default: deepValue(n) }],
      result: deepList(n),
      errors: [],
    })),
    errors: new Map(),
    types: new Map(),
  },
];

interface Case {
  readonly name: string;
  readonly stem: string;
  readonly description: Description & { readonly digest: string };
}

const escaped = (d: Description, wire: string): string =>
  wire === d.name || wire === `${d.name}Provider` ? `${wire}_` : wire;

let dir: string;
after(() => rmSync(dir, { recursive: true, force: true }));
const cases: Case[] = [];

before(() => {
  dir = project();
  const sources = acceptedDescriptions();
  for (const collision of COLLISIONS) {
    const path = join(dir, `collision-${collision.name.toLowerCase()}.interface.json`);
    writeFileSync(path, write(collision));
    sources.push({ name: `collision-${collision.name}`, path });
  }
  const paths: Record<string, string[]> = {};
  for (const { name, path } of sources) {
    const file = basename(path);
    cases.push({ name, stem: file.slice(0, -".interface.json".length), description: read(readFileSync(path)) });
    for (const variant of VARIANTS) {
      mkdirSync(join(dir, name, variant.dir), { recursive: true });
      copyFileSync(path, join(dir, name, variant.dir, file));
      (paths[variant.dir] ??= []).push(join(name, variant.dir, file));
    }
  }
  for (const variant of VARIANTS) {
    const run = cli(dir, ["generate", ...variant.flags, ...paths[variant.dir]!]);
    assert.equal(run.status, 0, run.stderr);
  }
});

describe("every accepted description, in both forms, as a provider and a caller", () => {
  test("each form compiles strictly, and the forms agree in their public types", () => {
    const files: string[] = [];
    for (const c of cases) {
      const d = c.description;
      const types = [...d.types.keys(), ...d.errors.keys()].map((wire) => escaped(d, wire));
      const errors = [...d.errors.keys()].map((wire) => escaped(d, wire));
      const pairs: string[] = [];
      for (const [a, b] of [
        ["TS", "JS"],
        ["TSC", "JSC"],
        ["TS", "TSC"],
      ]) {
        const provider = a === "TS" && b === "JS" ? [`${d.name}Provider`] : [];
        for (const t of [...types, d.name, ...provider]) pairs.push(`Equal<${a}.${t}, ${b}.${t}>`);
        const values = a === "TS" && b === "TSC" ? errors : [...errors, d.name];
        for (const v of values) pairs.push(`Equal<typeof ${a}.${v}, typeof ${b}.${v}>`);
      }
      const text = [
        `import type * as TS from "./ts/${c.stem}.caravan.js";`,
        `import type * as JS from "./js/${c.stem}.caravan.js";`,
        `import type * as TSC from "./ts-caller/${c.stem}.caravan.js";`,
        `import type * as JSC from "./js-caller/${c.stem}.caravan.js";`,
        "type Equal<X, Y> = (<T>() => T extends X ? 1 : 2) extends <T>() => T extends Y ? 1 : 2 ? true : false;",
        `export const agree: [${pairs.map(() => "true").join(", ")}] = [${pairs.map(() => "true").join(", ")}];`,
        `export type Pairs = [${pairs.join(", ")}];`,
        `export const checked: Pairs = agree;`,
        "",
      ].join("\n");
      writeFileSync(join(dir, c.name, "compare.ts"), text);
      files.push(join(c.name, "compare.ts"));
    }
    strictConfig(dir, files);
    const run = tsc(dir);
    assert.equal(run.status, 0, run.stdout + run.stderr);
  });

  test("the JavaScript modules of the collision descriptions pass strict checkJs", () => {
    const files = cases
      .filter((c) => c.name.startsWith("collision-"))
      .flatMap((c) => ["js", "js-caller"].map((variant) => join(c.name, variant, `${c.stem}.caravan.js`)));
    strictConfig(dir, files);
    const config = JSON.parse(readFileSync(join(dir, "tsconfig.json"), "utf8")) as { compilerOptions: Record<string, unknown> };
    Object.assign(config.compilerOptions, { allowJs: true, checkJs: true });
    writeFileSync(join(dir, "tsconfig.json"), JSON.stringify(config, null, 2) + "\n");
    const run = tsc(dir);
    assert.equal(run.status, 0, run.stdout + run.stderr);
  });

  test("the forms carry the same contract, and each its own pin", async () => {
    const { wagonInternals } = await loadDist<typeof Wagons>("wagon.js");
    for (const c of cases) {
      const contracts: unknown[] = [];
      for (const variant of VARIANTS) {
        const ext = variant.dir.startsWith("ts") ? "ts" : "js";
        const module = (await import(pathToFileURL(join(dir, c.name, variant.dir, `${c.stem}.caravan.${ext}`)).href)) as Record<string, unknown>;
        const d = c.description;
        assert.deepEqual(Object.keys(module).sort(), [d.name, ...[...d.errors.keys()].map((w) => escaped(d, w))].sort(), c.name);
        const value = module[d.name];
        const seen = wagonInternals(value);
        assert.ok(seen !== undefined, `${c.name}: the value is not a wagon`);
        assert.ok(Object.isFrozen(value));
        assert.deepEqual(Object.keys(value as object), []);
        assert.equal(seen.caller, variant.dir.endsWith("caller"));
        assert.equal(Object.prototype.toString.call(value), seen.caller ? "[object Caller]" : "[object Wagon]");
        assert.equal(seen.form, ext);
        assert.equal(seen.path, `${c.stem}.interface.json`);
        assert.equal(seen.description.digest, d.digest);
        assert.deepEqual([...seen.errors.keys()], [...d.errors.keys()]);
        for (const [code, cls] of seen.errors) assert.equal(cls, module[escaped(d, code)]);
        contracts.push(seen.contract);
      }
      for (const contract of contracts.slice(1)) assert.deepEqual(contract, contracts[0], c.name);
    }
  });

  test("generating again gives the same bytes and touches nothing", () => {
    const before = snapshot(dir);
    for (const c of cases) {
      for (const variant of VARIANTS) {
        const run = cli(dir, ["generate", ...variant.flags, join(c.name, variant.dir, `${c.stem}.interface.json`)]);
        assert.equal(run.status, 0, run.stderr);
      }
      for (const form of ["ts", "js", "mjs"] as const) {
        for (const caller of [false, true]) {
          const once = generateModule(c.description, c.description.digest, `${c.stem}.interface.json`, { form, caller });
          const twice = generateModule(c.description, c.description.digest, `${c.stem}.interface.json`, { form, caller });
          assert.deepEqual(once, twice);
          for (const file of once) assert.ok(!file.text.includes("\r"));
        }
      }
    }
    assert.deepEqual(snapshot(dir), before);
  });
});

describe("names", () => {
  const text = (name: string, dir = "ts", ext = "ts"): string => {
    const c = cases.find((k) => k.name === name)!;
    return readFileSync(join(dir_(), name, dir, `${c.stem}.caravan.${ext}`), "utf8");
  };
  const dir_ = (): string => dir;

  test("the module's head is the marker", () => {
    const lines = text("canonical-comments").split("\n");
    assert.deepEqual(lines.slice(0, 3), [
      "// Generated by caravan-rpc. Do not edit; run: caravan-rpc generate comments.interface.json",
      'import * as $ from "caravan-rpc/generated";',
      'const $pin = $.wagon("ts", "comments.interface.json", "Comments", "1.4.0", "sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440");',
    ]);
    assert.match(text("canonical-comments", "js-caller", "js"), /^const \$pin = \$\.caller\("js", "comments\.interface\.json"/m);
    const dts = text("canonical-comments", "js", "d.ts");
    assert.doesNotMatch(dts, /\$pin|\$\.wagon\(|\$\.caller\(/);
  });

  test("escapes: Object.prototype, then, the interface's names and built-ins", () => {
    const billing = text("collision-Billing");
    for (const method of ["constructor_()", "then_(args?:", "toString_()", "hasOwnProperty_(args:", "valueOf_(args?:", "get(args:"]) {
      assert.ok(billing.includes(`  ${method}`), method);
    }
    assert.ok(billing.includes("export interface Billing_ {\n  then: string;\n}"));
    assert.ok(billing.includes('export class BillingProvider_ extends $.RpcDeclaredError<"BillingProvider", Billing_> {\n  static override readonly code = "BillingProvider";'));
    assert.ok(billing.includes('export class Error extends $.RpcDeclaredError<"Error"> {'));
    assert.ok(billing.includes("hasOwnProperty_(args: { constructor: string })"));
    assert.ok(billing.includes("data: globalThis.Uint8Array;"));
    assert.ok(billing.includes("kinds: globalThis.Record<string, Record>;"));
    assert.ok(billing.includes("globalThis.Promise<"));
    assert.ok(billing.includes('["__proto__"]: 1'));
    assert.ok(text("collision-Record").includes("get(): Promise<globalThis.Record<string, Uint8Array | null> | null>;"));
    assert.ok(text("collision-Promise").includes("get(): globalThis.Promise<Record<string, Uint8Array | null> | null>;"));
    assert.ok(text("collision-Uint8Array").includes("Record<string, globalThis.Uint8Array | null>"));
  });

  test("a map default keeps __proto__ as a member, and \"10\" before \"2\"", async () => {
    const { wagonInternals } = await loadDist<typeof Wagons>("wagon.js");
    const module = (await import(pathToFileURL(join(dir, "collision-Billing", "js", "collision-billing.caravan.js")).href)) as Record<string, unknown>;
    const seen = wagonInternals(module["Billing"])!;
    const then = seen.description.methods.find((m) => m.name === "then")!;
    const value = then.params[0]!.default as Record<string, unknown>;
    assert.equal(Object.getPrototypeOf(value), null);
    assert.deepEqual(Object.entries(value).sort(), [
      ["10", 2],
      ["2", 3],
      ["__proto__", 1],
    ]);
    assert.match(text("canonical-map-keys-integer-like"), /"10": 1,\n *"2": 2/);
  });
});

describe("types", () => {
  const body = (from: string): string => `
import type * as $ from "caravan-rpc/generated";
import { Comments, type CommentsProvider, NotFound, RateLimited } from "./${from}/comments.caravan.js";
import { Comments as CommentsCaller } from "./${from}-caller/comments.caravan.js";
import type { Sample } from "../canonical-map-keys-integer-like/${from}/map-keys-integer-like.caravan.js";

declare const api: Comments;
declare const sample: Sample;

export async function calls(): Promise<void> {
  await api.getThread({ id: "c1" });
  await api.getThread({ id: "c1", depth: undefined });
  await api.getThread({ id: "c1", depth: 2 });
  // @ts-expect-error a required argument cannot be undefined
  await api.getThread({ id: undefined });
  // @ts-expect-error an unknown key is refused
  await api.getThread({ id: "c1", deep: 2 });
  // @ts-expect-error a required argument cannot be left out
  await api.postComment({ body: "hi" });
  const posted = await api.postComment({ body: "hi", parentId: null });
  const edited: string | null | undefined = posted.editedBy;
  await api.deleteComment({ id: edited ?? posted.id });
  await sample.set();
  await sample.set({});
  await sample.set({ value: { "2": 1 } });
}

export const provider: CommentsProvider = {
  deleteComment() {},
  getThread(args) {
    const depth: number = args.depth;
    return depth > 0 ? null : null;
  },
  async postComment(args) {
    const status: "hidden" | "visible" = args.status;
    return { body: args.body, id: "1", parentId: args.parentId, replies: [], status };
  },
};

// @ts-expect-error a provider implements every method
export const incomplete: CommentsProvider = { deleteComment() {} };

function provide<T, P>(wagon: $.Wagon<T, P>, implementation: P): void {
  void wagon;
  void implementation;
}
function call<T>(wagon: $.Caller<T>): T | undefined {
  void wagon;
  return undefined;
}
provide(Comments, provider);
// @ts-expect-error a caller's module cannot be provided
provide(CommentsCaller, provider);
call(Comments);
call(CommentsCaller);
// @ts-expect-error one wagon is not another
export const other: $.Caller<Sample> = Comments;

export const errors: $.RpcRemoteError[] = [
  new NotFound(),
  new NotFound("gone"),
  new RateLimited("slow down", { details: { waitMs: 250 } }),
];
// @ts-expect-error an error declared with details needs them
new RateLimited("slow down");
// @ts-expect-error an error declared without details takes none
new NotFound("gone", { details: 1 });
export const code: "NotFound" = new NotFound().code;
export const details: { waitMs: number } = new RateLimited("x", { details: { waitMs: 1 } }).details;
`;

  test("callers may leave defaulted arguments out; providers receive them; the rest is refused", () => {
    const files: string[] = [];
    for (const from of ["ts", "js"]) {
      const path = join(dir, "canonical-comments", `types-${from}.ts`);
      writeFileSync(path, body(from));
      files.push(path);
    }
    strictConfig(dir, files);
    const run = tsc(dir);
    assert.equal(run.status, 0, run.stdout + run.stderr);
  });
});
