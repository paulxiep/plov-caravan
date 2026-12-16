// The writer: a description in its one byte form (wire/interface.md §10).
//
// Every object's members are written here in UTF-16 order, never in the
// order JavaScript iterates them (integer-like keys first), with two-space
// indentation and one member or element per line; strings and numbers are
// spelled as RFC 8785 spells them; the file ends with one LF.

import { sha256Hex } from "../sha256.ts";
import { encodeUtf8 } from "../utf8.ts";
import {
  type DeclaredError,
  type Description,
  FORMAT,
  type JsonObjectValue,
  type JsonValue,
  type Method,
  type NamedType,
  type Param,
  SCHEMA_VERSION,
  type Type,
} from "./model.ts";
import { compareUtf16, sortedUtf16, spellNumber, spellString } from "./text.ts";

/** `sha256:` and the 64 lowercase hexadecimal digits of the SHA-256 of `bytes`. */
export function digestOf(bytes: Uint8Array): string {
  return "sha256:" + sha256Hex(bytes);
}

/** How a writer spells an object key; the generator writes `__proto__` as a computed key. */
export type KeySpelling = (key: string) => string;

/** A JSON value in the accepted layout at indentation `depth`; object keys sorted by UTF-16 code units. */
export function renderValue(value: JsonValue, depth = 0, key: KeySpelling = spellString): string {
  if (value === null) return "null";
  if (typeof value === "boolean") return value ? "true" : "false";
  if (typeof value === "string") return spellString(value);
  if (typeof value === "number") return spellNumber(value);
  const inner = "\n" + "  ".repeat(depth + 1);
  const outer = "\n" + "  ".repeat(depth);
  if (Array.isArray(value)) {
    const items = value as readonly JsonValue[];
    if (items.length === 0) return "[]";
    return "[" + inner + items.map((item) => renderValue(item, depth + 1, key)).join("," + inner) + outer + "]";
  }
  const object = value as JsonObjectValue;
  const keys = Object.keys(object).sort(compareUtf16);
  if (keys.length === 0) return "{}";
  const members = keys.map((k) => `${key(k)}: ${renderValue(object[k]!, depth + 1, key)}`);
  return "{" + inner + members.join("," + inner) + outer + "}";
}

function object(entries: [string, JsonValue][]): JsonObjectValue {
  const out: Record<string, JsonValue> = Object.create(null);
  for (const [k, v] of entries) out[k] = v;
  return out;
}

/** The JSON object of a type (§4), the pairs in their fixed order. */
function typeJson(schema: Type): JsonValue {
  const nullable = (base: string): JsonValue => (schema.nullable ? [base, "null"] : base);
  switch (schema.kind) {
    case "ref": {
      const ref = object([["$ref", "#/$defs/" + schema.name]]);
      return schema.nullable ? object([["anyOf", [ref, object([["type", "null"]])]]]) : ref;
    }
    case "bytes":
      return object([
        ["contentEncoding", "base64"],
        ["type", nullable("string")],
      ]);
    case "list":
      return object([
        ["items", typeJson(schema.items)],
        ["type", nullable("array")],
      ]);
    case "map":
      return object([
        ["additionalProperties", typeJson(schema.values)],
        ["type", nullable("object")],
      ]);
    default:
      return object([["type", nullable(schema.kind)]]);
  }
}

function namedJson(named: NamedType): JsonValue {
  if (named.kind === "enum") {
    return object([
      ["enum", sortedUtf16(named.values)],
      ["type", "string"],
    ]);
  }
  const entries: [string, JsonValue][] = [
    ["additionalProperties", false],
    ["properties", object(named.fields.map((field) => [field.name, typeJson(field.schema)]))],
    ["type", "object"],
  ];
  const required = sortedUtf16(named.fields.filter((field) => field.required).map((field) => field.name));
  if (required.length > 0) entries.push(["required", required]);
  return object(entries);
}

function errorJson(declared: DeclaredError): JsonValue {
  return declared.details === undefined ? object([]) : object([["details", typeJson(declared.details)]]);
}

function paramJson(param: Param): JsonValue {
  const entries: [string, JsonValue][] = [
    ["name", param.name],
    ["schema", typeJson(param.schema)],
  ];
  if (param.hasDefault) entries.push(["default", param.default]);
  return object(entries);
}

function methodJson(method: Method): JsonValue {
  const entries: [string, JsonValue][] = [
    ["name", method.name],
    ["params", method.params.map(paramJson)],
  ];
  if (method.result !== undefined) entries.push(["result", typeJson(method.result)]);
  if (method.errors.length > 0) entries.push(["errors", sortedUtf16(method.errors)]);
  return object(entries);
}

/** The JSON value of a description, every empty member left out. */
export function descriptionJson(description: Description): JsonObjectValue {
  const entries: [string, JsonValue][] = [
    ["format", FORMAT],
    ["methods", [...description.methods].sort((a, b) => compareUtf16(a.name, b.name)).map(methodJson)],
    ["name", description.name],
    ["schemaVersion", SCHEMA_VERSION],
    ["version", description.version],
  ];
  if (description.errors.size > 0) {
    entries.push(["errors", object([...description.errors].map(([name, declared]) => [name, errorJson(declared)]))]);
  }
  if (description.types.size > 0) {
    entries.push(["$defs", object([...description.types].map(([name, named]) => [name, namedJson(named)]))]);
  }
  return object(entries);
}

/** The exact bytes of a JSON value as a whole file: the accepted layout and one LF. */
export function renderDocument(value: JsonValue): Uint8Array {
  return encodeUtf8(renderValue(value) + "\n");
}

/** The exact bytes of `description`. */
export function write(description: Description): Uint8Array {
  return renderDocument(descriptionJson(description));
}
