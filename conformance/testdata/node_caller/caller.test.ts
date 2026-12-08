// Pins the caller's address check and its reading of a malformed 200. Run with
// `node --test caller.test.ts`: a local server answers with raw bytes, the caller
// runs as a child process with only its settings in the environment, and the
// test checks the one output line, the exit status and what the server saw.

import { spawn } from "node:child_process";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import type { IncomingMessage, Server, ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { after, describe, test } from "node:test";
import assert from "node:assert/strict";

type Reply = { status: number; headers: Record<string, string>; body: Buffer };
type Run = { code: number | null; stdout: string; requests: string[] };

const WIRE_HEADERS = { "Content-Type": "application/json", "X-Caravan-Rpc-Version": "2" };

function ok(result: string): Reply {
  return { status: 200, headers: WIRE_HEADERS, body: Buffer.from(JSON.stringify({ ok: true, result })) };
}

// The raw body of a W1 vector's scripted peer response, read by vector id.
function vectorBody(id: string): string {
  const suite: unknown = JSON.parse(readFileSync(new URL("../../vectors/wire-v2.json", import.meta.url), "utf-8"));
  const vectors = typeof suite === "object" && suite !== null ? (suite as { vectors?: unknown }).vectors : undefined;
  assert.ok(Array.isArray(vectors));
  const vector: unknown = vectors.find((v: unknown) => typeof v === "object" && v !== null && (v as { id?: unknown }).id === id);
  const fault = (vector as { peer_fault?: { raw_body?: unknown } } | undefined)?.peer_fault;
  assert.equal(typeof fault?.raw_body, "string", `vector ${id} has a raw_body`);
  return fault?.raw_body as string;
}

const servers: Server[] = [];
after(() => {
  for (const server of servers) {
    server.close();
  }
});

// Starts a server that records request targets and answers with `reply`, then
// runs the caller against `address(port)`.
async function run(address: (port: number) => string, reply: Reply): Promise<Run> {
  const requests: string[] = [];
  const server = createServer((req: IncomingMessage, res: ServerResponse) => {
    requests.push(`${req.method ?? ""} ${req.url ?? ""}`);
    req.resume();
    res.writeHead(reply.status, reply.headers);
    res.end(reply.body);
  });
  servers.push(server);
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const port = (server.address() as AddressInfo).port;
  const child = spawn(process.execPath, ["caller.ts"], {
    cwd: import.meta.dirname,
    env: { CARAVAN_RPC_PEER_CONFORMANCE: address(port), CARAVAN_RPC_TOKEN_CONFORMANCE: "t" },
    stdio: ["ignore", "pipe", "ignore"],
  });
  let stdout = "";
  child.stdout.setEncoding("utf-8");
  child.stdout.on("data", (chunk: string) => {
    stdout += chunk;
  });
  const code = await new Promise<number | null>((resolve) => child.on("close", resolve));
  return { code, stdout, requests };
}

function line(result: Run): unknown {
  assert.match(result.stdout, /^[^\n]*\n$/, "exactly one line");
  return JSON.parse(result.stdout);
}

describe("address", () => {
  test("a trailing slash is dropped and the wire path is reached", async () => {
    const result = await run((p) => `http://127.0.0.1:${p}/`, ok("pong"));
    assert.equal(result.code, 0);
    assert.deepEqual(line(result), { outcome: "ok", result: "pong" });
    assert.deepEqual(result.requests, ["POST /_caravan/rpc/Conformance/async_echo"]);
  });

  const invalid: Record<string, (p: number) => string> = {
    "a backslash path": (p) => `http://127.0.0.1:${p}\\nested`,
    "a newline": (p) => `http://127.0.0.1:${p}\nnested`,
    "port 0": () => "http://127.0.0.1:0",
    "port 65536": () => "http://127.0.0.1:65536",
    "a six digit port": () => "http://127.0.0.1:000080",
    "an empty port": () => "http://127.0.0.1:",
    "a bracketed host that is not IPv6": () => "http://[1:2]:80",
    "a bracketed host with other characters": () => "http://[zz::1]:80",
    "userinfo": (p) => `http://user:pw@127.0.0.1:${p}`,
    "a path": (p) => `http://127.0.0.1:${p}/nested`,
    "a query": (p) => `http://127.0.0.1:${p}?a=1`,
    "a fragment": (p) => `http://127.0.0.1:${p}#f`,
    "another scheme": (p) => `ftp://127.0.0.1:${p}`,
  };
  for (const [name, address] of Object.entries(invalid)) {
    test(`${name} exits 2 and sends no request`, async () => {
      const result = await run(address, ok("pong"));
      assert.equal(result.code, 2);
      assert.equal(result.stdout, "");
      assert.deepEqual(result.requests, []);
    });
  }
});

describe("a malformed 200 is transport", () => {
  const transport200 = { outcome: "error", category: "transport", status: 200, code: "" };

  test("a number outside the finite range (W1 number-overflow vector)", async () => {
    const body = Buffer.from(vectorBody("fault-client-200-error-details-number-overflow"));
    const result = await run((p) => `http://127.0.0.1:${p}`, { status: 200, headers: WIRE_HEADERS, body });
    assert.equal(result.code, 0);
    assert.partialDeepStrictEqual(line(result), transport200);
  });

  test("invalid UTF-8 inside a result", async () => {
    const body = Buffer.concat([Buffer.from('{"ok":true,"result":"'), Buffer.from([0xff, 0xfe]), Buffer.from('"}')]);
    const result = await run((p) => `http://127.0.0.1:${p}`, { status: 200, headers: WIRE_HEADERS, body });
    assert.equal(result.code, 0);
    assert.partialDeepStrictEqual(line(result), transport200);
  });
});
