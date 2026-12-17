// One request and response of node:http, to the dispatcher and back: the same on
// the SDK's own listener and in a server the application owns.
//
// Nothing of a body is read, and no `100 Continue` is written, before the
// dispatcher asks for the body. An answer given while the client still sends
// goes out whole, and the rest of the body is dropped before the connection is
// used again or closed: closing with unread data resets the connection, and a
// client that writes its whole body before it reads would see the reset in
// place of the answer.
//
// Every request that is run is answered: an answer ends the connection only when
// no later request on it was admitted, and none is admitted after that.

import type { IncomingMessage, ServerResponse } from "node:http";
import type { Socket } from "node:net";
import type { Dispatch, WireRequest, WireResponse } from "../dispatch.ts";

/** A request of `node:http`, by the members that tell an `IncomingMessage`: no type here needs Node's. */
export interface NodeRequest {
  readonly method?: string | undefined;
  readonly url?: string | undefined;
  readonly rawHeaders: readonly string[];
  readonly complete: boolean;
}

/** A response of `node:http`, by the members that tell a `ServerResponse`. */
export interface NodeResponse {
  readonly headersSent: boolean;
  statusCode: number;
  writeContinue(): void;
  flushHeaders(): void;
}

/** The bounds of one exchange. */
export interface ExchangeLimits {
  /** How long a body may go without a byte before its read fails. */
  readonly readStallMs: number;
  /** How long an answer may go without progress before its connection closes. */
  readonly writeStallMs: number;
  /** How long, and for how many bytes, an unread body is dropped before its connection is cut. */
  readonly discardMs: number;
  readonly discardBytes: number;
}

export const EXCHANGE_LIMITS: ExchangeLimits = { readStallMs: 30_000, writeStallMs: 30_000, discardMs: 2_000, discardBytes: 16 * 1024 * 1024 };

const CHUNK_BYTES = 64 * 1024;
const CONTINUE = /(?:^|\W)100-continue(?:$|\W)/i;
const ignore = (): void => {};

/** The path of a request target: without its query, and without the scheme and authority of an absolute form. Nothing is decoded or resolved. */
export function pathOf(target: string | undefined): string {
  const path = (target ?? "").replace(/^[A-Za-z][A-Za-z0-9+.-]*:\/\/[^/?#]*/, "").replace(/[?#].*$/s, "");
  return path === "" ? "/" : path;
}

function* fieldsOf(rawHeaders: readonly string[]): Generator<readonly [string, string]> {
  for (let i = 0; i + 1 < rawHeaders.length; i += 2) yield [rawHeaders[i]!, rawHeaders[i + 1]!];
}

// ----- The connection -----

/** What the answers of one connection must agree on. */
interface Connection {
  /** The last request admitted: the only one whose answer may end the connection, or a later one's would be lost. */
  newest: IncomingMessage;
  /** Whether an answer has told the client that the connection ends with it. */
  ending: boolean;
}

const connections = new WeakMap<Socket, Connection>();

/** The connection of `request`, or undefined when an answer has ended it: the client was told, so what follows must not run. */
function admit(request: IncomingMessage): Connection | undefined {
  const { socket } = request;
  const known = connections.get(socket);
  if (known?.ending === true) return undefined;
  const connection = known ?? { newest: request, ending: false };
  connection.newest = request;
  connections.set(socket, connection);
  return connection;
}

// What waits for the end of each connection: one listener on a socket however
// many requests a client pipelines, and nothing kept for a request that is over.
const waiting = new WeakMap<Socket, Set<() => void>>();

/** Calls `callback` when `socket` closes, at once if it has, until the returned function is called. */
function onGone(socket: Socket, callback: () => void): () => void {
  if (socket.destroyed) {
    callback();
    return ignore;
  }
  let callbacks = waiting.get(socket);
  if (callbacks === undefined) {
    const all = new Set<() => void>();
    socket.once("close", () => {
      for (const each of all) each();
    });
    waiting.set(socket, all);
    callbacks = all;
  }
  callbacks.add(callback);
  return () => callbacks.delete(callback);
}

// ----- The request's body -----

function hasBody({ headers }: IncomingMessage): boolean {
  return headers["transfer-encoding"] !== undefined || Number(headers["content-length"] ?? 0) !== 0;
}

/** Whether the client asked to be told to send its body and has not been. */
function awaitsContinue(request: IncomingMessage, response: ServerResponse): boolean {
  // Where the server has no `checkContinue` listener, Node has told it
  // already, as only its own flag says.
  const told = (response as { readonly _sent100?: boolean })._sent100 === true;
  return !told && request.httpVersion === "1.1" && CONTINUE.test(request.headers.expect ?? "");
}

/** Reads the body, at most one chunk beyond `limit`. Rejects when it ends early, or brings no byte for `stallMs`. */
function readBody(request: IncomingMessage, response: ServerResponse, limit: number, stallMs: number): ReturnType<WireRequest["readBody"]> {
  return new Promise((resolve, reject) => {
    if (request.readableDidRead || request.destroyed) return reject(new Error("the body was read before the request reached the mount"));
    const coding = request.headers["transfer-encoding"];
    if (coding !== undefined && coding.trim().toLowerCase() !== "chunked") return reject(new Error("a transfer coding other than chunked"));
    const chunks: Buffer[] = [];
    let size = 0;
    const settled = (): void => {
      clearTimeout(timer);
      request.off("data", data).off("end", end).off("close", closed);
      request.pause();
    };
    const data = (chunk: Buffer): void => {
      timer.refresh();
      size += chunk.length;
      chunks.push(chunk);
      if (size <= limit) return;
      settled();
      resolve({ tooLarge: true });
    };
    const end = (): void => {
      settled();
      resolve({ tooLarge: false, bytes: Buffer.concat(chunks, size) });
    };
    const closed = (): void => {
      settled();
      reject(new Error("the connection closed before the body ended"));
    };
    const timer = setTimeout(() => {
      settled();
      reject(new Error(`no byte of the body for ${stallMs} ms`));
    }, stallMs);
    request.on("data", data).on("end", end).on("close", closed);
    if (awaitsContinue(request, response)) response.writeContinue();
  });
}

/** Drops what the client still sends, until it ends, a bound is met or the connection closes. It never fails. */
function discardBody(request: IncomingMessage, socket: Socket, limits: ExchangeLimits): Promise<void> {
  return new Promise((resolve) => {
    if (request.readableEnded || request.destroyed) return resolve();
    let left = limits.discardBytes;
    const settled = (): void => {
      clearTimeout(timer);
      forget();
      request.off("data", data).off("end", settled).off("close", settled);
      resolve();
    };
    const data = (chunk: Buffer): void => {
      left -= chunk.length;
      if (left <= 0) settled();
    };
    const timer = setTimeout(settled, limits.discardMs);
    let forget = ignore;
    forget = onGone(socket, settled);
    request.on("data", data).on("end", settled).on("close", settled);
    request.resume();
  });
}

// ----- The answer -----

/** Waits for `event` of `response`. Rejects when the connection closes first, or after `stallMs`. */
function progress(response: ServerResponse, socket: Socket, event: "socket" | "drain" | "finish", stallMs?: number): Promise<void> {
  return new Promise((resolve, reject) => {
    const settle = (by: () => void): void => {
      clearTimeout(timer);
      forget();
      response.off(event, done);
      by();
    };
    const done = (): void => settle(resolve);
    const timer = stallMs === undefined ? undefined : setTimeout(() => settle(() => reject(new Error(`the client took nothing for ${stallMs} ms`))), stallMs);
    let forget = ignore;
    response.on(event, done);
    forget = onGone(socket, () => settle(() => reject(new Error("the connection closed"))));
  });
}

async function deliver(answer: WireResponse, request: IncomingMessage, response: ServerResponse, connection: Connection, closing: () => boolean, limits: ExchangeLimits): Promise<void> {
  const { socket } = request;
  const { body } = answer;
  // The answer to a pipelined request waits for those before it, for as long as their calls take.
  if (response.socket === null) await progress(response, socket, "socket");
  const unread = hasBody(request) && !request.complete;
  // A client that was not asked for its body may send it or not, so what follows on the connection could not be told from it.
  const untold = awaitsContinue(request, response);
  connection.ending = (unread && untold) || (closing() && connection.newest === request);
  // Node ends the connection of a client it never told to go on, also when the
  // body is here and calls behind it are running. Telling it then keeps them.
  if (untold && !connection.ending) response.writeContinue();
  response.writeHead(answer.status, {
    ...answer.headers,
    "Content-Length": body.length,
    ...(connection.ending ? { Connection: "close" } : {}),
  });
  if (request.method === "HEAD") {
    response.flushHeaders();
  } else {
    for (let at = 0; at < body.length; at += CHUNK_BYTES) {
      if (!response.write(body.subarray(at, at + CHUNK_BYTES))) await progress(response, socket, "drain", limits.writeStallMs);
    }
  }
  // The length has told the client that the answer is whole. Once its body has
  // ended too, the connection can carry the next request.
  if (unread) await discardBody(request, socket, limits);
  const finished = progress(response, socket, "finish", limits.writeStallMs);
  response.end();
  await finished;
  if (!request.complete) socket.destroy();
}

/**
 * Answers one request. The promise never rejects. It is done when the
 * dispatcher has settled, and with it the provider, and the answer is
 * delivered or its connection gone. `closing` says, once the answer is known,
 * whether the server takes no more requests: the last answer of the connection
 * then ends it.
 */
export async function answerNode(dispatch: Dispatch, req: NodeRequest, res: NodeResponse, closing: () => boolean, limits: ExchangeLimits = EXCHANGE_LIMITS): Promise<void> {
  const request = req as IncomingMessage;
  const response = res as ServerResponse;
  // A client that goes away is no fault of the process.
  request.on("error", ignore);
  response.on("error", ignore);
  const connection = admit(request);
  if (connection === undefined) return;
  try {
    const answer = await dispatch({
      method: request.method ?? "",
      path: pathOf(request.url),
      headers: fieldsOf(request.rawHeaders),
      readBody: (limit) => readBody(request, response, limit, limits.readStallMs),
    });
    await deliver(answer, request, response, connection, closing, limits);
  } catch {
    // The client is gone or takes nothing: there is no one to answer.
    request.socket.destroy();
  }
}
