// Counts the files a listing names below each of some folders.
//
//   node listed.ts <listing.json> <prefix>...
//
// The listing is a JSON object whose `files` member is an object keyed by
// path. For each prefix, in the order given, the command prints a line with
// the prefix, a space and the number of paths that begin with the prefix and a
// slash. It exits 2 when it cannot count (bad arguments, an unreadable
// listing, one that is not JSON or has no such member). It knows nothing about
// what the files are, and does not look for them.

import { readFileSync } from "node:fs";

export class ListingError extends Error {}

function isObject(value: unknown): value is Readonly<Record<string, unknown>> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

// Returns the number of paths below each prefix, in the order of the prefixes.
export function countListed(text: string, prefixes: readonly string[]): number[] {
  let listing: unknown;
  try {
    listing = JSON.parse(text);
  } catch (error) {
    throw new ListingError(`is not JSON: ${String(error)}`);
  }
  const files = isObject(listing) ? listing["files"] : undefined;
  if (!isObject(files)) {
    throw new ListingError('has no "files" member that is an object');
  }
  const paths = Object.keys(files);
  return prefixes.map((prefix) => paths.filter((path) => path.startsWith(`${prefix}/`)).length);
}

function main(argv: readonly string[]): number {
  const [file, ...prefixes] = argv;
  if (file === undefined || prefixes.length === 0) {
    console.error("usage: node listed.ts <listing.json> <prefix>...");
    return 2;
  }
  let text: string;
  try {
    text = readFileSync(file, "utf8");
  } catch (error) {
    console.error(`listed: cannot read ${file}: ${String(error)}`);
    return 2;
  }
  try {
    const counts = countListed(text, prefixes);
    prefixes.forEach((prefix, i) => console.log(`${prefix} ${counts[i]}`));
    return 0;
  } catch (error) {
    if (error instanceof ListingError) {
      console.error(`listed: ${file} ${error.message}`);
      return 2;
    }
    throw error;
  }
}

if (import.meta.main) {
  process.exitCode = main(process.argv.slice(2));
}
