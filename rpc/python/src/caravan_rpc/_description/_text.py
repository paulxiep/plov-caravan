"""The spellings of the exact form: UTF-16 order, string escapes and number spelling.

Each is RFC 8785's rule, adopted by ``wire/interface.md`` §10, computed here
rather than taken from a library: Python's ``json`` spells ``1e+21`` as
``1e+21`` but ``1e16`` as ``1e+16`` (ECMAScript writes ``10000000000000000``),
and no library order of keys is the order of UTF-16 code units.
"""

from __future__ import annotations

import math

_SHORT_ESCAPES = {
    0x22: '\\"',
    0x5C: "\\\\",
    0x08: "\\b",
    0x09: "\\t",
    0x0A: "\\n",
    0x0C: "\\f",
    0x0D: "\\r",
}


def utf16_units(text: str) -> tuple[int, ...]:
    """The UTF-16 code units of ``text``: a character above U+FFFF is a surrogate pair."""
    units: list[int] = []
    for char in text:
        point = ord(char)
        if point < 0x10000:
            units.append(point)
        else:
            point -= 0x10000
            units.append(0xD800 | (point >> 10))
            units.append(0xDC00 | (point & 0x3FF))
    return tuple(units)


def sorted_utf16(texts) -> list[str]:
    """``texts`` sorted by UTF-16 code units, with no normalization."""
    return sorted(texts, key=utf16_units)


def has_lone_surrogate(text: str) -> bool:
    """Whether ``text`` holds half of a surrogate pair."""
    return any(0xD800 <= ord(char) <= 0xDFFF for char in text)


def spell_string(text: str) -> str:
    """``text`` as a JSON string, quotes included, escaped as RFC 8785 (``JSON.stringify``) escapes it."""
    out = ['"']
    for char in text:
        point = ord(char)
        short = _SHORT_ESCAPES.get(point)
        if short is not None:
            out.append(short)
        elif point < 0x20:
            out.append(f"\\u{point:04x}")
        else:
            out.append(char)
    out.append('"')
    return "".join(out)


def _shortest_digits(value: float) -> tuple[str, int]:
    """The shortest digits ``d`` and exponent ``n`` with ``value == 0.d × 10**n`` for a finite ``value > 0``.

    ``repr`` gives the shortest digit string that reads back as the same
    double, which is the digit string ECMAScript's Number-to-String uses; only
    its placement of the decimal point and exponent differs, and is redone here.
    """
    text = repr(value)
    mantissa, _, exponent = text.partition("e")
    whole, _, fraction = mantissa.partition(".")
    digits = whole + fraction
    point = len(whole) + (int(exponent) if exponent else 0)
    stripped = digits.lstrip("0")
    point -= len(digits) - len(stripped)
    return stripped.rstrip("0"), point


def spell_number(value: float | int) -> str:
    """The number as RFC 8785 spells it: ECMAScript's Number-to-String of the IEEE-754 double.

    An ``int`` is first converted to the double it denotes; it must be exactly
    representable, since a description carries doubles.
    """
    if isinstance(value, bool):
        raise TypeError("a boolean is not a number")
    if isinstance(value, int):
        number = float(value)
        if int(number) != value:
            raise ValueError(f"{value} is not exactly representable as an IEEE-754 double")
    else:
        number = float(value)
    if not math.isfinite(number):
        raise ValueError(f"{value!r} is not a finite number")
    if number == 0:
        return "0"
    if number < 0:
        return "-" + spell_number(-number)
    digits, n = _shortest_digits(number)
    k = len(digits)
    if k <= n <= 21:
        return digits + "0" * (n - k)
    if 0 < n <= 21:
        return digits[:n] + "." + digits[n:]
    if -6 < n <= 0:
        return "0." + "0" * (-n) + digits
    exponent = n - 1
    sign = "+" if exponent >= 0 else "-"
    if k == 1:
        return f"{digits}e{sign}{abs(exponent)}"
    return f"{digits[0]}.{digits[1:]}e{sign}{abs(exponent)}"


def camel_case(name: str) -> str:
    """The camelCase form of a name (``wire/interface.md`` §7)."""
    parts = [part for part in name.split("_") if part]
    if not parts:
        return ""
    return parts[0] + "".join(part[0].upper() + part[1:] for part in parts[1:])
