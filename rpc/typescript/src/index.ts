// caravan-rpc: the SDK on Node. One runtime, whose settings are the process
// environment (read once, at the first client), whose trace context follows
// the async calls of what it runs, and whose credentials are compared in
// constant time by node:crypto.

import { AsyncLocalStorage } from "node:async_hooks";
import { createHash, timingSafeEqual } from "node:crypto";
import { createRuntime, type Runtime } from "./runtime.ts";
import type { TraceContext } from "./wire.ts";

const contexts = new AsyncLocalStorage<TraceContext>();
// Equal-length digests: timingSafeEqual compares only buffers of one length.
const digest = (bytes: Uint8Array): Uint8Array => createHash("sha256").update(bytes).digest();

const runtime: Runtime = createRuntime({
  settings: () => process.env,
  trace: { current: () => contexts.getStore(), run: (context, fn) => contexts.run(context, fn) },
  equal: (a, b) => timingSafeEqual(digest(a), digest(b)),
  report: (error) => console.error("caravan-rpc: a provider threw an error its caller receives only by name and message:", error),
});

/** Registers `provider` for `wagon`, replacing any earlier one; it is called from the next call on. */
export const provide: Runtime["provide"] = runtime.provide;
/** A frozen object with one function per method of `wagon`, each calling it where the settings and the process say. */
export const client: Runtime["client"] = runtime.client;
/** The trace context bound where this runs: empty strings when none is. */
export const currentTraceContext: Runtime["currentTraceContext"] = runtime.currentTraceContext;
/** Runs `fn` with `context` bound, for it and for every call it makes. */
export const withTraceContext: Runtime["withTraceContext"] = runtime.withTraceContext;

export {
  type DeclaredErrorArguments,
  type RemoteErrorOptions,
  RpcAuthError,
  RpcContractError,
  RpcDeclaredError,
  RpcError,
  RpcRemoteError,
  RpcTransportError,
  StartupRefusal,
  type TransportErrorOptions,
} from "./errors.ts";
export type { ClientOptions } from "./runtime.ts";
export type { Caller, Wagon } from "./wagon.ts";
export type { TraceContext } from "./wire.ts";
