"""One message as a JSON text: the rules of ``wire/wire-v2.md`` §3, "JSON text".

Within each object every name is given once; every name and string holds whole
characters only (no unpaired surrogate); at most :data:`MAX_NESTING` arrays and
objects are open at once. Python's ``json`` follows none of the three by itself:
it keeps the last of two equal names, reads and writes half of a surrogate pair,
and nests as deep as the interpreter allows.

:func:`read` and :func:`write` apply the rules to a whole message. Whatever
grows with the message runs in C; the one walk in Python looks for the place of
a fault already found.
"""

from __future__ import annotations

import json
import re
import reprlib
from collections.abc import Callable, Iterable
from itertools import accumulate
from typing import Any

from ._errors import BadArgumentError

MAX_NESTING = 256

# Each opening bracket counts 1 and each closing one -1 (as a signed byte).
_STEPS = bytes.maketrans(b"[{]}", b"\x01\x01\xff\xff")
_NOT_BRACKETS = bytes(set(range(256)) - set(b"[{]}"))

# The longest start of a valid JSON text that holds no unpaired surrogate
# escape: plain text, an escaped pair, or a backslash and what it escapes.
_WHOLE = re.compile(
    r"(?:[^\\]++"
    r"|\\u[dD][89abAB][0-9a-fA-F]{2}\\u[dD][c-fC-F][0-9a-fA-F]{2}"
    r"|\\(?!u[dD][89a-fA-F]).)*+",
    re.DOTALL,
)


def nesting(raw: bytes) -> int:
    """How many arrays and objects are open at once at most in a JSON text.

    Exact above 32; a text with no more brackets than that gives their number,
    which is at least its nesting.
    """
    opened = raw.count(b"[") + raw.count(b"{")
    if opened <= 32:
        return opened
    if b"\\" in raw:
        # Without escaped backslashes, then escaped quotes, every quote left
        # starts or ends a string.
        raw = raw.replace(b"\\\\", b"").replace(b'\\"', b"")
    brackets = b"".join(raw.split(b'"')[::2]).translate(_STEPS, _NOT_BRACKETS)
    return max(accumulate(memoryview(brackets).cast("b")), default=0)


class Message:
    """A JSON text that was read: its value, its nesting, and whether a name was
    given twice or half of a surrogate pair was found anywhere in it."""

    __slots__ = ("_repeated", "nesting", "sound", "value")

    def __init__(
        self,
        value: Any,
        nesting: int,
        repeated: list[tuple[dict[str, Any], list[tuple[str, Any]]]],
        whole: bool,
    ) -> None:
        self.value = value
        self.nesting = nesting
        self.sound = whole and not repeated
        self._repeated = repeated

    def repeats_top_name(self) -> bool:
        """Whether the text is an object that gives one of its own names twice."""
        return any(obj is self.value for obj, _ in self._repeated)

    def fault(self, path: str = "") -> str:
        """The place and kind of a fault of a text that is not ``sound``, read at ``path``."""
        return _find_fault(self.value, {id(obj): pairs for obj, pairs in self._repeated}, path)


def read(raw: bytes, **numbers: Callable[[str], Any]) -> Message:
    """Read one message; ``numbers`` are ``json.loads``' ``parse_*`` hooks.

    Raises ``ValueError`` when the bytes are not valid UTF-8 or JSON, or nest too
    deep, wherever that is. A repeated name or an unpaired surrogate is left in
    the result instead: where it stands decides what it means.
    """
    depth = nesting(raw)
    if depth > MAX_NESTING:
        raise ValueError(_TOO_DEEP)
    text = raw.decode("utf-8")
    repeated: list[tuple[dict[str, Any], list[tuple[str, Any]]]] = []

    def members(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
        obj = dict(pairs)
        if len(obj) != len(pairs):
            repeated.append((obj, pairs))
        return obj

    try:
        value = json.loads(text, object_pairs_hook=members, **numbers)
    except json.JSONDecodeError:
        raise
    except ValueError:
        if "parse_int" in numbers:
            raise
        # The interpreter converts no integer of more digits than its limit.
        repeated.clear()
        value = json.loads(text, object_pairs_hook=members, parse_int=_any_integer, **numbers)
    whole = True
    if b"\\ud" in raw or b"\\uD" in raw:
        start = _WHOLE.match(text)
        whole = start is not None and start.end() == len(text)
    return Message(value, depth, repeated, whole)


def _any_integer(token: str) -> int | float:
    """An integer, or an infinity for one of more digits than the interpreter
    converts. No declared type holds either, so the codec refuses it where it stands."""
    try:
        return int(token)
    except ValueError:
        return float(token)


def write(message: Any) -> bytes:
    """One message as UTF-8 JSON, or :class:`BadArgumentError` when a rule refuses it.

    ``message`` is what the codec encoded, whose objects are ``dict`` with ``str``
    keys only: each name is then given once. Characters are written as they are,
    so that half of a surrogate pair fails to encode, two halves beside each
    other included: Python holds them as two characters, and an escape of each
    would be read as one.
    """
    try:
        raw = json.dumps(message, allow_nan=False, ensure_ascii=False).encode("utf-8")
    except UnicodeEncodeError:
        raise BadArgumentError(_find_fault(message, {})) from None
    if nesting(raw) > MAX_NESTING:
        raise NestingError()
    return raw


_TOO_DEEP = f"arrays and objects nest more than {MAX_NESTING} deep"


class NestingError(BadArgumentError):
    """A value or message that nests too deep for any message to hold it."""

    def __init__(self, path: str = "") -> None:
        super().__init__(f"{path}: {_TOO_DEEP}" if path else _TOO_DEEP)


def _is_whole(text: str) -> bool:
    try:
        text.encode("utf-8")
    except UnicodeEncodeError:
        return False
    return True


def _find_fault(root: Any, repeated: dict[int, list[tuple[str, Any]]], path: str = "") -> str:
    """Name the first object that gives a name twice (``repeated`` holds its
    members as written, by the object's id) or the first name or string with an
    unpaired surrogate; the names of an object come before what is inside it."""
    pending: list[tuple[Any, Any]] = [(root, None)]
    while pending:
        node, at = pending.pop()
        if isinstance(node, str):
            if not _is_whole(node):
                return f"{_place_of(at, path)}: a string with an unpaired surrogate"
        elif isinstance(node, dict):
            if id(node) in repeated:
                seen: set[str] = set()
                for name, _ in repeated[id(node)]:
                    if name in seen:
                        return f"{_place_of(at, path)}: the name {reprlib.repr(name)} is given more than once"
                    seen.add(name)
            for name in node:
                if not _is_whole(name):
                    return f"{_place_of(at, path)}: the name {reprlib.repr(name)} has an unpaired surrogate"
            pending.extend([(value, (at, name)) for name, value in node.items()][::-1])
        elif isinstance(node, list):
            pending.extend([(value, (at, i)) for i, value in enumerate(node)][::-1])
    return "a string with an unpaired surrogate"


def _place_of(at: Any, path: str) -> str:
    """The path to a value from ``path`` and its linked ``(parent, name or index)`` steps."""
    steps: list[int | str] = []
    while at is not None:
        at, step = at
        steps.append(step)
    return place(path, steps[::-1]) or "message"


def place(path: str, steps: Iterable[int | str]) -> str:
    """``path`` and the names and indexes that lead from it to a value inside."""
    for step in steps:
        if isinstance(step, int):
            path += f"[{step}]"
        elif len(step) <= 64 and step.isidentifier():
            path += f".{step}" if path else step
        else:
            path += f"[{reprlib.repr(step)}]"
    return path
