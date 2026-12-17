// caravan-rpc: the SDK on Node. One runtime, whose settings are the process
// environment (read once, at the first client or when serving begins), whose
// trace context follows the async calls of what it runs, and whose credentials
// are compared in constant time by node:crypto; and what only a Node process
// has: `run`, `serve`, and a mount for node:http.

import { AsyncLocalStorage } from "node:async_hooks";
import { createHash, timingSafeEqual } from "node:crypto";
import { mountNode, type NodeMount } from "./node/mount.ts";
import { createProcess, type Process } from "./node/process.ts";
import { createRuntime, type Runtime, runtimeInternals } from "./runtime.ts";
import type { Wagon } from "./wagon.ts";
import type { TraceContext } from "./wire.ts";

const contexts = new AsyncLocalStorage<TraceContext>();
// Equal-length digests: timingSafeEqual compares only buffers of one length.
const digest = (bytes: Uint8Array): Uint8Array => createHash("sha256").update(bytes).digest();

const runtime: Runtime = createRuntime({
  settings: () => process.env,
  trace: { current: () => contexts.getStore(), run: (context, fn) => contexts.run(context, fn) },
  equal: (a, b) => timingSafeEqual(digest(a), digest(b)),
  report: (error) => console.error("caravan-rpc: error while serving:", error),
});
const inner = runtimeInternals(runtime);
const node: Process = createProcess(inner);

/** Registers `provider` for `wagon`, replacing any earlier one; it is called from the next call on. */
export const provide: Runtime["provide"] = runtime.provide;
/** A frozen object with one function per method of `wagon`, each calling it where the settings and the process say. */
export const client: Runtime["client"] = runtime.client;
/**
 * Does what `CARAVAN_RPC_ROLE` says. With no role it runs `main` and gives what
 * `main` gives. With `serve:…` it serves and never runs `main`; with
 * `main+serve:…` it serves beside `main`: both end the process themselves, with
 * the exit status of the start-up contract, so the promise never resolves.
 */
export const run: Process["run"] = node.run;
/**
 * Serves `wagons`, or the role's when none are given, on the SDK's own
 * listener, until a stop signal has drained it. A refusal ends the process with
 * status 2.
 */
export const serve: Process["serve"] = node.serve;
/**
 * The routes of `wagons`, or of the role's when none are given, for a server the
 * application owns, of `node:http` or of `fetch`. Throws `StartupRefusal`.
 */
export function mount(wagons?: readonly Wagon<any, any>[]): NodeMount {
  return mountNode(inner, wagons);
}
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
export type { NodeRequest, NodeResponse } from "./node/http.ts";
export type { NodeMount as Mount } from "./node/mount.ts";
export type { MainControl, RunOptions, ServeOptions, ServingHandle } from "./node/process.ts";
export type { ClientOptions } from "./runtime.ts";
export type { Caller, Wagon } from "./wagon.ts";
export type { TraceContext } from "./wire.ts";
