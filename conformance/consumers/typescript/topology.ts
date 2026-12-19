// Checks that the Orders application (orders/) gives the same answers however
// its processes are arranged, and that they were arranged as stated.
//
//   node topology.ts same-build <name> <dir> <entry>
//       One project, started with different settings only: as one process with
//       no role; as one that also serves Billing (main+serve:Billing); as two,
//       the second with the role serve:Billing; as Orders alone, after that
//       second process was stopped; and beside one that was frozen.
//   node topology.ts separate-roots <name> <caller dir> <entry> <provider dir> <entry> [<path>]
//       Two projects, no role: as two processes, then Orders alone. <path> is a
//       route of the provider's own application, which must answer 200.
//
// Answers. Each arrangement whose provider answers must give the status, the
// content type and the JSON value that REQUESTS states: a field that is extra,
// missing or null is a difference, the order of the fields is not, since a
// result from another process has them in the description's order. With the
// provider stopped or frozen every answer must be Orders' own 502.
//
// Arrangement. Equal answers would also come from a call that never left the
// caller. So for each request, by its trace id, this counts the lines the
// provider logs in each process, one for each execution. Go Orders logs each
// HTTP attempt at its transport. For Node, observe.ts records sends and receives.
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
import { createServer as createHttpServer, type IncomingMessage, request as httpRequest, type Server as HttpServer } from "node:http";
import { connect, createServer, type Socket } from "node:net";
import { constants, tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { isDeepStrictEqual } from "node:util";
import type { HttpEvent } from "./observe.ts";

const LIMIT_MS = 20_000;
/** The deadline Orders is given for a frozen provider; far from the SDK's own 30 seconds and from LIMIT_MS. */
const DEADLINE_MS = 1_000;
const TOKEN = "topology-token";
const SIGNATURE = Uint8Array.from({ length: 256 }, (_, value) => value);

interface Answer {
  readonly status: number;
  readonly type: string | null;
  /** The JSON value of the body. */
  readonly value: unknown;
}

interface Request {
  readonly path: string;
  readonly send?: Uint8Array<ArrayBuffer>;
  readonly answer: Answer;
}

const json = (status: number, value: unknown): Answer => ({ status, type: "application/json", value });

// What is asked of every arrangement, in this order, each time of new processes.
const REQUESTS: readonly Request[] = [
  { path: "/charges?customer=c1&amount=250", answer: json(200, { id: "EUR-1", amountCents: 250 }) },
  { path: "/charges?customer=c1&amount=900&currency=USD", send: SIGNATURE, answer: json(200, { id: "USD-2", amountCents: 900, document: SIGNATURE.toBase64() }) },
  {
    path: "/charges?customer=c2&amount=20000",
    answer: json(402, { error: "CardDeclined", message: "the card was declined", details: { reason: "c2 may spend 10000 cents" } }),
  },
  { path: "/refunds?receipt=EUR-1", answer: json(200, { refunded: "EUR-1" }) },
  { path: "/refunds?receipt=EUR-1", answer: json(404, { error: "NotFound", message: "no such receipt" }) },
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
      check(kind === "sent", "Go logs outbound HTTP attempts only");
      const sent = this.output.split("\n").filter((line) => line.startsWith("orders-rpc: "));
      check(sent.every((line) => line.startsWith("orders-rpc: POST trace=")), "expected only POST requests from Go Orders");
      return trace === undefined ? sent.length : sent.filter((line) => line.endsWith(" trace=" + trace)).length;
    }
    return readFileSync(events, "utf8")
      .split("\n")
      .filter((line) => line !== "")
      .map((line) => JSON.parse(line) as HttpEvent)
      .filter((event) => event.pid === this.child.pid && event.kind === kind && (trace === undefined || event.traceparent.split("-")[1] === trace)).length;
  }
}

interface RelayEvent {
  readonly trace: string;
  readonly iface: string;
}

function header(request: IncomingMessage, name: string): string {
  const value = request.headers[name];
  if (typeof value === "string") return value;
  return Array.isArray(value) ? value.join(", ") : "";
}

/** Recording HTTP relay placed in front of a provider to verify wire traffic independently of language. */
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

  static async start(targetPort: number): Promise<Relay> {
    const sockets = new Set<Socket>();
    const seen: RelayEvent[] = [];
    const server = createHttpServer((req, res) => {
      // Record as soon as request headers arrive, before upstream responds, so frozen-provider calls are counted.
      const trace = header(req, "traceparent").split("-")[1] ?? "";
      const iface = header(req, "x-caravan-rpc-interface");
      seen.push({ trace, iface });

      const upstream = httpRequest(
        {
          host: "127.0.0.1",
          port: targetPort,
          method: req.method ?? "GET",
          path: req.url ?? "/",
          headers: req.headers,
        },
        (upRes) => {
          res.writeHead(upRes.statusCode ?? 502, upRes.headers);
          upRes.pipe(res);
        },
      );
      upstream.on("error", () => {
        if (!res.headersSent) res.writeHead(502);
        res.end();
      });
      req.on("aborted", () => upstream.destroy());
      req.pipe(upstream);
    });
    server.on("connection", (socket) => {
      sockets.add(socket);
      socket.on("close", () => sockets.delete(socket));
    });
    await new Promise<void>((done, failed) => server.on("error", failed).listen(0, "127.0.0.1", done));
    const port = (server.address() as { readonly port: number }).port;
    return new Relay(server, port, sockets, seen);
  }

  requests(trace?: string): number {
    return this.seen.filter((event) => trace === undefined || event.trace === trace).length;
  }

  interfaces(): readonly string[] {
    return this.seen.map((event) => event.iface);
  }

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
  readonly trace: string;
  readonly answer: Answer;
  readonly ms: number;
}

/** Sends one request to Orders, with a trace of its own. */
async function ask(port: number, { path, send }: Request): Promise<Asked> {
  const trace = randomBytes(16).toString("hex");
  const began = performance.now();
  const response = await fetch(`http://127.0.0.1:${port}${path}`, {
    method: "POST",
    headers: { traceparent: `00-${trace}-${randomBytes(8).toString("hex")}-01` },
    body: send ?? null,
    signal: AbortSignal.timeout(LIMIT_MS),
  });
  const body = await response.text();
  let value: unknown;
  try {
    value = JSON.parse(body);
  } catch {
    value = `not JSON: ${body}`;
  }
  return { path, trace, answer: { status: response.status, type: response.headers.get("content-type"), value }, ms: performance.now() - began };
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

/** Checks that every call was sent once, failed, and did not run in `orders`. */
function failedAfterSending(run: string, asked: readonly Asked[], orders: Program): void {
  each(run, asked, "the provider ran in the Orders process", 0, (trace) => orders.runs(trace));
  each(run, asked, "Orders attempted HTTP", 1, (trace) => orders.requests("sent", trace));
  sameAnswers(run, asked, UNAVAILABLE);
}

/** Orders with its provider, with no role. */
async function oneProcess(root: Root): Promise<void> {
  const [port] = await freePorts();
  const orders = new Program("Orders (one process)", root, { PORT: String(port) });
  await orders.until(listens(port));
  const asked = await askAll(port);
  await orders.stop();
  ranLocally("one process", asked, orders);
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
  const asked = await askAll(port);
  const probeTrace = randomBytes(16).toString("hex");
  const probeSpan = randomBytes(8).toString("hex");
  const probeResponse = await fetch(`http://127.0.0.1:${servingPort}/_caravan/rpc/Billing/charge`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${TOKEN}`,
      "X-Caravan-Rpc-Version": "2",
      "X-Caravan-Rpc-Interface": "Billing@2.0.0",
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
  check(orders.runs(probeTrace) === 1, `main+serve: external probe ran in the Orders process ${orders.runs(probeTrace)} time(s), not 1`);
}

async function startBilling(run: string, provider: Root, role: Settings, port: number): Promise<Program> {
  const billing = new Program(`Billing (${run})`, provider, { ...role, PORT: String(port), CARAVAN_RPC_SHARED_SECRET: TOKEN });
  await billing.until(healthy(port));
  return billing;
}

/** Orders and Billing in a process each, then Orders alone. `route` is asked of Billing's process too. */
async function twoProcesses(caller: Root, provider: Root, role: Settings, route?: string): Promise<void> {
  const run = "two processes";
  const [port, billingPort] = await freePorts();
  const billing = await startBilling(run, provider, role, billingPort);
  const relay = await Relay.start(billingPort);
  let relayClosed = false;
  try {
    const orders = new Program("Orders (two processes)", caller, {
      PORT: String(port),
      CARAVAN_RPC_PEER_BILLING: `http://127.0.0.1:${relay.port}`,
      CARAVAN_RPC_SHARED_SECRET: TOKEN,
    });
    await orders.until(listens(port));
    const asked = await askAll(port);
    if (route !== undefined) {
      const { status } = await get(billingPort, route);
      check(status === 200, `${run}: the provider's own route ${route} gives ${status}, not 200`);
    }
    await billing.stopServing();
    await relay.close();
    relayClosed = true;
    const refused = await askAll(port);
    await orders.stop();

    each(run, asked, "the relay saw a request", 1, (trace) => relay.requests(trace));
    check(relay.requests() === asked.length, `${run}: the relay saw ${relay.requests()} request(s) in all, not ${asked.length}`);
    for (const iface of relay.interfaces()) {
      check(iface === "Billing@2.0.0", `${run}: the relay saw X-Caravan-Rpc-Interface ${JSON.stringify(iface)}, not "Billing@2.0.0"`);
    }
    each(run, asked, "the provider ran in the Orders process", 0, (trace) => orders.runs(trace));
    each(run, asked, "the provider ran in the Billing process", 1, (trace) => billing.runs(trace));
    each(run, asked, "Orders attempted HTTP", 1, (trace) => orders.requests("sent", trace));
    if (billing.isNode) each(run, asked, "the Billing process received a request", 1, (trace) => billing.requests("received", trace));
    sameAnswers(run, asked, ANSWERS);
    failedAfterSending("the provider stopped", refused, orders);
    inAll(orders, { runs: 0, sent: asked.length + refused.length });
    inAll(billing, { runs: asked.length });
  } finally {
    if (!relayClosed) await relay.close();
  }
}

/** A provider that was healthy and then answers nothing, though its port still takes connections: each call must end by its deadline. */
async function frozenProvider(root: Root, role: Settings): Promise<void> {
  const run = "the provider frozen";
  const [port, billingPort] = await freePorts();
  const billing = await startBilling(run, root, role, billingPort);
  const relay = await Relay.start(billingPort);
  try {
    billing.child.kill("SIGSTOP");
    const orders = new Program("Orders (the provider frozen)", root, {
      PORT: String(port),
      CARAVAN_RPC_PEERS: JSON.stringify({ Billing: { mode: "http", url: `http://127.0.0.1:${relay.port}`, timeout_ms: DEADLINE_MS } }),
      CARAVAN_RPC_SHARED_SECRET: TOKEN,
    });
    await orders.until(listens(port));
    // Together, so that the deadline is waited for once: no answer depends on another here.
    const asked = await Promise.all(REQUESTS.map((request) => ask(port, request)));
    await orders.stop();
    failedAfterSending(run, asked, orders);
    each(run, asked, "the relay saw a request", 1, (trace) => relay.requests(trace));
    check(relay.requests() === asked.length, `${run}: the relay saw ${relay.requests()} request(s) in all, not ${asked.length}`);
    // Allow an early timer and scheduling delays on a busy worker. The outer
    // timeout is much longer and would let a wrong SDK deadline pass.
    for (const { path, ms } of asked) {
      check(
        ms > 0.9 * DEADLINE_MS && ms < 3 * DEADLINE_MS,
        `${run}: ${path} took ${Math.round(ms)} ms for a deadline of ${DEADLINE_MS} ms`,
      );
    }
    inAll(orders, { runs: 0, sent: asked.length });
    inAll(billing, { runs: 0 });
  } finally {
    if (!billing.over) await billing.stop("SIGKILL");
    await relay.close();
  }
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
  const [command, name, dir, entry, providerDir, providerEntry, route] = process.argv.slice(2);
  check(name !== undefined && dir !== undefined && entry !== undefined, "usage: see the top of topology.ts");
  const orders = { dir, entry };
  const n = REQUESTS.length;
  const two = `two processes: the ${n} expected answers; each call was one request and ran once, in the Billing process`;
  const stopped = `the provider stopped: ${n} answers of 502; each call made one HTTP attempt and did not run in the Orders process`;
  if (command === "same-build") {
    const role = { CARAVAN_RPC_ROLE: "serve:Billing" };
    const build = await onOneBuild([dir], async () => {
      await oneProcess(orders);
      await mainAndServe(orders);
      await twoProcesses(orders, orders, role);
      await frozenProvider(orders, role);
      await oneProcess(orders);
    });
    return [
      `${name}, the same files before and after these runs (${build}):`,
      `one process: the ${n} expected answers; each call ran once, in it, and it made no outbound HTTP attempts`,
      `main+serve: the same, with Billing's health 200 at its own address, and status 0 on SIGTERM`,
      two,
      stopped,
      `the provider frozen: the same ${n} answers of 502, each after the deadline of ${DEADLINE_MS} ms`,
    ];
  }
  check(command === "separate-roots" && providerDir !== undefined && providerEntry !== undefined, "usage: see the top of topology.ts");
  const build = await onOneBuild([dir, providerDir], () => twoProcesses(orders, { dir: providerDir, entry: providerEntry }, {}, route));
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
