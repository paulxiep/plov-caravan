"""The writer: a description in its one byte form (``wire/interface.md`` §10).

The writer emits every object's members itself, in UTF-16 order, with
two-space indentation and one member or element per line, spells strings and
numbers as RFC 8785 does, sorts the sorted lists, leaves the empty members
out, writes the two pairs in their fixed order and ends with one LF.
"""

from __future__ import annotations

import hashlib
from collections.abc import Mapping

from ._model import (
    FORMAT,
    SCHEMA_VERSION,
    DeclaredError,
    Description,
    Enum,
    ListOf,
    MapOf,
    Method,
    NamedType,
    Param,
    Ref,
    Scalar,
    Struct,
    Type,
    freeze_json,
)
from ._text import sorted_utf16, spell_number, spell_string, utf16_units

_INDENT = "  "


def digest_of(data: bytes) -> str:
    """``sha256:`` and the 64 lowercase hexadecimal digits of the SHA-256 of ``data``, as it is."""
    return "sha256:" + hashlib.sha256(data).hexdigest()


def render_value(value: object, depth: int = 0) -> str:
    """A JSON value in the accepted layout, at indentation ``depth``.

    Mappings are written with their keys sorted here, by UTF-16 code units;
    lists and tuples in the order given.
    """
    if value is None:
        return "null"
    if value is True:
        return "true"
    if value is False:
        return "false"
    if isinstance(value, str):
        return spell_string(value)
    if isinstance(value, (int, float)):
        return spell_number(value)
    inner = "\n" + _INDENT * (depth + 1)
    outer = "\n" + _INDENT * depth
    if isinstance(value, Mapping):
        if not value:
            return "{}"
        keys = sorted_utf16(value.keys())
        parts = [f"{spell_string(key)}: {render_value(value[key], depth + 1)}" for key in keys]
        return "{" + inner + ("," + inner).join(parts) + outer + "}"
    if isinstance(value, (list, tuple)):
        if not value:
            return "[]"
        parts = [render_value(item, depth + 1) for item in value]
        return "[" + inner + ("," + inner).join(parts) + outer + "]"
    raise TypeError(f"{type(value).__name__} is not a JSON value")


def render_document(value: object) -> bytes:
    """A whole file: the value in the accepted layout and one LF."""
    return (render_value(value) + "\n").encode("utf-8")


def type_json(schema: Type) -> dict:
    """The JSON object of a type (§4), the pairs in their fixed order."""
    if isinstance(schema, Ref):
        ref = {"$ref": "#/$defs/" + schema.name}
        if schema.nullable:
            return {"anyOf": [ref, {"type": "null"}]}
        return ref
    if isinstance(schema, Scalar):
        base = "string" if schema.kind == "bytes" else schema.kind
        out: dict = {"type": [base, "null"] if schema.nullable else base}
        if schema.kind == "bytes":
            out["contentEncoding"] = "base64"
        return out
    if isinstance(schema, ListOf):
        return {"items": type_json(schema.items), "type": ["array", "null"] if schema.nullable else "array"}
    if isinstance(schema, MapOf):
        return {
            "additionalProperties": type_json(schema.values),
            "type": ["object", "null"] if schema.nullable else "object",
        }
    raise TypeError(f"{type(schema).__name__} is not a type of this format")


def _named_json(named: NamedType) -> dict:
    if isinstance(named, Enum):
        return {"enum": sorted_utf16(named.values), "type": "string"}
    if isinstance(named, Struct):
        out: dict = {
            "additionalProperties": False,
            "properties": {item.name: type_json(item.schema) for item in named.fields},
            "type": "object",
        }
        required = sorted_utf16(item.name for item in named.fields if item.required)
        if required:
            out["required"] = required
        return out
    raise TypeError(f"{type(named).__name__} is not a named type")


def _error_json(declared: DeclaredError) -> dict:
    if declared.details is None:
        return {}
    return {"details": type_json(declared.details)}


def _param_json(param: Param) -> dict:
    out: dict = {"name": param.name, "schema": type_json(param.schema)}
    if param.has_default:
        out["default"] = freeze_json(param.default)
    return out


def _method_json(method: Method) -> dict:
    out: dict = {"name": method.name, "params": [_param_json(param) for param in method.params]}
    if method.result is not None:
        out["result"] = type_json(method.result)
    if method.errors:
        out["errors"] = sorted_utf16(method.errors)
    return out


def description_json(description: Description) -> dict:
    """The JSON value of a description, every empty member left out."""
    out: dict = {
        "format": FORMAT,
        "methods": [
            _method_json(method) for method in sorted(description.methods, key=lambda m: utf16_units(m.name))
        ],
        "name": description.name,
        "schemaVersion": SCHEMA_VERSION,
        "version": str(description.version),
    }
    if description.errors:
        out["errors"] = {name: _error_json(declared) for name, declared in description.errors.items()}
    if description.types:
        out["$defs"] = {name: _named_json(named) for name, named in description.types.items()}
    return out


def write(description: Description) -> bytes:
    """The exact bytes of ``description``: ``read(write(d)) == d``."""
    return render_document(description_json(description))
