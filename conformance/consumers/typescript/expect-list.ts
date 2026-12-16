// Checks a wagon list read from standard input: no diagnostic, and exactly the
// rows given, in order, each `<interface> <language> <file> <description path>`
// at line 3, where a generated module's const stands. A caller gives none.
//
//   node expect-list.ts [<interface> <language> <file> <description>]... < record.json

import { readFileSync } from "node:fs";

interface WagonList {
  readonly diagnostics: readonly unknown[];
  readonly wagons: readonly {
    readonly interface: string;
    readonly language: string;
    readonly file: string;
    readonly line: number;
    readonly description: { readonly path: string; readonly version: string } | null;
  }[];
}

const args = process.argv.slice(2);
const record = JSON.parse(readFileSync(0, "utf8")) as WagonList;
const fail = (what: string): never => {
  console.error(`FAIL: ${what}: ${JSON.stringify(record)}`);
  process.exit(1);
};
const VERSIONS: Readonly<Record<string, string>> = { Billing: "2.0.0", Audit: "1.0.0" };
if (args.length % 4 !== 0) fail("expect-list.ts takes rows of four arguments");
if (record.diagnostics.length !== 0) fail("the list has diagnostics");
if (record.wagons.length !== args.length / 4) fail(`the list has ${record.wagons.length} rows, not ${args.length / 4}`);
const rows: string[] = [];
for (const [i, row] of record.wagons.entries()) {
  const [name, language, file, description] = args.slice(4 * i, 4 * i + 4);
  if (row.interface !== name || row.language !== language || row.file !== file || row.line !== 3) fail(`row ${i + 1} is not ${name}, ${language}, ${file}:3`);
  if (row.description === null || row.description.path !== description || row.description.version !== VERSIONS[name!]) fail(`row ${i + 1}'s description is not ${description}`);
  rows.push(`${name}, ${language}, ${file}:3`);
}
console.log(`OK: the list holds exactly ${rows.length === 0 ? "no row" : rows.join("; ")}`);
