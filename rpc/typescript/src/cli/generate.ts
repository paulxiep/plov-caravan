// `caravan-rpc generate`: the module beside each description.
//
// Every description is read, and every output and refusal decided, before the
// first file is written: a run that refuses anything writes nothing. The
// description itself is only ever read.
//
// A description or module the wagon list could not read (generate/limits.ts)
// is refused first, with no command: nothing generate does mends it.
//
// For each description, every file beside it that takes part is looked at
// once and given one state: the picture. Two functions over the picture then
// decide everything: whether writing a form and role would succeed, and
// whether the files of a form and role are there byte for byte. Nothing after
// the picture reads a file or decides what one is.
//
// A file's state comes from two pieces of evidence and nothing else: its
// whole first line, which states the command that wrote it, and the marker
// its first two statements state, read by the grammar the wagon list reads it
// by.
//
// Paths are never normalized. An output's path is the description's path up
// to its file name, exactly as given, followed by the output's file name.
//
// A name is what its directory lists. Each directory is listed once per run,
// by its stored names as bytes, and every decision starts from that listing:
// on a file system that looks names up ignoring case or Unicode
// normalization, a path can open a file stored under another name, which the
// wagon list, matching names byte for byte, would not find. Nothing is opened
// before its entry and type are known.

import { Diagnostic } from "../description/diagnostic.ts";
import { read } from "../description/reader.ts";
import type { ReadDescription } from "../description/model.ts";
import { firstLine, generateCommand, OUTPUT_FORMS, ROLES, type OutputForm, type Role } from "../generate/command.ts";
import { LISTED_SUFFIXES, nameFault, sizeFault } from "../generate/limits.ts";
import { readMarker, type Marker } from "../generate/marker.ts";
import { DESCRIPTION_SUFFIX, generateModule, markerForm, OUTPUT_SUFFIXES } from "../generate/module.ts";
import { decodeUtf8, encodeUtf8, firstInvalidUtf8 } from "../utf8.ts";
import { IoError, REAL, type FileSystem, type Replacement } from "./files.ts";

export interface GenerateOptions {
  readonly form: OutputForm;
  readonly caller: boolean;
  readonly check: boolean;
}

/** A finding about one description: its message, and whether the file system failed (status 2). */
interface Finding {
  readonly message: string;
  readonly io: boolean;
}

// Characters a description's file name cannot hold: the module names it in a
// string and a line comment, and a backslash or colon is a separator somewhere.
const UNNAMEABLE = /[\\:\u0000-\u001f\u007f-\u009f\u2028\u2029]/;

/** `path` split after its last separator: the directory as written (with its separator), and the file name. */
function splitPath(path: string): { directory: string; name: string } {
  const cut = Math.max(path.lastIndexOf("/"), process.platform === "win32" ? path.lastIndexOf("\\") : -1);
  return { directory: path.slice(0, cut + 1), name: path.slice(cut + 1) };
}

// ----- the picture -----

/** The files beside a description that take part, after its stem, in the order findings name them. */
const SIBLINGS = [".caravan.ts", ".caravan.js", ".caravan.d.ts", ".caravan.mjs", ".caravan.d.mts", ".caravan.tsx", ".caravan.mts"] as const;
type Sibling = (typeof SIBLINGS)[number];

/**
 * The forms each file is in the way of, where it is not one of the form's own
 * files. A description has one module: .ts, .js or .mjs. TypeScript reads a
 * declaration file only for the form that writes it: `./x.js` resolves to
 * x.ts before x.d.ts, and `./x.mjs` to x.d.mts. It resolves `./x.js` to x.tsx
 * before x.d.ts and compiles x.tsx to x.js, where x.ts compiles to as well;
 * it resolves `./x.mjs` to x.mts before x.d.mts and compiles x.mts to x.mjs.
 */
const IN_THE_WAY_OF: Readonly<Record<Sibling, readonly OutputForm[]>> = {
  ".caravan.ts": ["js", "mjs"],
  ".caravan.js": ["ts", "mjs"],
  ".caravan.d.ts": [],
  ".caravan.mjs": ["ts", "js"],
  ".caravan.d.mts": [],
  ".caravan.tsx": ["ts", "js"],
  ".caravan.mts": ["mjs"],
};

/** What a file beside a description is. */
type State =
  | { readonly kind: "absent" }
  | { readonly kind: "link" }
  /** Written by the generator from this description: its first line, and for a module its marker, state this form and role. */
  | { readonly kind: "generated"; readonly form: OutputForm; readonly role: Role; readonly marker: Marker | undefined; readonly bytes: Uint8Array }
  /** A .js or .mjs file whose first line and marker both state this description's TypeScript module: compiler output. */
  | { readonly kind: "compiled"; readonly role: Role; readonly bytes: Uint8Array }
  /** Its first line is not one the generator writes from this description. */
  | { readonly kind: "foreign"; readonly bytes: Uint8Array }
  /** Its first line is one, but for another file name, or its marker cannot be read or does not agree. */
  | { readonly kind: "contradicted"; readonly bytes: Uint8Array }
  /** The name opens a file its directory stores under another name, given when known. */
  | { readonly kind: "misnamed"; readonly stored: string | undefined }
  | { readonly kind: "directory" }
  /** Neither a file, a directory nor a link: never opened. */
  | { readonly kind: "special" }
  /** A file that cannot be read, and why. */
  | { readonly kind: "unreadable"; readonly message: string };

type Picture = ReadonlyMap<Sibling, State>;

/**
 * The first line of `bytes`, when it is UTF-8: without a byte-order mark
 * before it or the LF or CR LF after it, which an editor may have added.
 */
function firstLineOf(bytes: Uint8Array): string | undefined {
  const start = bytes[0] === 0xef && bytes[1] === 0xbb && bytes[2] === 0xbf ? 3 : 0;
  let end = bytes.indexOf(0x0a);
  if (end < 0) end = bytes.length;
  else if (end > start && bytes[end - 1] === 0x0d) end -= 1;
  if (firstInvalidUtf8(bytes, start, end) >= 0) return undefined;
  return decodeUtf8(bytes, start, end);
}

/** The form and role whose first line, for the description `name`, is the whole first line of `bytes`. */
function statedBy(bytes: Uint8Array, name: string): { form: OutputForm; role: Role } | undefined {
  const line = firstLineOf(bytes);
  for (const form of OUTPUT_FORMS) {
    for (const role of ROLES) if (line === firstLine(name, form, role)) return { form, role };
  }
  return undefined;
}

const isOutput = (form: OutputForm, suffix: Sibling): boolean => (OUTPUT_SUFFIXES[form] as readonly string[]).includes(suffix);
const isDeclarations = (suffix: Sibling): boolean => suffix.includes(".d.");
const isJavaScript = (suffix: Sibling): boolean => suffix === ".caravan.js" || suffix === ".caravan.mjs";

/** Whether `marker` states this form, role and description. */
function agrees(marker: Marker | undefined, form: string, role: Role, name: string): marker is Marker {
  return marker !== undefined && marker.form === form && marker.role === role && marker.description === name;
}

/** The state of the file `stem` + `suffix` of the description `name`, from its bytes. */
function stateOf(bytes: Uint8Array, name: string, suffix: Sibling): State {
  const stated = statedBy(bytes, name);
  if (stated === undefined) return { kind: "foreign", bytes };
  if (isOutput(stated.form, suffix)) {
    if (isDeclarations(suffix)) return { kind: "generated", ...stated, marker: undefined, bytes };
    const marker = readMarker(bytes);
    return agrees(marker, markerForm(stated.form), stated.role, name) ? { kind: "generated", ...stated, marker, bytes } : { kind: "contradicted", bytes };
  }
  // The compiler keeps a TypeScript module's first line and marker in ES module output.
  if (stated.form === "ts" && isJavaScript(suffix) && agrees(readMarker(bytes), "ts", stated.role, name)) {
    return { kind: "compiled", role: stated.role, bytes };
  }
  return { kind: "contradicted", bytes };
}

/** A directory's stored names, as bytes and as keys that compare byte for byte. */
interface Listing {
  readonly names: readonly Uint8Array[];
  readonly keys: ReadonlySet<string>;
}

/** A name's key in a listing: its UTF-8 bytes, one character each. */
const keyOf = (name: string | Uint8Array): string => Buffer.from(typeof name === "string" ? Buffer.from(name, "utf8") : name).toString("latin1");

/** The one stored name in `directory` that is the entry `id`, if exactly one is. */
function storedAs(fs: FileSystem, directory: string, listing: Listing, id: string): string | undefined {
  const same = listing.names.filter((name) => fs.lstat(directory + Buffer.from(name).toString("utf8"))?.id === id);
  return same.length === 1 ? Buffer.from(same[0]!).toString("utf8") : undefined;
}

/**
 * Looks once at every file beside the description `name` that takes part: its
 * entry in the listing first, then its type, and only a regular file is read.
 * Returns the picture, and the device and inode of each entry listed.
 */
function look(fs: FileSystem, directory: string, listing: Listing, stem: string, name: string): { picture: Picture; ids: ReadonlyMap<Sibling, string> } {
  const picture = new Map<Sibling, State>();
  const ids = new Map<Sibling, string>();
  for (const suffix of SIBLINGS) {
    const path = directory + stem + suffix;
    const entry = fs.lstat(path);
    if (entry === undefined) {
      picture.set(suffix, { kind: "absent" });
    } else if (!listing.keys.has(keyOf(stem + suffix))) {
      picture.set(suffix, { kind: "misnamed", stored: storedAs(fs, directory, listing, entry.id) });
    } else {
      ids.set(suffix, entry.id);
      if (entry.type === "link") picture.set(suffix, { kind: "link" });
      else if (entry.type === "directory") picture.set(suffix, { kind: "directory" });
      else if (entry.type === "other") picture.set(suffix, { kind: "special" });
      else {
        try {
          picture.set(suffix, stateOf(fs.read(path), name, suffix));
        } catch (caught) {
          if (!(caught instanceof IoError)) throw caught;
          picture.set(suffix, { kind: "unreadable", message: caught.message });
        }
      }
    }
  }
  return { picture, ids };
}

// ----- the decision -----

/** Whether the file at `suffix`, in `state`, is in the way of writing `form` and `role`. */
function blocks(suffix: Sibling, state: State, form: OutputForm, role: Role): boolean {
  if (state.kind === "absent") return false;
  if (isOutput(form, suffix)) return !(state.kind === "generated" && state.role === role);
  // Compiler output of a module of the other role is still what Node loads.
  return IN_THE_WAY_OF[suffix].includes(form) && !(state.kind === "compiled" && state.role === role);
}

/** Whether the files there allow this form and role. The module size limits apply separately. */
function wouldWrite(picture: Picture, form: OutputForm, role: Role): boolean {
  for (const [suffix, state] of picture) if (blocks(suffix, state, form, role)) return false;
  return true;
}

/** One file the generator writes: its suffix and bytes. */
interface Written {
  readonly suffix: Sibling;
  readonly bytes: Uint8Array;
}

/** Check the modules that would remain, using the proposed bytes for each output. */
function moduleSizeFaults(
  base: string,
  files: readonly Written[],
  existingSize: (suffix: (typeof LISTED_SUFFIXES)[number]) => number | undefined,
): string[] {
  const faults: string[] = [];
  for (const suffix of LISTED_SUFFIXES) {
    const size = files.find((file) => file.suffix === suffix)?.bytes.length ?? existingSize(suffix);
    const fault = size === undefined ? undefined : sizeFault(size);
    if (fault !== undefined) faults.push(`${base + suffix}: ${fault}`);
  }
  return faults;
}

/** Whether every file of a form and role is there with the bytes it writes. */
function matches(picture: Picture, files: readonly Written[]): boolean {
  return files.every((file) => {
    const state = picture.get(file.suffix);
    return state?.kind === "generated" && equalBytes(state.bytes, file.bytes);
  });
}

/** The forms and roles the generator's files there state. */
function stated(picture: Picture): { form: OutputForm; role: Role }[] {
  const of = (declarations: boolean): { form: OutputForm; role: Role }[] => {
    const out: { form: OutputForm; role: Role }[] = [];
    for (const [suffix, state] of picture) {
      if (state.kind !== "generated" || isDeclarations(suffix) !== declarations) continue;
      if (!out.some((s) => s.form === state.form && s.role === state.role)) out.push({ form: state.form, role: state.role });
    }
    return out;
  };
  // A module says what is there; declarations only when no module is there.
  const modules = of(false);
  return modules.length > 0 ? modules : of(true);
}

// ----- the words -----

const roleWord = (role: Role): string => (role === "caller" ? "a caller's" : "a provider's");
const language = (form: OutputForm): string => (form === "ts" ? "TypeScript" : "JavaScript");

// A link at a path the command would read or write: the wagon list follows
// no link, so a module reached through one would not be listed as written.
const LINK = "a link is there, and the wagon list follows none";
const ANOTHER = (name: string): string => `not written by caravan-rpc generate from ${name}`;
const UNCLEAR = (name: string): string =>
  `its first line says caravan-rpc generate wrote it from ${name}, but its marker cannot be read or does not agree, or the line is for another file name`;
const NOT_COMPILED = "it is not known to be compiled from this description's TypeScript module";

/** What a file in the way of writing `form` and `role` is, as one fact. */
function blockingFact(suffix: Sibling, state: State, form: OutputForm, role: Role, name: string): string {
  switch (state.kind) {
    // An absent file is in no way; the case only completes the switch.
    case "absent":
    case "link":
      return LINK;
    case "generated": {
      const module = `${roleWord(state.role)} ${isOutput(form, suffix) ? "" : `${language(state.form)} `}module`;
      const where = isOutput(form, suffix) ? "" : " of this description";
      if (isDeclarations(suffix)) return `declarations for ${module}${where} are there${where === "" ? "" : ", and only one module may be"}`;
      return `${module}${where} is there${where === "" ? "" : ", and only one may be"}`;
    }
    case "compiled":
      return `compiled from ${roleWord(state.role)} TypeScript module of this description${isOutput(form, suffix) ? "" : `, not ${roleWord(role)}`}`;
    case "misnamed":
      return `the directory stores this file under another name${state.stored === undefined ? "" : `, ${state.stored}`}; the wagon list matches names byte for byte`;
    case "directory":
      return "a directory is there";
    case "special":
      return "something other than a file, a directory or a link is there";
    case "unreadable":
      return state.message;
    case "foreign":
    case "contradicted": {
      if (suffix === ".caravan.tsx" || suffix === ".caravan.mts") {
        return form === "ts"
          ? "TypeScript compiles it to the files the TypeScript module compiles to"
          : "TypeScript resolves an import of the JavaScript module to it, and compiles it over that module";
      }
      const fact = state.kind === "foreign" ? ANOTHER(name) : UNCLEAR(name);
      return isJavaScript(suffix) ? `${fact}; ${NOT_COMPILED}` : fact;
    }
  }
}

/** Why a file of the form asked for, not in its way, is not what `--check` wants; undefined when it is. */
function checkFact(state: State, file: Written, description: ReadDescription): string | undefined {
  if (state.kind === "absent") return "missing";
  if (state.kind === "generated" && equalBytes(state.bytes, file.bytes)) return undefined;
  if (state.kind === "generated" && state.marker !== undefined && (state.marker.digest !== description.digest || state.marker.version !== description.version)) {
    return "stale: generated from other bytes of the description";
  }
  return "not what generate writes (edited, or written by another version of caravan-rpc)";
}

// ----- the run -----

class Plan {
  readonly outputs: Replacement[] = [];
  readonly findings: Finding[] = [];
  private readonly options: GenerateOptions;
  private readonly role: Role;
  private readonly fs: FileSystem;
  /** Each directory's listing, by its device and inode: listed once per run. */
  private readonly listings = new Map<string, Listing>();
  /** The descriptions done, by their directory's device and inode and their name. */
  private readonly done = new Set<string>();
  /** The description each destination is written from, by its directory's device and inode and its name, and by the file there. */
  private readonly destinations = new Map<string, string>();

  constructor(options: GenerateOptions, fs: FileSystem) {
    this.options = options;
    this.role = options.caller ? "caller" : "wagon";
    this.fs = fs;
  }

  private refuse(message: string, io = false): void {
    this.findings.push({ message, io });
  }

  add(path: string): void {
    try {
      this.addOne(path);
    } catch (caught) {
      if (caught instanceof IoError) return this.refuse(caught.message, true);
      throw caught;
    }
  }

  /** The listing of `directory`, whose device and inode are `id`. */
  private listing(directory: string, id: string): Listing {
    let listing = this.listings.get(id);
    if (listing === undefined) {
      const names = this.fs.list(directory);
      listing = { names, keys: new Set(names.map(keyOf)) };
      this.listings.set(id, listing);
    }
    return listing;
  }

  private addOne(path: string): void {
    const { directory, name } = splitPath(path);
    if (!name.endsWith(DESCRIPTION_SUFFIX) || name.length === DESCRIPTION_SUFFIX.length) {
      return this.refuse(`${path}: a description's file name is <name>${DESCRIPTION_SUFFIX}`);
    }
    const unnameable = `${path}: the file name holds a backslash, a colon, a control character or a line separator, or is not valid Unicode; rename the description`;
    if (UNNAMEABLE.test(name)) return this.refuse(unnameable);
    const directoryId = this.fs.identity(directory);
    if (directoryId === undefined) throw new IoError(`cannot open the directory ${directory === "" ? "." : directory}: ENOENT`);
    const listing = this.listing(directory, directoryId);
    const entry = this.fs.lstat(path);
    if (!listing.keys.has(keyOf(name))) {
      // Node gives a name that is not UTF-8 with U+FFFD, which no listed name holds.
      if (name.includes("\uFFFD")) return this.refuse(unnameable);
      if (entry === undefined) throw new IoError(`cannot read ${path}: no such file`);
      const stored = storedAs(this.fs, directory, listing, entry.id);
      return this.refuse(`${path}: the directory stores this file under another name${stored === undefined ? "" : `, ${stored}`}; name it so`);
    }
    if (entry === undefined) throw new IoError(`cannot read ${path}: no such file`);
    if (entry.type === "link") return this.refuse(`${path}: ${LINK}; generate beside the real file`);
    if (entry.type !== "file") return this.refuse(`${path}: not a regular file; a description is one`);
    // The same description named twice, by any path, is generated once.
    if (this.done.has(`${directoryId}/${name}`)) return;
    this.done.add(`${directoryId}/${name}`);
    let description: ReadDescription;
    try {
      const bytes = this.fs.read(path);
      const large = sizeFault(bytes.length);
      if (large !== undefined) return this.refuse(`${path}: ${large}`);
      description = read(bytes);
    } catch (caught) {
      if (caught instanceof Diagnostic) return this.refuse(caught.spell(path));
      throw caught;
    }
    const stem = name.slice(0, -DESCRIPTION_SUFFIX.length);
    const written = (form: OutputForm, role: Role): Written[] =>
      generateModule(description, description.digest, name, { form, caller: role === "caller" }).map((f) => ({ suffix: f.suffix, bytes: encodeUtf8(f.text) }));
    const files = written(this.options.form, this.role);
    // What the wagon list could not read is refused before the files beside are looked at: no command mends it.
    const long = nameFault(description.name);
    if (long !== undefined) return this.refuse(`${path}: ${long}`);
    const faults = moduleSizeFaults(directory + stem, files, (suffix) => {
      if (!listing.keys.has(keyOf(stem + suffix))) return undefined;
      const entry = this.fs.lstat(directory + stem + suffix);
      return entry?.type === "file" ? entry.size : undefined;
    });
    if (faults.length > 0) {
      for (const fault of faults) this.refuse(fault);
      return;
    }
    const { picture, ids } = look(this.fs, directory, listing, stem, name);

    let collided = false;
    for (const file of files) {
      const at = directory + stem + file.suffix;
      const keys = [`${directoryId}/${stem + file.suffix}`];
      // A link is never followed; it is refused below.
      const id = picture.get(file.suffix)!.kind === "link" ? undefined : ids.get(file.suffix);
      if (id !== undefined) keys.push(id);
      for (const key of keys) {
        const other = this.destinations.get(key);
        if (other !== undefined && !collided) {
          collided = true;
          this.refuse(`${at}: both ${other} and ${path} would be written to this one file; rename or move one of them`);
        }
        this.destinations.set(key, path);
      }
    }
    if (collided) return;

    const { form, check } = this.options;
    const facts: Finding[] = [];
    for (const suffix of SIBLINGS) {
      const state = picture.get(suffix)!;
      const file = files.find((f) => f.suffix === suffix);
      if (blocks(suffix, state, form, this.role)) {
        // A file that cannot be read fails the run where it matters, with its reason.
        if (state.kind === "unreadable") facts.push({ message: state.message, io: true });
        else facts.push({ message: `${directory + stem + suffix}: ${blockingFact(suffix, state, form, this.role, name)}`, io: false });
        continue;
      }
      const fact = check && file !== undefined ? checkFact(state, file, description) : undefined;
      if (fact !== undefined) facts.push({ message: `${directory + stem + suffix}: ${fact}`, io: false });
    }
    if (facts.length === 0) {
      if (!check) {
        for (const file of files) {
          if (!matches(picture, [file])) this.outputs.push({ directory, name: stem + file.suffix, bytes: file.bytes });
        }
      }
      return;
    }
    for (const fact of facts) this.refuse(fact.message, fact.io);
    this.refuse(`${path}: ${this.advice(picture, path, directory + stem, written)}`);
  }

  /**
   * The one piece of advice for a description that was refused: the command
   * asked for, when writing it would succeed; else the command that keeps the
   * one module the files there state, when writing that would succeed, and
   * the files to move away to replace it; else
   * the files to move away or delete.
   */
  private advice(picture: Picture, path: string, base: string, written: (form: OutputForm, role: Role) => Written[]): string {
    const { form, check } = this.options;
    if (wouldWrite(picture, form, this.role)) return `run \`${generateCommand(path, form, this.role)}\``;
    const away = SIBLINGS.filter((suffix) => blocks(suffix, picture.get(suffix)!, form, this.role));
    const there = stated(picture);
    if (there.length === 1) {
      const kept = there[0]!;
      if (wouldWrite(picture, kept.form, kept.role)) {
        const replace = `; to replace it, move away or delete ${away.map((s) => base + s).join(", ")}`;
        const keptFiles = written(kept.form, kept.role);
        const faults = moduleSizeFaults(base, keptFiles, (suffix) => {
          const state = picture.get(suffix)!;
          return "bytes" in state ? state.bytes.length : undefined;
        });
        if (faults.length > 0) {
          const move = away.map((suffix) => base + suffix).join(", ");
          return `keeping the existing module would exceed the wagon list's size limit.\n${faults.join("\n")}\nMove ${move} aside to generate the requested module.`;
        }
        return check && matches(picture, keptFiles)
          ? `to check the module that is there, run \`${generateCommand(path, kept.form, kept.role, true)}\`${replace}`
          : `to keep the module that is there, run \`${generateCommand(path, kept.form, kept.role)}\`${replace}`;
      }
    }
    const unknown = away.filter((suffix) => {
      const kind = picture.get(suffix)!.kind;
      return isJavaScript(suffix) && (kind === "foreign" || kind === "contradicted");
    });
    const compiled = unknown.length === 0 ? "" : `; if a compiler wrote ${unknown.map((s) => base + s).join(" or ")}, delete it and build into another directory (outDir)`;
    return `move away or delete ${away.map((s) => base + s).join(", ")}${compiled}`;
  }
}

function equalBytes(a: Uint8Array, b: Uint8Array): boolean {
  return a.length === b.length && a.every((byte, i) => byte === b[i]);
}

/**
 * Runs `generate` over `paths` on the file system `fs`; returns the exit
 * status, having written the findings to `say`.
 */
export function generate(paths: readonly string[], options: GenerateOptions, say: (line: string) => void, fs: FileSystem = REAL): number {
  const plan = new Plan(options, fs);
  for (const path of paths) plan.add(path);
  if (plan.findings.length > 0) {
    for (const finding of plan.findings) say(finding.io ? `caravan-rpc: ${finding.message}` : finding.message);
    return plan.findings.some((f) => f.io) ? 2 : 1;
  }
  if (options.check) return 0;
  try {
    fs.replaceAll(plan.outputs);
  } catch (caught) {
    if (!(caught instanceof IoError)) throw caught;
    say(`caravan-rpc: ${caught.message}`);
    return 2;
  }
  return 0;
}
