# Caravan Interface Description — Format 0.1.0

**Format identity:** `build.caravanserai.interface`
**Format version (`schemaVersion`):** `0.1.0`
**Schema:** [`schema/interface.json`](../schema/interface.json) (JSON Schema draft 2020-12, `$id` `https://caravanserai.build/schema/interface.json`)
**Status:** Authoritative for interface description files, for the readers and writers of every SDK, and for callers and providers with no SDK.

An interface description is one committed JSON file stating a wagon interface's methods, types, defaults, declared errors and version. It is written in one exact byte form, so the SHA-256 of its bytes identifies it. This document, with [`wire-v2.md`](wire-v2.md), is enough to write a valid description by hand and to write a conforming reader.

---

## 1. What a description is

| Term | Meaning |
|---|---|
| **Description** | A file, named `<anything>.interface.json`, that states one interface: its name, its version, its methods with their parameters, results and errors, the named types they use, and the errors they may declare |
| **Identity** | `<name>@<version>`, for example `Comments@1.4.0`. A caller built from the description sends it as `X-Caravan-Rpc-Interface` (`wire-v2.md` §2); a provider built from it names it when it refuses a caller (§8) |
| **Digest** | `sha256:` followed by the 64 lowercase hexadecimal digits of the SHA-256 of the file's bytes, for example `sha256:55a4d306…`. Because only one byte form is valid (§10), two files with one digest state the same interface, and two valid files that state the same interface have one digest |
| **Reader** | Code that takes a file's bytes and returns either the description (name, version, identity, digest and content) or one diagnostic (§12, §13). A reader does no file discovery and opens no sockets |
| **Formatter** | Code that rewrites a file whose only faults are in its byte form into the accepted bytes. Formatting an accepted file returns it unchanged |

A wagon with no description is unchanged by this document: it is served and called with the bare interface name, as `wire-v2.md` describes.

---

## 2. A worked description

`Comments` is a threaded comment store. It shows every case of the type model: a defaulted parameter (`get_thread.depth`), a defaulted parameter of a named type (`post_comment.status`), a required nullable parameter (`post_comment.parent_id`), a named struct whose fields take all three presence states (`Comment`: `id` is required and never null, `parent_id` is required and may be null, `edited_by` may be left out), a named enum (`Status`), a nullable reference (the result of `get_thread`), a type that contains itself through a list (`Comment.replies`), a method that returns nothing (`delete_comment`), a declared error with details (`RateLimited`) and one without (`NotFound`). Its parameters keep their declared order: `get_thread` takes `id` before `depth`.

This block is byte for byte the file `conformance/wire/testdata/canonical/accept/comments.interface.json`, whose digest is `sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440`.

```json
{
  "$defs": {
    "Comment": {
      "additionalProperties": false,
      "properties": {
        "body": {
          "type": "string"
        },
        "edited_by": {
          "type": [
            "string",
            "null"
          ]
        },
        "id": {
          "type": "string"
        },
        "parent_id": {
          "type": [
            "string",
            "null"
          ]
        },
        "replies": {
          "items": {
            "$ref": "#/$defs/Comment"
          },
          "type": "array"
        },
        "status": {
          "$ref": "#/$defs/Status"
        }
      },
      "required": [
        "body",
        "id",
        "parent_id",
        "replies",
        "status"
      ],
      "type": "object"
    },
    "RetryAfter": {
      "additionalProperties": false,
      "properties": {
        "wait_ms": {
          "type": "integer"
        }
      },
      "required": [
        "wait_ms"
      ],
      "type": "object"
    },
    "Status": {
      "enum": [
        "hidden",
        "visible"
      ],
      "type": "string"
    }
  },
  "errors": {
    "NotFound": {},
    "RateLimited": {
      "details": {
        "$ref": "#/$defs/RetryAfter"
      }
    }
  },
  "format": "build.caravanserai.interface",
  "methods": [
    {
      "errors": [
        "NotFound"
      ],
      "name": "delete_comment",
      "params": [
        {
          "name": "id",
          "schema": {
            "type": "string"
          }
        }
      ]
    },
    {
      "name": "get_thread",
      "params": [
        {
          "name": "id",
          "schema": {
            "type": "string"
          }
        },
        {
          "default": 3,
          "name": "depth",
          "schema": {
            "type": "integer"
          }
        }
      ],
      "result": {
        "anyOf": [
          {
            "$ref": "#/$defs/Comment"
          },
          {
            "type": "null"
          }
        ]
      }
    },
    {
      "errors": [
        "NotFound",
        "RateLimited"
      ],
      "name": "post_comment",
      "params": [
        {
          "name": "body",
          "schema": {
            "type": "string"
          }
        },
        {
          "name": "parent_id",
          "schema": {
            "type": [
              "string",
              "null"
            ]
          }
        },
        {
          "default": "visible",
          "name": "status",
          "schema": {
            "$ref": "#/$defs/Status"
          }
        }
      ],
      "result": {
        "$ref": "#/$defs/Comment"
      }
    }
  ],
  "name": "Comments",
  "schemaVersion": "0.1.0",
  "version": "1.4.0"
}
```

On the wire: `post_comment` is called as `POST {base}/_caravan/rpc/Comments/post_comment` with `X-Caravan-Rpc-Interface: Comments@1.4.0` and, for example, `{"args": {"body": "hi", "parent_id": null}}`. `status` is left out and the provider applies `"visible"`; `parent_id` must be present, as a string or `null`. `delete_comment` answers `{"ok": true, "result": null}`. A `RateLimited` answer is `{"ok": false, "error": {"code": "RateLimited", "message": "…", "details": {"wait_ms": 250}}}`.

---

## 3. Fields

The top-level object has these members and no others.

| Member | Required | Value |
|---|---|---|
| `format` | Yes | Exactly `"build.caravanserai.interface"` |
| `schemaVersion` | Yes | Exactly `"0.1.0"`, the version of this format |
| `name` | Yes | The interface name, `^[A-Z][A-Za-z0-9]*$` |
| `version` | Yes | The interface's own version, `M.n.p` (§8) |
| `methods` | Yes | A list of methods, sorted by name (§10); may be empty |
| `errors` | No | An object from error name (`^[A-Z][A-Za-z0-9]*$`) to a declared error, `{}` or `{"details": <type>}`. Left out when empty |
| `$defs` | No | An object from type name (`^[A-Z][A-Za-z0-9]*$`) to a named type: a struct or an enum (§4). Left out when empty |

A **method** has these members and no others:

| Member | Required | Value |
|---|---|---|
| `name` | Yes | `^[a-z][a-z0-9_]*$`, unique among the interface's methods |
| `params` | Yes | A list of parameters, in the order the method declares them; `[]` when it takes none |
| `result` | No | A type. **Left out** for a method that returns nothing, whose wire result is `null`. `{"type": "null"}` is not accepted here |
| `errors` | No | A list of names from the top-level `errors`, sorted; left out when the method declares none |

A **parameter** has `name` (`^[a-z][a-z0-9_]*$`, unique among the method's parameters), `schema` (a type) and, when it is optional, `default` (§4, "Optional and nullable"). Parameters keep the order the method declares, and a parameter with a `default` may come before one without: on the wire arguments are named, so a caller leaves the defaulted one out and passes the later one (for example, a method declared `find(limit=20, *, query)` is called with only `query`).

A **declared error** is `{}` or `{"details": <type>}`, where the details type is not nullable: on the wire `details: null` means the same as no details (§6), so a nullable details type could not be told apart from its absence.

An error name and a named type name are one scope: no name is both an `errors` entry and a `$defs` entry, since generated code usually puts both in one namespace.

**Nothing unused.** Every `$defs` entry is reachable from some method's parameters or result, or from a declared error's details, directly or through other named types. Every `errors` entry is listed by some method. A file with an unused entry is invalid.

---

## 4. The type model

A description states what the wire carries (`wire-v2.md` §3), no more. A **type** (the value of `schema`, `result`, `details`, `items`, a map's `additionalProperties`, or a struct field) is exactly one of the shapes below; the keywords shown are the only ones allowed, and each object holds no other member.

| Wire type | Type |
|---|---|
| boolean | `{"type": "boolean"}` |
| integer | `{"type": "integer"}`; a value lies within ±(2^53−1) |
| number | `{"type": "number"}`; finite |
| string | `{"type": "string"}` |
| bytes | `{"contentEncoding": "base64", "type": "string"}`; on the wire, padded standard base64 |
| list | `{"items": <type>, "type": "array"}` |
| map with string keys | `{"additionalProperties": <type>, "type": "object"}`, with no `properties` |
| named struct or enum | `{"$ref": "#/$defs/<Name>"}` |
| nullable boolean, integer, number, string, bytes, list or map | The same shape with `"type": [<type>, "null"]`, type first: `["string", "null"]`, `["array", "null"]`, `["object", "null"]` |
| nullable named type | Exactly `{"anyOf": [{"$ref": "#/$defs/<Name>"}, {"type": "null"}]}`, the reference first. `anyOf` appears in this shape and nowhere else |

`{"type": "null"}` on its own is not a type anywhere: a parameter or field that is always `null` carries nothing, and a method that returns nothing has no `result` key.

**Named types** are the entries of `$defs`, and structs and enums appear nowhere else: a parameter, result, field or details type refers to them by `$ref`.

| Named type | Form |
|---|---|
| Struct | `{"additionalProperties": false, "properties": {<field>: <type>, …}, "required": [<field>, …], "type": "object"}`. Closed, and says so: `additionalProperties: false` is always written. Field names match `^[a-z][a-z0-9_]*$`. `required` lists only fields in `properties`, is sorted, and is left out when empty |
| Enum | `{"enum": [<value>, …], "type": "string"}`. The values are the wire values, which are strings; at least one, sorted, no two equal |

**Struct fields.** Each field is in one of three states, which the file states:

| State | In the file | On the wire |
|---|---|---|
| Required, never null | In `required`; a type that is not nullable | Present, with a value |
| Required, may be null | In `required`; a nullable type | Present, as a value or `null` |
| Omittable | Not in `required`; its type **must** be nullable | Present as a value, present as `null`, or absent; absent means `null` |

A field has no other default. A field left out of `required` whose type is not nullable is invalid.

**Optional and nullable parameters** are separate facts, as in `wire-v2.md` §3. A parameter with a `default` is optional: a caller may leave it out of `args`, and the provider applies the default; a caller generated from a description never needs the default's value. A parameter whose type is nullable may carry `null`; without a `default` it must be present. A parameter may be both (`"default": null` with a nullable type). A `default` is any JSON value valid for the parameter's type, a non-empty list or a map included; an integer default lies within ±(2^53−1); a bytes default is padded standard base64 as on the wire, its unused trailing bits zero (`QQ==` is valid, `QR==` is `default-invalid`).

**References** are resolved by name and never expanded: a reader checks that `#/$defs/<Name>` names an entry and visits each named type once. A named type may refer to itself, directly or through other named types, but every such cycle must pass through a list, a map or a nullable reference. A struct with a required, non-null field of its own type (directly, or through other required, non-null struct fields) has no finite value and is invalid. `Comment.replies` in §2 is the allowed case.

**Not types of the format.** Unions other than "or null", tuples, sets, untyped values, and dates, times and UUIDs. A date or a UUID travels as a string and is described as `{"type": "string"}`; an author who needs the domain type converts at the boundary. An SDK's exporter refuses the others, naming the method and parameter or the named type and field. Wagons with no description keep whatever their SDK accepts.

---

## 5. Field presence on the wire

For an **omittable** field, absence and explicit `null` are equivalent on the wire, in arguments and in results: a writer may send a field that holds nothing as `null` or leave the key out, and every reader accepts both. The wire is not hashed, so it needs no single spelling.

A **required** field that may be null must be present, as `null` or a value. A provider receiving an argument without it answers `400 bad-argument`; a caller receiving a result without it reports a decoding failure.

What "absent means null" gives application code is each language's native mapping, and no more is promised. For example, a record type whose field defaults to the language's null supplies it, while a dictionary type may keep the key absent.

Parameters follow `wire-v2.md` §3: a parameter left out of `args` takes its default; one with no default must be present.

---

## 6. Declared errors, as a caller sees them

A method lists the errors it may answer with; each is declared once in the top-level `errors`, with or without a `details` type. A logical error arrives as `wire-v2.md` §3 describes (`200`, `ok: false`, `code`, `message`, optional `details`). On the wire, `details` absent and `details: null` are the same thing.

A caller built from a description treats what arrives as follows:

| What arrives | The caller receives |
|---|---|
| A code the description declares **without** a details type, with `details` absent | The **typed** error |
| A code the description declares **with** a details type, with details that decode as that type | The **typed** error with its details |
| A code declared **with** a details type, with `details` absent or not decoding | The **generic** remote error |
| A code declared **without** a details type, with `details` present | The **generic** remote error, carrying the raw details, so nothing the provider sent is dropped |
| A code the description declares, but which the answering method does not list | The **generic** remote error |
| A code the description does not declare at all | The **generic** remote error |

The generic remote error carries the code, the message and the raw details; it is never a decoding failure. The wire `message` is preserved in the typed and the generic case alike. A provider adding an error in a minor version (§9) therefore reaches an older caller as the generic remote error.

---

## 7. Names

| Name | Pattern |
|---|---|
| Interface, declared error, named type | `^[A-Z][A-Za-z0-9]*$` |
| Method, parameter, struct field | `^[a-z][a-z0-9_]*$` |

Names are carried on the wire as written (`wire-v2.md` §1).

**camelCase collisions.** Two methods of one interface, two parameters of one method, or two fields of one struct are invalid if their camelCase forms are equal. The camelCase form of a name is found by splitting it at every `_`, dropping empty parts, keeping the first part as it is, upper-casing the first character of each following part, and joining the parts. So `user_id` and `user__id` both become `userId` and collide; `item_2` and `item2` collide; `name_` and `name` collide; `user_id` and `userid` do not.

Language keywords are not reserved: each generator documents how it escapes a name that is a keyword in its language.

---

## 8. Versions and the provider's identity

`version` is `M.n.p`: three components of ASCII digits `0`–`9`, separated by `.`, with nothing before or after. Zero is permitted; a component of more than one digit does not start with `0`; each component is at most `9007199254740991` (2^53−1). So `0.0.0` and `1.2.9007199254740991` are valid; `01.2.0`, `1.2`, `1.2.0-rc1`, `+1.2.0`, `1_0.2.0`, `1.2.9007199254740992`, a component in non-ASCII digits and anything containing spaces are not. The same grammar applies to the version in an `X-Caravan-Rpc-Interface` header.

**Identity.** A described provider's identity is `<name>@<version>` from its description. A caller built from a description sends its own identity in `X-Caravan-Rpc-Interface`. The provider serves it when the names are equal, the majors are equal and the caller's minor is not above the provider's; the patch is ignored. Step 5 of `wire-v2.md` §4 states where this check sits; it does not read the request body. Every Step 5 refusal by a described provider contains the provider's identity, for example `Comments@1.4.0`, exactly once, as a token in the `interface-mismatch` message, and does not repeat the caller's full header value.

**Three version numbers that are never compared with each other:**

| Number | Where | Changes when |
|---|---|---|
| `schemaVersion` | This format | The format itself changes |
| `version` | One interface | That interface changes (§9) |
| Wire major | `X-Caravan-Rpc-Version: 2` | The wire protocol changes |

---

## 9. What may change in a minor version

| Change | Allowed in |
|---|---|
| Add a method; add an optional parameter at the end of a method; add a declared error to a method. Each may bring the named types it newly uses (a named type is never added on its own: see "Nothing unused", §3) | A minor version |
| Change an existing named type, method, parameter, result or declared error in any other way. Structs are closed, so a field added to a result breaks every older caller | A new major version only |
| Anything in the two rows above | Never in a patch version |

Adding an optional field to a result is not a minor change: callers already deployed keep their closed decoders and refuse the unknown field.

---

## 10. The exact bytes

A description has one byte form. A file that is otherwise valid but not in that form is rejected, naming the first place it departs from the form (§12).

| Aspect | Rule |
|---|---|
| Encoding | UTF-8, with no byte-order mark |
| Layout | Two-space indentation per level; one member or element per line; a member is written `"key": value` with one space after the colon; an empty object is `{}` and an empty list `[]`, each on one line; no other whitespace |
| Line endings | LF only, and exactly one LF after the final `}`. After the final `}`, the first byte that departs decides: a CR, before or after the final LF, is a `line-ending` fault at the CR; other whitespace before the final LF is a `layout` fault, with expected text an LF; other whitespace after the final LF is a `final-newline` fault; a byte that is not whitespace, anywhere after the `}`, is content after the value, a `json-syntax` fault of step 1, which comes first |
| Keys | Every object's keys sorted by UTF-16 code units (RFC 8785 §3.2.3); no duplicate keys |
| Strings | Escaped as RFC 8785 §3.2.2.2 escapes them, which is ECMAScript's `JSON.stringify`: `"` as `\"`, `\` as `\\`; U+0008, U+0009, U+000A, U+000C and U+000D as `\b`, `\t`, `\n`, `\f`, `\r`; every other character below U+0020 as `\u00` and two lowercase hexadecimal digits; every other character, non-ASCII included, written as itself. A string containing half of a surrogate pair is invalid |
| Numbers | Spelled as RFC 8785 §3.2.2.3 spells them, which is ECMAScript's Number-to-String applied to the IEEE-754 double the token denotes: `1` (not `1.0` or `1e0`), `0` (not `-0`), `0.1` (not `1e-1`), `9007199254740991` (not `9.007199254740991e+15`), `1e+21` (not `1e21` or `1000000000000000000000`) |
| Sorted lists | `methods` sorted by `name`; a method's `errors`, a struct's `required` and an enum's values sorted. No two equal entries |
| One comparison | Object keys and every sorted list of strings use one comparison: by UTF-16 code units, with no Unicode normalization. U+10000 is the UTF-16 pair `D800 DC00`, so it sorts before U+E000 (by code point it would sort after). `é` written as one code point (U+00E9) and as `e` followed by U+0301 are two different strings; the second sorts first |
| Lists that keep their order | `params`, in the order the method declares them. The two pairs: a nullable type is written type first, `"null"` second; the nullable reference is written `$ref` first, `{"type": "null"}` second |
| One spelling per meaning | No `result` for a method that returns nothing; an empty top-level `errors` or `$defs`, an empty method `errors` and an empty `required` are left out; `params` is always written |

RFC 8785's rules for key order, strings and numbers are adopted by name; its whitespace-free output is not. A writer emits each object's members itself, in sorted order, with the layout above; it spells each string and number as ECMAScript does (in JavaScript, `JSON.stringify` of that single string or number), sorts the lists and leaves the empty members out, and ends the file with one LF. **Do not rely on a language's object or map iteration order**, even after inserting the keys sorted: JavaScript, for example, iterates integer-like keys first and in numeric order, so an object holding the keys `"2"` and `"10"` is written `"2"` first by `JSON.stringify(value, null, 2)`, while the format puts `"10"` first (the code unit `1` sorts before `2`). Keys of a map-typed `default` are arbitrary strings, so this case does occur; the shared vectors include it.

---

## 11. Digest and file name

The digest is computed over the file's bytes as they are, with nothing removed or normalized: `sha256:` followed by 64 lowercase hexadecimal digits. Since only one form is valid, it is also the digest of the description. `sha256sum` gives it for any file:

```text
sha256sum comments.interface.json
```

A description file's name ends in `.interface.json`. The rest of the name is free; the interface's name and version come from the file's content, never from its name.

---

## 12. Reading a description

A reader checks, in this order, and reports the first fault it finds as one diagnostic (§13):

1. **The bytes as a JSON text**, before any parse that could erase a difference: the file is UTF-8 (`utf8`); it has no byte-order mark (`bom`); it is one JSON value (`json-syntax`) with no duplicate key in any object (`duplicate-key`) and no lone surrogate in any string (`lone-surrogate`); no sorted list holds two equal entries (`duplicate-entry`). Arrays and objects nest at most 256 deep, the top-level object being depth 1: an array or object that would open at depth 257 is a `json-syntax` fault at its opening `[` or `{`. Within this step, `utf8` is checked over the whole file first, then `bom`, then the whole file is parsed (`json-syntax`), so a syntax fault anywhere comes before a duplicate key earlier in the file. `duplicate-key`, `lone-surrogate` and `duplicate-entry` are then reported in file order: the one whose position comes first wins, and a lone surrogate in a key comes before that key's duplicate.
2. **The byte form** (§10): the file is compared with the accepted bytes of the same JSON value; the first departure, in file order, is reported.
3. **The structure**: what `schema/interface.json` states, with the version grammar in full (§8).
4. **The meaning**: references, cycles, unused entries, names and defaults.

A file that passes all four is accepted; its digest is the SHA-256 of its bytes.

**What is binding.** The order of the steps is binding: a fault of an earlier step is always reported before a fault of a later step. For steps 1 and 2, the rule, line, column and expected text are binding, and the shared vectors (§13) assert all four. For steps 3 and 4, only the rule name is binding. The position should point at the first byte of the offending value, and the expected text is advisory. When a file has several faults in step 3 or step 4, which one a reader reports is its own choice.

**Position.** A diagnostic gives the line and column of the place it names. Lines are counted from 1 and end at each LF; a CR is an ordinary byte of its line. **Columns are counted in bytes** of UTF-8 from 1, so on a line with non-ASCII text before the position, a column is larger than an editor's character count. The end of the file is a position too: the line and column just after the last byte.

**Expected text.** A diagnostic gives the text expected at that place, and its message says how to produce the accepted form. For the byte-form rules, the expected text is what the accepted form has there (the rule table, §13, says which piece). For the rules that have no accepted form, it is the fixed text in the table. A file whose only faults are byte-form faults is turned into the accepted bytes by a formatter, which the conformance kit provides as a command.

**Which places are sorted lists, and which members are left out when empty**, is decided by position in the file, so a reader knows it before checking structure: the top-level `methods` and a method's `errors`; `required` and `enum` in a `$defs` entry; the top-level `errors` and `$defs`, a method's `errors`, and `required` in a `$defs` entry, when empty. Wherever a type appears (the value of `schema`, `result`, `details`, `items`, a map's `additionalProperties`, a struct field), a `type` list or an `anyOf` list whose first entry is the `null` one departs from the pair order. Lists inside a `default` value are data and are never checked for pair order.

**What the schema cannot express.** `schema/interface.json` checks structure only; JSON Schema sees parsed values. A conforming reader also enforces, itself:

| Rule | Diagnostic |
|---|---|
| Everything in step 1 and step 2: encoding, byte-order mark, layout, line endings, final LF, duplicate keys, key order, sorted lists, string escapes, number spelling | The step's rule |
| Each component of `version` at most 9007199254740991 (the schema bounds only its length to 16 digits) | `version-grammar` |
| A `$ref` names an existing `$defs` entry; a method's `errors` name declared errors | `dangling-reference`, `dangling-error` |
| `required` lists only fields in `properties` | `unknown-required` |
| An omittable field is nullable | `omittable-not-nullable` |
| Every `$defs` and `errors` entry is used | `unused-type`, `unused-error` |
| The cycle rule | `required-cycle` |
| Method and parameter names unique in their scope; no name both an error and a named type | `duplicate-name` |
| camelCase collisions | `camel-collision` |
| A `default` valid for its parameter's type, integers within ±(2^53−1) | `default-invalid` |

The schema does refuse, by itself, an empty `errors`, `$defs`, method `errors` or `required`, a `result` of `{"type": "null"}`, the two pairs in the wrong order and two equal entries in `required`, `enum` or a method's `errors`; a reader reports those under the step-1 and step-2 rules named in §13, which come first.

---

## 13. Diagnostics

Every way a file can be refused has one rule name. A diagnostic carries the rule name, the line, the column, the expected text and a message. Rule names are stable: a later version of this format may add rules but does not rename one.

### Bytes as a JSON text (step 1)

| Rule | Meaning | Position | Expected text | Formatter |
|---|---|---|---|---|
| `utf8` | The file is not valid UTF-8 | The first byte that is not | `UTF-8` | No |
| `bom` | The file starts with a byte-order mark | Line 1, column 1 | `{` | Removes it |
| `json-syntax` | The file is not exactly one JSON value (a trailing comma, a comment, a raw control character in a string, content after the value, a number outside the range of an IEEE-754 double such as `1e400`, an array or object nested deeper than 256, the top-level object being depth 1) | The first byte of the token where parsing fails (for a trailing comma, the `}` or `]` after it; for a number out of range, the number; for a raw control character in a string, that character, not the string's opening quote; for nesting too deep, the opening `[` or `{` of the array or object at depth 257) | `JSON` | No |
| `duplicate-key` | An object has two members with one key | The second key's opening quote | `no second "<key>"` | No |
| `lone-surrogate` | A string holds half of a surrogate pair | The string's opening quote | `no lone surrogate` | No |
| `duplicate-entry` | A sorted list (`methods` excepted: see `duplicate-name`) holds two equal entries | The second entry's opening quote | `no second "<entry>"` | No |

### Byte form (step 2)

| Rule | Meaning | Position | Expected text | Formatter |
|---|---|---|---|---|
| `line-ending` | A line ends in CR LF, or a CR appears | The CR | An LF (`"\n"` in JSON) | Yes |
| `final-newline` | The file does not end in exactly one LF after the final `}` | Missing: the end of the file. Extra: the first byte after the first final LF | Missing: an LF. Extra: the empty text (the file ends there) | Yes |
| `indentation` | A line's leading whitespace is not two spaces per level (tabs, another width) | Column 1 of the first such line | The accepted indentation (spaces) | Yes |
| `layout` | Any other whitespace or line structure departs from §10 (two members on one line, no space after a colon, a space before a comma, an empty object split over lines, trailing spaces). Any byte before the opening `{` of the file other than a byte-order mark (which is `bom`), such as a leading blank line or spaces, is a `layout` fault at line 1, column 1 with expected text `{`, reported before any later byte-form fault | The first byte that departs | The rest of the accepted whitespace at that place, followed by the next token as the accepted form writes it. For example, a space where a new line belongs gives an LF, the indentation and the next key; a space before a colon gives `:` | Yes |
| `string-escape` | A key or string is not escaped as §10 states (a `\u` escape where a short one or the character itself belongs, an uppercase hexadecimal digit, an unescaped character that must be escaped) | The string's opening quote | The string as §10 writes it, quotes included | Yes |
| `number-spelling` | A number is not spelled as §10 states | The number's first byte | The number as §10 spells it | Yes |
| `key-order` | An object's keys are not sorted by UTF-16 code units | The first key out of place | The key that belongs there, as a JSON string | Yes |
| `list-order` | A sorted list is not sorted | The first entry out of place (for `methods`, the method's `{`) | The entry that belongs there, as a JSON string (for `methods`, that method's name) | Yes |
| `pair-order` | A nullable type has `"null"` first, or a nullable reference has `{"type": "null"}` first | The pair's first entry | The type that belongs first, as a JSON string (for a nullable reference, the `$ref` value) | Yes |
| `empty-member` | An empty top-level `errors` or `$defs`, an empty method `errors` or an empty `required` is written | The member's key | `no "<key>"` | Yes |
| `void-result` | A method's `result` is `{"type": "null"}` | The `result` key | `no "result"` | Yes: leaves the key out |

### Structure (step 3)

| Rule | Meaning |
|---|---|
| `member-type` | A value has the wrong JSON type (the file is not an object, `methods` is not a list, a name is not a string, a `$ref` is not a string, an enum's `enum` is not a list) |
| `missing-member` | A required member is absent (`format`, `schemaVersion`, `name`, `version`, `methods`; a method's `name` or `params`; a parameter's `name` or `schema`; a struct's `additionalProperties`, `properties` or `type`; an enum's `enum` or `type`, once the entry identifies which it is: `{"type": "string"}` is an enum missing `enum`) |
| `unknown-member` | An object holds a member this format does not define for it |
| `format-value` | `format` is not `build.caravanserai.interface`, or `schemaVersion` is not `0.1.0` |
| `name-pattern` | A name does not match its pattern (§7), or a `$ref` is not `#/$defs/<Name>` |
| `version-grammar` | `version` is not `M.n.p` as §8 states, a component above 9007199254740991 included |
| `type-shape` | A type is not one of the shapes of §4 (a value that is not an object where a type is expected, a keyword outside them, `{"type": "null"}` as a type, `anyOf` in another shape, an encoding other than `base64`, a list with no `items`, a map whose `additionalProperties` is `true`) |
| `inline-named-type` | A struct or an enum is written in place of a type instead of in `$defs` and referred to (where a type is expected, an object with `properties`, with `enum`, or with `additionalProperties: false` is a struct or an enum written in place; the marker is sufficient even when `type` is absent or inconsistent) |
| `named-type-shape` | A `$defs` entry is not a closed struct or a string enum (an entry that is not an object, an entry that identifies neither a struct nor an enum such as `{}` or one holding only a `$ref`, `additionalProperties` other than `false`, an enum with no values or with a value that is not a string) |
| `nullable-details` | A declared error's `details` type is nullable (a `type` list holding `"null"`, or the nullable-reference shape). The schema expresses this rule. The position should be the opening `{` of the `details` value; a suggested expected text is `a details type that is not nullable` |

### Meaning (step 4)

| Rule | Meaning |
|---|---|
| `dangling-reference` | A `$ref` names no `$defs` entry |
| `dangling-error` | A method lists an error that `errors` does not declare |
| `unused-type` | A `$defs` entry is not reachable from any method or declared error's details |
| `unused-error` | An `errors` entry is listed by no method |
| `duplicate-name` | Two methods of the interface, or two parameters of one method, have one name, or one name is both an `errors` entry and a `$defs` entry |
| `camel-collision` | Two methods, two parameters of one method, or two fields of one struct have one camelCase form (§7) |
| `unknown-required` | A struct's `required` lists a field its `properties` does not have |
| `omittable-not-nullable` | A struct field left out of `required` has a type that is not nullable |
| `required-cycle` | A cycle of references passes through no list, map or nullable reference |
| `default-invalid` | A parameter's `default` is not a valid value of its type (`null` for a type that is not nullable, a wrong JSON type, an integer outside ±(2^53−1), a value outside an enum, a struct value that breaks the struct) |

### Shared vectors

`conformance/wire/testdata/canonical/` holds byte vectors for steps 1 and 2: `accept/` holds valid descriptions, `reject/` holds files each wrong in exactly one way, and `expect.json` states, for each file, the verdict, the digest of an accepted file (computed with `sha256sum`), and for a rejected file the rule, line, column, expected text and the accepted file the formatter must produce (`null` where the rule has no formatter). Every reader and writer is tested against them. The fixtures for structure and meaning faults, where only the rule name is binding, state the rule each rejected file is refused with: `testdata/interface/schema/reject-rules.json` for the files in `testdata/interface/schema/reject/`, and `testdata/interface/semantic/expect.json` for `testdata/interface/semantic/`.
