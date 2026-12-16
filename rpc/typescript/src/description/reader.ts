// The reader and the formatter (wire/interface.md §1, §12). Neither touches a
// file: each takes a file's bytes.

import { checkForm, normalize } from "./form.ts";
import { readText } from "./json-text.ts";
import { checkMeaning } from "./meaning.ts";
import type { ReadDescription } from "./model.ts";
import { build } from "./structure.ts";
import { digestOf, write } from "./writer.ts";

/**
 * The description `bytes` state, its digest the SHA-256 of `bytes`. Throws
 * the `Diagnostic` of the first fault, checking in the binding order: the
 * bytes as a JSON text, the byte form, the structure, the meaning.
 */
export function read(bytes: Uint8Array): ReadDescription {
  const root = readText(bytes);
  checkForm(bytes, root);
  const located = build(bytes, root);
  checkMeaning(located);
  return { ...located.description, digest: digestOf(bytes) };
}

/**
 * The accepted bytes of a file whose only faults are in its byte form: a
 * byte-order mark is removed; whitespace, line endings, escapes, number
 * spellings, key and list order, the pairs and empty members are rewritten.
 * A file with any other fault throws the `Diagnostic` `read` gives for it. An
 * accepted file is returned unchanged.
 */
export function format(bytes: Uint8Array): Uint8Array {
  const root = normalize(readText(bytes, true), "root");
  const located = build(bytes, root);
  checkMeaning(located);
  return write(located.description);
}
