// What a provider's answer to a `Case` must be: the checks of the conformance
// runner (`runServerVectors`, `runProviderCases`, `resultEqual`, `jsonEqual` and
// the identity rule of `described.go`), written again over `Response`.

import { readFileSync } from "node:fs";
import { type JsonNode, parseJson } from "../../../rpc/typescript/dist/json.js";
import type { Case } from "./cases.ts";

const MAX_MESSAGE_DEPTH = 256;
const MAX_SAFE = 9007199254740991n;

// --- The envelope

export type Envelope =
  | { readonly ok: true; readonly result: JsonNode }
  | { readonly ok: false; readonly code: string; readonly message: string; readonly details: JsonNode | undefined };

function members(node: JsonNode, what: string): ReadonlyMap<string, JsonNode> {
  if (node.kind !== "object") throw new Error(`${what} is not an object`);
  const out = new Map<string, JsonNode>();
  for (const { key, value } of node.members) {
    if (key.lone) throw new Error(`${what} has a key with an unpaired surrogate`);
    if (out.has(key.value)) throw new Error(`${what} repeats the key ${key.value}`);
    out.set(key.value, value);
  }
  return out;
}

// The expected value can omit details. Every value still has to be valid JSON on the wire.
function checkValue(node: JsonNode): void {
  if (node.kind === "string" && node.lone) throw new Error("a string holds an unpaired surrogate");
  if (node.kind === "array") node.items.forEach(checkValue);
  if (node.kind === "object") members(node, "an object").forEach(checkValue);
}

/** The strict envelope of an answer: nothing besides `ok` and `result`, or `ok` and `error` with `code`, `message` and `details`. */
export function strictEnvelope(bytes: Uint8Array): Envelope {
  const parsed = parseJson(bytes, { maxDepth: MAX_MESSAGE_DEPTH });
  if (!parsed.ok) throw new Error(`the body is not JSON: ${parsed.fault.reason} at byte ${parsed.fault.offset}`);
  checkValue(parsed.value);
  const top = members(parsed.value, "the body");
  const ok = top.get("ok");
  if (top.size !== 2 || ok?.kind !== "literal" || typeof ok.value !== "boolean") throw new Error('the body is not an envelope of "ok" and one more member');
  if (ok.value) {
    const result = top.get("result");
    if (result === undefined) throw new Error('a success envelope has no "result"');
    return { ok: true, result };
  }
  const error = top.get("error");
  if (error === undefined) throw new Error('an error envelope has no "error"');
  const fields = members(error, "error");
  for (const key of fields.keys()) if (key !== "code" && key !== "message" && key !== "details") throw new Error(`error holds the unknown member ${key}`);
  const code = fields.get("code");
  const message = fields.get("message");
  if (code?.kind !== "string" || code.value === "") throw new Error("error.code is not a non-empty string");
  if (message?.kind !== "string") throw new Error("error.message is not a string");
  return { ok: false, code: code.value, message: message.value, details: fields.get("details") };
}

// --- Values compared as the runner compares them

/** A JSON value with each number kept as written. */
type Value = null | boolean | string | { readonly number: string } | readonly Value[] | ReadonlyMap<string, Value>;

function valueOf(node: JsonNode): Value {
  switch (node.kind) {
    case "literal":
      return node.value;
    case "string":
      return node.value;
    case "number":
      return { number: node.raw };
    case "array":
      return node.items.map(valueOf);
    case "object":
      return new Map(node.members.map(({ key, value }) => [key.value, valueOf(value)] as const));
  }
}

const isNumber = (v: Value | undefined): v is { readonly number: string } => typeof v === "object" && v !== null && "number" in v;
const isObject = (v: Value | undefined): v is ReadonlyMap<string, Value> => v instanceof Map;
const isArray = (v: Value | undefined): v is readonly Value[] => Array.isArray(v);

// ParseSafeInt: an integer token inside +-(2^53-1).
function safeInteger(v: Value | undefined): bigint | undefined {
  if (!isNumber(v) || /[.eE]/.test(v.number)) return undefined;
  const n = BigInt(v.number);
  return n >= -MAX_SAFE && n <= MAX_SAFE ? n : undefined;
}

const integerEqual = (a: Value | undefined, b: Value | undefined): boolean => {
  const x = safeInteger(a);
  return x !== undefined && x === safeInteger(b);
};

// ParseFiniteFloat: a number token that is a finite double.
function finite(v: Value | undefined): number | undefined {
  if (!isNumber(v)) return undefined;
  const n = Number(v.number);
  return Number.isFinite(n) ? n : undefined;
}

// jsonEqual: integers by value, other numbers as doubles, objects by member, arrays in order.
function jsonEqual(a: Value | undefined, b: Value | undefined): boolean {
  if (isNumber(a) || isNumber(b)) {
    if (!isNumber(a) || !isNumber(b)) return false;
    if (!/[.eE]/.test(a.number) && !/[.eE]/.test(b.number)) {
      const x = BigInt(a.number);
      const y = BigInt(b.number);
      if (x >= -(2n ** 63n) && x < 2n ** 63n && y >= -(2n ** 63n) && y < 2n ** 63n) return x === y;
    }
    return Number(a.number) === Number(b.number);
  }
  if (isArray(a)) return isArray(b) && a.length === b.length && a.every((item, i) => jsonEqual(item, b[i]));
  if (isObject(a)) return isObject(b) && a.size === b.size && [...a].every(([key, item]) => b.has(key) && jsonEqual(item, b.get(key)));
  return a === b;
}

function objectEqual(want: Value, got: Value, equal: (field: string, a: Value | undefined, b: Value | undefined) => boolean): boolean {
  if (!isObject(want) || !isObject(got) || want.size !== got.size) return false;
  return [...want].every(([field, value]) => got.has(field) && equal(field, value, got.get(field)));
}

function fieldEqual(method: string, field: string, want: Value | undefined, got: Value | undefined): boolean {
  if (method === "echo_scalars" && field === "f") {
    const x = finite(want);
    return x !== undefined && x === finite(got);
  }
  if ((method === "echo_scalars" && field === "n") || (method === "echo_optional" && field === "count") || (method === "async_echo" && field === "delay_ms")) {
    return integerEqual(want, got);
  }
  if (method === "echo_collections" && field === "counts") {
    return want !== undefined && got !== undefined && objectEqual(want, got, (_, a, b) => integerEqual(a, b));
  }
  return jsonEqual(want, got);
}

// --- The description's types, for the omittable fields of a result

interface Schema {
  readonly $ref?: string;
  readonly type?: string | readonly string[];
  readonly items?: Schema;
  readonly additionalProperties?: Schema | boolean;
  readonly properties?: Readonly<Record<string, Schema>>;
  readonly required?: readonly string[];
  readonly anyOf?: readonly Schema[];
}

export interface Description {
  readonly $defs: Readonly<Record<string, Schema>>;
  readonly methods: readonly { readonly name: string; readonly result?: Schema }[];
}

/** A description's methods and named types, read from its file. */
export function readDescription(path: string): Description {
  return JSON.parse(readFileSync(path, "utf8")) as Description;
}

// A nullable type is a pair of the type and null.
const nonNull = (schema: Schema): Schema => schema.anyOf?.find((branch) => branch.type !== "null") ?? schema;

// An absent omittable field of a struct is written as null, so that absent and null compare equal (wire/interface.md section 5).
function fillOmittable(description: Description, schema: Schema, value: Value): Value {
  const type = nonNull(schema);
  const { items } = type;
  if (isArray(value) && items !== undefined) return value.map((item) => fillOmittable(description, items, item));
  if (isObject(value) && typeof type.additionalProperties === "object") {
    const element = type.additionalProperties;
    return new Map([...value].map(([key, item]) => [key, fillOmittable(description, element, item)] as const));
  }
  const named = type.$ref === undefined ? undefined : description.$defs[type.$ref.slice("#/$defs/".length)];
  if (named?.properties !== undefined && isObject(value)) {
    const filled = new Map(value);
    for (const [name, property] of Object.entries(named.properties)) {
      const present = filled.get(name);
      if (present !== undefined) filled.set(name, fillOmittable(description, property, present));
      else if (!named.required?.includes(name)) filled.set(name, null);
    }
    return filled;
  }
  return value;
}

function resultEqual(description: Description, method: string, want: JsonNode, got: JsonNode): boolean {
  const result = description.methods.find((m) => m.name === method)?.result;
  const fill = (node: JsonNode): Value => (result === undefined ? valueOf(node) : fillOmittable(description, result, valueOf(node)));
  const [expected, actual] = [fill(want), fill(got)];
  if (method === "echo_scalars" || method === "echo_optional" || method === "echo_collections") {
    return objectEqual(expected, actual, (field, a, b) => fieldEqual(method, field, a, b));
  }
  return jsonEqual(expected, actual);
}

// --- The identity of a refusal

// What can belong to an identity: a letter, a digit, "@", ".", "_", "-" or "+".
const inIdentity = (char: string | undefined): boolean => char !== undefined && /[A-Za-z0-9@._+-]/.test(char);

// The first offset at or after `from` where `token` stands as a token of its own, or -1.
function tokenIndex(text: string, token: string, from: number): number {
  for (let at = from; token !== "" && at < text.length; ) {
    const found = text.indexOf(token, at);
    if (found < 0) break;
    const end = found + token.length;
    if (!inIdentity(text[found - 1]) && !inIdentity(text[end])) return found;
    at = found + 1;
  }
  return -1;
}

function identityCount(text: string, identity: string): number {
  let n = 0;
  for (let at = tokenIndex(text, identity, 0); at >= 0; at = tokenIndex(text, identity, at + 1)) n += 1;
  return n;
}

/** A refusal by a described provider names its identity exactly once as a token, and never repeats the caller's header as a token of its own. */
export function assertIdentityRule(message: string, identity: string, sent: string): string | undefined {
  const count = identityCount(message, identity);
  if (count !== 1) return `the message ${JSON.stringify(message)} names the provider identity ${identity} ${count} time(s) as a token, expected once`;
  if (sent === "") return undefined;
  const at = tokenIndex(message, identity, 0);
  // The identity is taken out first, so a bare name is not found inside it.
  const rest = `${message.slice(0, at)} ${message.slice(at + identity.length)}`;
  return tokenIndex(rest, sent, 0) >= 0 ? `the message ${JSON.stringify(message)} repeats the caller's header ${JSON.stringify(sent)}` : undefined;
}

// --- One answer

/** A value as plain JSON, for a message. */
function show(node: JsonNode): string {
  const plain = (value: Value): unknown => {
    if (isNumber(value)) return Number(value.number);
    if (isArray(value)) return value.map(plain);
    if (isObject(value)) return Object.fromEntries([...value].map(([key, item]) => [key, plain(item)]));
    return value;
  };
  return JSON.stringify(plain(valueOf(node)));
}

/** What an answer is read for: the dispatcher's `Response`, without the host's own type. */
export interface Answer {
  readonly status: number;
  readonly headers: { get(name: string): string | null };
  arrayBuffer(): Promise<ArrayBuffer>;
}

/** The provider a case is sent to. */
export interface Provider {
  readonly name: string;
  readonly identity: string;
}

// The ready health body is exactly {"ok": true}; neither a health body nor any other names an interface.
function healthFaults(subject: Case, body: string, bytes: Uint8Array, provider: Provider): string[] {
  const found: string[] = [];
  if (body.includes(provider.name)) found.push("the health body names an interface");
  try {
    if (subject.expect.outcome === "ok") {
      const parsed = parseJson(bytes, { maxDepth: MAX_MESSAGE_DEPTH });
      const ok = parsed.ok && parsed.value.kind === "object" && parsed.value.members.length === 1 ? parsed.value.members[0] : undefined;
      if (ok?.key.value !== "ok" || ok.value.kind !== "literal" || ok.value.value !== true) found.push('the ready health body is not {"ok": true}');
    } else {
      const envelope = strictEnvelope(bytes);
      if (envelope.ok || envelope.code !== subject.expect.code) found.push(`expected the health error ${subject.expect.code}`);
    }
  } catch (caught) {
    found.push(caught instanceof Error ? caught.message : String(caught));
  }
  return found;
}

/** The faults of `response` against what `subject` expects; none when it is as the vectors say. */
export async function faults(subject: Case, response: Answer, description: Description, provider: Provider): Promise<string[]> {
  const { expect } = subject;
  const bytes = new Uint8Array(await response.arrayBuffer());
  const body = new TextDecoder().decode(bytes);
  const found: string[] = [];
  if (response.status !== expect.status) found.push(`expected HTTP ${expect.status}, got ${response.status} (${body})`);
  const version = response.headers.get("x-caravan-rpc-version");
  if (version !== "2") found.push(`X-Caravan-Rpc-Version is ${JSON.stringify(version)}`);
  const contentType = response.headers.get("content-type");
  if ((contentType ?? "").split(";")[0]!.trim().toLowerCase() !== "application/json") found.push(`Content-Type is ${JSON.stringify(contentType)}`);
  if (subject.source === "health") return [...found, ...healthFaults(subject, body, bytes, provider)];

  let envelope: Envelope;
  try {
    envelope = strictEnvelope(bytes);
  } catch (caught) {
    return [...found, `${caught instanceof Error ? caught.message : String(caught)} (${body})`];
  }
  if (expect.outcome === "ok") {
    if (!envelope.ok) return [...found, `expected a result, got the error ${envelope.code} (${envelope.message})`];
    if (expect.result !== undefined && !resultEqual(description, subject.resultMethod, expect.result, envelope.result)) {
      found.push(`result mismatch: want ${show(expect.result)}, got ${show(envelope.result)}`);
    }
    return found;
  }

  if (envelope.ok) return [...found, `expected the error ${expect.code}, got a result`];
  if (envelope.code !== expect.code) found.push(`expected error.code ${expect.code}, got ${envelope.code} (${envelope.message})`);
  if (expect.message !== undefined && envelope.message !== expect.message) {
    found.push(`expected error.message ${JSON.stringify(expect.message)}, got ${JSON.stringify(envelope.message)}`);
  }
  if (envelope.code === "interface-mismatch") {
    const fault = assertIdentityRule(envelope.message, provider.identity, subject.sent);
    if (fault !== undefined) found.push(fault);
  }
  const { details } = expect;
  if (details === undefined) return found;
  if (details.kind === "literal" && details.raw === "null") {
    if (envelope.details !== undefined) found.push("expected no details key in the answer");
  } else if (envelope.details === undefined || !jsonEqual(valueOf(details), valueOf(envelope.details))) {
    found.push(`error.details mismatch: want ${show(details)}, got ${envelope.details === undefined ? "none" : show(envelope.details)}`);
  }
  return found;
}
