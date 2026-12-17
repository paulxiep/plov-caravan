// The serving side of Wire 2: health, and the eight checks of a call in their
// order (wire/wire-v2.md §4), over a request's headers and a body reader that
// is called no earlier than Step 6, so no refused request has a byte of its
// body read. `fetchHandler` adapts it to the Web `Request` and `Response`.
//
// Every 401 is the same bytes and headers, for a known interface and an
// unknown one alike, and the credential is compared once, in constant time
// by the adapter's `equal`, whether or not a token is configured.

import { CodecFault, encodeJson, MAX_NESTING } from "./codec.ts";
import { RpcDeclaredError, RpcRemoteError } from "./errors.ts";
import { parseJson } from "./json.ts";
import { knownWagon, type KnownWagon } from "./registry.ts";
import { encodeUtf8 } from "./utf8.ts";
import type { Wagon } from "./wagon.ts";
import { web, type WebRequest, type WebResponse, type WebStream } from "./web.ts";
import { ANSWER_HEADERS, declaredLength, HEADER_INTERFACE, HEADER_VERSION, HEALTH_PATH, interfaceMismatch, isJsonMediaType, RPC_PREFIX, type TraceStore, WIRE_VERSION } from "./wire.ts";

/** A request as the dispatcher reads it. */
export interface WireRequest {
  readonly method: string;
  readonly path: string;
  /** Every field as received, repeats included. */
  readonly headers: Iterable<readonly [string, string]>;
  /** Reads the body once, stopping as soon as it exceeds `limit`. Called at Step 6 at the earliest. */
  readBody(limit: number): Promise<{ readonly tooLarge: true } | { readonly tooLarge: false; readonly bytes: Uint8Array }>;
}

export interface WireResponse {
  readonly status: number;
  readonly headers: Readonly<Record<string, string>>;
  readonly body: Uint8Array<ArrayBuffer>;
}

export interface DispatcherOptions {
  /** The interfaces served, each with its own bearer token when it has one. */
  readonly interfaces: readonly { readonly wagon: Wagon<any, any>; readonly token?: string }[];
  readonly auth: "bearer" | "none";
  /** The token of a served interface that has none of its own. */
  readonly sharedToken?: string;
  readonly maxBodyBytes: number;
  /** False while starting or draining. */
  ready(): boolean;
  /** The provider registered for `wagon` when the call is made. */
  provider(wagon: object): unknown;
  /** Compares two credentials in constant time. */
  equal(a: Uint8Array, b: Uint8Array): boolean;
  readonly trace: TraceStore;
  /** Receives what a provider threw that is answered as an undeclared error. */
  report(error: unknown): void;
}

export type Dispatch = (request: WireRequest) => Promise<WireResponse>;

// Compared against when no token is configured, so that the comparison is made all the same.
const DUMMY_TOKEN = encodeUtf8("caravan-dummy-constant-time-token");
const BEARER = "Bearer ";

function answer(status: number, payload: string): WireResponse {
  return { status, headers: ANSWER_HEADERS, body: encodeUtf8(payload) };
}

function refusal(status: number, code: string, message: string, details?: string): WireResponse {
  if (!code.isWellFormed() || !message.isWellFormed()) {
    return answer(500, '{"ok":false,"error":{"code":"internal","message":"invalid Unicode in error"}}');
  }
  const tail = details === undefined ? "" : `,"details":${details}`;
  return answer(status, `{"ok":false,"error":{"code":${JSON.stringify(code)},"message":${JSON.stringify(message)}${tail}}}`);
}

/** `500 internal` for a provider that broke its contract. The caller cannot mend it, so `report` gets it too, with what was thrown. */
function brokenProvider(method: string, message: string, report: (error: unknown) => void, cause?: unknown): WireResponse {
  report(new Error(`${method}: ${message}`, cause === undefined ? undefined : { cause }));
  return refusal(500, "internal", message);
}

const UNAUTHENTICATED = (): WireResponse => refusal(401, "unauthenticated", "missing or invalid bearer token");
const UNAVAILABLE = (): WireResponse => refusal(503, "unavailable", "server is unavailable");

interface Route {
  readonly wagon: KnownWagon;
  readonly token: Uint8Array | undefined;
}

/** The dispatcher of the interfaces `options` serves. */
export function createDispatcher(options: DispatcherOptions): Dispatch {
  if (!Number.isSafeInteger(options.maxBodyBytes) || options.maxBodyBytes <= 0) throw new TypeError("caravan-rpc: maxBodyBytes is not a positive integer");
  const routes = new Map<string, Route>();
  for (const { wagon, token } of options.interfaces) {
    const known = knownWagon(wagon);
    if (known === undefined || known.internals.caller) throw new TypeError("caravan-rpc: a served interface is not a wagon a provider's module exports");
    if (routes.has(known.codec.name)) throw new TypeError(`caravan-rpc: ${known.codec.name} is served twice`);
    routes.set(known.codec.name, { wagon: known, token: token === undefined || token === "" ? undefined : encodeUtf8(token) });
  }
  const shared = options.sharedToken === undefined || options.sharedToken === "" ? undefined : encodeUtf8(options.sharedToken);
  const ready = (): boolean => options.ready() && [...routes.values()].every((r) => options.provider(r.wagon.value) !== undefined);
  const report = (error: unknown): void => {
    try {
      options.report(error);
    } catch {
      // What a report does is the host's; it never changes the answer.
    }
  };

  const dispatch: Dispatch = async (request) => {
    // A repeated field is joined with ", " as HTTP allows, and remembered:
    // a repeated Authorization fails authentication outright.
    const fields = new Map<string, string>();
    const repeated = new Set<string>();
    for (const [name, value] of request.headers) {
      const k = name.toLowerCase();
      const before = fields.get(k);
      if (before !== undefined) repeated.add(k);
      fields.set(k, before === undefined ? value : `${before}, ${value}`);
    }
    const method = request.method.toUpperCase();

    if (request.path === HEALTH_PATH) {
      if (method !== "GET") return refusal(405, "bad-request", "health endpoint requires GET");
      return ready() ? answer(200, '{"ok":true}') : UNAVAILABLE();
    }
    if (!request.path.startsWith(RPC_PREFIX)) return refusal(404, "unknown-interface", "unknown rpc endpoint");
    // The route is parsed now and looked up only after Step 2, so an unauthenticated caller learns no name.
    const parts = request.path.slice(RPC_PREFIX.length).split("/");
    const valid = parts.length === 2 && parts[0] !== "" && parts[1] !== "";
    const route = valid ? routes.get(parts[0]!) : undefined;

    // Step 1: the wire version.
    if (fields.get(HEADER_VERSION.toLowerCase()) !== WIRE_VERSION) return refusal(400, "unsupported-version", `expected ${HEADER_VERSION}: ${WIRE_VERSION}`);

    // Step 2: authentication, one comparison whatever the request carries.
    if (options.auth === "bearer") {
      const authorization = fields.get("authorization") ?? "";
      const bearer = authorization.startsWith(BEARER);
      const expected = route?.token ?? shared;
      const matches = options.equal(encodeUtf8(bearer ? authorization.slice(BEARER.length) : ""), expected ?? DUMMY_TOKEN);
      if (!(matches && bearer && expected !== undefined && authorization.length > BEARER.length) || repeated.has("authorization")) return UNAUTHENTICATED();
    }

    // Step 3: readiness.
    if (!ready()) return UNAVAILABLE();

    // Step 4: the interface and the method.
    if (route === undefined) return refusal(404, "unknown-interface", "unknown interface");
    if (method !== "POST") return refusal(405, "bad-request", "rpc endpoint requires POST");
    const target = route.wagon.codec.methods.get(parts[1]!);
    if (target === undefined) return refusal(404, "unknown-method", "unknown method");

    // Step 5: the interface version.
    const codec = route.wagon.codec;
    const mismatch = interfaceMismatch(fields.get(HEADER_INTERFACE.toLowerCase()) ?? "", codec.name, codec.version);
    if (mismatch !== undefined) return refusal(400, "interface-mismatch", mismatch);

    // Step 6: the body's size, then its media type and envelope.
    const limit = options.maxBodyBytes;
    const tooLarge = () => refusal(413, "payload-too-large", `request body exceeds limit of ${limit} bytes`);
    const field = fields.get("content-length");
    if (field !== undefined) {
      const length = declaredLength(field);
      if (length === undefined) return refusal(400, "bad-request", "invalid or conflicting Content-Length");
      if (length > limit) return tooLarge();
    }
    let body: Awaited<ReturnType<WireRequest["readBody"]>>;
    try {
      body = await request.readBody(limit);
    } catch {
      return refusal(400, "bad-request", "failed to read request body");
    }
    if (body.tooLarge || body.bytes.length > limit) return tooLarge();
    if (!isJsonMediaType(fields.get("content-type"))) return refusal(400, "bad-request", "Content-Type must be application/json");
    const parsed = parseJson(body.bytes, { maxDepth: MAX_NESTING, outOfRange: "keep" });
    if (!parsed.ok) return refusal(400, "bad-request", `invalid JSON request body: ${parsed.fault.reason} at byte ${parsed.fault.offset}`);
    const envelope = parsed.value;
    if (envelope.kind !== "object" || envelope.members.length !== 1 || envelope.members[0]!.key.value !== "args") {
      return refusal(400, "bad-request", "request body must be an object with sole key 'args'");
    }
    const argsNode = envelope.members[0]!.value;
    if (argsNode.kind !== "object") return refusal(400, "bad-request", "envelope 'args' must be a JSON object");

    // Step 7: the arguments.
    let args: Record<string, unknown>;
    try {
      args = target.decodeArguments(argsNode);
    } catch (caught) {
      if (caught instanceof CodecFault) return refusal(400, "bad-argument", caught.message);
      throw caught;
    }

    // Step 8: the call, with the request's trace context bound.
    const called = `${codec.name}.${target.name}`;
    const provider = options.provider(route.wagon.value);
    let fn: unknown;
    try {
      fn = (provider as Readonly<Record<string, unknown>> | null | undefined)?.[target.name];
    } catch (caught) {
      report(caught);
      return refusal(500, "internal", "the provider method could not be read");
    }
    if (typeof fn !== "function") return brokenProvider(called, `the provider has no method ${target.name}`, report);
    const trace = { traceparent: fields.get("traceparent") ?? "", tracestate: fields.get("tracestate") ?? "" };
    let result: unknown;
    try {
      result = await options.trace.run(trace, () => (fn as (this: unknown, a: unknown) => unknown).call(provider, args));
    } catch (thrown) {
      try {
        return failure(route.wagon, called, target.lists.bind(target), thrown, report);
      } catch (caught) {
        // A property of the thrown object or of its details can itself throw.
        report(caught);
        return refusal(500, "internal", "the provider error could not be read");
      }
    }
    try {
      return answer(200, `{"ok":true,"result":${target.encodeResult(result)}}`);
    } catch (caught) {
      return brokenProvider(called, `encode result: ${caught instanceof CodecFault ? caught.message : "the result cannot be read"}`, report, caught);
    }
  };
  return async (request) => {
    try {
      return await dispatch(request);
    } catch (caught) {
      // A fault of the SDK or of its host, never the caller's: it ends this call and no other.
      report(caught);
      return refusal(500, "internal", "the request could not be handled");
    }
  };
}

/**
 * What a provider threw, as the answer: a declared error the method lists
 * with its details; any other remote error as it is; anything else as an
 * undeclared error named by its `name`, which is reported.
 */
function failure(wagon: KnownWagon, method: string, lists: (code: string) => boolean, thrown: unknown, report: (error: unknown) => void): WireResponse {
  if (thrown instanceof RpcRemoteError) {
    // Each field is read once, and what is checked is what is sent: a getter may answer differently the next time.
    const code: unknown = thrown.code;
    const message: unknown = thrown.message;
    const details: unknown = thrown.details;
    const declared = thrown instanceof RpcDeclaredError;
    const owner = declared && typeof code === "string" ? wagon.internals.errors.get(code) : undefined;
    if (!declared || (owner !== undefined && thrown instanceof owner && lists(code as string))) {
      if (typeof code !== "string" || code === "" || typeof message !== "string") {
        return brokenProvider(method, "logical error requires a non-empty string code and a string message", report, thrown);
      }
      if (!code.isWellFormed() || !message.isWellFormed()) return brokenProvider(method, "invalid Unicode in error", report, thrown);
      try {
        const text = declared ? wagon.codec.encodeDetails(code, details) : details === undefined || details === null ? undefined : encodeJson(details, 3);
        return refusal(200, code, message, text);
      } catch (caught) {
        if (caught instanceof CodecFault) return brokenProvider(method, `encode error details: ${caught.message}`, report, caught);
        throw caught;
      }
    }
  }
  report(thrown);
  // Of any realm: a test runner may run the provider in another one.
  const error = Error.isError(thrown) ? thrown : undefined;
  const given: unknown = error?.name;
  const text: unknown = error?.message;
  const name = typeof given === "string" && given !== "" ? given : "Error";
  const message = error === undefined ? "a value that is not an Error was thrown" : typeof text === "string" ? text : "";
  return refusal(200, name, message);
}

/** Reads at most `limit` bytes of a stream, once. */
function bodyReader(stream: WebStream | null): WireRequest["readBody"] {
  let used = false;
  return async (limit) => {
    if (used) throw new Error("caravan-rpc: the body is read once");
    used = true;
    if (stream === null) return { tooLarge: false, bytes: new Uint8Array(0) };
    const reader = stream.getReader();
    const chunks: Uint8Array[] = [];
    let size = 0;
    try {
      for (;;) {
        const next = await reader.read();
        if (next.done) break;
        size += next.value.length;
        if (size > limit) {
          // The refusal is decided. Cancellation may fail or wait for another
          // branch of a cloned request, so it must not delay or change the 413.
          void reader.cancel().catch(() => {});
          return { tooLarge: true };
        }
        chunks.push(next.value);
      }
    } finally {
      reader.releaseLock();
    }
    const bytes = new Uint8Array(size);
    let at = 0;
    for (const chunk of chunks) {
      bytes.set(chunk, at);
      at += chunk.length;
    }
    return { tooLarge: false, bytes };
  };
}

/**
 * The dispatcher as a `fetch` handler. A `Request` joins a repeated field
 * with ", ", so a repeated Authorization is not seen as repeated here; its
 * joined value holds a space, which no valid credential does, so it still
 * fails authentication.
 */
export function fetchHandler(dispatch: Dispatch): (request: WebRequest) => Promise<WebResponse> {
  return async (request) => {
    const answered = await dispatch({
      method: request.method,
      path: new web.URL(request.url).pathname,
      headers: request.headers,
      readBody: bodyReader(request.body),
    });
    return new web.Response(answered.body, { status: answered.status, headers: { ...answered.headers } });
  };
}
