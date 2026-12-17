// Names in code. The wire keeps a description's names as written; code uses
// their camelCase forms, and the generator and the codec take them from here,
// so the two can never disagree.

/**
 * The camelCase form of a method, parameter or field name (wire/interface.md §7):
 * split at every `_`, drop empty parts, keep the first, upper-case the first
 * character of each following part, join. It never ends in `_`.
 */
export function camelCase(name: string): string {
  const parts = name.split("_").filter((part) => part !== "");
  return parts.map((part, i) => (i === 0 ? part : part.charAt(0).toUpperCase() + part.slice(1))).join("");
}

// The members of Object.prototype (ECMAScript §20.1.3 and Annex B) and `then`:
// a method called so would shadow what JavaScript itself looks up (`then`
// makes an object a thenable). Written out, not read from the running engine,
// so generated code is the same wherever it is generated. Members holding `_`
// are left out: camelCase never produces them.
const RESERVED_METHODS: ReadonlySet<string> = new Set([
  "constructor",
  "hasOwnProperty",
  "isPrototypeOf",
  "propertyIsEnumerable",
  "toLocaleString",
  "toString",
  "valueOf",
  "then",
]);

/**
 * A method's name in code: its camelCase form, with a trailing `_` when that
 * is a member of `Object.prototype` or `then`. camelCase never ends in `_`, so
 * the escaped name cannot be another method's.
 */
export function methodName(wire: string): string {
  const name = camelCase(wire);
  return RESERVED_METHODS.has(name) ? `${name}_` : name;
}
