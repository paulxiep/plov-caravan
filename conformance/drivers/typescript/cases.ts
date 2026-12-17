// The requests a provider is sent, derived from the published vectors and never
// listed here (wire/wire-v2.md section 7): from `wire-v2.json` the `health` and
// `server-raw` vectors, from `versions.json` every `described` case, minus the
// bare vectors a described case replaces. The bare interface header is
// rewritten to the provider's identity, as the conformance runner does.

import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { type JsonNode, parseJson } from "../../../rpc/typescript/dist/json.js";

/** A fixture file can contain messages deeper than the wire allows. */
const READ_DEPTH = 1024;

const HERE = dirname(fileURLToPath(import.meta.url));
const VECTORS = join(HERE, "..", "..", "vectors");

export const BARE_INTERFACE = "Conformance";
export const HEADER_INTERFACE = "X-Caravan-Rpc-Interface";

/** What a case expects of the answer; `result` and `details` are as the vector writes them. */
export interface Expectation {
  readonly status: number;
  readonly outcome: "ok" | "error";
  readonly code?: string;
  readonly message?: string;
  readonly result?: JsonNode;
  readonly details?: JsonNode;
}

export interface Case {
  readonly id: string;
  readonly source: "health" | "raw" | "described";
  readonly method: "GET" | "POST";
  readonly path: string;
  readonly headers: readonly (readonly [string, string])[];
  readonly body: Uint8Array;
  /** The wire method the result is of; "" when the path names none. */
  readonly resultMethod: string;
  /** The interface header as sent; "" when none is. A refusal must not repeat it. */
  readonly sent: string;
  readonly expect: Expectation;
}

export interface Selection {
  readonly provider: { readonly name: string; readonly version: string; readonly identity: string };
  readonly token: string;
  readonly maxBodyBytes: number;
  readonly cases: readonly Case[];
  /** How many `server-raw` vectors the bare suite holds, and the ids a described case stands for. */
  readonly rawVectors: number;
  readonly replaced: readonly string[];
}

type Fields = ReadonlyMap<string, JsonNode>;

/** A file's bytes and what they hold; a node's `start` and `end` index the bytes. */
function load(path: string): { readonly bytes: Uint8Array; readonly root: JsonNode } {
  const bytes = readFileSync(path);
  const parsed = parseJson(bytes, { maxDepth: READ_DEPTH });
  if (!parsed.ok) throw new Error(`${path}: ${parsed.fault.reason} at byte ${parsed.fault.offset}`);
  return { bytes, root: parsed.value };
}

function fields(node: JsonNode | undefined, what: string): Fields {
  if (node?.kind !== "object") throw new Error(`${what} is not an object`);
  const out = new Map<string, JsonNode>();
  for (const { key, value } of node.members) {
    if (out.has(key.value)) throw new Error(`${what} repeats ${key.value}`);
    out.set(key.value, value);
  }
  return out;
}

function list(node: JsonNode | undefined, what: string): readonly JsonNode[] {
  if (node?.kind !== "array") throw new Error(`${what} is not an array`);
  return node.items;
}

function text(from: Fields, key: string, what: string): string {
  const node = from.get(key);
  if (node?.kind !== "string") throw new Error(`${what}.${key} is not a string`);
  return node.value;
}

function maybeText(from: Fields, key: string): string | undefined {
  const node = from.get(key);
  return node?.kind === "string" ? node.value : undefined;
}

function integer(from: Fields, key: string): number | undefined {
  const node = from.get(key);
  return node?.kind === "number" ? node.value : undefined;
}

function expectation(node: JsonNode | undefined, what: string): Expectation {
  const from = fields(node, `${what}.expect`);
  const status = integer(from, "status");
  const outcome = maybeText(from, "outcome");
  if (status === undefined || (outcome !== "ok" && outcome !== "error")) throw new Error(`${what}.expect has no status or outcome`);
  const code = maybeText(from, "code");
  const message = maybeText(from, "message");
  const result = from.get("result");
  const details = from.get("details");
  return {
    status,
    outcome,
    ...(code === undefined ? {} : { code }),
    ...(message === undefined ? {} : { message }),
    ...(result === undefined ? {} : { result }),
    ...(details === undefined ? {} : { details }),
  };
}

const utf8 = new TextEncoder();

// The wire's base64 of the vectors is the standard padded form.
const base64 = (encoded: string): Uint8Array => new Uint8Array(Buffer.from(encoded, "base64"));

function repeated(bytes: number): Uint8Array {
  return utf8.encode(`{"args":{"pad":"${"a".repeat(bytes)}"}}`);
}

/** A bare vector's body: exactly one of the fields the schema allows, as the runner builds it. */
function rawBody(from: Fields, id: string): Uint8Array {
  const encoded = maybeText(from, "raw_body_base64");
  if (encoded !== undefined) return base64(encoded);
  const body = utf8.encode(maybeText(from, "raw_body") ?? "");
  const pad = integer(from, "pad_body_to_bytes");
  if (pad !== undefined) {
    if (pad < body.length) throw new Error(`${id}: pad_body_to_bytes is below the body`);
    return new Uint8Array([...body, ...utf8.encode(" ".repeat(pad - body.length))]);
  }
  const repeat = integer(from, "repeat_body_bytes");
  return repeat !== undefined && repeat > 0 ? repeated(repeat) : body;
}

function headersOf(from: Fields | undefined, identity: string): [string, string][] {
  const out: [string, string][] = [];
  for (const [name, value] of from ?? []) {
    if (value.kind !== "string") throw new Error(`header ${name} is not a string`);
    // The runner sends the provider's identity wherever a bare vector sends the bare name.
    out.push([name, name.toLowerCase() === HEADER_INTERFACE.toLowerCase() && value.value === BARE_INTERFACE ? identity : value.value]);
  }
  return out;
}

function sentInterface(headers: readonly (readonly [string, string])[]): string {
  return headers.find(([name]) => name.toLowerCase() === HEADER_INTERFACE.toLowerCase())?.[1] ?? "";
}

/** The vectors a provider at `description` is sent, and the numbers a reader checks them against. */
export function selectCases(description: string): Selection {
  const provider = JSON.parse(readFileSync(description, "utf8")) as { name: string; version: string };
  const identity = `${provider.name}@${provider.version}`;

  const wire = fields(load(join(VECTORS, "wire-v2.json")).root, "wire-v2.json");
  const versionsFile = load(join(VECTORS, "versions.json"));
  const versions = fields(versionsFile.root, "versions.json");
  if (text(versions, "provider", "versions.json") !== provider.version) throw new Error(`versions.json is written for another provider than ${identity}`);
  const token = text(wire, "sharedToken", "wire-v2.json");
  const maxBodyBytes = integer(wire, "maxBodyBytes");
  if (maxBodyBytes === undefined) throw new Error("wire-v2.json has no maxBodyBytes");

  const described = list(versions.get("described"), "versions.json.described").map((node) => fields(node, "a described case"));
  const replaced = described.flatMap((from) => maybeText(from, "replaces") ?? []);

  const cases: Case[] = [];
  let rawVectors = 0;
  for (const node of list(wire.get("vectors"), "wire-v2.json.vectors")) {
    const from = fields(node, "a vector");
    const id = text(from, "id", "a vector");
    const kind = text(from, "kind", id);
    if (kind !== "health" && kind !== "server-raw") continue;
    if (kind === "server-raw") rawVectors += 1;
    if (replaced.includes(id)) continue;
    const method = text(from, "http_method", id);
    if (method !== "GET" && method !== "POST") throw new Error(`${id}: ${method} is no method of the wire`);
    const path = text(from, "path", id);
    const headers = headersOf(from.get("headers") === undefined ? undefined : fields(from.get("headers"), `${id}.headers`), identity);
    cases.push({
      id,
      source: kind === "health" ? "health" : "raw",
      method,
      path,
      headers,
      body: rawBody(from, id),
      resultMethod: path.startsWith(`/_caravan/rpc/${provider.name}/`) ? path.slice(`/_caravan/rpc/${provider.name}/`.length) : "",
      sent: sentInterface(headers),
      expect: expectation(from.get("expect"), id),
    });
  }

  for (const from of described) {
    const id = text(from, "id", "a described case");
    const wireMethod = text(from, "method", id);
    const header = maybeText(from, "header");
    const args = from.get("args");
    const repeat = integer(from, "repeat_body_bytes");
    const headers: [string, string][] = [
      ["Content-Type", "application/json"],
      ["X-Caravan-Rpc-Version", "2"],
      ["Authorization", `Bearer ${token}`],
      ...(header === undefined ? [] : [[HEADER_INTERFACE, header] as [string, string]]),
    ];
    // The arguments are sent as the vector spells them.
    const body = args !== undefined ? new Uint8Array([...utf8.encode('{"args":'), ...versionsFile.bytes.subarray(args.start, args.end), 0x7d]) : repeated(repeat ?? 0);
    cases.push({
      id,
      source: "described",
      method: "POST",
      path: `/_caravan/rpc/${provider.name}/${wireMethod}`,
      headers,
      body,
      resultMethod: wireMethod,
      sent: header ?? "",
      expect: expectation(from.get("expect"), id),
    });
  }
  return { provider: { ...provider, identity }, token, maxBodyBytes, cases, rawVectors, replaced };
}

