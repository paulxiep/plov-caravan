// A file system that looks a name up as NTFS and APFS do, ignoring case and
// Unicode normalization, while its directories list the names as stored. It
// runs over a real directory: each component of a path is spelled as its
// directory stores it before the real operation is made. For the tests only.

import { lstatSync, readdirSync, readFileSync, statSync } from "node:fs";
import type { EntryType, FileSystem } from "../src/cli/files.ts";
import { IoError, replaceAll } from "../src/cli/files.ts";

const fold = (name: string): string => name.normalize("NFC").toLowerCase();

/** `path` with each component spelled as stored, where one matches ignoring case and normalization. */
export function storedSpelling(path: string): string {
  const parts = path.split("/");
  const out: string[] = [];
  for (const [i, part] of parts.entries()) {
    let chosen = part;
    if (part !== "" && part !== "." && part !== "..") {
      const directory = i === 0 ? "." : out.join("/") || "/";
      try {
        const names = readdirSync(directory);
        if (!names.includes(part)) chosen = names.find((name) => fold(name) === fold(part)) ?? part;
      } catch {
        // Not a directory: the real operation reports it.
      }
    }
    out.push(chosen);
  }
  return out.join("/");
}

const missing = (caught: unknown): boolean => ["ENOENT", "ENOTDIR"].includes((caught as NodeJS.ErrnoException).code ?? "");

/** The file system; reading a file whose stored name is in `unreadable` fails as a permission would. */
export function folding(unreadable: ReadonlySet<string> = new Set()): FileSystem {
  return {
    list: (directory) => readdirSync(storedSpelling(directory === "" ? "." : directory), { encoding: "buffer" }),
    lstat(path) {
      try {
        const s = lstatSync(storedSpelling(path), { bigint: true });
        const type: EntryType = s.isFile() ? "file" : s.isSymbolicLink() ? "link" : s.isDirectory() ? "directory" : "other";
        return { type, size: Number(s.size), id: `${s.dev}:${s.ino}` };
      } catch (caught) {
        if (missing(caught)) return undefined;
        throw caught;
      }
    },
    identity(path) {
      try {
        const s = statSync(storedSpelling(path === "" ? "." : path), { bigint: true });
        return `${s.dev}:${s.ino}`;
      } catch (caught) {
        if (missing(caught)) return undefined;
        throw caught;
      }
    },
    read(path) {
      const stored = storedSpelling(path);
      if (unreadable.has(stored.slice(stored.lastIndexOf("/") + 1))) throw new IoError(`cannot read ${path}: EACCES`);
      return readFileSync(stored);
    },
    replaceAll: (replacements) => replaceAll(replacements.map((r) => ({ ...r, directory: r.directory === "" ? "" : storedSpelling(r.directory) }))),
  };
}
