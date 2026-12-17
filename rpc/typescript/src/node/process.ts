// A process under the start-up contract (wire/startup-v2.md §5, §9): `run`, which
// does what the role setting says, and `serve`, which serves in code. The stop
// signals, `main` beside the listener, the exit statuses and the refusal line
// are here; the listener itself is not.

import { isIPv6, parseBindAddress } from "../address.ts";
import { StartupRefusal } from "../errors.ts";
import { type OptionRule, type OptionRules, readOptions } from "../options.ts";
import type { ServeArguments } from "../resolve.ts";
import type { RuntimeInternals } from "../runtime.ts";
import { prepare, type ServingPlan, type ServingRequest } from "../serving.ts";
import type { Wagon } from "../wagon.ts";
import { type HostAbortSignal, MAX_TIMER_MS } from "../web.ts";
import { type Listener, openListener } from "./listener.ts";

/** What `main` receives. */
export interface MainControl {
  /** Aborts at the first stop signal, once the server beside `main` has begun its drain. With no role it never aborts. */
  readonly signal: HostAbortSignal;
  /**
   * Makes the process wait for `main` after a stop signal, so that it can
   * finish its own work. Call it before the stop or while handling it; without
   * it, the process ends as soon as the server has drained.
   */
  waitForMain(): void;
}

/** The SDK's listener as `beforeReady` receives it: bound, and not ready yet. */
export interface ServingHandle {
  /** `host:port`, with the port that is bound. */
  readonly address: string;
  readonly port: number;
  readonly draining: boolean;
  /** Begins the drain, as a stop signal does, but does not abort `main`. */
  drain(): void;
}

export interface RunOptions {
  /** Called once the address is bound, and waited for before any call is served. */
  readonly beforeReady?: ((handle: ServingHandle) => unknown) | undefined;
}

export interface ServeOptions extends RunOptions {
  /** The port to listen on, 0 for any free one. Wins over `PORT` and `CARAVAN_RPC_BIND_ADDR`. */
  readonly port?: number | undefined;
  /** The host name or IP address to listen on. */
  readonly host?: string | undefined;
  /** The largest request body served, in bytes. Wins over `CARAVAN_RPC_MAX_BODY_BYTES`. */
  readonly maxBodyBytes?: number | undefined;
}

export interface Process {
  run<T>(main: (control: MainControl) => T | Promise<T>, options?: RunOptions): Promise<T>;
  serve(wagons?: readonly Wagon<any, any>[], options?: ServeOptions): Promise<void>;
}

// ----- Options -----

/** A host as the start-up contract writes it: an IPv6 address in brackets. */
function bracketed(host: string): string {
  return isIPv6(host) ? `[${host}]` : host;
}

const BEFORE_READY: OptionRule = [(value) => typeof value === "function", "a function"];
const RUN_OPTIONS: OptionRules<RunOptions> = { beforeReady: BEFORE_READY };
const SERVE_OPTIONS: OptionRules<ServeOptions> = {
  beforeReady: BEFORE_READY,
  port: [(value) => Number.isInteger(value) && (value as number) >= 0 && (value as number) <= 65535, "a port, 0 to 65535"],
  host: [(value) => typeof value === "string" && parseBindAddress(`${bracketed(value)}:1`) !== null, "a host name or an IP address"],
  maxBodyBytes: [(value) => Number.isSafeInteger(value) && (value as number) > 0, "a positive integer"],
};

function listenArguments({ port, host, maxBodyBytes }: ServeOptions): Omit<ServeArguments, "interfaces"> {
  return {
    ...(port === undefined ? {} : { port }),
    ...(host === undefined ? {} : { host: bracketed(host) }),
    ...(maxBodyBytes === undefined ? {} : { maxBodyBytes }),
  };
}

// ----- The end of the process -----

/** Runs the serving checks. A refusal is one line on standard error and the process's end, before any socket opens. */
function prepareOrExit(runtime: RuntimeInternals, request: ServingRequest): ServingPlan {
  try {
    return prepare(runtime, request);
  } catch (caught) {
    if (!(caught instanceof StartupRefusal)) throw caught;
    process.stderr.write(`${caught.line}\n`);
    process.exit(2);
  }
}

const STOP_SIGNALS = ["SIGTERM", "SIGINT"] as const;

/**
 * Calls `first` at the first stop signal and ends the process at the second.
 * Only delivered signals count: a drain something else began is not one.
 * Returns what removes the handlers.
 */
function onStopSignals(first: () => void): () => void {
  let delivered = 0;
  const handler = (_name: string, number: number): void => {
    delivered += 1;
    if (delivered > 1) process.exit(128 + number);
    first();
  };
  for (const signal of STOP_SIGNALS) process.on(signal, handler);
  return () => {
    for (const signal of STOP_SIGNALS) process.off(signal, handler);
  };
}

/** Waits until what was written to standard output and error before now has left the process: `process.exit` would drop it. */
async function flushOutput(): Promise<void> {
  const flushed = [process.stdout, process.stderr].map(
    (stream) =>
      new Promise<void>((resolve) => {
        if (stream.writableLength === 0 || stream.destroyed) return resolve();
        // A reader that has gone is not waited for, and is no failure of a process that ends.
        stream.once("error", () => resolve()).once("close", resolve);
        stream.write("", () => resolve());
      }),
  );
  await Promise.all(flushed);
}

/** Whether `error` is `reason`, or was caused by it, at any remove. */
function isFrom(error: unknown, reason: unknown): boolean {
  const seen = new Set<unknown>();
  for (let each = error; !seen.has(each); each = each.cause) {
    if (each === reason) return true;
    if (!Error.isError(each)) return false;
    seen.add(each);
  }
  return false;
}

// ----- Standalone serving -----

type Main = (control: MainControl) => unknown;

/** Serves `plan`, beside `main` when there is one, until the drain is over. Gives the exit status, with `last` done before the stop signals are let go. */
async function serveStandalone(runtime: RuntimeInternals, plan: ServingPlan, { beforeReady, main, last }: { beforeReady: RunOptions["beforeReady"]; main?: Main | undefined; last?: () => Promise<void> }): Promise<number> {
  const interruption = new AbortController();
  const stopped = Promise.withResolvers<void>();
  let listener: Listener | undefined;
  const removeHandlers = onStopSignals(() => {
    listener?.drain();
    stopped.resolve();
    interruption.abort();
  });
  try {
    listener = await openListener(plan, (error) => runtime.report(error));
    // A signal may have come while the address was being bound.
    if (interruption.signal.aborted) listener.drain();
    let status = 0;
    if ((await becomeReady(listener, beforeReady)) && main !== undefined) status = await runMain(main, listener, interruption.signal, stopped.promise);
    await listener.closed;
    await last?.();
    return status;
  } finally {
    removeHandlers();
  }
}

/** Calls the hook, then serves. False when the drain began first: the hook is then not waited for, and how it ends is nobody's. */
async function becomeReady(listener: Listener, beforeReady: RunOptions["beforeReady"]): Promise<boolean> {
  if (listener.draining) return false;
  const handle: ServingHandle = Object.freeze({
    address: listener.address,
    port: listener.port,
    get draining() {
      return listener.draining;
    },
    drain: () => listener.drain(),
  });
  try {
    await Promise.race([(async () => beforeReady?.(handle))(), listener.stopping]);
  } catch (caught) {
    if (listener.draining) return false;
    listener.drain();
    await listener.closed;
    throw caught;
  }
  listener.serve();
  return !listener.draining;
}

/** Runs `main` beside `listener`, then drains. Gives the exit status. */
async function runMain(main: Main, listener: Listener, signal: AbortSignal, stopped: Promise<void>): Promise<number> {
  let waits = false;
  let failed = false;
  const control: MainControl = Object.freeze({
    signal: signal as HostAbortSignal,
    waitForMain() {
      waits = true;
    },
  });
  const ended = (async () => main(control))().then(
    () => {},
    (error: unknown) => {
      if (signal.aborted && isFrom(error, signal.reason)) return;
      console.error("caravan-rpc: main failed:", error);
      // After a stop, only a `main` that is waited for decides the status.
      failed = !signal.aborted || waits;
    },
  );
  // Once the listener is closed nothing else may keep the process: a `main` that
  // is waited for is, by a timer, whatever it waits on itself.
  const alive = setInterval(() => {}, MAX_TIMER_MS);
  await Promise.race([ended, stopped]);
  listener.drain();
  await listener.closed;
  // Code the abort woke has had a turn by now, and may have asked to be waited for.
  await new Promise((resolve) => setImmediate(resolve));
  if (waits) await ended;
  clearInterval(alive);
  return failed ? 1 : 0;
}

/** `run` and `serve` over one runtime. */
export function createProcess(runtime: RuntimeInternals): Process {
  return {
    async run<T>(main: (control: MainControl) => T | Promise<T>, options?: RunOptions): Promise<T> {
      if (typeof main !== "function") throw new TypeError("caravan-rpc: run() takes main, a function");
      const { beforeReady } = readOptions<RunOptions>("run", options, RUN_OPTIONS);
      const plan = prepareOrExit(runtime, { by: "role" });
      const { role, served } = plan.snapshot;
      if (served.length === 0) return main(Object.freeze({ signal: new AbortController().signal as HostAbortSignal, waitForMain() {} }));
      // The output is flushed with the handlers still in place: a signal meanwhile is counted as any other.
      process.exit(await serveStandalone(runtime, plan, { beforeReady, main: role.kind === "main+serve" ? main : undefined, last: flushOutput }));
    },
    async serve(wagons, options) {
      const given = readOptions<ServeOptions>("serve", options, SERVE_OPTIONS);
      const plan = prepareOrExit(runtime, { by: "serve", wagons, listen: listenArguments(given) });
      await serveStandalone(runtime, plan, { beforeReady: given.beforeReady });
    },
  };
}
