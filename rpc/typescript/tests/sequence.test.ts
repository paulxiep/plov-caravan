// The `sequence` cases of the shared start-up vectors: several resolves in one
// process, in order, against its real environment. Each case runs in a fresh
// process through the public API. What the API shows of a snapshot is checked
// there: the address bound, the credential each served interface takes, and
// where each client's call goes. The snapshot itself is compared beside it,
// from a second runtime given the same steps.

import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, test } from "node:test";
import { write } from "../src/description/writer.ts";
import { App } from "./children.ts";
import { PACKAGE, REPOSITORY, cli, project, readJson } from "./support.ts";

interface Registration {
  readonly interface: string;
  readonly provided: boolean;
}
type Expected = { readonly outcome: "snapshot"; readonly snapshot: Record<string, unknown> } | { readonly outcome: "refusal"; readonly code: string; readonly names: readonly string[] };
interface Step {
  readonly environment?: Record<string, string>;
  readonly register?: readonly Registration[];
  readonly resolve?: { readonly phase: "client" | "serve"; readonly explicit?: unknown; readonly expect: Expected };
}
interface Sequence {
  readonly id: string;
  readonly runtime: string;
  readonly settings: Record<string, string>;
  readonly registrations: readonly Registration[];
  readonly steps: readonly Step[];
}

// The process: it does the steps it is given and says what it sees.
const RUNNER = `
import { client, provide, run } from "caravan-rpc";
const { createRuntime, runtimeInternals } = await import(process.argv[3] + "/runtime.js");
const { prepare } = await import(process.argv[3] + "/serving.js");
const { snapshotJson } = await import(process.argv[3] + "/resolve.js");
const { registrations, steps } = JSON.parse(process.argv[2]!);

const say = (event: string, value: unknown): void => void process.stdout.write(event + " " + JSON.stringify(value) + "\\n");
const second = createRuntime({
  settings: () => process.env,
  trace: { current: () => undefined, run: (_: unknown, fn: () => unknown) => fn() },
  equal: () => false,
  report: () => {},
});
const wagons = new Map<string, any>();
async function register(list: { interface: string; provided: boolean }[]): Promise<void> {
  for (const { interface: name, provided } of list) {
    if (!wagons.has(name)) wagons.set(name, (await import("./" + name + ".caravan.ts"))[name]);
    if (!provided) continue;
    for (const provideIt of [provide, second.provide]) provideIt(wagons.get(name), { ping: () => "ran " + name } as never);
  }
}

// Where a plain client's call goes: the request it sends, or "local".
const sent: unknown[] = [];
const original = globalThis.fetch;
globalThis.fetch = async (url: any, init: any) => {
  sent.push({ url, authorization: init.headers.Authorization ?? init.headers.authorization ?? null });
  throw new TypeError("not sent");
};
async function callees(): Promise<Record<string, unknown>> {
  const out: Record<string, unknown> = {};
  for (const [name, wagon] of wagons) {
    sent.length = 0;
    await (client(wagon) as any).ping().catch(() => {});
    out[name] = sent[0] ?? "local";
  }
  return out;
}
async function call(port: number, name: string, token: string): Promise<unknown> {
  const answer = await original("http://127.0.0.1:" + port + "/_caravan/rpc/" + name + "/ping", {
    method: "POST",
    body: '{"args":{}}',
    headers: { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2", "X-Caravan-Rpc-Interface": name + "@1.0.0", Authorization: "Bearer " + token },
  });
  return answer.status;
}

await register(registrations);
for (const step of steps) {
  if (step.environment !== undefined) {
    for (const [name, value] of Object.entries<string>(step.environment)) {
      if (value === "") delete process.env[name];
      else process.env[name] = value;
    }
  } else if (step.register !== undefined) {
    await register(step.register);
  } else if (step.resolve.phase === "client") {
    for (const wagon of wagons.values()) second.client(wagon);
    say("client", await callees());
  } else {
    try {
      say("snapshot", snapshotJson(prepare(runtimeInternals(second), { by: "role" }).snapshot));
    } catch (error) {
      say("refusal", (error as Error).message);
    }
    void run(() => {}, {
      async beforeReady(handle) {
        setImmediate(async () => {
          const tokens: string[] = JSON.parse(process.argv[4]!);
          const served = step.resolve.expect.snapshot.served as string[];
          const accepted: Record<string, string[]> = {};
          for (const name of served) {
            accepted[name] = [];
            for (const token of tokens) if ((await call(handle.port, name, token)) === 200) accepted[name].push(token);
          }
          say("served", { address: handle.address, accepted, callees: await callees() });
          process.kill(process.pid, "SIGTERM");
        });
      },
    });
    break;
  }
}
`;

/** What the API shows of a callee: a call stays in the process, or is sent to an address with a credential. */
function shown(callee: { readonly mode: string; readonly url?: string; readonly token?: { readonly from: string } | null }, name: string, settings: Record<string, string>): unknown {
  if (callee.mode === "local") return "local";
  assert.equal(callee.mode, "http");
  return { url: `${callee.url}/_caravan/rpc/${name}/ping`, authorization: callee.token == null ? null : `Bearer ${settings[callee.token.from]}` };
}

const { sequence } = readJson<{ sequence: Sequence[] }>(join(REPOSITORY, "conformance", "vectors", "startup.json"));

describe("the sequence cases", () => {
  assert.equal(sequence.length, 2);
  for (const { id, runtime, settings, registrations, steps } of sequence) {
    test(id, async () => {
      assert.equal(runtime, "process");
      const dir = project();
      const names = new Set([...registrations, ...steps.flatMap((step) => step.register ?? [])].map((r) => r.interface));
      for (const name of names) {
        const result = { kind: "string", nullable: false } as const;
        writeFileSync(join(dir, `${name}.interface.json`), write({ name, version: "1.0.0", types: new Map(), errors: new Map(), methods: [{ name: "ping", params: [], result, errors: [] }] }));
        const done = cli(dir, ["generate", `${name}.interface.json`]);
        assert.equal(done.status, 0, done.stderr);
      }
      writeFileSync(join(dir, "runner.ts"), RUNNER);
      // Every credential the environment ever holds is tried.
      const tokens = [settings, ...steps.map((step) => step.environment ?? {})].flatMap((env) => Object.entries(env).flatMap(([name, value]) => (/TOKEN|SECRET/.test(name) && value !== "" ? [value] : [])));
      const app = new App(dir, "runner.ts", settings, [JSON.stringify({ registrations, steps }), join(PACKAGE, "dist"), JSON.stringify(tokens)]);
      const ended = await app.end(20_000);
      const said = (event: string): any[] => app.lines.filter((line) => line.startsWith(`${event} `)).map((line) => JSON.parse(line.slice(event.length + 1)));

      const resolves = steps.flatMap((step) => step.resolve ?? []);
      const clients = said("client");
      for (const { phase, explicit, expect } of resolves) {
        assert.equal(explicit, undefined);
        if (expect.outcome === "refusal") {
          const line = `caravan-rpc: refused: ${expect.code}: ${expect.names.join(",")}`;
          assert.equal(phase, "serve");
          assert.deepStrictEqual(said("refusal"), [line]);
          assert.deepStrictEqual(ended, { code: 2, signal: null });
          assert.equal(app.stderr, `${line}\n`);
          continue;
        }
        const callees = expect.snapshot["callees"] as Record<string, Parameters<typeof shown>[0]>;
        const goes = Object.fromEntries(Object.entries(callees).map(([name, callee]) => [name, shown(callee, name, settings)]));
        if (phase === "client") {
          assert.deepStrictEqual(clients.shift(), goes);
          continue;
        }
        const [snapshot] = said("snapshot");
        for (const [key, value] of Object.entries(expect.snapshot)) assert.deepStrictEqual(snapshot[key], value, key);
        const { address } = expect.snapshot["bind"] as { address: string };
        const { served } = expect.snapshot["auth"] as { served: Record<string, { from: string }> };
        assert.deepStrictEqual(said("served"), [{ address, accepted: Object.fromEntries(Object.entries(served).map(([name, { from }]) => [name, [settings[from]]])), callees: goes }]);
        assert.deepStrictEqual(ended, { code: 0, signal: null });
        assert.equal(app.stderr, "");
      }
      assert.deepStrictEqual(clients, []);
    });
  }
});
