// One lossless JSON tokenizer, shared by everything that reads JSON bytes.
//
// JSON.parse erases what the readers of this package must see: the spelling
// of a number (7.0 is not 7 to a strict reader), a second member with the same
// key, the byte offset of every token, and half of a surrogate pair. This
// keeps all of them. It decides syntax only; what a reader accepts (a key
// twice, a number spelled one way) is that reader's own rule.

import { decodeUtf8, sequenceSize } from "./utf8.ts";

/** What every value records: its first byte, the offset after its last, and its depth. */
interface At {
  /** Offset of the value's first byte. */
  readonly start: number;
  /** Offset just after its last byte. */
  readonly end: number;
  /** How many arrays and objects hold it, itself included when it is one: the top-level object is 1. */
  readonly depth: number;
}

export interface JsonObject extends At {
  readonly kind: "object";
  /** Every member in file order, a repeated key included. */
  readonly members: readonly JsonMember[];
}

export interface JsonMember {
  readonly key: JsonString;
  /** Offset of the colon. */
  readonly colon: number;
  readonly value: JsonNode;
}

export interface JsonArray extends At {
  readonly kind: "array";
  readonly items: readonly JsonNode[];
}

export interface JsonString extends At {
  readonly kind: "string";
  /** The text, escapes resolved; it may hold half of a surrogate pair. */
  readonly value: string;
  /** The source text, quotes included. */
  readonly raw: string;
  /** Whether the text holds half of a surrogate pair. */
  readonly lone: boolean;
}

export interface JsonNumber extends At {
  readonly kind: "number";
  /** The source text, as written. */
  readonly raw: string;
  /** The IEEE-754 double it denotes: finite, unless the parse kept a number outside its range, which is then ±Infinity. */
  readonly value: number;
}

export interface JsonLiteral extends At {
  readonly kind: "literal";
  readonly raw: "true" | "false" | "null";
  readonly value: boolean | null;
}

export type JsonNode = JsonObject | JsonArray | JsonString | JsonNumber | JsonLiteral;

/** A syntax fault: the offset of the first byte of the token where parsing fails, and why. */
export interface JsonSyntaxFault {
  readonly offset: number;
  readonly reason: string;
}

export type JsonParse = { readonly ok: true; readonly value: JsonNode } | { readonly ok: false; readonly fault: JsonSyntaxFault };

export interface JsonOptions {
  /** Where the text begins (after a byte-order mark the caller skipped, say). */
  readonly start?: number;
  /** The deepest an array or object may open; one that would open deeper is a syntax fault at its bracket. */
  readonly maxDepth: number;
  /**
   * A number outside the range of an IEEE-754 double, such as `1e400`: a syntax
   * fault at the number (the default), or kept, for the reader to refuse.
   */
  readonly outOfRange?: "fault" | "keep";
}

class Fault {
  readonly offset: number;
  readonly reason: string;

  constructor(offset: number, reason: string) {
    this.offset = offset;
    this.reason = reason;
  }
}

const WHITESPACE = new Set([0x20, 0x09, 0x0a, 0x0d]);
const SHORT_ESCAPES = new Map<number, string>([
  [0x22, '"'],
  [0x5c, "\\"],
  [0x2f, "/"],
  [0x62, "\b"],
  [0x66, "\f"],
  [0x6e, "\n"],
  [0x72, "\r"],
  [0x74, "\t"],
]);
const LITERALS = [
  ["true", true],
  ["false", false],
  ["null", null],
] as const;

const isDigit = (b: number | undefined): boolean => b !== undefined && b >= 0x30 && b <= 0x39;

function hexValue(b: number | undefined): number {
  if (b === undefined) return -1;
  if (b >= 0x30 && b <= 0x39) return b - 0x30;
  if (b >= 0x61 && b <= 0x66) return b - 0x57;
  if (b >= 0x41 && b <= 0x46) return b - 0x37;
  return -1;
}

/**
 * Parses `bytes` as exactly one JSON value (RFC 8259), whitespace around it allowed.
 * Never throws: any input gives the value or the first syntax fault.
 */
export function parseJson(bytes: Uint8Array, options: JsonOptions): JsonParse {
  const parser = new Parser(bytes, options);
  try {
    parser.skipSpace();
    const value = parser.value(0);
    parser.skipSpace();
    if (parser.pos < bytes.length) throw new Fault(parser.pos, "content after the value");
    return { ok: true, value };
  } catch (caught) {
    if (caught instanceof Fault) return { ok: false, fault: { offset: caught.offset, reason: caught.reason } };
    throw caught;
  }
}

/** Line and column (both from 1, the column in UTF-8 bytes) of `offset`; `bytes.length` is the end of the file. */
export function lineColumn(bytes: Uint8Array, offset: number): { line: number; column: number } {
  let line = 1;
  let lineStart = 0;
  for (let i = 0; i < offset && i < bytes.length; i += 1) {
    if (bytes[i] === 0x0a) {
      line += 1;
      lineStart = i + 1;
    }
  }
  return { line, column: offset - lineStart + 1 };
}

class Parser {
  pos: number;
  private readonly bytes: Uint8Array;
  private readonly maxDepth: number;
  private readonly keepsOutOfRange: boolean;

  constructor(bytes: Uint8Array, options: JsonOptions) {
    this.bytes = bytes;
    this.pos = options.start ?? 0;
    this.maxDepth = options.maxDepth;
    this.keepsOutOfRange = options.outOfRange === "keep";
  }

  skipSpace(): void {
    while (this.pos < this.bytes.length && WHITESPACE.has(this.bytes[this.pos]!)) this.pos += 1;
  }

  // A value held by `outer` containers.
  value(outer: number): JsonNode {
    const c = this.bytes[this.pos];
    if (c === undefined) throw new Fault(this.pos, "the text ends where a value belongs");
    if ((c === 0x7b || c === 0x5b) && outer + 1 > this.maxDepth) {
      throw new Fault(this.pos, `arrays and objects nested more than ${this.maxDepth} deep`);
    }
    if (c === 0x7b) return this.object(outer + 1);
    if (c === 0x5b) return this.array(outer + 1);
    if (c === 0x22) return this.string(outer);
    if (c === 0x2d || isDigit(c)) return this.number(outer);
    for (const [word, value] of LITERALS) {
      if (this.startsWith(word)) {
        const start = this.pos;
        this.pos += word.length;
        return { kind: "literal", start, end: this.pos, depth: outer, raw: word, value };
      }
    }
    throw new Fault(this.pos, "a value expected");
  }

  private startsWith(word: string): boolean {
    for (let i = 0; i < word.length; i += 1) {
      if (this.bytes[this.pos + i] !== word.charCodeAt(i)) return false;
    }
    return true;
  }

  private expect(byte: number, what: string): void {
    if (this.bytes[this.pos] !== byte) throw new Fault(this.pos, what);
    this.pos += 1;
  }

  private object(depth: number): JsonObject {
    const start = this.pos;
    const members: JsonMember[] = [];
    this.pos += 1;
    this.skipSpace();
    if (this.bytes[this.pos] === 0x7d) {
      this.pos += 1;
      return { kind: "object", start, end: this.pos, depth, members };
    }
    for (;;) {
      this.skipSpace();
      if (this.bytes[this.pos] !== 0x22) throw new Fault(this.pos, "a key (a string) expected");
      const key = this.string(depth);
      this.skipSpace();
      const colon = this.pos;
      this.expect(0x3a, "':' expected after a key");
      this.skipSpace();
      members.push({ key, colon, value: this.value(depth) });
      this.skipSpace();
      const c = this.bytes[this.pos];
      this.pos += 1;
      if (c === 0x2c) continue;
      if (c === 0x7d) return { kind: "object", start, end: this.pos, depth, members };
      throw new Fault(this.pos - 1, "',' or '}' expected");
    }
  }

  private array(depth: number): JsonArray {
    const start = this.pos;
    const items: JsonNode[] = [];
    this.pos += 1;
    this.skipSpace();
    if (this.bytes[this.pos] === 0x5d) {
      this.pos += 1;
      return { kind: "array", start, end: this.pos, depth, items };
    }
    for (;;) {
      this.skipSpace();
      items.push(this.value(depth));
      this.skipSpace();
      const c = this.bytes[this.pos];
      this.pos += 1;
      if (c === 0x2c) continue;
      if (c === 0x5d) return { kind: "array", start, end: this.pos, depth, items };
      throw new Fault(this.pos - 1, "',' or ']' expected");
    }
  }

  private hex4(at: number): number {
    let unit = 0;
    for (let i = 0; i < 4; i += 1) {
      const digit = hexValue(this.bytes[at + i]);
      if (digit < 0) return -1;
      unit = unit * 16 + digit;
    }
    return unit;
  }

  private string(depth: number): JsonString {
    const bytes = this.bytes;
    const start = this.pos;
    this.pos += 1;
    let text = "";
    let run = this.pos;
    let lone = false;
    for (;;) {
      const c = bytes[this.pos];
      if (c === undefined) throw new Fault(this.pos, "the text ends inside a string");
      if (c === 0x22) {
        text += decodeUtf8(bytes, run, this.pos);
        this.pos += 1;
        const raw = decodeUtf8(bytes, start, this.pos);
        return { kind: "string", start, end: this.pos, depth, value: text, raw, lone };
      }
      if (c < 0x20) throw new Fault(this.pos, "a control character written raw in a string");
      if (c >= 0x80) {
        const size = sequenceSize(bytes, this.pos);
        if (size === 0) throw new Fault(this.pos, "a byte that is not UTF-8 in a string");
        this.pos += size;
        continue;
      }
      if (c !== 0x5c) {
        this.pos += 1;
        continue;
      }
      text += decodeUtf8(bytes, run, this.pos);
      const e = bytes[this.pos + 1];
      if (e === undefined) throw new Fault(this.pos, "the text ends inside an escape");
      const short = SHORT_ESCAPES.get(e);
      if (short !== undefined) {
        text += short;
        this.pos += 2;
      } else if (e === 0x75) {
        const unit = this.hex4(this.pos + 2);
        if (unit < 0) throw new Fault(this.pos, "a \\u escape without four hexadecimal digits");
        this.pos += 6;
        if (unit >= 0xd800 && unit <= 0xdbff) {
          const low = bytes[this.pos] === 0x5c && bytes[this.pos + 1] === 0x75 ? this.hex4(this.pos + 2) : -1;
          if (low >= 0xdc00 && low <= 0xdfff) {
            text += String.fromCharCode(unit, low);
            this.pos += 6;
          } else {
            lone = true;
            text += String.fromCharCode(unit);
          }
        } else {
          if (unit >= 0xdc00 && unit <= 0xdfff) lone = true;
          text += String.fromCharCode(unit);
        }
      } else {
        throw new Fault(this.pos, "an unknown escape");
      }
      run = this.pos;
    }
  }

  private number(depth: number): JsonNumber {
    const bytes = this.bytes;
    const start = this.pos;
    let i = start;
    if (bytes[i] === 0x2d) i += 1;
    if (bytes[i] === 0x30) {
      i += 1;
    } else if (isDigit(bytes[i])) {
      while (isDigit(bytes[i])) i += 1;
    } else {
      throw new Fault(i, "a digit expected in a number");
    }
    if (bytes[i] === 0x2e) {
      i += 1;
      if (!isDigit(bytes[i])) throw new Fault(i, "a digit expected after the decimal point");
      while (isDigit(bytes[i])) i += 1;
    }
    if (bytes[i] === 0x65 || bytes[i] === 0x45) {
      i += 1;
      if (bytes[i] === 0x2b || bytes[i] === 0x2d) i += 1;
      if (!isDigit(bytes[i])) throw new Fault(i, "a digit expected in the exponent");
      while (isDigit(bytes[i])) i += 1;
    }
    const raw = decodeUtf8(bytes, start, i);
    const value = Number(raw);
    if (!Number.isFinite(value) && !this.keepsOutOfRange) throw new Fault(start, "a number outside the range of an IEEE-754 double");
    this.pos = i;
    return { kind: "number", start, end: i, depth, raw, value };
  }
}
