"""Interface descriptions for ``@wagon`` classes (``wire/interface.md``).

Three things, each in one place:

* **Export**: a wagon's methods, annotations, defaults, ``@raises`` lists and
  the named types they reach, turned into a :class:`Description`. It states
  what the codec (``_codec.py``) does with the same annotations and refuses,
  naming where, what a description cannot state. It opens no file.
* **The one comparison**: the description exported from the code, written in
  the exact byte form, against the bytes of the wagon's committed file. The
  test helper, every serving entry and a caller's ``client(I)`` use it; the
  start-up checks keep its verdict once per interface per process.
* **Declared errors** on both sides of the wire: what a provider answers when
  a method raises one, and what a caller receives (``wire/interface.md`` §6).

The marker ``@wagon(description="<name>.interface.json")`` names a file
relative to the directory of the source file that holds the marker; the path
is resolved once, when the class is decorated.
"""

from __future__ import annotations

import dataclasses
import datetime
import difflib
import enum
import inspect
import json
import os
import threading
import types
import typing
import uuid
from typing import Any, Literal, NoReturn, Union, get_args, get_origin

from pydantic import BaseModel, RootModel
from pydantic.fields import FieldInfo
from pydantic_core import PydanticUndefined

from . import _codec, _pinned, _registry
from ._adapters import (
    DataclassAdapter,
    PydanticModelAdapter,
    _extract_annotated_field_infos,
    _resolve_struct_hints,
)
from ._description import (
    DeclaredError,
    Description,
    Diagnostic,
    Enum,
    Field,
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
    read,
    write,
)
from ._description._json import MAX_DEPTH
from ._errors import BadArgumentError, ContractBindingError, RpcDeclaredError, RpcRemoteError
from ._resolve import DESCRIPTION_INVALID, DESCRIPTION_MISMATCH, DescriptionVerdict

SUFFIX = ".interface.json"

# Types the wire carries as strings with a meaning a description cannot state.
_DATES_AND_IDS: tuple[type, ...] = (
    datetime.datetime,
    datetime.date,
    datetime.time,
    datetime.timedelta,
    uuid.UUID,
)


# --------------------------------------------------------------------------- #
# The marker
# --------------------------------------------------------------------------- #


def marker_path(description: Any, marker_file: str) -> str:
    """The absolute path a ``description=`` marker names, from the file that holds it.

    Raises ``TypeError`` or ``ValueError`` for a marker that is not a relative
    path to a ``.interface.json`` file.
    """
    if not isinstance(description, str):
        raise TypeError(f"description= is a path string, not {type(description).__name__}")
    if not description.endswith(SUFFIX) or len(description) == len(SUFFIX):
        raise ValueError(f"description={description!r}: a description file's name ends in {SUFFIX!r}")
    if os.path.isabs(description):
        raise ValueError(
            f"description={description!r}: give the path relative to the file that holds the marker"
        )
    anchor = os.path.dirname(os.path.abspath(marker_file))
    return os.path.normpath(os.path.join(anchor, description))


def description_path(interface_cls: type) -> str | None:
    """The absolute path of ``interface_cls``'s committed description, or ``None``."""
    return interface_cls.__dict__.get("__caravan_description__")


def reference(interface_cls: type) -> str:
    """``module:Class``, as the ``describe`` command takes it."""
    return f"{interface_cls.__module__}:{interface_cls.__qualname__}"


# --------------------------------------------------------------------------- #
# Export
# --------------------------------------------------------------------------- #


class ExportError(ValueError):
    """The code cannot be stated as a description; the message names where and why."""


def export(interface_cls: type, version: Version | str) -> Description:
    """The description of ``interface_cls`` at ``version``, from its code alone.

    Raises :class:`ExportError` naming the method and parameter, or the named
    type and field, of the first thing a description cannot state.
    """
    if isinstance(version, str):
        try:
            version = Version.parse(version)
        except ValueError as exc:
            raise ExportError(f"{interface_cls.__name__}: {exc}") from None
    return _Exporter(interface_cls).description(version)


def raises_of(interface_cls: type, method_name: str) -> tuple[type[RpcDeclaredError], ...]:
    """The declared errors ``@raises`` lists on ``interface_cls.method_name``."""
    member = getattr(interface_cls, method_name, None)
    return tuple(getattr(member, "__caravan_raises__", ()))


def _is_none(hint: Any) -> bool:
    base = _codec._strip_annotated(hint)
    return base is None or base is type(None)


def _qualified(cls: type) -> str:
    return f"{cls.__module__}.{cls.__qualname__}"


class _Exporter:
    def __init__(self, interface_cls: type) -> None:
        self.interface = interface_cls
        self.name = interface_cls.__name__
        self.types: dict[str, NamedType] = {}
        self.owners: dict[str, type] = {}
        self.errors: dict[str, DeclaredError] = {}
        self.error_classes: dict[str, type] = {}

    def fail(self, where: str, problem: str) -> NoReturn:
        raise ExportError(f"{self.name}: {where}: {problem}")

    def description(self, version: Version) -> Description:
        if not getattr(self.interface, "__caravan_wagon__", False):
            raise ExportError(f"{self.name} is not @wagon-decorated")
        if not is_type_name(self.name):
            self.fail("interface", "an interface name matches ^[A-Z][A-Za-z0-9]*$")
        try:
            _codec.bind_interface(self.interface)
        except Exception as exc:  # noqa: BLE001 — every binding failure is reported as one
            raise ExportError(f"{self.name}: the codec cannot bind it: {exc}") from exc
        methods = tuple(self.method(name) for name in sorted(self.interface.__caravan_methods__))
        described = Description(self.name, version, methods, self.errors, self.types)
        try:
            read(write(described))
        except Diagnostic as diagnostic:
            if diagnostic.rule == "json-syntax":
                # The writer spells valid JSON, so the reader refuses its syntax
                # only for nesting deeper than the format's limit.
                raise ExportError(
                    f"{self.name}: a type or a default nests deeper than the format allows: "
                    f"a description nests arrays and objects at most {MAX_DEPTH} deep; nest it less deeply"
                ) from None
            raise ExportError(
                f"{self.name}: the code states a description the format refuses: "
                f"{diagnostic.rule}: {diagnostic.message}"
            ) from None
        except ValueError as exc:
            raise ExportError(f"{self.name}: {exc}") from None
        return described

    # Methods ---------------------------------------------------------------

    def method(self, name: str) -> Method:
        if not is_member_name(name):
            self.fail(f"method {name}", "a method name matches ^[a-z][a-z0-9_]*$")
        signature: inspect.Signature = self.interface.__caravan_methods__[name]
        hints, result_hint = _codec._hints_for(self.interface, name)
        params: list[Param] = []
        for pname, param in signature.parameters.items():
            if pname == "self":
                continue
            where = f"method {name}, parameter {pname}"
            if param.kind in (inspect.Parameter.VAR_POSITIONAL, inspect.Parameter.VAR_KEYWORD):
                self.fail(where, "*args and **kwargs cannot be described; name each parameter")
            if not is_member_name(pname):
                self.fail(where, "a parameter name matches ^[a-z][a-z0-9_]*$")
            hint = hints.get(pname, inspect.Parameter.empty)
            schema = self.type(hint, where)
            if param.default is inspect.Parameter.empty:
                params.append(Param(_pinned.wire_name(self.interface, pname), schema))
            else:
                params.append(Param(_pinned.wire_name(self.interface, pname), schema, self.default(param.default, hint, where)))
        result = None if _is_none(result_hint) else self.type(result_hint, f"method {name}, result")
        errors = tuple(self.error(error_cls, name) for error_cls in raises_of(self.interface, name))
        return Method(_pinned.wire_name(self.interface, name), tuple(params), result, tuple(sorted(set(errors))))

    def default(self, value: Any, hint: Any, where: str) -> Any:
        try:
            # Written as its type is (the reader then checks it is a valid value).
            return freeze_json(_codec.to_wire_json(value, "default", hint=hint))
        except (BadArgumentError, ContractBindingError, ValueError, TypeError) as exc:
            self.fail(where, f"the default {value!r} is not a valid value of its type: {exc}")

    def error(self, error_cls: type, method_name: str) -> str:
        name = error_cls.__name__
        where = f"method {method_name}, error {name}"
        if not is_type_name(name):
            self.fail(where, "a declared error's class name matches ^[A-Z][A-Za-z0-9]*$")
        known = self.error_classes.get(name)
        if known is not None:
            if known is not error_cls:
                self.fail(
                    where,
                    f"two declared errors are named {name} ({_qualified(known)} and "
                    f"{_qualified(error_cls)}); rename one",
                )
            return name
        self.error_classes[name] = error_cls
        details_type = error_cls.details_type()  # type: ignore[attr-defined]
        details: Type | None = None
        if details_type is not None:
            details = self.type(details_type, f"error {name}, details")
            if details.nullable:
                self.fail(
                    f"error {name}, details",
                    "a details type is not nullable (details: null means no details); "
                    "drop '| None' and raise the error without details instead",
                )
        self.errors[name] = DeclaredError(details)
        return name

    # Types -----------------------------------------------------------------

    def type(self, hint: Any, where: str) -> Type:
        base = _codec._strip_annotated(hint)
        if base is inspect.Parameter.empty or base is Any or base is object or isinstance(base, typing.TypeVar):
            self.fail(where, "an untyped value cannot be described; annotate its type")
        if isinstance(base, (str, typing.ForwardRef)):
            self.fail(where, f"the annotation {base!r} cannot be resolved; define the type at module level")
        origin = get_origin(base)
        if origin is Union or origin is types.UnionType:
            branches = get_args(base)
            others = [b for b in branches if b is not type(None)]
            if len(others) == 1 and len(others) < len(branches):
                return dataclasses.replace(self.type(others[0], where), nullable=True)
            self.fail(
                where,
                f"the union {_spell(base)} cannot be described: only 'T | None' is; "
                "use one type, or a struct with a field per case",
            )
        if base is None or base is type(None):
            self.fail(where, "a value that is always null carries nothing and cannot be described")
        if isinstance(base, type) and issubclass(base, _DATES_AND_IDS):
            self.fail(
                where,
                f"{base.__module__}.{base.__qualname__} cannot be described; declare str "
                "and convert at the boundary",
            )
        if isinstance(base, type) and issubclass(base, enum.Enum):
            return Ref(self.enum(base, where))
        scalar = _SCALARS.get(base) if isinstance(base, type) else None
        if scalar is not None:
            return Scalar(scalar)
        if origin is Literal:
            self.fail(where, f"{_spell(base)} cannot be described; declare an enum.Enum")
        if origin is list or origin is dict:
            args = get_args(base)
            if len(args) != (1 if origin is list else 2):
                self.fail(where, f"an untyped {origin.__name__} cannot be described; give its item type")
            if origin is list:
                return ListOf(self.type(args[0], where))
            key, values = args
            if _codec._strip_annotated(key) is not str:
                self.fail(where, f"{_spell(base)}: a map's keys are str")
            return MapOf(self.type(values, where))
        if base is list or base is dict:
            self.fail(where, f"an untyped {base.__name__} cannot be described; give its item type")
        if base is tuple or origin is tuple or _is_namedtuple(base):
            self.fail(where, f"{_spell(base)}: tuples cannot be described; use a list or a struct")
        if base in (set, frozenset) or origin in (set, frozenset):
            self.fail(where, f"{_spell(base)}: sets cannot be described; use a list")
        if isinstance(base, type) and issubclass(base, RootModel):
            self.fail(where, f"{base.__name__}: a RootModel cannot be described; use its root type")
        if isinstance(base, type) and issubclass(base, BaseModel):
            meta = getattr(base, "__pydantic_generic_metadata__", None) or {}
            if meta.get("origin") is not None or meta.get("parameters"):
                self.fail(where, f"{base.__name__}: a generic model cannot be described")
            return Ref(self.struct(base, where, self._model_fields))
        if DataclassAdapter.is_dataclass_hint(base) is not None:
            if origin is not None:
                self.fail(where, f"{_spell(base)}: a generic dataclass cannot be described")
            return Ref(self.struct(base, where, self._dataclass_fields))
        if _codec._is_typeddict(base):
            return Ref(self.struct(base, where, self._typeddict_fields))
        self.fail(where, f"{_spell(base)} is not a type a description can state")

    def named(self, cls: type, where: str) -> bool:
        """Claim ``cls``'s name for a named type; ``False`` if it is already described."""
        name = cls.__name__
        if not is_type_name(name):
            self.fail(where, f"{cls.__qualname__}: a named type's name matches ^[A-Z][A-Za-z0-9]*$")
        owner = self.owners.get(name)
        if owner is not None:
            if owner is not cls:
                self.fail(
                    where,
                    f"two types are named {name} ({_qualified(owner)} and {_qualified(cls)}); rename one",
                )
            return False
        self.owners[name] = cls
        return True

    def enum(self, cls: type[enum.Enum], where: str) -> str:
        if self.named(cls, where):
            self.types[cls.__name__] = Enum(tuple(_codec._enum_wire_value(member) for member in cls))
        return cls.__name__

    def struct(self, cls: type, where: str, fields_of: Any) -> str:
        name = cls.__name__
        if not self.named(cls, where):
            return name
        fields: list[Field] = []
        for wire_name, hint, omittable in fields_of(cls):
            field_where = f"named type {name}, field {wire_name}"
            if not is_member_name(wire_name):
                self.fail(field_where, "a field name matches ^[a-z][a-z0-9_]*$")
            schema = self.type(hint, field_where)
            if omittable and not schema.nullable:
                self.fail(
                    field_where,
                    "a field that may be left out must be nullable: declare 'T | None = None' "
                    "(TypedDict: NotRequired[T | None])",
                )
            fields.append(Field(wire_name, schema, required=not omittable))
        self.types[name] = Struct(tuple(fields))
        return name

    # The three struct kinds, as the codec binds them -------------------------

    def _binding(self, adapter: Any, cls: type) -> Any:
        try:
            return adapter.bind(cls)
        except ContractBindingError as exc:
            self.fail(f"named type {cls.__name__}", str(exc))

    def _model_fields(self, cls: type[BaseModel]) -> list[tuple[str, Any, bool]]:
        binding = self._binding(PydanticModelAdapter, cls)
        resolved = _resolve_struct_hints(cls)
        out: list[tuple[str, Any, bool]] = []
        for spec in binding.wire_fields:
            info = cls.model_fields[spec.py_name]
            hint = PydanticModelAdapter.model_field_hint(cls, spec.py_name, info, resolved)
            if info.is_required():
                out.append((spec.wire_name, hint, False))
            elif info.default_factory is None and info.default is None:
                out.append((spec.wire_name, hint, True))
            else:
                self._refuse_field_default(cls, spec.wire_name)
        return out

    def _dataclass_fields(self, cls: type) -> list[tuple[str, Any, bool]]:
        binding = self._binding(DataclassAdapter, cls)
        resolved = _resolve_struct_hints(cls)
        pydantic_fields = getattr(cls, "__pydantic_fields__", None)
        out: list[tuple[str, Any, bool]] = []
        for spec in binding.wire_fields:
            dc_field = cls.__dataclass_fields__[spec.py_name]  # type: ignore[attr-defined]
            hint = resolved.get(spec.py_name, dc_field.type)
            if isinstance(pydantic_fields, dict) and isinstance(pydantic_fields.get(spec.py_name), FieldInfo):
                default = _info_default(pydantic_fields[spec.py_name])
            else:
                default = _dataclass_default(dc_field, hint)
                if default is _MISSING and spec.py_name in binding.optional_wire_py_names:
                    default = _FACTORY  # a default only the initializer knows
            if default is _MISSING:
                out.append((spec.wire_name, hint, False))
            elif default is None:
                out.append((spec.wire_name, hint, True))
            else:
                self._refuse_field_default(cls, spec.wire_name)
        return out

    def _typeddict_fields(self, cls: type) -> list[tuple[str, Any, bool]]:
        resolved = _codec._resolve_class_hints(cls)
        required = _codec._typeddict_required_keys(cls, resolved)
        out: list[tuple[str, Any, bool]] = []
        for key, hint in resolved.items():
            if not isinstance(hint, str):
                hint = _codec._unwrap_field_qualifier(hint)
            out.append((key, hint, key not in required))
        return out

    def _refuse_field_default(self, cls: type, field_name: str) -> NoReturn:
        self.fail(
            f"named type {cls.__name__}, field {field_name}",
            "a field default other than None cannot be described: a field is required, "
            "or nullable and defaulting to None ('T | None = None')",
        )


_SCALARS: dict[Any, str] = {
    bool: "boolean",
    int: "integer",
    float: "number",
    str: "string",
    bytes: "bytes",
    bytearray: "bytes",
}

_MISSING = object()
_FACTORY = object()


def _info_default(info: FieldInfo) -> Any:
    if info.default_factory is not None:
        return _FACTORY
    if info.default is PydanticUndefined:
        return _MISSING
    return info.default


def _dataclass_default(dc_field: dataclasses.Field[Any], hint: Any) -> Any:
    if dc_field.default_factory is not dataclasses.MISSING:
        return _FACTORY
    if isinstance(dc_field.default, FieldInfo):
        return _info_default(dc_field.default)
    if dc_field.default is not dataclasses.MISSING:
        return dc_field.default
    for info in _extract_annotated_field_infos(hint):
        found = _info_default(info)
        if found is not _MISSING:
            return found
    return _MISSING


def _is_namedtuple(hint: Any) -> bool:
    return isinstance(hint, type) and issubclass(hint, tuple) and hasattr(hint, "_fields")


def _spell(hint: Any) -> str:
    if isinstance(hint, type):
        return hint.__qualname__
    return repr(hint).replace("typing.", "")


# --------------------------------------------------------------------------- #
# The one comparison
# --------------------------------------------------------------------------- #


@dataclasses.dataclass(frozen=True)
class Comparison:
    """The outcome of comparing a wagon's code with its committed description.

    ``code`` is ``None`` when they agree. ``detail`` is what failed and what
    to run, for the author. ``described`` is the file's description when the
    file reads; ``diff`` the difference of the two texts on a mismatch.
    """

    interface: str
    path: str
    code: str | None = None
    detail: str = ""
    described: Description | None = None
    diff: str = ""

    @property
    def verdict(self) -> DescriptionVerdict:
        return DescriptionVerdict(self.interface, self.code, self.detail)


def compare(interface_cls: type) -> Comparison | None:
    """Compare ``interface_cls`` with its committed description; ``None`` if it names none."""
    path = description_path(interface_cls)
    if path is None:
        return None
    if _pinned.pin_of(interface_cls) is not None:
        return _pinned.compare(interface_cls, path)
    try:
        with open(path, "rb") as handle:
            data = handle.read()
    except (FileNotFoundError, NotADirectoryError):
        return Comparison(
            interface_cls.__name__,
            path,
            DESCRIPTION_INVALID,
            f"there is no description file at {path}. Write it with "
            f"`python -m caravan_rpc.describe export {reference(interface_cls)} --version M.n.p` "
            "and ship it beside the module as package data.",
        )
    except OSError as exc:
        return Comparison(
            interface_cls.__name__,
            path,
            DESCRIPTION_INVALID,
            f"cannot read the description file {path}: {exc.strerror or exc}",
        )
    return judge(interface_cls, path, data)


def judge(interface_cls: type, path: str, data: bytes) -> Comparison:
    """The one comparison: the exported description's exact bytes against ``data``."""
    name = interface_cls.__name__
    ref = reference(interface_cls)
    try:
        described = read(data)
    except Diagnostic as diagnostic:
        return Comparison(
            name,
            path,
            DESCRIPTION_INVALID,
            f"{path} is not a valid description: {spell_diagnostic(path, diagnostic)}. "
            f"`python -m caravan_rpc.describe check {ref}` shows it again; a fault of the "
            f"byte form is fixed by `python -m caravan_rpc.describe format --write {path}`.",
        )
    if described.name != name:
        return Comparison(
            name,
            path,
            DESCRIPTION_INVALID,
            f"{path} describes {described.name}, not {name}",
            described,
        )
    advice = (
        f"Run `python -m caravan_rpc.describe check {ref}` to see the difference, then "
        f"export again (`python -m caravan_rpc.describe export {ref}`) or change the code back."
    )
    try:
        produced = write(export(interface_cls, described.version))
    except ExportError as exc:
        return Comparison(
            name,
            path,
            DESCRIPTION_MISMATCH,
            f"the code cannot be stated as a description: {exc}. {advice}",
            described,
        )
    if produced == data:
        return Comparison(name, path, None, "", described)
    diff = "\n".join(
        difflib.unified_diff(
            data.decode("utf-8").splitlines(),
            produced.decode("utf-8").splitlines(),
            fromfile=path,
            tofile=f"exported from {ref}",
            lineterm="",
        )
    )
    return Comparison(
        name,
        path,
        DESCRIPTION_MISMATCH,
        f"the code disagrees with {path}. {advice}\n{diff}",
        described,
        diff,
    )


def spell_diagnostic(path: str, diagnostic: Diagnostic) -> str:
    """``<file>:<line>:<column>: <rule>: <message> (expected "<text>")``, as the kit spells it."""
    expected = json.dumps(diagnostic.expected, ensure_ascii=False)
    return f"{path}:{diagnostic.line}:{diagnostic.column}: {diagnostic.rule}: {diagnostic.message} (expected {expected})"


_verdict_lock = threading.Lock()
# interface class -> (verdict, the file's version when they agree)
_verdicts: dict[type, tuple[DescriptionVerdict, str | None]] = {}


def verdicts(classes: typing.Iterable[type]) -> tuple[DescriptionVerdict, ...]:
    """Checks 15 and 16 for each described wagon in ``classes``, once per process.

    A wagon that agrees with its file is registered at the file's version,
    which is where a described wagon's version comes from. An undescribed
    wagon has no verdict and is left as it is.
    """
    out: list[DescriptionVerdict] = []
    for cls in classes:
        if description_path(cls) is None:
            continue
        with _verdict_lock:
            kept = _verdicts.get(cls)
            if kept is None:
                comparison = compare(cls)
                assert comparison is not None
                version = None
                if comparison.code is None and comparison.described is not None:
                    version = str(comparison.described.version)
                kept = (comparison.verdict, version)
                _verdicts[cls] = kept
        verdict, version = kept
        if version is not None and _registry.version_of(cls) != version:
            if cls not in _registry.wagon_classes():
                _registry.record_wagon(cls)
            _registry.set_version(cls, version)
        out.append(verdict)
    return tuple(out)


def _forget_verdicts() -> None:
    """Forget the kept verdicts, as a new process would. Tests only."""
    with _verdict_lock:
        _verdicts.clear()


# --------------------------------------------------------------------------- #
# Declared errors
# --------------------------------------------------------------------------- #


def lists_error(interface_cls: type, method_name: str, error_cls: type) -> bool:
    """Whether ``@raises`` on the method lists exactly ``error_cls``."""
    return error_cls in raises_of(interface_cls, method_name)


def wire_details(error: RpcDeclaredError[Any]) -> tuple[Any, bool]:
    """A raised declared error's details as wire JSON, and whether there are any."""
    details = error.details
    if details is None:
        return None, False
    return _codec.to_wire_json(details, "error.details", hint=type(error).details_type()), True


def remote_error(
    interface_cls: type,
    method_name: str,
    code: str,
    message: str,
    details: Any,
    has_details: bool,
    *,
    nesting: int | None = None,
) -> RpcRemoteError:
    """What a caller raises for a logical error answer (``wire/interface.md`` §6).

    The typed error when the method lists ``code`` and the details agree with
    its declaration; otherwise the generic :class:`RpcRemoteError` with the
    code, the message and the raw details. ``details: null`` is no details.
    ``nesting`` is how deep the answer nests (see ``_codec.from_wire_json``).
    """
    generic = RpcRemoteError(code, message, details=details, has_details=has_details)
    error_cls = next((e for e in raises_of(interface_cls, method_name) if e.__name__ == code), None)
    if error_cls is None:
        return generic
    present = has_details and details is not None
    details_type = error_cls.details_type()
    if details_type is None:
        return generic if present else _typed(error_cls, message, None)
    if not present:
        return generic
    try:
        decoded = _codec.from_wire_json(details, details_type, "error.details", nesting=nesting)
    except (BadArgumentError, ContractBindingError, RecursionError):
        return generic
    return _typed(error_cls, message, decoded)


def _typed(error_cls: type[RpcDeclaredError[Any]], message: str, details: Any) -> RpcDeclaredError[Any]:
    # The author's own initializer and allocator may take other arguments, so
    # neither runs here: allocate through the base allocator, which takes none,
    # then let the base's initializer set the code, message and details.
    error = BaseException.__new__(error_cls)
    RpcDeclaredError.__init__(error, message, details=details)
    return error
