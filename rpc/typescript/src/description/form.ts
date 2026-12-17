// Step 2 of reading: the byte form (wire/interface.md §10, §12, §13).
//
// The accepted form of a JSON value is defined once, by `canonicalMembers`
// and `canonicalItems`: members sorted by UTF-16 code units with the empty
// ones and a void result left out, sorted lists sorted, the two pairs in
// order. `checkForm` walks the file beside that form and reports the first
// place they differ; `normalize` gives the value in that form, for the formatter.

import type { JsonArray, JsonMember, JsonNode, JsonObject } from "../json.ts";
import { at, type Rule } from "./diagnostic.ts";
import { elementRole, isPair, isSortedList, memberRole, omittedWhenEmpty, type Role } from "./roles.ts";
import { compareUtf16, spellNumber, spellString } from "./text.ts";

const INDENT = "  ";

/** The value's first token as the accepted form writes it. */
function firstToken(node: JsonNode): string {
  switch (node.kind) {
    case "object":
      return "{";
    case "array":
      return "[";
    case "string":
      return spellString(node.value);
    case "number":
      return spellNumber(node.value);
    case "literal":
      return node.raw;
  }
}

/** The value of the first member called `key` of an object. */
export function member(node: JsonObject, key: string): JsonNode | undefined {
  return node.members.find((m) => m.key.value === key)?.value;
}

const isString = (node: JsonNode | undefined, text: string): boolean =>
  node !== undefined && node.kind === "string" && node.value === text;

/** `{"type": "null"}`: the null entry of a nullable reference, or a void result. */
function isNullType(node: JsonNode): boolean {
  return node.kind === "object" && node.members.length === 1 && node.members[0]!.key.value === "type" && isString(node.members[0]!.value, "null");
}

/** The rule under which the accepted form leaves `m` out, if it does. */
function dropped(role: Role, m: JsonMember): Rule | undefined {
  const empty = omittedWhenEmpty(role, m.key.value);
  if (empty === "object" && m.value.kind === "object" && m.value.members.length === 0) return "empty-member";
  if (empty === "array" && m.value.kind === "array" && m.value.items.length === 0) return "empty-member";
  if (role === "method" && m.key.value === "result" && isNullType(m.value)) return "void-result";
  return undefined;
}

/** The members the accepted form writes, in the order it writes them. */
function canonicalMembers(node: JsonObject, role: Role): JsonMember[] {
  return node.members.filter((m) => dropped(role, m) === undefined).sort((a, b) => compareUtf16(a.key.value, b.key.value));
}

function sortKey(node: JsonNode, role: Role): string | undefined {
  if (role === "methods") {
    if (node.kind !== "object") return undefined;
    const name = member(node, "name");
    return name?.kind === "string" ? name.value : undefined;
  }
  return node.kind === "string" ? node.value : undefined;
}

function pairSwapped(node: JsonArray, role: Role): boolean {
  if (!isPair(role) || node.items.length !== 2) return false;
  const [first, second] = node.items as [JsonNode, JsonNode];
  if (role === "type-keyword") return isString(first, "null") && !isString(second, "null");
  return isNullType(first) && !isNullType(second);
}

/**
 * The elements as the accepted form writes them. A sorted list is sorted
 * (stably: two methods of one name keep their order, for the meaning check to
 * refuse); one holding an entry with no string to sort by stays as it is, for
 * the structure check to refuse. A pair written null first is swapped.
 */
function canonicalItems(node: JsonArray, role: Role): JsonNode[] {
  const items = [...node.items];
  if (isSortedList(role)) {
    const keys = items.map((item) => sortKey(item, role));
    if (keys.every((key) => key !== undefined)) {
      return items
        .map((item, i) => ({ item, key: keys[i]! }))
        .sort((a, b) => compareUtf16(a.key, b.key))
        .map(({ item }) => item);
    }
    return items;
  }
  if (pairSwapped(node, role)) return [items[1]!, items[0]!];
  return items;
}

/** `node` in the accepted form, positions kept from the file for diagnostics. */
export function normalize(node: JsonNode, role: Role): JsonNode {
  if (node.kind === "object") {
    const members = canonicalMembers(node, role).map((m) => ({
      key: m.key,
      colon: m.colon,
      value: normalize(m.value, memberRole(role, m.key.value)),
    }));
    return { ...node, members };
  }
  if (node.kind === "array") {
    const element = elementRole(role);
    return { ...node, items: canonicalItems(node, role).map((item) => normalize(item, element)) };
  }
  return node;
}

function pairFirstText(node: JsonNode): string {
  if (node.kind === "object") {
    const ref = member(node, "$ref");
    if (ref?.kind === "string") return spellString(ref.value);
  }
  return firstToken(node);
}

const IS_SPACE = (b: number | undefined): boolean => b === 0x20 || b === 0x09 || b === 0x0a || b === 0x0d;
const FORMAT_HINT = "(the format command rewrites the file)";

class Walker {
  private readonly bytes: Uint8Array;

  constructor(bytes: Uint8Array) {
    this.bytes = bytes;
  }

  // Compares the whitespace bytes[start:end] with `want`; `next` is the token after it.
  private space(start: number, end: number, want: string, next: string): void {
    const bytes = this.bytes;
    const length = end - start;
    let i = 0;
    while (i < length && i < want.length && bytes[start + i] === want.charCodeAt(i)) i += 1;
    if (i === length && i === want.length) return;
    if (i < length && bytes[start + i] === 0x0d) {
      throw at(bytes, start + i, "line-ending", "\n", `lines end in LF only; remove the CR ${FORMAT_HINT}`);
    }
    let breaks = false;
    for (let j = start + 1; j < end && !breaks; j += 1) breaks = bytes[j] === 0x0a || bytes[j] === 0x0d;
    if (want.startsWith("\n") && bytes[start] === 0x0a && length > 0 && i >= 1 && !breaks) {
      throw at(
        this.bytes,
        start + 1,
        "indentation",
        want.slice(1),
        `indent each level by two spaces; this line takes ${want.length - 1} ${FORMAT_HINT}`,
      );
    }
    const expected = want.slice(i) + next;
    throw at(
      this.bytes,
      start + i,
      "layout",
      expected,
      `the whitespace here departs from the accepted layout; write ${JSON.stringify(expected)} ${FORMAT_HINT}`,
    );
  }

  // Checks the whitespace from `after` to the next token; returns that token's offset.
  private gap(after: number, want: string, next: string): number {
    let end = after;
    while (end < this.bytes.length && IS_SPACE(this.bytes[end])) end += 1;
    this.space(after, end, want, next);
    return end;
  }

  check(root: JsonNode): void {
    if (root.start !== 0) {
      const want = firstToken(root);
      throw at(
        this.bytes,
        0,
        "layout",
        want,
        `the file starts with ${JSON.stringify(want)}; remove what comes before it ${FORMAT_HINT}`,
      );
    }
    this.value(root, "root", 0);
    this.end(root);
  }

  private end(root: JsonNode): void {
    const start = root.end;
    const rest = this.bytes.subarray(start);
    if (rest.length === 1 && rest[0] === 0x0a) return;
    const cr = rest[0] === 0x0d ? 0 : rest[0] === 0x0a && rest[1] === 0x0d ? 1 : -1;
    if (cr >= 0) {
      throw at(this.bytes, start + cr, "line-ending", "\n", `lines end in LF only; remove the CR ${FORMAT_HINT}`);
    }
    if (rest.length === 0) {
      throw at(
        this.bytes,
        start,
        "final-newline",
        "\n",
        `the file ends in exactly one LF after the final '}'; add it ${FORMAT_HINT}`,
      );
    }
    if (rest[0] === 0x0a) {
      throw at(
        this.bytes,
        start + 1,
        "final-newline",
        "",
        `the file ends in exactly one LF after the final '}'; remove what follows it ${FORMAT_HINT}`,
      );
    }
    this.space(start, this.bytes.length, "\n", "");
  }

  private value(node: JsonNode, role: Role, depth: number): void {
    if (node.kind === "object") {
      this.object(node, role, depth);
    } else if (node.kind === "array") {
      this.array(node, role, depth);
    } else if (node.kind === "string") {
      const want = spellString(node.value);
      if (node.raw !== want) {
        throw at(
          this.bytes,
          node.start,
          "string-escape",
          want,
          `write the string as ${want}: escapes as RFC 8785 writes them, every other character as itself ${FORMAT_HINT}`,
        );
      }
    } else if (node.kind === "number") {
      const want = spellNumber(node.value);
      if (node.raw !== want) {
        throw at(
          this.bytes,
          node.start,
          "number-spelling",
          want,
          `spell the number ${want}, as RFC 8785 (ECMAScript) spells it ${FORMAT_HINT}`,
        );
      }
    }
  }

  private object(node: JsonObject, role: Role, depth: number): void {
    if (node.members.length === 0) {
      this.gap(node.start + 1, "", "}");
      return;
    }
    const order = canonicalMembers(node, role);
    let k = 0;
    let after = node.start + 1; // just after "{" or the previous ","
    const inner = "\n" + INDENT.repeat(depth + 1);
    node.members.forEach((m, i) => {
      const key = m.key;
      this.gap(after, inner, spellString(key.value));
      const rule = dropped(role, m);
      if (rule === "empty-member") {
        const spelled = spellString(key.value);
        throw at(
          this.bytes,
          key.start,
          rule,
          `no ${spelled}`,
          `an empty ${spelled} is left out; remove the member (the format command does)`,
        );
      }
      if (rule === "void-result") {
        throw at(
          this.bytes,
          key.start,
          rule,
          'no "result"',
          'a method that returns nothing has no "result"; remove the member (the format command does)',
        );
      }
      if (order[k] !== m) {
        const want = spellString(order[k]!.key.value);
        throw at(
          this.bytes,
          key.start,
          "key-order",
          want,
          `keys are sorted by UTF-16 code units; ${want} belongs here (the format command sorts them)`,
        );
      }
      k += 1;
      this.value(key, "other", depth + 1);
      this.gap(key.end, "", ":");
      this.gap(m.colon + 1, " ", firstToken(m.value));
      this.value(m.value, memberRole(role, key.value), depth + 1);
      if (i + 1 < node.members.length) after = this.gap(m.value.end, "", ",") + 1;
    });
    this.gap(node.members[node.members.length - 1]!.value.end, "\n" + INDENT.repeat(depth), "}");
  }

  private array(node: JsonArray, role: Role, depth: number): void {
    if (node.items.length === 0) {
      this.gap(node.start + 1, "", "]");
      return;
    }
    const order = canonicalItems(node, role);
    const swapped = pairSwapped(node, role);
    let after = node.start + 1;
    const inner = "\n" + INDENT.repeat(depth + 1);
    const element = elementRole(role);
    node.items.forEach((item, i) => {
      this.gap(after, inner, firstToken(item));
      if (i === 0 && swapped) {
        const want = pairFirstText(node.items[1]!);
        throw at(
          this.bytes,
          item.start,
          "pair-order",
          want,
          `a nullable type is written type first and null second; ${want} belongs first (the format command swaps them)`,
        );
      }
      if (order[i] !== item) {
        const want = spellString(sortKey(order[i]!, role)!);
        throw at(
          this.bytes,
          item.start,
          "list-order",
          want,
          `this list is sorted by UTF-16 code units; ${want} belongs here (the format command sorts it)`,
        );
      }
      this.value(item, element, depth + 1);
      if (i + 1 < node.items.length) after = this.gap(item.end, "", ",") + 1;
    });
    this.gap(node.items[node.items.length - 1]!.end, "\n" + INDENT.repeat(depth), "]");
  }
}

/** Step 2: throws the `Diagnostic` of the first place the file departs from the accepted form. */
export function checkForm(bytes: Uint8Array, root: JsonNode): void {
  new Walker(bytes).check(root);
}
