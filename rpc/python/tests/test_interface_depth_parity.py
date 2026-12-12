"""The same struct behaves the same however deeply one of its fields nests.

A run of list, ``dict[str, ...]`` and ``| None`` levels longer than the
codec's threshold has its schema built level by level; a shorter one is
built by Pydantic as a whole. Each declaration below is built twice, with the
run one level below the threshold and one level above it (and a few near the
format's limit), and the two must behave identically through the public API:
the exported description (apart from the depth), what a client sends and
decodes, what a provider decodes and answers, how often each of the author's
validators runs, and which wrong values are refused as ``bad-argument``.
"""

from __future__ import annotations

import contextlib
import dataclasses
import importlib.util
import inspect
import json
import os
import sys
import types
import typing
import uuid
import warnings
from typing import Any, TypedDict
from unittest import mock

import pytest
from interface_support import Stub, only
from test_interface_depth import FIELD  # the deepest a struct field may nest in a description

from caravan_rpc import ContractBindingError, _codec, _registry, _resolve, _startup, client, provide, wagon
from caravan_rpc._description import ListOf, MapOf, Struct, write
from caravan_rpc._interface import export

THRESHOLD = _codec._CHAIN_DEPTH
NEAR_LIMIT = 200
STACK = 200


def _at_depth(frames: int, step: Any) -> Any:
    if frames == 0:
        return step()
    return _at_depth(frames - 1, step)


# --------------------------------------------------------------------------- #
# The declarations
# --------------------------------------------------------------------------- #

HEAD = '''
import contextlib
import dataclasses
from typing import Annotated, NotRequired, TypedDict

from pydantic import (
    AfterValidator,
    BeforeValidator,
    ConfigDict,
    Field,
    GetPydanticSchema,
    PlainValidator,
    WrapValidator,
    field_validator,
    model_validator,
    validator,
)
from pydantic_core import core_schema

from caravan_rpc import wagon

CALLS = {}


def count(name):
    CALLS[name] = CALLS.get(name, 0) + 1


def nonempty(group):
    count(f'group:{type(group).__name__}')
    if not group:
        raise ValueError('a group is empty')
    return group


def each_group(source, handler):
    schema = handler(source)
    schema['items_schema'] = core_schema.no_info_after_validator_function(nonempty, schema['items_schema'])
    return schema


def _nest(depth, inner=str):
    hint = inner
    for _ in range(depth):
        hint = list[hint]
    return hint


Nested = NESTED
'''

TAIL = '''

@wagon(description="w.interface.json")
class W:
    def echo(self, item: Item) -> Item: ...


# The same, with no description: for what a description cannot state.
@wagon
class B:
    def echo(self, item: Item) -> Item: ...
'''


@dataclasses.dataclass(frozen=True)
class Row:
    """One declaration: ``struct`` defines ``Item``; ``make``/``wire`` give an
    item holding the nested value ``v`` in Python and on the wire."""

    struct: str
    make: str = "Item(nested=v, label='April')"
    wire: str = "{'nested': v, 'label': 'April'}"
    nested: str = "_nest({run})"
    extra: int = 0  # levels of the run the declaration adds beyond {run}
    leaf_depth: int = 0  # levels of the value inside the run's innermost type
    # False for a declaration a description cannot state: its export is
    # refused alike on both sides, and it is called through the undescribed B.
    described: bool = True
    # More wire inputs for the provider, and wrong ones it must refuse.
    inputs: tuple[str, ...] = ()
    wrong: tuple[str, ...] = ("{'nested': deeper, 'label': 'April'}", "{'nested': numbered, 'label': 'April'}")
    # Wrong values for the client, each as an argument (in Python) and as a
    # result (on the wire).
    client_wrong: tuple[tuple[str, str], ...] = ()


DC = "@dataclasses.dataclass\nclass Item:\n"
TD = "class Item(TypedDict):\n"
SIBLING = "    nested: Nested\n    label: str\n"

ROWS: dict[str, Row] = {
    "dataclass": Row(DC + SIBLING),
    "TypedDict": Row(TD + SIBLING, make="{'nested': v, 'label': 'April'}"),
    # Declarations that once behaved differently past the threshold.
    "a field validator on a sibling": Row(
        DC
        + SIBLING
        + "    @field_validator('label')\n    @classmethod\n    def upper(cls, value):\n"
        "        count('label')\n        return value.upper()\n"
    ),
    "unhashable Annotated metadata on a sibling, dataclass": Row(
        DC + SIBLING + "    count: Annotated[int, {'unit': 'items'}]\n",
        make="Item(nested=v, label='April', count=3)",
        wire="{'nested': v, 'label': 'April', 'count': 3}",
        wrong=("{'nested': v, 'label': 'April', 'count': 'three'}", "{'nested': numbered, 'label': 'April', 'count': 3}"),
    ),
    "unhashable Annotated metadata on a sibling, TypedDict": Row(
        TD + SIBLING + "    count: Annotated[int, {'unit': 'items'}]\n",
        make="{'nested': v, 'label': 'April', 'count': 3}",
        wire="{'nested': v, 'label': 'April', 'count': 3}",
        wrong=("{'nested': v, 'label': 'April', 'count': 'three'}", "{'nested': numbered, 'label': 'April', 'count': 3}"),
    ),
    "Field(alias=...) on the deep field": Row(
        DC + "    nested: Annotated[Nested, Field(alias='prices')]\n    label: str\n",
        wire="{'prices': v, 'label': 'April'}",
        wrong=("{'prices': deeper, 'label': 'April'}", "{'nested': v, 'label': 'April'}"),
    ),
    # A check on each immediate item of the deep field (each a group of the
    # levels beneath), in both of Pydantic's forms for it.
    "a check on each immediate group through GetPydanticSchema": Row(
        DC + "    nested: Annotated[Nested, GetPydanticSchema(each_group)]\n    label: str\n",
        wrong=("{'nested': hollow, 'label': 'April'}", "{'nested': deeper, 'label': 'April'}"),
        client_wrong=(("Item(nested=hollow, label='April')", "{'nested': hollow, 'label': 'April'}"),),
    ),
    "a check on each immediate group through validator(each_item=True)": Row(
        DC
        + SIBLING
        + "    @validator('nested', each_item=True)\n    def nonempty_group(cls, value):\n"
        "        return nonempty(value)\n",
        wrong=("{'nested': hollow, 'label': 'April'}", "{'nested': deeper, 'label': 'April'}"),
        client_wrong=(("Item(nested=hollow, label='April')", "{'nested': hollow, 'label': 'April'}"),),
    ),
    # Validators of each mode, on the deep field and on a sibling.
    "field validators of each mode on the deep field": Row(
        DC
        + SIBLING
        + "".join(
            f"    @field_validator('nested', mode='{mode}')\n    @classmethod\n"
            f"    def {mode}_nested(cls, value{', handler' if mode == 'wrap' else ''}):\n"
            f"        count('{mode}')\n"
            f"        return {'handler(value)' if mode == 'wrap' else 'value'}\n"
            for mode in ("before", "after", "wrap")
        )
    ),
    "a plain field validator on the deep field": Row(
        DC
        + SIBLING
        + "    @field_validator('nested', mode='plain')\n    @classmethod\n"
        "    def plain(cls, value):\n        count('plain')\n        return value\n",
        wrong=("{'nested': v, 'label': 7}",),
    ),
    "field validators of each mode on a sibling": Row(
        DC
        + SIBLING
        + "".join(
            f"    @field_validator('label', mode='{mode}')\n    @classmethod\n"
            f"    def {mode}_label(cls, value{', handler' if mode == 'wrap' else ''}):\n"
            f"        count('{mode}')\n"
            f"        return {'handler(value)' if mode == 'wrap' else 'value'}\n"
            for mode in ("before", "after", "wrap", "plain")
        ),
        wrong=("{'nested': deeper, 'label': 'April'}",),
    ),
    "a model validator and __post_init__": Row(
        DC
        + SIBLING
        + "    @model_validator(mode='after')\n    def whole(self):\n        count('model')\n        return self\n"
        "    def __post_init__(self):\n        count('post_init')\n"
    ),
    # Annotated metadata on the deep type itself, and inside the run.
    "Field constraint on the deep type": Row(
        DC + "    nested: Annotated[Nested, Field(min_length=1)]\n    label: str\n",
        wrong=("{'nested': [], 'label': 'April'}", "{'nested': deeper, 'label': 'April'}"),
    ),
    "AfterValidator on the deep type": Row(
        DC
        + "    nested: Annotated[Nested, AfterValidator(lambda value: (count('annotated'), value)[1])]\n"
        "    label: str\n"
    ),
    "BeforeValidator on the deep type, TypedDict": Row(
        TD
        + "    nested: Annotated[Nested, BeforeValidator(lambda value: (count('annotated'), value)[1])]\n"
        "    label: str\n",
        make="{'nested': v, 'label': 'April'}",
    ),
    "unhashable metadata on the deep type": Row(DC + "    nested: Annotated[Nested, {'why': 'unhashable'}]\n    label: str\n"),
    "a validator on the plain type of the deep field": Row(
        DC
        + "    nested: Annotated[Nested, PlainValidator(lambda value: (count('plain'), value)[1])]\n"
        "    label: str\n",
        wrong=("{'nested': v, 'label': 7}",),
    ),
    "a Field constraint inside the run": Row(
        DC + SIBLING,
        nested="_nest({run}, Annotated[list[str], Field(min_length=1)])",
        leaf_depth=1,
        wrong=("{'nested': emptied, 'label': 'April'}", "{'nested': numbered, 'label': 'April'}"),
    ),
    "a Field constraint in the middle of the nesting": Row(
        DC + SIBLING,
        nested="_nest({run}, Annotated[_nest(20), Field(min_length=1)])",
        leaf_depth=20,
        wrong=("{'nested': emptied, 'label': 'April'}", "{'nested': numbered, 'label': 'April'}"),
    ),
    # Defaults, factories and dataclass options.
    "a None default on the deep field and a factory on a sibling": Row(
        DC
        + "    label: str\n    nested: Nested | None = None\n"
        "    tags: list[str] | None = dataclasses.field(default_factory=lambda: None)\n",
        extra=1,
        inputs=("{'label': 'April'}", "{'label': 'April', 'nested': None, 'tags': ['t']}"),
        described=False,
    ),
    "kw_only, slots and frozen": Row("@dataclasses.dataclass(kw_only=True, slots=True, frozen=True)\nclass Item:\n" + SIBLING),
    "a field with init=False": Row(DC + SIBLING + "    computed: int = dataclasses.field(init=False, default=0)\n"),
    "inheritance from another dataclass": Row(
        "@dataclasses.dataclass\nclass Base:\n    nested: Nested\n\n\n@dataclasses.dataclass\nclass Item(Base):\n    label: str\n"
    ),
    "Pydantic config on a dataclass": Row(
        DC + SIBLING + "    __pydantic_config__ = ConfigDict(str_strip_whitespace=True)\n",
        inputs=("{'nested': v, 'label': '  April  '}",),
    ),
    # TypedDict options.
    "NotRequired deep field": Row(
        TD + "    nested: NotRequired[Nested | None]\n    label: str\n",
        make="{'nested': v, 'label': 'April'}",
        extra=1,
        inputs=("{'label': 'April'}",),
    ),
    "total=False": Row(
        "class Item(TypedDict, total=False):\n    nested: Nested | None\n    label: str | None\n",
        make="{'nested': v, 'label': 'April'}",
        extra=1,
        inputs=("{'label': 'April'}", "{}"),
    ),
    "TypedDict inheritance": Row(
        "class Base(TypedDict):\n    nested: Nested\n\n\nclass Item(Base):\n    label: str\n",
        make="{'nested': v, 'label': 'April'}",
    ),
    "Pydantic config on a TypedDict": Row(
        TD + SIBLING + "    __pydantic_config__ = ConfigDict(str_strip_whitespace=True)\n",
        make="{'nested': v, 'label': 'April'}",
        inputs=("{'nested': v, 'label': '  April  '}",),
    ),
}
NEAR = ("dataclass", "TypedDict", "a field validator on a sibling", "Field(alias=...) on the deep field", "a Field constraint inside the run", "a Field constraint in the middle of the nesting")


# --------------------------------------------------------------------------- #
# Observing one build through the public API
# --------------------------------------------------------------------------- #


@pytest.fixture(autouse=True)
def _clean(monkeypatch):
    _registry.clear()
    for key in list(os.environ):
        if key.startswith("CARAVAN_RPC_") or key == "PORT":
            monkeypatch.delenv(key, raising=False)
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    yield
    _registry.clear()


def _value(depth: int, leaf: Any = "x") -> Any:
    value = leaf
    for _ in range(depth):
        value = [value]
    return value


class _Nested:
    """Stands for the nested value in what is compared."""

    def __repr__(self) -> str:
        return "<nested>"

    def __eq__(self, other: object) -> bool:
        return isinstance(other, _Nested)

    __hash__ = None  # type: ignore[assignment]


def _normal(value: Any, nested: Any) -> Any:
    """``value`` with the nested value replaced and structs spelled out."""
    if isinstance(value, list) and value == nested:
        return _Nested()
    if dataclasses.is_dataclass(value) and not isinstance(value, type):
        return (type(value).__name__, {f.name: _normal(getattr(value, f.name), nested) for f in dataclasses.fields(value)})
    if isinstance(value, dict):
        return {k: _normal(v, nested) for k, v in value.items()}
    if isinstance(value, list):
        return [_normal(v, nested) for v in value]
    if isinstance(value, tuple):
        return tuple(_normal(v, nested) for v in value)
    return value


def _outcome(step: Any) -> Any:
    try:
        return ("ok", _at_depth(STACK, step))
    except Exception as exc:  # noqa: BLE001 — the kind of failure is what is compared
        return ("error", type(exc).__name__, getattr(exc, "code", None))


def _shallower(schema: Any, levels: int) -> Any:
    """``schema`` with its first ``levels`` list levels taken away (for comparing descriptions)."""
    for _ in range(levels):
        assert isinstance(schema, (ListOf, MapOf)) or schema.nullable, schema
        if isinstance(schema, ListOf):
            schema = schema.items if not schema.nullable else dataclasses.replace(schema.items, nullable=True)
    return schema


class Impl:
    def __init__(self) -> None:
        self.received: list[Any] = []

    def echo(self, item: Any) -> Any:
        self.received.append(item)
        return item


def _load(tmp_path: Any, row: Row, run: int) -> Any:
    name = f"parity_{uuid.uuid4().hex}"
    source = HEAD.replace("NESTED", row.nested.format(run=run)) + "\n\n" + row.struct + TAIL
    path = tmp_path / f"{name}.py"
    path.write_text(source)
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


def _call(plan: Any, args: dict, name: str = "W") -> tuple[int, dict]:
    headers = {"X-Caravan-Rpc-Version": "2", "Content-Type": "application/json", "X-Caravan-Rpc-Interface": name if name == "B" else f"{name}@1.0.0"}
    body = json.dumps({"args": args}).encode()
    response = _at_depth(
        STACK, lambda: plan.wire_server.handle_request("POST", f"/_caravan/rpc/{name}/echo", headers, lambda limit: (body, False))
    )
    return response.status, json.loads(response.body)


def _observe(tmp_path: Any, row: Row, run: int) -> dict[str, Any]:
    """Everything the public API shows of ``row`` built with a run of ``run`` levels."""
    tmp_path = tmp_path / f"run-{run}"
    tmp_path.mkdir()
    module = _load(tmp_path, row, run)
    try:
        depth = run + row.leaf_depth
        v = _value(depth)
        names = {
            "v": v,
            "deeper": _value(depth + 1),
            "numbered": _value(depth, leaf=1),
            "emptied": _value(run, leaf=[]),
            "hollow": [[]],
        }
        namespace = {**vars(module), **names}

        def build(text: str) -> Any:
            return eval(text, namespace)  # noqa: S307 — the rows above, nothing else

        seen: dict[str, Any] = {"long run": _codec._reaches_long_run(module.Item)}
        exported = _outcome(lambda: export(module.W, "1.0.0"))
        if exported[0] == "ok":
            description = exported[1]
            (tmp_path / "w.interface.json").write_bytes(write(description))
            item = description.types["Item"]
            fields = []
            for field in item.fields:
                schema = field.schema
                if field.name in ("nested", "prices"):
                    schema = _shallower(schema, run - (THRESHOLD - row.extra))
                fields.append(dataclasses.replace(field, schema=schema))
            types = dict(description.types)
            types["Item"] = Struct(tuple(fields))
            seen["export"] = write(dataclasses.replace(description, types=types))
        else:
            seen["export"] = exported

        wagon_cls = module.W if row.described else module.B
        only(module.W, module.B)
        stub = Stub()
        try:
            module.CALLS.clear()
            stub.answer = {"ok": True, "result": build(row.wire)}
            caller = _outcome(lambda: client(wagon_cls, url=stub.url))
            if caller[0] == "ok":
                decoded = _outcome(lambda: caller[1].echo(build(row.make)))
                sent = stub.requests[-1]["body"] if stub.requests else None
                seen["client"] = (_normal(decoded, v), _normal(sent, v), dict(module.CALLS))
                for index, (argument, result) in enumerate(row.client_wrong):
                    sent_before = len(stub.requests)
                    as_argument = _outcome(lambda argument=argument: caller[1].echo(build(argument)))
                    stub.answer = {"ok": True, "result": build(result)}
                    as_result = _outcome(lambda: caller[1].echo(build(row.make)))
                    stub.answer = {"ok": True, "result": build(row.wire)}
                    seen[f"client wrong {index}"] = (
                        _normal(as_argument, v),
                        _normal(as_result, v),
                        len(stub.requests) - sent_before,
                    )
            else:
                seen["client"] = caller
        finally:
            stub.close()

        impl = Impl()
        provide(wagon_cls, impl)
        prepared = _outcome(
            lambda: _startup.prepare(
                runtime="process", serve_args=_resolve.ServeArgs(interfaces=(wagon_cls.__name__,), port=9),
                classes=[wagon_cls],
            )
        )
        if prepared[0] != "ok":
            seen["provider"] = prepared
            return seen
        plan = prepared[1]
        plan.wire_server.set_ready(True)
        for index, text in enumerate((row.wire, *row.inputs)):
            module.CALLS.clear()
            impl.received.clear()
            status, answer = _call(plan, {"item": build(text)}, wagon_cls.__name__)
            seen[f"provider {index}"] = (status, _normal(answer, v), _normal(impl.received, v), dict(module.CALLS))
        for index, text in enumerate(row.wrong):
            impl.received.clear()
            status, answer = _call(plan, {"item": build(text)}, wagon_cls.__name__)
            seen[f"wrong {index}"] = (status, answer.get("error", {}).get("code"), len(impl.received))
        return seen
    finally:
        sys.modules.pop(module.__name__, None)


# --------------------------------------------------------------------------- #
# Parity
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("name", list(ROWS))
def test_a_struct_behaves_the_same_on_both_sides_of_the_threshold(tmp_path, name: str) -> None:
    row = ROWS[name]
    below = _observe(tmp_path, row, THRESHOLD - row.extra)
    above = _observe(tmp_path, row, THRESHOLD + 1 - row.extra)
    assert below.pop("long run") is False and above.pop("long run") is True
    assert above == below
    # The shallow side, which Pydantic builds whole, exports, binds, carries the
    # value both ways and refuses the wrong values: the comparison is not of
    # two failures.
    assert isinstance(below["export"], tuple) is not row.described, below["export"]
    assert below["client"][0][0] == "ok" and below["provider 0"][0] == 200, below
    assert all(below[key] == (400, "bad-argument", 0) for key in below if key.startswith("wrong")), below
    assert all(below[key][1][0] == "error" for key in below if key.startswith("client wrong")), below


GROUPS = (
    "a check on each immediate group through GetPydanticSchema",
    "a check on each immediate group through validator(each_item=True)",
)


@pytest.mark.parametrize("name", GROUPS)
def test_a_check_on_each_immediate_group_holds_at_every_depth(tmp_path, name: str) -> None:
    row = ROWS[name]
    seen = {run: _observe(tmp_path, row, run) for run in (THRESHOLD, THRESHOLD + 1, FIELD)}
    for run, observed in seen.items():
        observed.pop("long run")
        # With a valid value, the check sees each immediate group as a list.
        decoded, _sent, calls = observed["client"]
        assert decoded[0] == "ok" and list(calls) == ["group:list"], (run, observed["client"])
        assert observed["provider 0"][0] == 200 and observed["provider 0"][3] == {"group:list": 1}, (run, observed)
        # An empty immediate group is refused before the provider's method runs,
        # and refused by the client in a result.
        assert observed["wrong 0"] == (400, "bad-argument", 0), (run, observed["wrong 0"])
        _as_argument, as_result, _requests = observed["client wrong 0"]
        assert as_result[0] == "error", (run, observed["client wrong 0"])
    assert seen[THRESHOLD + 1] == seen[THRESHOLD] and seen[FIELD] == seen[THRESHOLD]


@pytest.mark.parametrize("name", NEAR)
def test_a_struct_behaves_the_same_near_the_formats_limit(tmp_path, name: str) -> None:
    row = ROWS[name]
    below = _observe(tmp_path, row, THRESHOLD - row.extra)
    near = _observe(tmp_path, row, NEAR_LIMIT)
    below.pop("long run")
    assert near.pop("long run") is True
    assert near == below


class Opaque:
    """A type Pydantic cannot build a schema for."""


def _unbuildable(run: int, kind: str) -> Any:
    hint: Any = Opaque
    for _ in range(run):
        hint = list[hint]
    if kind == "TypedDict":
        return TypedDict("Item", {"nested": hint, "label": str})  # type: ignore[operator]
    return dataclasses.make_dataclass("Item", [("nested", hint), ("label", str)])


def _refusal(step: Any) -> tuple[str, str]:
    try:
        _at_depth(STACK, step)
    except Exception as exc:  # noqa: BLE001 — the refusal is what is compared
        return type(exc).__name__, str(exc)
    raise AssertionError("not refused")


@pytest.mark.parametrize("kind", ["dataclass", "TypedDict"])
def test_a_type_pydantic_cannot_build_is_refused_alike_on_both_sides(kind: str) -> None:
    below = _unbuildable(THRESHOLD, kind)
    above = _unbuildable(THRESHOLD + 1, kind)
    assert not _codec._reaches_long_run(below) and _codec._reaches_long_run(above)
    refused = _refusal(lambda: _codec._get_wire_validator(below))
    assert "Opaque" in refused[1], refused
    assert _refusal(lambda: _codec._get_wire_validator(above)) == refused
    # And through the public API: what a client refuses.
    public = _refusal(lambda: client(_wagon_of(below), url="http://127.0.0.1:9"))
    assert _refusal(lambda: client(_wagon_of(above), url="http://127.0.0.1:9")) == public


def _wagon_of(item: Any) -> type:
    def echo(self: Any, item: Any) -> None: ...

    echo.__annotations__ = {"item": item, "return": None}
    cls = type("U", (), {"echo": echo, "__module__": __name__})
    only()
    with _registry._lock:
        for known in list(_registry._wagons):
            if known.__name__ == "U":
                del _registry._wagons[known]
    return wagon(cls)


# --------------------------------------------------------------------------- #
# Without the level-by-level route
# --------------------------------------------------------------------------- #

WITHOUT = ("dataclass", "TypedDict", "a field validator on a sibling", "Field(alias=...) on the deep field")


def _unavailable(error: type[Exception]) -> Any:
    def factory() -> Any:
        raise error("the level-by-level route is unavailable")

    return factory


@pytest.mark.parametrize("error", [AttributeError, ImportError])
@pytest.mark.parametrize("name", WITHOUT)
def test_without_the_route_a_type_of_40_levels_behaves_as_with_it(tmp_path, monkeypatch, name: str, error: type) -> None:
    row = ROWS[name]
    (tmp_path / "with").mkdir()
    (tmp_path / "without").mkdir()
    with_route = _observe(tmp_path / "with", row, 40)
    monkeypatch.setattr(_codec, "_deep_generator_class", _unavailable(error))
    without = _observe(tmp_path / "without", row, 40)
    assert with_route.pop("long run") is True and without.pop("long run") is True
    assert without == with_route
    assert without["client"][0][0] == "ok" and without["provider 0"][0] == 200, without


@pytest.mark.parametrize("error", [AttributeError, ImportError])
def test_without_the_route_a_type_of_200_levels_is_refused_in_one_line(tmp_path, monkeypatch, error: type) -> None:
    monkeypatch.setattr(_codec, "_deep_generator_class", _unavailable(error))
    module = _load(tmp_path, ROWS["a field validator on a sibling"], NEAR_LIMIT)
    try:
        only(module.W, module.B)
        with pytest.raises(ContractBindingError) as raised:
            _at_depth(STACK, lambda: client(module.B, url="http://127.0.0.1:9"))
        message = str(raised.value)
        assert "\n" not in message and "nests too deeply" in message, message
        assert raised.value.__cause__ is None and raised.value.__suppress_context__
    finally:
        sys.modules.pop(module.__name__, None)


def test_the_rows_cover_both_struct_kinds() -> None:
    sources = [row.struct for row in ROWS.values()]
    assert any("TypedDict" in s for s in sources) and any("dataclasses.dataclass" in s for s in sources)


# --------------------------------------------------------------------------- #
# The schema itself: equal to Pydantic's own
# --------------------------------------------------------------------------- #
#
# At a depth Pydantic can build on its own, the schema the codec builds for a
# long run must be the schema ``TypeAdapter`` builds, node for node. A feature
# the level-by-level route mishandled would show here as a difference, with no
# input needed to exercise it.

ORACLE_DEPTHS = (THRESHOLD + 1, 40, 100)

DECLARATIONS = '''
import contextlib
import dataclasses
import enum
from typing import Annotated, Generic, Literal, NewType, Optional, TypeAlias, TypeVar, Union

import typing_extensions
from pydantic import (
    BaseModel,
    ConfigDict,
    Field,
    GetPydanticSchema,
    Json,
    SkipValidation,
    Strict,
    conlist,
    validator,
)
from pydantic.dataclasses import dataclass as pydantic_dataclass
from pydantic_core import core_schema


N = __N__
HALF = N // 2


def L(depth, inner=str):
    hint = inner
    for _ in range(depth):
        hint = list[hint]
    return hint


def D(depth, inner=str):
    hint = inner
    for _ in range(depth):
        hint = dict[str, hint]
    return hint


def nonempty(group):
    if not group:
        raise ValueError('a group is empty')
    return group


def each_group(source, handler):
    schema = handler(source)
    schema['items_schema'] = core_schema.no_info_after_validator_function(nonempty, schema['items_schema'])
    return schema


class Checked:
    """Metadata with a core-schema hook."""

    def __get_pydantic_core_schema__(self, source, handler):
        return core_schema.no_info_after_validator_function(nonempty, handler(source))


class Titled:
    """Metadata with a JSON-schema hook."""

    def __get_pydantic_json_schema__(self, schema, handler):
        return {**handler(schema), 'title': 'Titled'}


CHECKED, TITLED = Checked(), Titled()


class Color(enum.Enum):
    RED = 'red'
    BLUE = 'blue'


class Level(enum.IntEnum):
    LOW = 1
    HIGH = 2


@dataclasses.dataclass
class Cat:
    kind: Literal['cat']


@dataclasses.dataclass
class Dog:
    kind: Literal['dog']


@dataclasses.dataclass
class EachOuter:
    groups: L(N)

    @validator('groups', each_item=True)
    def nonempty_group(cls, value):
        return nonempty(value)


@dataclasses.dataclass
class EachMiddle:
    groups: L(N - HALF)

    @validator('groups', each_item=True)
    def nonempty_group(cls, value):
        return nonempty(value)


@dataclasses.dataclass
class EachInner:
    groups: list[list[str]]

    @validator('groups', each_item=True)
    def nonempty_group(cls, value):
        return nonempty(value)


@dataclasses.dataclass
class Inner:
    nested: L(N)


@dataclasses.dataclass
class Outer:
    inner: Inner
    many: L(N, Inner)


@dataclasses.dataclass
class Tree:
    label: str
    children: L(N, 'Tree')


class TreeDict(typing_extensions.TypedDict):
    label: str
    children: L(N, 'TreeDict')


class InnerDict(typing_extensions.TypedDict):
    nested: L(N)


class OuterDict(typing_extensions.TypedDict):
    inner: InnerDict
    many: L(N, InnerDict)


class Qualified(typing_extensions.TypedDict):
    fixed: typing_extensions.ReadOnly[L(N)]
    needed: typing_extensions.Required[L(N)]
    maybe: typing_extensions.NotRequired[L(N)]


T = TypeVar('T')


@dataclasses.dataclass
class Box(Generic[T]):
    value: L(N, T)


@dataclasses.dataclass(slots=True, frozen=True, kw_only=True)
class Options:
    nested: L(N)
    label: str = 'x'


@dataclasses.dataclass
class Seeded:
    nested: L(N)
    seed: dataclasses.InitVar[int] = 0

    def __post_init__(self, seed):
        pass


@dataclasses.dataclass
class Forward:
    leaves: L(N, 'Leaf')


@dataclasses.dataclass
class Leaf:
    name: str


class Model(BaseModel):
    name: str


@pydantic_dataclass
class PydanticLeaf:
    name: str


Ids = NewType('Ids', L(N))
Name = NewType('Name', str)
type Alias = L(N)
type GenericAlias[U] = L(N, U)
Plain: TypeAlias = L(N)


def mixed(depth):
    hint = str
    for level in range(depth):
        hint = (list[hint], dict[str, hint], Optional[hint])[level % 3]
    return hint


HINTS = {
    'a list run': L(N),
    'a mixed run of lists, maps and nulls': mixed(N),
    'Optional[...] around the run': Optional[L(N)],
    'Union[..., None] around the run': Union[L(N), None],
    '... | None around the run': L(N) | None,
    'Union[None, ...] around the run': Union[None, L(N)],
    'Optional[str] at the innermost level': L(N, Optional[str]),
    'a map with an Annotated[str, ...] key around the run': dict[Annotated[str, Field(min_length=1)], L(N)],
    'a map with an Annotated[str, ...] key at the innermost level': L(N, dict[Annotated[str, Field(min_length=1)], int]),
    'validator(each_item=True) at the outermost level': EachOuter,
    'validator(each_item=True) at a middle level': L(HALF, EachMiddle),
    'validator(each_item=True) at the innermost level': L(N, EachInner),
    'GetPydanticSchema at the outermost level': Annotated[L(N), GetPydanticSchema(each_group)],
    'GetPydanticSchema at a middle level': L(HALF, Annotated[L(N - HALF), GetPydanticSchema(each_group)]),
    'GetPydanticSchema at the innermost level': L(N, Annotated[list[str], GetPydanticSchema(each_group)]),
    'metadata with __get_pydantic_core_schema__ around the run': Annotated[L(N), CHECKED],
    'metadata with __get_pydantic_core_schema__ at a middle level': L(HALF, Annotated[L(N - HALF), CHECKED]),
    'metadata with __get_pydantic_json_schema__ around the run': Annotated[L(N), TITLED],
    'metadata with __get_pydantic_json_schema__ at the innermost level': L(N, Annotated[str, TITLED]),
    'Field constraint around the run': Annotated[L(N), Field(min_length=1)],
    'Field constraint at a middle level': L(HALF, Annotated[L(N - HALF), Field(max_length=3)]),
    'Field constraint at the innermost level': L(N, Annotated[str, Field(min_length=1)]),
    'conlist around the run': conlist(L(N - 1), min_length=1),
    'conlist at the innermost level': L(N, conlist(str, min_length=1)),
    'Strict around the run': Annotated[L(N), Strict()],
    'Strict at the innermost level': L(N, Annotated[int, Strict()]),
    'SkipValidation around the run': SkipValidation[L(N)],
    'SkipValidation at the innermost level': L(N, SkipValidation[int]),
    'Json at the innermost level': L(N, Json[list[int]]),
    'Json around the run': Json[L(N)],
    'a discriminated union at the innermost level': L(N, Annotated[Cat | Dog, Field(discriminator='kind')]),
    'Literal at the innermost level': L(N, Literal['a', 'b']),
    'an enum at the innermost level': L(N, Color),
    'an IntEnum at the innermost level': L(N, Level),
    'bytes at the innermost level': L(N, bytes),
    'nested dataclasses': Outer,
    'a recursive dataclass': Tree,
    'nested TypedDicts': OuterDict,
    'a recursive TypedDict': TreeDict,
    'ReadOnly, Required and NotRequired fields': Qualified,
    'a generic dataclass': Box[int],
    'a generic dataclass, unparametrized': Box,
    'slots, frozen and kw_only': Options,
    'an InitVar field': Seeded,
    'a forward reference at the innermost level': Forward,
    'NewType around the run': Ids,
    'NewType at the innermost level': L(N, Name),
    'a type statement': Alias,
    'a generic type statement': GenericAlias[int],
    'typing.TypeAlias': Plain,
    'a BaseModel at the innermost level': L(N, Model),
    'a Pydantic dataclass at the innermost level': L(N, PydanticLeaf),
}


# Configuration, on a dataclass and on a TypedDict.
def enc(value):
    return value


class Opaque:
    """An arbitrary type."""


def configured(name, kind, config, **fields):
    if kind == 'dataclass':
        cls = dataclasses.make_dataclass(name, list(fields.items()), module=__name__)
    else:
        cls = typing_extensions.TypedDict(name, fields)
        cls.__module__ = __name__
    cls.__pydantic_config__ = config
    globals()[name] = cls
    return cls


CONFIGS = {
    'json_encoders for list': (ConfigDict(json_encoders={list: enc}), L(N)),
    'json_encoders for dict': (ConfigDict(json_encoders={dict: enc}), D(N)),
    'json_encoders for str': (ConfigDict(json_encoders={str: enc}), D(N)),
    'json_encoders for None': (ConfigDict(json_encoders={type(None): enc}), mixed(N)),
    'json_encoders for the innermost type': (ConfigDict(json_encoders={int: enc}), L(N, int)),
    'strict=True': (ConfigDict(strict=True), L(N, int)),
    'ser_json_bytes': (ConfigDict(ser_json_bytes='base64'), L(N, bytes)),
    'str_strip_whitespace': (ConfigDict(str_strip_whitespace=True), D(N)),
    'arbitrary_types_allowed, an arbitrary innermost type': (ConfigDict(arbitrary_types_allowed=True), L(N, Opaque)),
}
NONE = ConfigDict()
for kind in ('dataclass', 'TypedDict'):
    k = kind[0]
    for name, (config, field) in CONFIGS.items():
        HINTS[f'{name}, {kind}'] = configured(f'Config{len(HINTS)}', kind, config, v=field)
    for run, encoded, field in (('list', list, L(N)), ('map', str, D(N))):
        enc_struct = configured(f'Enc{run}{k}', kind, ConfigDict(json_encoders={encoded: enc}), v=field)
        plain = configured(f'Plain{run}{k}', kind, NONE, v=field)
        HINTS[f'a configured struct then an unconfigured one, {run} runs, {kind}'] = configured(
            f'EncFirst{run}{k}', kind, NONE, a=enc_struct, b=plain
        )
        HINTS[f'an unconfigured struct then a configured one, {run} runs, {kind}'] = configured(
            f'PlainFirst{run}{k}', kind, NONE, a=plain, b=enc_struct
        )
        HINTS[f'an unconfigured struct in a configured one, {run} runs, {kind}'] = configured(
            f'EncOuter{run}{k}', kind, ConfigDict(json_encoders={encoded: enc}), inner=plain
        )
        HINTS[f'a configured struct in an unconfigured one, {run} runs, {kind}'] = configured(
            f'PlainOuter{run}{k}', kind, NONE, inner=enc_struct
        )


@dataclasses.dataclass
class Crate:
    v: L(N)


class Configured(BaseModel):
    model_config = ConfigDict(json_encoders={list: enc})
    crate: Crate


HINTS['a BaseModel with json_encoders holding a dataclass with a deep field'] = Configured


class TwoParams:
    """Made a wagon by the test that uses it."""

    def first(self, a: Enclistd, b: Plainlistd) -> None: ...

    def second(self, a: Plainmapd, b: Encmapd) -> None: ...


# Classes declared in a function, with forward references between them.
def local_classes():
    @dataclasses.dataclass
    class LocalA:
        b: L(N, 'LocalB')

    @dataclasses.dataclass
    class LocalB:
        name: str

    return LocalA


HINTS['classes declared in a function, a forward reference between them'] = local_classes()


# Type variables substituted by nesting.
@dataclasses.dataclass
class Holder(Generic[T]):
    value: T


@dataclasses.dataclass
class Holder20(Generic[T]):
    value: L(20, T)


HINTS['a type variable substituted by a deep run'] = Holder[L(N)]
HINTS['a 20-deep field substituted by a 20-deep run'] = Holder20[L(20)]
'''

FUTURE_DECLARATIONS = '''
from __future__ import annotations

import contextlib
import dataclasses

import typing_extensions

N = __N__


def L(depth, inner=str):
    hint = inner
    for _ in range(depth):
        hint = list[hint]
    return hint


@dataclasses.dataclass
class FutureItem:
    nested: L(N)
    label: str


class FutureDict(typing_extensions.TypedDict):
    nested: L(N)
    label: str


HINTS = {
    'string annotations (from __future__ import annotations), dataclass': FutureItem,
    'string annotations (from __future__ import annotations), TypedDict': FutureDict,
}
'''


def _exec_source(source: str) -> Any:
    """A module made from ``source``, registered under a fresh name."""
    name = f"oracle_{uuid.uuid4().hex}"
    module = types.ModuleType(name)
    sys.modules[name] = module
    exec(compile(source, f"<{name}>", "exec"), module.__dict__)  # noqa: S102 — the declarations above
    return module


_ATOMS = (str, int, float, bool, bytes, type(None))


def _differences(deep: Any, plain: Any) -> list[str]:
    """Where two core schemas differ, compared node by node without recursion.

    Plain data is compared by value; anything else (functions, classes, enum
    members, metadata objects) by identity, except for two kinds of object
    Pydantic makes afresh on each build of the same type: a bound method is the
    same as another bound to the same object with the same function (each read
    of ``obj.__get_pydantic_json_schema__`` makes a new one), and a function is
    the same as another made by the same code, with the same globals and
    qualified name, around the same captured values and defaults (the wrapper
    of a ``validator(each_item=True)``, the serializer of ``SkipValidation``,
    an enum's JSON-schema function).
    """
    found: list[str] = []
    pending: list[tuple[Any, Any, str]] = [(deep, plain, "")]
    while pending and len(found) < 5:
        a, b, path = pending.pop()
        if isinstance(a, dict) and isinstance(b, dict):
            if list(a) != list(b):
                found.append(f"{path}: keys {list(a)} != {list(b)}")
                continue
            pending.extend((a[key], b[key], f"{path}/{key}") for key in a)
        elif isinstance(a, (list, tuple)) and type(a) is type(b):
            if len(a) != len(b):
                found.append(f"{path}: {len(a)} items != {len(b)}")
                continue
            pending.extend((x, y, f"{path}/{i}") for i, (x, y) in enumerate(zip(a, b, strict=True)))
        elif type(a) in _ATOMS and type(a) is type(b):
            if a != b:
                found.append(f"{path}: {a!r} != {b!r}")
        elif inspect.ismethod(a) and inspect.ismethod(b):
            if a.__func__ is not b.__func__ or a.__self__ is not b.__self__:
                found.append(f"{path}: {a!r} is not {b!r}")
        elif isinstance(a, types.FunctionType) and isinstance(b, types.FunctionType) and a is not b:
            if (
                a.__code__ is not b.__code__
                or a.__globals__ is not b.__globals__
                or a.__qualname__ != b.__qualname__
                or (a.__closure__ is None) != (b.__closure__ is None)
            ):
                found.append(f"{path}: {a!r} is not {b!r}")
                continue
            cells = zip(a.__closure__ or (), b.__closure__ or (), strict=True)
            pending.extend((x.cell_contents, y.cell_contents, f"{path}/<closure {i}>") for i, (x, y) in enumerate(cells))
            pending.append((a.__defaults__, b.__defaults__, f"{path}/<defaults>"))
            pending.append((a.__kwdefaults__, b.__kwdefaults__, f"{path}/<kwdefaults>"))
        elif a is not b:
            found.append(f"{path}: {a!r} is not {b!r}")
    return found


def _build(hint: Any, deep: bool) -> tuple[Any, list[tuple[str, str]], bool]:
    """``_raw_wire_schema(hint)`` with the level-by-level route allowed or not:
    the outcome, the warnings it raised, and whether ``TypeAdapter`` was used."""
    adapted: list[Any] = []
    real = _codec.TypeAdapter

    def adapter(tp: Any, **kwargs: Any) -> Any:
        adapted.append(tp)
        # One frame more than TypeAdapter expects: the namespace stays the codec's.
        return real(tp, _parent_depth=3, **kwargs)

    with contextlib.ExitStack() as stack:
        stack.enter_context(mock.patch.object(_codec, "TypeAdapter", adapter))
        if not deep:
            stack.enter_context(mock.patch.object(_codec, "_reaches_long_run", lambda hint: False))
        caught = stack.enter_context(warnings.catch_warnings(record=True))
        warnings.simplefilter("always")
        try:
            outcome: Any = ("ok", _codec._raw_wire_schema(hint))
        except Exception as exc:  # noqa: BLE001 — a refusal is compared too
            outcome = ("error", type(exc).__name__, str(exc))
        if outcome[0] == "ok" and not isinstance(outcome[1], dict):
            # Pydantic deferred the schema (a name it could not resolve yet).
            outcome = ("deferred", type(outcome[1]).__name__)
    return outcome, sorted((w.category.__name__, str(w.message)) for w in caught), bool(adapted)


def _oracle(hint: Any) -> list[str]:
    """How the codec's schema for ``hint`` differs from ``TypeAdapter``'s, as the
    codec builds both: the schemas, the warnings, and whether the route built it."""
    plain, plain_warnings, _ = _build(hint, deep=False)
    route, route_warnings, adapted = _build(hint, deep=True)
    problems: list[str] = []
    if _codec._reaches_long_run(hint) and adapted and plain[0] == "ok":
        problems.append("the level-by-level route failed and TypeAdapter built the schema")
    if plain[0] == route[0] == "ok":
        problems += _differences(route[1], plain[1])
    elif route != plain:
        problems.append(f"{route[:3]} != {plain[:3]}")
    if route_warnings != plain_warnings:
        problems.append(f"{len(route_warnings)} warnings != {len(plain_warnings)}: {route_warnings[:2]} != {plain_warnings[:2]}")
    return problems


def _declarations(source: str, depth: int) -> Any:
    return _exec_source(source.replace("__N__", str(depth)))


@pytest.fixture(scope="module", params=ORACLE_DEPTHS)
def declared(request) -> Any:
    modules = [_declarations(source, request.param) for source in (DECLARATIONS, FUTURE_DECLARATIONS)]
    yield {name: hint for module in modules for name, hint in module.HINTS.items()}
    for module in modules:
        sys.modules.pop(module.__name__, None)


def _names() -> list[str]:
    modules = [_declarations(source, THRESHOLD + 1) for source in (DECLARATIONS, FUTURE_DECLARATIONS)]
    try:
        return [name for module in modules for name in module.HINTS]
    finally:
        for module in modules:
            sys.modules.pop(module.__name__, None)
        _registry.clear()


ORACLE_NAMES = _names()


@pytest.mark.parametrize("name", ORACLE_NAMES)
def test_the_schema_of_a_long_run_is_pydantics_own(declared, name: str) -> None:
    assert _oracle(declared[name]) == []


@pytest.mark.parametrize("depth", ORACLE_DEPTHS)
@pytest.mark.parametrize("name", list(ROWS))
def test_the_schema_of_each_struct_above_is_pydantics_own(tmp_path, name: str, depth: int) -> None:
    module = _load(tmp_path, ROWS[name], depth - ROWS[name].extra)
    try:
        assert _oracle(module.Item) == []
    finally:
        sys.modules.pop(module.__name__, None)


@pytest.mark.parametrize("depth", ORACLE_DEPTHS)
def test_two_parameters_with_differently_configured_structs_bind_as_pydantic_builds_each(depth: int) -> None:
    module = _declarations(DECLARATIONS, depth)
    built: list[tuple[Any, Any]] = []
    real = _codec._raw_wire_schema
    try:
        with mock.patch.object(_codec, "_raw_wire_schema", lambda hint: built.append((hint, real(hint))) or built[-1][1]):
            # What binding a wagon with these methods does: each parameter in turn.
            for method in (module.TwoParams.first, module.TwoParams.second):
                for name, hint in typing.get_type_hints(method).items():
                    if name != "return":
                        _codec.bind_type(hint)
        assert [hint.__name__ for hint, _ in built] == ["Enclistd", "Plainlistd", "Plainmapd", "Encmapd"]
        for hint, schema in built:
            plain, _, _ = _build(hint, deep=False)
            assert _differences(schema, plain[1]) == [], hint
    finally:
        sys.modules.pop(module.__name__, None)


def test_which_route_builds_the_declarations_that_are_not_a_plain_run(declared) -> None:
    """The cases where the route is not obvious from the declaration."""
    reaches = {name: _codec._reaches_long_run(declared[name]) for name in (
        "a type variable substituted by a deep run",
        "a 20-deep field substituted by a 20-deep run",
        "a BaseModel with json_encoders holding a dataclass with a deep field",
    )}
    assert reaches == {
        "a type variable substituted by a deep run": True,
        # The field's run passes the threshold only once the type variable is
        # substituted: Pydantic builds it whole, as at any depth it can reach.
        "a 20-deep field substituted by a 20-deep run": False,
        # A BaseModel built its schema when it was defined.
        "a BaseModel with json_encoders holding a dataclass with a deep field": False,
    }


ENCODED = Row(
    DC + SIBLING + "    __pydantic_config__ = ConfigDict(json_encoders={list: lambda value: value})\n",
    described=False,
)


def test_json_encoders_for_lists_behave_alike_at_every_depth(tmp_path) -> None:
    seen: dict[int, Any] = {}
    for run in (THRESHOLD, THRESHOLD + 1, FIELD):
        module = _load(tmp_path, ENCODED, run)
        stub = Stub()
        try:
            only(module.W, module.B)
            v = _value(run)
            stub.answer = {"ok": True, "result": {"nested": v, "label": "April"}}
            with warnings.catch_warnings(record=True) as caught:
                warnings.simplefilter("always")
                caller = _at_depth(STACK, lambda module=module, stub=stub: client(module.B, url=stub.url))
                decoded = _at_depth(STACK, lambda module=module, v=v, caller=caller: caller.echo(module.Item(nested=v, label="April")))
            count = sum("json_encoders" in str(w.message) for w in caught)
            # One warning for each list level of each schema built.
            assert count % run == 0 and count > 0, (run, count)
            seen[run] = (_normal(decoded, v), _normal(stub.requests[-1]["body"], v), count // run)
        finally:
            stub.close()
            sys.modules.pop(module.__name__, None)
    assert seen[THRESHOLD + 1] == seen[THRESHOLD] and seen[FIELD] == seen[THRESHOLD], seen
