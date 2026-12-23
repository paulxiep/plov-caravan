// The SDK's own listener: it binds, answers as starting, ready or draining
// (wire/startup-v2.md §9.1), and closes once it has drained. It knows nothing of
// signals or of `main`.

import { createServer } from "node:http";
import type { ServingPlan } from "../serving.ts";
import { answerNode, EXCHANGE_LIMITS, type ExchangeLimits, type NodeRequest, type NodeResponse } from "./http.ts";

export interface ListenerLimits extends ExchangeLimits {
  /** How long a connection still open after the drain has to end by itself. */
  readonly closeMs: number;
  /** How long a connection may take to send a request's head. */
  readonly headMs: number;
}

export const LISTENER_LIMITS: ListenerLimits = { ...EXCHANGE_LIMITS, closeMs: 1_000, headMs: 60_000 };

export interface Listener {
  /** `host:port`: the host as it was configured, and the port that is bound. */
  readonly address: string;
  readonly port: number;
  readonly draining: boolean;
  /** Settles when the drain begins. */
  readonly stopping: Promise<void>;
  /** Settles when the drain is over: every connection is closed and the interfaces are no longer owned. */
  readonly closed: Promise<void>;
  /** Serves calls from now on, unless the drain has begun. */
  serve(): void;
  /**
   * Begins the drain: health and new calls answer `503` while what began
   * before is completed, however long that takes; then the listener closes.
   */
  drain(): void;
}

/** Binds the address of `plan`, then owns what it serves. Rejects with Node's error, having owned nothing, when the address cannot be bound. */
export async function openListener(plan: ServingPlan, report: (error: unknown) => void, limits: ListenerLimits = LISTENER_LIMITS): Promise<Listener> {
  const { bind } = plan.snapshot;
  if (bind === null) throw new Error("caravan-rpc: there is no address to bind");
  let state: "starting" | "ready" | "draining" = "starting";
  // The requests that began before the drain and are not done; no other holds it.
  let held = 0;
  let closing = false;
  const stopping = Promise.withResolvers<void>();
  const closed = Promise.withResolvers<void>();

  const dispatch = plan.dispatcher(() => state === "ready");
  const answer = (request: NodeRequest, response: NodeResponse): void => {
    const holds = state !== "draining";
    if (holds) held += 1;
    void answerNode(dispatch, request, response, () => state === "draining", limits).then(() => {
      if (!holds) return;
      held -= 1;
      closeWhenDone();
    });
  };
  // Node's limit on a whole request is off: a body has its own limit on
  // silence, and is read for an authenticated caller only. Its limit on a
  // request's head stays, and must then be given.
  const server = createServer({ requestTimeout: 0, headersTimeout: limits.headMs }, answer);
  // `100 Continue` waits until the body is wanted; any other expectation is ignored.
  server.on("checkContinue", answer);
  server.on("checkExpectation", answer);

  const closeWhenDone = (): void => {
    if (state !== "draining" || held > 0 || closing) return;
    closing = true;
    const cut = setTimeout(() => server.closeAllConnections(), limits.closeMs);
    server.close(() => {
      clearTimeout(cut);
      release();
      closed.resolve();
    });
  };

  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen({ host: bind.host.replace(/^\[(.*)\]$/, "$1"), port: bind.port }, () => {
      server.off("error", reject);
      // A connection that could not be accepted; the others go on.
      server.on("error", report);
      resolve();
    });
  });
  // Only a bound address serves, and serving once begun is never undone: after a
  // failed bind the role still decides whose a call is. No connection is accepted
  // before this: those come in a later turn of the event loop.
  const release = plan.own();
  const bound = server.address();
  const port = typeof bound === "object" && bound !== null ? bound.port : bind.port;
  return {
    address: `${bind.host}:${port}`,
    port,
    get draining() {
      return state === "draining";
    },
    stopping: stopping.promise,
    closed: closed.promise,
    serve() {
      if (state === "starting") state = "ready";
    },
    drain() {
      if (state === "draining") return;
      state = "draining";
      stopping.resolve();
      closeWhenDone();
    },
  };
}
