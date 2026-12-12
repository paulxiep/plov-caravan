"""Step 2 of reading: the byte form (``wire/interface.md`` §10, §12, §13).

The accepted form of a JSON value is defined once, by ``canonical_members``
and ``canonical_items``: members sorted by UTF-16 code units with the empty
ones and a void result left out, sorted lists sorted, the two pairs in order.
``check_form`` walks the file beside that form and reports the first place
they differ; ``normalize`` gives the value in that form, for the formatter.
"""

from __future__ import annotations

from . import _diagnostic as d
from ._json import ARRAY, NUMBER, OBJECT, STRING, Member, Node
from ._roles import Role
from ._text import spell_number, spell_string, utf16_units

INDENT = "  "


def _is_null_type(node: Node) -> bool:
    """``{"type": "null"}``: the null entry of a nullable reference, or a void result."""
    return (
        node.kind == OBJECT
        and len(node.members) == 1
        and node.members[0].key.value == "type"
        and node.members[0].value.is_string("null")
    )


def dropped(role: Role, member: Member) -> str | None:
    """The rule under which the accepted form leaves ``member`` out, if it does."""
    key = member.key.value
    value = member.value
    empty_kind = role.omitted_when_empty(key)
    if empty_kind == "object" and value.kind == OBJECT and not value.members:
        return d.EMPTY_MEMBER
    if empty_kind == "array" and value.kind == ARRAY and not value.items:
        return d.EMPTY_MEMBER
    if role is Role.METHOD and key == "result" and _is_null_type(value):
        return d.VOID_RESULT
    return None


def canonical_members(node: Node, role: Role) -> list[Member]:
    """The members the accepted form writes, in the order it writes them."""
    kept = [member for member in node.members if dropped(role, member) is None]
    return sorted(kept, key=lambda member: utf16_units(member.key.value))


def _sort_key(node: Node, role: Role) -> str | None:
    if role is Role.METHODS:
        if node.kind != OBJECT:
            return None
        name = node.get("name")
        return name.value if name is not None and name.kind == STRING else None
    return node.value if node.kind == STRING else None


def _pair_swapped(node: Node, role: Role) -> bool:
    if not role.pair or len(node.items) != 2:
        return False
    first, second = node.items
    if role is Role.TYPE_KEYWORD:
        return first.is_string("null") and not second.is_string("null")
    return _is_null_type(first) and not _is_null_type(second)


def canonical_items(node: Node, role: Role) -> list[Node]:
    """The elements as the accepted form writes them.

    A sorted list is sorted by UTF-16 code units (stably: two methods of one
    name keep their order, for the meaning check to refuse); a list holding an
    entry with no string to sort by stays as it is, for the structure check
    to refuse. A pair written null first is swapped. Other lists keep their order.
    """
    items = list(node.items)
    if role.sorted_list:
        keys = [_sort_key(item, role) for item in items]
        if all(key is not None for key in keys):
            order = sorted(range(len(items)), key=lambda i: utf16_units(keys[i]))
            return [items[i] for i in order]
        return items
    if _pair_swapped(node, role):
        return [items[1], items[0]]
    return items


def normalize(node: Node, role: Role) -> Node:
    """``node`` in the accepted form (positions kept from the file, for diagnostics)."""
    if node.kind == OBJECT:
        members = [
            Member(member.key, member.colon, normalize(member.value, role.member(member.key.value)))
            for member in canonical_members(node, role)
        ]
        return Node(OBJECT, node.start, node.end, members=members)
    if node.kind == ARRAY:
        element = role.element()
        items = [normalize(item, element) for item in canonical_items(node, role)]
        return Node(ARRAY, node.start, node.end, items=items)
    return node


def _list_key_text(node: Node, role: Role) -> str:
    return spell_string(_sort_key(node, role))


def _pair_first_text(node: Node) -> str:
    """The expected text of a pair written null first: the entry that belongs first."""
    if node.kind == OBJECT:
        ref = node.get("$ref")
        if ref is not None and ref.kind == STRING:
            return spell_string(ref.value)
    return node.first_token()


class _Walker:
    def __init__(self, data: bytes) -> None:
        self.data = data

    def skip(self, start: int) -> int:
        data = self.data
        end = start
        while end < len(data) and data[end] in b" \t\n\r":
            end += 1
        return end

    def space(self, start: int, end: int, want: str, next_text: str) -> None:
        """Compare the whitespace ``data[start:end]`` with ``want``; ``next_text`` is the token after it."""
        got = self.data[start:end].decode("ascii")
        if got == want:
            return
        i = 0
        while i < len(got) and i < len(want) and got[i] == want[i]:
            i += 1
        if i < len(got) and got[i] == "\r":
            raise d.at(
                self.data,
                start + i,
                d.LINE_ENDING,
                "\n",
                "lines end in LF only; remove the CR (the format command rewrites the file)",
            )
        if want.startswith("\n") and got.startswith("\n") and i >= 1 and not any(c in got[1:] for c in "\r\n"):
            raise d.at(
                self.data,
                start + 1,
                d.INDENTATION,
                want[1:],
                f"indent each level by two spaces; this line takes {len(want) - 1} "
                "(the format command rewrites the file)",
            )
        expected = want[i:] + next_text
        raise d.at(
            self.data,
            start + i,
            d.LAYOUT,
            expected,
            f"the whitespace here departs from the accepted layout; write {expected!r} "
            "(the format command rewrites the file)",
        )

    def gap(self, after: int, want: str, next_text: str) -> int:
        """Check the whitespace from offset ``after`` to the next token; returns that token's offset."""
        end = self.skip(after)
        self.space(after, end, want, next_text)
        return end

    def check(self, root: Node) -> None:
        if root.start != 0:
            want = root.first_token()
            raise d.at(
                self.data,
                0,
                d.LAYOUT,
                want,
                f"the file starts with {want!r}; remove what comes before it (the format command rewrites the file)",
            )
        self.value(root, Role.ROOT, 0)
        self.end(root)

    def end(self, root: Node) -> None:
        start = root.end
        got = self.data[start:]
        if got == b"\n":
            return
        if got.startswith(b"\r") or got.startswith(b"\n\r"):
            raise d.at(
                self.data,
                start + got.index(b"\r"),
                d.LINE_ENDING,
                "\n",
                "lines end in LF only; remove the CR (the format command rewrites the file)",
            )
        if got == b"":
            raise d.at(
                self.data,
                start,
                d.FINAL_NEWLINE,
                "\n",
                "the file ends in exactly one LF after the final '}'; add it (the format command rewrites the file)",
            )
        if got.startswith(b"\n"):
            raise d.at(
                self.data,
                start + 1,
                d.FINAL_NEWLINE,
                "",
                "the file ends in exactly one LF after the final '}'; remove what follows it "
                "(the format command rewrites the file)",
            )
        self.space(start, len(self.data), "\n", "")

    def value(self, node: Node, role: Role, depth: int) -> None:
        if node.kind == OBJECT:
            self.object(node, role, depth)
        elif node.kind == ARRAY:
            self.array(node, role, depth)
        elif node.kind == STRING:
            want = spell_string(node.value)
            if node.raw.decode("utf-8") != want:
                raise d.at(
                    self.data,
                    node.start,
                    d.STRING_ESCAPE,
                    want,
                    f"write the string as {want}: escapes as RFC 8785 writes them, every other character "
                    "as itself (the format command rewrites the file)",
                )
        elif node.kind == NUMBER:
            want = spell_number(node.value)
            if node.raw.decode("ascii") != want:
                raise d.at(
                    self.data,
                    node.start,
                    d.NUMBER_SPELLING,
                    want,
                    f"spell the number {want}, as RFC 8785 (ECMAScript) spells it "
                    "(the format command rewrites the file)",
                )

    def object(self, node: Node, role: Role, depth: int) -> None:
        if not node.members:
            self.gap(node.start + 1, "", "}")
            return
        order = canonical_members(node, role)
        k = 0
        after = node.start + 1  # just after "{" or the previous ","
        inner = "\n" + INDENT * (depth + 1)
        for i, member in enumerate(node.members):
            key = member.key
            self.gap(after, inner, spell_string(key.value))
            rule = dropped(role, member)
            if rule == d.EMPTY_MEMBER:
                spelled = spell_string(key.value)
                raise d.at(
                    self.data,
                    key.start,
                    rule,
                    f"no {spelled}",
                    f"an empty {spelled} is left out; remove the member (the format command does)",
                )
            if rule == d.VOID_RESULT:
                raise d.at(
                    self.data,
                    key.start,
                    rule,
                    'no "result"',
                    'a method that returns nothing has no "result"; remove the member (the format command does)',
                )
            if order[k] is not member:
                want = spell_string(order[k].key.value)
                raise d.at(
                    self.data,
                    key.start,
                    d.KEY_ORDER,
                    want,
                    f"keys are sorted by UTF-16 code units; {want} belongs here (the format command sorts them)",
                )
            k += 1
            self.value(key, Role.OTHER, depth + 1)
            self.gap(key.end, "", ":")
            self.gap(member.colon + 1, " ", member.value.first_token())
            self.value(member.value, role.member(key.value), depth + 1)
            if i + 1 < len(node.members):
                comma = self.gap(member.value.end, "", ",")
                after = comma + 1
        self.gap(node.members[-1].value.end, "\n" + INDENT * depth, "}")

    def array(self, node: Node, role: Role, depth: int) -> None:
        if not node.items:
            self.gap(node.start + 1, "", "]")
            return
        order = canonical_items(node, role)
        swapped = _pair_swapped(node, role)
        after = node.start + 1
        inner = "\n" + INDENT * (depth + 1)
        element = role.element()
        for i, item in enumerate(node.items):
            self.gap(after, inner, item.first_token())
            if i == 0 and swapped:
                want = _pair_first_text(node.items[1])
                raise d.at(
                    self.data,
                    item.start,
                    d.PAIR_ORDER,
                    want,
                    f"a nullable type is written type first and null second; {want} belongs first "
                    "(the format command swaps them)",
                )
            if order[i] is not item:
                want = _list_key_text(order[i], role)
                raise d.at(
                    self.data,
                    item.start,
                    d.LIST_ORDER,
                    want,
                    f"this list is sorted by UTF-16 code units; {want} belongs here (the format command sorts it)",
                )
            self.value(item, element, depth + 1)
            if i + 1 < len(node.items):
                comma = self.gap(item.end, "", ",")
                after = comma + 1
        self.gap(node.items[-1].end, "\n" + INDENT * depth, "]")


def check_form(data: bytes, root: Node) -> None:
    """Step 2: raise the ``Diagnostic`` of the first place the file departs from the accepted form."""
    _Walker(data).check(root)
