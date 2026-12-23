# Wagon-list fixtures

Fixtures for the wagon list, format `build.caravanserai.wagons` ([`wire/wagons.md`](../../wire/wagons.md), [`schema/wagons.json`](../../schema/wagons.json)).

| Folder | Holds |
|---|---|
| `schema/accept/`, `schema/reject/` | Records the schema must accept, and records it must refuse, each wrong in one way its name states |
| `cases/<name>/` | One scan: `tree/` is the source; `case.json` gives the scan; `expected.json` is the exact output |
| `go-heads.json`, `java-heads.json` | Head vectors shared by the list's reader of a generated file's head and the SDK's generator: each has a `name`, a source and what it must give (a wagon, a caller, nothing, or the code of a finding, at a line and column); `java-heads.json` also has a `shows` line for each. An octal escape in a Java vector names a character, not a byte (`wire/wagons.md` §6.9) |

## A case

`case.json` has three members:

| Member | Meaning |
|---|---|
| `dir` | The directories scanned, in order, relative to `tree/`, exactly as the command receives them; the library receives each as `Options.Dir` over `tree/` |
| `exclude` | The exclusions, in the same frame as `dir` (`--exclude` for the command, `Options.Exclude` for the library) |
| `shows` | One line: what the case shows |

`expected.json` is the command's `--json` output run from `tree/`: one record per entry of `dir`, each its RFC 8785 serialization followed by one line feed. A scanner must produce it byte for byte. Every expected record was written by hand from the rules in `wire/wagons.md`, not produced by a scanner. Messages are fixed here so that a scanner has one answer, but they are not part of the contract.

The descriptions in the trees are copies, byte for byte, of tracked files of the conformance kit: `sample.interface.json` is `conformance/wire/testdata/canonical/accept/minimal.interface.json` (`Sample` 1.0.0, digest `sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc`) except in `ts-stale`, where it is `escape-quote.interface.json` of the same folder (`Sample` 1.0.0 with other bytes, digest `sha256:2ec560867eca0bda46545b675ecb230ca4d09a7f278fc397dd26d28c2f62a6d8`); `comments.interface.json` in `ts-stale` is `comments.interface.json` of that folder (`Comments` 1.4.0, digest `sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440`); and `broken.interface.json` in `description-invalid` and `ts-description-faults` is `conformance/wire/testdata/canonical/reject/duplicate-key.json`, whose finding (`duplicate-key` at line 151, column 3) the kit's vectors fix. The digests that the `ts-*` modules state were computed with `sha256sum` over these files.

Two checks run in the verifier: `tools/schema-check/check.ts` validates every record of every `expected.json` and the `schema/` folders against the schema, and `tools/schema-check/wagons-bytes.ts` checks, without the schema, that each `expected.json` is in its exact byte form, sorted as the format states, uses only the sixteen codes with their severities, and that each code is used by a case or listed below.

## Cases the test constructs

These cannot be committed as files, or depend on the machine; the scanner's test builds each in a temporary directory, from the same rules.

| Case | Expected |
|---|---|
| A starting directory that is, or passes through, a symbolic link | `wagons.root-unreadable`, `the directory "X" is a symbolic link`, hint `name the real directory`; nothing below it opened |
| A starting component that is a regular file | `wagons.root-unreadable` |
| A link below the root, to a file or a directory | Not followed, no diagnostic |
| A description path that passes through a link | `wagons.description-outside-scan` |
| A source file of exactly 4,194,304 bytes, and of one byte more | The first is read; the second is `wagons.path-unreadable`, `the file is larger than 4194304 bytes and was not read` |
| A description of exactly 4,194,304 bytes, and of one byte more | The first is read; the second is `wagons.description-unreadable`, `the description "P" is larger than 4194304 bytes and was not read` |
| Brackets nested 256 deep, and 257 deep, in each language | The first is read; the second is `wagons.source-malformed`, the reason `brackets nest deeper than 256` |
| A file or directory name that is not UTF-8, or that holds a backslash or a colon | Not read: `wagons.path-unreadable` at its parent directory (no `file` when the parent is the root itself), the name's bytes in the message written `\xNN` |
| `--exclude a:b .` (command only) | Exit 2, usage on standard error, nothing on standard output |
| A source file, a directory and a description the process may not read | `wagons.path-unreadable`; `wagons.description-unreadable` |
| `Options.Dir` or an `Exclude` entry that fails `fs.ValidPath` or holds a backslash, colon or NUL (library only) | No list: one `wagons.options-invalid` and an `*Error` of kind `ErrInvalid` |
| A generated module in a `.js` or `.mjs` file (provider and caller, with its reference; a `"ts"` module there, which is compiler output; a bundle that keeps the import and one that drops it; a minified file; a module with carriage returns, a line separator or a byte-order mark; a stale one) | The rows and findings of the rules, as `ts-*` cases show for `.ts`; no `.js` file may be committed, so the test builds each tree in memory |
| A `.js`, `.mjs` or `.ts` file of exactly 4,194,304 bytes, and of one byte more; the same under an excluded directory | The first is read and gives nothing; the second is `wagons.path-unreadable`, `the file is larger than 4194304 bytes and was not read`; under an excluded directory it is never opened |
| `.cjs`, `.jsx`, `.JS`, `.js.map`, `.mts` and `.d.mts` files with a generated module's text | Not opened, no row |
| A generated module that is a link, or names a description through a link | The link is not followed; the description is `wagons.description-outside-scan` |
| A generated module the process may not read, and one whose description it may not read | `wagons.path-unreadable`; `wagons.description-unreadable` |
| `node_modules` and `dist` excluded, each holding a module that would be a row or a file over the size limit, and the same tree with no exclusion | Excluded: no row and no finding; not excluded: the row and `wagons.path-unreadable`. Git ignores these two names, so no committed case can hold them; `ts-exclusions` shows the same with `packages` and `built` |
