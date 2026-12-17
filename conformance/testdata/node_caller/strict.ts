// The three rules of JSON text (wire/wire-v2.md section 3) as a check made
// before JSON.parse reads a body, which would keep the last of two equal names
// and pass half of a surrogate pair on. No import and no dependency.
//
// The check reads RFC 8259 JSON from the first character to the last without
// recursion, so a deep text costs memory in proportion to its depth and nothing
// in call stack. It returns the first fault, or undefined for a text that is
// valid JSON under all three rules:
//
//   1. every name of an object is distinct once its escapes are decoded, compared
//      exactly (case and normalization count);
//   2. every name and string, after its escapes are decoded, is whole characters:
//      a high surrogate escape directly followed by a low one is one character,
//      any other surrogate is a fault. (The text itself is already decoded from
//      UTF-8, which the caller does strictly, so only escapes can produce one.)
//   3. at most 256 arrays and objects are open at once.
//
// A fault names the offset of the token and the rule, never the text.

export const MAX_DEPTH = 256;

const isDigit = (c: number): boolean => c >= 0x30 && c <= 0x39;
const isHigh = (u: number): boolean => u >= 0xd800 && u <= 0xdbff;
const isLow = (u: number): boolean => u >= 0xdc00 && u <= 0xdfff;

const LITERALS = ["true", "false", "null"] as const;

const SIMPLE_ESCAPES = new Map<string, string>([
  ['"', '"'],
  ["\\", "\\"],
  ["/", "/"],
  ["b", "\b"],
  ["f", "\f"],
  ["n", "\n"],
  ["r", "\r"],
  ["t", "\t"],
]);

type Reading = { text: string; end: number } | { fault: string };

// The offset of the first character from `from` that is not a tab, line feed, carriage return or space.
function skipSpace(text: string, from: number): number {
  let i = from;
  while (i < text.length) {
    const c = text.charCodeAt(i);
    if (c !== 0x20 && c !== 0x09 && c !== 0x0a && c !== 0x0d) break;
    i += 1;
  }
  return i;
}

// The string that starts at the quote at `start`, its escapes decoded.
function readString(text: string, start: number): Reading {
  let out = "";
  let run = start + 1;
  let i = start + 1;
  for (;;) {
    if (i >= text.length) return { fault: `the text ends inside a string that starts at offset ${start}` };
    const c = text.charCodeAt(i);
    if (c === 0x22) {
      return { text: out + text.slice(run, i), end: i + 1 };
    }
    if (c < 0x20) return { fault: `a control character inside a string, at offset ${i}` };
    if (isHigh(c) || isLow(c)) {
      // Written as itself, a surrogate is whole only as a high one directly followed by a low one.
      if (!isHigh(c) || !isLow(text.charCodeAt(i + 1))) return { fault: `half of a surrogate pair, at offset ${i}` };
      i += 2;
      continue;
    }
    if (c !== 0x5c) {
      i += 1;
      continue;
    }
    out += text.slice(run, i);
    const next = text[i + 1];
    if (next === undefined) return { fault: `the text ends inside an escape at offset ${i}` };
    const simple = SIMPLE_ESCAPES.get(next);
    if (simple !== undefined) {
      out += simple;
      i += 2;
    } else if (next === "u") {
      const unit = hex4(text, i + 2);
      if (unit < 0) return { fault: `an escape without four hexadecimal digits, at offset ${i}` };
      i += 6;
      if (isLow(unit)) return { fault: `half of a surrogate pair, at offset ${i - 6}` };
      if (isHigh(unit)) {
        const low = text[i] === "\\" && text[i + 1] === "u" ? hex4(text, i + 2) : -1;
        if (!isLow(low)) return { fault: `half of a surrogate pair, at offset ${i - 6}` };
        out += String.fromCharCode(unit, low);
        i += 6;
      } else {
        out += String.fromCharCode(unit);
      }
    } else {
      return { fault: `an unknown escape, at offset ${i}` };
    }
    run = i;
  }
}

// The value of the four hexadecimal digits at `at`, or -1.
function hex4(text: string, at: number): number {
  const digits = text.slice(at, at + 4);
  return /^[0-9A-Fa-f]{4}$/.test(digits) ? Number.parseInt(digits, 16) : -1;
}

// The end of the number at `start`, or -1 when it is not RFC 8259's.
function numberEnd(text: string, start: number): number {
  let i = start;
  if (text[i] === "-") i += 1;
  if (text[i] === "0") {
    i += 1;
  } else if (isDigit(text.charCodeAt(i))) {
    while (isDigit(text.charCodeAt(i))) i += 1;
  } else {
    return -1;
  }
  if (text[i] === ".") {
    i += 1;
    if (!isDigit(text.charCodeAt(i))) return -1;
    while (isDigit(text.charCodeAt(i))) i += 1;
  }
  if (text[i] === "e" || text[i] === "E") {
    i += 1;
    if (text[i] === "+" || text[i] === "-") i += 1;
    if (!isDigit(text.charCodeAt(i))) return -1;
    while (isDigit(text.charCodeAt(i))) i += 1;
  }
  return i;
}

/**
 * The first fault of `text` as one JSON text under the three rules, or undefined
 * when it has none. Never throws, however deep or large the text is.
 */
export function jsonFault(text: string): string | undefined {
  // One entry for each open container: the names of an object, undefined for an array.
  const open: (Set<string> | undefined)[] = [];
  // What comes next: a value, a value or the end of an array, a name, a name or the end of an object, or what follows a value.
  let want: "value" | "valueOrEnd" | "name" | "nameOrEnd" | "after" = "value";
  let i = skipSpace(text, 0);

  for (;;) {
    const c = text[i];
    if (want === "after") {
      const top = open[open.length - 1];
      if (open.length === 0) {
        return i === text.length ? undefined : `content after the value, at offset ${i}`;
      }
      if (c === ",") {
        want = top === undefined ? "value" : "name";
        i = skipSpace(text, i + 1);
      } else if ((c === "}" && top !== undefined) || (c === "]" && top === undefined)) {
        open.pop();
        i = skipSpace(text, i + 1);
      } else {
        return `${top === undefined ? "',' or ']'" : "',' or '}'"} expected at offset ${i}`;
      }
      continue;
    }

    if (want === "name" || want === "nameOrEnd") {
      if (c === "}" && want === "nameOrEnd") {
        open.pop();
        want = "after";
        i = skipSpace(text, i + 1);
        continue;
      }
      if (c !== '"') return `a name expected at offset ${i}`;
      const name = readString(text, i);
      if ("fault" in name) return name.fault;
      const names = open[open.length - 1]!;
      if (names.has(name.text)) return `a name given twice in one object, at offset ${i}`;
      names.add(name.text);
      i = skipSpace(text, name.end);
      if (text[i] !== ":") return `':' expected at offset ${i}`;
      i = skipSpace(text, i + 1);
      want = "value";
      continue;
    }

    // A value, or the end of an array that has none yet.
    if (c === "]" && want === "valueOrEnd") {
      open.pop();
      want = "after";
      i = skipSpace(text, i + 1);
      continue;
    }
    if (c === "{" || c === "[") {
      if (open.length >= MAX_DEPTH) return `more than ${MAX_DEPTH} arrays and objects open at once, at offset ${i}`;
      open.push(c === "{" ? new Set() : undefined);
      want = c === "{" ? "nameOrEnd" : "valueOrEnd";
      i = skipSpace(text, i + 1);
      continue;
    }
    if (c === '"') {
      const value = readString(text, i);
      if ("fault" in value) return value.fault;
      i = value.end;
    } else if (c === "-" || (c !== undefined && isDigit(c.charCodeAt(0)))) {
      const end = numberEnd(text, i);
      if (end < 0) return `a number that is not JSON, at offset ${i}`;
      i = end;
    } else {
      const word = LITERALS.find((candidate) => text.startsWith(candidate, i));
      if (word === undefined) return `a value expected at offset ${i}`;
      i += word.length;
    }
    want = "after";
    i = skipSpace(text, i);
  }
}
