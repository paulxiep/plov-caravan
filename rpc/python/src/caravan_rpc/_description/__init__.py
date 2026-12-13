"""Interface descriptions: the model, reader, writer and formatter of ``wire/interface.md``.

A description is one JSON file in one exact byte form, so the SHA-256 of its
bytes identifies it. This package turns those bytes into immutable values and
back:

- ``read(data)`` returns a ``Description`` or raises one ``Diagnostic``
  (rule name, line, column, expected text, message), checking the bytes, the
  byte form, the structure and the meaning in that order;
- ``write(description)`` gives the exact bytes, so ``read(write(d)) == d``
  and ``write(read(b)) == b`` for every accepted file;
- ``format(data)`` rewrites a file whose only faults are in its byte form;
- ``Version`` is the one version grammar (three ASCII-digit components, no
  leading zero, each at most 9007199254740991) and the serving rule.

Standard library only; nothing here opens a file except ``load``.
"""

from __future__ import annotations

from ._diagnostic import RULES, Diagnostic
from ._model import (
    FORMAT,
    MAX_SAFE_INTEGER,
    NO_DEFAULT,
    SCHEMA_VERSION,
    DeclaredError,
    Description,
    Enum,
    Field,
    Identity,
    JsonObject,
    JsonValue,
    ListOf,
    MapOf,
    Method,
    NamedType,
    Param,
    Ref,
    Scalar,
    Struct,
    Type,
    Version,
    freeze_json,
    is_member_name,
    is_type_name,
    parse_version,
)
from ._reader import format, load, read
from ._text import camel_case, spell_number, spell_string, utf16_units
from ._writer import digest_of, write

__all__ = [
    "FORMAT",
    "MAX_SAFE_INTEGER",
    "NO_DEFAULT",
    "RULES",
    "SCHEMA_VERSION",
    "DeclaredError",
    "Description",
    "Diagnostic",
    "Enum",
    "Field",
    "Identity",
    "JsonObject",
    "JsonValue",
    "ListOf",
    "MapOf",
    "Method",
    "NamedType",
    "Param",
    "Ref",
    "Scalar",
    "Struct",
    "Type",
    "Version",
    "camel_case",
    "digest_of",
    "format",
    "freeze_json",
    "is_member_name",
    "is_type_name",
    "load",
    "parse_version",
    "read",
    "spell_number",
    "spell_string",
    "utf16_units",
    "write",
]
