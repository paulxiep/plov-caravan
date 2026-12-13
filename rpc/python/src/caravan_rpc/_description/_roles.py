"""What a value is by its position in the file (``wire/interface.md`` §12).

A reader knows, before it checks structure, which lists are sorted, which
members are left out when empty and where the two fixed pairs are: each is
decided by the path from the top-level object, not by the value's shape.
"""

from __future__ import annotations

import enum


class Role(enum.Enum):
    OTHER = "other"  # a position this format does not define
    ROOT = "root"  # the top-level object
    METHODS = "methods"  # the top-level "methods"
    METHOD = "method"  # one method
    METHOD_ERRORS = "method-errors"  # a method's "errors"
    PARAMS = "params"  # a method's "params"
    PARAM = "param"  # one parameter
    DEFAULT = "default"  # a parameter's "default" and everything in it: data
    DEFS = "defs"  # the top-level "$defs"
    DEF = "def"  # one "$defs" entry
    DEF_REQUIRED = "def-required"  # "required" in a "$defs" entry
    DEF_ENUM = "def-enum"  # "enum" in a "$defs" entry
    ERRORS = "errors"  # the top-level "errors"
    ERROR = "error"  # one declared error
    TYPE = "type"  # a type: a schema, a result, details, items, a map's values, a field
    PROPERTIES = "properties"  # a struct's "properties", keyed by field name
    TYPE_KEYWORD = "type-keyword"  # the "type" member of a type or of a "$defs" entry
    ANY_OF = "any-of"  # the "anyOf" member of a type

    def member(self, key: str) -> Role:
        """The role of the value of member ``key`` of an object in this role."""
        return _MEMBERS.get(self, {}).get(key, _ALL_MEMBERS.get(self, Role.OTHER))

    def element(self) -> Role:
        """The role of an element of a list in this role."""
        return _ELEMENTS.get(self, Role.OTHER)

    @property
    def sorted_strings(self) -> bool:
        """A sorted list of strings, in which two equal entries are refused."""
        return self in (Role.METHOD_ERRORS, Role.DEF_REQUIRED, Role.DEF_ENUM)

    @property
    def sorted_list(self) -> bool:
        """A list the accepted form sorts: the methods by name, or a sorted list of strings."""
        return self is Role.METHODS or self.sorted_strings

    def omitted_when_empty(self, key: str) -> str | None:
        """For a member left out when empty, the kind of its empty value (``object`` or ``array``)."""
        if self is Role.ROOT and key in ("errors", "$defs"):
            return "object"
        if (self is Role.METHOD and key == "errors") or (self is Role.DEF and key == "required"):
            return "array"
        return None

    @property
    def pair(self) -> bool:
        """One of the two fixed pairs: a nullable ``type`` list, or a nullable reference's ``anyOf``."""
        return self in (Role.TYPE_KEYWORD, Role.ANY_OF)


_MEMBERS: dict[Role, dict[str, Role]] = {
    Role.ROOT: {"methods": Role.METHODS, "$defs": Role.DEFS, "errors": Role.ERRORS},
    Role.METHOD: {"errors": Role.METHOD_ERRORS, "params": Role.PARAMS, "result": Role.TYPE},
    Role.PARAM: {"default": Role.DEFAULT, "schema": Role.TYPE},
    Role.DEF: {
        "required": Role.DEF_REQUIRED,
        "enum": Role.DEF_ENUM,
        "properties": Role.PROPERTIES,
        "type": Role.TYPE_KEYWORD,
    },
    Role.ERROR: {"details": Role.TYPE},
    Role.TYPE: {
        "items": Role.TYPE,
        "additionalProperties": Role.TYPE,
        "anyOf": Role.ANY_OF,
        "properties": Role.PROPERTIES,
        "type": Role.TYPE_KEYWORD,
    },
}

# Roles whose every member has one role, whatever its key.
_ALL_MEMBERS: dict[Role, Role] = {
    Role.DEFAULT: Role.DEFAULT,
    Role.DEFS: Role.DEF,
    Role.ERRORS: Role.ERROR,
    Role.PROPERTIES: Role.TYPE,
}

_ELEMENTS: dict[Role, Role] = {
    Role.METHODS: Role.METHOD,
    Role.PARAMS: Role.PARAM,
    Role.ANY_OF: Role.TYPE,
    Role.DEFAULT: Role.DEFAULT,
}
