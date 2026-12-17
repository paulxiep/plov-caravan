// One codec per wagon, compiled from its contract: arguments and results in
// both directions, declared error details, and fresh defaults
// (wire/wire-v2.md §3, wire/interface.md §4 to §6).
//
// Values in code use the names in code (camelCase fields, Uint8Array bytes,
// plain objects for structs and maps); the wire uses the description's names.
// Encoding writes JSON text itself, so that an integer is exactly what was
// given, -0 stays -0 and nothing JSON.stringify would bend (undefined, a Map,
// a lone surrogate) is ever sent. Decoding reads the lossless token tree of
// json.ts, so an integer is judged by its source text and a repeated key is
// seen. A decoded struct or map is an ordinary object, as JSON.parse makes it:
// a `__proto__` key is an own member.

import { MAX_DEPTH } from "./description/json-text.ts";
import { type JsonValue, MAX_SAFE_INTEGER, type Method, type NamedType, type ReadDescription, type ScalarKind, type Type } from "./description/model.ts";
import { type JsonNode, type JsonObject, parseJson } from "./json.ts";
import { camelCase, methodName } from "./names.ts";
import { decodeUtf8, encodeUtf8 } from "./utf8.ts";

/** Arrays and objects in a wire message nest at most this deep, the envelope being 1. */
export const MAX_NESTING = MAX_DEPTH;

/** Where in a value a fault is: a chain of names, indexes and keys. */
interface Path {
  readonly parent: Path | undefined;
  readonly segment: string;
}

const child = (parent: Path | undefined, name: string): Path => ({ parent, segment: parent === undefined ? name : `.${name}` });
const index = (parent: Path | undefined, i: number): Path => ({ parent, segment: `[${i}]` });
const key = (parent: Path | undefined, k: string): Path => ({ parent, segment: `[${JSON.stringify(k)}]` });

function render(at: Path | undefined): string {
  let out = "";
  for (let p = at; p !== undefined; p = p.parent) out = p.segment + out;
  return out;
}

/** A value that does not fit its type: where, and why. */
export class CodecFault extends Error {
  static {
    this.prototype.name = "CodecFault";
  }

  readonly path: string;
  readonly reason: string;

  constructor(at: Path | undefined, reason: string) {
    const path = render(at);
    super(path === "" ? reason : `${path}: ${reason}`);
    this.path = path;
    this.reason = reason;
  }
}

function fail(at: Path | undefined, reason: string): never {
  throw new CodecFault(at, reason);
}

// ----- shared value checks -----

/** A plain object: its prototype is null, or a prototype whose own prototype is null (Object.prototype of any realm). */
function isPlainObject(value: unknown): value is Readonly<Record<string, unknown>> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return false;
  const prototype: unknown = Object.getPrototypeOf(value);
  return prototype === null || Object.getPrototypeOf(prototype) === null;
}

/** A Uint8Array of any realm, a Buffer included. */
function isBytes(value: unknown): value is Uint8Array {
  return ArrayBuffer.isView(value) && Object.prototype.toString.call(value) === "[object Uint8Array]";
}

const kindOf = (value: unknown): string => {
  if (value === null) return "null";
  if (Array.isArray(value)) return "an array";
  if (isBytes(value)) return "a Uint8Array";
  if (typeof value === "number") {
    if (!Number.isFinite(value)) return String(value);
    if (!Number.isInteger(value)) return "a number with a fraction";
    return Number.isSafeInteger(value) ? "a number" : "a number beyond the safe integers";
  }
  if (typeof value === "object") return isPlainObject(value) ? "an object" : `an instance of ${Object.prototype.toString.call(value).slice(8, -1)}`;
  return typeof value === "undefined" ? "undefined" : `a ${typeof value}`;
};

/** Defines an own, ordinary member, as JSON.parse does: `__proto__` included. */
function define(target: Record<string, unknown>, name: string, value: unknown): void {
  Object.defineProperty(target, name, { value, writable: true, enumerable: true, configurable: true });
}

function writeNumber(value: number): string {
  return Object.is(value, -0) ? "-0" : JSON.stringify(value);
}

function writeString(value: string, at: Path | undefined): string {
  if (!value.isWellFormed()) fail(at, "the string holds half of a surrogate pair");
  return JSON.stringify(value);
}

// ----- base64 (RFC 4648 §4, padded, zero pad bits) -----

const ALPHABET = encodeUtf8("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/");
const PAD = 0x3d;
const NO_SEXTET = 64;
// The value of each character of the alphabet; any other is NO_SEXTET.
const SEXTET = new Uint8Array(256).fill(NO_SEXTET);
ALPHABET.forEach((c, i) => (SEXTET[c] = i));

export function encodeBase64(bytes: Uint8Array): string {
  const out = new Uint8Array(Math.ceil(bytes.length / 3) * 4);
  let o = 0;
  for (let i = 0; i < bytes.length; i += 3) {
    const left = bytes.length - i;
    const n = (bytes[i]! << 16) | ((left > 1 ? bytes[i + 1]! : 0) << 8) | (left > 2 ? bytes[i + 2]! : 0);
    out[o++] = ALPHABET[n >> 18]!;
    out[o++] = ALPHABET[(n >> 12) & 63]!;
    out[o++] = left > 1 ? ALPHABET[(n >> 6) & 63]! : PAD;
    out[o++] = left > 2 ? ALPHABET[n & 63]! : PAD;
  }
  return decodeUtf8(out);
}

/** The bytes of standard padded base64 with zero pad bits, or undefined for any other text. */
export function decodeBase64(text: string): Uint8Array | undefined {
  if (text.length % 4 !== 0) return undefined;
  const pad = text.endsWith("==") ? 2 : text.endsWith("=") ? 1 : 0;
  const end = text.length - pad;
  const out = new Uint8Array((text.length / 4) * 3 - pad);
  let o = 0;
  let held = 0;
  let bits = 0;
  for (let i = 0; i < end; i += 1) {
    const c = text.charCodeAt(i);
    const sextet = c < 256 ? SEXTET[c]! : NO_SEXTET;
    if (sextet === NO_SEXTET) return undefined;
    held = ((held << 6) | sextet) & 0xffff;
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out[o++] = (held >> bits) & 255;
    }
  }
  // What is left over is the pad bits, which must be zero.
  return (held & ((1 << bits) - 1)) === 0 ? out : undefined;
}

// ----- one type -----

/** The encoder and decoder of one type. */
interface ValueCodec {
  /** `value` as JSON text; `depth` is the nesting depth the value is at, should it be an array or object. */
  encode(value: unknown, at: Path | undefined, depth: number, seen: Set<object>): string;
  decode(node: JsonNode, at: Path | undefined): unknown;
}

interface Scalar {
  readonly expected: string;
  encode(value: unknown, at: Path | undefined): string | undefined;
  decode(node: JsonNode, at: Path | undefined): unknown;
}

const INTEGER_TEXT = /^-?(0|[1-9][0-9]*)$/;

const SCALARS: Readonly<Record<ScalarKind, Scalar>> = {
  boolean: {
    expected: "a boolean",
    encode: (v) => (typeof v === "boolean" ? String(v) : undefined),
    decode: (n) => (n.kind === "literal" && typeof n.value === "boolean" ? n.value : undefined),
  },
  integer: {
    expected: `an integer within ±${MAX_SAFE_INTEGER}`,
    encode: (v) => (typeof v === "number" && Number.isSafeInteger(v) ? writeNumber(v) : undefined),
    decode: (n) => (n.kind === "number" && INTEGER_TEXT.test(n.raw) && Math.abs(n.value) <= MAX_SAFE_INTEGER ? n.value : undefined),
  },
  number: {
    expected: "a finite number",
    encode: (v) => (typeof v === "number" && Number.isFinite(v) ? writeNumber(v) : undefined),
    decode: (n) => (n.kind === "number" && Number.isFinite(n.value) ? n.value : undefined),
  },
  string: {
    expected: "a string",
    encode: (v, at) => (typeof v === "string" ? writeString(v, at) : undefined),
    decode: (n, at) => {
      if (n.kind !== "string") return undefined;
      if (n.lone) fail(at, "the string holds half of a surrogate pair");
      return n.value;
    },
  },
  bytes: {
    expected: "bytes (a Uint8Array; on the wire, padded standard base64)",
    encode: (v) => (isBytes(v) ? JSON.stringify(encodeBase64(v)) : undefined),
    decode: (n) => (n.kind === "string" ? decodeBase64(n.value) : undefined),
  },
};

function scalar(s: Scalar): ValueCodec {
  return {
    encode(value, at) {
      return s.encode(value, at) ?? fail(at, `expected ${s.expected}, got ${kindOf(value)}`);
    },
    decode(node, at) {
      const value = s.decode(node, at);
      return value === undefined ? fail(at, `expected ${s.expected}`) : value;
    },
  };
}

/** Enters an array or object: refuses a cycle and nesting past the limit. */
function enter(value: object, at: Path | undefined, depth: number, seen: Set<object>): void {
  if (depth > MAX_NESTING) fail(at, `the value nests deeper than ${MAX_NESTING} arrays and objects`);
  if (seen.has(value)) fail(at, "the value contains itself");
  seen.add(value);
}

function list(items: ValueCodec): ValueCodec {
  return {
    encode(value, at, depth, seen) {
      if (!Array.isArray(value)) fail(at, `expected an array, got ${kindOf(value)}`);
      enter(value, at, depth, seen);
      const parts: string[] = [];
      for (let i = 0; i < value.length; i += 1) parts.push(items.encode(value[i], index(at, i), depth + 1, seen));
      seen.delete(value);
      return `[${parts.join(",")}]`;
    },
    decode(node, at) {
      if (node.kind !== "array") fail(at, "expected an array");
      return node.items.map((item, i) => items.decode(item, index(at, i)));
    },
  };
}

/** The members of an object node; a repeated key is refused, and one with half of a surrogate pair, named by its escaped form. */
function members(node: JsonObject, at: Path | undefined): Map<string, JsonNode> {
  const out = new Map<string, JsonNode>();
  for (const member of node.members) {
    if (member.key.lone) fail(key(at, member.key.value), "the key holds half of a surrogate pair");
    if (out.has(member.key.value)) fail(at, `the key ${JSON.stringify(member.key.value)} appears twice`);
    out.set(member.key.value, member.value);
  }
  return out;
}

function map(values: ValueCodec): ValueCodec {
  return {
    encode(value, at, depth, seen) {
      if (!isPlainObject(value)) fail(at, `expected a plain object for a map, got ${kindOf(value)}`);
      enter(value, at, depth, seen);
      const parts: string[] = [];
      for (const k of Object.keys(value)) {
        const where = key(at, k);
        parts.push(`${writeString(k, where)}:${values.encode(value[k], where, depth + 1, seen)}`);
      }
      seen.delete(value);
      return `{${parts.join(",")}}`;
    },
    decode(node, at) {
      if (node.kind !== "object") fail(at, "expected an object");
      const out: Record<string, unknown> = {};
      for (const [k, v] of members(node, at)) define(out, k, values.decode(v, key(at, k)));
      return out;
    },
  };
}

interface FieldCodec {
  readonly wire: string;
  readonly name: string;
  readonly required: boolean;
  readonly codec: ValueCodec;
}

// A field may come from a getter of a class, so inherited members count; but an
// inherited function is a method (`valueOf` of every object, say), never data,
// and leaves the field absent.
function fieldOf(value: object, name: string): unknown {
  const v = (value as Readonly<Record<string, unknown>>)[name];
  return typeof v === "function" && !Object.hasOwn(value, name) ? undefined : v;
}

function struct(fields: readonly FieldCodec[]): ValueCodec {
  const byWire = new Map(fields.map((f) => [f.wire, f]));
  return {
    encode(value, at, depth, seen) {
      if (typeof value !== "object" || value === null || Array.isArray(value)) fail(at, `expected an object, got ${kindOf(value)}`);
      enter(value, at, depth, seen);
      const parts: string[] = [];
      for (const f of fields) {
        const v = fieldOf(value, f.name);
        if (v === undefined) {
          if (f.required) fail(child(at, f.name), "a required field is missing");
          continue;
        }
        parts.push(`${JSON.stringify(f.wire)}:${f.codec.encode(v, child(at, f.name), depth + 1, seen)}`);
      }
      seen.delete(value);
      return `{${parts.join(",")}}`;
    },
    decode(node, at) {
      if (node.kind !== "object") fail(at, "expected an object");
      const given = members(node, at);
      const out: Record<string, unknown> = {};
      for (const k of given.keys()) if (!byWire.has(k)) fail(at, `unknown field ${JSON.stringify(k)}`);
      for (const f of fields) {
        const v = given.get(f.wire);
        if (v === undefined) {
          if (f.required) fail(child(at, f.wire), "a required field is missing");
          continue;
        }
        define(out, f.name, f.codec.decode(v, child(at, f.wire)));
      }
      return out;
    },
  };
}

function enumeration(values: readonly string[]): ValueCodec {
  const members = new Set(values);
  const expected = `one of ${values.map((v) => JSON.stringify(v)).join(", ")}`;
  return {
    encode(value, at) {
      if (typeof value !== "string" || !members.has(value)) fail(at, `expected ${expected}`);
      return JSON.stringify(value);
    },
    decode(node, at) {
      if (node.kind !== "string" || !members.has(node.value)) fail(at, `expected ${expected}`);
      return node.value;
    },
  };
}

function nullable(inner: ValueCodec, allowsNull: boolean): ValueCodec {
  return {
    encode(value, at, depth, seen) {
      if (value === null) return allowsNull ? "null" : fail(at, "null is not allowed here");
      if (value === undefined) fail(at, "a value is missing (undefined)");
      return inner.encode(value, at, depth, seen);
    },
    decode(node, at) {
      if (node.kind === "literal" && node.value === null) return allowsNull ? null : fail(at, "null is not allowed here");
      return inner.decode(node, at);
    },
  };
}

/** Compiles the types of one description; a named type is compiled once and may refer to itself. */
class Types {
  private readonly named = new Map<string, ValueCodec>();
  private readonly types: ReadonlyMap<string, NamedType>;

  constructor(types: ReadonlyMap<string, NamedType>) {
    this.types = types;
  }

  compile(t: Type): ValueCodec {
    let inner: ValueCodec;
    switch (t.kind) {
      case "list":
        inner = list(this.compile(t.items));
        break;
      case "map":
        inner = map(this.compile(t.values));
        break;
      case "ref":
        inner = this.reference(t.name);
        break;
      default:
        inner = scalar(SCALARS[t.kind]);
    }
    return nullable(inner, t.nullable);
  }

  private reference(name: string): ValueCodec {
    const known = this.named.get(name);
    if (known !== undefined) return known;
    // Registered before its fields compile, so a type that holds itself finds it.
    let target: ValueCodec | undefined;
    const codec: ValueCodec = {
      encode: (value, at, depth, seen) => target!.encode(value, at, depth, seen),
      decode: (node, at) => target!.decode(node, at),
    };
    this.named.set(name, codec);
    const declared = this.types.get(name)!;
    target =
      declared.kind === "enum"
        ? enumeration(declared.values)
        : struct(declared.fields.map((f) => ({ wire: f.name, name: camelCase(f.name), required: f.required, codec: this.compile(f.schema) })));
    return codec;
  }
}

// ----- JSON of no declared type (the details of an undeclared error) -----

/** A JSON value in code: the value JSON.parse would give; a repeated key, a lone surrogate or a number outside a double is refused. */
export function decodeJson(node: JsonNode, at?: Path): unknown {
  switch (node.kind) {
    case "literal":
      return node.value;
    case "number":
      if (!Number.isFinite(node.value)) fail(at, "the number is outside the range of an IEEE-754 double");
      return node.value;
    case "string":
      if (node.lone) fail(at, "the string holds half of a surrogate pair");
      return node.value;
    case "array":
      return node.items.map((item, i) => decodeJson(item, index(at, i)));
    case "object": {
      const out: Record<string, unknown> = {};
      for (const [k, v] of members(node, at)) define(out, k, decodeJson(v, key(at, k)));
      return out;
    }
  }
}

/** `value` as JSON text, when it is plain JSON: null, booleans, finite numbers, strings, arrays and plain objects. */
export function encodeJson(value: unknown, depth: number, at?: Path, seen = new Set<object>()): string {
  if (value === null || typeof value === "boolean") return String(value);
  if (typeof value === "number") return Number.isFinite(value) ? writeNumber(value) : fail(at, "expected a finite number");
  if (typeof value === "string") return writeString(value, at);
  if (Array.isArray(value)) {
    enter(value, at, depth, seen);
    const parts: string[] = [];
    for (let i = 0; i < value.length; i += 1) parts.push(encodeJson(value[i], depth + 1, index(at, i), seen));
    seen.delete(value);
    return `[${parts.join(",")}]`;
  }
  if (isPlainObject(value)) {
    enter(value, at, depth, seen);
    const parts = Object.keys(value).map((k) => `${writeString(k, key(at, k))}:${encodeJson(value[k], depth + 1, key(at, k), seen)}`);
    seen.delete(value);
    return `{${parts.join(",")}}`;
  }
  return fail(at, `expected a JSON value, got ${kindOf(value)}`);
}

// ----- methods -----

interface ParamCodec {
  readonly wire: string;
  readonly name: string;
  readonly codec: ValueCodec;
  /** The default as a token tree, decoded again for each call so that no two calls share a value. */
  readonly fallback: JsonNode | undefined;
}

function tokens(value: JsonValue): JsonNode {
  const parsed = parseJson(encodeUtf8(JSON.stringify(value)), { maxDepth: MAX_DEPTH });
  if (!parsed.ok) throw new Error(`caravan-rpc: a default does not read back: ${parsed.fault.reason}`);
  return parsed.value;
}

/** What a call to one method reads and writes. */
export class MethodCodec {
  /** The method's name on the wire. */
  readonly wire: string;
  /** The method's name in code. */
  readonly name: string;
  /** Whether the method returns a value. */
  readonly returns: boolean;
  private readonly params: readonly ParamCodec[];
  private readonly byName: ReadonlyMap<string, ParamCodec>;
  private readonly byWire: ReadonlyMap<string, ParamCodec>;
  private readonly result: ValueCodec | undefined;
  private readonly errors: ReadonlySet<string>;

  constructor(method: Method, types: Types) {
    this.wire = method.name;
    this.name = methodName(method.name);
    this.params = method.params.map((p) => ({
      wire: p.name,
      name: camelCase(p.name),
      codec: types.compile(p.schema),
      fallback: p.hasDefault ? tokens(p.default) : undefined,
    }));
    this.byName = new Map(this.params.map((p) => [p.name, p]));
    this.byWire = new Map(this.params.map((p) => [p.wire, p]));
    this.returns = method.result !== undefined;
    this.result = method.result === undefined ? undefined : types.compile(method.result);
    this.errors = new Set(method.errors);
  }

  /** Whether the method lists the declared error `code`. */
  lists(code: string): boolean {
    return this.errors.has(code);
  }

  // The caller's argument object, by names in code: an unknown name is refused,
  // and `undefined` is the same as a name left out.
  private given(args: unknown): Map<ParamCodec, unknown> {
    if (args === undefined) args = {};
    if (typeof args !== "object" || args === null || Array.isArray(args)) fail(undefined, `the arguments are ${kindOf(args)}, not an object of named arguments`);
    const out = new Map<ParamCodec, unknown>();
    for (const k of Object.keys(args)) {
      if (!this.byName.has(k)) fail(undefined, `unknown argument ${JSON.stringify(k)}`);
    }
    // Declared properties can be getters or non-enumerable, just as on structs.
    for (const p of this.params) {
      const value = fieldOf(args, p.name);
      if (value !== undefined) out.set(p, value);
      else if (p.fallback === undefined) fail(child(undefined, p.name), "a required argument is missing");
    }
    return out;
  }

  /** What a provider in this process receives: a new object of the caller's own values, and fresh defaults. */
  localArguments(args: unknown): Record<string, unknown> {
    const given = this.given(args);
    const out: Record<string, unknown> = {};
    for (const p of this.params) define(out, p.name, given.has(p) ? given.get(p) : p.codec.decode(p.fallback!, child(undefined, p.name)));
    return out;
  }

  /** The request body: the arguments given, a defaulted one left out when not given. */
  encodeRequest(args: unknown): Uint8Array<ArrayBuffer> {
    const given = this.given(args);
    const parts: string[] = [];
    for (const p of this.params) {
      if (given.has(p)) parts.push(`${JSON.stringify(p.wire)}:${p.codec.encode(given.get(p), child(undefined, p.name), 3, new Set())}`);
    }
    return encodeUtf8(`{"args":{${parts.join(",")}}}`);
  }

  /** The provider's arguments from a request's `args` object (wire names), defaults applied. */
  decodeArguments(node: JsonObject): Record<string, unknown> {
    const given = members(node, undefined);
    for (const k of given.keys()) if (!this.byWire.has(k)) fail(undefined, `unknown argument ${JSON.stringify(k)}`);
    const out: Record<string, unknown> = {};
    for (const p of this.params) {
      const v = given.get(p.wire);
      if (v === undefined && p.fallback === undefined) fail(child(undefined, p.wire), "a required argument is missing");
      define(out, p.name, p.codec.decode(v ?? p.fallback!, child(undefined, p.wire)));
    }
    return out;
  }

  /** The result as JSON text; `null` for a method that returns nothing, whatever the provider returned. */
  encodeResult(value: unknown): string {
    return this.result === undefined ? "null" : this.result.encode(value, child(undefined, "result"), 2, new Set());
  }

  /** The result in code; `undefined` for a method that returns nothing, whose result must be null. */
  decodeResult(node: JsonNode): unknown {
    if (this.result !== undefined) return this.result.decode(node, child(undefined, "result"));
    if (node.kind !== "literal" || node.value !== null) fail(child(undefined, "result"), "a method that returns nothing has the result null");
    return undefined;
  }
}

/** The codec of one wagon. */
export class WagonCodec {
  readonly name: string;
  readonly version: string;
  /** By the method's name on the wire. */
  readonly methods: ReadonlyMap<string, MethodCodec>;
  /** Each declared error's details codec, or `null` for one declared without details. */
  private readonly details: ReadonlyMap<string, ValueCodec | null>;

  constructor(description: ReadDescription) {
    const types = new Types(description.types);
    this.name = description.name;
    this.version = description.version;
    this.methods = new Map(description.methods.map((m) => [m.name, new MethodCodec(m, types)]));
    this.details = new Map([...description.errors].map(([code, e]) => [code, e.details === undefined ? null : types.compile(e.details)]));
  }

  /** `<name>@<version>`, as a caller sends it. */
  get identity(): string {
    return `${this.name}@${this.version}`;
  }

  /**
   * A declared error's details from the wire: `{ ok: true, details }` when they
   * fit its declaration (`undefined` for one declared without details, which
   * must arrive without), `{ ok: false }` otherwise.
   */
  decodeDetails(code: string, node: JsonNode | undefined): { readonly ok: true; readonly details: unknown } | { readonly ok: false } {
    const codec = this.details.get(code);
    const absent = node === undefined || (node.kind === "literal" && node.value === null);
    if (codec === undefined) return { ok: false };
    if (codec === null) return absent ? { ok: true, details: undefined } : { ok: false };
    if (absent) return { ok: false };
    try {
      return { ok: true, details: codec.decode(node, child(undefined, "details")) };
    } catch (caught) {
      if (caught instanceof CodecFault) return { ok: false };
      throw caught;
    }
  }

  /** A declared error's details as JSON text, or `undefined` when it has none. */
  encodeDetails(code: string, details: unknown): string | undefined {
    const codec = this.details.get(code);
    if (codec === undefined) fail(undefined, `${code} is not a declared error`);
    if (codec === null) return details === undefined || details === null ? undefined : fail(child(undefined, "details"), `${code} is declared without details`);
    return codec.encode(details, child(undefined, "details"), 3, new Set());
  }
}
