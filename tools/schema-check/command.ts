// Judges every fixture of the definition with the built command, and compares what it prints with what is written
// down for the fixture.
//
//   node command.ts <caravan> <testdata> <reject.golden.json>
//
// <caravan> is the built command and <testdata> the folder that holds:
//
//   definition/coverage.json   `files`: the path of each fixture, with the SHA-256 of its bytes
//   definition/**              the fixtures
//   expectations/**            what must be found in each accepted one; README.md there gives the format
//   compose/, source/          the compose files and source trees that an expectation names
//
// <reject.golden.json> has the one finding of each fixture of definition/schema/reject.
//
// The fixtures on disk must be those of coverage.json, byte for byte, and each accepted one must have one expectation
// at its own path. Then each context of each expectation is written out as a project: the fixture's bytes as
// caravan.yaml, a copy of the source tree, and the compose file where the definition says it is. `caravan validate
// --json` runs there. Its diagnostics must be those written down, its exit status must fit them, and both must fit
// the folder the fixture lies in, which an expectation moved together with its fixture cannot hide.
//
// The command prints a line for each thing that is wrong, then one with the numbers of fixtures and projects judged,
// and exits 1 when anything is wrong. It exits 2 when it cannot run. It shares no code with the Go tests, which judge
// the same files.

import { execFile } from "node:child_process";
import { createHash } from "node:crypto";
import { accessSync, constants, cpSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, posix, relative, resolve, sep } from "node:path";
import { isDeepStrictEqual } from "node:util";

// How many commands run at once.
const AT_ONCE = 4;
// A command that runs this long hangs.
const HANGS_AFTER_MS = 120_000;

export interface Report {
  readonly fixtures: number;
  readonly projects: number;
  readonly wrong: readonly string[];
}

export class UsageError extends Error {}

// Fault is something wrong with one file, told in a line of the report.
class Fault extends Error {}

interface Finding {
  readonly code: string;
  readonly pointer: string;
  readonly severity: string;
}

interface Context {
  readonly compose: string | null;
  readonly source: string | null;
  readonly rules: readonly Finding[];
  readonly refusals: readonly Finding[];
}

interface Project {
  readonly path: string;
  readonly label: string;
  readonly definition: Buffer;
  readonly context: Context;
}

interface Outcome {
  readonly status: number;
  readonly stdout: string;
  readonly stderr: string;
}

type Members = Readonly<Record<string, unknown>>;

const REJECTED = "schema/reject";

// Where the command looks for a compose file when the definition states none, in its order.
const COMPOSE_PLACES: readonly string[] = [
  "infra/docker-compose.yaml", "infra/docker-compose.yml",
  "docker-compose.yaml", "docker-compose.yml",
  "compose.yaml", "compose.yml",
];

// The rejected fixtures whose fault is the version. The command answers for the version before it looks at the
// structure, so it says something else than reject.golden.json. A file without a version is read as one of the earlier
// format, of which the resource "db" is told that its default has changed.
const OF_THE_VERSION: ReadonlyMap<string, readonly Finding[]> = new Map([
  [
    "caravan-missing.json",
    [
      { code: "definition.version-missing", pointer: "", severity: "error" },
      { code: "fate.default-changed", pointer: "/resources/db", severity: "warning" },
    ],
  ],
  ["caravan-number.json", [{ code: "definition.version-not-string", pointer: "/caravan", severity: "error" }]],
  ["caravan-other-version.json", [{ code: "definition.unsupported-version", pointer: "/caravan", severity: "error" }]],
]);

// The mixed fixtures in which the rules find an error only when there is no source tree to read. The command always has
// one, and there finds the refusals alone.
const MIXED_WITHOUT_A_TREE: ReadonlySet<string> = new Set(["valid/accept/mixed/caller-language-from-source.json"]);

function isObject(value: unknown): value is Members {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isRefusal(finding: Finding): boolean {
  return finding.code.startsWith("target.");
}

function message(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function inOrder(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

// Lists every file below a folder by its path with slashes, in order.
function filesBelow(folder: string): string[] {
  try {
    return readdirSync(folder, { recursive: true, withFileTypes: true })
      .filter((entry) => !entry.isDirectory())
      .map((entry) => relative(folder, join(entry.parentPath, entry.name)).split(sep).join("/"))
      .sort(inOrder);
  } catch (error) {
    throw new UsageError(`cannot list ${folder}: ${message(error)}`);
  }
}

function readJSON(path: string): unknown {
  try {
    return JSON.parse(readFileSync(path, "utf8"));
  } catch (error) {
    throw new UsageError(`cannot read ${path}: ${message(error)}`);
  }
}

// --- what is written down --------------------------------------------------------------------------------------------

function listedFixtures(coverage: string): ReadonlyMap<string, string> {
  const listing = readJSON(coverage);
  const files = isObject(listing) ? listing["files"] : undefined;
  if (!isObject(files)) throw new UsageError(`${coverage} has no "files" member that is an object`);
  return new Map(
    Object.entries(files).map(([path, entry]) => {
      const digest = isObject(entry) ? entry["sha256"] : undefined;
      if (typeof digest !== "string") throw new UsageError(`${coverage} states no sha256 for ${path}`);
      return [path, digest];
    }),
  );
}

function rejectFindings(path: string): ReadonlyMap<string, readonly Finding[]> {
  const files = readJSON(path);
  if (!isObject(files)) throw new UsageError(`${path} is not an object`);
  return new Map(
    Object.entries(files).map(([name, list]) => {
      if (!Array.isArray(list)) throw new UsageError(`${path}: ${name} is not a list`);
      return [
        name,
        list.map((one: unknown) => {
          const [code, pointer] = isObject(one) ? [one["code"], one["pointer"]] : [];
          if (typeof code !== "string" || typeof pointer !== "string") {
            throw new UsageError(`${path}: a finding of ${name} has no code or no pointer`);
          }
          return { code, pointer, severity: "error" };
        }),
      ];
    }),
  );
}

function members(value: unknown, what: string, ...names: readonly string[]): Members {
  if (!isObject(value)) throw new Fault(`${what} is not an object`);
  const held = Object.keys(value).sort(inOrder);
  if (!isDeepStrictEqual(held, [...names].sort(inOrder))) throw new Fault(`${what} has the members ${held.join(", ")}`);
  return value;
}

function list(value: unknown, what: string): readonly unknown[] {
  if (!Array.isArray(value)) throw new Fault(`${what} is not a list`);
  return value;
}

function text(value: unknown, what: string): string {
  if (typeof value !== "string") throw new Fault(`${what} is not text`);
  return value;
}

function textOrNull(value: unknown, what: string): string | null {
  return value === null ? null : text(value, what);
}

function expectedFindings(value: unknown, what: string): Finding[] {
  return list(value, what).map((item) => {
    const one = members(item, `a finding of ${what}`, "code", "pointer", "severity", "target");
    return {
      code: text(one["code"], `a code of ${what}`),
      pointer: text(one["pointer"], `a pointer of ${what}`),
      severity: text(one["severity"], `a severity of ${what}`),
    };
  });
}

// Reads the contexts of an expectation. The findings without a source tree are left aside: the command always has one.
function contextsOf(path: string): Context[] {
  let value: unknown;
  try {
    value = JSON.parse(readFileSync(path, "utf8"));
  } catch (error) {
    throw new Fault(`the expectation cannot be read: ${message(error)}`);
  }
  const contexts = list(members(value, "the expectation", "contexts")["contexts"], "contexts");
  if (contexts.length === 0) throw new Fault("the expectation has no context");
  return contexts.map((item) => {
    const one = members(item, "a context", "compose", "source", "reads", "rules", "rules_without_source", "refusals", "refusals_without_source");
    return {
      compose: textOrNull(one["compose"], "compose"),
      source: textOrNull(one["source"], "source"),
      rules: expectedFindings(one["rules"], "rules"),
      refusals: expectedFindings(one["refusals"], "refusals"),
    };
  });
}

// --- the command -----------------------------------------------------------------------------------------------------

// Writes a file or makes a folder at a path that the definition states, which must stay in the project.
function inside(project: string, stated: string): string {
  const path = resolve(project, stated);
  if (path !== project && !path.startsWith(project + sep)) throw new Fault(`the path ${stated} leaves the project`);
  return path;
}

function makeFolder(path: string): void {
  try {
    mkdirSync(path, { recursive: true });
  } catch (error) {
    throw new Fault(`a folder of the project cannot be made: ${message(error)}`);
  }
}

// Writes a fixture out as a project directory with what its context names. Nothing that is written takes the place of
// something else: what the command reads is the fixture, and the compose file of the context or none.
function writeProject(testdata: string, project: string, { path, definition, context }: Project): void {
  if (context.source === null) {
    mkdirSync(project);
  } else {
    try {
      cpSync(join(testdata, "source", context.source), project, { recursive: true });
    } catch (error) {
      throw new Fault(`the source tree ${context.source} cannot be copied: ${message(error)}`);
    }
  }
  try {
    writeFileSync(join(project, "caravan.yaml"), definition, { flag: "wx" });
  } catch (error) {
    throw new Fault(`the fixture cannot be written beside the source tree ${context.source}: ${message(error)}`);
  }
  // The structure of a rejected one is wrong, so nothing else of it is looked at.
  if (posix.dirname(path) === REJECTED) return;
  const states: unknown = JSON.parse(definition.toString("utf8"));
  if (!isObject(states)) throw new Fault("the fixture is not an object");
  if (context.source === null) {
    // The expectation was written for no tree at all. The command always reads the directory it is in, and would
    // report each path of the definition that is not there, so each is made.
    const entries = states["entries"];
    for (const entry of isObject(entries) ? Object.values(entries) : []) {
      const stated = isObject(entry) ? entry["path"] : undefined;
      if (typeof stated === "string") makeFolder(inside(project, stated));
    }
  }
  const stated = states["compose"];
  const places = typeof stated === "string" ? [stated] : COMPOSE_PLACES;
  const there = places.find((place) => existsSync(inside(project, place)));
  if (there !== undefined) throw new Fault(`the project has a ${there} already, which the command would read as its compose file`);
  if (context.compose !== null) {
    const at = inside(project, typeof stated === "string" ? stated : "compose.yaml");
    makeFolder(dirname(at));
    try {
      writeFileSync(at, readFileSync(join(testdata, "compose", context.compose)), { flag: "wx" });
    } catch (error) {
      throw new Fault(`the compose file ${context.compose} cannot be copied: ${message(error)}`);
    }
  }
  // Whatever wrote it, what is judged has to be the fixture that was counted.
  if (!readFileSync(join(project, "caravan.yaml")).equals(definition)) throw new Fault("the project replaced the fixture");
}

function validate(caravan: string, project: string): Promise<Outcome> {
  return new Promise((done, failed) => {
    const args = ["validate", "--json", "--config", "caravan.yaml"];
    execFile(caravan, args, { cwd: project, encoding: "utf8", timeout: HANGS_AFTER_MS }, (error, stdout, stderr) => {
      if (error === null) {
        done({ status: 0, stdout, stderr });
      } else if (typeof error.code === "number") {
        done({ status: error.code, stdout, stderr });
      } else if (typeof error.code === "string") {
        failed(new UsageError(`cannot run ${caravan}: ${error.message}`));
      } else {
        failed(new Fault(`the command was ended by ${error.signal ?? "a signal"}`));
      }
    });
  });
}

// Reads what the command printed: one object that holds the list of diagnostics alone. A diagnostic about the whole
// definition has no pointer.
function printed({ stdout, stderr }: Outcome): Finding[] {
  if (stderr !== "") throw new Fault(`the command wrote to standard error: ${stderr.trimEnd()}`);
  let value: unknown;
  try {
    value = JSON.parse(stdout);
  } catch (error) {
    throw new Fault(`the command did not print JSON: ${message(error)}`);
  }
  return list(members(value, "what the command printed", "diagnostics")["diagnostics"], "diagnostics").map((item) => {
    if (!isObject(item)) throw new Fault("a diagnostic is not an object");
    return {
      code: text(item["code"], "the code of a diagnostic"),
      pointer: item["pointer"] === undefined ? "" : text(item["pointer"], "the pointer of a diagnostic"),
      severity: text(item["severity"], "the severity of a diagnostic"),
    };
  });
}

// Tells findings in a message. They are compared as values, never as this text.
function shown(findings: readonly Finding[]): string {
  return findings.length === 0 ? "none" : findings.map((one) => `${one.severity} ${one.code} at ${JSON.stringify(one.pointer)}`).join(", ");
}

// Says how the diagnostics contradict the folder of a fixture, or nothing. It looks at no expectation.
function folderFault(path: string, findings: readonly Finding[]): string | undefined {
  const errors = findings.filter((one) => one.severity === "error");
  const ofRules = errors.some((one) => !isRefusal(one));
  const ofTargets = findings.some(isRefusal);
  const refused = errors.some(isRefusal) && !ofRules;
  switch (posix.dirname(path)) {
    case "schema/accept":
      return findings.length === 0 ? undefined : "takes no diagnostic";
    case "valid/accept/warned":
      return findings.length > 0 && errors.length === 0 ? undefined : "takes warnings and no error";
    case "valid/accept/rules":
      return ofRules && !ofTargets ? undefined : "takes an error of the rules and no refusal";
    case "valid/accept/refused":
      return refused ? undefined : "takes a refusal and no error of the rules";
    case "valid/accept/mixed":
      if (MIXED_WITHOUT_A_TREE.has(path)) return refused ? undefined : "takes a refusal alone for this one";
      return ofRules && errors.some(isRefusal) ? undefined : "takes an error of the rules and a refusal";
    case REJECTED:
      return errors.length > 0 ? undefined : "takes an error";
    default:
      return "is not one whose outcome is known";
  }
}

function differences(project: Project, outcome: Outcome): string[] {
  const { path, context } = project;
  const found = printed(outcome);
  const wrong: string[] = [];
  // The command prints one list, in the order of files and places. An expectation has the two kinds apart, each in
  // that order.
  const pairs = [
    ["rules", context.rules, found.filter((one) => !isRefusal(one))],
    ["refusals", context.refusals, found.filter(isRefusal)],
  ] as const;
  for (const [kind, want, got] of pairs) {
    if (!isDeepStrictEqual(want, got)) wrong.push(`${kind}: expected ${shown(want)}; got ${shown(got)}`);
  }
  const status = [...context.rules, ...context.refusals].some((one) => one.severity === "error") ? 1 : 0;
  if (outcome.status !== status) wrong.push(`expected the exit status ${status}; got ${outcome.status}`);
  const fault = folderFault(path, found);
  if (fault !== undefined) wrong.push(`the folder ${posix.dirname(path)} ${fault}; got ${shown(found)}`);
  return wrong;
}

// --- the whole -------------------------------------------------------------------------------------------------------

// Two files are for one fixture when their paths differ only in letter case or after the first dot of the name.
function claimOf(path: string): string {
  return posix.join(posix.dirname(path), posix.basename(path).split(".")[0] ?? "").toLowerCase();
}

export async function judge(caravan: string, testdata: string, rejected: string): Promise<Report> {
  try {
    accessSync(caravan, constants.X_OK);
    if (!statSync(caravan).isFile()) throw new Error("it is not a file");
  } catch (error) {
    throw new UsageError(`cannot run ${caravan}: ${message(error)}`);
  }
  const definitions = join(testdata, "definition");
  const expectations = join(testdata, "expectations");
  const listed = listedFixtures(join(definitions, "coverage.json"));
  const rejects = rejectFindings(rejected);
  const onDisk = filesBelow(definitions).filter((path) => path !== "coverage.json");
  if (onDisk.length === 0) throw new UsageError(`no fixture below ${definitions}`);

  const wrong: string[] = [];
  const claims = new Map<string, string[]>();
  for (const path of filesBelow(expectations)) {
    if (path === "README.md") continue;
    const claim = claimOf(path);
    claims.set(claim, [...(claims.get(claim) ?? []), path]);
  }
  for (const path of listed.keys()) {
    if (!onDisk.includes(path)) wrong.push(`${path}: coverage.json lists it and there is no such file`);
  }

  // What each fixture is judged in. A fixture that is not the one coverage.json describes is not judged.
  const projects: Project[] = [];
  const taken = new Set<string>();
  const findingsTaken = new Set<string>();
  for (const path of onDisk) {
    const folder = posix.dirname(path);
    const name = posix.basename(path);
    const definition = readFileSync(join(definitions, path));
    const claimed = claims.get(claimOf(path)) ?? [];
    if (folder === REJECTED) findingsTaken.add(name);
    else taken.add(claimOf(path));

    const digest = listed.get(path);
    if (digest === undefined) {
      wrong.push(`${path}: coverage.json does not list it`);
      continue;
    }
    if (createHash("sha256").update(definition).digest("hex") !== digest) {
      wrong.push(`${path}: its SHA-256 is not the one in coverage.json`);
      continue;
    }
    if (folder === REJECTED) {
      const findings = OF_THE_VERSION.get(name) ?? rejects.get(name) ?? [];
      if (!OF_THE_VERSION.has(name) && findings.length !== 1) {
        wrong.push(`${path}: ${findings.length} findings are written down for it, not one`);
        continue;
      }
      const context = { compose: null, source: null, rules: findings, refusals: [] };
      projects.push({ path, label: path, definition, context });
      continue;
    }
    if (claimed.length !== 1 || claimed[0] !== path) {
      wrong.push(`${path}: it takes one expectation of the same path, and has ${claimed.length === 0 ? "none" : claimed.join(", ")}`);
      continue;
    }
    try {
      contextsOf(join(expectations, path)).forEach((context, i) => {
        projects.push({ path, label: `${path} context ${i}`, definition, context });
      });
    } catch (error) {
      if (!(error instanceof Fault)) throw error;
      wrong.push(`${path}: ${error.message}`);
    }
  }
  for (const [claim, paths] of claims) {
    if (!taken.has(claim)) wrong.push(`${paths.join(", ")}: an expectation without a fixture`);
  }
  for (const name of rejects.keys()) {
    if (!findingsTaken.has(name)) wrong.push(`${REJECTED}/${name}: a finding is written down and there is no fixture`);
  }

  const root = mkdtempSync(join(tmpdir(), "definition-command-"));
  const results: string[][] = projects.map(() => []);
  let next = 0;
  const work = async (): Promise<void> => {
    for (let i = next++; i < projects.length; i = next++) {
      const project = projects[i];
      if (project === undefined) return;
      const folder = join(root, String(i));
      try {
        writeProject(testdata, folder, project);
        results[i] = differences(project, await validate(caravan, folder));
      } catch (error) {
        if (!(error instanceof Fault)) throw error;
        results[i] = [error.message];
      }
    }
  };
  try {
    const workers = await Promise.allSettled(Array.from({ length: AT_ONCE }, work));
    for (const worker of workers) if (worker.status === "rejected") throw worker.reason;
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
  results.forEach((lines, i) => wrong.push(...lines.map((line) => `${projects[i]?.label}: ${line}`)));
  return { fixtures: onDisk.length, projects: projects.length, wrong };
}

async function main(argv: readonly string[]): Promise<number> {
  const [caravan, testdata, rejected] = argv;
  if (argv.length !== 3 || caravan === undefined || testdata === undefined || rejected === undefined) {
    console.error("usage: node command.ts <caravan> <testdata> <reject.golden.json>");
    return 2;
  }
  try {
    const { fixtures, projects, wrong } = await judge(resolve(caravan), resolve(testdata), resolve(rejected));
    for (const line of wrong) console.log(`FAIL ${line}`);
    console.log(`${fixtures} fixtures, ${projects} projects, ${wrong.length} wrong`);
    return wrong.length === 0 ? 0 : 1;
  } catch (error) {
    if (error instanceof UsageError) {
      console.error(`command: ${error.message}`);
      return 2;
    }
    throw error;
  }
}

if (import.meta.main) {
  process.exitCode = await main(process.argv.slice(2));
}
