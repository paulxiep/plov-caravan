"""Step 1 of reading: the bytes as a JSON text (``wire/interface.md`` §12, §13).

A small JSON parser that keeps what a general-purpose one erases: the byte
offset of every token, each string's and number's spelling as written, every
member of an object in file order (so a second key is seen), and whether a
string holds half of a surrogate pair.
"""

from __future__ import annotations

import math
from dataclasses import dataclass, field

from . import _diagnostic as d
from ._roles import Role
from ._text import spell_number, spell_string

OBJECT = "object"
ARRAY = "array"
STRING = "string"
NUMBER = "number"
LITERAL = "literal"

WHITESPACE = b" \t\n\r"
BOM_BYTES = b"\xef\xbb\xbf"

# Arrays and objects nest at most this deep, the top-level object being depth 1
# (``wire/interface.md`` §10); a container that would open deeper is ``json-syntax``.
MAX_DEPTH = 256


@dataclass(eq=False)
class Member:
    key: Node
    colon: int
    value: Node


@dataclass(eq=False)
class Node:
    """One JSON value of the file and where it is.

    ``start`` is the offset of its first byte and ``end`` the offset after its
    last. ``raw`` is a scalar's spelling. ``value`` is a string's text, a
    number's double, or ``None``/``True``/``False`` for a literal.
    """

    kind: str
    start: int
    end: int
    raw: bytes = b""
    value: object = None
    lone: bool = False
    members: list[Member] = field(default_factory=list)
    items: list[Node] = field(default_factory=list)

    def get(self, key: str) -> Node | None:
        """The value of the first member called ``key`` of an object, if any."""
        for member in self.members:
            if member.key.value == key:
                return member.value
        return None

    def is_string(self, text: str | None = None) -> bool:
        return self.kind == STRING and (text is None or self.value == text)

    def first_token(self) -> str:
        """The value's first token as the accepted form writes it."""
        if self.kind == OBJECT:
            return "{"
        if self.kind == ARRAY:
            return "["
        if self.kind == STRING:
            return spell_string(self.value)
        if self.kind == NUMBER:
            return spell_number(self.value)
        return self.raw.decode("ascii")


class _Syntax(Exception):
    def __init__(self, offset: int, what: str) -> None:
        super().__init__(what)
        self.offset = offset
        self.what = what


_ESCAPES = {
    ord('"'): '"',
    ord("\\"): "\\",
    ord("/"): "/",
    ord("b"): "\b",
    ord("f"): "\f",
    ord("n"): "\n",
    ord("r"): "\r",
    ord("t"): "\t",
}
_HEX = frozenset(b"0123456789abcdefABCDEF")
_DIGITS = frozenset(b"0123456789")


class _Parser:
    def __init__(self, data: bytes, start: int) -> None:
        self.data = data
        self.pos = start

    def skip_space(self) -> None:
        data = self.data
        while self.pos < len(data) and data[self.pos] in WHITESPACE:
            self.pos += 1

    def parse(self) -> Node:
        self.skip_space()
        node = self.value(0)
        self.skip_space()
        if self.pos < len(self.data):
            raise _Syntax(self.pos, "content after the value")
        return node

    def value(self, outer: int) -> Node:
        """A value inside ``outer`` containers; a container here is at depth ``outer + 1``."""
        data = self.data
        if self.pos >= len(data):
            raise _Syntax(self.pos, "the file ends where a value belongs")
        c = data[self.pos]
        if c in (0x7B, 0x5B) and outer + 1 > MAX_DEPTH:
            raise _Syntax(self.pos, f"arrays and objects nested more than {MAX_DEPTH} deep")
        if c == 0x7B:  # {
            return self.object(outer + 1)
        if c == 0x5B:  # [
            return self.array(outer + 1)
        if c == 0x22:  # "
            return self.string()
        if c == 0x2D or c in _DIGITS:
            return self.number()
        for word, value in ((b"true", True), (b"false", False), (b"null", None)):
            if data.startswith(word, self.pos):
                start = self.pos
                self.pos += len(word)
                return Node(LITERAL, start, self.pos, raw=word, value=value)
        raise _Syntax(self.pos, "a value expected")

    def object(self, depth: int) -> Node:
        data = self.data
        node = Node(OBJECT, self.pos, self.pos)
        self.pos += 1
        self.skip_space()
        if self.pos < len(data) and data[self.pos] == 0x7D:  # }
            self.pos += 1
            node.end = self.pos
            return node
        while True:
            self.skip_space()
            if self.pos >= len(data) or data[self.pos] != 0x22:
                raise _Syntax(self.pos, "a key (a string) expected")
            key = self.string()
            self.skip_space()
            if self.pos >= len(data) or data[self.pos] != 0x3A:  # :
                raise _Syntax(self.pos, "':' expected after a key")
            colon = self.pos
            self.pos += 1
            self.skip_space()
            value = self.value(depth)
            node.members.append(Member(key, colon, value))
            self.skip_space()
            if self.pos < len(data) and data[self.pos] == 0x2C:  # ,
                self.pos += 1
                continue
            if self.pos < len(data) and data[self.pos] == 0x7D:
                self.pos += 1
                node.end = self.pos
                return node
            raise _Syntax(self.pos, "',' or '}' expected")

    def array(self, depth: int) -> Node:
        data = self.data
        node = Node(ARRAY, self.pos, self.pos)
        self.pos += 1
        self.skip_space()
        if self.pos < len(data) and data[self.pos] == 0x5D:  # ]
            self.pos += 1
            node.end = self.pos
            return node
        while True:
            self.skip_space()
            node.items.append(self.value(depth))
            self.skip_space()
            if self.pos < len(data) and data[self.pos] == 0x2C:
                self.pos += 1
                continue
            if self.pos < len(data) and data[self.pos] == 0x5D:
                self.pos += 1
                node.end = self.pos
                return node
            raise _Syntax(self.pos, "',' or ']' expected")

    def hex4(self, at: int) -> int | None:
        chunk = self.data[at : at + 4]
        if len(chunk) == 4 and all(b in _HEX for b in chunk):
            return int(chunk, 16)
        return None

    def string(self) -> Node:
        data = self.data
        start = self.pos
        self.pos += 1
        out: list[str] = []
        run = self.pos
        lone = False
        while True:
            if self.pos >= len(data):
                raise _Syntax(self.pos, "the file ends inside a string")
            c = data[self.pos]
            if c == 0x22:
                out.append(data[run : self.pos].decode("utf-8"))
                self.pos += 1
                return Node(
                    STRING, start, self.pos, raw=data[start : self.pos], value="".join(out), lone=lone
                )
            if c < 0x20:
                raise _Syntax(self.pos, "a control character written raw in a string")
            if c != 0x5C:
                self.pos += 1
                continue
            out.append(data[run : self.pos].decode("utf-8"))
            if self.pos + 1 >= len(data):
                raise _Syntax(self.pos, "the file ends inside an escape")
            e = data[self.pos + 1]
            if e in _ESCAPES:
                out.append(_ESCAPES[e])
                self.pos += 2
            elif e == 0x75:  # u
                unit = self.hex4(self.pos + 2)
                if unit is None:
                    raise _Syntax(self.pos, "a \\u escape without four hexadecimal digits")
                self.pos += 6
                if 0xD800 <= unit <= 0xDBFF:
                    low = None
                    if data[self.pos : self.pos + 2] == b"\\u":
                        low = self.hex4(self.pos + 2)
                    if low is not None and 0xDC00 <= low <= 0xDFFF:
                        out.append(chr(0x10000 + ((unit - 0xD800) << 10) + (low - 0xDC00)))
                        self.pos += 6
                    else:
                        lone = True
                        out.append(chr(unit))
                elif 0xDC00 <= unit <= 0xDFFF:
                    lone = True
                    out.append(chr(unit))
                else:
                    out.append(chr(unit))
            else:
                raise _Syntax(self.pos, "an unknown escape")
            run = self.pos

    def number(self) -> Node:
        data = self.data
        start = i = self.pos
        if i < len(data) and data[i] == 0x2D:
            i += 1
        if i < len(data) and data[i] == 0x30:
            i += 1
        elif i < len(data) and data[i] in _DIGITS:
            while i < len(data) and data[i] in _DIGITS:
                i += 1
        else:
            raise _Syntax(i, "a digit expected in a number")
        if i < len(data) and data[i] == 0x2E:  # .
            i += 1
            if i >= len(data) or data[i] not in _DIGITS:
                raise _Syntax(i, "a digit expected after the decimal point")
            while i < len(data) and data[i] in _DIGITS:
                i += 1
        if i < len(data) and data[i] in b"eE":
            i += 1
            if i < len(data) and data[i] in b"+-":
                i += 1
            if i >= len(data) or data[i] not in _DIGITS:
                raise _Syntax(i, "a digit expected in the exponent")
            while i < len(data) and data[i] in _DIGITS:
                i += 1
        raw = data[start:i]
        number = float(raw)
        if not math.isfinite(number):
            raise _Syntax(start, "a number outside the range of an IEEE-754 double")
        self.pos = i
        return Node(NUMBER, start, i, raw=raw, value=number)


def first_invalid_utf8(data: bytes) -> int | None:
    """The offset of the first byte that is not part of valid UTF-8, or ``None``."""
    try:
        data.decode("utf-8")
    except UnicodeDecodeError as error:
        return error.start
    return None


def read_text(data: bytes, *, allow_bom: bool = False) -> Node:
    """Step 1: UTF-8, no byte-order mark, one JSON value, no duplicate key, no lone surrogate, no equal entries.

    With ``allow_bom`` (the formatter) a leading byte-order mark is skipped.
    Raises ``Diagnostic``.
    """
    bad = first_invalid_utf8(data)
    if bad is not None:
        raise d.at(data, bad, d.UTF8, "UTF-8", "the file is not valid UTF-8; save it as UTF-8")
    start = 0
    if data.startswith(BOM_BYTES):
        if not allow_bom:
            raise d.at(
                data,
                0,
                d.BOM,
                "{",
                "the file starts with a byte-order mark; remove it (the format command does)",
            )
        start = len(BOM_BYTES)
    try:
        root = _Parser(data, start).parse()
    except _Syntax as error:
        raise d.at(
            data,
            error.offset,
            d.JSON_SYNTAX,
            "JSON",
            f"the file is not one JSON value: {error.what}; correct the JSON syntax",
        ) from None
    _check_text(data, root, Role.ROOT)
    return root


def _lone(data: bytes, node: Node) -> d.Diagnostic:
    return d.at(
        data,
        node.start,
        d.LONE_SURROGATE,
        "no lone surrogate",
        "the string holds half of a surrogate pair; write the whole character or remove the escape",
    )


def _check_text(data: bytes, node: Node, role: Role) -> None:
    """Duplicate keys, lone surrogates and equal entries of a sorted list, in file order."""
    if node.kind == STRING:
        if node.lone:
            raise _lone(data, node)
    elif node.kind == OBJECT:
        seen: set[str] = set()
        for member in node.members:
            key = member.key
            if key.lone:
                raise _lone(data, key)
            if key.value in seen:
                spelled = spell_string(key.value)
                raise d.at(
                    data,
                    key.start,
                    d.DUPLICATE_KEY,
                    f"no second {spelled}",
                    f"the object has a second member {spelled}; keep one of them",
                )
            seen.add(key.value)
            _check_text(data, member.value, role.member(key.value))
    elif node.kind == ARRAY:
        sorted_list = role.sorted_strings
        entries: set[str] = set()
        for item in node.items:
            _check_text(data, item, role.element())
            if sorted_list and item.kind == STRING:
                if item.value in entries:
                    spelled = spell_string(item.value)
                    raise d.at(
                        data,
                        item.start,
                        d.DUPLICATE_ENTRY,
                        f"no second {spelled}",
                        f"the sorted list holds {spelled} twice; keep one",
                    )
                entries.add(item.value)
