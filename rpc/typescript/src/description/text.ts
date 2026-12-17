// The spellings of the exact form (wire/interface.md §10): RFC 8785's string
// escapes and number spelling, which are ECMAScript's own, and its order of
// UTF-16 code units, which is how JavaScript compares strings.

/** Compares by UTF-16 code units, with no normalization. */
export function compareUtf16(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

/** A copy of `texts` sorted by UTF-16 code units. */
export function sortedUtf16(texts: Iterable<string>): string[] {
  return [...texts].sort(compareUtf16);
}

/** `text` as a JSON string, quotes included, escaped as RFC 8785 escapes it. */
export function spellString(text: string): string {
  return JSON.stringify(text);
}

/** The number as RFC 8785 spells it: ECMAScript's Number-to-String (so -0 is "0"). */
export function spellNumber(value: number): string {
  return String(value);
}
