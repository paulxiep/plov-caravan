// The few Web platform types and globals the portable code uses. The portable
// type check runs with no host library, so they are declared here, each with
// only the members this package reads or calls; Node's own globals are
// assignable to them (tests/portable.test.ts). They are reached through `web`,
// never as declared globals, so nothing here clashes with a host's types.

/** The headers of a request or a response; `get` joins a repeated field with ", ". */
export interface WebHeaders extends Iterable<[string, string]> {
  get(name: string): string | null;
}

/** A stream reader of bytes. */
export interface WebStreamReader {
  read(): Promise<{ readonly done: true; readonly value?: undefined } | { readonly done: false; readonly value: Uint8Array }>;
  cancel(reason?: unknown): Promise<void>;
  releaseLock(): void;
}

export interface WebStream {
  getReader(): WebStreamReader;
}

export interface WebRequest {
  readonly method: string;
  readonly url: string;
  readonly headers: WebHeaders;
  readonly body: WebStream | null;
}

export interface WebResponse {
  readonly status: number;
  /** `"opaqueredirect"` where a platform hides a redirect it did not follow. */
  readonly type: string;
  readonly headers: WebHeaders;
  arrayBuffer(): Promise<ArrayBuffer>;
}

/**
 * The signal of an abort controller, as `fetch` takes it. Its type is the
 * host's own (`Signal`), so that the host's `fetch` and `AbortController` are
 * assignable here: the portable code only passes it from one to the other.
 */
export interface WebAbortController<Signal> {
  readonly signal: Signal;
  abort(reason?: unknown): void;
}

/** What `fetch` is given. */
export interface WebRequestInit<Signal, Stream> {
  method: string;
  headers: Record<string, string>;
  body: Stream;
  duplex: "half";
  redirect: "manual";
  signal: Signal;
}

export interface WebResponseInit {
  status: number;
  headers: Record<string, string>;
}

/** The globals the portable code uses; `Signal` is the host's abort signal. */
export interface WebGlobals<Signal = unknown, Stream = unknown> {
  fetch(url: string, init: WebRequestInit<Signal, Stream>): Promise<WebResponse>;
  ReadableStream: new (source: {
    start(controller: { enqueue(chunk: Uint8Array<ArrayBuffer>): void; close(): void }): void;
  }) => Stream;
  AbortController: new () => WebAbortController<Signal>;
  Response: new (body: Uint8Array<ArrayBuffer>, init: WebResponseInit) => WebResponse;
  URL: new (url: string) => { readonly pathname: string };
  setTimeout(callback: () => void, ms: number): unknown;
  clearTimeout(handle: unknown): void;
}

/** The host's globals, by their Web names. */
export const web = globalThis as unknown as WebGlobals;

/**
 * The longest delay `setTimeout` keeps: a longer one fires at once
 * (HTML's timer initialisation steps clamp to a signed 32-bit integer).
 */
export const MAX_TIMER_MS = 2 ** 31 - 1;

// ----- Types in the public API -----
//
// Where the author's types have a Web global, the API speaks of that type, so
// that a `Request` of theirs goes in and a `Response` of theirs comes out;
// where they have none, it speaks of the members declared here.

/** The members of an `AbortSignal` an author uses, for types that declare none. */
export interface WebAbortSignal {
  readonly aborted: boolean;
  readonly reason: any;
  throwIfAborted(): void;
  addEventListener(type: "abort", listener: () => void, options?: { readonly once?: boolean }): void;
  removeEventListener(type: "abort", listener: () => void): void;
}

/** `Request`, as the author's types have it. */
export type HostRequest = typeof globalThis extends { Request: { prototype: infer Declared } } ? Declared : WebRequest;
/** `Response`, as the author's types have it. */
export type HostResponse = typeof globalThis extends { Response: { prototype: infer Declared } } ? Declared : WebResponse;
/** `AbortSignal`, as the author's types have it. */
export type HostAbortSignal = typeof globalThis extends { AbortSignal: { prototype: infer Declared } } ? Declared : WebAbortSignal;
