// The one diagnostic a reader gives for a refused description (wire/interface.md §13).

import { lineColumn } from "../json.ts";

/** Step 1: the bytes as a JSON text. */
export const STEP_1_RULES = ["utf8", "bom", "json-syntax", "duplicate-key", "lone-surrogate", "duplicate-entry"] as const;
/** Step 2: the byte form. */
export const STEP_2_RULES = [
  "line-ending",
  "final-newline",
  "indentation",
  "layout",
  "string-escape",
  "number-spelling",
  "key-order",
  "list-order",
  "pair-order",
  "empty-member",
  "void-result",
] as const;
/** Step 3: the structure. */
export const STEP_3_RULES = [
  "member-type",
  "missing-member",
  "unknown-member",
  "format-value",
  "name-pattern",
  "version-grammar",
  "type-shape",
  "inline-named-type",
  "named-type-shape",
  "nullable-details",
] as const;
/** Step 4: the meaning. */
export const STEP_4_RULES = [
  "dangling-reference",
  "dangling-error",
  "unused-type",
  "unused-error",
  "duplicate-name",
  "camel-collision",
  "unknown-required",
  "omittable-not-nullable",
  "required-cycle",
  "default-invalid",
] as const;

export type Rule =
  | (typeof STEP_1_RULES)[number]
  | (typeof STEP_2_RULES)[number]
  | (typeof STEP_3_RULES)[number]
  | (typeof STEP_4_RULES)[number];

const FORMATTABLE: ReadonlySet<Rule> = new Set<Rule>(["bom", ...STEP_2_RULES]);

/**
 * Why a description is refused, and where. `line` and `column` count from 1,
 * the column in UTF-8 bytes; `expected` is the text the accepted form has
 * there (or the rule's fixed text); `message` says how to produce the accepted form.
 */
export class Diagnostic extends Error {
  override readonly name = "Diagnostic";
  readonly rule: Rule;
  readonly line: number;
  readonly column: number;
  readonly expected: string;

  constructor(rule: Rule, line: number, column: number, expected: string, message: string) {
    super(message);
    this.rule = rule;
    this.line = line;
    this.column = column;
    this.expected = expected;
  }

  /** Whether the formatter repairs this fault (when the file has no fault of another kind). */
  get formattable(): boolean {
    return FORMATTABLE.has(this.rule);
  }

  /** `<file>:<line>:<column>: <rule>: <message> (expected "<text>")`, as the conformance kit writes it. */
  spell(file: string): string {
    return `${file}:${this.line}:${this.column}: ${this.rule}: ${this.message} (expected ${JSON.stringify(this.expected)})`;
  }
}

/** A diagnostic at a byte offset of `bytes`. */
export function at(bytes: Uint8Array, offset: number, rule: Rule, expected: string, message: string): Diagnostic {
  const { line, column } = lineColumn(bytes, offset);
  return new Diagnostic(rule, line, column, expected, message);
}
