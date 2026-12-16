// Conformance client driver for the TypeScript SDK (wire/wire-v2.md §7), as an
// author uses it: a caller generated from a description, called by method name
// with typed arguments through what caravan-rpc exports.
//
//   node client_driver.ts --caller-dir callers/<version> --target-url <url> --vectors <file> [--skip-faults] [--skip-forward]
//
// --caller-dir names one of the generated callers beside this file, whose
// identity is built in. Only that module is loaded: two modules of one
// interface would be two wagons, which the start-up checks refuse. Each call
// is typed by the newest caller, whose methods take every argument the older
// ones do; a vector passes only the arguments its version has. The vector's
// JSON and the typed values are converted here, by a few lines of its own.

import { readFileSync } from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { client, type ClientOptions, RpcAuthError, RpcContractError, RpcDeclaredError, RpcRemoteError, RpcTransportError, withTraceContext } from "caravan-rpc";
import type { BinaryRecord, Conformance, Mode } from "./callers/1.3.0/conformance-1.3.0.caravan.ts";

async function connect(version: string, options: ClientOptions): Promise<Conformance> {
  switch (version) {
    case "1.1.0":
      return client((await import("./callers/1.1.0/conformance-1.1.0.caravan.ts")).Conformance, options);
    case "1.2.0":
      return client((await import("./callers/1.2.0/conformance-1.2.0.caravan.ts")).Conformance, options);
    case "1.3.0":
      return client((await import("./callers/1.3.0/conformance-1.3.0.caravan.ts")).Conformance, options);
    default:
      throw new Error(`no generated caller for ${version}`);
  }
}

interface Vector {
  readonly id: string;
  readonly kind: string;
  readonly method: string;
  readonly args?: Readonly<Record<string, unknown>>;
  readonly omit_args?: readonly string[];
  readonly token?: string | null;
  readonly timeout_ms?: number | null;
  readonly trace?: { readonly traceparent?: string; readonly tracestate?: string } | null;
  readonly peer_fault?: unknown;
  readonly requires_forward_peer?: boolean;
}

interface Suite {
  readonly sharedToken: string;
  readonly vectors: readonly Vector[];
}

type Args = Readonly<Record<string, unknown>>;

const bytes = (value: unknown): Uint8Array => Buffer.from(value as string, "base64");
const record = (value: unknown): BinaryRecord => {
  const r = value as Args;
  return { name: r["name"] as string, payload: bytes(r["payload"]), ...("note" in r ? { note: r["note"] as string | null } : {}) };
};
// An argument the vector leaves out stays out of the call.
const given = <T extends object>(args: T): T => Object.fromEntries(Object.entries(args).filter(([, v]) => v !== undefined)) as T;

const CALLS: Readonly<Record<string, (c: Conformance, a: Args) => Promise<unknown>>> = {
  ping: (c) => c.ping(),
  echo_scalars: (c, a) =>
    c.echoScalars({ s: a["s"] as string, n: a["n"] as number, f: a["f"] as number, flag: a["flag"] as boolean, maybe: a["maybe"] as string | null }),
  echo_optional: (c, a) =>
    c.echoOptional(given({ req: a["req"] as string, label: a["label"] as string | undefined, tag: a["tag"] as string | null | undefined, count: a["count"] as number | undefined })),
  echo_bytes: (c, a) => c.echoBytes({ data: bytes(a["data"]) }),
  echo_collections: (c, a) =>
    c.echoCollections({ items: a["items"] as string[], counts: a["counts"] as Record<string, number>, mode: a["mode"] as Mode, record: record(a["record"]) }),
  fail_logical: (c, a) => c.failLogical(given({ code: a["code"] as string, message: a["message"] as string, withDetails: a["with_details"] as boolean | undefined })),
  async_echo: (c, a) => c.asyncEcho(given({ text: a["text"] as string, delayMs: a["delay_ms"] as number | undefined, suffix: a["suffix"] as string | undefined })),
  echo_trace: (c, a) => c.echoTrace(given({ forward: a["forward"] as boolean | undefined, text: a["text"] as string | undefined })),
};

// Typed values back to the vector's JSON: bytes as padded base64; struct fields of Conformance are one word, the same in code and on the wire.
const json = (value: unknown): string => JSON.stringify(value, (_key, v: unknown) => (v instanceof Uint8Array ? Buffer.from(v).toString("base64") : v));

function failure(id: string, error: unknown): Record<string, unknown> {
  const line = (category: string, status: number, code: string, message: string): Record<string, unknown> => ({
    id,
    outcome: "error",
    category,
    status,
    code,
    message,
    details: null,
  });
  if (error instanceof RpcRemoteError) {
    return { ...line("remote", 200, error.code, error.message), details: error.details ?? null, declared: error instanceof RpcDeclaredError };
  }
  if (error instanceof RpcAuthError) return line("auth", error.status, error.code, error.message);
  if (error instanceof RpcContractError) return line("contract", error.status, error.code, error.message);
  if (error instanceof RpcTransportError) return line("transport", error.status, error.code, error.message);
  return line("transport", 0, "", error instanceof Error ? error.message : String(error));
}

async function run(version: string, targetUrl: string, sharedToken: string, vector: Vector): Promise<Record<string, unknown>> {
  const call = CALLS[vector.method];
  if (call === undefined) throw new Error(`${vector.id}: unknown method ${vector.method}`);
  const omitted = new Set(vector.omit_args ?? []);
  const args = Object.fromEntries(Object.entries(vector.args ?? {}).filter(([name]) => !omitted.has(name)));
  const timeoutMs = vector.timeout_ms !== undefined && vector.timeout_ms !== null && vector.timeout_ms > 0 ? vector.timeout_ms : 30000;
  const token = vector.token ?? sharedToken;
  const conformance = await connect(version, { url: targetUrl, token, timeoutMs });
  const trace = { traceparent: vector.trace?.traceparent ?? "", tracestate: vector.trace?.tracestate ?? "" };
  try {
    const result = await withTraceContext(trace, () => call(conformance, args));
    return { id: vector.id, outcome: "ok", result: JSON.parse(json(result ?? null)) as unknown };
  } catch (error) {
    return failure(vector.id, error);
  }
}

const { values } = parseArgs({
  options: {
    "caller-dir": { type: "string" },
    "target-url": { type: "string" },
    vectors: { type: "string" },
    "skip-faults": { type: "boolean", default: false },
    "skip-forward": { type: "boolean", default: false },
  },
});
const callerDir = values["caller-dir"];
const targetUrl = values["target-url"];
const vectorsPath = values.vectors;
if (callerDir === undefined || targetUrl === undefined || vectorsPath === undefined) {
  console.error("usage: client_driver.ts --caller-dir <dir> --target-url <url> --vectors <file> [--skip-faults] [--skip-forward]");
  process.exit(2);
}
const version = basename(resolve(callerDir));
if (resolve(callerDir) !== join(dirname(fileURLToPath(import.meta.url)), "callers", version)) {
  console.error(`--caller-dir ${callerDir} is not one of the generated callers beside this driver`);
  process.exit(2);
}
const suite = JSON.parse(readFileSync(vectorsPath, "utf8")) as Suite;
for (const vector of suite.vectors) {
  if (vector.kind !== "call") continue;
  if (values["skip-faults"] && vector.peer_fault !== undefined && vector.peer_fault !== null) continue;
  if (values["skip-forward"] && vector.requires_forward_peer === true) continue;
  process.stdout.write(`${JSON.stringify(await run(version, targetUrl, suite.sharedToken, vector))}\n`);
}
