// Step 4 of reading: the meaning (wire/interface.md §3, §4, §7, §12, §13).
// Only the rule name is binding here; the position points at the value that
// states the fault.

import { camelCase } from "../names.ts";
import { at, type Diagnostic, type Rule } from "./diagnostic.ts";
import { type Description, type JsonValue, MAX_SAFE_INTEGER, type Type } from "./model.ts";
import type { Located } from "./structure.ts";
import { spellString } from "./text.ts";

const BASE64 = /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;
const BASE64_DIGITS = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

/** Padded standard base64 in its one spelling: the unused low bits of the last digit are zero. */
function isPaddedBase64(text: string): boolean {
  if (!BASE64.test(text)) return false;
  if (text.endsWith("==")) return (BASE64_DIGITS.indexOf(text[text.length - 3]!) & 0x0f) === 0;
  if (text.endsWith("=")) return (BASE64_DIGITS.indexOf(text[text.length - 2]!) & 0x03) === 0;
  return true;
}

/** Every reference a type holds directly: through lists and maps, not through named types. */
function* references(schema: Type): Generator<Extract<Type, { kind: "ref" }>> {
  let t = schema;
  while (t.kind === "list" || t.kind === "map") t = t.kind === "list" ? t.items : t.values;
  if (t.kind === "ref") yield t;
}

function* typesOf(description: Description): Generator<Type> {
  for (const method of description.methods) {
    for (const param of method.params) yield param.schema;
    if (method.result !== undefined) yield method.result;
  }
  for (const declared of description.errors.values()) if (declared.details !== undefined) yield declared.details;
  for (const named of description.types.values()) {
    if (named.kind === "struct") for (const field of named.fields) yield field.schema;
  }
}

const isObject = (value: JsonValue): value is { readonly [key: string]: JsonValue } =>
  typeof value === "object" && value !== null && !Array.isArray(value);

class Checker {
  private readonly located: Located;
  private readonly d: Description;

  constructor(located: Located) {
    this.located = located;
    this.d = located.description;
  }

  private fail(value: object, rule: Rule, expected: string, message: string): Diagnostic {
    return at(this.located.bytes, this.located.offsets.get(value) ?? 0, rule, expected, message);
  }

  run(): void {
    this.duplicateNames();
    this.dangling();
    this.structFields();
    this.camelCollisions();
    this.requiredCycles();
    this.unused();
    this.defaults();
  }

  private duplicateNames(): void {
    const seen = new Set<string>();
    for (const method of this.d.methods) {
      if (seen.has(method.name)) {
        throw this.fail(method, "duplicate-name", "a unique method name", `two methods are called ${method.name}; rename one`);
      }
      seen.add(method.name);
    }
    for (const method of this.d.methods) {
      const names = new Set<string>();
      for (const param of method.params) {
        if (names.has(param.name)) {
          throw this.fail(
            param,
            "duplicate-name",
            "a unique parameter name",
            `method ${method.name} has two parameters called ${param.name}; rename one`,
          );
        }
        names.add(param.name);
      }
    }
    for (const [name, declared] of this.d.errors) {
      if (this.d.types.has(name)) {
        throw this.fail(
          declared,
          "duplicate-name",
          "a name that is not a named type",
          `${name} is both a declared error and a named type; rename one`,
        );
      }
    }
  }

  private camelCollisions(): void {
    const check = (values: readonly { readonly name: string }[], what: string): void => {
      const forms = new Map<string, string>();
      for (const value of values) {
        const form = camelCase(value.name);
        const other = forms.get(form);
        if (other !== undefined) {
          throw this.fail(
            value,
            "camel-collision",
            `a name whose camelCase form is not ${form}`,
            `${what} ${other} and ${value.name} have one camelCase form, ${form}; rename one`,
          );
        }
        forms.set(form, value.name);
      }
    };
    check(this.d.methods, "methods");
    for (const method of this.d.methods) check(method.params, `parameters of method ${method.name}:`);
    for (const [name, named] of this.d.types) if (named.kind === "struct") check(named.fields, `fields of struct ${name}:`);
  }

  private dangling(): void {
    for (const schema of typesOf(this.d)) {
      for (const ref of references(schema)) {
        if (!this.d.types.has(ref.name)) {
          throw this.fail(
            ref,
            "dangling-reference",
            "the name of a $defs entry",
            `"#/$defs/${ref.name}" names no entry of "$defs"; declare ${ref.name} or correct the reference`,
          );
        }
      }
    }
    for (const method of this.d.methods) {
      for (const error of method.errors) {
        if (!this.d.errors.has(error)) {
          throw this.fail(
            method,
            "dangling-error",
            "the name of a declared error",
            `method ${method.name} lists ${error}, which "errors" does not declare; declare it or remove it`,
          );
        }
      }
    }
  }

  private structFields(): void {
    for (const { struct, entry, offset } of this.located.unknownRequired) {
      throw at(
        this.located.bytes,
        offset,
        "unknown-required",
        "a field of the struct",
        `"required" of struct ${struct} lists ${spellString(entry)}, which it has no field for; remove it or add the field`,
      );
    }
    for (const [name, named] of this.d.types) {
      if (named.kind !== "struct") continue;
      for (const field of named.fields) {
        if (!field.required && !field.schema.nullable) {
          throw this.fail(
            field,
            "omittable-not-nullable",
            "a nullable type",
            `field ${field.name} of struct ${name} may be left out, so its type must be nullable; ` +
              'make it nullable or list it in "required"',
          );
        }
      }
    }
  }

  // A cycle of required, non-null struct references has no finite value.
  private requiredCycles(): void {
    const types = this.d.types;
    const edges = new Map<string, string[]>();
    for (const [name, named] of types) {
      if (named.kind !== "struct") continue;
      const targets: string[] = [];
      for (const field of named.fields) {
        const t = field.schema;
        if (field.required && t.kind === "ref" && !t.nullable && types.get(t.name)?.kind === "struct") targets.push(t.name);
      }
      edges.set(name, targets);
    }
    const state = new Map<string, "open" | "done">();
    const visit = (name: string, path: string[]): void => {
      state.set(name, "open");
      path.push(name);
      for (const target of edges.get(name) ?? []) {
        if (state.get(target) === "open") {
          const cycle = [...path.slice(path.indexOf(target)), target];
          throw this.fail(
            types.get(target)!,
            "required-cycle",
            "a list, a map or a nullable reference in the cycle",
            `${cycle.join(" -> ")} is a cycle of required, non-null fields, so it has no finite value; ` +
              "make one field nullable or a list",
          );
        }
        if (!state.has(target)) visit(target, path);
      }
      path.pop();
      state.set(name, "done");
    };
    for (const name of edges.keys()) if (!state.has(name)) visit(name, []);
  }

  private unused(): void {
    const reached = new Set<string>();
    const pending: Type[] = [];
    for (const method of this.d.methods) {
      for (const param of method.params) pending.push(param.schema);
      if (method.result !== undefined) pending.push(method.result);
    }
    for (const declared of this.d.errors.values()) if (declared.details !== undefined) pending.push(declared.details);
    while (pending.length > 0) {
      for (const ref of references(pending.pop()!)) {
        const named = this.d.types.get(ref.name);
        if (reached.has(ref.name) || named === undefined) continue;
        reached.add(ref.name);
        if (named.kind === "struct") for (const field of named.fields) pending.push(field.schema);
      }
    }
    for (const [name, named] of this.d.types) {
      if (!reached.has(name)) {
        throw this.fail(
          named,
          "unused-type",
          `no ${spellString(name)}`,
          `named type ${name} is used by no method or declared error; remove it`,
        );
      }
    }
    const listed = new Set(this.d.methods.flatMap((method) => method.errors));
    for (const [name, declared] of this.d.errors) {
      if (!listed.has(name)) {
        throw this.fail(
          declared,
          "unused-error",
          `no ${spellString(name)}`,
          `declared error ${name} is listed by no method; remove it or list it`,
        );
      }
    }
  }

  private defaults(): void {
    for (const method of this.d.methods) {
      for (const param of method.params) {
        if (!param.hasDefault) continue;
        const problem = invalidValue(this.d, param.default, param.schema);
        if (problem !== undefined) {
          throw at(
            this.located.bytes,
            this.located.defaultOffsets.get(param) ?? this.located.offsets.get(param) ?? 0,
            "default-invalid",
            "a value of the parameter's type",
            `the default of parameter ${param.name} of method ${method.name} is ${problem}; give a value of the parameter's type`,
          );
        }
      }
    }
  }
}

/** Why `value` is not a value of `schema` in `description`, or undefined when it is. */
function invalidValue(description: Description, value: JsonValue, schema: Type): string | undefined {
  if (value === null) return schema.nullable ? undefined : "null, which the type does not allow";
  switch (schema.kind) {
    case "boolean":
      return typeof value === "boolean" ? undefined : "not a boolean";
    case "integer":
      if (typeof value !== "number") return "not an integer";
      if (!Number.isInteger(value)) return "not a whole number";
      return Math.abs(value) > MAX_SAFE_INTEGER ? "an integer outside ±9007199254740991" : undefined;
    case "number":
      return typeof value === "number" ? undefined : "not a number";
    case "string":
      return typeof value === "string" ? undefined : "not a string";
    case "bytes":
      if (typeof value !== "string") return "not a string";
      return isPaddedBase64(value) ? undefined : "not padded standard base64";
    case "list": {
      if (!Array.isArray(value)) return "not a list";
      for (const item of value as readonly JsonValue[]) {
        const problem = invalidValue(description, item, schema.items);
        if (problem !== undefined) return `a list holding a value that is ${problem}`;
      }
      return undefined;
    }
    case "map": {
      if (!isObject(value)) return "not an object";
      for (const [key, item] of Object.entries(value)) {
        const problem = invalidValue(description, item, schema.values);
        if (problem !== undefined) return `a map whose value ${spellString(key)} is ${problem}`;
      }
      return undefined;
    }
    case "ref": {
      const named = description.types.get(schema.name);
      if (named === undefined) return `a value of ${schema.name}, which names no named type`;
      if (named.kind === "enum") {
        return typeof value === "string" && named.values.includes(value) ? undefined : `not a value of enum ${schema.name}`;
      }
      if (!isObject(value)) return `not an object of struct ${schema.name}`;
      for (const key of Object.keys(value)) {
        if (!named.fields.some((field) => field.name === key)) return `a ${schema.name} with an unknown field ${spellString(key)}`;
      }
      for (const field of named.fields) {
        if (!Object.hasOwn(value, field.name)) {
          if (field.required) return `a ${schema.name} without its required field ${field.name}`;
          continue;
        }
        const problem = invalidValue(description, value[field.name]!, field.schema);
        if (problem !== undefined) return `a ${schema.name} whose field ${field.name} is ${problem}`;
      }
      return undefined;
    }
  }
}

/** Step 4: throws the `Diagnostic` of a meaning fault, if any. */
export function checkMeaning(located: Located): void {
  new Checker(located).run();
}
