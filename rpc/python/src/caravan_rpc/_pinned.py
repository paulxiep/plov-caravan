"""What a caller generated from a description is pinned to, and its check.

``python -m caravan_rpc.describe generate`` writes the interface's name,
version and digest into the generated module as literals and ships the
description beside it. The generated interface class carries the literals as
``__caravan_pin__ = (name, version, digest)``. When its client is built for a
remote callee, the shipped file's digest is compared with the literal; any
difference is ``description-mismatch``, a missing file ``description-invalid``.
The version the caller sends is the literal one: a file that agrees with the
literal states it, and a file that does not stops the client.

A generated caller also spells a method or parameter whose wire name is a
reserved word with a trailing underscore (``from`` is ``from_``); the SDK
carries it on the wire without the underscore. The reserved words are
Python's keywords and ``self``, the name every generated method's receiver
takes. The rule applies to generated callers only: a hand-written wagon's
names travel exactly as written.
"""

from __future__ import annotations

import keyword
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from ._interface import Comparison

PIN = "__caravan_pin__"


def pin_of(interface_cls: type) -> tuple[str, str, str] | None:
    """``(name, version, digest)`` of a generated caller, or ``None`` for any other class."""
    pin: Any = interface_cls.__dict__.get(PIN)
    if (
        isinstance(pin, tuple)
        and len(pin) == 3
        and all(isinstance(part, str) for part in pin)
    ):
        return pin
    return None


def _reserved(name: str) -> bool:
    """Whether ``name``, its trailing underscores removed, is a reserved word.

    A reserved word is a Python keyword (``from``, ``None``) or ``self``,
    which a generated method's receiver takes. ``escape`` and ``wire_name``
    share this test, so the spelling and its reverse cannot drift apart.
    """
    stem = name.rstrip("_")
    return keyword.iskeyword(stem) or stem == "self"


def escape(name: str) -> str:
    """The Python spelling of a wire name: a reserved word (``from``, ``None``, ``self``) gains a ``_``.

    A name that is a reserved word followed by underscores gains one more, so
    the spelling is reversible (``from_`` is ``from__``, ``self_`` is ``self__``).
    """
    return name + "_" if _reserved(name) else name


def wire_name(interface_cls: type, python_name: str) -> str:
    """The wire name of a method or parameter of ``interface_cls`` spelled ``python_name``."""
    if python_name.endswith("_") and _reserved(python_name) and pin_of(interface_cls) is not None:
        return python_name[:-1]
    return python_name


def compare(interface_cls: type, path: str) -> Comparison:
    """The check of a generated caller: the shipped file's digest against the literal."""
    from ._description import Diagnostic, digest_of, read
    from ._interface import Comparison
    from ._resolve import DESCRIPTION_INVALID, DESCRIPTION_MISMATCH

    pin = pin_of(interface_cls)
    assert pin is not None
    name, version, digest = pin
    identity = f"{name}@{version}"
    module = interface_cls.__module__
    again = (
        "Generate the caller again from the description it calls: "
        "`python -m caravan_rpc.describe generate <file>.interface.json --out <directory>`."
    )
    try:
        with open(path, "rb") as handle:
            data = handle.read()
    except (FileNotFoundError, NotADirectoryError):
        return Comparison(
            interface_cls.__name__,
            path,
            DESCRIPTION_INVALID,
            f"there is no description file at {path}: the caller {module} was generated "
            f"from {identity} and ships its description beside it as package data. {again}",
        )
    except OSError as exc:
        return Comparison(
            interface_cls.__name__,
            path,
            DESCRIPTION_INVALID,
            f"cannot read the description file {path}: {exc.strerror or exc}",
        )
    found = digest_of(data)
    if found != digest or interface_cls.__name__ != name:
        return Comparison(
            interface_cls.__name__,
            path,
            DESCRIPTION_MISMATCH,
            f"{path} is not the description the caller {module} was generated from "
            f"({identity}, {digest}); the file's digest is {found}. A caller sends only "
            f"the version it was generated from. {again}",
        )
    try:
        described = read(data)
    except Diagnostic as diagnostic:
        return Comparison(
            interface_cls.__name__,
            path,
            DESCRIPTION_INVALID,
            f"{path} is not a valid description: {diagnostic.rule}: {diagnostic.message}. {again}",
        )
    if str(described.identity) != identity:
        return Comparison(
            interface_cls.__name__,
            path,
            DESCRIPTION_MISMATCH,
            f"{path} describes {described.identity}, but the caller {module} states {identity}. {again}",
            described,
        )
    return Comparison(interface_cls.__name__, path, None, "", described)
