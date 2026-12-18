// A Caravan RPC caller with no SDK, written from wire/wire-v2.md and
// wire/startup-v2.md alone. Its one import is strict.ts, its own check of the
// three rules of JSON text, which JSON.parse alone does not keep. It makes one
// call, Conformance.async_echo with text "pong", and prints one JSON outcome line:
//
//   {"outcome":"ok","result":<json>}
//   {"outcome":"error","category":"auth|contract|remote|transport","status":<n>,"code":"<code>","message":"<text>"}
//
// Exit status: 0 once the line is written, whatever the outcome; 2 for unusable
// settings. An unexpected failure is not caught: the process crashes.
//
// Run with `node caller.ts` (Node strips the types); check with `tsc --noEmit`.

import { jsonFault } from "./strict.ts";

type Outcome =
  | { outcome: "ok"; result: unknown }
  | {
      outcome: "error";
      category: "auth" | "contract" | "remote" | "transport";
      status: number;
      code: string;
      message: string;
    };

type Settings = { base: string; token: string | undefined };

const TIMEOUT_MS = 30_000;

// An empty setting is unset (startup-v2.md section 2).
function setting(name: string): string | undefined {
  const value = process.env[name];
  return value === undefined || value === "" ? undefined : value;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

// JSON.parse turns 1e999 into Infinity; the wire allows finite numbers only.
function allFinite(value: unknown): boolean {
  if (typeof value === "number") {
    return Number.isFinite(value);
  }
  if (Array.isArray(value)) {
    return value.every(allFinite);
  }
  if (isRecord(value)) {
    return Object.values(value).every(allFinite);
  }
  return true;
}

function onlyKeys(value: Record<string, unknown>, allowed: readonly string[]): boolean {
  return Object.keys(value).every((key) => allowed.includes(key));
}

// A base address is the grammar the SDKs share: `http` or `https`, a host
// (letters, digits, dots and hyphens, or a bracketed IPv6 address), an optional
// port of 1 to 65535, and an optional trailing "/". No userinfo, path, query or
// fragment. The original text is checked before any URL parsing, which would
// read a backslash as a slash. One trailing "/" is dropped before the wire path
// is appended.
const BASE_ADDRESS = /^https?:\/\/(\[[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*\]|[A-Za-z0-9.-]+)(?::([0-9]{1,5}))?\/?$/;

function parseBase(address: string): string | undefined {
  const match = BASE_ADDRESS.exec(address);
  if (match === null) {
    return undefined;
  }
  const host = match[1] ?? "";
  const port = match[2];
  if (port !== undefined && (Number(port) < 1 || Number(port) > 65535)) {
    return undefined;
  }
  if (host.startsWith("[")) {
    // The URL parser is used only to check that the brackets hold an IPv6 address.
    try {
      new URL(`http://${host}/`);
    } catch {
      return undefined;
    }
  }
  return address.endsWith("/") ? address.slice(0, -1) : address;
}

// The caller's token order (startup-v2.md section 7.2) without the explicit
// argument and the peer table: the interface's token, else the shared secret,
// else none. A selected token is visible ASCII only (section 7.4).
function readSettings(): Settings | string {
  const address = setting("CARAVAN_RPC_PEER_CONFORMANCE");
  if (address === undefined) {
    return "CARAVAN_RPC_PEER_CONFORMANCE is not set";
  }
  const base = parseBase(address);
  if (base === undefined) {
    return "CARAVAN_RPC_PEER_CONFORMANCE is not a base address";
  }
  const token = setting("CARAVAN_RPC_TOKEN_CONFORMANCE") ?? setting("CARAVAN_RPC_SHARED_SECRET");
  if (token !== undefined && !/^[\x21-\x7e]+$/.test(token)) {
    return "the selected token holds a byte outside 0x21-0x7E";
  }
  return { base, token };
}

function failure(
  category: "auth" | "contract" | "remote" | "transport",
  status: number,
  code: string,
  message: string,
): Outcome {
  return { outcome: "error", category, status, code, message };
}

const TOKEN = "[A-Za-z0-9!#$%&'*+.^_`|~-]+";
const QUOTED = '"(?:[\\t !#-\\[\\]-~\\x80-\\xff]|\\\\[\\t -~\\x80-\\xff])*"';
const ASCII_JSON_MEDIA = "[Aa][Pp][Pp][Ll][Ii][Cc][Aa][Tt][Ii][Oo][Nn]/[Jj][Ss][Oo][Nn]";
const JSON_MEDIA = new RegExp(`^${ASCII_JSON_MEDIA}(?:[ \\t]*;[ \\t]*${TOKEN}=(?:${TOKEN}|${QUOTED}))*$`);
const MEDIA_PARAM = new RegExp(`[ \\t]*;[ \\t]*(${TOKEN})=(?:${TOKEN}|${QUOTED})`, "g");

function trimOws(header: string | null): string | null {
  return header === null ? null : header.replace(/^[ \t]+|[ \t]+$/g, "");
}

function isJsonContentType(header: string | null): boolean {
  if (typeof header !== "string") return false;
  const trimmed = header.replace(/^[ \t]+|[ \t]+$/g, "");
  if (!JSON_MEDIA.test(trimmed)) return false;
  const seen = new Set<string>();
  MEDIA_PARAM.lastIndex = "application/json".length;
  for (let m = MEDIA_PARAM.exec(trimmed); m !== null; m = MEDIA_PARAM.exec(trimmed)) {
    const name = m[1]!.toLowerCase();
    if (seen.has(name)) return false;
    seen.add(name);
  }
  return true;
}

function hasValidWireHeaders(response: Response): boolean {
  return trimOws(response.headers.get("x-caravan-rpc-version")) === "2" && isJsonContentType(response.headers.get("content-type"));
}

// On any other status the status decides the category; the body only supplies
// code and message when both Wire 2 response headers are valid and the body is
// a strict wire error envelope that keeps the rules of JSON text, and is
// dropped otherwise.
function errorFields(response: Response, body: string | undefined, status: number): { code: string; message: string } {
  if (!hasValidWireHeaders(response) || body === undefined || jsonFault(body) !== undefined) {
    return { code: "", message: `HTTP ${status}` };
  }
  const parsed: unknown = JSON.parse(body);
  if (!allFinite(parsed) || !isRecord(parsed) || !onlyKeys(parsed, ["ok", "error"]) || parsed["ok"] !== false) {
    return { code: "", message: `HTTP ${status}` };
  }
  const error = parsed["error"];
  if (!isRecord(error) || !onlyKeys(error, ["code", "message", "details"])) {
    return { code: "", message: `HTTP ${status}` };
  }
  const code = error["code"];
  const message = error["message"];
  if (typeof code !== "string" || code === "" || typeof message !== "string") {
    return { code: "", message: `HTTP ${status}` };
  }
  return { code, message };
}

// wire-v2.md section 5: a 200 must carry the JSON media type, version header 2
// and a strict envelope; any violation is transport, never remote.
function mapOk(response: Response, body: string | undefined): Outcome {
  const bad = (message: string): Outcome => failure("transport", 200, "", message);
  if (!isJsonContentType(response.headers.get("content-type"))) {
    return bad("200 without Content-Type application/json");
  }
  if (trimOws(response.headers.get("x-caravan-rpc-version")) !== "2") {
    return bad("200 without X-Caravan-Rpc-Version: 2");
  }
  if (body === undefined) {
    return bad("200 with a body that is not valid UTF-8");
  }
  // JSON.parse keeps the last of two equal names and lets half of a surrogate pair
  // through, so the text is checked first: syntax, names, characters and depth.
  const fault = jsonFault(body);
  if (fault !== undefined) {
    return bad(`200 with a body that is not JSON under the wire's rules: ${fault}`);
  }
  const envelope: unknown = JSON.parse(body);
  if (!allFinite(envelope)) {
    return bad("200 with a number outside the finite range");
  }
  if (!isRecord(envelope)) {
    return bad("200 with an envelope that is not a JSON object");
  }
  const ok = envelope["ok"];
  if (ok === true) {
    if (!("result" in envelope) || !onlyKeys(envelope, ["ok", "result"])) {
      return bad("200 ok envelope without result or with unknown keys");
    }
    return { outcome: "ok", result: envelope["result"] };
  }
  if (ok === false) {
    const error = envelope["error"];
    if (!onlyKeys(envelope, ["ok", "error"]) || !isRecord(error) || !onlyKeys(error, ["code", "message", "details"])) {
      return bad("200 error envelope is malformed");
    }
    const code = error["code"];
    const message = error["message"];
    if (typeof code !== "string" || code === "" || typeof message !== "string") {
      return bad("200 error envelope without a code and a message");
    }
    return failure("remote", 200, code, message);
  }
  return bad("200 envelope without a boolean ok");
}

function categoryForNon200(status: number): "auth" | "contract" | "transport" {
  if (status === 401) {
    return "auth";
  }
  if (status === 400 || status === 404 || status === 413) {
    return "contract";
  }
  return "transport";
}

function mapResponse(response: Response, body: string | undefined): Outcome {
  const status = response.status;
  if (status === 200) {
    return mapOk(response, body);
  }
  const { code, message } = errorFields(response, body, status);
  return failure(categoryForNon200(status), status, code, message);
}

async function call(settings: Settings): Promise<Outcome> {
  const payload = new TextEncoder().encode(JSON.stringify({ args: { text: "pong" } }));
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "Content-Length": String(payload.byteLength),
    "X-Caravan-Rpc-Version": "2",
    "X-Caravan-Rpc-Interface": "Conformance",
  };
  if (settings.token !== undefined) {
    headers["Authorization"] = `Bearer ${settings.token}`;
  }
  const url = `${settings.base}/_caravan/rpc/Conformance/async_echo`;
  const once = new ReadableStream({
    start(controller) {
      controller.enqueue(payload);
      controller.close();
    },
  });
  const init: RequestInit & { duplex: "half" } = {
    method: "POST",
    headers,
    body: once,
    duplex: "half",
    redirect: "manual",
    signal: AbortSignal.timeout(TIMEOUT_MS),
  };
  let response: Response;
  try {
    response = await fetch(url, init);
  } catch (error) {
    // The exchange itself failed. fetch reports a refused or reset connection
    // as a TypeError and the deadline as a TimeoutError; those are transport.
    // Anything else is not expected here and is thrown again, so it crashes.
    if (error instanceof TypeError) {
      return failure("transport", 0, "", error.message);
    }
    if (error instanceof DOMException && (error.name === "TimeoutError" || error.name === "AbortError")) {
      return failure("transport", 0, "", error.message);
    }
    throw error;
  }
  let bytes: ArrayBuffer;
  try {
    bytes = await response.arrayBuffer();
  } catch (error) {
    if (error instanceof DOMException && (error.name === "TimeoutError" || error.name === "AbortError")) {
      return failure("transport", 0, "", error.message);
    }
    if (error instanceof TypeError) {
      if (response.status !== 200) {
        const msg = [...error.message].slice(0, 512).join("");
        return failure(categoryForNon200(response.status), response.status, "", msg);
      }
      return failure("transport", 0, "", error.message);
    }
    throw error;
  }
  // A body that is not strict UTF-8 is unreadable, not repaired.
  let body: string | undefined;
  try {
    body = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
  } catch (error) {
    if (!(error instanceof TypeError)) {
      throw error;
    }
    body = undefined;
  }
  return mapResponse(response, body);
}

const settings = readSettings();
if (typeof settings === "string") {
  process.stderr.write(`${settings}\n`);
  process.exitCode = 2;
} else {
  process.stdout.write(`${JSON.stringify(await call(settings))}\n`);
}
