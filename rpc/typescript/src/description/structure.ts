// Step 3 of reading: the structure (wire/interface.md §3, §4, §12, §13; schema/interface.json).
//
// Turns the JSON value of a file already in the accepted form into the model,
// refusing with the step's rules what the schema refuses, the version grammar
// in full included. What only step 4 can judge is kept beside the model, with
// where each value was stated.

import type { JsonNode, JsonObject, JsonString } from "../json.ts";
import { at, type Diagnostic, type Rule } from "./diagnostic.ts";
import { member } from "./form.ts";
import {
  type DeclaredError,
  type Description,
  type Field,
  FORMAT,
  isMemberName,
  isTypeName,
  isVersion,
  type JsonValue,
  type Method,
  type NamedType,
  type Param,
  SCHEMA_VERSION,
  type Type,
} from "./model.ts";
import { spellString } from "./text.ts";

const REF_PREFIX = "#/$defs/";

const TOP_MEMBERS = ["$defs", "errors", "format", "methods", "name", "schemaVersion", "version"];
const METHOD_MEMBERS = ["errors", "name", "params", "result"];
const PARAM_MEMBERS = ["default", "name", "schema"];
const ERROR_MEMBERS = ["details"];
const STRUCT_MEMBERS = ["additionalProperties", "properties", "required", "type"];
const ENUM_MEMBERS = ["enum", "type"];
const SCALAR_TYPES = new Set(["boolean", "integer", "number", "string"]);

/** The model of a file, with what step 4 needs to know about where things are. */
export interface Located {
  readonly description: Description;
  readonly bytes: Uint8Array;
  /** Offset of the first byte of the value that stated a model value. */
  readonly offsets: WeakMap<object, number>;
  /** Each `required` entry naming no field: its struct, the entry, its offset. */
  readonly unknownRequired: readonly { struct: string; entry: string; offset: number }[];
  /** Offset of each parameter's default. */
  readonly defaultOffsets: WeakMap<Param, number>;
}

/** The JSON value a node states; objects have no prototype. */
function jsonValue(node: JsonNode): JsonValue {
  switch (node.kind) {
    case "object": {
      const out: Record<string, JsonValue> = Object.create(null);
      for (const m of node.members) out[m.key.value] = jsonValue(m.value);
      return out;
    }
    case "array":
      return node.items.map(jsonValue);
    default:
      return node.value;
  }
}

function kindName(node: JsonNode): string {
  if (node.kind === "literal") return node.value === null ? "null" : "a boolean";
  return { object: "an object", array: "a list", string: "a string", number: "a number" }[node.kind];
}

const isString = (node: JsonNode | undefined, text: string): boolean =>
  node !== undefined && node.kind === "string" && node.value === text;

class Builder {
  readonly offsets = new WeakMap<object, number>();
  readonly unknownRequired: { struct: string; entry: string; offset: number }[] = [];
  readonly defaultOffsets = new WeakMap<Param, number>();
  private readonly bytes: Uint8Array;

  constructor(bytes: Uint8Array) {
    this.bytes = bytes;
  }

  // ----- diagnostics -----

  fail(node: JsonNode | number, rule: Rule, expected: string, message: string): Diagnostic {
    return at(this.bytes, typeof node === "number" ? node : node.start, rule, expected, message);
  }

  wantObject(node: JsonNode, what: string): asserts node is JsonObject {
    if (node.kind !== "object") throw this.fail(node, "member-type", "an object", `${what} is an object, not ${kindName(node)}`);
  }

  wantList(node: JsonNode, what: string): asserts node is Extract<JsonNode, { kind: "array" }> {
    if (node.kind !== "array") throw this.fail(node, "member-type", "a list", `${what} is a list, not ${kindName(node)}`);
  }

  wantString(node: JsonNode, what: string): string {
    if (node.kind !== "string") throw this.fail(node, "member-type", "a string", `${what} is a string, not ${kindName(node)}`);
    return node.value;
  }

  // The members of an object, refusing one the format does not define here, or a missing one.
  members(node: JsonObject, allowed: readonly string[], required: readonly string[], what: string): Map<string, JsonNode> {
    const found = new Map<string, JsonNode>();
    for (const m of node.members) {
      const key = m.key.value;
      if (!allowed.includes(key)) {
        throw this.fail(
          m.key,
          "unknown-member",
          "one of " + allowed.map(spellString).join(", "),
          `${what} has no member ${spellString(key)}; remove it`,
        );
      }
      found.set(key, m.value);
    }
    for (const key of required) {
      if (!found.has(key)) {
        throw this.fail(node, "missing-member", spellString(key), `${what} needs a member ${spellString(key)}; add it`);
      }
    }
    return found;
  }

  typeName(node: JsonNode, what: string): string {
    const text = this.wantString(node, what);
    if (!isTypeName(text)) {
      throw this.fail(
        node,
        "name-pattern",
        "^[A-Z][A-Za-z0-9]*$",
        `${what} ${spellString(text)} does not match ^[A-Z][A-Za-z0-9]*$; rename it`,
      );
    }
    return text;
  }

  memberName(node: JsonNode, what: string): string {
    const text = this.wantString(node, what);
    if (!isMemberName(text)) {
      throw this.fail(
        node,
        "name-pattern",
        "^[a-z][a-z0-9_]*$",
        `${what} ${spellString(text)} does not match ^[a-z][a-z0-9_]*$; rename it`,
      );
    }
    return text;
  }

  note<T extends object>(value: T, node: JsonNode): T {
    this.offsets.set(value, node.start);
    return value;
  }

  // ----- the top level -----

  description(root: JsonNode): Description {
    this.wantObject(root, "the description");
    const top = this.members(root, TOP_MEMBERS, ["format", "methods", "name", "schemaVersion", "version"], "the description");
    for (const [key, constant] of [
      ["format", FORMAT],
      ["schemaVersion", SCHEMA_VERSION],
    ] as const) {
      const node = top.get(key)!;
      if (!isString(node, constant)) {
        throw this.fail(
          node,
          "format-value",
          spellString(constant),
          `${spellString(key)} is ${spellString(constant)} in this format; write that`,
        );
      }
    }
    const name = this.typeName(top.get("name")!, "the interface name");
    const versionNode = top.get("version")!;
    const version = this.wantString(versionNode, '"version"');
    if (!isVersion(version)) {
      throw this.fail(
        versionNode,
        "version-grammar",
        "M.n.p",
        `"version" ${spellString(version)} is not M.n.p: three components of ASCII digits, ` +
          "no leading zero on a component of more than one digit, each at most 9007199254740991",
      );
    }

    const types = new Map<string, NamedType>();
    const defs = top.get("$defs");
    if (defs !== undefined) {
      this.wantObject(defs, '"$defs"');
      for (const m of defs.members) {
        const typeName = this.typeName(m.key, "a named type name");
        types.set(typeName, this.note(this.namedType(m.value, typeName), m.key));
      }
    }

    const errors = new Map<string, DeclaredError>();
    const errorsNode = top.get("errors");
    if (errorsNode !== undefined) {
      this.wantObject(errorsNode, 'the top-level "errors"');
      for (const m of errorsNode.members) {
        const errorName = this.typeName(m.key, "a declared error name");
        errors.set(errorName, this.note(this.declaredError(m.value, errorName), m.key));
      }
    }

    const methodsNode = top.get("methods")!;
    this.wantList(methodsNode, '"methods"');
    const methods = methodsNode.items.map((item) => this.method(item));
    return { name, version, methods, errors, types };
  }

  // ----- methods -----

  method(node: JsonNode): Method {
    this.wantObject(node, "a method");
    const found = this.members(node, METHOD_MEMBERS, ["name", "params"], "a method");
    const name = this.memberName(found.get("name")!, "the method name");
    const where = `method ${name}`;
    const paramsNode = found.get("params")!;
    this.wantList(paramsNode, `"params" of ${where}`);
    const params = paramsNode.items.map((item) => this.param(item, where));
    const resultNode = found.get("result");
    const errorsNode = found.get("errors");
    const errors: string[] = [];
    if (errorsNode !== undefined) {
      this.wantList(errorsNode, `"errors" of ${where}`);
      for (const item of errorsNode.items) errors.push(this.typeName(item, `an error of ${where}`));
    }
    const method: Method =
      resultNode === undefined
        ? { name, params, errors }
        : { name, params, result: this.typeOf(resultNode, `the result of ${where}`), errors };
    return this.note(method, node);
  }

  param(node: JsonNode, where: string): Param {
    this.wantObject(node, `a parameter of ${where}`);
    const found = this.members(node, PARAM_MEMBERS, ["name", "schema"], `a parameter of ${where}`);
    const name = this.memberName(found.get("name")!, `a parameter name of ${where}`);
    const schema = this.typeOf(found.get("schema")!, `parameter ${name} of ${where}`);
    const defaultNode = found.get("default");
    const param: Param = {
      name,
      schema,
      hasDefault: defaultNode !== undefined,
      default: defaultNode === undefined ? null : jsonValue(defaultNode),
    };
    if (defaultNode !== undefined) this.defaultOffsets.set(param, defaultNode.start);
    return this.note(param, node);
  }

  // ----- declared errors and named types -----

  declaredError(node: JsonNode, name: string): DeclaredError {
    this.wantObject(node, `declared error ${name}`);
    const found = this.members(node, ERROR_MEMBERS, [], `declared error ${name}`);
    const details = found.get("details");
    if (details === undefined) return {};
    if (details.kind === "object") {
      const typeNode = member(details, "type");
      if (member(details, "anyOf") !== undefined || typeNode?.kind === "array") {
        throw this.fail(
          details,
          "nullable-details",
          "a details type that is not nullable",
          `the details of ${name} are nullable, but details null means no details; declare a type that is not nullable`,
        );
      }
    }
    return { details: this.typeOf(details, `the details of ${name}`) };
  }

  namedType(node: JsonNode, name: string): NamedType {
    const what = `named type ${name}`;
    if (node.kind !== "object") {
      throw this.fail(node, "named-type-shape", "a struct or an enum", `${what} is a closed struct or a string enum`);
    }
    const keys = new Set(node.members.map((m) => m.key.value));
    const typeNode = member(node, "type");
    if (keys.has("enum") || isString(typeNode, "string")) {
      const found = this.members(node, ENUM_MEMBERS, ["enum", "type"], what);
      const valuesNode = found.get("enum")!;
      this.wantList(valuesNode, `"enum" of ${what}`);
      if (valuesNode.items.length === 0) {
        throw this.fail(valuesNode, "named-type-shape", "a list of strings", `"enum" of ${what} is a non-empty list`);
      }
      const values = valuesNode.items.map((item) => {
        if (item.kind !== "string") throw this.fail(item, "named-type-shape", "a string", `the values of ${what} are strings`);
        return item.value;
      });
      const kind = found.get("type")!;
      if (!isString(kind, "string")) {
        throw this.fail(kind, "named-type-shape", '"string"', `the "type" of enum ${name} is "string"`);
      }
      return { kind: "enum", values };
    }
    if (keys.has("properties") || keys.has("additionalProperties") || isString(typeNode, "object")) {
      const found = this.members(node, STRUCT_MEMBERS, ["additionalProperties", "properties", "type"], what);
      const closed = found.get("additionalProperties")!;
      if (!(closed.kind === "literal" && closed.value === false)) {
        throw this.fail(closed, "named-type-shape", "false", `struct ${name} is closed: write "additionalProperties": false`);
      }
      const kind = found.get("type")!;
      if (!isString(kind, "object")) {
        throw this.fail(kind, "named-type-shape", '"object"', `the "type" of struct ${name} is "object"`);
      }
      const properties = found.get("properties")!;
      this.wantObject(properties, `"properties" of ${what}`);
      const required = new Set<string>();
      const requiredNode = found.get("required");
      if (requiredNode !== undefined) {
        this.wantList(requiredNode, `"required" of ${what}`);
        for (const item of requiredNode.items) {
          const entry = this.memberName(item, `a required field of ${what}`);
          required.add(entry);
          if (member(properties, entry) === undefined) this.unknownRequired.push({ struct: name, entry, offset: item.start });
        }
      }
      const fields = properties.members.map((m) => {
        const fieldName = this.memberName(m.key, `a field name of ${what}`);
        const schema = this.typeOf(m.value, `field ${fieldName} of ${what}`);
        const field: Field = { name: fieldName, schema, required: required.has(fieldName) };
        return this.note(field, m.key);
      });
      return { kind: "struct", fields };
    }
    throw this.fail(node, "named-type-shape", "a struct or an enum", `${what} is a closed struct or a string enum`);
  }

  // ----- types -----

  shape(node: JsonNode, what: string, detail: string): Diagnostic {
    return this.fail(node, "type-shape", "a type", `${what} is not a type of this format: ${detail}`);
  }

  reference(node: JsonNode, what: string, nullable: boolean): Type {
    // A "$ref" is recognized by its key, so a value that is not a string is a
    // value of the wrong JSON type, as anywhere else.
    const text = this.wantString(node, `the "$ref" of ${what}`);
    const name = text.startsWith(REF_PREFIX) ? text.slice(REF_PREFIX.length) : "";
    if (!isTypeName(name)) {
      throw this.fail(
        node,
        "name-pattern",
        "#/$defs/<Name>",
        `the reference ${spellString(text)} of ${what} is not #/$defs/<Name>; refer to a named type`,
      );
    }
    return this.note({ kind: "ref", name, nullable }, node);
  }

  typeOf(node: JsonNode, what: string): Type {
    if (node.kind !== "object") throw this.shape(node, what, `a type is an object, not ${kindName(node)}`);
    const keys = new Set(node.members.map((m) => m.key.value));
    const only = (...allowed: string[]): boolean => keys.size === allowed.length && allowed.every((k) => keys.has(k));
    if (keys.has("anyOf")) {
      if (!only("anyOf")) throw this.shape(node, what, '"anyOf" stands alone');
      const pair = member(node, "anyOf")!;
      if (pair.kind !== "array" || pair.items.length !== 2) {
        throw this.shape(pair, what, '"anyOf" is a reference and {"type": "null"}');
      }
      const [first, second] = pair.items as [JsonNode, JsonNode];
      if (first.kind !== "object" || first.members.length !== 1 || first.members[0]!.key.value !== "$ref") {
        throw this.shape(first, what, 'the first entry of "anyOf" is a reference');
      }
      if (
        !(
          second.kind === "object" &&
          second.members.length === 1 &&
          second.members[0]!.key.value === "type" &&
          isString(second.members[0]!.value, "null")
        )
      ) {
        throw this.shape(second, what, 'the second entry of "anyOf" is {"type": "null"}');
      }
      return this.reference(first.members[0]!.value, what, true);
    }
    if (keys.has("$ref")) {
      if (!only("$ref")) throw this.shape(node, what, '"$ref" stands alone');
      return this.reference(member(node, "$ref")!, what, false);
    }
    const typeNode = member(node, "type");
    const additional = member(node, "additionalProperties");
    // "properties", "enum" and "additionalProperties": false each mark a struct
    // or an enum written in place: only a struct says it is closed with false,
    // so the marker is enough even when "type" is absent or is not "object".
    if (keys.has("enum") || keys.has("properties") || (additional?.kind === "literal" && additional.value === false)) {
      throw this.fail(
        node,
        "inline-named-type",
        '{"$ref": "#/$defs/<Name>"}',
        `${what} writes a struct or an enum in place; declare it in "$defs" and refer to it`,
      );
    }
    if (typeNode === undefined) throw this.shape(node, what, 'a type has "type", "$ref" or "anyOf"');
    let base: string;
    let nullable = false;
    if (typeNode.kind === "string") {
      base = typeNode.value;
    } else if (
      typeNode.kind === "array" &&
      typeNode.items.length === 2 &&
      typeNode.items[0]!.kind === "string" &&
      isString(typeNode.items[1], "null")
    ) {
      base = (typeNode.items[0] as JsonString).value;
      nullable = true;
    } else {
      throw this.shape(typeNode, what, '"type" is a type name, or a type name and "null"');
    }
    if (SCALAR_TYPES.has(base)) {
      if (base === "string" && keys.has("contentEncoding")) {
        if (!only("contentEncoding", "type")) throw this.shape(node, what, "bytes are written with contentEncoding and type only");
        const encoding = member(node, "contentEncoding")!;
        if (!isString(encoding, "base64")) throw this.shape(encoding, what, 'the only encoding is "base64"');
        return { kind: "bytes", nullable };
      }
      if (!only("type")) {
        const extra = [...keys].filter((k) => k !== "type").sort();
        throw this.shape(node, what, `${base} takes no ${spellString(extra[0]!)}`);
      }
      return { kind: base as "boolean" | "integer" | "number" | "string", nullable };
    }
    if (base === "array") {
      if (!only("items", "type")) throw this.shape(node, what, 'a list is written with "items" and "type" only');
      return { kind: "list", items: this.typeOf(member(node, "items")!, `the items of ${what}`), nullable };
    }
    if (base === "object") {
      if (!only("additionalProperties", "type")) {
        throw this.shape(node, what, 'a map is written with "additionalProperties" and "type" only');
      }
      return { kind: "map", values: this.typeOf(additional!, `the values of ${what}`), nullable };
    }
    throw this.shape(typeNode, what, `${spellString(base)} is not a type name of this format`);
  }
}

/** Step 3: the model of `root`, or a thrown `Diagnostic` of a structure fault. */
export function build(bytes: Uint8Array, root: JsonNode): Located {
  const builder = new Builder(bytes);
  const description = builder.description(root);
  return {
    description,
    bytes,
    offsets: builder.offsets,
    unknownRequired: builder.unknownRequired,
    defaultOffsets: builder.defaultOffsets,
  };
}
