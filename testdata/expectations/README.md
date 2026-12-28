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
      "refusals": "not yet judged"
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
- `refusals`: refusals are kept apart from the rule findings. They are not judged
  yet, so this is always `"not yet judged"`.

`internal/resolve/expectations_test.go` reads these files.
