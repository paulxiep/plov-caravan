// Checks that the Orders application (orders/) gives the same answers however
// its processes are arranged, and that they were arranged as stated.
//
//   node topology.ts same-build <name> <dir> <entry> [--omits-defaults]
//       One project, started with different settings only: as one process with
//       no role; as one that also serves Billing (main+serve:Billing); as two,
//       the second with the role serve:Billing; as Orders alone, after that
//       second process was stopped; beside one that was frozen; beside one
//       whose answers are lost on the way back; behind a proxy that answers
//       with an error code of Billing's in its place; and as one process again.
//   node topology.ts separate-roots <name> <caller dir> <entry> <provider dir> <entry> [<path>] [--omits-defaults]
//       Two projects, no role: as two processes, then Orders alone. <path> is a
//       route of the provider's own application, which must answer 200.
//
// --omits-defaults: Orders leaves out of a call what its own request does not
// give, and each call must reach the relay with exactly the arguments that
// REQUESTS states. Without it an explicit empty signature passes too, since
// Billing answers the same.
//
// An entry whose name ends as a JavaScript or TypeScript file is run by Node.
// Any other is started directly, in any language, and prints on its standard
// output what cannot be observed from outside it:
//
//   orders-rpc: POST trace=<32 hex digits>       for each HTTP attempt, before it connects
//   billing: <method> trace=<32 hex digits>      for each execution
//
// Node applications print the second; observe.ts records what they send and receive.
//
// Answers. Each arrangement whose provider answers must give the status, the
// content type and the JSON value that REQUESTS states: a field that is extra,
// missing or null is a difference, the order of the fields is not, since a
// result from another process has them in the description's order. In every
// arrangement where Billing's answer does not arrive, each answer must be
// Orders' own 502, also when Billing ran, and also when what arrives instead
// looks like an error Billing declares.
//
// Arrangement. Equal answers would also come from a call that never left the
// caller, and a 502 from one that was sent twice. So for each request, by its
// trace id, this counts the executions in each process and the HTTP attempts
// of Orders. Both are what the application says of itself, so something outside
// it must agree. Between two processes that is a relay, which records on its
// own which requests arrive, and what Billing answered. Where nothing is to
// leave Orders, and where nothing listens any more, it is the kernel, which
// counts every connection opened, also one that is refused: nothing else in
// this network namespace may open any meanwhile. That is Linux only. Only the
// executions remain what the provider says, by the line it prints first.
//
// Deadline. When Billing is frozen, the relay also measures how long Orders
// holds each connection before it gives the call up. That is the call's own
// time, without what the application adds before and after, and a deadline that
// is doubled fails it. The time of the whole answer has a window of its own.
//
// Build. The files of the projects, and of the caravan-rpc package installed
// in each, are compared by SHA-256 before the first run and after the last.
//
// The processes started here are killed when this program ends, also by an
// error or by SIGINT, SIGTERM, SIGHUP or SIGQUIT. A SIGKILL it cannot handle:
// that one leaves them. A failure prints what each process said.

import { type ChildProcess, spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { existsSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import {
  createServer as createHttpServer,
  type IncomingHttpHeaders,
  type IncomingMessage,
  request as httpRequest,
  type Server as HttpServer,
  type ServerResponse,
} from "node:http";
import { connect, createServer, type Socket } from "node:net";
import { constants, tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { buffer } from "node:stream/consumers";
import { isDeepStrictEqual } from "node:util";
import type { HttpEvent } from "./observe.ts";

const LIMIT_MS = 20_000;
/** The deadline Orders is given for a frozen provider; far from the SDK's own 30 seconds and from LIMIT_MS. */
const DEADLINE_MS = 1_000;
const OMITS_DEFAULTS = process.argv.includes("--omits-defaults");
const TOKEN = "topology-token";
const INTERFACE = "Billing@2.0.0";
const SIGNATURE = Uint8Array.from({ length: 256 }, (_, value) => value);

interface Answer {
  readonly status: number;
  readonly type: string | null;
  /** The JSON value of the body. */
  readonly value: unknown;
}

interface Request {
  readonly path: string;
  /** The method of Billing it leads to. */
  readonly calls: "charge" | "refund";
  /** The arguments of that call on the wire, when Orders leaves out what this request does not give. */
  readonly args: Readonly<Record<string, unknown>>;
  readonly send?: Uint8Array<ArrayBuffer>;
  readonly answer: Answer;
}

const json = (status: number, value: unknown): Answer => ({ status, type: "application/json", value });

/** The error Billing declares for a charge above the customer's limit. */
const DECLINED = { code: "CardDeclined", message: "the card was declined", details: { reason: "c2 may spend 10000 cents" } };

// What is asked of every arrangement, in this order, each time of new processes.
const REQUESTS: readonly Request[] = [
  {
    path: "/charges?customer=c1&amount=250",
    calls: "charge",
    args: { customer_id: "c1", amount_cents: 250 },
    answer: json(200, { id: "EUR-1", amountCents: 250 }),
  },
  {
    path: "/charges?customer=c1&amount=900&currency=USD",
    calls: "charge",
    args: { customer_id: "c1", amount_cents: 900, currency: "USD", signature: SIGNATURE.toBase64() },
    send: SIGNATURE,
    answer: json(200, { id: "USD-2", amountCents: 900, document: SIGNATURE.toBase64() }),
  },
  {
    path: "/charges?customer=c2&amount=20000",
    calls: "charge",
    args: { customer_id: "c2", amount_cents: 20_000 },
    answer: json(402, { error: DECLINED.code, message: DECLINED.message, details: DECLINED.details }),
  },
  { path: "/refunds?receipt=EUR-1", calls: "refund", args: { receipt_id: "EUR-1" }, answer: json(200, { refunded: "EUR-1" }) },
  { path: "/refunds?receipt=EUR-1", calls: "refund", args: { receipt_id: "EUR-1" }, answer: json(404, { error: "NotFound", message: "no such receipt" }) },
];
const ANSWERS = REQUESTS.map(({ answer }) => answer);
const UNAVAILABLE = REQUESTS.map(() => json(502, { error: "Billing is unavailable" }));

function check(condition: boolean, what: string): asserts condition {
  if (!condition) throw new Error(what);
}

// ----- Processes -----

interface Root {
  readonly dir: string;
  readonly entry: string;
}

type Settings = Readonly<Record<string, string>>;

class Program {
  static readonly all: Program[] = [];
  readonly name: string;
  readonly isNode: boolean;
  readonly child: ChildProcess;
  readonly ended: Promise<void>;
  output = "";
  errors = "";
  over = false;

  constructor(name: string, { dir, entry }: Root, settings: Settings) {
    this.name = name;
    this.isNode = /\.(?:[cm]?js|ts)$/.test(entry);
    this.child = this.isNode
      ? spawn(process.execPath, ["--import", join(import.meta.dirname, "observe.ts"), entry], {
          cwd: dir,
          // Nothing of this process's own settings but what finds programs.
          env: { PATH: process.env["PATH"], TOPOLOGY_EVENTS: events, ...settings },
          stdio: ["ignore", "pipe", "pipe"],
        })
      : spawn(resolve(dir, entry), [], {
          cwd: dir,
          env: { PATH: process.env["PATH"], ...settings },
          stdio: ["ignore", "pipe", "pipe"],
        });
    this.child.stdout!.setEncoding("utf8").on("data", (chunk: string) => (this.output += chunk));
    this.child.stderr!.setEncoding("utf8").on("data", (chunk: string) => (this.errors += chunk));
    this.ended = new Promise((done) => {
      const end = (): void => {
        this.over = true;
        done();
      };
      this.child.on("close", end).on("error", (error) => {
        this.errors += String(error);
        end();
      });
    });
    Program.all.push(this);
  }

  /** Waits until `ready` gives true. */
  async until(ready: () => Promise<boolean>): Promise<void> {
    const deadline = Date.now() + LIMIT_MS;
    while (!(await ready().catch(() => false))) {
      check(!this.over, `${this.name} ended before it was ready`);
      check(Date.now() < deadline, `${this.name} is not ready after ${LIMIT_MS} ms`);
      await sleep(20);
    }
  }

  /** Sends `signal` and waits for the end, after which everything it printed has been read. */
  async stop(signal: "SIGTERM" | "SIGKILL" = "SIGTERM"): Promise<void> {
    check(!this.over, `${this.name} ended by itself`);
    this.child.kill(signal);
    const deadline = Date.now() + LIMIT_MS;
    while (!this.over && Date.now() < deadline) await sleep(20);
    check(this.over, `${this.name} is still running ${LIMIT_MS} ms after ${signal}`);
  }

  /** Stops it as a server of the SDK or of the mounting application stops: with status 0. */
  async stopServing(): Promise<void> {
    await this.stop();
    const { exitCode, signalCode } = this.child;
    check(exitCode === 0, `SIGTERM ends ${this.name} with ${exitCode ?? signalCode}, not with status 0`);
  }

  /** How often the provider ran here: in all, or for the request of one trace. */
  runs(trace?: string): number {
    return this.output.split("\n").filter((line) => line.startsWith("billing: ") && (trace === undefined || line.endsWith(` trace=${trace}`))).length;
  }

  /** The requests this process sent or received: all, or those of one trace. */
  requests(kind: HttpEvent["kind"], trace?: string): number {
    if (!this.isNode) {
      check(kind === "sent", `${this.name} logs the requests it sends, not those it receives`);
      const sent = this.output.split("\n").filter((line) => line.startsWith("orders-rpc: "));
      for (const line of sent) {
        check(/^orders-rpc: POST trace=[0-9a-f]{32}$/.test(line), `${this.name} logged ${JSON.stringify(line)}, not "orders-rpc: POST trace=<32 hex digits>"`);
      }
      return trace === undefined ? sent.length : sent.filter((line) => line.endsWith(` trace=${trace}`)).length;
    }
    return readFileSync(events, "utf8")
      .split("\n")
      .filter((line) => line !== "")
      .map((line) => JSON.parse(line) as HttpEvent)
      .filter((event) => event.pid === this.child.pid && event.kind === kind && (trace === undefined || event.traceparent.split("-")[1] === trace)).length;
  }
}

/** What a provider answered a relay. */
interface Reply {
  readonly status: number;
  readonly headers: IncomingHttpHeaders;
  readonly body: Buffer;
}

/** A request that reached a relay. */
interface RelayEvent {
  readonly method: string;
  readonly path: string;
  readonly trace: string;
  readonly iface: string;
  /** The milliseconds from its arrival until it was answered whole or the caller's connection ended. */
  readonly held: Promise<number>;
  /** Its body, once it came whole. */
  body?: Buffer;
  /** The provider's whole answer, once the relay has taken it. */
  reply?: Reply;
}

/** What a relay does with a request, once it has recorded it in `event` and read its body. */
type Answering = (event: RelayEvent, request: IncomingMessage, response: ServerResponse) => Promise<void>;

/** Sends `request`, whose body was read, on to a port and takes the whole answer. */
function takeReply(request: IncomingMessage, body: Buffer | undefined, port: number): Promise<Reply> {
  return new Promise((done, failed) => {
    const { method = "GET", url: path = "/", headers } = request;
    const upstream = httpRequest({ host: "127.0.0.1", port, method, path, headers }, (answer) => {
      buffer(answer).then((body) => done({ status: answer.statusCode ?? 502, headers: answer.headers, body }), failed);
    });
    upstream.on("error", failed);
    request.on("aborted", () => upstream.destroy());
    upstream.end(body);
  });
}

/** Passes each request on to `port`, and the answer back. */
const forwardTo =
  (port: number): Answering =>
  async (event, request, response) => {
    event.reply = await takeReply(request, event.body, port);
    response.writeHead(event.reply.status, event.reply.headers).end(event.reply.body);
  };

/** Passes each request on to `port` and takes the whole answer, then breaks the caller's connection before a byte of it. */
const dropReplyOf =
  (port: number): Answering =>
  async (event, request, response) => {
    event.reply = await takeReply(request, event.body, port);
    response.destroy();
  };

/**
 * Passes nothing on. Answers as a proxy might that is not a server of the SDK: the body is a well-formed
 * error envelope with a code Billing declares, but the status is not 200 and no header names the wire version.
 */
const spuriousCode: Answering = async (_event, _request, response) => {
  const body = JSON.stringify({ ok: false, error: DECLINED });
  response.writeHead(503, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(body) }).end(body);
};

function header(request: IncomingMessage, name: string): string {
  const value = request.headers[name];
  if (typeof value === "string") return value;
  return Array.isArray(value) ? value.join(", ") : "";
}

/** An HTTP relay in front of a provider: records what reaches it, whatever the two processes say of themselves. */
class Relay {
  readonly port: number;
  private readonly server: HttpServer;
  private readonly sockets: Set<Socket>;
  private readonly seen: RelayEvent[];

  private constructor(server: HttpServer, port: number, sockets: Set<Socket>, seen: RelayEvent[]) {
    this.server = server;
    this.port = port;
    this.sockets = sockets;
    this.seen = seen;
  }

  static async start(answering: Answering): Promise<Relay> {
    const sockets = new Set<Socket>();
    const seen: RelayEvent[] = [];
    const server = createHttpServer((request, response) => {
      const arrived = performance.now();
      // Recorded when the headers arrive, before any answer, so that a call to a frozen provider counts.
      const event: RelayEvent = {
        method: request.method ?? "",
        path: request.url ?? "",
        trace: header(request, "traceparent").split("-")[1] ?? "",
        iface: header(request, "x-caravan-rpc-interface"),
        held: new Promise((done) => response.on("close", () => done(performance.now() - arrived))),
      };
      seen.push(event);
      const answer = async (): Promise<void> => {
        event.body = await buffer(request);
        await answering(event, request, response);
      };
      // The provider cannot be reached, or the caller has gone.
      answer().catch(() => {
        if (!response.headersSent) response.writeHead(502);
        response.end();
      });
    });
    server.on("connection", (socket) => {
      sockets.add(socket);
      socket.on("close", () => sockets.delete(socket));
    });
    await new Promise<void>((done, failed) => server.on("error", failed).listen(0, "127.0.0.1", done));
    const port = (server.address() as { readonly port: number }).port;
    return new Relay(server, port, sockets, seen);
  }

  /** The requests that arrived: all, or those of one trace. */
  requests(trace?: string): readonly RelayEvent[] {
    return this.seen.filter((event) => trace === undefined || event.trace === trace);
  }

  /** Breaks its connections and takes no more. Closing it again does nothing. */
  async close(): Promise<void> {
    for (const socket of this.sockets) socket.destroy();
    await new Promise<void>((done) => this.server.close(() => done()));
  }
}

const sleep = (ms: number): Promise<void> => new Promise((done) => setTimeout(done, ms));

/** Two ports nothing listens on. */
async function freePorts(): Promise<[number, number]> {
  const servers = [createServer(), createServer()];
  const ports: number[] = [];
  for (const server of servers) {
    await new Promise<void>((done, failed) => server.on("error", failed).listen(0, done));
    ports.push((server.address() as { readonly port: number }).port);
  }
  for (const server of servers) await new Promise((done) => server.close(done));
  return [ports[0]!, ports[1]!];
}

// Orders has no health route, and a request for one would be counted.
const listens = (port: number) => (): Promise<boolean> =>
  new Promise((done) => {
    const socket = connect(port, "127.0.0.1");
    socket.on("connect", () => done(true)).on("error", () => done(false)).on("connect", () => socket.destroy());
  });

const get = (port: number, path: string): Promise<Response> => fetch(`http://127.0.0.1:${port}${path}`, { signal: AbortSignal.timeout(LIMIT_MS) });
const healthy = (port: number) => async (): Promise<boolean> => (await get(port, "/_caravan/health")).status === 200;

// ----- Asking -----

interface Asked {
  readonly path: string;
  /** The method of Billing it leads to. */
  readonly calls: Request["calls"];
  /** The arguments of that call, when Orders leaves out what the request does not give. */
  readonly args: Request["args"];
  readonly trace: string;
  readonly answer: Answer;
  readonly ms: number;
  /** The connections others than this program opened meanwhile; says nothing when several are asked at once. */
  readonly opened: number;
}

/**
 * How many TCP connections were opened in this network namespace so far, as the kernel counts them: every attempt, also
 * one that is refused, by any process. What is started here opens none of its own accord.
 */
function opened(): number {
  const [names, values] = readFileSync("/proc/net/snmp", "utf8").split("\n").filter((line) => line.startsWith("Tcp: ")).map((line) => line.split(" "));
  const count = Number(values?.[names?.indexOf("ActiveOpens") ?? -1]);
  check(Number.isInteger(count), "the kernel does not say how many connections were opened");
  return count;
}

/** Sends one request to Orders, with a trace of its own, on a connection of its own. */
async function ask(port: number, { path, calls, args, send }: Request): Promise<Asked> {
  const trace = randomBytes(16).toString("hex");
  const before = opened();
  const began = performance.now();
  const response = await new Promise<IncomingMessage>((done, failed) => {
    httpRequest({
      host: "127.0.0.1",
      port,
      path,
      method: "POST",
      headers: { traceparent: `00-${trace}-${randomBytes(8).toString("hex")}-01` },
      agent: false,
      signal: AbortSignal.timeout(LIMIT_MS),
    }, done).on("error", failed).end(send);
  });
  const body = (await buffer(response)).toString("utf8");
  const ms = performance.now() - began;
  let value: unknown;
  try {
    value = JSON.parse(body);
  } catch {
    value = `not JSON: ${body}`;
  }
  const answer = { status: response.statusCode ?? 0, type: response.headers["content-type"] ?? null, value };
  return { path, calls, args, trace, answer, ms, opened: opened() - before - 1 };
}

/** Sends every request, one after the other: a refund is of a charge made before. */
async function askAll(port: number): Promise<Asked[]> {
  const asked: Asked[] = [];
  for (const request of REQUESTS) asked.push(await ask(port, request));
  return asked;
}

function sameAnswers(run: string, asked: readonly Asked[], expected: readonly Answer[]): void {
  for (const [i, { path, answer }] of asked.entries()) {
    check(isDeepStrictEqual(answer, expected[i]), `${run}: ${path} gives\n  ${JSON.stringify(answer)}\nnot\n  ${JSON.stringify(expected[i])}`);
  }
}

/** Checks that each request led to `count` of something. */
function each(run: string, asked: readonly Asked[], what: string, count: number, of: (trace: string) => number): void {
  for (const { path, trace } of asked) check(of(trace) === count, `${run}: for ${path}, ${what} ${of(trace)} time(s), not ${count}`);
}

/** Checks a process's totals, so that nothing ran or was sent under another trace, or none. */
function inAll(program: Program, { runs, sent }: { readonly runs: number; readonly sent?: number }): void {
  check(program.runs() === runs, `the provider ran in ${program.name} ${program.runs()} time(s) in all, not ${runs}`);
  if (sent !== undefined) {
    check(program.requests("sent") === sent, `${program.name} sent ${program.requests("sent")} request(s) in all, not ${sent}`);
  }
}

/**
 * Checks that while each request was answered the others opened `count` connections, and that `all` opened, from before the
 * first request until after the last answer, are no more. For requests asked one after the other, with no relay in between.
 */
function kernelCounted(run: string, asked: readonly Asked[], count: 0 | 1, all: number): void {
  for (const { path, opened } of asked) check(opened === count, `${run}: for ${path}, the kernel counted ${opened} connection(s) opened, not ${count}`);
  const expected = asked.length * (count + 1);
  check(all === expected, `${run}: the kernel counted ${all} connection(s) opened in all, not ${expected}, of which ${asked.length} to ask`);
}

// ----- The arrangements -----

/** Checks that every call ran in `orders`, which sent nothing. */
function ranLocally(run: string, asked: readonly Asked[], orders: Program, extraRuns = 0): void {
  if (orders.isNode) {
    each(run, asked, "the Orders process received the request", 1, (trace) => orders.requests("received", trace));
  }
  each(run, asked, "the provider ran in the Orders process", 1, (trace) => orders.runs(trace));
  inAll(orders, { runs: asked.length + extraRuns, sent: 0 });
  sameAnswers(run, asked, ANSWERS);
}

/** Checks that every call was sent once and did not run in `orders`. */
function sentOnce(run: string, asked: readonly Asked[], orders: Program): void {
  each(run, asked, "the provider ran in the Orders process", 0, (trace) => orders.runs(trace));
  each(run, asked, "Orders attempted HTTP", 1, (trace) => orders.requests("sent", trace));
}

/** Checks that every call was sent once, failed, and did not run in `orders`. */
function failedAfterSending(run: string, asked: readonly Asked[], orders: Program): void {
  sentOnce(run, asked, orders);
  sameAnswers(run, asked, UNAVAILABLE);
}

/** Checks that the relay saw each call once, as the request it must be, and nothing else. */
function relayedOnce(run: string, asked: readonly Asked[], relay: Relay): void {
  each(run, asked, "the relay saw a request", 1, (trace) => relay.requests(trace).length);
  const all = relay.requests().length;
  check(all === asked.length, `${run}: the relay saw ${all} request(s) in all, not ${asked.length}`);
  for (const { path, calls, args, trace } of asked) {
    const expected = `POST /_caravan/rpc/Billing/${calls}`;
    for (const event of relay.requests(trace)) {
      check(`${event.method} ${event.path}` === expected, `${run}: for ${path}, the relay saw ${event.method} ${event.path}, not ${expected}`);
      check(event.iface === INTERFACE, `${run}: the relay saw X-Caravan-Rpc-Interface ${JSON.stringify(event.iface)}, not ${JSON.stringify(INTERFACE)}`);
      if (!OMITS_DEFAULTS) continue;
      const body = event.body?.toString("utf8") ?? "";
      check(body !== "" && isDeepStrictEqual(JSON.parse(body), { args }), `${run}: for ${path}, the relay saw the body\n  ${body}\nnot\n  ${JSON.stringify({ args })}`);
    }
  }
}

/** Checks that each call ran `count` times in the process of `billing`, which received it as often, and that nothing else ran there. */
function ranInBilling(run: string, asked: readonly Asked[], billing: Program, count: 0 | 1): void {
  each(run, asked, "the provider ran in the Billing process", count, (trace) => billing.runs(trace));
  if (billing.isNode) each(run, asked, "the Billing process received a request", count, (trace) => billing.requests("received", trace));
  inAll(billing, { runs: count * asked.length });
}

/** What Billing answered the relay for each call, as JSON values. Each must have come whole, with status 200. */
function repliesTo(run: string, asked: readonly Asked[], relay: Relay): readonly unknown[] {
  return asked.map(({ path, trace }) => {
    const reply = relay.requests(trace)[0]?.reply;
    check(reply !== undefined, `${run}: for ${path}, the relay has no whole answer of Billing`);
    check(reply.status === 200, `${run}: for ${path}, Billing answered the relay with ${reply.status}, not 200`);
    return JSON.parse(reply.body.toString("utf8")) as unknown;
  });
}

/** Orders with its provider, with no role. */
async function oneProcess(root: Root): Promise<void> {
  const [port] = await freePorts();
  const orders = new Program("Orders (one process)", root, { PORT: String(port) });
  await orders.until(listens(port));
  const before = opened();
  const asked = await askAll(port);
  await orders.stop();
  const all = opened() - before;
  ranLocally("one process", asked, orders);
  kernelCounted("one process", asked, 0, all);
}

/** Orders with its provider, which it also serves at an address of its own. */
async function mainAndServe(root: Root): Promise<void> {
  const [port, servingPort] = await freePorts();
  const orders = new Program("Orders (main+serve)", root, {
    CARAVAN_RPC_ROLE: "main+serve:Billing",
    CARAVAN_RPC_BIND_ADDR: `127.0.0.1:${servingPort}`,
    CARAVAN_RPC_SHARED_SECRET: TOKEN,
    PORT: String(port),
  });
  await orders.until(healthy(servingPort));
  await orders.until(listens(port));
  const before = opened();
  const asked = await askAll(port);
  const all = opened() - before;
  const probeTrace = randomBytes(16).toString("hex");
  const probeSpan = randomBytes(8).toString("hex");
  const probeResponse = await fetch(`http://127.0.0.1:${servingPort}/_caravan/rpc/Billing/charge`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${TOKEN}`,
      "X-Caravan-Rpc-Version": "2",
      "X-Caravan-Rpc-Interface": INTERFACE,
      "Content-Type": "application/json",
      traceparent: `00-${probeTrace}-${probeSpan}-01`,
    },
    body: JSON.stringify({ args: { customer_id: "probe", amount_cents: 100 } }),
    signal: AbortSignal.timeout(LIMIT_MS),
  });
  check(probeResponse.status === 200, `main+serve: external probe gives ${probeResponse.status}, not 200`);
  const probeBody = (await probeResponse.json()) as { readonly ok?: boolean; readonly result?: { readonly id?: string } };
  check(probeBody.ok === true && probeBody.result?.id === "EUR-3", `main+serve: external probe gave ${JSON.stringify(probeBody)}, not ok with EUR-3`);
  await orders.stopServing();
  ranLocally("main+serve", asked, orders, 1);
  kernelCounted("main+serve", asked, 0, all);
  check(orders.runs(probeTrace) === 1, `main+serve: external probe ran in the Orders process ${orders.runs(probeTrace)} time(s), not 1`);
}

/** A caller and a provider, each to be started as a process of its own, the provider with the settings of its role. */
interface Pair {
  readonly caller: Root;
  readonly provider: Root;
  readonly role: Settings;
}

interface Apart {
  readonly orders: Program;
  /** Where Orders answers. */
  readonly port: number;
  readonly billing: Program;
  readonly billingPort: number;
  readonly relay: Relay;
}

const atPeer = (url: string): Settings => ({ CARAVAN_RPC_PEER_BILLING: url });

/**
 * Starts Billing, a relay that answers as `answering` says for Billing's port, and Orders, which is told only
 * the relay's address, by the settings `peer` gives. Closes the relay after `work`; stopping the two is `work`'s.
 */
async function apart<T>(
  run: string,
  { caller, provider, role }: Pair,
  answering: (billingPort: number) => Answering,
  work: (started: Apart) => Promise<T>,
  peer: (url: string) => Settings = atPeer,
): Promise<T> {
  const [port, billingPort] = await freePorts();
  const billing = new Program(`Billing (${run})`, provider, { ...role, PORT: String(billingPort), CARAVAN_RPC_SHARED_SECRET: TOKEN });
  await billing.until(healthy(billingPort));
  const relay = await Relay.start(answering(billingPort));
  try {
    const orders = new Program(`Orders (${run})`, caller, {
      ...peer(`http://127.0.0.1:${relay.port}`),
      PORT: String(port),
      CARAVAN_RPC_SHARED_SECRET: TOKEN,
    });
    await orders.until(listens(port));
    return await work({ orders, port, billing, billingPort, relay });
  } finally {
    await relay.close();
  }
}

/** Orders and Billing in a process each, then Orders alone. `route` is asked of Billing's process too. Gives what Billing answered each call. */
function twoProcesses(pair: Pair, route?: string): Promise<readonly unknown[]> {
  const run = "two processes";
  return apart(run, pair, forwardTo, async ({ orders, port, billing, billingPort, relay }) => {
    const asked = await askAll(port);
    if (route !== undefined) {
      const { status } = await get(billingPort, route);
      check(status === 200, `${run}: the provider's own route ${route} gives ${status}, not 200`);
    }
    await billing.stopServing();
    await relay.close();
    const before = opened();
    const refused = await askAll(port);
    await orders.stop();
    const all = opened() - before;

    sentOnce(run, asked, orders);
    relayedOnce(run, asked, relay);
    ranInBilling(run, asked, billing, 1);
    sameAnswers(run, asked, ANSWERS);
    failedAfterSending("the provider stopped", refused, orders);
    kernelCounted("the provider stopped", refused, 1, all);
    inAll(orders, { runs: 0, sent: asked.length + refused.length });
    return repliesTo(run, asked, relay);
  });
}

/**
 * A provider that was healthy and then answers nothing, though its port still takes connections: each call must end by its
 * deadline. Gives how long Orders held each connection, in milliseconds.
 */
function frozenProvider(pair: Pair): Promise<readonly number[]> {
  const run = "the provider frozen";
  const withDeadline = (url: string): Settings => ({ CARAVAN_RPC_PEERS: JSON.stringify({ Billing: { mode: "http", url, timeout_ms: DEADLINE_MS } }) });
  const work = async ({ orders, port, billing, relay }: Apart): Promise<readonly number[]> => {
    billing.child.kill("SIGSTOP");
    // Together, so that the deadline is waited for once: no answer depends on another here.
    const asked = await Promise.all(REQUESTS.map((request) => ask(port, request)));
    await orders.stop();
    await billing.stop("SIGKILL");

    failedAfterSending(run, asked, orders);
    relayedOnce(run, asked, relay);
    ranInBilling(run, asked, billing, 0);
    inAll(orders, { runs: 0, sent: asked.length });
    // Both windows allow an early timer and scheduling delays on a busy worker, and end before twice the deadline. The
    // whole answer cannot come before the deadline; the connection opens some time after the call began.
    const held: number[] = [];
    for (const { path, trace, ms } of asked) {
      const connected = await relay.requests(trace)[0]!.held;
      check(
        connected < 1.5 * DEADLINE_MS,
        `${run}: for ${path}, Orders held the connection for ${Math.round(connected)} ms with a deadline of ${DEADLINE_MS} ms`,
      );
      check(
        ms > 0.9 * DEADLINE_MS && ms < 1.9 * DEADLINE_MS,
        `${run}: ${path} took ${Math.round(ms)} ms for a deadline of ${DEADLINE_MS} ms`,
      );
      held.push(connected);
    }
    return held;
  };
  return apart(run, pair, forwardTo, work, withDeadline);
}

/**
 * Billing runs each call and answers it, but the connection breaks before the answer arrives. Orders cannot
 * know that the call ran, so it must neither send it again nor run it itself. `undisturbed` is what Billing
 * answered each call when nothing was lost: the relay must have taken the same here.
 */
function replyDropped(pair: Pair, undisturbed: readonly unknown[]): Promise<void> {
  const run = "the reply dropped";
  return apart(run, pair, dropReplyOf, async ({ orders, port, billing, relay }) => {
    const asked = await askAll(port);
    await orders.stop();
    await billing.stopServing();

    failedAfterSending(run, asked, orders);
    relayedOnce(run, asked, relay);
    ranInBilling(run, asked, billing, 1);
    inAll(orders, { runs: 0, sent: asked.length });
    const replies = repliesTo(run, asked, relay);
    for (const [i, { path }] of asked.entries()) {
      check(
        isDeepStrictEqual(replies[i], undisturbed[i]),
        `${run}: for ${path}, Billing answered the relay\n  ${JSON.stringify(replies[i])}\nnot\n  ${JSON.stringify(undisturbed[i])}`,
      );
    }
  });
}

/** Something between the two answers in Billing's place, with a code Billing declares: Orders must not take it for Billing's error. */
function codeFromProxy(pair: Pair): Promise<void> {
  const run = "a spurious error code";
  return apart(run, pair, () => spuriousCode, async ({ orders, port, billing, relay }) => {
    const asked = await askAll(port);
    await orders.stop();
    await billing.stopServing();

    failedAfterSending(run, asked, orders);
    relayedOnce(run, asked, relay);
    ranInBilling(run, asked, billing, 0);
    inAll(orders, { runs: 0, sent: asked.length });
  });
}

// ----- The build -----

/** The SHA-256 of every file of the projects and of the caravan-rpc each has installed, by path. */
function buildOf(dirs: readonly string[]): Map<string, string> {
  const files = new Map<string, string>();
  const add = (dir: string, label: string): void => {
    for (const entry of readdirSync(dir, { withFileTypes: true }).sort((a, b) => (a.name < b.name ? -1 : 1))) {
      const path = join(dir, entry.name);
      // Of the installed packages only Caravan's is the project's build; it is added below.
      if (entry.name === "node_modules") continue;
      if (entry.isDirectory()) add(path, `${label}/${entry.name}`);
      else files.set(`${label}/${entry.name}`, createHash("sha256").update(readFileSync(path)).digest("hex"));
    }
  };
  for (const dir of dirs) {
    const label = basename(dir);
    add(dir, label);
    const pkgDir = join(dir, "node_modules/caravan-rpc");
    if (existsSync(pkgDir)) add(realpathSync(pkgDir), `${label}/node_modules/caravan-rpc`);
  }
  return files;
}

/** Runs `arrangements` and checks that the build is the same before and after. */
async function onOneBuild(dirs: readonly string[], arrangements: () => Promise<void>): Promise<string> {
  const before = buildOf(dirs);
  await arrangements();
  const after = buildOf(dirs);
  const changed = [...new Set([...before.keys(), ...after.keys()])].filter((path) => before.get(path) !== after.get(path));
  check(changed.length === 0, `the build is not the same after the last run as before the first: ${changed.join(", ")}`);
  const digest = createHash("sha256");
  for (const [path, sum] of after) digest.update(`${sum}  ${path}\n`);
  return `${after.size} files, sha256:${digest.digest("hex")}`;
}

// ----- The command -----

/** Runs the command and gives what it has shown, in lines. */
async function main(): Promise<string[]> {
  const [command, name, dir, entry, providerDir, providerEntry, route] = process.argv.slice(2).filter((argument) => argument !== "--omits-defaults");
  check(name !== undefined && dir !== undefined && entry !== undefined, "usage: see the top of topology.ts");
  const orders = { dir, entry };
  const n = REQUESTS.length;
  const two = `two processes: the ${n} expected answers; each call was one request${OMITS_DEFAULTS ? " with only the arguments asked for" : ""} and ran once, in the Billing process`;
  const stopped = `the provider stopped: ${n} answers of 502; each call made one HTTP attempt, as the kernel counted too, and did not run in the Orders process`;
  if (command === "same-build") {
    const pair: Pair = { caller: orders, provider: orders, role: { CARAVAN_RPC_ROLE: "serve:Billing" } };
    let held: readonly number[] = [];
    const build = await onOneBuild([dir], async () => {
      await oneProcess(orders);
      await mainAndServe(orders);
      const undisturbed = await twoProcesses(pair);
      held = await frozenProvider(pair);
      await replyDropped(pair, undisturbed);
      await codeFromProxy(pair);
      await oneProcess(orders);
    });
    return [
      `${name}, the same files before and after these runs (${build}):`,
      `one process, first and last: the ${n} expected answers; each call ran once, in it, and neither it nor the kernel counted an HTTP attempt`,
      `main+serve: the same, with Billing's health 200 at its own address, and status 0 on SIGTERM`,
      two,
      stopped,
      `the provider frozen: the same ${n} answers of 502, each call given up after ${Math.round(Math.min(...held))} to ${Math.round(Math.max(...held))} ms, as the relay measured, for a deadline of ${DEADLINE_MS} ms`,
      `the reply dropped: ${n} answers of 502; each call was one request and ran once, in the Billing process, which answered as undisturbed`,
      `a spurious error code: ${n} answers of 502 to a 503 that carries ${DECLINED.code}; each call was one request and ran in no process`,
    ];
  }
  check(command === "separate-roots" && providerDir !== undefined && providerEntry !== undefined, "usage: see the top of topology.ts");
  const pair: Pair = { caller: orders, provider: { dir: providerDir, entry: providerEntry }, role: {} };
  const build = await onOneBuild([dir, providerDir], async () => void (await twoProcesses(pair, route)));
  return [
    `${name}, two projects with no role, the same files before and after these runs (${build}):`,
    two,
    stopped,
    ...(route === undefined ? [] : [`${route} of the provider's own application gave 200`]),
  ];
}

const scratch = mkdtempSync(join(tmpdir(), "topology-"));
process.on("exit", () => {
  // SIGKILL also ends a process that is frozen.
  for (const { child } of Program.all) child.kill("SIGKILL");
  rmSync(scratch, { recursive: true, force: true, maxRetries: 3 });
});
for (const signal of ["SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT"] as const) process.on(signal, () => process.exit(128 + constants.signals[signal]));
const events = join(scratch, "events");
writeFileSync(events, "");

try {
  console.log(`OK: ${(await main()).join("\n      ")}`);
} catch (error) {
  for (const program of Program.all) program.child.kill("SIGKILL");
  await Promise.all(Program.all.map(({ ended }) => ended));
  console.error(`FAIL: ${process.argv.slice(2, 4).join(" ")}: ${error instanceof Error ? error.message : String(error)}`);
  for (const { name, output, errors } of Program.all) console.error(`----- ${name} said:\n${output}${errors}`);
  process.exitCode = 1;
}
