"""Tests for Wire 2 ``client(I)`` dispatch proxy."""

from __future__ import annotations

import asyncio
import io
import json
import os
import urllib.error
from dataclasses import dataclass
from unittest.mock import patch

import pytest
from pydantic import BaseModel

from caravan_rpc import (
    RpcAuthError,
    RpcContractError,
    RpcRemoteError,
    RpcTransportError,
    StartupRefusal,
    _codec,
    _registry,
    client,
    provide,
    trace_context,
    wagon,
)


@dataclass
class FakeRawOcr:
    text: str = ""


@dataclass
class FakeTableExtraction:
    rows: list[list[str]] | None = None


class FakeInvoiceExtraction(BaseModel):
    vendor: str
    total: float


@wagon
class LLMExtraction:
    def extract(
        self,
        raw_ocr: FakeRawOcr | None = None,
        table_extraction: FakeTableExtraction | None = None,
    ) -> FakeInvoiceExtraction: ...

    async def extract_async(self, text: str) -> str: ...


class GeminiExtractor:
    def __init__(self) -> None:
        self.calls = 0

    def extract(
        self,
        raw_ocr: FakeRawOcr | None = None,
        table_extraction: FakeTableExtraction | None = None,
    ) -> FakeInvoiceExtraction:
        self.calls += 1
        return FakeInvoiceExtraction(
            vendor=f"gemini:{raw_ocr.text if raw_ocr else ''}",
            total=42.0,
        )

    async def extract_async(self, text: str) -> str:
        self.calls += 1
        return f"async:{text}"


@pytest.fixture(autouse=True)
def _isolate():
    _registry.clear()
    _codec._clear_cache()
    for var in ("CARAVAN_RPC_PEERS", "CARAVAN_RPC_SHARED_SECRET", "CARAVAN_RPC_ROLE"):
        os.environ.pop(var, None)
    yield
    _registry.clear()
    _codec._clear_cache()
    for var in ("CARAVAN_RPC_PEERS", "CARAVAN_RPC_SHARED_SECRET", "CARAVAN_RPC_ROLE"):
        os.environ.pop(var, None)


def _fake_open(
    response_body: dict | bytes,
    *,
    status: int = 200,
    headers: dict[str, str] | None = None,
):
    wire_headers = (
        headers
        if headers is not None
        else {"Content-Type": "application/json", "X-Caravan-Rpc-Version": "2"}
    )
    raw = (
        response_body
        if isinstance(response_body, bytes)
        else json.dumps(response_body).encode("utf-8")
    )

    class _FakeResp:
        def __init__(self) -> None:
            self.status = status
            self.headers = wire_headers

        def __enter__(self):
            return self

        def __exit__(self, *exc):
            return False

        def read(self) -> bytes:
            return raw

    def _opener(req, timeout=None):
        _opener.captured.append((req, timeout))
        return _FakeResp()

    _opener.captured = []
    return _opener


def test_inertness_unset_env_calls_the_impl_in_process():
    impl = GeminiExtractor()
    provide(LLMExtraction, impl)

    proxy_method = client(LLMExtraction).extract
    assert proxy_method.__name__ == "extract"
    assert client(LLMExtraction)._target("extract") == impl.extract
    assert proxy_method().vendor == impl.extract().vendor


def test_inertness_mode_inproc_and_peer_role_guard():
    impl = GeminiExtractor()
    provide(LLMExtraction, impl)
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {"LLMExtraction": {"mode": "http", "url": "http://llm:8080"}}
    )
    os.environ["CARAVAN_RPC_ROLE"] = "peer-LLMExtraction"

    assert client(LLMExtraction)._target("extract") == impl.extract


def test_proxy_rejects_non_seam_method_and_non_wagon():
    provide(LLMExtraction, GeminiExtractor())
    with pytest.raises(AttributeError, match="not_a_method"):
        _ = client(LLMExtraction).not_a_method

    class NotAnInterface:
        def extract(self) -> int: ...

    with pytest.raises(TypeError, match="not @wagon-decorated"):
        client(NotAnInterface)


def test_proxy_inproc_without_provide_raises_lookup_error():
    # The target is chosen when the method is called.
    method = client(LLMExtraction).extract
    with pytest.raises(LookupError, match="LLMExtraction"):
        method()


def test_http_mode_sends_wire2_headers_trace_and_named_args():
    impl = GeminiExtractor()
    provide(LLMExtraction, impl)
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {"LLMExtraction": {"mode": "http", "url": "http://llm-extractor:8080"}}
    )
    os.environ["CARAVAN_RPC_SHARED_SECRET"] = "secret-v2"

    opener = _fake_open({"ok": True, "result": {"vendor": "remote-vendor", "total": 99.5}})
    with patch("caravan_rpc._proxy._open_request", side_effect=opener):
        with trace_context("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "rojo=1"):
            result = client(LLMExtraction).extract(raw_ocr=FakeRawOcr(text="http test"))

    assert isinstance(result, FakeInvoiceExtraction)
    assert result.vendor == "remote-vendor"
    assert impl.calls == 0

    req, timeout = opener.captured[0]
    assert timeout == 30.0
    assert req.full_url == "http://llm-extractor:8080/_caravan/rpc/LLMExtraction/extract"
    assert req.get_method() == "POST"
    assert req.get_header("Content-type") == "application/json"
    assert req.get_header("X-caravan-rpc-version") == "2"
    assert req.get_header("X-caravan-rpc-interface") == "LLMExtraction"
    assert req.get_header("Authorization") == "Bearer secret-v2"
    assert req.get_header("Traceparent") == "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
    assert req.get_header("Tracestate") == "rojo=1"
    # Omitted optional `table_extraction` is omitted on the wire.
    assert json.loads(req.data) == {"args": {"raw_ocr": {"text": "http test"}}}


def test_http_mode_async_method_dispatch_preserves_trace():
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {"LLMExtraction": {"mode": "http", "url": "http://llm:8080"}}
    )
    opener = _fake_open({"ok": True, "result": "pong-async"})

    async def _call() -> str:
        with trace_context("00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", "k=v"):
            return await client(LLMExtraction).extract_async(text="hi")

    with patch("caravan_rpc._proxy._open_request", side_effect=opener):
        out = asyncio.run(_call())

    assert out == "pong-async"
    req, _ = opener.captured[0]
    assert req.get_header("Traceparent") == "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"


def test_http_mode_four_error_categories():
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {"LLMExtraction": {"mode": "http", "url": "http://x:1"}}
    )

    # 1. Remote error with details on HTTP 200 ok:false.
    opener = _fake_open(
        {
            "ok": False,
            "error": {
                "code": "ValidationFailed",
                "message": "bad invoice",
                "details": {"field": "amount"},
            },
        }
    )
    with patch("caravan_rpc._proxy._open_request", side_effect=opener):
        with pytest.raises(RpcRemoteError) as exc_info:
            client(LLMExtraction).extract()
    assert exc_info.value.code == "ValidationFailed"
    assert exc_info.value.has_details is True
    assert exc_info.value.details == {"field": "amount"}

    wire_headers = {"X-Caravan-Rpc-Version": "2", "Content-Type": "application/json"}

    # 2. Auth error on HTTP 401 (subclasses RpcContractError).
    def _raise_401(req, timeout=None):
        raise urllib.error.HTTPError(
            req.full_url,
            401,
            "Unauthorized",
            wire_headers,
            io.BytesIO(
                json.dumps(
                    {"ok": False, "error": {"code": "unauthenticated", "message": "bad token"}}
                ).encode()
            ),
        )

    with patch("caravan_rpc._proxy._open_request", side_effect=_raise_401):
        with pytest.raises(RpcAuthError) as auth_exc:
            client(LLMExtraction).extract()
    assert isinstance(auth_exc.value, RpcContractError)
    assert auth_exc.value.status == 401
    assert auth_exc.value.code == "unauthenticated"

    # 2b. HTTP 401 without Wire headers drops the code (never invents "unauthenticated").
    def _raise_401_no_headers(req, timeout=None):
        raise urllib.error.HTTPError(
            req.full_url,
            401,
            "Unauthorized",
            {},
            io.BytesIO(
                json.dumps(
                    {"ok": False, "error": {"code": "unauthenticated", "message": "bad token"}}
                ).encode()
            ),
        )

    with patch("caravan_rpc._proxy._open_request", side_effect=_raise_401_no_headers):
        with pytest.raises(RpcAuthError) as auth_no_hdr:
            client(LLMExtraction).extract()
    assert auth_no_hdr.value.status == 401
    assert auth_no_hdr.value.code == ""

    # 3. Contract error on HTTP 400 / 404 / 413.
    def _raise_413(req, timeout=None):
        raise urllib.error.HTTPError(
            req.full_url,
            413,
            "Payload Too Large",
            wire_headers,
            io.BytesIO(
                json.dumps(
                    {"ok": False, "error": {"code": "payload-too-large", "message": "too big"}}
                ).encode()
            ),
        )

    with patch("caravan_rpc._proxy._open_request", side_effect=_raise_413):
        with pytest.raises(RpcContractError) as con_exc:
            client(LLMExtraction).extract()
    assert not isinstance(con_exc.value, RpcAuthError)
    assert con_exc.value.status == 413
    assert con_exc.value.code == "payload-too-large"

    # 4. Transport error on HTTP 500 (even with error JSON envelope — never promoted to remote!).
    def _raise_500(req, timeout=None):
        raise urllib.error.HTTPError(
            req.full_url,
            500,
            "Internal Server Error",
            wire_headers,
            io.BytesIO(
                json.dumps(
                    {"ok": False, "error": {"code": "internal", "message": "boom"}}
                ).encode()
            ),
        )

    with patch("caravan_rpc._proxy._open_request", side_effect=_raise_500):
        with pytest.raises(RpcTransportError, match="HTTP 500") as tr_exc:
            client(LLMExtraction).extract()
    assert tr_exc.value.status == 500
    assert tr_exc.value.code == "internal"


def test_http_mode_malformed_200_envelopes_raise_transport_error():
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {"LLMExtraction": {"mode": "http", "url": "http://x:1"}}
    )
    bad_cases = [
        (b"{not json", None),
        ({"ok": None, "error": {"code": "Bad", "message": "m"}}, None),
        ({"ok": False, "error": {"code": "Bad"}}, None),
        ({"ok": False, "error": {"code": "Bad", "message": None}}, None),
        ({"ok": True}, None),
        ({"ok": True, "result": {"vendor": "v", "total": 1.0}}, {"Content-Type": "application/json"}),
    ]
    for payload, hdrs in bad_cases:
        opener = _fake_open(payload, headers=hdrs)
        with patch("caravan_rpc._proxy._open_request", side_effect=opener):
            with pytest.raises(RpcTransportError) as exc_info:
                client(LLMExtraction).extract()
        assert exc_info.value.status == 200


@pytest.mark.parametrize("number", ["1e999", "9" * 310])
def test_nonfinite_nested_error_details_are_transport_errors(number):
    body = (
        '{"ok":false,"error":{"code":"Range","message":"range","details":{"values":['
        + number + "]}}}"
    ).encode()
    with patch("caravan_rpc._proxy._open_request", side_effect=_fake_open(body)):
        with pytest.raises(RpcTransportError) as exc_info:
            client(LLMExtraction, url="http://fixture").extract()
    assert exc_info.value.status == 200


def test_finite_error_details_keep_integer_precision_and_float_type():
    body = (
        b'{"ok":false,"error":{"code":"Range","message":"range",'
        b'"details":{"values":[9007199254740991,1e18]}}}'
    )
    with patch("caravan_rpc._proxy._open_request", side_effect=_fake_open(body)):
        with pytest.raises(RpcRemoteError) as exc_info:
            client(LLMExtraction, url="http://fixture").extract()
    exact, approx = exc_info.value.details["values"]
    assert type(exact) is int and exact == 9007199254740991
    assert type(approx) is float and approx == 1e18


def test_typed_result_decoder_recursion_is_a_transport_error():
    opener = _fake_open({"ok": True, "result": {"vendor": "v", "total": 1.0}})
    with (
        patch("caravan_rpc._proxy._open_request", side_effect=opener),
        patch.object(_codec, "decode_return", side_effect=RecursionError("decoder limit")),
        pytest.raises(RpcTransportError) as exc_info,
    ):
        client(LLMExtraction, url="http://fixture").extract()
    assert exc_info.value.status == 200
    assert isinstance(exc_info.value.__cause__, RecursionError)


def test_http_mode_url_error_and_timeout_raise_transport_error():
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {"LLMExtraction": {"mode": "http", "url": "http://x:1"}}
    )

    def _refuse(req, timeout=None):
        raise urllib.error.URLError("Connection refused")

    with patch("caravan_rpc._proxy._open_request", side_effect=_refuse):
        with pytest.raises(RpcTransportError, match="Connection refused") as exc_info:
            client(LLMExtraction).extract()
    assert exc_info.value.status == 0


def test_lambda_mode_returns_sigv4_dispatcher():
    pytest.importorskip("botocore")
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "LLMExtraction": {
                "mode": "lambda",
                "function_url": "https://abc.lambda-url.us-east-1.on.aws/",
            }
        }
    )
    proxy = client(LLMExtraction)
    assert callable(proxy.extract)
    # A call goes to the SigV4 dispatcher chosen for the function address.
    dispatcher = proxy._target("extract")
    assert dispatcher.__name__ == "LLMExtraction.extract"


def test_malformed_peers_env_var_raises_at_proxy_construction():
    os.environ["CARAVAN_RPC_PEERS"] = "this is not json"
    with pytest.raises(StartupRefusal) as refused:
        client(LLMExtraction)
    assert refused.value.code == "peers-invalid"
    assert refused.value.names == ("CARAVAN_RPC_PEERS",)
    assert str(refused.value) == "caravan-rpc: refused: peers-invalid: CARAVAN_RPC_PEERS"
