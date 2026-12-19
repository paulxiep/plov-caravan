"""Every message is one JSON text under three rules (``wire/wire-v2.md`` §3):
a name once in each object, whole characters only, at most 256 levels.

The rules hold for what the SDK reads and writes, as caller and as provider,
over the HTTP listener, an ASGI mount and the function handler.
"""

from __future__ import annotations

import asyncio
import collections
import contextvars
import json
import re
import sys
import threading
import time
import urllib.error
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, date, datetime, timedelta, timezone
from datetime import time as clock
from decimal import Decimal
from fractions import Fraction
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from ipaddress import ip_address
from pathlib import Path
from typing import Any, NamedTuple, TypedDict
from uuid import UUID

import pytest
from pydantic import BaseModel, RootModel, SecretStr, TypeAdapter, field_validator, model_validator
from pydantic.dataclasses import dataclass as pydantic_dataclass
from pydantic_core import core_schema

from caravan_rpc import (
    RpcContractError,
    RpcDeclaredError,
    RpcRemoteError,
    RpcTransportError,
    _codec,
    _interface,
    _jsontext,
    _proxy,
    _registry,
    _stack,
    client,
    provide,
    raises,
    wagon,
)
from caravan_rpc._errors import BadArgumentError
from caravan_rpc._wire import AUTH_NONE, WireServer
from caravan_rpc.asgi import CaravanMount
from caravan_rpc.lambda_handler import make_lambda_handler
from caravan_rpc.serve import _make_handler

HALF = "\ud800"
OTHER_HALF = "\udc00"


# --------------------------------------------------------------------------- #
# Types that contain themselves
# --------------------------------------------------------------------------- #


class TreeDict(TypedDict, total=False):
    child: TreeDict | None


@dataclass
class TreeRecord:
    child: TreeRecord | None = None


@pydantic_dataclass
class TreeRecordPydantic:
    child: TreeRecordPydantic | None = None


class Tree(BaseModel):
    child: Tree | None = None


class Branches(BaseModel):
    child: list[Branches] = []


class Boxed(RootModel["Carton | None"]):
    """Two of Pydantic's entries for each level of the value: the box and the carton."""


class Carton(BaseModel):
    child: Boxed | None = None


class Anything(RootModel[Any]): ...


class Row(NamedTuple):
    child: Row | None = None


class CheckedBefore(BaseModel):
    child: CheckedBefore | None = None

    @model_validator(mode="before")
    @classmethod
    def _before(cls, value: Any) -> Any:
        return value


class CheckedAround(BaseModel):
    child: CheckedAround | None = None

    @field_validator("child", mode="wrap")
    @classmethod
    def _around(cls, value: Any, handler: Any) -> Any:
        return handler(value)


class OwnInit(BaseModel):
    child: OwnInit | None = None

    def __init__(self, child: Any = None, **rest: Any) -> None:
        super().__init__(child=child, **rest)


class HoldsTree(BaseModel):
    child: Tree | None = None

    def __init__(self, child: Any = None, **rest: Any) -> None:
        super().__init__(child=child, **rest)


for _model in (Tree, Branches, Boxed, Carton, CheckedBefore, CheckedAround, OwnInit, HoldsTree):
    _model.model_rebuild()

type Lists = list[Lists]
type JsonObject = dict[str, Json]
type Json = JsonObject | list[Json] | str | None


def objects(levels: int) -> Any:
    """``levels`` objects inside each other, under the name ``child``."""
    value: Any = {}
    for _ in range(levels - 1):
        value = {"child": value}
    return value


def arrays(levels: int) -> Any:
    value: Any = []
    for _ in range(levels - 1):
        value = [value]
    return value


def rows(levels: int) -> Any:
    value: Any = [None]
    for _ in range(levels - 1):
        value = [value]
    return value


def branches(levels: int) -> Any:
    """Objects and arrays in turn, an object outermost."""
    value: Any = {"child": []} if levels % 2 == 0 else {}
    for _ in range((levels - 1) // 2):
        value = {"child": [value]}
    return value


RECURSIVE = {
    "TypedDict": (TreeDict, objects),
    "dataclass": (TreeRecord, objects),
    "pydantic dataclass": (TreeRecordPydantic, objects),
    "model": (Tree, objects),
    "model in a list": (Branches, branches),
    "model in a root model": (Carton, objects),
    "named tuple": (Row, rows),
    "validator before": (CheckedBefore, objects),
    "validator around": (CheckedAround, objects),
    "own initializer": (OwnInit, objects),
    "own initializer outside": (HoldsTree, objects),
    "list alias": (Lists, arrays),
    "two aliases": (Json, objects),
    "untyped": (Any, objects),
}


def depth_of(value: Any) -> int:
    """How many arrays and objects are open at once, counted level by level."""
    levels = 0
    level = [value]
    while level := [node for node in level if isinstance(node, (dict, list))]:
        levels += 1
        level = [
            child
            for node in level
            for child in (node.values() if isinstance(node, dict) else node)
        ]
    return levels


# --------------------------------------------------------------------------- #
# The reader and the writer
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize(
    "text, levels",
    [
        ("[" * 40 + "]" * 40, 40),
        ("[" + "[" * 40 + "]" * 40 + "," + '{"a":' * 41 + "1" + "}" * 41 + "]", 42),
        ("[" + "[]," * 60 + "{}]", 2),
        ("[" * 33 + '"' + "[" * 400 + '"' + "]" * 33, 33),
        ("[" * 33 + r'"\"' + "[" * 400 + r'\\\"["' + "]" * 33, 33),
        ("[" * 33 + r'"\\",["\\\\",["\\\\\\"' + "]" * 35, 35),
        ("[" * 33 + r'"a\"' + "]" * 9 + '"' + "]" * 33, 33),
        ("[" * 33 + r'"[[","\"","]]","\\"' + "]" * 33, 33),
    ],
)
def test_nesting_counts_brackets_outside_strings(text, levels):
    assert depth_of(json.loads(text)) == levels
    assert _jsontext.nesting(text.encode()) == levels


def test_a_repeated_name_or_half_a_pair_is_kept_for_its_reader_to_judge():
    top = _jsontext.read(b'{"a":1,"\\u0061":1}')
    assert top.repeats_top_name() and not top.sound
    inner = _jsontext.read(b'{"a":{"b":[1,{"c":1,"d":2,"c":3}]}}')
    assert not inner.repeats_top_name() and not inner.sound
    assert inner.fault() == "a.b[1]: the name 'c' is given more than once"
    half = _jsontext.read(b'{"a":[{"b c":"x\\udfff"}]}')
    assert not half.sound
    assert half.fault() == "a[0]['b c']: a string with an unpaired surrogate"
    name = _jsontext.read(b'{"a":{"\\uD800":1}}')
    assert not name.sound
    assert name.fault() == r"a: the name '\ud800' has an unpaired surrogate"


@pytest.mark.parametrize(
    "text, whole",
    [
        (r'"😀"', True),
        (r'"\ud83d\ude00"', True),
        (r'"\uD83D\uDE00"', True),
        (r'"\uDBFF\udfff"', True),
        (r'"\ud83d\ude00\ufffd\ud7ff\ue000"', True),
        (r'"\\ud800"', True),
        (r'"\\\\ud800\n\""', True),
        (r'"\\\ud800"', False),
        (r'"\ud800\\udc00"', False),
        (r'"\ud800\ud800\udc00"', False),
        (r'"\ud800\udc00\udc00"', False),
        (r'"\udc00\ud800"', False),
        (r'"\ud800\u0041"', False),
        (r'"\uD800"', False),
        (r'"\uDFFF"', False),
        (r'"\uD800\uD800"', False),
    ],
)
def test_only_a_high_half_followed_by_a_low_one_is_a_character(text, whole):
    assert _jsontext.read(text.encode()).sound is whole


@pytest.mark.parametrize("again", [0, 20, 39])
def test_a_repeated_name_among_many_is_found(again):
    members = [f'"n{i}":{i}' for i in range(40)]
    assert _jsontext.read(("{" + ",".join(members) + "}").encode()).sound
    members.append(f'"\\u006e{again}":0')
    message = _jsontext.read(('{"a":[{' + ",".join(members) + "}]}").encode())
    assert not message.sound
    assert message.fault() == f"a[0]: the name 'n{again}' is given more than once"


LONG = "9" * 4301


def test_an_integer_of_any_length_is_json():
    limit = sys.get_int_max_str_digits()
    message = _jsontext.read(f'{{"a":[{LONG},-{LONG},7,1.5],"b":1,"b":2}}'.encode())
    assert message.value["a"] == [float("inf"), float("-inf"), 7, 1.5]
    assert type(message.value["a"][2]) is int
    assert message.fault() == "message: the name 'b' is given more than once"
    with pytest.raises(json.JSONDecodeError):
        _jsontext.read(f"[{LONG}".encode())
    assert sys.get_int_max_str_digits() == limit


def test_the_writer_refuses_two_halves_that_an_escape_would_join():
    assert json.loads(json.dumps(HALF + OTHER_HALF)) == "\U00010000"
    with pytest.raises(BadArgumentError, match="args.text: a string with an unpaired surrogate"):
        _jsontext.write({"args": {"text": HALF + OTHER_HALF}})
    assert json.loads(_jsontext.write({"é": "\U0001f600�"})) == {"é": "\U0001f600�"}


# --------------------------------------------------------------------------- #
# The codec on deeply nested values
# --------------------------------------------------------------------------- #


def with_little_stack_left[T](work: Callable[[], T], *, left: int = 100) -> T:
    """``work()``, called where about that many Python calls are left."""

    def descend() -> T:
        try:
            sys._getframe(sys.getrecursionlimit() - left)
        except ValueError:
            return descend()
        return work()

    return descend()


@pytest.mark.parametrize("shape", RECURSIVE)
@pytest.mark.parametrize("levels", [33, 100, 253, 254])
def test_a_recursive_type_goes_both_ways_at_any_depth(shape, levels):
    hint, nest = RECURSIVE[shape]
    raw = nest(levels)
    assert depth_of(raw) == levels

    def both_ways() -> Any:
        return _codec.to_wire_json(_codec.from_wire_json(raw, hint), hint=hint)

    again = both_ways()
    assert depth_of(again) >= levels
    assert json.dumps(with_little_stack_left(both_ways)) == json.dumps(again)


def test_the_interpreter_s_recursion_limit_is_left_alone():
    before = sys.getrecursionlimit()
    _codec.from_wire_json(objects(254), OwnInit)
    assert sys.getrecursionlimit() == before


@pytest.mark.parametrize("hint", [Tree, TreeDict, CheckedAround, OwnInit, CheckedBefore])
def test_an_error_deep_inside_is_reported_once(hint):
    raw = objects(250)
    inner = raw
    while inner["child"]:
        inner = inner["child"]
    inner["child"] = 7
    with pytest.raises(BadArgumentError) as refused:
        _codec.from_wire_json(raw, hint, "tree")
    message = str(refused.value)
    if hint in (Tree, TreeDict):
        assert message.startswith("tree.child.child."), message[:80]
    assert message.count("expected object") == 1, message
    assert len(message) < 4000


@pytest.mark.parametrize("depth", [2, 60])
def test_an_error_at_every_leaf_is_counted_not_listed(depth):
    raw = {"deep": objects(depth), "leaves": [7] * 5000}

    class Wide(BaseModel):
        deep: Tree
        leaves: list[str]

    with pytest.raises(BadArgumentError) as refused:
        _codec.from_wire_json(raw, Wide, "v")
    message = str(refused.value)
    assert "5000 validation errors" in message, message
    assert "showing first 5" in message, message
    for idx in range(5):
        assert f"v.leaves[{idx}]" in message, message
    assert "v.leaves[5]" not in message, message
    assert "and 4995 more" in message, message
    assert len(message) < 2048, len(message)


_tenant: contextvars.ContextVar[str] = contextvars.ContextVar("tenant", default="none")
_seen: list[str] = []


class ReadsContext(BaseModel):
    child: ReadsContext | None = None

    @field_validator("child")
    @classmethod
    def _note(cls, value: Any) -> Any:
        _seen.append(_tenant.get())
        return value


ReadsContext.model_rebuild()


def test_validators_of_a_deep_value_run_once_each_in_the_caller_s_context():
    _seen.clear()
    token = _tenant.set("acme")
    try:
        _codec.from_wire_json(objects(200), ReadsContext)
    finally:
        _tenant.reset(token)
    assert _seen == ["acme"] * 199


def test_many_deep_values_side_by_side_share_a_few_threads(monkeypatch):
    started: list[Any] = []

    class Counted(_stack._Thread):
        def __init__(self) -> None:
            started.append(self)
            super().__init__()

    monkeypatch.setattr(_stack, "_Thread", Counted)
    raw: Any = [arrays(80) for _ in range(300)]
    for _ in range(160):
        raw = [raw, [[]]]
    assert _codec.from_wire_json(raw, Lists) == raw
    assert 1 < len(started) <= 256 // _stack._STEPS + 1
    deadline = time.monotonic() + 10
    while any(t.name == "caravan-nested-value" for t in threading.enumerate()):
        assert time.monotonic() < deadline, "a thread outlived the value it decoded"
        time.sleep(0.01)


def _self_containing() -> dict[str, tuple[Any, Any]]:
    loop: list[Any] = []
    loop.append(loop)
    node = TreeRecord()
    node.child = node
    box = Anything(None)
    object.__setattr__(box, "root", box)
    return {
        "a list, untyped": (loop, Any),
        "a list": (loop, Lists),
        "a dataclass": (node, TreeRecord),
        "a root model": (box, Anything),
    }


@pytest.mark.parametrize("case", _self_containing())
def test_a_value_that_contains_itself_is_refused(case):
    value, hint = _self_containing()[case]
    with pytest.raises(BadArgumentError, match="^v: arrays and objects nest more than 256 deep$"):
        _codec.to_wire_json(value, "v", hint=hint)


# --------------------------------------------------------------------------- #
# The provider
# --------------------------------------------------------------------------- #


class Weight(TypedDict):
    note: str


class Heavy(RpcDeclaredError[Weight]): ...


class Dense(RpcDeclaredError[Tree]): ...


@wagon
class Shelf:
    def put(self, item: str = "", tags: dict[str, int] | None = None) -> str: ...

    async def put_async(self, item: str = "") -> str: ...

    @raises(Dense)
    def tree(self, tree: Tree) -> Tree: ...

    async def record(self, tree: TreeRecord) -> TreeRecord: ...

    def own(self, tree: OwnInit) -> OwnInit: ...

    def names(self, value: dict[str, int]) -> dict[str, int]: ...

    def anything(self, value: Any) -> Any: ...

    def numbers(self, n: int = 0, x: float = 0.0) -> None: ...

    @raises(Heavy)
    def fail(self, how: str) -> Any: ...


class ShelfImpl:
    def __init__(self) -> None:
        self.calls = 0
        # What every method gives instead of its argument, if set.
        self.answer: Callable[[], Any] | None = None

    def _take(self, value: Any) -> Any:
        self.calls += 1
        return value if self.answer is None else self.answer()

    def put(self, item: str = "", tags: Any = None) -> str:
        return self._take(item)

    async def put_async(self, item: str = "") -> str:
        return self._take(item)

    def tree(self, tree: Tree) -> Tree:
        assert type(tree) is Tree
        return self._take(tree)

    async def record(self, tree: TreeRecord) -> TreeRecord:
        assert type(tree) is TreeRecord
        return self._take(tree)

    def own(self, tree: OwnInit) -> OwnInit:
        assert type(tree) is OwnInit
        return self._take(tree)

    def names(self, value: dict[str, int]) -> dict[str, int]:
        return self._take(value)

    def anything(self, value: Any) -> Any:
        return self._take(value)

    def numbers(self, n: int = 0, x: float = 0.0) -> None:
        self._take(None)

    def fail(self, how: str) -> Any:
        return self._take(how)


@pytest.fixture
def shelf(monkeypatch):
    for name in ("CARAVAN_RPC_PEERS", "CARAVAN_RPC_SHARED_SECRET", "CARAVAN_RPC_ROLE"):
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    impl = ShelfImpl()
    provide(Shelf, impl)
    yield impl
    _registry.clear()


HEADERS = {
    "Content-Type": "application/json",
    "X-Caravan-Rpc-Version": "2",
    "X-Caravan-Rpc-Interface": "Shelf",
}


def _wire_server() -> WireServer:
    server = WireServer(auth_mode=AUTH_NONE)
    server.register(Shelf)
    return server


@pytest.fixture
def listening(shelf):
    """The address of the SDK's HTTP listener."""
    handler = _make_handler(Shelf, wire_server=_wire_server())
    with ThreadingHTTPServer(("127.0.0.1", 0), handler) as httpd:
        thread = threading.Thread(target=httpd.serve_forever)
        thread.start()
        try:
            yield f"http://127.0.0.1:{httpd.server_port}"
        finally:
            httpd.shutdown()
            thread.join()


@pytest.fixture(params=["listener", "asgi", "function"])
def send(request, shelf):
    """Sends one raw body to a method and gives the status and the answer read."""
    if request.param == "listener":
        address = request.getfixturevalue("listening")

        def over_http(method: str, body: bytes) -> tuple[int, Any]:
            url = f"{address}/_caravan/rpc/Shelf/{method}"
            req = urllib.request.Request(url, data=body, headers=HEADERS, method="POST")
            try:
                with urllib.request.urlopen(req) as resp:
                    return resp.status, json.loads(resp.read())
            except urllib.error.HTTPError as exc:
                return exc.code, json.loads(exc.read())

        return over_http

    if request.param == "asgi":

        async def no_app(*args: Any) -> None: ...

        mounted = CaravanMount(no_app, _wire_server(), ("Shelf",))

        def over_asgi(method: str, body: bytes) -> tuple[int, Any]:
            sent: list[Any] = []

            async def receive() -> Any:
                return {"type": "http.request", "body": body}

            async def keep(message: Any) -> None:
                sent.append(message)

            scope = {
                "type": "http",
                "method": "POST",
                "path": f"/_caravan/rpc/Shelf/{method}",
                "headers": [(k.lower().encode(), v.encode()) for k, v in HEADERS.items()],
            }
            asyncio.run(mounted(scope, receive, keep))
            return sent[0]["status"], json.loads(sent[1]["body"])

        return over_asgi

    handler = make_lambda_handler(Shelf)

    def over_function(method: str, body: bytes) -> tuple[int, Any]:
        event = {
            "version": "2.0",
            "rawPath": f"/_caravan/rpc/Shelf/{method}",
            "requestContext": {"http": {"method": "POST"}},
            "headers": HEADERS,
            "body": body.decode("utf-8"),
        }
        answer = handler(event, None)
        return answer["statusCode"], json.loads(answer["body"])

    return over_function


TOO_DEEP = "[" * 255 + "]" * 255

REFUSED = {
    "args twice": ('{"args":{"item":"a"},"args":{"item":"a"}}', "bad-request"),
    "args twice, one escaped": (r'{"args":{},"\u0061rgs":{}}', "bad-request"),
    "half a pair in an envelope name": (r'{"args":{},"\ud800":1}', "bad-request"),
    "args that are half a pair": (r'{"args":"\ud800"}', "bad-request"),
    "257 levels": (f'{{"args":{{"item":{TOO_DEEP}}}}}', "bad-request"),
    "a name twice, then 257 levels": (f'{{"args":{{"a":1,"a":{TOO_DEEP}}}}}', "bad-request"),
    "a name twice, then no end": ('{"args":{"item":"a","item":"b"}', "bad-request"),
    "half a pair, then no end": (r'{"args":{"item":"\ud800"}', "bad-request"),
    "a million levels, no end": ("[" * 1_000_000, "bad-request"),
    "an argument twice": ('{"args":{"item":"a","item":"a"}}', "bad-argument"),
    "an argument twice, one escaped": (r'{"args":{"item":"a","\u0069tem":"b"}}', "bad-argument"),
    "a map name twice": (r'{"args":{"tags":{"k":1,"\u006b":1}}}', "bad-argument"),
    "a name twice in what is dropped": ('{"args":{"item":{"a":1,"a":1},"item":"b"}}', "bad-argument"),
    "half a pair in a string": (r'{"args":{"item":"a\ud800"}}', "bad-argument"),
    "half a pair in capitals": (r'{"args":{"item":"\uD800"}}', "bad-argument"),
    "a name twice among 40": (
        '{"args":{"tags":{' + ",".join(f'"n{i}":1' for i in [*range(40), 17]) + "}}}",
        "bad-argument",
    ),
    "halves in the wrong order": (r'{"args":{"item":"\udc00\ud800"}}', "bad-argument"),
    "half a pair in a map name": (r'{"args":{"tags":{"\udfff":1}}}', "bad-argument"),
    "half a pair in an argument's name": (r'{"args":{"\ud800":1}}', "bad-argument"),
}


@pytest.mark.parametrize("case", REFUSED)
def test_a_request_that_breaks_a_rule_is_refused_before_the_provider(send, shelf, case):
    body, code = REFUSED[case]
    status, answer = send("put", body.encode())
    assert (status, answer["ok"], answer["error"]["code"]) == (400, False, code)
    assert shelf.calls == 0


@pytest.mark.parametrize("argument", ["n", "x", "unknown"])
@pytest.mark.parametrize("sign", ["", "-"])
def test_an_integer_of_any_length_is_a_bad_argument_and_not_bad_json(send, shelf, argument, sign):
    status, answer = send("numbers", f'{{"args":{{"{argument}":{sign}{LONG}}}}}'.encode())
    assert (status, answer["error"]["code"], shelf.calls) == (400, "bad-argument", 0)
    status, answer = send("anything", f'{{"args":{{"value":[{sign}{LONG}]}}}}'.encode())
    assert (status, answer["error"]["code"], shelf.calls) == (400, "bad-argument", 0)


def test_a_refusal_names_the_place_and_not_the_value(send):
    _, answer = send("put", b'{"args":{"item":"secret","tags":{"k":1,"k":2}}}')
    assert answer["error"]["message"] == "args.tags: the name 'k' is given more than once"
    _, answer = send("put", rb'{"args":{"item":"secret\ud800"}}')
    assert answer["error"]["message"] == "args.item: a string with an unpaired surrogate"


@pytest.mark.parametrize("method", ["put", "put_async"])
@pytest.mark.parametrize(
    "written, read",
    [
        (r"\ud83d\ude00", "\U0001f600"),
        (r"\uD83D\uDE00", "\U0001f600"),
        (r"\ufffd", "�"),
        (r"\\ud800", r"\ud800"),
        ("[" * 300 + r"\"" + "{" * 300, "[" * 300 + '"' + "{" * 300),
    ],
    ids=["pair", "pair in capitals", "U+FFFD", "escaped backslash", "brackets"],
)
def test_whole_characters_and_brackets_in_text_are_served(send, method, written, read):
    status, answer = send(method, f'{{"args":{{"item":"{written}"}}}}'.encode())
    assert (status, answer) == (200, {"ok": True, "result": read})


def test_names_that_only_look_alike_are_different(send):
    names = {"k": 1, "K": 2, "é": 3, "é": 4}
    status, answer = send("names", json.dumps({"args": {"value": names}}).encode())
    assert (status, answer) == (200, {"ok": True, "result": names})


TYPED = {"tree": Tree, "record": TreeRecord, "own": OwnInit, "anything": Any}


def _argument(method: str) -> str:
    return "value" if method == "anything" else "tree"


@pytest.mark.parametrize("method", TYPED)
@pytest.mark.parametrize("levels", [255, 256, 257])
def test_a_request_nests_as_deep_as_the_rule_allows(send, shelf, method, levels):
    # The answer is shallow: how deep a result may be is the next test's.
    shelf.answer = lambda: {} if method == "anything" else TYPED[method]()
    request = {"args": {_argument(method): objects(levels - 2)}}
    assert depth_of(request) == levels
    status, answer = send(method, json.dumps(request).encode())
    if levels <= 256:
        assert status == 200, answer
        assert shelf.calls == 1
    else:
        assert (status, answer["error"]["code"], shelf.calls) == (400, "bad-request", 0)


@pytest.mark.parametrize("method", TYPED)
@pytest.mark.parametrize("levels", [255, 256, 257])
def test_a_result_nests_as_deep_as_the_rule_allows(send, shelf, capfd, method, levels):
    result = _codec.from_wire_json(objects(levels - 1), TYPED[method])
    shelf.answer = lambda: result
    status, answer = send(method, json.dumps({"args": {_argument(method): {}}}).encode())
    if levels <= 256:
        assert status == 200, answer
        assert depth_of(answer) == levels
    else:
        assert (status, answer["error"]["code"]) == (500, "internal")
        assert "nest more than 256 deep" in capfd.readouterr().err


def _raise(error: Exception) -> Callable[[], Any]:
    def answer() -> Any:
        raise error

    return answer


def _give(value: Any) -> Callable[[], Any]:
    return lambda: value


UNSENDABLE = {
    "half a pair in a result": _give(f"a{HALF}"),
    "two halves in a result": _give(HALF + OTHER_HALF),
    "half a pair in a name": _give({HALF: 1}),
    "a name that is not text": _give({1: "a", "1": "b"}),
    "a result that cannot be read": lambda: Unreadable(),
    "a result that contains itself": _give(_self_containing()["a list, untyped"][0]),
    "half a pair in a code": _raise(RpcRemoteError(f"Odd{HALF}", "m")),
    "half a pair in a message": _raise(RpcRemoteError("Odd", HALF)),
    "half a pair in details": _raise(RpcRemoteError("Odd", "m", details=[{"n": HALF}])),
    "half a pair in a name of details": _raise(RpcRemoteError("Odd", "m", details={HALF: 1})),
    "details with a name that is not text": _raise(
        RpcRemoteError("Odd", "m", details={1: "a", "1": "b"})
    ),
    "details 257 deep": _raise(RpcRemoteError("Odd", "m", details=arrays(255))),
    "half a pair in a declared error's message": _raise(Heavy(HALF)),
    "half a pair in declared details": _raise(Heavy("m", details={"note": HALF})),
    "half a pair in an exception's message": _raise(ValueError(HALF)),
}


@pytest.mark.parametrize("case", UNSENDABLE)
def test_what_a_provider_cannot_send_is_a_complete_internal_error(send, shelf, capfd, case):
    shelf.answer = UNSENDABLE[case]
    status, answer = send("fail", b'{"args":{"how":"x"}}')
    assert (status, answer["ok"], answer["error"]["code"]) == (500, False, "internal")
    assert set(answer["error"]) == {"code", "message"}
    assert "�" not in answer["error"]["message"]
    reported = capfd.readouterr().err
    assert "BadArgumentError" in reported or "NestingError" in reported
    assert shelf.calls == 1


@pytest.mark.parametrize("levels", [255, 256])
def test_error_details_nest_as_deep_as_the_rule_allows(send, shelf, levels):
    shelf.answer = _raise(RpcRemoteError("Odd", "m", details=arrays(levels - 2)))
    status, answer = send("fail", b'{"args":{"how":"x"}}')
    assert status == 200, answer
    assert depth_of(answer) == levels


# --------------------------------------------------------------------------- #
# Values that are lost, or read again, before they are checked
# --------------------------------------------------------------------------- #


class Serialized:
    """A type of the author's own that Pydantic writes with ``dump``."""

    def __init__(self, dump: Callable[[], Any]) -> None:
        self.dump = dump

    @classmethod
    def __get_pydantic_core_schema__(cls, source: Any, handler: Any) -> Any:
        return core_schema.no_info_plain_validator_function(
            lambda value: value,
            serialization=core_schema.plain_serializer_function_ser_schema(lambda v: v.dump()),
        )


class Reading(BaseModel):
    number: float | None = 0.0
    other: Any = 0


class Strings(Reading, ser_json_inf_nan="strings"): ...


class Constants(Reading, ser_json_inf_nan="constants"): ...


@dataclass
class Note:
    text: str | None = None


class Wrapped:
    """A type of the author's own whose serializer wraps Pydantic's for ``inner``."""

    inner: Any = Any

    def __init__(self, given: Any) -> None:
        self.given = given

    @classmethod
    def __get_pydantic_core_schema__(cls, source: Any, handler: Any) -> Any:
        inner = handler(cls.inner)
        return core_schema.no_info_after_validator_function(
            cls,
            inner,
            serialization=core_schema.wrap_serializer_function_ser_schema(
                lambda value, write: write(value.given), schema=inner
            ),
        )


class WrappedModel(Wrapped):
    inner = Reading


class WrappedDataclass(Wrapped):
    inner = Note


def _encode(value: Any, hint: Any = Any) -> Any:
    return json.loads(_jsontext.write(_codec.to_wire_json(value, "v", hint=hint)))


NAN = float("nan")

HIDDEN = {
    "an integer and its text as names": ({1: "a", "1": "b"}, "v: the name '1' is given more"),
    "true and its text": ([{"a": {True: 1, "true": 2}}], r"v\[0\].a: the name 'true' is given more"),
    "nothing and its text": ({None: 1, "None": 2}, "v: the name 'None' is given more"),
    "NaN": (NAN, "v: non-finite"),
    "infinity inside": ({"a": [-float("inf")]}, r"v\['a'\]\[0\]: non-finite"),
    "NaN in a model set to write it": (Constants(number=NAN), "number'\\]: non-finite"),
    "an integer past the safe range": ([2**53 + 1], r"v\[0\]: integer 9007199254740993 outside"),
    "an integer past 64 bits": (2**70, "v: integer"),
    "an integer of 5000 digits": (10**5000, "v: "),
    "two halves": (HALF + OTHER_HALF, "surrogates not allowed"),
    "two halves in a name": ({HALF + OTHER_HALF: 1}, "surrogates not allowed"),
}


@pytest.mark.parametrize("case", HIDDEN)
def test_what_pydantic_would_change_is_refused(case):
    given, reason = HIDDEN[case]
    with pytest.raises(BadArgumentError, match=reason):
        _encode(Serialized(lambda: given))


def test_an_author_s_serializer_runs_once_and_is_sent_as_it_is():
    runs: list[int] = []

    def dump() -> Any:
        runs.append(1)
        return {"note": None, "list": [1.5, True, None], "max": 2**53 - 1, 7: Reading(other="x").number}

    expected = {"note": None, "list": [1.5, True, None], "max": 2**53 - 1, "7": 0.0}
    assert _encode(Serialized(dump)) == expected
    assert _encode(Serialized(dump), Serialized | None) == expected
    assert len(runs) == 2


NOTHING = {
    "nothing at all": (lambda: Serialized(lambda: None), None),
    "a plain function": (lambda: Serialized(lambda: {"note": None}), {"note": None}),
    "a plain function giving a model": (
        lambda: Serialized(lambda: [Reading(number=None)]),
        [{"number": None, "other": 0}],
    ),
    "a plain function giving a dataclass": (lambda: Serialized(Note), {"text": None}),
    "a plain function giving an iterator": (lambda: Serialized(lambda: iter([1, None])), [1, None]),
    "a wrap function": (lambda: Wrapped({"note": [None]}), {"note": [None]}),
    "a wrap function round a model": (
        lambda: WrappedModel(Reading(other=None)),
        {"number": 0.0, "other": None},
    ),
    "a wrap function round a dataclass": (lambda: WrappedDataclass(Note()), {"text": None}),
}


@pytest.mark.parametrize("case", NOTHING)
def test_none_in_a_type_of_the_author_s_own_is_null(case):
    make, expected = NOTHING[case]
    before = TypeAdapter(type(make())).dump_python(make(), mode="json")
    assert _encode(make()) == before == expected


def test_a_model_a_serializer_returns_writes_nan_by_its_own_setting():
    def sent(model: Any) -> Any:
        return _encode(Serialized(lambda: model))

    assert sent(Reading(number=NAN, other=NAN)) == {"number": None, "other": None}
    assert sent(Strings(number=NAN, other=NAN)) == {"number": "NaN", "other": "NaN"}
    # Pydantic gives the setting of the type around it to a model whose schema
    # that type takes in, whatever the model's own is.
    for model in (Reading, Strings):
        with pytest.raises(BadArgumentError, match="non-finite"):
            _encode(WrappedModel(model(number=NAN)))


@pytest.mark.parametrize("model", [Reading, Strings, Constants])
@pytest.mark.parametrize("field", ["number", "other"])
def test_nan_in_a_model_of_its_own_is_refused(model, field):
    for hint in (Any, model):
        with pytest.raises(BadArgumentError, match=f"v.{field}: non-finite"):
            _encode(model(**{field: NAN}), hint)


def test_a_serializer_is_not_asked_again_after_it_was_refused():
    given = iter([{1: "a", "1": "b"}, {}])
    with pytest.raises(BadArgumentError, match="given more than once"):
        _encode(Serialized(lambda: next(given)), Serialized | str | Any)
    assert next(given) == {}


@pytest.mark.parametrize("hint", [Serialized | None, Serialized | str | Any])
@pytest.mark.parametrize("first", ["surrogate", "too deep", "exception"])
def test_a_failed_serializer_is_not_retried_in_a_union(hint, first):
    calls = []

    def dump() -> Any:
        calls.append(1)
        if len(calls) > 1:
            return "second"
        if first == "surrogate":
            return HALF
        if first == "too deep":
            return arrays(257)
        raise ValueError("cannot encode")

    with pytest.raises(BadArgumentError):
        _encode(Serialized(dump), hint)
    assert len(calls) == 1


@dataclass
class AmountRecord:
    amount: int


class AmountModel(BaseModel):
    amount: int


class GenericAmount[T](BaseModel):
    amount: T


class AmountTuple(NamedTuple):
    amount: int


class AmountMap(TypedDict):
    amount: int


def _changing_amount():
    yield 2**53
    yield 234


@pytest.mark.parametrize(
    ("value", "name"),
    [
        (AmountRecord(0), "amount"),
        (AmountModel(amount=0), "amount"),
        (GenericAmount(amount=0), "amount"),
        (RootModel[int](0), "root"),
        (AmountTuple(0), "amount"),
    ],
)
def test_union_uses_the_same_field_value_for_each_attempt(monkeypatch, value, name):
    amounts = _changing_amount()
    cls = type(value)
    get = cls.__getattribute__

    def read(self, field):
        return next(amounts) if self is value and field == name else get(self, field)

    monkeypatch.setattr(cls, "__getattribute__", read)
    with pytest.raises(BadArgumentError):
        hint = GenericAmount[int] if cls is GenericAmount else cls
        _encode(value, hint | None)
    assert next(amounts) == 234


def test_union_uses_the_same_typed_dict_entry_for_each_attempt():
    amounts = _changing_amount()

    class Given(dict):
        def __getitem__(self, name):
            return next(amounts)

    with pytest.raises(BadArgumentError):
        _encode(Given(amount=0), AmountMap | None)
    assert next(amounts) == 234


class OptionalAmount(TypedDict, total=False):
    amount: int


@pytest.mark.parametrize("hint", [AmountMap, OptionalAmount | None])
def test_a_field_cannot_disappear_between_checking_and_writing(hint):
    class Intermittent(dict):
        checks = 0

        def __contains__(self, name):
            self.checks += 1
            return self.checks == 1

    # The declared key is present, including on a second attempt at projection.
    bad = Intermittent(amount=2**53)
    with pytest.raises(BadArgumentError):
        _encode(bad, hint)
    assert bad.checks == 1
    good = Intermittent(amount=234)
    assert _encode(good, hint) == {"amount": 234}
    assert good.checks == 1


@pytest.mark.parametrize("fallback", [Any, dict[str, int | str]])
@pytest.mark.parametrize("given", [2**53, "pending"])
def test_map_fallback_keeps_the_typed_dict_value(fallback, given):
    calls = []

    class Computed(dict):
        def __getitem__(self, name):
            calls.append(name)
            return given

    value = Computed(amount=234)
    hint = AmountMap | fallback
    if given == "pending":
        assert _encode(value, hint) == {"amount": "pending"}
    else:
        with pytest.raises(BadArgumentError):
            _encode(value, hint)
    assert calls == ["amount"]


@pytest.mark.parametrize("fallback", [Any, tuple[int | str]])
@pytest.mark.parametrize("given", [2**53, "pending"])
def test_array_fallback_keeps_the_named_tuple_value(fallback, given):
    calls = []

    class Computed(AmountTuple):
        @property
        def amount(self):
            calls.append("amount")
            return given

    value = Computed(234)
    hint = Computed | fallback
    if given == "pending":
        assert _encode(value, hint) == ["pending"]
    else:
        with pytest.raises(BadArgumentError):
            _encode(value, hint)
    assert calls == ["amount"]


class TextAmount(TypedDict):
    amount: str


class TextAmountTuple(NamedTuple):
    amount: str


@pytest.mark.parametrize("use_mapping", [True, False])
def test_generic_container_first_also_supplies_the_value_for_later_attempts(use_mapping):
    class ComputedMap(dict):
        def __getitem__(self, name):
            return "pending"

    class ComputedTuple(TextAmountTuple):
        @property
        def amount(self):
            return "pending"

    # The generic branch saw an integer. A later match cannot substitute text.
    with pytest.raises(BadArgumentError):
        if use_mapping:
            _encode(ComputedMap(amount=234), dict[str, bool] | TextAmount)
        else:
            _encode(ComputedTuple(234), tuple[bool] | ComputedTuple)


EAST = timezone(timedelta(hours=5, minutes=30))


@pytest.mark.parametrize(
    "value, text",
    [
        (UUID(int=1), "00000000-0000-0000-0000-000000000001"),
        (datetime(2020, 1, 2, 3, 4, 5, 6, EAST), "2020-01-02T03:04:05.000006+05:30"),
        (datetime(2020, 1, 2, tzinfo=UTC), "2020-01-02T00:00:00Z"),
        (date(2020, 1, 2), "2020-01-02"),
        (clock(3, 4, 5), "03:04:05"),
        (timedelta(days=400, seconds=3.5), "P1Y35DT3.5S"),
        (Path("/dev/null"), "/dev/null"),
        (Decimal("0.10000000000000000000001"), "0.10000000000000000000001"),
        (Decimal("NaN"), "NaN"),
        (Fraction(1, 3), "1/3"),
        (ip_address("::1"), "::1"),
        (re.compile("a.b"), "a.b"),
        (SecretStr("x"), "**********"),
    ],
    ids=lambda value: type(value).__name__,
)
def test_types_pydantic_writes_as_text_keep_their_form(value, text):
    before = TypeAdapter(type(value)).dump_python(value, mode="json")
    assert _encode(value) == _encode(value, type(value)) == before == text


class OnceDict(dict):
    """Gives ``entries`` the first time it is read, and nothing after that."""

    def __init__(self, *entries: Any) -> None:
        super().__init__(entries)
        self.entries = iter(entries)

    def items(self) -> Any:
        return self.entries

    def __iter__(self) -> Any:
        return (name for name, _ in self.entries)


def _once(kind: type) -> Any:
    class Once(kind):
        def __new__(cls, held: Any, given: Any) -> Any:
            return super().__new__(cls, held)

        def __init__(self, held: Any, given: Any) -> None:
            if kind not in (tuple, frozenset):
                super().__init__(held)
            self.given = iter(given)

        def __iter__(self) -> Any:
            return self.given

    return Once


class Numbers(TypedDict):
    a: int


class Texts(TypedDict):
    a: str
    b: str


@pytest.mark.parametrize(
    "hint",
    [
        dict[str, int] | dict[str, str],
        dict[str, int] | Numbers | Texts,
        Numbers | Texts,
        dict[str, int] | Any,
    ],
)
def test_a_dict_that_gives_its_entries_once_is_whole_in_a_union(hint):
    entries = {"a": "x", "b": "y"}
    assert _encode(OnceDict(*entries.items()), hint) == entries
    nested = list[dict[str, int] | list[int]] | list[hint]
    assert _encode([OnceDict(*entries.items())], nested) == [entries]


@pytest.mark.parametrize("hint", [Any, dict[str, int], Numbers, dict[str, str] | Numbers | Any])
def test_a_name_a_dict_gives_twice_is_refused(hint):
    with pytest.raises(BadArgumentError, match=r"v\['a'\]: the name is given more than once"):
        _encode(OnceDict(("a", 1), ("a", 2)), hint)


@pytest.mark.parametrize("kind", [list, tuple, set, frozenset, collections.deque])
def test_an_array_that_gives_its_items_once_is_whole_in_a_union(kind):
    value = _once(kind)([1], [1, "b", "c"])
    with pytest.raises(BadArgumentError):
        _encode(value, kind[int] if kind is not tuple else tuple[int, ...])
    hint = tuple[int, ...] | tuple[int | str, ...] if kind is tuple else kind[int] | kind[int | str]
    assert _encode(_once(kind)([1], [1, "b", "c"]), hint) == [1, "b", "c"]


@pytest.mark.parametrize("kind", [list, tuple])
@pytest.mark.parametrize("given", [[1], [1, 2, 3]])
def test_the_length_of_a_tuple_is_that_of_what_it_gives(kind, given):
    with pytest.raises(BadArgumentError, match=f"expected tuple of length 2, got {len(given)}"):
        _encode(_once(kind)([1, 2], given), tuple[int, int])
    assert _encode(_once(kind)(given, [1, 2]), tuple[int, int]) == [1, 2]


class Shifting(RpcRemoteError):
    """Gives each attribute's next value each time it is read."""

    def __init__(self, **given: list[Any]) -> None:
        self.given = {"code": ["C"], "message": ["m"], "details": [None], "has_details": [False]} | given


def _next_of(name: str) -> property:
    def read(self: Shifting) -> Any:
        values = self.given[name]
        assert values, f"{name} is read again"
        return values.pop(0)

    return property(read, lambda self, value: None)


for _name in ("code", "message", "details", "has_details"):
    setattr(Shifting, _name, _next_of(_name))


class ShiftingDeclared(Heavy):
    details = _next_of("details")

    def __init__(self) -> None:
        self.given = {"details": [{"note": "x"}]}
        super().__init__("m")


def test_each_part_of_an_error_is_read_once(send, shelf):
    shelf.answer = _raise(Shifting(details=[{"a": 1}], has_details=[True]))
    status, answer = send("fail", b'{"args":{"how":"x"}}')
    assert (status, answer["error"]) == (200, {"code": "C", "message": "m", "details": {"a": 1}})


def test_unprintable_failure_reading_error_details_still_gives_an_answer(send, shelf, capfd):
    class FailingDetails(Shifting):
        @property
        def details(self) -> Any:
            raise Unprintable

    shelf.answer = _raise(FailingDetails(has_details=[True]))
    status, answer = send("fail", b'{"args":{"how":"x"}}')
    assert (status, answer["ok"], answer["error"]["code"]) == (500, False, "internal")
    assert set(answer["error"]) == {"code", "message"}
    assert "Unprintable" in capfd.readouterr().err
    assert shelf.calls == 1


def test_the_details_of_a_declared_error_are_read_once():
    assert _interface.wire_details(ShiftingDeclared()) == ({"note": "x"}, True)


# --------------------------------------------------------------------------- #
# The caller
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("levels", [255, 256])
@pytest.mark.parametrize("little_stack", [False, True])
def test_a_call_carries_a_deep_value_both_ways(listening, levels, little_stack):
    peer = client(Shelf, url=listening)
    wire = objects(levels - 2)
    values = {m: _codec.from_wire_json(wire, hint) for m, hint in TYPED.items()}

    def calls() -> None:
        for method, value in values.items():
            result = getattr(peer, method)(value)
            if asyncio.iscoroutine(result):
                result = asyncio.run(result)
            assert depth_of(_codec.to_wire_json(result)) == levels - 2

    if little_stack:
        with_little_stack_left(calls, left=150)
    else:
        calls()


class Unreadable(list):
    def __iter__(self) -> Any:
        raise Unprintable


class Unprintable(Exception):
    def __str__(self) -> str:
        raise RuntimeError("no text")


CANNOT_CARRY = {
    "an integer of 5000 digits": ("anything", "value", _give(10**5000)),
    "a type Pydantic has no schema for": ("anything", "value", _give(object())),
    "a serializer that fails": ("anything", "value", _give(Serialized(lambda: 1 // 0))),
    "a serializer that nests too deep": ("anything", "value", _give(Serialized(lambda: arrays(300)))),
    "a serializer that gives half a pair": ("anything", "value", _give(Serialized(lambda: HALF))),
    "a list that cannot be read": ("anything", "value", _give(Unreadable())),
    "half a pair": ("put", "item", _give(f"a{HALF}")),
    "two halves": ("put", "item", _give(HALF + OTHER_HALF)),
    "async, half a pair": ("put_async", "item", _give(OTHER_HALF)),
    "half a pair in a name": ("names", "value", _give({HALF: 1})),
    "a name that is not text": ("names", "value", _give({1: 1, "1": 2})),
    "untyped, half a pair in a name": ("anything", "value", _give([{HALF: 1}])),
    "untyped, a name that is not text": ("anything", "value", _give([{1: 1, "1": 2}])),
    "untyped, a path that is not text": ("anything", "value", _give(Path("a\udcff"))),
    "257 levels": ("tree", "tree", lambda: _codec.from_wire_json(objects(255), Tree)),
    "untyped, 257 levels": ("anything", "value", _give(arrays(255))),
}


@pytest.mark.parametrize("over", ["http", "function"])
@pytest.mark.parametrize("case", CANNOT_CARRY)
def test_arguments_no_request_can_carry_are_refused_before_sending(shelf, monkeypatch, case, over):
    method, name, make = CANNOT_CARRY[case]
    sent: list[Any] = []
    monkeypatch.setattr(_proxy, "_open_request", lambda *a, **k: sent.append(a))
    if over == "http":
        call = getattr(client(Shelf, url="http://127.0.0.1:1"), method)
    else:
        pytest.importorskip("botocore")
        address = "https://abc.lambda-url.us-east-1.on.aws/"
        call = _proxy._make_lambda_dispatcher(Shelf, method, address)
    with pytest.raises(RpcContractError) as refused:
        result = call(**{name: make()})
        if asyncio.iscoroutine(result):
            asyncio.run(result)
    assert (refused.value.status, refused.value.code) == (0, "bad-argument")
    assert sent == [] and shelf.calls == 0


@pytest.fixture
def scripted(shelf):
    """A server that gives one scripted answer and counts its requests, and its caller."""

    class Scripted(BaseHTTPRequestHandler):
        status = 200
        answer = b""
        requests = 0

        def do_POST(self) -> None:  # noqa: N802
            self.rfile.read(int(self.headers["Content-Length"]))
            type(self).requests += 1
            self.send_response(self.status)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Caravan-Rpc-Version", "2")
            self.send_header("Content-Length", str(len(self.answer)))
            self.end_headers()
            self.wfile.write(self.answer)

        def log_message(self, *args: Any) -> None: ...

    with ThreadingHTTPServer(("127.0.0.1", 0), Scripted) as httpd:
        thread = threading.Thread(target=httpd.serve_forever)
        thread.start()
        try:
            yield Scripted, client(Shelf, url=f"http://127.0.0.1:{httpd.server_port}")
        finally:
            httpd.shutdown()
            thread.join()


UNUSABLE = {
    "ok twice": '{"ok":true,"ok":true,"result":"x"}',
    "result twice": '{"ok":true,"result":"x","result":"x"}',
    "code twice": r'{"ok":false,"error":{"code":"A","message":"m","\u0063ode":"A"}}',
    "a name twice in a result": '{"ok":true,"result":{"a":1,"a":1}}',
    "a name twice in details": '{"ok":false,"error":{"code":"A","message":"m","details":[{"n":1,"n":1}]}}',
    "half a pair in a result": r'{"ok":true,"result":"a\ud800"}',
    "half a pair in capitals": r'{"ok":true,"result":"\uD800"}',
    "half a pair in a code": r'{"ok":false,"error":{"code":"\ud800","message":"m"}}',
    "half a pair in a message": r'{"ok":false,"error":{"code":"A","message":"\udc00\ud800"}}',
    "half a pair in details": r'{"ok":false,"error":{"code":"A","message":"m","details":["\udfff"]}}',
    "a result of 4301 digits": f'{{"ok":true,"result":{LONG}}}',
    "257 levels in a result": f'{{"ok":true,"result":{"[" * 256}{"]" * 256}}}',
    "257 levels in details": '{"ok":false,"error":{"code":"A","message":"m","details":'
    f'{"[" * 255}{"]" * 255}}}}}',
}


@pytest.mark.parametrize("method", ["anything", "put_async"])
@pytest.mark.parametrize("case", UNUSABLE)
def test_an_answer_that_breaks_a_rule_is_a_transport_error(scripted, shelf, case, method):
    server, peer = scripted
    server.answer = UNUSABLE[case].encode()
    with pytest.raises(RpcTransportError) as failed:
        result = getattr(peer, method)("x")
        if asyncio.iscoroutine(result):
            asyncio.run(result)
    assert failed.value.status == 200
    assert (server.requests, shelf.calls) == (1, 0)


@pytest.mark.parametrize("levels", [255, 256])
def test_an_answer_nests_as_deep_as_the_rule_allows(scripted, levels):
    server, peer = scripted
    server.answer = json.dumps({"ok": True, "result": objects(levels - 1)}).encode()
    for method in ("tree", "own", "anything"):
        result = getattr(peer, method)({} if method == "anything" else TYPED[method]())
        assert depth_of(_codec.to_wire_json(result)) == levels - 1
    record = asyncio.run(peer.record(TreeRecord()))
    assert depth_of(_codec.to_wire_json(record)) == levels - 1

    details = arrays(levels - 2)
    answer = {"ok": False, "error": {"code": "Odd", "message": "m", "details": details}}
    server.answer = json.dumps(answer).encode()
    with pytest.raises(RpcRemoteError) as remote:
        peer.anything(1)
    assert remote.value.details == details


@pytest.mark.parametrize("status", [400, 503])
@pytest.mark.parametrize(
    "answer",
    [
        rb'{"ok":false,"error":{"code":"bad-request","message":"a\ud800"}}',
        b'{"ok":false,"error":{"code":"bad-request","message":"a","message":"a"}}',
        b"\xff\xfe",
    ],
    ids=["half a pair", "a name twice", "not UTF-8"],
)
def test_the_status_decides_when_the_body_cannot_be_used(scripted, status, answer):
    server, peer = scripted
    server.status, server.answer = status, answer
    with pytest.raises(RpcContractError if status == 400 else RpcTransportError) as failed:
        peer.put("x")
    assert (failed.value.status, failed.value.code) == (status, "")
    assert all(part not in str(failed.value) for part in (HALF, "�", "ud800"))
    assert server.requests == 1


# --------------------------------------------------------------------------- #
# When no thread can start
# --------------------------------------------------------------------------- #

NESTED = "caravan-nested-value"


@pytest.fixture
def no_more_threads(monkeypatch):
    """``stop(name, after)``: threads whose name starts so fail to start, but the first few."""
    real = threading.Thread.start

    def stop(name: str, after: int = 0) -> None:
        started: list[str] = []

        def start(self: threading.Thread) -> None:
            if self.name.startswith(name):
                if len(started) >= after:
                    raise RuntimeError("can't start new thread")
                started.append(self.name)
            real(self)

        monkeypatch.setattr(threading.Thread, "start", start)

    yield stop
    monkeypatch.undo()
    deadline = time.monotonic() + 10
    while any(t.name == NESTED for t in threading.enumerate()):
        assert time.monotonic() < deadline, "a thread was left behind"
        time.sleep(0.01)


@pytest.mark.parametrize("after", [0, 1, 4])
@pytest.mark.parametrize("method", ["tree", "record", "own"])
def test_a_provider_without_threads_answers_and_reports(
    send, shelf, capfd, no_more_threads, method, after
):
    body = json.dumps({"args": {"tree": objects(254)}}).encode()
    no_more_threads(NESTED, after)
    status, answer = send(method, body)
    assert (status, answer["error"]["code"], shelf.calls) == (500, "internal", 0)
    assert "no thread can be started" in answer["error"]["message"]
    assert "NoThreadError" in capfd.readouterr().err


@pytest.mark.parametrize("after", [0, 1, 4])
def test_a_caller_without_threads_raises_a_transport_error(scripted, no_more_threads, after):
    server, peer = scripted
    no_more_threads(NESTED, after)
    for answer in (
        {"ok": True, "result": objects(254)},
        {"ok": False, "error": {"code": "Dense", "message": "m", "details": objects(254)}},
    ):
        server.answer = json.dumps(answer).encode()
        with pytest.raises(RpcTransportError, match="no thread can be started") as failed:
            peer.tree(Tree())
        assert failed.value.status == 200
    assert server.requests == 2


def test_a_method_that_got_no_thread_is_not_run_later(shelf, capfd, no_more_threads):
    async def no_app(*args: Any) -> None: ...

    mounted = CaravanMount(no_app, _wire_server(), ("Shelf",))
    sent: list[Any] = []

    async def receive() -> Any:
        return {"type": "http.request", "body": b'{"args":{"item":"a"}}'}

    async def keep(message: Any) -> None:
        sent.append(message)

    scope = {
        "type": "http",
        "method": "POST",
        "path": "/_caravan/rpc/Shelf/put",
        "headers": [(k.lower().encode(), v.encode()) for k, v in HEADERS.items()],
    }

    async def requests() -> None:
        no_more_threads("asyncio_", 0)
        await mounted(scope, receive, keep)
        assert (sent[0]["status"], shelf.calls, mounted.handle.inflight) == (500, 0, 0)
        # The executor runs what it kept once it has a thread again.
        no_more_threads("no such name", 0)
        await mounted(scope, receive, keep)
        await asyncio.get_running_loop().shutdown_default_executor()

    asyncio.run(requests())
    assert (sent[2]["status"], shelf.calls, mounted.handle.inflight) == (200, 1, 0)
    assert "NoThreadError" in capfd.readouterr().err


def test_a_call_that_got_no_thread_is_not_sent(scripted, no_more_threads):
    server, peer = scripted
    server.answer = b'{"ok":true,"result":"x"}'

    async def calls() -> None:
        no_more_threads("asyncio_", 0)
        with pytest.raises(RpcTransportError) as failed:
            await peer.put_async("a")
        assert failed.value.status == 0
        no_more_threads("no such name", 0)
        assert await peer.put_async("b") == "x"

    asyncio.run(calls())
    assert server.requests == 1
    no_more_threads("Thread-", 0)  # the address lookup's
    with pytest.raises(RpcTransportError, match="no thread can be started") as failed:
        peer.put("c")
    assert failed.value.status == 0


class RepeatedAmounts(dict):
    """A map that offers both occurrences when the codec asks for its items."""

    def items(self):
        yield "amount", 1
        yield "amount", 2


def test_repeated_output_name_is_refused_locally(listening, shelf):
    caller = client(Shelf, url=listening)
    with pytest.raises(RpcContractError) as refused:
        caller.put(tags=RepeatedAmounts(amount=1))
    assert (refused.value.status, refused.value.code) == (0, "bad-argument")
    assert shelf.calls == 0


@pytest.mark.parametrize("details", [False, True])
def test_repeated_output_name_is_reported_by_provider(send, shelf, capfd, details):
    amounts = RepeatedAmounts(amount=1)
    shelf.answer = _raise(RpcRemoteError("Odd", "m", details=amounts)) if details else _give(amounts)
    status, answer = send("fail", b'{"args":{"how":"x"}}')
    assert (status, answer.get("ok"), answer.get("error", {}).get("code")) == (500, False, "internal"), answer
    assert "BadArgumentError" in capfd.readouterr().err
