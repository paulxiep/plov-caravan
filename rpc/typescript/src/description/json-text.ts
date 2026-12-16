// Step 1 of reading: the bytes as a JSON text (wire/interface.md §12, §13).

import { type JsonNode, type JsonString, parseJson } from "../json.ts";
import { firstInvalidUtf8 } from "../utf8.ts";
import { at, type Diagnostic } from "./diagnostic.ts";
import { elementRole, isSortedStrings, memberRole, type Role } from "./roles.ts";
import { spellString } from "./text.ts";

// Arrays and objects nest at most this deep, the top-level object being 1.
export const MAX_DEPTH = 256;

const BOM = [0xef, 0xbb, 0xbf];

function startsWithBom(bytes: Uint8Array): boolean {
  return BOM.every((b, i) => bytes[i] === b);
}

/**
 * Step 1: UTF-8, no byte-order mark, one JSON value, no duplicate key, no lone
 * surrogate, no equal entries in a sorted list. With `allowBom` (the
 * formatter) a leading byte-order mark is skipped. Throws a `Diagnostic`.
 */
export function readText(bytes: Uint8Array, allowBom = false): JsonNode {
  const bad = firstInvalidUtf8(bytes);
  if (bad >= 0) throw at(bytes, bad, "utf8", "UTF-8", "the file is not valid UTF-8; save it as UTF-8");
  let start = 0;
  if (startsWithBom(bytes)) {
    if (!allowBom) {
      throw at(bytes, 0, "bom", "{", "the file starts with a byte-order mark; remove it (the format command does)");
    }
    start = BOM.length;
  }
  const parsed = parseJson(bytes, { start, maxDepth: MAX_DEPTH });
  if (!parsed.ok) {
    throw at(
      bytes,
      parsed.fault.offset,
      "json-syntax",
      "JSON",
      `the file is not one JSON value: ${parsed.fault.reason}; correct the JSON syntax`,
    );
  }
  checkText(bytes, parsed.value, "root");
  return parsed.value;
}

function lone(bytes: Uint8Array, node: JsonString): Diagnostic {
  return at(
    bytes,
    node.start,
    "lone-surrogate",
    "no lone surrogate",
    "the string holds half of a surrogate pair; write the whole character or remove the escape",
  );
}

// Duplicate keys, lone surrogates and equal entries of a sorted list, in file order.
function checkText(bytes: Uint8Array, node: JsonNode, role: Role): void {
  if (node.kind === "string") {
    if (node.lone) throw lone(bytes, node);
  } else if (node.kind === "object") {
    const seen = new Set<string>();
    for (const { key, value } of node.members) {
      if (key.lone) throw lone(bytes, key);
      if (seen.has(key.value)) {
        const spelled = spellString(key.value);
        throw at(
          bytes,
          key.start,
          "duplicate-key",
          `no second ${spelled}`,
          `the object has a second member ${spelled}; keep one of them`,
        );
      }
      seen.add(key.value);
      checkText(bytes, value, memberRole(role, key.value));
    }
  } else if (node.kind === "array") {
    const sorted = isSortedStrings(role);
    const entries = new Set<string>();
    for (const item of node.items) {
      checkText(bytes, item, elementRole(role));
      if (sorted && item.kind === "string") {
        if (entries.has(item.value)) {
          const spelled = spellString(item.value);
          throw at(
            bytes,
            item.start,
            "duplicate-entry",
            `no second ${spelled}`,
            `the sorted list holds ${spelled} twice; keep one`,
          );
        }
        entries.add(item.value);
      }
    }
  }
}
