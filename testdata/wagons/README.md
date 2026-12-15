# Wagon-list fixtures

Fixtures for the wagon list, format `build.caravanserai.wagons` ([`wire/wagons.md`](../../wire/wagons.md), [`schema/wagons.json`](../../schema/wagons.json)).

| Folder | Holds |
|---|---|
| `schema/accept/`, `schema/reject/` | Records the schema must accept, and records it must refuse, each wrong in one way its name states |
| `cases/<name>/` | One scan: `tree/` is the source; `case.json` gives the scan; `expected.json` is the exact output |

## A case

`case.json` has three members:

| Member | Meaning |
|---|---|
| `dir` | The directories scanned, in order, relative to `tree/`, exactly as the command receives them; the library receives each as `Options.Dir` over `tree/` |
| `exclude` | The exclusions, in the same frame as `dir` (`--exclude` for the command, `Options.Exclude` for the library) |
| `shows` | One line: what the case shows |

`expected.json` is the command's `--json` output run from `tree/`: one record per entry of `dir`, each its RFC 8785 serialization followed by one line feed. A scanner must produce it byte for byte. Every expected record was written by hand from the rules in `wire/wagons.md`, not produced by a scanner. Messages are fixed here so that a scanner has one answer, but they are not part of the contract.

The descriptions in the trees are copies, byte for byte, of tracked files of the conformance kit: `sample.interface.json` is `conformance/wire/testdata/canonical/accept/minimal.interface.json` (`Sample` 1.0.0, digest `sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc`), and `description-invalid/tree/broken.interface.json` is `conformance/wire/testdata/canonical/reject/duplicate-key.json`, whose finding (`duplicate-key` at line 151, column 3) the kit's vectors fix.

Two checks run in the verifier: `tools/schema-check/check.ts` validates every record of every `expected.json` and the `schema/` folders against the schema, and `tools/schema-check/wagons-bytes.ts` checks, without the schema, that each `expected.json` is in its exact byte form, sorted as the format states, uses only the fifteen codes with their severities, and that each code is used by a case or listed below.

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
