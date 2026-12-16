// The model of an interface description (wire/interface.md §3, §4, §8).
//
// A reference stays a name and is never expanded, so a type that contains
// itself is an ordinary value. Everything is held in the order of the
// accepted form, which is the order the reader meets it in.

/** A JSON value. */
export type JsonValue = null | boolean | number | string | readonly JsonValue[] | { readonly [key: string]: JsonValue };

export const FORMAT = "build.caravanserai.interface";
export const SCHEMA_VERSION = "0.1.0";
export const MAX_SAFE_INTEGER = Number.MAX_SAFE_INTEGER;

/** A JSON object; the reader makes it with no prototype, so any key, `__proto__` included, is an own member. */
export interface JsonObjectValue {
  readonly [key: string]: JsonValue;
}

export type ScalarKind = "boolean" | "integer" | "number" | "string" | "bytes";

export type Type =
  | { readonly kind: ScalarKind; readonly nullable: boolean }
  | { readonly kind: "list"; readonly items: Type; readonly nullable: boolean }
  | { readonly kind: "map"; readonly values: Type; readonly nullable: boolean }
  | { readonly kind: "ref"; readonly name: string; readonly nullable: boolean };

export interface Field {
  readonly name: string;
  readonly schema: Type;
  /** False for an omittable field, whose type the format requires to be nullable. */
  readonly required: boolean;
}

export interface Struct {
  readonly kind: "struct";
  /** Sorted by name. */
  readonly fields: readonly Field[];
}

export interface Enum {
  readonly kind: "enum";
  /** Sorted. */
  readonly values: readonly string[];
}

export type NamedType = Struct | Enum;

export interface DeclaredError {
  /** Absent for an error declared without details. */
  readonly details?: Type;
}

export interface Param {
  readonly name: string;
  readonly schema: Type;
  /** Whether a caller may leave the parameter out. */
  readonly hasDefault: boolean;
  /** The default when `hasDefault`; `null` is a default too. */
  readonly default: JsonValue;
}

export interface Method {
  readonly name: string;
  /** In declared order. */
  readonly params: readonly Param[];
  /** Absent for a method that returns nothing. */
  readonly result?: Type;
  /** Sorted. */
  readonly errors: readonly string[];
}

export interface Description {
  readonly name: string;
  /** `M.n.p`. */
  readonly version: string;
  /** Sorted by name. */
  readonly methods: readonly Method[];
  /** Sorted by name. */
  readonly errors: ReadonlyMap<string, DeclaredError>;
  /** Sorted by name. */
  readonly types: ReadonlyMap<string, NamedType>;
}

/** A description read from a file: the content, and the digest of the file's bytes. */
export interface ReadDescription extends Description {
  /** `sha256:` and 64 lowercase hexadecimal digits. */
  readonly digest: string;
}

const TYPE_NAME = /^[A-Z][A-Za-z0-9]*$/;
const MEMBER_NAME = /^[a-z][a-z0-9_]*$/;
const VERSION = /^(0|[1-9][0-9]{0,15})\.(0|[1-9][0-9]{0,15})\.(0|[1-9][0-9]{0,15})$/;

/** An interface, declared-error or named-type name: `^[A-Z][A-Za-z0-9]*$`. */
export const isTypeName = (text: string): boolean => TYPE_NAME.test(text);

/** A method, parameter or struct-field name: `^[a-z][a-z0-9_]*$`. */
export const isMemberName = (text: string): boolean => MEMBER_NAME.test(text);

/**
 * `M.n.p` (§8): three components of ASCII digits, no leading zero on a
 * component of more than one digit, each at most 9007199254740991.
 */
export function isVersion(text: string): boolean {
  const match = VERSION.exec(text);
  return match !== null && match.slice(1).every((component) => Number(component) <= MAX_SAFE_INTEGER);
}
