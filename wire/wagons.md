# Caravan Wagon List — Format 0.1.0

**Format identity:** `build.caravanserai.wagons`
**Format version (`schemaVersion`):** `0.1.0`
**Schema:** [`schema/wagons.json`](../schema/wagons.json) (JSON Schema draft 2020-12, `$id` `https://caravanserai.build/schema/wagons.json`)
**Fixtures:** [`testdata/wagons/`](../testdata/wagons/README.md)
**Status:** The format and the marker rules are published here, and the command `caravan wagons` and the library function `caravan.ListWagons` produce it. The Rust SDK accepts `include_interface!("…", caller)` now; the list reads it as described below. The list reads the modules the TypeScript SDK's generator writes, in `.ts`, `.js` and `.mjs` files (§6.6), the files `caravan-gen-go` writes, in `.go` files (§6.7), and the files `caravan-rpc-generator` writes, in `.java` files (§6.9).

A wagon list says which wagons a code set declares. It reads the source as text, below one directory, and reports each wagon it finds with its name, its file and line, and its interface description if it names one. It compiles nothing, runs nothing, imports nothing and uses no network.

---

## 1. What the list is, and what it is not

| The list | Is |
|---|---|
| A row | The source declares this wagon, by a marker in a position this document lists |
| A record with no error | Complete within the rules and limits of this document: every recognizable marker gave a row, was read as a caller (§6.4), or gave a warning. A name qualified by another package is silent |
| A record with an error | **Incomplete.** Some declaration could not be read; a tool must not place service boundaries from it |
| A warning | A marker the list recognizes but does not list, with what to change so that it is listed |

A row does **not** say that a provider of the wagon exists, is linked into a build, or is served anywhere. It does not say that the wagon's types cross the wire: the Rust macro checks that when the crate builds, and the Python SDK when the process starts. The list deploys nothing and decides no placement.

---

## 2. The command

```text
caravan wagons [--json] [--exclude <dir>]… [dir…]
```

With no directory it scans `.`. It prints one record per directory, in argument order; a directory given twice is printed twice. With `--json` each record is written in the byte form of §5 and no finding goes to standard error; without it the listing is for people and is not part of this format. `--help` shows the exclusions a Python, Rust, Node, Go or Java project usually wants, for example `caravan wagons --exclude .venv .` or `caravan wagons --exclude vendor .`.

| Exit | When |
|---|---|
| 0 | Every directory was scanned; the records hold wagons, none, or only warnings |
| 1 | A record holds an error, or a directory could not be opened. Every directory is still scanned and its record printed |
| 2 | An invalid invocation: usage on standard error, nothing on standard output, nothing scanned. It includes an empty `--exclude` or directory argument, an exclusion that starts with a dash (write `./-x`), an option after a directory (options go first; `--` ends them), a directory argument that is not UTF-8, and an exclusion within a scanned directory whose path there cannot be written in a record (a backslash, a colon, or not UTF-8), such as `--exclude a:b .` on Linux, even when nothing has that name |

The library's `caravan.ListWagons` scans one directory of an `fs.FS` (`Options.Dir`, `.` when empty) with `Options.Exclude`, and returns the same record. `Options.Dir` and each `Exclude` entry must pass `fs.ValidPath` and hold no backslash, colon or NUL; otherwise it returns no record, one `wagons.options-invalid` and an error of kind `ErrInvalid`. Every other problem with the tree is a diagnostic in the record, never an error.

---

## 3. The record

| Field | Type | Meaning |
|---|---|---|
| `format` | string | `build.caravanserai.wagons` |
| `schemaVersion` | string | `0.1.0` |
| `root` | string | The directory scanned, exactly as given (`./app/`, an absolute path); `.` when none was given |
| `excluded` | list of strings | The exclusions that apply within `root`, relative to it, cleaned, without duplicates, sorted. One outside `root` is left out; one that names nothing is kept; one that is `root` or above it is `.`, and then nothing is read |
| `wagons` | list | One row per declaration (§3.1), a repeated name included, sorted by `file` (bytes of the UTF-8 path), then `line`, then position in the line |
| `diagnostics` | list | Every finding (§3.2), sorted by `file`, `line`, `column` (each absent first), then `code`, then `message`; strings compare by their UTF-8 bytes |

The three lists are always present, `[]` when empty. Every path in a record is slash-separated and relative to `root`.

### 3.1 A wagon

| Field | Type | Meaning |
|---|---|---|
| `interface` | string | The name (§7): an ASCII identifier of at most 128 characters; `^[A-Z][A-Za-z0-9]*$` in every Rust row and whenever `description` is not null |
| `language` | string | `python`, `rust`, `typescript`, `javascript`, `go` or `java` in this version. An open value: a later SDK adds rows with its own value, not a new format version |
| `file` | string | The file holding the marker |
| `line` | integer from 1 | The line of the marker's first character: the `@` (of a Python decorator or of a generated Java annotation), the `#`, the macro path, the first token of a call statement, the `const` of a generated TypeScript or JavaScript module, or the `var` of a generated Go file. Lines end at each line feed and nowhere else, as in a description ([`interface.md`](interface.md) §12) |
| `description` | object or `null` | `{"digest", "path", "version"}` of the description the marker names: `path` relative to `root`, `version` the file's, `digest` `sha256:` and the SHA-256 of the file's bytes ([`interface.md`](interface.md) §11). `null` when the marker names none |

### 3.2 A diagnostic

| Member | Type | Present | Meaning |
|---|---|---|---|
| `severity` | `"error"` or `"warning"` | Always | |
| `code` | string | Always | `<area>.<name>`, from the table below; a code is never reused for another meaning |
| `message` | string | Always | One sentence for people |
| `file` | string | When the finding has a file | Relative to `root` |
| `line`, `column` | integers from 1 | When it has a position | `column` counts UTF-8 bytes, as the description reader does |
| `hint` | string | When there is one | What to do |

Where a finding stands:

| Finding | `file`, `line`, `column` |
|---|---|
| About a marker | Its first character: the `@` (of a Python decorator or of a generated Java annotation), the `#` (for a marker inside `cfg_attr`, the `#` of the whole attribute), the macro path, the first token of a listed call statement, the `const` of a generated TypeScript or JavaScript module, or the `var` of a generated Go file |
| A call that is not listed, or a bare reference to the marker | The first character of the reference itself, not of the statement |
| About a binding (§6.3) | The first character of the binding's statement or item |
| `wagons.source-malformed` | The offending token; for an unclosed string, comment or bracket, its opening quote, comment or bracket; for an encoding, the comment that declares it |
| `wagons.marker-not-listed` for a file that names a generated-code package (§6.6, §6.7, §6.9) | The opening quotation mark or backtick of the first place it is named; for a Java file, the first byte of the name |
| `wagons.path-unreadable` | For a name that cannot be written in a record, its parent directory, or no `file` when the parent is `root` itself; otherwise the directory or file. No line |
| `wagons.description-invalid` | `file` is the description's path; `line` and `column` are the reader's position in it |
| `wagons.root-unreadable` | No `file` |

Two declarations that name one invalid description give the finding twice.

**Messages and hints are not part of the format.** Tools match on `code`, `file`, `line` and `column`. The fixtures fix the messages only so that a scanner under test has one answer.

| Code | Severity | When | Effect |
|---|---|---|---|
| `wagons.options-invalid` | error | An invalid `Dir` or `Exclude` entry (library only) | No record |
| `wagons.root-unreadable` | error | A component of the starting directory is missing, a link, or not a directory; or it cannot be listed | No wagons in that record |
| `wagons.path-unreadable` | error | A directory cannot be listed; a source file cannot be read or is over the size limit; a name is not UTF-8 or holds a backslash or colon | Its markers are missing |
| `wagons.source-malformed` | error | A source file cannot be split into tokens, or a Python file declares an encoding other than UTF-8; in a generated module or file (§6.6, §6.7, §6.9), a string or comment opened in its head is not closed | Nothing else from that file |
| `wagons.marker-malformed` | error | A retired argument (§6.1, §6.2), an argument twice, an unknown argument, a positional argument other than `*x` or `**x`, or a shape the SDK does not accept; in a generated module or file (§6.6, §6.7, §6.9), a call that is not five arguments, a statement that cannot end where the grammar says, or an unexpected output form | No row |
| `wagons.marker-not-literal` | error | An argument that is not a literal the list can read, `*x` and `**x` included; a caller's pin or a `__name__` (§6.1) it cannot establish; a literal with an escape it cannot decode; in a generated module or file, an argument that is not one string literal, or holds an invalid escape or bytes that are not UTF-8 | No row |
| `wagons.marker-conflict` | error | Two markers on one class or trait state different facts | No row |
| `wagons.name-invalid` | error | The name fails its check (§7) | No row |
| `wagons.description-name` | error | The description path is empty or absolute, does not end `.interface.json`, or its last component is exactly `.interface.json` | No row |
| `wagons.description-outside-scan` | error | The path leaves `root` (even to come back), passes a link, or falls under an exclusion | No row |
| `wagons.description-missing` | error | No regular file at that path | No row |
| `wagons.description-unreadable` | error | The description cannot be read or is over the size limit | No row |
| `wagons.description-invalid` | error | The description reader ([`interface.md`](interface.md) §12) refuses the file | No row |
| `wagons.name-mismatch` | error | The marker's own name is not the description's `name` | No row |
| `wagons.generated-stale` | error | A generated module or file (§6.6, §6.7, §6.9) states a version or digest other than the description's own | No row |
| `wagons.marker-not-listed` | warning | A recognizable marker in a position this document does not list (§8); a file that names a generated-code package but is not a generated module or file (§6.6, §6.7, §6.9) | No row |

**One diagnostic per declaration, decided in order.** Identity first: when a root name's identity is not established in a file, that file's uses of the name give the one warning of §6.3 and nothing else. In Rust, when the crate's name `caravan_rpc` is bound by something else in the module, that binding is the one that prevents identity, also for a bare name imported through it. Then position: a marker outside a listed position gets its one warning, and its arguments are not examined. Then arguments and the rest: a marker in a listed position with identity established gets the first error that applies, in the table's order from `wagons.marker-malformed` down, `wagons.generated-stale` last; fixing it shows the next. When one marker has several faults of that code, the message is about the first of them in the text. For a generated module or file (§6.6, §6.7, §6.9) the first fault of the call in the text decides, whichever of `wagons.marker-malformed` and `wagons.marker-not-literal` it is; the checks after it are the table's.

---

## 4. Which files are read

- Directories below `root`, every one, nested code sets included, except an excluded directory and everything below it. **There are no default skips**: a `.venv`, `target`, `node_modules`, `dist` or `vendor` directory in the tree is scanned unless it is excluded. Every `.ts`, `.js`, `.mjs`, `.java` and non-excluded `.go` file in it is opened, and one over the size limit (§9) is `wagons.path-unreadable`, so a large file in an output or dependency directory makes the record incomplete until the directory is excluded; a Node project usually passes `--exclude node_modules --exclude dist`, a Go project with vendored dependencies passes `--exclude vendor`, and a Maven or sbt project passes `--exclude target` (a Gradle project, `--exclude build`).
- Files named `*.py`, `*.rs`, `*.ts`, `*.js`, `*.mjs`, `*.go` and `*.java`, matched byte for byte, and a description a marker names. Nothing else is opened: of the JVM, no `*.scala`, `*.kt`, `*.class` or archive. A file named `*.d.ts` is a declaration file, never opened; so is a `*.d.mts`, which is not read at all. For Go, files named `*_test.go` and files whose base name starts with `_` or `.` are skipped before opening, matching the Go toolchain's non-package-source exclusions. The names `*.mts`, `*.cts`, `*.tsx`, `*.cjs` and `*.jsx` are not read.
- No link is followed, and a starting directory that is a link, or passes through one at any component as given (before any `..` is collapsed), is refused and named: `wagons.root-unreadable`, and nothing at or below it is opened. This is decided from each directory entry's type. **On a file system that does not report links in its directory entries, links cannot be refused, for the starting path as for anything below it.** This behavior is shown on Linux, with slash-separated paths; nothing is claimed for other platforms.
- Exclusions are in the same frame as the directories (the working directory for the command, the `fs.FS` for the library) and are compared by cleaned path, never by resolving links. The command compares them under the real path of the working directory: an absolute path that leads through the path the shell reached that directory by counts as leading through the real one, for every directory scanned.
- A description path is resolved from the directory of the file that names it, one component at a time, without cleaning: each component must be a directory the scan listed, the last a regular file. A `.` or empty component names no new entry and is skipped, so `./billing.interface.json` is `billing.interface.json`; the record's `path` is the plain path from `root`. A `..` is followed, and leaving `root` is refused even when the path comes back.

---

## 5. The bytes

Each record is its JSON value serialized by RFC 8785 (JSON Canonicalization Scheme), followed by one line feed: keys sorted, no whitespace, non-ASCII written as itself, absent members left out, `description` written `null` when there is none. A record of `examples/shop` holding one described wagon and one warning, as one line:

```json
{"diagnostics":[{"code":"wagons.marker-not-listed","column":5,"file":"orders.py","hint":"declare it at module level","line":14,"message":"a wagon declared inside a class or function is not listed","severity":"warning"}],"excluded":[],"format":"build.caravanserai.wagons","root":"examples/shop","schemaVersion":"0.1.0","wagons":[{"description":{"digest":"sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc","path":"sample.interface.json","version":"1.0.0"},"file":"orders.py","interface":"Sample","language":"python","line":4}]}
```

---

## 6. The marker rules

A row needs three facts, each read from the marker's own text: that the marker is the SDK's (its **identity**), the **name**, and the **description**. A fact the list cannot read is never replaced by a default.

The rules for Python and Rust cover the SDK's recognizable spellings: bare `wagon` and `include_interface!`, and names rooted at `caravan_rpc` or at an alias made by `import caravan_rpc as Q`. A name qualified by another package (`@trains.wagon`, `#[trains::wagon]`) is silent, even if that package forwards to Caravan. In Rust, `wagon` or `include_interface!` reached through `crate`, `self` or `super` is not another package's: it may lead back to the SDK, is not followed, and gets the warning of §6.3. Text in a string, a comment, a docstring or a doc comment is never a marker.

### 6.1 Python

Files `*.py`. **Module scope** is every statement not inside a `def`, `class` or `lambda` body; the bodies of module-level `if`, `try`, `with`, `for`, `while` and `match` are module scope.

**Names** are compared as Python compares them, after Unicode NFKC normalization: `ｗagon` with a full-width `ｗ` is `wagon` in an import, a binding, a decorator, an attribute, a keyword argument or `__caravan_pin__`, while `wаgon` with a Cyrillic `а` is another name. Keywords, strings and comments are what is written. A file is read as UTF-8: one whose first or second line declares another encoding, in the form Python recognizes (`# coding: latin-1`), is `wagons.source-malformed`, for its bytes are other text to Python. The names Python has for UTF-8, and ASCII, are accepted.

The listed positions:

```python
from caravan_rpc import wagon
import caravan_rpc as rpc

@wagon                                            # P1: a decorator on a module-level class
class Orders: ...

@rpc.wagon(description="billing.interface.json")  # P1, with arguments
class Billing: ...

class _Ledger: ...
_Ledger.__name__ = "Ledger"                       # sets the name for the call below
Ledger = wagon(description="ledger.interface.json")(_Ledger)   # P2: a module-level call
```

- **P1**: `@REF` or `@REF(ARGS)` on a `class` statement in module scope, when every decorator on that class is an SDK marker. A decorator on such a class that starts with an SDK marker but is neither `@REF` nor `@REF(ARGS)`, such as `@wagon()()`, is `wagons.marker-malformed`.
- **P2**: in module scope, the statement `REF(Y)`, `REF(ARGS)(Y)`, `X = REF(Y)` or `X = REF(ARGS)(Y)`, where `Y` is bound by exactly one `class Y` before it and by nothing else in the file, and that class carries no decorator but SDK markers. `Y.__name__ = "…"` between them sets the name; any other value set there, or a `Y.__name__` set in a function before the last such call, is `wagons.marker-not-literal`. The body of a module-level class runs where it stands, so a `Y.__name__` set there counts as one at module level. Setting it after the last call, or on a class marked only by decorators, changes nothing: the SDK has taken the name by then.

**Arguments**: `description=DESC`, at most once. `DESC` is `None` or one or more adjacent string literals, joined, parentheses allowed; a literal has no prefix, or `r` or `u`. An f-string, a name, `*x`, `**x` or any other value is `wagons.marker-not-literal`; any other positional argument, an argument twice or an unknown keyword is `wagons.marker-malformed`. The keyword `local`, with any value, literal or not, is retired and is `wagons.marker-malformed`: every wagon can be split, and an interface that must stay in its process carries no marker.

### 6.2 Rust

Files `*.rs`. A marker's module is the innermost enclosing inline `mod NAME { … }`, or the file; only `use` and `extern crate` items directly in that module count, and a module does not inherit its parent's.

```rust
use caravan_rpc::wagon;

#[wagon]                                          // R1
pub trait Orders: Send + Sync {
    fn place(&self, item: String) -> Result<String, caravan_rpc::RpcError>;
}

#[cfg_attr(feature = "rpc", caravan_rpc::wagon)] // R3, read whatever the predicate
pub trait Stock: Send + Sync {
    fn count(&self, item: String) -> Result<i64, caravan_rpc::RpcError>;
}

// One executable holds one of the next two modules, not both: the provider's, or a caller's.
pub mod billing {
    caravan_rpc::include_interface!("billing.interface.json");          // R2: declares
}

pub mod billing_client {
    caravan_rpc::include_interface!("billing.interface.json", caller);  // R2: a caller, no row
}
```

- **R1**: the attribute on `trait IDENT`, a direct item of the file or of an inline `mod`. Other attributes, doc comments and visibility may stand between; after them the next word must be `trait` (an `unsafe trait` or an `auto trait` is warned as not on a trait).
- **R2**: `include_interface!("…")` or `include_interface!("…",)` declares the wagon its description names; `include_interface!("…", caller)` or `include_interface!("…", caller,)` is a caller. Delimiters `()`, `[]` or `{}`; a direct item of the file or of an inline `mod`.
- **R3**: in `cfg_attr(PRED, A, …)` each `A` is read as an attribute, nested `cfg_attr` to any depth; no predicate is evaluated.

**Arguments of `#[wagon(…)]`**: `description = "…"` and `name = "…"`, each at most once; the strings plain or raw. Another value is `wagons.marker-not-literal`; an argument twice, an unknown one, or `description` or `name` with no value is `wagons.marker-malformed`. The arguments `local` and `identity`, in any form, are retired and are `wagons.marker-malformed`, as in Python. `include_interface!()` or a second argument other than `caller` is `wagons.marker-malformed`; a first argument that is not a string literal is `wagons.marker-not-literal`.

### 6.3 Identity

A marker is the SDK's when its root name is bound from the SDK's public path, in the scope consulted, and bound nowhere else there.

| Language | Bound by the SDK | Any other binding of the name prevents identity |
|---|---|---|
| Python (the module scope of the file) | `from caravan_rpc import wagon` (alone, in a list, parenthesized, `as wagon`) and `from caravan_rpc import *` bind `wagon`; `import caravan_rpc` and `import caravan_rpc.x` bind `caravan_rpc`; `import caravan_rpc as Q` binds `Q` | An assignment of any form, `def`, `class`, another `import`, `from M import …` where M is not exactly `caravan_rpc` (relative imports included), a `for`, `with … as`, `except … as` or `case` target, `del`, `from M import *` from another module (a bare annotation, `N: T`, binds nothing); and, at any depth, `N :=`, `global N`, and a change to the SDK's own attribute (below) |
| Rust (the marker's module) | `::caravan_rpc::NAME` always. `caravan_rpc::NAME` when the module has no `mod caravan_rpc`, no `use` binding `caravan_rpc` and no `extern crate … as caravan_rpc`. Bare `wagon` or `include_interface` when the module has `use caravan_rpc::NAME`, `use ::caravan_rpc::NAME` (groups included) or the glob of either (the forms without `::` only under the condition before) | Another `use` binding the name in the module; for `include_interface`, a `macro_rules! include_interface` in the file |

**In Python, at any depth, an assignment to or `del` of `R.wagon` prevents identity for every SDK root name in the file.** Here R is `caravan_rpc` or a name introduced by `import caravan_rpc as R`, an import inside a function included: they all name one module, so a change through one changes what the others apply. The list does not guess whether a function runs, so one that is never called has the same effect. An ordinary local assignment in a function, such as `wagon = print`, stays in that function and prevents nothing at module scope.

When identity is not established for a recognizable spelling, the file gets one warning per root name, at the first binding that prevents it, or at the first use when nothing binds it; a file that never uses the spelling gets none, and being the target of a binding or a `del` is not a use. An import that renames the marker or the crate (`from caravan_rpc import wagon as seam`, `use caravan_rpc::wagon as seam`, `use caravan_rpc as c`) is not followed: one warning at the import.

### 6.4 Callers

The five caller forms below add no row. Their descriptions are still checked like a declaration's: a caller whose description is missing or invalid is that error, and a generated TypeScript, JavaScript, Go or Java caller built from another version or other bytes of its description is `wagons.generated-stale`.

- **Python**: a class generated by `python -m caravan_rpc.describe generate` holds, directly in its body, `__caravan_pin__ [: ANNOTATION] = (E, E, E)` (parentheses and a trailing comma optional), each `E` a string literal or a name the module binds exactly once, before the class, to a string literal, directly in the module body or in a module-level `if`, and that the class body binds nowhere (the file holding no `global` or `:=` of it either). A marked class that uses `__caravan_pin__` in any other way (`= None`, a bare annotation, `del`, inside an `if`, a name bound twice or rebound in the class, an assignment from outside the class) is `wagons.marker-not-literal`: the name is reserved for generated callers. A pin on a class with no marker is not examined.
- **Rust**: `include_interface!("…", caller)`.
- **TypeScript and JavaScript**: a generated module whose call is `$.caller(…)` instead of `$.wagon(…)` (§6.6).
- **Go**: a generated file whose call is `_caravan.MarkCaller(…)` instead of `_caravan.MarkWagon(…)` (§6.7).
- **Java**: a generated file whose annotation is `@caravan.rpc.generated.Caller({…})` instead of `@caravan.rpc.generated.Wagon({…})` (§6.9).

Only these five forms are callers. A hand-written `@wagon` class or `#[wagon]` trait, and `include_interface!("…")` without `caller`, give a row even in code that only calls the interface: to call without declaring, use the generated caller in Python, TypeScript, JavaScript, Go and Java and `caller` in Rust.

A caller cannot be provided or served. In code, the Rust and Go SDKs refuse it at compile time, and the Python SDK raises `TypeError`; settings that ask a process to serve one are refused at start-up with `no-provider` ([`startup-v2.md`](startup-v2.md) §4.3).

### 6.5 One row per class or trait

All markers on one class or trait are collected first. A marker among them with an argument fault gives its error, at that marker, and no row. Markers that state the same name and description give one row, at the first marker's line; markers that state a different name or description give `wagons.marker-conflict`, at the first marker, and no row.

### 6.6 TypeScript and JavaScript

Files `*.ts`, `*.js` and `*.mjs`, never `*.d.ts`; a `*.d.mts` is not read. Only a module that the SDK's generator wrote is listed, and only its first two statements are read: the list does not parse TypeScript or JavaScript, and what comes after those statements is not looked at.

```ts
import * as $ from "caravan-rpc/generated";
const $pin = $.wagon("ts", "billing.interface.json", "Billing", "1.4.0", "sha256:…");
```

The call's five arguments are the output form (`"ts"` in a `.ts` file, `"js"` in a `.js` or `.mjs` file), the path of the description from this file, the interface's name, and the version and the digest of the description the code was generated from. A caller of the interface (§6.4) is `$.caller(…)` in place of `$.wagon(…)`; the arguments are the same.

**First test.** The file holds the bytes `caravan-rpc/generated` between two equal quotation marks, `"` or `'`. If it does not, nothing is reported about it, whatever else it is and even if it is damaged. The first such place is **the mention**. The bytes alone decide, so a mention inside a longer string or a comment counts; one written with escapes, or with a template literal's own marks around it, is not seen.

**Grammar.** Between any two tokens there may be spaces, line terminators, `//` comments and `/* */` comments. Spaces are the ECMAScript white space (tab, vertical tab, form feed, space, no-break space, U+FEFF and the characters of Unicode category Zs); line terminators are line feed, carriage return, U+2028 and U+2029, and a block comment that holds one counts as one. A word is a whole identifier: `const` is not `constant`.

```text
head      = [byte-order mark] [#! line] { directive } import const
directive = STRING end
import    = "import" "*" "as" "$" "from" STRING(caravan-rpc/generated) end
const     = "const" "$pin" "=" "$" "." ("wagon" | "caller") "(" STRING "," STRING "," STRING "," STRING "," STRING [","] ")" last
end       = ";" | a line terminator before the next token
last      = ";" | end of file | a line terminator before a word other than "in" and "instanceof"
STRING    = single or double quoted, on one line; escapes \\ \' \" \b \f \n \r \t \v \xHH \uHHHH (a surrogate pair as two) \u{H…}
```

A `STRING` ends at its closing quotation mark; a line feed or carriage return, escaped or not, cannot be inside it. `\xHH` and the `\u` forms stand for the character with that code point, and a surrogate is accepted only as the first of two escapes that make a pair. Every other escape, a lone surrogate included, is an escape outside the list. A `STRING` whose bytes are not valid UTF-8 counts as one with an escape outside the list. A directive with such an escape is not a directive, and the head ends there (outcome 2); as the import's string it is not `caravan-rpc/generated`.

The call's arguments are read left to right, and nothing after the first fault is read. An argument starts with a quotation mark, and the string is followed by a comma, or after the fifth by `)`. A comma, `)` or the end of the file where an argument belongs, a `)` after one to four arguments, or anything but `)` after the fifth argument and its optional comma, is a call that is not five arguments. Any other token where an argument belongs (a name, a template literal, a call, a spread, a regular expression), or anything after a string but the comma or `)` (`"a" + "b"`, `"a" as const`), is an argument that is not one string, and so is a string with an escape outside the list or bytes that are not UTF-8. Which of the two codes a fault has does not matter to the order: the first fault in the text decides.

**Positions** count bytes, as everywhere. A marker stands at its `const`. A mention stands at its opening quotation mark. An unclosed string or comment stands at its opening.

**Outcomes**, decided in this order; a file gives at most one result.

| # | The file | Result |
|--:|---|---|
| 1 | A block comment, or a string where the grammar has one, is not closed. The head is read as far as the first fault of the call, or to the first token after the call's closing parenthesis; a string there is not part of the grammar (outcome 3) | `wagons.source-malformed` |
| 2 | The head does not match up to and including `$.wagon(` or `$.caller(`: the mention is in a comment, a string, a later import, a `require`, a bundle | One warning `wagons.marker-not-listed` at the mention: only a module the generator wrote is listed |
| 3 | The first fault of the call, left to right: a call that is not five arguments, or an argument that is not one string, or holds an escape outside the list or bytes that are not UTF-8; else nothing that can end the statement after `)` | `wagons.marker-malformed` for a call or a statement that is not as written above, `wagons.marker-not-literal` for an argument, at the `const` |
| 4 | The output form is neither `"ts"` nor `"js"` | `wagons.marker-malformed` |
| 5 | The form is `"ts"` in a `.js` or `.mjs` file (compiler output), or `"js"` in a `.ts` file (a renamed module) | One warning `wagons.marker-not-listed` at the `const`: scan the source or exclude the directory; or generate the module again |
| 6 | Read in full | The checks of every marker with a description, in their order: the name, the description's path, its place, its reading, `wagons.name-mismatch` (§7); then `wagons.generated-stale`, when the description's version or digest is not the one the marker states |
| 7 | Nothing wrong, `$.wagon` | One row, `typescript` for `.ts`, `javascript` for `.js` and `.mjs`, at the line of the `const` |
| 8 | Nothing wrong, `$.caller` | No row (§6.4) |

A caller's description is checked the same. A module that is stale gives neither row nor caller.

### 6.7 Go

Files `*.go`, skipping `*_test.go` and files whose base name begins with `_` or `.` before opening. Only a file that `caravan-gen-go` wrote is listed, and only its leading declarations (`package`, `import`s, and the marker `var` declaration) are read: the list does not parse Go past them, so any other Go file costs one search for the generated-code package path. Discovery is platform-independent: `//go:build` and `// +build` constraints are not evaluated, and `caravan-gen-go` writes platform-neutral `caravan.*.caravan.go` filenames so generated files are never skipped by Go filename build constraints.

```go
// Code generated by caravan-gen-go. DO NOT EDIT.
// Source: caravan-gen-go billing.interface.json

package orders

import (
	_caravan "github.com/paulxiep/caravan/rpc/go/generated"
)

var _ = _caravan.MarkWagon("go", "billing.interface.json", "Billing", "2.0.0", "sha256:…")
```

The call's five arguments are the output form (`"go"`), the path of the description from this file, the interface's name, and the version and the digest of the description the code was generated from. A caller of the interface (§6.4) uses `_caravan.MarkCaller(…)` in place of `_caravan.MarkWagon(…)`; the arguments are the same.

**First test.** The file holds the bytes `github.com/paulxiep/caravan/rpc/go/generated` between two equal double quotes (`"`) or backticks (`` ` ``). If it does not, nothing is reported about it, whatever else it is and even if it is damaged. The first such place is **the mention**, standing at its opening quote or backtick.

**Grammar.** Optional UTF-8 byte-order mark (`\xEF\xBB\xBF`) at byte 0. Horizontal white space (`' '`, `'\t'`, `'\r'`) and single-line `/* … */` comments separate tokens. Go automatic semicolon insertion applies: `\n`, `//…\n` (or `//…` at EOF), and multiline `/*…\n…*/` comments insert an implicit `;` immediately after an identifier (including `_`), a string literal (`"…"` or `` `…` ``), or `)`, and act as white space after any other token (`package`, `import`, `(`, `var`, `=`, `.`, `,`).

```text
head       = [BOM] "package" PKG_IDENT semi { importDecl semi } varDecl
importDecl = "import" ( importSpec | "(" [ importSpec { semi importSpec } [ semi ] ] ")" )
importSpec = [ "." | IDENT ] GO_STRING
varDecl    = "var" "_" "=" "_caravan" "." ("MarkWagon" | "MarkCaller") "(" ARG "," ARG "," ARG "," ARG "," ARG [","] ")" end
semi       = ";" | implicit semicolon
end        = semi | EOF
```

- `PKG_IDENT` is a valid Go identifier (Unicode letter or `_`, followed by Unicode letters, Unicode digits, or `_`), not a Go keyword, and not `_`.
- Within all `importDecl`s in the head, `"github.com/paulxiep/caravan/rpc/go/generated"` (double-quoted or raw backtick string with `\r` stripped) must appear **exactly once** and its import alias must be `_caravan`.
- Each `ARG` is a single-line Go double-quoted string literal (`"…"`) with valid Go escapes (`\a`, `\b`, `\f`, `\n`, `\r`, `\t`, `\v`, `\\`, `\"`, `\xHH`, `\OOO` with 3 octal digits and value `<= 255`, `\uHHHH`, `\UHHHHHHHH` with valid Unicode scalar value and no surrogates `0xD800..0xDFFF`) whose decoded bytes are valid UTF-8. Raw backtick strings, identifiers, concatenation (`"a" + "b"`), invalid escapes, lone surrogates, and non-UTF-8 byte escapes (`"\xff"`) are `wagons.marker-not-literal`.

**Positions** count bytes, as everywhere. A marker stands at its `var`. A mention stands at its opening quote or backtick. An unclosed string or block comment stands at its opening.

**Outcomes**, decided in this order; a file gives at most one result.

| # | The file | Result |
|--:|---|---|
| 1 | A block comment, or a string opened in the head, is not closed | `wagons.source-malformed` |
| 2 | The head does not match up to and including `_caravan.MarkWagon(` or `_caravan.MarkCaller(` (including a mention in a comment, wrong alias, duplicate import, `package _`, or a newline after `_` in `var _`) | One warning `wagons.marker-not-listed` at the mention: only the file the generator wrote is listed |
| 3 | The first fault of the call, left to right: a call that is not five arguments, or an argument that is not one double-quoted Go string literal, or holds an invalid escape or non-UTF-8 bytes; else nothing that can end the statement after `)` | `wagons.marker-malformed` for a call or statement shape fault, `wagons.marker-not-literal` for an argument fault, at `var` |
| 4 | The output form is not `"go"` | `wagons.marker-malformed` at `var` |
| 5 | Read in full | The checks of every marker with a description, in their order: the name, the description's path, its place, its reading, `wagons.name-mismatch` (§7); then `wagons.generated-stale`, when the description's version or digest is not the one the marker states |
| 6 | Nothing wrong, `_caravan.MarkWagon` | One row, `go`, at the line of `var` |
| 7 | Nothing wrong, `_caravan.MarkCaller` | No row (§6.4) |

A caller's description is checked the same. A generated Go file that is stale gives neither row nor caller.

### 6.8 What the list proves about a generated module

The list proves that a file begins as the generator writes a module, a Go file or a Java file, and that the description it names is there, is valid, has the name the marker states, and is the version and the bytes the code was generated from. It does not prove that the rest of the file is as generated. `caravan-rpc generate --check` (TypeScript and JavaScript), `caravan-gen-go --check` (Go) and `caravan-rpc-generator generate --check` (Java) prove that: they write nothing, and fail when the generated file, or the declaration file beside a JavaScript module, is missing, was generated from another description, or has been edited. None proves that the file is linked into a build or served (§1).

### 6.9 Java

Files `*.java`, matched byte for byte; nothing else of the JVM is opened (`*.scala`, `*.kt`, `*.class` and archives are not read). Only a file that `caravan-rpc-generator` wrote is listed, and only its head is read, to the closing parenthesis of the annotation that states the wagon: the list does not parse Java past it, so any other Java file costs one search for the generated package's name. A later generator that wrote Scala or Kotlin files would add its own `language` value, as TypeScript and JavaScript have theirs.

```java
// Generated by caravan-rpc. Do not edit; run: caravan-rpc-generator generate billing.interface.json
package orders;

@caravan.rpc.generated.Wagon({"java", "billing.interface.json", "Billing", "2.0.0", "sha256:…"})
public interface Billing {
```

The annotation's five strings are the output form (`"java"`), the path of the description from this file, the interface's name, and the version and the digest of the description the code was generated from. A caller of the interface (§6.4) is `@caravan.rpc.generated.Caller({…})` in place of `@caravan.rpc.generated.Wagon({…})`; the strings are the same. The form names the language of the generated file, whichever JVM language implements the interface.

**First test.** The file holds the bytes `caravan.rpc.generated.`. If it does not, nothing is reported about it, whatever else it is and even if it is damaged. The first such place is **the mention**, standing at its first byte. The bytes alone decide, so a mention inside a comment or a string counts.

**Grammar.** Optional UTF-8 byte-order mark (`\xEF\xBB\xBF`) at byte 0. Between any two tokens there may be Java white space (space, tab, form feed, line feed, carriage return), `//` comments, which end at a line feed or a carriage return, and `/* */` comments; the annotation's qualified name is written without white space or comments inside it. Java has no semicolon insertion, so a line break ends nothing.

```text
head       = [BOM] "package" QNAME ";" annotation
QNAME      = IDENT { "." IDENT }
annotation = "@" "caravan.rpc.generated." ("Wagon" | "Caller") "(" "{" ARG "," ARG "," ARG "," ARG "," ARG [","] "}" ")"
ARG        = a Java string literal on one line: "…" with the escapes \b \s \t \n \f \r \" \' \\ and octal \0 to \377
```

- No `import` stands before the annotation: the generator writes none. An `IDENT` is a Java identifier that is not a keyword (JLS 3.9: `_` and the reserved words, with `true`, `false` and `null`); the contextual words (`var`, `record`, `yield`, `sealed`) are identifiers. A name ends where an identifier ends: `Wagons` is not `Wagon`.
- A text block (`"""`), a concatenation, a constant name, a character literal, a number, an array, or any other expression where an `ARG` belongs is not a literal.
- Java translates `\u` escapes everywhere before it reads tokens, so the head is read as written only if it holds none: **the bytes `\u` anywhere in the head make it unreadable.** In a string argument, or where an argument is spelled with one, the argument is not a literal; in a comment, or anywhere else, the head does not match. The rule is on the bytes: a backslash that is itself escaped, then `u` (`"\\u0041"`), holds them too.
- An `ARG` means what Java says it means. The source bytes are UTF-8: bytes that are not make the argument not a literal. An octal escape names the character of that value (U+0000 to U+00FF), not a byte: `"\351"` and a literal `é` are the same one character, and both match a path whose bytes are `C3 A9`. It ends where Java ends it: after three digits when the first is `0` to `3`, after two otherwise, so `"\1234"` is `S` then `4` and `"\400"` is a space then `0`. An escape not in the list (`\a`, `\v`, `\x41`, `\8`, a backslash before a line break) is not one. The decoded text is compared as its UTF-8 bytes.
- A string ends at its closing quotation mark; a line feed or carriage return before it, escaped or not, leaves it unclosed. A string opened anywhere the head is read, a stray one included, is read this way (outcome 1); a closed one where the grammar has none is a shape fault (outcome 3).
- Five strings and one optional comma are the whole array: four, six, a second comma, an empty array, a missing `{`, `}` or `)` are not five arguments.

**Positions** count bytes, as everywhere, the byte-order mark included. A marker stands at its `@`. A mention stands at its first byte. An unclosed string or comment stands at its opening.

**Outcomes**, decided in this order; a file gives at most one result, and nothing after the closing parenthesis is read. The head is read left to right and the first thing that ends the reading decides: an unclosed comment or string, a `\u`, or the first fault of the annotation.

| # | The file | Result |
|--:|---|---|
| 1 | A block comment is not closed, or a string is not closed wherever it stands in the head (in the package position, after the semicolon, where the array or an argument belongs, or after a missing comma): Java refuses an unclosed string literal anywhere | `wagons.source-malformed` |
| 2 | The head does not match up to and including `caravan.rpc.generated.Wagon(` or `caravan.rpc.generated.Caller(`: a hand-written file that names the package, an `import` first, the annotation on a later declaration or in no package, another annotation first, or a `\u` in a comment or outside an argument | One warning `wagons.marker-not-listed` at the mention: only a file the generator wrote is listed |
| 3 | The first fault of the five arguments, left to right: not five arguments, or a missing `{`, `}` or `)` (shape); or an argument that is not one string literal (a text block, a concatenation, a constant, a `\u` escape, an escape outside the list, bytes that are not UTF-8) | `wagons.marker-malformed` for the shape, `wagons.marker-not-literal` for an argument, at the `@` |
| 4 | The output form is not `"java"` | `wagons.marker-malformed` at the `@` |
| 5 | Read in full | The checks of every marker with a description, in their order: the name, the description's path, its place, its reading, `wagons.name-mismatch` (§7); then `wagons.generated-stale`, when the description's version or digest is not the one the marker states |
| 6 | Nothing wrong, `Wagon` | One row, `java`, at the line of the `@` |
| 7 | Nothing wrong, `Caller` | No row (§6.4) |

A caller's description is checked the same. A generated Java file that is stale gives neither row nor caller. A Maven or sbt project passes `--exclude target` and a Gradle project `--exclude build`: nothing is skipped by default, so a copy of a generated file in build output is read like any other.

---

## 7. Names

| Marker | Name | Check, else `wagons.name-invalid` |
|---|---|---|
| With a description | The description's `name` | The marker's own name (the trait identifier, the class identifier as normalized in §6.1, the `__name__` string, `name = "…"`, or a generated module's third argument) equals it, else `wagons.name-mismatch` |
| Rust, no description | `name = "…"`, else the identifier without `r#` | `^[A-Z][A-Za-z0-9]*$` |
| Python, no description | The identifier | An ASCII identifier, as written: Python normalizes identifiers before the SDK sees them, so a non-ASCII name could differ from the registered one |
| Any | | At most 128 characters |

A description path that is empty or absolute, does not end `.interface.json`, or whose last component is exactly `.interface.json` is `wagons.description-name`. Every declaration is kept, a repeated name included, with no diagnostic: whether names must be unique is the reader's rule.

---

## 8. Not listed: what to change

Each case below is one `wagons.marker-not-listed` warning and no row.

| Case | Change |
|---|---|
| A Python marker on a class inside a `def` or `class` | Declare it at module level |
| A Python class that carries another decorator, above or below the marker | Declare the interface on its own class, and wrap it separately |
| A Python marker on a `def`, or a Rust marker before anything but a trait | Mark the class or the trait |
| A Python call that is not P2, a marker applied at run time, or a bare reference to the marker (`seam = wagon`) | Mark the class with a decorator at module level |
| A Rust marker inside a function, an `impl`, a trait body or a block | Declare it in the file or in a module |
| A Rust marker written inside a macro body | Write the marker outside the macro |
| The marker's name bound by something other than the SDK | Import it from `caravan_rpc` and bind it nowhere else |
| The marker or the crate imported under another name | Import it under its own name |
| A file that names `caravan-rpc/generated` in quotation marks but does not begin as a generated module: a comment, a string, a later import, a `require`, a bundle that kept the import (§6.6) | Scan the module the generator wrote, and exclude the directory of bundled output |
| A Go file that names `github.com/paulxiep/caravan/rpc/go/generated` in quotes or backticks but does not begin as a generated Go file (§6.7) | Scan the file the generator wrote, and exclude vendor directories with `--exclude vendor` |
| A Java file that holds the bytes `caravan.rpc.generated.` but does not begin as a generated Java file (§6.9): a comment, an import, an annotation on a member, a `\u` in the head | Scan the file the generator wrote, and exclude build output with `--exclude target` (Gradle: `--exclude build`) |
| A `"ts"` generated module in a `.js` or `.mjs` file (compiler output) | Scan the source, or exclude the directory that holds the output |
| A `"js"` generated module in a `.ts` file | Generate the module again |

---

## 9. Limits

| Limit | Result |
|---|---|
| A source file or description of more than 4,194,304 bytes | Not read: `wagons.path-unreadable`, `wagons.description-unreadable` |
| More than 256 nested brackets in a source file | `wagons.source-malformed`, whose message states the limit |
| A file that cannot be split into tokens (an unclosed string, comment or bracket, a bracket with no opening) | One `wagons.source-malformed`, nothing else from that file |
| A `.ts`, `.js`, `.mjs`, `.java` or non-excluded `.go` file that does not name its generated-code package in quotation marks (or backticks for Go; for Java, the bytes `caravan.rpc.generated.`) | Nothing: it is opened and its bytes are searched for that name, and no more is read. A file over the size limit is `wagons.path-unreadable` like any source, so a project excludes its output and dependency directories |
| A generated module that is bundled, minified or compiled | A bundle that keeps the import gives the warning of §6.6 outcome 2; one that drops it, nothing; a `"ts"` module compiled to an ES module gives the warning of outcome 5, and one compiled to CommonJS, whose import is a `require`, that of outcome 2 |
| A mention written with escapes, or between the marks of a template literal | Not seen |
| A generated module, Go file or Java file edited after it was generated, below its leading marker declaration (a Java file: below the annotation) | Not seen: `caravan-rpc generate --check`, `caravan-gen-go --check` and `caravan-rpc-generator generate --check` show it (§6.8) |
| A Python file that declares an encoding other than UTF-8 (§6.1), whether or not it holds a marker | One `wagons.source-malformed`, nothing else from that file |
| An escape that cannot be decoded in a marker's literal | That marker's `wagons.marker-not-literal`; the file's other markers are kept |
| A Rust marker written by a macro; a Python marker applied at run time | Not listed; warned |
| A marker in code one configuration does not build or run (`#[cfg(…)]`, `cfg_attr`, `if TYPE_CHECKING:`) | Listed as written: the list describes source, not one build |
| A program that does not compile | Listed as its tokens read |
| Registration through a private API | Not listed |
| A name rebound without appearing in the file (`globals()[…]`, `setattr`, `exec`, a patch from elsewhere) | Not seen |
| What a base class, a metaclass or another attribute macro does to the declaration | Not seen |
| Another crate visible as `caravan_rpc` through a glob, a `Cargo.toml` rename or another file | Not seen |
| The SDK's macro crate named directly (`caravan_rpc_macros::wagon`) | Another package's name: silent. Use `caravan_rpc::wagon` |
| A file that changes during the scan | Nothing promised |

---

## 10. Other languages

This version lists Python, Rust, TypeScript, JavaScript, Go and Java. Any later SDK publishes its own marker rule when it exists, with its generator marking the callers it writes, and adds rows to this same format under its own `language` value.
