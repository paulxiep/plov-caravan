// The limits of the wagon list (`caravan wagons`, wire/wagons.md). A module
// the list cannot read is an error there, so `generate` refuses to write one,
// or to stand beside one, with the list's own count and nearly its words. The
// interface format itself has neither limit: `check` and `format` accept such
// a description.

/** The most characters of an interface name the list accepts (internal/wagons/source MaxNameLength), counted in code points. */
export const MAX_NAME_LENGTH = 128;

/** The most bytes of a source file or description the list reads (internal/wagons MaxFileSize). */
export const MAX_FILE_SIZE = 4194304;

/** The suffixes, after a description's stem, of the files the list opens as source: the modules, not the declarations. */
export const LISTED_SUFFIXES = [".caravan.ts", ".caravan.js", ".caravan.mjs"] as const;

/** Why the list would refuse the interface name `name`; undefined when it would not. */
export function nameFault(name: string): string | undefined {
  if (Array.from(name).length <= MAX_NAME_LENGTH) return undefined;
  return `the interface name is longer than ${MAX_NAME_LENGTH} characters; the wagon list accepts at most ${MAX_NAME_LENGTH}`;
}

/** Why the list would not read a file of `size` bytes; undefined when it would. */
export function sizeFault(size: number): string | undefined {
  if (size <= MAX_FILE_SIZE) return undefined;
  return `the file is ${size} bytes; the wagon list does not read a file larger than ${MAX_FILE_SIZE} bytes`;
}
