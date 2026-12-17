// What serving is wherever it happens: the serving checks, the wagons and the
// tokens the settings select, the dispatcher over them, and routes mounted in
// a server the application owns (wire/startup-v2.md §4, §5, §7, §10). It opens
// nothing and names no platform.
//
// The checks of a wagon's code against its description are not made here: a
// generated module makes them as it loads.

import { type Dispatch, fetchHandler } from "./dispatch.ts";
import { StartupRefusal } from "./errors.ts";
import { knownWagon } from "./registry.ts";
import { resolve, type ServeArguments, SHARED_SECRET, type Snapshot } from "./resolve.ts";
import type { RuntimeInternals } from "./runtime.ts";
import { pinnedWagons, type Wagon } from "./wagon.ts";
import { type HostRequest, type HostResponse, web, type WebRequest } from "./web.ts";
import { ROUTES_PREFIX } from "./wire.ts";

/** How serving was asked for: by the role alone, in code, or as a mount. With no wagons, the last two serve the role's. */
export type ServingRequest =
  | { readonly by: "role" }
  | { readonly by: "serve"; readonly wagons: unknown; readonly listen: Omit<ServeArguments, "interfaces"> }
  | { readonly by: "mount"; readonly wagons: unknown };

/** What the checks allowed. */
export interface ServingPlan {
  readonly snapshot: Snapshot;
  /** The dispatcher of the served interfaces; it answers `503` while `ready()` is false. */
  dispatcher(ready: () => boolean): Dispatch;
  /** Makes the served interfaces local to this process until the returned function is called. */
  own(): () => void;
}

// The names of the wagons given in code. A wagon of the same name in another
// module is refused by the checks, so the name is enough from here on.
function namesOf(wagons: unknown, by: string): readonly string[] {
  if (wagons === undefined) return [];
  if (!Array.isArray(wagons)) throw new TypeError(`caravan-rpc: ${by}() takes an array of wagons`);
  return Array.from(wagons as readonly unknown[], (wagon) => {
    const known = knownWagon(wagon);
    if (known === undefined) throw new TypeError(`caravan-rpc: ${by}() takes the wagons generated modules export`);
    if (known.internals.caller) {
      throw new TypeError(`caravan-rpc: ${known.codec.name} comes from a caller's module, which can only call; generate it without --caller to serve it`);
    }
    return known.codec.name;
  });
}

function explicitOf(request: ServingRequest) {
  if (request.by === "role") return {};
  const interfaces = namesOf(request.wagons, request.by);
  return { explicit: request.by === "serve" ? { serve: { ...request.listen, interfaces } } : { mount: { interfaces } } };
}

/** Runs the serving checks. Throws `StartupRefusal`, and `TypeError` for a value that is no wagon to serve. */
export function prepare(runtime: RuntimeInternals, request: ServingRequest): ServingPlan {
  const explicit = explicitOf(request);
  const settings = runtime.settings();
  const resolution = resolve({ settings, runtime: "process", phase: "serve", registrations: runtime.registrations(), ...explicit });
  if (!resolution.ok) throw new StartupRefusal(resolution.refusal);
  const { snapshot } = resolution;
  return {
    snapshot,
    own: () => runtime.own(snapshot.served),
    dispatcher(ready) {
      const { auth, maxBodyBytes } = snapshot;
      if (auth === null || maxBodyBytes === null || auth.mode === "provider") throw new Error("caravan-rpc: nothing is served over HTTP");
      const wagons = new Map(pinnedWagons().map((wagon) => [knownWagon(wagon)!.codec.name, wagon as Wagon<any, any>]));
      // The shared secret is the server's fallback only where a served
      // interface selects it; otherwise the server does not read it.
      const shared = [...auth.served.values()].includes(SHARED_SECRET) ? settings[SHARED_SECRET] : undefined;
      return runtime.dispatcher({
        interfaces: snapshot.served.map((name) => {
          const setting = auth.served.get(name);
          const token = setting === undefined || setting === SHARED_SECRET ? undefined : settings[setting];
          return { wagon: wagons.get(name)!, ...(token === undefined ? {} : { token }) };
        }),
        auth: auth.mode,
        ...(shared === undefined ? {} : { sharedToken: shared }),
        // The setting may be above every length that can be counted: it then limits nothing.
        maxBodyBytes: Math.min(maxBodyBytes.value, Number.MAX_SAFE_INTEGER),
        ready,
      });
    },
  };
}

// ----- Mounts -----

/** The wire's routes in a server the application owns. */
export interface Mount {
  /**
   * Answers a request under `/_caravan/`. For any other path it gives
   * `undefined` and has touched nothing: `caravan.fetch(request) ?? app(request)`.
   */
  fetch(request: HostRequest): Promise<HostResponse> | undefined;
  /** Whether calls are served; false while draining. */
  readonly ready: boolean;
  readonly draining: boolean;
  /** Health and new calls answer `503` from now on; `drain(false)` takes that back. */
  drain(draining?: boolean): void;
  /** Ends the mount: the routes answer as draining for good, and the interfaces are no longer this process's own. */
  close(): void;
}

/** Mounted routes, before they are given an HTTP form. */
export interface Routes {
  readonly dispatch: Dispatch;
  readonly draining: boolean;
  drain(draining?: boolean): void;
  close(): void;
}

/** Whether `path` is the wire's, and not the application's. */
export function isRoute(path: string): boolean {
  return path.startsWith(ROUTES_PREFIX);
}

/** Runs the serving checks for `wagons`, and owns their interfaces until `close`. */
export function openRoutes(runtime: RuntimeInternals, wagons: unknown): Routes {
  const plan = prepare(runtime, { by: "mount", wagons });
  // Two inputs, so that taking back the host's request never reopens a closed mount.
  let requested = false;
  let closed = false;
  const draining = (): boolean => requested || closed;
  const dispatch = plan.dispatcher(() => !draining());
  const release = plan.own();
  return {
    dispatch,
    get draining() {
      return draining();
    },
    drain(on = true) {
      if (typeof on !== "boolean") throw new TypeError("caravan-rpc: drain() takes true or false");
      requested = on;
    },
    close() {
      closed = true;
      release();
    },
  };
}

/** `routes` as a `Mount`, with the members of `more` beside it. */
export function mountOf<More extends object>(routes: Routes, more: More): Mount & More {
  const handle = fetchHandler(routes.dispatch);
  const mount: Mount = {
    fetch(request) {
      const asked = request as WebRequest;
      return isRoute(new web.URL(asked.url).pathname) ? (handle(asked) as Promise<unknown> as Promise<HostResponse>) : undefined;
    },
    get ready() {
      return !routes.draining;
    },
    get draining() {
      return routes.draining;
    },
    drain: routes.drain,
    close: routes.close,
  };
  return Object.freeze(Object.defineProperties({ ...more } as Mount & More, Object.getOwnPropertyDescriptors(mount)));
}
