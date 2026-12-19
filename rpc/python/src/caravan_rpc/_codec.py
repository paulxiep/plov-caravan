"""Strict Wire 2 value codec for ``@wagon`` interfaces.

Wire 2 envelope shape:

    request:  {"args": {<param_name>: <json-value>}}
    response: {"ok": true, "result": <json-value>}
              | {"ok": false, "error": {"code": str, "message": str, "details"?: any}}

Cross-language value fidelity rules:
- ``bytes`` / ``bytearray`` encode as standard RFC 4648 padded base64 strings
  both at top level and nested inside ``BaseModel``, ``dataclass``,
  ``TypedDict`` (stdlib and ``typing_extensions``), ``list``, ``dict``,
  ``tuple``, ``Optional``, and ``NotRequired`` / ``Required``.
- ``int`` values must stay within ``±(2^53 - 1)`` and strictly exclude ``bool``.
- ``float`` values must be finite (no ``NaN``, ``±Infinity``, or overflow).
- Serialization follows the declared interface type (omitting subclass-only
  fields and honoring ``Field(exclude=True)``).
- Wire 2 structs (``BaseModel``, ``dataclass``, ``TypedDict``) are closed:
  undeclared input keys are rejected with ``400 bad-argument`` and only
  declared wire-visible fields are emitted.
- Omitted optional parameters are omitted from ``{"args": {...}}`` on the wire
  and take the ``@wagon`` interface's declared default on server dispatch.
"""

from __future__ import annotations

import base64
import binascii
import collections
import contextvars
import copy
import dataclasses
import enum
import inspect
import itertools
import math
import reprlib
import re
import sys
import threading
import traceback
import warnings
import types
import typing
from collections.abc import Callable, Generator, Iterable
from typing import (
    Annotated,
    Any,
    Literal,
    Union,
    get_args,
    get_origin,
    get_type_hints,
)

from pydantic import BaseModel, RootModel, TypeAdapter
from pydantic.dataclasses import is_pydantic_dataclass
from pydantic_core import SchemaValidator, ValidationError, core_schema

from . import _custom, _jsontext, _pinned, _stack
from ._adapters import (
    LOCAL_FIELD_ALIAS_PREFIX,
    OMITTED,
    DataclassAdapter,
    PydanticModelAdapter,
    StructBinding,
    clear_binding_cache,
    validate_wire_field_name,
)
from ._errors import BadArgumentError, ContractBindingError

try:
    import typing_extensions as _typing_ext
except ImportError:  # pragma: no cover — pydantic depends on typing_extensions
    _typing_ext = None  # type: ignore[assignment]

MAX_SAFE_INT = 9007199254740991
MIN_SAFE_INT = -9007199254740991

_STD_B64_RE = re.compile(r"^[A-Za-z0-9+/]*={0,2}$")

_REQUIRED_ORIGINS: frozenset[Any] = frozenset(
    obj
    for mod in (typing, _typing_ext)
    if mod is not None
    if (obj := getattr(mod, "Required", None)) is not None
)
_NOT_REQUIRED_ORIGINS: frozenset[Any] = frozenset(
    obj
    for mod in (typing, _typing_ext)
    if mod is not None
    if (obj := getattr(mod, "NotRequired", None)) is not None
)
_READONLY_ORIGINS: frozenset[Any] = frozenset(
    obj
    for mod in (typing, _typing_ext)
    if mod is not None
    if (obj := getattr(mod, "ReadOnly", None)) is not None
)
_FIELD_QUALIFIER_ORIGINS: frozenset[Any] = (
    _REQUIRED_ORIGINS | _NOT_REQUIRED_ORIGINS | _READONLY_ORIGINS
)

# Caches:
# - (interface_cls, method_name) -> (param_hints, return_hint)
# - order-preserving hint cache key -> compiled Wire 2 SchemaValidator
_cache_lock = threading.Lock()
_cache: dict[tuple[type, str], tuple[dict[str, Any], Any]] = {}
_wire_validators: dict[Any, _Validator] = {}
_UNCACHEABLE = object()


def _is_typeddict(tp: Any) -> bool:
    if typing.is_typeddict(tp):
        return True
    if _typing_ext is not None and _typing_ext.is_typeddict(tp):
        return True
    return False


def _substitute_type_params(tp: Any, mapping: dict[Any, Any]) -> Any:
    """Substitute ``TypeVar`` parameters inside a PEP 695 generic type alias value."""
    if tp in mapping:
        return mapping[tp]
    if isinstance(tp, typing.TypeAliasType):
        return _substitute_type_params(tp.__value__, mapping)
    if isinstance(tp, typing.NewType):
        return _substitute_type_params(tp.__supertype__, mapping)
    if isinstance(tp, type) and issubclass(tp, BaseModel):
        meta = getattr(tp, "__pydantic_generic_metadata__", None)
        if isinstance(meta, dict):
            generic_origin = meta.get("origin")
            generic_args = meta.get("args") or ()
            if generic_origin is not None and generic_args:
                new_args = tuple(_substitute_type_params(a, mapping) for a in generic_args)
                if new_args != generic_args:
                    return generic_origin[new_args[0] if len(new_args) == 1 else new_args]
        return tp
    origin = get_origin(tp)
    args = get_args(tp)
    if origin is None or not args:
        return tp
    new_args = tuple(_substitute_type_params(a, mapping) for a in args)
    if new_args == args:
        return tp
    if origin is types.UnionType:
        res = new_args[0]
        for a in new_args[1:]:
            res = res | a
        return res
    if origin is Annotated:
        return Annotated[(new_args[0], *args[1:])]  # type: ignore[valid-type]
    return origin[new_args[0] if len(new_args) == 1 else new_args]


def _unwrap_type_alias(hint: Any, _seen: set[int] | None = None) -> Any:
    """Resolve PEP 695 ``type X = ...`` aliases and ``typing.NewType`` wrappers."""
    while True:
        if isinstance(hint, typing.NewType):
            hid = id(hint)
            if _seen is None:
                _seen = set()
            if hid in _seen:
                return hint
            _seen.add(hid)
            hint = hint.__supertype__
            continue
        if isinstance(hint, typing.TypeAliasType):
            hid = id(hint)
            if _seen is None:
                _seen = set()
            if hid in _seen:
                return hint
            _seen.add(hid)
            hint = hint.__value__
            continue
        origin = get_origin(hint)
        if isinstance(origin, typing.TypeAliasType):
            hid = id(hint)
            if _seen is None:
                _seen = set()
            if hid in _seen:
                return hint
            _seen.add(hid)
            params = getattr(origin, "__type_params__", ())
            args = get_args(hint)
            mapping = dict(zip(params, args, strict=False))
            hint = _substitute_type_params(origin.__value__, mapping)
            continue
        return hint


def _unwrap_field_qualifier(hint: Any) -> Any:
    """Strip ``Required``, ``NotRequired``, ``ReadOnly``, and PEP 695 type aliases."""
    while True:
        unwrapped = _unwrap_type_alias(hint)
        if unwrapped is not hint:
            hint = unwrapped
            continue
        origin = get_origin(hint)
        if origin in _FIELD_QUALIFIER_ORIGINS:
            args = get_args(hint)
            if args:
                hint = args[0]
                continue
        return hint


def _field_presence_qualifier(hint: Any) -> bool | None:
    """Return ``True`` for ``Required``, ``False`` for ``NotRequired``, or ``None``."""
    while True:
        unwrapped = _unwrap_type_alias(hint)
        if unwrapped is not hint:
            hint = unwrapped
            continue
        origin = get_origin(hint)
        if origin in _REQUIRED_ORIGINS:
            return True
        if origin in _NOT_REQUIRED_ORIGINS:
            return False
        if origin is Annotated or origin in _READONLY_ORIGINS:
            args = get_args(hint)
            if args:
                hint = args[0]
                continue
        return None


def _typeddict_required_keys(td_cls: Any, resolved: dict[str, Any]) -> frozenset[str]:
    """Compute required keys for a ``TypedDict`` using resolved PEP 563 qualifiers."""
    base_required = getattr(td_cls, "__required_keys__", None)
    default_total = bool(getattr(td_cls, "__total__", True))
    required: set[str] = set()
    for k, fhint in resolved.items():
        qual = _field_presence_qualifier(fhint)
        if qual is True:
            required.add(k)
        elif qual is False:
            continue
        elif base_required is not None:
            if k in base_required:
                required.add(k)
        elif default_total:
            required.add(k)
    return frozenset(required)


def _strip_annotated(hint: Any) -> Any:
    """Unwrap outer ``Annotated`` and field-presence qualifiers to the base type."""
    while True:
        hint = _unwrap_field_qualifier(hint)
        if get_origin(hint) is Annotated:
            hint = get_args(hint)[0]
            continue
        return hint


def _is_wildcard_branch(branch: Any) -> bool:
    base = _strip_annotated(branch)
    return base is Any or isinstance(base, typing.TypeVar)


def _order_branches_for_projection(branches: list[Any], value: Any) -> list[Any]:
    """Order union branches so more-specific variants precede broader ones (stable otherwise)."""
    ordered = list(branches)
    n = len(ordered)
    # 1. Stable insertion pass: move non-TypedDict subclasses ahead of their superclasses.
    for i in range(n):
        bi = _strip_annotated(ordered[i])
        if not isinstance(bi, type) or bi is Any or _is_typeddict(bi):
            continue
        for j in range(i):
            bj = _strip_annotated(ordered[j])
            if (
                isinstance(bj, type)
                and bj is not Any
                and not _is_typeddict(bj)
                and bi is not bj
                and issubclass(bi, bj)
            ):
                item = ordered.pop(i)
                ordered.insert(j, item)
                break

    # 2. For dict values, prefer TypedDict branches matching more declared keys of ``value``.
    if isinstance(value, dict):
        td_indices = [idx for idx, br in enumerate(ordered) if _is_typeddict(_strip_annotated(br))]
        if len(td_indices) > 1:
            def _td_score(br: Any) -> tuple[int, int]:
                td_cls = _strip_annotated(br)
                resolved = _resolve_class_hints(td_cls)
                matched = sum(1 for k in value if k in resolved)
                req_count = len(_typeddict_required_keys(td_cls, resolved))
                return (matched, req_count)

            sorted_tds = sorted(
                (ordered[idx] for idx in td_indices),
                key=_td_score,
                reverse=True,
            )
            for idx, br in zip(td_indices, sorted_tds, strict=True):
                ordered[idx] = br
    return ordered


def _wire_check_int(v: Any) -> int:
    if type(v) is not int:
        raise ValueError(f"expected integer, got {type(v).__name__}")
    if v < MIN_SAFE_INT or v > MAX_SAFE_INT:
        raise ValueError(
            f"integer {v} outside safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
        )
    return v


def _wire_check_float(v: Any) -> float:
    if type(v) not in (int, float):
        raise ValueError(f"expected number, got {type(v).__name__}")
    try:
        fval = float(v)
    except OverflowError as exc:
        raise ValueError("number overflows IEEE-754 float range") from exc
    if not math.isfinite(fval):
        raise ValueError("non-finite float is not allowed")
    return fval


def _wire_check_bool(v: Any) -> bool:
    if type(v) is not bool:
        raise ValueError(f"expected boolean, got {type(v).__name__}")
    return v


def _wire_check_str(v: Any) -> str:
    if type(v) is not str:
        raise ValueError(f"expected string, got {type(v).__name__}")
    return v


def _wire_decode_bytes(v: Any) -> bytes:
    if type(v) is not str:
        raise ValueError(f"expected base64 string, got {type(v).__name__}")
    try:
        return decode_bytes_b64(v, "bytes")
    except BadArgumentError as exc:
        raise ValueError(str(exc)) from exc


def _wire_check_any(v: Any) -> Any:
    try:
        return _validate_any_finite(v, "value")
    except BadArgumentError as exc:
        raise ValueError(str(exc)) from exc


def _wire_check_dict(v: Any) -> dict[Any, Any]:
    if type(v) is not dict:
        raise ValueError(f"expected object, got {type(v).__name__}")
    return v


_wire_check_dict._caravan_identity_gate = True  # type: ignore[attr-defined]


def _make_wire_key_gate(
    struct_name: str, allowed_wire_keys: frozenset[str]
) -> Callable[[Any], dict[Any, Any]]:
    def _check(v: Any) -> dict[Any, Any]:
        if type(v) is not dict:
            raise ValueError(f"expected object for {struct_name}, got {type(v).__name__}")
        for k in v:
            if type(k) is not str or k not in allowed_wire_keys:
                raise ValueError(f"unknown field {_short_repr(k)} for {struct_name}")
        return v

    _check._caravan_identity_gate = True  # type: ignore[attr-defined]
    return _check


def _wire_check_list(v: Any) -> list[Any]:
    if type(v) is not list:
        raise ValueError(f"expected array, got {type(v).__name__}")
    return v


_wire_check_list._caravan_identity_gate = True  # type: ignore[attr-defined]


def _wire_check_tuple(v: Any) -> tuple[Any, ...]:
    if type(v) is not list:
        raise ValueError(f"expected array for tuple, got {type(v).__name__}")
    return tuple(v)


def _python_check_int(v: Any) -> int:
    if type(v) is not int:
        raise ValueError(f"expected integer, got {type(v).__name__}")
    return v


def _python_check_float(v: Any) -> float:
    if type(v) not in (int, float):
        raise ValueError(f"expected number, got {type(v).__name__}")
    try:
        fval = float(v)
    except OverflowError as exc:
        raise ValueError("number overflows IEEE-754 float range") from exc
    if not math.isfinite(fval):
        raise ValueError("non-finite float is not allowed")
    return fval


def _python_check_deque(v: Any) -> collections.deque[Any]:
    if not isinstance(v, collections.deque):
        raise ValueError(f"expected deque, got {type(v).__name__}")
    return v


class _DefaultBox:
    """Sentinel wrapping a Python field default when ``validate_default=True``."""

    __slots__ = ("value",)

    def __init__(self, value: Any) -> None:
        self.value = value


def _unwrap_default_box(v: Any) -> Any:
    if type(v) is not _DefaultBox:
        raise ValueError("not a Python default value")
    return v.value


_unwrap_default_box._caravan_internal_before = True  # type: ignore[attr-defined]


def _make_default_box_factory(default: Any) -> Callable[[], _DefaultBox]:
    def _factory() -> _DefaultBox:
        return _DefaultBox(copy.deepcopy(default))

    return _factory


def _wrap_default_factory(
    factory: Callable[..., Any], takes_data: bool
) -> Callable[..., _DefaultBox]:
    if takes_data:
        def _factory_with_data(data: dict[str, Any]) -> _DefaultBox:
            return _DefaultBox(factory(data))

        return _factory_with_data

    def _factory_no_data() -> _DefaultBox:
        return _DefaultBox(factory())

    return _factory_no_data


def _is_namedtuple_cls(obj: Any) -> bool:
    return isinstance(obj, type) and issubclass(obj, tuple) and hasattr(obj, "_fields")


def _wrap_before(
    fn: Callable[[Any], Any],
    schema: dict[str, Any],
    *,
    ref: str | None = None,
) -> dict[str, Any]:
    """Wrap ``schema`` in a before-validator, hoisting any ``ref`` onto the wrapper."""
    hoisted_ref = ref if ref is not None else schema.pop("ref", None)
    return core_schema.no_info_before_validator_function(
        fn,
        schema,
        ref=hoisted_ref,
        metadata={"caravan_internal_before": True},
    )


def _extract_str_config(cfg: dict[str, Any]) -> dict[str, Any] | None:
    mapping = {
        "str_strip_whitespace": "strip_whitespace",
        "str_to_lower": "to_lower",
        "str_to_upper": "to_upper",
        "str_min_length": "min_length",
        "str_max_length": "max_length",
    }
    out = {dst: cfg[src] for src, dst in mapping.items() if src in cfg}
    return out or None


def _str_cfg_key(str_cfg: dict[str, Any] | None) -> str:
    if not str_cfg:
        return ""
    return ",".join(f"{k}={v!r}" for k, v in sorted(str_cfg.items()))


def _collect_referenced_defs(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    *,
    stop_refs: frozenset[str] = frozenset(),
) -> list[str]:
    """Collect transitive ``definition-ref`` names from ``defs`` referenced by ``schema``."""
    if not defs:
        return []
    found: list[str] = []
    seen: set[str] = set()
    queue: list[Any] = [schema]
    while queue:
        node = queue.pop()
        if isinstance(node, dict):
            if node.get("type") == "definition-ref":
                ref_name = node.get("schema_ref")
                if isinstance(ref_name, str) and ref_name in defs and ref_name not in seen:
                    seen.add(ref_name)
                    found.append(ref_name)
                    if ref_name not in stop_refs:
                        queue.append(defs[ref_name])
            else:
                for val in node.values():
                    if isinstance(val, (dict, list, tuple)):
                        queue.append(val)
        elif isinstance(node, (list, tuple)):
            for item in node:
                if isinstance(item, (dict, list, tuple)):
                    queue.append(item)
    return found


_VALIDATOR_CONFIG = core_schema.CoreConfig(hide_input_in_errors=True)
_DICT_CHUNK_SIZE = 32


def _probe_dict_fail_fast() -> bool:
    try:
        probe = core_schema.dict_schema(
            core_schema.str_schema(), core_schema.int_schema(), fail_fast=True
        )
        SchemaValidator(probe).validate_python({"a": "x", "b": "y"})
    except TypeError:
        return False
    except ValidationError as exc:
        return exc.error_count() == 1
    return False


_HAS_NATIVE_DICT_FAIL_FAST = _probe_dict_fail_fast()


def _make_fail_fast_dict_schema(
    base_dict_schema: dict[str, Any],
    *,
    check_wire_dict: bool,
    ref: str | None = None,
) -> dict[str, Any]:
    """Return a fail-fast (or chunked-bounded on older pydantic-core) dict schema."""
    inner = dict(base_dict_schema)
    inner_ref = ref if ref is not None else inner.pop("ref", None)
    if _HAS_NATIVE_DICT_FAIL_FAST:
        inner["fail_fast"] = True
        if check_wire_dict:
            return _wrap_before(_wire_check_dict, inner, ref=inner_ref)
        if inner_ref is not None:
            inner["ref"] = inner_ref
        return inner

    inner.pop("fail_fast", None)
    min_len = inner.pop("min_length", None)
    max_len = inner.pop("max_length", None)
    len_validator: SchemaValidator | None = None
    if min_len is not None or max_len is not None:
        len_schema: dict[str, Any] = {
            "type": "dict",
            "keys_schema": core_schema.any_schema(),
            "values_schema": core_schema.any_schema(),
        }
        if min_len is not None:
            len_schema["min_length"] = min_len
        if max_len is not None:
            len_schema["max_length"] = max_len
        len_validator = _make_schema_validator(len_schema)

    def _chunk_wrap(v: Any, handler: Callable[[Any], Any]) -> Any:
        if check_wire_dict:
            if type(v) is not dict:
                raise ValueError(f"expected object, got {type(v).__name__}")
        elif not isinstance(v, dict):
            return handler(v)
        if len_validator is not None:
            n = len(v)
            if (min_len is not None and n < min_len) or (max_len is not None and n > max_len):
                len_validator.validate_python(v)
        if len(v) <= _DICT_CHUNK_SIZE:
            return handler(v)
        out_dict: dict[Any, Any] = {}
        it = iter(v.items())
        while chunk := dict(itertools.islice(it, _DICT_CHUNK_SIZE)):
            out_dict.update(handler(chunk))
        return out_dict

    _chunk_wrap._caravan_chunked_dict = True  # type: ignore[attr-defined]
    _chunk_wrap._caravan_min_length = min_len  # type: ignore[attr-defined]
    _chunk_wrap._caravan_max_length = max_len  # type: ignore[attr-defined]
    return core_schema.no_info_wrap_validator_function(_chunk_wrap, inner, ref=inner_ref)

# Bounded validation error reporting for ordinary and deep values alike.
_MAX_LISTED_ERRORS = 5
_MAX_LOCATION_CHARS = 2048
_MAX_REASON_CHARS = 256
_MAX_ERROR_MESSAGE_CHARS = 16384


def _make_schema_validator(schema: dict[str, Any]) -> SchemaValidator:
    return SchemaValidator(schema, config=_VALIDATOR_CONFIG)


def _cap_text(text: str, limit: int) -> str:
    if len(text) <= limit:
        return text
    return text[: max(limit - 3, 0)] + "..."


_SHORT_REPR = reprlib.Repr()
_SHORT_REPR.maxlevel = 2
_SHORT_REPR.maxstring = 120
_SHORT_REPR.maxother = 120
_SHORT_REPR.maxlist = 4
_SHORT_REPR.maxtuple = 4
_SHORT_REPR.maxdict = 4
_SHORT_REPR.maxset = 4
_SHORT_REPR.maxfrozenset = 4


def _short_repr(value: Any, limit: int = 120) -> str:
    if isinstance(value, str) and len(value) > limit:
        return repr(value[:limit]) + "..."
    if isinstance(value, (bytes, bytearray)) and len(value) > limit:
        return repr(bytes(value[:limit])) + "..."
    r = _SHORT_REPR.repr(value)
    return r if len(r) <= limit else r[:limit] + "..."


def _clean_reason(reason: str) -> str:
    if reason.startswith("Value error, "):
        reason = reason[len("Value error, ") :]
    if "\n" in reason:
        reason = " ".join(part.strip() for part in reason.splitlines() if part.strip())
    return _cap_text(reason, _MAX_REASON_CHARS)


class _FaultReport:
    """Bounded validation error collector: keeps the first ``limit`` faults and exact total."""

    __slots__ = ("items", "limit", "total")

    def __init__(self, limit: int = _MAX_LISTED_ERRORS) -> None:
        self.limit = limit
        self.items: list[tuple[tuple[int | str, ...], str]] = []
        self.total = 0

    @property
    def needs_detail(self) -> bool:
        return len(self.items) < self.limit

    def add(self, steps: tuple[int | str, ...], reason: str) -> None:
        self.total += 1
        if len(self.items) < self.limit:
            self.items.append((steps, _clean_reason(reason)))


def _flatten_nested_error(
    nested: _NestedError,
    prefix: tuple[int | str, ...],
    out: list[tuple[tuple[int | str, ...], str]],
) -> None:
    if nested.entries:
        for sub_steps, sub_item in nested.entries:
            if isinstance(sub_item, _NestedError):
                _flatten_nested_error(sub_item, (*prefix, *sub_steps), out)
            else:
                out.append(((*prefix, *sub_steps), sub_item))
    else:
        out.append(((*prefix, *nested.steps), str(nested)))


def _extract_error_faults(
    exc: ValidationError, prefix: tuple[int | str, ...] = ()
) -> list[tuple[tuple[int | str, ...], str]]:
    out: list[tuple[tuple[int | str, ...], str]] = []
    for error in exc.errors(include_url=False, include_input=False):
        inside = error.get("ctx", {}).get("error")
        if isinstance(inside, ValidationError):
            _flatten_nested_error(_nested_error(inside), (*prefix, *error["loc"]), out)
        elif isinstance(inside, _NestedError):
            _flatten_nested_error(inside, (*prefix, *error["loc"]), out)
        else:
            out.append(((*prefix, *error["loc"]), error["msg"]))
    return out


_LEAF_SCHEMA_TYPES = frozenset(
    {
        "none",
        "bool",
        "int",
        "float",
        "str",
        "bytes",
        "literal",
        "enum",
        "any",
        "date",
        "time",
        "datetime",
        "timedelta",
        "decimal",
        "uuid",
        "url",
        "multi-host-url",
    }
)


def _is_leaf_schema(node: dict[str, Any]) -> bool:
    st = node.get("type")
    if st in _LEAF_SCHEMA_TYPES:
        return True
    if st in ("nullable", "default", "custom-error", "function-before", "function-after"):
        inner = node.get("schema")
        return isinstance(inner, dict) and _is_leaf_schema(inner)
    return False


_FAIL_FAST_CONTAINER_TYPES = frozenset({"list", "tuple", "set", "frozenset", "deque", "dict"})

_TAP_ID_COUNTER = itertools.count(1)


class _DiagnosticTap:
    """Per-validation capture of inner inputs for failing tapped user callbacks.

    Empty on every valid decode (zero per-element allocations). When a failing
    user ``BeforeValidator``, ``WrapValidator``, or custom ``BaseModel.__init__``
    feeds an inner schema that contains a fail-fast container, the inner input
    is recorded on ``ValidationError`` unwind so Phase 2 diagnoses the remaining
    container elements without re-invoking the user callback.
    """

    __slots__ = ("_by_id", "log")

    def __init__(self) -> None:
        self.log: list[tuple[int, Any]] = []
        self._by_id: dict[int, collections.deque[Any]] | None = None

    def record(self, tap_id: int, value: Any) -> None:
        self.log.append((tap_id, value))

    def _index(self) -> dict[int, collections.deque[Any]]:
        by_id = self._by_id
        if by_id is None:
            by_id = {}
            for tap_id, value in self.log:
                by_id.setdefault(tap_id, collections.deque()).append(value)
            self._by_id = by_id
        return by_id

    def has(self, tap_id: int) -> bool:
        q = self._index().get(tap_id)
        return bool(q)

    def pop(self, tap_id: int) -> Any:
        return self._index()[tap_id].popleft()


_ACTIVE_TAP: contextvars.ContextVar[_DiagnosticTap | None] = contextvars.ContextVar(
    "_caravan_diagnostic_tap", default=None
)


def _make_tap_inner_wrap(tap_id: int) -> Callable[[Any, Callable[[Any], Any]], Any]:
    def _tap_inner(v2: Any, handler: Callable[[Any], Any]) -> Any:
        tap = _ACTIVE_TAP.get()
        if tap is None:
            return handler(v2)
        mark = len(tap.log)
        tap.record(tap_id, v2)
        res = handler(v2)
        del tap.log[mark:]
        return res

    _tap_inner._caravan_transparent_wrap = True  # type: ignore[attr-defined]
    return _tap_inner


def _make_user_wrap_interceptor(
    user_fn: Callable[..., Any], tap_id: int
) -> Callable[..., Any]:
    """Intercept a user ``WrapValidator`` so only the inner input of the
    escaping ``ValidationError`` / ``_NestedError`` remains in the active tap.

    Handles retries, fallbacks, re-raising an earlier attempt's error, and
    non-validation exceptions without re-invoking the user callback in Phase 2.
    """

    def _intercepted(*args: Any, **kwargs: Any) -> Any:
        tap = _ACTIVE_TAP.get()
        if tap is None or len(args) < 2:
            return user_fn(*args, **kwargs)
        orig_handler = args[1]
        base_mark = len(tap.log)
        attempts: list[tuple[BaseException, list[tuple[int, Any]]]] = []

        def _tracked_handler(
            input_value: Any, outer_location: str | int | None = None
        ) -> Any:
            del tap.log[base_mark:]
            tap.record(tap_id, (input_value, outer_location))
            try:
                res = orig_handler(input_value, outer_location)
            except BaseException as exc:
                attempts.append((exc, tap.log[base_mark:]))
                del tap.log[base_mark:]
                raise
            del tap.log[base_mark:]
            return res

        try:
            res = user_fn(args[0], _tracked_handler, *args[2:], **kwargs)
        except BaseException as escaped:
            del tap.log[base_mark:]
            for prev_exc, saved_slice in reversed(attempts):
                if prev_exc is escaped:
                    tap.log.extend(saved_slice)
                    break
            raise
        del tap.log[base_mark:]
        return res

    return _intercepted


def _rollback_tap_on_success(v: Any, handler: Callable[[Any], Any]) -> Any:
    tap = _ACTIVE_TAP.get()
    if tap is None:
        return handler(v)
    mark = len(tap.log)
    res = handler(v)
    del tap.log[mark:]
    return res


_rollback_tap_on_success._caravan_transparent_wrap = True  # type: ignore[attr-defined]


def _rollback_tap_outer_wrap(v: Any, handler: Callable[[Any], Any]) -> Any:
    tap = _ACTIVE_TAP.get()
    if tap is None:
        return handler(v)
    mark = len(tap.log)
    try:
        res = handler(v)
    except (ValidationError, _NestedError):
        raise
    except Exception:
        del tap.log[mark:]
        raise
    del tap.log[mark:]
    return res


_rollback_tap_outer_wrap._caravan_transparent_wrap = True  # type: ignore[attr-defined]


def _merged_defs_for_fail_fast(
    defs: dict[str, dict[str, Any]],
    extra_defs: dict[str, dict[str, Any] | None] | None,
) -> tuple[dict[str, dict[str, Any]], frozenset[str]]:
    if not extra_defs:
        return defs, frozenset()
    merged = dict(defs)
    pending: set[str] = set()
    for k, v in extra_defs.items():
        if isinstance(v, dict):
            merged[k] = v
        elif v is None:
            pending.add(k)
    return merged, frozenset(pending)


def _schema_has_fail_fast_container(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]] | None = None,
    *,
    pending_refs: frozenset[str] = frozenset(),
) -> bool:
    seen: set[int] = set()
    seen_refs: set[str] = set()
    stack: list[Any] = [schema]
    while stack:
        cur = stack.pop()
        if isinstance(cur, dict):
            obj_id = id(cur)
            if obj_id in seen:
                continue
            seen.add(obj_id)
            st = cur.get("type")
            if st in _FAIL_FAST_CONTAINER_TYPES:
                return True
            if st == "definition-ref":
                ref = cur.get("schema_ref")
                if isinstance(ref, str):
                    if ref in pending_refs:
                        return True
                    if defs and ref not in seen_refs:
                        seen_refs.add(ref)
                        target = defs.get(ref)
                        if isinstance(target, dict):
                            stack.append(target)
                continue
            if st == "function-plain":
                fn_spec = cur.get("function")
                if isinstance(fn_spec, dict) and fn_spec.get("type") == "no-info":
                    fn = fn_spec.get("function")
                    if getattr(fn, "_caravan_has_fail_fast", False):
                        return True
                    field_schemas = getattr(fn, "_caravan_field_schemas", None)
                    if isinstance(field_schemas, dict):
                        for fs in field_schemas.values():
                            if isinstance(fs, (dict, list, tuple)):
                                stack.append(fs)
                    inner_s = getattr(fn, "_caravan_inner_schema", None)
                    if isinstance(inner_s, dict):
                        stack.append(inner_s)
                    check_s = getattr(fn, "_caravan_check_only_schema", None)
                    if isinstance(check_s, dict):
                        stack.append(check_s)
            for val in cur.values():
                if isinstance(val, (dict, list, tuple)):
                    stack.append(val)
        elif isinstance(cur, (list, tuple)):
            for item in cur:
                if isinstance(item, (dict, list, tuple)):
                    stack.append(item)
    return False


def _choice_base_label(schema: dict[str, Any], depth: int = 0) -> str:
    if depth > 4:
        return str(schema.get("type") or "choice")
    st = schema.get("type")
    if st in ("model", "dataclass", "typed-dict", "named-tuple", "enum"):
        cls = schema.get("cls")
        if isinstance(cls, type):
            return cls.__name__
    if st in ("list", "set", "frozenset", "deque"):
        item = schema.get("items_schema")
        if isinstance(item, dict):
            return f"{st}[{_choice_base_label(item, depth + 1)}]"
        return str(st)
    if st == "dict":
        ks = schema.get("keys_schema")
        vs = schema.get("values_schema")
        kl = _choice_base_label(ks, depth + 1) if isinstance(ks, dict) else "any"
        vl = _choice_base_label(vs, depth + 1) if isinstance(vs, dict) else "any"
        return f"dict[{kl},{vl}]"
    if st == "tuple":
        items = schema.get("items_schema", ())
        if items:
            parts = ",".join(
                _choice_base_label(s, depth + 1) if isinstance(s, dict) else "any"
                for s in items[:4]
            )
            return f"tuple[{parts}]"
        return "tuple"
    if st == "nullable":
        inner = schema.get("schema")
        return f"optional[{_choice_base_label(inner, depth + 1)}]" if isinstance(inner, dict) else "nullable"
    if st in ("default", "custom-error", "function-before", "function-after", "function-wrap"):
        inner = schema.get("schema")
        if isinstance(inner, dict):
            return _choice_base_label(inner, depth + 1)
    if st == "chain":
        steps = schema.get("steps", ())
        if steps and isinstance(steps[-1], dict):
            return _choice_base_label(steps[-1], depth + 1)
    if st == "function-plain":
        fn_spec = schema.get("function")
        if isinstance(fn_spec, dict):
            fn = fn_spec.get("function")
            model_name = getattr(fn, "_caravan_model_name", None)
            if isinstance(model_name, str):
                return model_name
    if st == "definition-ref":
        ref = schema.get("schema_ref")
        if isinstance(ref, str):
            return ref.split(":", 1)[0]
    if st == "definitions":
        inner = schema.get("schema")
        if isinstance(inner, dict):
            return _choice_base_label(inner, depth + 1)
    return str(st or "choice")


def _label_union_choices(choices: list[Any]) -> list[tuple[dict[str, Any], str]]:
    """Assign pairwise-distinct labels to every choice of a union schema."""
    raw: list[tuple[dict[str, Any], str]] = []
    counts: dict[str, int] = {}
    for ch in choices:
        if isinstance(ch, tuple):
            ch_s, lbl = ch[0], str(ch[1])
        else:
            ch_s = ch
            lbl = _choice_base_label(ch_s) if isinstance(ch_s, dict) else "choice"
        raw.append((ch_s, lbl))
        counts[lbl] = counts.get(lbl, 0) + 1
    if len(counts) == len(raw):
        return raw
    used: set[str] = set()
    labeled: list[tuple[dict[str, Any], str]] = []
    for idx, (ch_s, lbl) in enumerate(raw):
        if counts[lbl] > 1 or lbl in used:
            cand = f"{lbl}#{idx}"
            while cand in used:
                cand = f"{cand}_"
            lbl = cand
        used.add(lbl)
        labeled.append((ch_s, lbl))
    return labeled


def _wrap_union_for_tap(
    union_schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    extra_defs: dict[str, dict[str, Any] | None] | None = None,
) -> dict[str, Any]:
    merged, pending = _merged_defs_for_fail_fast(defs, extra_defs)
    if not _schema_has_fail_fast_container(union_schema, merged, pending_refs=pending):
        return union_schema
    ref = union_schema.pop("ref", None)
    return core_schema.no_info_wrap_validator_function(
        _rollback_tap_on_success, union_schema, ref=ref
    )


def _node_tap_id(node: dict[str, Any]) -> int | None:
    meta = node.get("metadata")
    if isinstance(meta, dict):
        tid = meta.get("caravan_tap_id")
        if isinstance(tid, int):
            return tid
    st = node.get("type")
    if st == "function-wrap":
        fn_spec = node.get("function")
        if isinstance(fn_spec, dict) and getattr(
            fn_spec.get("function"), "_caravan_transparent_wrap", False
        ):
            inner = node.get("schema")
            if isinstance(inner, dict):
                return _node_tap_id(inner)
    if st == "function-plain":
        fn_spec = node.get("function")
        if isinstance(fn_spec, dict):
            tid = getattr(fn_spec.get("function"), "_caravan_tap_id", None)
            if isinstance(tid, int):
                return tid
    return None


def _is_internal_before_node(node: dict[str, Any]) -> bool:
    meta = node.get("metadata")
    if isinstance(meta, dict) and meta.get("caravan_internal_before"):
        return True
    fn_spec = node.get("function")
    if isinstance(fn_spec, dict):
        fn = fn_spec.get("function")
        if getattr(fn, "_caravan_internal_before", False) or getattr(
            fn, "_caravan_identity_gate", False
        ):
            return True
    return False


def _attach_callback_tap(
    node: dict[str, Any],
    raw_inner: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    extra_defs: dict[str, dict[str, Any] | None] | None = None,
) -> dict[str, Any]:
    """Instrument a user ``function-before`` or ``function-wrap`` node when its
    inner schema contains a fail-fast container so Phase 2 reuses the inner
    input instead of re-invoking the user callback."""
    st = node.get("type")
    if st == "function-before" and _is_internal_before_node(node):
        return node
    if st == "function-wrap":
        fn_spec = node.get("function")
        if isinstance(fn_spec, dict):
            fn = fn_spec.get("function")
            if getattr(fn, "_caravan_chunked_dict", False) or getattr(
                fn, "_caravan_transparent_wrap", False
            ):
                return node
    inner = node.get("schema")
    if not isinstance(inner, dict):
        return node
    merged, pending = _merged_defs_for_fail_fast(defs, extra_defs)
    if not (
        _schema_has_fail_fast_container(raw_inner, defs)
        or _schema_has_fail_fast_container(inner, merged, pending_refs=pending)
    ):
        return node
    tap_id = next(_TAP_ID_COUNTER)
    node["metadata"] = {**dict(node.get("metadata") or {}), "caravan_tap_id": tap_id}
    if st == "function-wrap":
        fn_spec = node.get("function")
        if not isinstance(fn_spec, dict) or not callable(fn_spec.get("function")):
            return node
        node["function"] = {
            **fn_spec,
            "function": _make_user_wrap_interceptor(fn_spec["function"], tap_id),
        }
        return node
    inner_ref = inner.pop("ref", None)
    node["schema"] = core_schema.no_info_wrap_validator_function(
        _make_tap_inner_wrap(tap_id), inner, ref=inner_ref
    )
    return node


class _Validator:
    """A compiled schema, in two forms.

    An ordinary value is validated by the schema as it is. A deeply nested one
    (``_stack``) is validated by the same schema with each definition compiled
    by itself and entered through ``_entrance``, until what is left is ordinary: Pydantic counts the entries of
    recursive types within one validation and refuses the 256th (fewer on some
    platforms), although a type may need more than one entry for each level of
    the value.
    """

    __slots__ = (
        "_by_definition",
        "_defs_count",
        "_full_schema",
        "_has_fail_fast",
        "_ordinary",
        "_schema",
        "_sub_lock",
        "_sub_validators",
    )

    def __init__(self, schema: dict[str, Any]) -> None:
        self._ordinary = _make_schema_validator(schema)
        self._full_schema = schema
        self._has_fail_fast = _schema_has_fail_fast_container(schema)
        self._schema = schema if schema.get("type") == "definitions" else None
        self._defs_count = len(schema.get("definitions", ())) if self._schema is not None else 0
        self._by_definition: SchemaValidator | None = None
        self._sub_validators: dict[int, _Validator] = {}
        self._sub_lock = threading.Lock()

    @property
    def has_fail_fast_container(self) -> bool:
        return self._has_fail_fast

    @property
    def current(self) -> SchemaValidator:
        """The form for the value this thread is decoding."""
        if self._schema is None or not _stack.in_deep_value():
            return self._ordinary
        max_rem = _stack.max_remaining()
        if (
            _stack.at_thread_start()
            and max_rem is not None
            and max_rem * max(self._defs_count, 1) <= _stack._STEPS + _stack.ORDINARY_NESTING
        ):
            return self._ordinary
        if self._by_definition is None:
            with self._sub_lock:
                if self._by_definition is None:
                    self._by_definition = _compile_by_definition(self._schema)
        return self._by_definition

    def sub_validator(self, node: dict[str, Any], defs: dict[str, dict[str, Any]]) -> SchemaValidator:
        key = id(node)
        with self._sub_lock:
            cached = self._sub_validators.get(key)
        if cached is None:
            if defs and node.get("type") != "definitions":
                needed = _collect_referenced_defs(node, defs)
                if needed:
                    wrapped: dict[str, Any] = core_schema.definitions_schema(
                        node, [defs[r] for r in needed]
                    )
                else:
                    wrapped = node
            else:
                wrapped = node
            cached = _Validator(wrapped)
            with self._sub_lock:
                self._sub_validators.setdefault(key, cached)
                cached = self._sub_validators[key]
        return cached.current


def _rewrite_def_refs(node: Any, ref_map: dict[str, str]) -> Any:
    if isinstance(node, dict):
        if node.get("type") == "definition-ref":
            target = ref_map.get(node.get("schema_ref", ""))
            if target is not None:
                out = dict(node)
                out["schema_ref"] = target
                return out
            return node
        changed = False
        out_d: dict[str, Any] = {}
        for k, v in node.items():
            nv = _rewrite_def_refs(v, ref_map)
            if nv is not v:
                changed = True
            out_d[k] = nv
        return out_d if changed else node
    if isinstance(node, list):
        changed = False
        out_l: list[Any] = []
        for item in node:
            ni = _rewrite_def_refs(item, ref_map)
            if ni is not item:
                changed = True
            out_l.append(ni)
        return out_l if changed else node
    if isinstance(node, tuple):
        changed = False
        out_t: list[Any] = []
        for item in node:
            ni = _rewrite_def_refs(item, ref_map)
            if ni is not item:
                changed = True
            out_t.append(ni)
        return tuple(out_t) if changed else node
    return node


def _compile_by_definition(schema: dict[str, Any]) -> SchemaValidator:
    bodies = {
        d["ref"]: {key: part for key, part in d.items() if key != "ref"}
        for d in schema["definitions"]
    }

    def compiler(inner: dict[str, Any], definitions: list[Any]) -> Callable[[], SchemaValidator]:
        return lambda: _make_schema_validator(core_schema.definitions_schema(inner, definitions))

    stride = max(1, _stack._STEPS // max(len(bodies), 1))
    entrances: list[Any] = []
    if stride == 1:
        for ref, body in bodies.items():
            ordinary = core_schema.definition_reference_schema(ref)
            enter = _entrance(
                compiler(body, entrances),
                compiler(ordinary, schema["definitions"]),
                stride=1,
            )
            entrances.append(core_schema.no_info_plain_validator_function(enter, ref=ref))
        return compiler(schema["schema"], entrances)()

    # Unroll ``stride`` recursive levels with distinct definition refs so each
    # thread runs ``stride`` levels natively in Rust before crossing Python.
    unrolled_defs: list[Any] = []
    stage_maps = [
        {ref: (f"{ref}#s{k}" if k > 0 else ref) for ref in bodies} for k in range(stride)
    ]
    enter_map = {ref: f"{ref}#enter" for ref in bodies}
    for k in range(stride):
        next_map = stage_maps[k + 1] if k + 1 < stride else enter_map
        for ref, body in bodies.items():
            rewritten = dict(_rewrite_def_refs(body, next_map))
            rewritten["ref"] = stage_maps[k][ref]
            unrolled_defs.append(rewritten)
    for ref in bodies:
        ordinary = core_schema.definition_reference_schema(ref)
        enter = _entrance(
            compiler(core_schema.definition_reference_schema(ref), unrolled_defs),
            compiler(ordinary, schema["definitions"]),
            stride=stride,
        )
        unrolled_defs.append(
            core_schema.no_info_plain_validator_function(enter, ref=enter_map[ref])
        )
    return compiler(schema["schema"], unrolled_defs)()


class _NestedError(ValueError):
    """What is wrong in a deeply nested value, and the steps from the point of
    entry to it. Each entry reports one error: quoting the whole report of the
    entry inside it would repeat the innermost one at every level."""

    def __init__(
        self,
        steps: tuple[int | str, ...],
        reason: str,
        entries: list[tuple[tuple[int | str, ...], str | _NestedError]] | None = None,
    ) -> None:
        super().__init__(reason)
        self.steps = steps
        self.entries = entries


# Past this many errors only their number is given inside an inner step.
_MAX_ERRORS = 1000


def _nested_error(exc: ValidationError) -> _NestedError:
    if exc.error_count() > _MAX_ERRORS:
        return _NestedError((), f"{exc.error_count()} errors")
    errors = exc.errors(include_url=False, include_input=False)
    entries: list[tuple[tuple[int | str, ...], str | _NestedError]] = []
    first_steps: tuple[int | str, ...] = ()
    first_reason = ""
    for error in errors:
        loc = tuple(error["loc"])
        inside = error.get("ctx", {}).get("error")
        if isinstance(inside, ValidationError):
            inside = _nested_error(inside)
        if isinstance(inside, _NestedError):
            entries.append((loc, inside))
            if not first_reason:
                first_steps = (*loc, *inside.steps)
                first_reason = str(inside)
        else:
            reason = _clean_reason(error["msg"])
            entries.append((loc, reason))
            if not first_reason:
                first_steps = loc
                first_reason = reason
    return _NestedError(first_steps, first_reason, entries=entries)


def _format_fault_report(path: str, report: _FaultReport) -> str:
    if report.total == 1 and len(report.items) == 1:
        loc, reason = report.items[0]
        full_loc = _cap_text(_jsontext.place(path, loc), _MAX_LOCATION_CHARS)
        return _cap_text(f"{full_loc}: {reason}", _MAX_ERROR_MESSAGE_CHARS)
    base = _cap_text(path, _MAX_LOCATION_CHARS)
    parts = [
        f"{_cap_text(_jsontext.place(path, loc), _MAX_LOCATION_CHARS)}: {reason}"
        for loc, reason in report.items
    ]
    if report.total <= len(report.items):
        msg = f"{base}: {report.total} validation errors: {'; '.join(parts)}"
    else:
        shown = len(report.items)
        rem = report.total - shown
        msg = (
            f"{base}: {report.total} validation errors (showing first {shown}): "
            f"{'; '.join(parts)}; and {rem} more"
        )
    return _cap_text(msg, _MAX_ERROR_MESSAGE_CHARS)


def _diagnose_validation_failure(
    validator_obj: _Validator,
    value: Any,
    path: str,
    orig_exc: ValidationError,
    tap: _DiagnosticTap | None = None,
) -> str:
    """Walk ``validator_obj``'s schema against ``value`` to collect the first
    ``_MAX_LISTED_ERRORS`` faults and count the exact total in bounded memory.

    Preserves the single-run guarantee for user constructors and validators:
    every node already evaluated in Phase 1 is skipped (when it passed),
    reused from ``orig_exc`` (when it has no fail-fast container), or resumed
    from the inner input captured in ``tap`` (when a user callback fed a
    fail-fast container). Every unvisited node is evaluated at most once.
    """
    report = _FaultReport(_MAX_LISTED_ERRORS)
    orig_faults = _extract_error_faults(orig_exc)

    # Fast path: when the schema has no fail-fast container, Phase 1 already
    # collected every fault completely. Never re-run validators or __init__.
    if not validator_obj.has_fail_fast_container:
        for loc, msg in orig_faults:
            report.add(loc, msg)
        return _format_fault_report(path, report)

    after_skeleton_cache: dict[int, dict[str, Any]] = {}
    fields_skeleton_cache: dict[int, dict[str, Any]] = {}

    def _any_or_default(fs: dict[str, Any], is_present: bool) -> dict[str, Any]:
        if fs.get("type") == "default":
            if not is_present and fs.get("validate_default"):
                return fs
            out_d = dict(fs)
            out_d["schema"] = core_schema.any_schema()
            out_d["validate_default"] = False
            out_d.pop("ref", None)
            return out_d
        return core_schema.any_schema()

    def _make_fields_skeleton(
        fnode: dict[str, Any], present_keys: set[str]
    ) -> dict[str, Any]:
        kind = fnode.get("type")
        has_absent_validate_default = False
        if kind == "dataclass-args":
            for fdef in fnode.get("fields", ()):
                alias = fdef.get("validation_alias")
                wk = alias if isinstance(alias, str) else fdef["name"]
                fs = fdef.get("schema", {})
                if wk not in present_keys and fs.get("type") == "default" and fs.get("validate_default"):
                    has_absent_validate_default = True
                    break
        else:
            for fname, fdef in fnode.get("fields", {}).items():
                alias = fdef.get("validation_alias")
                wk = alias if isinstance(alias, str) else fname
                fs = fdef.get("schema", {})
                if wk not in present_keys and fs.get("type") == "default" and fs.get("validate_default"):
                    has_absent_validate_default = True
                    break
        if not has_absent_validate_default:
            cached = fields_skeleton_cache.get(id(fnode))
            if cached is not None:
                return cached
        skel = dict(fnode)
        skel.pop("ref", None)
        if kind == "dataclass-args":
            new_list: list[dict[str, Any]] = []
            for fdef in fnode.get("fields", ()):
                alias = fdef.get("validation_alias")
                wk = alias if isinstance(alias, str) else fdef["name"]
                fcopy = dict(fdef)
                fcopy["schema"] = _any_or_default(fdef["schema"], wk in present_keys)
                new_list.append(fcopy)
            skel["fields"] = new_list
        else:
            new_map: dict[str, dict[str, Any]] = {}
            for fname, fdef in fnode.get("fields", {}).items():
                alias = fdef.get("validation_alias")
                wk = alias if isinstance(alias, str) else fname
                fcopy = dict(fdef)
                fcopy["schema"] = _any_or_default(fdef["schema"], wk in present_keys)
                new_map[fname] = fcopy
            skel["fields"] = new_map
        if not has_absent_validate_default:
            fields_skeleton_cache[id(fnode)] = skel
        return skel

    def _index_faults(
        faults: list[tuple[tuple[int | str, ...], str]],
    ) -> tuple[
        dict[tuple[int | str, ...], list[tuple[tuple[int | str, ...], str]]],
        dict[tuple[int | str, ...], list[tuple[tuple[int | str, ...], str]]],
    ]:
        exact: dict[tuple[int | str, ...], list[tuple[tuple[int | str, ...], str]]] = {}
        subtree: dict[tuple[int | str, ...], list[tuple[tuple[int | str, ...], str]]] = {}
        for loc, msg in faults:
            exact.setdefault(loc, []).append((loc, msg))
            for k in range(len(loc) + 1):
                subtree.setdefault(loc[:k], []).append((loc, msg))
        return exact, subtree

    def _run_validator_once(
        node: dict[str, Any],
        defs: dict[str, dict[str, Any]],
        v: Any,
        steps: tuple[int | str, ...],
        *,
        need_value: bool,
    ) -> tuple[bool, Any]:
        sub = validator_obj.sub_validator(node, defs)
        if not report.needs_detail and not need_value and _is_leaf_schema(node):
            if not sub.isinstance_python(v):
                report.total += 1
                return False, None
            return True, None
        try:
            res = sub.validate_python(v)
            return True, res
        except ValidationError as exc:
            if report.needs_detail:
                for loc, msg in _extract_error_faults(exc, steps):
                    report.add(loc, msg)
            else:
                report.total += exc.error_count()
            return False, None
        except ValueError as exc:
            report.add(steps, str(exc))
            return False, None

    def _check_len_bounds(
        node: dict[str, Any],
        defs: dict[str, dict[str, Any]],
        v: Any,
        steps: tuple[int | str, ...],
        min_len: int | None,
        max_len: int | None,
    ) -> bool:
        n = len(v)
        if (min_len is not None and n < min_len) or (max_len is not None and n > max_len):
            st_kind = node.get("type")
            if st_kind == "dict":
                skel: dict[str, Any] = {
                    "type": "dict",
                    "keys_schema": core_schema.any_schema(),
                    "values_schema": core_schema.any_schema(),
                }
            else:
                skel = {
                    "type": "list",
                    "items_schema": core_schema.any_schema(),
                }
            if min_len is not None:
                skel["min_length"] = min_len
            if max_len is not None:
                skel["max_length"] = max_len
            _run_validator_once(skel, defs, v, steps, need_value=False)
            return False
        return True

    def _run_tapped_unvisited(
        node: dict[str, Any],
        defs: dict[str, dict[str, Any]],
        v: Any,
        steps: tuple[int | str, ...],
        *,
        need_value: bool,
    ) -> tuple[bool, Any]:
        sub = validator_obj.sub_validator(node, defs)
        child_tap = _DiagnosticTap()
        tok = _ACTIVE_TAP.set(child_tap)
        try:
            res = sub.validate_python(v)
            return True, res
        except ValidationError as exc:
            _ACTIVE_TAP.reset(tok)
            tok = None  # type: ignore[assignment]
            sub_faults = _extract_error_faults(exc, steps)
            sub_exact, sub_subtree = _index_faults(sub_faults)
            before = report.total
            _walk(
                node,
                defs,
                v,
                steps,
                visited=True,
                need_value=False,
                orig_exact=sub_exact,
                orig_subtree=sub_subtree,
                active_tap=child_tap,
            )
            if report.total == before:
                for loc, msg in sub_faults:
                    report.add(loc, msg)
            return False, None
        except ValueError as exc:
            report.add(steps, str(exc))
            return False, None
        finally:
            if tok is not None:
                _ACTIVE_TAP.reset(tok)

    orig_exact_root, orig_subtree_root = _index_faults(orig_faults)

    def _walk(
        node: dict[str, Any],
        defs: dict[str, dict[str, Any]],
        v: Any,
        steps: tuple[int | str, ...],
        *,
        visited: bool,
        need_value: bool = False,
        orig_exact: dict[tuple[int | str, ...], list[tuple[tuple[int | str, ...], str]]] = orig_exact_root,
        orig_subtree: dict[tuple[int | str, ...], list[tuple[tuple[int | str, ...], str]]] = orig_subtree_root,
        active_tap: _DiagnosticTap | None = tap,
    ) -> tuple[bool, Any]:
        nonlocal report
        # Universal Phase-1 short-circuits:
        # 1. If Phase 1 visited this node and produced zero faults under it,
        #    it succeeded completely (even a fail-fast container emits >= 1 fault
        #    on failure). Skip without re-running any user callback.
        if visited and steps not in orig_subtree:
            return True, None
        # 2. If Phase 1 visited this node, it failed, and the node contains no
        #    fail-fast container, Phase 1 already collected all of its faults.
        if visited and not _schema_has_fail_fast_container(node, defs):
            for loc, msg in orig_subtree[steps]:
                report.add(loc, msg)
            return False, None
        # 3. If Phase 1 did not visit this node and it contains no fail-fast
        #    container, validate it once directly (single pass, no double run).
        if not visited and not _schema_has_fail_fast_container(node, defs):
            return _run_validator_once(node, defs, v, steps, need_value=need_value)

        st = node.get("type")

        def _recurse(
            sub_node: dict[str, Any],
            sub_defs: dict[str, dict[str, Any]],
            sub_v: Any,
            sub_steps: tuple[int | str, ...],
            *,
            visited: bool,
            need_value: bool = False,
        ) -> tuple[bool, Any]:
            return _walk(
                sub_node,
                sub_defs,
                sub_v,
                sub_steps,
                visited=visited,
                need_value=need_value,
                orig_exact=orig_exact,
                orig_subtree=orig_subtree,
                active_tap=active_tap,
            )

        if st == "definitions":
            merged = {
                **defs,
                **{
                    d["ref"]: d
                    for d in node.get("definitions", ())
                    if isinstance(d, dict) and "ref" in d
                },
            }
            return _recurse(node["schema"], merged, v, steps, visited=visited, need_value=need_value)

        if st == "definition-ref":
            target = defs.get(node["schema_ref"])
            if target is None:
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            if _stack.nearly_full():
                return _stack.on_fresh_stack(
                    lambda: _recurse(
                        target, defs, v, steps, visited=visited, need_value=need_value
                    )
                )
            return _recurse(target, defs, v, steps, visited=visited, need_value=need_value)

        if st == "nullable":
            if v is None:
                return True, None
            return _recurse(node["schema"], defs, v, steps, visited=visited, need_value=need_value)

        if st in ("default", "custom-error"):
            if "schema" in node:
                return _recurse(node["schema"], defs, v, steps, visited=visited, need_value=need_value)

        if st == "lax-or-strict":
            inner = (
                node.get("strict_schema") or node.get("lax_schema")
                if node.get("strict")
                else node.get("lax_schema") or node.get("strict_schema")
            )
            if isinstance(inner, dict):
                return _recurse(inner, defs, v, steps, visited=visited, need_value=need_value)

        if st == "json-or-python":
            inner = node.get("python_schema")
            if isinstance(inner, dict):
                return _recurse(inner, defs, v, steps, visited=visited, need_value=need_value)

        if st == "function-wrap":
            fn_spec = node.get("function", {})
            fn = fn_spec.get("function") if fn_spec.get("type") == "no-info" else None
            inner = node.get("schema")
            if getattr(fn, "_caravan_transparent_wrap", False) and isinstance(inner, dict):
                return _recurse(inner, defs, v, steps, visited=visited, need_value=need_value)
            if getattr(fn, "_caravan_chunked_dict", False) and isinstance(inner, dict):
                if visited and steps in orig_exact:
                    for loc, msg in orig_exact[steps]:
                        report.add(loc, msg)
                    return False, None
                if not visited:
                    if type(v) is not dict and not isinstance(v, dict):
                        return _run_validator_once(node, defs, v, steps, need_value=need_value)
                    min_l = getattr(fn, "_caravan_min_length", None)
                    max_l = getattr(fn, "_caravan_max_length", None)
                    if not _check_len_bounds(inner, defs, v, steps, min_l, max_l):
                        return False, None
                return _recurse(inner, defs, v, steps, visited=visited, need_value=need_value)
            if visited:
                tap_id = _node_tap_id(node)
                if (
                    tap_id is not None
                    and active_tap is not None
                    and active_tap.has(tap_id)
                    and isinstance(inner, dict)
                ):
                    v2, location = active_tap.pop(tap_id)
                    inner_steps = steps if location is None else (*steps, location)
                    return _recurse(inner, defs, v2, inner_steps, visited=True, need_value=False)
                if steps in orig_exact:
                    for loc, msg in orig_exact[steps]:
                        report.add(loc, msg)
                    return False, None
                if steps in orig_subtree:
                    for loc, msg in orig_subtree[steps]:
                        report.add(loc, msg)
                    return False, None
                return True, None
            return _run_tapped_unvisited(node, defs, v, steps, need_value=need_value)

        if st in ("list", "set", "frozenset", "deque"):
            if not isinstance(v, (list, set, frozenset, collections.deque)):
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            if visited and steps in orig_exact:
                for loc, msg in orig_exact[steps]:
                    report.add(loc, msg)
                return False, None
            if not visited:
                if not _check_len_bounds(
                    node, defs, v, steps, node.get("min_length"), node.get("max_length")
                ):
                    return False, None
            before = report.total
            item_node = node.get("items_schema") or core_schema.any_schema()
            first_fail_idx = -1
            if visited:
                step_len = len(steps)
                fail_indices = [
                    loc[step_len]
                    for loc, _ in orig_subtree[steps]
                    if len(loc) > step_len and isinstance(loc[step_len], int)
                ]
                if fail_indices:
                    first_fail_idx = min(fail_indices)
            out_items: list[Any] = []
            for i, item in enumerate(v):
                if visited and first_fail_idx >= 0 and i < first_fail_idx:
                    continue
                elem_visited = visited and (first_fail_idx < 0 or i == first_fail_idx)
                want = need_value and not visited and report.total == before
                ok, val_out = _recurse(
                    item_node,
                    defs,
                    item,
                    (*steps, i),
                    visited=elem_visited,
                    need_value=want,
                )
                if want and ok:
                    out_items.append(val_out)
            if report.total > before:
                return False, None
            if need_value and not visited:
                if st == "set":
                    return True, set(out_items)
                if st == "frozenset":
                    return True, frozenset(out_items)
                if st == "deque":
                    return True, collections.deque(out_items)
                return True, out_items
            return True, None

        if st == "tuple":
            if not isinstance(v, (list, tuple)):
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            if visited and steps in orig_exact:
                for loc, msg in orig_exact[steps]:
                    report.add(loc, msg)
                return False, None
            items_list = node.get("items_schema", ())
            var_idx = node.get("variadic_item_index")
            before = report.total
            first_fail_idx = -1
            if visited:
                step_len = len(steps)
                fail_indices = [
                    loc[step_len]
                    for loc, _ in orig_subtree[steps]
                    if len(loc) > step_len and isinstance(loc[step_len], int)
                ]
                if fail_indices:
                    first_fail_idx = min(fail_indices)
            out_tuple: list[Any] = []
            if var_idx is None:
                if len(v) != len(items_list):
                    return _run_validator_once(node, defs, v, steps, need_value=need_value)
                for i, (item_s, item) in enumerate(zip(items_list, v, strict=True)):
                    if visited and first_fail_idx >= 0 and i < first_fail_idx:
                        continue
                    elem_visited = visited and (first_fail_idx < 0 or i == first_fail_idx)
                    want = need_value and not visited and report.total == before
                    ok, val_out = _recurse(
                        item_s, defs, item, (*steps, i), visited=elem_visited, need_value=want
                    )
                    if want and ok:
                        out_tuple.append(val_out)
            else:
                tail_len = len(items_list) - var_idx - 1
                if len(v) < len(items_list) - 1:
                    return _run_validator_once(node, defs, v, steps, need_value=need_value)
                mid_end = len(v) - tail_len
                var_schema = items_list[var_idx]
                for i in range(len(v)):
                    if visited and first_fail_idx >= 0 and i < first_fail_idx:
                        continue
                    elem_visited = visited and (first_fail_idx < 0 or i == first_fail_idx)
                    want = need_value and not visited and report.total == before
                    if i < var_idx:
                        elem_s = items_list[i]
                    elif i < mid_end:
                        elem_s = var_schema
                    else:
                        elem_s = items_list[var_idx + 1 + (i - mid_end)]
                    ok, val_out = _recurse(
                        elem_s, defs, v[i], (*steps, i), visited=elem_visited, need_value=want
                    )
                    if want and ok:
                        out_tuple.append(val_out)
            if report.total > before:
                return False, None
            return (True, tuple(out_tuple)) if (need_value and not visited) else (True, None)

        if st == "named-tuple":
            if not isinstance(v, (list, tuple)):
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            fields = node.get("fields", ())
            if len(v) != len(fields):
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            before = report.total
            out_nt: list[Any] = []
            for i, (fdef, item) in enumerate(zip(fields, v, strict=True)):
                want = need_value and not visited and report.total == before
                ok, val_out = _recurse(
                    fdef["schema"], defs, item, (*steps, i), visited=visited, need_value=want
                )
                if want and ok:
                    out_nt.append(val_out)
            if report.total > before:
                return False, None
            if need_value and not visited:
                return True, node["cls"](*out_nt)
            return True, None

        if st == "dict":
            if not isinstance(v, dict):
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            if visited and steps in orig_exact:
                for loc, msg in orig_exact[steps]:
                    report.add(loc, msg)
                return False, None
            if not visited:
                if not _check_len_bounds(
                    node, defs, v, steps, node.get("min_length"), node.get("max_length")
                ):
                    return False, None
            before = report.total
            ks = node.get("keys_schema") or core_schema.str_schema()
            vs = node.get("values_schema") or core_schema.any_schema()
            step_len = len(steps)
            visited_end = -1
            fail_key_idx = -1
            if visited:
                failing_keys = {
                    loc[step_len]
                    for loc, _ in orig_subtree[steps]
                    if len(loc) > step_len
                }
                for idx, k in enumerate(v):
                    if k in failing_keys:
                        fail_key_idx = idx
                        break
                if fail_key_idx >= 0 and not _HAS_NATIVE_DICT_FAIL_FAST:
                    visited_end = ((fail_key_idx // _DICT_CHUNK_SIZE) + 1) * _DICT_CHUNK_SIZE
            out_dict: dict[Any, Any] = {}
            for idx, (k, val) in enumerate(v.items()):
                entry_steps = (*steps, k)
                if visited and fail_key_idx >= 0:
                    if _HAS_NATIVE_DICT_FAIL_FAST:
                        if idx < fail_key_idx:
                            continue
                        entry_visited = idx == fail_key_idx
                    else:
                        if idx < visited_end and entry_steps not in orig_subtree:
                            continue
                        entry_visited = idx < visited_end
                else:
                    entry_visited = visited
                want = need_value and not visited and report.total == before
                key_steps = (*entry_steps, "[key]")
                if entry_visited and key_steps in orig_subtree:
                    for loc, msg in orig_subtree[key_steps]:
                        report.add(loc, msg)
                    k_ok, k_out = False, k
                elif not entry_visited:
                    k_ok, k_out = _recurse(ks, defs, k, entry_steps, visited=False, need_value=want)
                else:
                    k_ok, k_out = True, k
                # If key validation failed in Phase 1 before value ran, value was not visited.
                val_visited = entry_visited and (k_ok or entry_steps in orig_subtree)
                v_ok, v_out = _recurse(
                    vs, defs, val, entry_steps, visited=val_visited, need_value=want and k_ok
                )
                if want and k_ok and v_ok:
                    out_dict[k_out] = v_out
            if report.total > before:
                return False, None
            return (True, out_dict) if (need_value and not visited) else (True, None)

        if st in ("model-fields", "typed-dict", "dataclass-args"):
            if type(v) is not dict:
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            if visited and steps in orig_exact:
                for loc, msg in orig_exact[steps]:
                    report.add(loc, msg)
                return False, None
            before = report.total
            if st == "dataclass-args":
                field_items = [(fdef["name"], fdef) for fdef in node.get("fields", ())]
            else:
                field_items = list(node.get("fields", {}).items())
            default_total = bool(node.get("total", True))
            out_fields: dict[str, Any] = {}
            known_wire_keys: set[str] = set()
            for fname, fdef in field_items:
                alias = fdef.get("validation_alias")
                wire_key = alias if isinstance(alias, str) else fname
                if wire_key.startswith(LOCAL_FIELD_ALIAS_PREFIX):
                    continue
                known_wire_keys.add(wire_key)
                field_steps = (*steps, wire_key)
                if wire_key in v:
                    want = need_value and not visited and report.total == before
                    ok, fval = _recurse(
                        fdef["schema"],
                        defs,
                        v[wire_key],
                        field_steps,
                        visited=visited,
                        need_value=want,
                    )
                    if want and ok:
                        out_fields[wire_key] = fval
                else:
                    if visited:
                        if field_steps in orig_subtree:
                            for loc, msg in orig_subtree[field_steps]:
                                report.add(loc, msg)
                    else:
                        if st == "typed-dict":
                            is_req = bool(fdef.get("required", default_total))
                        else:
                            is_req = fdef.get("schema", {}).get("type") != "default"
                        if is_req:
                            report.add(field_steps, "Field required")
            if report.total > before:
                return False, None
            if visited:
                return True, None
            if need_value:
                prevalidated = {k: val for k, val in v.items() if k not in known_wire_keys}
                prevalidated.update(out_fields)
                skel = _make_fields_skeleton(node, set(out_fields.keys()))
                return _run_validator_once(skel, defs, prevalidated, steps, need_value=True)
            return True, None

        if st in ("model", "dataclass"):
            if "schema" in node:
                ok, _ = _recurse(
                    node["schema"], defs, v, steps, visited=visited, need_value=False
                )
                if not ok:
                    return False, None
            if visited and steps in orig_exact:
                for loc, msg in orig_exact[steps]:
                    report.add(loc, msg)
                return False, None
            if not visited:
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            return True, None

        if st == "function-before":
            if _is_internal_before_node(node):
                if visited and steps in orig_exact:
                    for loc, msg in orig_exact[steps]:
                        report.add(loc, msg)
                    return False, None
                fn_spec = node.get("function", {})
                if fn_spec.get("type") == "no-info":
                    fn = fn_spec["function"]
                    if visited and getattr(fn, "_caravan_identity_gate", False):
                        return _recurse(
                            node["schema"], defs, v, steps, visited=True, need_value=need_value
                        )
                    try:
                        v2 = fn(v)
                    except ValueError as exc:
                        report.add(steps, str(exc))
                        return False, None
                    return _recurse(
                        node["schema"], defs, v2, steps, visited=visited, need_value=need_value
                    )
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            if visited:
                tap_id = _node_tap_id(node)
                if (
                    tap_id is not None
                    and active_tap is not None
                    and active_tap.has(tap_id)
                ):
                    v2 = active_tap.pop(tap_id)
                    return _recurse(
                        node["schema"], defs, v2, steps, visited=True, need_value=False
                    )
                if steps in orig_exact:
                    for loc, msg in orig_exact[steps]:
                        report.add(loc, msg)
                    return False, None
                return True, None
            return _run_tapped_unvisited(node, defs, v, steps, need_value=need_value)

        if st == "function-after":
            if (
                visited
                and steps in orig_exact
                and not any(len(loc) > len(steps) for loc, _ in orig_subtree.get(steps, ()))
            ):
                for loc, msg in orig_exact[steps]:
                    report.add(loc, msg)
                return False, None
            ok, inner_val = _recurse(
                node["schema"],
                defs,
                v,
                steps,
                visited=visited,
                need_value=not visited,
            )
            if not ok:
                return False, None
            if visited:
                if steps in orig_exact:
                    for loc, msg in orig_exact[steps]:
                        report.add(loc, msg)
                    return False, None
                return True, None
            skel = after_skeleton_cache.get(id(node))
            if skel is None:
                skel = {**node, "schema": core_schema.any_schema()}
                skel.pop("ref", None)
                after_skeleton_cache[id(node)] = skel
            return _run_validator_once(skel, defs, inner_val, steps, need_value=need_value)

        if st == "chain":
            step_list = node.get("steps", ())
            if not step_list:
                return _run_validator_once(node, defs, v, steps, need_value=need_value)
            step0 = step_list[0]
            if (
                len(step_list) > 1
                and isinstance(step0, dict)
                and step0.get("metadata", {}).get("caravan_predecode")
            ):
                if visited and len(step_list) == 2:
                    s1_tap = _node_tap_id(step_list[1])
                    if s1_tap is not None and active_tap is not None and active_tap.has(s1_tap):
                        return _recurse(
                            step_list[1], defs, v, steps, visited=True, need_value=False
                        )
                ok0, v_pre = _recurse(step0, defs, v, steps, visited=False, need_value=True)
                if not ok0:
                    return False, None
                cur_val = v_pre
                for idx_s, next_step in enumerate(step_list[1:]):
                    want_s = need_value or (idx_s + 1 < len(step_list) - 1)
                    ok_s, cur_val = _recurse(
                        next_step, defs, cur_val, steps, visited=visited, need_value=want_s
                    )
                    if not ok_s:
                        return False, None
                return True, cur_val
            cur_val = v
            for idx_s, st_node in enumerate(step_list):
                want_s = need_value or (idx_s + 1 < len(step_list))
                ok_s, cur_val = _recurse(
                    st_node,
                    defs,
                    cur_val,
                    steps,
                    visited=visited and idx_s == 0,
                    need_value=want_s,
                )
                if not ok_s:
                    return False, None
            return True, cur_val

        if st == "function-plain":
            fn_spec = node.get("function", {})
            if fn_spec.get("type") == "no-info":
                fn = fn_spec["function"]
                lazy_pre = getattr(fn, "_caravan_lazy_predecode_schema", None)
                if callable(lazy_pre):
                    sub_s = lazy_pre()
                    if _stack.nearly_full():
                        return _stack.on_fresh_stack(
                            lambda: _recurse(
                                sub_s, defs, v, steps, visited=visited, need_value=need_value
                            )
                        )
                    return _recurse(sub_s, defs, v, steps, visited=visited, need_value=need_value)
                check_s = getattr(fn, "_caravan_check_only_schema", None)
                if isinstance(check_s, dict):
                    ok_c, _ = _recurse(
                        check_s, defs, v, steps, visited=visited, need_value=False
                    )
                    if not ok_c:
                        return False, None
                    return (True, v) if need_value else (True, None)
                field_schemas = getattr(fn, "_caravan_field_schemas", None)
                if field_schemas is not None:
                    if type(v) is not dict:
                        report.add(steps, f"expected object, got {type(v).__name__}")
                        return False, None
                    allow_unmapped = bool(getattr(fn, "_caravan_allow_unmapped", False))
                    before = report.total
                    out_pre: dict[str, Any] = {}
                    for k, val in v.items():
                        if type(k) is not str:
                            report.add(steps, f"object key must be string, got {type(k).__name__}")
                            return False, None
                        fs = field_schemas.get(k)
                        if fs is not None:
                            want = need_value and report.total == before
                            ok_f, fv_out = _recurse(
                                fs, defs, val, (*steps, k), visited=visited, need_value=want
                            )
                            if want and ok_f:
                                out_pre[k] = fv_out
                        elif allow_unmapped:
                            out_pre[k] = val
                        else:
                            report.add(steps, f"unknown field {_short_repr(k)}")
                            return False, None
                    if report.total > before:
                        return False, None
                    return (True, out_pre) if need_value else (True, None)
                inner_s = getattr(fn, "_caravan_inner_schema", None)
                if isinstance(inner_s, dict):
                    tap_id = getattr(fn, "_caravan_tap_id", None)
                    if visited:
                        if tap_id is not None and active_tap is not None and active_tap.has(tap_id):
                            v2 = active_tap.pop(tap_id)
                            return _recurse(
                                inner_s, defs, v2, steps, visited=True, need_value=False
                            )
                        if steps in orig_exact and not any(
                            len(loc) > len(steps) for loc, _ in orig_subtree.get(steps, ())
                        ):
                            for loc, msg in orig_exact[steps]:
                                report.add(loc, msg)
                            return False, None
                        if any(len(loc) > len(steps) for loc, _ in orig_subtree.get(steps, ())):
                            ok_i, _ = _recurse(
                                inner_s, defs, v, steps, visited=True, need_value=False
                            )
                            if not ok_i:
                                return False, None
                        if steps in orig_exact:
                            for loc, msg in orig_exact[steps]:
                                report.add(loc, msg)
                            return False, None
                        return True, None
                    if tap_id is not None:
                        return _run_tapped_unvisited(
                            node, defs, v, steps, need_value=need_value
                        )
                    return _run_validator_once(node, defs, v, steps, need_value=need_value)
            return _run_validator_once(node, defs, v, steps, need_value=need_value)

        if st == "tagged-union":
            disc = node.get("discriminator")
            choices_map = node.get("choices", {})
            if isinstance(disc, str) and type(v) is dict and disc in v:
                tag = v[disc]
                if isinstance(tag, str) and tag in choices_map:
                    return _recurse(
                        choices_map[tag], defs, v, steps, visited=visited, need_value=need_value
                    )
            return _run_validator_once(node, defs, v, steps, need_value=need_value)

        if st == "union":
            if (
                visited
                and steps in orig_exact
                and not any(len(loc) > len(steps) for loc, _ in orig_subtree.get(steps, ()))
            ):
                for loc, msg in orig_exact[steps]:
                    report.add(loc, msg)
                return False, None
            choices = node.get("choices", ())
            saved_report = report
            branch_reports: list[_FaultReport] = []
            try:
                for ch in choices:
                    if isinstance(ch, tuple):
                        ch_s, ch_label = ch[0], ch[1]
                    else:
                        ch_s, ch_label = ch, None
                    ch_steps = (*steps, ch_label) if ch_label is not None else steps
                    ch_visited = visited and ch_label is not None and ch_steps in orig_subtree
                    probe = _FaultReport(max(saved_report.limit - len(saved_report.items), 0))
                    report = probe
                    ok_ch, val_ch = _recurse(
                        ch_s,
                        defs,
                        v,
                        ch_steps,
                        visited=ch_visited,
                        need_value=(False if ch_visited else need_value),
                    )
                    if ok_ch and probe.total == 0:
                        return True, val_ch
                    branch_reports.append(probe)
            finally:
                report = saved_report
            for probe in branch_reports:
                for loc, reason in probe.items:
                    if len(report.items) < report.limit:
                        report.items.append((loc, reason))
                report.total += probe.total
            return False, None

        return _run_validator_once(node, defs, v, steps, need_value=need_value)

    _walk(validator_obj._full_schema, {}, value, (), visited=True, need_value=False)
    if report.total == 0:
        for loc, msg in orig_faults:
            report.add(loc, msg)
    return _format_fault_report(path, report)


def _entrance(
    compile_validator: Callable[[], SchemaValidator],
    compile_ordinary: Callable[[], SchemaValidator] | None = None,
    *,
    stride: int = 1,
) -> Callable[[Any], Any]:
    """Validates a value as an entry of a recursive type, by a validator of its
    own, compiled at the first entry because the type contains itself.
    ``compile_ordinary`` gives another one for a value that is not deeply nested."""
    compiled: list[Callable[[Any], Any]] = []
    lock = threading.Lock()

    def enter(v: Any) -> Any:
        if not compiled:
            with lock:
                if not compiled:
                    validate = compile_validator().validate_python
                    other = (
                        validate
                        if compile_ordinary is None
                        else compile_ordinary().validate_python
                    )
                    compiled.extend((validate, other))
        if not _stack.in_deep_value():
            return compiled[1](v)
        try:
            return _stack.step(compiled[0], v, compiled[1], stride=stride)
        except ValidationError as exc:
            raise _nested_error(exc) from None

    return enter


def _compile_python_validator(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    *,
    from_wire_predecode: bool,
    extra_defs: dict[str, dict[str, Any] | None] | None = None,
    self_overrides: dict[str, dict[str, Any]] | None = None,
) -> _Validator:
    ready_extra = {k: v for k, v in (extra_defs or {}).items() if v is not None}
    pool = {**defs, **ready_extra}
    stop_refs = frozenset(self_overrides.keys()) if self_overrides else frozenset()
    needed_refs = _collect_referenced_defs(schema, pool, stop_refs=stop_refs)
    if needed_refs:
        local_extra: dict[str, dict[str, Any] | None] = dict(ready_extra)
        transformed_defs: list[dict[str, Any]] = []
        emitted_refs: set[str] = set()
        for ref_name in needed_refs:
            if self_overrides and ref_name in self_overrides:
                transformed_defs.append(self_overrides[ref_name])
                emitted_refs.add(ref_name)
            elif ref_name in ready_extra:
                transformed_defs.append(ready_extra[ref_name])
                emitted_refs.add(ref_name)
            else:
                transformed = _transform_python_schema(
                    defs[ref_name],
                    defs,
                    from_wire_predecode=from_wire_predecode,
                    extra_defs=local_extra,
                )
                transformed_defs.append(transformed)
                emitted_refs.add(ref_name)
        for extra_ref, extra_schema in local_extra.items():
            if extra_schema is not None and extra_ref not in emitted_refs:
                transformed_defs.append(extra_schema)
                emitted_refs.add(extra_ref)
        return _Validator(core_schema.definitions_schema(schema, transformed_defs))
    return _Validator(schema)


_JSON_NULL = "null"
_JSON_BOOL = "bool"
_JSON_NUMBER = "number"
_JSON_STRING = "str"
_JSON_ARRAY = "array"
_JSON_OBJECT = "object"
_ALL_JSON_TYPES = frozenset(
    {_JSON_NULL, _JSON_BOOL, _JSON_NUMBER, _JSON_STRING, _JSON_ARRAY, _JSON_OBJECT}
)


def _schema_wire_json_types(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    _seen: frozenset[str] = frozenset(),
) -> frozenset[str]:
    """Return the set of JSON wire value types accepted by ``schema``."""
    st = schema.get("type")
    if st == "none":
        return frozenset({_JSON_NULL})
    if st == "bool":
        return frozenset({_JSON_BOOL})
    if st in ("int", "float"):
        return frozenset({_JSON_NUMBER})
    if st in ("str", "bytes", "enum"):
        return frozenset({_JSON_STRING})
    if st in ("list", "tuple", "set", "frozenset", "deque", "named-tuple"):
        return frozenset({_JSON_ARRAY})
    if st == "call":
        return frozenset({_JSON_ARRAY}) if _is_namedtuple_cls(schema.get("function")) else _ALL_JSON_TYPES
    if st in ("dict", "typed-dict", "dataclass", "dataclass-args", "model-fields", "tagged-union"):
        return frozenset({_JSON_OBJECT})
    if st == "model":
        if schema.get("root_model"):
            inner = schema.get("schema")
            return _schema_wire_json_types(inner, defs, _seen) if isinstance(inner, dict) else _ALL_JSON_TYPES
        return frozenset({_JSON_OBJECT})
    if st == "literal":
        out: set[str] = set()
        for lit in schema.get("expected", ()):
            if lit is None:
                out.add(_JSON_NULL)
            elif isinstance(lit, bool):
                out.add(_JSON_BOOL)
            elif isinstance(lit, (int, float)):
                out.add(_JSON_NUMBER)
            elif isinstance(lit, (str, enum.Enum)):
                out.add(_JSON_STRING)
            else:
                return _ALL_JSON_TYPES
        return frozenset(out)
    if st == "any":
        return _ALL_JSON_TYPES
    if st == "nullable":
        inner = schema.get("schema")
        base = _schema_wire_json_types(inner, defs, _seen) if isinstance(inner, dict) else _ALL_JSON_TYPES
        return base | frozenset({_JSON_NULL})
    if st in (
        "default",
        "function-before",
        "function-after",
        "function-wrap",
        "custom-error",
    ):
        inner = schema.get("schema")
        return _schema_wire_json_types(inner, defs, _seen) if isinstance(inner, dict) else _ALL_JSON_TYPES
    if st == "function-plain":
        ser = schema.get("serialization")
        if isinstance(ser, dict) and isinstance(ser.get("schema"), dict):
            return _schema_wire_json_types(ser["schema"], defs, _seen)
        return _ALL_JSON_TYPES
    if st == "chain":
        steps = schema.get("steps", ())
        return _schema_wire_json_types(steps[0], defs, _seen) if steps else _ALL_JSON_TYPES
    if st == "lax-or-strict":
        inner = schema.get("lax_schema") or schema.get("strict_schema")
        return _schema_wire_json_types(inner, defs, _seen) if isinstance(inner, dict) else _ALL_JSON_TYPES
    if st == "json-or-python":
        inner = schema.get("python_schema")
        return _schema_wire_json_types(inner, defs, _seen) if isinstance(inner, dict) else _ALL_JSON_TYPES
    if st == "union":
        acc: set[str] = set()
        for ch in schema.get("choices", ()):
            ch_s = ch[0] if isinstance(ch, tuple) else ch
            if isinstance(ch_s, dict):
                acc.update(_schema_wire_json_types(ch_s, defs, _seen))
        return frozenset(acc)
    if st == "definitions":
        new_defs = {
            **defs,
            **{
                d["ref"]: d
                for d in schema.get("definitions", ())
                if isinstance(d, dict) and "ref" in d
            },
        }
        return _schema_wire_json_types(schema["schema"], new_defs, _seen)
    if st == "definition-ref":
        ref_name = schema["schema_ref"]
        if ref_name in _seen or ref_name not in defs:
            return _ALL_JSON_TYPES
        return _schema_wire_json_types(defs[ref_name], defs, _seen | {ref_name})
    return _ALL_JSON_TYPES


def _schema_has_before_or_wrap_validator(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    _seen: frozenset[str] = frozenset(),
) -> bool:
    st = schema.get("type")
    if st in ("function-before", "function-wrap", "function-plain"):
        return True
    if st == "definitions":
        new_defs = {
            **defs,
            **{
                d["ref"]: d
                for d in schema.get("definitions", ())
                if isinstance(d, dict) and "ref" in d
            },
        }
        return _schema_has_before_or_wrap_validator(schema["schema"], new_defs, _seen)
    if st == "definition-ref":
        ref_name = schema["schema_ref"]
        if ref_name in _seen or ref_name not in defs:
            return False
        return _schema_has_before_or_wrap_validator(defs[ref_name], defs, _seen | {ref_name})
    if st in ("nullable", "default", "function-after", "custom-error"):
        inner = schema.get("schema")
        return isinstance(inner, dict) and _schema_has_before_or_wrap_validator(inner, defs, _seen)
    if st == "model" and schema.get("root_model"):
        inner = schema.get("schema")
        return isinstance(inner, dict) and _schema_has_before_or_wrap_validator(inner, defs, _seen)
    if st == "chain":
        return any(
            isinstance(step, dict) and _schema_has_before_or_wrap_validator(step, defs, _seen)
            for step in schema.get("steps", ())
        )
    if st == "lax-or-strict":
        inner = schema.get("lax_schema") or schema.get("strict_schema")
        return isinstance(inner, dict) and _schema_has_before_or_wrap_validator(inner, defs, _seen)
    if st == "json-or-python":
        inner = schema.get("python_schema")
        return isinstance(inner, dict) and _schema_has_before_or_wrap_validator(inner, defs, _seen)
    if st == "union":
        return any(
            isinstance(ch_s := (ch[0] if isinstance(ch, tuple) else ch), dict)
            and _schema_has_before_or_wrap_validator(ch_s, defs, _seen)
            for ch in schema.get("choices", ())
        )
    return False


def _schema_has_stage2_check(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    *,
    str_cfg: dict[str, Any] | None = None,
    _seen: frozenset[str] = frozenset(),
) -> bool:
    """Return True if ``schema`` can reject a value in Stage 2 after passing Stage 1."""
    st = schema.get("type")
    if st in (
        "function-before",
        "function-after",
        "function-wrap",
        "function-plain",
        "model",
        "model-fields",
        "dataclass",
        "dataclass-args",
        "typed-dict",
        "named-tuple",
        "call",
        "arguments",
    ):
        return True
    if st in ("int", "float"):
        return any(k in schema for k in ("gt", "ge", "lt", "le", "multiple_of"))
    if st == "str":
        if any(k in schema for k in ("min_length", "max_length", "pattern")):
            return True
        return bool(str_cfg and any(k in str_cfg for k in ("min_length", "max_length")))
    if st == "bytes":
        return any(k in schema for k in ("min_length", "max_length"))
    if st in ("list", "set", "frozenset", "deque"):
        if any(k in schema for k in ("min_length", "max_length")):
            return True
        items = schema.get("items_schema")
        return isinstance(items, dict) and _schema_has_stage2_check(
            items, defs, str_cfg=str_cfg, _seen=_seen
        )
    if st == "dict":
        if any(k in schema for k in ("min_length", "max_length")):
            return True
        ks = schema.get("keys_schema")
        vs = schema.get("values_schema")
        return (
            isinstance(ks, dict)
            and _schema_has_stage2_check(ks, defs, str_cfg=str_cfg, _seen=_seen)
        ) or (
            isinstance(vs, dict)
            and _schema_has_stage2_check(vs, defs, str_cfg=str_cfg, _seen=_seen)
        )
    if st == "tuple":
        if "variadic_item_index" not in schema:
            return True
        return any(
            isinstance(s, dict)
            and _schema_has_stage2_check(s, defs, str_cfg=str_cfg, _seen=_seen)
            for s in schema.get("items_schema", ())
        )
    if st in ("nullable", "default", "custom-error"):
        inner = schema.get("schema")
        return isinstance(inner, dict) and _schema_has_stage2_check(
            inner, defs, str_cfg=str_cfg, _seen=_seen
        )
    if st == "chain":
        steps = schema.get("steps", ())
        return len(steps) > 1 or (
            bool(steps)
            and isinstance(steps[0], dict)
            and _schema_has_stage2_check(steps[0], defs, str_cfg=str_cfg, _seen=_seen)
        )
    if st == "lax-or-strict":
        inner = schema.get("lax_schema") or schema.get("strict_schema")
        return isinstance(inner, dict) and _schema_has_stage2_check(
            inner, defs, str_cfg=str_cfg, _seen=_seen
        )
    if st == "json-or-python":
        inner = schema.get("python_schema")
        return isinstance(inner, dict) and _schema_has_stage2_check(
            inner, defs, str_cfg=str_cfg, _seen=_seen
        )
    if st == "union":
        return any(
            isinstance(ch_s := (ch[0] if isinstance(ch, tuple) else ch), dict)
            and _schema_has_stage2_check(ch_s, defs, str_cfg=str_cfg, _seen=_seen)
            for ch in schema.get("choices", ())
        )
    if st == "tagged-union":
        return True
    if st == "definitions":
        new_defs = {
            **defs,
            **{
                d["ref"]: d
                for d in schema.get("definitions", ())
                if isinstance(d, dict) and "ref" in d
            },
        }
        return _schema_has_stage2_check(
            schema["schema"], new_defs, str_cfg=str_cfg, _seen=_seen
        )
    if st == "definition-ref":
        ref_name = schema["schema_ref"]
        if ref_name in _seen or ref_name not in defs:
            return True
        return _schema_has_stage2_check(
            defs[ref_name], defs, str_cfg=str_cfg, _seen=_seen | {ref_name}
        )
    return False


def _union_defers_to_stage2(
    choices: list[Any] | tuple[Any, ...],
    defs: dict[str, dict[str, Any]],
    *,
    str_cfg: dict[str, Any] | None = None,
) -> bool:
    """Return True if Stage 1 must preserve the original JSON value for Stage-2 resolution."""
    concrete: list[dict[str, Any]] = []
    wildcards: list[dict[str, Any]] = []
    for ch in choices:
        ch_s = ch[0] if isinstance(ch, tuple) else ch
        if not isinstance(ch_s, dict):
            continue
        if _schema_has_before_or_wrap_validator(ch_s, defs):
            return True
        (wildcards if _is_any_core_schema(ch_s) else concrete).append(ch_s)
    ordered = [*concrete, *wildcards]
    for i in range(len(ordered) - 1):
        if not _schema_has_stage2_check(ordered[i], defs, str_cfg=str_cfg):
            continue
        types_i = _schema_wire_json_types(ordered[i], defs)
        for j in range(i + 1, len(ordered)):
            if types_i & _schema_wire_json_types(ordered[j], defs):
                return True
    return False


def _make_check_only_validator(check_schema: dict[str, Any]) -> Callable[[Any], Any]:
    """Validate wire conformance against ``check_schema`` while preserving the original JSON value."""
    checker = _make_schema_validator(check_schema)

    def _check_and_keep(v: Any) -> Any:
        try:
            checker.validate_python(v)
        except ValidationError as exc:
            raise _nested_error(exc) from None
        return v

    _check_and_keep._caravan_check_only_schema = check_schema  # type: ignore[attr-defined]
    return _check_and_keep


def _register_field_alias_keys(
    field_validators: dict[str, SchemaValidator],
    fname: str,
    fdef: dict[str, Any],
    validator: SchemaValidator,
) -> bool:
    """Register ``fname`` and any simple string ``validation_alias`` keys.

    Returns ``True`` if a non-string path alias was encountered (so unknown top-level
    keys should be deferred to Stage 2 instead of rejected in Stage 1).
    """
    field_validators[fname] = validator
    va = fdef.get("validation_alias")
    if va is None:
        return False
    if isinstance(va, str):
        field_validators[va] = validator
        return False
    if isinstance(va, list):
        if all(isinstance(item, list) and len(item) == 1 and isinstance(item[0], str) for item in va):
            for item in va:
                field_validators[item[0]] = validator
            return False
    return True


def _make_dict_fields_predecoder(
    field_validators: dict[str, SchemaValidator],
    *,
    allow_unmapped_keys: bool,
    field_schemas: dict[str, dict[str, Any]] | None = None,
) -> Callable[[Any], dict[str, Any]]:
    def _predecode(v: Any) -> dict[str, Any]:
        if type(v) is not dict:
            raise ValueError(f"expected object, got {type(v).__name__}")
        out: dict[str, Any] = {}
        entries: list[tuple[tuple[int | str, ...], str | _NestedError]] | None = None
        for k, val in v.items():
            if type(k) is not str:
                raise ValueError(f"object key must be string, got {type(k).__name__}")
            fv = field_validators.get(k)
            if fv is not None:
                try:
                    res = fv.validate_python(val)
                    if entries is None:
                        out[k] = res
                except ValidationError as exc:
                    nested = _nested_error(exc)
                    if entries is None:
                        entries = []
                    entries.append(((k,), nested))
            elif allow_unmapped_keys:
                if entries is None:
                    out[k] = val
            else:
                if entries is None:
                    raise ValueError(f"unknown field {_short_repr(k)}")
                entries.append(((), f"unknown field {_short_repr(k)}"))
        if entries is not None:
            first_k, first_item = entries[0]
            if isinstance(first_item, _NestedError):
                raise _NestedError((*first_k, *first_item.steps), str(first_item), entries=entries)
            raise _NestedError(first_k, first_item, entries=entries)
        return out

    if field_schemas is not None:
        _predecode._caravan_field_schemas = field_schemas  # type: ignore[attr-defined]
        _predecode._caravan_allow_unmapped = allow_unmapped_keys  # type: ignore[attr-defined]
    return _predecode


def _make_recursive_predecoder(
    target: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    str_cfg: dict[str, Any] | None,
    rec_map: dict[tuple[str, Any], Callable[[Any], Any]],
    ref_name: str,
) -> Callable[[Any], Any]:
    """Build or reuse a lazy recursive Stage-1 pre-decoder entrance.

    Exposes ``_caravan_has_fail_fast`` and ``_caravan_lazy_predecode_schema``
    so Phase-2 diagnostics traverse recursive ``@model_validator(mode="before")``
    models instead of stopping at the first failing container element.
    """
    eff_str_cfg = None if target.get("type") in ("model", "dataclass") else str_cfg
    key = (ref_name, _str_cfg_key(eff_str_cfg))
    cached = rec_map.get(key)
    if cached is not None:
        return cached

    schema_box: list[dict[str, Any] | None] = [None]
    lock = threading.Lock()

    def _get_schema() -> dict[str, Any]:
        s = schema_box[0]
        if s is None:
            with lock:
                s = schema_box[0]
                if s is None:
                    s = _wire_predecode_schema(
                        target,
                        defs,
                        str_cfg=eff_str_cfg,
                        _seen_refs=frozenset({ref_name}),
                        _recursive_entrances=rec_map,
                    )
                    schema_box[0] = s
        return s

    enter = _entrance(lambda: _make_schema_validator(_get_schema()))
    enter._caravan_has_fail_fast = _schema_has_fail_fast_container(target, defs)  # type: ignore[attr-defined]
    enter._caravan_lazy_predecode_schema = _get_schema  # type: ignore[attr-defined]
    rec_map[key] = enter
    return enter


def _wire_predecode_schema(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    *,
    str_cfg: dict[str, Any] | None = None,
    struct_binding: StructBinding | None = None,
    _seen_refs: frozenset[str] = frozenset(),
    _recursive_entrances: dict[tuple[str, Any], Callable[[Any], Any]] | None = None,
) -> dict[str, Any]:
    """Build a Stage-1 Wire 2 type/bounds check & wire-to-Python pre-decode schema.

    Runs BEFORE user ``BeforeValidator`` / ``WrapValidator`` / ``PlainValidator``
    and custom ``BaseModel.__init__`` so application code cannot bypass Wire 2
    type checks and receives decoded Python representations where unambiguous.
    """
    rec_map = _recursive_entrances if _recursive_entrances is not None else {}
    st = schema.get("type")

    if st == "definitions":
        new_defs = {
            **defs,
            **{
                d["ref"]: d
                for d in schema.get("definitions", ())
                if isinstance(d, dict) and "ref" in d
            },
        }
        return _wire_predecode_schema(
            schema["schema"],
            new_defs,
            str_cfg=str_cfg,
            struct_binding=struct_binding,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )

    if st == "definition-ref":
        ref_name = schema["schema_ref"]
        target = defs.get(ref_name)
        if target is None:
            return _wrap_before(_wire_check_any, core_schema.any_schema())
        if ref_name in _seen_refs:
            return core_schema.no_info_plain_validator_function(
                _make_recursive_predecoder(target, defs, str_cfg, rec_map, ref_name)
            )
        return _wire_predecode_schema(
            target,
            defs,
            str_cfg=str_cfg,
            _seen_refs=_seen_refs | {ref_name},
            _recursive_entrances=rec_map,
        )

    if st in (
        "function-before",
        "function-after",
        "function-wrap",
        "custom-error",
    ):
        if "schema" in schema:
            return _wire_predecode_schema(
                schema["schema"],
                defs,
                str_cfg=str_cfg,
                struct_binding=struct_binding,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        return _wrap_before(_wire_check_any, core_schema.any_schema())

    if st == "default":
        if "schema" in schema:
            return _wire_predecode_schema(
                schema["schema"],
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        return _wrap_before(_wire_check_any, core_schema.any_schema())

    if st == "function-plain":
        ser = schema.get("serialization")
        if isinstance(ser, dict) and isinstance(ser.get("schema"), dict):
            return _wire_predecode_schema(
                ser["schema"],
                defs,
                str_cfg=str_cfg,
                struct_binding=struct_binding,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        return _wrap_before(_wire_check_any, core_schema.any_schema())

    if st == "nullable":
        return core_schema.nullable_schema(
            _wire_predecode_schema(
                schema["schema"],
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        )

    if st == "chain":
        steps = schema.get("steps", ())
        if steps:
            return _wire_predecode_schema(
                steps[0],
                defs,
                str_cfg=str_cfg,
                struct_binding=struct_binding,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        return _wrap_before(_wire_check_any, core_schema.any_schema())

    if st == "lax-or-strict":
        inner = schema.get("lax_schema") or schema.get("strict_schema")
        if isinstance(inner, dict):
            return _wire_predecode_schema(
                inner,
                defs,
                str_cfg=str_cfg,
                struct_binding=struct_binding,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        return _wrap_before(_wire_check_any, core_schema.any_schema())

    if st == "call":
        call_out: dict[str, Any] = {
            "type": "call",
            "function": schema["function"],
            "arguments_schema": _wire_predecode_schema(
                schema["arguments_schema"],
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            ),
        }
        if _is_namedtuple_cls(schema.get("function")):
            return _wrap_before(_wire_check_tuple, call_out)
        return call_out

    if st == "arguments":
        args_out = dict(schema)
        args_out.pop("ref", None)
        args_out["arguments_schema"] = [
            {
                **param,
                "schema": _wire_predecode_schema(
                    param["schema"],
                    defs,
                    str_cfg=str_cfg,
                    _seen_refs=_seen_refs,
                    _recursive_entrances=rec_map,
                ),
            }
            for param in schema.get("arguments_schema", ())
        ]
        if "var_args_schema" in args_out:
            args_out["var_args_schema"] = _wire_predecode_schema(
                args_out["var_args_schema"],
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        if "var_kwargs_schema" in args_out:
            args_out["var_kwargs_schema"] = _wire_predecode_schema(
                args_out["var_kwargs_schema"],
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
        return args_out

    if st == "json-or-python":
        return _wire_predecode_schema(
            schema["python_schema"],
            defs,
            str_cfg=str_cfg,
            struct_binding=struct_binding,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )

    if st == "union":
        raw_choices = schema.get("choices", ())
        concrete: list[Any] = []
        wildcards: list[Any] = []
        for choice in raw_choices:
            ch_schema = choice[0] if isinstance(choice, tuple) else choice
            is_wild = _is_any_core_schema(ch_schema)
            pre_ch = _wire_predecode_schema(
                ch_schema,
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
            if isinstance(choice, tuple):
                pre_ch = (pre_ch, choice[1])
            (wildcards if is_wild else concrete).append(pre_ch)
        pre_union = core_schema.union_schema(
            _label_union_choices([*concrete, *wildcards]), mode="left_to_right"
        )
        if _union_defers_to_stage2(raw_choices, defs, str_cfg=str_cfg):
            return core_schema.no_info_plain_validator_function(
                _make_check_only_validator(pre_union)
            )
        return pre_union

    if st == "tagged-union":
        choices = {
            k: _wire_predecode_schema(
                v,
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
            for k, v in schema.get("choices", {}).items()
        }
        return core_schema.tagged_union_schema(
            choices, schema["discriminator"], from_attributes=False
        )

    if st == "model":
        cfg = schema.get("config") or {}
        model_str_cfg = _extract_str_config(cfg)
        is_root_model = bool(schema.get("root_model"))
        binding = None if is_root_model else PydanticModelAdapter.bind(schema["cls"])
        return _wire_predecode_schema(
            schema["schema"],
            defs,
            str_cfg=model_str_cfg,
            struct_binding=binding,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )

    if st == "model-fields":
        field_validators: dict[str, SchemaValidator] = {}
        field_schemas: dict[str, dict[str, Any]] = {}
        allow_unmapped = False
        orig_fields = schema.get("fields", {})
        if struct_binding is not None:
            for wf in struct_binding.wire_fields:
                fdef = orig_fields.get(wf.py_name)
                if fdef is None:
                    continue
                fs = _wire_predecode_schema(
                    fdef["schema"],
                    defs,
                    str_cfg=str_cfg,
                    _seen_refs=_seen_refs,
                    _recursive_entrances=rec_map,
                )
                field_schemas[wf.wire_name] = fs
                field_validators[wf.wire_name] = _make_schema_validator(fs)
        else:
            for fname, fdef in orig_fields.items():
                fs = _wire_predecode_schema(
                    fdef["schema"],
                    defs,
                    str_cfg=str_cfg,
                    _seen_refs=_seen_refs,
                    _recursive_entrances=rec_map,
                )
                fv = _make_schema_validator(fs)
                field_schemas[fname] = fs
                if _register_field_alias_keys(field_validators, fname, fdef, fv):
                    allow_unmapped = True
        return core_schema.no_info_plain_validator_function(
            _make_dict_fields_predecoder(
                field_validators,
                allow_unmapped_keys=allow_unmapped,
                field_schemas=field_schemas,
            )
        )

    if st == "dataclass":
        cfg = schema.get("config") or {}
        dc_str_cfg = _extract_str_config(cfg)
        binding_dc = DataclassAdapter.bind(schema["cls"])
        return _wire_predecode_schema(
            schema["schema"],
            defs,
            str_cfg=dc_str_cfg,
            struct_binding=binding_dc,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )

    if st == "dataclass-args":
        field_validators_dc: dict[str, SchemaValidator] = {}
        field_schemas_dc: dict[str, dict[str, Any]] = {}
        allow_unmapped_dc = False
        if struct_binding is not None:
            orig_by_name = {fdef["name"]: fdef for fdef in schema.get("fields", ())}
            for wf in struct_binding.wire_fields:
                fdef = orig_by_name.get(wf.py_name)
                if fdef is None:
                    continue
                fs = _wire_predecode_schema(
                    fdef["schema"],
                    defs,
                    str_cfg=str_cfg,
                    _seen_refs=_seen_refs,
                    _recursive_entrances=rec_map,
                )
                field_schemas_dc[wf.wire_name] = fs
                field_validators_dc[wf.wire_name] = _make_schema_validator(fs)
        else:
            for fdef in schema.get("fields", ()):
                fs = _wire_predecode_schema(
                    fdef["schema"],
                    defs,
                    str_cfg=str_cfg,
                    _seen_refs=_seen_refs,
                    _recursive_entrances=rec_map,
                )
                fv = _make_schema_validator(fs)
                field_schemas_dc[fdef["name"]] = fs
                if _register_field_alias_keys(field_validators_dc, fdef["name"], fdef, fv):
                    allow_unmapped_dc = True
        return core_schema.no_info_plain_validator_function(
            _make_dict_fields_predecoder(
                field_validators_dc,
                allow_unmapped_keys=allow_unmapped_dc,
                field_schemas=field_schemas_dc,
            )
        )

    if st == "typed-dict":
        field_validators_td: dict[str, SchemaValidator] = {}
        field_schemas_td: dict[str, dict[str, Any]] = {}
        allow_unmapped_td = False
        for fname, fdef in schema.get("fields", {}).items():
            fs = _wire_predecode_schema(
                fdef["schema"],
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
            fv = _make_schema_validator(fs)
            field_schemas_td[fname] = fs
            if _register_field_alias_keys(field_validators_td, fname, fdef, fv):
                allow_unmapped_td = True
        return core_schema.no_info_plain_validator_function(
            _make_dict_fields_predecoder(
                field_validators_td,
                allow_unmapped_keys=allow_unmapped_td,
                field_schemas=field_schemas_td,
            )
        )

    if st == "list":
        items = _wire_predecode_schema(
            schema.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )
        return core_schema.list_schema(items, strict=True, fail_fast=True)

    if st == "set":
        items = _wire_predecode_schema(
            schema.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )
        return _wrap_before(
            _wire_check_list, core_schema.set_schema(items, strict=False, fail_fast=True)
        )

    if st == "frozenset":
        items = _wire_predecode_schema(
            schema.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )
        return _wrap_before(
            _wire_check_list, core_schema.frozenset_schema(items, strict=False, fail_fast=True)
        )

    if st == "deque":
        items = _wire_predecode_schema(
            schema.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )
        return core_schema.no_info_after_validator_function(
            collections.deque,
            _wrap_before(_wire_check_list, core_schema.list_schema(items, strict=True, fail_fast=True)),
        )

    if st == "tuple":
        items_list = [
            _wire_predecode_schema(
                s,
                defs,
                str_cfg=str_cfg,
                _seen_refs=_seen_refs,
                _recursive_entrances=rec_map,
            )
            for s in schema.get("items_schema", ())
        ]
        tup: dict[str, Any] = {
            "type": "tuple",
            "items_schema": items_list,
            "strict": True,
            "fail_fast": True,
        }
        if "variadic_item_index" in schema:
            tup["variadic_item_index"] = schema["variadic_item_index"]
        return _wrap_before(_wire_check_tuple, tup)

    if st == "named-tuple":
        nt_fields = [
            {
                **fdef,
                "schema": _wire_predecode_schema(
                    fdef["schema"],
                    defs,
                    str_cfg=str_cfg,
                    _seen_refs=_seen_refs,
                    _recursive_entrances=rec_map,
                ),
            }
            for fdef in schema.get("fields", ())
        ]
        nt: dict[str, Any] = {
            "type": "named-tuple",
            "cls": schema["cls"],
            "fields": nt_fields,
            "strict": False,
        }
        return _wrap_before(_wire_check_tuple, nt)

    if st == "dict":
        keys = _wire_predecode_schema(
            schema.get("keys_schema") or core_schema.str_schema(),
            defs,
            str_cfg=str_cfg,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )
        vals = _wire_predecode_schema(
            schema.get("values_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            _seen_refs=_seen_refs,
            _recursive_entrances=rec_map,
        )
        return _make_fail_fast_dict_schema(
            core_schema.dict_schema(keys, vals, strict=True),
            check_wire_dict=True,
        )

    if st == "bytes":
        return _wrap_before(_wire_decode_bytes, core_schema.bytes_schema(strict=True))

    if st == "int":
        return _wrap_before(_wire_check_int, core_schema.int_schema(strict=True))

    if st == "float":
        return _wrap_before(
            _wire_check_float, core_schema.float_schema(strict=True, allow_inf_nan=False)
        )

    if st == "bool":
        return _wrap_before(_wire_check_bool, core_schema.bool_schema(strict=True))

    if st == "str":
        return _wrap_before(_wire_check_str, core_schema.str_schema(strict=True))

    if st == "none":
        return core_schema.none_schema()

    if st == "literal":
        return _wrap_before(
            _make_literal_checker(tuple(schema["expected"])),
            core_schema.literal_schema(schema["expected"]),
        )

    if st == "enum":
        return _wrap_before(
            _make_enum_checker(schema["cls"]),
            core_schema.enum_schema(schema["cls"], schema["members"], strict=True),
        )

    if st == "any":
        return _wrap_before(_wire_check_any, core_schema.any_schema())

    return _wrap_before(_wire_check_any, core_schema.any_schema())


def _transform_python_schema(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    *,
    validate_default: bool = False,
    str_cfg: dict[str, Any] | None = None,
    from_wire_predecode: bool = False,
    extra_defs: dict[str, dict[str, Any] | None] | None = None,
    struct_binding: StructBinding | None = None,
) -> dict[str, Any]:
    """Rewrite a ``core_schema`` for Stage-2 strict Python validation (post wire decode)."""
    out = dict(schema)
    st = out.get("type")

    if st == "definitions":
        new_defs = {
            **defs,
            **{
                d["ref"]: d
                for d in out.get("definitions", ())
                if isinstance(d, dict) and "ref" in d
            },
        }
        out["schema"] = _transform_python_schema(
            out["schema"],
            new_defs,
            validate_default=validate_default,
            str_cfg=str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
            struct_binding=struct_binding,
        )
        out["definitions"] = [
            _transform_python_schema(
                d,
                new_defs,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
            for d in out.get("definitions", ())
        ]
        return out

    if st == "definition-ref":
        ref_name = out["schema_ref"]
        if extra_defs is not None and ref_name in defs:
            target_type = defs[ref_name].get("type")
            eff_str_cfg = None if target_type in ("model", "dataclass") else str_cfg
            spec_ref = f"{ref_name}#py:{int(from_wire_predecode)}:{_str_cfg_key(eff_str_cfg)}"
            if spec_ref not in extra_defs:
                extra_defs[spec_ref] = None
                target = dict(defs[ref_name])
                target["ref"] = spec_ref
                transformed = _transform_python_schema(
                    target,
                    defs,
                    str_cfg=eff_str_cfg,
                    from_wire_predecode=from_wire_predecode,
                    extra_defs=extra_defs,
                )
                transformed["ref"] = spec_ref
                extra_defs[spec_ref] = transformed
            return {"type": "definition-ref", "schema_ref": spec_ref}
        return out

    if st in (
        "function-after",
        "function-before",
        "function-wrap",
        "custom-error",
    ):
        if "schema" in out:
            raw_inner = out["schema"]
            out["schema"] = _transform_python_schema(
                raw_inner,
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
            if st in ("function-before", "function-wrap"):
                return _attach_callback_tap(out, raw_inner, defs, extra_defs)
        return out

    if st == "nullable":
        if "schema" in out:
            out["schema"] = _transform_python_schema(
                out["schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
        return out

    if st == "default":
        eff_vd = out.get("validate_default") if "validate_default" in out else validate_default
        if eff_vd and "schema" in out:
            raw_inner = out["schema"]
            if "default" in out:
                raw_default = out.pop("default")
                out["default_factory"] = _make_default_box_factory(raw_default)
                out.pop("default_factory_takes_data", None)
            elif "default_factory" in out:
                out["default_factory"] = _wrap_default_factory(
                    out["default_factory"], bool(out.get("default_factory_takes_data"))
                )
            out["validate_default"] = True
            default_union = core_schema.union_schema(
                _label_union_choices(
                    [
                        core_schema.no_info_before_validator_function(
                            _unwrap_default_box,
                            _transform_python_schema(
                                raw_inner,
                                defs,
                                str_cfg=str_cfg,
                                from_wire_predecode=False,
                                extra_defs=extra_defs,
                            ),
                            metadata={"caravan_internal_before": True},
                        ),
                        _transform_python_schema(
                            raw_inner,
                            defs,
                            str_cfg=str_cfg,
                            from_wire_predecode=from_wire_predecode,
                            extra_defs=extra_defs,
                        ),
                    ]
                ),
                mode="left_to_right",
            )
            out["schema"] = _wrap_union_for_tap(default_union, defs, extra_defs)
            return out
        if "schema" in out:
            out["schema"] = _transform_python_schema(
                out["schema"],
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
        return out

    if st == "chain":
        steps = list(out.get("steps", ()))
        if steps:
            steps[0] = _transform_python_schema(
                steps[0],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        out["steps"] = steps
        return out

    if st == "lax-or-strict":
        if "lax_schema" in out:
            out["lax_schema"] = _transform_python_schema(
                out["lax_schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        if "strict_schema" in out:
            out["strict_schema"] = _transform_python_schema(
                out["strict_schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        return out

    if st == "json-or-python":
        if "python_schema" in out:
            out["python_schema"] = _transform_python_schema(
                out["python_schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        return out

    if st == "union":
        if from_wire_predecode and _union_defers_to_stage2(
            out.get("choices", ()), defs, str_cfg=str_cfg
        ):
            return _transform_wire_schema(
                schema, defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        concrete: list[Any] = []
        wildcards: list[Any] = []
        for choice in out.get("choices", ()):
            ch_schema = choice[0] if isinstance(choice, tuple) else choice
            is_wild = _is_any_core_schema(ch_schema)
            transformed_ch = _transform_python_schema(
                ch_schema,
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
            if isinstance(choice, tuple):
                transformed_ch = (transformed_ch, choice[1])
            (wildcards if is_wild else concrete).append(transformed_ch)
        out["choices"] = _label_union_choices([*concrete, *wildcards])
        out["mode"] = "left_to_right"
        return _wrap_union_for_tap(out, defs, extra_defs)

    if st == "tagged-union":
        out["choices"] = {
            k: _transform_python_schema(
                v,
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
            for k, v in out.get("choices", {}).items()
        }
        out["from_attributes"] = False
        return out

    if st == "model":
        ref = out.pop("ref", None)
        model_cls = out["cls"]
        is_root_model = bool(out.get("root_model"))
        post_init = out.get("post_init")
        custom_init = bool(out.get("custom_init"))
        cfg = dict(out.get("config") or {})
        binding = None if is_root_model else PydanticModelAdapter.bind(model_cls)
        model_validate_default = bool(cfg.get("validate_default")) or (
            isinstance(model_cls, type)
            and issubclass(model_cls, BaseModel)
            and bool(model_cls.model_config.get("validate_default"))
        )
        model_str_cfg = _extract_str_config(cfg)
        inner = _transform_python_schema(
            out["schema"],
            defs,
            validate_default=model_validate_default,
            str_cfg=model_str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
            struct_binding=binding,
        )
        if not is_root_model and custom_init:
            assert binding is not None
            merged_ff, pending_ff = _merged_defs_for_fail_fast(defs, extra_defs)
            inner_for_ctor = inner
            custom_tap_id: int | None = None
            if _schema_has_fail_fast_container(
                out["schema"], defs
            ) or _schema_has_fail_fast_container(inner, merged_ff, pending_refs=pending_ff):
                custom_tap_id = next(_TAP_ID_COUNTER)
                inner_for_ctor = core_schema.no_info_wrap_validator_function(
                    _make_tap_inner_wrap(custom_tap_id), inner
                )
            custom_fn = PydanticModelAdapter.build_custom_init_validator(
                model_cls,
                inner_for_ctor,
                defs,
                binding=binding,
                extra_defs=extra_defs,
                compile_validator=_compile_python_validator,
                lock=_cache_lock,
                post_init=post_init,
                from_wire_predecode=from_wire_predecode,
                self_ref=ref,
            )
            custom_fn._caravan_inner_schema = inner  # type: ignore[attr-defined]
            custom_fn._caravan_model_name = model_cls.__name__  # type: ignore[attr-defined]
            if custom_tap_id is not None:
                custom_fn._caravan_tap_id = custom_tap_id  # type: ignore[attr-defined]
            return core_schema.no_info_plain_validator_function(custom_fn, ref=ref)
        ctor = PydanticModelAdapter.build_constructor(
            model_cls,
            root_model=is_root_model,
            post_init=post_init,
        )
        constructed = core_schema.no_info_after_validator_function(
            ctor, inner, ref=ref if is_root_model else None
        )
        if is_root_model:
            return constructed
        assert binding is not None
        return _wrap_before(
            _make_wire_key_gate(model_cls.__name__, binding.allowed_wire_keys),
            constructed,
            ref=ref,
        )

    if st == "model-fields":
        orig_fields = out.get("fields", {})
        new_fields: dict[str, Any] = {}
        if struct_binding is not None:
            for fname, fdef in orig_fields.items():
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_python_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    from_wire_predecode=from_wire_predecode,
                    extra_defs=extra_defs,
                )
                wf = struct_binding.wire_by_py.get(fname)
                if wf is not None:
                    if wf.wire_name != wf.py_name:
                        fcopy["validation_alias"] = wf.wire_name
                    else:
                        fcopy.pop("validation_alias", None)
                else:
                    fcopy["validation_alias"] = f"{LOCAL_FIELD_ALIAS_PREFIX}{fname}"
                new_fields[fname] = fcopy
        else:
            for fname, fdef in orig_fields.items():
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_python_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    from_wire_predecode=from_wire_predecode,
                    extra_defs=extra_defs,
                )
                new_fields[fname] = fcopy
        out["fields"] = new_fields
        out["extra_behavior"] = "forbid"
        out.pop("extras_schema", None)
        return out

    if st == "dataclass":
        ref = out.pop("ref", None)
        dc_cls = out["cls"]
        post_init = bool(out.get("post_init"))
        cfg = dict(out.get("config") or {})
        binding_dc = DataclassAdapter.bind(dc_cls)
        dc_validate_default = bool(cfg.get("validate_default"))
        dc_str_cfg = _extract_str_config(cfg)
        inner = _transform_python_schema(
            out["schema"],
            defs,
            validate_default=dc_validate_default,
            str_cfg=dc_str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
            struct_binding=binding_dc,
        )
        ctor = DataclassAdapter.build_constructor(dc_cls, post_init=post_init)
        constructed = core_schema.no_info_after_validator_function(ctor, inner)
        return _wrap_before(
            _make_wire_key_gate(dc_cls.__name__, binding_dc.allowed_wire_keys),
            constructed,
            ref=ref,
        )

    if st == "dataclass-args":
        out["extra_behavior"] = "forbid"
        new_dc_fields: list[Any] = []
        if struct_binding is not None and struct_binding.is_pydantic_dc:
            for fdef in out.get("fields", ()):
                fname = fdef["name"]
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_python_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    from_wire_predecode=from_wire_predecode,
                    extra_defs=extra_defs,
                )
                wf = struct_binding.wire_by_py.get(fname)
                if wf is not None:
                    if wf.wire_name != wf.py_name:
                        fcopy["validation_alias"] = wf.wire_name
                    else:
                        fcopy.pop("validation_alias", None)
                else:
                    fcopy["validation_alias"] = f"{LOCAL_FIELD_ALIAS_PREFIX}{fname}"
                new_dc_fields.append(fcopy)
        elif struct_binding is not None:
            out["collect_init_only"] = False
            orig_by_name = {fdef["name"]: fdef for fdef in out.get("fields", ())}
            for wf in struct_binding.wire_fields:
                fdef = orig_by_name.get(wf.py_name)
                if fdef is None:
                    continue
                fcopy = dict(fdef)
                raw_field_schema = fcopy["schema"]
                if (
                    wf.py_name in struct_binding.optional_wire_py_names
                    and not wf.default_is_field_info
                ):
                    inner_s = (
                        raw_field_schema["schema"]
                        if raw_field_schema.get("type") == "default"
                        and "schema" in raw_field_schema
                        else raw_field_schema
                    )
                    transformed_s = _transform_python_schema(
                        inner_s,
                        defs,
                        validate_default=validate_default,
                        str_cfg=str_cfg,
                        from_wire_predecode=from_wire_predecode,
                        extra_defs=extra_defs,
                    )
                    fcopy["schema"] = core_schema.with_default_schema(
                        transformed_s, default=OMITTED
                    )
                else:
                    fcopy["schema"] = _transform_python_schema(
                        raw_field_schema,
                        defs,
                        validate_default=validate_default,
                        str_cfg=str_cfg,
                        from_wire_predecode=from_wire_predecode,
                        extra_defs=extra_defs,
                    )
                if wf.wire_name != wf.py_name:
                    fcopy["validation_alias"] = wf.wire_name
                else:
                    fcopy.pop("validation_alias", None)
                new_dc_fields.append(fcopy)
        else:
            out["collect_init_only"] = False
            for fdef in out.get("fields", ()):
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_python_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    from_wire_predecode=from_wire_predecode,
                    extra_defs=extra_defs,
                )
                new_dc_fields.append(fcopy)
        out["fields"] = new_dc_fields
        return out

    if st == "typed-dict":
        out["strict"] = False
        out["extra_behavior"] = "forbid"
        td_cls = out.get("cls")
        fields = out.get("fields", {})
        if td_cls is not None:
            for fname in fields:
                validate_wire_field_name(td_cls.__name__, fname, fname)
        default_total = bool(out.get("total", True))
        new_td_fields: dict[str, Any] = {}
        for fname, fdef in fields.items():
            fcopy = dict(fdef)
            fcopy["schema"] = _transform_python_schema(
                fcopy["schema"],
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
            new_td_fields[fname] = fcopy
        out["fields"] = new_td_fields
        allowed_keys = frozenset(fields.keys())
        req_keys = frozenset(
            fname for fname, fdef in fields.items() if fdef.get("required", default_total)
        )
        if td_cls is not None and not any(
            "validation_alias" in fdef for fdef in fields.values()
        ):
            return _wrap_before(
                _make_typeddict_checker(td_cls.__name__, allowed_keys, req_keys), out
            )
        return _wrap_before(_wire_check_dict, out)

    if st == "list":
        out["strict"] = True
        out["fail_fast"] = True
        out["items_schema"] = _transform_python_schema(
            out.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
        )
        return out

    if st in ("set", "frozenset"):
        out["strict"] = True
        out["fail_fast"] = True
        out["items_schema"] = _transform_python_schema(
            out.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
        )
        return out

    if st == "deque":
        out["strict"] = False
        out["items_schema"] = _transform_python_schema(
            out.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
        )
        return _wrap_before(_python_check_deque, out)

    if st == "tuple":
        out["strict"] = True
        out["fail_fast"] = True
        out["items_schema"] = [
            _transform_python_schema(
                s,
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
            for s in out.get("items_schema", ())
        ]
        return out

    if st == "named-tuple":
        out["strict"] = False
        new_nt_fields: list[Any] = []
        for fdef in out.get("fields", ()):
            fcopy = dict(fdef)
            fcopy["schema"] = _transform_python_schema(
                fcopy["schema"],
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
            new_nt_fields.append(fcopy)
        out["fields"] = new_nt_fields
        return out

    if st == "call":
        if "arguments_schema" in out:
            out["arguments_schema"] = _transform_python_schema(
                out["arguments_schema"],
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
        return out

    if st == "arguments":
        out["arguments_schema"] = [
            {
                **param,
                "schema": _transform_python_schema(
                    param["schema"],
                    defs,
                    str_cfg=str_cfg,
                    from_wire_predecode=from_wire_predecode,
                    extra_defs=extra_defs,
                ),
            }
            for param in out.get("arguments_schema", ())
        ]
        if "var_args_schema" in out:
            out["var_args_schema"] = _transform_python_schema(
                out["var_args_schema"],
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
        if "var_kwargs_schema" in out:
            out["var_kwargs_schema"] = _transform_python_schema(
                out["var_kwargs_schema"],
                defs,
                str_cfg=str_cfg,
                from_wire_predecode=from_wire_predecode,
                extra_defs=extra_defs,
            )
        return out

    if st == "dict":
        out["strict"] = True
        out["keys_schema"] = _transform_python_schema(
            out.get("keys_schema") or core_schema.str_schema(),
            defs,
            str_cfg=str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
        )
        out["values_schema"] = _transform_python_schema(
            out.get("values_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            from_wire_predecode=from_wire_predecode,
            extra_defs=extra_defs,
        )
        return _make_fail_fast_dict_schema(out, check_wire_dict=True)

    if st == "bytes":
        out["strict"] = True
        return out

    if st == "int":
        out["strict"] = True
        return _wrap_before(_python_check_int, out)

    if st == "float":
        out["strict"] = True
        out["allow_inf_nan"] = False
        return _wrap_before(_python_check_float, out)

    if st == "bool":
        out["strict"] = True
        return _wrap_before(_wire_check_bool, out)

    if st == "str":
        out["strict"] = True
        if str_cfg:
            for k, v in str_cfg.items():
                out.setdefault(k, v)
        return _wrap_before(_wire_check_str, out)

    if st == "literal":
        return _wrap_before(_make_literal_checker(tuple(out["expected"])), out)

    if st == "enum":
        out["strict"] = True
        return out

    if st == "any":
        return _wrap_before(_wire_check_any, out)

    return out


def _enum_wire_value(member: enum.Enum) -> str:
    """Return the Wire 2 JSON string representation for an enum member."""
    if type(member.value) is str:
        return member.value
    return member.name


def _make_literal_checker(expected: tuple[Any, ...]) -> Callable[[Any], Any]:
    def _check(v: Any) -> Any:
        for lit in expected:
            if isinstance(lit, enum.Enum):
                if v is lit or (type(v) is str and v == _enum_wire_value(lit)):
                    return lit
            elif type(v) is type(lit) and v == lit:
                return v
        raise ValueError(f"expected one of {expected!r}, got {_short_repr(v)}")

    return _check


def _make_enum_checker(enum_cls: type[enum.Enum]) -> Callable[[Any], Any]:
    wire_to_member: dict[str, enum.Enum] = {}
    for member in enum_cls:
        wire = _enum_wire_value(member)
        if wire in wire_to_member:
            raise ValueError(
                f"ambiguous wire representation {wire!r} on enum {enum_cls.__name__}"
            )
        wire_to_member[wire] = member

    def _check(v: Any) -> Any:
        if type(v) is not str:
            raise ValueError(
                f"expected string for {enum_cls.__name__}, got {type(v).__name__}"
            )
        member = wire_to_member.get(v)
        if member is None:
            raise ValueError(f"invalid {enum_cls.__name__} value {_short_repr(v)}")
        return member

    return _check


def _make_typeddict_checker(
    name: str, allowed_keys: frozenset[str], req_keys: frozenset[str]
) -> Callable[[Any], Any]:
    def _check(v: Any) -> Any:
        if type(v) is not dict:
            raise ValueError(f"expected object for {name}, got {type(v).__name__}")
        for k in v:
            if k not in allowed_keys:
                raise ValueError(f"unknown field {_short_repr(k)} for {name}")
        for req_k in req_keys:
            if req_k not in v:
                raise ValueError(f"missing required field {req_k!r}")
        return v

    return _check


def _is_any_core_schema(schema: dict[str, Any]) -> bool:
    st = schema.get("type")
    if st == "any":
        return True
    if st == "default" and isinstance(schema.get("schema"), dict):
        return _is_any_core_schema(schema["schema"])
    return False


def _transform_wire_schema(
    schema: dict[str, Any],
    defs: dict[str, dict[str, Any]],
    *,
    validate_default: bool = False,
    str_cfg: dict[str, Any] | None = None,
    extra_defs: dict[str, dict[str, Any] | None] | None = None,
    struct_binding: StructBinding | None = None,
) -> dict[str, Any]:
    """Rewrite a Pydantic ``core_schema`` into a single-pass strict Wire 2 schema."""
    out = dict(schema)
    st = out.get("type")

    if st == "definitions":
        new_defs = {
            **defs,
            **{
                d["ref"]: d
                for d in out.get("definitions", ())
                if isinstance(d, dict) and "ref" in d
            },
        }
        out["schema"] = _transform_wire_schema(
            out["schema"],
            new_defs,
            validate_default=validate_default,
            str_cfg=str_cfg,
            extra_defs=extra_defs,
            struct_binding=struct_binding,
        )
        out["definitions"] = [
            _transform_wire_schema(d, new_defs, extra_defs=extra_defs)
            for d in out.get("definitions", ())
        ]
        return out

    if st == "definition-ref":
        ref_name = out["schema_ref"]
        if (
            str_cfg
            and extra_defs is not None
            and ref_name in defs
            and defs[ref_name].get("type") not in ("model", "dataclass")
        ):
            spec_ref = f"{ref_name}#wire:{_str_cfg_key(str_cfg)}"
            if spec_ref not in extra_defs:
                extra_defs[spec_ref] = None
                target = dict(defs[ref_name])
                target["ref"] = spec_ref
                transformed = _transform_wire_schema(
                    target, defs, str_cfg=str_cfg, extra_defs=extra_defs
                )
                transformed["ref"] = spec_ref
                extra_defs[spec_ref] = transformed
            return {"type": "definition-ref", "schema_ref": spec_ref}
        return out

    if st == "default":
        eff_vd = out.get("validate_default") if "validate_default" in out else validate_default
        if eff_vd and "schema" in out:
            raw_inner = out["schema"]
            if "default" in out:
                raw_default = out.pop("default")
                out["default_factory"] = _make_default_box_factory(raw_default)
                out.pop("default_factory_takes_data", None)
            elif "default_factory" in out:
                out["default_factory"] = _wrap_default_factory(
                    out["default_factory"], bool(out.get("default_factory_takes_data"))
                )
            out["validate_default"] = True
            default_union = core_schema.union_schema(
                _label_union_choices(
                    [
                        core_schema.no_info_before_validator_function(
                            _unwrap_default_box,
                            _transform_python_schema(
                                raw_inner, defs, str_cfg=str_cfg, extra_defs=extra_defs
                            ),
                            metadata={"caravan_internal_before": True},
                        ),
                        _transform_wire_schema(
                            raw_inner, defs, str_cfg=str_cfg, extra_defs=extra_defs
                        ),
                    ]
                ),
                mode="left_to_right",
            )
            out["schema"] = _wrap_union_for_tap(default_union, defs, extra_defs)
            return out
        if "schema" in out:
            out["schema"] = _transform_wire_schema(
                out["schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        return out

    if st in ("function-before", "function-wrap") and "schema" in out:
        ref = out.pop("ref", None)
        raw_inner = out["schema"]
        pre = dict(
            _wire_predecode_schema(
                raw_inner, defs, str_cfg=str_cfg, struct_binding=struct_binding
            )
        )
        pre["metadata"] = {**dict(pre.get("metadata") or {}), "caravan_predecode": True}
        out["schema"] = _transform_python_schema(
            raw_inner,
            defs,
            validate_default=validate_default,
            str_cfg=str_cfg,
            from_wire_predecode=True,
            extra_defs=extra_defs,
            struct_binding=struct_binding,
        )
        tapped = _attach_callback_tap(out, raw_inner, defs, extra_defs)
        return core_schema.chain_schema([pre, tapped], ref=ref)

    if st == "function-plain":
        ser = out.get("serialization")
        if isinstance(ser, dict) and isinstance(ser.get("schema"), dict):
            ref = out.pop("ref", None)
            pre = dict(
                _wire_predecode_schema(
                    ser["schema"], defs, str_cfg=str_cfg, struct_binding=struct_binding
                )
            )
            pre["metadata"] = {**dict(pre.get("metadata") or {}), "caravan_predecode": True}
            return core_schema.chain_schema([pre, out], ref=ref)
        return _wrap_before(_wire_check_any, out)

    if st in ("function-after", "custom-error"):
        if "schema" in out:
            out["schema"] = _transform_wire_schema(
                out["schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        return out

    if st == "nullable":
        if "schema" in out:
            out["schema"] = _transform_wire_schema(
                out["schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                extra_defs=extra_defs,
            )
        return out

    if st == "chain":
        steps = list(out.get("steps", ()))
        if steps:
            steps[0] = _transform_wire_schema(
                steps[0],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        out["steps"] = steps
        return out

    if st == "lax-or-strict":
        if "lax_schema" in out:
            out["lax_schema"] = _transform_wire_schema(
                out["lax_schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        if "strict_schema" in out:
            out["strict_schema"] = _transform_wire_schema(
                out["strict_schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        return out

    if st == "json-or-python":
        if "python_schema" in out:
            out["python_schema"] = _transform_wire_schema(
                out["python_schema"],
                defs,
                validate_default=validate_default,
                str_cfg=str_cfg,
                extra_defs=extra_defs,
                struct_binding=struct_binding,
            )
        return out

    if st == "union":
        concrete: list[Any] = []
        wildcards: list[Any] = []
        for choice in out.get("choices", ()):
            if isinstance(choice, tuple):
                ch_schema, ch_label = choice
                transformed = (
                    _transform_wire_schema(
                        ch_schema, defs, str_cfg=str_cfg, extra_defs=extra_defs
                    ),
                    ch_label,
                )
                target = wildcards if _is_any_core_schema(ch_schema) else concrete
            else:
                transformed = _transform_wire_schema(
                    choice, defs, str_cfg=str_cfg, extra_defs=extra_defs
                )
                target = wildcards if _is_any_core_schema(choice) else concrete
            target.append(transformed)
        out["choices"] = _label_union_choices([*concrete, *wildcards])
        out["mode"] = "left_to_right"
        return _wrap_union_for_tap(out, defs, extra_defs)

    if st == "tagged-union":
        out["choices"] = {
            k: _transform_wire_schema(v, defs, str_cfg=str_cfg, extra_defs=extra_defs)
            for k, v in out.get("choices", {}).items()
        }
        out["from_attributes"] = False
        return out

    if st == "model":
        ref = out.pop("ref", None)
        model_cls = out["cls"]
        is_root_model = bool(out.get("root_model"))
        post_init = out.get("post_init")
        custom_init = bool(out.get("custom_init"))
        cfg = dict(out.get("config") or {})
        binding = None if is_root_model else PydanticModelAdapter.bind(model_cls)
        model_validate_default = bool(cfg.get("validate_default")) or (
            isinstance(model_cls, type)
            and issubclass(model_cls, BaseModel)
            and bool(model_cls.model_config.get("validate_default"))
        )
        model_str_cfg = _extract_str_config(cfg)
        if not is_root_model and custom_init:
            assert binding is not None
            pre = dict(
                _wire_predecode_schema(
                    out["schema"], defs, str_cfg=model_str_cfg, struct_binding=binding
                )
            )
            pre["metadata"] = {**dict(pre.get("metadata") or {}), "caravan_predecode": True}
            py_inner = _transform_python_schema(
                out["schema"],
                defs,
                validate_default=model_validate_default,
                str_cfg=model_str_cfg,
                from_wire_predecode=True,
                extra_defs=extra_defs,
                struct_binding=binding,
            )
            merged_ff, pending_ff = _merged_defs_for_fail_fast(defs, extra_defs)
            inner_for_ctor = py_inner
            custom_tap_id: int | None = None
            if _schema_has_fail_fast_container(
                out["schema"], defs
            ) or _schema_has_fail_fast_container(py_inner, merged_ff, pending_refs=pending_ff):
                custom_tap_id = next(_TAP_ID_COUNTER)
                inner_for_ctor = core_schema.no_info_wrap_validator_function(
                    _make_tap_inner_wrap(custom_tap_id), py_inner
                )
            custom_fn = PydanticModelAdapter.build_custom_init_validator(
                model_cls,
                inner_for_ctor,
                defs,
                binding=binding,
                extra_defs=extra_defs,
                compile_validator=_compile_python_validator,
                lock=_cache_lock,
                post_init=post_init,
                from_wire_predecode=True,
                self_ref=ref,
            )
            custom_fn._caravan_inner_schema = py_inner  # type: ignore[attr-defined]
            custom_fn._caravan_model_name = model_cls.__name__  # type: ignore[attr-defined]
            if custom_tap_id is not None:
                custom_fn._caravan_tap_id = custom_tap_id  # type: ignore[attr-defined]
            return core_schema.chain_schema(
                [pre, core_schema.no_info_plain_validator_function(custom_fn)],
                ref=ref,
            )
        inner = _transform_wire_schema(
            out["schema"],
            defs,
            validate_default=model_validate_default,
            str_cfg=model_str_cfg,
            extra_defs=extra_defs,
            struct_binding=binding,
        )
        ctor = PydanticModelAdapter.build_constructor(
            model_cls,
            root_model=is_root_model,
            post_init=post_init,
        )
        constructed = core_schema.no_info_after_validator_function(
            ctor, inner, ref=ref if is_root_model else None
        )
        if is_root_model:
            return constructed
        assert binding is not None
        return _wrap_before(
            _make_wire_key_gate(model_cls.__name__, binding.allowed_wire_keys),
            constructed,
            ref=ref,
        )

    if st == "model-fields":
        orig_fields = out.get("fields", {})
        new_fields: dict[str, Any] = {}
        if struct_binding is not None:
            for fname, fdef in orig_fields.items():
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_wire_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    extra_defs=extra_defs,
                )
                wf = struct_binding.wire_by_py.get(fname)
                if wf is not None:
                    if wf.wire_name != wf.py_name:
                        fcopy["validation_alias"] = wf.wire_name
                    else:
                        fcopy.pop("validation_alias", None)
                else:
                    fcopy["validation_alias"] = f"{LOCAL_FIELD_ALIAS_PREFIX}{fname}"
                new_fields[fname] = fcopy
        else:
            for fname, fdef in orig_fields.items():
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_wire_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    extra_defs=extra_defs,
                )
                new_fields[fname] = fcopy
        out["fields"] = new_fields
        out["extra_behavior"] = "forbid"
        out.pop("extras_schema", None)
        return out

    if st == "dataclass":
        ref = out.pop("ref", None)
        dc_cls = out["cls"]
        post_init = bool(out.get("post_init"))
        cfg = dict(out.get("config") or {})
        binding_dc = DataclassAdapter.bind(dc_cls)
        dc_validate_default = bool(cfg.get("validate_default"))
        dc_str_cfg = _extract_str_config(cfg)
        inner = _transform_wire_schema(
            out["schema"],
            defs,
            validate_default=dc_validate_default,
            str_cfg=dc_str_cfg,
            extra_defs=extra_defs,
            struct_binding=binding_dc,
        )
        ctor = DataclassAdapter.build_constructor(dc_cls, post_init=post_init)
        constructed = core_schema.no_info_after_validator_function(ctor, inner)
        return _wrap_before(
            _make_wire_key_gate(dc_cls.__name__, binding_dc.allowed_wire_keys),
            constructed,
            ref=ref,
        )

    if st == "dataclass-args":
        out["extra_behavior"] = "forbid"
        new_dc_fields: list[Any] = []
        if struct_binding is not None and struct_binding.is_pydantic_dc:
            for fdef in out.get("fields", ()):
                fname = fdef["name"]
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_wire_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    extra_defs=extra_defs,
                )
                wf = struct_binding.wire_by_py.get(fname)
                if wf is not None:
                    if wf.wire_name != wf.py_name:
                        fcopy["validation_alias"] = wf.wire_name
                    else:
                        fcopy.pop("validation_alias", None)
                else:
                    fcopy["validation_alias"] = f"{LOCAL_FIELD_ALIAS_PREFIX}{fname}"
                new_dc_fields.append(fcopy)
        elif struct_binding is not None:
            out["collect_init_only"] = False
            orig_by_name = {fdef["name"]: fdef for fdef in out.get("fields", ())}
            for wf in struct_binding.wire_fields:
                fdef = orig_by_name.get(wf.py_name)
                if fdef is None:
                    continue
                fcopy = dict(fdef)
                raw_field_schema = fcopy["schema"]
                if (
                    wf.py_name in struct_binding.optional_wire_py_names
                    and not wf.default_is_field_info
                ):
                    inner_s = (
                        raw_field_schema["schema"]
                        if raw_field_schema.get("type") == "default"
                        and "schema" in raw_field_schema
                        else raw_field_schema
                    )
                    transformed_s = _transform_wire_schema(
                        inner_s,
                        defs,
                        validate_default=validate_default,
                        str_cfg=str_cfg,
                        extra_defs=extra_defs,
                    )
                    fcopy["schema"] = core_schema.with_default_schema(
                        transformed_s, default=OMITTED
                    )
                else:
                    fcopy["schema"] = _transform_wire_schema(
                        raw_field_schema,
                        defs,
                        validate_default=validate_default,
                        str_cfg=str_cfg,
                        extra_defs=extra_defs,
                    )
                if wf.wire_name != wf.py_name:
                    fcopy["validation_alias"] = wf.wire_name
                else:
                    fcopy.pop("validation_alias", None)
                new_dc_fields.append(fcopy)
        else:
            out["collect_init_only"] = False
            for fdef in out.get("fields", ()):
                fcopy = dict(fdef)
                fcopy["schema"] = _transform_wire_schema(
                    fcopy["schema"],
                    defs,
                    validate_default=validate_default,
                    str_cfg=str_cfg,
                    extra_defs=extra_defs,
                )
                new_dc_fields.append(fcopy)
        out["fields"] = new_dc_fields
        return out

    if st == "typed-dict":
        out["strict"] = False
        out["extra_behavior"] = "forbid"
        td_cls = out.get("cls")
        fields = out.get("fields", {})
        if td_cls is not None:
            for fname in fields:
                validate_wire_field_name(td_cls.__name__, fname, fname)
        default_total = bool(out.get("total", True))
        new_td_fields: dict[str, Any] = {}
        for fname, fdef in fields.items():
            fcopy = dict(fdef)
            fcopy["schema"] = _transform_wire_schema(
                fcopy["schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
            new_td_fields[fname] = fcopy
        out["fields"] = new_td_fields
        allowed_keys = frozenset(fields.keys())
        req_keys = frozenset(
            fname for fname, fdef in fields.items() if fdef.get("required", default_total)
        )
        if td_cls is not None and not any(
            "validation_alias" in fdef for fdef in fields.values()
        ):
            return _wrap_before(
                _make_typeddict_checker(td_cls.__name__, allowed_keys, req_keys), out
            )
        return _wrap_before(_wire_check_dict, out)

    if st == "list":
        out["strict"] = True
        out["fail_fast"] = True
        if "items_schema" in out:
            out["items_schema"] = _transform_wire_schema(
                out["items_schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        else:
            out["items_schema"] = _transform_wire_schema(
                core_schema.any_schema(), defs, extra_defs=extra_defs
            )
        return out

    if st == "deque":
        items_s = _transform_wire_schema(
            out.get("items_schema") or core_schema.any_schema(),
            defs,
            str_cfg=str_cfg,
            extra_defs=extra_defs,
        )
        dq_list: dict[str, Any] = {
            "type": "list",
            "items_schema": items_s,
            "strict": True,
            "fail_fast": True,
        }
        if "min_length" in out:
            dq_list["min_length"] = out["min_length"]
        if "max_length" in out:
            dq_list["max_length"] = out["max_length"]
        return _wrap_before(
            _wire_check_list,
            core_schema.no_info_after_validator_function(collections.deque, dq_list),
        )

    if st in ("set", "frozenset"):
        out["strict"] = False
        out["fail_fast"] = True
        if "items_schema" in out:
            out["items_schema"] = _transform_wire_schema(
                out["items_schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        else:
            out["items_schema"] = _transform_wire_schema(
                core_schema.any_schema(), defs, extra_defs=extra_defs
            )
        return _wrap_before(_wire_check_list, out)

    if st == "tuple":
        out["strict"] = True
        out["fail_fast"] = True
        out["items_schema"] = [
            _transform_wire_schema(s, defs, str_cfg=str_cfg, extra_defs=extra_defs)
            for s in out.get("items_schema", ())
        ]
        return _wrap_before(_wire_check_tuple, out)

    if st == "named-tuple":
        out["strict"] = False
        new_nt_fields: list[Any] = []
        for fdef in out.get("fields", ()):
            fcopy = dict(fdef)
            fcopy["schema"] = _transform_wire_schema(
                fcopy["schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
            new_nt_fields.append(fcopy)
        out["fields"] = new_nt_fields
        return _wrap_before(_wire_check_tuple, out)

    if st == "call":
        if "arguments_schema" in out:
            out["arguments_schema"] = _transform_wire_schema(
                out["arguments_schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        if _is_namedtuple_cls(out.get("function")):
            return _wrap_before(_wire_check_tuple, out)
        return out

    if st == "arguments":
        out["arguments_schema"] = [
            {
                **param,
                "schema": _transform_wire_schema(
                    param["schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
                ),
            }
            for param in out.get("arguments_schema", ())
        ]
        if "var_args_schema" in out:
            out["var_args_schema"] = _transform_wire_schema(
                out["var_args_schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        if "var_kwargs_schema" in out:
            out["var_kwargs_schema"] = _transform_wire_schema(
                out["var_kwargs_schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        return out

    if st == "dict":
        out["strict"] = True
        if "keys_schema" in out:
            out["keys_schema"] = _transform_wire_schema(
                out["keys_schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        else:
            out["keys_schema"] = _transform_wire_schema(
                core_schema.str_schema(), defs, extra_defs=extra_defs
            )
        if "values_schema" in out:
            out["values_schema"] = _transform_wire_schema(
                out["values_schema"], defs, str_cfg=str_cfg, extra_defs=extra_defs
            )
        else:
            out["values_schema"] = _transform_wire_schema(
                core_schema.any_schema(), defs, extra_defs=extra_defs
            )
        return _make_fail_fast_dict_schema(out, check_wire_dict=True)

    if st == "bytes":
        out["strict"] = True
        return _wrap_before(_wire_decode_bytes, out)

    if st == "int":
        out["strict"] = True
        return _wrap_before(_wire_check_int, out)

    if st == "float":
        out["strict"] = True
        out["allow_inf_nan"] = False
        return _wrap_before(_wire_check_float, out)

    if st == "bool":
        out["strict"] = True
        return _wrap_before(_wire_check_bool, out)

    if st == "str":
        out["strict"] = True
        if str_cfg:
            for k, v in str_cfg.items():
                out.setdefault(k, v)
        return _wrap_before(_wire_check_str, out)

    if st == "literal":
        return _wrap_before(_make_literal_checker(tuple(out["expected"])), out)

    if st == "enum":
        out["strict"] = True
        return _wrap_before(_make_enum_checker(out["cls"]), out)

    if st == "any":
        return _wrap_before(_wire_check_any, out)

    return out


def _hint_cache_key(hint: Any, _seen: frozenset[int] = frozenset()) -> Any:
    """Compute an order-preserving cache key for a Python type hint.

    Python's ``str | bytes`` and ``bytes | str`` compare equal and hash identically,
    so keying directly on ``hint`` would collide opposite union branch orders.
    """
    hid = id(hint)
    if hid in _seen:
        return _UNCACHEABLE
    if isinstance(hint, typing.TypeAliasType):
        return ("alias", hint)

    origin = get_origin(hint)
    args = get_args(hint)
    next_seen = _seen | {hid}

    if origin is Union or origin is types.UnionType:
        sub_keys: list[Any] = []
        for a in args:
            k = _hint_cache_key(a, next_seen)
            if k is _UNCACHEABLE:
                return _UNCACHEABLE
            sub_keys.append(k)
        return ("union", tuple(sub_keys))

    if origin is Literal:
        return ("literal", tuple((type(a), a) for a in args))

    if origin is Annotated:
        base_key = _hint_cache_key(args[0], next_seen)
        if base_key is _UNCACHEABLE:
            return _UNCACHEABLE
        meta_keys: list[Any] = []
        for m in args[1:]:
            try:
                hash(m)
            except TypeError:
                return _UNCACHEABLE
            meta_keys.append((type(m), m))
        return ("annotated", base_key, tuple(meta_keys))

    if origin is not None and args:
        try:
            hash(origin)
        except TypeError:
            return _UNCACHEABLE
        gen_keys: list[Any] = []
        for a in args:
            k = _hint_cache_key(a, next_seen)
            if k is _UNCACHEABLE:
                return _UNCACHEABLE
            gen_keys.append(k)
        return ("generic", origin, tuple(gen_keys))

    try:
        hash(hint)
    except TypeError:
        return _UNCACHEABLE
    return ("type", type(hint), hint)


# Deeply nested types.
#
# Pydantic builds a core schema with several Python frames per level of
# ``list[...]``, ``dict[str, ...]`` and ``... | None``, so a type nested a few
# hundred levels deep (an interface description allows about 250) would
# exhaust the interpreter's recursion limit. For a hint that reaches a run of
# such levels longer than ``_CHAIN_DEPTH`` anywhere (at its top, in a field of
# a struct, inside ``Annotated``), Pydantic still builds the whole schema from
# the author's declarations, with one difference: when it meets a long run,
# the run's schema is built in a loop, from the innermost type outward, each
# level built by Pydantic itself, at that point, for that level's own type
# object (``_deep_generator_class``), and the complete schema is handed back
# to Pydantic. Whatever Pydantic does next to the run (a validator for each item,
# a ``GetPydanticSchema`` hook, an annotation, cleaning) sees its true shape:
# at no moment does Pydantic see a stand-in for a run. Validators,
# ``Annotated`` metadata, aliases, defaults, configuration and everything else
# Pydantic derives from the declarations are therefore Pydantic's own. A hint
# that reaches no long run takes ``TypeAdapter``'s schema unchanged.
_CHAIN_DEPTH = 32
_LIST, _DICT, _NULLABLE = "list", "dict", "nullable"
# Metadata key marking the inside of one level while its schema is built.
_HOLE = "caravan-deep-hole"


def _chain(hint: Any) -> tuple[list[tuple[str, Any]], Any]:
    """The run of list, ``dict[str, ...]`` and ``| None`` levels around ``hint``,
    outermost first, each as its kind and the type object of that level, and the
    type at the run's end. Nothing in ``hint`` is hashed or compared but with ``is``."""
    levels: list[tuple[str, Any]] = []
    while True:
        origin = get_origin(hint)
        args = get_args(hint)
        if origin is list and len(args) == 1:
            levels.append((_LIST, hint))
            hint = args[0]
        elif origin is dict and len(args) == 2 and args[0] is str:
            levels.append((_DICT, hint))
            hint = args[1]
        elif (
            (origin is Union or origin is types.UnionType)
            and len(args) == 2
            and any(a is type(None) for a in args)
        ):
            levels.append((_NULLABLE, hint))
            hint = args[1] if args[0] is type(None) else args[0]
        else:
            return levels, hint


def _reaches_long_run(hint: Any) -> bool:
    """Whether a run longer than ``_CHAIN_DEPTH`` is reachable from ``hint``:
    through type arguments, ``Annotated``, type aliases, ``NewType`` and the
    fields of TypedDicts and standard-library dataclasses (a Pydantic model or
    dataclass built its schema when it was defined). Objects are told apart by
    identity only; none is hashed."""
    seen: dict[int, Any] = {}
    pending = [hint]
    while pending:
        node = pending.pop()
        if id(node) in seen:
            continue
        seen[id(node)] = node  # held, so the id is not reused
        levels, end = _chain(node)
        if len(levels) > _CHAIN_DEPTH:
            return True
        if levels:
            pending.append(end)
            continue
        if isinstance(node, typing.TypeAliasType):
            pending.append(node.__value__)
        elif isinstance(node, typing.NewType):
            pending.append(node.__supertype__)
        elif get_origin(node) is Annotated:
            pending.append(get_args(node)[0])
        elif _is_typeddict(node) or (
            isinstance(node, type)
            and dataclasses.is_dataclass(node)
            and not is_pydantic_dataclass(node)
        ):
            pending.extend(_resolve_class_hints(node).values())
        else:
            origin = get_origin(node)
            if isinstance(origin, type) and dataclasses.is_dataclass(origin) and not is_pydantic_dataclass(origin):
                pending.append(origin)
            elif isinstance(origin, typing.TypeAliasType):
                pending.append(origin)
            pending.extend(get_args(node))
    return False


class _Hole:
    """Stands for the inside of one level while Pydantic builds that level."""

    @classmethod
    def __get_pydantic_core_schema__(cls, source: Any, handler: Any) -> dict[str, Any]:
        return core_schema.any_schema(metadata={_HOLE: True})


def _find_marked(schema: Any, key: str) -> list[tuple[dict[str, Any], list[Any]]]:
    """Every schema dict under ``schema`` whose metadata holds ``key``, with its path."""
    found: list[tuple[dict[str, Any], list[Any]]] = []
    seen: set[int] = set()
    pending: list[tuple[Any, list[Any]]] = [(schema, [])]
    while pending:
        node, path = pending.pop()
        if id(node) in seen:
            continue
        seen.add(id(node))
        if isinstance(node, dict):
            metadata = node.get("metadata")
            if isinstance(metadata, dict) and key in metadata:
                found.append((node, path))
            for name, value in node.items():
                if name != "metadata" and isinstance(value, (dict, list, tuple)):
                    pending.append((value, [*path, name]))
        elif isinstance(node, (list, tuple)):
            for index, value in enumerate(node):
                if isinstance(value, (dict, list, tuple)):
                    pending.append((value, [*path, index]))
    return found


def _set_at(container: Any, path: list[Any], value: Any) -> None:
    for step in path[:-1]:
        container = container[step]
    container[path[-1]] = value


def _deep_generator_class() -> type:
    """A ``GenerateSchema`` that builds a long run in a loop (see above).

    ``GenerateSchema`` is internal to Pydantic; every type it builds passes
    through its ``_generate_schema_inner`` in the versions this SDK supports.
    The subclass changes no class of Pydantic's or the author's. Pydantic warns
    when it is subclassed; the warning is silenced for the one moment the
    subclass is made, once per process, under the codec's lock.
    """
    with _cache_lock:
        if _DEEP_GENERATOR:
            return _DEEP_GENERATOR[0]
        from pydantic._internal import _generate_schema

        with warnings.catch_warnings():
            warnings.filterwarnings("ignore", message="Subclassing `GenerateSchema`", category=UserWarning)

            class _DeepGenerateSchema(_generate_schema.GenerateSchema):  # type: ignore[misc]
                __slots__ = ("caravan_next",)

                def __init__(self, *args: Any, **kwargs: Any) -> None:
                    super().__init__(*args, **kwargs)
                    # The level whose inside is already built: its type object,
                    # its kind and the inside's schema.
                    self.caravan_next: tuple[Any, str, dict[str, Any]] | None = None

                def caravan_level(self, kind: str, inside: dict[str, Any]) -> dict[str, Any]:
                    """What ``_generate_schema_inner`` builds for one level of ``kind``,
                    built now (in the configuration in force), around ``inside``."""
                    hint = {_LIST: list[_Hole], _DICT: dict[str, _Hole], _NULLABLE: _Hole | None}[kind]
                    schema = super()._generate_schema_inner(hint)
                    holes = _find_marked(schema, _HOLE)
                    if len(holes) != 1:
                        raise ContractBindingError(f"cannot build a {kind} level apart from its contents")
                    _set_at(schema, holes[0][1], inside)
                    return schema

                def _generate_schema_inner(self, obj: Any, *args: Any, **kwargs: Any) -> Any:
                    pending = self.caravan_next
                    if pending is not None and pending[0] is obj:
                        self.caravan_next = None
                        return self.caravan_level(pending[1], pending[2])
                    levels, end = _chain(obj)
                    if len(levels) <= _CHAIN_DEPTH:
                        return super()._generate_schema_inner(obj, *args, **kwargs)
                    # The run is built in a loop, innermost first. Each inner level
                    # goes through Pydantic's own entry point, generate_schema, with
                    # the level's own type object, so everything Pydantic does
                    # around _generate_schema_inner for a level happens for it, in
                    # the configuration in force; inside that call this method
                    # gives back the level around the inside already built. The
                    # outermost level is returned to whichever Pydantic code asked
                    # for it, which does those steps itself.
                    schema = self.generate_schema(end)
                    for kind, level in reversed(levels[1:]):
                        self.caravan_next = (level, kind, schema)
                        schema = self.generate_schema(level)
                        if self.caravan_next is not None:
                            self.caravan_next = None
                            raise ContractBindingError(f"a {kind} level was built without its inside")
                    return self.caravan_level(levels[0][0], schema)

        _DEEP_GENERATOR.append(_DeepGenerateSchema)
        return _DeepGenerateSchema


_DEEP_GENERATOR: list[type] = []


def _deep_core_schema(hint: Any) -> dict[str, Any]:
    """The core schema of ``hint`` as ``TypeAdapter(hint)`` builds it, long runs built in a loop."""
    from pydantic._internal import _config, _namespace_utils

    # The namespaces TypeAdapter takes from the frame that builds it.
    frame = sys._getframe(1)
    globalns = frame.f_globals
    localns = frame.f_locals if frame.f_locals is not globalns else {}
    generator = _deep_generator_class()(
        _config.ConfigWrapper(None),
        ns_resolver=_namespace_utils.NsResolver(
            namespaces_tuple=_namespace_utils.NamespacesTuple(locals=localns, globals=globalns),
            parent_namespace=localns,
        ),
    )
    return generator.clean_schema(generator.generate_schema(hint))


def _raw_wire_schema(hint: Any) -> dict[str, Any]:
    """``TypeAdapter``'s core schema of ``hint``; for a hint that reaches a run of
    list, map and null levels longer than ``_CHAIN_DEPTH``, the same with the
    run's levels built one at a time.

    The level-by-level route leans on Pydantic internals. If it fails for any
    reason (a Pydantic that reshaped them, or a declaration Pydantic cannot
    build), the hint is built by ``TypeAdapter`` exactly as a shallow one is,
    and what that raises is what the author sees: the worst case is the
    behavior of a codec without the route, never another error.
    """
    try:
        try:
            if _reaches_long_run(hint):
                return _deep_core_schema(hint)
        except Exception:  # noqa: BLE001, S110 — TypeAdapter below gives the author's error, if any
            pass
        return TypeAdapter(hint).core_schema
    except RecursionError:
        raise ContractBindingError(
            "a type nests too deeply to be bound, or the call stack is nearly exhausted: "
            "lists, maps and '| None' nest as deep as a description allows when each level "
            "is a plain list[...], dict[str, ...] or '| None'; a run broken by Annotated, a "
            "tuple, a set or a union of two types at every few levels nests only as far as "
            "Pydantic's own schema building reaches"
        ) from None


def _get_wire_validator(hint: Any) -> _Validator:
    """Build and cache a single-pass Wire 2 validator for ``hint``."""
    cache_key = _hint_cache_key(hint)
    if cache_key is not _UNCACHEABLE:
        with _cache_lock:
            cached = _wire_validators.get(cache_key)
        if cached is not None:
            return cached
    raw_schema = _raw_wire_schema(hint)
    extra_defs: dict[str, dict[str, Any] | None] = {}
    transformed = _transform_wire_schema(raw_schema, {}, extra_defs=extra_defs)
    resolved_extras = [v for v in extra_defs.values() if v is not None]
    if resolved_extras:
        if transformed.get("type") == "definitions":
            existing_refs = {
                d["ref"]
                for d in transformed.get("definitions", ())
                if isinstance(d, dict) and "ref" in d
            }
            transformed["definitions"] = [
                *transformed.get("definitions", ()),
                *(d for d in resolved_extras if d.get("ref") not in existing_refs),
            ]
        else:
            transformed = core_schema.definitions_schema(transformed, resolved_extras)
    validator = _Validator(transformed)
    if cache_key is not _UNCACHEABLE:
        with _cache_lock:
            _wire_validators[cache_key] = validator
    return validator


def encode_bytes_b64(value: bytes | bytearray) -> str:
    """Encode ``bytes`` / ``bytearray`` as standard RFC 4648 padded base64."""
    if not isinstance(value, (bytes, bytearray)):
        raise BadArgumentError(f"expected bytes, got {type(value).__name__}")
    return base64.b64encode(bytes(value)).decode("ascii")


def decode_bytes_b64(raw: Any, path: str = "bytes") -> bytes:
    """Strictly decode standard RFC 4648 padded base64 into ``bytes``."""
    if type(raw) is not str:
        raise BadArgumentError(f"{path}: expected base64 string, got {type(raw).__name__}")
    if len(raw) % 4 != 0 or _STD_B64_RE.fullmatch(raw) is None:
        raise BadArgumentError(f"{path}: invalid standard padded base64")
    try:
        decoded = base64.b64decode(raw.encode("ascii"), validate=True)
    except (binascii.Error, ValueError) as exc:
        raise BadArgumentError(f"{path}: invalid base64: {exc}") from exc
    # Reject non-canonical trailing bits (matches Go base64.StdEncoding.Strict()).
    if base64.b64encode(decoded).decode("ascii") != raw:
        raise BadArgumentError(f"{path}: non-canonical base64 padding")
    return decoded


_JSON_LEAVES = frozenset({str, int, bool, type(None)})


def _validate_any_finite(raw: Any, path: str) -> Any:
    """Verify untyped JSON values contain only finite numbers."""
    pending = [raw]
    while pending:
        node = pending.pop()
        if type(node) is float:
            if not math.isfinite(node):
                raise _untyped_error(raw, path)
        elif isinstance(node, list):
            pending.extend([item for item in node if type(item) not in _JSON_LEAVES])
        elif isinstance(node, dict):
            for key in node:
                if type(key) is not str:
                    raise _untyped_error(raw, path)
            pending.extend([item for item in node.values() if type(item) not in _JSON_LEAVES])
    return raw


def _untyped_error(raw: Any, path: str) -> BadArgumentError:
    """The first fault ``_validate_any_finite`` found, with the path to it."""
    pending = [(raw, path)]
    while pending:
        node, at = pending.pop()
        if type(node) is float and not math.isfinite(node):
            return BadArgumentError(f"{at}: non-finite float is not allowed")
        if isinstance(node, list):
            pending.extend([(item, f"{at}[{i}]") for i, item in enumerate(node)][::-1])
        elif isinstance(node, dict):
            if any(type(key) is not str for key in node):
                return BadArgumentError(f"{at}: object keys must be strings")
            pending.extend([(item, f"{at}.{key}") for key, item in node.items()][::-1])
    return BadArgumentError(f"{path}: not a JSON value")


def _resolve_class_hints(cls: type) -> dict[str, Any]:
    """Resolve PEP 563 annotations on a model, dataclass, or TypedDict."""
    module = inspect.getmodule(cls)
    globalns = getattr(module, "__dict__", {}) if module is not None else {}
    try:
        return get_type_hints(cls, globalns=globalns, include_extras=True)
    except Exception:  # noqa: BLE001 — fallback to raw annotations when local scope hides a type
        return getattr(cls, "__annotations__", {})


def _unsafe_integer(value: int, path: str) -> BadArgumentError:
    # Python writes out no integer of more digits than its limit.
    size = str(value) if value.bit_length() < 1000 else f"of {value.bit_length()} bits"
    return BadArgumentError(
        f"{path}: integer {size} outside safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
    )


def _to_finite_float(value: int | float, path: str) -> float:
    try:
        fval = float(value)
    except OverflowError as exc:
        raise BadArgumentError(f"{path}: number overflows IEEE-754 float range") from exc
    if not math.isfinite(fval):
        raise BadArgumentError(f"{path}: non-finite float is not allowed")
    return fval


def _value_matches_branch(value: Any, branch: Any, reads: _Reads) -> bool:
    base = _strip_annotated(branch)
    if base is Any or isinstance(base, typing.TypeVar):
        return True
    origin = get_origin(base)
    if base is None or base is type(None):
        return value is None
    if origin is Literal:
        return any(type(value) is type(lit) and value == lit for lit in get_args(base))
    if base is bool:
        return type(value) is bool
    if base is int:
        return type(value) is int
    if base is float:
        return type(value) in (int, float)
    if base is str:
        return type(value) is str
    if base is bytes:
        return isinstance(value, (bytes, bytearray))
    if origin is list or base is list:
        return isinstance(value, list)
    if origin is set or base is set:
        return isinstance(value, set)
    if origin is frozenset or base is frozenset:
        return isinstance(value, frozenset)
    if origin is collections.deque or base is collections.deque:
        return isinstance(value, collections.deque)
    if origin is tuple or base is tuple:
        return isinstance(value, (tuple, list))
    if origin is dict or base is dict or _is_typeddict(base):
        return isinstance(value, dict)
    if isinstance(base, type) and issubclass(base, BaseModel):
        return isinstance(value, BaseModel) and PydanticModelAdapter.is_compatible_model(
            value, base, reads.field
        )
    dc_match = DataclassAdapter.is_dataclass_hint(base)
    if dc_match is not None:
        return DataclassAdapter.is_dataclass_instance(value) and isinstance(value, dc_match[0])
    if isinstance(base, type):
        return isinstance(value, base)
    return True


def to_wire_json(value: Any, path: str = "value", *, hint: Any = Any) -> Any:
    """Recursively convert a Python value into Wire 2 JSON-compatible data.

    When ``hint`` is provided, serialization follows the declared type:
    subclass-only fields on ``BaseModel`` / ``dataclass`` / ``TypedDict`` are
    omitted, ``Field(exclude=True)`` is honored, and ``int`` values in
    ``float`` positions (including nested ``list[float]`` or ``-> float``) are
    converted to finite IEEE-754 floats.

    A value with more than 256 arrays and objects inside each other, one that
    contains itself included, is a ``BadArgumentError``: no message can hold it.
    """
    try:
        encoded = _encode(value, path, hint, False, 0, _Reads())
        return _run_encoders(encoded) if type(encoded) is types.GeneratorType else encoded
    except _jsontext.NestingError:
        raise _jsontext.NestingError(path) from None
    except (BadArgumentError, ContractBindingError):
        raise
    except Exception as exc:
        # The value's own code failed: an iterator, a property, a serializer.
        raise _unencodable(value, path, exc) from exc


def _unencodable(value: Any, path: str, exc: Exception) -> BadArgumentError:
    # Unlike ``str(exc)``, this gives a text even when the exception's own fails.
    reason = "".join(traceback.format_exception_only(exc)).strip()
    return BadArgumentError(f"{path}: {type(value).__name__} cannot be encoded: {reason}")


# Encoding one value gives the encoded value or, for one with values inside, its
# encoder: a generator that yields the encoder of each inner value, is sent what
# that gives, and returns the encoded whole. ``_run_encoders`` keeps the open
# encoders in a list, so a value's nesting takes nothing from the caller's stack.
# ``depth`` is the number of arrays and objects open around the value; for the
# encoder of an array or object it counts that one too. ``reads`` holds what
# values of an author's own class gave, even on a failed attempt.
type _Encoder = Generator[_Encoder, Any, Any]

# More open encoders than any value within the nesting limit needs: a value that
# contains itself with no array or object in between (a ``RootModel`` can) ends here.
_MAX_ENCODERS = 16 * _jsontext.MAX_NESTING


def _run_encoders(encoder: _Encoder) -> Any:
    opened = [encoder]
    value: Any = None
    error: BaseException | None = None
    while True:
        try:
            inner = opened[-1].send(value) if error is None else opened[-1].throw(error)
        except StopIteration as done:
            opened.pop()
            if not opened:
                return done.value
            value, error = done.value, None
        except BaseException as exc:
            opened.pop()
            if not opened:
                error = None  # this frame is in the exception's traceback
                raise
            value, error = None, exc
        else:
            if len(opened) >= _MAX_ENCODERS:
                raise _jsontext.NestingError()
            opened.append(inner)
            value, error = None, None


def _encode_items(items: Any, exact: bool, depth: int, reads: _Reads) -> _Encoder:
    """The array of ``items``: each its value, path and hint."""
    if depth > _jsontext.MAX_NESTING:
        raise _jsontext.NestingError()
    out: list[Any] = []
    for item, path, hint in items:
        encoded = _encode(item, path, hint, exact, depth, reads)
        out.append((yield encoded) if type(encoded) is types.GeneratorType else encoded)
    return out


def _encode_members(members: Any, exact: bool, depth: int, reads: _Reads) -> _Encoder:
    """The object of ``members``: each its name, value, path and hint."""
    if depth > _jsontext.MAX_NESTING:
        raise _jsontext.NestingError()
    out: dict[str, Any] = {}
    for name, item, path, hint in members:
        if name in out:
            raise BadArgumentError(f"{path}: the name is given more than once")
        encoded = _encode(item, path, hint, exact, depth, reads)
        out[name] = (yield encoded) if type(encoded) is types.GeneratorType else encoded
    return out


def _encode_root(root: tuple[Any, str, Any], exact: bool, depth: int, reads: _Reads) -> _Encoder:
    """What a ``RootModel`` holds: its value, path and hint."""
    encoded = _encode(*root, exact, depth, reads)
    return (yield encoded) if type(encoded) is types.GeneratorType else encoded


_PLAIN_CONTAINERS = frozenset({dict, list, tuple, set, frozenset, collections.deque})


class _Reads:
    """A union can try the same value several ways. Reuse what the author gave,
    including a failure. Keep the owner alive so its id cannot be reused.

    Plain stored attributes on models and dataclasses with default
    ``object.__getattribute__`` and no descriptor in the MRO are read directly
    from ``__dict__`` without allocating per-field cache entries.
    """

    def __init__(self) -> None:
        self._cache: dict[tuple[int, str, str], tuple[Any, Any, Exception | None]] = {}
        self._plain_fields: dict[tuple[type, str], bool] = {}

    def _is_plain_field(self, cls: type, name: str) -> bool:
        key = (cls, name)
        cached = self._plain_fields.get(key)
        if cached is not None:
            return cached
        plain = cls.__getattribute__ is object.__getattribute__ and not issubclass(cls, tuple)
        if plain:
            for base in cls.__mro__:
                ns = base.__dict__
                if "__dict__" in ns and base is not object:
                    # A class with a custom __dict__ descriptor cannot bypass getattr.
                    if not isinstance(ns["__dict__"], types.GetSetDescriptorType):
                        plain = False
                        break
                if name in ns and hasattr(ns[name], "__get__"):
                    plain = False
                    break
        self._plain_fields[key] = plain
        return plain

    def _once(self, owner: Any, kind: str, name: str, read: Callable[[], Any]) -> Any:
        key = (id(owner), kind, name)
        if key in self._cache:
            _, result, error = self._cache[key]
            if error is not None:
                raise error
            return result
        try:
            result = read()
        except Exception as exc:
            self._cache[key] = (owner, None, exc)
            raise
        self._cache[key] = (owner, result, None)
        return result

    def field(self, owner: Any, name: str) -> Any:
        if self._is_plain_field(type(owner), name):
            try:
                inst_dict = object.__getattribute__(owner, "__dict__")
            except AttributeError:
                inst_dict = None
            if type(inst_dict) is dict and name in inst_dict:
                return inst_dict[name]
        return self._once(owner, "field", name, lambda: getattr(owner, name))

    def present(self, value: dict[Any, Any], name: str) -> bool:
        if type(value) is dict:
            return name in value
        return self._once(value, "present", name, lambda: name in value)

    def entry(self, value: dict[Any, Any], name: str) -> Any:
        if type(value) is dict:
            return value[name]
        return self._once(value, "entry", name, lambda: value[name])

    def entries(self, value: dict[Any, Any]) -> Iterable[tuple[Any, Any]]:
        entries = self.items(value, value.items)
        if type(value) is dict or not _uses_stored_names(value):
            return entries
        # A TypedDict looks up a key. Plain dict.items() sees the stored value.
        # Reuse the first observation when another branch changes the access path.
        return (
            (k, self._once(value, "entry", k, lambda v=v: v))
            for k, v in entries
        )

    def items(self, value: Any, iterate: Callable[[], Iterable[Any]]) -> Iterable[Any]:
        if type(value) in _PLAIN_CONTAINERS:
            return iterate()
        return self._once(value, "items", "", lambda: list(iterate()))


def _uses_stored_names(value: dict[Any, Any]) -> bool:
    cls = type(value)
    return cls.items is dict.items and cls.__iter__ is dict.__iter__


def _as_dict(value: dict[Any, Any], path: str, reads: _Reads) -> dict[Any, Any]:
    """``value`` to look names up in: for a subclass that iterates in its own way,
    what its ``items`` gives, as where no names are declared."""
    if _uses_stored_names(value):
        return value
    out: dict[Any, Any] = {}
    for name, item in reads.items(value, value.items):
        if name in out:
            raise BadArgumentError(
                _cap_text(
                    f"{path}[{_short_repr(name)}]: the name is given more than once",
                    _MAX_ERROR_MESSAGE_CHARS,
                )
            )
        out[name] = item
    return out


def _array_items(items: Any, path: str, hints: Any) -> Any:
    for i, (item, hint) in enumerate(zip(items, hints, strict=False)):
        yield item, f"{path}[{i}]", hint


def _map_members(entries: Any, path: str, hint: Any) -> Any:
    for k, v in entries:
        if type(k) is not str:
            raise BadArgumentError(f"{path}: map key must be string, got {type(k).__name__}")
        yield k, v, f"{path}[{k!r}]", hint


def _encode_union(
    value: Any, path: str, args: tuple[Any, ...], exact: bool, depth: int, reads: _Reads
) -> _Encoder:
    concrete = [b for b in args if b is not type(None) and not _is_wildcard_branch(b)]
    wildcards = [b for b in args if b is not type(None) and _is_wildcard_branch(b)]
    last_err: Exception | None = None
    # How specific a ``TypedDict`` is for a dict depends on the names it gives.
    named = _as_dict(value, path, reads) if isinstance(value, dict) else value

    # Pass 1 prefers complete exact matches across the entire subtree. Pass 2,
    # only when the caller does not require an exact match, allows field projection.
    for exactly in (True,) if exact else (True, False):
        for branch in concrete if exactly else _order_branches_for_projection(concrete, named):
            if not _value_matches_branch(value, branch, reads):
                continue
            try:
                encoded = _encode(value, path, branch, exactly, depth, reads)
                return (yield encoded) if type(encoded) is types.GeneratorType else encoded
            except _jsontext.NestingError:
                raise
            except BadArgumentError as exc:
                last_err = exc

    # Pass 3: fall back to wildcard (Any / TypeVar) union members after concrete members.
    if wildcards:
        encoded = _encode(value, path, Any, False, depth, reads)
        return (yield encoded) if type(encoded) is types.GeneratorType else encoded

    if last_err is not None:
        raise last_err
    raise BadArgumentError(f"{path}: value of type {type(value).__name__} does not match union")


def _encode(value: Any, path: str, hint: Any, exact: bool, depth: int, reads: _Reads) -> Any:
    """``value`` encoded, or its encoder when it may have values inside."""
    base_hint = _strip_annotated(hint) if hint is not inspect.Parameter.empty else Any
    origin = get_origin(base_hint)
    args = get_args(base_hint)

    if origin is Union or origin is types.UnionType:
        if value is None:
            if type(None) in args:
                return None
            raise BadArgumentError(f"{path}: value cannot be null")
        return _encode_union(value, path, args, exact, depth, reads)

    is_typed_hint = base_hint is not Any and not isinstance(base_hint, typing.TypeVar)

    if base_hint is None or base_hint is type(None):
        if value is not None:
            raise BadArgumentError(f"{path}: expected null, got {type(value).__name__}")
        return None

    if value is None:
        if is_typed_hint:
            raise BadArgumentError(f"{path}: value cannot be null")
        return None

    if is_typed_hint:
        if origin is Literal:
            for lit in args:
                if isinstance(lit, enum.Enum):
                    if value is lit:
                        return _enum_wire_value(lit)
                elif type(value) is type(lit) and value == lit:
                    return value
            raise BadArgumentError(
                _cap_text(
                    f"{path}: expected one of {args!r}, got {_short_repr(value)}",
                    _MAX_ERROR_MESSAGE_CHARS,
                )
            )
        if base_hint is bool:
            if type(value) is not bool:
                raise BadArgumentError(f"{path}: expected boolean, got {type(value).__name__}")
            return value
        if base_hint is int:
            if type(value) is not int:
                raise BadArgumentError(f"{path}: expected integer, got {type(value).__name__}")
            if value < MIN_SAFE_INT or value > MAX_SAFE_INT:
                raise _unsafe_integer(value, path)
            return value
        if base_hint is float:
            if type(value) not in (int, float):
                raise BadArgumentError(f"{path}: expected number, got {type(value).__name__}")
            return _to_finite_float(value, path)
        if base_hint is str:
            if type(value) is not str:
                raise BadArgumentError(f"{path}: expected string, got {type(value).__name__}")
            return value
        if base_hint is bytes:
            if not isinstance(value, (bytes, bytearray)):
                raise BadArgumentError(f"{path}: expected bytes, got {type(value).__name__}")
            return encode_bytes_b64(value)
        if isinstance(base_hint, type) and issubclass(base_hint, enum.Enum):
            if not isinstance(value, base_hint):
                raise BadArgumentError(
                    f"{path}: expected {base_hint.__name__}, got {type(value).__name__}"
                )
            return _enum_wire_value(value)
        if isinstance(base_hint, type) and issubclass(base_hint, RootModel):
            return _encode_root(
                PydanticModelAdapter.root_member(
                    value,
                    base_hint,
                    path,
                    read_field=reads.field,
                    resolve_hints=_resolve_class_hints,
                    exact=exact,
                ),
                exact,
                depth,
                reads,
            )
        if isinstance(base_hint, type) and issubclass(base_hint, BaseModel):
            return _encode_members(
                PydanticModelAdapter.wire_members(
                    value,
                    base_hint,
                    path,
                    read_field=reads.field,
                    resolve_hints=_resolve_class_hints,
                    exact=exact,
                ),
                exact,
                depth + 1,
                reads,
            )
        if (
            isinstance(base_hint, type)
            and issubclass(base_hint, tuple)
            and hasattr(base_hint, "_fields")
        ):
            if not isinstance(value, base_hint):
                raise BadArgumentError(
                    f"{path}: expected {base_hint.__name__}, got {type(value).__name__}"
                )
            if exact and type(value) is not base_hint:
                raise BadArgumentError(
                    f"{path}: {type(value).__name__} is not an exact match for {base_hint.__name__}"
                )
            resolved = _resolve_class_hints(base_hint)
            # Share the sequence with tuple[...] and Any branches. Reading by
            # attribute can give a different answer from iterating the tuple.
            names = base_hint._fields
            fields = tuple(reads.items(value, lambda: (getattr(value, n) for n in names)))
            if len(fields) != len(names):
                raise BadArgumentError(f"{path}: expected tuple of length {len(names)}, got {len(fields)}")
            return _encode_items(
                [
                    (field, f"{path}.{fname}", resolved.get(fname, Any))
                    for fname, field in zip(names, fields, strict=True)
                ],
                exact,
                depth + 1,
                reads,
            )
        dc_hint = DataclassAdapter.is_dataclass_hint(base_hint)
        if dc_hint is not None:
            return _encode_members(
                DataclassAdapter.wire_members(
                    value,
                    dc_hint[0],
                    dc_hint[1],
                    path,
                    resolve_hints=_resolve_class_hints,
                    substitute_type_params=_substitute_type_params,
                    read_field=reads.field,
                    exact=exact,
                    type_args_key=_type_args_cache_key,
                ),
                exact,
                depth + 1,
                reads,
            )
        if _is_typeddict(base_hint):
            return _encode_members(
                _typeddict_members(value, base_hint, path, exact, reads), exact, depth + 1, reads
            )
        if origin is dict or base_hint is dict:
            if not isinstance(value, dict):
                raise BadArgumentError(f"{path}: expected dict, got {type(value).__name__}")
            val_hint = args[1] if origin is dict and len(args) == 2 else Any
            entries = reads.entries(value)
            return _encode_members(_map_members(entries, path, val_hint), exact, depth + 1, reads)
        for kind in (list, set, frozenset, collections.deque):
            if origin is kind or base_hint is kind:
                if not isinstance(value, kind):
                    raise BadArgumentError(
                        f"{path}: expected {kind.__name__}, got {type(value).__name__}"
                    )
                elem_hint = args[0] if origin is kind and args else Any
                items = reads.items(value, value.__iter__)
                hints = itertools.repeat(elem_hint)
                return _encode_items(_array_items(items, path, hints), exact, depth + 1, reads)
        if origin is tuple or base_hint is tuple:
            if not isinstance(value, (tuple, list)):
                raise BadArgumentError(f"{path}: expected tuple, got {type(value).__name__}")
            # The length that counts is that of what is sent.
            items = tuple(reads.items(value, value.__iter__))
            item_hints: Any = itertools.repeat(Any)
            if origin is tuple and args:
                if len(args) == 2 and args[1] is Ellipsis:
                    item_hints = itertools.repeat(args[0])
                elif len(items) != len(args):
                    raise BadArgumentError(
                        f"{path}: expected tuple of length {len(args)}, got {len(items)}"
                    )
                else:
                    item_hints = args
            return _encode_items(_array_items(items, path, item_hints), exact, depth + 1, reads)

    if type(value) is bool:
        return value
    if type(value) is int:
        if value < MIN_SAFE_INT or value > MAX_SAFE_INT:
            raise _unsafe_integer(value, path)
        return value
    if type(value) is float:
        return _to_finite_float(value, path)
    if type(value) is str:
        return value
    if isinstance(value, (bytes, bytearray)):
        return encode_bytes_b64(value)
    if isinstance(value, enum.Enum):
        return _enum_wire_value(value)

    # A struct instance where no type is declared is encoded as its own type.
    if isinstance(value, BaseModel) or DataclassAdapter.is_dataclass_instance(value):
        return _encode(value, path, type(value), exact, depth, reads)

    if isinstance(value, dict):
        entries = reads.entries(value)
        return _encode_members(_map_members(entries, path, Any), exact, depth + 1, reads)

    if isinstance(value, (list, tuple, set, frozenset, collections.deque)):
        items = reads.items(value, value.__iter__)
        hints = itertools.repeat(Any)
        return _encode_items(_array_items(items, path, hints), exact, depth + 1, reads)

    # Fallback for custom Pydantic-compatible types (e.g. UUID, datetime, Path).
    try:
        [message] = reads.items(value, lambda: [_custom.written(value)])
    except Exception as exc:
        raise _unencodable(value, path, exc) from exc
    if not message.sound:
        raise BadArgumentError(message.fault(path))
    return _encode(message.value, path, Any, exact, depth, reads)


def _type_args_cache_key(type_args: tuple[Any, ...]) -> Any:
    if not type_args:
        return ()
    keys: list[Any] = []
    for arg in type_args:
        k = _hint_cache_key(arg)
        if k is _UNCACHEABLE:
            return None
        keys.append(k)
    return tuple(keys)


_TYPEDDICT_SPEC_CACHE: dict[
    Any, tuple[tuple[tuple[str, Any, bool], ...], frozenset[str]]
] = {}


def _typeddict_spec(td_cls: Any) -> tuple[tuple[tuple[str, Any, bool], ...], frozenset[str]]:
    if isinstance(td_cls, type) and not get_args(td_cls):
        cache_key: Any = td_cls
    else:
        ck = _hint_cache_key(td_cls)
        cache_key = None if ck is _UNCACHEABLE else ck
    if cache_key is not None:
        cached = _TYPEDDICT_SPEC_CACHE.get(cache_key)
        if cached is not None:
            return cached
    resolved = _resolve_class_hints(td_cls)
    for td_key in resolved:
        validate_wire_field_name(td_cls.__name__, td_key, td_key)
    req_set = frozenset(_typeddict_required_keys(td_cls, resolved))
    specs = tuple(
        (k, _unwrap_field_qualifier(fhint), k in req_set) for k, fhint in resolved.items()
    )
    allowed = frozenset(resolved.keys())
    entry = (specs, allowed)
    if cache_key is not None:
        _TYPEDDICT_SPEC_CACHE[cache_key] = entry
    return entry


def _typeddict_members(
    value: Any, td_cls: Any, path: str, exact: bool, reads: _Reads
) -> list[Any]:
    if not isinstance(value, dict):
        raise BadArgumentError(
            f"{path}: expected dict for {td_cls.__name__}, got {type(value).__name__}"
        )
    value = _as_dict(value, path, reads)
    specs, allowed = _typeddict_spec(td_cls)
    if exact:
        for k in value:
            if k not in allowed:
                raise BadArgumentError(
                    _cap_text(
                        f"{path}: unknown field {_short_repr(k)} for {td_cls.__name__}",
                        _MAX_ERROR_MESSAGE_CHARS,
                    )
                )
    members: list[Any] = []
    for k, unwrapped_hint, is_req in specs:
        if reads.present(value, k):
            members.append((k, reads.entry(value, k), f"{path}.{k}", unwrapped_hint))
        elif is_req:
            raise BadArgumentError(
                f"{path}: missing required field {k!r} for {td_cls.__name__}"
            )
    return members


def bind_type(hint: Any) -> None:
    """Validate and compile the Wire 2 contract binding for ``hint``.

    Raises :class:`ContractBindingError` (a :class:`TypeError` subclass) if any
    reachable struct type cannot be represented in the Wire 2 contract (for
    example, a dataclass with a required ``InitVar``, an excluded field with no
    local default, duplicate wire field names, or an unbindable initializer).
    """
    hint = _unwrap_field_qualifier(hint)
    if (
        hint is Any
        or hint is inspect.Parameter.empty
        or hint is None
        or hint is type(None)
        or isinstance(hint, typing.TypeVar)
    ):
        return
    _get_wire_validator(hint)


def bind_interface(interface_cls: type) -> None:
    """Eagerly validate Wire 2 type bindings for every method on ``interface_cls``."""
    if not getattr(interface_cls, "__caravan_wagon__", False):
        raise TypeError(
            f"{interface_cls.__name__} is not @wagon-decorated; "
            "codec lookups require @wagon metadata."
        )
    for method_name in interface_cls.__caravan_methods__:
        param_hints, return_hint = _hints_for(interface_cls, method_name)
        for hint in param_hints.values():
            bind_type(hint)
        bind_type(return_hint)


def from_wire_json(raw: Any, hint: Any, path: str = "value", *, nesting: int | None = None) -> Any:
    """Strictly decode a Wire 2 JSON value into the Python type ``hint`` in one pass.

    ``nesting`` is how deep ``raw`` nests at most, where the message it came in
    was read; without it the value is measured.
    """
    hint = _unwrap_field_qualifier(hint)
    if hint is Any or hint is inspect.Parameter.empty or isinstance(hint, typing.TypeVar):
        return _validate_any_finite(raw, path)
    if hint is None or hint is type(None):
        if raw is not None:
            raise BadArgumentError(f"{path}: expected null, got {type(raw).__name__}")
        return None

    def decode(value: Any) -> Any:
        try:
            validator_obj = _get_wire_validator(hint)
            validator = validator_obj.current
        except ContractBindingError:
            raise
        except Exception as exc:
            raise BadArgumentError(f"{path}: unsupported type {hint!r}: {exc}") from exc
        tap = _DiagnosticTap()
        tap_token = _ACTIVE_TAP.set(tap)
        try:
            return validator.validate_python(value)
        except (ContractBindingError, _stack.NoThreadError):
            raise
        except ValidationError as exc:
            _ACTIVE_TAP.reset(tap_token)
            tap_token = None  # type: ignore[assignment]
            msg = _diagnose_validation_failure(validator_obj, value, path, exc, tap)
            raise BadArgumentError(msg) from exc
        except Exception as exc:
            raise BadArgumentError(f"{path}: {_clean_reason(str(exc))}") from exc
        finally:
            if tap_token is not None:
                _ACTIVE_TAP.reset(tap_token)

    if nesting is None:
        deep = _stack.nests_more_than(raw, _stack.ORDINARY_NESTING)
    else:
        deep = nesting > _stack.ORDINARY_NESTING
    if deep:
        return _stack.deep(decode, raw, max_nesting=nesting)
    if _stack.nearly_full():
        return _stack.on_fresh_stack(decode, raw)
    return decode(raw)


def _hints_for(interface_cls: type, method_name: str) -> tuple[dict[str, Any], Any]:
    """Return cached ``(param_hints, return_hint)`` for a ``@wagon`` method."""
    key = (interface_cls, method_name)
    with _cache_lock:
        cached = _cache.get(key)
    if cached is not None:
        return cached

    if not getattr(interface_cls, "__caravan_wagon__", False):
        raise TypeError(
            f"{interface_cls.__name__} is not @wagon-decorated; "
            "codec lookups require @wagon metadata."
        )
    if method_name not in interface_cls.__caravan_methods__:
        raise LookupError(f"{interface_cls.__name__} has no method {method_name!r}")

    method = getattr(interface_cls, method_name)
    module = inspect.getmodule(interface_cls)
    globalns = dict(getattr(module, "__dict__", {}) if module is not None else {})
    globalns.update(getattr(method, "__globals__", {}))
    hints = get_type_hints(method, globalns=globalns, include_extras=True)

    sig: inspect.Signature = interface_cls.__caravan_methods__[method_name]
    param_hints: dict[str, Any] = {}
    for name in sig.parameters:
        if name == "self":
            continue
        param_hints[name] = hints.get(name, inspect.Parameter.empty)

    return_hint = hints.get("return", inspect.Parameter.empty)
    result = (param_hints, return_hint)
    with _cache_lock:
        _cache[key] = result
    return result


def encode_call(
    interface_cls: type, method_name: str, /, *args: Any, **kwargs: Any
) -> dict[str, Any]:
    """Bind ``args``/``kwargs`` to the method signature and return ``{"args": {...}}``.

    Omitted optional parameters are intentionally omitted from ``"args"`` so
    the remote server applies the interface's declared defaults (Wire 2 §2).
    """
    param_hints, _ = _hints_for(interface_cls, method_name)
    sig: inspect.Signature = interface_cls.__caravan_methods__[method_name]
    bound = sig.bind(None, *args, **kwargs)

    encoded_args: dict[str, Any] = {}
    for name, value in bound.arguments.items():
        if name == "self":
            continue
        encoded_args[_pinned.wire_name(interface_cls, name)] = to_wire_json(
            value, name, hint=param_hints.get(name, inspect.Parameter.empty)
        )
    return {"args": encoded_args}


def decode_call(
    interface_cls: type,
    method_name: str,
    envelope: dict[str, Any],
    *,
    apply_defaults: bool = True,
    nesting: int | None = None,
) -> dict[str, Any]:
    """Strictly decode a Wire 2 ``{"args": {...}}`` envelope into method kwargs.

    When ``apply_defaults`` is True (the default for server dispatch), omitted
    optional parameters are populated from the ``@wagon`` interface's declared
    defaults so providers cannot silently diverge from the interface contract.
    ``nesting`` is how deep the message nests (see ``from_wire_json``).
    """
    param_hints, _ = _hints_for(interface_cls, method_name)
    sig: inspect.Signature = interface_cls.__caravan_methods__[method_name]

    raw_args = envelope.get("args")
    if type(raw_args) is not dict:
        raise BadArgumentError("envelope 'args' must be a JSON object")

    declared = {name: p for name, p in sig.parameters.items() if name != "self"}
    for name in raw_args:
        if name not in declared:
            raise BadArgumentError(
                _cap_text(f"unknown parameter {_short_repr(name)}", _MAX_ERROR_MESSAGE_CHARS)
            )

    decoded: dict[str, Any] = {}
    for name, param in declared.items():
        if name in raw_args:
            decoded[name] = from_wire_json(raw_args[name], param_hints[name], name, nesting=nesting)
        elif param.default is inspect.Parameter.empty:
            raise BadArgumentError(f"missing required parameter {name!r}")
        elif apply_defaults:
            decoded[name] = copy.deepcopy(param.default)
    return decoded


def encode_return(interface_cls: type, method_name: str, value: Any) -> Any:
    """Encode a method return value according to the method's declared return type."""
    _, return_hint = _hints_for(interface_cls, method_name)
    return to_wire_json(value, "result", hint=return_hint)


def decode_return(
    interface_cls: type, method_name: str, raw: Any, *, nesting: int | None = None
) -> Any:
    """Decode a Wire 2 JSON result value using the method's return annotation."""
    _, return_hint = _hints_for(interface_cls, method_name)
    return from_wire_json(raw, return_hint, "result", nesting=nesting)


def _clear_cache() -> None:
    """Reset the type-hint, validator, and struct-binding caches. For tests only."""
    with _cache_lock:
        _cache.clear()
        _wire_validators.clear()
    clear_binding_cache()
