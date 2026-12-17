// Checks the expected wagon-list records of testdata/wagons/cases without the schema.
//
//   node wagons-bytes.ts <cases-folder> <readme>
//
// Each case is a folder holding `tree/`, `case.json` and `expected.json`. The
// check asserts, for every case:
//   - case.json is an object with `dir` (a non-empty list of non-empty strings),
//     `exclude` (a list of strings) and `shows` (a non-empty string), and nothing else;
//   - expected.json is UTF-8 with no carriage return, one record per entry of
//     `dir`, each line the RFC 8785 serialization of its own value followed by
//     one line feed, whose `root` is that entry;
//   - `excluded` is in ascending order of its UTF-8 bytes, with no repeat;
//   - `wagons` is sorted by file (bytes of the UTF-8 path), then line;
//     `diagnostics` by file, line and column (absent first), then code, message;
//   - every code is one of the sixteen of the area `wagons`, with its severity.
// Across the cases, each of the sixteen codes is used by a case or named in the
// README's section "## Cases the test constructs". It prints each finding and
// exits 1; it exits 2 when it cannot run. It does not read the sources.

import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";

export const CODES: readonly string[] = [
  "wagons.options-invalid",
  "wagons.root-unreadable",
  "wagons.path-unreadable",
  "wagons.source-malformed",
  "wagons.marker-malformed",
  "wagons.marker-not-literal",
  "wagons.marker-conflict",
  "wagons.name-invalid",
  "wagons.description-name",
  "wagons.description-outside-scan",
  "wagons.description-missing",
  "wagons.description-unreadable",
  "wagons.description-invalid",
  "wagons.name-mismatch",
  "wagons.generated-stale",
  "wagons.marker-not-listed",
];

const CONSTRUCTED = "## Cases the test constructs";

export class UsageError extends Error {}

// The RFC 8785 serialization of a parsed JSON value: keys sorted by UTF-16 code
// units (the default string sort), strings and numbers as ECMAScript writes them.
export function canonical(value: unknown): string {
  if (value === null || typeof value === "boolean" || typeof value === "string") {
    return JSON.stringify(value);
  }
  if (typeof value === "number") {
    if (!Number.isFinite(value)) throw new Error("a number that is not finite");
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) {
    return "[" + value.map(canonical).join(",") + "]";
  }
  if (typeof value === "object") {
    const record = value as Record<string, unknown>;
    const keys = Object.keys(record).sort();
    return "{" + keys.map((key) => JSON.stringify(key) + ":" + canonical(record[key])).join(",") + "}";
  }
  throw new Error(`a value JSON cannot hold: ${typeof value}`);
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function bytesCompare(a: string, b: string): number {
  return Buffer.compare(Buffer.from(a, "utf8"), Buffer.from(b, "utf8"));
}

// Compares two optional members, absent first.
function optional<T>(a: T | undefined, b: T | undefined, compare: (x: T, y: T) => number): number {
  if (a === undefined) return b === undefined ? 0 : -1;
  if (b === undefined) return 1;
  return compare(a, b);
}

const byNumber = (x: number, y: number): number => x - y;

function str(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

function num(value: unknown): number | undefined {
  return typeof value === "number" ? value : undefined;
}

function compareWagons(a: Record<string, unknown>, b: Record<string, unknown>): number {
  return optional(str(a["file"]), str(b["file"]), bytesCompare) || optional(num(a["line"]), num(b["line"]), byNumber);
}

function compareDiagnostics(a: Record<string, unknown>, b: Record<string, unknown>): number {
  return (
    optional(str(a["file"]), str(b["file"]), bytesCompare) ||
    optional(num(a["line"]), num(b["line"]), byNumber) ||
    optional(num(a["column"]), num(b["column"]), byNumber) ||
    optional(str(a["code"]), str(b["code"]), bytesCompare) ||
    optional(str(a["message"]), str(b["message"]), bytesCompare)
  );
}

function readCase(folder: string, findings: string[]): string[] | undefined {
  let value: unknown;
  try {
    value = JSON.parse(readFileSync(join(folder, "case.json"), "utf8"));
  } catch (error) {
    findings.push(`case.json cannot be read as JSON: ${String(error)}`);
    return undefined;
  }
  if (!isObject(value)) {
    findings.push("case.json is not an object");
    return undefined;
  }
  for (const key of Object.keys(value)) {
    if (key !== "dir" && key !== "exclude" && key !== "shows") findings.push(`case.json has an unknown member "${key}"`);
  }
  const dir = value["dir"];
  const exclude = value["exclude"];
  const shows = value["shows"];
  if (!Array.isArray(exclude) || !exclude.every((entry) => typeof entry === "string")) {
    findings.push("case.json: exclude is not a list of strings");
  }
  if (typeof shows !== "string" || shows === "") findings.push("case.json: shows is not a non-empty string");
  if (!Array.isArray(dir) || dir.length === 0 || !dir.every((entry) => typeof entry === "string" && entry !== "")) {
    findings.push("case.json: dir is not a non-empty list of non-empty strings");
    return undefined;
  }
  return dir as string[];
}

function checkRecord(line: string, root: string, used: Set<string>, findings: string[]): void {
  let value: unknown;
  try {
    value = JSON.parse(line);
  } catch (error) {
    findings.push(`a line is not JSON: ${String(error)}`);
    return;
  }
  let form: string;
  try {
    form = canonical(value);
  } catch (error) {
    findings.push(`a line cannot be serialized: ${String(error)}`);
    return;
  }
  if (form !== line) findings.push(`a line is not its RFC 8785 serialization; expected ${form}`);
  if (!isObject(value)) {
    findings.push("a record is not an object");
    return;
  }
  if (value["root"] !== root) findings.push(`the record's root is ${JSON.stringify(value["root"])}, not ${JSON.stringify(root)}`);
  const excluded = Array.isArray(value["excluded"]) ? value["excluded"].filter((entry) => typeof entry === "string") : [];
  for (let i = 1; i < excluded.length; i++) {
    if (bytesCompare(excluded[i - 1]!, excluded[i]!) >= 0) findings.push(`excluded[${i}] is out of order or repeated`);
  }
  const wagons = Array.isArray(value["wagons"]) ? value["wagons"].filter(isObject) : [];
  const diagnostics = Array.isArray(value["diagnostics"]) ? value["diagnostics"].filter(isObject) : [];
  for (let i = 1; i < wagons.length; i++) {
    if (compareWagons(wagons[i - 1]!, wagons[i]!) > 0) findings.push(`wagons[${i}] is out of order`);
  }
  for (let i = 1; i < diagnostics.length; i++) {
    if (compareDiagnostics(diagnostics[i - 1]!, diagnostics[i]!) > 0) findings.push(`diagnostics[${i}] is out of order`);
  }
  diagnostics.forEach((diagnostic, i) => {
    const code = diagnostic["code"];
    if (typeof code !== "string" || !CODES.includes(code)) {
      findings.push(`diagnostics[${i}] has a code that is not one of the sixteen: ${JSON.stringify(code)}`);
      return;
    }
    used.add(code);
    const severity = code === "wagons.marker-not-listed" ? "warning" : "error";
    if (diagnostic["severity"] !== severity) findings.push(`diagnostics[${i}] (${code}) has severity ${JSON.stringify(diagnostic["severity"])}, not "${severity}"`);
  });
}

function constructedCodes(readme: string): Set<string> {
  const start = readme.indexOf("\n" + CONSTRUCTED + "\n");
  if (start < 0) return new Set();
  const body = readme.slice(start + CONSTRUCTED.length + 2);
  const end = body.indexOf("\n## ");
  const section = end < 0 ? body : body.slice(0, end);
  return new Set(section.match(/wagons\.[a-z-]+/g) ?? []);
}

export interface Report {
  readonly cases: number;
  readonly findings: readonly string[];
}

export function checkCases(casesFolder: string, readmePath: string): Report {
  let names: string[];
  let readme: string;
  try {
    names = readdirSync(casesFolder).filter((name) => statSync(join(casesFolder, name)).isDirectory()).sort();
    readme = readFileSync(readmePath, "utf8");
  } catch (error) {
    throw new UsageError(String(error));
  }
  if (names.length === 0) throw new UsageError(`no case folders in ${casesFolder}`);
  const findings: string[] = [];
  const used = new Set<string>();
  for (const name of names) {
    const folder = join(casesFolder, name);
    const local: string[] = [];
    if (!existsSync(join(folder, "tree")) || !statSync(join(folder, "tree")).isDirectory()) local.push("no tree/ folder");
    const dirs = readCase(folder, local);
    let bytes: Buffer | undefined;
    try {
      bytes = readFileSync(join(folder, "expected.json"));
    } catch (error) {
      local.push(`expected.json cannot be read: ${String(error)}`);
    }
    if (bytes !== undefined) {
      let text: string | undefined;
      try {
        text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
      } catch {
        local.push("expected.json is not UTF-8");
      }
      if (text !== undefined) {
        if (text.includes("\r")) local.push("expected.json holds a carriage return");
        if (!text.endsWith("\n")) local.push("expected.json does not end in a line feed");
        const lines = text.endsWith("\n") ? text.slice(0, -1).split("\n") : text.split("\n");
        if (dirs !== undefined && lines.length !== dirs.length) {
          local.push(`expected.json has ${lines.length} record(s) for ${dirs.length} director(ies)`);
        }
        lines.forEach((line, i) => checkRecord(line, dirs?.[i] ?? "", used, local));
      }
    }
    for (const finding of local) findings.push(`${name}: ${finding}`);
  }
  const constructed = constructedCodes(readme);
  for (const code of CODES) {
    if (!used.has(code) && !constructed.has(code)) {
      findings.push(`${code} is used by no case and not named under "${CONSTRUCTED}" in the README`);
    }
  }
  return { cases: names.length, findings };
}

function main(argv: readonly string[]): number {
  if (argv.length !== 2) {
    console.error("usage: node wagons-bytes.ts <cases-folder> <readme>");
    return 2;
  }
  const [cases, readme] = argv as [string, string];
  try {
    const report = checkCases(cases, readme);
    for (const finding of report.findings) console.log(`FAIL ${finding}`);
    console.log(`${report.cases} cases, ${report.findings.length} findings`);
    return report.findings.length === 0 ? 0 : 1;
  } catch (error) {
    if (error instanceof UsageError) {
      console.error(`wagons-bytes: ${error.message}`);
      return 2;
    }
    throw error;
  }
}

if (import.meta.main) {
  process.exitCode = main(process.argv.slice(2));
}
