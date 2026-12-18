// What both sides of Wire 2 read: the paths, the headers, the media type, the
// interface version rule (wire/wire-v2.md §1, §2, §4 Step 5) and the W3C trace
// context a call carries.

import { isVersion } from "./description/model.ts";

export const WIRE_VERSION = "2";
export const RPC_PREFIX = "/_caravan/rpc/";
export const HEALTH_PATH = "/_caravan/health";
/** What every route of the wire is under. */
export const ROUTES_PREFIX = "/_caravan/";

export const HEADER_VERSION = "X-Caravan-Rpc-Version";
export const HEADER_INTERFACE = "X-Caravan-Rpc-Interface";

/** The headers of every answer. */
export const ANSWER_HEADERS: Readonly<Record<string, string>> = Object.freeze({
  "Content-Type": "application/json",
  [HEADER_VERSION]: WIRE_VERSION,
});

/**
 * The one decimal length of a repeated or comma-combined field, or undefined
 * if invalid. Compare the digits before converting: different large integers
 * can round to the same number. The caller only compares with a safe limit.
 */
export function declaredLength(value: string): number | undefined {
  let length: string | undefined;
  for (const part of value.split(",")) {
    const digits = part.replace(/^[ \t]+|[ \t]+$/g, "");
    if (!/^[0-9]+$/.test(digits)) return undefined;
    const normalized = digits.replace(/^0+(?=[0-9])/, "");
    if (length !== undefined && normalized !== length) return undefined;
    length = normalized;
  }
  return Number(length);
}

// HTTP parameter values are tokens or quoted strings (RFC 9110 §5.6.6).
const TOKEN = "[A-Za-z0-9!#$%&'*+.^_`|~-]+";
const QUOTED = '"(?:[\\t !#-\\[\\]-~\\x80-\\xff]|\\\\[\\t -~\\x80-\\xff])*"';
const ASCII_JSON_MEDIA = "[Aa][Pp][Pp][Ll][Ii][Cc][Aa][Tt][Ii][Oo][Nn]/[Jj][Ss][Oo][Nn]";
const JSON_MEDIA = new RegExp(`^${ASCII_JSON_MEDIA}(?:[ \\t]*;[ \\t]*${TOKEN}=(?:${TOKEN}|${QUOTED}))*$`);
const MEDIA_PARAM = new RegExp(`[ \\t]*;[ \\t]*(${TOKEN})=(?:${TOKEN}|${QUOTED})`, "g");

/** Whether a `Content-Type` value has the media type `application/json`, non-repeating RFC 9110 parameters allowed. */
export function isJsonMediaType(value: string | null | undefined): boolean {
  if (typeof value !== "string") return false;
  const trimmed = value.replace(/^[ \t]+|[ \t]+$/g, "");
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

/** The W3C trace context of a call: each header's value, `""` when absent. */
export interface TraceContext {
  readonly traceparent: string;
  readonly tracestate: string;
}

/** Where the host keeps the trace context of what runs now. */
export interface TraceStore {
  /** The context bound where this runs, if any. */
  current(): TraceContext | undefined;
  /** Runs `fn` with `context` bound, for it and for everything it starts. */
  run<R>(context: TraceContext, fn: () => R): R;
}

export const NO_TRACE: TraceContext = Object.freeze({ traceparent: "", tracestate: "" });

// ----- Step 5: the interface version -----

// What can belong to an identity: a token in a message is bounded on both
// sides by an end of the message or a character outside this set.
const IDENTITY_CHAR = /[A-Za-z0-9@._+-]/;

/** The offset of the first occurrence of `token` in `text` that stands as a token of its own, or -1. */
function tokenAt(text: string, token: string): number {
  for (let from = 0; token !== ""; ) {
    const at = text.indexOf(token, from);
    if (at < 0) break;
    const end = at + token.length;
    if ((at === 0 || !IDENTITY_CHAR.test(text[at - 1]!)) && (end === text.length || !IDENTITY_CHAR.test(text[end]!))) return at;
    from = at + 1;
  }
  return -1;
}

// `message`, unless it repeats the caller's header as a token of its own:
// then the identity alone. The identity is taken out before looking, so a
// header it contains is not taken for an echo.
function withoutEcho(message: string, header: string, identity: string): string {
  if (header === "") return message;
  const at = tokenAt(message, identity);
  const rest = at < 0 ? message : `${message.slice(0, at)} ${message.slice(at + identity.length)}`;
  return tokenAt(rest, header) >= 0 ? identity : message;
}

/**
 * Step 5 for a described provider `name` at `version`: the `interface-mismatch`
 * message, or undefined when the header is served. A caller is served when
 * it sends the same name and major and a minor not above the provider's; the
 * patch is ignored. Every refusal names the provider's identity once, as a
 * token, and never repeats the caller's header as a token of its own.
 */
export function interfaceMismatch(header: string, name: string, version: string): string | undefined {
  const identity = `${name}@${version}`;
  let message: string;
  if (header === "") {
    message = `missing ${HEADER_INTERFACE} header; provider serves ${identity}`;
  } else {
    const at = header.indexOf("@");
    const callerVersion = at < 0 ? "" : header.slice(at + 1);
    if (at < 0 || header.slice(0, at) !== name) {
      message = `interface mismatch: provider serves ${identity}`;
    } else if (!isVersion(callerVersion)) {
      message = `caller version is not M.n.p; provider serves ${identity}`;
    } else {
      const [major, minor] = version.split(".").map(Number);
      const [callerMajor, callerMinor] = callerVersion.split(".").map(Number);
      if (callerMajor === major && callerMinor! <= minor!) return undefined;
      message = `incompatible caller version ${callerVersion}; provider serves ${identity}`;
    }
  }
  return withoutEcho(message, header, identity);
}
