// The marker of a generated module: its first two statements, read by the
// grammar the wagon list reads them by (wire/wagons.md §6.6), and nothing
// after them. The generator decides from this what a file it finds is; no
// search over the file's text decides anything.
//
//   head      = [byte-order mark] [#! line] { directive } import const
//   directive = STRING end
//   import    = "import" "*" "as" "$" "from" STRING(caravan-rpc/generated) end
//   const     = "const" "$pin" "=" "$" "." ("wagon" | "caller") "(" STRING "," … "," STRING [","] ")" last
//
// Only a head read in full, five plain strings and a statement that ends as
// the grammar says, gives a marker; any fault gives none. The list's first
// test comes before the grammar: a file that nowhere holds the bytes
// `caravan-rpc/generated` between two equal quotation marks has no marker,
// even when its import names the package with an escape.

import { decodeUtf8, encodeUtf8, firstInvalidUtf8, sequenceSize } from "../utf8.ts";

/** What a generated module's first two statements state. */
export interface Marker {
  /** `$.wagon(…)` declares the wagon; `$.caller(…)` only calls it. */
  readonly role: "wagon" | "caller";
  /** The output form: "ts" or "js" when the generator wrote it, but any string as read. */
  readonly form: string;
  /** The description's path from the module. */
  readonly description: string;
  readonly name: string;
  readonly version: string;
  readonly digest: string;
}

const PACKAGE = "caravan-rpc/generated";
const ARGUMENTS = 5;

/** The marker at the head of `bytes`, or undefined when the head is not one in full. */
export function readMarker(bytes: Uint8Array): Marker | undefined {
  if (!mentions(bytes)) return undefined;
  const r = new Reader(bytes);
  try {
    return r.head();
  } catch (caught) {
    if (caught === NO_MARKER) return undefined;
    throw caught;
  }
}

/** The list's first test (wire/wagons.md §6.6): the package's name between two equal quotation marks, anywhere, by its bytes alone. */
function mentions(bytes: Uint8Array): boolean {
  const name = encodeUtf8(PACKAGE);
  for (const quote of [QUOTE, APOSTROPHE]) {
    const needle = Uint8Array.from([quote, ...name, quote]);
    for (let i = bytes.indexOf(quote); i >= 0 && i + needle.length <= bytes.length; i = bytes.indexOf(quote, i + 1)) {
      if (needle.every((b, k) => bytes[i + k] === b)) return true;
    }
  }
  return false;
}

const NO_MARKER = Symbol("no marker");

function fail(): never {
  throw NO_MARKER;
}

/** A character at a byte offset: its code point (U+FFFD for a byte that is not UTF-8) and its length. */
function charAt(data: Uint8Array, i: number): [number, number] {
  const b = data[i]!;
  if (b < 0x80) return [b, 1];
  const size = sequenceSize(data, i);
  if (size === 0) return [0xfffd, 1];
  const point =
    size === 2
      ? ((b & 0x1f) << 6) | (data[i + 1]! & 0x3f)
      : size === 3
        ? ((b & 0x0f) << 12) | ((data[i + 1]! & 0x3f) << 6) | (data[i + 2]! & 0x3f)
        : ((b & 0x07) << 18) | ((data[i + 1]! & 0x3f) << 12) | ((data[i + 2]! & 0x3f) << 6) | (data[i + 3]! & 0x3f);
  return [point, size];
}

/** Whether a code point outside ASCII is a space of the language, or a line terminator. */
function spaceOrNewline(point: number): "space" | "newline" | undefined {
  if (point === 0x2028 || point === 0x2029) return "newline";
  if (
    point === 0xa0 ||
    point === 0xfeff ||
    point === 0x1680 ||
    (point >= 0x2000 && point <= 0x200a) ||
    point === 0x202f ||
    point === 0x205f ||
    point === 0x3000
  ) {
    return "space";
  }
  return undefined;
}

const LF = 0x0a;
const CR = 0x0d;
const QUOTE = 0x22;
const APOSTROPHE = 0x27;
const BACKSLASH = 0x5c;

class Reader {
  private readonly data: Uint8Array;
  private at = 0;
  /** The last skip passed a line terminator. */
  private newline = false;

  constructor(data: Uint8Array) {
    this.data = data;
  }

  head(): Marker | undefined {
    const d = this.data;
    if (d[0] === 0xef && d[1] === 0xbb && d[2] === 0xbf) this.at = 3;
    if (d[this.at] === 0x23 && d[this.at + 1] === 0x21) this.toLineEnd();
    this.directives();
    if (!this.importStatement()) return undefined;
    if (!this.keyword("const") || !this.keyword("$pin") || !this.punct(0x3d) || !this.keyword("$") || !this.punct(0x2e)) return undefined;
    const role = this.keyword("wagon") ? "wagon" : this.keyword("caller") ? "caller" : fail();
    if (!this.punct(0x28)) return undefined;
    const values = this.arguments();
    this.last();
    const [form, description, name, version, digest] = values as [string, string, string, string, string];
    return { role, form, description, name, version, digest };
  }

  /** Reads each statement that is only a string; stops before the first token that is not one. */
  private directives(): void {
    for (;;) {
      this.skip();
      const c = this.data[this.at];
      if (c !== QUOTE && c !== APOSTROPHE) return;
      this.str();
      this.end();
    }
  }

  private importStatement(): boolean {
    if (!this.keyword("import") || !this.punct(0x2a) || !this.keyword("as") || !this.keyword("$") || !this.keyword("from")) return false;
    this.skip();
    const c = this.data[this.at];
    if (c !== QUOTE && c !== APOSTROPHE) return false;
    if (this.str() !== PACKAGE) return false;
    this.end();
    return true;
  }

  /** The five arguments and the closing parenthesis, with one comma allowed after the fifth. */
  private arguments(): string[] {
    const values: string[] = [];
    for (let i = 0; i < ARGUMENTS; i++) {
      this.skip();
      const c = this.data[this.at];
      if (c !== QUOTE && c !== APOSTROPHE) fail();
      values.push(this.str());
      this.skip();
      const next = this.data[this.at];
      if (next === 0x2c) {
        this.at++;
      } else if (next === 0x29 && i === ARGUMENTS - 1) {
        this.at++;
        return values;
      } else {
        fail();
      }
    }
    if (!this.punct(0x29)) fail();
    return values;
  }

  /** What may follow the call: ";", the end of the file, or a line terminator before a word other than in or instanceof. */
  private last(): void {
    this.skip();
    if (this.at === this.data.length || this.data[this.at] === 0x3b) return;
    const c = this.data[this.at]!;
    if (!this.newline || (c >= 0x30 && c <= 0x39)) fail();
    const w = this.word();
    if (w === "" || w === "in" || w === "instanceof") fail();
  }

  /** The end of a statement: ";", or a line terminator before the next token. */
  private end(): void {
    this.skip();
    if (this.data[this.at] === 0x3b) {
      this.at++;
      return;
    }
    if (!this.newline) fail();
  }

  private punct(c: number): boolean {
    this.skip();
    if (this.data[this.at] !== c) return false;
    this.at++;
    return true;
  }

  private keyword(w: string): boolean {
    this.skip();
    if (this.word() !== w) return false;
    this.at += w.length;
    return true;
  }

  /** The identifier at the reader: ASCII letters, digits, _ and $, and every character outside ASCII that is not a space or a line terminator. */
  private word(): string {
    const d = this.data;
    let i = this.at;
    while (i < d.length) {
      const c = d[i]!;
      if (c < 0x80) {
        const letter = (c | 0x20) >= 0x61 && (c | 0x20) <= 0x7a;
        if (!(c === 0x5f || c === 0x24 || (c >= 0x30 && c <= 0x39) || letter)) break;
        i++;
        continue;
      }
      const [point, size] = charAt(d, i);
      if (spaceOrNewline(point) !== undefined) break;
      i += size;
    }
    // A word compared to a keyword is ASCII; anything else only has to differ.
    let out = "";
    for (let k = this.at; k < i; k++) out += String.fromCharCode(d[k]!);
    return out;
  }

  /** Moves past spaces, line terminators and comments, noting whether a line terminator was among them. */
  private skip(): void {
    const d = this.data;
    this.newline = false;
    while (this.at < d.length) {
      const c = d[this.at]!;
      if (c === 0x20 || c === 0x09 || c === 0x0b || c === 0x0c) {
        this.at++;
      } else if (c === LF || c === CR) {
        this.newline = true;
        this.at++;
      } else if (c === 0x2f && d[this.at + 1] === 0x2f) {
        this.toLineEnd();
      } else if (c === 0x2f && d[this.at + 1] === 0x2a) {
        let j = this.at + 2;
        while (j + 1 < d.length && !(d[j] === 0x2a && d[j + 1] === 0x2f)) j++;
        if (j + 1 >= d.length) fail();
        if (this.holdsLineTerminator(this.at + 2, j)) this.newline = true;
        this.at = j + 2;
      } else if (c < 0x80) {
        return;
      } else {
        const [point, size] = charAt(d, this.at);
        const kind = spaceOrNewline(point);
        if (kind === undefined) return;
        if (kind === "newline") this.newline = true;
        this.at += size;
      }
    }
  }

  private toLineEnd(): void {
    const d = this.data;
    while (this.at < d.length) {
      const c = d[this.at]!;
      if (c === LF || c === CR) return;
      if (c >= 0x80 && spaceOrNewline(charAt(d, this.at)[0]) === "newline") return;
      this.at++;
    }
  }

  private holdsLineTerminator(from: number, to: number): boolean {
    for (let i = from; i < to; ) {
      const c = this.data[i]!;
      if (c === LF || c === CR) return true;
      const [point, size] = charAt(this.data, i);
      if (c >= 0x80 && spaceOrNewline(point) === "newline") return true;
      i += size;
    }
    return false;
  }

  /** The value of the string at the reader, which stands at a quotation mark; a string that is not plain fails. */
  private str(): string {
    const d = this.data;
    const quote = d[this.at]!;
    let j = this.at + 1;
    for (;;) {
      if (j >= d.length) fail();
      const c = d[j]!;
      if (c === quote) break;
      if (c === LF || c === CR) fail();
      if (c === BACKSLASH) {
        if (j + 1 >= d.length || d[j + 1] === LF || d[j + 1] === CR) fail();
        j += 2;
      } else {
        j++;
      }
    }
    const body = d.subarray(this.at + 1, j);
    this.at = j + 1;
    return decode(body);
  }
}

const CONTROLS: Readonly<Record<string, number>> = { b: 8, f: 12, n: 10, r: 13, t: 9, v: 11 };

/** The value of a string's body, with the escapes the grammar lists and no other. */
function decode(body: Uint8Array): string {
  const out: number[] = [];
  const push = (point: number): void => {
    for (const b of encodeUtf8(String.fromCodePoint(point))) out.push(b);
  };
  for (let i = 0; i < body.length; ) {
    if (body[i] !== BACKSLASH) {
      out.push(body[i]!);
      i++;
      continue;
    }
    const e = String.fromCharCode(body[i + 1]!);
    if (e === "\\" || e === "'" || e === '"') {
      out.push(body[i + 1]!);
      i += 2;
    } else if (e in CONTROLS) {
      out.push(CONTROLS[e]!);
      i += 2;
    } else if (e === "x") {
      const v = hex(body, i + 2, 2);
      push(v);
      i += 4;
    } else if (e === "u") {
      let [v, n] = unicodeEscape(body, i);
      if (v >= 0xd800 && v <= 0xdbff) {
        const [low, after] = unicodeEscapeAt(body, n);
        if (low < 0xdc00 || low > 0xdfff) fail();
        v = 0x10000 + ((v - 0xd800) << 10) + (low - 0xdc00);
        n = after;
      }
      if (v >= 0xd800 && v <= 0xdfff) fail();
      push(v);
      i = n;
    } else {
      fail();
    }
  }
  const bytes = Uint8Array.from(out);
  if (firstInvalidUtf8(bytes) >= 0) fail();
  return decodeUtf8(bytes);
}

/** A \u escape at body[i:] that must be there: its value and the offset after it. */
function unicodeEscapeAt(body: Uint8Array, i: number): [number, number] {
  if (body[i] !== BACKSLASH || body[i + 1] !== 0x75) fail();
  return unicodeEscape(body, i);
}

/** \uHHHH or \u{H…} at body[i:]. */
function unicodeEscape(body: Uint8Array, i: number): [number, number] {
  if (body[i + 2] !== 0x7b) return [hex(body, i + 2, 4), i + 6];
  let v = 0;
  let j = i + 3;
  for (; j < body.length && body[j] !== 0x7d; j++) {
    v = v * 16 + digit(body[j]!);
    if (v > 0x10ffff) fail();
  }
  if (j === i + 3 || j === body.length) fail();
  return [v, j + 1];
}

function hex(body: Uint8Array, i: number, n: number): number {
  if (i + n > body.length) fail();
  let v = 0;
  for (let k = i; k < i + n; k++) v = v * 16 + digit(body[k]!);
  return v;
}

function digit(c: number): number {
  if (c >= 0x30 && c <= 0x39) return c - 0x30;
  const lower = c | 0x20;
  if (lower >= 0x61 && lower <= 0x66) return lower - 0x61 + 10;
  return fail();
}
