// File access for the command. Nothing here ever opens a description for
// writing: every writer of a description must hold an exclusive flock on the
// description lock (conformance/describe/README.md), which Node cannot take.
//
// No path is normalized: a path is used as the author wrote it, so the file
// system follows its links and `..` in their order, as a shell would.

import { randomBytes } from "node:crypto";
import { chmodSync, closeSync, lstatSync, openSync, readdirSync, readFileSync, renameSync, statSync, unlinkSync, writeSync } from "node:fs";

/** A failure to read or write, reported with status 2. */
export class IoError extends Error {
  override readonly name = "IoError";
}

function reason(caught: unknown): string {
  const error = caught as NodeJS.ErrnoException;
  return error.code ?? error.message;
}

/** The bytes of `path`, or undefined when nothing is there. */
export function readIfPresent(path: string): Uint8Array | undefined {
  try {
    return readFileSync(path);
  } catch (caught) {
    if ((caught as NodeJS.ErrnoException).code === "ENOENT") return undefined;
    throw new IoError(`cannot read ${path}: ${reason(caught)}`);
  }
}

/** The bytes of `path`. */
export function readBytes(path: string): Uint8Array {
  const bytes = readIfPresent(path);
  if (bytes === undefined) throw new IoError(`cannot read ${path}: no such file`);
  return bytes;
}

/** What a directory entry is, by lstat: the entry itself, never a link's target. */
export type EntryType = "file" | "link" | "directory" | "other";

/**
 * The file operations `generate` needs. Paths are as given ("" is the working
 * directory); a directory's entries are listed by their stored names, as
 * bytes, so a name is compared as the wagon list compares it.
 */
export interface FileSystem {
  /** The stored names of the entries of `directory`. */
  list(directory: string): readonly Uint8Array[];
  /** The type, size in bytes, and device and inode, of the entry `path` reaches without following its last link; undefined when nothing opens. */
  lstat(path: string): { readonly type: EntryType; readonly size: number; readonly id: string } | undefined;
  /** The device and inode of what `path` leads to, links followed; undefined when nothing opens. */
  identity(path: string): string | undefined;
  /** The bytes of the regular file at `path`. */
  read(path: string): Uint8Array;
  /** Writes the replacements, as replaceAll does. */
  replaceAll(replacements: readonly Replacement[]): void;
}

const missing = (caught: unknown): boolean => ["ENOENT", "ENOTDIR"].includes((caught as NodeJS.ErrnoException).code ?? "");

/** The file system Node sees. */
export const REAL: FileSystem = {
  list(directory) {
    try {
      return readdirSync(directory === "" ? "." : directory, { encoding: "buffer" });
    } catch (caught) {
      throw new IoError(`cannot open the directory ${directory === "" ? "." : directory}: ${reason(caught)}`);
    }
  },
  lstat(path) {
    try {
      const s = lstatSync(path, { bigint: true });
      const type = s.isFile() ? "file" : s.isSymbolicLink() ? "link" : s.isDirectory() ? "directory" : "other";
      return { type, size: Number(s.size), id: `${s.dev}:${s.ino}` };
    } catch (caught) {
      if (missing(caught)) return undefined;
      throw new IoError(`cannot read ${path}: ${reason(caught)}`);
    }
  },
  identity(path) {
    try {
      const s = statSync(path === "" ? "." : path, { bigint: true });
      return `${s.dev}:${s.ino}`;
    } catch (caught) {
      if (missing(caught)) return undefined;
      throw new IoError(`cannot read ${path === "" ? "." : path}: ${reason(caught)}`);
    }
  },
  read(path) {
    try {
      return readFileSync(path);
    } catch (caught) {
      throw new IoError(`cannot read ${path}: ${reason(caught)}`);
    }
  },
  replaceAll: (replacements) => replaceAll(replacements),
};

/** A file to write: its directory as given ("" or ending in a separator), its name, and its new bytes. */
export interface Replacement {
  readonly directory: string;
  readonly name: string;
  readonly bytes: Uint8Array;
}

/**
 * Writes every replacement in two steps. First each is written in full to a
 * new temporary file in its directory, with a short name of its own that
 * holds no part of the destination's; a failure there removes the temporary
 * files of this call and nothing else, and every destination is as it was.
 * Only then is each renamed over its destination, in order. A rename that
 * fails leaves the earlier destinations new and the later ones old; the
 * temporary files not yet renamed are removed. A file that was there keeps
 * its permission bits; a new one gets 0666 less the umask.
 */
export function replaceAll(replacements: readonly Replacement[]): void {
  const prepared: { temporary: string; path: string }[] = [];
  const removeTemporaries = (from: number): void => {
    for (const { temporary } of prepared.slice(from)) {
      try {
        unlinkSync(temporary);
      } catch {
        // Already gone.
      }
    }
  };
  try {
    for (const r of replacements) prepared.push({ temporary: prepare(r), path: r.directory + r.name });
  } catch (caught) {
    removeTemporaries(0);
    throw caught;
  }
  for (const [i, { temporary, path }] of prepared.entries()) {
    try {
      renameSync(temporary, path);
    } catch (caught) {
      removeTemporaries(i);
      throw new IoError(`cannot write ${path}: ${reason(caught)}`);
    }
  }
}

/** Writes one replacement to a new temporary file beside its destination, and returns the temporary file's path. */
function prepare(r: Replacement): string {
  const path = r.directory + r.name;
  let mode: number | undefined;
  try {
    mode = statSync(path).mode & 0o777;
  } catch {
    mode = undefined;
  }
  for (let attempt = 0; ; attempt++) {
    const temporary = `${r.directory}.caravan-rpc-${randomBytes(6).toString("hex")}.tmp`;
    let fd: number;
    try {
      // Exclusive: a name another process holds is never taken over.
      fd = openSync(temporary, "wx", mode === undefined ? 0o666 : 0o600);
    } catch (caught) {
      if ((caught as NodeJS.ErrnoException).code === "EEXIST" && attempt < 8) continue;
      throw new IoError(`cannot write ${path}: ${reason(caught)}`);
    }
    try {
      try {
        for (let done = 0; done < r.bytes.length; ) done += writeSync(fd, r.bytes, done);
      } finally {
        closeSync(fd);
      }
      if (mode !== undefined) chmodSync(temporary, mode);
      return temporary;
    } catch (caught) {
      try {
        unlinkSync(temporary);
      } catch {
        // Already gone.
      }
      throw new IoError(`cannot write ${path}: ${reason(caught)}`);
    }
  }
}
