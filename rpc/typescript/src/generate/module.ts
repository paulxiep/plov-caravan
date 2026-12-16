// The text of a generated module, from one read description.
//
// One model gives every output form, so a `.ts` module and a `.js` module
// with its `.d.ts` state the same types and carry the same contract. The text
// depends on the description, its file name and the options alone: no clock,
// environment or iteration order reaches it, so generating twice gives the
// same bytes.
//
// Names. Methods, parameters and struct fields are written in their camelCase
// forms (wire/interface.md §7); the wire keeps the description's names. A
// method whose camelCase form is a member of Object.prototype or `then` gets
// a trailing `_`. A named type or declared error called like the interface or
// its provider type gets one too. Parameters and fields keep their camelCase
// forms whatever they are: they are data. A method called `new` is written
// `"new"(…)` in an interface, where `new(…)` would be a construct signature.
// Where a named type or error is called `Promise`, `Record` or `Uint8Array`,
// the module writes the built-in as `globalThis.Promise` and so on. The
// module's own names begin with `$`, which no name of a description can.

import type { Description, Method, Type } from "../description/model.ts";
import { descriptionJson, renderValue } from "../description/writer.ts";
import { camelCase, methodName } from "../names.ts";
import { firstLine, type OutputForm } from "./command.ts";

export type { OutputForm } from "./command.ts";

export interface ModuleOptions {
  readonly form: OutputForm;
  /** A module that can only call: `$.caller` instead of `$.wagon`, and no provider type. */
  readonly caller: boolean;
}

/** One file of a generated module: the suffix after the description's stem, and its text. */
export interface OutputFile {
  readonly suffix: ".caravan.ts" | ".caravan.js" | ".caravan.d.ts" | ".caravan.mjs" | ".caravan.d.mts";
  readonly text: string;
}

export const DESCRIPTION_SUFFIX = ".interface.json";

/** The file names of each output form, after the description's stem: the module first. */
export const OUTPUT_SUFFIXES: Readonly<Record<OutputForm, readonly OutputFile["suffix"][]>> = {
  ts: [".caravan.ts"],
  js: [".caravan.js", ".caravan.d.ts"],
  mjs: [".caravan.mjs", ".caravan.d.mts"],
};

/** The form a module's marker states: a JavaScript module states "js" whether it is .js or .mjs. */
export function markerForm(form: OutputForm): "ts" | "js" {
  return form === "ts" ? "ts" : "js";
}

const BUILTINS = ["Promise", "Record", "Uint8Array"] as const;
type Builtin = (typeof BUILTINS)[number];

class Module {
  private readonly d: Description;
  private readonly digest: string;
  private readonly file: string;
  private readonly options: ModuleOptions;
  /** The interface's type and value. */
  private readonly api: string;
  /** The provider's type. */
  private readonly provider: string;
  /** The name in code of each named type and declared error, by wire name. */
  private readonly names = new Map<string, string>();
  private readonly builtin: Record<Builtin, string>;

  constructor(d: Description, digest: string, file: string, options: ModuleOptions) {
    this.d = d;
    this.digest = digest;
    this.file = file;
    this.options = options;
    this.api = d.name;
    this.provider = `${d.name}Provider`;
    for (const wire of [...d.types.keys(), ...d.errors.keys()]) {
      this.names.set(wire, wire === this.api || wire === this.provider ? `${wire}_` : wire);
    }
    const taken = new Set([this.api, this.provider, ...this.names.values()]);
    this.builtin = Object.fromEntries(BUILTINS.map((b) => [b, taken.has(b) ? `globalThis.${b}` : b])) as Record<Builtin, string>;
  }

  // ----- types -----

  private type(t: Type): string {
    let text: string;
    switch (t.kind) {
      case "boolean":
        text = "boolean";
        break;
      case "integer":
      case "number":
        text = "number";
        break;
      case "string":
        text = "string";
        break;
      case "bytes":
        text = this.builtin.Uint8Array;
        break;
      case "list": {
        const items = this.type(t.items);
        text = t.items.nullable ? `(${items})[]` : `${items}[]`;
        break;
      }
      case "map":
        text = `${this.builtin.Record}<string, ${this.type(t.values)}>`;
        break;
      case "ref":
        text = this.names.get(t.name)!;
        break;
    }
    return t.nullable ? `${text} | null` : text;
  }

  private namedTypes(): string[] {
    const blocks: string[] = [];
    for (const [wire, named] of this.d.types) {
      const name = this.names.get(wire)!;
      if (named.kind === "enum") {
        blocks.push(`export type ${name} = ${named.values.map((v) => JSON.stringify(v)).join(" | ")};`);
      } else if (named.fields.length === 0) {
        blocks.push(`export interface ${name} {}`);
      } else {
        const fields = named.fields.map(
          (f) => `  ${camelCase(f.name)}${f.required ? "" : "?"}: ${this.type(f.schema)};`,
        );
        blocks.push([`export interface ${name} {`, ...fields, "}"].join("\n"));
      }
    }
    return blocks;
  }

  // ----- declared errors -----

  private errorClass(wire: string, declaration: "ts" | "js" | "d.ts"): string {
    const name = this.names.get(wire)!;
    const code = JSON.stringify(wire);
    // JSDoc marks the override for checkJs with noImplicitOverride.
    if (declaration === "js") return `export class ${name} extends $.RpcDeclaredError {\n  /** @override */\n  static code = ${code};\n}`;
    const details = this.d.errors.get(wire)!.details;
    const args = details === undefined ? code : `${code}, ${this.type(details)}`;
    const head = `export ${declaration === "d.ts" ? "declare " : ""}class ${name} extends $.RpcDeclaredError<${args}> {`;
    const member = declaration === "d.ts" ? `  static readonly code: ${code};` : `  static override readonly code = ${code};`;
    return [head, member, "}"].join("\n");
  }

  // ----- the interface -----

  private signature(method: Method, provider: boolean): string {
    const result = method.result === undefined ? "void" : this.type(method.result);
    const returns = provider ? `${result} | ${this.builtin.Promise}<${result}>` : `${this.builtin.Promise}<${result}>`;
    // In an interface `new(` begins a construct signature: the method is written "new"(.
    const name = methodName(method.name) === "new" ? JSON.stringify("new") : methodName(method.name);
    if (method.params.length === 0) return `  ${name}(): ${returns};`;
    const params = method.params.map((p) => {
      const type = this.type(p.schema);
      return p.hasDefault && !provider ? `${camelCase(p.name)}?: ${type} | undefined` : `${camelCase(p.name)}: ${type}`;
    });
    const optional = !provider && method.params.every((p) => p.hasDefault) ? "?" : "";
    return `  ${name}(args${optional}: { ${params.join("; ")} }): ${returns};`;
  }

  private interfaceBlock(name: string, provider: boolean): string {
    const methods = this.d.methods.map((m) => this.signature(m, provider));
    return methods.length === 0 ? `export interface ${name} {}` : [`export interface ${name} {`, ...methods, "}"].join("\n");
  }

  private valueType(): string {
    return this.options.caller ? `$.Caller<${this.api}>` : `$.Wagon<${this.api}, ${this.provider}>`;
  }

  private contract(): string {
    // A `__proto__` key in an object literal would set the prototype: it is
    // written computed, which defines an own member.
    return renderValue(descriptionJson(this.d), 0, (key) => (key === "__proto__" ? '["__proto__"]' : JSON.stringify(key)));
  }

  private value(declaration: "ts" | "js"): string {
    const classes = [...this.d.errors.keys()].map((wire) => this.names.get(wire)!).join(", ");
    if (declaration === "js") return `export const ${this.api} = $pin([${classes}], ${this.contract()});`;
    return `export const ${this.api}: ${this.valueType()} = $pin([${classes}], ${this.contract()});`;
  }

  // ----- the files -----

  private line(): string {
    return firstLine(this.file, this.options.form, this.options.caller ? "caller" : "wagon");
  }

  private head(): string {
    const pin = this.options.caller ? "caller" : "wagon";
    const form = markerForm(this.options.form);
    const args = [form, this.file, this.d.name, this.d.version, this.digest].map((s) => JSON.stringify(s)).join(", ");
    return [this.line(), 'import * as $ from "caravan-rpc/generated";', `const $pin = $.${pin}(${args});`].join("\n");
  }

  private interfaces(): string[] {
    const blocks = [this.interfaceBlock(this.api, false)];
    if (!this.options.caller) blocks.push(this.interfaceBlock(this.provider, true));
    return blocks;
  }

  files(): OutputFile[] {
    const errors = (declaration: "ts" | "js" | "d.ts"): string[] =>
      [...this.d.errors.keys()].map((wire) => this.errorClass(wire, declaration));
    const [module, declarations] = OUTPUT_SUFFIXES[this.options.form];
    if (this.options.form === "ts") {
      const blocks = [this.head(), ...this.namedTypes(), ...errors("ts"), ...this.interfaces(), this.value("ts")];
      return [{ suffix: module!, text: blocks.join("\n\n") + "\n" }];
    }
    // .mjs and .d.mts are the bytes of .js and .d.ts but for the first line.
    const js = [this.head(), ...errors("js"), this.value("js")];
    const dts = [
      `${this.line()}\nimport * as $ from "caravan-rpc/generated";`,
      ...this.namedTypes(),
      ...errors("d.ts"),
      ...this.interfaces(),
      `export declare const ${this.api}: ${this.valueType()};`,
    ];
    return [
      { suffix: module!, text: js.join("\n\n") + "\n" },
      { suffix: declarations!, text: dts.join("\n\n") + "\n" },
    ];
  }
}

/**
 * The files of the module generated from `description`, whose bytes have
 * `digest` and whose file name (without a directory) is `file`.
 */
export function generateModule(description: Description, digest: string, file: string, options: ModuleOptions): OutputFile[] {
  return new Module(description, digest, file, options).files();
}
