"""Step 3 of reading: the structure (``wire/interface.md`` §3, §4, §12, §13; ``schema/interface.json``).

Turns the JSON value of a file already in the accepted form into the model,
refusing with the step's rules what ``schema/interface.json`` refuses, the
version grammar in full included. What only the meaning check can judge (a
``required`` entry naming no field, where each value sits) is kept beside the
model for step 4.
"""

from __future__ import annotations

from dataclasses import dataclass, field

from . import _diagnostic as d
from ._json import ARRAY, LITERAL, NUMBER, OBJECT, STRING, Node
from ._model import (
    FORMAT,
    NO_DEFAULT,
    SCHEMA_VERSION,
    DeclaredError,
    Description,
    Enum,
    Field,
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
)
from ._text import spell_string

_REF_PREFIX = "#/$defs/"

_TOP_MEMBERS = ("$defs", "errors", "format", "methods", "name", "schemaVersion", "version")
_METHOD_MEMBERS = ("errors", "name", "params", "result")
_PARAM_MEMBERS = ("default", "name", "schema")
_ERROR_MEMBERS = ("details",)
_STRUCT_MEMBERS = ("additionalProperties", "properties", "required", "type")
_ENUM_MEMBERS = ("enum", "type")
_SCALAR_TYPES = ("boolean", "integer", "number", "string")


@dataclass
class Located:
    """The model of a file, with what step 4 needs to know about where things are."""

    description: Description
    data: bytes
    # id() of a model value -> offset of the first byte of the value that stated it.
    offsets: dict[int, int] = field(default_factory=dict)
    # (struct name, required entry, offset) for each "required" entry naming no field.
    unknown_required: list[tuple[str, str, int]] = field(default_factory=list)
    # id() of a Param -> offset of its default.
    default_offsets: dict[int, int] = field(default_factory=dict)

    def offset(self, value: object, fallback: int = 0) -> int:
        return self.offsets.get(id(value), fallback)


def json_value(node: Node) -> JsonValue:
    """The JSON value a node states, frozen."""
    if node.kind == OBJECT:
        return JsonObject({member.key.value: json_value(member.value) for member in node.members})
    if node.kind == ARRAY:
        return tuple(json_value(item) for item in node.items)
    if node.kind == NUMBER:
        return freeze_json(node.value)
    return node.value  # a string's text, or None/True/False


def _kind_name(node: Node) -> str:
    if node.kind == LITERAL:
        return "null" if node.value is None else "a boolean"
    return {OBJECT: "an object", ARRAY: "a list", STRING: "a string", NUMBER: "a number"}[node.kind]


class _Builder:
    def __init__(self, data: bytes) -> None:
        self.data = data
        self.located_offsets: dict[int, int] = {}
        self.unknown_required: list[tuple[str, str, int]] = []
        self.default_offsets: dict[int, int] = {}

    # ----- diagnostics ----------------------------------------------------- #

    def fail(self, node_or_offset: Node | int, rule: str, expected: str, message: str) -> d.Diagnostic:
        offset = node_or_offset if isinstance(node_or_offset, int) else node_or_offset.start
        return d.at(self.data, offset, rule, expected, message)

    def want_object(self, node: Node, what: str) -> None:
        if node.kind != OBJECT:
            raise self.fail(node, d.MEMBER_TYPE, "an object", f"{what} is an object, not {_kind_name(node)}")

    def want_list(self, node: Node, what: str) -> None:
        if node.kind != ARRAY:
            raise self.fail(node, d.MEMBER_TYPE, "a list", f"{what} is a list, not {_kind_name(node)}")

    def want_string(self, node: Node, what: str) -> str:
        if node.kind != STRING:
            raise self.fail(node, d.MEMBER_TYPE, "a string", f"{what} is a string, not {_kind_name(node)}")
        return node.value

    def members(self, node: Node, allowed: tuple[str, ...], required: tuple[str, ...], what: str) -> dict[str, Node]:
        """The members of an object, refusing one the format does not define here or a missing one."""
        found: dict[str, Node] = {}
        for member in node.members:
            key = member.key.value
            if key not in allowed:
                raise self.fail(
                    member.key,
                    d.UNKNOWN_MEMBER,
                    "one of " + ", ".join(spell_string(name) for name in allowed),
                    f"{what} has no member {spell_string(key)}; remove it",
                )
            found[key] = member.value
        for key in required:
            if key not in found:
                raise self.fail(
                    node,
                    d.MISSING_MEMBER,
                    spell_string(key),
                    f"{what} needs a member {spell_string(key)}; add it",
                )
        return found

    def type_name(self, node: Node, what: str) -> str:
        text = self.want_string(node, what)
        if not is_type_name(text):
            raise self.fail(
                node,
                d.NAME_PATTERN,
                "^[A-Z][A-Za-z0-9]*$",
                f"{what} {spell_string(text)} does not match ^[A-Z][A-Za-z0-9]*$; rename it",
            )
        return text

    def member_name(self, node: Node, what: str) -> str:
        text = self.want_string(node, what)
        if not is_member_name(text):
            raise self.fail(
                node,
                d.NAME_PATTERN,
                "^[a-z][a-z0-9_]*$",
                f"{what} {spell_string(text)} does not match ^[a-z][a-z0-9_]*$; rename it",
            )
        return text

    def note(self, value: object, node: Node) -> None:
        self.located_offsets[id(value)] = node.start

    # ----- the top level --------------------------------------------------- #

    def description(self, root: Node) -> Description:
        self.want_object(root, "the description")
        top = self.members(
            root, _TOP_MEMBERS, ("format", "methods", "name", "schemaVersion", "version"), "the description"
        )
        for key, constant in (("format", FORMAT), ("schemaVersion", SCHEMA_VERSION)):
            node = top[key]
            if not node.is_string(constant):
                raise self.fail(
                    node,
                    d.FORMAT_VALUE,
                    spell_string(constant),
                    f"{spell_string(key)} is {spell_string(constant)} in this format; write that",
                )
        name = self.type_name(top["name"], "the interface name")
        version_node = top["version"]
        version_text = self.want_string(version_node, '"version"')
        try:
            version = Version.parse(version_text)
        except ValueError:
            raise self.fail(
                version_node,
                d.VERSION_GRAMMAR,
                "M.n.p",
                f'"version" {spell_string(version_text)} is not M.n.p: three components of ASCII digits, '
                "no leading zero on a component of more than one digit, each at most 9007199254740991",
            ) from None

        types: dict[str, NamedType] = {}
        if "$defs" in top:
            defs = top["$defs"]
            self.want_object(defs, '"$defs"')
            for member in defs.members:
                type_name = self.type_name(member.key, "a named type name")
                named = self.named_type(member.value, type_name)
                self.note(named, member.key)
                types[type_name] = named

        errors: dict[str, DeclaredError] = {}
        if "errors" in top:
            errors_node = top["errors"]
            self.want_object(errors_node, 'the top-level "errors"')
            for member in errors_node.members:
                error_name = self.type_name(member.key, "a declared error name")
                declared = self.declared_error(member.value, error_name)
                self.note(declared, member.key)
                errors[error_name] = declared

        methods_node = top["methods"]
        self.want_list(methods_node, '"methods"')
        methods = [self.method(item) for item in methods_node.items]
        return Description(name=name, version=version, methods=tuple(methods), errors=errors, types=types)

    # ----- methods --------------------------------------------------------- #

    def method(self, node: Node) -> Method:
        self.want_object(node, "a method")
        found = self.members(node, _METHOD_MEMBERS, ("name", "params"), "a method")
        name = self.member_name(found["name"], "the method name")
        where = f"method {name}"
        params_node = found["params"]
        self.want_list(params_node, f'"params" of {where}')
        params = tuple(self.param(item, where) for item in params_node.items)
        result = self.type_of(found["result"], f"the result of {where}") if "result" in found else None
        error_names: list[str] = []
        if "errors" in found:
            errors_node = found["errors"]
            self.want_list(errors_node, f'"errors" of {where}')
            for item in errors_node.items:
                error_names.append(self.type_name(item, f"an error of {where}"))
        method = Method(name=name, params=params, result=result, errors=tuple(error_names))
        self.note(method, node)
        return method

    def param(self, node: Node, where: str) -> Param:
        self.want_object(node, f"a parameter of {where}")
        found = self.members(node, _PARAM_MEMBERS, ("name", "schema"), f"a parameter of {where}")
        name = self.member_name(found["name"], f"a parameter name of {where}")
        schema = self.type_of(found["schema"], f"parameter {name} of {where}")
        default = json_value(found["default"]) if "default" in found else NO_DEFAULT
        param = Param(name=name, schema=schema, default=default)
        self.note(param, node)
        if "default" in found:
            self.default_offsets[id(param)] = found["default"].start
        return param

    # ----- declared errors and named types --------------------------------- #

    def declared_error(self, node: Node, name: str) -> DeclaredError:
        self.want_object(node, f"declared error {name}")
        found = self.members(node, _ERROR_MEMBERS, (), f"declared error {name}")
        if "details" not in found:
            return DeclaredError()
        details = found["details"]
        if details.kind == OBJECT:
            type_node = details.get("type")
            if details.get("anyOf") is not None or (type_node is not None and type_node.kind == ARRAY):
                raise self.fail(
                    details,
                    d.NULLABLE_DETAILS,
                    "a details type that is not nullable",
                    f"the details of {name} are nullable, but details null means no details; "
                    "declare a type that is not nullable",
                )
        return DeclaredError(details=self.type_of(details, f"the details of {name}"))

    def named_type(self, node: Node, name: str) -> NamedType:
        what = f"named type {name}"
        if node.kind != OBJECT:
            raise self.fail(
                node, d.NAMED_TYPE_SHAPE, "a struct or an enum", f"{what} is a closed struct or a string enum"
            )
        keys = {member.key.value for member in node.members}
        type_node = node.get("type")
        if "enum" in keys or (type_node is not None and type_node.is_string("string")):
            found = self.members(node, _ENUM_MEMBERS, ("enum", "type"), what)
            values_node = found["enum"]
            self.want_list(values_node, f'"enum" of {what}')
            if not values_node.items:
                raise self.fail(
                    values_node, d.NAMED_TYPE_SHAPE, "a list of strings", f'"enum" of {what} is a non-empty list'
                )
            values: list[str] = []
            for item in values_node.items:
                if item.kind != STRING:
                    raise self.fail(item, d.NAMED_TYPE_SHAPE, "a string", f"the values of {what} are strings")
                values.append(item.value)
            if not found["type"].is_string("string"):
                raise self.fail(found["type"], d.NAMED_TYPE_SHAPE, '"string"', f'the "type" of enum {name} is "string"')
            return Enum(values=tuple(values))
        if "properties" in keys or "additionalProperties" in keys or (type_node is not None and type_node.is_string("object")):
            found = self.members(node, _STRUCT_MEMBERS, ("additionalProperties", "properties", "type"), what)
            closed = found["additionalProperties"]
            if not (closed.kind == LITERAL and closed.value is False):
                raise self.fail(
                    closed,
                    d.NAMED_TYPE_SHAPE,
                    "false",
                    f'struct {name} is closed: write "additionalProperties": false',
                )
            if not found["type"].is_string("object"):
                raise self.fail(found["type"], d.NAMED_TYPE_SHAPE, '"object"', f'the "type" of struct {name} is "object"')
            properties = found["properties"]
            self.want_object(properties, f'"properties" of {what}')
            required: set[str] = set()
            if "required" in found:
                required_node = found["required"]
                self.want_list(required_node, f'"required" of {what}')
                for item in required_node.items:
                    entry = self.member_name(item, f"a required field of {what}")
                    required.add(entry)
                    if properties.get(entry) is None:
                        self.unknown_required.append((name, entry, item.start))
            fields = []
            for member in properties.members:
                field_name = self.member_name(member.key, f"a field name of {what}")
                schema = self.type_of(member.value, f"field {field_name} of {what}")
                item = Field(name=field_name, schema=schema, required=field_name in required)
                self.note(item, member.key)
                fields.append(item)
            return Struct(fields=tuple(fields))
        raise self.fail(node, d.NAMED_TYPE_SHAPE, "a struct or an enum", f"{what} is a closed struct or a string enum")

    # ----- types ----------------------------------------------------------- #

    def shape(self, node: Node, what: str, detail: str) -> d.Diagnostic:
        return self.fail(node, d.TYPE_SHAPE, "a type", f"{what} is not a type of this format: {detail}")

    def reference(self, node: Node, what: str, nullable: bool) -> Ref:
        # A "$ref" is recognized by its key, so a value that is not a string
        # is a value of the wrong JSON type, as anywhere else.
        text = self.want_string(node, f'the "$ref" of {what}')
        name = text[len(_REF_PREFIX) :] if text.startswith(_REF_PREFIX) else ""
        if not is_type_name(name):
            raise self.fail(
                node,
                d.NAME_PATTERN,
                "#/$defs/<Name>",
                f"the reference {spell_string(text)} of {what} is not #/$defs/<Name>; refer to a named type",
            )
        ref = Ref(name=name, nullable=nullable)
        self.note(ref, node)
        return ref

    def type_of(self, node: Node, what: str) -> Type:
        if node.kind != OBJECT:
            raise self.shape(node, what, f"a type is an object, not {_kind_name(node)}")
        keys = [member.key.value for member in node.members]
        key_set = set(keys)
        if "anyOf" in key_set:
            if key_set != {"anyOf"}:
                raise self.shape(node, what, '"anyOf" stands alone')
            pair = node.get("anyOf")
            if pair.kind != ARRAY or len(pair.items) != 2:
                raise self.shape(pair, what, '"anyOf" is a reference and {"type": "null"}')
            first, second = pair.items
            if first.kind != OBJECT or [m.key.value for m in first.members] != ["$ref"]:
                raise self.shape(first, what, 'the first entry of "anyOf" is a reference')
            if not (
                second.kind == OBJECT
                and len(second.members) == 1
                and second.members[0].key.value == "type"
                and second.members[0].value.is_string("null")
            ):
                raise self.shape(second, what, 'the second entry of "anyOf" is {"type": "null"}')
            return self.reference(first.get("$ref"), what, nullable=True)
        if "$ref" in key_set:
            if key_set != {"$ref"}:
                raise self.shape(node, what, '"$ref" stands alone')
            return self.reference(node.get("$ref"), what, nullable=False)
        type_node = node.get("type")
        additional = node.get("additionalProperties")
        # "properties", "enum" and "additionalProperties": false each mark a struct or an enum
        # written in place: only a struct says it is closed with false, so the marker is enough
        # even when "type" is absent or is not "object".
        if (
            "enum" in key_set
            or "properties" in key_set
            or (additional is not None and additional.kind == LITERAL and additional.value is False)
        ):
            raise self.fail(
                node,
                d.INLINE_NAMED_TYPE,
                '{"$ref": "#/$defs/<Name>"}',
                f"{what} writes a struct or an enum in place; declare it in \"$defs\" and refer to it",
            )
        if type_node is None:
            raise self.shape(node, what, 'a type has "type", "$ref" or "anyOf"')
        nullable = False
        if type_node.kind == STRING:
            base = type_node.value
        elif (
            type_node.kind == ARRAY
            and len(type_node.items) == 2
            and type_node.items[0].kind == STRING
            and type_node.items[1].is_string("null")
        ):
            base = type_node.items[0].value
            nullable = True
        else:
            raise self.shape(type_node, what, '"type" is a type name, or a type name and "null"')
        if base in _SCALAR_TYPES:
            if base == "string" and "contentEncoding" in key_set:
                if key_set != {"contentEncoding", "type"}:
                    raise self.shape(node, what, "bytes are written with contentEncoding and type only")
                if not node.get("contentEncoding").is_string("base64"):
                    raise self.shape(node.get("contentEncoding"), what, 'the only encoding is "base64"')
                return Scalar("bytes", nullable)
            if key_set != {"type"}:
                extra = sorted(key_set - {"type"})
                raise self.shape(node, what, f"{base} takes no {spell_string(extra[0])}")
            return Scalar(base, nullable)
        if base == "array":
            if key_set != {"items", "type"}:
                raise self.shape(node, what, 'a list is written with "items" and "type" only')
            return ListOf(self.type_of(node.get("items"), f"the items of {what}"), nullable)
        if base == "object":
            if key_set != {"additionalProperties", "type"}:
                raise self.shape(node, what, 'a map is written with "additionalProperties" and "type" only')
            return MapOf(self.type_of(additional, f"the values of {what}"), nullable)
        raise self.shape(type_node, what, f"{spell_string(base)} is not a type name of this format")


def build(data: bytes, root: Node) -> Located:
    """Step 3: the model of ``root``, or the ``Diagnostic`` of a structure fault."""
    builder = _Builder(data)
    description = builder.description(root)
    return Located(
        description=description,
        data=data,
        offsets=builder.located_offsets,
        unknown_required=builder.unknown_required,
        default_offsets=builder.default_offsets,
    )
