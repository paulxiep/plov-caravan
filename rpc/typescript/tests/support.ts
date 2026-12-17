// Paths and helpers shared by the tests.

import { spawnSync, type SpawnSyncReturns } from "node:child_process";
import { lstatSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, readlinkSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { type JsonNode, parseJson } from "../src/json.ts";

/** The package's root directory. */
export const PACKAGE = resolve(dirname(fileURLToPath(import.meta.url)), "..");
/** The repository's root directory. */
export const REPOSITORY = resolve(PACKAGE, "..", "..");

export const CANONICAL = join(REPOSITORY, "conformance", "wire", "testdata", "canonical");
export const SCHEMA_FIXTURES = join(REPOSITORY, "testdata", "interface", "schema");
export const SEMANTIC_FIXTURES = join(REPOSITORY, "testdata", "interface", "semantic");
export const KIT_DESCRIPTIONS = join(REPOSITORY, "conformance", "testdata", "descriptions");

const CLI = join(PACKAGE, "dist", "cli", "main.js");
const TSC = join(PACKAGE, "node_modules", ".bin", "tsc");

/** The built module at `path` under dist/, loaded as the package's users load it. */
export async function loadDist<T>(path: string): Promise<T> {
  return (await import(pathToFileURL(join(PACKAGE, "dist", path)).href)) as T;
}

export function readJson<T>(path: string): T {
  return JSON.parse(readFileSync(path, "utf8")) as T;
}

/** Every accepted description the repository holds, by a name unique among them. */
export function acceptedDescriptions(): { name: string; path: string }[] {
  const out: { name: string; path: string }[] = [];
  const add = (prefix: string, dir: string): void => {
    for (const file of readdirSync(dir).sort()) {
      if (file.endsWith(".interface.json")) out.push({ name: `${prefix}-${file.slice(0, -".interface.json".length)}`, path: join(dir, file) });
    }
  };
  add("canonical", join(CANONICAL, "accept"));
  add("schema", join(SCHEMA_FIXTURES, "accept"));
  add("semantic", SEMANTIC_FIXTURES);
  add("kit", KIT_DESCRIPTIONS);
  return out;
}

/**
 * A new directory outside the package, holding an ES module package.json and
 * node_modules/caravan-rpc linked to this package, as an installed copy would be.
 */
export function project(): string {
  const dir = mkdtempSync(join(tmpdir(), "caravan-rpc-test-"));
  writeFileSync(join(dir, "package.json"), '{ "type": "module" }\n');
  mkdirSync(join(dir, "node_modules"));
  symlinkSync(PACKAGE, join(dir, "node_modules", "caravan-rpc"), "dir");
  return dir;
}

/** A strict tsconfig.json in `dir` over `files`, with no host types unless `changes` add them: generated code needs none. */
export function strictConfig(dir: string, files: readonly string[], changes: object = {}): void {
  const config = {
    compilerOptions: {
      strict: true,
      noUncheckedIndexedAccess: true,
      exactOptionalPropertyTypes: true,
      noImplicitOverride: true,
      noImplicitReturns: true,
      noPropertyAccessFromIndexSignature: true,
      noUnusedLocals: true,
      noUnusedParameters: true,
      verbatimModuleSyntax: true,
      erasableSyntaxOnly: true,
      allowImportingTsExtensions: true,
      noEmit: true,
      module: "nodenext",
      target: "esnext",
      lib: ["esnext"],
      types: [],
      skipLibCheck: false,
      ...changes,
    },
    files: files.map((f) => relative(dir, resolve(dir, f))),
  };
  writeFileSync(join(dir, "tsconfig.json"), JSON.stringify(config, null, 2) + "\n");
}

/** Runs the TypeScript compiler on the project in `dir`. */
export function tsc(dir: string): SpawnSyncReturns<string> {
  return spawnSync(TSC, ["-p", join(dir, "tsconfig.json")], { encoding: "utf8" });
}

/** Runs the built command in `cwd`. */
export function cli(cwd: string, args: readonly string[]): { status: number | null; stdout: Buffer; stderr: string } {
  const result = spawnSync(process.execPath, [CLI, ...args], { cwd });
  return { status: result.status, stdout: result.stdout, stderr: result.stderr.toString("utf8") };
}

/**
 * Every file below `dir` (node_modules left out), with its bytes and
 * modification time, by its path as bytes (one character each): a name need not be UTF-8.
 */
export function snapshot(dir: string): Map<string, { bytes: string; mtime: number }> {
  const out = new Map<string, { bytes: string; mtime: number }>();
  const root = Buffer.from(dir);
  const walk = (at: Buffer): void => {
    for (const name of readdirSync(at, { encoding: "buffer" })) {
      if (name.toString() === "node_modules") continue;
      const path = Buffer.concat([at, Buffer.from("/"), name]);
      const stat = lstatSync(path);
      // A link is recorded as its target, never followed.
      if (stat.isSymbolicLink()) out.set(path.subarray(root.length + 1).toString("latin1"), { bytes: Buffer.from(`link to ${readlinkSync(path, "utf8")}`).toString("base64"), mtime: stat.mtimeMs });
      else if (stat.isDirectory()) walk(path);
      else out.set(path.subarray(root.length + 1).toString("latin1"), { bytes: readFileSync(path).toString("base64"), mtime: stat.mtimeMs });
    }
  };
  walk(root);
  return out;
}

/** A repeatable pseudo-random generator (mulberry32). */
export function seeded(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/** The first name given twice or half of a surrogate pair in `node`, as a place, or undefined. */
function ruleFault(node: JsonNode, at: string): string | undefined {
  if (node.kind === "string") return node.lone ? `${at} holds half of a surrogate pair` : undefined;
  if (node.kind === "array") {
    for (const [i, item] of node.items.entries()) {
      const fault = ruleFault(item, `${at}[${i}]`);
      if (fault !== undefined) return fault;
    }
    return undefined;
  }
  if (node.kind !== "object") return undefined;
  const names = new Set<string>();
  for (const { key, value } of node.members) {
    if (key.lone) return `a name of ${at} holds half of a surrogate pair`;
    if (names.has(key.value)) return `${at} gives the name ${JSON.stringify(key.value)} twice`;
    names.add(key.value);
    const fault = ruleFault(value, `${at}.${key.value}`);
    if (fault !== undefined) return fault;
  }
  return undefined;
}

/**
 * What a test reads an answer with, in one place: JSON that keeps the three rules
 * of wire/wire-v2.md section 3 (a name once, whole characters, 256 levels), or an
 * error. `JSON.parse` alone would approve a name given twice.
 */
export function readAnswer<T = any>(body: string | Uint8Array): T {
  const bytes = typeof body === "string" ? new TextEncoder().encode(body) : body;
  const parsed = parseJson(bytes, { maxDepth: 256 });
  if (!parsed.ok) throw new Error(`the answer is not JSON under the wire's rules: ${parsed.fault.reason} at byte ${parsed.fault.offset}`);
  const fault = ruleFault(parsed.value, "the answer");
  if (fault !== undefined) throw new Error(`the answer breaks a rule of JSON text: ${fault}`);
  return JSON.parse(new TextDecoder().decode(bytes)) as T;
}
