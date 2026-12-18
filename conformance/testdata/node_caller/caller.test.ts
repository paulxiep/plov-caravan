// Pins the caller's address check and its reading of a malformed 200. Run with
// `node --test caller.test.ts`: a local server answers with raw bytes, the caller
// runs as a child process with only its settings in the environment, and the
// test checks the one output line, the exit status and what the server saw.

import { spawn } from "node:child_process";
import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import type { IncomingMessage, Server, ServerResponse } from "node:http";
import { createServer as createTcpServer } from "node:net";
import type { AddressInfo, Server as TcpServer } from "node:net";
import { after, describe, test } from "node:test";
import assert from "node:assert/strict";
import { jsonFault } from "./strict.ts";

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

// The three rules of JSON text (wire/wire-v2.md section 3). JSON.parse, which the
// caller reads a body with afterwards, keeps the last of two equal names and
// passes half of a surrogate pair, so strict.ts checks the text first.
describe("the check of the three rules", () => {
  const nested = (levels: number, inner = "1"): string => `${"[".repeat(levels)}${inner}${"]".repeat(levels)}`;
  // Objects and arrays one inside the other, `levels` of them, the innermost holding a number.
  const mixed = (levels: number): string => {
    const opening = Array.from({ length: levels }, (_, i) => (i % 2 === 0 ? '{"a":' : "["));
    const closing = Array.from({ length: levels }, (_, i) => (i % 2 === 0 ? "}" : "]")).reverse();
    return `${opening.join("")}1${closing.join("")}`;
  };

  const faults: Record<string, string> = {
    "a name given twice": '{"a":1,"a":2}',
    "a name given twice with one value": '{"a":1,"a":1}',
    "a name given twice, one spelled with an escape": '{"a":1,"\\u0061":2}',
    "a name given twice, one escaped as a solidus": '{"a/b":1,"a\\/b":2}',
    "a name given twice, the second a pair spelled out": '{"\\ud83d\\ude00":1,"\u{1f600}":2}',
    "a name given twice in an array's object": '[{"k":1},{"k":1,"k":1}]',
    "a name given twice deep inside": '{"a":{"b":[{"c":{"d":1,"d":2}}]}}',
    "a name given twice after a name that is not": '{"a":1,"b":2,"c":3,"a":4}',
    "a name given twice, then a syntax fault": '{"a":1,"a":2,',
    "an empty name given twice": '{"":1,"":2}',
    "a high half with no low half": '"\\ud800"',
    "a high half, upper case, with no low half": '"\\uD800"',
    "a name given twice among 40": `{${Array.from({ length: 40 }, (_, i) => `"k${i}":${i}`).join(",")},"k17":0}`,
    "a low half alone": '"\\udc00"',
    "a high half before a letter": '"\\ud800a"',
    "a high half before an escape that is no low half": '"\\ud800\\u0041"',
    "the halves in the wrong order": '"\\ude00\\ud83d"',
    "a high half at the end of the string": '"abc\\ud83d"',
    "a high half before another high half": '"\\ud83d\\ud83d\\ude00"',
    "half a pair in a name": '{"k\\ud800":1}',
    "half a pair in a value deep inside": '{"a":[{"b":["\\udfff"]}]}',
    "half a pair written as itself": `"${String.fromCharCode(0xd800)}"`,
    "a low half written as itself, after a letter": `"a${String.fromCharCode(0xdc00)}"`,
    "257 arrays": nested(257),
    "257 arrays and objects": mixed(257),
    "257 arrays, the 257th empty": nested(257, ""),
    "257 arrays, then a name given twice": `{"a":1,"a":2,"b":${nested(256)}}`,
    "deeper than any stack": "[".repeat(1_000_000),
    "no text": "",
    "only space": " \n",
    "a trailing comma in an array": "[1,]",
    "a trailing comma in an object": '{"a":1,}',
    "a name without a colon": '{"a" 1}',
    "an unquoted name": "{a:1}",
    "a single quote": "{'a':1}",
    "a leading zero": "01",
    "a plus sign": "+1",
    "a bare decimal point": "1.",
    "an exponent with no digits": "1e",
    "an unknown escape": '"\\x"',
    "an escape with three digits": '"\\u123"',
    "a control character in a string": '"a\u0001b"',
    "a raw line feed in a string": '"a\nb"',
    "an unterminated string": '"abc',
    "an unterminated escape": '"abc\\',
    "content after the value": "1 2",
    "a literal that goes on": "nullx",
    "a literal in the wrong case": "True",
    "a closing bracket of the other kind": "[1}",
    "a closing brace of the other kind": '{"a":1]',
    "an object where a name is due": "{1:1}",
    "two values with no comma": "[1 2]",
    "NaN": "NaN",
  };
  for (const [what, text] of Object.entries(faults)) {
    test(`${what} is a fault`, () => {
      const fault = jsonFault(text);
      assert.equal(typeof fault, "string");
      // A fault names a place and a rule, never the text.
      assert.ok(!(fault as string).includes("abc"));
    });
  }

  const whole: Record<string, string> = {
    "256 arrays": nested(256),
    "256 arrays and objects": mixed(256),
    "255 arrays and objects": mixed(255),
    "256 arrays, the 256th empty": nested(256, ""),
    "an empty array and an empty object": '[[],{}, {"a":[]}]',
    "256 deep beside a wide array of 5000 more": `[${nested(255)}${",1".repeat(5000)}]`,
    "siblings that do not add to the depth": `{"a":${nested(255)},"b":${nested(255)}}`,
    "a name and a value with the same text": '{"a":"a","b":"b"}',
    "names that differ in case": '{"a":1,"A":2}',
    "names that differ in normalization": '{"\\u00e9":1,"e\\u0301":2}',
    "a name and the same text with a backslash": '{"\\\\u0041":1,"A":2}',
    "a name that ends in a backslash and one with two": '{"a\\\\":1,"a\\\\\\\\":2}',
    "the same name in two objects": '[{"k":1},{"k":2},{"k":{"k":3}}]',
    "the same name in an object and in the one inside it": '{"k":{"k":{"k":1}}}',
    "a true U+FFFD": '"\\ufffd"',
    "a U+FFFD written as itself": '"\ufffd"',
    "a valid pair": '"\\ud83d\\ude00"',
    "a valid pair written as itself": '"\u{1f600}"',
    "a pair as a name": '{"\\ud83d\\ude00":1}',
    "an escaped backslash before u and four digits that are not a pair": '"\\\\ud800"',
    "brackets and braces inside strings": '{"a":"]}[{","]}":"[[[[","\\"":"\\""}',
    "a string of 300 open brackets": `"${"[".repeat(300)}"`,
    "every escape": '"\\" \\\\ \\/ \\b \\f \\n \\r \\t \\u0041 \\u00e9 \\u0000"',
    "numbers of every form": "[0,-0,1,-1,1.5,-1.5e10,1E+2,1e-2,0.0,123456789012345678901234567890]",
    "the three words": "[true,false,null]",
    "space around everything": ' \t\r\n{ "a" : [ 1 , 2 ] , "b" : { } } \n',
    "a scalar": '"x"',
  };
  for (const [what, text] of Object.entries(whole)) {
    test(`${what} has no fault`, () => {
      assert.equal(jsonFault(text), undefined);
    });
  }

  test("a text with no fault is a text JSON.parse reads", () => {
    for (const text of Object.values(whole)) {
      JSON.parse(text);
    }
  });

  test("a text of 4 MiB is checked in a moment, whatever it holds", () => {
    const texts = [`"${"a".repeat(4 * 1024 * 1024)}"`, `[${'"x",'.repeat(800_000)}"x"]`, nested(256).padEnd(4 * 1024 * 1024, " ")];
    const started = Date.now();
    for (const text of texts) assert.equal(jsonFault(text), undefined);
    assert.ok(Date.now() - started < 5000, "too slow");
  });
});

// What the caller does with a 200 that breaks a rule, and with one that keeps
// them: the shared cases of the suite (every id fault-client-json-*), then the
// same rules written here.
describe("a 200 that breaks a rule is transport, one that keeps them is read as it is", () => {
  const transport200 = { outcome: "error", category: "transport", status: 200, code: "" };
  const at = (p: number): string => `http://127.0.0.1:${p}`;

  type Scripted = { id: string; status: number; body: string; expect: { category?: string; status?: number; code?: string; message?: string } };
  function scripted(): Scripted[] {
    const suite: unknown = JSON.parse(readFileSync(new URL("../../vectors/wire-v2.json", import.meta.url), "utf-8"));
    const vectors = (suite as { vectors: { id: string; method?: string; peer_fault?: { status: number; raw_body: string }; expect: Scripted["expect"] }[] }).vectors;
    return vectors
      .filter((v) => v.id.startsWith("fault-client-json-"))
      .map((v) => ({ id: v.id, status: v.peer_fault?.status ?? 0, body: v.peer_fault?.raw_body ?? "", expect: v.expect }));
  }

  const cases = scripted();
  test("the suite has its cases", () => {
    assert.ok(cases.length > 0);
    assert.ok(cases.every((c) => c.status !== 0 && c.body !== ""));
  });
  for (const shared of cases) {
    test(`the shared case ${shared.id}`, async () => {
      const result = await run(at, { status: shared.status, headers: WIRE_HEADERS, body: Buffer.from(shared.body) });
      assert.equal(result.code, 0);
      const outcome = line(result) as Record<string, unknown>;
      assert.equal(outcome["outcome"], "error");
      for (const key of ["category", "status", "code", "message"] as const) {
        const wanted = shared.expect[key];
        if (wanted !== undefined) assert.equal(outcome[key], wanted, `${shared.id}: ${key}`);
      }
      assert.deepEqual(result.requests.length, 1);
    });
  }

  const broken: Record<string, string> = {
    "ok given twice": '{"ok":true,"ok":true,"result":"x"}',
    "result given twice": '{"ok":true,"result":"x","result":"y"}',
    "error given twice": '{"ok":false,"error":{"code":"A","message":"m"},"error":{"code":"B","message":"m"}}',
    "code given twice, once escaped": '{"ok":false,"error":{"code":"A","message":"m","\\u0063ode":"B"}}',
    "a name of the result given twice": '{"ok":true,"result":{"k":1,"k":1}}',
    "a name of the details given twice": '{"ok":false,"error":{"code":"A","message":"m","details":{"k":1,"k":2}}}',
    "a repeated name, then a syntax fault": '{"ok":true,"ok":true,"result":',
    "half a pair in the result": '{"ok":true,"result":"\\ud800"}',
    "half a pair, upper case, in the result": '{"ok":true,"result":"\\uD800"}',
    "a name given twice among 40 in the result": `{"ok":true,"result":{${Array.from({ length: 40 }, (_, i) => `"k${i}":${i}`).join(",")},"k17":0}}`,
    "half a pair in a name of the result": '{"ok":true,"result":{"k\\udc00":1}}',
    "half a pair in the code": '{"ok":false,"error":{"code":"A\\ud800","message":"m"}}',
    "half a pair in the message": '{"ok":false,"error":{"code":"A","message":"\\ud800"}}',
    "half a pair in the details": '{"ok":false,"error":{"code":"A","message":"m","details":["\\ud800"]}}',
    "half a pair in a name of the envelope": '{"ok":true,"result":"x","k\\ud800":1}',
    "a result 257 deep": `{"ok":true,"result":${"[".repeat(256)}${"]".repeat(256)}}`,
    "details 257 deep": `{"ok":false,"error":{"code":"A","message":"m","details":${"[".repeat(255)}${"]".repeat(255)}}}`,
    "an envelope with its depth fault first and a repeated name last": `{"ok":true,"result":${"[".repeat(300)}${"]".repeat(300)},"ok":true}`,
  };
  for (const [what, body] of Object.entries(broken)) {
    test(`${what}: transport, status 200, one request`, async () => {
      const result = await run(at, { status: 200, headers: WIRE_HEADERS, body: Buffer.from(body) });
      assert.equal(result.code, 0);
      assert.partialDeepStrictEqual(line(result), transport200);
      assert.deepEqual(result.requests, ["POST /_caravan/rpc/Conformance/async_echo"]);
    });
  }

  test("names that differ in case and normalization, a true U+FFFD, a pair and an escaped backslash are kept apart, and kept", async () => {
    const body = '{"ok":true,"result":{"n":1,"N":2,"\\u00e9":3,"e\\u0301":4,"\\ufffd":5,"\\ud83d\\ude00":6,"\\\\ud800":7,"]}":8,"a\\\\":9,"a\\\\\\\\":10}}';
    const result = await run(at, { status: 200, headers: WIRE_HEADERS, body: Buffer.from(body) });
    assert.deepEqual(line(result), {
      outcome: "ok",
      result: { n: 1, N: 2, "\u00e9": 3, "e\u0301": 4, "\ufffd": 5, "\u{1f600}": 6, "\\ud800": 7, "]}": 8, "a\\": 9, "a\\\\": 10 },
    });
  });

  test("a result 256 deep is read, and so are details 256 deep", async () => {
    const deep = (levels: number): string => `${"[".repeat(levels)}${"]".repeat(levels)}`;
    const ok = await run(at, { status: 200, headers: WIRE_HEADERS, body: Buffer.from(`{"ok":true,"result":${deep(255)}}`) });
    assert.equal(JSON.stringify((line(ok) as { result: unknown }).result), deep(255));
    const error = await run(at, { status: 200, headers: WIRE_HEADERS, body: Buffer.from(`{"ok":false,"error":{"code":"Odd","message":"m","details":${deep(254)}}}`) });
    assert.partialDeepStrictEqual(line(error), { outcome: "error", category: "remote", status: 200, code: "Odd", message: "m" });
  });

  test("a bare surrogate written as UTF-8, and bytes that are no UTF-8 in a name, are transport", async () => {
    for (const bad of [Buffer.from([0xed, 0xa0, 0x80]), Buffer.from([0xc0, 0x80]), Buffer.from([0xff])]) {
      const body = Buffer.concat([Buffer.from('{"ok":true,"result":{"'), bad, Buffer.from('":1}}')]);
      const result = await run(at, { status: 200, headers: WIRE_HEADERS, body });
      assert.partialDeepStrictEqual(line(result), transport200);
    }
  });

  test("any other status is judged by its status: a body that breaks a rule is dropped, not repaired", async () => {
    const dropped = { code: "", message: "HTTP 400" };
    for (const body of ['{"ok":false,"error":{"code":"A","code":"B","message":"m"}}', '{"ok":false,"error":{"code":"A","message":"\\ud800"}}', `{"ok":false,"error":{"code":"A","message":"m","details":${"[".repeat(300)}`]) {
      const result = await run(at, { status: 400, headers: WIRE_HEADERS, body: Buffer.from(body) });
      assert.partialDeepStrictEqual(line(result), { outcome: "error", category: "contract", status: 400, ...dropped });
    }
    const kept = await run(at, { status: 400, headers: WIRE_HEADERS, body: Buffer.from('{"ok":false,"error":{"code":"bad-argument","message":"m"}}') });
    assert.partialDeepStrictEqual(line(kept), { outcome: "error", category: "contract", status: 400, code: "bad-argument", message: "m" });
  });
});

// Drive the unchanged caller.ts entry point against every shared non-200 call
// vector in conformance/vectors/wire-v2.json over a raw TCP fault listener and
// a live redirect target listener.
describe("every shared non-200 reply vector", () => {
  type HeaderField = { name: string; value: string };
  type PeerFault = {
    type: string;
    status: number;
    code?: string;
    message?: string;
    raw_body?: string;
    raw_body_base64?: string;
    omit_headers?: string[];
    headers?: HeaderField[];
    declared_content_length?: number;
    location?: string;
  };
  type Non200Vector = {
    id: string;
    kind: string;
    peer_fault?: PeerFault;
    expect: { outcome: string; category?: string; status?: number; code?: string; message?: string };
  };

  function loadNon200Vectors(): Non200Vector[] {
    const suite: unknown = JSON.parse(readFileSync(new URL("../../vectors/wire-v2.json", import.meta.url), "utf-8"));
    const vectors = (suite as { vectors: Non200Vector[] }).vectors;
    return vectors.filter(
      (v) =>
        v.kind === "call" &&
        v.peer_fault !== undefined &&
        typeof v.peer_fault.status === "number" &&
        v.peer_fault.status !== 0 &&
        v.peer_fault.status !== 200,
    );
  }

  const tcpServers: TcpServer[] = [];
  after(() => {
    for (const s of tcpServers) {
      s.close();
    }
  });

  async function runRawFault(fault: PeerFault): Promise<{ code: number | null; stdout: string; peerHits: number; redirectHits: number }> {
    let redirectHits = 0;
    const redirectServer = createServer((req: IncomingMessage, res: ServerResponse) => {
      redirectHits += 1;
      req.resume();
      res.writeHead(200, WIRE_HEADERS);
      res.end('{"ok":true,"result":"redirected"}');
    });
    servers.push(redirectServer);
    await new Promise<void>((resolve) => redirectServer.listen(0, "127.0.0.1", resolve));
    const redirectPort = (redirectServer.address() as AddressInfo).port;
    const redirectBase = `http://127.0.0.1:${redirectPort}`;

    let body: Buffer;
    const hdrLines: string[] = [];
    if (fault.type === "http_error") {
      body = Buffer.from(JSON.stringify({ ok: false, error: { code: fault.code ?? "", message: fault.message ?? "" } }), "utf-8");
      hdrLines.push("Content-Type: application/json");
      hdrLines.push("X-Caravan-Rpc-Version: 2");
    } else if (fault.type === "redirect") {
      body = Buffer.alloc(0);
      if (fault.location !== undefined && fault.location !== "") {
        hdrLines.push(`Location: ${fault.location.replaceAll("{redirect_url}", `${redirectBase}/target`)}`);
      }
    } else {
      body = fault.raw_body_base64 !== undefined ? Buffer.from(fault.raw_body_base64, "base64") : Buffer.from(fault.raw_body ?? "", "utf-8");
      const omit = new Set((fault.omit_headers ?? []).map((h) => h.toLowerCase()));
      const overrides = new Set((fault.headers ?? []).map((h) => h.name.toLowerCase()));
      if (!omit.has("content-type") && !overrides.has("content-type")) {
        hdrLines.push("Content-Type: application/json");
      }
      if (!omit.has("x-caravan-rpc-version") && !overrides.has("x-caravan-rpc-version")) {
        hdrLines.push("X-Caravan-Rpc-Version: 2");
      }
      for (const h of fault.headers ?? []) {
        hdrLines.push(`${h.name}: ${h.value}`);
      }
      if (fault.location !== undefined && fault.location !== "") {
        hdrLines.push(`Location: ${fault.location.replaceAll("{redirect_url}", `${redirectBase}/target`)}`);
      }
    }
    const contentLength = fault.declared_content_length !== undefined ? fault.declared_content_length : body.length;
    hdrLines.push(`Content-Length: ${contentLength}`);
    hdrLines.push("Connection: close");

    let peerHits = 0;
    const tcp = createTcpServer((socket) => {
      let buf = Buffer.alloc(0);
      let responded = false;
      const sendFault = (): void => {
        if (responded) return;
        responded = true;
        peerHits += 1;
        const head = Buffer.from(`HTTP/1.1 ${fault.status} Fault\r\n${hdrLines.join("\r\n")}\r\n\r\n`, "utf-8");
        socket.end(Buffer.concat([head, body]));
      };
      socket.on("data", (chunk: Buffer) => {
        buf = Buffer.concat([buf, chunk]);
        const sep = buf.indexOf("\r\n\r\n");
        if (sep < 0) return;
        const headerText = buf.subarray(0, sep).toString("latin1");
        const clMatch = /^content-length:\s*(\d+)\s*$/im.exec(headerText);
        const expected = clMatch !== null ? Number(clMatch[1]) : 0;
        const bodyLen = buf.length - (sep + 4);
        if (bodyLen >= expected) {
          sendFault();
        }
      });
    });
    tcpServers.push(tcp);
    await new Promise<void>((resolve) => tcp.listen(0, "127.0.0.1", resolve));
    const port = (tcp.address() as AddressInfo).port;

    const child = spawn(process.execPath, ["caller.ts"], {
      cwd: import.meta.dirname,
      env: { CARAVAN_RPC_PEER_CONFORMANCE: `http://127.0.0.1:${port}`, CARAVAN_RPC_TOKEN_CONFORMANCE: "t" },
      stdio: ["ignore", "pipe", "ignore"],
    });
    let stdout = "";
    child.stdout.setEncoding("utf-8");
    child.stdout.on("data", (chunk: string) => {
      stdout += chunk;
    });
    const code = await new Promise<number | null>((resolve) => child.on("close", resolve));
    tcp.close();
    redirectServer.close();
    return { code, stdout, peerHits, redirectHits };
  }

  const non200 = loadNon200Vectors();
  test("covers all shared non-200 call vectors", () => {
    assert.ok(non200.length >= 39, `expected at least 39 non-200 vectors, got ${non200.length}`);
  });

  for (const vec of non200) {
    test(`shared non-200 vector ${vec.id}`, async () => {
      const res = await runRawFault(vec.peer_fault!);
      assert.equal(res.code, 0, `${vec.id}: exit code`);
      assert.equal(res.peerHits, 1, `${vec.id}: expected exactly 1 request`);
      assert.equal(res.redirectHits, 0, `${vec.id}: redirect target must not be contacted`);
      assert.match(res.stdout, /^[^\n]*\n$/, `${vec.id}: single JSON line`);
      const outcome = JSON.parse(res.stdout) as Record<string, unknown>;
      assert.equal(outcome["outcome"], vec.expect.outcome, `${vec.id}: outcome`);
      if (vec.expect.category !== undefined) {
        assert.equal(outcome["category"], vec.expect.category, `${vec.id}: category`);
      }
      if (vec.expect.status !== undefined) {
        assert.equal(outcome["status"], vec.expect.status, `${vec.id}: status`);
      }
      if (vec.expect.code !== undefined) {
        assert.equal(outcome["code"], vec.expect.code, `${vec.id}: code`);
      }
      if (vec.expect.message !== undefined) {
        assert.equal(outcome["message"], vec.expect.message, `${vec.id}: message`);
      }
      if (outcome["code"] === "") {
        assert.equal(typeof outcome["message"], "string", `${vec.id}: fallback message type`);
        assert.ok([...(outcome["message"] as string)].length <= 512, `${vec.id}: fallback message exceeds 512 chars`);
      }
    });
  }
});
