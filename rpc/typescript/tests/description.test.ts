// The reader and the formatter against the shared vectors (wire/interface.md §13).

import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, test } from "node:test";
import { Diagnostic, STEP_1_RULES, STEP_2_RULES } from "../src/description/diagnostic.ts";
import { format, read } from "../src/description/reader.ts";
import { write } from "../src/description/writer.ts";
import { CANONICAL, KIT_DESCRIPTIONS, readJson, SCHEMA_FIXTURES, SEMANTIC_FIXTURES } from "./support.ts";

type Expected =
  | { verdict: "accept"; digest: string }
  | { verdict: "reject"; rule: string; line: number; column: number; expected: string; formatted: string | null };

function diagnosticOf(run: () => unknown): Diagnostic {
  try {
    run();
  } catch (caught) {
    if (caught instanceof Diagnostic) return caught;
    throw caught;
  }
  assert.fail("no diagnostic");
}

/** Every file of `dirs` is named in `names`, and every name is a file. */
function covers(names: readonly string[], files: readonly string[]): void {
  assert.deepEqual([...names].sort(), [...files].sort(), "the expectations and the files differ");
}

describe("the byte vectors (steps 1 and 2)", () => {
  const expect = readJson<Record<string, Expected>>(join(CANONICAL, "expect.json"));
  const accepted = readdirSync(join(CANONICAL, "accept"));
  const rejected = readdirSync(join(CANONICAL, "reject"));
  const bytesOf = (name: string): Uint8Array =>
    readFileSync(join(CANONICAL, accepted.includes(name) ? "accept" : "reject", name));

  test("every file has an entry and every entry a file", () => {
    covers(Object.keys(expect), [...accepted, ...rejected]);
    assert.equal(Object.keys(expect).length, 77);
    const repairable = Object.values(expect).filter((e) => e.verdict === "reject" && e.formatted !== null);
    assert.equal(repairable.length, 45);
  });

  for (const [name, want] of Object.entries(expect)) {
    test(name, () => {
      const bytes = bytesOf(name);
      if (want.verdict === "accept") {
        assert.ok(accepted.includes(name));
        const description = read(bytes);
        assert.equal(description.digest, want.digest);
        assert.deepEqual(write(description), new Uint8Array(bytes), "written back, the bytes differ");
        assert.deepEqual(format(bytes), new Uint8Array(bytes), "formatting an accepted file changes it");
        return;
      }
      assert.ok(rejected.includes(name));
      const got = diagnosticOf(() => read(bytes));
      assert.deepEqual(
        { rule: got.rule, line: got.line, column: got.column, expected: got.expected },
        { rule: want.rule, line: want.line, column: want.column, expected: want.expected },
      );
      assert.ok((STEP_1_RULES as readonly string[]).includes(got.rule) || (STEP_2_RULES as readonly string[]).includes(got.rule));
      if (want.formatted === null) {
        assert.equal(got.formattable, false);
        const refused = diagnosticOf(() => format(bytes));
        assert.equal(refused.rule, want.rule);
      } else {
        assert.equal(got.formattable, true);
        assert.deepEqual(format(bytes), new Uint8Array(bytesOf(want.formatted)));
      }
    });
  }
});

describe("the structure fixtures (step 3), by rule name", () => {
  const rules = readJson<Record<string, string>>(join(SCHEMA_FIXTURES, "reject-rules.json"));

  test("every rejected file has a rule and every rule a file", () => {
    covers(Object.keys(rules), readdirSync(join(SCHEMA_FIXTURES, "reject")));
  });

  for (const [name, rule] of Object.entries(rules)) {
    test(name, () => {
      assert.equal(diagnosticOf(() => read(readFileSync(join(SCHEMA_FIXTURES, "reject", name)))).rule, rule);
    });
  }

  for (const name of readdirSync(join(SCHEMA_FIXTURES, "accept"))) {
    test(`accept/${name}`, () => {
      read(readFileSync(join(SCHEMA_FIXTURES, "accept", name)));
    });
  }
});

describe("the meaning fixtures (step 4), by rule name", () => {
  const expect = readJson<Record<string, { verdict: "accept" } | { verdict: "reject"; rule: string }>>(
    join(SEMANTIC_FIXTURES, "expect.json"),
  );

  test("every file has an entry and every entry a file", () => {
    covers(
      Object.keys(expect),
      readdirSync(SEMANTIC_FIXTURES).filter((name) => name !== "expect.json"),
    );
  });

  for (const [name, want] of Object.entries(expect)) {
    test(name, () => {
      const bytes = readFileSync(join(SEMANTIC_FIXTURES, name));
      if (want.verdict === "accept") read(bytes);
      else assert.equal(diagnosticOf(() => read(bytes)).rule, want.rule);
    });
  }
});

test("the kit's descriptions are accepted", () => {
  for (const name of readdirSync(KIT_DESCRIPTIONS)) read(readFileSync(join(KIT_DESCRIPTIONS, name)));
});

test("a diagnostic is spelled as the kit spells it", () => {
  const got = diagnosticOf(() => read(new TextEncoder().encode('{"a": 1}\n')));
  assert.equal(got.spell("x.json"), `x.json:1:2: layout: ${got.message} (expected "\\n  \\"a\\"")`);
});
