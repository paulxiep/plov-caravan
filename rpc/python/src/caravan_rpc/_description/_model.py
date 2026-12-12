"""Immutable values for an interface description (``wire/interface.md`` §3, §4, §8).

A description holds its named types by name; a reference stays a name and is
never expanded, so a type that contains itself is an ordinary value here.
Sets of the format (methods, a method's errors, enum values, struct fields,
the declared errors and the named types) are held in one canonical order, so
two descriptions that state the same interface are equal and hash alike.
"""

from __future__ import annotations

import math
import re
from collections.abc import Iterator, Mapping
from dataclasses import dataclass, field
from functools import cached_property
from typing import Any

from ._text import sorted_utf16, utf16_units

MAX_SAFE_INTEGER = 2**53 - 1

FORMAT = "build.caravanserai.interface"
SCHEMA_VERSION = "0.1.0"

_COMPONENT = r"(0|[1-9][0-9]*)"
_VERSION_RE = re.compile(rf"{_COMPONENT}\.{_COMPONENT}\.{_COMPONENT}", re.ASCII)
_TYPE_NAME_RE = re.compile(r"[A-Z][A-Za-z0-9]*", re.ASCII)
_MEMBER_NAME_RE = re.compile(r"[a-z][a-z0-9_]*", re.ASCII)


def is_type_name(text: str) -> bool:
    """Whether ``text`` is an interface, declared-error or named-type name (``^[A-Z][A-Za-z0-9]*$``)."""
    return _TYPE_NAME_RE.fullmatch(text) is not None


def is_member_name(text: str) -> bool:
    """Whether ``text`` is a method, parameter or struct-field name (``^[a-z][a-z0-9_]*$``)."""
    return _MEMBER_NAME_RE.fullmatch(text) is not None


# --------------------------------------------------------------------------- #
# Versions and identity                                                        #
# --------------------------------------------------------------------------- #


@dataclass(frozen=True, order=True)
class Version:
    """An interface version ``M.n.p`` (``wire/interface.md`` §8).

    Three components of ASCII digits, no leading zero on a component of more
    than one digit, each at most 9007199254740991. Ordered by component.
    """

    major: int
    minor: int
    patch: int

    def __post_init__(self) -> None:
        for component in (self.major, self.minor, self.patch):
            if isinstance(component, bool) or not isinstance(component, int):
                raise TypeError("a version component is an int")
            if not 0 <= component <= MAX_SAFE_INTEGER:
                raise ValueError(f"a version component lies within 0..{MAX_SAFE_INTEGER}, not {component}")

    @classmethod
    def parse(cls, text: str) -> Version:
        """Parse ``M.n.p``; raises ``ValueError`` for anything the grammar does not accept."""
        if not isinstance(text, str):
            raise ValueError(f"a version is a string, not {type(text).__name__}")
        match = _VERSION_RE.fullmatch(text)
        if match is None:
            raise ValueError(
                f"{text!r} is not a version: three components of ASCII digits separated by '.', "
                "with no leading zero on a component of more than one digit"
            )
        bound = f"{text!r} is not a version: each component is at most {MAX_SAFE_INTEGER}"
        components = match.groups()
        # A component longer than the bound's 16 digits is refused before it is converted.
        if any(len(component) > 16 for component in components):
            raise ValueError(bound)
        try:
            return cls(*(int(component) for component in components))
        except ValueError:
            raise ValueError(bound) from None

    def serves(self, caller: Version) -> bool:
        """Whether a provider at this version serves a caller built at ``caller``.

        Same major, and the caller's minor not above this one; the patch is ignored.
        """
        return self.major == caller.major and caller.minor <= self.minor

    def __str__(self) -> str:
        return f"{self.major}.{self.minor}.{self.patch}"


def parse_version(text: str) -> Version:
    """``Version.parse``: the one version grammar, for a description file and for a header."""
    return Version.parse(text)


@dataclass(frozen=True)
class Identity:
    """``<name>@<M.n.p>``, the identity of a described interface."""

    name: str
    version: Version

    @classmethod
    def parse(cls, text: str) -> Identity:
        """Parse ``<Name>@<M.n.p>``; raises ``ValueError`` otherwise."""
        name, sep, version = text.partition("@")
        if not sep or not is_type_name(name):
            raise ValueError(f"{text!r} is not an identity <Name>@<M.n.p>")
        return cls(name, Version.parse(version))

    def __str__(self) -> str:
        return f"{self.name}@{self.version}"


# --------------------------------------------------------------------------- #
# JSON values (parameter defaults)                                             #
# --------------------------------------------------------------------------- #


class JsonObject(Mapping[str, Any]):
    """An immutable, hashable JSON object: string keys, frozen JSON values."""

    __slots__ = ("_items", "_hash")

    def __init__(self, items: Mapping[str, Any] | None = None) -> None:
        frozen: dict[str, Any] = {}
        for key, value in (items or {}).items():
            if not isinstance(key, str):
                raise TypeError(f"a JSON object key is a string, not {type(key).__name__}")
            frozen[key] = freeze_json(value)
        self._items = {key: frozen[key] for key in sorted_utf16(frozen)}
        self._hash: int | None = None

    def __getitem__(self, key: str) -> Any:
        return self._items[key]

    def __iter__(self) -> Iterator[str]:
        return iter(self._items)

    def __len__(self) -> int:
        return len(self._items)

    def __eq__(self, other: object) -> bool:
        if isinstance(other, JsonObject):
            return json_key(self) == json_key(other)
        if isinstance(other, Mapping):
            return dict(self._items) == dict(other)
        return NotImplemented

    def __hash__(self) -> int:
        if self._hash is None:
            self._hash = hash(json_key(self))
        return self._hash

    def __repr__(self) -> str:
        return f"JsonObject({self._items!r})"


JsonValue = None | bool | int | float | str | tuple | JsonObject


def freeze_json(value: Any) -> JsonValue:
    """``value`` as a frozen JSON value: a list becomes a tuple and a mapping a ``JsonObject``.

    A number that is a whole double becomes an ``int`` (``3.0`` is ``3``, and
    ``-0.0`` is ``0``: the format spells them alike); other numbers stay floats.
    """
    if value is None or isinstance(value, (bool, str)):
        return value
    if isinstance(value, int):
        return value
    if isinstance(value, float):
        if not math.isfinite(value):
            raise ValueError(f"{value!r} is not a JSON number")
        if value.is_integer():
            return int(value)
        return value
    if isinstance(value, JsonObject):
        return value
    if isinstance(value, Mapping):
        return JsonObject(value)
    if isinstance(value, (list, tuple)):
        return tuple(freeze_json(item) for item in value)
    raise TypeError(f"{type(value).__name__} is not a JSON value")


def json_key(value: JsonValue) -> tuple:
    """A key equal for two JSON values exactly when the format spells them alike.

    Unlike Python's ``==``, it tells ``true`` from ``1`` and ``1`` from ``"1"``.
    """
    if value is None:
        return ("null",)
    if isinstance(value, bool):
        return ("boolean", value)
    if isinstance(value, (int, float)):
        return ("number", float(value))
    if isinstance(value, str):
        return ("string", utf16_units(value))
    if isinstance(value, tuple):
        return ("array", tuple(json_key(item) for item in value))
    if isinstance(value, JsonObject):
        return ("object", tuple((utf16_units(key), json_key(item)) for key, item in value.items()))
    raise TypeError(f"{type(value).__name__} is not a frozen JSON value")


class _NoDefault:
    """The marker of a parameter that has no default."""

    __slots__ = ()
    _instance: _NoDefault | None = None

    def __new__(cls) -> _NoDefault:
        if cls._instance is None:
            cls._instance = super().__new__(cls)
        return cls._instance

    def __repr__(self) -> str:
        return "NO_DEFAULT"

    def __reduce__(self) -> str:
        return "NO_DEFAULT"


NO_DEFAULT = _NoDefault()


# --------------------------------------------------------------------------- #
# Types                                                                        #
# --------------------------------------------------------------------------- #

SCALAR_KINDS = ("boolean", "integer", "number", "string", "bytes")


@dataclass(frozen=True)
class Scalar:
    """``boolean``, ``integer``, ``number``, ``string`` or ``bytes`` (a base64 string), maybe nullable."""

    kind: str
    nullable: bool = False

    def __post_init__(self) -> None:
        if self.kind not in SCALAR_KINDS:
            raise ValueError(f"a scalar kind is one of {SCALAR_KINDS}, not {self.kind!r}")


@dataclass(frozen=True)
class ListOf:
    """A list of ``items``, maybe nullable."""

    items: Type
    nullable: bool = False


@dataclass(frozen=True)
class MapOf:
    """A map with string keys and ``values``, maybe nullable."""

    values: Type
    nullable: bool = False


@dataclass(frozen=True)
class Ref:
    """A reference, by name, to a named type in ``Description.types``, maybe nullable."""

    name: str
    nullable: bool = False


Type = Scalar | ListOf | MapOf | Ref


@dataclass(frozen=True)
class Field:
    """A struct field. ``required`` false means omittable, which the format requires to be nullable."""

    name: str
    schema: Type
    required: bool = True


@dataclass(frozen=True)
class Struct:
    """A closed struct; its fields are held sorted by name."""

    fields: tuple[Field, ...] = ()

    def __post_init__(self) -> None:
        object.__setattr__(self, "fields", tuple(sorted(self.fields, key=lambda f: utf16_units(f.name))))

    def field(self, name: str) -> Field | None:
        """The field called ``name``, if any."""
        for item in self.fields:
            if item.name == name:
                return item
        return None


@dataclass(frozen=True)
class Enum:
    """A string enum; its values are held sorted."""

    values: tuple[str, ...]

    def __post_init__(self) -> None:
        object.__setattr__(self, "values", tuple(sorted_utf16(self.values)))


NamedType = Struct | Enum


@dataclass(frozen=True)
class DeclaredError:
    """A declared error, with or without a ``details`` type (never nullable)."""

    details: Type | None = None


@dataclass(frozen=True)
class Param:
    """A parameter. ``default`` is a JSON value, or ``NO_DEFAULT`` when the parameter is required."""

    name: str
    schema: Type
    default: Any = field(default=NO_DEFAULT, compare=False)
    _default_key: tuple | None = field(init=False, repr=False, compare=True, default=None)

    def __post_init__(self) -> None:
        if self.default is NO_DEFAULT:
            return
        frozen = freeze_json(self.default)
        object.__setattr__(self, "default", frozen)
        object.__setattr__(self, "_default_key", json_key(frozen))

    @property
    def has_default(self) -> bool:
        """Whether a caller may leave the parameter out."""
        return self.default is not NO_DEFAULT


@dataclass(frozen=True)
class Method:
    """A method: parameters in declared order, a result (``None`` returns nothing), the errors it lists."""

    name: str
    params: tuple[Param, ...] = ()
    result: Type | None = None
    errors: tuple[str, ...] = ()

    def __post_init__(self) -> None:
        object.__setattr__(self, "params", tuple(self.params))
        object.__setattr__(self, "errors", tuple(sorted_utf16(self.errors)))


class FrozenMap(Mapping[str, Any]):
    """An immutable, hashable mapping from names, iterated in UTF-16 order."""

    __slots__ = ("_items", "_hash")

    def __init__(self, items: Mapping[str, Any] | None = None) -> None:
        source = dict(items or {})
        self._items = {key: source[key] for key in sorted_utf16(source)}
        self._hash: int | None = None

    def __getitem__(self, key: str) -> Any:
        return self._items[key]

    def __iter__(self) -> Iterator[str]:
        return iter(self._items)

    def __len__(self) -> int:
        return len(self._items)

    def __eq__(self, other: object) -> bool:
        if isinstance(other, Mapping):
            return self._items == dict(other)
        return NotImplemented

    def __hash__(self) -> int:
        if self._hash is None:
            self._hash = hash(tuple(self._items.items()))
        return self._hash

    def __repr__(self) -> str:
        return f"FrozenMap({self._items!r})"


@dataclass(frozen=True)
class Description:
    """One interface description: what a file states, held by meaning.

    ``digest`` and ``identity`` follow from the content; ``write`` gives the
    exact bytes and ``read`` the reverse.
    """

    name: str
    version: Version
    methods: tuple[Method, ...] = ()
    errors: Mapping[str, DeclaredError] = field(default_factory=FrozenMap)
    types: Mapping[str, NamedType] = field(default_factory=FrozenMap)

    def __post_init__(self) -> None:
        object.__setattr__(self, "methods", tuple(sorted(self.methods, key=lambda m: utf16_units(m.name))))
        object.__setattr__(self, "errors", FrozenMap(self.errors))
        object.__setattr__(self, "types", FrozenMap(self.types))

    @property
    def identity(self) -> Identity:
        """``<name>@<version>``."""
        return Identity(self.name, self.version)

    def method(self, name: str) -> Method | None:
        """The method called ``name``, if any."""
        for item in self.methods:
            if item.name == name:
                return item
        return None

    @cached_property
    def digest(self) -> str:
        """``sha256:`` and the SHA-256 of the exact bytes, which are the bytes of any file that states it."""
        from ._writer import digest_of, write

        return digest_of(write(self))
