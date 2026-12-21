"""The ids of the calls a typed caller of one version is given, from the shared vector files alone.

usage: expected_ids.py <wire-v2.json> <versions.json> <caller-version> typed|untyped

The call set of a caller version is the call vectors of the bare suite it refers to, then its own, in the order
the files give them; a call that needs a caller built from its description (`typed_caller`) is in the set only for
`typed`. The ids are printed one per line. This reads the two files with no code of the runner's or the driver's,
so that "the driver ran every call" is not decided by the code under test.
"""

import json
import sys


def main(argv: list[str]) -> int:
    wire_path, versions_path, version, mode = argv[1:5]
    if mode not in ("typed", "untyped"):
        print("the mode is typed or untyped", file=sys.stderr)
        return 2
    with open(wire_path, encoding="utf-8") as f:
        wire = json.load(f)
    with open(versions_path, encoding="utf-8") as f:
        versions = json.load(f)
    bare = {v["id"] for v in wire["vectors"] if v["kind"] == "call"}
    (caller,) = [c for c in versions["callers"] if c["caller"] == version]
    ids = []
    for ref in caller["refs"]:
        if ref not in bare:
            print(f"{version}: {ref} is not a call vector of the bare suite", file=sys.stderr)
            return 1
        ids.append(ref)
    for vector in caller["vectors"]:
        if vector.get("typed_caller") and mode == "untyped":
            continue
        ids.append(vector["id"])
    if len(set(ids)) != len(ids):
        print(f"{version}: a call id appears twice", file=sys.stderr)
        return 1
    print("\n".join(ids))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
