"""Step 4 of reading: the meaning (``wire/interface.md`` §3, §4, §7, §12, §13).

References, declared errors, unused entries, names, the cycle rule and
defaults, judged on the model. Only the rule name is binding here; the
position points at the value that states the fault.
"""

from __future__ import annotations

import base64
import binascii
import re
from collections.abc import Iterator

from . import _diagnostic as d
from ._model import (
    MAX_SAFE_INTEGER,
    Description,
    Enum,
    JsonObject,
    ListOf,
    MapOf,
    Ref,
    Scalar,
    Struct,
    Type,
)
from ._structure import Located
from ._text import camel_case, spell_string

_BASE64_RE = re.compile(r"(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?", re.ASCII)


def is_padded_base64(text: str) -> bool:
    """Padded standard base64, in its one spelling (unused low bits of the last digit zero)."""
    if _BASE64_RE.fullmatch(text) is None:
        return False
    try:
        decoded = base64.b64decode(text, validate=True)
    except (binascii.Error, ValueError):
        return False
    return base64.b64encode(decoded).decode("ascii") == text


def is_nullable(schema: Type) -> bool:
    return schema.nullable


def references(schema: Type) -> Iterator[Ref]:
    """Every reference a type holds directly (through lists and maps, not through named types)."""
    if isinstance(schema, Ref):
        yield schema
    elif isinstance(schema, ListOf):
        yield from references(schema.items)
    elif isinstance(schema, MapOf):
        yield from references(schema.values)


def _types_of_description(description: Description) -> Iterator[Type]:
    """Every type the description states, in methods, declared errors and named types."""
    for method in description.methods:
        for param in method.params:
            yield param.schema
        if method.result is not None:
            yield method.result
    for declared in description.errors.values():
        if declared.details is not None:
            yield declared.details
    for named in description.types.values():
        if isinstance(named, Struct):
            for item in named.fields:
                yield item.schema


class _Checker:
    def __init__(self, located: Located) -> None:
        self.located = located
        self.description = located.description
        self.data = located.data

    def fail(self, value: object, rule: str, expected: str, message: str) -> d.Diagnostic:
        return d.at(self.data, self.located.offset(value), rule, expected, message)

    def run(self) -> None:
        self.duplicate_names()
        self.dangling()
        self.struct_fields()
        self.camel_collisions()
        self.required_cycles()
        self.unused()
        self.defaults()

    # ----- names ----------------------------------------------------------- #

    def duplicate_names(self) -> None:
        desc = self.description
        seen: set[str] = set()
        for method in desc.methods:
            if method.name in seen:
                raise self.fail(
                    method, d.DUPLICATE_NAME, "a unique method name", f"two methods are called {method.name}; rename one"
                )
            seen.add(method.name)
        for method in desc.methods:
            names: set[str] = set()
            for param in method.params:
                if param.name in names:
                    raise self.fail(
                        param,
                        d.DUPLICATE_NAME,
                        "a unique parameter name",
                        f"method {method.name} has two parameters called {param.name}; rename one",
                    )
                names.add(param.name)
        for name in desc.errors:
            if name in desc.types:
                raise self.fail(
                    desc.errors[name],
                    d.DUPLICATE_NAME,
                    "a name that is not a named type",
                    f"{name} is both a declared error and a named type; rename one",
                )

    def camel_collisions(self) -> None:
        desc = self.description

        def check(values, what: str) -> None:
            forms: dict[str, str] = {}
            for value in values:
                form = camel_case(value.name)
                if form in forms:
                    raise self.fail(
                        value,
                        d.CAMEL_COLLISION,
                        f"a name whose camelCase form is not {form}",
                        f"{what} {forms[form]} and {value.name} have one camelCase form, {form}; rename one",
                    )
                forms[form] = value.name

        check(desc.methods, "methods")
        for method in desc.methods:
            check(method.params, f"parameters of method {method.name}:")
        for name, named in desc.types.items():
            if isinstance(named, Struct):
                check(named.fields, f"fields of struct {name}:")

    # ----- references ------------------------------------------------------ #

    def dangling(self) -> None:
        desc = self.description
        for schema in _types_of_description(desc):
            for ref in references(schema):
                if ref.name not in desc.types:
                    raise self.fail(
                        ref,
                        d.DANGLING_REFERENCE,
                        "the name of a $defs entry",
                        f'"#/$defs/{ref.name}" names no entry of "$defs"; declare {ref.name} or correct the reference',
                    )
        for method in desc.methods:
            for error in method.errors:
                if error not in desc.errors:
                    raise self.fail(
                        method,
                        d.DANGLING_ERROR,
                        "the name of a declared error",
                        f'method {method.name} lists {error}, which "errors" does not declare; declare it or remove it',
                    )

    def struct_fields(self) -> None:
        for struct_name, entry, offset in self.located.unknown_required:
            raise d.at(
                self.data,
                offset,
                d.UNKNOWN_REQUIRED,
                "a field of the struct",
                f'"required" of struct {struct_name} lists {spell_string(entry)}, which it has no field for; '
                "remove it or add the field",
            )
        for name, named in self.description.types.items():
            if not isinstance(named, Struct):
                continue
            for item in named.fields:
                if not item.required and not is_nullable(item.schema):
                    raise self.fail(
                        item,
                        d.OMITTABLE_NOT_NULLABLE,
                        "a nullable type",
                        f'field {item.name} of struct {name} may be left out, so its type must be nullable; '
                        'make it nullable or list it in "required"',
                    )

    def required_cycles(self) -> None:
        """A cycle of required, non-null struct references has no finite value."""
        types = self.description.types
        edges: dict[str, list[str]] = {}
        for name, named in types.items():
            if isinstance(named, Struct):
                edges[name] = [
                    item.schema.name
                    for item in named.fields
                    if item.required
                    and isinstance(item.schema, Ref)
                    and not item.schema.nullable
                    and isinstance(types.get(item.schema.name), Struct)
                ]
        state: dict[str, int] = {}  # 1 on the current path, 2 done

        def visit(name: str, path: list[str]) -> None:
            state[name] = 1
            path.append(name)
            for target in edges.get(name, ()):
                if state.get(target) == 1:
                    cycle = path[path.index(target) :] + [target]
                    raise d.at(
                        self.data,
                        self.located.offset(types[target]),
                        d.REQUIRED_CYCLE,
                        "a list, a map or a nullable reference in the cycle",
                        f"{' -> '.join(cycle)} is a cycle of required, non-null fields, so it has no finite value; "
                        "make one field nullable or a list",
                    )
                if state.get(target) is None:
                    visit(target, path)
            path.pop()
            state[name] = 2

        for name in edges:
            if state.get(name) is None:
                visit(name, [])

    def unused(self) -> None:
        desc = self.description
        reached: set[str] = set()
        pending: list[Type] = []
        for method in desc.methods:
            pending.extend(param.schema for param in method.params)
            if method.result is not None:
                pending.append(method.result)
        for declared in desc.errors.values():
            if declared.details is not None:
                pending.append(declared.details)
        while pending:
            for ref in references(pending.pop()):
                if ref.name in reached or ref.name not in desc.types:
                    continue
                reached.add(ref.name)
                named = desc.types[ref.name]
                if isinstance(named, Struct):
                    pending.extend(item.schema for item in named.fields)
        for name, named in desc.types.items():
            if name not in reached:
                raise self.fail(
                    named,
                    d.UNUSED_TYPE,
                    f"no {spell_string(name)}",
                    f"named type {name} is used by no method or declared error; remove it",
                )
        listed = {error for method in desc.methods for error in method.errors}
        for name, declared in desc.errors.items():
            if name not in listed:
                raise self.fail(
                    declared,
                    d.UNUSED_ERROR,
                    f"no {spell_string(name)}",
                    f"declared error {name} is listed by no method; remove it or list it",
                )

    # ----- defaults -------------------------------------------------------- #

    def defaults(self) -> None:
        for method in self.description.methods:
            for param in method.params:
                if not param.has_default:
                    continue
                problem = self.invalid(param.default, param.schema)
                if problem is not None:
                    raise d.at(
                        self.data,
                        self.located.default_offsets.get(id(param), self.located.offset(param)),
                        d.DEFAULT_INVALID,
                        "a value of the parameter's type",
                        f"the default of parameter {param.name} of method {method.name} is {problem}; "
                        "give a value of the parameter's type",
                    )

    def invalid(self, value: object, schema: Type) -> str | None:
        """Why ``value`` is not a value of ``schema``, or ``None`` when it is."""
        if value is None:
            return None if schema.nullable else "null, which the type does not allow"
        if isinstance(schema, Scalar):
            kind = schema.kind
            if kind == "boolean":
                return None if isinstance(value, bool) else "not a boolean"
            if kind in ("integer", "number"):
                if isinstance(value, bool) or not isinstance(value, (int, float)):
                    return f"not {'an integer' if kind == 'integer' else 'a number'}"
                if kind == "integer":
                    if not isinstance(value, int):
                        return "not a whole number"
                    if abs(value) > MAX_SAFE_INTEGER:
                        return "an integer outside ±9007199254740991"
                return None
            if not isinstance(value, str):
                return "not a string"
            if kind == "bytes" and not is_padded_base64(value):
                return "not padded standard base64"
            return None
        if isinstance(schema, ListOf):
            if not isinstance(value, tuple):
                return "not a list"
            for item in value:
                problem = self.invalid(item, schema.items)
                if problem is not None:
                    return f"a list holding a value that is {problem}"
            return None
        if isinstance(schema, MapOf):
            if not isinstance(value, JsonObject):
                return "not an object"
            for key, item in value.items():
                problem = self.invalid(item, schema.values)
                if problem is not None:
                    return f"a map whose value {spell_string(key)} is {problem}"
            return None
        named = self.description.types.get(schema.name)
        if isinstance(named, Enum):
            if not isinstance(value, str) or value not in named.values:
                return f"not a value of enum {schema.name}"
            return None
        if isinstance(named, Struct):
            if not isinstance(value, JsonObject):
                return f"not an object of struct {schema.name}"
            for key in value:
                if named.field(key) is None:
                    return f"a {schema.name} with an unknown field {spell_string(key)}"
            for item in named.fields:
                if item.name not in value:
                    if item.required:
                        return f"a {schema.name} without its required field {item.name}"
                    continue
                problem = self.invalid(value[item.name], item.schema)
                if problem is not None:
                    return f"a {schema.name} whose field {item.name} is {problem}"
            return None
        return f"a value of {schema.name}, which names no named type"


def check_meaning(located: Located) -> None:
    """Step 4: raise the ``Diagnostic`` of a meaning fault, if any."""
    _Checker(located).run()
