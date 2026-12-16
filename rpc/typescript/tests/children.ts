// Applications run as real processes: what only a process has, its signals, its
// exit status and its standard error.

import { type ChildProcess, spawn } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { after } from "node:test";
import { sleep } from "./raw.ts";

// What every application begins with. It says each event as one line, serves
// Ledger, whose `touch` holds the id "held" until told to release it, and
// keeps what it is told on standard input until it asks.
const PRELUDE = `
import { createInterface } from "node:readline";
import { client, provide, run, serve, type MainControl, type ServingHandle } from "caravan-rpc";
import { Ledger } from "./ledger.caravan.ts";

const say = (...words: unknown[]): void => void process.stdout.write(words.join(" ") + "\\n");
process.on("unhandledRejection", (reason) => say("unhandled", reason));
const told = new Map<string, PromiseWithResolvers<void>>();
const tell = (word: string): PromiseWithResolvers<void> => {
  if (!told.has(word)) told.set(word, Promise.withResolvers<void>());
  return told.get(word)!;
};
const until = (word: string): Promise<void> => tell(word).promise;
createInterface({ input: process.stdin }).on("line", (word) => tell(word).resolve());
process.stdin.unref();
const listening = (handle: ServingHandle): void => say("listening", handle.port);
const sleep = (ms: number): Promise<void> => new Promise((done) => setTimeout(done, ms));
provide(Ledger, {
  add: ({ entry }) => entry,
  clear() {},
  listAll: () => [],
  async touch({ id }) {
    say("touched", id);
    if (id === "held") await until("release");
  },
});
void [client, run, serve, until, listening, sleep];
export type Control = MainControl;
`;

export interface Ended {
  readonly code: number | null;
  readonly signal: NodeJS.Signals | null;
}

export class App {
  readonly child: ChildProcess;
  readonly lines: string[] = [];
  stderr = "";
  readonly ended: Promise<Ended>;
  private over = false;

  constructor(dir: string, file: string, env: Readonly<Record<string, string>>, args: readonly string[] = []) {
    this.child = spawn(process.execPath, [join(dir, file), ...args], { cwd: dir, env: { PATH: process.env["PATH"] ?? "", ...env } });
    let partial = "";
    this.child.stdout!.setEncoding("utf8").on("data", (chunk: string) => {
      const parts = (partial + chunk).split("\n");
      partial = parts.pop()!;
      this.lines.push(...parts);
    });
    this.child.stderr!.setEncoding("utf8").on("data", (chunk: string) => (this.stderr += chunk));
    this.child.stdin!.on("error", () => {});
    this.ended = new Promise((done) =>
      this.child.on("close", (code, signal) => {
        this.over = true;
        done({ code, signal });
      }),
    );
  }

  /** The first line that begins with `start`, waited for. */
  async line(start: string, ms = 10_000): Promise<string> {
    const deadline = Date.now() + ms;
    for (;;) {
      const found = this.lines.find((line) => line === start || line.startsWith(`${start} `));
      if (found !== undefined) return found;
      if (this.over || Date.now() > deadline) throw new Error(`no line ${JSON.stringify(start)} in ${JSON.stringify(this.lines)}; standard error: ${this.stderr}`);
      await sleep(5);
    }
  }

  async port(): Promise<number> {
    return Number((await this.line("listening")).split(" ")[1]);
  }

  tell(word: string): void {
    this.child.stdin!.write(`${word}\n`);
  }

  kill(signal: NodeJS.Signals): void {
    this.child.kill(signal);
  }

  /** How it ended, within `ms`; a process that is still there then is killed, and the test fails. */
  async end(ms = 10_000): Promise<Ended> {
    const late = sleep(ms).then(() => "late" as const);
    const ended = await Promise.race([this.ended, late]);
    if (ended !== "late") return ended;
    this.child.kill("SIGKILL");
    throw new Error(`still running after ${ms} ms; it said ${JSON.stringify(this.lines)}; standard error: ${this.stderr}`);
  }
}

/** Starts applications in `dir`, a project that holds `ledger.caravan.ts`, and kills those left at the end of the tests. */
export function starter(dir: string): (body: string, env?: Readonly<Record<string, string>>) => App {
  const apps: App[] = [];
  let count = 0;
  after(() => {
    for (const app of apps) app.child.kill("SIGKILL");
  });
  return (body, env = {}) => {
    count += 1;
    const file = `app-${count}.ts`;
    writeFileSync(join(dir, file), PRELUDE + body);
    const app = new App(dir, file, env);
    apps.push(app);
    return app;
  };
}
