# Files without a version

Each `.yaml` file here is written in the format of a definition that states no
version. The `.expect` file of the same name lists what the check of such a file
finds in it.

The list has one finding per line: the code, a tab, and the JSON Pointer of the
finding. The pointer of the root is empty. The lines are sorted by pointer and
then by code. A line that starts with `#` is a comment. A list with comments
only means that the check finds nothing.

The missing version is not listed: every file here lacks it.

A comment of the form `# remains <code> <pointer>` records an error that the
rules of the format still find once the advice has been followed and the version
is stated; a test expects exactly those.

A finding points at the key it is about. A finding about a member that is not
there points at the object that lacks it. A key that may not be shown, such as one
that no format has below a secret, is left out, and the pointer ends before it.

| Directory | What its files hold |
|---|---|
| `keys/` | Keys that are renamed, moved, dropped or unknown |
| `values/` | Values that are renamed or not carried |
| `dbname/` | Every way a database's name can be written or left out |
| `secrets/` | A secret's keys and its default name |
| `seams/` | A seam's path and its other keys |
| `entries/` | Which entries a target lists |
| `triggers/` | Triggers |
| `backend/` | A target's state backend |
| `overrides/` | A resource's engine in a target's override |
| `settings/` | Two resources of one type |
| `beside/` | A local bucket beside something managed |
| `kept/` | Keys that need no change |
