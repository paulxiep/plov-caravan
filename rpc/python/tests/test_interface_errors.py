"""Declared errors on both sides of the wire (``wire/interface.md`` §6).

A provider method that raises an error it lists answers ``200``, ``ok:
false``, with the class name as ``code``, the author's message and the
encoded details; one it does not list is answered as any undeclared
exception. A caller receives the typed error only where the description
says so, and the generic :class:`RpcRemoteError` otherwise; a typed error is
also an ``RpcRemoteError``.
"""

from __future__ import annotations

import dataclasses
import json
import os
import threading
from http.server import ThreadingHTTPServer

import pytest
from interface_support import Stub, bare, only, package

from caravan_rpc import (
    RpcDeclaredError,
    RpcRemoteError,
    _registry,
    _resolve,
    _startup,
    client,
    provide,
    raises,
    wagon,
)
from caravan_rpc.serve import _make_handler

pkg = package()
DETAILS = {"field": "amount", "retryable": False}


class Older(pkg.Conformance):
    """A caller built before the errors were declared: it lists none."""

    def fail_logical(self, code: str, message: str) -> str: ...


class Unlisted(pkg.Conformance):
    """``ping`` raises a declared error it does not list."""


class UnlistedImpl(pkg.ConformanceImpl):
    def ping(self) -> None:
        raise pkg.LimitExceeded("over the limit")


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
def stub():
    peer = Stub()
    yield peer
    peer.close()


def _plan(cls: type, impl: object):
    only(cls)
    provide(cls, impl)
    plan = _startup.prepare(
        runtime="process",
        serve_args=_resolve.ServeArgs(interfaces=(cls.__name__,), port=9),
        classes=[cls],
    )
    plan.wire_server.set_ready(True)
    return plan


def _call(plan, method: str, args: dict, header: str = "Conformance@1.2.0") -> tuple[int, dict]:
    headers = {
        "X-Caravan-Rpc-Version": "2",
        "Content-Type": "application/json",
        "X-Caravan-Rpc-Interface": header,
    }
    body = json.dumps({"args": args}).encode()
    response = plan.wire_server.handle_request(
        "POST", f"/_caravan/rpc/Conformance/{method}", headers, lambda limit: (body, False)
    )
    return response.status, json.loads(response.body)


# --------------------------------------------------------------------------- #
# Provider
# --------------------------------------------------------------------------- #

PROVIDER = {
    "CardDeclined with details": (
        {"code": "CardDeclined", "message": "declined", "with_details": True},
        {"code": "CardDeclined", "message": "declined", "details": DETAILS},
    ),
    "CardDeclined without details": (
        {"code": "CardDeclined", "message": "declined"},
        {"code": "CardDeclined", "message": "declined"},
    ),
    "LimitExceeded": (
        {"code": "LimitExceeded", "message": "over"},
        {"code": "LimitExceeded", "message": "over"},
    ),
    "LimitExceeded with details, sent as a plain remote error": (
        {"code": "LimitExceeded", "message": "over", "with_details": True},
        {"code": "LimitExceeded", "message": "over", "details": DETAILS},
    ),
    "any other code": (
        {"code": "Teapot", "message": "short and stout"},
        {"code": "Teapot", "message": "short and stout"},
    ),
}


@pytest.mark.parametrize("args, error", list(PROVIDER.values()), ids=list(PROVIDER))
def test_provider_answers_a_declared_error(args: dict, error: dict) -> None:
    plan = _plan(pkg.Conformance, pkg.ConformanceImpl())
    assert _call(plan, "fail_logical", args) == (200, {"ok": False, "error": error})


def test_details_are_encoded_as_their_declared_type() -> None:
    import dataclasses

    @dataclasses.dataclass
    class MoreDetails(pkg.CardDeclinedDetails):
        internal: str = "not for the wire"

    class Detailed(pkg.ConformanceImpl):
        def fail_logical(self, code: str, message: str, with_details: bool = False) -> str:
            raise pkg.CardDeclined(message, details=MoreDetails("amount", False))

    plan = _plan(pkg.Conformance, Detailed())
    status, answer = _call(plan, "fail_logical", {"code": "CardDeclined", "message": "m"})
    assert answer == {"ok": False, "error": {"code": "CardDeclined", "message": "m", "details": DETAILS}}


def test_a_declared_error_the_method_does_not_list_is_answered_as_undeclared(capsys) -> None:
    cls = bare(Unlisted, "Conformance")
    plan = _plan(cls, UnlistedImpl())
    status, answer = _call(plan, "ping", {}, header="Conformance")
    assert status == 200
    assert answer == {"ok": False, "error": {"code": "LimitExceeded", "message": "LimitExceeded: over the limit"}}
    assert "Traceback" in capsys.readouterr().err

    class Undeclared(UnlistedImpl):
        def ping(self) -> None:
            raise ValueError("over the limit")

    provide(cls, Undeclared())
    assert _call(plan, "ping", {}, header="Conformance") == (
        200,
        {"ok": False, "error": {"code": "ValueError", "message": "over the limit"}},
    )


def test_a_declared_error_constructed_with_details_it_does_not_declare_is_refused() -> None:
    with pytest.raises(TypeError, match="LimitExceeded is declared without details"):
        pkg.LimitExceeded("over", details=DETAILS)
    error = pkg.CardDeclined("declined", details=pkg.CardDeclinedDetails("amount", False))
    assert isinstance(error, RpcRemoteError) and isinstance(error, RpcDeclaredError)
    assert (error.code, error.message, error.has_details) == ("CardDeclined", "declined", True)
    assert pkg.CardDeclined.details_type() is pkg.CardDeclinedDetails
    assert pkg.LimitExceeded.details_type() is None


# --------------------------------------------------------------------------- #
# Caller
# --------------------------------------------------------------------------- #

TYPED = "typed"
GENERIC = "generic"

CALLER = {
    "CardDeclined with details": (
        {"code": "CardDeclined", "message": "declined", "details": DETAILS},
        TYPED,
    ),
    "LimitExceeded without details": ({"code": "LimitExceeded", "message": "over"}, TYPED),
    "LimitExceeded with details null": ({"code": "LimitExceeded", "message": "over", "details": None}, TYPED),
    "CardDeclined without details": ({"code": "CardDeclined", "message": "declined"}, GENERIC),
    "CardDeclined with details null": ({"code": "CardDeclined", "message": "declined", "details": None}, GENERIC),
    "CardDeclined with details that do not decode": (
        {"code": "CardDeclined", "message": "declined", "details": {"field": 1, "retryable": False}},
        GENERIC,
    ),
    "CardDeclined with an unknown details field": (
        {"code": "CardDeclined", "message": "declined", "details": {**DETAILS, "extra": 1}},
        GENERIC,
    ),
    "LimitExceeded with details": ({"code": "LimitExceeded", "message": "over", "details": DETAILS}, GENERIC),
    "an unknown code": ({"code": "Teapot", "message": "short", "details": [1, 2]}, GENERIC),
}


@pytest.mark.parametrize("error, outcome", list(CALLER.values()), ids=list(CALLER))
def test_caller_receives_the_outcome_the_description_gives(stub, error: dict, outcome: str) -> None:
    only(pkg.Conformance)
    stub.answer = {"ok": False, "error": error}
    proxy = client(pkg.Conformance, url=stub.url)
    with pytest.raises(RpcRemoteError) as raised:
        proxy.fail_logical(error["code"], error["message"])
    received = raised.value
    assert (received.code, received.message) == (error["code"], error["message"])
    if outcome == TYPED:
        assert type(received) is getattr(pkg, error["code"])
        assert isinstance(received, RpcDeclaredError)
        if error.get("details") is None:
            assert received.details is None and not received.has_details
        else:
            assert received.details == pkg.CardDeclinedDetails(**error["details"]) and received.has_details
    else:
        assert type(received) is RpcRemoteError
        assert received.has_details == ("details" in error)
        assert received.details == error.get("details")


def test_a_declared_code_on_a_method_that_does_not_list_it_is_generic(stub) -> None:
    only(pkg.Conformance)
    stub.answer = {"ok": False, "error": {"code": "CardDeclined", "message": "declined", "details": DETAILS}}
    with pytest.raises(RpcRemoteError) as raised:
        client(pkg.Conformance, url=stub.url).ping()
    assert type(raised.value) is RpcRemoteError and raised.value.details == DETAILS


@pytest.mark.parametrize("code", ["CardDeclined", "LimitExceeded"])
def test_a_caller_that_lists_no_errors_gets_the_generic_error(stub, code: str) -> None:
    older = bare(Older, "Conformance")
    only(older)
    stub.answer = {"ok": False, "error": {"code": code, "message": "m", "details": DETAILS}}
    with pytest.raises(RpcRemoteError) as raised:
        client(older, url=stub.url).fail_logical(code, "m")
    assert type(raised.value) is RpcRemoteError and raised.value.details == DETAILS


def test_code_written_against_the_remote_error_keeps_working(stub) -> None:
    only(pkg.Conformance)
    stub.answer = {"ok": False, "error": {"code": "CardDeclined", "message": "declined", "details": DETAILS}}
    try:
        client(pkg.Conformance, url=stub.url).fail_logical("CardDeclined", "declined", with_details=True)
    except RpcRemoteError as error:
        assert error.code == "CardDeclined" and error.message == "declined"
        assert str(error) == "CardDeclined: declined"
    else:
        pytest.fail("no error raised")


# --------------------------------------------------------------------------- #
# Provider and caller together
# --------------------------------------------------------------------------- #

ROUND_TRIP = {
    "CardDeclined with details": ("CardDeclined", True, pkg.CardDeclined),
    "LimitExceeded without details": ("LimitExceeded", False, pkg.LimitExceeded),
    "CardDeclined without details": ("CardDeclined", False, RpcRemoteError),
    "LimitExceeded with details": ("LimitExceeded", True, RpcRemoteError),
    "an unknown code": ("Teapot", True, RpcRemoteError),
}


@pytest.mark.parametrize("code, with_details, expected", list(ROUND_TRIP.values()), ids=list(ROUND_TRIP))
def test_round_trip_through_the_real_provider(code: str, with_details: bool, expected: type) -> None:
    plan = _plan(pkg.Conformance, pkg.ConformanceImpl())
    server = ThreadingHTTPServer(("127.0.0.1", 0), _make_handler([pkg.Conformance], wire_server=plan.wire_server))
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        proxy = client(pkg.Conformance, url=f"http://127.0.0.1:{server.server_address[1]}")
        with pytest.raises(RpcRemoteError) as raised:
            proxy.fail_logical(code, "the caller's message", with_details=with_details)
    finally:
        server.shutdown()
        server.server_close()
    received = raised.value
    assert type(received) is expected
    assert (received.code, received.message) == (code, "the caller's message")
    if expected is pkg.CardDeclined:
        assert received.details == pkg.CardDeclinedDetails("amount", False)
    elif expected is RpcRemoteError:
        assert received.details == (DETAILS if with_details else None)


# --------------------------------------------------------------------------- #
# A declared error whose author defines its own allocator or initializer
# --------------------------------------------------------------------------- #


@dataclasses.dataclass
class SeatDetails:
    row: int


class SoldOut(RpcDeclaredError):
    def __new__(cls, message: str) -> SoldOut:
        return super().__new__(cls, message)


class SeatTaken(RpcDeclaredError[SeatDetails]):
    def __new__(cls, message: str, *, details: SeatDetails | None = None) -> SeatTaken:
        return super().__new__(cls, message)


class Closed(RpcDeclaredError[SeatDetails]):
    def __new__(cls, message: str, venue: str, *, details: SeatDetails | None = None) -> Closed:
        return super().__new__(cls, message)

    def __init__(self, message: str, venue: str, *, details: SeatDetails | None = None) -> None:
        self.venue = venue
        super().__init__(f"{venue}: {message}", details=details)


@wagon
class Tickets:
    @raises(SoldOut, SeatTaken, Closed)
    def buy(self, seat: int) -> None: ...


AUTHORED = {
    "an author-defined __new__": ("SoldOut", SoldOut, {"message": "none left"}, None),
    "an author-defined __new__ and typed details": (
        "SeatTaken",
        SeatTaken,
        {"message": "taken", "details": {"row": 4}},
        SeatDetails(4),
    ),
    "an author-defined __new__ and __init__ with required arguments": (
        "Closed",
        Closed,
        {"message": "shut", "details": {"row": 9}},
        SeatDetails(9),
    ),
}


@pytest.mark.parametrize("code, error_cls, error, details", list(AUTHORED.values()), ids=list(AUTHORED))
def test_a_declared_error_with_its_own_allocator_is_rebuilt_from_the_wire(
    stub, code: str, error_cls: type, error: dict, details: object
) -> None:
    only(Tickets)
    stub.answer = {"ok": False, "error": {"code": code, **error}}
    proxy = client(Tickets, url=stub.url)
    with pytest.raises(error_cls) as raised:
        proxy.buy(1)
    received = raised.value
    assert type(received) is error_cls and isinstance(received, RpcDeclaredError)
    assert (received.code, received.message) == (code, error["message"])
    assert received.details == details and received.has_details == (details is not None)
    assert str(received) == f"{code}: {error['message']}"
    assert not hasattr(received, "venue")  # the author's initializer did not run
