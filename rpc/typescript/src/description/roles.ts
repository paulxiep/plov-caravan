// What a value is by its position in the file (wire/interface.md §12). Which
// lists are sorted, which members are left out when empty and where the two
// fixed pairs are is decided by the path from the top-level object, not by
// the value's shape, so it is known before the structure is checked.

export type Role =
  | "other" // a position the format does not define
  | "root" // the top-level object
  | "methods" // the top-level "methods"
  | "method" // one method
  | "method-errors" // a method's "errors"
  | "params" // a method's "params"
  | "param" // one parameter
  | "default" // a parameter's "default" and everything in it: data
  | "defs" // the top-level "$defs"
  | "def" // one "$defs" entry
  | "def-required" // "required" in a "$defs" entry
  | "def-enum" // "enum" in a "$defs" entry
  | "errors" // the top-level "errors"
  | "error" // one declared error
  | "type" // a type: a schema, a result, details, items, a map's values, a field
  | "properties" // a struct's "properties", keyed by field name
  | "type-keyword" // the "type" member of a type or of a "$defs" entry
  | "any-of"; // the "anyOf" member of a type

const MEMBERS: Partial<Record<Role, Readonly<Record<string, Role>>>> = {
  root: { methods: "methods", $defs: "defs", errors: "errors" },
  method: { errors: "method-errors", params: "params", result: "type" },
  param: { default: "default", schema: "type" },
  def: { required: "def-required", enum: "def-enum", properties: "properties", type: "type-keyword" },
  error: { details: "type" },
  type: {
    items: "type",
    additionalProperties: "type",
    anyOf: "any-of",
    properties: "properties",
    type: "type-keyword",
  },
};

// Roles whose every member has one role, whatever its key.
const ALL_MEMBERS: Partial<Record<Role, Role>> = {
  default: "default",
  defs: "def",
  errors: "error",
  properties: "type",
};

const ELEMENTS: Partial<Record<Role, Role>> = {
  methods: "method",
  params: "param",
  "any-of": "type",
  default: "default",
};

/** The role of the value of member `key` of an object in `role`. */
export function memberRole(role: Role, key: string): Role {
  const named = MEMBERS[role];
  if (named !== undefined && Object.hasOwn(named, key)) return named[key]!;
  return ALL_MEMBERS[role] ?? "other";
}

/** The role of an element of a list in `role`. */
export function elementRole(role: Role): Role {
  return ELEMENTS[role] ?? "other";
}

/** A sorted list of strings, in which two equal entries are refused. */
export function isSortedStrings(role: Role): boolean {
  return role === "method-errors" || role === "def-required" || role === "def-enum";
}

/** A list the accepted form sorts: the methods by name, or a sorted list of strings. */
export function isSortedList(role: Role): boolean {
  return role === "methods" || isSortedStrings(role);
}

/** For a member left out when empty, the kind of its empty value. */
export function omittedWhenEmpty(role: Role, key: string): "object" | "array" | undefined {
  if (role === "root" && (key === "errors" || key === "$defs")) return "object";
  if ((role === "method" && key === "errors") || (role === "def" && key === "required")) return "array";
  return undefined;
}

/** One of the two fixed pairs: a nullable `type` list, or a nullable reference's `anyOf`. */
export function isPair(role: Role): boolean {
  return role === "type-keyword" || role === "any-of";
}
