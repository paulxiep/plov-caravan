"""The interface identity on the wire.

* Step 5 answers: a described provider names its identity exactly once, as a
  token, and never repeats the caller's header; a bare provider keeps its
  answers, without the echo.
* The version grammar and its bound, header side.
* No body read before a Step 5 answer, at each server path's dispatch.
* The header a caller sends, per path and per hop, with and without a version.
* Checks 17 and 18: a description verdict refuses every serving entry and is a
  contract error on a caller.

A wagon's version is set through the registry here, as a description does.
"""

from __future__ import annotations

import asyncio
import json
import os
import string
import threading
from http.client import HTTPMessage
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from io import BytesIO
from unittest.mock import Mock, patch

import pytest

from caravan_rpc import (
    RpcContractError,
    StartupRefusal,
    _registry,
    _resolve,
    _startup,
    client,
    provide,
    run,
    serve,
    wagon,
)
from caravan_rpc._wire import AUTH_NONE, WireServer, check_interface_header, parse_version
from caravan_rpc.asgi import mount
from caravan_rpc.lambda_handler import make_lambda_handler
from caravan_rpc.serve import _make_handler


@wagon
class Billing:
    def ping(self) -> str: ...


@wagon
class Ledger:
    def record(self, text: str) -> str: ...


class BillingService:
    def ping(self) -> str:
        return "pong"


IDENTITY = "Billing@1.2.0"


@pytest.fixture(autouse=True)
def _clean(monkeypatch):
    _registry.clear()
    for key in list(os.environ):
        if key.startswith("CARAVAN_RPC_") or key == "PORT":
            monkeypatch.delenv(key, raising=False)
    yield
    _registry.clear()


# --------------------------------------------------------------------------- #
# The token rule the conformance kit applies to an interface-mismatch answer
# --------------------------------------------------------------------------- #

_IN_IDENTITY = frozenset(string.ascii_letters + string.digits + "@._-+")


def token_index(text: str, token: str) -> int:
    """First offset of ``token`` in ``text`` not inside a longer name or version."""
    start = 0
    while token:
        at = text.find(token, start)
        if at < 0:
            return -1
        end = at + len(token)
        if (at == 0 or text[at - 1] not in _IN_IDENTITY) and (
            end == len(text) or text[end] not in _IN_IDENTITY
        ):
            return at
        start = at + 1
    return -1


def token_count(text: str, token: str) -> int:
    count, rest = 0, text
    while (at := token_index(rest, token)) >= 0:
        count += 1
        rest = rest[at + len(token) :]
    return count


def echoes(message: str, header: str, named: str) -> bool:
    """Whether ``message`` repeats ``header`` as a token of its own, ``named`` taken out once."""
    at = token_index(message, named)
    rest = message if at < 0 else message[:at] + " " + message[at + len(named) :]
    return bool(header) and token_index(rest, header) >= 0


def test_token_matcher_bounds() -> None:
    assert token_count("serves Billing@1.2.0;", "Billing@1.2.0") == 1
    assert token_count("serves Billing@1.2.0.", "Billing@1.2.0") == 0
    assert token_count("serves Billing@1.2.0.1", "Billing@1.2.0") == 0
    assert token_count("xBilling@1.2.0", "Billing@1.2.0") == 0
    assert token_count("Billing@1.2.0;Billing@1.2.0", "Billing@1.2.0") == 2
    assert echoes("expected 'Billing', got 'Other'", "Other", "'Billing'")
    assert not echoes("provider serves Billing@1.2.0", "Billing", "Billing@1.2.0")


# --------------------------------------------------------------------------- #
# Step 5 answers, through the wire core with a body that counts reads
# --------------------------------------------------------------------------- #


class _Body:
    """A request body that counts each read the server makes of it."""

    def __init__(self, data: bytes = b'{"args":{}}') -> None:
        self.data = data
        self.reads = 0

    def __call__(self, limit: int) -> tuple[bytes, bool]:
        self.reads += 1
        return self.data, len(self.data) > limit


def _core(version: str | None, max_body_bytes: int = 4096) -> WireServer:
    server = WireServer(auth_mode=AUTH_NONE, max_body_bytes=max_body_bytes)
    server.register(Billing, version=version, impl=BillingService())
    return server


def _dispatch(server: WireServer, header: str | None, body: _Body | None = None):
    headers = {"X-Caravan-Rpc-Version": "2", "Content-Type": "application/json"}
    if header is not None:
        headers["X-Caravan-Rpc-Interface"] = header
    body = body or _Body()
    resp = server.handle_request("POST", "/_caravan/rpc/Billing/ping", headers, body)
    return resp.status, json.loads(resp.body), body.reads


DESCRIBED_MISMATCHES = {
    "missing": None,
    "empty": "",
    "bare": "Billing",
    "newer minor": "Billing@1.3.0",
    "other major": "Billing@2.0.0",
    "older major": "Billing@0.2.0",
    "two components": "Billing@1.2",
    "four components": "Billing@1.2.0.0",
    "leading zero": "Billing@01.2.0",
    "prerelease": "Billing@1.2.0-rc1",
    "build": "Billing@1.2.0+b1",
    "space": "Billing@ 1.2.0",
    "wrong name": "Other@1.2.0",
    "wrong name, case": "billing@1.2.0",
    "wrong name, bare": "Other",
    "patch above bound": "Billing@1.2.9007199254740992",
    "minor above bound": "Billing@1.9007199254740992.0",
    "seventeen digits": "Billing@1.2.10000000000000000",
    "five thousand digits": "Billing@1.2." + "9" * 5000,
    "identity repeated": "Billing@Billing@1.2.0",
    "empty version": "Billing@",
    "non-ASCII digit": "Billing@1.2.١",
    "prose word": "serves",
    "prose word, provider": "provider",
    "prose word, interface": "interface",
    "version alone": "1.2.0",
    "header name": "X-Caravan-Rpc-Interface",
}


@pytest.mark.parametrize("header", list(DESCRIBED_MISMATCHES.values()), ids=list(DESCRIBED_MISMATCHES))
def test_described_refusal_names_identity_once_and_never_echoes(header: str | None) -> None:
    status, answer, reads = _dispatch(_core("1.2.0"), header)
    assert status == 400 and answer["error"]["code"] == "interface-mismatch"
    message = answer["error"]["message"]
    assert token_count(message, IDENTITY) == 1, message
    assert not echoes(message, header or "", IDENTITY), message
    assert reads == 0


@pytest.mark.parametrize(
    "header",
    ["Billing@1.2.0", "Billing@1.1.0", "Billing@1.0.9", "Billing@1.2.7", "Billing@1.2.9007199254740991"],
)
def test_described_provider_serves_compatible_callers(header: str) -> None:
    status, answer, reads = _dispatch(_core("1.2.0"), header)
    assert (status, answer) == (200, {"ok": True, "result": "pong"})
    assert reads == 1


def test_provider_at_the_bound_serves_and_refuses_by_minor() -> None:
    top = "9007199254740991"
    server = _core(f"{top}.{top}.{top}")
    assert _dispatch(server, f"Billing@{top}.{top}.{top}")[0] == 200
    assert _dispatch(server, f"Billing@{top}.0.0")[0] == 200
    status, answer, _ = _dispatch(server, f"Billing@{top}.{top}.9007199254740992")
    assert status == 400
    assert token_count(answer["error"]["message"], f"Billing@{top}.{top}.{top}") == 1


def test_incompatible_answer_may_name_the_caller_version_alone() -> None:
    message = check_interface_header("Billing@1.3.0", "Billing", "1.2.0")
    assert message is not None
    assert token_count(message, "1.3.0") == 1
    assert not echoes(message, "Billing@1.3.0", IDENTITY)


# An undescribed provider keeps its long-standing wording, which quotes the
# caller's header; only a described provider's answer never repeats it.
BARE_ANSWERS = {
    None: "missing X-Caravan-Rpc-Interface header; expected Billing",
    "Billing@1.0.0": "interface mismatch: expected 'Billing', got 'Billing@1.0.0'",
    "Billing@": "interface mismatch: expected 'Billing', got 'Billing@'",
    "Different": "interface mismatch: expected 'Billing', got 'Different'",
    "expected": "interface mismatch: expected 'Billing', got 'expected'",
}


@pytest.mark.parametrize("header", list(BARE_ANSWERS))
def test_bare_provider_answers_in_its_long_standing_wording(header: str | None) -> None:
    status, answer, reads = _dispatch(_core(None), header)
    assert status == 400 and answer["error"]["code"] == "interface-mismatch"
    assert answer["error"]["message"] == BARE_ANSWERS[header]
    assert reads == 0


def test_bare_provider_serves_the_bare_name() -> None:
    assert _dispatch(_core(None), "Billing")[:2] == (200, {"ok": True, "result": "pong"})


def test_step5_answers_before_the_body_limit() -> None:
    body = _Body(b'{"args":{"pad":"' + b"x" * 64 + b'"}}')
    status, answer, reads = _dispatch(_core("1.2.0", max_body_bytes=16), "Billing@1.3.0", body)
    assert (status, answer["error"]["code"], reads) == (400, "interface-mismatch", 0)
    status, answer, _ = _dispatch(_core("1.2.0", max_body_bytes=16), IDENTITY, _Body(body.data))
    assert (status, answer["error"]["code"]) == (413, "payload-too-large")


# --------------------------------------------------------------------------- #
# The version grammar and its bound
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize(
    ("text", "parsed"),
    [
        ("0.0.0", (0, 0, 0)),
        ("1.2.9007199254740991", (1, 2, 9007199254740991)),
        ("9007199254740991.9007199254740991.9007199254740991", (9007199254740991,) * 3),
        ("1.2.9007199254740992", None),
        ("1.9007199254740992.0", None),
        ("9007199254740992.0.0", None),
        ("1.2.10000000000000000", None),
        ("1.2." + "9" * 5000, None),
        ("01.2.0", None),
        ("1.02.0", None),
        ("1.2.00", None),
        ("1.2", None),
        ("1.2.0.0", None),
        ("1.2.0-rc1", None),
        ("+1.2.0", None),
        ("1_0.2.0", None),
        ("1.2.0\n", None),
        (" 1.2.0", None),
        ("1.2.١", None),
        ("", None),
    ],
)
def test_version_grammar(text: str, parsed: tuple[int, int, int] | None) -> None:
    version = parse_version(text)
    assert (None if version is None else (version.major, version.minor, version.patch)) == parsed


def test_registry_version_follows_the_grammar() -> None:
    _registry.set_version(Billing, "1.2.9007199254740991")
    assert _registry.version_of(Billing) == "1.2.9007199254740991"
    assert _registry.identity_of(Billing) == "Billing@1.2.9007199254740991"
    with pytest.raises(ValueError, match="not M.n.p"):
        _registry.set_version(Billing, "1.2.9007199254740992")
    assert _registry.version_of(Billing) == "1.2.9007199254740991"
    _registry.set_version(Billing, None)
    assert _registry.identity_of(Billing) == "Billing"
    assert ("Billing", False, False, None) in _registry.known()


def test_wire_server_refuses_a_version_outside_the_grammar() -> None:
    with pytest.raises(ValueError, match="not M.n.p"):
        WireServer(auth_mode=AUTH_NONE).register(Billing, version="1.2")


# --------------------------------------------------------------------------- #
# Every serving entry registers the wagon's version
# --------------------------------------------------------------------------- #


def _provide_billing(monkeypatch, version: str | None) -> None:
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    provide(Billing, BillingService())
    _registry.set_version(Billing, version)


def _standalone_plan(monkeypatch, entry: str):
    if entry == "run":
        # ``run(main)`` resolves the role with no serving arguments.
        monkeypatch.setenv("CARAVAN_RPC_ROLE", "serve:Billing")
        return _startup.prepare(runtime="process", serve_args=None)
    # ``serve(Billing, port=...)`` and the serve command name the interface.
    args = _resolve.ServeArgs(interfaces=("Billing",), port=9)
    return _startup.prepare(runtime="process", serve_args=args, classes=[Billing])


def _ready_plan(monkeypatch, entry: str):
    # The listener reports ready after binding; no socket is opened here.
    plan = _standalone_plan(monkeypatch, entry)
    plan.wire_server.set_ready(True)
    return plan


class _Reader:
    """An HTTP request stream that counts each read the server makes of it."""

    def __init__(self, data: bytes) -> None:
        self._stream = BytesIO(data)
        self.reads = 0

    def read(self, *args):
        self.reads += 1
        return self._stream.read(*args)

    def read1(self, *args):
        self.reads += 1
        return self._stream.read1(*args)

    def readline(self, *args):
        self.reads += 1
        return self._stream.readline(*args)


def _standalone_dispatch(wire_server: WireServer, header: str | None):
    """One request through the standalone listener's handler; reads counted until the answer."""
    handler_cls = _make_handler([Billing], wire_server=wire_server)
    handler = Mock(spec=handler_cls)
    handler.path = "/_caravan/rpc/Billing/ping"
    handler.close_connection = False
    handler.wfile = BytesIO()
    handler.headers = HTTPMessage()
    handler.headers["X-Caravan-Rpc-Version"] = "2"
    if header is not None:
        handler.headers["X-Caravan-Rpc-Interface"] = header
    handler.headers["Content-Type"] = "application/json"
    data = b'{"args":{}}'
    handler.headers["Content-Length"] = str(len(data))
    handler.rfile = _Reader(data)
    handler.connection = Mock()
    at_answer: list[int] = []
    handler.send_response.side_effect = lambda status: at_answer.append(handler.rfile.reads)
    handler_cls._dispatch(handler, "POST")
    handler.send_response.assert_called_once()
    status = handler.send_response.call_args.args[0]
    return status, json.loads(handler.wfile.getvalue()), at_answer[0]


def _asgi_dispatch(app, header: str | None):
    """One request through a mount; ``receive`` calls counted until the answer starts."""
    headers = [(b"content-type", b"application/json"), (b"x-caravan-rpc-version", b"2")]
    if header is not None:
        headers.append((b"x-caravan-rpc-interface", header.encode("latin-1")))
    scope = {
        "type": "http",
        "asgi": {"version": "3.0"},
        "http_version": "1.1",
        "method": "POST",
        "scheme": "http",
        "path": "/_caravan/rpc/Billing/ping",
        "raw_path": b"/_caravan/rpc/Billing/ping",
        "root_path": "",
        "query_string": b"",
        "headers": headers,
    }
    receives = 0
    at_answer: list[int] = []
    sent: list[dict] = []

    async def receive():
        nonlocal receives
        receives += 1
        return {"type": "http.request", "body": b'{"args":{}}', "more_body": False}

    async def send(message):
        if message["type"] == "http.response.start":
            at_answer.append(receives)
        sent.append(message)

    asyncio.run(app(scope, receive, send))
    return sent[0]["status"], json.loads(sent[1]["body"]), at_answer[0]


class _Event(dict):
    """A function URL event that counts each look at its body."""

    reads = 0

    def get(self, key, default=None):
        if key in ("body", "isBase64Encoded"):
            self.reads += 1
        return super().get(key, default)

    def __getitem__(self, key):
        if key in ("body", "isBase64Encoded"):
            self.reads += 1
        return super().__getitem__(key)


def _function_dispatch(handler, header: str | None):
    headers = {"X-Caravan-Rpc-Version": "2", "Content-Type": "application/json"}
    if header is not None:
        headers["X-Caravan-Rpc-Interface"] = header
    event = _Event(
        version="2.0",
        rawPath="/_caravan/rpc/Billing/ping",
        requestContext={"http": {"method": "POST"}},
        headers=headers,
        body='{"args":{}}',
    )
    response = handler(event, None)
    return response["statusCode"], json.loads(response["body"]), event.reads


def _entry_dispatcher(monkeypatch, entry: str):
    if entry in ("run", "serve"):
        plan = _ready_plan(monkeypatch, entry)
        return lambda header: _standalone_dispatch(plan.wire_server, header)
    if entry == "mount":
        app = mount(lambda scope, receive, send: None, Billing)
        return lambda header: _asgi_dispatch(app, header)
    handler = make_lambda_handler(Billing)
    return lambda header: _function_dispatch(handler, header)


ENTRIES = ["run", "serve", "mount", "function"]


@pytest.mark.parametrize("entry", ENTRIES)
def test_described_wagon_is_served_under_its_identity(monkeypatch, entry: str) -> None:
    _provide_billing(monkeypatch, "1.2.0")
    dispatch = _entry_dispatcher(monkeypatch, entry)
    assert dispatch("Billing@1.1.0")[:2] == (200, {"ok": True, "result": "pong"})
    status, answer, _ = dispatch("Billing")
    assert status == 400 and token_count(answer["error"]["message"], IDENTITY) == 1


@pytest.mark.parametrize("entry", ENTRIES)
def test_undescribed_wagon_is_served_under_its_bare_name(monkeypatch, entry: str) -> None:
    _provide_billing(monkeypatch, None)
    dispatch = _entry_dispatcher(monkeypatch, entry)
    assert dispatch("Billing")[:2] == (200, {"ok": True, "result": "pong"})
    status, answer, _ = dispatch("Billing@1.0.0")
    assert (status, answer["error"]["code"]) == (400, "interface-mismatch")


ZERO_READ_HEADERS = {
    "missing": None,
    "bare": "Billing",
    "wrong name": "Other@1.2.0",
    "malformed version": "Billing@01.2.0",
    "above bound": "Billing@1.2.9007199254740992",
    "other major": "Billing@2.0.0",
    "newer minor": "Billing@1.3.0",
}


@pytest.mark.parametrize("entry", ["standalone", "mount", "function"])
def test_no_body_read_before_a_step5_answer(monkeypatch, entry: str) -> None:
    _provide_billing(monkeypatch, "1.2.0")
    dispatch = _entry_dispatcher(monkeypatch, "serve" if entry == "standalone" else entry)
    for name, header in ZERO_READ_HEADERS.items():
        status, answer, reads = dispatch(header)
        assert (status, answer["error"]["code"]) == (400, "interface-mismatch"), name
        assert reads == 0, f"{name}: {reads} body reads before the answer"
    # The positive control: a matching header reads the body.
    status, _, reads = dispatch(IDENTITY)
    assert status == 200 and reads > 0


@pytest.mark.parametrize("entry", ["standalone", "mount", "function"])
def test_no_body_read_before_a_bare_step5_answer(monkeypatch, entry: str) -> None:
    _provide_billing(monkeypatch, None)
    dispatch = _entry_dispatcher(monkeypatch, "serve" if entry == "standalone" else entry)
    for header in (None, "Billing@1.0.0", "Other"):
        status, _, reads = dispatch(header)
        assert status == 400 and reads == 0, header
    status, _, reads = dispatch("Billing")
    assert status == 200 and reads > 0


# --------------------------------------------------------------------------- #
# The header a caller sends: per path and per hop
# --------------------------------------------------------------------------- #


class _Recorder:
    """An HTTP peer that records each request's interface header and answers ``result``."""

    def __init__(self, result: object) -> None:
        recorded: list[str | None] = []
        body = json.dumps({"ok": True, "result": result}).encode()

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                recorded.append(self.headers.get("X-Caravan-Rpc-Interface"))
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("X-Caravan-Rpc-Version", "2")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args) -> None:
                pass

        self.recorded = recorded
        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()
        self.url = f"http://127.0.0.1:{self.httpd.server_port}"

    def close(self) -> None:
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join()


@pytest.fixture
def recorder():
    peers: list[_Recorder] = []

    def make(result: object) -> _Recorder:
        peers.append(_Recorder(result))
        return peers[-1]

    yield make
    for peer in peers:
        peer.close()


@pytest.mark.parametrize(("version", "expected"), [(None, "Billing"), ("1.2.0", IDENTITY)])
def test_http_caller_sends_the_callee_identity(recorder, version, expected) -> None:
    _registry.set_version(Billing, version)
    peer = recorder("pong")
    proxy = client(Billing, url=peer.url)
    assert proxy.ping() == "pong"
    assert proxy.ping() == "pong"
    assert peer.recorded == [expected, expected]


@pytest.mark.parametrize(("version", "expected"), [(None, "Billing"), ("1.2.0", IDENTITY)])
def test_function_caller_sends_the_callee_identity(monkeypatch, version, expected) -> None:
    pytest.importorskip("botocore")
    from botocore.credentials import Credentials
    from botocore.session import Session

    _registry.set_version(Billing, version)
    monkeypatch.setenv(
        "CARAVAN_RPC_PEERS",
        json.dumps({"Billing": {"mode": "function", "url": "https://abc.lambda-url.us-east-1.on.aws/"}}),
    )
    sent: list[dict[str, str]] = []

    class _Ok:
        status = 200
        headers = {"Content-Type": "application/json", "X-Caravan-Rpc-Version": "2"}

        def __enter__(self):
            return self

        def __exit__(self, *exc):
            return False

        def read(self) -> bytes:
            return b'{"ok":true,"result":"pong"}'

    def _open(req, timeout=None):
        sent.append({name.lower(): value for name, value in req.header_items()})
        return _Ok()

    creds = Credentials("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
    with (
        patch.object(Session, "get_credentials", autospec=True, return_value=creds),
        patch("caravan_rpc._proxy._open_request", side_effect=_open),
    ):
        assert client(Billing).ping() == "pong"
    assert [headers["x-caravan-rpc-interface"] for headers in sent] == [expected]


class OnwardBilling:
    """A provider whose method makes onward calls: to another wagon and to its own interface."""

    def __init__(self, ledger_url: str, billing_url: str) -> None:
        self.ledger_url = ledger_url
        self.billing_url = billing_url

    def ping(self) -> str:
        recorded = client(Ledger, url=self.ledger_url).record("x")
        forwarded = client(Billing, url=self.billing_url).ping()
        return f"{recorded}+{forwarded}"


@pytest.mark.parametrize("ledger_version", [None, "3.4.5"])
@pytest.mark.parametrize("billing_version", [None, "1.2.0"])
def test_each_hop_carries_its_callee_identity(recorder, billing_version, ledger_version) -> None:
    _registry.set_version(Billing, billing_version)
    _registry.set_version(Ledger, ledger_version)
    ledger, onward = recorder("recorded"), recorder("pong")
    server = WireServer(auth_mode=AUTH_NONE)
    server.register(
        Billing, version=billing_version, impl=OnwardBilling(ledger.url, onward.url)
    )
    handler =_make_handler([Billing], wire_server=server)
    with ThreadingHTTPServer(("127.0.0.1", 0), handler) as httpd:
        thread = threading.Thread(target=httpd.serve_forever, daemon=True)
        thread.start()
        try:
            assert client(Billing, url=f"http://127.0.0.1:{httpd.server_port}").ping() == "recorded+pong"
        finally:
            httpd.shutdown()
            thread.join()
    billing = "Billing" if billing_version is None else f"Billing@{billing_version}"
    assert ledger.recorded == ["Ledger" if ledger_version is None else f"Ledger@{ledger_version}"]
    assert onward.recorded == [billing]


class OnwardOverFunction:
    """A provider whose method calls another wagon through the function path."""

    def ping(self) -> str:
        return client(Ledger).record("x")


@pytest.mark.parametrize(
    ("billing_version", "ledger_version"), [(None, None), ("1.2.0", "3.4.5")], ids=["bare", "described"]
)
def test_function_hops_carry_their_callee_identity(monkeypatch, billing_version, ledger_version) -> None:
    """Both hops over the function path, with no AWS: every signed request is captured.

    The first hop is the SDK's function caller for ``Billing``; its signed
    request is turned into a Function URL event and handed to the adapter
    (``make_lambda_handler``), which serves it and runs the provider. The
    provider's onward ``client(Ledger)`` call is signed the same way and
    captured. Observed: the headers of both signed requests, and that the
    adapter served the first. Not observed: AWS receiving them.
    """
    pytest.importorskip("botocore")
    from botocore.credentials import Credentials
    from botocore.session import Session

    from caravan_rpc._proxy import _make_lambda_dispatcher

    billing_url = "https://billing.lambda-url.us-east-1.on.aws/"
    ledger_url = "https://ledger.lambda-url.us-east-1.on.aws/"
    monkeypatch.setenv("CARAVAN_RPC_PEERS", json.dumps({"Ledger": {"mode": "function", "url": ledger_url}}))
    provide(Billing, OnwardOverFunction())
    _registry.set_version(Billing, billing_version)
    _registry.set_version(Ledger, ledger_version)
    handler = make_lambda_handler(Billing)  # auth defaults to provider under the adapter

    sent: dict[str, dict[str, str]] = {}

    class _Response:
        def __init__(self, status: int, headers: dict[str, str], body: bytes) -> None:
            self.status, self.headers, self._body = status, headers, body

        def __enter__(self):
            return self

        def __exit__(self, *exc):
            return False

        def read(self) -> bytes:
            return self._body

    def _open(req, timeout=None):
        headers = {name.lower(): value for name, value in req.header_items()}
        if req.full_url.startswith(ledger_url.rstrip("/")):
            sent["Ledger"] = headers
            return _Response(
                200, {"Content-Type": "application/json", "X-Caravan-Rpc-Version": "2"},
                b'{"ok":true,"result":"recorded"}',
            )
        sent["Billing"] = headers
        event = {
            "version": "2.0",
            "rawPath": req.full_url[len(billing_url.rstrip("/")):],
            "requestContext": {"http": {"method": "POST"}, "authorizer": {"iam": {"userArn": "caller"}}},
            "headers": headers,
            "body": req.data.decode("utf-8"),
        }
        answer = handler(event, None)
        return _Response(answer["statusCode"], answer["headers"], answer["body"].encode("utf-8"))

    creds = Credentials("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")
    with (
        patch.object(Session, "get_credentials", autospec=True, return_value=creds),
        patch("caravan_rpc._proxy._open_request", side_effect=_open),
    ):
        # The first caller: the function dispatcher a remote client(Billing) uses.
        first_hop = _make_lambda_dispatcher(Billing, "ping", billing_url)
        assert first_hop() == "recorded"

    billing = "Billing" if billing_version is None else f"Billing@{billing_version}"
    ledger = "Ledger" if ledger_version is None else f"Ledger@{ledger_version}"
    assert sent["Billing"]["x-caravan-rpc-interface"] == billing
    assert "authorization" in sent["Billing"]  # signed, as a function request is
    assert sent["Ledger"]["x-caravan-rpc-interface"] == ledger


# --------------------------------------------------------------------------- #
# Checks 17 and 18
# --------------------------------------------------------------------------- #

V = _resolve.DescriptionVerdict


def test_description_refusal_order_and_names() -> None:
    assert _resolve.description_refusal([]) is None
    assert _resolve.description_refusal([V("Billing"), V("Ledger")]) is None
    mixed = [
        V("Ledger", "description-mismatch", "d"),
        V("Billing", "description-mismatch", "d"),
        V("Billing", "description-mismatch", "again"),
    ]
    assert _resolve.description_refusal(mixed) == _resolve.Refusal(
        "description-mismatch", ("Billing", "Ledger")
    )
    # Check 17 before check 18, naming only what fails it.
    first = _resolve.description_refusal([*mixed, V("Zeta", "description-invalid", "missing")])
    assert first == _resolve.Refusal("description-invalid", ("Zeta",))
    assert first.line() == "caravan-rpc: refused: description-invalid: Zeta"
    with pytest.raises(ValueError):
        V("Billing", "type-unsupported")
    assert {"description-invalid", "description-mismatch"} <= set(_resolve.REFUSAL_CODES)


def test_description_contract_error() -> None:
    assert _startup.description_contract_error(V("Billing")) is None
    error = _startup.description_contract_error(
        V("Billing", "description-mismatch", "generate the caller again")
    )
    assert isinstance(error, RpcContractError)
    assert (error.status, error.code) == (0, "description-mismatch")
    assert error.message == "Billing: generate the caller again"


def _verdicts(code: str, *names: str):
    def verdicts(classes):
        return tuple(V(cls.__name__, code, f"{cls.__name__} fault") for cls in classes if cls.__name__ in names)

    return verdicts


@pytest.mark.parametrize("code", ["description-invalid", "description-mismatch"])
def test_run_and_serve_refuse_with_exit_2(monkeypatch, capsys, code: str) -> None:
    _provide_billing(monkeypatch, "1.2.0")
    monkeypatch.setattr(_startup, "description_verdicts", _verdicts(code, "Billing"))
    entered: list[bool] = []

    monkeypatch.setenv("CARAVAN_RPC_ROLE", "serve:Billing")
    with pytest.raises(SystemExit) as exited:
        run(lambda: entered.append(True))
    assert exited.value.code == 2 and not entered
    assert capsys.readouterr().err == f"caravan-rpc: refused: {code}: Billing\n"

    monkeypatch.delenv("CARAVAN_RPC_ROLE")
    with pytest.raises(SystemExit) as exited:
        serve(Billing, port=9)
    assert exited.value.code == 2
    assert capsys.readouterr().err == f"caravan-rpc: refused: {code}: Billing\n"
    assert not _startup.is_serving("Billing")


@pytest.mark.parametrize("entry", ["mount", "function"])
def test_mount_and_function_adapter_raise_the_refusal(monkeypatch, entry: str) -> None:
    _provide_billing(monkeypatch, "1.2.0")
    monkeypatch.setattr(_startup, "description_verdicts", _verdicts("description-mismatch", "Billing"))
    with pytest.raises(StartupRefusal) as refused:
        if entry == "mount":
            mount(lambda scope, receive, send: None, Billing)
        else:
            make_lambda_handler(Billing)
    assert (refused.value.code, refused.value.names) == ("description-mismatch", ("Billing",))
    cause = refused.value.__cause__
    assert isinstance(cause, RpcContractError) and cause.message == "Billing: Billing fault"
    assert not _startup.is_serving("Billing")


def test_split_callee_is_checked_at_serve(monkeypatch) -> None:
    _provide_billing(monkeypatch, "1.2.0")
    monkeypatch.setenv("CARAVAN_RPC_PEER_LEDGER", "http://127.0.0.1:9")
    monkeypatch.setattr(_startup, "description_verdicts", _verdicts("description-invalid", "Ledger"))
    with pytest.raises(StartupRefusal) as refused:
        mount(lambda scope, receive, send: None, Billing)
    assert (refused.value.code, refused.value.names) == ("description-invalid", ("Ledger",))


def test_agreeing_verdicts_serve(monkeypatch) -> None:
    _provide_billing(monkeypatch, "1.2.0")
    monkeypatch.setattr(_startup, "description_verdicts", lambda classes: tuple(V(c.__name__) for c in classes))
    app = mount(lambda scope, receive, send: None, Billing)
    assert _asgi_dispatch(app, IDENTITY)[0] == 200


@pytest.mark.parametrize("code", ["description-invalid", "description-mismatch"])
def test_caller_gets_a_contract_error_not_a_refusal(monkeypatch, code: str) -> None:
    _registry.set_version(Billing, "1.2.0")
    monkeypatch.setattr(_startup, "description_verdicts", _verdicts(code, "Billing"))
    with pytest.raises(RpcContractError) as failed:
        client(Billing, url="http://127.0.0.1:9")
    assert not isinstance(failed.value, StartupRefusal)
    assert (failed.value.status, failed.value.code) == (0, code)
    assert failed.value.message == "Billing: Billing fault"
    # A local callee is not compared at the caller.
    provide(Billing, BillingService())
    assert client(Billing).ping() == "pong"


def test_caller_checks_a_callee_that_becomes_remote(monkeypatch) -> None:
    provide(Billing, BillingService())
    monkeypatch.setattr(_startup, "description_verdicts", _verdicts("description-mismatch", "Billing"))
    monkeypatch.setenv("CARAVAN_RPC_ROLE", "serve:Billing")
    monkeypatch.setenv("CARAVAN_RPC_PEER_BILLING", "http://127.0.0.1:9")
    proxy = client(Billing)  # local: the role serves Billing
    assert proxy.ping() == "pong"
    epoch = _startup._acquire_serving(["Other"])  # serving begins without Billing
    try:
        with pytest.raises(RpcContractError) as failed:
            proxy.ping()
        assert failed.value.code == "description-mismatch"
    finally:
        _startup._release_serving(["Other"], epoch)
