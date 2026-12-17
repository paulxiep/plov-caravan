// The errors a wagon's code sees (wire/interface.md §6). The names and their
// meaning are those of every Caravan SDK: a remote error carries what the
// provider answered; a declared error is one a method lists, caught by its class.

import { type Refusal, type RefusalCode, refusalLine } from "./resolve.ts";

/** Base class of every Caravan RPC error. */
export class RpcError extends Error {
  static {
    this.prototype.name = "RpcError";
  }
}

/** What `RpcRemoteError` takes besides its code and message. */
export interface RemoteErrorOptions extends ErrorOptions {
  /** The error's details as the provider sent them; `undefined` and `null` both mean none. */
  readonly details?: unknown;
}

/**
 * A logical failure a provider answered with (`ok: false`): its code, its
 * message and its details as sent. A caller receives it for a code the
 * method does not declare, or whose details do not match the declaration.
 */
export class RpcRemoteError extends RpcError {
  static {
    this.prototype.name = "RpcRemoteError";
  }

  /** The error's code on the wire. */
  readonly code: string;
  /** The details as sent, or `undefined` when there are none. */
  readonly details: unknown;

  constructor(code: string, message: string, options?: RemoteErrorOptions) {
    super(message, options?.cause === undefined ? undefined : { cause: options.cause });
    this.code = code;
    this.details = options?.details ?? undefined;
  }
}

/** The arguments of a declared error's constructor: details are required exactly when the error declares them. */
export type DeclaredErrorArguments<Details> = [Details] extends [undefined]
  ? [message?: string, options?: ErrorOptions]
  : [message: string, options: ErrorOptions & { readonly details: Details }];

/**
 * Base of an error a description declares. A generated class fixes its wire
 * code with a static `code`, and its details type with `Details` (`undefined`
 * for an error declared without details):
 *
 *     throw new RateLimited("slow down", { details: { waitMs: 250 } });
 *
 * A declared error is an `RpcRemoteError`, so code that catches the remote
 * error catches it too. Its `name` is its wire code.
 */
export abstract class RpcDeclaredError<Code extends string = string, Details = undefined> extends RpcRemoteError {
  static {
    Object.defineProperty(this.prototype, "name", {
      configurable: true,
      get(this: RpcDeclaredError): string {
        return this.code;
      },
    });
  }

  /** The error's code on the wire; the generated subclass fixes it. */
  declare static readonly code: string;
  declare readonly code: Code;
  declare readonly details: Details;

  constructor(...[message, options]: DeclaredErrorArguments<Details>) {
    const code: unknown = (new.target as unknown as { readonly code?: unknown }).code;
    if (typeof code !== "string") throw new TypeError(`${new.target.name} has no static code; generate its module again`);
    const details: unknown = (options as { readonly details?: unknown } | undefined)?.details;
    super(code, message ?? "", options?.cause === undefined ? { details } : { cause: options.cause, details });
  }
}

/**
 * A call the contract refuses (HTTP 400, 404 or 413), or one refused before it
 * is sent or run (status 0): an argument that does not fit the description, a
 * callee this process cannot reach. `code` names the refusal (`bad-argument`,
 * `interface-mismatch`, `no-provider`, …); it may be empty when the answer
 * carried none.
 */
export class RpcContractError extends RpcError {
  static {
    this.prototype.name = "RpcContractError";
  }

  /** The HTTP status, or 0 when nothing was answered. */
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

/** The provider refused the caller's credential (HTTP 401). */
export class RpcAuthError extends RpcContractError {
  static {
    this.prototype.name = "RpcAuthError";
  }
}

/** What `RpcTransportError` takes besides its message. */
export interface TransportErrorOptions extends ErrorOptions {
  /** The HTTP status; 0 (the default) when no response completed. */
  readonly status?: number;
  /** The answer's error code, when it carried one. */
  readonly code?: string;
}

/**
 * The call did not complete as the wire states: no connection, a deadline
 * passed, a redirect, a 5xx, or a 200 answer whose headers, envelope or
 * result break the contract. It is never retried.
 */
export class RpcTransportError extends RpcError {
  static {
    this.prototype.name = "RpcTransportError";
  }

  readonly status: number;
  readonly code: string;

  constructor(message: string, options?: TransportErrorOptions) {
    super(message, options?.cause === undefined ? undefined : { cause: options.cause });
    this.status = options?.status ?? 0;
    this.code = options?.code ?? "";
  }
}

/**
 * The start-up contract refused the settings or the wagons: `code` is the
 * refusal's code and `names` the settings or interfaces it names, never a
 * value. `line` is the refusal as a process writes it to standard error.
 * It is not an `RpcError`: no call was made.
 */
export class StartupRefusal extends Error {
  static {
    this.prototype.name = "StartupRefusal";
  }

  readonly code: RefusalCode;
  readonly names: readonly string[];
  readonly line: string;

  constructor(refusal: Refusal) {
    const line = refusalLine(refusal);
    super(line);
    this.code = refusal.code;
    this.names = Object.freeze([...refusal.names]);
    this.line = line;
  }
}
