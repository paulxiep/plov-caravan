// Validates a fixture corpus against a JSON Schema (draft 2020-12) with ajv.
//
//   node check.ts <schema.json> <fixture-folder>
//
// The folder is in one of two layouts, decided by whether it holds an
// `expect.json`. Without one it holds `accept/` and `reject/`: every `*.json`
// file in `accept/` must validate and every one in `reject/` must not. With
// one, `expect.json` is an object keyed by file name (relative to the folder);
// each entry with a `schema` member of "accept" or "reject" names a file that
// must validate or must not, and entries without one are skipped. The command prints each
// file whose verdict is not its folder's and exits 1; it exits 2 when it
// cannot run (bad arguments, an unreadable or invalid schema, a missing or
// empty folder, a fixture that is not JSON). It knows nothing about what the
// schema describes.

import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { Ajv2020 } from "ajv/dist/2020.js";

export type Verdict = "accept" | "reject";

export interface Failure {
  readonly file: string;
  readonly expected: Verdict;
  readonly detail: string;
}

export interface Report {
  readonly checked: Readonly<Record<Verdict, number>>;
  readonly failures: readonly Failure[];
}

export class UsageError extends Error {}

function readText(path: string): string {
  try {
    return readFileSync(path, "utf8");
  } catch (error) {
    throw new UsageError(`cannot read ${path}: ${String(error)}`);
  }
}

function fixtureFiles(folder: string): string[] {
  let names: string[];
  try {
    names = readdirSync(folder);
  } catch {
    throw new UsageError(`missing folder: ${folder}`);
  }
  const files = names.filter((name) => name.endsWith(".json")).sort();
  if (files.length === 0) {
    throw new UsageError(`no .json files in ${folder}`);
  }
  return files;
}

export function checkCorpus(schemaPath: string, corpus: string): Report {
  let schema: unknown;
  try {
    schema = JSON.parse(readText(schemaPath));
  } catch (error) {
    if (error instanceof UsageError) throw error;
    throw new UsageError(`schema is not JSON: ${schemaPath}: ${String(error)}`);
  }
  const ajv = new Ajv2020({ strict: true, allErrors: true });
  let validate;
  try {
    validate = ajv.compile(schema as object);
  } catch (error) {
    throw new UsageError(`schema does not compile: ${String(error)}`);
  }

  const checked: Record<Verdict, number> = { accept: 0, reject: 0 };
  const failures: Failure[] = [];
  const judge = (file: string, expected: Verdict, value: unknown): void => {
    checked[expected] += 1;
    const valid = validate(value);
    if (expected === "accept" && !valid) {
      const first = validate.errors?.[0];
      const where = first === undefined ? "" : ` (${first.instancePath || "/"} ${first.message ?? ""})`;
      failures.push({ file, expected, detail: `refused by the schema${where}` });
    } else if (expected === "reject" && valid) {
      failures.push({ file, expected, detail: "accepted by the schema" });
    }
  };
  const manifestPath = join(corpus, "expect.json");
  if (existsSync(manifestPath)) {
    let manifest: unknown;
    try {
      manifest = JSON.parse(readText(manifestPath));
    } catch (error) {
      if (error instanceof UsageError) throw error;
      throw new UsageError(`expect.json is not JSON: ${String(error)}`);
    }
    if (typeof manifest !== "object" || manifest === null || Array.isArray(manifest)) {
      throw new UsageError("expect.json is not an object");
    }
    for (const [name, entry] of Object.entries(manifest)) {
      const verdict: unknown = typeof entry === "object" && entry !== null ? (entry as Record<string, unknown>)["schema"] : undefined;
      if (verdict !== "accept" && verdict !== "reject") continue;
      let value: unknown;
      try {
        value = JSON.parse(readText(join(corpus, name)));
      } catch (error) {
        if (error instanceof UsageError) throw error;
        throw new UsageError(`fixture is not JSON: ${name}: ${String(error)}`);
      }
      judge(name, verdict, value);
    }
    if (checked.accept + checked.reject === 0) {
      throw new UsageError("expect.json has no entry with a schema verdict");
    }
    return { checked, failures };
  }
  for (const expected of ["accept", "reject"] as const) {
    const folder = join(corpus, expected);
    for (const name of fixtureFiles(folder)) {
      const file = join(expected, name);
      let value: unknown;
      try {
        value = JSON.parse(readText(join(folder, name)));
      } catch (error) {
        if (error instanceof UsageError) throw error;
        throw new UsageError(`fixture is not JSON: ${file}: ${String(error)}`);
      }
      judge(file, expected, value);
    }
  }
  return { checked, failures };
}

function main(argv: readonly string[]): number {
  if (argv.length !== 2) {
    console.error("usage: node check.ts <schema.json> <fixture-folder>\n  folder with expect.json: its entries with a \"schema\" member of accept or reject are checked;\n  folder without: accept/ and reject/ subfolders");
    return 2;
  }
  const [schemaPath, corpus] = argv as [string, string];
  try {
    const report = checkCorpus(resolve(schemaPath), resolve(corpus));
    for (const failure of report.failures) {
      console.log(`FAIL ${failure.file}: expected ${failure.expected}, ${failure.detail}`);
    }
    const { accept, reject } = report.checked;
    console.log(`${accept} accept, ${reject} reject, ${report.failures.length} wrong`);
    return report.failures.length === 0 ? 0 : 1;
  } catch (error) {
    if (error instanceof UsageError) {
      console.error(`schema-check: ${error.message}`);
      return 2;
    }
    throw error;
  }
}

if (import.meta.main) {
  process.exitCode = main(process.argv.slice(2));
}
