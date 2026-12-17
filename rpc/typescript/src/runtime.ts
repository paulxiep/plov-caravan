// A runtime: the settings read once, the providers, the active serving set,
// and how each client reaches its callee (wire/startup-v2.md §4.1, §4.2, §5,
// §8). The host brings what differs between platforms: where the settings
// come from, where the trace context lives, how a credential is compared and
// where an undeclared provider error is reported.
//
// A client decides its callee when it is built, so that a refusal is thrown
// at once, and picks it again at a call when the serving set has changed since:
// a method saved earlier follows what the process serves now. The checks are
// made against the wagons known when the client is built; one loaded later is
// checked by the next client, and when serving begins.

import { parseBaseAddress } from "./address.ts";
import { callOverWire } from "./call.ts";
import { CodecFault, type MethodCodec } from "./codec.ts";
import { createDispatcher, type Dispatch, type DispatcherOptions } from "./dispatch.ts";
import { RpcContractError, StartupRefusal } from "./errors.ts";
import { type OptionRules, readOptions } from "./options.ts";
import { type KnownWagon, knownWagon, Registry } from "./registry.ts";
import { type Callee, type ClientArguments, type Registration, resolve, settingSuffix } from "./resolve.ts";
import { type Mount, mountOf, openRoutes } from "./serving.ts";
import type { Caller, Wagon } from "./wagon.ts";
import { NO_TRACE, type TraceContext, type TraceStore } from "./wire.ts";

/** What a runtime takes from its platform. */
export interface Host {
  /** The process settings. Called once, when the first client is built or serving begins. */
  settings(): Readonly<Record<string, string | undefined>>;
  readonly trace: TraceStore;
  /** Compares two credentials in constant time. */
  equal(a: Uint8Array, b: Uint8Array): boolean;
  /** Receives what a provider threw that a caller receives only as an undeclared error, and any fault of the SDK itself. */
  report(error: unknown): void;
}

/** Arguments in code that win over the settings, for one client only (wire/startup-v2.md §4.2). */
export interface ClientOptions {
  /** The callee's base address: wins over every setting, and over this process serving the interface. */
  readonly url?: string | undefined;
  /** The bearer credential to send; an empty one sends no `Authorization`. */
  readonly token?: string | undefined;
  /** The deadline of each call, in milliseconds; 30000 unless a setting says otherwise. */
  readonly timeoutMs?: number | undefined;
}

export interface Runtime {
  /** Registers `provider` for `wagon`, replacing any earlier one; it is called from the next call on. */
  provide<T, P>(wagon: Wagon<T, P>, provider: NoInfer<P>): void;
  /**
   * The routes of `wagons`, or of the role's when none are given, for a server the
   * application owns. Throws `StartupRefusal`.
   */
  mount(wagons?: readonly Wagon<any, any>[]): Mount;
  /** A frozen object with one function per method of `wagon`, each calling it where the settings and the process say. */
  client<T>(wagon: Caller<T>, options?: ClientOptions): T;
  /** The trace context bound where this runs: empty strings when none is. */
  currentTraceContext(): TraceContext;
  /** Runs `fn` with `context` bound, for it and for every call it makes. */
  withTraceContext<R>(context: TraceContext, fn: () => R): R;
}

/** What the serving side of a runtime uses; not part of the package's API. */
export interface RuntimeInternals {
  /** The process settings, read at the first use of any part of the runtime. */
  settings(): Readonly<Record<string, string | undefined>>;
  /** Every known wagon, and whether it has a provider now. */
  registrations(): Registration[];
  /** Counts `interfaces` as served until the returned function is called; owners are counted. */
  own(interfaces: readonly string[]): () => void;
  /** A dispatcher whose calls reach the provider registered when each is made. */
  dispatcher(options: Omit<DispatcherOptions, "provider" | "equal" | "trace" | "report">): Dispatch;
  /** Gives the host an error no caller receives. */
  report(error: unknown): void;
}

const internals = new WeakMap<Runtime, RuntimeInternals>();

/** The serving side of `runtime`. */
export function runtimeInternals(runtime: Runtime): RuntimeInternals {
  const found = internals.get(runtime);
  if (found === undefined) throw new TypeError("caravan-rpc: not a runtime");
  return found;
}

const CLIENT_OPTIONS: OptionRules<ClientOptions> = {
  url: [(value) => typeof value === "string" && parseBaseAddress(value) !== null, "a base address: http or https, a host, an optional port and an optional trailing /"],
  token: [(value) => typeof value === "string", "a string"],
  timeoutMs: [(value) => typeof value === "number" && Number.isFinite(value) && value > 0, "a positive number"],
};

function checkTrace(context: unknown): TraceContext {
  const c = context as Partial<TraceContext> | null | undefined;
  if (typeof c?.traceparent !== "string" || typeof c.tracestate !== "string") {
    throw new TypeError("caravan-rpc: a trace context is { traceparent, tracestate }, both strings");
  }
  return Object.freeze({ traceparent: c.traceparent, tracestate: c.tracestate });
}

/** A runtime for `host`. */
export function createRuntime(host: Host): Runtime {
  const registry = new Registry();
  let settings: Readonly<Record<string, string | undefined>> | undefined;
  const readSettings = (): Readonly<Record<string, string | undefined>> =>
    (settings ??= Object.freeze(Object.assign(Object.create(null) as Record<string, string | undefined>, host.settings())));

  // The active serving set: owners by interface. Absent until serving begins.
  const owners = new Map<string, number>();
  let servingBegan = false;
  let servingChanges = 0;
  const serving = (): readonly string[] | undefined => (servingBegan ? [...owners.keys()].sort() : undefined);

  const currentTraceContext = (): TraceContext => host.trace.current() ?? NO_TRACE;

  interface Decision {
    /** How often the serving set had changed when it was made. */
    readonly servingChanges: number;
    readonly callee: Callee;
    readonly token: string | undefined;
  }

  // The decision of one client, made again when the serving set changed.
  function decider(wagon: KnownWagon, args: ClientArguments): () => Decision {
    const name = wagon.codec.name;
    const registrations = registry.registrations();
    let decision: Decision | undefined;
    return () => {
      if (decision?.servingChanges === servingChanges) return decision;
      const current = readSettings();
      const servingNow = serving();
      const resolution = resolve({
        settings: current,
        runtime: "process",
        phase: "client",
        registrations,
        explicit: { clients: { [name]: args } },
        ...(servingNow === undefined ? {} : { serving: servingNow }),
      });
      if (!resolution.ok) throw new StartupRefusal(resolution.refusal);
      const callee = resolution.snapshot.clients.get(name)!;
      let token: string | undefined;
      if (callee.mode === "http" && callee.token !== null) token = callee.token.kind === "explicit" ? args.token : current[callee.token.name];
      decision = { servingChanges, callee, token };
      return decision;
    };
  }

  async function call(wagon: KnownWagon, method: MethodCodec, decide: () => Decision, args: unknown): Promise<unknown> {
    const { callee, token } = decide();
    const what = `${wagon.codec.name}.${method.name}`;
    const contract = <R>(encode: () => R): R => {
      try {
        return encode();
      } catch (caught) {
        if (caught instanceof CodecFault) throw new RpcContractError(0, "bad-argument", `${what}: ${caught.message}`);
        throw caught;
      }
    };
    if (callee.mode === "function") {
      throw new RpcContractError(0, "function-unsupported", `${what}: ${wagon.codec.name} is reached at a function address, whose requests the platform must sign; this SDK cannot sign them`);
    }
    if (callee.mode === "http") {
      const body = contract(() => method.encodeRequest(args));
      return callOverWire({ wagon, method, url: callee.url, body, token, timeoutMs: callee.timeoutMs, trace: currentTraceContext() });
    }
    const local = contract(() => method.localArguments(args));
    const provider = registry.provider(wagon.value) as Readonly<Record<string, unknown>> | undefined;
    if (provider === undefined) {
      throw new RpcContractError(
        0,
        "no-provider",
        `${what}: ${wagon.codec.name} has no provider in this process; provide one, or set CARAVAN_RPC_PEER_${settingSuffix(wagon.codec.name)} to call it over the wire`,
      );
    }
    const fn = provider[method.name];
    if (typeof fn !== "function") throw new TypeError(`caravan-rpc: the provider of ${wagon.codec.name} has no method ${method.name}`);
    const result: unknown = await (fn as (this: unknown, a: unknown) => unknown).call(provider, local);
    return method.returns ? result : undefined;
  }

  const runtime: Runtime = {
    provide(wagon, provider) {
      registry.provide(wagon, provider);
    },
    client<T>(wagon: Caller<T>, options?: ClientOptions): T {
      const known = knownWagon(wagon);
      if (known === undefined) throw new TypeError("caravan-rpc: client() takes the wagon or caller a generated module exports");
      const decide = decider(known, readOptions<ClientOptions>("client", options, CLIENT_OPTIONS) as ClientArguments);
      decide();
      const methods: Record<string, (args?: unknown) => Promise<unknown>> = {};
      for (const method of known.codec.methods.values()) {
        Object.defineProperty(methods, method.name, { value: (args?: unknown) => call(known, method, decide, args), enumerable: true });
      }
      return Object.freeze(methods) as T;
    },
    mount: (wagons) => mountOf(openRoutes(inner, wagons), {}),
    currentTraceContext,
    withTraceContext(context, fn) {
      return host.trace.run(checkTrace(context), fn);
    },
  };

  const inner: RuntimeInternals = {
    settings: readSettings,
    registrations: () => registry.registrations(),
    own(interfaces) {
      servingBegan = true;
      servingChanges += 1;
      for (const name of interfaces) owners.set(name, (owners.get(name) ?? 0) + 1);
      let released = false;
      return () => {
        if (released) return;
        released = true;
        servingChanges += 1;
        for (const name of interfaces) {
          const left = owners.get(name)! - 1;
          if (left === 0) owners.delete(name);
          else owners.set(name, left);
        }
      };
    },
    dispatcher(options) {
      return createDispatcher({
        ...options,
        provider: (wagon) => registry.provider(wagon),
        equal: (a, b) => host.equal(a, b),
        trace: host.trace,
        report: (error) => host.report(error),
      });
    },
    report: (error) => host.report(error),
  };
  internals.set(runtime, inner);
  return runtime;
}
