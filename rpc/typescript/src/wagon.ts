// Wagons and callers: the values a generated module exports.
//
// A generated module begins with its pin, `$.wagon(...)` or `$.caller(...)`,
// whose five strings the wagon list reads from the source; the module's value
// is the pin applied to the module's error classes and its contract. The pin
// writes the contract in the exact byte form and reads it back, so a module
// whose contract is not its description's (by name, version or digest) fails
// as it loads. The value is opaque and frozen: what the SDK needs from it is
// kept here, out of reach of application code.

import { Diagnostic } from "./description/diagnostic.ts";
import { MAX_DEPTH } from "./description/json-text.ts";
import { isTypeName, isVersion, type JsonValue, type ReadDescription } from "./description/model.ts";
import { read } from "./description/reader.ts";
import { renderDocument } from "./description/writer.ts";
import { RpcDeclaredError } from "./errors.ts";

declare const callerOf: unique symbol;
declare const providerOf: unique symbol;

/**
 * A described interface that code can call: `T` is what a caller calls. A
 * provider module's `Wagon` is a `Caller` too.
 */
export interface Caller<T> {
  readonly [callerOf]: (caller: T) => T;
}

/** A described interface that code can call and provide: `P` is what a provider implements. */
export interface Wagon<T, P> extends Caller<T> {
  readonly [providerOf]: (provider: P) => P;
}

/** The output form a module was generated in. */
export type Form = "ts" | "js";

/** A declared error class of a generated module. */
export type DeclaredErrorClass = (abstract new (...args: never[]) => RpcDeclaredError<string, unknown>) & {
  readonly code: string;
};

/** What the SDK knows of a wagon or caller. */
export interface WagonInternals {
  /** Whether the module was generated with `--caller`. */
  readonly caller: boolean;
  readonly form: Form;
  /** The description's path from the module, as the pin states it. */
  readonly path: string;
  /** The contract, read as a description. */
  readonly description: ReadDescription;
  /** The contract as the module states it: the description's JSON value, deeply frozen. */
  readonly contract: JsonValue;
  /** The module's error class of each declared error, by wire code. */
  readonly errors: ReadonlyMap<string, DeclaredErrorClass>;
}

const internals = new WeakMap<object, WagonInternals>();

// Every wagon and caller loaded, in load order: loading a module is what makes
// its interface known to the start-up checks.
const pinned: object[] = [];

/** The SDK's view of a wagon or caller, or undefined for any other value. */
export function wagonInternals(value: unknown): WagonInternals | undefined {
  return typeof value === "object" && value !== null ? internals.get(value) : undefined;
}

/** Applies a provider module's pin. */
export type WagonPin = <T, P>(errors: readonly DeclaredErrorClass[], contract: object) => Wagon<T, P>;
/** Applies a caller module's pin. */
export type CallerPin = <T>(errors: readonly DeclaredErrorClass[], contract: object) => Caller<T>;

const DIGEST = /^sha256:[0-9a-f]{64}$/;

function refuse(what: string): never {
  throw new TypeError(`caravan-rpc: ${what}; generate the module again with caravan-rpc generate`);
}

// A deeply frozen copy of a JSON value, objects without a prototype.
function frozenJson(value: unknown, depth: number): JsonValue {
  if (value === null || typeof value === "boolean" || typeof value === "string") return value;
  if (typeof value === "number") {
    if (!Number.isFinite(value)) refuse("the contract holds a number that is not finite");
    return value;
  }
  if (depth > MAX_DEPTH) refuse(`the contract nests deeper than ${MAX_DEPTH}`);
  if (Array.isArray(value)) return Object.freeze(value.map((item: unknown) => frozenJson(item, depth + 1)));
  const prototype: unknown = typeof value === "object" ? Object.getPrototypeOf(value) : undefined;
  if (prototype === Object.prototype || prototype === null) {
    const object = value as Record<string, unknown>;
    const out: Record<string, JsonValue> = Object.create(null);
    for (const key of Object.keys(object)) out[key] = frozenJson(object[key], depth + 1);
    return Object.freeze(out);
  }
  return refuse("the contract holds a value that is not JSON");
}

function pin(form: string, path: string, name: string, version: string, digest: string, caller: boolean) {
  if (form !== "ts" && form !== "js") refuse(`the output form ${JSON.stringify(form)} is neither "ts" nor "js"`);
  if (typeof path !== "string" || !path.endsWith(".interface.json")) refuse("the description's path does not end in .interface.json");
  if (typeof name !== "string" || !isTypeName(name)) refuse(`${JSON.stringify(name)} is not an interface name`);
  if (typeof version !== "string" || !isVersion(version)) refuse(`${JSON.stringify(version)} is not a version M.n.p`);
  if (typeof digest !== "string" || !DIGEST.test(digest)) refuse(`${JSON.stringify(digest)} is not a digest sha256:<64 hex digits>`);
  return (errors: readonly DeclaredErrorClass[], contract: object): object => {
    const copy = frozenJson(contract, 1);
    let description: ReadDescription;
    try {
      description = read(renderDocument(copy));
    } catch (caught) {
      if (caught instanceof Diagnostic) refuse(`the contract of ${name} is not a valid description: ${caught.rule}: ${caught.message}`);
      throw caught;
    }
    if (description.name !== name || description.version !== version || description.digest !== digest) {
      refuse(
        `the contract states ${description.name}@${description.version} ${description.digest}, ` +
          `but the module's pin states ${name}@${version} ${digest}`,
      );
    }
    const classes = new Map<string, DeclaredErrorClass>();
    for (const error of errors) {
      if (typeof error !== "function" || !(error.prototype instanceof RpcDeclaredError) || typeof error.code !== "string") {
        refuse(`an error class of ${name} is not a declared error`);
      }
      if (!description.errors.has(error.code) || classes.has(error.code)) {
        refuse(`the error class ${error.name} of ${name} has the code ${JSON.stringify(error.code)}, which is not one declared error`);
      }
      classes.set(error.code, error);
    }
    for (const code of description.errors.keys()) if (!classes.has(code)) refuse(`${name} declares ${code}, and the module has no class for it`);
    const value = Object.freeze(Object.create(null, { [Symbol.toStringTag]: { value: caller ? "Caller" : "Wagon" } }));
    internals.set(value, { caller, form, path, description, contract: copy, errors: classes });
    pinned.push(value);
    return value;
  };
}

/**
 * The pin of a provider module: its output form, the description's path from
 * the module, and the interface's name, version and digest. A generated module
 * calls it in its second statement, with literal strings only.
 */
export function wagon(form: Form, path: string, name: string, version: string, digest: string): WagonPin {
  return pin(form, path, name, version, digest, false) as WagonPin;
}

/** The pin of a caller module (`caravan-rpc generate --caller`); see `wagon`. */
export function caller(form: Form, path: string, name: string, version: string, digest: string): CallerPin {
  return pin(form, path, name, version, digest, true) as CallerPin;
}

/** Every wagon and caller whose module has loaded, in load order. */
export function pinnedWagons(): readonly object[] {
  return pinned;
}
