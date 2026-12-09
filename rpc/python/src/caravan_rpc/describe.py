"""``python -m caravan_rpc.describe``: export, check and format interface descriptions.

::

    python -m caravan_rpc.describe export <module>:<Class> [--version M.n.p]
    python -m caravan_rpc.describe check <module>:<Class>
    python -m caravan_rpc.describe format [--write] <file>
    python -m caravan_rpc.describe generate <file>.interface.json --out <directory>

``export`` writes the description of a ``@wagon(description=...)`` class to
the file its marker names. The first export creates the file and needs
``--version``; a later one keeps the file's version unless ``--version``
gives a new one. ``check`` makes the comparison the SDK makes before it
serves or calls, and prints the difference or the reader's diagnostic.
``format`` rewrites a file whose only faults are in its byte form, as the
conformance kit's ``describe format`` does. ``generate`` writes a typed
caller of the described interface into the directory, as
``<interface in snake case>_caller.py``, with the description beside it.

Exit status: ``0`` done; ``1`` the file or the code is at fault (the
diagnostic, the difference or the refused form is on standard error); ``2``
a usage error, a class that cannot be loaded, or a file that cannot be read
or written.
"""

from __future__ import annotations

import argparse
import importlib
import os
import sys
import tempfile
from collections.abc import Callable
from typing import Any, TextIO

from . import _generate as _generator
from . import _interface
from ._description import Diagnostic, Version, digest_of, read, write
from ._description import format as format_bytes


class _Failed(Exception):
    """A command failed with ``status``; its message is already written."""

    def __init__(self, status: int) -> None:
        super().__init__(status)
        self.status = status


def _say(stream: TextIO, text: str) -> None:
    """Write one line; a stream that cannot take it is an I/O failure (status 2)."""
    try:
        stream.write(text + "\n")
        stream.flush()
    except (OSError, ValueError):
        raise _output_failed(stream) from None


def _output_failed(stream: Any) -> _Failed:
    # What could not be written stays buffered; point the descriptor at the
    # null device so the interpreter's last flush cannot change the status.
    try:
        null = os.open(os.devnull, os.O_WRONLY)
        os.dup2(null, stream.fileno())
        os.close(null)
    except (OSError, ValueError, AttributeError):
        pass
    _fail(2, "cannot write the output")
    return _Failed(2)


def _fail(status: int, text: str) -> _Failed:
    """Write ``text`` to standard error; a usage or I/O failure (2) is prefixed ``describe:``."""
    try:
        sys.stderr.write(f"describe: {text}\n" if status == 2 else f"{text}\n")
        sys.stderr.flush()
    except (OSError, ValueError):
        pass
    return _Failed(status)


def _load(target: str) -> type:
    module_name, sep, qualname = target.partition(":")
    if not sep or not module_name or not qualname:
        raise _fail(2, f"{target!r}: name the class as <module>:<Class>")
    try:
        found: Any = importlib.import_module(module_name)
    except Exception as exc:  # noqa: BLE001 — any import failure is reported
        raise _fail(2, f"cannot import {module_name}: {type(exc).__name__}: {exc}") from None
    for part in qualname.split("."):
        found = getattr(found, part, None)
        if found is None:
            raise _fail(2, f"{module_name} has no {qualname}")
    if not isinstance(found, type) or not getattr(found, "__caravan_wagon__", False):
        raise _fail(2, f"{target} is not a @wagon class")
    return found


def _described_path(cls: type) -> str:
    path = _interface.description_path(cls)
    if path is None:
        raise _fail(2, f'{cls.__name__} names no description: declare @wagon(description="<name>.interface.json")')
    return path


def _read_file(path: str) -> bytes | None:
    try:
        with open(path, "rb") as handle:
            return handle.read()
    except (FileNotFoundError, NotADirectoryError):
        return None
    except OSError as exc:
        raise _fail(2, f"cannot read {path}: {exc.strerror or exc}") from None


def _write_file(path: str, data: bytes) -> None:
    """Replace ``path`` with ``data`` in one step, so a failed write leaves the old file."""
    directory = os.path.dirname(path) or "."
    try:
        os.makedirs(directory, exist_ok=True)
        fd, temporary = tempfile.mkstemp(dir=directory, prefix=".", suffix=".tmp")
        try:
            with os.fdopen(fd, "wb") as handle:
                handle.write(data)
            if os.path.exists(path):
                os.chmod(temporary, os.stat(path).st_mode & 0o7777)
            else:
                os.chmod(temporary, 0o644)
            os.replace(temporary, path)
        except BaseException:
            os.unlink(temporary)
            raise
    except OSError as exc:
        raise _fail(2, f"cannot write {path}: {exc.strerror or exc}") from None


# --------------------------------------------------------------------------- #
# Commands
# --------------------------------------------------------------------------- #


def _export(args: argparse.Namespace) -> int:
    cls = _load(args.target)
    path = _described_path(cls)
    data = _read_file(path)
    version = args.version
    if data is not None:
        try:
            current = read(data)
        except Diagnostic as diagnostic:
            raise _fail(
                1,
                f"{_interface.spell_diagnostic(path, diagnostic)}\nthe file's version cannot be kept: "
                f"fix it (a fault of the byte form: format --write {path}), or remove it and "
                "export with --version",
            ) from None
        if current.name != cls.__name__:
            raise _fail(1, f"{path} describes {current.name}, not {cls.__name__}")
        if version is None:
            version = str(current.version)
    elif version is None:
        raise _fail(2, f"{path} does not exist yet: the first export needs --version M.n.p")
    try:
        Version.parse(version)
    except ValueError as exc:
        raise _fail(2, f"--version: {exc}") from None
    try:
        produced = write(_interface.export(cls, version))
    except _interface.ExportError as exc:
        raise _fail(1, str(exc)) from None
    identity = f"{cls.__name__}@{version}"
    if produced == data:
        _say(sys.stdout, f"unchanged {path} {identity} {digest_of(produced)}")
        return 0
    _write_file(path, produced)
    _say(sys.stdout, f"wrote {path} {identity} {digest_of(produced)}")
    return 0


def _check(args: argparse.Namespace) -> int:
    cls = _load(args.target)
    _described_path(cls)
    comparison = _interface.compare(cls)
    assert comparison is not None
    if comparison.code is not None:
        raise _fail(1, f"{comparison.code}: {comparison.interface}: {comparison.detail}")
    described = comparison.described
    assert described is not None
    _say(sys.stdout, f"{described.identity} {described.digest} {comparison.path}")
    return 0


def _format(args: argparse.Namespace) -> int:
    path = args.file
    data = _read_file(path)
    if data is None:
        raise _fail(2, f"cannot read {path}: no such file")
    try:
        produced = format_bytes(data)
    except Diagnostic as diagnostic:
        raise _fail(1, _interface.spell_diagnostic(path, diagnostic)) from None
    if not args.write:
        try:
            sys.stdout.buffer.write(produced)
            sys.stdout.buffer.flush()
        except (OSError, ValueError):
            raise _output_failed(sys.stdout) from None
        return 0
    if produced != data:
        _write_file(path, produced)
    return 0


def _generate(args: argparse.Namespace) -> int:
    path = args.file
    file_name = os.path.basename(path)
    if not file_name.endswith(_generator.SUFFIX) or file_name == _generator.SUFFIX:
        raise _fail(2, f"{path}: a description file's name ends in {_generator.SUFFIX!r}")
    data = _read_file(path)
    if data is None:
        raise _fail(2, f"cannot read {path}: no such file")
    try:
        described = read(data)
    except Diagnostic as diagnostic:
        raise _fail(1, _interface.spell_diagnostic(path, diagnostic)) from None
    text = _generator.generate(described, data, file_name)
    module = os.path.join(args.out, _generator.module_name(described) + ".py")
    _write_file(os.path.join(args.out, file_name), data)
    _write_file(module, text.encode("utf-8"))
    _say(sys.stdout, f"wrote {module} {described.identity} {described.digest}")
    return 0


# Each subcommand: (handler, help, how its arguments are declared).
COMMANDS: dict[str, tuple[Callable[[argparse.Namespace], int], str, Callable[[argparse.ArgumentParser], None]]] = {
    "export": (
        _export,
        "write the description of a @wagon class to the file its marker names",
        lambda p: (
            p.add_argument("target", metavar="<module>:<Class>"),
            p.add_argument("--version", metavar="M.n.p", help="the version; needed by the first export"),
        ),
    ),
    "check": (
        _check,
        "compare a @wagon class with its committed description",
        lambda p: p.add_argument("target", metavar="<module>:<Class>"),
    ),
    "format": (
        _format,
        "rewrite a file whose only faults are in its byte form",
        lambda p: (
            p.add_argument("--write", action="store_true", help="rewrite the file in place"),
            p.add_argument("file"),
        ),
    ),
    "generate": (
        _generate,
        "write a typed caller module and its description into a directory",
        lambda p: (
            p.add_argument("file", metavar="<file>.interface.json"),
            p.add_argument("--out", required=True, metavar="<directory>", help="where the module and the description go"),
        ),
    ),
}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="python -m caravan_rpc.describe",
        description="Export, check and format Caravan interface descriptions.",
    )
    commands = parser.add_subparsers(dest="command", required=True, metavar="{" + ",".join(COMMANDS) + "}")
    for name, (_, help_text, declare) in COMMANDS.items():
        declare(commands.add_parser(name, help=help_text))
    args = parser.parse_args(argv)
    try:
        return COMMANDS[args.command][0](args)
    except _Failed as failed:
        return failed.status


if __name__ == "__main__":
    raise SystemExit(main())
