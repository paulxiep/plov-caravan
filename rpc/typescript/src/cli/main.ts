#!/usr/bin/env node
// The `caravan-rpc` command.
//
// Exit status: 0 done; 1 a file is at fault (its diagnostic, or why the
// module was refused, is on standard error); 2 a usage error, or a file that
// cannot be read or written.

import { writeSync } from "node:fs";
import { Diagnostic } from "../description/diagnostic.ts";
import { format, read } from "../description/reader.ts";
import { generate } from "./generate.ts";
import { IoError, readBytes } from "./files.ts";

const USAGE = `Usage:
  caravan-rpc check <file>...
  caravan-rpc format <file>
  caravan-rpc generate [--js | --mjs] [--caller] [--check] <file>.interface.json...

check     read each description; print "<Name>@<version> <digest> <file>" or its diagnostic
format    print a description in its exact byte form, if its only faults are in that form
generate  write the module beside each description: billing.interface.json gives
          billing.caravan.ts; with --js billing.caravan.js and billing.caravan.d.ts;
          with --mjs billing.caravan.mjs and billing.caravan.d.mts
  --js      JavaScript and its declarations instead of TypeScript
  --mjs     the same as --js, named .mjs and .d.mts: for a package whose "type" is not "module"
  --caller  a module that can only call the wagon
  --check   write nothing; fail if a module is missing, out of date or edited

No command writes a description. A diagnostic is written as
<file>:<line>:<column>: <rule>: <message> (expected "<text>").
Exit status: 0 done, 1 a file is at fault, 2 a usage error or a file that cannot be read or written.
`;

class UsageError extends Error {}

// Writes all of `data`: a pipe may take part of it at a time, or none for a moment.
function write(fd: number, data: string | Uint8Array): void {
  const bytes = typeof data === "string" ? Buffer.from(data, "utf8") : data;
  let done = 0;
  while (done < bytes.length) {
    try {
      done += writeSync(fd, bytes, done);
    } catch (caught) {
      const code = (caught as NodeJS.ErrnoException).code;
      if (code === "EAGAIN") continue;
      throw new IoError(`cannot write the output: ${code ?? String(caught)}`);
    }
  }
}

const say = (line: string): void => write(2, line + "\n");

function check(paths: readonly string[]): number {
  if (paths.length === 0) throw new UsageError("check needs at least one file");
  let status = 0;
  for (const path of paths) {
    try {
      const d = read(readBytes(path));
      write(1, `${d.name}@${d.version} ${d.digest} ${path}\n`);
    } catch (caught) {
      if (caught instanceof Diagnostic) {
        say(caught.spell(path));
        status = Math.max(status, 1);
      } else if (caught instanceof IoError) {
        say(`caravan-rpc: ${caught.message}`);
        status = 2;
      } else {
        throw caught;
      }
    }
  }
  return status;
}

function formatCommand(paths: readonly string[]): number {
  if (paths.length !== 1) throw new UsageError("format takes one file");
  const path = paths[0]!;
  let out: Uint8Array;
  try {
    out = format(readBytes(path));
  } catch (caught) {
    if (!(caught instanceof Diagnostic)) throw caught;
    say(caught.spell(path));
    return 1;
  }
  write(1, out);
  return 0;
}

function generateCommand(args: readonly string[]): number {
  const flags = { js: false, mjs: false, caller: false, check: false };
  const paths: string[] = [];
  let ended = false;
  for (const arg of args) {
    if (!ended && arg === "--") ended = true;
    else if (!ended && arg === "--js") flags.js = true;
    else if (!ended && arg === "--mjs") flags.mjs = true;
    else if (!ended && arg === "--caller") flags.caller = true;
    else if (!ended && arg === "--check") flags.check = true;
    else if (!ended && arg.startsWith("-")) throw new UsageError(`generate has no option ${arg}`);
    else paths.push(arg);
  }
  if (flags.js && flags.mjs) throw new UsageError("generate takes --js or --mjs, not both");
  if (paths.length === 0) throw new UsageError("generate needs at least one description");
  const form = flags.mjs ? "mjs" : flags.js ? "js" : "ts";
  return generate(paths, { form, caller: flags.caller, check: flags.check }, say);
}

// A map, not an object: a name such as `constructor` or `toString` is no command.
const COMMANDS = new Map<string, (args: readonly string[]) => number>([
  ["check", (args) => check(endOptions(args))],
  ["format", (args) => formatCommand(endOptions(args))],
  ["generate", generateCommand],
]);

function run(argv: readonly string[]): number {
  const [name, ...rest] = argv;
  if (name === "--help" || name === "-h" || name === "help") {
    write(1, USAGE);
    return 0;
  }
  const command = name === undefined ? undefined : COMMANDS.get(name);
  if (command === undefined) throw new UsageError(name === undefined ? "name a command" : `no command ${name}`);
  return command(rest);
}

// The files of a command that takes no option: `--` may come first.
function endOptions(args: readonly string[]): readonly string[] {
  if (args[0] === "--") return args.slice(1);
  const option = args.find((arg) => arg.startsWith("-"));
  if (option !== undefined) throw new UsageError(`no option ${option}`);
  return args;
}

function main(): number {
  try {
    return run(process.argv.slice(2));
  } catch (caught) {
    if (caught instanceof UsageError) {
      try {
        say(`caravan-rpc: ${caught.message}\n\n${USAGE}`);
      } catch {
        // Standard error is gone too; the status still says it.
      }
      return 2;
    }
    if (caught instanceof IoError) {
      try {
        say(`caravan-rpc: ${caught.message}`);
      } catch {
        // As above.
      }
      return 2;
    }
    throw caught;
  }
}

process.exitCode = main();
