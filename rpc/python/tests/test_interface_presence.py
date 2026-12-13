"""The three states of a struct field, through the real codec, provider and caller.

``x: str | None`` is required and may be null; ``y: str | None = None``
(``TypedDict``: ``NotRequired[str | None]``) may be left out, and absent means
null; ``z: str`` is required and never null. On the wire absent and ``null``
are equivalent for ``y``; what application code receives is each struct
kind's native mapping: a Pydantic model and a dataclass hold ``None``, a
``TypedDict`` keeps the key absent.
"""

from __future__ import annotations

import dataclasses
import json
import os
import threading
from http.server import ThreadingHTTPServer
from typing import NotRequired, TypedDict

import pytest
from interface_support import Stub, described, names_word, only
from pydantic import BaseModel

from caravan_rpc import RpcTransportError, _registry, _resolve, _startup, client, provide
from caravan_rpc._description import write
from caravan_rpc._interface import export
from caravan_rpc.serve import _make_handler


class PM(BaseModel):
    x: str | None
    z: str
    y: str | None = None


@dataclasses.dataclass
class DC:
    x: str | None
    z: str
    y: str | None = None


class TD(TypedDict):
    x: str | None
    z: str
    y: NotRequired[str | None]


class Presence:
    def pm(self, a: PM) -> PM: ...
    def dc(self, a: DC) -> DC: ...
    def td(self, a: TD) -> TD: ...


class Echo:
    def __init__(self) -> None:
        self.received: list[object] = []

    def _echo(self, a: object) -> object:
        self.received.append(a)
        return a

    pm = dc = td = _echo


KINDS = {"pm": PM, "dc": DC, "td": TD}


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
def presence(tmp_path) -> type:
    """``Presence`` described at ``1.0.0`` by its own export."""
    path = tmp_path / "presence.interface.json"
    path.write_bytes(write(export(described(Presence, str(path), "Presence"), "1.0.0")))
    cls = described(Presence, str(path), "Presence")
    only(cls)
    return cls


def test_the_file_states_the_three_states(presence) -> None:
    description = export(presence, "1.0.0")
    for name in ("PM", "DC", "TD"):
        fields = {f.name: (f.required, f.schema.nullable) for f in description.types[name].fields}
        assert fields == {"x": (True, True), "y": (False, True), "z": (True, False)}


def _get(value: object, key: str) -> object:
    return value[key] if isinstance(value, dict) else getattr(value, key)


def _absent(value: object, key: str) -> bool:
    return isinstance(value, dict) and key not in value


ARGUMENTS = {
    "required nullable as null": ({"x": None, "z": "c"}, "x"),
    "omittable absent": ({"x": "a", "z": "c"}, "y"),
    "omittable as null": ({"x": "a", "z": "c", "y": None}, "y"),
}


@pytest.mark.parametrize("kind", list(KINDS))
@pytest.mark.parametrize("arg, field", list(ARGUMENTS.values()), ids=list(ARGUMENTS))
def test_provider_receives_the_native_mapping(presence, kind: str, arg: dict, field: str) -> None:
    echo = Echo()
    plan = _plan(presence, echo)
    status, answer = _call(plan, kind, {"a": arg})
    assert status == 200, answer
    received = echo.received[0]
    assert isinstance(received, KINDS[kind] if kind != "td" else dict)
    if kind == "td" and field not in arg:
        assert _absent(received, field)  # a TypedDict keeps the key absent
    else:
        assert _get(received, field) is None


@pytest.mark.parametrize("kind", list(KINDS))
def test_provider_refuses_a_required_nullable_field_left_out(presence, kind: str) -> None:
    plan = _plan(presence, Echo())
    status, answer = _call(plan, kind, {"a": {"z": "c", "y": "b"}})
    assert status == 400 and answer["error"]["code"] == "bad-argument"
    assert names_word(answer["error"]["message"], "x"), answer


def test_the_field_matcher_is_a_whole_word_match() -> None:
    # A substring test would find the field ``x`` inside any word holding an x.
    text = "a: 1 validation error for PM: expected a value"
    assert "x" in text and not names_word(text, "x")
    assert names_word("missing required field 'x'", "x") and names_word("PM\nx\n  Field required", "x")


# --------------------------------------------------------------------------- #
# A provider whose implementation returns a struct without a required field
# --------------------------------------------------------------------------- #


def _without(kind: str, field: str) -> object:
    """A value of ``kind`` lacking ``field``, made the only ways the struct kind allows.

    A ``TypedDict`` is a plain dict, so leaving out a key is ordinary code. A
    Pydantic model can only lack a field through ``model_construct``, which
    skips validation; a dataclass only when the attribute is deleted after
    construction. Neither arises from the class's own initializer.
    """
    full = {"x": None, "z": "c"}
    if kind == "td":
        return {k: v for k, v in full.items() if k != field}
    if kind == "pm":
        return PM.model_construct(**{k: v for k, v in full.items() if k != field})
    value = DC(**full)
    delattr(value, field)
    return value


class Broken:
    def __init__(self, field: str) -> None:
        self.field = field

    def pm(self, a: object) -> object:
        return _without("pm", self.field)

    def dc(self, a: object) -> object:
        return _without("dc", self.field)

    def td(self, a: object) -> object:
        return _without("td", self.field)


@pytest.mark.parametrize("kind", list(KINDS))
@pytest.mark.parametrize("field", ["x", "z"], ids=["required nullable", "required"])
def test_provider_refuses_its_own_result_without_a_required_field(presence, kind: str, field: str) -> None:
    plan = _plan(presence, Broken(field))
    status, answer = _call(plan, kind, {"a": {"x": "a", "z": "c"}})
    # The malformed result never goes out: the provider answers 500 internal
    # (wire-v2.md §3, an unserializable result), naming the missing field.
    assert status == 500 and answer["error"]["code"] == "internal", answer
    assert "result" not in answer
    assert answer["error"]["message"].startswith("encode result: ")
    assert names_word(answer["error"]["message"], field), answer


@pytest.mark.parametrize("kind", list(KINDS))
def test_caller_of_a_provider_with_a_malformed_result_gets_a_transport_error(presence, kind: str) -> None:
    plan = _plan(presence, Broken("x"))
    server = ThreadingHTTPServer(("127.0.0.1", 0), _make_handler([presence], wire_server=plan.wire_server))
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        with pytest.raises(RpcTransportError) as failed:
            getattr(client(presence, url=f"http://127.0.0.1:{server.server_address[1]}"), kind)(_argument(kind))
    finally:
        server.shutdown()
        server.server_close()
    assert failed.value.status == 500 and failed.value.code == "internal"


def _plan(cls: type, impl: object):
    provide(cls, impl)
    plan = _startup.prepare(
        runtime="process",
        serve_args=_resolve.ServeArgs(interfaces=("Presence",), port=9),
        classes=[cls],
    )
    plan.wire_server.set_ready(True)
    return plan


def _call(plan, method: str, args: dict) -> tuple[int, dict]:
    headers = {
        "X-Caravan-Rpc-Version": "2",
        "Content-Type": "application/json",
        "X-Caravan-Rpc-Interface": "Presence@1.0.0",
    }
    body = json.dumps({"args": args}).encode()
    response = plan.wire_server.handle_request(
        "POST", f"/_caravan/rpc/Presence/{method}", headers, lambda limit: (body, False)
    )
    return response.status, json.loads(response.body)


@pytest.fixture
def stub():
    peer = Stub()
    yield peer
    peer.close()


def _argument(kind: str) -> object:
    if kind == "td":
        return {"x": "a", "z": "c"}
    return KINDS[kind](x="a", z="c")


@pytest.mark.parametrize("kind", list(KINDS))
@pytest.mark.parametrize("result, field", list(ARGUMENTS.values()), ids=list(ARGUMENTS))
def test_caller_receives_the_native_mapping(presence, stub, kind: str, result: dict, field: str) -> None:
    stub.answer = {"ok": True, "result": result}
    received = getattr(client(presence, url=stub.url), kind)(_argument(kind))
    assert stub.requests[0]["headers"]["X-Caravan-Rpc-Interface"] == "Presence@1.0.0"
    assert isinstance(received, KINDS[kind] if kind != "td" else dict)
    if kind == "td" and field not in result:
        assert _absent(received, field)
    else:
        assert _get(received, field) is None


@pytest.mark.parametrize("kind", list(KINDS))
def test_caller_refuses_a_result_without_a_required_nullable_field(presence, stub, kind: str) -> None:
    stub.answer = {"ok": True, "result": {"z": "c", "y": "b"}}
    with pytest.raises(RpcTransportError, match="invalid result payload"):
        getattr(client(presence, url=stub.url), kind)(_argument(kind))


@pytest.mark.parametrize("kind", list(KINDS))
def test_this_sdks_writer_spells_an_empty_omittable_field_per_struct_kind(presence, stub, kind: str) -> None:
    # Documents this SDK's own choice of spelling, not a rule for callers: the
    # format makes absent and null equal for an omittable field, and every
    # reader here accepts both (test_provider_receives_the_native_mapping and
    # test_caller_receives_the_native_mapping cover both spellings for each
    # struct kind). A model and a dataclass hold None, so the writer sends
    # null; a TypedDict that holds no key sends none (README, "Fields that may
    # be left out").
    stub.answer = {"ok": True, "result": {"x": None, "z": "c"}}
    getattr(client(presence, url=stub.url), kind)(_argument(kind))
    sent = stub.requests[0]["body"]["args"]["a"]
    assert sent == ({"x": "a", "z": "c"} if kind == "td" else {"x": "a", "z": "c", "y": None})
