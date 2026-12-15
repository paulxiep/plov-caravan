"""What a caller generated from a description is pinned to, and its check.

``python -m caravan_rpc.describe generate`` writes the interface's name,
version and digest into the generated module as literals and ships the
description beside it. The generated interface class carries the literals as
``__caravan_pin__ = (name, version, digest)``. When its client is built for a
remote callee, the shipped file's digest is compared with the literal; any
difference is ``description-mismatch``, a missing file ``description-invalid``.
The version the caller sends is the literal one: a file that agrees with the
literal states it, and a file that does not stops the client. Before any of
that, a caller class declared in a namespace that did not come in through the
entry check every generated module begins with (:mod:`caravan_rpc._generated`)
is refused with ``description-mismatch``: its code was written by an older
generator.

A generated caller also spells a method or parameter whose wire name is a
reserved word with a trailing underscore (``from`` is ``from_``); the SDK
carries it on the wire without the underscore. The reserved words are
Python's keywords and ``self``, the name every generated method's receiver
takes. The rule applies to generated callers only: a hand-written wagon's
names travel exactly as written.

A generated caller can only call. ``provide`` and the serving entry points
given one in code raise ``TypeError`` (:func:`refuse_caller`), and so does the
wire server, where every route is added. Settings that
ask a process to serve one are refused with ``no-provider``, as it can have
no provider.
"""

from __future__ import annotations

import importlib.machinery
import keyword
import os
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


def caller_of(interface_cls: type) -> type | None:
    """The generated caller that keeps ``interface_cls`` from being provided or served, else ``None``.

    A class with its own ``@wagon`` mark answers for itself: it is a generated
    caller, or it is a declaration whatever it inherits. A class with no mark
    of its own declares nothing, so a generated caller anywhere among its
    bases, in any order, keeps it from being provided or served.
    """
    if "__caravan_wagon__" in interface_cls.__dict__:
        return interface_cls if pin_of(interface_cls) is not None else None
    return next((cls for cls in interface_cls.__mro__ if pin_of(cls) is not None), None)


def refuse_caller(interface_cls: type, action: str) -> None:
    """Raise ``TypeError`` when code asks a generated caller to be provided or served.

    A generated caller consumes an interface declared elsewhere: it can only
    call. ``action`` names what code asked for (``provide``, ``serve``, ...).
    """
    caller = caller_of(interface_cls)
    if caller is not None:
        name = caller.__name__
        raise TypeError(
            f"{action}({interface_cls.__name__}): {name} is a generated caller and can only call; "
            f"provide and serve the interface class where {name} is declared."
        )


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


def _not_entered(interface_cls: type, module: str, identity: str, path: str) -> Comparison | None:
    """``description-mismatch`` for a generated caller class not declared through the entry check.

    Every caller the current generator writes begins with the entry check
    (:mod:`caravan_rpc._generated`), which runs the module's body; ``@wagon``
    records on the class whether it was declared during such a run, with its
    namespace's source and cached file. Code an older generator wrote (its
    source file, or bytecode cached for the file before it was generated
    again) is declared outside one, and so is a class whose pin was set some
    other way. The refusal is built from what the SDK finds now: it reads the
    source file and says whether it is in the current format, and names every
    bytecode file this interpreter would load for the module from its cache
    directory, whoever wrote it; then it gives the one step for that state, a
    one-time migration.
    """
    from ._generated import Entry, find
    from ._interface import Comparison
    from ._resolve import DESCRIPTION_MISMATCH

    entry = interface_cls.__dict__.get("__caravan_entry__")
    if isinstance(entry, Entry) and entry.entered:
        return None
    if not isinstance(entry, Entry):
        entry = Entry(False, None, None, None, None)
    found = find(entry)
    file = entry.source
    command = "`python -m caravan_rpc.describe generate <file>.interface.json --out <directory>`"
    who = f"the loader {entry.loader_name}" if entry.loader_name else "the loader that ran it"
    # Where the source came from, said truly: the file itself, or what a loader gives for it (an archive).
    its = f"Its source file {file}" if found.where == "file" else f"Its source, as {who} gives it for {file},"
    if found.state == "older":
        state = f"{its} is in the older format."
        put = "" if found.where == "file" else " and put the result where the module is loaded from"
        if found.bytecode:
            step = f"generate the caller again ({command}){put} and remove " + ", ".join(found.bytecode)
        else:
            step = (
                f"generate the caller again ({command}){put}, which gives the module a later modification time, so a "
                "cache that checks the source is out of date"
            )
    elif found.state == "current" and found.bytecode:
        state = f"{its} is in the current format, but Python ran bytecode cached for an earlier one."
        step = "remove " + ", ".join(found.bytecode)
    elif found.state == "current":
        state = f"{its} is in the current format, but the code that ran came from somewhere the SDK cannot see ({who})."
        step = (
            f"clear the cache {who} keeps for {file} (generating the caller again does not help: its text is "
            "unchanged, so generate leaves the file as it is)"
        )
    else:
        if file is None:
            state = "It was not loaded from a file."
        elif found.state == "unreadable":
            state = f"The source of {file} cannot be read ({found.reason})."
        elif os.path.splitext(file)[1] in importlib.machinery.SOURCE_SUFFIXES:
            state = f"Its source file {file} is not there, and {who} gives no source for it."
        else:
            state = f"It was loaded from {file}, which is not a source file."
        step = f"generate the caller again from its description ({command})"
    return Comparison(
        interface_cls.__name__,
        path,
        DESCRIPTION_MISMATCH,
        f"the caller {module} ({identity}) was not declared through the check every generated caller begins with, "
        f"so it is refused before any request is sent. {state} This is a one-time migration step: {step}, then "
        "restart the process. Until that is done, the caller is refused.",
    )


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
    refused = _not_entered(interface_cls, module, identity, path)
    if refused is not None:
        return refused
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
