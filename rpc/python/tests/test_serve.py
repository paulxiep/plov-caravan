"""End-to-end HTTP Wire 2 tests for ``caravan_rpc.serve``."""

from __future__ import annotations

import asyncio
import collections
import concurrent.futures
import contextlib
import dataclasses
import enum
import json
import os
import socket
import struct
import threading
import time
import urllib.error
import urllib.request
from dataclasses import dataclass
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Annotated, Any, NewType, NotRequired, Required, TypedDict
from unittest.mock import patch

import pytest
from pydantic import AfterValidator, BaseModel, BeforeValidator, ConfigDict, Field, RootModel, model_validator
from pydantic.dataclasses import dataclass as pydantic_dataclass

from caravan_rpc import (
    ContractBindingError,
    RpcAuthError,
    RpcContractError,
    RpcRemoteError,
    RpcTransportError,
    _codec,
    _registry,
    _startup,
    client,
    current_trace_context,
    provide,
    trace_context,
    wagon,
)
from caravan_rpc._resolve import ServeArgs
from caravan_rpc._wire import WireServer
from caravan_rpc._startup import serve_standalone
from caravan_rpc.serve import (
    _make_handler,
    _parse_impl_ref,
    _resolve_interface_and_impl,
)


@dataclass
class FakeRawOcr:
    text: str = ""


class FakeInvoiceExtraction(BaseModel):
    vendor: str
    total: float


@wagon
class LLMExtraction:
    def extract(self, raw_ocr: FakeRawOcr | None = None) -> FakeInvoiceExtraction: ...

    async def async_greet(self, name: str, delay_ms: int = 0) -> str: ...

    def echo_trace(self) -> dict[str, str]: ...


class GeminiExtractor:
    def __init__(self) -> None:
        self.calls = 0

    def extract(self, raw_ocr: FakeRawOcr | None = None) -> FakeInvoiceExtraction:
        self.calls += 1
        return FakeInvoiceExtraction(
            vendor=f"gemini:{raw_ocr.text if raw_ocr else ''}",
            total=42.0,
        )

    async def async_greet(self, name: str, delay_ms: int = 0) -> str:
        self.calls += 1
        if delay_ms > 0:
            await asyncio.sleep(delay_ms / 1000.0)
        return f"hello:{name}"

    def echo_trace(self) -> dict[str, str]:
        tc = current_trace_context()
        return {"traceparent": tc.traceparent, "tracestate": tc.tracestate}


class BrokenExtractor:
    def extract(self, raw_ocr: FakeRawOcr | None = None):
        raise ValueError("invoice unparseable")

    async def async_greet(self, name: str, delay_ms: int = 0) -> str:
        raise RpcRemoteError("CustomCode", "async failed", details={"name": name})

    def echo_trace(self) -> dict[str, str]:
        return {}


@pytest.fixture(autouse=True)
def _isolate():
    _registry.clear()
    _codec._clear_cache()
    for v in ("CARAVAN_RPC_PEERS", "CARAVAN_RPC_SHARED_SECRET", "CARAVAN_RPC_ROLE"):
        os.environ.pop(v, None)
    yield
    _registry.clear()
    _codec._clear_cache()
    for v in ("CARAVAN_RPC_PEERS", "CARAVAN_RPC_SHARED_SECRET", "CARAVAN_RPC_ROLE"):
        os.environ.pop(v, None)


def _pick_free_port() -> int:
    with contextlib.closing(socket.socket(socket.AF_INET, socket.SOCK_STREAM)) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


@contextlib.contextmanager
def _serving(interface_cls, *, settings: dict[str, str], max_body_bytes: int | None = None):
    """A test server built by the serving path from settings the test states.

    The settings are resolved on their own (not the process snapshot), and the
    interface is not marked as served, so this process's clients still call it
    over HTTP.
    """
    plan = _startup.prepare(
        runtime="process",
        serve_args=ServeArgs(
            interfaces=(interface_cls.__name__,),
            port=0,
            host="127.0.0.1",
            max_body_bytes=max_body_bytes,
        ),
        classes=[interface_cls],
        ready=True,
        with_settings=settings,
    )
    handler_cls = _make_handler(interface_cls, wire_server=plan.wire_server)
    server = ThreadingHTTPServer(("127.0.0.1", 0), handler_cls)
    port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield port, plan.wire_server
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)


@contextlib.contextmanager
def _running_server(
    interface_cls,
    *,
    secret: str | None = None,
    auth: str | None = None,
    max_body_bytes: int | None = None,
):
    """Serve ``interface_cls`` with a shared token, or with ``auth="none"`` asked for explicitly."""
    settings: dict[str, str] = {}
    if secret is not None:
        settings["CARAVAN_RPC_SHARED_SECRET"] = secret
    if auth is not None:
        settings["CARAVAN_RPC_AUTH"] = auth
    with _serving(interface_cls, settings=settings, max_body_bytes=max_body_bytes) as (port, _):
        yield port


def test_e2e_real_http_roundtrip_sync_async_and_trace():
    impl = GeminiExtractor()
    provide(LLMExtraction, impl)

    with _running_server(LLMExtraction, auth="none") as port:
        os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
            {"LLMExtraction": {"mode": "http", "url": f"http://127.0.0.1:{port}"}}
        )
        result = client(LLMExtraction).extract(raw_ocr=FakeRawOcr(text="e2e"))
        async_res = asyncio.run(client(LLMExtraction).async_greet(name="world", delay_ms=10))
        with trace_context("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "rojo=1"):
            tr = client(LLMExtraction).echo_trace()

    assert result == FakeInvoiceExtraction(vendor="gemini:e2e", total=42.0)
    assert async_res == "hello:world"
    assert tr == {
        "traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
        "tracestate": "rojo=1",
    }
    assert impl.calls == 2


def test_e2e_decoder_recursion_returns_step_specific_errors():
    impl = GeminiExtractor()
    provide(LLMExtraction, impl)
    with _running_server(LLMExtraction, auth="none") as port:
        peer = client(LLMExtraction, url=f"http://127.0.0.1:{port}")
        for decoder, code in (
            ("caravan_rpc._wire.parse_json_strict", "bad-request"),
            ("caravan_rpc._codec.decode_call", "bad-argument"),
        ):
            with patch(decoder, side_effect=RecursionError("decoder limit")):
                with pytest.raises(RpcContractError) as exc_info:
                    peer.extract()
            assert exc_info.value.status == 400
            assert exc_info.value.code == code
        assert impl.calls == 0
        assert peer.extract().vendor == "gemini:"


def test_e2e_remote_exception_returns_200_ok_false():
    impl = BrokenExtractor()
    provide(LLMExtraction, impl)

    with _running_server(LLMExtraction, auth="none") as port:
        os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
            {"LLMExtraction": {"mode": "http", "url": f"http://127.0.0.1:{port}"}}
        )
        with pytest.raises(RpcRemoteError) as exc_info:
            client(LLMExtraction).extract(raw_ocr=FakeRawOcr(text="x"))
        assert exc_info.value.code == "ValueError"
        assert "invoice unparseable" in exc_info.value.message
        assert exc_info.value.has_details is False

        with pytest.raises(RpcRemoteError) as async_exc:
            asyncio.run(client(LLMExtraction).async_greet(name="alice"))
        assert async_exc.value.code == "CustomCode"
        assert async_exc.value.has_details is True
        assert async_exc.value.details == {"name": "alice"}


def test_e2e_bearer_auth_and_unknown_interface_precedence():
    impl = GeminiExtractor()
    provide(LLMExtraction, impl)
    secret = "test-secret-9b3a"

    with _running_server(LLMExtraction, secret=secret) as port:
        url = f"http://127.0.0.1:{port}"
        os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
            {"LLMExtraction": {"mode": "http", "url": url}}
        )
        with pytest.raises(RpcAuthError) as exc_info:
            client(LLMExtraction).extract()
        assert exc_info.value.code == "unauthenticated"
        assert exc_info.value.status == 401

        # Invalid auth on known vs unknown interface returns identical 401 body.
        bodies = []
        for iface in ("LLMExtraction", "UnknownIface"):
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/{iface}/extract",
                data=b'{"args":{}}',
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": iface,
                    "Authorization": "Bearer wrong",
                },
                method="POST",
            )
            with pytest.raises(urllib.error.HTTPError) as err:
                urllib.request.urlopen(req, timeout=5)
            assert err.value.code == 401
            bodies.append(err.value.read())
        assert bodies[0] == bodies[1]

        # Valid shared token on unknown interface reaches Step 4 -> 404 unknown-interface.
        req_u = urllib.request.Request(
            f"{url}/_caravan/rpc/UnknownIface/extract",
            data=b'{"args":{}}',
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "UnknownIface",
                "Authorization": f"Bearer {secret}",
            },
            method="POST",
        )
        with pytest.raises(urllib.error.HTTPError) as err_u:
            urllib.request.urlopen(req_u, timeout=5)
        assert err_u.value.code == 404
        assert json.loads(err_u.value.read())["error"]["code"] == "unknown-interface"

        # Settings were read at the first client(); an explicit token wins for this proxy.
        assert client(LLMExtraction, token=secret).extract().vendor == "gemini:"


def test_e2e_health_draining_and_413_payload_too_large():
    impl = GeminiExtractor()
    provide(LLMExtraction, impl)
    with _serving(
        LLMExtraction, settings={"CARAVAN_RPC_SHARED_SECRET": "tok"}, max_body_bytes=64
    ) as (port, ws):
        url = f"http://127.0.0.1:{port}"
        with urllib.request.urlopen(f"{url}/_caravan/health", timeout=5) as resp:
            assert resp.status == 200
            assert resp.headers.get("X-Caravan-Rpc-Version") == "2"
            assert json.loads(resp.read()) == {"ok": True}

        # Oversized body -> 413 payload-too-large.
        big_req = urllib.request.Request(
            f"{url}/_caravan/rpc/LLMExtraction/extract",
            data=b'{"args":{"pad":"' + b"a" * 200 + b'"}}',
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "LLMExtraction",
                "Authorization": "Bearer tok",
            },
            method="POST",
        )
        with pytest.raises(urllib.error.HTTPError) as err_413:
            urllib.request.urlopen(big_req, timeout=5)
        assert err_413.value.code == 413
        assert json.loads(err_413.value.read())["error"]["code"] == "payload-too-large"

        # Draining -> health 503 with zero interface names, RPC 503 unavailable.
        ws.set_draining(True)
        with pytest.raises(urllib.error.HTTPError) as err_h:
            urllib.request.urlopen(f"{url}/_caravan/health", timeout=5)
        assert err_h.value.code == 503
        raw_h = err_h.value.read().decode("utf-8")
        assert "LLMExtraction" not in raw_h
        assert json.loads(raw_h)["error"]["code"] == "unavailable"

        os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
            {"LLMExtraction": {"mode": "http", "url": url}}
        )
        os.environ["CARAVAN_RPC_SHARED_SECRET"] = "tok"
        with pytest.raises(RpcTransportError) as err_rpc:
            client(LLMExtraction).extract()
        assert err_rpc.value.status == 503
        assert err_rpc.value.code == "unavailable"


def test_parse_and_resolve_cli_helpers():
    assert _parse_impl_ref("pkg.mod:Class") == ("pkg.mod", "Class")
    with pytest.raises(SystemExit, match="module.path:ClassName"):
        _parse_impl_ref("no_colon_here")
    with pytest.raises(SystemExit):
        _parse_impl_ref(":NoModule")
    with pytest.raises(SystemExit):
        _parse_impl_ref("no.class:")

    iface, impl_cls = _resolve_interface_and_impl(
        interface_name="LLMExtraction",
        impl_ref=f"{__name__}:GeminiExtractor",
        interface_module=None,
    )
    assert iface is LLMExtraction
    assert impl_cls is GeminiExtractor

    with pytest.raises(SystemExit, match="not @wagon-decorated"):
        _resolve_interface_and_impl(
            interface_name="FakeRawOcr",
            impl_ref=f"{__name__}:GeminiExtractor",
            interface_module=None,
        )


class BaseCard(BaseModel):
    title: str
    secret: str = Field(default="hidden", exclude=True)


class SubCard(BaseCard):
    color: str = "blue"


@wagon
class ProjectionServerSeam:
    def make_card(self) -> BaseCard: ...

    def default_label(self, label: str = "declared") -> str: ...

    def big_floats(self, values: list[float]) -> float: ...

    def positive_only(self, n: Annotated[int, Field(ge=1)]) -> int: ...


class ProjectionServerImpl:
    def __init__(self) -> None:
        self.positive_calls = 0

    def make_card(self) -> BaseCard:
        return SubCard(title="king", secret="do-not-send", color="gold")

    def default_label(self, label: str = "implementation") -> str:
        return label

    def big_floats(self, values: list[float]) -> float:
        return 10**18

    def positive_only(self, n: Annotated[int, Field(ge=1)]) -> int:
        self.positive_calls += 1
        return n


def test_e2e_declared_return_interface_defaults_floats_and_annotated():
    impl = ProjectionServerImpl()
    provide(ProjectionServerSeam, impl)

    with _running_server(ProjectionServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(ProjectionServerSeam, url=url)

        card = proxy.make_card()
        assert type(card) is BaseCard
        assert card.title == "king"
        assert card.secret == "hidden"

        # Interface default ("declared") wins over impl default ("implementation").
        assert proxy.default_label() == "declared"

        # 10**18 inside list[float] and as declared float return works end-to-end.
        assert proxy.big_floats(values=[10**18]) == 1e18

        # Annotated constraint rejects 0 with 400 bad-argument without invoking impl.
        with pytest.raises(RpcContractError) as exc_info:
            proxy.positive_only(n=0)
        assert exc_info.value.status == 400
        assert exc_info.value.code == "bad-argument"
        assert impl.positive_calls == 0
        assert proxy.positive_only(n=2) == 2


def test_e2e_unprovided_interface_is_refused_with_no_listener(monkeypatch, capsys):
    # The serving path refuses an interface with no implementation before any
    # socket opens, instead of answering 503 until one is provided.
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "tok")
    port = _pick_free_port()
    with pytest.raises(SystemExit) as exited:
        serve_standalone([ProjectionServerSeam], port=port, host="127.0.0.1")
    assert exited.value.code == 2
    assert capsys.readouterr().err == "caravan-rpc: refused: no-provider: ProjectionServerSeam\n"
    with contextlib.closing(socket.socket()) as probe:
        assert probe.connect_ex(("127.0.0.1", port)) != 0


def test_e2e_starting_server_answers_503_until_ready(monkeypatch):
    # Wire-level 503: a provided interface on a server held in its starting state.
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "tok")
    provide(ProjectionServerSeam, ProjectionServerImpl())
    bound = threading.Event()
    release = threading.Event()
    handles: list = []
    status: list = []

    def before_ready(handle) -> None:
        handles.append(handle)
        bound.set()
        assert release.wait(10)

    thread = threading.Thread(
        target=lambda: status.append(
            serve_standalone(
                [ProjectionServerSeam], port=0, host="127.0.0.1", before_ready=before_ready
            )
        ),
        daemon=True,
    )
    thread.start()
    try:
        assert bound.wait(10)
        url = f"http://127.0.0.1:{handles[0].port}"
        with pytest.raises(urllib.error.HTTPError) as err_h:
            urllib.request.urlopen(f"{url}/_caravan/health", timeout=5)
        assert err_h.value.code == 503
        body_h = err_h.value.read().decode("utf-8")
        assert "ProjectionServerSeam" not in body_h
        assert json.loads(body_h)["error"]["code"] == "unavailable"

        with pytest.raises(RpcTransportError) as err_rpc:
            client(ProjectionServerSeam, url=url, token="tok").default_label()
        assert err_rpc.value.status == 503
        assert err_rpc.value.code == "unavailable"

        release.set()
        for _ in range(100):
            try:
                with urllib.request.urlopen(f"{url}/_caravan/health", timeout=5) as resp:
                    assert json.loads(resp.read()) == {"ok": True}
                    break
            except urllib.error.HTTPError:
                time.sleep(0.02)
        else:
            raise AssertionError("the server did not become ready")
        assert client(ProjectionServerSeam, url=url, token="tok").default_label() == "declared"
    finally:
        release.set()
        if handles:
            handles[0].drain()
        thread.join(10)
    assert status == [0]


def test_e2e_total_deadline_enforced_across_delayed_and_chunked_responses():
    # 1. Delayed response before headers (existing pattern).
    provide(LLMExtraction, GeminiExtractor())
    with _running_server(LLMExtraction, auth="none") as port:
        t0 = time.monotonic()
        with pytest.raises(RpcTransportError) as err_delay:
            asyncio.run(
                client(LLMExtraction, url=f"http://127.0.0.1:{port}", timeout=0.2).async_greet(
                    name="slow", delay_ms=600
                )
            )
        elapsed_delay = time.monotonic() - t0
        assert err_delay.value.status == 0
        assert 0.14 <= elapsed_delay <= 0.45

    # 2. Slow chunked body: each chunk arrives in 95ms (< 200ms socket timeout),
    # total 380ms > 200ms deadline -> must fail at ~200ms, never succeed at 380ms.
    class SlowChunkedHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt: str, *args) -> None:
            return

        def do_POST(self) -> None:
            cl = int(self.headers.get("Content-Length", "0"))
            if cl > 0:
                self.rfile.read(cl)
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Caravan-Rpc-Version", "2")
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            parts = [b'{"ok":true,', b'"result":', b'{"vendor":"slow",', b'"total":1.0}}']
            for part in parts:
                time.sleep(0.095)
                try:
                    self.wfile.write(f"{len(part):x}\r\n".encode("ascii") + part + b"\r\n")
                    self.wfile.flush()
                except OSError:
                    return
            try:
                self.wfile.write(b"0\r\n\r\n")
                self.wfile.flush()
            except OSError:
                return

    port = _pick_free_port()
    srv = ThreadingHTTPServer(("127.0.0.1", port), SlowChunkedHandler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()
    try:
        t0 = time.monotonic()
        with pytest.raises(RpcTransportError) as err_chunk:
            client(LLMExtraction, url=f"http://127.0.0.1:{port}", timeout=0.2).extract()
        elapsed_chunk = time.monotonic() - t0
        assert err_chunk.value.status == 0
        assert elapsed_chunk < 0.35
    finally:
        srv.shutdown()
        srv.server_close()
        th.join(timeout=2)


def test_e2e_deadline_enforced_across_connect_and_header_delays():
    # 1. 150ms connect delay + 190ms header delay against a 200ms deadline
    # must fail near ~200ms (not ~340ms).
    class DelayedHeaderHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt: str, *args) -> None:
            return

        def do_POST(self) -> None:
            cl = int(self.headers.get("Content-Length", "0"))
            if cl > 0:
                self.rfile.read(cl)
            time.sleep(0.19)
            body = b'{"ok":true,"result":{"vendor":"late","total":1.0}}'
            try:
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("X-Caravan-Rpc-Version", "2")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                self.wfile.flush()
            except OSError:
                return

    port = _pick_free_port()
    srv = ThreadingHTTPServer(("127.0.0.1", port), DelayedHeaderHandler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()
    real_create_connection = socket.create_connection

    def _slow_connect(address, timeout=socket._GLOBAL_DEFAULT_TIMEOUT, source_address=None):
        time.sleep(0.15)
        return real_create_connection(address, timeout=timeout, source_address=source_address)

    try:
        with patch("socket.create_connection", side_effect=_slow_connect):
            t0 = time.monotonic()
            with pytest.raises(RpcTransportError) as err_hdr:
                client(LLMExtraction, url=f"http://127.0.0.1:{port}", timeout=0.2).extract()
            elapsed = time.monotonic() - t0
        assert err_hdr.value.status == 0
        assert 0.16 <= elapsed <= 0.29
    finally:
        srv.shutdown()
        srv.server_close()
        th.join(timeout=2)

    # 2. Slow-drip multi-line response headers (90ms per line > 200ms total deadline)
    # must abort during header read near ~200ms.
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    listener.bind(("127.0.0.1", 0))
    drip_port = listener.getsockname()[1]
    listener.listen(1)

    def _drip_headers_server() -> None:
        conn, _ = listener.accept()
        try:
            conn.recv(4096)
            for line in (
                b"HTTP/1.1 200 OK\r\n",
                b"Content-Type: application/json\r\n",
                b"X-Caravan-Rpc-Version: 2\r\n",
                b"Content-Length: 23\r\n\r\n",
            ):
                time.sleep(0.09)
                conn.sendall(line)
        except OSError:
            return
        finally:
            conn.close()

    drip_th = threading.Thread(target=_drip_headers_server, daemon=True)
    drip_th.start()
    try:
        t0 = time.monotonic()
        with pytest.raises(RpcTransportError) as err_drip:
            client(LLMExtraction, url=f"http://127.0.0.1:{drip_port}", timeout=0.2).extract()
        elapsed_drip = time.monotonic() - t0
        assert err_drip.value.status == 0
        assert elapsed_drip <= 0.30
    finally:
        listener.close()
        drip_th.join(timeout=2)


@wagon
class IntSeam:
    def answer(self) -> int: ...


def test_e2e_interrupted_fixed_length_and_chunked_responses_raise_transport_error():
    def _run_raw_response(raw_wire: bytes) -> None:
        listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
        listener.listen(1)

        def _serve_once() -> None:
            conn, _ = listener.accept()
            try:
                conn.recv(4096)
                conn.sendall(raw_wire)
            except OSError:
                return
            finally:
                conn.close()

        th = threading.Thread(target=_serve_once, daemon=True)
        th.start()
        try:
            with pytest.raises(RpcTransportError) as exc_info:
                client(IntSeam, url=f"http://127.0.0.1:{port}", timeout=2.0).answer()
            assert exc_info.value.status == 0
        finally:
            listener.close()
            th.join(timeout=2)

    body = b'{"ok":true,"result":42}'
    # 1. Fixed Content-Length is 4 bytes longer than the sent complete JSON body.
    short_fixed = (
        b"HTTP/1.1 200 OK\r\n"
        b"Content-Type: application/json\r\n"
        b"X-Caravan-Rpc-Version: 2\r\n"
        + f"Content-Length: {len(body) + 4}\r\n".encode("ascii")
        + b"Connection: close\r\n\r\n"
        + body
    )
    _run_raw_response(short_fixed)

    # 2. Chunked response closes after a valid JSON chunk without terminating 0\r\n\r\n.
    truncated_chunked = (
        b"HTTP/1.1 200 OK\r\n"
        b"Content-Type: application/json\r\n"
        b"X-Caravan-Rpc-Version: 2\r\n"
        b"Transfer-Encoding: chunked\r\n"
        b"Connection: close\r\n\r\n"
        + f"{len(body):x}\r\n".encode("ascii")
        + body
        + b"\r\n"
    )
    _run_raw_response(truncated_chunked)


class WireBox[T](BaseModel):
    item: T


class OptBytesTD(TypedDict):
    name: str
    payload: NotRequired[bytes]


class ReqTotalFalseTD(TypedDict, total=False):
    req: Required[int]
    opt: bytes


class UnionLeftTD(TypedDict):
    name: str


class UnionRightTD(TypedDict):
    count: int


def _plus_one(v: int) -> int:
    return v + 1


class PlusOneModel(BaseModel):
    x: Annotated[int, AfterValidator(_plus_one)]


@wagon
class GenericServerSeam:
    def get_card_box(self) -> WireBox[BaseCard]: ...

    def echo_bytes_box(self, box: WireBox[bytes]) -> WireBox[bytes]: ...

    def accept_tds(self, a: OptBytesTD, b: ReqTotalFalseTD) -> ReqTotalFalseTD: ...

    def echo_union(self, payload: UnionLeftTD | UnionRightTD) -> UnionLeftTD | UnionRightTD: ...

    def echo_inc(self, m: PlusOneModel) -> int: ...


class GenericServerImpl:
    def get_card_box(self) -> WireBox[BaseCard]:
        return WireBox[BaseCard](item=SubCard(title="ace", secret="hide", color="green"))

    def echo_bytes_box(self, box: WireBox[bytes]) -> WireBox[bytes]:
        return box

    def accept_tds(self, a: OptBytesTD, b: ReqTotalFalseTD) -> ReqTotalFalseTD:
        return b

    def echo_union(self, payload: UnionLeftTD | UnionRightTD) -> UnionLeftTD | UnionRightTD:
        return payload

    def echo_inc(self, m: PlusOneModel) -> int:
        return m.x


def test_e2e_generics_typeddict_presence_unions_and_single_validator_pass():
    provide(GenericServerSeam, GenericServerImpl())
    with _running_server(GenericServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(GenericServerSeam, url=url)

        card_box = proxy.get_card_box()
        assert type(card_box.item) is BaseCard
        assert card_box.item.title == "ace"
        assert card_box.item.secret == "hidden"

        bytes_box = proxy.echo_bytes_box(box=WireBox[bytes](item=b"\xff\x00"))
        assert bytes_box.item == b"\xff\x00"

        # Omitting NotRequired succeeds; omitting Required on total=False returns 400.
        assert proxy.accept_tds(a={"name": "ok"}, b={"req": 9}) == {"req": 9}
        req = urllib.request.Request(
            f"{url}/_caravan/rpc/GenericServerSeam/accept_tds",
            data=json.dumps({"args": {"a": {"name": "ok"}, "b": {"opt": "/wA="}}}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "GenericServerSeam",
            },
            method="POST",
        )
        with pytest.raises(urllib.error.HTTPError) as err_td:
            urllib.request.urlopen(req, timeout=5)
        assert err_td.value.code == 400
        assert json.loads(err_td.value.read())["error"]["code"] == "bad-argument"

        # TypedDict union preserves second branch payload on both arg and result.
        assert proxy.echo_union(payload={"count": 7}) == {"count": 7}

        # AfterValidator runs once: wire 4 -> provider receives 5 (not 6).
        inc_req = urllib.request.Request(
            f"{url}/_caravan/rpc/GenericServerSeam/echo_inc",
            data=json.dumps({"args": {"m": {"x": 4}}}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "GenericServerSeam",
            },
            method="POST",
        )
        with urllib.request.urlopen(inc_req, timeout=5) as inc_resp:
            assert inc_resp.status == 200
            assert json.loads(inc_resp.read()) == {"ok": True, "result": 5}


def test_e2e_deadline_enforced_across_resolver_and_multiple_addresses():
    # 1. Slow DNS resolver (150ms) + slow headers (190ms) with 200ms budget -> fails near 200ms.
    class SlowHeaderHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt: str, *args) -> None:
            return

        def do_POST(self) -> None:
            cl = int(self.headers.get("Content-Length", "0"))
            if cl > 0:
                self.rfile.read(cl)
            time.sleep(0.19)
            body = b'{"ok":true,"result":42}'
            try:
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("X-Caravan-Rpc-Version", "2")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                self.wfile.flush()
            except OSError:
                return

    port = _pick_free_port()
    srv = ThreadingHTTPServer(("127.0.0.1", port), SlowHeaderHandler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()
    real_getaddrinfo = socket.getaddrinfo

    def _slow_resolve(*args, **kwargs):
        time.sleep(0.15)
        return real_getaddrinfo(*args, **kwargs)

    try:
        with patch("socket.getaddrinfo", side_effect=_slow_resolve):
            t0 = time.monotonic()
            with pytest.raises(RpcTransportError) as err_res:
                client(IntSeam, url=f"http://127.0.0.1:{port}", timeout=0.2).answer()
            elapsed = time.monotonic() - t0
        assert err_res.value.status == 0
        assert elapsed <= 0.29

        # Resolver alone exceeding deadline (350ms > 200ms) aborts near 200ms.
        def _hanging_resolve(*args, **kwargs):
            time.sleep(0.35)
            return real_getaddrinfo(*args, **kwargs)

        with patch("socket.getaddrinfo", side_effect=_hanging_resolve):
            t0 = time.monotonic()
            with pytest.raises(RpcTransportError) as err_hang:
                client(IntSeam, url=f"http://127.0.0.1:{port}", timeout=0.2).answer()
            elapsed_hang = time.monotonic() - t0
        assert err_hang.value.status == 0
        assert elapsed_hang <= 0.29
    finally:
        srv.shutdown()
        srv.server_close()
        th.join(timeout=2)

    # 2. Two resolved address attempts must share ONE 200ms budget (not 401ms).
    two_addrs = [
        (socket.AF_INET, socket.SOCK_STREAM, socket.IPPROTO_TCP, "", ("127.0.0.1", 1)),
        (socket.AF_INET, socket.SOCK_STREAM, socket.IPPROTO_TCP, "", ("127.0.0.1", 2)),
    ]
    connect_timeouts: list[float | None] = []
    real_socket = socket.socket

    class _SlowAddrSocket(real_socket):
        def connect(self, addr):
            to = self.gettimeout()
            connect_timeouts.append(to)
            sleep_for = 0.12 if len(connect_timeouts) == 1 else (to if to is not None else 0.2)
            time.sleep(min(sleep_for, to if to is not None else sleep_for))
            raise TimeoutError("timed out")

    with (
        patch("socket.getaddrinfo", return_value=two_addrs),
        patch("socket.socket", _SlowAddrSocket),
    ):
        t0 = time.monotonic()
        with pytest.raises(RpcTransportError) as err_multi:
            client(IntSeam, url="http://127.0.0.1:1", timeout=0.2).answer()
        elapsed_multi = time.monotonic() - t0
    assert err_multi.value.status == 0
    assert elapsed_multi <= 0.29
    assert len(connect_timeouts) == 2
    assert connect_timeouts[1] is not None and connect_timeouts[1] < 0.12


def test_e2e_connection_reset_during_400_error_body_preserves_contract_status():
    # 1. Mocked HTTPError(400) whose body read raises ConnectionResetError.
    class _ResetBody:
        def read(self) -> bytes:
            raise ConnectionResetError("connection reset by peer")

        def close(self) -> None:
            return

    def _raise_400_reset(req, timeout=None):
        raise urllib.error.HTTPError(
            req.full_url, 400, "Bad Request", {"Content-Length": "100"}, _ResetBody()
        )

    with patch("caravan_rpc._proxy._open_request", side_effect=_raise_400_reset):
        with pytest.raises(RpcContractError) as exc_mock:
            client(IntSeam, url="http://127.0.0.1:1", timeout=1.0).answer()
    assert exc_mock.value.status == 400
    assert exc_mock.value.code == ""

    # 2. Real loopback TCP server sending 400 headers with Content-Length: 100 then RST.
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    listener.bind(("127.0.0.1", 0))
    port = listener.getsockname()[1]
    listener.listen(1)

    def _rst_400_server() -> None:
        conn, _ = listener.accept()
        try:
            buf = b""
            while b"\r\n\r\n" not in buf:
                chunk = conn.recv(4096)
                if not chunk:
                    return
                buf += chunk
            head, body = buf.split(b"\r\n\r\n", 1)
            cl = 0
            for line in head.split(b"\r\n")[1:]:
                if line.lower().startswith(b"content-length:"):
                    cl = int(line.split(b":", 1)[1].strip())
                    break
            while len(body) < cl:
                chunk = conn.recv(4096)
                if not chunk:
                    break
                body += chunk
            conn.sendall(
                b"HTTP/1.1 400 Bad Request\r\n"
                b"Content-Type: application/json\r\n"
                b"X-Caravan-Rpc-Version: 2\r\n"
                b"Content-Length: 100\r\n\r\n"
                b'{"ok":false,'
            )
            time.sleep(0.05)
            conn.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
        except OSError:
            return
        finally:
            conn.close()

    th = threading.Thread(target=_rst_400_server, daemon=True)
    th.start()
    try:
        with pytest.raises(RpcContractError) as exc_rst:
            client(IntSeam, url=f"http://127.0.0.1:{port}", timeout=2.0).answer()
        assert exc_rst.value.status == 400
        assert exc_rst.value.code == ""
    finally:
        listener.close()
        th.join(timeout=2)


class OptNameTD(TypedDict, total=False):
    name: str


class LabelTD(TypedDict):
    label: str


class NestedLeftTD(TypedDict):
    item: OptNameTD | LabelTD


class NestedRightTD(TypedDict):
    item: UnionRightTD


class AfterBumpModel(BaseModel):
    x: int

    @model_validator(mode="after")
    def bump(self) -> AfterBumpModel:
        self.x += 1
        return self


class OuterAfterBump(BaseModel):
    inner: AfterBumpModel


@wagon
class ModelProjectionServerSeam:
    def any_union(self) -> int | Any: ...

    def nested_td_union(
        self, payload: NestedLeftTD | NestedRightTD
    ) -> NestedLeftTD | NestedRightTD: ...

    def card_union(self) -> BaseCard | SubCard: ...

    def list_inc(
        self, xs: Annotated[list[Annotated[int, AfterValidator(_plus_one)]], Field(min_length=1)]
    ) -> list[int]: ...

    def nested_after(self, o: OuterAfterBump) -> int: ...


class ModelProjectionServerImpl:
    def any_union(self) -> int | Any:
        return "hello"

    def nested_td_union(
        self, payload: NestedLeftTD | NestedRightTD
    ) -> NestedLeftTD | NestedRightTD:
        return payload

    def card_union(self) -> BaseCard | SubCard:
        return SubCard(title="king", secret="hide", color="emerald")

    def list_inc(
        self, xs: Annotated[list[Annotated[int, AfterValidator(_plus_one)]], Field(min_length=1)]
    ) -> list[int]:
        return xs

    def nested_after(self, o: OuterAfterBump) -> int:
        return o.inner.x


def test_e2e_any_union_nested_td_union_card_variant_and_single_nested_validators():
    provide(ModelProjectionServerSeam, ModelProjectionServerImpl())
    with _running_server(ModelProjectionServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(ModelProjectionServerSeam, url=url)

        assert proxy.any_union() == "hello"
        assert proxy.nested_td_union(payload={"item": {"count": 7}}) == {"item": {"count": 7}}

        card = proxy.card_union()
        assert type(card) is SubCard
        assert card.color == "emerald"
        assert card.secret == "hidden"

        # Annotated list item validator & nested @model_validator(mode="after") each run once.
        req_list = urllib.request.Request(
            f"{url}/_caravan/rpc/ModelProjectionServerSeam/list_inc",
            data=json.dumps({"args": {"xs": [4]}}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "ModelProjectionServerSeam",
            },
            method="POST",
        )
        with urllib.request.urlopen(req_list, timeout=5) as resp_list:
            assert resp_list.status == 200
            assert json.loads(resp_list.read()) == {"ok": True, "result": [5]}

        req_after = urllib.request.Request(
            f"{url}/_caravan/rpc/ModelProjectionServerSeam/nested_after",
            data=json.dumps({"args": {"o": {"inner": {"x": 4}}}}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "ModelProjectionServerSeam",
            },
            method="POST",
        )
        with urllib.request.urlopen(req_after, timeout=5) as resp_after:
            assert resp_after.status == 200
            assert json.loads(resp_after.read()) == {"ok": True, "result": 5}


def test_e2e_async_call_starts_deadline_before_executor_wait():
    transport_calls: list[float] = []

    def _recording_open(req, timeout=None):
        transport_calls.append(time.monotonic())
        raise AssertionError("transport must not be invoked after deadline")

    async def _run() -> float:
        loop = asyncio.get_running_loop()
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
            loop.set_default_executor(pool)
            blocker = loop.run_in_executor(pool, time.sleep, 0.35)
            await asyncio.sleep(0.02)
            t0 = time.monotonic()
            with patch("caravan_rpc._proxy._open_request", side_effect=_recording_open):
                with pytest.raises(RpcTransportError) as exc_info:
                    await client(
                        LLMExtraction, url="http://127.0.0.1:1", timeout=0.2
                    ).async_greet(name="busy")
            elapsed = time.monotonic() - t0
            assert exc_info.value.status == 0
            await blocker
            # Give the pool a brief moment to drain any queued task.
            await asyncio.sleep(0.03)
            return elapsed

    elapsed = asyncio.run(_run())
    assert elapsed <= 0.29
    assert transport_calls == []


def test_e2e_lookup_concurrency_is_bounded_and_wait_charged_to_deadline():
    release_first = threading.Event()
    entered_first = threading.Event()
    calls_started = 0
    calls_lock = threading.Lock()
    real_getaddrinfo = socket.getaddrinfo

    def _blocking_getaddrinfo(*args, **kwargs):
        nonlocal calls_started
        with calls_lock:
            calls_started += 1
            idx = calls_started
        if idx == 1:
            entered_first.set()
            release_first.wait(timeout=5.0)
            return real_getaddrinfo(*args, **kwargs)
        return real_getaddrinfo(*args, **kwargs)

    results: list[tuple[float, BaseException | None]] = []
    res_lock = threading.Lock()

    def _invoke(timeout: float) -> None:
        t0 = time.monotonic()
        err: BaseException | None = None
        try:
            client(IntSeam, url="http://127.0.0.1:1", timeout=timeout).answer()
        except BaseException as exc:
            err = exc
        with res_lock:
            results.append((time.monotonic() - t0, err))

    try:
        with (
            patch("caravan_rpc._proxy._LOOKUP_SEMAPHORE", threading.BoundedSemaphore(1)),
            patch("socket.getaddrinfo", side_effect=_blocking_getaddrinfo),
        ):
            t1 = threading.Thread(target=_invoke, args=(0.15,))
            t1.start()
            assert entered_first.wait(timeout=2.0)

            # While slot 1 is blocked, 2 more callers must wait on capacity and time out
            # within their deadline without spawning additional getaddrinfo workers.
            waiters = [threading.Thread(target=_invoke, args=(0.15,)) for _ in range(2)]
            for w in waiters:
                w.start()
            t1.join(timeout=2.0)
            for w in waiters:
                w.join(timeout=2.0)

            assert len(results) == 3
            for elapsed, err in results:
                assert isinstance(err, RpcTransportError)
                assert err.status == 0
                assert elapsed <= 0.26
            assert calls_started == 1
    finally:
        release_first.set()


type WireChunk = bytes
type WireNoteOrBytes = Annotated[str, Field(pattern="^note:")] | bytes


@wagon
class NestedBytesServerSeam:
    def echo_chunk(self, data: WireChunk) -> WireChunk: ...

    def echo_note_or_bytes(self, v: WireNoteOrBytes) -> WireNoteOrBytes: ...

    def echo_projected_td(self) -> UnionLeftTD | UnionRightTD: ...


class NestedBytesServerImpl:
    def echo_chunk(self, data: WireChunk) -> WireChunk:
        assert data == b"\xff\x00"
        return data

    def echo_note_or_bytes(self, v: WireNoteOrBytes) -> WireNoteOrBytes:
        assert v == b"\xff\x00"
        return v

    def echo_projected_td(self) -> UnionLeftTD | UnionRightTD:
        return {"count": 7, "extra": "drop"}  # type: ignore[return-value]


def test_e2e_type_alias_union_bytes_and_typeddict_subtype_projection():
    provide(NestedBytesServerSeam, NestedBytesServerImpl())
    with _running_server(NestedBytesServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(NestedBytesServerSeam, url=url)

        for method, arg_name in (("echo_chunk", "data"), ("echo_note_or_bytes", "v")):
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/NestedBytesServerSeam/{method}",
                data=json.dumps({"args": {arg_name: "/wA="}}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "NestedBytesServerSeam",
                },
                method="POST",
            )
            with urllib.request.urlopen(req, timeout=5) as resp:
                assert resp.status == 200
                assert json.loads(resp.read()) == {"ok": True, "result": "/wA="}

        assert proxy.echo_projected_td() == {"count": 7}


def test_e2e_async_http_cancellation_during_dns_sends_zero_posts():
    received_posts: list[str] = []

    class RecordingHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt: str, *args) -> None:
            return

        def do_POST(self) -> None:
            received_posts.append(self.path)
            cl = int(self.headers.get("Content-Length", "0"))
            if cl > 0:
                self.rfile.read(cl)
            body = b'{"ok":true,"result":"late"}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Caravan-Rpc-Version", "2")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            self.wfile.flush()

    port = _pick_free_port()
    srv = ThreadingHTTPServer(("127.0.0.1", port), RecordingHandler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()

    dns_entered = threading.Event()
    release_dns = threading.Event()
    real_getaddrinfo = socket.getaddrinfo

    def _blocked_dns(*args, **kwargs):
        dns_entered.set()
        release_dns.wait(timeout=5.0)
        return real_getaddrinfo(*args, **kwargs)

    async def _run() -> None:
        with patch("socket.getaddrinfo", side_effect=_blocked_dns):
            task = asyncio.create_task(
                client(LLMExtraction, url=f"http://127.0.0.1:{port}", timeout=5.0).async_greet(
                    name="cancel-dns"
                )
            )
            while not dns_entered.is_set():
                await asyncio.sleep(0.01)
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await task
            assert received_posts == []
            release_dns.set()
            await asyncio.sleep(0.1)

    try:
        asyncio.run(_run())
        assert received_posts == []
    finally:
        release_dns.set()
        srv.shutdown()
        srv.server_close()
        th.join(timeout=2)


type WirePacket[T] = WireBox[T]


class LeftToRightWireModel(BaseModel):
    v: Annotated[str, Field(pattern="^note:")] | bytes = Field(union_mode="left_to_right")


@wagon
class LtrUnionServerSeam:
    def echo_ltr(self, m: LeftToRightWireModel) -> LeftToRightWireModel: ...

    def echo_packet(self, p: WirePacket[bytes]) -> WirePacket[bytes]: ...

    def due(self, deadline: int) -> int: ...

    async def flag(self, aborted: bool, method_name: str) -> str: ...


class LtrUnionServerImpl:
    def echo_ltr(self, m: LeftToRightWireModel) -> LeftToRightWireModel:
        assert type(m.v) is bytes
        assert m.v == b"note:ok"
        return m

    def echo_packet(self, p: WirePacket[bytes]) -> WirePacket[bytes]:
        assert type(p.item) is bytes
        assert p.item == b"\xff\x00"
        return p

    def due(self, deadline: int) -> int:
        return deadline

    async def flag(self, aborted: bool, method_name: str) -> str:
        return f"{aborted}:{method_name}"


def test_e2e_ltr_bytes_packet_alias_and_keyword_collisions():
    provide(LtrUnionServerSeam, LtrUnionServerImpl())
    with _running_server(LtrUnionServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(LtrUnionServerSeam, url=url)

        req_ltr = urllib.request.Request(
            f"{url}/_caravan/rpc/LtrUnionServerSeam/echo_ltr",
            data=json.dumps({"args": {"m": {"v": "bm90ZTpvaw=="}}}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "LtrUnionServerSeam",
            },
            method="POST",
        )
        with urllib.request.urlopen(req_ltr, timeout=5) as resp_ltr:
            assert resp_ltr.status == 200
            assert json.loads(resp_ltr.read()) == {"ok": True, "result": {"v": "bm90ZTpvaw=="}}

        req_pkt = urllib.request.Request(
            f"{url}/_caravan/rpc/LtrUnionServerSeam/echo_packet",
            data=json.dumps({"args": {"p": {"item": "/wA="}}}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "X-Caravan-Rpc-Version": "2",
                "X-Caravan-Rpc-Interface": "LtrUnionServerSeam",
            },
            method="POST",
        )
        with urllib.request.urlopen(req_pkt, timeout=5) as resp_pkt:
            assert resp_pkt.status == 200
            assert json.loads(resp_pkt.read()) == {"ok": True, "result": {"item": "/wA="}}

        assert proxy.due(deadline=7) == 7
        assert asyncio.run(proxy.flag(aborted=False, method_name="count")) == "False:count"


_http_audit_log: list[str] = []


def _http_note_only(v: str) -> str:
    if not v.startswith("note:"):
        raise ValueError("not a note")
    return v


def _http_audit_label(v: str) -> str:
    _http_audit_log.append(v)
    return v


def _http_inc_count(v: int) -> int:
    _http_audit_log.append(f"inc:{v}")
    return v + 1


type HttpCustomUnionItem = Annotated[str, AfterValidator(_http_note_only)] | bytes
type HttpTwoStrOrBytes = (
    Annotated[str, Field(pattern="^note:")]
    | Annotated[str, Field(pattern="^[A-Z]{4}$")]
    | bytes
)


class HttpTwoStrModel(BaseModel):
    v: HttpTwoStrOrBytes


class HttpAuditedModel(BaseModel):
    label: Annotated[str, AfterValidator(_http_audit_label)]
    payload: HttpCustomUnionItem


@dataclass
class HttpValidatedDC:
    n: Annotated[int, AfterValidator(_http_inc_count)]
    data: bytes


class HttpOuterDCModel(BaseModel):
    dc: HttpValidatedDC


@wagon
class BatchAuditServerSeam:
    def batch(self, items: list[HttpCustomUnionItem]) -> list[HttpCustomUnionItem]: ...

    def nested_str(self, m: HttpTwoStrModel) -> HttpTwoStrModel: ...

    def audited(self, m: HttpAuditedModel) -> HttpAuditedModel: ...

    def direct_dc(self, dc: HttpValidatedDC) -> HttpValidatedDC: ...

    def nested_dc(self, o: HttpOuterDCModel) -> HttpOuterDCModel: ...


class BatchAuditServerImpl:
    def batch(self, items: list[HttpCustomUnionItem]) -> list[HttpCustomUnionItem]:
        assert items == [b"\xff\x00"] * 10
        return items

    def nested_str(self, m: HttpTwoStrModel) -> HttpTwoStrModel:
        assert type(m.v) is str
        assert m.v == "ABCD"
        return m

    def audited(self, m: HttpAuditedModel) -> HttpAuditedModel:
        assert m.label == "blue"
        assert m.payload == b"\xff\x00"
        return m

    def direct_dc(self, dc: HttpValidatedDC) -> HttpValidatedDC:
        assert dc.n == 5
        assert dc.data == b"\xff\x00"
        return dc

    def nested_dc(self, o: HttpOuterDCModel) -> HttpOuterDCModel:
        assert o.dc.n == 5
        assert o.dc.data == b"\xff\x00"
        return o


def test_e2e_batch_nested_union_sibling_audit_and_validated_dataclass():
    provide(BatchAuditServerSeam, BatchAuditServerImpl())
    with _running_server(BatchAuditServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"

        def _post(method: str, args: dict[str, Any]) -> dict[str, Any]:
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/BatchAuditServerSeam/{method}",
                data=json.dumps({"args": args}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "BatchAuditServerSeam",
                },
                method="POST",
            )
            with urllib.request.urlopen(req, timeout=5) as resp:
                assert resp.status == 200
                return json.loads(resp.read())

        assert _post("batch", {"items": ["/wA="] * 10}) == {"ok": True, "result": ["/wA="] * 10}
        assert _post("nested_str", {"m": {"v": "ABCD"}}) == {"ok": True, "result": {"v": "ABCD"}}

        _http_audit_log.clear()
        assert _post("audited", {"m": {"label": "blue", "payload": "/wA="}}) == {
            "ok": True,
            "result": {"label": "blue", "payload": "/wA="},
        }
        assert _http_audit_log == ["blue"]

        _http_audit_log.clear()
        assert _post("direct_dc", {"dc": {"n": 4, "data": "/wA="}}) == {
            "ok": True,
            "result": {"n": 5, "data": "/wA="},
        }
        assert _http_audit_log == ["inc:4"]

        _http_audit_log.clear()
        assert _post("nested_dc", {"o": {"dc": {"n": 4, "data": "/wA="}}}) == {
            "ok": True,
            "result": {"dc": {"n": 5, "data": "/wA="}},
        }
        assert _http_audit_log == ["inc:4"]


class HttpNestedBytesModel(BaseModel):
    payload: bytes


@wagon
class CollectionOrderServerSeam:
    def str_first(self, v: str | bytes) -> str | bytes: ...

    def bytes_first(self, v: bytes | str) -> bytes | str: ...

    def before_int(self, n: Annotated[int, BeforeValidator(int)]) -> int: ...

    def before_bytes(
        self, b: Annotated[bytes, BeforeValidator(lambda v: v)]
    ) -> bytes: ...

    def echo_root_bytes(self, r: RootModel[list[bytes]]) -> RootModel[list[bytes]]: ...

    def echo_set_bytes(self, s: set[bytes]) -> set[bytes]: ...

    def echo_frozenset_bytes(self, s: frozenset[bytes]) -> frozenset[bytes]: ...

    def echo_deque_bytes(
        self, d: collections.deque[bytes]
    ) -> collections.deque[bytes]: ...

    def echo_nested_bytes(self, m: HttpNestedBytesModel) -> HttpNestedBytesModel: ...


class CollectionOrderServerImpl:
    def str_first(self, v: str | bytes) -> str | bytes:
        assert type(v) is str
        assert v == "YWJj"
        return v

    def bytes_first(self, v: bytes | str) -> bytes | str:
        assert type(v) is bytes
        assert v == b"abc"
        return v

    def before_int(self, n: int) -> int:
        assert type(n) is int
        return n

    def before_bytes(self, b: bytes) -> bytes:
        assert type(b) is bytes
        assert b == b"\xff\x00"
        return b

    def echo_root_bytes(self, r: RootModel[list[bytes]]) -> RootModel[list[bytes]]:
        assert r.root == [b"\xff\x00", b"\x01"]
        return r

    def echo_set_bytes(self, s: set[bytes]) -> set[bytes]:
        assert s == {b"\xff\x00"}
        return s

    def echo_frozenset_bytes(self, s: frozenset[bytes]) -> frozenset[bytes]:
        assert s == frozenset({b"\xff\x00"})
        return s

    def echo_deque_bytes(
        self, d: collections.deque[bytes]
    ) -> collections.deque[bytes]:
        assert type(d) is collections.deque
        assert list(d) == [b"\xff\x00", b"\x01"]
        return d

    def echo_nested_bytes(self, m: HttpNestedBytesModel) -> HttpNestedBytesModel:
        assert m.payload == b"\xff\x00"
        return m


def test_e2e_union_cache_order_before_validator_and_collection_echo():
    provide(CollectionOrderServerSeam, CollectionOrderServerImpl())
    with _running_server(CollectionOrderServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"

        def _post(method: str, args: dict[str, Any]) -> tuple[int, dict[str, Any]]:
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/CollectionOrderServerSeam/{method}",
                data=json.dumps({"args": args}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "CollectionOrderServerSeam",
                },
                method="POST",
            )
            try:
                with urllib.request.urlopen(req, timeout=5) as resp:
                    return resp.status, json.loads(resp.read())
            except urllib.error.HTTPError as err:
                return err.code, json.loads(err.read())

        # Both union orders work in the same process regardless of first invocation.
        _codec._clear_cache()
        assert _post("str_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})
        assert _post("bytes_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})
        _codec._clear_cache()
        assert _post("bytes_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})
        assert _post("str_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})

        # Annotated[int, BeforeValidator(int)] rejects JSON string "7" with 400 bad-argument.
        code_bad, body_bad = _post("before_int", {"n": "7"})
        assert code_bad == 400
        assert body_bad["error"]["code"] == "bad-argument"
        assert _post("before_int", {"n": 7}) == (200, {"ok": True, "result": 7})
        assert _post("before_bytes", {"b": "/wA="}) == (200, {"ok": True, "result": "/wA="})

        # RootModel[list[bytes]], set[bytes], frozenset[bytes], deque[bytes], nested bytes echo.
        assert _post("echo_root_bytes", {"r": ["/wA=", "AQ=="]}) == (
            200,
            {"ok": True, "result": ["/wA=", "AQ=="]},
        )
        assert _post("echo_set_bytes", {"s": ["/wA="]}) == (
            200,
            {"ok": True, "result": ["/wA="]},
        )
        assert _post("echo_frozenset_bytes", {"s": ["/wA="]}) == (
            200,
            {"ok": True, "result": ["/wA="]},
        )
        assert _post("echo_deque_bytes", {"d": ["/wA=", "AQ=="]}) == (
            200,
            {"ok": True, "result": ["/wA=", "AQ=="]},
        )
        assert _post("echo_nested_bytes", {"m": {"payload": "/wA="}}) == (
            200,
            {"ok": True, "result": {"payload": "/wA="}},
        )


class HttpPublicRecord(BaseModel):
    label: str


class HttpPublicSubRecord(HttpPublicRecord):
    extra_field: str = "secret"


HttpPublicView = NewType("HttpPublicView", HttpPublicRecord)


class HttpIdentityBeforeUnion(BaseModel):
    v: HttpCustomUnionItem

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class HttpCustomInitModel(BaseModel):
    x: Annotated[int, AfterValidator(lambda v: v + 1)]

    def __init__(self, **data: Any) -> None:
        super().__init__(**data)


class HttpPriorityEnum(enum.IntEnum):
    LOW = 1
    HIGH = 2


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class HttpLocalExtraDC:
    n: int


@wagon
class NewTypeEnumServerSeam:
    def get_public(self) -> HttpPublicView: ...

    def echo_before_union(self, m: HttpIdentityBeforeUnion) -> HttpIdentityBeforeUnion: ...

    def echo_custom_init(self, m: HttpCustomInitModel) -> int: ...

    def echo_priority(self, p: HttpPriorityEnum) -> HttpPriorityEnum: ...

    def echo_extra_dc(self, d: HttpLocalExtraDC) -> HttpLocalExtraDC: ...


class NewTypeEnumServerImpl:
    def get_public(self) -> HttpPublicView:
        return HttpPublicSubRecord(label="visible", extra_field="leak")  # type: ignore[return-value]

    def echo_before_union(self, m: HttpIdentityBeforeUnion) -> HttpIdentityBeforeUnion:
        assert type(m.v) is bytes
        assert m.v == b"\xff\x00"
        return m

    def echo_custom_init(self, m: HttpCustomInitModel) -> int:
        return m.x

    def echo_priority(self, p: HttpPriorityEnum) -> HttpPriorityEnum:
        assert p is HttpPriorityEnum.LOW
        return p

    def echo_extra_dc(self, d: HttpLocalExtraDC) -> HttpLocalExtraDC:
        assert d.n == 1
        return d


def test_e2e_newtype_before_union_custom_init_intenum_and_closed_dc():
    provide(NewTypeEnumServerSeam, NewTypeEnumServerImpl())
    with _running_server(NewTypeEnumServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"

        def _post(method: str, args: dict[str, Any]) -> tuple[int, dict[str, Any]]:
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/NewTypeEnumServerSeam/{method}",
                data=json.dumps({"args": args}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "NewTypeEnumServerSeam",
                },
                method="POST",
            )
            try:
                with urllib.request.urlopen(req, timeout=5) as resp:
                    return resp.status, json.loads(resp.read())
            except urllib.error.HTTPError as err:
                return err.code, json.loads(err.read())

        assert _post("get_public", {}) == (200, {"ok": True, "result": {"label": "visible"}})
        assert _post("echo_before_union", {"m": {"v": "/wA="}}) == (
            200,
            {"ok": True, "result": {"v": "/wA="}},
        )
        assert _post("echo_custom_init", {"m": {"x": 4}}) == (200, {"ok": True, "result": 5})

        code_bad, body_bad = _post("echo_priority", {"p": 1})
        assert code_bad == 400
        assert body_bad["error"]["code"] == "bad-argument"
        assert _post("echo_priority", {"p": "LOW"}) == (200, {"ok": True, "result": "LOW"})

        code_extra, body_extra = _post("echo_extra_dc", {"d": {"n": 1, "label": "rejected"}})
        assert code_extra == 400
        assert body_extra["error"]["code"] == "bad-argument"
        assert _post("echo_extra_dc", {"d": {"n": 1}}) == (
            200,
            {"ok": True, "result": {"n": 1}},
        )


_http_init_log: list[str] = []


def _http_checked_inc(v: int) -> int:
    _http_init_log.append(f"inc:{v}")
    return v + 1


def _http_reject_long_bytes(v: bytes) -> bytes:
    if len(v) >= 2:
        raise ValueError("too long")
    return v


class HttpCheckedInitModel(BaseModel):
    n: Annotated[int, AfterValidator(_http_checked_inc)]

    def __init__(self, **data: Any) -> None:
        _http_init_log.append("init")
        super().__init__(**data)
        if self.n < 0:
            raise ValueError("n must be non-negative")


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class HttpPostInitClosedDC:
    n: int
    labels: dict[str, str] = Field(default_factory=dict)

    def __post_init__(self) -> None:
        self._cached_label = "server-only"
        self.computed_note = "server-only"


type HttpBytesOrStr = Annotated[bytes, AfterValidator(_http_reject_long_bytes)] | str
type HttpTwoLists = list[Annotated[bytes, AfterValidator(_http_reject_long_bytes)]] | list[str]


class HttpBeforeReverseUnion(BaseModel):
    v: HttpBytesOrStr

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class HttpBeforeTwoLists(BaseModel):
    xs: HttpTwoLists

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


@wagon
class InitUnionServerSeam:
    def checked_init(self, m: HttpCheckedInitModel) -> int: ...

    def echo_post_init_dc(self, d: HttpPostInitClosedDC) -> HttpPostInitClosedDC: ...

    def direct_bytes_or_str(self, v: HttpBytesOrStr) -> HttpBytesOrStr: ...

    def nested_bytes_or_str(
        self, m: HttpBeforeReverseUnion
    ) -> HttpBeforeReverseUnion: ...

    def direct_two_lists(self, xs: HttpTwoLists) -> HttpTwoLists: ...

    def nested_two_lists(self, m: HttpBeforeTwoLists) -> HttpBeforeTwoLists: ...


class InitUnionServerImpl:
    def __init__(self) -> None:
        self.checked_calls = 0

    def checked_init(self, m: HttpCheckedInitModel) -> int:
        self.checked_calls += 1
        return m.n

    def echo_post_init_dc(self, d: HttpPostInitClosedDC) -> HttpPostInitClosedDC:
        assert d.n == 1
        assert d.labels == {"team": "blue"}
        assert d._cached_label == "server-only"
        d.method_attr = "server-only"
        return d

    def direct_bytes_or_str(self, v: HttpBytesOrStr) -> HttpBytesOrStr:
        assert type(v) is str
        return v

    def nested_bytes_or_str(
        self, m: HttpBeforeReverseUnion
    ) -> HttpBeforeReverseUnion:
        assert type(m.v) is str
        return m

    def direct_two_lists(self, xs: HttpTwoLists) -> HttpTwoLists:
        assert xs == ["/wA="] and type(xs[0]) is str
        return xs

    def nested_two_lists(self, m: HttpBeforeTwoLists) -> HttpBeforeTwoLists:
        assert m.xs == ["/wA="] and type(m.xs[0]) is str
        return m


def test_e2e_custom_init_closed_dc_and_nested_union_over_http():
    impl = InitUnionServerImpl()
    provide(InitUnionServerSeam, impl)
    with _running_server(InitUnionServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"

        def _post(method: str, args: dict[str, Any]) -> tuple[int, dict[str, Any]]:
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/InitUnionServerSeam/{method}",
                data=json.dumps({"args": args}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "InitUnionServerSeam",
                },
                method="POST",
            )
            try:
                with urllib.request.urlopen(req, timeout=5) as resp:
                    return resp.status, json.loads(resp.read())
            except urllib.error.HTTPError as err:
                return err.code, json.loads(err.read())

        # Rule 1: __init__ rejects n=-5 with 400 before method invocation; valid n=4 runs once each.
        _http_init_log.clear()
        code_neg, body_neg = _post("checked_init", {"m": {"n": -5}})
        assert code_neg == 400
        assert body_neg["error"]["code"] == "bad-argument"
        assert impl.checked_calls == 0

        _http_init_log.clear()
        assert _post("checked_init", {"m": {"n": 4}}) == (200, {"ok": True, "result": 5})
        assert impl.checked_calls == 1
        assert _http_init_log == ["init", "inc:4"]

        # Rule 2: closed dataclass preserves declared labels, excludes local state, rejects undeclared keys.
        code_ext, body_ext = _post("echo_post_init_dc", {"d": {"n": 1, "undeclared": "nope"}})
        assert code_ext == 400
        assert body_ext["error"]["code"] == "bad-argument"
        assert _post("echo_post_init_dc", {"d": {"n": 1, "labels": {"team": "blue"}}}) == (
            200,
            {"ok": True, "result": {"n": 1, "labels": {"team": "blue"}}},
        )

        # Rule 3: direct and nested union fallbacks select the same branch from original JSON.
        assert _post("direct_bytes_or_str", {"v": "/wA="}) == (
            200,
            {"ok": True, "result": "/wA="},
        )
        assert _post("nested_bytes_or_str", {"m": {"v": "/wA="}}) == (
            200,
            {"ok": True, "result": {"v": "/wA="}},
        )
        assert _post("direct_two_lists", {"xs": ["/wA="]}) == (
            200,
            {"ok": True, "result": ["/wA="]},
        )
        assert _post("nested_two_lists", {"m": {"xs": ["/wA="]}}) == (
            200,
            {"ok": True, "result": {"xs": ["/wA="]}},
        )
        code_bad_u, body_bad_u = _post("nested_bytes_or_str", {"m": {"v": 123}})
        assert code_bad_u == 400
        assert body_bad_u["error"]["code"] == "bad-argument"


def _count_http_entry_name(v: str) -> str:
    _http_init_log.append(f"field:{v}")
    if v == "bad-field":
        raise ValueError("invalid entry field")
    return v


class HttpRecursiveEntry(BaseModel):
    name: Annotated[str, AfterValidator(_count_http_entry_name)]
    child: HttpRecursiveEntry | None = None
    children: list[HttpRecursiveEntry] = Field(default_factory=list)

    def __init__(self, **data: Any) -> None:
        _http_init_log.append(f"entry:{data.get('name')}")
        super().__init__(**data)
        if not self.name:
            raise ValueError("name must be non-empty")


HttpRecursiveEntry.model_rebuild()


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class HttpBagDC:
    n: int
    labels: dict[str, str] = Field(default_factory=dict)

    def __post_init__(self) -> None:
        self._cached_label = "server-only"


@dataclasses.dataclass
class HttpMutableDC:
    n: int
    payload: bytes
    items: list[bytes]
    labels: dict[str, str] = dataclasses.field(default_factory=dict)


@dataclasses.dataclass(frozen=True)
class HttpFrozenDC:
    n: int
    payload: bytes
    items: list[bytes]


@dataclasses.dataclass(slots=True)
class HttpSlottedDC:
    n: int
    payload: bytes
    items: list[bytes]
    labels: dict[str, str] = dataclasses.field(default_factory=dict)
    _cached: str = dataclasses.field(init=False, repr=False)

    def __post_init__(self) -> None:
        self._cached = "server-only"


@dataclasses.dataclass(frozen=True, slots=True)
class HttpFrozenSlottedDC:
    n: int
    payload: bytes
    items: list[bytes]


@pydantic_dataclass(frozen=True, slots=True)
class HttpFrozenSlottedPydanticDC:
    n: int
    payload: bytes
    items: list[bytes]
    secret: str = Field(default="local", exclude=True)


type HttpTextOrBytes = str | bytes
type HttpBlob = bytes


class HttpStrMinLenDirect(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: str | bytes
    items: list[str | bytes] = []


class HttpStrMinLenBefore(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: str | bytes
    items: list[str | bytes] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class HttpAliasedMinLenDirect(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: HttpTextOrBytes
    items: list[HttpTextOrBytes] = []


class HttpAliasedMinLenBefore(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: HttpTextOrBytes
    items: list[HttpTextOrBytes] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class HttpAliasedBlobBefore(BaseModel):
    v: HttpBlob
    items: list[HttpBlob] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


@wagon
class ClosedStructAliasServerSeam:
    def echo_entry(self, entry: HttpRecursiveEntry) -> HttpRecursiveEntry: ...

    def echo_bag(self, bag: HttpBagDC) -> HttpBagDC: ...

    def fresh_bag(self, n: int) -> HttpBagDC: ...

    def echo_mutable_dc(self, d: HttpMutableDC) -> HttpMutableDC: ...

    def echo_frozen_dc(self, d: HttpFrozenDC) -> HttpFrozenDC: ...

    def echo_slotted_dc(self, d: HttpSlottedDC) -> HttpSlottedDC: ...

    def echo_frozen_slotted_dc(self, d: HttpFrozenSlottedDC) -> HttpFrozenSlottedDC: ...

    def echo_frozen_slotted_pydantic_dc(
        self, d: HttpFrozenSlottedPydanticDC
    ) -> HttpFrozenSlottedPydanticDC: ...

    def echo_minlen_direct(self, m: HttpStrMinLenDirect) -> HttpStrMinLenDirect: ...

    def echo_minlen_before(self, m: HttpStrMinLenBefore) -> HttpStrMinLenBefore: ...

    def echo_aliased_minlen_direct(
        self, m: HttpAliasedMinLenDirect
    ) -> HttpAliasedMinLenDirect: ...

    def echo_aliased_minlen_before(
        self, m: HttpAliasedMinLenBefore
    ) -> HttpAliasedMinLenBefore: ...

    def echo_aliased_blob_before(
        self, m: HttpAliasedBlobBefore
    ) -> HttpAliasedBlobBefore: ...


class ClosedStructAliasServerImpl:
    def __init__(self) -> None:
        self.entry_calls = 0
        self.bag_calls = 0
        self.seen_bags: list[tuple[int, dict[str, str], Any]] = []

    def echo_entry(self, entry: HttpRecursiveEntry) -> HttpRecursiveEntry:
        self.entry_calls += 1
        return entry

    def echo_bag(self, bag: HttpBagDC) -> HttpBagDC:
        self.bag_calls += 1
        self.seen_bags.append((bag.n, dict(bag.labels), getattr(bag, "label", None)))
        bag.server_note = "server-only"
        return bag

    def fresh_bag(self, n: int) -> HttpBagDC:
        fresh = HttpBagDC(n=n, labels={"team": "blue"}, local_extra="server-only")  # type: ignore[call-arg]
        fresh.service_attr = "server-only"
        return fresh

    def echo_mutable_dc(self, d: HttpMutableDC) -> HttpMutableDC:
        return d

    def echo_frozen_dc(self, d: HttpFrozenDC) -> HttpFrozenDC:
        return d

    def echo_slotted_dc(self, d: HttpSlottedDC) -> HttpSlottedDC:
        assert d._cached == "server-only"
        return d

    def echo_frozen_slotted_dc(self, d: HttpFrozenSlottedDC) -> HttpFrozenSlottedDC:
        return d

    def echo_frozen_slotted_pydantic_dc(
        self, d: HttpFrozenSlottedPydanticDC
    ) -> HttpFrozenSlottedPydanticDC:
        return d

    def echo_minlen_direct(self, m: HttpStrMinLenDirect) -> HttpStrMinLenDirect:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        assert type(m.items[0]) is bytes and type(m.items[1]) is str
        return m

    def echo_minlen_before(self, m: HttpStrMinLenBefore) -> HttpStrMinLenBefore:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        assert type(m.items[0]) is bytes and type(m.items[1]) is str
        return m

    def echo_aliased_minlen_direct(
        self, m: HttpAliasedMinLenDirect
    ) -> HttpAliasedMinLenDirect:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        assert type(m.items[0]) is bytes and type(m.items[1]) is str
        return m

    def echo_aliased_minlen_before(
        self, m: HttpAliasedMinLenBefore
    ) -> HttpAliasedMinLenBefore:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        assert type(m.items[0]) is bytes and type(m.items[1]) is str
        return m

    def echo_aliased_blob_before(
        self, m: HttpAliasedBlobBefore
    ) -> HttpAliasedBlobBefore:
        assert m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", b"\x01"]
        return m


def test_e2e_dataclasses_closed_structs_recursive_init_and_reused_aliases_over_http():
    impl = ClosedStructAliasServerImpl()
    provide(ClosedStructAliasServerSeam, impl)
    with _running_server(ClosedStructAliasServerSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(ClosedStructAliasServerSeam, url=url)

        def _post(method: str, args: dict[str, Any]) -> tuple[int, dict[str, Any]]:
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/ClosedStructAliasServerSeam/{method}",
                data=json.dumps({"args": args}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "ClosedStructAliasServerSeam",
                },
                method="POST",
            )
            try:
                with urllib.request.urlopen(req, timeout=5) as resp:
                    return resp.status, json.loads(resp.read())
            except urllib.error.HTTPError as err:
                return err.code, json.loads(err.read())

        # Case 1: mutable, frozen, and slotted dataclasses round-trip over HTTP with bytes and lists.
        m_dc = HttpMutableDC(
            n=1, payload=b"\xff\x00", items=[b"\x01", b"\x02"], labels={"team": "blue"}
        )
        assert proxy.echo_mutable_dc(m_dc) == m_dc
        f_dc = HttpFrozenDC(n=2, payload=b"\xff\x00", items=[b"\x03"])
        assert proxy.echo_frozen_dc(f_dc) == f_dc
        s_dc = HttpSlottedDC(
            n=3, payload=b"\xff\x00", items=[b"\x04"], labels={"team": "blue"}
        )
        got_s = proxy.echo_slotted_dc(s_dc)
        assert got_s == s_dc
        assert got_s._cached == "server-only"
        fs_dc = HttpFrozenSlottedDC(n=4, payload=b"\xff\x00", items=[b"\x05"])
        assert proxy.echo_frozen_slotted_dc(fs_dc) == fs_dc
        fsp_dc = HttpFrozenSlottedPydanticDC(
            n=5, payload=b"\xff\x00", items=[b"\x06"], secret="top"
        )
        got_fsp = proxy.echo_frozen_slotted_pydantic_dc(fsp_dc)
        assert got_fsp.n == 5 and got_fsp.payload == b"\xff\x00" and got_fsp.items == [b"\x06"]
        assert got_fsp.secret == "local"

        # Case 2: declared fields + explicit labels survive; local state stays off wire; undeclared input -> 400.
        echoed = proxy.echo_bag(
            HttpBagDC(n=1, labels={"team": "blue"}, label="local-only")  # type: ignore[call-arg]
        )
        assert impl.seen_bags == [(1, {"team": "blue"}, None)]
        assert echoed.n == 1
        assert echoed.labels == {"team": "blue"}
        assert not hasattr(echoed, "label")
        assert not hasattr(echoed, "server_note")

        # Fresh server return value also keeps __post_init__, local_extra, and service_attr off the wire.
        assert _post("fresh_bag", {"n": 9}) == (
            200,
            {"ok": True, "result": {"n": 9, "labels": {"team": "blue"}}},
        )
        fresh_client = proxy.fresh_bag(9)
        assert fresh_client.n == 9
        assert fresh_client.labels == {"team": "blue"}
        assert not hasattr(fresh_client, "local_extra")
        assert not hasattr(fresh_client, "service_attr")

        # Undeclared input key gets 400 bad-argument before method invocation.
        bag_calls_before = impl.bag_calls
        code_bad_bag, body_bad_bag = _post(
            "echo_bag", {"bag": {"n": 1, "labels": {"team": "blue"}, "extra": "nope"}}
        )
        assert code_bad_bag == 400
        assert body_bad_bag["error"]["code"] == "bad-argument"
        assert impl.bag_calls == bag_calls_before

        # Case 3: recursive Entry with custom __init__ and field validator runs once per node; invalid child -> 400 before RPC.
        _http_init_log.clear()
        assert _post(
            "echo_entry",
            {"entry": {"name": "root", "child": {"name": "left"}, "children": [{"name": "right"}]}},
        ) == (
            200,
            {
                "ok": True,
                "result": {
                    "name": "root",
                    "child": {"name": "left", "child": None, "children": []},
                    "children": [{"name": "right", "child": None, "children": []}],
                },
            },
        )
        assert _http_init_log.count("entry:root") == 1
        assert _http_init_log.count("entry:left") == 1
        assert _http_init_log.count("entry:right") == 1
        assert _http_init_log.count("field:root") == 1
        assert _http_init_log.count("field:left") == 1
        assert _http_init_log.count("field:right") == 1

        entry_calls_before = impl.entry_calls
        code_bad_init, body_bad_init = _post(
            "echo_entry", {"entry": {"name": "root", "child": {"name": ""}}}
        )
        assert code_bad_init == 400
        assert body_bad_init["error"]["code"] == "bad-argument"
        code_bad_field, body_bad_field = _post(
            "echo_entry", {"entry": {"name": "root", "children": [{"name": "bad-field"}]}}
        )
        assert code_bad_field == 400
        assert body_bad_field["error"]["code"] == "bad-argument"
        assert impl.entry_calls == entry_calls_before

        # Case 4: inline and reused-alias str | bytes select the same branch for scalar and list fields,
        # with and without an identity mode="before" validator.
        for method in (
            "echo_minlen_direct",
            "echo_minlen_before",
            "echo_aliased_minlen_direct",
            "echo_aliased_minlen_before",
        ):
            assert _post(method, {"m": {"v": "/wA=", "items": ["/wA=", "abcdef"]}}) == (
                200,
                {"ok": True, "result": {"v": "/wA=", "items": ["/wA=", "abcdef"]}},
            )
            code_bad_u, body_bad_u = _post(method, {"m": {"v": "bad", "items": []}})
            assert code_bad_u == 400
            assert body_bad_u["error"]["code"] == "bad-argument"

        assert _post(
            "echo_aliased_blob_before", {"m": {"v": "/wA=", "items": ["/wA=", "AQ=="]}}
        ) == (
            200,
            {"ok": True, "result": {"v": "/wA=", "items": ["/wA=", "AQ=="]}},
        )



class HttpExcludedFieldModel(BaseModel):
    label: str
    secret: str = Field(default="local-default", exclude=True)


@pydantic_dataclass
class HttpExcludedFieldPydanticDC:
    label: str
    secret: str = Field(default="local-default", exclude=True)


class HttpAliasedModel(BaseModel):
    label: str = Field(alias="short_label")
    payload: bytes = b""


@pydantic_dataclass
class HttpAliasedPydanticDC:
    label: str = Field(alias="short_label")
    secret: str = Field(default="local-default", exclude=True)


@dataclasses.dataclass
class HttpInitFalseCacheDC:
    n: int
    cache: list[str] = dataclasses.field(init=False, default_factory=list)


@dataclasses.dataclass
class HttpPosOnlyInitDC:
    n: int

    def __init__(self, n: int, /) -> None:
        self.n = n + 1


@dataclasses.dataclass
class HttpRequiredInitVarDC:
    n: int
    seed: dataclasses.InitVar[int]

    def __post_init__(self, seed: int) -> None:
        self.n += seed


@wagon
class HttpFieldMappingSeam:
    def echo_excluded_model(self, m: HttpExcludedFieldModel) -> HttpExcludedFieldModel: ...

    def echo_excluded_dc(
        self, d: HttpExcludedFieldPydanticDC
    ) -> HttpExcludedFieldPydanticDC: ...

    def echo_aliased_model(self, m: HttpAliasedModel) -> HttpAliasedModel: ...

    def echo_aliased_dc(self, d: HttpAliasedPydanticDC) -> HttpAliasedPydanticDC: ...

    def echo_init_false_dc(self, d: HttpInitFalseCacheDC) -> HttpInitFalseCacheDC: ...

    def accept_pos_only_dc(self, d: HttpPosOnlyInitDC) -> int: ...


@wagon
class HttpBadRequiredInitVarSeam:
    def echo(self, d: HttpRequiredInitVarDC) -> HttpRequiredInitVarDC: ...


class HttpFieldMappingImpl:
    def __init__(self) -> None:
        self.calls = 0

    def echo_excluded_model(self, m: HttpExcludedFieldModel) -> HttpExcludedFieldModel:
        self.calls += 1
        assert m.secret == "local-default"
        return m

    def echo_excluded_dc(
        self, d: HttpExcludedFieldPydanticDC
    ) -> HttpExcludedFieldPydanticDC:
        self.calls += 1
        assert d.secret == "local-default"
        return d

    def echo_aliased_model(self, m: HttpAliasedModel) -> HttpAliasedModel:
        self.calls += 1
        return m

    def echo_aliased_dc(self, d: HttpAliasedPydanticDC) -> HttpAliasedPydanticDC:
        self.calls += 1
        assert d.secret == "local-default"
        return d

    def echo_init_false_dc(self, d: HttpInitFalseCacheDC) -> HttpInitFalseCacheDC:
        self.calls += 1
        assert d.cache == []
        d.cache.append("server-only")
        return d

    def accept_pos_only_dc(self, d: HttpPosOnlyInitDC) -> int:
        self.calls += 1
        return d.n


def test_e2e_excluded_fields_aliases_and_stdlib_dataclass_binding_over_http():
    # Required InitVar fails immediately when binding either the server or remote client.
    with pytest.raises(TypeError, match="required InitVar"):
        WireServer().register(HttpBadRequiredInitVarSeam)
    with pytest.raises(TypeError, match="required InitVar"):
        client(HttpBadRequiredInitVarSeam, url="http://127.0.0.1:9")

    impl = HttpFieldMappingImpl()
    provide(HttpFieldMappingSeam, impl)
    with _running_server(HttpFieldMappingSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(HttpFieldMappingSeam, url=url)

        def _post(method: str, args: dict[str, Any]) -> tuple[int, dict[str, Any]]:
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/HttpFieldMappingSeam/{method}",
                data=json.dumps({"args": args}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "HttpFieldMappingSeam",
                },
                method="POST",
            )
            try:
                with urllib.request.urlopen(req, timeout=5) as resp:
                    return resp.status, json.loads(resp.read())
            except urllib.error.HTTPError as err:
                return err.code, json.loads(err.read())

        # 1. Excluded fields rejected on decode before method invocation; omitted preserves default.
        calls_before = impl.calls
        code_bm, body_bm = _post(
            "echo_excluded_model", {"m": {"label": "ok", "secret": "injected"}}
        )
        assert code_bm == 400 and body_bm["error"]["code"] == "bad-argument"
        code_dc, body_dc = _post(
            "echo_excluded_dc", {"d": {"label": "ok", "secret": "injected"}}
        )
        assert code_dc == 400 and body_dc["error"]["code"] == "bad-argument"
        assert impl.calls == calls_before

        got_bm = proxy.echo_excluded_model(HttpExcludedFieldModel(label="ok", secret="client"))
        assert got_bm.label == "ok" and got_bm.secret == "local-default"
        got_dc = proxy.echo_excluded_dc(HttpExcludedFieldPydanticDC(label="ok", secret="client"))
        assert got_dc.label == "ok" and got_dc.secret == "local-default"

        # 2. Aliased Pydantic model and dataclass round-trip cleanly through public HTTP client.
        aliased_m = HttpAliasedModel(short_label="hi", payload=b"\xff\x00")
        assert proxy.echo_aliased_model(aliased_m) == aliased_m
        assert _post(
            "echo_aliased_model", {"m": {"short_label": "hi", "payload": "/wA="}}
        ) == (200, {"ok": True, "result": {"short_label": "hi", "payload": "/wA="}})
        code_unaliased, body_unaliased = _post("echo_aliased_model", {"m": {"label": "hi"}})
        assert code_unaliased == 400 and body_unaliased["error"]["code"] == "bad-argument"

        got_aliased_dc = proxy.echo_aliased_dc(
            HttpAliasedPydanticDC(short_label="hi", secret="top")
        )
        assert got_aliased_dc.label == "hi" and got_aliased_dc.secret == "local-default"

        # 3. Stdlib dataclass with init=False default_factory and positional-only __init__.
        got_cache = proxy.echo_init_false_dc(HttpInitFalseCacheDC(n=7))
        assert got_cache.n == 7 and got_cache.cache == []
        code_cache, body_cache = _post(
            "echo_init_false_dc", {"d": {"n": 7, "cache": ["injected"]}}
        )
        assert code_cache == 400 and body_cache["error"]["code"] == "bad-argument"

        assert _post("accept_pos_only_dc", {"d": {"n": 4}}) == (200, {"ok": True, "result": 5})



@dataclasses.dataclass
class HttpStdAnnotExclDC:
    n: int
    secret: Annotated[str, Field(exclude=True)] = "local"


@dataclasses.dataclass
class HttpPosDefaultKwOnlyDC:
    units: str = "cm"
    n: int = 10

    def __init__(self, units: str = "cm", /, *, n: int = 10) -> None:
        self.units = units
        self.n = n


_http_label_init_log: list[str] = []


class HttpAliasedLabelInitModel(BaseModel):
    label: str = Field(alias="short_label")

    def __init__(self, label: str) -> None:
        _http_label_init_log.append(label)
        super().__init__(short_label=label)


class HttpExcludedValidatedDependentModel(BaseModel):
    name: str
    units: Annotated[str, AfterValidator(str.upper)] = Field(
        default="cm", exclude=True, validate_default=True
    )
    base: int = Field(default=8, exclude=True)
    derived: int = Field(default_factory=lambda data: data["base"] + 1, exclude=True)


@pydantic_dataclass
class HttpExcludedValidatedDependentPydanticDC:
    name: str
    units: Annotated[str, AfterValidator(str.upper)] = Field(
        default="cm", exclude=True, validate_default=True
    )
    base: int = Field(default=8, exclude=True)
    derived: int = Field(default_factory=lambda data: data["base"] + 1, exclude=True)


class HttpCamelValidAliasModel(BaseModel):
    shortLabel: str = Field(alias="short_label")


class HttpBadCamelModel(BaseModel):
    shortLabel: str


@dataclasses.dataclass
class HttpBadCamelDC:
    shortLabel: str


@wagon
class HttpNativeSignoffSeam:
    def echo_std_annot_excl(self, d: HttpStdAnnotExclDC) -> HttpStdAnnotExclDC: ...

    def echo_pos_kw(self, d: HttpPosDefaultKwOnlyDC) -> tuple[str, int]: ...

    def echo_aliased_init(
        self, m: HttpAliasedLabelInitModel
    ) -> HttpAliasedLabelInitModel: ...

    def inspect_excl_model(
        self, m: HttpExcludedValidatedDependentModel
    ) -> tuple[str, str, int, int]: ...

    def echo_excl_model(
        self, m: HttpExcludedValidatedDependentModel
    ) -> HttpExcludedValidatedDependentModel: ...

    def inspect_excl_pdc(
        self, d: HttpExcludedValidatedDependentPydanticDC
    ) -> tuple[str, str, int, int]: ...

    def echo_valid_alias(
        self, m: HttpCamelValidAliasModel
    ) -> HttpCamelValidAliasModel: ...


@wagon
class HttpBadCamelModelSeam:
    def echo(self, m: HttpBadCamelModel) -> HttpBadCamelModel: ...


@wagon
class HttpBadCamelDCSeam:
    def echo(self, d: HttpBadCamelDC) -> HttpBadCamelDC: ...


class HttpNativeSignoffImpl:
    def __init__(self) -> None:
        self.calls = 0

    def echo_std_annot_excl(self, d: HttpStdAnnotExclDC) -> HttpStdAnnotExclDC:
        self.calls += 1
        assert d == HttpStdAnnotExclDC(n=d.n)
        return HttpStdAnnotExclDC(n=d.n, secret="server-secret")

    def echo_pos_kw(self, d: HttpPosDefaultKwOnlyDC) -> tuple[str, int]:
        self.calls += 1
        return (d.units, d.n)

    def echo_aliased_init(
        self, m: HttpAliasedLabelInitModel
    ) -> HttpAliasedLabelInitModel:
        self.calls += 1
        return m

    def inspect_excl_model(
        self, m: HttpExcludedValidatedDependentModel
    ) -> tuple[str, str, int, int]:
        self.calls += 1
        assert m == HttpExcludedValidatedDependentModel(name=m.name)
        return (m.name, m.units, m.base, m.derived)

    def echo_excl_model(
        self, m: HttpExcludedValidatedDependentModel
    ) -> HttpExcludedValidatedDependentModel:
        self.calls += 1
        return m

    def inspect_excl_pdc(
        self, d: HttpExcludedValidatedDependentPydanticDC
    ) -> tuple[str, str, int, int]:
        self.calls += 1
        assert d == HttpExcludedValidatedDependentPydanticDC(name=d.name)
        return (d.name, d.units, d.base, d.derived)

    def echo_valid_alias(
        self, m: HttpCamelValidAliasModel
    ) -> HttpCamelValidAliasModel:
        self.calls += 1
        return m


def test_e2e_five_native_adapter_signoff_cases_over_http():
    # Case 5: invalid canonical struct key shortLabel raises ContractBindingError in both adapters.
    with pytest.raises(ContractBindingError):
        WireServer().register(HttpBadCamelModelSeam)
    with pytest.raises(ContractBindingError):
        WireServer().register(HttpBadCamelDCSeam)
    with pytest.raises(ContractBindingError):
        client(HttpBadCamelModelSeam, url="http://127.0.0.1:9")
    with pytest.raises(ContractBindingError):
        client(HttpBadCamelDCSeam, url="http://127.0.0.1:9")

    impl = HttpNativeSignoffImpl()
    provide(HttpNativeSignoffSeam, impl)
    with _running_server(HttpNativeSignoffSeam, auth="none") as port:
        url = f"http://127.0.0.1:{port}"
        proxy = client(HttpNativeSignoffSeam, url=url)

        def _post(method: str, args: dict[str, Any]) -> tuple[int, dict[str, Any]]:
            req = urllib.request.Request(
                f"{url}/_caravan/rpc/HttpNativeSignoffSeam/{method}",
                data=json.dumps({"args": args}).encode("utf-8"),
                headers={
                    "Content-Type": "application/json",
                    "X-Caravan-Rpc-Version": "2",
                    "X-Caravan-Rpc-Interface": "HttpNativeSignoffSeam",
                },
                method="POST",
            )
            try:
                with urllib.request.urlopen(req, timeout=5) as resp:
                    return resp.status, json.loads(resp.read())
            except urllib.error.HTTPError as err:
                return err.code, json.loads(err.read())

        # Case 1: stdlib dataclass with Annotated[..., Field(exclude=True)].
        calls_before = impl.calls
        code_ex, body_ex = _post("echo_std_annot_excl", {"d": {"n": 3, "secret": "injected"}})
        assert code_ex == 400 and body_ex["error"]["code"] == "bad-argument"
        assert impl.calls == calls_before
        assert _post("echo_std_annot_excl", {"d": {"n": 3}}) == (
            200,
            {"ok": True, "result": {"n": 3}},
        )
        got_c1 = proxy.echo_std_annot_excl(HttpStdAnnotExclDC(n=3, secret="client-secret"))
        assert got_c1 == HttpStdAnnotExclDC(n=3)

        # Case 2: __init__(self, units="cm", /, *, n=10).
        assert _post("echo_pos_kw", {"d": {"n": 7}}) == (200, {"ok": True, "result": ["cm", 7]})
        assert _post("echo_pos_kw", {"d": {}}) == (200, {"ok": True, "result": ["cm", 10]})
        assert _post("echo_pos_kw", {"d": {"units": "mm", "n": 7}}) == (
            200,
            {"ok": True, "result": ["mm", 7]},
        )

        # Case 3: label + wire alias short_label + custom __init__(self, label: str).
        _http_label_init_log.clear()
        orig = HttpAliasedLabelInitModel("hello")
        assert _http_label_init_log == ["hello"]
        _http_label_init_log.clear()
        roundtripped = proxy.echo_aliased_init(orig)
        assert roundtripped == orig
        # Called once on server decode and once on client return decode.
        assert _http_label_init_log == ["hello", "hello"]
        assert _post("echo_aliased_init", {"m": {"short_label": "hello"}}) == (
            200,
            {"ok": True, "result": {"short_label": "hello"}},
        )
        code_lbl, body_lbl = _post("echo_aliased_init", {"m": {"label": "hello"}})
        assert code_lbl == 400 and body_lbl["error"]["code"] == "bad-argument"

        # Case 4: excluded validated default ("CM") and dependent factory (8 -> 9) stay off wire.
        assert _post("inspect_excl_model", {"m": {"name": "bolt"}}) == (
            200,
            {"ok": True, "result": ["bolt", "CM", 8, 9]},
        )
        assert _post("echo_excl_model", {"m": {"name": "bolt"}}) == (
            200,
            {"ok": True, "result": {"name": "bolt"}},
        )
        assert _post("inspect_excl_pdc", {"d": {"name": "bolt"}}) == (
            200,
            {"ok": True, "result": ["bolt", "CM", 8, 9]},
        )
        code_bad_ex, body_bad_ex = _post(
            "inspect_excl_model", {"m": {"name": "bolt", "units": "mm"}}
        )
        assert code_bad_ex == 400 and body_bad_ex["error"]["code"] == "bad-argument"

        # Case 5: valid alias short_label round-trips cleanly.
        valid_m = HttpCamelValidAliasModel(short_label="ok")
        assert proxy.echo_valid_alias(valid_m) == valid_m


def _oversized_head(port: int, length: int) -> bytes:
    return (
        f"POST /_caravan/rpc/LLMExtraction/extract HTTP/1.1\r\n"
        f"Host: 127.0.0.1:{port}\r\n"
        "X-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: LLMExtraction\r\n"
        "Content-Type: application/json\r\nAuthorization: Bearer tok\r\n"
        f"Content-Length: {length}\r\n\r\n"
    ).encode("ascii")


def test_e2e_oversized_upload_gets_its_413_from_a_real_client():
    """A client that writes its whole oversized body before reading gets the
    413 and its wire code, promptly, not a reset connection."""
    import http.client

    provide(LLMExtraction, GeminiExtractor())
    with _serving(
        LLMExtraction, settings={"CARAVAN_RPC_SHARED_SECRET": "tok"}, max_body_bytes=65536
    ) as (port, _):
        body = b"x" * (8 * 1024 * 1024)
        for _ in range(5):
            started = time.monotonic()
            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
            try:
                conn.request(
                    "POST",
                    "/_caravan/rpc/LLMExtraction/extract",
                    body=body,
                    headers={
                        "Content-Type": "application/json",
                        "X-Caravan-Rpc-Version": "2",
                        "X-Caravan-Rpc-Interface": "LLMExtraction",
                        "Authorization": "Bearer tok",
                    },
                )
                resp = conn.getresponse()
                assert resp.status == 413
                assert json.loads(resp.read())["error"]["code"] == "payload-too-large"
            finally:
                conn.close()
            assert time.monotonic() - started < 5

        # A raw client: the head and 4 MiB of body, then it reads.
        with socket.create_connection(("127.0.0.1", port), timeout=10) as sock:
            raw_body = b"y" * (4 * 1024 * 1024)
            sock.sendall(_oversized_head(port, len(raw_body)))
            sock.sendall(raw_body)
            received = b""
            while b"payload-too-large" not in received:
                chunk = sock.recv(65536)
                if not chunk:
                    break
                received += chunk
            assert received.startswith(b"HTTP/1.1 413") or received.startswith(b"HTTP/1.0 413")
            assert b"payload-too-large" in received


def test_e2e_stalled_oversized_upload_does_not_hold_the_handler():
    """A client that declares a large body, sends a little and stalls gets its
    413 at once; the server stops waiting for the rest within its bound."""
    from caravan_rpc.serve import _DISCARD_MAX_TIME

    provide(LLMExtraction, GeminiExtractor())
    with _serving(
        LLMExtraction, settings={"CARAVAN_RPC_SHARED_SECRET": "tok"}, max_body_bytes=65536
    ) as (port, ws):
        with socket.create_connection(("127.0.0.1", port), timeout=10) as sock:
            sock.sendall(_oversized_head(port, 10 * 1024 * 1024) + b"z" * 1024)
            sock.settimeout(2)
            received = b""
            while b"payload-too-large" not in received:
                chunk = sock.recv(65536)
                if not chunk:
                    break
                received += chunk
            assert b" 413 " in received.split(b"\r\n", 1)[0]
            # The client keeps the connection open and sends nothing more; the
            # request stops counting as in flight within the discard bound.
            started = time.monotonic()
            assert ws.inflight.wait_idle(timeout=_DISCARD_MAX_TIME + 3)
            assert time.monotonic() - started < _DISCARD_MAX_TIME + 3


def _read_413(sock: socket.socket) -> None:
    """Read the whole 413 response from ``sock``."""
    received = b""
    while b"payload-too-large" not in received:
        chunk = sock.recv(65536)
        if not chunk:
            break
        received += chunk
    assert b" 413 " in received.split(b"\r\n", 1)[0], received[:200]
    assert b"payload-too-large" in received


def test_e2e_stalled_oversized_upload_is_closed_within_the_time_bound():
    """With no drain at all, a client that declares a large body, sends a
    little and stalls gets its 413 at once, and the server closes the
    connection when the discard's time bound runs out."""
    from caravan_rpc.serve import _DISCARD_MAX_TIME

    provide(LLMExtraction, GeminiExtractor())
    with _serving(
        LLMExtraction, settings={"CARAVAN_RPC_SHARED_SECRET": "tok"}, max_body_bytes=65536
    ) as (port, _):
        with socket.create_connection(("127.0.0.1", port), timeout=10) as sock:
            sock.sendall(_oversized_head(port, 10 * 1024 * 1024) + b"z" * 1024)
            sock.settimeout(_DISCARD_MAX_TIME + 10)
            _read_413(sock)
            # The client sends nothing more and waits for the server.
            started = time.monotonic()
            try:
                rest = sock.recv(65536)
            except ConnectionResetError:
                rest = b""
            waited = time.monotonic() - started
            assert rest == b"", rest[:200]
            assert waited < _DISCARD_MAX_TIME + 2, f"closed after {waited:.2f}s"


def test_e2e_the_discard_stops_at_the_byte_bound():
    """A client that keeps sending after its 413 sees the connection closed,
    and the server read no more than the byte bound of it (what the client
    handed over, less what socket buffers can hold)."""
    from caravan_rpc.serve import _DISCARD_MAX_BYTES

    buffered = 16 * 1024 * 1024
    declared = 1 << 30
    provide(LLMExtraction, GeminiExtractor())
    with _serving(
        LLMExtraction, settings={"CARAVAN_RPC_SHARED_SECRET": "tok"}, max_body_bytes=65536
    ) as (port, _):
        with socket.create_connection(("127.0.0.1", port), timeout=10) as sock:
            sock.sendall(_oversized_head(port, declared) + b"w" * 1024)
            _read_413(sock)
            chunk = b"w" * 65536
            sent = 1024
            closed = False
            while sent < declared:
                try:
                    sent += sock.send(chunk)
                except (BrokenPipeError, ConnectionResetError):
                    closed = True
                    break
            assert closed, f"the connection stayed open after {sent} bytes"
            assert sent <= _DISCARD_MAX_BYTES + buffered, f"the client handed over {sent} bytes"
