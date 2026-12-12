"""Run the Python SDK's ``describe export``, ``format --write`` or ``generate``, pausing where asked.

::

    python describe_paused.py export <path> <version|-> <point>
    python describe_paused.py format <path> <point>
    python describe_paused.py generate <description> <out-dir> <point>

``export`` exports the described ``Conformance`` interface
(``described/conformance_described``) to ``<path>`` instead of the file its
marker names; ``-`` keeps the file's version. ``format`` is
``format --write <path>``. ``<point>`` is ``none``, ``after-read`` (once the
command has read the file and, for an export, knows the version) or
``before-replace`` (after the second read, immediately before the file is
replaced). ``generate`` is ``generate <description> --out <out-dir>``; its
``<point>`` is ``none`` or ``before-copy`` (once it has read the description
and built the caller, under the lock, before it reads what ``<out-dir>``
holds and so before it writes or renames anything there: a command that
would write there and starts during the pause waits for it).

Standard output carries only these lines: ``paused`` when the command reaches
``<point>`` (it then waits for one line on standard input); ``waiting`` when
another command holds the file's lock and this one waits for it; at the end
``done <version>`` (for ``generate``, the version the caller was generated
from) or ``refused <message>``. What the command itself prints goes to
standard error. The exit status is the command's.
"""

from __future__ import annotations

import io
import os
import re
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "described"))

from caravan_rpc import describe, wagon  # noqa: E402
from caravan_rpc._description import read  # noqa: E402
from conformance_described import Conformance  # noqa: E402

POINTS = {
    "export": ("none", "after-read", "before-replace"),
    "format": ("none", "after-read", "before-replace"),
    "generate": ("none", "before-copy"),
}
_WAITED = re.compile(r"^describe: waiting for .*: another process holds the lock$")
_GENERATED = re.compile(r"^(?:wrote|unchanged) .* \S+@(\S+) sha256:[0-9a-f]+$")
USAGE = (
    "usage: describe_paused.py export <path> <version|-> <point>\n"
    "       describe_paused.py format <path> <point>\n"
    "       describe_paused.py generate <description> <out-dir> <point>"
)

out = sys.stdout


def _line(text: str) -> None:
    out.write(text + "\n")
    out.flush()


def _pause() -> None:
    _line("paused")
    sys.stdin.readline()


said_waiting = False


def _waiting() -> None:
    global said_waiting
    if not said_waiting:
        said_waiting = True
        _line("waiting")


def _target(path: str) -> type:
    """``Conformance`` as a wagon of its own, whose description is the file at ``path``."""
    target = wagon(description="conformance.interface.json")(type("Conformance", (Conformance,), {}))
    # The path as given: the command, and so its lock, see the same spelling.
    target.__caravan_description__ = path  # type: ignore[attr-defined]
    return target


def main(argv: list[str]) -> int:
    version = "-"
    if len(argv) == 4 and argv[0] == "export":
        command, path, version, point = argv
    elif len(argv) == 3 and argv[0] == "format":
        command, path, point = argv
    elif len(argv) == 4 and argv[0] == "generate":
        command, path, out_dir, point = argv
    else:
        print(USAGE, file=sys.stderr)
        return 2
    if point not in POINTS[command]:
        print(USAGE, file=sys.stderr)
        return 2
    if point == "after-read":
        describe._after_read = _pause
    elif point == "before-replace":
        describe._before_replace = _pause
    elif point == "before-copy":
        describe._before_copy = _pause
    describe._lock_busy = _waiting

    if command == "export":
        globals()["Target"] = _target(path)
        args = ["export", f"{__name__}:Target"] + ([] if version == "-" else ["--version", version])
    elif command == "format":
        args = ["format", "--write", path]
    else:
        args = ["generate", path, "--out", out_dir]

    printed, errors = io.StringIO(), io.StringIO()
    sys.stdout, sys.stderr = printed, errors
    try:
        status = describe.main(args)
    finally:
        sys.stdout, sys.stderr = out, sys.__stderr__
    sys.stderr.write(printed.getvalue() + errors.getvalue())
    if status == 0 and command == "generate":
        found = [m.group(1) for m in map(_GENERATED.match, printed.getvalue().splitlines()) if m]
        _line(f"done {found[-1]}")
    elif status == 0:
        with open(path, "rb") as handle:
            _line(f"done {read(handle.read()).version}")
    else:
        # The line that says the command waited for the lock is not the refusal.
        lines = [line for line in errors.getvalue().splitlines() if not _WAITED.match(line)]
        message = " ".join(" ".join(lines).split())
        _line(f"refused {message}")
    return status


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
