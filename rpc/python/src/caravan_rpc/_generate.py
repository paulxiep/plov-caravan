"""Generate a typed Python caller from an interface description.

``generate(description, data, file_name)`` turns a description and the exact
bytes it was read from into the text of one Python module. It is pure: it
opens no file and reads no clock, environment or working directory, and the
text depends on the description alone (never on a mapping's order), so
generating twice gives the same bytes. ``python -m caravan_rpc.describe
generate`` writes the module and ships the description beside it.

The module begins with its docstring, ``import caravan_rpc as _caravan`` and
``if _caravan._generated.enter(globals()):``, and every declaration is under
that ``if``, one level in: the check runs the module from its source file,
whatever code Python loaded for it (:mod:`caravan_rpc._generated`). Under it,
in this order:

* the imports it uses;
* the interface's name, version and digest as the literals
  ``INTERFACE_NAME``, ``INTERFACE_VERSION`` and ``INTERFACE_DIGEST``;
* each named enum as an ``enum.Enum`` whose values are the wire values;
* each named struct as a ``typing.TypedDict`` keyed by the wire field names:
  a required field is a key of its type (``T`` or ``T | None``), an omittable
  field is ``NotRequired[T | None]``, so a value is the JSON object the wire
  carries and an absent field stays absent;
* when a type's lists and maps nest more than 32 deep (Python's parser
  refuses brackets nested 200 deep, and the format allows types nested
  about 250 deep), aliases ``_TYPE_<n> = list[...]``, one per list or map,
  innermost first; the annotation is the outermost alias, quoted in a
  struct field. An alias is the ``list[...]`` object itself, so the types
  seen at run time are the same as if written out;
* each declared error as a subclass of ``caravan_rpc.RpcDeclaredError``,
  parameterized with its details type (``None`` when it has none);
* the interface as a ``typing.Protocol`` marked ``@wagon(description=...)``,
  every method typed, parameters in their declared order with their
  defaults; a parameter without a default that follows one with a default is
  keyword-only. A default whose lists and objects nest more than 32 deep
  is not one literal (Python's parser refuses deep nesting): each list and
  object in it becomes a constant ``_DEFAULT_<n>``, innermost first, written
  before the interface, and the parameter's default is the last of them. The
  class also carries the three literals as
  ``__caravan_pin__``, which the SDK checks when the client is built;
* ``connect()``, the client of the interface, typed as the interface.

Names. A wire name that is a reserved word gains a trailing underscore. The
reserved words are Python's keywords and ``self``, the name of every
method's receiver: the method ``import`` is ``import_``, the parameter
``from`` is ``from_``, the parameter ``self`` is ``self_``, the type ``None``
is ``None_`` (a reserved word followed by underscores gains one more, so
``from_`` is ``from__`` and ``self_`` is ``self__``). A named type or declared error with the
interface's name gains one too. A class keeps its wire name as
``__name__``, and the SDK sends an escaped method or parameter under its wire
name. Struct fields need no escape: a struct whose field names are not all
plain identifiers is written in ``TypedDict``'s functional form. An enum
member is named after its value: each run of characters other than ASCII
letters and digits turned into ``_``, a leading or trailing ``_`` dropped,
upper case, ``V_`` in front of a name that would not start with a letter,
and ``_`` appended until it is unique (the values are taken in their sorted
order). Every other name is the wire name. In a class with a member named
like a builtin the module uses there (``str``, ``list``, ...), that builtin
is written ``_builtins.str``. The module's own names are ``connect``, the
three literals, and the imports, aliases and default constants spelled with a
leading underscore, none of which a wire type name can take.
"""

from __future__ import annotations

import base64
import dataclasses
import keyword
import re
from collections.abc import Mapping
from typing import Any

from ._description import (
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
    digest_of,
    write,
)
from ._pinned import PIN, escape

SUFFIX = ".interface.json"

_SCALARS = {
    "boolean": "bool",
    "integer": "int",
    "number": "float",
    "string": "str",
    "bytes": "bytes",
}
# Builtins the generated code names inside a class body, where a member of
# the same name would hide them.
_BUILTINS = frozenset({"bool", "int", "float", "str", "bytes", "list", "dict", "tuple"})
_IDENTIFIER = re.compile(r"[a-z][a-z0-9_]*\Z")
# The deepest a default is written as one literal; Python's parser refuses
# brackets nested 200 deep, and the format allows a default nested 255 deep.
_LITERAL_DEPTH = 32
# The deepest lists and maps nest in a type written as one expression; the
# same parser limit applies, and the format allows types nested about 250 deep.
_TYPE_DEPTH = 32


def _type_depth(schema: Type) -> int:
    """How deeply lists and maps nest in a type (a scalar or a reference is 0)."""
    if isinstance(schema, ListOf):
        return 1 + _type_depth(schema.items)
    if isinstance(schema, MapOf):
        return 1 + _type_depth(schema.values)
    return 0


def _is_container(value: Any) -> bool:
    return isinstance(value, (tuple, list, Mapping))


def _depth(value: Any) -> int:
    """How deeply lists and objects nest in a JSON value (a scalar is 0)."""
    if isinstance(value, Mapping):
        return 1 + max((_depth(item) for item in value.values()), default=0)
    if isinstance(value, (tuple, list)):
        return 1 + max((_depth(item) for item in value), default=0)
    return 0


def module_name(description: Description) -> str:
    """The generated module's name: the interface's name in snake case, then ``_caller``."""
    snake = re.sub(r"([A-Z]+)([A-Z][a-z])", r"\1_\2", description.name)
    snake = re.sub(r"([a-z0-9])([A-Z])", r"\1_\2", snake)
    return f"{snake.lower()}_caller"


def generate(description: Description, data: bytes, file_name: str) -> str:
    """The text of the caller module for ``description``, read from ``data``.

    ``data`` must be the exact bytes of ``description`` (its digest is the
    one written into the module), and ``file_name`` the bare name of the file
    shipped beside the module, ending in ``.interface.json``.
    """
    if write(description) != data:
        raise ValueError("the bytes given are not the exact form of the description")
    if (
        not file_name.endswith(SUFFIX)
        or len(file_name) == len(SUFFIX)
        or "/" in file_name
        or "\\" in file_name
    ):
        raise ValueError(f"{file_name!r}: give the bare name of a file ending in {SUFFIX!r}")
    return _Module(description, digest_of(data), file_name).text()


# --------------------------------------------------------------------------- #
# Literals
# --------------------------------------------------------------------------- #


def _string(text: str) -> str:
    """A Python string literal for ``text``, in ASCII, the same on every Python."""
    out = ['"']
    for char in text:
        code = ord(char)
        if char in "\"\\":
            out.append("\\" + char)
        elif 0x20 <= code < 0x7F:
            out.append(char)
        elif char == "\n":
            out.append("\\n")
        elif char == "\t":
            out.append("\\t")
        elif char == "\r":
            out.append("\\r")
        elif code < 0x100:
            out.append(f"\\x{code:02x}")
        elif code < 0x10000:
            out.append(f"\\u{code:04x}")
        else:
            out.append(f"\\U{code:08x}")
    out.append('"')
    return "".join(out)


def _bytes(value: bytes) -> str:
    out = ['b"']
    for code in value:
        char = chr(code)
        if char in "\"\\":
            out.append("\\" + char)
        elif 0x20 <= code < 0x7F:
            out.append(char)
        else:
            out.append(f"\\x{code:02x}")
    out.append('"')
    return "".join(out)


def _member_names(values: tuple[str, ...]) -> dict[str, str]:
    names: dict[str, str] = {}
    taken: set[str] = set()
    for value in sorted(values):
        name = re.sub(r"[^A-Za-z0-9]+", "_", value).strip("_").upper()
        if not name[:1].isalpha():
            name = "V_" + name
        while name in taken:
            name += "_"
        taken.add(name)
        names[value] = name
    return names


# --------------------------------------------------------------------------- #
# The module
# --------------------------------------------------------------------------- #


class _Module:
    def __init__(self, description: Description, digest: str, file_name: str) -> None:
        self.d = description
        self.digest = digest
        self.file_name = file_name
        self.interface = escape(description.name)
        taken = {self.interface}
        self.names: dict[str, str] = {}
        for wire in sorted(set(description.types) | set(description.errors)):
            name = escape(wire)
            while name in taken:
                name += "_"
            taken.add(name)
            self.names[wire] = name
        self.members = {
            wire: _member_names(named.values)
            for wire, named in description.types.items()
            if isinstance(named, Enum)
        }
        self.uses_builtins = False
        self._keyword_only = False
        self.escaped: list[str] = []
        self.steps: list[str] = []
        # Alias text to alias name, in the order written.
        self.aliases: dict[str, str] = {}

    # Types -------------------------------------------------------------------

    def annotation(self, schema: Type, hidden: frozenset[str] = frozenset()) -> str:
        """The annotation of ``schema``: one expression, or for one whose lists
        and maps nest deeper than ``_TYPE_DEPTH`` the name of its alias."""
        if _type_depth(schema) > _TYPE_DEPTH:
            return self._alias(schema)

        def builtin(name: str) -> str:
            if name in hidden:
                self.uses_builtins = True
                return f"_builtins.{name}"
            return name

        if isinstance(schema, Scalar):
            text = builtin(_SCALARS[schema.kind])
        elif isinstance(schema, ListOf):
            text = f"{builtin('list')}[{self.annotation(schema.items, hidden)}]"
        elif isinstance(schema, MapOf):
            text = f"{builtin('dict')}[{builtin('str')}, {self.annotation(schema.values, hidden)}]"
        elif isinstance(schema, Ref):
            text = self.names[schema.name]
        else:  # pragma: no cover - the model has no other type
            raise TypeError(f"not a type: {schema!r}")
        return f"{text} | None" if schema.nullable else text

    def _alias(self, schema: Type) -> str:
        """The name of a module-level alias of ``schema``, one per list or map
        level, innermost first; an alias of the same text is written once.

        Aliases are module-level, where no builtin is hidden, and plain
        assignments, so each alias is the ``list[...]`` object itself.
        """
        if isinstance(schema, ListOf):
            text = f"list[{self._alias(schema.items)}]"
        elif isinstance(schema, MapOf):
            text = f"dict[str, {self._alias(schema.values)}]"
        else:
            return self.annotation(schema)
        if schema.nullable:
            text += " | None"
        name = self.aliases.get(text)
        if name is None:
            name = f"_TYPE_{len(self.aliases)}"
            self.aliases[text] = name
        return name

    def default(self, value: Any, schema: Type) -> str:
        """A parameter's default: a literal, or for one nested deeper than
        ``_LITERAL_DEPTH`` the name of the last of the step constants."""
        if _depth(value) <= _LITERAL_DEPTH:
            return self.value(value, schema)
        return self._step(value, schema)

    def _step(self, value: Any, schema: Type) -> str:
        if not _is_container(value):
            return self.value(value, schema)
        text = self.value(value, schema, steps=True)
        name = f"_DEFAULT_{len(self.steps)}"
        annotation = self.annotation(dataclasses.replace(schema, nullable=False))
        self.steps.append(f"{name}: {annotation} = {text}")
        return name

    def value(self, value: Any, schema: Type, steps: bool = False) -> str:
        """A Python expression for the JSON ``value`` of type ``schema``.

        With ``steps``, each list or object inside it is written as a step
        constant of its own and named here.
        """
        if steps:
            child = self._step
        else:
            child = self.value
        if value is None:
            return "None"
        if isinstance(schema, Scalar):
            if schema.kind == "boolean":
                return "True" if value else "False"
            if schema.kind == "integer":
                return str(int(value))
            if schema.kind == "number":
                return repr(float(value))
            if schema.kind == "string":
                return _string(value)
            return _bytes(base64.b64decode(value, validate=True))
        if isinstance(schema, ListOf):
            return "[" + ", ".join(child(item, schema.items) for item in value) + "]"
        if isinstance(schema, MapOf):
            return self._object(value, lambda _key: schema.values, child)
        assert isinstance(schema, Ref)
        named = self.d.types[schema.name]
        if isinstance(named, Enum):
            return f"{self.names[schema.name]}.{self.members[schema.name][value]}"
        assert isinstance(named, Struct)

        def field_type(key: str) -> Type:
            found = named.field(key)
            assert found is not None
            return found.schema

        return self._object(value, field_type, child)

    def _object(self, value: Mapping[str, Any], type_of: Any, child: Any) -> str:
        items = [f"{_string(key)}: {child(value[key], type_of(key))}" for key in sorted(value)]
        return "{" + ", ".join(items) + "}"

    # Blocks ------------------------------------------------------------------

    def enum(self, wire: str, named: Enum) -> list[str]:
        name = self.names[wire]
        lines = [f"class {name}(_enum.Enum):"]
        for value in sorted(named.values):
            lines.append(f"    {self.members[wire][value]} = {_string(value)}")
        return lines + self.renamed(name, wire)

    def struct(self, wire: str, named: Struct) -> list[str]:
        name = self.names[wire]
        fields = sorted(named.fields, key=lambda f: f.name)

        # A field's type that names a named type or a type alias is quoted, so
        # a type or alias defined later (or the struct itself) can be named;
        # NotRequired stays outside the quotes, where TypedDict sees it when
        # the class is created.
        def field_type(field: Any, hidden: frozenset[str]) -> str:
            text = self.annotation(field.schema, hidden)
            if _names_a_type(field.schema) or _type_depth(field.schema) > _TYPE_DEPTH:
                text = f'"{text}"'
            return text if field.required else f"_typing.NotRequired[{text}]"

        if all(_IDENTIFIER.match(f.name) and not keyword.iskeyword(f.name.rstrip("_")) for f in fields):
            hidden = frozenset(f.name for f in fields) & _BUILTINS
            lines = [f"class {name}(_typing.TypedDict):"]
            lines += [f"    {f.name}: {field_type(f, hidden)}" for f in fields] or ["    pass"]
        else:
            lines = [f"{name} = _typing.TypedDict(", f"    {_string(name)},", "    {"]
            lines += [f"        {_string(f.name)}: {field_type(f, frozenset())}," for f in fields]
            lines += ["    },", ")"]
        return lines + self.renamed(name, wire)

    def error(self, wire: str) -> list[str]:
        name = self.names[wire]
        details = self.d.errors[wire].details
        argument = "None" if details is None else self.annotation(details)
        lines = [f"class {name}(_caravan.RpcDeclaredError[{argument}]):", "    pass"]
        return lines + self.renamed(name, wire)

    def renamed(self, name: str, wire: str) -> list[str]:
        if name == wire:
            return []
        self.escaped.append(f"the class ``{name}`` is ``{wire}``")
        return ["", "", f"{name}.__name__ = {_string(wire)}"]

    def method(self, method: Method, hidden: frozenset[str]) -> list[str]:
        name = escape(method.name)
        if name != method.name:
            self.escaped.append(f"the method ``{name}`` is ``{method.name}``")
        lines = []
        if method.errors:
            listed = ", ".join(self.names[e] for e in sorted(method.errors))
            lines.append(f"    @_caravan.raises({listed})")
        result = "None" if method.result is None else self.annotation(method.result, hidden)
        if not method.params:
            return lines + [f"    def {name}(self) -> {result}: ..."]
        lines += [f"    def {name}(", "        self,"]
        defaulted = False
        for param in method.params:
            lines += self.param(method, param, hidden, defaulted)
            defaulted = defaulted or param.has_default
        return lines + [f"    ) -> {result}: ..."]

    def param(self, method: Method, param: Param, hidden: frozenset[str], defaulted: bool) -> list[str]:
        name = escape(param.name)
        if name != param.name:
            self.escaped.append(f"the parameter ``{name}`` of ``{escape(method.name)}`` is ``{param.name}``")
        lines = []
        if defaulted and not param.has_default and not self._keyword_only:
            self._keyword_only = True
            lines.append("        *,")
        text = f"        {name}: {self.annotation(param.schema, hidden)}"
        if param.has_default:
            default = self.default(param.default, param.schema)
            text += f" = {default},"
            if default[:1] in "[{":
                text += "  # noqa: B006"
        else:
            text += ","
        return lines + [text]

    def protocol(self) -> list[str]:
        methods = sorted(self.d.methods, key=lambda m: m.name)
        hidden = frozenset(escape(m.name) for m in methods) & _BUILTINS
        tuple_ = "_builtins.tuple" if "tuple" in hidden else "tuple"
        str_ = "_builtins.str" if "str" in hidden else "str"
        if hidden & {"tuple", "str"}:
            self.uses_builtins = True
        name = self.interface
        marker = f"description={_string(self.file_name)}"
        lines = [] if name != self.d.name else [f"@_caravan.wagon({marker})"]
        lines += [
            f"class {name}(_typing.Protocol):",
            f"    {PIN}: _typing.ClassVar[{tuple_}[{str_}, {str_}, {str_}]] = (",
            "        INTERFACE_NAME,",
            "        INTERFACE_VERSION,",
            "        INTERFACE_DIGEST,",
            "    )",
        ]
        for method in methods:
            self._keyword_only = False
            lines.append("")
            lines += self.method(method, hidden)
        if name != self.d.name:
            lines += self.renamed(name, self.d.name)
            lines.append(f"_caravan.wagon({marker})({name})")
        return lines

    def connect(self) -> list[str]:
        name = self.interface
        return [
            "def connect(",
            "    *,",
            "    url: str | None = None,",
            "    token: str | None = None,",
            "    timeout: float | None = None,",
            f") -> {name}:",
            f'    """The client of ``{self.d.identity}``: ``caravan_rpc.client({name})``, typed as ``{name}``."""',
            f"    return _typing.cast({name}, _caravan.client({name}, url=url, token=token, timeout=timeout))",
        ]

    # Assembly ----------------------------------------------------------------

    def text(self) -> str:
        blocks: list[list[str]] = []
        types = self.d.types
        enums = sorted(w for w in types if isinstance(types[w], Enum))
        structs = sorted(w for w in types if isinstance(types[w], Struct))
        blocks += [self.enum(w, _as(types[w], Enum)) for w in enums]
        blocks += [self.struct(w, _as(types[w], Struct)) for w in structs]
        errors = [self.error(w) for w in sorted(self.d.errors)]
        protocol = self.protocol()
        if self.aliases:
            # Types nested too deeply for one expression, built in steps after
            # the named types they may name and before their first unquoted use.
            blocks.append([f"{name} = {text}" for text, name in self.aliases.items()])
        blocks += errors
        if self.steps:
            # Defaults nested too deeply for one literal, built in steps.
            blocks.append(self.steps)
        blocks.append(protocol)
        blocks.append(self.connect())

        imports = []
        if self.uses_builtins:
            imports.append("import builtins as _builtins")
        if enums:
            imports.append("import enum as _enum")
        imports.append("import typing as _typing")

        head = [
            '"""Typed caller of the ``' + self.d.name + "`` interface, version " + str(self.d.version) + ".",
            "",
            "Generated by ``python -m caravan_rpc.describe generate`` from the description",
            "shipped beside this module; do not edit it. To call another version, generate",
            "again from that version's description. ``connect()`` gives the client.",
        ]
        if self.escaped:
            head += ["", "Names escaped from reserved words or from another generated name:", ""]
            head += [f"* {entry}" for entry in self.escaped]
        # Every declaration is under the entry check, which runs the module from
        # its source file whatever code Python loaded for it (see _generated).
        head += ['"""', "", "import caravan_rpc as _caravan", "", "if _caravan._generated.enter(globals()):"]
        body = [
            *imports,
            "",
            f"INTERFACE_NAME: _typing.Final = {_string(self.d.name)}",
            f"INTERFACE_VERSION: _typing.Final = {_string(str(self.d.version))}",
            f"INTERFACE_DIGEST: _typing.Final = {_string(self.digest)}",
        ]
        for block in blocks:
            body += ["", *block]
        # One level in. No line of the body lies inside a string that spans
        # lines: every literal the generator writes is on one line.
        lines = head + [("    " + line) if line else "" for line in body]
        return "\n".join(lines) + "\n"


def _names_a_type(schema: Type) -> bool:
    if isinstance(schema, ListOf):
        return _names_a_type(schema.items)
    if isinstance(schema, MapOf):
        return _names_a_type(schema.values)
    return isinstance(schema, Ref)


def _as[T](named: NamedType, kind: type[T]) -> T:
    assert isinstance(named, kind)
    return named
