// `run` and `serve` in real processes: the role, the order of a start, the stop
// signals and the exit statuses (wire/startup-v2.md §4.3, §5, §9).

import assert from "node:assert/strict";
import { createServer } from "node:net";
import type { AddressInfo } from "node:net";
import { describe, test } from "node:test";
import { type App, starter } from "./children.ts";
import { callWith, HEALTH, Raw, sleep, until } from "./raw.ts";
import { wagonProject } from "./wagons.ts";

const start = starter(wagonProject());

const SERVE = { CARAVAN_RPC_ROLE: "serve:Ledger", CARAVAN_RPC_SHARED_SECRET: "secret" };
const HELD = callWith('{"args":{"id":"held"}}', { target: "/_caravan/rpc/Ledger/touch" });
const SERVED = '{"ok":true,"result":null}';

/** A port that was free a moment ago: the settings take no port 0. */
async function freePort(): Promise<number> {
  const server = createServer();
  await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
  const { port } = server.address() as AddressInfo;
  await new Promise((done) => server.close(done));
  return port;
}

async function settings(role: string): Promise<Record<string, string>> {
  return { ...SERVE, CARAVAN_RPC_ROLE: role, CARAVAN_RPC_BIND_ADDR: `127.0.0.1:${await freePort()}` };
}

async function status(port: number, text: string): Promise<number> {
  const raw = await Raw.open(port, text);
  const answer = await raw.answer();
  raw.socket.destroy();
  return answer.status;
}

async function ready(app: App): Promise<number> {
  const port = await app.port();
  const deadline = Date.now() + 5_000;
  while ((await status(port, HEALTH)) !== 200) if (Date.now() > deadline) throw new Error("not ready");
  return port;
}

/** Puts a call in flight that holds the drain until the application is told "release". */
async function hold(app: App, port: number): Promise<Raw> {
  const raw = await Raw.open(port, HELD);
  await app.line("touched");
  return raw;
}

function quiet(app: App): void {
  assert.equal(app.lines.some((line) => line.startsWith("unhandled")), false, app.lines.join("\n"));
  assert.equal(app.stderr, "");
}

describe("with no role", () => {
  const NONE = `
const handlers = () => process.listenerCount("SIGTERM") + process.listenerCount("SIGINT");
const before = handlers();
`;

  test("run gives what main gives, or throws it; it installs nothing and its signal never aborts", async () => {
    const app = start(`${NONE}
const value: number = await run((control) => {
  say("sync", handlers() === before, control.signal.aborted, Object.isFrozen(control));
  control.waitForMain();
  return 7;
}, { beforeReady: () => say("never") });
const failure = new Error("mine");
say("value", value, await run(async () => "later"));
say("same", await run(() => { throw failure; }).catch((error: unknown) => error === failure));
`);
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.deepStrictEqual(app.lines, ["sync true false true", "value 7 later", "same true"]);
    quiet(app);
  });

  test("a stop signal is the application's own: it ends the process by that signal", async () => {
    const app = start(`await run(async () => { say("main"); setInterval(() => {}, 1000); await until("never"); });`);
    await app.line("main");
    app.kill("SIGTERM");
    assert.deepStrictEqual(await app.end(), { code: null, signal: "SIGTERM" });
  });
});

describe("refusals", () => {
  const cases: [string, string, Record<string, string>, string][] = [
    ["run, an invalid role", "void run(() => {});", { CARAVAN_RPC_ROLE: "Serve:Ledger" }, "role-invalid: CARAVAN_RPC_ROLE"],
    ["run with no role, an invalid peer", "void run(() => {});", { CARAVAN_RPC_PEER_LEDGER: "nowhere" }, "peers-invalid: CARAVAN_RPC_PEER_LEDGER"],
    ["run, a wagon without a provider", "void run(() => {});", { ...SERVE, CARAVAN_RPC_ROLE: "serve:Ledger,Other" }, "no-provider: Other"],
    ["run, no token", "void run(() => {});", { CARAVAN_RPC_ROLE: "serve:Ledger" }, "token-missing: Ledger"],
    ["run, main beside no address", "void run(() => {});", { CARAVAN_RPC_ROLE: "main+serve:Ledger", CARAVAN_RPC_SHARED_SECRET: "s" }, "bind-missing: CARAVAN_RPC_BIND_ADDR"],
    ["serve, nothing to serve", "void serve();", { CARAVAN_RPC_SHARED_SECRET: "s" }, "role-invalid: CARAVAN_RPC_ROLE"],
    ["serve, no token", "void serve([Ledger]);", {}, "token-missing: Ledger"],
    ["serve, provider authentication", "void serve([Ledger]);", { CARAVAN_RPC_AUTH: "provider" }, "auth-provider-on-http: CARAVAN_RPC_AUTH"],
  ];
  for (const [what, body, env, line] of cases) {
    test(`${what}: one line, status 2, and nothing after it runs`, async () => {
      // The port is taken, so an attempt to bind it would show as another failure.
      const taken = createServer();
      let connections = 0;
      taken.on("connection", () => (connections += 1));
      await new Promise<void>((done) => taken.listen(0, "0.0.0.0", done));
      const app = start(`${body}\nsay("after");`, { PORT: String((taken.address() as AddressInfo).port), ...env });
      const ended = await app.end();
      await new Promise((done) => taken.close(done));
      assert.deepStrictEqual(ended, { code: 2, signal: null });
      assert.equal(app.stderr, `caravan-rpc: refused: ${line}\n`);
      assert.deepStrictEqual(app.lines, []);
      assert.equal(connections, 0);
    });
  }
});

describe("a start", () => {
  test("serve: the hook runs on the bound port before ready, main never runs, and a stop signal ends it with 0", async () => {
    const env = await settings("serve:Ledger");
    const app = start(
      `await run(() => say("main"), { async beforeReady(handle) {
  say("handle", handle.address, handle.draining, Object.isFrozen(handle));
  listening(handle);
  await until("go");
} });
say("after");`,
      env,
    );
    const port = await app.port();
    assert.equal(await app.line("handle"), `handle ${env["CARAVAN_RPC_BIND_ADDR"]} false true`);
    assert.equal(await status(port, HEALTH), 503);
    assert.equal(await status(port, callWith('{"args":{}}')), 503);
    app.tell("go");
    await ready(app);
    assert.equal(await status(port, callWith('{"args":{}}')), 200);
    app.kill("SIGTERM");
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.deepStrictEqual(app.lines.filter((line) => /^(main|after)/.test(line)), []);
    quiet(app);
  });

  for (const call of ["run(() => say('main'), { beforeReady })", "serve([Ledger], { beforeReady })"]) {
    for (const [how, hook] of [["throws", "(handle: ServingHandle) => { listening(handle); throw new Error('hook'); }"], ["rejects", "async (handle: ServingHandle) => { listening(handle); await sleep(5); throw new Error('hook'); }"]] as const) {
      test(`${call.slice(0, 5)}: a hook that ${how} closes the listener and rejects; nothing is left installed`, async () => {
        const app = start(
          `const beforeReady = ${hook};
const before = process.listenerCount("SIGTERM");
try { await ${call}; } catch (error) { say("caught", (error as Error).message); }
say("handlers", process.listenerCount("SIGTERM") - before, process.listenerCount("SIGINT"));
say("local", await client(Ledger).clear().then(() => "ran", (error: { name: string }) => error.name));
`,
          { ...(await settings("main+serve:Ledger")), CARAVAN_RPC_PEER_LEDGER: "http://127.0.0.1:1" },
        );
        assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
        // The interface is not this process's own any more, so the call goes to its peer, where nothing is.
        assert.deepStrictEqual(app.lines.slice(1), ["caught hook", "handlers 0 0", "local RpcTransportError"]);
        quiet(app);
      });
    }

    test(`${call.slice(0, 5)}: an address in use rejects with Node's error; nothing is left installed`, async () => {
      const taken = createServer();
      await new Promise<void>((done) => taken.listen(0, "127.0.0.1", done));
      const address = `127.0.0.1:${(taken.address() as AddressInfo).port}`;
      const app = start(
        `const beforeReady = () => say("hook");
try { await ${call}; } catch (error) { say("caught", (error as NodeJS.ErrnoException).code); }
say("handlers", process.listenerCount("SIGTERM"), process.listenerCount("SIGINT"));
say("local", await client(Ledger).clear().then(() => "ran", (error: { name: string }) => error.name));
`,
        { ...(await settings("main+serve:Ledger")), CARAVAN_RPC_BIND_ADDR: address, CARAVAN_RPC_PEER_LEDGER: "http://127.0.0.1:1" },
      );
      const ended = await app.end();
      await new Promise((done) => taken.close(done));
      assert.deepStrictEqual(ended, { code: 0, signal: null });
      // Nothing was served, so the role still decides: the interface is this process's own, whatever its peer.
      assert.deepStrictEqual(app.lines, ["caught EADDRINUSE", "handlers 0 0", "local ran"]);
      quiet(app);
    });
  }

  for (const [how, hook] of [
    ["never ends", "await until('never');"],
    ["fails later", "await until('fail'); throw new Error('late');"],
  ] as const) {
    test(`a stop signal before ready, while the hook ${how}: never ready, main never runs, status 0`, async () => {
      const app = start(
        `void run(() => say("main"), { async beforeReady(handle) { listening(handle); process.on("SIGTERM", () => { say("draining", handle.draining); tell("fail").resolve(); }); ${hook} } });`,
        await settings("main+serve:Ledger"),
      );
      const port = await app.port();
      assert.equal(await status(port, HEALTH), 503);
      app.kill("SIGTERM");
      assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
      assert.deepStrictEqual(app.lines.slice(1), ["draining true"]);
      quiet(app);
    });
  }

  // Emitted, not sent: a signal sent to oneself arrives only once the address is bound.
  test("a stop signal while the address is being bound: no hook, no main, status 0", async () => {
    const app = start(`void run(() => say("main"), { beforeReady: () => say("hook") });\nprocess.emit("SIGTERM", "SIGTERM", 15);`, await settings("main+serve:Ledger"));
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.deepStrictEqual(app.lines, []);
    quiet(app);
  });

  test("drain() in the hook is a stop before ready", async () => {
    const app = start(`void run(() => say("main"), { beforeReady(handle) { handle.drain(); say("draining", handle.draining); throw new Error("after"); } });`, await settings("main+serve:Ledger"));
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.deepStrictEqual(app.lines, ["draining true"]);
    quiet(app);
  });
});

describe("serve in code", () => {
  test("it resolves after the drain with its handlers removed, and the rest of the program runs", async () => {
    const app = start(
      `await serve([Ledger], { port: 0, host: "127.0.0.1", beforeReady: listening });
say("after", process.listenerCount("SIGTERM"), process.listenerCount("SIGINT"));`,
      { CARAVAN_RPC_SHARED_SECRET: "secret" },
    );
    const port = await ready(app);
    const held = await hold(app, port);
    app.kill("SIGINT");
    while ((await status(port, HEALTH)) !== 503);
    app.tell("release");
    assert.equal((await held.answer()).body, SERVED);
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.equal(app.lines.at(-1), "after 0 0");
    quiet(app);
  });

  test("an invalid argument is a TypeError, and nothing is bound or refused", async () => {
    const app = start(
      `const bad: [string, () => Promise<unknown>][] = [
  ["run", () => run(undefined as never)],
  ["run options", () => run(() => {}, { port: 1 } as never)],
  ["hook", () => run(() => {}, { beforeReady: 1 } as never)],
  ["wagons", () => serve(Ledger as never)],
  ["options first", () => serve({ port: 1 } as never)],
  ["wagon", () => serve([{}] as never)],
  ["hole", () => serve([, Ledger] as never)],
  ["port", () => serve([Ledger], { port: "80" } as never)],
  ["port range", () => serve([Ledger], { port: 65536 })],
  ["host", () => serve([Ledger], { host: "" })],
  ["host and port", () => serve([Ledger], { host: "a:1" })],
  ["limit", () => serve([Ledger], { maxBodyBytes: 0 })],
  ["name", () => serve([Ledger], { hostname: "x" } as never)],
  ["null", () => serve([Ledger], null as never)],
];
for (const [what, call] of bad) await call().then(() => say(what, "passed"), (error) => { if (!(error instanceof TypeError)) say(what, error); });
say("done");`,
    );
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.deepStrictEqual(app.lines, ["done"]);
    quiet(app);
  });
});

describe("stop signals", () => {
  test("the drain begins before main's signal aborts", async () => {
    const app = start(
      `let handle: ServingHandle;
void run(({ signal }) => new Promise(() => signal.addEventListener("abort", () => say("aborted", handle.draining, (signal.reason as Error).name))), { beforeReady: (h) => { handle = h; listening(h); } });`,
      await settings("main+serve:Ledger"),
    );
    await ready(app);
    app.kill("SIGTERM");
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.equal(app.lines.at(-1), "aborted true AbortError");
    quiet(app);
  });

  test("a held call is completed whole, then status 0", async () => {
    const app = start(`void run(() => {}, { beforeReady: listening });`, await settings("serve:Ledger"));
    const port = await ready(app);
    const held = await hold(app, port);
    app.kill("SIGTERM");
    while ((await status(port, HEALTH)) !== 503);
    assert.equal(await status(port, callWith('{"args":{}}')), 503);
    app.tell("release");
    assert.equal((await held.answer()).body, SERVED);
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    quiet(app);
  });

  for (const [first, second, code] of [
    ["SIGTERM", "SIGINT", 130],
    ["SIGINT", "SIGTERM", 143],
    ["SIGTERM", "SIGTERM", 143],
    ["SIGINT", "SIGINT", 130],
  ] as const) {
    test(`${first}, then ${second} while a call is held: ${code}`, async () => {
      const app = start(`void run(() => {}, { beforeReady: listening });`, await settings("serve:Ledger"));
      const port = await ready(app);
      const held = await hold(app, port);
      app.kill(first);
      while ((await status(port, HEALTH)) !== 503);
      app.kill(second);
      assert.deepStrictEqual(await app.end(), { code, signal: null });
      held.socket.destroy();
      quiet(app);
    });
  }

  test("a second signal while main is waited for ends the process at once", async () => {
    const app = start(
      `void run(({ signal, waitForMain }) => { waitForMain(); signal.addEventListener("abort", () => say("aborted")); return until("never"); }, { beforeReady: listening });`,
      await settings("main+serve:Ledger"),
    );
    await ready(app);
    app.kill("SIGINT");
    await app.line("aborted");
    await sleep(300);
    assert.equal(app.child.exitCode, null);
    app.kill("SIGTERM");
    assert.deepStrictEqual(await app.end(), { code: 143, signal: null });
    quiet(app);
  });

  test("a signal during a drain that main's return began is the first: the held call completes, status 0", async () => {
    const app = start(`void run(() => until("return"), { beforeReady: listening });`, await settings("main+serve:Ledger"));
    const port = await ready(app);
    const held = await hold(app, port);
    app.tell("return");
    while ((await status(port, HEALTH)) !== 503);
    app.kill("SIGTERM");
    await sleep(200);
    assert.equal(app.child.exitCode, null);
    app.tell("release");
    assert.equal((await held.answer()).body, SERVED);
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    quiet(app);
  });
});

describe("main beside the server", () => {
  /** Starts `main`, the text of a function, beside the server; `stop` is a signal, or undefined when main ends by itself. */
  async function outcome(main: string, stop?: NodeJS.Signals): Promise<{ app: App; code: number | null; ms: number }> {
    const app = start(`let handle: ServingHandle;\nvoid run(${main}, { beforeReady: (h) => { handle = h; listening(h); } });`, await settings("main+serve:Ledger"));
    await app.line("main");
    const before = Date.now();
    if (stop !== undefined) app.kill(stop);
    const { code } = await app.end();
    return { app, code, ms: Date.now() - before };
  }

  test("main calls the served wagon in process, and its return ends the process with 0", async () => {
    const app = start(`void run(async () => { say("main"); await client(Ledger).touch({ id: "mine" }); }, { beforeReady: listening });`, {
      ...(await settings("main+serve:Ledger")),
      CARAVAN_RPC_PEER_LEDGER: "http://127.0.0.1:1",
    });
    assert.deepStrictEqual(await app.end(), { code: 0, signal: null });
    assert.deepStrictEqual(app.lines.slice(1), ["main", "touched mine"]);
    quiet(app);
  });

  test("main fails: it is printed, a held call completes, status 1, a later signal included", async () => {
    for (const signal of [undefined, "SIGTERM"] as const) {
      const app = start(`void run(async () => { await until("raise"); throw new Error("broken main"); }, { beforeReady: listening });`, await settings("main+serve:Ledger"));
      const port = await ready(app);
      const held = await hold(app, port);
      app.tell("raise");
      while ((await status(port, HEALTH)) !== 503);
      await until("the error on standard error", () => app.stderr.includes("broken main"));
      if (signal !== undefined) app.kill(signal);
      app.tell("release");
      assert.equal((await held.answer()).body, SERVED);
      assert.deepStrictEqual(await app.end(), { code: 1, signal: null });
      assert.equal(app.lines.some((line) => line.startsWith("unhandled")), false);
    }
  });

  test("main throws at once, or a value that is no Error: status 1", async () => {
    for (const main of ["() => { say('main'); throw new Error('now'); }", "async () => { say('main'); throw undefined; }"]) {
      assert.equal((await outcome(main)).code, 1);
    }
  });

  const rows: [string, string, number, boolean][] = [
    ["ignores the signal", "() => { say('main'); return until('never'); }", 0, true],
    ["keeps timers running", "() => { say('main'); setInterval(() => {}, 10); return until('never'); }", 0, true],
    ["only reads signal.aborted", "async ({ signal }) => { say('main'); while (!signal.aborted) await sleep(5); await until('never'); }", 0, true],
    ["fails after the stop, not waited for", "async ({ signal }) => { say('main'); signal.addEventListener('abort', () => {}); while (!signal.aborted) await sleep(1); throw new Error('late'); }", 0, false],
    ["asks before the stop, and returns", "async ({ signal, waitForMain }) => { waitForMain(); say('main'); while (!signal.aborted) await sleep(5); await sleep(300); say('cleaned'); }", 0, true],
    [
      "asks while handling the abort, in its listener",
      "({ signal, waitForMain }) => { say('main'); return new Promise<void>((done) => signal.addEventListener('abort', () => { waitForMain(); setTimeout(() => { say('cleaned'); done(); }, 300); })); }",
      0,
      true,
    ],
    [
      "asks while handling the abort, where a rejected wait is caught",
      "async ({ signal, waitForMain }) => { const { setTimeout: wait } = await import('node:timers/promises'); say('main'); try { await wait(1e6, undefined, { signal: signal as AbortSignal }); } catch { waitForMain(); } await sleep(300); say('cleaned'); }",
      0,
      true,
    ],
    ["asks, and fails after the stop", "async ({ signal, waitForMain }) => { waitForMain(); say('main'); while (!signal.aborted) await sleep(5); await sleep(50); say('cleaned'); throw new Error('cleanup'); }", 1, false],
    ["asks, and throws the interruption itself", "async ({ signal, waitForMain }) => { waitForMain(); say('main'); while (!signal.aborted) await sleep(5); say('cleaned'); signal.throwIfAborted(); }", 0, true],
    [
      "asks, and throws an error caused by one the interruption caused",
      "async ({ signal, waitForMain }) => { waitForMain(); say('main'); while (!signal.aborted) await sleep(5); say('cleaned'); throw new Error('a', { cause: new Error('b', { cause: signal.reason }) }); }",
      0,
      true,
    ],
    [
      "asks, and throws an error the interruption caused",
      "async ({ signal, waitForMain }) => { const { setTimeout: wait } = await import('node:timers/promises'); waitForMain(); say('main'); await wait(1e6, undefined, { signal: signal as AbortSignal }).finally(() => say('cleaned')); }",
      0,
      true,
    ],
  ];
  for (const [what, main, code, silent] of rows) {
    test(`after a stop signal, main ${what}: ${code}`, async () => {
      const { app, code: actual, ms } = await outcome(main, "SIGTERM");
      assert.equal(actual, code, app.stderr);
      assert.equal(app.lines.includes("cleaned"), main.includes("cleaned"));
      assert.ok(ms < 5_000, `${ms} ms`);
      if (silent) quiet(app);
      else assert.equal(app.lines.some((line) => line.startsWith("unhandled")), false);
    });
  }

  test("what main printed is all there, however slowly it is read", async () => {
    const lines = 20_000;
    const app = start(`void run(() => { say("main"); for (let i = 0; i < ${lines}; i += 1) console.log("line", i); });`, await settings("main+serve:Ledger"));
    app.child.stdout!.pause();
    await sleep(1_000);
    app.child.stdout!.resume();
    assert.equal((await app.end()).code, 0);
    assert.equal(app.lines.filter((line) => line.startsWith("line ")).length, lines);
    quiet(app);
  });

  test("a stop signal while output is still being read is the first: all of it arrives, and main's status stands", async () => {
    for (const [end, code] of [["", 0], ['throw new Error("end");', 1]] as const) {
      const app = start(`void run(() => { say("main"); console.log("x".repeat(1e6)); ${end} });`, await settings("main+serve:Ledger"));
      app.child.stdout!.pause();
      await sleep(1_000);
      app.kill("SIGTERM");
      await sleep(200);
      app.child.stdout!.resume();
      assert.deepStrictEqual(await app.end(), { code, signal: null });
      assert.equal(app.lines.at(-1)!.length, 1e6);
    }
  });

  test("a second signal ends a process whose output nobody reads", async () => {
    const app = start(`void run(() => { say("main"); console.log("x".repeat(1e6)); });`, await settings("main+serve:Ledger"));
    app.child.stdout!.pause();
    await sleep(1_000);
    app.kill("SIGTERM");
    await sleep(200);
    app.kill("SIGTERM");
    app.child.stdout!.resume();
    assert.deepStrictEqual(await app.end(), { code: 143, signal: null });
  });

  test("a reader of its output that has gone does not hold it", async () => {
    const app = start(`void run(async () => { say("main"); await until("print"); console.log("x".repeat(1e6)); });`, await settings("main+serve:Ledger"));
    await app.line("main");
    app.child.stdout!.pause();
    app.tell("print");
    await sleep(300);
    app.child.stdout!.destroy();
    assert.equal((await app.end()).code, 0);
  });

  test("drain() is no signal: main goes on unaborted, and its end decides the status", async () => {
    for (const [end, code] of [["", 0], ["throw new Error('end');", 1]] as const) {
      const { app, code: actual } = await outcome(`async ({ signal }) => { say('main'); handle.drain(); await sleep(300); say('aborted', signal.aborted); ${end} }`);
      assert.equal(actual, code);
      assert.equal(app.lines.at(-1), "aborted false");
    }
  });
});
