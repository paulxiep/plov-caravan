# Expectations

What Caravan must say about each fixture of `testdata/definition/`, written down
on its own, apart from the code that judges. A file here has the same path and
name as its fixture. Every file of `schema/accept/` and of `valid/` has one; a
file of `schema/reject/` has none.

A file holds `contexts`, a list of the settings the fixture is judged in. Every
member shown is required, and no other member is allowed.

```json
{
  "contexts": [
    {
      "compose": "corpus-three-services.yaml",
      "source": "no-manifest",
      "reads": ["."],
      "rules": [
        {"code": "area.name", "pointer": "/entries/api", "severity": "error", "target": null}
      ],
      "rules_without_source": null,
      "refusals": [
        {"code": "target.name", "pointer": "/entries/api", "severity": "error", "target": "local"}
      ],
      "refusals_without_source": null
    }
  ]
}
```

- `compose`: a file below `testdata/compose/`, or `null` for none.
- `source`: a folder below `testdata/source/`, or `null` for none.
- `reads`: the paths that may be read in the source tree.
- `rules`: the findings of the rules, all of them and in order. `target` is the
  name of the target a finding is about, or `null` for the definition.
- `rules_without_source`: the findings when no source tree is supplied, or `null`
  when they are the same as `rules`.
- `refusals`: what a target does not support yet, all of it and in order.
- `refusals_without_source`: the refusals when no source tree is supplied, or
  `null` when they are the same as `refusals`.

The two kinds of finding are told apart by their codes. The code of a refusal
starts with `target.`, and the code of a rule finding does not. Each list holds
its own kind only, in the order in which the findings are reported, and each is
compared exactly.

The folder of a fixture limits what its file may hold:

| Folder | Errors of the rules | Refusals |
|---|---|---|
| `schema/accept/` | none, and no warning | none |
| `valid/accept/warned/` | none, and at least one warning | none |
| `valid/accept/rules/` | at least one | none |
| `valid/accept/refused/` | none | at least one |
| `valid/accept/mixed/` | at least one | at least one, in the same run |

`internal/resolve/expectations_test.go` reads these files, and so does
`tools/schema-check/command.ts`, which shares no code with it and compares them
with what the built command prints.

## What version 0.1 means

`testdata/definition-0.1.sha256` holds the SHA-256 of every file that says what
version 0.1 of the definition means, in the format of `sha256sum`, in the order
of the paths. They are `schema/definition.json`, `schema/settings.json`, every
fixture of `testdata/definition/`, every expectation here, and each compose file
and source tree that an expectation names.

`pin_test.go` in the root folder compares the list with the files, in both
directions. When it fails, what version 0.1 means has changed. A later version
is added beside this one, with a list of its own. Edit this list only when the
change is meant. The test prints each line that would be right.
