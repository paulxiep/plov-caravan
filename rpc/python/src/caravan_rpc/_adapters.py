"""Built-in Python adapters for dataclasses and Pydantic models.

Each struct type compiles once into a single :class:`StructBinding` that translates
between the Wire 2 contract and native Python / Pydantic construction:

- **Caravan owns the Wire 2 contract:** canonical struct field names
  (``^[a-z][a-z0-9_]*$``), field visibility, JSON types, bounds, base64, and
  rejection of undeclared or excluded input.
- **The Python type owns construction:** its initializer, defaults, dependent
  factories, and validators run once in their native order.
"""

from __future__ import annotations

import copy
import dataclasses
import inspect
import re
import threading
import typing
from collections.abc import Callable
from typing import Annotated, Any, Protocol, get_args, get_origin, get_type_hints

from pydantic import BaseModel, RootModel
from pydantic.dataclasses import is_pydantic_dataclass
from pydantic.fields import FieldInfo
from pydantic_core import PydanticUndefined, SchemaValidator, core_schema

from . import _stack
from ._errors import BadArgumentError, ContractBindingError

# One wire field of a value: its wire name, value, path and declared type.
WireMember = tuple[str, Any, str, Any]
ResolveHintsFn = Callable[[type[Any]], dict[str, Any]]
SubstituteParamsFn = Callable[[Any, dict[Any, Any]], Any]


class CompiledValidator(Protocol):
    """A compiled schema, whose form may depend on the value being decoded."""

    @property
    def current(self) -> SchemaValidator: ...


CompileValidatorFn = Callable[..., CompiledValidator]

WIRE_FIELD_NAME_RE = re.compile(r"^[a-z][a-z0-9_]*$")
LOCAL_FIELD_ALIAS_PREFIX = "__caravan_local__"
OMITTED = object()

_binding_lock = threading.Lock()
_binding_cache: dict[type[Any], StructBinding] = {}


def clear_binding_cache() -> None:
    """Reset the cached struct field bindings. For tests only."""
    with _binding_lock:
        _binding_cache.clear()


def validate_wire_field_name(owner_name: str, py_name: str, wire_name: str) -> None:
    """Validate that ``wire_name`` satisfies the Wire 2 struct field grammar."""
    if WIRE_FIELD_NAME_RE.fullmatch(wire_name) is None:
        raise ContractBindingError(
            f"{owner_name}.{py_name}: Wire 2 struct field name {wire_name!r} "
            "must match '^[a-z][a-z0-9_]*$'"
        )


@dataclasses.dataclass(frozen=True)
class WireFieldSpec:
    """One wire-visible field mapping between Python attribute and Wire 2 JSON key."""

    py_name: str
    wire_name: str
    default_is_field_info: bool = False


@dataclasses.dataclass(frozen=True)
class LocalDefaultField:
    """Local default descriptor for stdlib dataclass excluded fields backed by ``FieldInfo``."""

    py_name: str
    has_default: bool
    default: Any
    default_factory: Callable[..., Any] | None
    factory_takes_data: bool


@dataclasses.dataclass(frozen=True)
class CtorParamSpec:
    """Constructor parameter descriptor for ``__init__`` argument binding."""

    name: str
    kind: inspect._ParameterKind
    has_default: bool
    default: Any


@dataclasses.dataclass(frozen=True)
class StructBinding:
    """Single source of truth for encoding, accepted wire names, and construction."""

    cls: type[Any]
    is_pydantic_dc: bool
    wire_fields: tuple[WireFieldSpec, ...]
    wire_by_py: dict[str, WireFieldSpec]
    wire_by_wire: dict[str, WireFieldSpec]
    allowed_wire_keys: frozenset[str]
    local_field_names: frozenset[str]
    optional_wire_py_names: frozenset[str]
    explicit_excluded_defaults: tuple[LocalDefaultField, ...]
    ctor_params: tuple[CtorParamSpec, ...]


_DC_FIELD_HINTS_CACHE: dict[tuple[type[Any], tuple[Any, ...]], tuple[tuple[str, str, Any], ...]] = {}
_MODEL_FIELD_HINTS_CACHE: dict[type[Any], tuple[tuple[str, str, Any], ...]] = {}


def _resolve_struct_hints(cls: type[Any]) -> dict[str, Any]:
    """Resolve PEP 563 and ``Annotated`` hints on a struct class."""
    module = inspect.getmodule(cls)
    globalns = getattr(module, "__dict__", {}) if module is not None else {}
    try:
        return get_type_hints(cls, globalns=globalns, include_extras=True)
    except Exception:  # noqa: BLE001 — fallback when local scope hides a forward ref
        return dict(getattr(cls, "__annotations__", {}))


def _extract_annotated_field_infos(hint: Any) -> list[FieldInfo]:
    """Collect ``FieldInfo`` metadata from ``Annotated`` (unwrapping PEP 695 aliases)."""
    out: list[FieldInfo] = []
    seen: set[int] = set()
    cur = hint
    while True:
        if isinstance(cur, typing.TypeAliasType):
            hid = id(cur)
            if hid in seen:
                break
            seen.add(hid)
            cur = cur.__value__
            continue
        origin = get_origin(cur)
        if isinstance(origin, typing.TypeAliasType):
            hid = id(cur)
            if hid in seen:
                break
            seen.add(hid)
            cur = origin.__value__
            continue
        if origin is Annotated:
            args = get_args(cur)
            if not args:
                break
            for meta in args[1:]:
                if isinstance(meta, FieldInfo):
                    out.append(meta)
            cur = args[0]
            continue
        break
    return out


def _resolve_wire_name_from_finfos(py_name: str, finfos: list[FieldInfo]) -> str:
    """Pick one canonical Wire 2 JSON key from declared Pydantic ``FieldInfo`` metadata."""
    for fi in finfos:
        if isinstance(fi.alias, str):
            return fi.alias
    for fi in finfos:
        if isinstance(fi.serialization_alias, str):
            return fi.serialization_alias
    for fi in finfos:
        if isinstance(fi.validation_alias, str):
            return fi.validation_alias
    return py_name


def _local_default_from_finfos(
    py_name: str, finfos: list[FieldInfo]
) -> LocalDefaultField:
    for fi in finfos:
        if fi.default_factory is not None:
            return LocalDefaultField(
                py_name=py_name,
                has_default=True,
                default=None,
                default_factory=fi.default_factory,
                factory_takes_data=bool(
                    getattr(fi, "default_factory_takes_validated_data", False)
                ),
            )
        if fi.default is not PydanticUndefined:
            return LocalDefaultField(
                py_name=py_name,
                has_default=True,
                default=fi.default,
                default_factory=None,
                factory_takes_data=False,
            )
    return LocalDefaultField(
        py_name=py_name,
        has_default=False,
        default=None,
        default_factory=None,
        factory_takes_data=False,
    )


def _eval_local_default(
    spec: LocalDefaultField, validated_data: dict[str, Any]
) -> Any:
    if spec.default_factory is not None:
        if spec.factory_takes_data:
            return spec.default_factory(validated_data)
        return spec.default_factory()
    return copy.deepcopy(spec.default)


def _inspect_ctor_params(cls: type[Any]) -> tuple[CtorParamSpec, ...]:
    try:
        sig = inspect.signature(cls.__init__)
    except (TypeError, ValueError) as exc:
        raise ContractBindingError(
            f"{cls.__name__}.__init__ signature cannot be inspected: {exc}"
        ) from exc
    params: list[CtorParamSpec] = []
    for idx, param in enumerate(sig.parameters.values()):
        if idx == 0:
            continue
        has_default = param.default is not inspect.Parameter.empty
        params.append(
            CtorParamSpec(
                name=param.name,
                kind=param.kind,
                has_default=has_default,
                default=param.default if has_default else None,
            )
        )
    return tuple(params)


def _validate_ctor_binding(
    cls_name: str,
    ctor_params: tuple[CtorParamSpec, ...],
    wire_fields: list[WireFieldSpec],
    wire_by_py: dict[str, WireFieldSpec],
    wire_by_wire: dict[str, WireFieldSpec],
    explicit_excluded_names: set[str],
) -> None:
    """Verify every required ``__init__`` parameter and every wire field can be bound."""
    has_var_kw = any(p.kind is inspect.Parameter.VAR_KEYWORD for p in ctor_params)
    explicit_param_names = {
        p.name
        for p in ctor_params
        if p.kind
        in (
            inspect.Parameter.POSITIONAL_ONLY,
            inspect.Parameter.POSITIONAL_OR_KEYWORD,
            inspect.Parameter.KEYWORD_ONLY,
        )
    }

    for p in ctor_params:
        if (
            not p.has_default
            and p.kind
            not in (inspect.Parameter.VAR_POSITIONAL, inspect.Parameter.VAR_KEYWORD)
            and p.name not in wire_by_py
            and p.name not in wire_by_wire
            and p.name not in explicit_excluded_names
        ):
            raise ContractBindingError(
                f"{cls_name}.__init__ requires parameter {p.name!r} "
                "that cannot be bound from the Wire 2 contract"
            )

    if not has_var_kw:
        for wf in wire_fields:
            if (
                wf.py_name not in explicit_param_names
                and wf.wire_name not in explicit_param_names
            ):
                raise ContractBindingError(
                    f"{cls_name}.__init__ does not accept declared wire field "
                    f"{wf.py_name!r} (wire name {wf.wire_name!r})"
                )


def _lookup_param_value(
    param_name: str,
    py_values: dict[str, Any],
    wire_values: dict[str, Any] | None,
    wire_to_py: dict[str, str],
) -> tuple[bool, Any, str | None]:
    if param_name in py_values:
        return True, py_values[param_name], param_name
    if wire_values is not None and param_name in wire_values:
        return True, wire_values[param_name], wire_to_py.get(param_name)
    return False, None, None


def _bind_ctor_arguments(
    ctor_params: tuple[CtorParamSpec, ...],
    py_values: dict[str, Any],
    *,
    wire_values: dict[str, Any] | None = None,
    wire_fields: tuple[WireFieldSpec, ...] = (),
    wire_to_py: dict[str, str] | None = None,
) -> tuple[list[Any], dict[str, Any]]:
    """Bind present wire-decoded values against ``ctor_params`` for ``__init__``."""
    w2p = wire_to_py or {}
    last_pos_only_needed = -1
    for idx, p in enumerate(ctor_params):
        if p.kind is inspect.Parameter.POSITIONAL_ONLY:
            found, _, _ = _lookup_param_value(p.name, py_values, wire_values, w2p)
            if found:
                last_pos_only_needed = idx

    pos_args: list[Any] = []
    kw_args: dict[str, Any] = {}
    used_py: set[str] = set()
    for idx, p in enumerate(ctor_params):
        if p.kind is inspect.Parameter.POSITIONAL_ONLY:
            found, val, matched_py = _lookup_param_value(
                p.name, py_values, wire_values, w2p
            )
            if found:
                pos_args.append(val)
                if matched_py is not None:
                    used_py.add(matched_py)
            elif idx < last_pos_only_needed:
                pos_args.append(copy.deepcopy(p.default))
            else:
                continue
        elif p.kind in (
            inspect.Parameter.POSITIONAL_OR_KEYWORD,
            inspect.Parameter.KEYWORD_ONLY,
        ):
            found, val, matched_py = _lookup_param_value(
                p.name, py_values, wire_values, w2p
            )
            if found:
                kw_args[p.name] = val
                if matched_py is not None:
                    used_py.add(matched_py)
        elif p.kind is inspect.Parameter.VAR_KEYWORD:
            if wire_values is not None and wire_fields:
                for wf in wire_fields:
                    if wf.py_name not in used_py and wf.py_name in py_values:
                        kw_args[wf.wire_name] = py_values[wf.py_name]
                        used_py.add(wf.py_name)
            else:
                for k, v in py_values.items():
                    if k not in used_py and k not in kw_args:
                        kw_args[k] = v
                        used_py.add(k)
    return pos_args, kw_args


class DataclassAdapter:
    """Adapter for stdlib ``@dataclass`` and ``@pydantic.dataclasses.dataclass``."""

    @staticmethod
    def is_dataclass_hint(hint: Any) -> tuple[type[Any], tuple[Any, ...]] | None:
        """Return ``(dc_cls, type_args)`` if ``hint`` names a concrete or generic dataclass."""
        if isinstance(hint, type) and dataclasses.is_dataclass(hint):
            return (hint, ())
        origin = get_origin(hint)
        if isinstance(origin, type) and dataclasses.is_dataclass(origin):
            return (origin, get_args(hint))
        return None

    @staticmethod
    def is_dataclass_instance(value: Any) -> bool:
        return dataclasses.is_dataclass(value) and not isinstance(value, type)

    @classmethod
    def bind(cls, dc_cls: type[Any]) -> StructBinding:
        """Build and cache the canonical :class:`StructBinding` for ``dc_cls``."""
        with _binding_lock:
            cached = _binding_cache.get(dc_cls)
        if cached is not None:
            return cached

        is_pdc = is_pydantic_dataclass(dc_cls)
        dc_fields_map = getattr(dc_cls, "__dataclass_fields__", {})
        pydantic_fields = getattr(dc_cls, "__pydantic_fields__", None)
        resolved_hints = _resolve_struct_hints(dc_cls)

        ctor_params: tuple[CtorParamSpec, ...] = ()
        ctor_by_name: dict[str, CtorParamSpec] = {}
        if not is_pdc:
            ctor_params = _inspect_ctor_params(dc_cls)
            ctor_by_name = {p.name: p for p in ctor_params}

        wire_fields: list[WireFieldSpec] = []
        wire_by_py: dict[str, WireFieldSpec] = {}
        wire_by_wire: dict[str, WireFieldSpec] = {}
        local_field_names: set[str] = set()
        optional_wire_py_names: set[str] = set()
        explicit_excluded_defaults: list[LocalDefaultField] = []

        for name, f in dc_fields_map.items():
            ftype = getattr(f, "_field_type", dataclasses._FIELD)
            if ftype is dataclasses._FIELD_CLASSVAR:
                continue
            if ftype is dataclasses._FIELD_INITVAR:
                finfos_iv = [
                    *([f.default] if isinstance(f.default, FieldInfo) else []),
                    *_extract_annotated_field_infos(resolved_hints.get(name)),
                ]
                fi_default = _local_default_from_finfos(name, finfos_iv)
                has_iv_default = (
                    fi_default.has_default
                    or (
                        not isinstance(f.default, FieldInfo)
                        and f.default is not dataclasses.MISSING
                    )
                    or f.default_factory is not dataclasses.MISSING
                    or (name in ctor_by_name and ctor_by_name[name].has_default)
                )
                if not has_iv_default:
                    raise ContractBindingError(
                        f"dataclass {dc_cls.__name__} has required InitVar {name!r} "
                        "that cannot be represented in the Wire 2 contract"
                    )
                local_field_names.add(name)
                continue

            if not f.init:
                local_field_names.add(name)
                continue

            finfos: list[FieldInfo] = []
            if isinstance(pydantic_fields, dict) and isinstance(
                pydantic_fields.get(name), FieldInfo
            ):
                finfos.append(pydantic_fields[name])
            if isinstance(f.default, FieldInfo) and f.default not in finfos:
                finfos.append(f.default)
            for afi in _extract_annotated_field_infos(resolved_hints.get(name)):
                if afi not in finfos:
                    finfos.append(afi)

            if any(fi.exclude is True for fi in finfos):
                fi_default = _local_default_from_finfos(name, finfos)
                has_py_default = (
                    not isinstance(f.default, FieldInfo)
                    and f.default is not dataclasses.MISSING
                ) or f.default_factory is not dataclasses.MISSING
                has_ctor_default = name in ctor_by_name and ctor_by_name[name].has_default
                if not (fi_default.has_default or has_py_default or has_ctor_default):
                    raise ContractBindingError(
                        f"dataclass {dc_cls.__name__}.{name}: Field(exclude=True) without "
                        "a default cannot be reconstructed from the Wire 2 contract"
                    )
                local_field_names.add(name)
                if not is_pdc and fi_default.has_default and (
                    isinstance(f.default, FieldInfo) or not has_ctor_default
                ):
                    explicit_excluded_defaults.append(fi_default)
                continue

            wire_name = _resolve_wire_name_from_finfos(name, finfos)
            validate_wire_field_name(dc_cls.__name__, name, wire_name)
            if wire_name in wire_by_wire:
                other = wire_by_wire[wire_name]
                raise ContractBindingError(
                    f"dataclass {dc_cls.__name__}: duplicate Wire 2 field name "
                    f"{wire_name!r} (fields {other.py_name!r} and {name!r})"
                )
            spec = WireFieldSpec(
                py_name=name,
                wire_name=wire_name,
                default_is_field_info=isinstance(f.default, FieldInfo),
            )
            wire_fields.append(spec)
            wire_by_py[name] = spec
            wire_by_wire[wire_name] = spec

            if not is_pdc:
                fi_default = _local_default_from_finfos(name, finfos)
                has_dc_default = (
                    fi_default.has_default
                    or (
                        not isinstance(f.default, FieldInfo)
                        and f.default is not dataclasses.MISSING
                    )
                    or f.default_factory is not dataclasses.MISSING
                )
                ctor_p = ctor_by_name.get(name) or ctor_by_name.get(wire_name)
                if has_dc_default or (ctor_p is not None and ctor_p.has_default):
                    optional_wire_py_names.add(name)

        if not is_pdc:
            _validate_ctor_binding(
                f"dataclass {dc_cls.__name__}",
                ctor_params,
                wire_fields,
                wire_by_py,
                wire_by_wire,
                {ef.py_name for ef in explicit_excluded_defaults},
            )

        binding = StructBinding(
            cls=dc_cls,
            is_pydantic_dc=is_pdc,
            wire_fields=tuple(wire_fields),
            wire_by_py=wire_by_py,
            wire_by_wire=wire_by_wire,
            allowed_wire_keys=frozenset(wire_by_wire.keys()),
            local_field_names=frozenset(local_field_names),
            optional_wire_py_names=frozenset(optional_wire_py_names),
            explicit_excluded_defaults=tuple(explicit_excluded_defaults),
            ctor_params=ctor_params,
        )
        with _binding_lock:
            _binding_cache[dc_cls] = binding
        return binding

    @classmethod
    def wire_members(
        cls,
        value: Any,
        target_cls: type[Any],
        type_args: tuple[Any, ...],
        path: str,
        *,
        resolve_hints: ResolveHintsFn,
        substitute_type_params: SubstituteParamsFn,
        read_field: Callable[[Any, str], Any],
        exact: bool,
        type_args_key: Callable[[tuple[Any, ...]], Any] | None = None,
    ) -> list[WireMember]:
        """The declared wire-visible fields of ``target_cls`` in a dataclass instance."""
        binding = cls.bind(target_cls)
        if not (cls.is_dataclass_instance(value) and isinstance(value, target_cls)):
            raise BadArgumentError(
                f"{path}: expected {target_cls.__name__}, got {type(value).__name__}"
            )
        if exact and type(value) is not target_cls:
            raise BadArgumentError(
                f"{path}: {type(value).__name__} is not an exact match for {target_cls.__name__}"
            )
        if not type_args:
            cache_key: Any = target_cls
        elif type_args_key is not None:
            ak = type_args_key(type_args)
            cache_key = None if ak is None else (target_cls, ak)
        else:
            try:
                hash(type_args)
            except TypeError:
                cache_key = None
            else:
                cache_key = (target_cls, type_args)
        field_specs = _DC_FIELD_HINTS_CACHE.get(cache_key) if cache_key is not None else None
        if field_specs is None:
            resolved = resolve_hints(target_cls)
            mapping: dict[Any, Any] = {}
            if type_args:
                params = getattr(target_cls, "__type_params__", ()) or getattr(
                    target_cls, "__parameters__", ()
                )
                mapping = dict(zip(params, type_args, strict=False))
            built: list[tuple[str, str, Any]] = []
            for wf in binding.wire_fields:
                fhint = resolved.get(wf.py_name, Any)
                if mapping:
                    fhint = substitute_type_params(fhint, mapping)
                built.append((wf.wire_name, wf.py_name, fhint))
            field_specs = tuple(built)
            if cache_key is not None:
                _DC_FIELD_HINTS_CACHE[cache_key] = field_specs

        return [
            (wire_name, read_field(value, py_name), f"{path}.{wire_name}", fhint)
            for wire_name, py_name, fhint in field_specs
        ]

    @classmethod
    def build_constructor(
        cls, dc_cls: type[Any], *, post_init: bool
    ) -> Callable[[Any], Any]:
        """Construct a stdlib or Pydantic dataclass from ``dataclass-args`` output."""
        binding = cls.bind(dc_cls)
        if binding.is_pydantic_dc:
            non_init_fields = tuple(f for f in dataclasses.fields(dc_cls) if not f.init)

            def _construct_pydantic_dc(validated: Any) -> Any:
                fields_dict, init_only = validated
                obj = dc_cls.__new__(dc_cls)
                for f in non_init_fields:
                    if f.name in fields_dict:
                        continue
                    if isinstance(f.default, FieldInfo):
                        val = f.default.get_default(call_default_factory=True)
                        if val is not PydanticUndefined:
                            object.__setattr__(obj, f.name, val)
                    elif f.default is not dataclasses.MISSING:
                        object.__setattr__(obj, f.name, copy.deepcopy(f.default))
                    elif f.default_factory is not dataclasses.MISSING:
                        object.__setattr__(obj, f.name, f.default_factory())
                for k, v in fields_dict.items():
                    object.__setattr__(obj, k, v)
                if post_init and hasattr(obj, "__post_init__"):
                    if init_only is not None:
                        obj.__post_init__(*init_only)
                    else:
                        obj.__post_init__()
                return obj

            return _construct_pydantic_dc

        ctor_params = binding.ctor_params
        wire_to_py = {wf.wire_name: wf.py_name for wf in binding.wire_fields}

        def _construct_stdlib_dc(validated: Any) -> Any:
            fields_dict, _init_only = validated
            py_values: dict[str, Any] = {
                wf.py_name: fields_dict[wf.py_name]
                for wf in binding.wire_fields
                if wf.py_name in fields_dict and fields_dict[wf.py_name] is not OMITTED
            }
            for ef in binding.explicit_excluded_defaults:
                py_values[ef.py_name] = _eval_local_default(ef, py_values)
            pos_args, kw_args = _bind_ctor_arguments(
                ctor_params, py_values, wire_to_py=wire_to_py
            )
            return dc_cls(*pos_args, **kw_args)

        return _construct_stdlib_dc


class _OneShotWireModelValidator:
    """Per-instance validator shadow used when invoking a custom ``BaseModel.__init__``."""

    __slots__ = (
        "allows_local_extra",
        "binding",
        "fields_validator",
        "model_cls",
        "post_init",
        "private_attrs",
        "ran",
    )

    def __init__(
        self,
        fields_validator: SchemaValidator,
        model_cls: type[BaseModel],
        post_init: str | None,
        binding: StructBinding,
    ) -> None:
        self.fields_validator = fields_validator
        self.model_cls = model_cls
        self.post_init = post_init
        self.binding = binding
        self.private_attrs = getattr(model_cls, "__private_attributes__", None)
        self.allows_local_extra = model_cls.model_config.get("extra") == "allow"
        self.ran = False

    def _normalize_super_data(self, data: Any) -> Any:
        if type(data) is not dict:
            return data
        out: dict[str, Any] = {}
        for k, v in data.items():
            if k in self.binding.wire_by_wire:
                out[k] = v
            elif k in self.binding.wire_by_py:
                wf = self.binding.wire_by_py[k]
                if wf.wire_name not in data:
                    out[wf.wire_name] = v
                else:
                    out[k] = v
            elif k in self.binding.local_field_names:
                out[f"{LOCAL_FIELD_ALIAS_PREFIX}{k}"] = v
            else:
                out[k] = v
        return out

    def validate_python(
        self, data: Any, *, self_instance: Any = None, **_kwargs: Any
    ) -> Any:
        normalized = self._normalize_super_data(data)
        fields_dict, extra_dict, fields_set = self.fields_validator.validate_python(
            normalized
        )
        target = (
            self_instance
            if self_instance is not None
            else self.model_cls.__new__(self.model_cls)
        )
        object.__setattr__(target, "__dict__", fields_dict)
        object.__setattr__(target, "__pydantic_fields_set__", fields_set)
        eff_extra = {} if self.allows_local_extra and extra_dict is None else extra_dict
        object.__setattr__(target, "__pydantic_extra__", eff_extra)
        if self.private_attrs:
            priv: dict[str, Any] = {}
            for k, attr in self.private_attrs.items():
                val = attr.get_default()
                if val is not PydanticUndefined:
                    priv[k] = val
            object.__setattr__(target, "__pydantic_private__", priv)
        else:
            object.__setattr__(target, "__pydantic_private__", None)
        if self.post_init:
            getattr(target, self.post_init)(None)
        self.ran = True
        return target


class PydanticModelAdapter:
    """Adapter for ``pydantic.BaseModel`` and ``pydantic.RootModel``."""

    @classmethod
    def bind(cls, model_cls: type[BaseModel]) -> StructBinding:
        """Build and cache the canonical :class:`StructBinding` for ``model_cls``."""
        with _binding_lock:
            cached = _binding_cache.get(model_cls)
        if cached is not None:
            return cached

        resolved_hints = _resolve_struct_hints(model_cls)
        has_custom_init = model_cls.__init__ is not BaseModel.__init__
        ctor_params: tuple[CtorParamSpec, ...] = ()
        ctor_by_name: dict[str, CtorParamSpec] = {}
        if has_custom_init:
            ctor_params = _inspect_ctor_params(model_cls)
            ctor_by_name = {p.name: p for p in ctor_params}

        wire_fields: list[WireFieldSpec] = []
        wire_by_py: dict[str, WireFieldSpec] = {}
        wire_by_wire: dict[str, WireFieldSpec] = {}
        local_field_names: set[str] = set()

        for py_name, finfo in model_cls.model_fields.items():
            finfos = [finfo, *_extract_annotated_field_infos(resolved_hints.get(py_name))]
            if any(fi.exclude is True for fi in finfos):
                fi_default = _local_default_from_finfos(py_name, finfos)
                has_ctor_default = (
                    py_name in ctor_by_name and ctor_by_name[py_name].has_default
                )
                if not (fi_default.has_default or has_ctor_default):
                    raise ContractBindingError(
                        f"{model_cls.__name__}.{py_name}: Field(exclude=True) without "
                        "a default cannot be reconstructed from the Wire 2 contract"
                    )
                local_field_names.add(py_name)
                continue

            wire_name = _resolve_wire_name_from_finfos(py_name, finfos)
            validate_wire_field_name(model_cls.__name__, py_name, wire_name)
            if wire_name in wire_by_wire:
                other = wire_by_wire[wire_name]
                raise ContractBindingError(
                    f"{model_cls.__name__}: duplicate Wire 2 field name "
                    f"{wire_name!r} (fields {other.py_name!r} and {py_name!r})"
                )
            spec = WireFieldSpec(py_name=py_name, wire_name=wire_name)
            wire_fields.append(spec)
            wire_by_py[py_name] = spec
            wire_by_wire[wire_name] = spec

        if has_custom_init:
            _validate_ctor_binding(
                model_cls.__name__,
                ctor_params,
                wire_fields,
                wire_by_py,
                wire_by_wire,
                set(),
            )

        binding = StructBinding(
            cls=model_cls,
            is_pydantic_dc=False,
            wire_fields=tuple(wire_fields),
            wire_by_py=wire_by_py,
            wire_by_wire=wire_by_wire,
            allowed_wire_keys=frozenset(wire_by_wire.keys()),
            local_field_names=frozenset(local_field_names),
            optional_wire_py_names=frozenset(),
            explicit_excluded_defaults=(),
            ctor_params=ctor_params,
        )
        with _binding_lock:
            _binding_cache[model_cls] = binding
        return binding

    @staticmethod
    def is_compatible_model(
        value: Any, model_cls: type[BaseModel], read_field: Callable[[Any, str], Any]
    ) -> bool:
        """Return True if ``value`` can be serialized against ``model_cls`` (including generics)."""
        if isinstance(value, model_cls):
            return True
        meta = getattr(model_cls, "__pydantic_generic_metadata__", None)
        generic_origin = meta.get("origin") if isinstance(meta, dict) else None
        if not isinstance(generic_origin, type) or not isinstance(value, generic_origin):
            return False
        # hasattr would run the getter once here and again for the value.
        try:
            for fname in model_cls.model_fields:
                read_field(value, fname)
        except AttributeError:
            return False
        return True

    @staticmethod
    def model_field_hint(
        model_cls: type[BaseModel],
        field_name: str,
        finfo: Any,
        resolved: dict[str, Any],
    ) -> Any:
        """Return the specialized field type hint for a Pydantic ``BaseModel`` field."""
        if getattr(model_cls, "__pydantic_complete__", True):
            ann = finfo.annotation
            if ann is not None and not isinstance(ann, (str, typing.ForwardRef)):
                return ann
        fallback = resolved.get(field_name, finfo.annotation)
        if fallback is None and finfo.annotation is None:
            return type(None)
        return fallback

    @classmethod
    def model_is_exact_match(
        cls, value: BaseModel, model_cls: type[BaseModel], read_field: Callable[[Any, str], Any]
    ) -> bool:
        """Return True if ``value`` matches ``model_cls`` without dropping declared fields."""
        if not cls.is_compatible_model(value, model_cls, read_field):
            return False
        return set(type(value).model_fields.keys()).issubset(model_cls.model_fields.keys())

    @classmethod
    def root_member(
        cls,
        value: Any,
        target_cls: type[RootModel[Any]],
        path: str,
        *,
        resolve_hints: ResolveHintsFn,
        read_field: Callable[[Any, str], Any],
        exact: bool,
    ) -> tuple[Any, str, Any]:
        """What a ``RootModel`` holds: its value, path and declared type."""
        if not isinstance(value, RootModel) or not cls.is_compatible_model(value, target_cls, read_field):
            raise BadArgumentError(
                f"{path}: expected {target_cls.__name__}, got {type(value).__name__}"
            )
        if exact and not cls.model_is_exact_match(value, target_cls, read_field):
            raise BadArgumentError(
                f"{path}: {type(value).__name__} is not an exact match for {target_cls.__name__}"
            )
        resolved = resolve_hints(target_cls)
        root_finfo = target_cls.model_fields["root"]
        root_hint = cls.model_field_hint(target_cls, "root", root_finfo, resolved)
        return read_field(value, "root"), f"{path}.root", root_hint

    @classmethod
    def wire_members(
        cls,
        value: Any,
        target_cls: type[BaseModel],
        path: str,
        *,
        resolve_hints: ResolveHintsFn,
        read_field: Callable[[Any, str], Any],
        exact: bool,
    ) -> list[WireMember]:
        """The declared wire-visible fields of ``target_cls`` in a ``BaseModel`` instance."""
        binding = cls.bind(target_cls)
        if not isinstance(value, BaseModel) or not cls.is_compatible_model(value, target_cls, read_field):
            raise BadArgumentError(
                f"{path}: expected {target_cls.__name__}, got {type(value).__name__}"
            )
        if exact and not cls.model_is_exact_match(value, target_cls, read_field):
            raise BadArgumentError(
                f"{path}: {type(value).__name__} is not an exact match for {target_cls.__name__}"
            )
        field_specs = _MODEL_FIELD_HINTS_CACHE.get(target_cls)
        if field_specs is None:
            resolved = resolve_hints(target_cls)
            field_specs = tuple(
                (
                    wf.wire_name,
                    wf.py_name,
                    cls.model_field_hint(
                        target_cls, wf.py_name, target_cls.model_fields[wf.py_name], resolved
                    ),
                )
                for wf in binding.wire_fields
            )
            if getattr(target_cls, "__pydantic_complete__", True):
                _MODEL_FIELD_HINTS_CACHE[target_cls] = field_specs
        return [
            (wire_name, read_field(value, py_name), f"{path}.{wire_name}", fhint)
            for wire_name, py_name, fhint in field_specs
        ]

    @classmethod
    def build_constructor(
        cls,
        model_cls: type[BaseModel],
        *,
        root_model: bool,
        post_init: str | None,
    ) -> Callable[[Any], Any]:
        """Construct a ``BaseModel`` or ``RootModel`` without invoking ``PrebuiltValidator``."""
        private_attrs = getattr(model_cls, "__private_attributes__", None)
        allows_local_extra = (
            isinstance(model_cls, type)
            and issubclass(model_cls, BaseModel)
            and model_cls.model_config.get("extra") == "allow"
        )

        def _init_private(obj: Any) -> None:
            if private_attrs:
                priv: dict[str, Any] = {}
                for k, attr in private_attrs.items():
                    val = attr.get_default()
                    if val is not PydanticUndefined:
                        priv[k] = val
                object.__setattr__(obj, "__pydantic_private__", priv)
            else:
                object.__setattr__(obj, "__pydantic_private__", None)

        if root_model:
            def _construct_root(value: Any) -> Any:
                obj = model_cls.__new__(model_cls)
                object.__setattr__(obj, "__dict__", {"root": value})
                object.__setattr__(obj, "__pydantic_fields_set__", {"root"})
                _init_private(obj)
                if post_init:
                    getattr(obj, post_init)(None)
                return obj

            return _construct_root

        def _construct_model(validated: Any) -> Any:
            fields_dict, extra_dict, fields_set = validated
            obj = model_cls.__new__(model_cls)
            object.__setattr__(obj, "__dict__", fields_dict)
            object.__setattr__(obj, "__pydantic_fields_set__", fields_set)
            eff_extra = {} if allows_local_extra and extra_dict is None else extra_dict
            object.__setattr__(obj, "__pydantic_extra__", eff_extra)
            _init_private(obj)
            if post_init:
                getattr(obj, post_init)(None)
            return obj

        return _construct_model

    @classmethod
    def build_custom_init_validator(
        cls,
        model_cls: type[BaseModel],
        py_inner: dict[str, Any],
        defs: dict[str, dict[str, Any]],
        *,
        binding: StructBinding,
        extra_defs: dict[str, dict[str, Any] | None] | None,
        compile_validator: CompileValidatorFn,
        lock: threading.Lock,
        post_init: str | None,
        from_wire_predecode: bool,
        self_ref: str | None = None,
    ) -> Callable[[Any], Any]:
        """Run a custom ``BaseModel.__init__`` and Wire 2 field validation once each.

        Compiles ``py_inner`` lazily on first invocation so recursive models with
        custom initializers never recurse infinitely during schema construction.
        """
        validator_box: list[CompiledValidator] = []
        wire_to_py = {wf.wire_name: wf.py_name for wf in binding.wire_fields}

        def _construct_custom(data: Any) -> Any:
            if _stack.in_deep_value():
                return _stack.step(_construct, data, _construct)
            return _construct(data)

        def _construct(data: Any) -> Any:
            if type(data) is not dict:
                raise ValueError(
                    f"expected object for {model_cls.__name__}, got {type(data).__name__}"
                )
            if not validator_box:
                with lock:
                    if not validator_box:
                        overrides = (
                            {
                                self_ref: core_schema.no_info_plain_validator_function(
                                    _construct_custom, ref=self_ref
                                )
                            }
                            if self_ref
                            else None
                        )
                        validator_box.append(
                            compile_validator(
                                py_inner,
                                defs,
                                extra_defs=extra_defs,
                                from_wire_predecode=from_wire_predecode,
                                self_overrides=overrides,
                            )
                        )
            py_values = {
                binding.wire_by_wire[wk].py_name: val
                for wk, val in data.items()
                if wk in binding.wire_by_wire
            }
            pos_args, kw_args = _bind_ctor_arguments(
                binding.ctor_params,
                py_values,
                wire_values=data,
                wire_fields=binding.wire_fields,
                wire_to_py=wire_to_py,
            )
            obj = model_cls.__new__(model_cls)
            one_shot = _OneShotWireModelValidator(
                validator_box[0].current, model_cls, post_init, binding
            )
            object.__setattr__(obj, "__pydantic_validator__", one_shot)
            try:
                model_cls.__init__(obj, *pos_args, **kw_args)
            finally:
                inst_dict = getattr(obj, "__dict__", None)
                if (
                    isinstance(inst_dict, dict)
                    and inst_dict.get("__pydantic_validator__") is one_shot
                ):
                    inst_dict.pop("__pydantic_validator__", None)
            if not one_shot.ran:
                one_shot.validate_python(data, self_instance=obj)
            return obj

        return _construct_custom
