"""Types nested as deeply as an interface description allows, through every layer.

The format allows JSON nested 256 deep, so a type of lists, maps and
``| None`` nests about 250 levels. A hand-written wagon with such types
exports and checks, its client binds and calls, and its provider decodes the
arguments and encodes the results. Each step runs from inside a deep call
stack, so a step that needs a frame or more per level of nesting fails here
rather than passing because the test's own stack happened to be shallow.
"""

from __future__ import annotations

import importlib.util
import json
import os
import subprocess
import sys
import uuid
from typing import Any

import pytest
from interface_support import Stub, only

from caravan_rpc import RpcContractError, _registry, _resolve, _startup, client, provide
from caravan_rpc._description import (
    DeclaredError,
    Description,
    Diagnostic,
    Field,
    ListOf,
    MapOf,
    Method,
    Param,
    Ref,
    Scalar,
    Struct,
    Version,
    read,
    write,
)
from caravan_rpc._interface import export

# How many frames each step is run beneath: as much as an application's own
# call stack plus a web framework's may hold when it builds a client.
STACK = 200


def _at_depth(frames: int, step: Any) -> Any:
    if frames == 0:
        return step()
    return _at_depth(frames - 1, step)


def _nested_type(depth: int, mixed: bool = False, leaf: Any = None) -> Any:
    """A description type nested ``depth`` levels around ``leaf`` (a string);
    ``mixed`` alternates lists and maps and makes every third level nullable."""
    schema: Any = Scalar("string") if leaf is None else leaf
    for level in range(depth):
        if mixed and level % 2:
            schema = MapOf(schema, nullable=level % 3 == 0)
        else:
            schema = ListOf(schema, nullable=mixed and level % 3 == 0)
    return schema


def _deepest(build: Any) -> int:
    """The deepest nesting the reader accepts for ``build(depth)``; one more is refused."""
    depth = 1
    while True:
        try:
            read(write(build(depth + 1)))
        except Diagnostic as refused:
            assert refused.rule == "json-syntax", refused
            return depth
        depth += 1


V = Version(1, 0, 0)
RESULT = _deepest(lambda n: Description("Deep", V, (Method("get", (), _nested_type(n)),)))
PARAM = _deepest(lambda n: Description("Deep", V, (Method("echo", (Param("value", _nested_type(n)),)),)))
MIXED = _deepest(
    lambda n: Description("Deep", V, (Method("echo", (Param("value", _nested_type(n, mixed=True)),)),))
)
FIELD = _deepest(
    lambda n: Description(
        "Deep", V, (Method("get", (), Ref("Box")),), types={"Box": Struct((Field("value", _nested_type(n)),))}
    )
)
DETAILS = _deepest(
    lambda n: Description(
        "Deep", V, (Method("get", (), None, ("Oops",)),), errors={"Oops": DeclaredError(_nested_type(n))}
    )
)


def _value(depth: int, mixed: bool = False, leaf: Any = "x") -> Any:
    """A value of ``_nested_type(depth, mixed)``, no level null (with ``leaf``
    not a string, the shape of one)."""
    value: Any = leaf
    for level in range(depth):
        value = {"k": value} if mixed and level % 2 else [value]
    return value


# A hand-written wagon: its types are built in loops, since Python's parser
# refuses an annotation nested 200 deep.
MODULE = '''
from typing import TypedDict

from caravan_rpc import RpcDeclaredError, raises, wagon


def _nest(depth, mixed=False):
    hint = str
    for level in range(depth):
        if mixed and level % 2:
            hint = dict[str, hint] | None if level % 3 == 0 else dict[str, hint]
        else:
            hint = list[hint] | None if mixed and level % 3 == 0 else list[hint]
    return hint


Result = _nest({result})
Value = _nest({param})
Mixed = _nest({mixed}, mixed=True)
Details = _nest({details})
DEFAULT = "x"
for _ in range({param}):
    DEFAULT = [DEFAULT]


class Box(TypedDict):
    value: _nest({field})


class Oops(RpcDeclaredError[Details]):
    pass


@wagon(description="deep.interface.json")
class Deep:
    def get(self) -> Result: ...
    def echo(self, value: Value) -> Value: ...
    def echo_default(self, value: Value = DEFAULT) -> Value: ...
    def echo_mixed(self, value: Mixed) -> Mixed: ...
    def echo_box(self, box: Box) -> Box: ...
    @raises(Oops)
    def fail(self) -> None: ...
'''


class Impl:
    def get(self) -> Any:
        return _value(RESULT)

    def echo(self, value: Any) -> Any:
        return value

    echo_mixed = echo_default = echo

    def echo_box(self, box: Any) -> Any:
        return box

    def fail(self) -> None:
        raise MODULE_STATE["module"].Oops("oops", details=_value(DETAILS))


MODULE_STATE: dict[str, Any] = {}


def _describe(cwd: Any, *args: str) -> subprocess.CompletedProcess[str]:
    # The test's directory goes first; what this process was given stays after
    # it, so the child imports the same packages (Pydantic included).
    path = os.pathsep.join(p for p in (str(cwd), os.environ.get("PYTHONPATH", "")) if p)
    env = dict(os.environ, PYTHONPATH=path, PYTHONDONTWRITEBYTECODE="1")
    return subprocess.run(
        [sys.executable, "-m", "caravan_rpc.describe", *args],
        cwd=cwd,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )


@pytest.fixture(autouse=True)
def _clean(monkeypatch):
    _registry.clear()
    for key in list(os.environ):
        if key.startswith("CARAVAN_RPC_") or key == "PORT":
            monkeypatch.delenv(key, raising=False)
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    yield
    _registry.clear()


@pytest.fixture
def deep(tmp_path) -> Any:
    """The hand-written module, exported at 1.0.0 by ``describe export``, imported."""
    name = f"deep_{uuid.uuid4().hex}"
    (tmp_path / f"{name}.py").write_text(
        MODULE.format(result=RESULT, param=PARAM, mixed=MIXED, details=DETAILS, field=FIELD)
    )
    exported = _describe(tmp_path, "export", f"{name}:Deep", "--version", "1.0.0")
    assert exported.returncode == 0, exported.stderr
    spec = importlib.util.spec_from_file_location(name, tmp_path / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    module.__dict__["NAME"] = name
    module.__dict__["DIRECTORY"] = tmp_path
    MODULE_STATE["module"] = module
    yield module
    sys.modules.pop(name, None)
    MODULE_STATE.clear()


@pytest.fixture
def stub():
    peer = Stub()
    yield peer
    peer.close()


def test_the_depths_are_the_formats_limit() -> None:
    # A list costs the file one level, a nullable one two more; the deepest
    # nesting each position takes is near 250, past Python's 200 brackets.
    assert (RESULT, PARAM, FIELD, DETAILS) == (252, 250, 251, 252)
    assert MIXED > 150


def test_a_hand_written_wagon_exports_and_checks(deep) -> None:
    data = (deep.DIRECTORY / "deep.interface.json").read_bytes()
    described = read(data)
    assert described.method("get").result == _nested_type(RESULT)
    assert described.method("echo").params[0].schema == _nested_type(PARAM)
    assert json.dumps(described.method("echo_default").params[0].default) == json.dumps(_value(PARAM))
    assert described.method("echo_mixed").result == _nested_type(MIXED, mixed=True)
    assert described.types["Box"].fields[0].schema == _nested_type(FIELD)
    assert described.errors["Oops"].details == _nested_type(DETAILS)
    assert _at_depth(STACK, lambda: write(export(deep.Deep, "1.0.0"))) == data
    checked = _describe(deep.DIRECTORY, "check", f"{deep.NAME}:Deep")
    assert checked.returncode == 0 and checked.stdout.startswith(f"Deep@1.0.0 {described.digest} "), checked.stderr
    again = _describe(deep.DIRECTORY, "export", f"{deep.NAME}:Deep")
    assert again.returncode == 0 and again.stdout.startswith("unchanged "), again.stderr


def test_a_caller_binds_sends_and_receives_values_nested_to_the_limit(deep, stub) -> None:
    only(deep.Deep)
    caller = _at_depth(STACK, lambda: client(deep.Deep, url=stub.url))

    stub.answer = {"ok": True, "result": _value(RESULT)}
    assert _at_depth(STACK, caller.get) == _value(RESULT)

    stub.answer = {"ok": True, "result": _value(PARAM)}
    assert _at_depth(STACK, lambda: caller.echo(_value(PARAM))) == _value(PARAM)
    assert stub.requests[-1]["body"] == {"args": {"value": _value(PARAM)}}

    stub.answer = {"ok": True, "result": _value(MIXED, mixed=True)}
    assert _at_depth(STACK, lambda: caller.echo_mixed(_value(MIXED, mixed=True))) == _value(MIXED, mixed=True)
    assert stub.requests[-1]["body"] == {"args": {"value": _value(MIXED, mixed=True)}}

    box = {"value": _value(FIELD)}
    stub.answer = {"ok": True, "result": box}
    assert _at_depth(STACK, lambda: caller.echo_box(box)) == box
    assert stub.requests[-1]["body"] == {"args": {"box": box}}

    stub.answer = {"ok": False, "error": {"code": "Oops", "message": "m", "details": _value(DETAILS)}}
    with pytest.raises(deep.Oops) as raised:
        _at_depth(STACK, caller.fail)
    assert raised.value.details == _value(DETAILS)


def test_a_caller_refuses_a_value_nested_deeper_than_its_type(deep, stub) -> None:
    only(deep.Deep)
    caller = client(deep.Deep, url=stub.url)
    calls = [
        lambda: caller.echo(_value(PARAM + 1)),
        lambda: caller.echo(_value(5000)),
        # Every third level nullable, and the wrong value innermost.
        lambda: caller.echo_mixed(_value(MIXED, mixed=True, leaf=1)),
    ]
    for call in calls:
        with pytest.raises(RpcContractError) as raised:
            _at_depth(STACK, call)
        assert (raised.value.status, raised.value.code) == (0, "bad-argument")
    assert stub.requests == []


def _plan(cls: type, impl: Any = None) -> Any:
    provide(cls, Impl() if impl is None else impl)
    plan = _startup.prepare(
        runtime="process",
        serve_args=_resolve.ServeArgs(interfaces=(cls.__name__,), port=9),
        classes=[cls],
    )
    plan.wire_server.set_ready(True)
    return plan


def _call(plan: Any, method: str, args: dict, name: str = "Deep") -> tuple[int, dict]:
    headers = {
        "X-Caravan-Rpc-Version": "2",
        "Content-Type": "application/json",
        "X-Caravan-Rpc-Interface": f"{name}@1.0.0",
    }
    body = json.dumps({"args": args}).encode()
    response = _at_depth(
        STACK,
        lambda: plan.wire_server.handle_request(
            "POST", f"/_caravan/rpc/{name}/{method}", headers, lambda limit: (body, False)
        ),
    )
    return response.status, json.loads(response.body)


def test_a_provider_decodes_and_encodes_values_nested_to_the_limit(deep) -> None:
    only(deep.Deep)
    plan = _at_depth(STACK, lambda: _plan(deep.Deep))
    assert _call(plan, "get", {}) == (200, {"ok": True, "result": _value(RESULT)})
    assert _call(plan, "echo", {"value": _value(PARAM)}) == (200, {"ok": True, "result": _value(PARAM)})
    # A default nested to the limit, applied by the provider when left out.
    assert _call(plan, "echo_default", {}) == (200, {"ok": True, "result": _value(PARAM)})
    mixed = _value(MIXED, mixed=True)
    assert _call(plan, "echo_mixed", {"value": mixed}) == (200, {"ok": True, "result": mixed})
    box = {"value": _value(FIELD)}
    assert _call(plan, "echo_box", {"box": box}) == (200, {"ok": True, "result": box})
    _status, answer = _call(plan, "fail", {})
    assert answer["ok"] is False and answer["error"]["code"] == "Oops" and answer["error"]["details"] == _value(DETAILS)


@pytest.mark.parametrize(
    "method, args",
    [
        ("echo", {"value": _value(PARAM + 1)}),
        ("echo", {"value": _value(PARAM - 1)}),
        ("echo_mixed", {"value": _value(MIXED + 1, mixed=True)}),
        ("echo_box", {"box": {"value": _value(FIELD + 1)}}),
    ],
    ids=["one list too many", "one list too few", "one level too many, mixed", "one list too many in a field"],
)
def test_a_provider_refuses_a_value_of_another_depth_as_a_bad_argument(deep, method: str, args: dict) -> None:
    only(deep.Deep)
    plan = _plan(deep.Deep)
    status, answer = _call(plan, method, args)
    assert status == 400 and answer["error"]["code"] == "bad-argument", answer


def test_a_provider_refuses_a_body_nested_past_what_json_reading_takes(deep) -> None:
    # 100000 levels: the JSON reader itself gives up; the answer is a 400, not a crash.
    only(deep.Deep)
    plan = _plan(deep.Deep)
    body = ('{"args": {"value": ' + "[" * 100000 + "]" * 100000 + "}}").encode()
    response = _at_depth(
        STACK,
        lambda: plan.wire_server.handle_request(
            "POST",
            "/_caravan/rpc/Deep/echo",
            {"X-Caravan-Rpc-Version": "2", "Content-Type": "application/json", "X-Caravan-Rpc-Interface": "Deep@1.0.0"},
            lambda limit: (body, False),
        ),
    )
    assert response.status == 400 and json.loads(response.body)["error"]["code"] == "bad-request"


# --------------------------------------------------------------------------- #
# Standard-library dataclasses
# --------------------------------------------------------------------------- #

# A dataclass struct with a field nested as deep as a struct field may be, and
# an omittable field beside it.
DC_FIELD = _deepest(
    lambda n: Description(
        "Crates",
        V,
        (Method("get", (), Ref("Crate")),),
        types={
            "Crate": Struct(
                (Field("value", _nested_type(n)), Field("note", Scalar("string", nullable=True), required=False))
            )
        },
    )
)

DC_MODULE = '''
import dataclasses

from caravan_rpc import wagon


def _nest(depth, inner=str):
    hint = inner
    for _ in range(depth):
        hint = list[hint]
    return hint


@dataclasses.dataclass
class Crate:
    value: _nest({field})
    note: str | None = None


@dataclasses.dataclass
class Point:
    x: int


@dataclasses.dataclass
class Tree:
    kids: list["Tree"]
    value: _nest({field})


@wagon(description="crates.interface.json")
class Crates:
    def echo(self, crate: Crate) -> Crate: ...
    def echo_all(self, crates: list[Crate]) -> list[Crate]: ...
    def echo_buried(self, points: _nest({param}, Point)) -> _nest({param}, Point): ...
    def echo_tree(self, tree: Tree) -> Tree: ...
'''


def _expected_crates() -> Description:
    """The description ``DC_MODULE`` states, written out."""
    deep = _nested_type(DC_FIELD)
    buried = _nested_type(PARAM, leaf=Ref("Point"))
    return Description(
        "Crates",
        V,
        (
            Method("echo", (Param("crate", Ref("Crate")),), Ref("Crate")),
            Method("echo_all", (Param("crates", ListOf(Ref("Crate"))),), ListOf(Ref("Crate"))),
            Method("echo_buried", (Param("points", buried),), buried),
            Method("echo_tree", (Param("tree", Ref("Tree")),), Ref("Tree")),
        ),
        types={
            "Crate": Struct((Field("note", Scalar("string", nullable=True), required=False), Field("value", deep))),
            "Point": Struct((Field("x", Scalar("integer")),)),
            "Tree": Struct((Field("kids", ListOf(Ref("Tree"))), Field("value", deep))),
        },
    )


class Echoes:
    def __init__(self) -> None:
        self.received: list[Any] = []

    def _echo(self, value: Any) -> Any:
        self.received.append(value)
        return value

    def echo(self, crate: Any) -> Any:
        return self._echo(crate)

    def echo_all(self, crates: Any) -> Any:
        return self._echo(crates)

    def echo_buried(self, points: Any) -> Any:
        return self._echo(points)

    def echo_tree(self, tree: Any) -> Any:
        return self._echo(tree)


@pytest.fixture
def crates(tmp_path) -> Any:
    """``DC_MODULE``, exported at 1.0.0 by ``describe export``, imported."""
    name = f"crates_{uuid.uuid4().hex}"
    (tmp_path / f"{name}.py").write_text(DC_MODULE.format(field=DC_FIELD, param=PARAM))
    exported = _describe(tmp_path, "export", f"{name}:Crates", "--version", "1.0.0")
    assert exported.returncode == 0, exported.stderr
    spec = importlib.util.spec_from_file_location(name, tmp_path / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    module.__dict__["NAME"] = name
    module.__dict__["DIRECTORY"] = tmp_path
    yield module
    sys.modules.pop(name, None)


def _buried(module: Any, depth: int) -> tuple[Any, Any]:
    """A value of ``points`` nested ``depth`` levels: Python and wire spellings."""
    python, wire = module.Point(x=1), {"x": 1}
    for _ in range(depth):
        python, wire = [python], [wire]
    return python, wire


def test_a_dataclass_field_nested_to_the_limit_exports_and_checks(crates) -> None:
    assert DC_FIELD == FIELD
    data = (crates.DIRECTORY / "crates.interface.json").read_bytes()
    assert data == write(_expected_crates())
    assert _at_depth(STACK, lambda: write(export(crates.Crates, "1.0.0"))) == data
    checked = _describe(crates.DIRECTORY, "check", f"{crates.NAME}:Crates")
    assert checked.returncode == 0 and checked.stdout.startswith(f"Crates@1.0.0 {read(data).digest} "), checked.stderr


def test_a_caller_carries_dataclasses_nested_to_the_limit(crates, stub) -> None:
    only(crates.Crates)
    caller = _at_depth(STACK, lambda: client(crates.Crates, url=stub.url))
    value = _value(DC_FIELD)
    wire = {"value": value, "note": None}

    stub.answer = {"ok": True, "result": {"value": value}}
    received = _at_depth(STACK, lambda: caller.echo(crates.Crate(value=value)))
    assert stub.requests[-1]["body"] == {"args": {"crate": wire}}
    assert type(received) is crates.Crate and received == crates.Crate(value=value, note=None)

    stub.answer = {"ok": True, "result": [wire, {"value": value, "note": "n"}]}
    received = _at_depth(STACK, lambda: caller.echo_all([crates.Crate(value=value), crates.Crate(value=value)]))
    assert stub.requests[-1]["body"] == {"args": {"crates": [wire, wire]}}
    assert received == [crates.Crate(value=value), crates.Crate(value=value, note="n")]

    python, sent = _buried(crates, PARAM)
    stub.answer = {"ok": True, "result": sent}
    assert _at_depth(STACK, lambda: caller.echo_buried(python)) == python
    assert stub.requests[-1]["body"] == {"args": {"points": sent}}

    leaf = crates.Tree(kids=[], value=value)
    tree_wire = {"kids": [{"kids": [], "value": value}], "value": value}
    stub.answer = {"ok": True, "result": tree_wire}
    received = _at_depth(STACK, lambda: caller.echo_tree(crates.Tree(kids=[leaf], value=value)))
    assert stub.requests[-1]["body"] == {"args": {"tree": tree_wire}}
    assert received == crates.Tree(kids=[leaf], value=value) and type(received.kids[0]) is crates.Tree


def test_a_provider_carries_dataclasses_nested_to_the_limit(crates) -> None:
    only(crates.Crates)
    echoes = Echoes()
    plan = _at_depth(STACK, lambda: _plan(crates.Crates, echoes))
    value = _value(DC_FIELD)

    status, answer = _call(plan, "echo", {"crate": {"value": value}}, "Crates")
    assert (status, answer) == (200, {"ok": True, "result": {"value": value, "note": None}})
    assert type(echoes.received[-1]) is crates.Crate and echoes.received[-1] == crates.Crate(value=value)

    status, answer = _call(plan, "echo_all", {"crates": [{"value": value, "note": "n"}]}, "Crates")
    assert (status, answer) == (200, {"ok": True, "result": [{"value": value, "note": "n"}]})
    assert echoes.received[-1] == [crates.Crate(value=value, note="n")]

    python, sent = _buried(crates, PARAM)
    assert _call(plan, "echo_buried", {"points": sent}, "Crates") == (200, {"ok": True, "result": sent})
    assert echoes.received[-1] == python

    tree = {"kids": [{"kids": [], "value": value}], "value": value}
    assert _call(plan, "echo_tree", {"tree": tree}, "Crates") == (200, {"ok": True, "result": tree})
    assert echoes.received[-1] == crates.Tree(kids=[crates.Tree(kids=[], value=value)], value=value)


@pytest.mark.parametrize(
    "method, args",
    [
        ("echo", {"crate": {"value": _value(DC_FIELD + 1)}}),
        ("echo", {"crate": {"value": _value(DC_FIELD, leaf=1)}}),
        ("echo", {"crate": {"value": _value(DC_FIELD), "extra": 1}}),
        ("echo", {"crate": {"note": "n"}}),
        ("echo_tree", {"tree": {"kids": [{"kids": [], "value": _value(DC_FIELD - 1)}], "value": _value(DC_FIELD)}}),
    ],
    ids=["one list too many", "a number innermost", "an unknown field", "the deep field left out", "a short kid"],
)
def test_a_provider_refuses_a_wrong_dataclass_value_as_a_bad_argument(crates, method: str, args: dict) -> None:
    only(crates.Crates)
    plan = _plan(crates.Crates, Echoes())
    status, answer = _call(plan, method, args, "Crates")
    assert status == 400 and answer["error"]["code"] == "bad-argument", answer


def test_a_deep_dataclass_with_a_default_other_than_none_is_refused_as_a_shallow_one_is(tmp_path) -> None:
    # The refusal names the field the same way whatever the field's depth.
    lines = []
    for depth in (1, DC_FIELD):
        name = f"defaults_{uuid.uuid4().hex}"
        (tmp_path / f"{name}.py").write_text(
            DC_MODULE.format(field=depth, param=1).replace("note: str | None = None", 'note: str = "n"')
        )
        refused = _describe(tmp_path, "export", f"{name}:Crates", "--version", "1.0.0")
        assert refused.returncode == 1
        lines.append(refused.stderr)
    assert len(lines[0].splitlines()) == 1 and lines[0] == lines[1]
    assert "named type Crate, field note" in lines[0]


# --------------------------------------------------------------------------- #
# Pydantic models and Pydantic dataclasses
# --------------------------------------------------------------------------- #

# A BaseModel or a Pydantic dataclass builds its schema when the class is
# defined, before the SDK sees it; Pydantic itself refuses a field nested very
# deeply there. That boundary is Pydantic's, measured in nested Python type
# levels; the format's 256 counts JSON nesting in the description file.
PYDANTIC_MODULE = '''
import pydantic
import pydantic.dataclasses

from caravan_rpc import wagon


def _nest(depth):
    hint = str
    for _ in range(depth):
        hint = list[hint]
    return hint


{struct}


@wagon(description="model.interface.json")
class Modeled:
    def echo(self, item: Item) -> Item: ...
'''
PYDANTIC_STRUCTS = {
    "a BaseModel": "class Item(pydantic.BaseModel):\n    value: _nest({depth})",
    "a Pydantic dataclass": "@pydantic.dataclasses.dataclass\nclass Item:\n    value: _nest({depth})",
}


@pytest.mark.parametrize("struct", list(PYDANTIC_STRUCTS.values()), ids=list(PYDANTIC_STRUCTS))
def test_pydantic_refuses_a_deep_field_when_the_class_is_defined(tmp_path, struct: str) -> None:
    name = f"model_{uuid.uuid4().hex}"
    (tmp_path / f"{name}.py").write_text(PYDANTIC_MODULE.format(struct=struct.format(depth=FIELD)))
    # In the author's own process: importing the module raises, inside Pydantic.
    spec = importlib.util.spec_from_file_location(name, tmp_path / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    try:
        with pytest.raises(RecursionError) as raised:
            spec.loader.exec_module(module)
    finally:
        sys.modules.pop(name, None)
    # Raised from within Pydantic (where in Pydantic, or in the typing module it
    # calls, depends on its version).
    assert any("/pydantic/" in str(entry.path).replace("\\", "/") for entry in raised.traceback)
    # Through the command: one line, exit 2.
    refused = _describe(tmp_path, "export", f"{name}:Modeled", "--version", "1.0.0")
    assert refused.returncode == 2
    assert refused.stderr.splitlines() == [
        f"describe: cannot import {name}: RecursionError: maximum recursion depth exceeded"
    ]


@pytest.mark.parametrize("struct", list(PYDANTIC_STRUCTS.values()), ids=list(PYDANTIC_STRUCTS))
def test_a_pydantic_struct_pydantic_accepts_binds_beneath_a_deep_stack(tmp_path, stub, struct: str) -> None:
    # 100 levels: Pydantic defines the class; the SDK binds it and carries a value.
    name = f"model_{uuid.uuid4().hex}"
    (tmp_path / f"{name}.py").write_text(PYDANTIC_MODULE.format(struct=struct.format(depth=100)))
    assert _describe(tmp_path, "export", f"{name}:Modeled", "--version", "1.0.0").returncode == 0
    spec = importlib.util.spec_from_file_location(name, tmp_path / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    try:
        spec.loader.exec_module(module)
        only(module.Modeled)
        caller = _at_depth(STACK, lambda: client(module.Modeled, url=stub.url))
        stub.answer = {"ok": True, "result": {"value": _value(100)}}
        received = _at_depth(STACK, lambda: caller.echo(module.Item(value=_value(100))))
        assert type(received) is module.Item and received.value == _value(100)
    finally:
        sys.modules.pop(name, None)


def test_the_export_names_a_type_nested_past_the_format(tmp_path) -> None:
    name = f"deep_{uuid.uuid4().hex}"
    (tmp_path / f"{name}.py").write_text(
        MODULE.format(result=RESULT + 1, param=PARAM, mixed=MIXED, details=DETAILS, field=FIELD)
    )
    refused = _describe(tmp_path, "export", f"{name}:Deep", "--version", "1.0.0")
    assert refused.returncode == 1
    assert refused.stderr.split() == (
        "Deep: a type or a default nests deeper than the format allows: "
        "a description nests arrays and objects at most 256 deep; nest it less deeply"
    ).split()


VERSION_MODULE = '''
import json
import os

import pydantic

from caravan_rpc import wagon

with open(os.environ["DEPTH_PYDANTIC_SEEN"], "w") as out:
    json.dump([pydantic.VERSION, os.path.realpath(pydantic.__file__)], out)


@wagon(description="seen.interface.json")
class Seen:
    def get(self) -> int: ...
'''


def test_the_describe_command_imports_the_pydantic_this_process_imports(tmp_path, monkeypatch) -> None:
    import pydantic

    name = f"seen_{uuid.uuid4().hex}"
    (tmp_path / f"{name}.py").write_text(VERSION_MODULE)
    seen = tmp_path / "seen.json"
    monkeypatch.setenv("DEPTH_PYDANTIC_SEEN", str(seen))
    exported = _describe(tmp_path, "export", f"{name}:Seen", "--version", "1.0.0")
    assert exported.returncode == 0, exported.stderr
    assert json.loads(seen.read_text()) == [pydantic.VERSION, os.path.realpath(pydantic.__file__)]
