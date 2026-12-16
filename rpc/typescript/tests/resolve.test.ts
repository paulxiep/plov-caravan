// The start-up resolver: the shared vectors, then what they leave out.

import assert from "node:assert/strict";
import { inspect } from "node:util";
import { test } from "node:test";
import { isIPv6, parseBaseAddress, parseBindAddress, parsePort } from "../src/address.ts";
import { parsePeers } from "../src/peers.ts";
import {
  REFUSAL_CODES,
  type RefusalCode,
  type Registration,
  type ResolveInput,
  type ServeArguments,
  refusalLine,
  resolve,
  settingSuffix,
  snapshotJson,
} from "../src/resolve.ts";
import { REPOSITORY, readJson, seeded } from "./support.ts";
import { join } from "node:path";

// --- The vectors

interface VectorRegistration {
  readonly interface: string;
  readonly provided: boolean;
  readonly version: string | null;
}

interface VectorExplicit {
  readonly clients?: Readonly<Record<string, { readonly url?: string; readonly token?: string; readonly timeout_ms?: number }>>;
  readonly serve?: ServeArguments;
  readonly mount?: { readonly interfaces?: readonly string[] };
}

interface ResolveCase {
  readonly id: string;
  readonly description: string;
  readonly runtime: "process" | "function";
  readonly phase: "client" | "serve";
  readonly serving?: readonly string[];
  readonly settings: Readonly<Record<string, string>>;
  readonly registrations: readonly VectorRegistration[];
  readonly explicit?: VectorExplicit;
  readonly expect:
    | { readonly outcome: "snapshot"; readonly snapshot: Readonly<Record<string, unknown>> }
    | { readonly outcome: "refusal"; readonly code: string; readonly names: readonly string[] };
}

interface Vectors {
  readonly format: string;
  readonly wireVersion: number;
  readonly casing: readonly { readonly interface: string; readonly suffix: string }[];
  readonly resolve: readonly ResolveCase[];
}

const vectors = readJson<Vectors>(join(REPOSITORY, "conformance", "vectors", "startup.json"));

/** The vectors write `timeout_ms`, as the table does; the resolver takes `timeoutMs`. */
function explicitOf(explicit: VectorExplicit | undefined): ResolveInput["explicit"] {
  if (explicit === undefined) return undefined;
  const clients = Object.fromEntries(
    Object.entries(explicit.clients ?? {}).map(([name, { url, token, timeout_ms }]) => [
      name,
      { ...(url === undefined ? {} : { url }), ...(token === undefined ? {} : { token }), ...(timeout_ms === undefined ? {} : { timeoutMs: timeout_ms }) },
    ]),
  );
  return {
    ...(explicit.clients === undefined ? {} : { clients }),
    ...(explicit.serve === undefined ? {} : { serve: explicit.serve }),
    ...(explicit.mount === undefined ? {} : { mount: explicit.mount }),
  };
}

function inputOf(vector: ResolveCase): ResolveInput {
  const explicit = explicitOf(vector.explicit);
  return {
    settings: vector.settings,
    runtime: vector.runtime,
    phase: vector.phase,
    registrations: vector.registrations,
    ...(explicit === undefined ? {} : { explicit }),
    ...(vector.serving === undefined ? {} : { serving: vector.serving }),
  };
}

/** Section 12: a snapshot's top-level keys that the case gives are compared deeply; the others are not. */
function assertExpected(input: ResolveInput, expect: ResolveCase["expect"]): void {
  const result = resolve(input);
  if (expect.outcome === "refusal") {
    assert.ok(!result.ok, `expected the refusal ${expect.code}`);
    assert.deepStrictEqual({ code: result.refusal.code, names: [...result.refusal.names] }, { code: expect.code, names: [...expect.names] });
    return;
  }
  assert.ok(result.ok, result.ok ? "" : `refused: ${refusalLine(result.refusal)}`);
  const actual = snapshotJson(result.snapshot);
  for (const [key, value] of Object.entries(expect.snapshot)) assert.deepStrictEqual(actual[key], value, `snapshot.${key}`);
}

test("the vectors are the ones this suite was written for", () => {
  assert.equal(vectors.format, "build.caravanserai.rpc.startup-vectors");
  assert.equal(vectors.wireVersion, 2);
  assert.equal(vectors.casing.length, 16);
  assert.equal(vectors.resolve.length, 135);
  assert.equal(new Set(vectors.resolve.map((vector) => vector.id)).size, 135, "an id repeats");
  const byPhaseAndRuntime: Record<string, number> = {};
  for (const { phase, runtime } of vectors.resolve) byPhaseAndRuntime[`${phase}/${runtime}`] = (byPhaseAndRuntime[`${phase}/${runtime}`] ?? 0) + 1;
  assert.deepEqual(byPhaseAndRuntime, { "client/process": 81, "serve/process": 44, "serve/function": 9, "client/function": 1 });
});

const casingRan = new Set<string>();
for (const { interface: name, suffix } of vectors.casing) {
  test(`casing ${name}`, () => {
    assert.equal(settingSuffix(name), suffix);
    casingRan.add(name);
  });
}

const resolveRan = new Set<string>();
for (const vector of vectors.resolve) {
  test(`resolve ${vector.id}`, () => {
    assertExpected(inputOf(vector), vector.expect);
    resolveRan.add(vector.id);
  });
}

test("every casing and resolve case ran, and the refusal codes the resolver owns are reached", () => {
  assert.equal(casingRan.size, 16);
  assert.deepEqual([...resolveRan].sort(), vectors.resolve.map((vector) => vector.id).sort());
  const reached = new Set<string>();
  for (const vector of vectors.resolve) {
    const result = resolve(inputOf(vector));
    if (!result.ok) reached.add(result.refusal.code);
  }
  // Checks 14 to 16 belong to the boot that binds types and descriptions, not to the resolver.
  const owned = REFUSAL_CODES.filter((code) => !["type-unsupported", "description-invalid", "description-mismatch"].includes(code));
  assert.deepEqual(owned.filter((code) => !reached.has(code)), [], "a code of section 11 no vector reaches");
  assert.deepEqual([...reached].filter((code) => !owned.includes(code as RefusalCode)), []);
  assert.equal(owned.length, 13);
});

// --- What the vectors leave out

const reg = (name: string, provided = false): Registration => ({ interface: name, provided, version: null });

function input(over: Partial<ResolveInput>): ResolveInput {
  return { settings: {}, runtime: "process", phase: "client", registrations: [], ...over };
}

type Expected = { readonly snapshot: Readonly<Record<string, unknown>> } | { readonly refusal: readonly [RefusalCode, ...string[]] };

function check(id: string, subject: ResolveInput, expected: Expected): void {
  test(`own ${id}`, () => {
    assertExpected(subject, "snapshot" in expected ? { outcome: "snapshot", snapshot: expected.snapshot } : { outcome: "refusal", code: expected.refusal[0], names: expected.refusal.slice(1) });
  });
}

const PEER = "CARAVAN_RPC_PEER_BILLING";
const http = (url: string, urlFrom: string, token: string | null = null, timeoutMs = 30000): unknown => ({
  mode: "http",
  url,
  urlFrom,
  token: token === null ? null : { from: token },
  timeoutMs,
});
const table = (entries: Record<string, unknown>): string => JSON.stringify(entries);
const billing = [reg("Billing", true)];
const serveBilling = { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_SHARED_SECRET: "s" };

// Casing: acronyms, digits and single letters.
for (const [name, suffix] of [
  ["A1B", "A1_B"],
  ["ABc", "A_BC"],
  ["XMLHTTPRequest", "XMLHTTP_REQUEST"],
  ["X9Y", "X9_Y"],
  ["A1b", "A1B"],
  ["Aa", "AA"],
  ["S3", "S3"],
  ["ID", "ID"],
  ["IDs", "I_DS"],
] as const) {
  test(`own casing ${name}`, () => assert.equal(settingSuffix(name), suffix));
}

// The role.
for (const role of ["peer-", "peer-Billing,", "serve:Billing,", "main+serve:", "main+serve:A,A", "serve:Bill-ing", "serve:Billing\n", " serve:Billing", "serve:Billing ", "peer-Billing\n", "peer-billing", "main+serve", "serve", "peer", "Peer-Billing", "serve:1A", "serve:Bi\u00efll"]) {
  check(`role ${JSON.stringify(role)} is invalid`, input({ settings: { CARAVAN_RPC_ROLE: role } }), { refusal: ["role-invalid", "CARAVAN_RPC_ROLE"] });
}
check("role keeps its order, and served is sorted", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Search,Billing", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: [reg("Search", true), reg("Billing", true)] }), {
  snapshot: { role: { kind: "serve", interfaces: ["Search", "Billing"] }, served: ["Billing", "Search"] },
});
check("a role with digits", input({ settings: { CARAVAN_RPC_ROLE: "serve:S3Store" } }), { snapshot: { role: { kind: "serve", interfaces: ["S3Store"] } } });
check("the same interface served twice in code is served once", input({ phase: "serve", settings: { CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: billing, explicit: { serve: { interfaces: ["Billing", "Billing"] } } }), {
  snapshot: { served: ["Billing"], auth: { mode: "bearer", from: "default", served: { Billing: { from: "CARAVAN_RPC_SHARED_SECRET" } } } },
});
check("serving in code names none of the role's", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Search", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: [...billing, reg("Search", true)], explicit: { serve: { interfaces: ["Billing"] } } }), {
  snapshot: { served: ["Billing"], callees: { Billing: { mode: "local", reason: "self" }, Search: { mode: "local", reason: "unset" } } },
});
check("a mount takes the role's interfaces when it names none", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: billing, explicit: { mount: {} } }), {
  snapshot: { served: ["Billing"], bind: null },
});
check("a mount with no interfaces and no role is a role refusal", input({ phase: "serve", registrations: billing, explicit: { mount: {} } }), { refusal: ["role-invalid", "CARAVAN_RPC_ROLE"] });
check("an empty list in code is none", input({ phase: "serve", registrations: billing, explicit: { serve: { interfaces: [] } } }), { refusal: ["role-invalid", "CARAVAN_RPC_ROLE"] });
check("a role under a function adapter is validated even when the adapter names its interface", input({ runtime: "function", phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:" }, registrations: billing, explicit: { serve: { interfaces: ["Billing"] } } }), {
  refusal: ["role-invalid", "CARAVAN_RPC_ROLE"],
});
check("a serve phase with no role and nothing in code serves nothing", input({ phase: "serve", settings: { PORT: "x", CARAVAN_RPC_AUTH: "y" }, registrations: billing }), {
  snapshot: { served: [], bind: null, auth: null, maxBodyBytes: null },
});

// Collisions.
check("a repeated name and a collision are named together", input({ registrations: [reg("Billing"), reg("Billing"), reg("AB2C"), reg("Ab2C")] }), { refusal: ["setting-collision", "AB2C", "Ab2C", "Billing"] });
check("a collision beats an invalid table", input({ settings: { CARAVAN_RPC_PEERS: "x" }, registrations: [reg("HTTPClient"), reg("HttpClient")] }), { refusal: ["setting-collision", "HTTPClient", "HttpClient"] });

// The order of checks: one fault at a time, each fixed in turn.
test("own the checks run in the contract's order", () => {
  const settings: Record<string, string> = {
    CARAVAN_RPC_ROLE: "main+serve:Billing,Ghost,",
    CARAVAN_RPC_PEERS: "not json",
    CARAVAN_RPC_AUTH: "sometimes",
    PORT: "0",
    CARAVAN_RPC_MAX_BODY_BYTES: "0",
  };
  let registrations: Registration[] = [reg("Billing", true), reg("Ghost"), reg("Search", true), reg("HTTPClient"), reg("HttpClient")];
  const steps: readonly (readonly [RefusalCode, readonly string[], () => void])[] = [
    ["role-invalid", ["CARAVAN_RPC_ROLE"], () => void (settings["CARAVAN_RPC_ROLE"] = "main+serve:Billing,Ghost")],
    ["setting-collision", ["HTTPClient", "HttpClient"], () => void (registrations = registrations.filter((r) => r.interface !== "HttpClient"))],
    ["peers-invalid", ["CARAVAN_RPC_PEERS"], () => void (settings["CARAVAN_RPC_PEERS"] = table({ Search: { mode: "http", urlSetting: "SEARCH_URL" } }))],
    ["indirection-unset", ["SEARCH_URL"], () => void (settings["SEARCH_URL"] = "http://search:1")],
    ["auth-invalid", ["CARAVAN_RPC_AUTH"], () => void (settings["CARAVAN_RPC_AUTH"] = "provider")],
    ["auth-provider-on-http", ["CARAVAN_RPC_AUTH"], () => void (settings["CARAVAN_RPC_AUTH"] = "bearer")],
    ["bind-invalid", ["PORT"], () => void (settings["PORT"] = "3000")],
    ["bind-missing", ["CARAVAN_RPC_BIND_ADDR"], () => void (settings["CARAVAN_RPC_BIND_ADDR"] = "127.0.0.1:3000")],
    ["bind-conflict", ["CARAVAN_RPC_BIND_ADDR", "PORT"], () => void delete settings["PORT"]],
    ["body-limit-invalid", ["CARAVAN_RPC_MAX_BODY_BYTES"], () => void (settings["CARAVAN_RPC_MAX_BODY_BYTES"] = "65536")],
    ["no-provider", ["Ghost"], () => void (registrations = registrations.map((r) => (r.interface === "Ghost" ? reg("Ghost", true) : r)))],
    ["token-missing", ["Billing", "Ghost"], () => void Object.assign(settings, { CARAVAN_RPC_TOKEN_BILLING: "a b", CARAVAN_RPC_TOKEN_GHOST: "ok" })],
    ["token-invalid", ["CARAVAN_RPC_TOKEN_BILLING"], () => void (settings["CARAVAN_RPC_TOKEN_BILLING"] = "ok")],
  ];
  for (const [code, names, fix] of steps) {
    const result = resolve({ settings, runtime: "process", phase: "serve", registrations });
    assert.ok(!result.ok, `expected ${code}`);
    assert.deepEqual({ code: result.refusal.code, names: [...result.refusal.names] }, { code, names });
    fix();
  }
  const done = resolve({ settings, runtime: "process", phase: "serve", registrations });
  assert.ok(done.ok, done.ok ? "" : refusalLine(done.refusal));
  assert.equal(done.snapshot.bind?.port, 3000);
});

// The peers table, entry by entry.
const BAD_TABLES: readonly (readonly [string, string])[] = [
  ["null", "null"],
  ["a string", '"x"'],
  ["a number", "1"],
  ["true", "true"],
  ["an array", "[]"],
  ["an entry that is null", '{"Billing": null}'],
  ["an entry that is an array", '{"Billing": []}'],
  ["an entry that is a string", '{"Billing": "http"}'],
  ["a lower-case name", '{"billing": {"mode": "inproc"}}'],
  ["an empty name", '{"": {"mode": "inproc"}}'],
  ["a name with an underscore", '{"Bill_ing": {"mode": "inproc"}}'],
  ["a name that is not ASCII", '{"B\u00efll": {"mode": "inproc"}}'],
  ["the name __proto__", '{"__proto__": {"mode": "inproc"}}'],
  ["no mode", "{\"Billing\": {}}"],
  ["a mode that is a number", '{"Billing": {"mode": 1}}'],
  ["a mode in capitals", '{"Billing": {"mode": "HTTP", "url": "http://a"}}'],
  ["a mode that names a prototype member", '{"Billing": {"mode": "constructor"}}'],
  ["inproc with a url", '{"Billing": {"mode": "inproc", "url": "http://a"}}'],
  ["inproc with a timeout", '{"Billing": {"mode": "inproc", "timeout_ms": 5}}'],
  ["http with function_url", '{"Billing": {"mode": "http", "function_url": "http://a"}}'],
  ["function with urlSetting", '{"Billing": {"mode": "function", "urlSetting": "U"}}'],
  ["function with no address", '{"Billing": {"mode": "function"}}'],
  ["http with a url that is a number", '{"Billing": {"mode": "http", "url": 1}}'],
  ["http with a url that is not a base address", '{"Billing": {"mode": "http", "url": "ftp://a"}}'],
  ["function with a url that is not a base address", '{"Billing": {"mode": "function", "function_url": "a:1"}}'],
  ["a urlSetting that is a number", '{"Billing": {"mode": "http", "urlSetting": 1}}'],
  ["a urlSetting that starts with a digit", '{"Billing": {"mode": "http", "urlSetting": "1A"}}'],
  ["a urlSetting with a hyphen", '{"Billing": {"mode": "http", "urlSetting": "A-B"}}'],
  ["a urlSetting that is empty", '{"Billing": {"mode": "http", "urlSetting": ""}}'],
  ["a urlSetting with a space", '{"Billing": {"mode": "http", "urlSetting": "A B"}}'],
  ["a tokenSetting with a colon", '{"Billing": {"mode": "http", "url": "http://a", "tokenSetting": "a:b"}}'],
  ["a tokenSetting that is empty", '{"Billing": {"mode": "http", "url": "http://a", "tokenSetting": ""}}'],
  ["a tokenSetting that is null", '{"Billing": {"mode": "http", "url": "http://a", "tokenSetting": null}}'],
  ["a timeout of 1.0", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": 1.0}}'],
  ["a timeout of 1e3", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": 1e3}}'],
  ["a negative timeout", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": -1}}'],
  ["a timeout of true", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": true}}'],
  ["a timeout that is a string", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": "5"}}'],
  ["a timeout of null", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": null}}'],
  ["a timeout with a leading zero", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": 007}}'],
  ["a timeout on a function entry that is zero", '{"Billing": {"mode": "function", "url": "http://a", "timeout_ms": 0}}'],
  ["a key twice in an entry", '{"Billing": {"mode": "inproc", "mode": "inproc"}}'],
  ["a key twice in an entry that differs", '{"Billing": {"mode": "http", "url": "http://a", "url": "http://b"}}'],
  ["an object inside an entry", '{"Billing": {"mode": "inproc", "x": {}}}'],
  ["a trailing comma", '{"Billing": {"mode": "inproc"},}'],
  ["text after the table", '{"Billing": {"mode": "inproc"}} x'],
  ["a byte order mark", '\ufeff{"Billing": {"mode": "inproc"}}'],
  ["a lone surrogate", '{"Billing": {"mode": "inproc"}, "\ud800": {"mode": "inproc"}}'],
  ["NaN", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": NaN}}'],
  ["single quotes", "{'Billing': {'mode': 'inproc'}}"],
  ["nesting far deeper than a table", "[".repeat(100000)],
];
for (const [name, text] of BAD_TABLES) {
  check(`a table with ${name} is invalid`, input({ settings: { CARAVAN_RPC_PEERS: text }, registrations: [reg("Billing")] }), { refusal: ["peers-invalid", "CARAVAN_RPC_PEERS"] });
}
const GOOD_TABLES: readonly (readonly [string, string, unknown])[] = [
  ["an empty table", "{}", { mode: "local", reason: "unset" }],
  ["a table with whitespace around it", ' \n\t{"Billing": {"mode": "inproc"}}\r\n ', { mode: "local", reason: "inproc" }],
  ["a function entry with a timeout", '{"Billing": {"mode": "function", "function_url": "https://a.example/", "timeout_ms": 9}}', { mode: "function", url: "https://a.example/", urlFrom: "CARAVAN_RPC_PEERS", timeoutMs: 9 }],
  ["a timeout beyond the safe integers", '{"Billing": {"mode": "http", "url": "http://a", "timeout_ms": 99999999999999999999}}', http("http://a", "CARAVAN_RPC_PEERS", null, 1e20)],
  ["a name that is escaped", '{"B\\u0069lling": {"mode": "inproc"}}', { mode: "local", reason: "inproc" }],
  ["a url with an escaped colon", '{"Billing": {"mode": "http", "url": "http\\u003a//a:1"}}', http("http://a:1", "CARAVAN_RPC_PEERS")],
];
for (const [name, text, callee] of GOOD_TABLES) {
  check(`${name} is read`, input({ settings: { CARAVAN_RPC_PEERS: text }, registrations: [reg("Billing")] }), { snapshot: { callees: { Billing: callee } } });
}
check("a tokenSetting that names a prototype member is unset unless the settings hold it", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", url: "http://a", tokenSetting: "toString" } }) }, registrations: [reg("Billing")] }), {
  refusal: ["indirection-unset", "toString"],
});
check("a setting that names a prototype member is read once the settings hold it", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", url: "http://a", tokenSetting: "toString" } }), toString: "k" }, registrations: [reg("Billing")] }), {
  snapshot: { callees: { Billing: http("http://a", "CARAVAN_RPC_PEERS", "toString") } },
});
test("own a setting the object only inherits is not read", () => {
  const settings = Object.create({ CARAVAN_RPC_PEER_BILLING: "http://inherited:1", CARAVAN_RPC_ROLE: "serve:Billing" }) as Record<string, string>;
  const result = resolve(input({ settings, registrations: [reg("Billing")] }));
  assert.ok(result.ok);
  assert.deepEqual(snapshotJson(result.snapshot)["callees"], { Billing: { mode: "local", reason: "unset" } });
});
test("own a setting whose value is undefined is unset", () => {
  const result = resolve(input({ settings: { CARAVAN_RPC_PEER_BILLING: undefined }, registrations: [reg("Billing")] }));
  assert.ok(result.ok);
  assert.deepEqual(snapshotJson(result.snapshot)["callees"], { Billing: { mode: "local", reason: "unset" } });
});
test("own parsePeers reads every entry's fields", () => {
  const peers = parsePeers('{"A": {"mode": "lambda", "function_url": "http://f", "timeout_ms": 3}, "B": {"mode": "http", "urlSetting": "U", "tokenSetting": "T"}, "C": {"mode": "inproc"}}');
  assert.deepEqual(peers && [...peers], [
    ["A", { mode: "function", url: "http://f", timeoutMs: 3 }],
    ["B", { mode: "http", urlSetting: "U", tokenSetting: "T" }],
    ["C", { mode: "inproc" }],
  ]);
});

// Addresses in settings.
check("a per-callee address names a table interface that is not known: ignored", input({ settings: { CARAVAN_RPC_PEER_OTHER: "x" }, registrations: billing }), { snapshot: { callees: { Billing: { mode: "local", reason: "unset" } } } });
check("a per-callee address of a served interface is still checked", input({ settings: { CARAVAN_RPC_ROLE: "serve:Billing", [PEER]: "billing" }, registrations: billing }), { refusal: ["peers-invalid", PEER] });
check("two invalid addresses are named once each, sorted", input({ settings: { CARAVAN_RPC_PEER_SEARCH: "x", [PEER]: "y", CARAVAN_RPC_PEERS: "z" }, registrations: [reg("Billing"), reg("Search")] }), {
  refusal: ["peers-invalid", "CARAVAN_RPC_PEERS", PEER, "CARAVAN_RPC_PEER_SEARCH"],
});
check("the address a urlSetting names is not checked for an interface this process does not know", input({ settings: { CARAVAN_RPC_PEERS: table({ Other: { mode: "http", urlSetting: "U" } }), U: "x" }, registrations: billing }), { snapshot: { callees: { Billing: { mode: "local", reason: "unset" } } } });
check("the address a urlSetting names is not checked for an interface this process serves", input({ settings: { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", urlSetting: "U" } }), U: "x" }, registrations: billing }), {
  snapshot: { callees: { Billing: { mode: "local", reason: "self" } } },
});
check("two settings named by one entry are both named when unset", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", urlSetting: "Z_URL", tokenSetting: "A_KEY" }, Search: { mode: "http", urlSetting: "Z_URL" } }) }, registrations: [reg("Billing"), reg("Search")] }), {
  refusal: ["indirection-unset", "A_KEY", "Z_URL"],
});
check("a tokenSetting that is empty is unset", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", url: "http://a", tokenSetting: "K" } }), K: "" }, registrations: [reg("Billing")] }), { refusal: ["indirection-unset", "K"] });
check("an indirection of a served interface is not required", input({ settings: { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", urlSetting: "U", tokenSetting: "K" } }) }, registrations: billing }), {
  snapshot: { callees: { Billing: { mode: "local", reason: "self" } } },
});
check("the per-callee address wins over a function entry and keeps its timeout, with no token", input({ settings: { [PEER]: "http://d:1", CARAVAN_RPC_PEERS: table({ Billing: { mode: "function", url: "https://f/", timeout_ms: 7 } }), CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: [reg("Billing")] }), {
  snapshot: { callees: { Billing: http("http://d:1", PEER, "CARAVAN_RPC_SHARED_SECRET", 7) } },
});
check("the per-callee address wins over an inproc entry", input({ settings: { [PEER]: "http://d:1", CARAVAN_RPC_PEERS: table({ Billing: { mode: "inproc" } }) }, registrations: [reg("Billing")] }), { snapshot: { callees: { Billing: http("http://d:1", PEER) } } });
check("an address keeps its trailing slash and its scheme", input({ settings: { [PEER]: "https://B.example:8443/" }, registrations: [reg("Billing")] }), { snapshot: { callees: { Billing: http("https://B.example:8443/", PEER) } } });
check("a urlSetting that names an address with a trailing slash", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", urlSetting: "U" } }), U: "http://u:2/" }, registrations: [reg("Billing")] }), {
  snapshot: { callees: { Billing: http("http://u:2/", "U") } },
});
check("a setting called explicit names a token and is written setting:explicit", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", url: "http://a", tokenSetting: "explicit" } }), explicit: "k" }, registrations: [reg("Billing")] }), {
  snapshot: { callees: { Billing: http("http://a", "CARAVAN_RPC_PEERS", "setting:explicit") } },
});

// Explicit clients.
check("an explicit address on a function entry makes an http client; the order gives its token", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "function", url: "https://f/", timeout_ms: 8 } }), CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: [reg("Billing")], explicit: { clients: { Billing: { url: "http://x:1" } } } }), {
  snapshot: { callees: { Billing: { mode: "function", url: "https://f/", urlFrom: "CARAVAN_RPC_PEERS", timeoutMs: 8 } }, clients: { Billing: http("http://x:1", "explicit", "CARAVAN_RPC_SHARED_SECRET", 8) } },
});
check("an explicit token and timeout on a function callee change the timeout only", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "function", url: "https://f/" } }) }, registrations: [reg("Billing")], explicit: { clients: { Billing: { token: "a b", timeoutMs: 5 } } } }), {
  snapshot: { clients: { Billing: { mode: "function", url: "https://f/", urlFrom: "CARAVAN_RPC_PEERS", timeoutMs: 5 } } },
});
check("an explicit token on a local callee changes nothing and is not checked", input({ registrations: billing, explicit: { clients: { Billing: { token: "a b" } } } }), { snapshot: { clients: { Billing: { mode: "local", reason: "unset" } } } });
check("an explicit timeout on an http callee keeps its token", input({ settings: { [PEER]: "http://d:1", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: [reg("Billing")], explicit: { clients: { Billing: { timeoutMs: 12 } } } }), {
  snapshot: { clients: { Billing: http("http://d:1", PEER, "CARAVAN_RPC_SHARED_SECRET", 12) } },
});
check("an explicit timeout of 0 is a timeout", input({ settings: { [PEER]: "http://d:1" }, registrations: [reg("Billing")], explicit: { clients: { Billing: { timeoutMs: 0 } } } }), {
  snapshot: { clients: { Billing: http("http://d:1", PEER, null, 0) } },
});
check("an explicit client of a served interface with a url keeps the table's timeout and tokenSetting", input({ settings: { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", url: "http://t:1", timeout_ms: 77, tokenSetting: "K" } }), K: "k" }, registrations: billing, explicit: { clients: { Billing: { url: "http://x:1" } } } }), {
  snapshot: { clients: { Billing: http("http://x:1", "explicit", "K", 77) } },
});
check("an explicit client with no arguments is the callee", input({ settings: { [PEER]: "http://d:1" }, registrations: [reg("Billing")], explicit: { clients: { Billing: {} } } }), { snapshot: { clients: { Billing: http("http://d:1", PEER) } } });
check("an explicit address is passed as given", input({ registrations: billing, explicit: { clients: { Billing: { url: "not an address" } } } }), { snapshot: { clients: { Billing: http("not an address", "explicit") } } });
test("own an explicit client of an interface that is not known is a programming error", () => {
  assert.throws(() => resolve(input({ registrations: billing, explicit: { clients: { Search: {} } } })), TypeError);
});
test("own serve and mount together, or serving in phase serve, is a programming error", () => {
  assert.throws(() => resolve(input({ phase: "serve", registrations: billing, explicit: { serve: {}, mount: {} } })), TypeError);
  assert.throws(() => resolve(input({ phase: "serve", registrations: billing, serving: [] })), TypeError);
});
check("clients are checked for credentials in phase serve too", input({ phase: "serve", settings: { ...serveBilling, [PEER]: "http://d:1", CARAVAN_RPC_TOKEN_BILLING: "a b" }, registrations: billing, explicit: { clients: { Billing: {} } } }), {
  refusal: ["token-invalid", "CARAVAN_RPC_TOKEN_BILLING"],
});

// Credentials.
const CREDENTIALS: readonly (readonly [string, boolean])[] = [
  ["!", true],
  ["~", true],
  ["a".repeat(10000), true],
  ["!~", true],
  [" ", false],
  ["a ", false],
  [" a", false],
  ["a\u0000", false],
  ["a\u001f", false],
  ["a\u007f", false],
  ["\u00e9", false],
  ["a\u0080", false],
  ["\ud83d\ude00", false],
  ["a\ud800", false],
  ["a\nb", false],
  ["a\r", false],
];
for (const [value, valid] of CREDENTIALS) {
  const name = JSON.stringify(value.length > 20 ? `${value.slice(0, 5)}...` : value);
  check(`a token of ${name} for a caller is ${valid ? "accepted" : "refused"}`, input({ settings: { [PEER]: "http://d:1", CARAVAN_RPC_TOKEN_BILLING: value }, registrations: [reg("Billing")], explicit: { clients: { Billing: {} } } }), valid ? { snapshot: {} } : { refusal: ["token-invalid", "CARAVAN_RPC_TOKEN_BILLING"] });
  check(`a shared secret of ${name} for a server is ${valid ? "accepted" : "refused"}`, input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_SHARED_SECRET: value }, registrations: billing }), valid ? { snapshot: {} } : { refusal: ["token-invalid", "CARAVAN_RPC_SHARED_SECRET"] });
}
check("an explicit token argument is named token", input({ settings: { [PEER]: "http://d:1" }, registrations: [reg("Billing")], explicit: { clients: { Billing: { token: "a b" } } } }), { refusal: ["token-invalid", "token"] });
check("a bad explicit token and a bad setting are both named, sorted", input({ settings: { [PEER]: "http://d:1", CARAVAN_RPC_SHARED_SECRET: "a b", CARAVAN_RPC_PEER_SEARCH: "http://s:1", CARAVAN_RPC_TOKEN_SEARCH: "c d" }, registrations: [reg("Billing"), reg("Search")], explicit: { clients: { Billing: { token: "x y" }, Search: {} } } }), {
  refusal: ["token-invalid", "CARAVAN_RPC_TOKEN_SEARCH", "token"],
});
check("a client that is not built is not checked", input({ settings: { [PEER]: "http://d:1", CARAVAN_RPC_TOKEN_BILLING: "a b" }, registrations: [reg("Billing")] }), { snapshot: { callees: { Billing: http("http://d:1", PEER, "CARAVAN_RPC_TOKEN_BILLING") } } });
check("a tokenSetting is checked only when selected", input({ settings: { CARAVAN_RPC_PEERS: table({ Billing: { mode: "http", url: "http://a", tokenSetting: "K" } }), K: "a b", CARAVAN_RPC_TOKEN_BILLING: "ok" }, registrations: [reg("Billing")], explicit: { clients: { Billing: {} } } }), {
  snapshot: { clients: { Billing: http("http://a", "CARAVAN_RPC_PEERS", "CARAVAN_RPC_TOKEN_BILLING") } },
});
check("a server's token for each served interface is checked, each named", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing,Search", CARAVAN_RPC_TOKEN_BILLING: "a b", CARAVAN_RPC_TOKEN_SEARCH: "c d" }, registrations: [reg("Billing", true), reg("Search", true)] }), {
  refusal: ["token-invalid", "CARAVAN_RPC_TOKEN_BILLING", "CARAVAN_RPC_TOKEN_SEARCH"],
});
check("a server under auth none checks no server token", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_AUTH: "none", CARAVAN_RPC_SHARED_SECRET: "a b" }, registrations: billing }), {
  snapshot: { auth: { mode: "none", from: "CARAVAN_RPC_AUTH", served: {} } },
});

// Binding and serving.
const BAD_PORTS = ["0", "00", "01", "65536", "99999", "100000", "-1", "+1", "1 ", " 1", "1.0", "1e3", "0x50", "\u0661", "a"];
for (const port of BAD_PORTS) {
  check(`PORT ${JSON.stringify(port)} is invalid`, input({ phase: "serve", settings: { ...serveBilling, PORT: port }, registrations: billing }), { refusal: ["bind-invalid", "PORT"] });
}
check("PORT 1 is valid", input({ phase: "serve", settings: { ...serveBilling, PORT: "1" }, registrations: billing }), { snapshot: { bind: { address: "0.0.0.0:1", from: "PORT" } } });
check("PORT 65535 is valid", input({ phase: "serve", settings: { ...serveBilling, PORT: "65535" }, registrations: billing }), { snapshot: { bind: { address: "0.0.0.0:65535", from: "PORT" } } });
check("an empty PORT is unset", input({ phase: "serve", settings: { ...serveBilling, PORT: "" }, registrations: billing }), { snapshot: { bind: { address: "0.0.0.0:8080", from: "default" } } });
const BAD_BINDS = ["9000", ":9000", "host", "host:", "host:0", "host:65536", "host:09", "host:+1", "host:1:2", "a b:1", "[::1]", "[::1]:", "[::1:1", "::1]:1", "[::g]:1", "[:::]:1", "[1::2::3]:1", "[]:1", "[::1]x:1", "ho_st:1", "host:1\n", "\nhost:1", "http://host:1", "ho\u00efst:1"];
for (const address of BAD_BINDS) {
  check(`CARAVAN_RPC_BIND_ADDR ${JSON.stringify(address)} is invalid`, input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_BIND_ADDR: address }, registrations: billing }), { refusal: ["bind-invalid", "CARAVAN_RPC_BIND_ADDR"] });
}
const GOOD_BINDS: readonly (readonly [string, string])[] = [
  ["0.0.0.0:1", "0.0.0.0:1"],
  ["localhost:65535", "localhost:65535"],
  ["Host.Name-1:80", "Host.Name-1:80"],
  ["[::]:9000", "[::]:9000"],
  ["[::1]:9", "[::1]:9"],
  ["[1:2:3:4:5:6:7:8]:9", "[1:2:3:4:5:6:7:8]:9"],
  ["[::ffff:1.2.3.4]:9", "[::ffff:1.2.3.4]:9"],
  ["999.999.999.999:9", "999.999.999.999:9"],
];
for (const [address, expected] of GOOD_BINDS) {
  check(`CARAVAN_RPC_BIND_ADDR ${address} is valid`, input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_BIND_ADDR: address }, registrations: billing }), { snapshot: { bind: { address: expected, from: "CARAVAN_RPC_BIND_ADDR" } } });
}
check("both listen settings invalid are both named, sorted", input({ phase: "serve", settings: { ...serveBilling, PORT: "x", CARAVAN_RPC_BIND_ADDR: "y" }, registrations: billing }), { refusal: ["bind-invalid", "CARAVAN_RPC_BIND_ADDR", "PORT"] });
check("main+serve with PORT invalid names PORT", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "main+serve:Billing", PORT: "x", CARAVAN_RPC_BIND_ADDR: "127.0.0.1:1", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: billing }), { refusal: ["bind-invalid", "PORT"] });
check("main+serve with a different port is bound to the address", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "main+serve:Billing", PORT: "2", CARAVAN_RPC_BIND_ADDR: "[::1]:1", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: billing }), {
  snapshot: { bind: { address: "[::1]:1", from: "CARAVAN_RPC_BIND_ADDR" } },
});
check("main+serve in code binds like serve", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "main+serve:Billing", PORT: "2", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: billing, explicit: { serve: {} } }), {
  snapshot: { bind: { address: "0.0.0.0:2", from: "PORT" } },
});
check("an explicit port and host keep invalid lower-priority settings refused", input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_BIND_ADDR: "nope" }, registrations: billing, explicit: { serve: { port: 9500 } } }), { refusal: ["bind-invalid", "CARAVAN_RPC_BIND_ADDR"] });
check("an explicit host alone with the address setting keeps the host", input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_BIND_ADDR: "10.0.0.1:9601" }, registrations: billing, explicit: { serve: { host: "127.0.0.1" } } }), {
  snapshot: { bind: { address: "127.0.0.1:9601", from: "CARAVAN_RPC_BIND_ADDR" } },
});
check("an empty explicit host is no host", input({ phase: "serve", settings: serveBilling, registrations: billing, explicit: { serve: { host: "", port: 9 } } }), { snapshot: { bind: { address: "0.0.0.0:9", from: "explicit" } } });
check("main+serve with an explicit port, not the address", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "main+serve:Billing", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: billing, explicit: { serve: { port: 9 } } }), {
  snapshot: { bind: { address: "0.0.0.0:9", from: "explicit" } },
});
check("a function adapter binds nothing and reads no listen setting", input({ runtime: "function", phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing", PORT: "x", CARAVAN_RPC_BIND_ADDR: "y" }, registrations: billing }), {
  snapshot: { bind: null, auth: { mode: "provider", from: "default", served: {} } },
});
for (const body of ["1", "4194304", "9007199254740991", "01", "-1", "+1", "1.5", "1e3", "0x10", " 1", "1 ", "\u0661"]) {
  const valid = /^[1-9][0-9]*$/.test(body);
  check(`a body limit of ${JSON.stringify(body)} is ${valid ? "valid" : "invalid"}`, input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_MAX_BODY_BYTES: body }, registrations: billing }), valid ? { snapshot: { maxBodyBytes: { value: Number(body), from: "CARAVAN_RPC_MAX_BODY_BYTES" } } } : { refusal: ["body-limit-invalid", "CARAVAN_RPC_MAX_BODY_BYTES"] });
}
check("an explicit body limit still refuses an invalid setting", input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_MAX_BODY_BYTES: "0" }, registrations: billing, explicit: { serve: { maxBodyBytes: 5 } } }), { refusal: ["body-limit-invalid", "CARAVAN_RPC_MAX_BODY_BYTES"] });
check("an empty body limit is the default", input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_MAX_BODY_BYTES: "" }, registrations: billing }), { snapshot: { maxBodyBytes: { value: 4194304, from: "default" } } });
for (const auth of ["Bearer", "NONE", "iam", " none", "none\n", "bearer "]) {
  check(`CARAVAN_RPC_AUTH ${JSON.stringify(auth)} is invalid`, input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_AUTH: auth }, registrations: billing }), { refusal: ["auth-invalid", "CARAVAN_RPC_AUTH"] });
}
check("auth provider is refused for a mount", input({ phase: "serve", settings: { CARAVAN_RPC_AUTH: "provider" }, registrations: billing, explicit: { mount: { interfaces: ["Billing"] } } }), { refusal: ["auth-provider-on-http", "CARAVAN_RPC_AUTH"] });
check("an empty auth is the default", input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_AUTH: "" }, registrations: billing }), { snapshot: { auth: { mode: "bearer", from: "default", served: { Billing: { from: "CARAVAN_RPC_SHARED_SECRET" } } } } });
check("a served interface's own token shadows the shared secret; the other uses it", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing,Search", CARAVAN_RPC_TOKEN_SEARCH: "a", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: [reg("Billing", true), reg("Search", true)] }), {
  snapshot: { auth: { mode: "bearer", from: "default", served: { Billing: { from: "CARAVAN_RPC_SHARED_SECRET" }, Search: { from: "CARAVAN_RPC_TOKEN_SEARCH" } } } },
});
check("no-provider names every unprovided and unknown interface, sorted", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Zed,Ghost,Billing", CARAVAN_RPC_SHARED_SECRET: "s" }, registrations: [reg("Billing", true), reg("Ghost")] }), { refusal: ["no-provider", "Ghost", "Zed"] });
check("no-provider comes before a token problem", input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Ghost" }, registrations: [reg("Ghost")] }), { refusal: ["no-provider", "Ghost"] });
check("the self-dispatch of phase serve follows what is served", input({ phase: "serve", settings: { ...serveBilling, CARAVAN_RPC_PEER_SEARCH: "http://s:1" }, registrations: [...billing, reg("Search", true)] }), {
  snapshot: { callees: { Billing: { mode: "local", reason: "self" }, Search: http("http://s:1", "CARAVAN_RPC_PEER_SEARCH", "CARAVAN_RPC_SHARED_SECRET") } },
});

// The serving set.
check("an interface served now is local, whatever the role", input({ serving: ["Billing"], settings: { CARAVAN_RPC_ROLE: "serve:Search", [PEER]: "http://b:1" }, registrations: [reg("Billing", true), reg("Search")] }), {
  snapshot: { callees: { Billing: { mode: "local", reason: "self" }, Search: { mode: "local", reason: "unset" } } },
});
check("a serving set that names an unknown interface adds nothing", input({ serving: ["Ghost"], registrations: billing }), { snapshot: { callees: { Billing: { mode: "local", reason: "unset" } } } });
check("a process with no role and nothing served calls its peer", input({ settings: { [PEER]: "http://b:1" }, registrations: billing }), { snapshot: { callees: { Billing: http("http://b:1", PEER) } } });

// The refusal's line.
test("own a refusal line names the code and the names", () => {
  assert.equal(refusalLine({ code: "peers-invalid", names: ["A", "B"] }), "caravan-rpc: refused: peers-invalid: A,B");
});

// Nothing secret leaves the resolver.
test("own no token and no setting value is in a snapshot, a refusal or an inspected value", () => {
  const secret = "S3cr3t-Va1ue-XYZ";
  const results = [
    resolve(input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing", CARAVAN_RPC_TOKEN_BILLING: secret, CARAVAN_RPC_PEER_SEARCH: "http://s:1", CARAVAN_RPC_SHARED_SECRET: secret }, registrations: [...billing, reg("Search")], explicit: { clients: { Search: { token: secret } } } })),
    resolve(input({ settings: { [PEER]: "http://d:1", CARAVAN_RPC_TOKEN_BILLING: `${secret} x` }, registrations: [reg("Billing")], explicit: { clients: { Billing: {} } } })),
    resolve(input({ settings: { [PEER]: "http://d:1" }, registrations: [reg("Billing")], explicit: { clients: { Billing: { token: `${secret} x` } } } })),
    resolve(input({ settings: { CARAVAN_RPC_PEERS: `${secret} not json`, [PEER]: secret, CARAVAN_RPC_ROLE: secret }, registrations: [reg("Billing")] })),
    resolve(input({ settings: { CARAVAN_RPC_AUTH: secret, CARAVAN_RPC_ROLE: "serve:Billing" }, phase: "serve", registrations: billing })),
    resolve(input({ phase: "serve", settings: { CARAVAN_RPC_ROLE: "serve:Billing", PORT: secret, CARAVAN_RPC_MAX_BODY_BYTES: secret }, registrations: billing })),
  ];
  for (const result of results) {
    const shown = [inspect(result, { depth: null, showHidden: true }), JSON.stringify(result.ok ? snapshotJson(result.snapshot) : result.refusal)];
    for (const text of shown) assert.ok(!text.includes(secret), "a value leaked");
  }
  assert.equal(results.filter((result) => result.ok).length, 1);
});

// --- Addresses

const IPV6_VALID = ["::", "::1", "1::", "1:2:3:4:5:6:7:8", "1:2:3:4:5:6:7::", "::2:3:4:5:6:7:8", "1::8", "FFFF::", "fe80::1", "::ffff:1.2.3.4", "1:2:3:4:5:6:1.2.3.4", "::1.2.3.4", "1::1.2.3.4", "0:0:0:0:0:0:0:0", "abcd:ef01:2345:6789:abcd:ef01:2345:6789", "::0.0.0.0", "::255.255.255.255", "1:2:3:4:5:6::7"];
const IPV6_INVALID = [
  "", ":", ":::", "::::", "1::2::3", "1:2:3:4:5:6:7:8:9", "1:2:3:4:5:6:7:8::", "::1:2:3:4:5:6:7:8", "1::2:3:4:5:6:7:8", "12345::", "g::", "1:", ":1", "1:2", "1.2.3.4", "::1.2.3", "::1.2.3.256", "::1.2.3.04",
  "::01.2.3.4", "1.2.3.4::", "::1.2.3.4:1", "1:2:3:4:5:6:7:1.2.3.4", "1:2:3:4:5:6:1.2.3.4:", "::1.2.3.4.5", ":1:2:3:4:5:6:7", "1:2:3:4:5:6:7:", "::-1", "::1%eth0", "::1 ", " ::1", "::0x1", "1::2:", ":1::2", "::.1.2.3.4",
];
test("own IPv6 text forms", () => {
  for (const text of IPV6_VALID) assert.ok(isIPv6(text), `${text} is valid`);
  for (const text of IPV6_INVALID) assert.ok(!isIPv6(text), `${JSON.stringify(text)} is invalid`);
});
test("own base addresses", () => {
  const valid: readonly (readonly [string, "http" | "https", string, number | null])[] = [
    ["http://a", "http", "a", null],
    ["https://a/", "https", "a", null],
    ["http://a:1", "http", "a", 1],
    ["http://a:65535/", "http", "a", 65535],
    ["http://a:00080", "http", "a", 80],
    ["http://[::1]:8080", "http", "[::1]", 8080],
    ["https://[::ffff:1.2.3.4]/", "https", "[::ffff:1.2.3.4]", null],
    ["http://Billing.Example-1.com", "http", "Billing.Example-1.com", null],
    ["http://127.0.0.1:9", "http", "127.0.0.1", 9],
    ["http://0x7f.1", "http", "0x7f.1", null],
    ["http://a.", "http", "a.", null],
  ];
  for (const [text, scheme, host, port] of valid) assert.deepEqual(parseBaseAddress(text), { scheme, host, port }, text);
  const invalid = [
    "", "a", "a:1", "//a", "http:/a", "http:a", "HTTP://a", "Http://a", "ftp://a", "http://", "http:///", "http://:1", "http://a:", "http://a:0", "http://a:00000", "http://a:65536", "http://a:123456", "http://a:-1", "http://a:1a",
    "http://a//", "http://a/b", "http://a/?", "http://a?", "http://a#", "http://a/#", "http://u@a", "http://u:p@a", "http://a b", "http:// a", " http://a", "http://a ", "http://a\n", "http://a:80\n", "http://a_b", "http://a%41", "http://a\u00e9",
    "http://[::1", "http://::1", "http://[::1]x", "http://[::1]:", "http://[]", "http://[:::]", "http://[1::2::3]", "http://[::g]", "http://[1.2.3.4]", "http://[::1%eth0]", "http://[::1]/x", "http://[v1.a]", "http://[ ::1]",
    "http://999.1.1.1", "http://1.2.3.4.5", "http://256.1.1.1", "http://1.2.3.256", "http://0x100000000", "http://4294967296", "http://08", "http://a.1", "http://a.08", "http://1.2.3.4.5.",
  ];
  for (const text of invalid) assert.equal(parseBaseAddress(text), null, JSON.stringify(text));
  assert.equal(parseBindAddress("[::1]:9")?.host, "[::1]");
  assert.equal(parsePort("65535"), 65535);
  assert.equal(parsePort("65536"), null);
});

// An address the resolver accepts is one the URL parser reads back the same way.
function disagreement(text: string): string | null {
  const parts = parseBaseAddress(text);
  if (parts === null) return null;
  let url: URL;
  try {
    url = new URL(text);
  } catch {
    return `${text}: accepted here, refused by URL`;
  }
  const defaultPort = parts.scheme === "http" ? 80 : 443;
  const wantPort = parts.port === null || parts.port === defaultPort ? "" : String(parts.port);
  // A host that is an IPv4 address in some spelling is written as a dotted quad.
  const hostOk = parts.host.startsWith("[") ? url.hostname.startsWith("[") && url.hostname.endsWith("]") : url.hostname === parts.host.toLowerCase() || /^(?:[0-9]+\.){3}[0-9]+$/.test(url.hostname);
  if (url.protocol !== `${parts.scheme}:` || !hostOk || url.port !== wantPort || url.pathname !== "/" || url.search !== "" || url.hash !== "" || url.username !== "" || url.password !== "") {
    return `${text}: read as ${url.href}`;
  }
  return null;
}

test("own each base address accepted here is accepted by URL with the same scheme, host and port", () => {
  const fixed = [
    "http://a", "https://a:443/", "http://a:80", "http://[::1]:1/", "http://127.1", "http://0x7f.1", "http://0X7F000001", "http://1.2.3.4.", "http://0300.0250.0.1", "http://3com.com", "http://1a", "http://a1", "http://A.B", "http://a-b.c",
    "http://a..b", "http://.", "http://..", "http://-", "http://a.-", "http://0x", "http://0xg", "http://0x.1", "http://4294967295", "http://1.16777215", "http://[::]/", "http://[1:2:3:4:5:6:7::]", "http://[::2:3:4:5:6:7:8]",
    "http://[::ffff:0.0.0.0]", "http://[1::1.2.3.4]", "http://a:00080", "https://a:0443", "http://xn--", "http://xn--a", "http://a.xn--b", "http://XN--a", "http://xn--bcher-kva.example", "http://xn--zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz", "http://xn--9999999999999999",
  ];
  const long = [`http://${"a".repeat(64)}`, `http://${"a.".repeat(200)}a`, `http://${"a".repeat(70000)}`];
  const problems = [...fixed, ...long].map(disagreement).filter((p): p is string => p !== null);
  assert.deepEqual(problems, []);

  const random = seeded(20240611);
  const pick = (alphabet: readonly string[], most: number): string => {
    let out = "";
    for (let n = 1 + Math.floor(random() * most); n > 0; n -= 1) out += alphabet[Math.floor(random() * alphabet.length)] ?? "";
    return out;
  };
  const labels = ["a", "B", "1", "0", "08", "7", "x", "X", "0x", "f", "9", "-", ".", ".", ".", "xn--", "255", "256", "1a", "com", "0xff", "07", "099"];
  const groups = ["0", "1", "f", "F", "::", ":", ":", ".", "a", "12", "ffff", "10000", "1.2.3.4", "01", "255", "256", "g"];
  const ports = ["", "", ":80", ":443", ":1", ":65535", ":0", ":65536", ":08", ":00080"];
  const accepted = { domains: 0, v6: 0 };
  for (let n = 0; n < 40000; n += 1) {
    const host = pick(labels, 9);
    const text = `${random() < 0.5 ? "http" : "https"}://${host}${pick(ports, 1)}${random() < 0.2 ? "/" : ""}`;
    const problem = disagreement(text);
    if (parseBaseAddress(text) !== null) accepted.domains += 1;
    assert.equal(problem, null, problem ?? "");
    const v6 = `http://[${pick(groups, 10)}]${pick(ports, 1)}`;
    const problem6 = disagreement(v6);
    if (parseBaseAddress(v6) !== null) accepted.v6 += 1;
    assert.equal(problem6, null, problem6 ?? "");
  }
  assert.ok(accepted.domains > 1000 && accepted.v6 > 100, `the sweep accepted only ${JSON.stringify(accepted)}`);
});

test("own an IPv6 literal is valid here exactly when URL accepts it", () => {
  const random = seeded(7);
  const groups = ["0", "1", "f", "F", "::", ":", ":", ".", "a", "12", "ffff", "10000", "1.2.3.4", "01", "255", "256", "g", "0.0.0.0"];
  const texts = new Set<string>([...IPV6_VALID, ...IPV6_INVALID]);
  for (let n = 0; n < 40000; n += 1) {
    let text = "";
    for (let k = 1 + Math.floor(random() * 10); k > 0; k -= 1) text += groups[Math.floor(random() * groups.length)] ?? "";
    texts.add(text);
  }
  const different: string[] = [];
  for (const text of texts) {
    if (!/^[0-9A-Fa-f:.]*$/.test(text)) continue;
    let node: boolean;
    try {
      node = new URL(`http://[${text}]/`).hostname.length > 0;
    } catch {
      node = false;
    }
    if (isIPv6(text) !== node) different.push(`${JSON.stringify(text)}: here ${isIPv6(text)}, URL ${node}`);
  }
  assert.deepEqual(different, []);
});
