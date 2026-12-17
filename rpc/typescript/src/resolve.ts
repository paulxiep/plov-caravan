// The pure resolver of wire/startup-v2.md: one set of inputs gives a snapshot or
// a refusal. It reads no environment, opens nothing and keeps nothing; the
// runtime gathers the inputs and acts on the result.
//
// The checks run in the contract's order and the first that fails refuses,
// naming every setting or interface that fails it, sorted and without repeats.
// Names are all a snapshot or a refusal holds: never the value of a setting
// or of a token.

import { parseBaseAddress, parseBindAddress, parsePort } from "./address.ts";
import { type PeerEntry, parsePeers } from "./peers.ts";

export const REFUSAL_CODES = [
  "role-invalid",
  "setting-collision",
  "peers-invalid",
  "indirection-unset",
  "auth-invalid",
  "auth-provider-on-http",
  "bind-invalid",
  "bind-missing",
  "bind-conflict",
  "body-limit-invalid",
  "no-provider",
  "token-missing",
  "token-invalid",
  "type-unsupported",
  "description-invalid",
  "description-mismatch",
] as const;

export type RefusalCode = (typeof REFUSAL_CODES)[number];

export interface Refusal {
  readonly code: RefusalCode;
  readonly names: readonly string[];
}

/** The one line a process writes before it exits (wire/startup-v2.md section 9.3). */
export function refusalLine(refusal: Refusal): string {
  return `caravan-rpc: refused: ${refusal.code}: ${refusal.names.join(",")}`;
}

// --- Inputs

export interface Registration {
  readonly interface: string;
  readonly provided: boolean;
  readonly version?: string | null;
}

export interface ClientArguments {
  readonly url?: string;
  readonly token?: string;
  readonly timeoutMs?: number;
}

export interface ServeArguments {
  readonly interfaces?: readonly string[];
  readonly port?: number;
  readonly host?: string;
  readonly maxBodyBytes?: number;
}

export interface ResolveInput {
  readonly settings: Readonly<Record<string, string | undefined>>;
  readonly runtime: "process" | "function";
  readonly phase: "client" | "serve";
  readonly registrations: readonly Registration[];
  readonly explicit?: {
    readonly clients?: Readonly<Record<string, ClientArguments>>;
    readonly serve?: ServeArguments;
    readonly mount?: { readonly interfaces?: readonly string[] };
  };
  /** Phase `client` only: what the process serves now; absent before serving has begun. */
  readonly serving?: readonly string[];
}

// --- Outputs

/** Where a credential comes from; `explicit` is the argument, never a setting that happens to have that name. */
export type TokenSource = { readonly kind: "explicit" } | { readonly kind: "setting"; readonly name: string };

export type Callee =
  | { readonly mode: "local"; readonly reason: "self" | "inproc" | "unset" }
  | {
      readonly mode: "http";
      readonly url: string;
      readonly urlFrom: string;
      readonly token: TokenSource | null;
      readonly timeoutMs: number;
    }
  | { readonly mode: "function"; readonly url: string; readonly urlFrom: string; readonly timeoutMs: number };

export interface Snapshot {
  readonly role: { readonly kind: "none" | "serve" | "main+serve"; readonly interfaces: readonly string[] };
  /** The interfaces served, sorted. */
  readonly served: readonly string[];
  /** Where a standalone listener binds; an IPv6 `host` keeps its brackets. `null` when nothing is bound. */
  readonly bind: {
    readonly host: string;
    readonly port: number;
    readonly from: "PORT" | "CARAVAN_RPC_BIND_ADDR" | "default" | "explicit";
  } | null;
  /** `served` maps each served interface to the setting its token comes from; it is empty unless the mode is `bearer`. */
  readonly auth: {
    readonly mode: "bearer" | "none" | "provider";
    readonly from: "CARAVAN_RPC_AUTH" | "default";
    readonly served: ReadonlyMap<string, string>;
  } | null;
  readonly maxBodyBytes: { readonly value: number; readonly from: "CARAVAN_RPC_MAX_BODY_BYTES" | "default" | "explicit" } | null;
  /** How this process's plain `client(I)` reaches each known wagon. */
  readonly callees: ReadonlyMap<string, Callee>;
  /** How each explicit client reaches its callee. */
  readonly clients: ReadonlyMap<string, Callee>;
}

export type Resolution = { readonly ok: true; readonly snapshot: Snapshot } | { readonly ok: false; readonly refusal: Refusal };

// --- Settings

const ROLE = "CARAVAN_RPC_ROLE";
const PEERS = "CARAVAN_RPC_PEERS";
const PEER_PREFIX = "CARAVAN_RPC_PEER_";
const TOKEN_PREFIX = "CARAVAN_RPC_TOKEN_";
export const SHARED_SECRET = "CARAVAN_RPC_SHARED_SECRET";
const AUTH = "CARAVAN_RPC_AUTH";
const PORT = "PORT";
const BIND_ADDR = "CARAVAN_RPC_BIND_ADDR";
const MAX_BODY_BYTES = "CARAVAN_RPC_MAX_BODY_BYTES";

const DEFAULT_HOST = "0.0.0.0";
const DEFAULT_PORT = 8080;
const DEFAULT_MAX_BODY_BYTES = 4 * 1024 * 1024;
const DEFAULT_TIMEOUT_MS = 30000;

const AUTH_MODES = ["bearer", "none", "provider"] as const;
type AuthMode = (typeof AUTH_MODES)[number];

/** How a refusal names the explicit `token` argument. */
const TOKEN_ARGUMENT = "token";

const INTERFACE_NAME = /^[A-Z][A-Za-z0-9]*$/;
const POSITIVE_INTEGER = /^[1-9][0-9]*$/;
// Caravan's credential grammar (section 7.4): the bytes 0x21 to 0x7E.
const CREDENTIAL = /^[\x21-\x7e]+$/;

/** A setting's value; an empty one is the same as an unset one. Only the settings' own names count. */
function read(settings: ResolveInput["settings"], name: string): string | undefined {
  const value = Object.hasOwn(settings, name) ? settings[name] : undefined;
  return typeof value === "string" && value !== "" ? value : undefined;
}

// --- Names

const UPPER = /^[A-Z]$/;
const LOWER_OR_DIGIT = /^[a-z0-9]$/;
const LOWER = /^[a-z]$/;

/** Acronym-aware ASCII upper snake case: `LLMExtraction` is `LLM_EXTRACTION`. */
export function settingSuffix(name: string): string {
  let out = "";
  for (let i = 0; i < name.length; i += 1) {
    const char = name.charAt(i);
    const before = name.charAt(i - 1);
    const after = name.charAt(i + 1);
    const breaks = UPPER.test(char) && i > 0 && (LOWER_OR_DIGIT.test(before) || (UPPER.test(before) && LOWER.test(after)));
    out += (breaks ? "_" : "") + (LOWER.test(char) ? char.toUpperCase() : char);
  }
  return out;
}

// --- The role

type Role = Snapshot["role"];

// A prefix and the role it makes; `peer-` is an alias of `serve:` that takes exactly one name.
const ROLE_PREFIXES: readonly (readonly [string, Role["kind"]])[] = [
  ["main+serve:", "main+serve"],
  ["serve:", "serve"],
  ["peer-", "serve"],
];

function parseRole(raw: string | undefined): Role | null {
  if (raw === undefined) return { kind: "none", interfaces: [] };
  for (const [prefix, kind] of ROLE_PREFIXES) {
    if (!raw.startsWith(prefix)) continue;
    const names = raw.slice(prefix.length).split(",");
    const ok = names.every((name) => INTERFACE_NAME.test(name)) && new Set(names).size === names.length;
    return ok && (prefix !== "peer-" || names.length === 1) ? { kind, interfaces: names } : null;
  }
  return null;
}

// --- Refusals

class Refused extends Error {
  readonly refusal: Refusal;

  constructor(code: RefusalCode, names: readonly string[]) {
    super(code);
    this.refusal = { code, names: [...new Set(names)].sort() };
  }
}

// --- Callees

interface Known {
  readonly name: string;
  readonly suffix: string;
  readonly provided: boolean;
}

/** What the callee lookups share. */
interface Lookup {
  readonly settings: ResolveInput["settings"];
  readonly table: ReadonlyMap<string, PeerEntry>;
  /** The interfaces this process calls in process because it serves them. */
  readonly self: ReadonlySet<string>;
  /** The valid `CARAVAN_RPC_PEER_<S>` addresses by interface. */
  readonly direct: ReadonlyMap<string, string>;
}

/** The caller's token order, below an explicit argument (section 7.2). */
function callerToken(lookup: Lookup, wagon: Known): TokenSource | null {
  const candidates = [TOKEN_PREFIX + wagon.suffix, lookup.table.get(wagon.name)?.tokenSetting, SHARED_SECRET];
  const found = candidates.find((setting) => setting !== undefined && read(lookup.settings, setting) !== undefined);
  return found === undefined ? null : { kind: "setting", name: found };
}

function timeoutOf(entry: PeerEntry | undefined): number {
  return entry?.timeoutMs ?? DEFAULT_TIMEOUT_MS;
}

// The address a table entry gives and the setting it comes from. Checks 3 and 4 have refused
// an address setting that is unset or invalid, for every interface this process does not serve.
function entryAddress(settings: ResolveInput["settings"], entry: PeerEntry): { readonly url: string; readonly from: string } {
  const url = entry.url ?? read(settings, entry.urlSetting ?? "");
  if (url === undefined) throw new Error("a table entry without an address passed the checks");
  return { url, from: entry.url === undefined ? (entry.urlSetting ?? PEERS) : PEERS };
}

// The callee of a plain `client(I)`: the lookup order of section 8.
function calleeOf(lookup: Lookup, wagon: Known): Callee {
  const entry = lookup.table.get(wagon.name);
  const timeoutMs = timeoutOf(entry);
  const direct = lookup.direct.get(wagon.name);
  if (lookup.self.has(wagon.name)) return { mode: "local", reason: "self" };
  if (direct !== undefined) {
    return { mode: "http", url: direct, urlFrom: PEER_PREFIX + wagon.suffix, token: callerToken(lookup, wagon), timeoutMs };
  }
  if (entry === undefined) return { mode: "local", reason: "unset" };
  if (entry.mode === "inproc") return { mode: "local", reason: "inproc" };
  const { url, from } = entryAddress(lookup.settings, entry);
  if (entry.mode === "function") return { mode: "function", url, urlFrom: from, timeoutMs };
  return { mode: "http", url, urlFrom: from, token: callerToken(lookup, wagon), timeoutMs };
}

// An explicit client wins over the settings for its own object only.
function explicitCallee(lookup: Lookup, wagon: Known, base: Callee, args: ClientArguments): Callee {
  const token: TokenSource | undefined = args.token === undefined ? undefined : { kind: "explicit" };
  if (args.url !== undefined) {
    // An explicit address wins over every setting, self-dispatch included.
    return {
      mode: "http",
      url: args.url,
      urlFrom: "explicit",
      token: token ?? callerToken(lookup, wagon),
      timeoutMs: args.timeoutMs ?? timeoutOf(lookup.table.get(wagon.name)),
    };
  }
  if (base.mode === "local") return base;
  const timeoutMs = args.timeoutMs ?? base.timeoutMs;
  if (base.mode === "function") return { ...base, timeoutMs };
  return { ...base, token: token ?? base.token, timeoutMs };
}

// --- Check 13

/** The selected, non-empty bearer credentials outside the grammar, by the name a refusal gives them. */
function malformedCredentials(settings: ResolveInput["settings"], explicit: ResolveInput["explicit"], clients: ReadonlyMap<string, Callee>, served: ReadonlyMap<string, string>): string[] {
  const bad: string[] = [];
  const check = (value: string | undefined, name: string): void => {
    if (value !== undefined && value !== "" && !CREDENTIAL.test(value)) bad.push(name);
  };
  for (const [name, callee] of clients) {
    if (callee.mode !== "http" || callee.token === null) continue;
    if (callee.token.kind === "explicit") check(explicit?.clients?.[name]?.token, TOKEN_ARGUMENT);
    else check(read(settings, callee.token.name), callee.token.name);
  }
  for (const setting of served.values()) check(read(settings, setting), setting);
  return bad;
}

// --- Serving

type Served = NonNullable<Snapshot["bind"]>;

function bindOf(settings: ResolveInput["settings"], role: Role, serve: ServeArguments | undefined, explicitServe: boolean): Served {
  const port = read(settings, PORT);
  const address = read(settings, BIND_ADDR);
  const parsedPort = port === undefined ? null : parsePort(port);
  const parsedAddress = address === undefined ? null : parseBindAddress(address);
  // Every listen setting that is set must parse, even one a higher input overrides.
  const invalid = [...(port !== undefined && parsedPort === null ? [PORT] : []), ...(address !== undefined && parsedAddress === null ? [BIND_ADDR] : [])];
  if (invalid.length > 0) throw new Refused("bind-invalid", invalid);
  if (!explicitServe && role.kind === "main+serve") {
    if (parsedAddress === null) throw new Refused("bind-missing", [BIND_ADDR]);
    if (parsedPort !== null && parsedAddress.port === parsedPort) throw new Refused("bind-conflict", [BIND_ADDR, PORT]);
    return { ...parsedAddress, from: BIND_ADDR };
  }
  if (serve?.port !== undefined) return { host: serve.host || DEFAULT_HOST, port: serve.port, from: "explicit" };
  // An explicit host alone keeps the host; the port follows the order.
  const host = serve?.host || undefined;
  if (parsedPort !== null) return { host: host ?? DEFAULT_HOST, port: parsedPort, from: PORT };
  if (parsedAddress !== null) return { host: host ?? parsedAddress.host, port: parsedAddress.port, from: BIND_ADDR };
  return { host: host ?? DEFAULT_HOST, port: DEFAULT_PORT, from: "default" };
}

function bodyLimitOf(settings: ResolveInput["settings"], serve: ServeArguments | undefined): NonNullable<Snapshot["maxBodyBytes"]> {
  const raw = read(settings, MAX_BODY_BYTES);
  if (raw !== undefined && !POSITIVE_INTEGER.test(raw)) throw new Refused("body-limit-invalid", [MAX_BODY_BYTES]);
  if (serve?.maxBodyBytes !== undefined) return { value: serve.maxBodyBytes, from: "explicit" };
  return raw === undefined ? { value: DEFAULT_MAX_BODY_BYTES, from: "default" } : { value: Number(raw), from: MAX_BODY_BYTES };
}

function authModeOf(settings: ResolveInput["settings"], runtime: ResolveInput["runtime"]): { mode: AuthMode; from: "CARAVAN_RPC_AUTH" | "default" } {
  const raw = read(settings, AUTH);
  const mode = AUTH_MODES.find((candidate) => candidate === raw);
  if (raw !== undefined && mode === undefined) throw new Refused("auth-invalid", [AUTH]);
  const chosen = mode ?? (runtime === "function" ? "provider" : "bearer");
  if (chosen === "provider" && runtime !== "function") throw new Refused("auth-provider-on-http", [AUTH]);
  return { mode: chosen, from: mode === undefined ? "default" : AUTH };
}

// --- Resolution

export function resolve(input: ResolveInput): Resolution {
  try {
    return { ok: true, snapshot: resolveOrRefuse(input) };
  } catch (caught) {
    if (caught instanceof Refused) return { ok: false, refusal: caught.refusal };
    throw caught;
  }
}

function resolveOrRefuse(input: ResolveInput): Snapshot {
  const { settings, runtime, phase, explicit } = input;
  if (explicit?.serve !== undefined && explicit.mount !== undefined) throw new TypeError("explicit.serve and explicit.mount are exclusive");
  if (input.serving !== undefined && phase !== "client") throw new TypeError("serving is an input of phase client only");

  // 2 reads the wagons first: two registrations of one name are two wagons.
  const known = new Map<string, Known>();
  const repeated: string[] = [];
  for (const registration of input.registrations) {
    if (known.has(registration.interface)) repeated.push(registration.interface);
    else known.set(registration.interface, { name: registration.interface, suffix: settingSuffix(registration.interface), provided: registration.provided });
  }

  // 1. role-invalid
  const role = parseRole(read(settings, ROLE));
  if (role === null) throw new Refused("role-invalid", [ROLE]);

  // What this process serves, and so calls in process. Serving asked for in code, or by a function adapter,
  // with no interfaces takes the role's; none at all is a role refusal.
  const serveRequest = phase === "serve" ? (explicit?.serve ?? explicit?.mount) : undefined;
  const mounted = phase === "serve" && explicit?.mount !== undefined;
  const named = serveRequest?.interfaces ?? [];
  const served = phase !== "serve" ? [] : named.length > 0 ? named : role.interfaces;
  if (phase === "serve" && serveRequest !== undefined && served.length === 0) throw new Refused("role-invalid", [ROLE]);
  // Once serving has begun the active set says what is local; before it a process's role does,
  // except under a function adapter, which serves its own interface and no other.
  const self = new Set(phase === "serve" ? served : (input.serving ?? (runtime === "process" ? role.interfaces : [])));

  // 2. setting-collision
  const bySuffix = new Map<string, string[]>();
  for (const [name, { suffix }] of known) bySuffix.set(suffix, [...(bySuffix.get(suffix) ?? []), name]);
  const colliding = [...bySuffix.values()].filter((names) => names.length > 1).flat();
  if (colliding.length + repeated.length > 0) throw new Refused("setting-collision", [...colliding, ...repeated]);

  // 3. peers-invalid
  const peers = read(settings, PEERS);
  const parsedTable = peers === undefined ? new Map<string, PeerEntry>() : parsePeers(peers);
  const table = parsedTable ?? new Map<string, PeerEntry>();
  const invalidPeers = parsedTable === null ? [PEERS] : [];
  const direct = new Map<string, string>();
  for (const [name, { suffix }] of known) {
    const setting = PEER_PREFIX + suffix;
    const value = read(settings, setting);
    if (value === undefined) continue;
    if (parseBaseAddress(value) === null) invalidPeers.push(setting);
    else direct.set(name, value);
  }
  for (const name of known.keys()) {
    const urlSetting = table.get(name)?.urlSetting;
    const target = urlSetting === undefined || self.has(name) ? undefined : read(settings, urlSetting);
    if (urlSetting !== undefined && target !== undefined && parseBaseAddress(target) === null) invalidPeers.push(urlSetting);
  }
  if (invalidPeers.length > 0) throw new Refused("peers-invalid", invalidPeers);

  // 4. indirection-unset
  const unset: string[] = [];
  for (const name of known.keys()) {
    const entry = table.get(name);
    if (self.has(name) || entry === undefined) continue;
    for (const setting of [entry.urlSetting, entry.tokenSetting]) {
      if (setting !== undefined && read(settings, setting) === undefined) unset.push(setting);
    }
  }
  if (unset.length > 0) throw new Refused("indirection-unset", unset);

  const lookup: Lookup = { settings, table, self, direct };
  const callees = new Map([...known.values()].map((wagon) => [wagon.name, calleeOf(lookup, wagon)] as const));
  const clients = new Map<string, Callee>();
  for (const [name, args] of Object.entries(explicit?.clients ?? {})) {
    const wagon = known.get(name);
    const base = callees.get(name);
    if (wagon === undefined || base === undefined) throw new TypeError(`an explicit client for an interface that is not known: ${name}`);
    clients.set(name, explicitCallee(lookup, wagon, base, args));
  }

  if (served.length === 0) {
    // 13. token-invalid, for the clients being built
    const bad = malformedCredentials(settings, explicit, clients, new Map());
    if (bad.length > 0) throw new Refused("token-invalid", bad);
    return { role, served: [], bind: null, auth: null, maxBodyBytes: null, callees, clients };
  }

  // 5. auth-invalid, 6. auth-provider-on-http
  const auth = authModeOf(settings, runtime);

  // 7. bind-invalid, 8. bind-missing, 9. bind-conflict: a standalone listener only
  const bind = runtime === "process" && !mounted ? bindOf(settings, role, serveRequest, serveRequest !== undefined) : null;

  // 10. body-limit-invalid
  const maxBodyBytes = bodyLimitOf(settings, explicit?.serve);

  // 11. no-provider
  const unprovided = served.filter((name) => known.get(name)?.provided !== true);
  if (unprovided.length > 0) throw new Refused("no-provider", unprovided);
  const servedWagons = served.flatMap((name) => known.get(name) ?? []);

  // 12. token-missing: a server never reads a peer entry's tokenSetting
  const tokens = new Map<string, string>();
  if (auth.mode === "bearer") {
    const missing: string[] = [];
    for (const wagon of servedWagons) {
      const setting = [TOKEN_PREFIX + wagon.suffix, SHARED_SECRET].find((candidate) => read(settings, candidate) !== undefined);
      if (setting === undefined) missing.push(wagon.name);
      else tokens.set(wagon.name, setting);
    }
    if (missing.length > 0) throw new Refused("token-missing", missing);
  }

  // 13. token-invalid, for the clients being built and each served token
  const bad = malformedCredentials(settings, explicit, clients, tokens);
  if (bad.length > 0) throw new Refused("token-invalid", bad);

  return {
    role,
    served: [...new Set(served)].sort(),
    bind,
    auth: { ...auth, served: tokens },
    maxBodyBytes,
    callees,
    clients,
  };
}

// --- The JSON form the vectors compare (section 4.4)

/** A caller token's source as written in a snapshot: a setting called `explicit` is `setting:explicit`. */
function tokenSourceJson(source: TokenSource): string {
  if (source.kind === "explicit") return "explicit";
  return source.name === "explicit" ? "setting:explicit" : source.name;
}

function calleeJson(callee: Callee): Record<string, unknown> {
  if (callee.mode === "local") return { mode: "local", reason: callee.reason };
  const { mode, url, urlFrom, timeoutMs } = callee;
  if (callee.mode === "function") return { mode, url, urlFrom, timeoutMs };
  return { mode, url, urlFrom, token: callee.token === null ? null : { from: tokenSourceJson(callee.token) }, timeoutMs };
}

function mapJson<V>(map: ReadonlyMap<string, V>, value: (v: V) => unknown): Record<string, unknown> {
  return Object.fromEntries([...map].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)).map(([key, v]) => [key, value(v)]));
}

export function snapshotJson(snapshot: Snapshot): Record<string, unknown> {
  const { bind, auth, maxBodyBytes } = snapshot;
  return {
    role: { kind: snapshot.role.kind, interfaces: [...snapshot.role.interfaces] },
    served: [...snapshot.served],
    bind: bind === null ? null : { address: `${bind.host}:${bind.port}`, from: bind.from },
    auth: auth === null ? null : { mode: auth.mode, from: auth.from, served: mapJson(auth.served, (from) => ({ from })) },
    maxBodyBytes,
    callees: mapJson(snapshot.callees, calleeJson),
    clients: mapJson(snapshot.clients, calleeJson),
  };
}
