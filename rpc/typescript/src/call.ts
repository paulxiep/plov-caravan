// One Wire 2 request over `fetch` (wire/wire-v2.md §2, §3, §5): sent once,
// never retried, no redirect followed, under one deadline from before the
// request to the last byte of the answer. What comes back is checked as
// strictly as the wire states, and an answer that breaks the contract is a
// transport error, never a remote one. A failed request names the address and
// keeps the platform's error as its cause; nothing names the credential.

import { CodecFault, decodeJson, type MethodCodec, MAX_NESTING } from "./codec.ts";
import { type RpcDeclaredError, RpcAuthError, RpcContractError, RpcRemoteError, RpcTransportError } from "./errors.ts";
import { type JsonNode, type JsonObject, parseJson } from "./json.ts";
import type { KnownWagon } from "./registry.ts";
import { decodeUtf8, firstInvalidUtf8 } from "./utf8.ts";
import { MAX_TIMER_MS, web, type WebHeaders } from "./web.ts";
import { HEADER_INTERFACE, HEADER_VERSION, isJsonMediaType, RPC_PREFIX, type TraceContext, WIRE_VERSION } from "./wire.ts";

/** One call to make over the wire. */
export interface WireCall {
  readonly wagon: KnownWagon;
  readonly method: MethodCodec;
  /** The callee's base address, with or without its trailing `/`. */
  readonly url: string;
  /** The request body, already encoded. */
  readonly body: Uint8Array<ArrayBuffer>;
  /** The bearer credential; none (undefined or empty) sends no `Authorization`. */
  readonly token: string | undefined;
  readonly timeoutMs: number;
  readonly trace: TraceContext;
}

interface Answer {
  readonly status: number;
  readonly redirect: boolean;
  readonly headers: WebHeaders;
  readonly body: Uint8Array<ArrayBuffer>;
}

/** Makes the call: its result in code, or the error the answer maps to. */
export async function callOverWire(call: WireCall): Promise<unknown> {
  const what = `${call.wagon.codec.name}.${call.method.name}`;
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "Content-Length": String(call.body.length),
    [HEADER_VERSION]: WIRE_VERSION,
    [HEADER_INTERFACE]: call.wagon.codec.identity,
  };
  if (call.token !== undefined && call.token !== "") headers["Authorization"] = `Bearer ${call.token}`;
  if (call.trace.traceparent !== "") headers["traceparent"] = call.trace.traceparent;
  if (call.trace.tracestate !== "") headers["tracestate"] = call.trace.tracestate;
  const url = `${call.url.endsWith("/") ? call.url.slice(0, -1) : call.url}${RPC_PREFIX}${call.wagon.codec.name}/${call.method.wire}`;

  const controller = new web.AbortController();
  let expired = false;
  const timer = web.setTimeout(
    () => {
      expired = true;
      controller.abort();
    },
    Math.min(call.timeoutMs, MAX_TIMER_MS),
  );
  let answer: Answer;
  let response: Awaited<ReturnType<typeof web.fetch>>;
  try {
    // `fetch` sends a request again by itself (after a 421, say) when it can read
    // the body again. A stream can be read only once, so the call is sent once.
    const once = new web.ReadableStream({
      start(stream) {
        stream.enqueue(call.body);
        stream.close();
      },
    });
    response = await web.fetch(url, { method: "POST", headers, body: once, duplex: "half", redirect: "manual", signal: controller.signal });
  } catch (caught) {
    web.clearTimeout(timer);
    if (expired) throw new RpcTransportError(`${what}: no complete answer from ${call.url} within ${call.timeoutMs} ms`);
    throw new RpcTransportError(`${what}: the request to ${call.url} failed${reasonOf(caught)}`, { cause: caught });
  }
  try {
    const body = new Uint8Array(await response.arrayBuffer());
    answer = { status: response.status, redirect: response.type === "opaqueredirect", headers: response.headers, body };
  } catch (caught) {
    if (expired) throw new RpcTransportError(`${what}: no complete answer from ${call.url} within ${call.timeoutMs} ms`);
    if (response.status !== 200) {
      const msg = `incomplete response body${reasonOf(caught)}`;
      throw non200Error(what, response.status, "", msg, false, caught);
    }
    throw new RpcTransportError(`${what}: the request to ${call.url} failed${reasonOf(caught)}`, { cause: caught });
  } finally {
    web.clearTimeout(timer);
  }
  return interpret(call, what, answer);
}

// `fetch` fails with a message of its own ("fetch failed") and the reason as its
// cause: a system error code (ECONNREFUSED and the like), or a message.
function reasonOf(caught: unknown): string {
  const cause: unknown = typeof caught === "object" && caught !== null ? (caught as { readonly cause?: unknown }).cause : undefined;
  const code: unknown = typeof cause === "object" && cause !== null ? (cause as { readonly code?: unknown }).code : undefined;
  return typeof code === "string" && /^[A-Z0-9_]+$/.test(code) ? ` (${code})` : "";
}

function trimOws(value: string | null): string | null {
  return value === null ? null : value.replace(/^[ \t]+|[ \t]+$/g, "");
}

function non200Error(what: string, status: number, code: string, message: string, validEnvelope: boolean, cause?: unknown): Error {
  const safeMsg = validEnvelope ? message : capFallback(message, MAX_DIAG);
  if (status === 401) return new RpcAuthError(401, code, safeMsg);
  if (status === 400 || status === 404 || status === 413) return new RpcContractError(status, code, safeMsg);
  if (validEnvelope) {
    return new RpcTransportError(message, { status, code, cause });
  }
  const diag =
    status >= 300 && status < 400 && message === ""
      ? `${what}: answered with a redirect (${status}), which is never followed`
      : `${what}: HTTP ${status}${message === "" ? "" : `: ${message}`}`;
  return new RpcTransportError(capFallback(diag, MAX_DIAG), { status, code, cause });
}

function interpret(call: WireCall, what: string, answer: Answer): unknown {
  const { status } = answer;
  if (answer.redirect) {
    throw new RpcTransportError(capFallback(`${what}: answered with a redirect (${status}), which is never followed`, MAX_DIAG), { status });
  }
  if (status !== 200) {
    const { code, message, validEnvelope } = errorFields(answer.headers, answer.body);
    throw non200Error(what, status, code, message, validEnvelope);
  }
  const broken = (why: string): RpcTransportError => new RpcTransportError(`${what}: HTTP 200 ${why}`, { status: 200 });
  const version = trimOws(answer.headers.get(HEADER_VERSION));
  if (version !== WIRE_VERSION) throw broken(`without ${HEADER_VERSION}: ${WIRE_VERSION}`);
  if (!isJsonMediaType(answer.headers.get("Content-Type"))) throw broken("whose Content-Type is not application/json");
  const parsed = parseJson(answer.body, { maxDepth: MAX_NESTING, outOfRange: "keep" });
  if (!parsed.ok) throw broken(`with malformed JSON: ${parsed.fault.reason} at byte ${parsed.fault.offset}`);
  const envelope = object(parsed.value);
  if (envelope === undefined) throw broken("whose answer is not a JSON object with unique keys");
  const ok = envelope.get("ok");
  if (ok === undefined || ok.kind !== "literal" || typeof ok.value !== "boolean") throw broken('whose "ok" is not a boolean');

  if (ok.value) {
    const result = envelope.get("result");
    if (result === undefined || envelope.size !== 2) throw broken('whose answer is not exactly "ok" and "result"');
    try {
      return call.method.decodeResult(result);
    } catch (caught) {
      if (caught instanceof CodecFault) throw broken(`whose result does not fit the description: ${caught.message}`);
      throw caught;
    }
  }
  const errorNode = envelope.get("error");
  if (errorNode === undefined || envelope.size !== 2) throw broken('whose answer is not exactly "ok" and "error"');
  const error = object(errorNode);
  if (error === undefined) throw broken('whose "error" is not a JSON object with unique keys');
  for (const k of error.keys()) if (k !== "code" && k !== "message" && k !== "details") throw broken(`whose "error" has the unknown key ${JSON.stringify(k)}`);
  const code = error.get("code");
  const message = error.get("message");
  if (code === undefined || code.kind !== "string" || code.value === "") throw broken('whose "error.code" is not a non-empty string');
  if (message === undefined || message.kind !== "string") throw broken('whose "error.message" is not a string');
  if (code.lone || message.lone) throw broken("whose error code or message holds half of a surrogate pair");
  throw remoteError(call, code.value, message.value, error.get("details"), broken);
}

/**
 * The declared error when the method lists `code` and the details fit its
 * declaration (wire/interface.md §6); otherwise the generic remote error with
 * the details as sent.
 */
function remoteError(call: WireCall, code: string, message: string, details: JsonNode | undefined, broken: (why: string) => RpcTransportError): RpcRemoteError | RpcTransportError {
  const declared = call.wagon.internals.errors.get(code);
  if (declared !== undefined && call.method.lists(code)) {
    const decoded = call.wagon.codec.decodeDetails(code, details);
    if (decoded.ok) {
      const make = declared as unknown as new (message: string, options?: { readonly details: unknown }) => RpcDeclaredError<string, unknown>;
      return decoded.details === undefined ? new make(message) : new make(message, { details: decoded.details });
    }
  }
  let raw: unknown;
  try {
    raw = details === undefined || (details.kind === "literal" && details.value === null) ? undefined : decodeJson(details);
  } catch (caught) {
    if (caught instanceof CodecFault) return broken(`whose "error.details" is not plain JSON: ${caught.message}`);
    throw caught;
  }
  return new RpcRemoteError(code, message, { details: raw });
}

/** An object node's members, or undefined when it is no object or repeats a key. */
function object(node: JsonNode): Map<string, JsonNode> | undefined {
  if (node.kind !== "object") return undefined;
  const out = new Map<string, JsonNode>();
  for (const { key, value } of (node as JsonObject).members) {
    if (out.has(key.value)) return undefined;
    out.set(key.value, value);
  }
  return out;
}

// The most of an answer that is no envelope (the page of a proxy, say) kept as a message.
const MAX_TEXT = 500;
const MAX_DIAG = 512;

/** Whether `node` has a name given twice or half of a surrogate pair anywhere. */
function breaksRules(node: JsonNode): boolean {
  switch (node.kind) {
    case "string":
      return node.lone;
    case "array":
      return node.items.some(breaksRules);
    case "object": {
      const names = new Set<string>();
      return node.members.some(({ key, value }) => key.lone || names.size === names.add(key.value).size || breaksRules(value));
    }
    default:
      return false;
  }
}

/** `text` cut to at most `limit` UTF-16 units, never between the halves of a pair. */
function cut(text: string, limit: number = MAX_TEXT): string {
  const high = text.charCodeAt(limit - 1);
  return text.slice(0, high >= 0xd800 && high <= 0xdbff ? limit - 1 : limit);
}

/** Caps a final fallback diagnostic to at most `limit` UTF-16 units without splitting a pair. */
function capFallback(text: string, limit: number): string {
  return text.length > limit ? `${cut(text, limit - 1)}…` : text;
}

function hasValidWireHeaders(headers: WebHeaders): boolean {
  return trimOws(headers.get(HEADER_VERSION)) === WIRE_VERSION && isJsonMediaType(headers.get("Content-Type"));
}

/**
 * The code and message of the body of a status other than 200: those of its
 * envelope when both Wire 2 response headers are valid and the body is a
 * strict error envelope that keeps the rules of JSON text, otherwise no code
 * and the beginning of its text. Nothing is repaired: a body that breaks a rule,
 * at any depth, is no envelope.
 */
function errorFields(headers: WebHeaders, body: Uint8Array): { readonly code: string; readonly message: string; readonly validEnvelope: boolean } {
  if (hasValidWireHeaders(headers)) {
    const parsed = parseJson(body, { maxDepth: MAX_NESTING });
    const envelope = parsed.ok && !breaksRules(parsed.value) ? object(parsed.value) : undefined;
    if (envelope !== undefined && envelope.size === 2) {
      const ok = envelope.get("ok");
      const errorNode = envelope.get("error");
      if (ok?.kind === "literal" && ok.value === false && errorNode !== undefined) {
        const fields = object(errorNode);
        if (fields !== undefined && [...fields.keys()].every((k) => k === "code" || k === "message" || k === "details")) {
          const code = fields.get("code");
          const message = fields.get("message");
          if (code?.kind === "string" && code.value !== "" && message?.kind === "string") {
            return { code: code.value, message: message.value, validEnvelope: true };
          }
        }
      }
    }
  }
  const text = firstInvalidUtf8(body) < 0 ? decodeUtf8(body).trim() : "";
  return { code: "", message: text.length > MAX_TEXT ? `${cut(text)}…` : text, validEnvelope: false };
}
