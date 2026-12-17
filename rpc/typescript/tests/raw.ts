// A client of raw TCP, for what an HTTP client hides: a body withheld, a head
// half sent, bytes sent after the answer, a connection reset.

import { connect, type Socket } from "node:net";

export interface RawAnswer {
  readonly status: number;
  /** Each field by its lower-case name. */
  readonly headers: ReadonlyMap<string, string>;
  readonly body: string;
}

/** The answers at the start of `text`, interim ones included; an incomplete last one is left out. */
export function answersIn(text: string, head = false): RawAnswer[] {
  const out: RawAnswer[] = [];
  let rest = text;
  for (;;) {
    const end = rest.indexOf("\r\n\r\n");
    if (end < 0) return out;
    const [first, ...lines] = rest.slice(0, end).split("\r\n");
    const status = Number(first!.split(" ")[1]);
    const headers = new Map(lines.map((line) => [line.slice(0, line.indexOf(":")).toLowerCase(), line.slice(line.indexOf(":") + 1).trim()]));
    const length = status < 200 || head ? 0 : Number(headers.get("content-length") ?? 0);
    if (rest.length < end + 4 + length) return out;
    out.push({ status, headers, body: rest.slice(end + 4, end + 4 + length) });
    rest = rest.slice(end + 4 + length);
  }
}

export class Raw {
  readonly socket: Socket;
  received = "";
  /** The error the connection ended with, if any. */
  error: NodeJS.ErrnoException | undefined;
  /** Settles when the connection is closed from both sides. */
  readonly closed: Promise<void>;
  private wake: () => void = () => {};

  private constructor(socket: Socket) {
    this.socket = socket;
    socket.setEncoding("latin1");
    socket.on("data", (chunk: string) => {
      this.received += chunk;
      this.wake();
    });
    socket.on("error", (error) => (this.error = error));
    this.closed = new Promise((done) =>
      socket.on("close", () => {
        done();
        this.wake();
      }),
    );
  }

  static async open(port: number, text = ""): Promise<Raw> {
    const raw = new Raw(connect(port, "127.0.0.1"));
    await new Promise<void>((done, failed) => raw.socket.once("connect", done).once("error", failed));
    if (text !== "") raw.send(text);
    return raw;
  }

  send(bytes: string | Uint8Array): void {
    if (typeof bytes === "string") this.socket.write(bytes, "latin1");
    else this.socket.write(bytes);
  }

  /** The first `count` answers, once they are complete. Fails when the connection closes before that, or after `ms`. */
  async answers(count = 1, { head = false, ms = 5_000 } = {}): Promise<RawAnswer[]> {
    const deadline = Date.now() + ms;
    for (;;) {
      const all = answersIn(this.received, head);
      if (all.length >= count) return all.slice(0, count);
      const left = deadline - Date.now();
      if (left <= 0 || this.socket.destroyed) throw new Error(`${all.length} of ${count} answers: ${JSON.stringify(this.received)} ${this.error ?? ""}`);
      await new Promise<void>((done) => {
        const timer = setTimeout(done, left);
        this.wake = () => {
          clearTimeout(timer);
          done();
        };
      });
    }
  }

  async answer(options?: { head?: boolean; ms?: number }): Promise<RawAnswer> {
    return (await this.answers(1, options))[0]!;
  }
}

export interface CallOptions {
  readonly method?: string;
  readonly target?: string;
  /** Fields over the ones of a served call; null leaves one out, an array repeats it. */
  readonly headers?: Readonly<Record<string, string | readonly string[] | null>>;
}

/** The head of a call of `Ledger.clear` with the credential `secret`, as `options` change it. */
export function head({ method = "POST", target = "/_caravan/rpc/Ledger/clear", headers = {} }: CallOptions = {}): string {
  const fields: Record<string, string | readonly string[] | null> = {
    Host: "x",
    "Content-Type": "application/json",
    "X-Caravan-Rpc-Version": "2",
    "X-Caravan-Rpc-Interface": "Ledger@1.2.0",
    Authorization: "Bearer secret",
    ...headers,
  };
  const lines = Object.entries(fields).flatMap(([name, value]) => (value === null ? [] : [value].flat().map((each) => `${name}: ${each}\r\n`)));
  return `${method} ${target} HTTP/1.1\r\n${lines.join("")}\r\n`;
}

/** A whole call with `body`. */
export function callWith(body: string, options: CallOptions = {}): string {
  return head({ ...options, headers: { "Content-Length": String(Buffer.byteLength(body)), ...options.headers } }) + body;
}

export const HEALTH = "GET /_caravan/health HTTP/1.1\r\nHost: x\r\n\r\n";

export const sleep = (ms: number): Promise<void> => new Promise((done) => setTimeout(done, ms));

/** Waits until `holds()`, and fails after `ms`. */
export async function until(what: string, holds: () => boolean, ms = 5_000): Promise<void> {
  const deadline = Date.now() + ms;
  while (!holds()) {
    if (Date.now() > deadline) throw new Error(`still waiting for ${what}`);
    await sleep(5);
  }
}
