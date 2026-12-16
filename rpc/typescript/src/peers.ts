// `CARAVAN_RPC_PEERS`: one JSON object from interface name to how it is reached
// (wire/startup-v2.md section 8). The whole table is validated, whichever of its
// entries a process uses.

import { parseBaseAddress } from "./address.ts";
import { type JsonNode, type JsonObject, parseJson } from "./json.ts";
import { encodeUtf8 } from "./utf8.ts";

export type PeerMode = "inproc" | "http" | "function";

export interface PeerEntry {
  readonly mode: PeerMode;
  /** `url`, or `function_url` for a function entry. */
  readonly url?: string;
  /** The name of the setting that holds the address. */
  readonly urlSetting?: string;
  /** The name of the setting that holds the token. */
  readonly tokenSetting?: string;
  readonly timeoutMs?: number;
}

// `lambda` is the older spelling of `function`.
const MODES: ReadonlyMap<string, PeerMode> = new Map<string, PeerMode>([
  ["inproc", "inproc"],
  ["http", "http"],
  ["function", "function"],
  ["lambda", "function"],
]);

const KEYS: Readonly<Record<PeerMode, readonly string[]>> = {
  inproc: ["mode"],
  http: ["mode", "url", "urlSetting", "tokenSetting", "timeout_ms"],
  function: ["mode", "url", "function_url", "timeout_ms"],
};

const INTERFACE_NAME = /^[A-Z][A-Za-z0-9]*$/;
const SETTING_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;
const POSITIVE_INTEGER = /^[1-9][0-9]*$/;

// Entries sit one level inside the table, and nothing inside an entry is an object or an array.
const MAX_DEPTH = 2;

/** The members of `node` by key, or `null` when it is no object or repeats a key. */
function members(node: JsonNode): ReadonlyMap<string, JsonNode> | null {
  if (node.kind !== "object") return null;
  return distinct(node);
}

function distinct(node: JsonObject): ReadonlyMap<string, JsonNode> | null {
  const byKey = new Map<string, JsonNode>();
  for (const { key, value } of node.members) {
    if (byKey.has(key.value)) return null;
    byKey.set(key.value, value);
  }
  return byKey;
}

function text(node: JsonNode | undefined): string | undefined {
  return node?.kind === "string" ? node.value : undefined;
}

function settingName(node: JsonNode | undefined): string | undefined {
  const value = text(node);
  return value !== undefined && SETTING_NAME.test(value) ? value : undefined;
}

function baseAddress(node: JsonNode | undefined): string | undefined {
  const value = text(node);
  return value !== undefined && parseBaseAddress(value) !== null ? value : undefined;
}

// A positive integer is the digits alone: `1.0` and `1e3` are not integers here.
function timeout(node: JsonNode | undefined): number | undefined {
  return node?.kind === "number" && POSITIVE_INTEGER.test(node.raw) ? Number(node.raw) : undefined;
}

/** Exactly one of `a` and `b` is present. */
function oneOf(fields: ReadonlyMap<string, JsonNode>, a: string, b: string): boolean {
  return fields.has(a) !== fields.has(b);
}

function entry(node: JsonNode): PeerEntry | null {
  const fields = members(node);
  const modeText = text(fields?.get("mode"));
  const mode = modeText === undefined ? undefined : MODES.get(modeText);
  if (fields === null || mode === undefined) return null;
  if (![...fields.keys()].every((key) => KEYS[mode].includes(key))) return null;
  const timeoutMs = timeout(fields.get("timeout_ms"));
  if (fields.has("timeout_ms") && timeoutMs === undefined) return null;
  const withTimeout = timeoutMs === undefined ? {} : { timeoutMs };
  if (mode === "inproc") return { mode };
  if (mode === "function") {
    if (!oneOf(fields, "url", "function_url")) return null;
    const url = baseAddress(fields.get("url") ?? fields.get("function_url"));
    return url === undefined ? null : { mode, url, ...withTimeout };
  }
  if (!oneOf(fields, "url", "urlSetting")) return null;
  const url = baseAddress(fields.get("url"));
  const urlSetting = settingName(fields.get("urlSetting"));
  const tokenSetting = settingName(fields.get("tokenSetting"));
  if (fields.has("url") && url === undefined) return null;
  if (fields.has("urlSetting") && urlSetting === undefined) return null;
  if (fields.has("tokenSetting") && tokenSetting === undefined) return null;
  return {
    mode,
    ...(url === undefined ? {} : { url }),
    ...(urlSetting === undefined ? {} : { urlSetting }),
    ...(tokenSetting === undefined ? {} : { tokenSetting }),
    ...withTimeout,
  };
}

/** The table by interface name, or `null` when the table or any entry is invalid. */
export function parsePeers(source: string): ReadonlyMap<string, PeerEntry> | null {
  const parsed = parseJson(encodeUtf8(source), { maxDepth: MAX_DEPTH });
  const table = parsed.ok ? members(parsed.value) : null;
  if (table === null) return null;
  const out = new Map<string, PeerEntry>();
  for (const [name, node] of table) {
    const parsedEntry = entry(node);
    if (!INTERFACE_NAME.test(name) || parsedEntry === null) return null;
    out.set(name, parsedEntry);
  }
  return out;
}
