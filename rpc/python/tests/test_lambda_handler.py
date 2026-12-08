"""Tests for Wire 2 Lambda entry point, async methods, and compiler-emitted settings."""

from __future__ import annotations

import asyncio
import base64
import collections
import concurrent.futures
import dataclasses
import enum
import json
import os
import threading
import time
from typing import Annotated, Any, NewType
from unittest.mock import patch

import pytest
from pydantic import (
    AfterValidator,
    BaseModel,
    BeforeValidator,
    ConfigDict,
    Field,
    RootModel,
    model_validator,
)
from pydantic.dataclasses import dataclass as pydantic_dataclass

from caravan_rpc import (
    ContractBindingError,
    RpcRemoteError,
    RpcTransportError,
    StartupRefusal,
    _codec,
    _registry,
    _startup,
    client,
    current_trace_context,
    lambda_handler as lh_mod,
    provide,
    trace_context,
    wagon,
)
from caravan_rpc._wire import AUTH_PROVIDER, WireServer


class BlobPayload(BaseModel):
    name: str
    data: bytes


@wagon
class ValidateExtraction:
    def validate(self, payload: BlobPayload, count: int = 1) -> BlobPayload: ...

    async def validate_async(self, text: str, delay_ms: int = 0) -> dict[str, str]: ...

    def fail_custom(self) -> str: ...


class ValidatorImpl:
    def __init__(self) -> None:
        self.calls = 0

    def validate(self, payload: BlobPayload, count: int = 1) -> BlobPayload:
        self.calls += 1
        return BlobPayload(name=f"{payload.name}:{count}", data=payload.data)

    async def validate_async(self, text: str, delay_ms: int = 0) -> dict[str, str]:
        self.calls += 1
        if delay_ms > 0:
            await asyncio.sleep(delay_ms / 1000.0)
        tc = current_trace_context()
        return {
            "text": text,
            "traceparent": tc.traceparent,
            "tracestate": tc.tracestate,
        }

    def fail_custom(self) -> str:
        raise RpcRemoteError("InvalidDoc", "missing field", details={"field": "id"})


@pytest.fixture(autouse=True)
def _isolate():
    _registry.clear()
    _codec._clear_cache()
    env_keys = (
        "CARAVAN_RPC_PEERS",
        "CARAVAN_RPC_ROLE",
        "CARAVAN_RPC_SHARED_SECRET",
        "CARAVAN_RPC_MAX_BODY_BYTES",
        "CARAVAN_RPC_LAMBDA_INTERFACE",
        "CARAVAN_RPC_LAMBDA_INTERFACE_MODULE",
        "CARAVAN_RPC_LAMBDA_IMPL",
        "AWS_ACCESS_KEY_ID",
        "AWS_SECRET_ACCESS_KEY",
        "AWS_SESSION_TOKEN",
    )
    for k in env_keys:
        os.environ.pop(k, None)
    lh_mod.reload_from_env()
    # A test sets its environment next; it reads the settings as a new process would.
    _startup._reset_for_tests()
    yield
    _registry.clear()
    _codec._clear_cache()
    for k in env_keys:
        os.environ.pop(k, None)
    lh_mod.reload_from_env()


def _make_event(
    path: str,
    *,
    method: str = "POST",
    headers: dict[str, str] | None = None,
    body: str | bytes = "",
    is_base64: bool = False,
    iam: bool = True,
) -> dict:
    """A Function URL v2.0 event; ``iam`` adds the caller identity AWS sets under ``AWS_IAM``."""
    if isinstance(body, bytes):
        if is_base64:
            body_str = base64.b64encode(body).decode("ascii")
        else:
            body_str = body.decode("utf-8")
    else:
        body_str = body
    request_context: dict = {"http": {"method": method, "path": path}}
    if iam:
        request_context["authorizer"] = {
            "iam": {
                "accessKey": "AKIAIOSFODNN7EXAMPLE",
                "accountId": "111122223333",
                "callerId": "AIDACKCEVSQ6C2EXAMPLE",
                "userArn": "arn:aws:iam::111122223333:user/caller",
                "userId": "AIDACKCEVSQ6C2EXAMPLE",
            }
        }
    return {
        "version": "2.0",
        "rawPath": path,
        "headers": headers or {},
        "requestContext": request_context,
        "body": body_str,
        "isBase64Encoded": is_base64,
    }


@pytest.mark.parametrize(("code", "message"), [("", "failure"), (7, "failure"), ("Example", None)])
def test_lambda_invalid_logical_error_returns_internal(code, message):
    service = ValidatorImpl()
    provide(ValidateExtraction, service)
    handler = lh_mod.make_lambda_handler(ValidateExtraction)
    event = _make_event(
        "/_caravan/rpc/ValidateExtraction/fail_custom",
        headers={
            "content-type": "application/json",
            "x-caravan-rpc-version": "2",
            "x-caravan-rpc-interface": "ValidateExtraction",
        },
        body='{"args":{}}',
    )
    with patch.object(service, "fail_custom", side_effect=RpcRemoteError(code, message)):
        response = handler(event, None)
    assert response["statusCode"] == 500
    assert response["headers"]["X-Caravan-Rpc-Version"] == "2"
    payload = json.loads(response["body"])
    assert payload["ok"] is False
    assert payload["error"]["code"] == "internal"
    assert isinstance(payload["error"]["message"], str)


def _drive_wire_core(ws: WireServer, event: dict) -> dict:
    """Send a Function URL event straight to a wire core, as the adapter does."""
    http_ctx = event["requestContext"]["http"]
    resp = ws.handle_request(
        http_ctx["method"],
        http_ctx["path"],
        event["headers"],
        lambda limit: lh_mod._decode_event_body(event, limit),
        platform_identity=lh_mod.platform_identity(event),
    )
    return {"statusCode": resp.status, "headers": resp.headers, "body": resp.body.decode("utf-8")}


def test_wire_core_draining_health_is_503_with_no_interface_names():
    # Draining is the owner's state (a stop signal, a host's drain request); the
    # wire core answers it, so this drives WireServer directly.
    provide(ValidateExtraction, ValidatorImpl())
    ws = WireServer(auth_mode=AUTH_PROVIDER)
    ws.register(ValidateExtraction)
    assert _drive_wire_core(ws, _make_event("/_caravan/health", method="GET"))["statusCode"] == 200

    # Step 3: draining returns 503 with zero interface names.
    ws.set_draining(True)
    d_resp = _drive_wire_core(ws, _make_event("/_caravan/health", method="GET"))
    assert d_resp["statusCode"] == 503
    assert "ValidateExtraction" not in d_resp["body"]


def test_lambda_handler_health_and_8_step_precedence():
    provide(ValidateExtraction, ValidatorImpl())
    handler = lh_mod.make_lambda_handler(ValidateExtraction, max_body_bytes=128)

    # Ready health.
    h_resp = handler(_make_event("/_caravan/health", method="GET"), None)
    assert h_resp["statusCode"] == 200
    assert h_resp["headers"]["X-Caravan-Rpc-Version"] == "2"
    assert json.loads(h_resp["body"]) == {"ok": True}

    # Step 1: missing version beats oversized body & unknown route.
    s1 = handler(
        _make_event(
            "/_caravan/rpc/Unknown/missing",
            headers={"content-type": "application/json"},
            body="x" * 500,
        ),
        None,
    )
    assert s1["statusCode"] == 400
    assert json.loads(s1["body"])["error"]["code"] == "unsupported-version"

    # Step 2 skipped under AUTH_PROVIDER -> Step 4 unknown-interface without Authorization.
    s4 = handler(
        _make_event(
            "/_caravan/rpc/Unknown/missing",
            headers={"x-caravan-rpc-version": "2", "content-type": "application/json"},
            body="x" * 500,
        ),
        None,
    )
    assert s4["statusCode"] == 404
    assert json.loads(s4["body"])["error"]["code"] == "unknown-interface"

    # Step 5: interface mismatch beats oversized body.
    s5 = handler(
        _make_event(
            "/_caravan/rpc/ValidateExtraction/validate",
            headers={
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "ValidateExtraction@1.0.0",
                "content-type": "application/json",
            },
            body="x" * 500,
        ),
        None,
    )
    assert s5["statusCode"] == 400
    assert json.loads(s5["body"])["error"]["code"] == "interface-mismatch"

    # Step 6: 413 payload-too-large.
    s6 = handler(
        _make_event(
            "/_caravan/rpc/ValidateExtraction/validate",
            headers={
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "ValidateExtraction",
                "content-type": "application/json",
            },
            body='{"args":{"pad":"' + "a" * 200 + '"}}',
        ),
        None,
    )
    assert s6["statusCode"] == 413
    assert json.loads(s6["body"])["error"]["code"] == "payload-too-large"


def test_lambda_handler_async_base64_and_compiler_env_vars():
    # Exact env vars emitted by the compiler for Lambda seams (including empty INTERFACE_MODULE).
    os.environ["CARAVAN_RPC_ROLE"] = "peer-ValidateExtraction"
    os.environ["CARAVAN_RPC_LAMBDA_INTERFACE"] = "ValidateExtraction"
    os.environ["CARAVAN_RPC_LAMBDA_IMPL"] = f"{__name__}:ValidatorImpl"
    os.environ["CARAVAN_RPC_LAMBDA_INTERFACE_MODULE"] = ""
    lh_mod.reload_from_env()

    # Self-call guard: even when CARAVAN_RPC_PEERS lists Lambda mode for ValidateExtraction,
    # CARAVAN_RPC_ROLE=peer-ValidateExtraction routes locally.
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "ValidateExtraction": {
                "mode": "lambda",
                "function_url": "https://abc123.lambda-url.us-east-1.on.aws/",
            }
        }
    )
    local_res = client(ValidateExtraction).validate(
        payload=BlobPayload(name="local", data=b"\xff\x00")
    )
    assert local_res == BlobPayload(name="local:1", data=b"\xff\x00")

    # Invoke via Lambda Function URL event with isBase64Encoded=True and async def + trace.
    ev_async = _make_event(
        "/_caravan/rpc/ValidateExtraction/validate_async",
        headers={
            "content-type": "application/json",
            "x-caravan-rpc-version": "2",
            "x-caravan-rpc-interface": "ValidateExtraction",
            "traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
            "tracestate": "congo=t61rcWkgMzE",
        },
        body=json.dumps({"args": {"text": "from-lambda", "delay_ms": 5}}).encode("utf-8"),
        is_base64=True,
    )
    resp = lh_mod.lambda_handler(ev_async, None)
    assert resp["statusCode"] == 200
    assert json.loads(resp["body"]) == {
        "ok": True,
        "result": {
            "text": "from-lambda",
            "traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
            "tracestate": "congo=t61rcWkgMzE",
        },
    }


def test_local_end_to_end_sigv4_lambda_client_to_lambda_handler():
    """Exercise compiler-emitted mode='lambda' + function_url end-to-end locally."""
    pytest.importorskip("botocore")
    provide(ValidateExtraction, ValidatorImpl())

    # Settings are read once, at first use, so they are in place before the handler.
    os.environ["AWS_ACCESS_KEY_ID"] = "AKIAIOSFODNN7EXAMPLE"
    os.environ["AWS_SECRET_ACCESS_KEY"] = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "ValidateExtraction": {
                "mode": "lambda",
                "function_url": "https://abc123.lambda-url.us-east-1.on.aws/",
            }
        }
    )
    # The caller side of this test stands for a different process from the
    # function. A live handler owns ValidateExtraction, which would make the
    # caller's own client local, so each request builds the handler after the
    # caller has chosen the function and discards it once it has answered.
    captured_auth: list[str] = []

    def _bridge_to_lambda(req, timeout=None):
        auth_hdr = req.get_header("Authorization") or ""
        captured_auth.append(auth_hdr)
        # Forward the signed HTTP request directly into the Lambda Function URL handler.
        from urllib.parse import urlsplit

        path = urlsplit(req.full_url).path
        headers = {k.lower(): v for k, v in req.header_items()}
        event = _make_event(
            path,
            method=req.get_method(),
            headers=headers,
            body=req.data,
            is_base64=True,
        )
        out = lh_mod.make_lambda_handler(ValidateExtraction)(event, None)

        class _Resp:
            status = out["statusCode"]
            headers = out["headers"]

            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

            def read(self) -> bytes:
                return out["body"].encode("utf-8")

        return _Resp()

    with patch("caravan_rpc._proxy._open_request", side_effect=_bridge_to_lambda):
        # 1. Sync nested bytes round-trip.
        res = client(ValidateExtraction).validate(
            payload=BlobPayload(name="doc", data=b"\xff\x00\xfe\x80"),
            count=3,
        )
        assert res == BlobPayload(name="doc:3", data=b"\xff\x00\xfe\x80")

        # 2. Async method with W3C trace propagation.
        async def _call_async():
            with trace_context("00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", "a=b"):
                return await client(ValidateExtraction).validate_async(text="sigv4-async")

        ares = asyncio.run(_call_async())
        assert ares == {
            "text": "sigv4-async",
            "traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
            "tracestate": "a=b",
        }

        # 3. Logical error with details on HTTP 200 ok:false.
        with pytest.raises(RpcRemoteError) as exc_info:
            client(ValidateExtraction).fail_custom()
        assert exc_info.value.code == "InvalidDoc"
        assert exc_info.value.details == {"field": "id"}

    assert len(captured_auth) == 3
    assert all(hdr.startswith("AWS4-HMAC-SHA256 ") for hdr in captured_auth)


@wagon
class FloatSeam:
    def scale(self, factor: float) -> float: ...


class FloatImpl:
    def scale(self, factor: float) -> float:
        return factor


def test_lambda_handler_not_ready_before_provider_and_handles_float_overflow():
    # The serving checks refuse an interface with no implementation by name.
    with pytest.raises(StartupRefusal) as refused:
        lh_mod.make_lambda_handler(FloatSeam)
    assert (refused.value.code, refused.value.names) == ("no-provider", ("FloatSeam",))

    # The wire core, driven directly without the serving checks, still answers
    # 503 until a provider is registered.
    ws = WireServer(auth_mode=AUTH_PROVIDER)
    ws.register(FloatSeam)

    # Before provide(FloatSeam, ...), health and RPC both return 503 unavailable.
    h_before = _drive_wire_core(ws, _make_event("/_caravan/health", method="GET"))
    assert h_before["statusCode"] == 503
    assert "FloatSeam" not in h_before["body"]
    assert json.loads(h_before["body"])["error"]["code"] == "unavailable"

    rpc_before = _drive_wire_core(
        ws,
        _make_event(
            "/_caravan/rpc/FloatSeam/scale",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "FloatSeam",
            },
            body='{"args":{"factor":1.0}}',
        ),
    )
    assert rpc_before["statusCode"] == 503
    assert "FloatSeam" not in rpc_before["body"]
    assert json.loads(rpc_before["body"])["error"]["code"] == "unavailable"

    # Once provided, the public factory builds the handler: health returns 200
    # and a huge integer overflowing float returns 400 bad-argument.
    provide(FloatSeam, FloatImpl())
    assert _drive_wire_core(ws, _make_event("/_caravan/health", method="GET"))["statusCode"] == 200
    handler = lh_mod.make_lambda_handler(FloatSeam)
    h_after = handler(_make_event("/_caravan/health", method="GET"), None)
    assert h_after["statusCode"] == 200
    assert json.loads(h_after["body"]) == {"ok": True}

    overflow_resp = handler(
        _make_event(
            "/_caravan/rpc/FloatSeam/scale",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "FloatSeam",
            },
            body='{"args":{"factor":' + ("9" * 400) + "}}",
        ),
        None,
    )
    assert overflow_resp["statusCode"] == 400
    assert json.loads(overflow_resp["body"])["error"]["code"] == "bad-argument"


def test_lambda_client_enforces_deadline_across_credential_lookup():
    pytest.importorskip("botocore")
    from botocore.credentials import Credentials
    from botocore.session import Session

    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "FloatSeam": {
                "mode": "lambda",
                "function_url": "https://abc123.lambda-url.us-east-1.on.aws/",
                "timeout_ms": 200,
            }
        }
    )

    fake_creds = Credentials("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")

    # 1. Credential lookup taking 350ms against a 200ms deadline must fail near 200ms
    # and never succeed at 351ms.
    def _slow_creds_over_budget(self):
        time.sleep(0.35)
        return fake_creds

    opened_calls: list[float] = []

    class _OkResp:
        status = 200
        headers = {"Content-Type": "application/json", "X-Caravan-Rpc-Version": "2"}

        def __enter__(self):
            return self

        def __exit__(self, *exc):
            return False

        def read(self) -> bytes:
            return b'{"ok":true,"result":2.0}'

    def _fake_ok_open(req, timeout=None):
        opened_calls.append(timeout)
        return _OkResp()

    with (
        patch.object(Session, "get_credentials", autospec=True, side_effect=_slow_creds_over_budget),
        patch("caravan_rpc._proxy._open_request", side_effect=_fake_ok_open),
    ):
        t0 = time.monotonic()
        with pytest.raises(RpcTransportError) as err_over:
            client(FloatSeam).scale(factor=2.0)
        elapsed_over = time.monotonic() - t0
    assert err_over.value.status == 0
    assert elapsed_over <= 0.29
    assert opened_calls == []

    # 2. Credential lookup taking 150ms leaves only ~50ms for the HTTP request.
    def _slow_creds_partial(self):
        time.sleep(0.15)
        return fake_creds

    def _slow_http_after_creds(req, timeout=None):
        opened_calls.append(timeout)
        time.sleep(min(0.1, timeout if timeout is not None else 0.1))
        raise TimeoutError("timed out")

    with (
        patch.object(Session, "get_credentials", autospec=True, side_effect=_slow_creds_partial),
        patch("caravan_rpc._proxy._open_request", side_effect=_slow_http_after_creds),
    ):
        t0 = time.monotonic()
        with pytest.raises(RpcTransportError) as err_part:
            client(FloatSeam).scale(factor=2.0)
        elapsed_part = time.monotonic() - t0
    assert err_part.value.status == 0
    assert elapsed_part <= 0.29
    assert len(opened_calls) == 1
    assert opened_calls[0] is not None and opened_calls[0] <= 0.08


def test_lambda_credential_provider_failures_map_to_transport_error():
    pytest.importorskip("botocore")
    from botocore.exceptions import CredentialRetrievalError
    from botocore.session import Session

    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "FloatSeam": {
                "mode": "lambda",
                "function_url": "https://abc123.lambda-url.us-east-1.on.aws/",
            }
        }
    )

    cred_err = CredentialRetrievalError(provider="imds", error_msg="metadata service down")

    # 1. Failure raised by get_credentials().
    with patch.object(Session, "get_credentials", autospec=True, side_effect=cred_err):
        with pytest.raises(RpcTransportError) as exc1:
            client(FloatSeam).scale(factor=1.0)
    assert exc1.value.status == 0
    assert exc1.value.__cause__ is cred_err

    # 2. Failure raised by get_frozen_credentials() during refresh.
    class _FailingCreds:
        def get_frozen_credentials(self):
            raise cred_err

    with patch.object(Session, "get_credentials", autospec=True, return_value=_FailingCreds()):
        with pytest.raises(RpcTransportError) as exc2:
            client(FloatSeam).scale(factor=1.0)
    assert exc2.value.status == 0
    assert exc2.value.__cause__ is cred_err


def test_async_lambda_call_starts_deadline_before_executor_wait():
    pytest.importorskip("botocore")
    from botocore.session import Session

    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "ValidateExtraction": {
                "mode": "lambda",
                "function_url": "https://abc123.lambda-url.us-east-1.on.aws/",
                "timeout_ms": 200,
            }
        }
    )

    cred_calls: list[float] = []
    open_calls: list[float] = []

    def _rec_creds(self):
        cred_calls.append(time.monotonic())
        raise AssertionError("credentials must not be fetched after deadline")

    def _rec_open(req, timeout=None):
        open_calls.append(time.monotonic())
        raise AssertionError("transport must not be called after deadline")

    async def _run() -> float:
        loop = asyncio.get_running_loop()
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
            loop.set_default_executor(pool)
            blocker = loop.run_in_executor(pool, time.sleep, 0.35)
            await asyncio.sleep(0.02)
            t0 = time.monotonic()
            with (
                patch.object(Session, "get_credentials", autospec=True, side_effect=_rec_creds),
                patch("caravan_rpc._proxy._open_request", side_effect=_rec_open),
            ):
                with pytest.raises(RpcTransportError) as exc_info:
                    await client(ValidateExtraction).validate_async(text="busy")
            elapsed = time.monotonic() - t0
            assert exc_info.value.status == 0
            await blocker
            await asyncio.sleep(0.03)
            return elapsed

    elapsed = asyncio.run(_run())
    assert elapsed <= 0.29
    assert cred_calls == []
    assert open_calls == []


def test_async_lambda_cancellation_during_creds_or_signing_sends_zero_requests():
    pytest.importorskip("botocore")
    from botocore.auth import SigV4Auth
    from botocore.credentials import Credentials
    from botocore.session import Session

    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "ValidateExtraction": {
                "mode": "lambda",
                "function_url": "https://abc123.lambda-url.us-east-1.on.aws/",
                "timeout_ms": 5000,
            }
        }
    )

    fake_creds = Credentials("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY")

    # 1. Cancel while credential lookup is blocked -> zero transport calls after creds unblock.
    creds_entered = threading.Event()
    release_creds = threading.Event()
    open_calls: list[float] = []

    def _blocked_creds(self):
        creds_entered.set()
        release_creds.wait(timeout=5.0)
        return fake_creds

    def _rec_open(req, timeout=None):
        open_calls.append(time.monotonic())
        raise AssertionError("transport must not be called after cancellation")

    async def _run_cancel_creds() -> None:
        with (
            patch.object(Session, "get_credentials", autospec=True, side_effect=_blocked_creds),
            patch("caravan_rpc._proxy._open_request", side_effect=_rec_open),
        ):
            task = asyncio.create_task(client(ValidateExtraction).validate_async(text="c1"))
            while not creds_entered.is_set():
                await asyncio.sleep(0.01)
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await task
            release_creds.set()
            await asyncio.sleep(0.1)

    try:
        asyncio.run(_run_cancel_creds())
        assert open_calls == []
    finally:
        release_creds.set()

    # 2. Cancel during SigV4 signing -> zero transport calls after signing completes.
    sign_entered = threading.Event()
    release_sign = threading.Event()
    real_add_auth = SigV4Auth.add_auth

    def _blocked_sign(self, request):
        sign_entered.set()
        release_sign.wait(timeout=5.0)
        return real_add_auth(self, request)

    async def _run_cancel_sign() -> None:
        with (
            patch.object(Session, "get_credentials", autospec=True, return_value=fake_creds),
            patch.object(SigV4Auth, "add_auth", autospec=True, side_effect=_blocked_sign),
            patch("caravan_rpc._proxy._open_request", side_effect=_rec_open),
        ):
            task = asyncio.create_task(client(ValidateExtraction).validate_async(text="c2"))
            while not sign_entered.is_set():
                await asyncio.sleep(0.01)
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await task
            release_sign.set()
            await asyncio.sleep(0.1)

    try:
        asyncio.run(_run_cancel_sign())
        assert open_calls == []
    finally:
        release_sign.set()


@wagon
class LambdaKeywordSeam:
    def due(self, deadline: int) -> int: ...

    async def flag(self, aborted: bool, method_name: str) -> str: ...


def test_lambda_client_allows_sdk_colliding_keyword_names():
    pytest.importorskip("botocore")
    os.environ["AWS_ACCESS_KEY_ID"] = "AKIAIOSFODNN7EXAMPLE"
    os.environ["AWS_SECRET_ACCESS_KEY"] = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
    os.environ["CARAVAN_RPC_PEERS"] = json.dumps(
        {
            "LambdaKeywordSeam": {
                "mode": "lambda",
                "function_url": "https://abc123.lambda-url.us-east-1.on.aws/",
            }
        }
    )

    class _EchoResp:
        def __init__(self, body: bytes) -> None:
            self.status = 200
            self.headers = {"Content-Type": "application/json", "X-Caravan-Rpc-Version": "2"}
            self._body = body

        def __enter__(self):
            return self

        def __exit__(self, *exc):
            return False

        def read(self) -> bytes:
            return self._body

    def _fake_open(req, timeout=None):
        args = json.loads(req.data)["args"]
        if "deadline" in args:
            return _EchoResp(json.dumps({"ok": True, "result": args["deadline"]}).encode("utf-8"))
        res = f"{args['aborted']}:{args['method_name']}"
        return _EchoResp(json.dumps({"ok": True, "result": res}).encode("utf-8"))

    with patch("caravan_rpc._proxy._open_request", side_effect=_fake_open):
        assert client(LambdaKeywordSeam).due(deadline=7) == 7
        assert (
            asyncio.run(client(LambdaKeywordSeam).flag(aborted=False, method_name="count"))
            == "False:count"
        )


@wagon
class LambdaCodecContractSeam:
    def str_first(self, v: str | bytes) -> str | bytes: ...

    def bytes_first(self, v: bytes | str) -> bytes | str: ...

    def before_int(self, n: Annotated[int, BeforeValidator(int)]) -> int: ...

    def echo_root_bytes(self, r: RootModel[list[bytes]]) -> RootModel[list[bytes]]: ...

    def echo_set_bytes(self, s: set[bytes]) -> set[bytes]: ...

    def echo_deque_bytes(
        self, d: collections.deque[bytes]
    ) -> collections.deque[bytes]: ...


class LambdaCodecContractImpl:
    def str_first(self, v: str | bytes) -> str | bytes:
        assert type(v) is str
        return v

    def bytes_first(self, v: bytes | str) -> bytes | str:
        assert type(v) is bytes
        return v

    def before_int(self, n: int) -> int:
        assert type(n) is int
        return n

    def echo_root_bytes(self, r: RootModel[list[bytes]]) -> RootModel[list[bytes]]:
        assert r.root == [b"\xff\x00", b"\x01"]
        return r

    def echo_set_bytes(self, s: set[bytes]) -> set[bytes]:
        assert s == {b"\xff\x00"}
        return s

    def echo_deque_bytes(
        self, d: collections.deque[bytes]
    ) -> collections.deque[bytes]:
        assert type(d) is collections.deque
        assert list(d) == [b"\xff\x00", b"\x01"]
        return d


def test_lambda_handler_roundtrips_rootmodel_collections_unions_and_before_validator():
    provide(LambdaCodecContractSeam, LambdaCodecContractImpl())
    handler = lh_mod.make_lambda_handler(LambdaCodecContractSeam)

    def _invoke(method: str, args: dict) -> tuple[int, dict]:
        ev = _make_event(
            f"/_caravan/rpc/LambdaCodecContractSeam/{method}",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "LambdaCodecContractSeam",
            },
            body=json.dumps({"args": args}),
        )
        resp = handler(ev, None)
        return resp["statusCode"], json.loads(resp["body"])

    # Opposite union orders in both directions.
    _codec._clear_cache()
    assert _invoke("str_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})
    assert _invoke("bytes_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})
    _codec._clear_cache()
    assert _invoke("bytes_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})
    assert _invoke("str_first", {"v": "YWJj"}) == (200, {"ok": True, "result": "YWJj"})

    # BeforeValidator(int) rejects JSON string "7" with 400 bad-argument.
    code, body = _invoke("before_int", {"n": "7"})
    assert code == 400
    assert body["error"]["code"] == "bad-argument"
    assert _invoke("before_int", {"n": 7}) == (200, {"ok": True, "result": 7})

    # RootModel[list[bytes]], set[bytes], deque[bytes] round-trip identical JSON arrays.
    assert _invoke("echo_root_bytes", {"r": ["/wA=", "AQ=="]}) == (
        200,
        {"ok": True, "result": ["/wA=", "AQ=="]},
    )
    assert _invoke("echo_set_bytes", {"s": ["/wA="]}) == (
        200,
        {"ok": True, "result": ["/wA="]},
    )
    assert _invoke("echo_deque_bytes", {"d": ["/wA=", "AQ=="]}) == (
        200,
        {"ok": True, "result": ["/wA=", "AQ=="]},
    )


def _lambda_note_only(v: str) -> str:
    if not v.startswith("note:"):
        raise ValueError("not a note")
    return v


class LambdaPublic(BaseModel):
    label: str


class LambdaPublicSub(LambdaPublic):
    extra_field: str = "secret"


LambdaPublicView = NewType("LambdaPublicView", LambdaPublic)


class LambdaBeforeUnionModel(BaseModel):
    v: Annotated[str, AfterValidator(_lambda_note_only)] | bytes

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class LambdaCustomInitModel(BaseModel):
    x: Annotated[int, AfterValidator(lambda v: v + 1)]

    def __init__(self, **data: Any) -> None:
        super().__init__(**data)


class LambdaPriority(enum.IntEnum):
    LOW = 1
    HIGH = 2


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class LambdaExtraDC:
    n: int


@wagon
class LambdaNewTypeEnumSeam:
    def get_public(self) -> LambdaPublicView: ...

    def echo_before_union(self, m: LambdaBeforeUnionModel) -> LambdaBeforeUnionModel: ...

    def echo_custom_init(self, m: LambdaCustomInitModel) -> int: ...

    def echo_priority(self, p: LambdaPriority) -> LambdaPriority: ...

    def echo_extra_dc(self, d: LambdaExtraDC) -> LambdaExtraDC: ...


class LambdaNewTypeEnumImpl:
    def get_public(self) -> LambdaPublicView:
        return LambdaPublicSub(label="visible", extra_field="leak")  # type: ignore[return-value]

    def echo_before_union(self, m: LambdaBeforeUnionModel) -> LambdaBeforeUnionModel:
        assert type(m.v) is bytes
        assert m.v == b"\xff\x00"
        return m

    def echo_custom_init(self, m: LambdaCustomInitModel) -> int:
        return m.x

    def echo_priority(self, p: LambdaPriority) -> LambdaPriority:
        assert p is LambdaPriority.LOW
        return p

    def echo_extra_dc(self, d: LambdaExtraDC) -> LambdaExtraDC:
        assert d.n == 1
        return d


def test_lambda_handler_newtype_before_union_custom_init_intenum_and_closed_dc():
    provide(LambdaNewTypeEnumSeam, LambdaNewTypeEnumImpl())
    handler = lh_mod.make_lambda_handler(LambdaNewTypeEnumSeam)

    def _invoke(method: str, args: dict) -> tuple[int, dict]:
        ev = _make_event(
            f"/_caravan/rpc/LambdaNewTypeEnumSeam/{method}",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "LambdaNewTypeEnumSeam",
            },
            body=json.dumps({"args": args}),
        )
        resp = handler(ev, None)
        return resp["statusCode"], json.loads(resp["body"])

    # 1. NewType return omits subclass-only extra_field.
    assert _invoke("get_public", {}) == (200, {"ok": True, "result": {"label": "visible"}})

    # 2. Identity mode="before" model validator preserves validated str | bytes fallback.
    assert _invoke("echo_before_union", {"m": {"v": "/wA="}}) == (
        200,
        {"ok": True, "result": {"v": "/wA="}},
    )

    # 3. Custom __init__ calling super() runs field AfterValidator once (4 -> 5, not 6).
    assert _invoke("echo_custom_init", {"m": {"x": 4}}) == (200, {"ok": True, "result": 5})

    # 4. IntEnum rejects JSON 1 and uses declared string member "LOW" on input and output.
    code, body = _invoke("echo_priority", {"p": 1})
    assert code == 400
    assert body["error"]["code"] == "bad-argument"
    assert _invoke("echo_priority", {"p": "LOW"}) == (200, {"ok": True, "result": "LOW"})

    # 5. Pydantic dataclass with local extra="allow" is closed on the wire.
    code_ex, body_ex = _invoke("echo_extra_dc", {"d": {"n": 1, "label": "rejected"}})
    assert code_ex == 400
    assert body_ex["error"]["code"] == "bad-argument"
    assert _invoke("echo_extra_dc", {"d": {"n": 1}}) == (
        200,
        {"ok": True, "result": {"n": 1}},
    )


_lambda_init_log: list[str] = []


def _lambda_checked_inc(v: int) -> int:
    _lambda_init_log.append(f"inc:{v}")
    return v + 1


def _lambda_reject_long_bytes(v: bytes) -> bytes:
    if len(v) >= 2:
        raise ValueError("too long")
    return v


class LambdaCheckedInitModel(BaseModel):
    n: Annotated[int, AfterValidator(_lambda_checked_inc)]

    def __init__(self, **data: Any) -> None:
        _lambda_init_log.append("init")
        super().__init__(**data)
        if self.n < 0:
            raise ValueError("n must be non-negative")


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class LambdaPostInitClosedDC:
    n: int
    labels: dict[str, str] = Field(default_factory=dict)

    def __post_init__(self) -> None:
        self._cached_label = "server-only"
        self.computed_note = "server-only"


type LambdaBytesOrStr = Annotated[bytes, AfterValidator(_lambda_reject_long_bytes)] | str
type LambdaTwoLists = list[Annotated[bytes, AfterValidator(_lambda_reject_long_bytes)]] | list[str]


class LambdaBeforeReverseUnion(BaseModel):
    v: LambdaBytesOrStr

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class LambdaBeforeTwoLists(BaseModel):
    xs: LambdaTwoLists

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


@wagon
class LambdaInitUnionSeam:
    def checked_init(self, m: LambdaCheckedInitModel) -> int: ...

    def echo_post_init_dc(
        self, d: LambdaPostInitClosedDC
    ) -> LambdaPostInitClosedDC: ...

    def direct_bytes_or_str(self, v: LambdaBytesOrStr) -> LambdaBytesOrStr: ...

    def nested_bytes_or_str(
        self, m: LambdaBeforeReverseUnion
    ) -> LambdaBeforeReverseUnion: ...

    def direct_two_lists(self, xs: LambdaTwoLists) -> LambdaTwoLists: ...

    def nested_two_lists(
        self, m: LambdaBeforeTwoLists
    ) -> LambdaBeforeTwoLists: ...


class LambdaInitUnionImpl:
    def __init__(self) -> None:
        self.checked_calls = 0

    def checked_init(self, m: LambdaCheckedInitModel) -> int:
        self.checked_calls += 1
        return m.n

    def echo_post_init_dc(
        self, d: LambdaPostInitClosedDC
    ) -> LambdaPostInitClosedDC:
        assert d.n == 1
        assert d.labels == {"team": "blue"}
        assert d._cached_label == "server-only"
        d.method_attr = "server-only"
        return d

    def direct_bytes_or_str(self, v: LambdaBytesOrStr) -> LambdaBytesOrStr:
        assert type(v) is str
        return v

    def nested_bytes_or_str(
        self, m: LambdaBeforeReverseUnion
    ) -> LambdaBeforeReverseUnion:
        assert type(m.v) is str
        return m

    def direct_two_lists(self, xs: LambdaTwoLists) -> LambdaTwoLists:
        assert xs == ["/wA="] and type(xs[0]) is str
        return xs

    def nested_two_lists(
        self, m: LambdaBeforeTwoLists
    ) -> LambdaBeforeTwoLists:
        assert m.xs == ["/wA="] and type(m.xs[0]) is str
        return m


def test_lambda_handler_custom_init_closed_dc_and_nested_union():
    impl = LambdaInitUnionImpl()
    provide(LambdaInitUnionSeam, impl)
    handler = lh_mod.make_lambda_handler(LambdaInitUnionSeam)

    def _invoke(method: str, args: dict) -> tuple[int, dict]:
        ev = _make_event(
            f"/_caravan/rpc/LambdaInitUnionSeam/{method}",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "LambdaInitUnionSeam",
            },
            body=json.dumps({"args": args}),
        )
        resp = handler(ev, None)
        return resp["statusCode"], json.loads(resp["body"])

    # Rule 1: custom __init__ rejects n=-5 with 400 before method invocation; valid n=4 runs once each.
    _lambda_init_log.clear()
    code_neg, body_neg = _invoke("checked_init", {"m": {"n": -5}})
    assert code_neg == 400
    assert body_neg["error"]["code"] == "bad-argument"
    assert impl.checked_calls == 0

    _lambda_init_log.clear()
    assert _invoke("checked_init", {"m": {"n": 4}}) == (200, {"ok": True, "result": 5})
    assert impl.checked_calls == 1
    assert _lambda_init_log == ["init", "inc:4"]

    # Rule 2: closed dataclass preserves declared labels, excludes local state, rejects undeclared keys.
    code_ext, body_ext = _invoke("echo_post_init_dc", {"d": {"n": 1, "undeclared": "nope"}})
    assert code_ext == 400
    assert body_ext["error"]["code"] == "bad-argument"
    assert _invoke("echo_post_init_dc", {"d": {"n": 1, "labels": {"team": "blue"}}}) == (
        200,
        {"ok": True, "result": {"n": 1, "labels": {"team": "blue"}}},
    )

    # Rule 3: direct and nested union fallbacks select the same branch from original JSON.
    assert _invoke("direct_bytes_or_str", {"v": "/wA="}) == (
        200,
        {"ok": True, "result": "/wA="},
    )
    assert _invoke("nested_bytes_or_str", {"m": {"v": "/wA="}}) == (
        200,
        {"ok": True, "result": {"v": "/wA="}},
    )
    assert _invoke("direct_two_lists", {"xs": ["/wA="]}) == (
        200,
        {"ok": True, "result": ["/wA="]},
    )
    assert _invoke("nested_two_lists", {"m": {"xs": ["/wA="]}}) == (
        200,
        {"ok": True, "result": {"xs": ["/wA="]}},
    )
    code_bad, body_bad = _invoke("nested_bytes_or_str", {"m": {"v": 123}})
    assert code_bad == 400
    assert body_bad["error"]["code"] == "bad-argument"


def _count_lambda_entry_name(v: str) -> str:
    _lambda_init_log.append(f"field:{v}")
    if v == "bad-field":
        raise ValueError("invalid entry field")
    return v


class LambdaRecursiveEntry(BaseModel):
    name: Annotated[str, AfterValidator(_count_lambda_entry_name)]
    child: LambdaRecursiveEntry | None = None
    children: list[LambdaRecursiveEntry] = Field(default_factory=list)

    def __init__(self, **data: Any) -> None:
        _lambda_init_log.append(f"entry:{data.get('name')}")
        super().__init__(**data)
        if not self.name:
            raise ValueError("name must be non-empty")


LambdaRecursiveEntry.model_rebuild()


@dataclasses.dataclass
class LambdaMutableDC:
    n: int
    payload: bytes
    items: list[bytes]
    labels: dict[str, str] = dataclasses.field(default_factory=dict)


@dataclasses.dataclass(frozen=True)
class LambdaFrozenDC:
    n: int
    payload: bytes
    items: list[bytes]


@dataclasses.dataclass(slots=True)
class LambdaSlottedDC:
    n: int
    payload: bytes
    items: list[bytes]
    labels: dict[str, str] = dataclasses.field(default_factory=dict)
    _cached: str = dataclasses.field(init=False, repr=False)

    def __post_init__(self) -> None:
        self._cached = "server-only"


@dataclasses.dataclass(frozen=True, slots=True)
class LambdaFrozenSlottedDC:
    n: int
    payload: bytes
    items: list[bytes]


@pydantic_dataclass(frozen=True, slots=True)
class LambdaFrozenSlottedPydanticDC:
    n: int
    payload: bytes
    items: list[bytes]
    secret: str = Field(default="local", exclude=True)


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class LambdaBagDC:
    n: int
    labels: dict[str, str] = Field(default_factory=dict)

    def __post_init__(self) -> None:
        self._cached_label = "server-only"


type LambdaTextOrBytes = str | bytes
type LambdaBlob = bytes


class LambdaStrMinLenDirect(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: str | bytes
    items: list[str | bytes] = []


class LambdaStrMinLenBefore(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: str | bytes
    items: list[str | bytes] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class LambdaAliasedMinLenDirect(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: LambdaTextOrBytes
    items: list[LambdaTextOrBytes] = []


class LambdaAliasedMinLenBefore(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: LambdaTextOrBytes
    items: list[LambdaTextOrBytes] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class LambdaAliasedBlobBefore(BaseModel):
    v: LambdaBlob
    items: list[LambdaBlob] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


@wagon
class LambdaClosedStructAliasSeam:
    def echo_entry(self, entry: LambdaRecursiveEntry) -> LambdaRecursiveEntry: ...

    def fresh_bag(self, n: int) -> LambdaBagDC: ...

    def echo_mutable_dc(self, d: LambdaMutableDC) -> LambdaMutableDC: ...

    def echo_frozen_dc(self, d: LambdaFrozenDC) -> LambdaFrozenDC: ...

    def echo_slotted_dc(self, d: LambdaSlottedDC) -> LambdaSlottedDC: ...

    def echo_frozen_slotted_dc(self, d: LambdaFrozenSlottedDC) -> LambdaFrozenSlottedDC: ...

    def echo_frozen_slotted_pydantic_dc(
        self, d: LambdaFrozenSlottedPydanticDC
    ) -> LambdaFrozenSlottedPydanticDC: ...

    def echo_minlen_direct(self, m: LambdaStrMinLenDirect) -> LambdaStrMinLenDirect: ...

    def echo_minlen_before(
        self, m: LambdaStrMinLenBefore
    ) -> LambdaStrMinLenBefore: ...

    def echo_aliased_minlen_direct(
        self, m: LambdaAliasedMinLenDirect
    ) -> LambdaAliasedMinLenDirect: ...

    def echo_aliased_minlen_before(
        self, m: LambdaAliasedMinLenBefore
    ) -> LambdaAliasedMinLenBefore: ...

    def echo_aliased_blob_before(
        self, m: LambdaAliasedBlobBefore
    ) -> LambdaAliasedBlobBefore: ...


class LambdaClosedStructAliasImpl:
    def __init__(self) -> None:
        self.entry_calls = 0

    def echo_entry(self, entry: LambdaRecursiveEntry) -> LambdaRecursiveEntry:
        self.entry_calls += 1
        return entry

    def fresh_bag(self, n: int) -> LambdaBagDC:
        fresh = LambdaBagDC(n=n, labels={"team": "blue"}, local_extra="server-only")  # type: ignore[call-arg]
        fresh.service_attr = "server-only"
        return fresh

    def echo_mutable_dc(self, d: LambdaMutableDC) -> LambdaMutableDC:
        assert d.payload == b"\xff\x00" and d.items == [b"\x01", b"\x02"]
        return d

    def echo_frozen_dc(self, d: LambdaFrozenDC) -> LambdaFrozenDC:
        assert d.payload == b"\xff\x00" and d.items == [b"\x03"]
        return d

    def echo_slotted_dc(self, d: LambdaSlottedDC) -> LambdaSlottedDC:
        assert d.payload == b"\xff\x00" and d.items == [b"\x04"]
        assert d._cached == "server-only"
        return d

    def echo_frozen_slotted_dc(self, d: LambdaFrozenSlottedDC) -> LambdaFrozenSlottedDC:
        assert d.payload == b"\xff\x00" and d.items == [b"\x05"]
        return d

    def echo_frozen_slotted_pydantic_dc(
        self, d: LambdaFrozenSlottedPydanticDC
    ) -> LambdaFrozenSlottedPydanticDC:
        assert d.payload == b"\xff\x00" and d.items == [b"\x06"]
        return d

    def echo_minlen_direct(self, m: LambdaStrMinLenDirect) -> LambdaStrMinLenDirect:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        return m

    def echo_minlen_before(
        self, m: LambdaStrMinLenBefore
    ) -> LambdaStrMinLenBefore:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        return m

    def echo_aliased_minlen_direct(
        self, m: LambdaAliasedMinLenDirect
    ) -> LambdaAliasedMinLenDirect:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        return m

    def echo_aliased_minlen_before(
        self, m: LambdaAliasedMinLenBefore
    ) -> LambdaAliasedMinLenBefore:
        assert type(m.v) is bytes and m.v == b"\xff\x00"
        assert m.items == [b"\xff\x00", "abcdef"]
        return m

    def echo_aliased_blob_before(
        self, m: LambdaAliasedBlobBefore
    ) -> LambdaAliasedBlobBefore:
        assert m.v == b"\xff\x00" and m.items == [b"\xff\x00", b"\x01"]
        return m


def test_lambda_handler_dataclasses_closed_structs_recursive_init_and_reused_aliases():
    impl = LambdaClosedStructAliasImpl()
    provide(LambdaClosedStructAliasSeam, impl)
    handler = lh_mod.make_lambda_handler(LambdaClosedStructAliasSeam)

    def _invoke(method: str, args: dict) -> tuple[int, dict]:
        ev = _make_event(
            f"/_caravan/rpc/LambdaClosedStructAliasSeam/{method}",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "LambdaClosedStructAliasSeam",
            },
            body=json.dumps({"args": args}),
        )
        resp = handler(ev, None)
        return resp["statusCode"], json.loads(resp["body"])

    # Case 1: mutable, frozen, and slotted dataclasses round-trip over Lambda with bytes and lists.
    assert _invoke(
        "echo_mutable_dc",
        {"d": {"n": 1, "payload": "/wA=", "items": ["AQ==", "Ag=="], "labels": {"team": "blue"}}},
    ) == (
        200,
        {
            "ok": True,
            "result": {
                "n": 1,
                "payload": "/wA=",
                "items": ["AQ==", "Ag=="],
                "labels": {"team": "blue"},
            },
        },
    )
    assert _invoke(
        "echo_frozen_dc", {"d": {"n": 2, "payload": "/wA=", "items": ["Aw=="]}}
    ) == (200, {"ok": True, "result": {"n": 2, "payload": "/wA=", "items": ["Aw=="]}})
    assert _invoke(
        "echo_slotted_dc",
        {"d": {"n": 3, "payload": "/wA=", "items": ["BA=="], "labels": {"team": "blue"}}},
    ) == (
        200,
        {
            "ok": True,
            "result": {"n": 3, "payload": "/wA=", "items": ["BA=="], "labels": {"team": "blue"}},
        },
    )
    assert _invoke(
        "echo_frozen_slotted_dc", {"d": {"n": 4, "payload": "/wA=", "items": ["BQ=="]}}
    ) == (200, {"ok": True, "result": {"n": 4, "payload": "/wA=", "items": ["BQ=="]}})
    assert _invoke(
        "echo_frozen_slotted_pydantic_dc", {"d": {"n": 5, "payload": "/wA=", "items": ["Bg=="]}}
    ) == (200, {"ok": True, "result": {"n": 5, "payload": "/wA=", "items": ["Bg=="]}})

    # Case 2: fresh server return value keeps __post_init__, local_extra, and service_attr off the wire.
    assert _invoke("fresh_bag", {"n": 9}) == (
        200,
        {"ok": True, "result": {"n": 9, "labels": {"team": "blue"}}},
    )

    # Case 3: recursive Entry invokes custom __init__ and field validator once per node; invalid child -> 400 before RPC.
    _lambda_init_log.clear()
    assert _invoke(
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
    assert _lambda_init_log.count("entry:root") == 1
    assert _lambda_init_log.count("entry:left") == 1
    assert _lambda_init_log.count("entry:right") == 1
    assert _lambda_init_log.count("field:root") == 1
    assert _lambda_init_log.count("field:left") == 1
    assert _lambda_init_log.count("field:right") == 1

    calls_before = impl.entry_calls
    code_bad_init, body_bad_init = _invoke(
        "echo_entry", {"entry": {"name": "root", "child": {"name": ""}}}
    )
    assert code_bad_init == 400
    assert body_bad_init["error"]["code"] == "bad-argument"
    code_bad_field, body_bad_field = _invoke(
        "echo_entry", {"entry": {"name": "root", "children": [{"name": "bad-field"}]}}
    )
    assert code_bad_field == 400
    assert body_bad_field["error"]["code"] == "bad-argument"
    assert impl.entry_calls == calls_before

    # Case 4: inline and reused-alias str | bytes select the same branch for scalar and list fields,
    # with and without an identity mode="before" validator.
    for method in (
        "echo_minlen_direct",
        "echo_minlen_before",
        "echo_aliased_minlen_direct",
        "echo_aliased_minlen_before",
    ):
        assert _invoke(method, {"m": {"v": "/wA=", "items": ["/wA=", "abcdef"]}}) == (
            200,
            {"ok": True, "result": {"v": "/wA=", "items": ["/wA=", "abcdef"]}},
        )
        code_bad_u, body_bad_u = _invoke(method, {"m": {"v": "bad", "items": []}})
        assert code_bad_u == 400
        assert body_bad_u["error"]["code"] == "bad-argument"

    assert _invoke(
        "echo_aliased_blob_before", {"m": {"v": "/wA=", "items": ["/wA=", "AQ=="]}}
    ) == (
        200,
        {"ok": True, "result": {"v": "/wA=", "items": ["/wA=", "AQ=="]}},
    )



class LambdaExcludedFieldModel(BaseModel):
    label: str
    secret: str = Field(default="local-default", exclude=True)


@pydantic_dataclass
class LambdaExcludedFieldPydanticDC:
    label: str
    secret: str = Field(default="local-default", exclude=True)


class LambdaAliasedModel(BaseModel):
    label: str = Field(alias="short_label")
    payload: bytes = b""


@dataclasses.dataclass
class LambdaInitFalseCacheDC:
    n: int
    cache: list[str] = dataclasses.field(init=False, default_factory=list)


@dataclasses.dataclass
class LambdaPosOnlyInitDC:
    n: int

    def __init__(self, n: int, /) -> None:
        self.n = n + 1


@dataclasses.dataclass
class LambdaRequiredInitVarDC:
    n: int
    seed: dataclasses.InitVar[int]

    def __post_init__(self, seed: int) -> None:
        self.n += seed


@wagon
class LambdaFieldMappingSeam:
    def echo_excluded_model(self, m: LambdaExcludedFieldModel) -> LambdaExcludedFieldModel: ...

    def echo_excluded_dc(
        self, d: LambdaExcludedFieldPydanticDC
    ) -> LambdaExcludedFieldPydanticDC: ...

    def echo_aliased_model(self, m: LambdaAliasedModel) -> LambdaAliasedModel: ...

    def echo_init_false_dc(self, d: LambdaInitFalseCacheDC) -> LambdaInitFalseCacheDC: ...

    def accept_pos_only_dc(self, d: LambdaPosOnlyInitDC) -> int: ...


@wagon
class LambdaBadRequiredInitVarSeam:
    def echo(self, d: LambdaRequiredInitVarDC) -> LambdaRequiredInitVarDC: ...


class LambdaFieldMappingImpl:
    def __init__(self) -> None:
        self.calls = 0

    def echo_excluded_model(self, m: LambdaExcludedFieldModel) -> LambdaExcludedFieldModel:
        self.calls += 1
        assert m.secret == "local-default"
        return m

    def echo_excluded_dc(
        self, d: LambdaExcludedFieldPydanticDC
    ) -> LambdaExcludedFieldPydanticDC:
        self.calls += 1
        assert d.secret == "local-default"
        return d

    def echo_aliased_model(self, m: LambdaAliasedModel) -> LambdaAliasedModel:
        self.calls += 1
        return m

    def echo_init_false_dc(self, d: LambdaInitFalseCacheDC) -> LambdaInitFalseCacheDC:
        self.calls += 1
        assert d.cache == []
        d.cache.append("server-only")
        return d

    def accept_pos_only_dc(self, d: LambdaPosOnlyInitDC) -> int:
        self.calls += 1
        return d.n


def test_lambda_handler_excluded_fields_aliases_and_stdlib_dataclass_binding():
    # Required InitVar fails at the boot checks of the Lambda handler (type-unsupported).
    provide(LambdaBadRequiredInitVarSeam, object())
    with pytest.raises(StartupRefusal) as refused:
        lh_mod.make_lambda_handler(LambdaBadRequiredInitVarSeam)
    assert refused.value.code == "type-unsupported"
    assert refused.value.names == ("LambdaBadRequiredInitVarSeam",)
    assert isinstance(refused.value.__cause__, TypeError)
    assert "required InitVar" in str(refused.value.__cause__)

    impl = LambdaFieldMappingImpl()
    provide(LambdaFieldMappingSeam, impl)
    handler = lh_mod.make_lambda_handler(LambdaFieldMappingSeam)

    def _invoke(method: str, args: dict) -> tuple[int, dict]:
        ev = _make_event(
            f"/_caravan/rpc/LambdaFieldMappingSeam/{method}",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "LambdaFieldMappingSeam",
            },
            body=json.dumps({"args": args}),
        )
        resp = handler(ev, None)
        return resp["statusCode"], json.loads(resp["body"])

    # 1. Excluded fields rejected on decode before method invocation; omitted preserves local default.
    calls_before = impl.calls
    code_bm, body_bm = _invoke(
        "echo_excluded_model", {"m": {"label": "ok", "secret": "injected"}}
    )
    assert code_bm == 400 and body_bm["error"]["code"] == "bad-argument"
    code_dc, body_dc = _invoke(
        "echo_excluded_dc", {"d": {"label": "ok", "secret": "injected"}}
    )
    assert code_dc == 400 and body_dc["error"]["code"] == "bad-argument"
    assert impl.calls == calls_before

    assert _invoke("echo_excluded_model", {"m": {"label": "ok"}}) == (
        200,
        {"ok": True, "result": {"label": "ok"}},
    )
    assert _invoke("echo_excluded_dc", {"d": {"label": "ok"}}) == (
        200,
        {"ok": True, "result": {"label": "ok"}},
    )

    # 2. Aliased field uses canonical wire name symmetrically.
    assert _invoke(
        "echo_aliased_model", {"m": {"short_label": "hi", "payload": "/wA="}}
    ) == (200, {"ok": True, "result": {"short_label": "hi", "payload": "/wA="}})
    code_unaliased, body_unaliased = _invoke("echo_aliased_model", {"m": {"label": "hi"}})
    assert code_unaliased == 400 and body_unaliased["error"]["code"] == "bad-argument"

    # 3. Stdlib dataclass init=False default_factory and positional-only __init__.
    assert _invoke("echo_init_false_dc", {"d": {"n": 7}}) == (
        200,
        {"ok": True, "result": {"n": 7}},
    )
    code_cache, body_cache = _invoke(
        "echo_init_false_dc", {"d": {"n": 7, "cache": ["injected"]}}
    )
    assert code_cache == 400 and body_cache["error"]["code"] == "bad-argument"
    assert _invoke("accept_pos_only_dc", {"d": {"n": 4}}) == (
        200,
        {"ok": True, "result": 5},
    )



@dataclasses.dataclass
class LambdaStdAnnotExclDC:
    n: int
    secret: Annotated[str, Field(exclude=True)] = "local"


@dataclasses.dataclass
class LambdaPosDefaultKwOnlyDC:
    units: str = "cm"
    n: int = 10

    def __init__(self, units: str = "cm", /, *, n: int = 10) -> None:
        self.units = units
        self.n = n


_lambda_label_init_log: list[str] = []


class LambdaAliasedLabelInitModel(BaseModel):
    label: str = Field(alias="short_label")

    def __init__(self, label: str) -> None:
        _lambda_label_init_log.append(label)
        super().__init__(short_label=label)


class LambdaExcludedValidatedDependentModel(BaseModel):
    name: str
    units: Annotated[str, AfterValidator(str.upper)] = Field(
        default="cm", exclude=True, validate_default=True
    )
    base: int = Field(default=8, exclude=True)
    derived: int = Field(default_factory=lambda data: data["base"] + 1, exclude=True)


class LambdaBadCamelModel(BaseModel):
    shortLabel: str


@dataclasses.dataclass
class LambdaBadCamelDC:
    shortLabel: str


@wagon
class LambdaNativeSignoffSeam:
    def echo_std_annot_excl(self, d: LambdaStdAnnotExclDC) -> LambdaStdAnnotExclDC: ...

    def echo_pos_kw(self, d: LambdaPosDefaultKwOnlyDC) -> tuple[str, int]: ...

    def echo_aliased_init(
        self, m: LambdaAliasedLabelInitModel
    ) -> LambdaAliasedLabelInitModel: ...

    def inspect_excl_model(
        self, m: LambdaExcludedValidatedDependentModel
    ) -> tuple[str, str, int, int]: ...

    def echo_excl_model(
        self, m: LambdaExcludedValidatedDependentModel
    ) -> LambdaExcludedValidatedDependentModel: ...


@wagon
class LambdaBadCamelModelSeam:
    def echo(self, m: LambdaBadCamelModel) -> LambdaBadCamelModel: ...


@wagon
class LambdaBadCamelDCSeam:
    def echo(self, d: LambdaBadCamelDC) -> LambdaBadCamelDC: ...


class LambdaNativeSignoffImpl:
    def __init__(self) -> None:
        self.calls = 0

    def echo_std_annot_excl(self, d: LambdaStdAnnotExclDC) -> LambdaStdAnnotExclDC:
        self.calls += 1
        assert d == LambdaStdAnnotExclDC(n=d.n)
        return LambdaStdAnnotExclDC(n=d.n, secret="server-secret")

    def echo_pos_kw(self, d: LambdaPosDefaultKwOnlyDC) -> tuple[str, int]:
        self.calls += 1
        return (d.units, d.n)

    def echo_aliased_init(
        self, m: LambdaAliasedLabelInitModel
    ) -> LambdaAliasedLabelInitModel:
        self.calls += 1
        return m

    def inspect_excl_model(
        self, m: LambdaExcludedValidatedDependentModel
    ) -> tuple[str, str, int, int]:
        self.calls += 1
        assert m == LambdaExcludedValidatedDependentModel(name=m.name)
        return (m.name, m.units, m.base, m.derived)

    def echo_excl_model(
        self, m: LambdaExcludedValidatedDependentModel
    ) -> LambdaExcludedValidatedDependentModel:
        self.calls += 1
        return m


def test_lambda_handler_five_native_adapter_signoff_cases():
    # Case 5: invalid canonical struct key shortLabel is a type-unsupported refusal at boot.
    for seam in (LambdaBadCamelModelSeam, LambdaBadCamelDCSeam):
        provide(seam, object())
        with pytest.raises(StartupRefusal) as refused:
            lh_mod.make_lambda_handler(seam)
        assert refused.value.code == "type-unsupported"
        assert isinstance(refused.value.__cause__, ContractBindingError)

    impl = LambdaNativeSignoffImpl()
    provide(LambdaNativeSignoffSeam, impl)
    handler = lh_mod.make_lambda_handler(LambdaNativeSignoffSeam)

    def _invoke(method: str, args: dict) -> tuple[int, dict]:
        ev = _make_event(
            f"/_caravan/rpc/LambdaNativeSignoffSeam/{method}",
            headers={
                "content-type": "application/json",
                "x-caravan-rpc-version": "2",
                "x-caravan-rpc-interface": "LambdaNativeSignoffSeam",
            },
            body=json.dumps({"args": args}),
        )
        resp = handler(ev, None)
        return resp["statusCode"], json.loads(resp["body"])

    # Case 1: stdlib dataclass with Annotated[..., Field(exclude=True)].
    calls_before = impl.calls
    code_ex, body_ex = _invoke("echo_std_annot_excl", {"d": {"n": 3, "secret": "injected"}})
    assert code_ex == 400 and body_ex["error"]["code"] == "bad-argument"
    assert impl.calls == calls_before
    assert _invoke("echo_std_annot_excl", {"d": {"n": 3}}) == (
        200,
        {"ok": True, "result": {"n": 3}},
    )

    # Case 2: __init__(self, units="cm", /, *, n=10).
    assert _invoke("echo_pos_kw", {"d": {"n": 7}}) == (200, {"ok": True, "result": ["cm", 7]})
    assert _invoke("echo_pos_kw", {"d": {}}) == (200, {"ok": True, "result": ["cm", 10]})

    # Case 3: label + wire alias short_label + custom __init__(self, label: str).
    _lambda_label_init_log.clear()
    assert _invoke("echo_aliased_init", {"m": {"short_label": "hello"}}) == (
        200,
        {"ok": True, "result": {"short_label": "hello"}},
    )
    assert _lambda_label_init_log == ["hello"]
    code_lbl, body_lbl = _invoke("echo_aliased_init", {"m": {"label": "hello"}})
    assert code_lbl == 400 and body_lbl["error"]["code"] == "bad-argument"

    # Case 4: excluded validated default ("CM") and dependent factory (8 -> 9) stay off wire.
    assert _invoke("inspect_excl_model", {"m": {"name": "bolt"}}) == (
        200,
        {"ok": True, "result": ["bolt", "CM", 8, 9]},
    )
    assert _invoke("echo_excl_model", {"m": {"name": "bolt"}}) == (
        200,
        {"ok": True, "result": {"name": "bolt"}},
    )
    code_bad_ex, body_bad_ex = _invoke(
        "inspect_excl_model", {"m": {"name": "bolt", "derived": 99}}
    )
    assert code_bad_ex == 400 and body_bad_ex["error"]["code"] == "bad-argument"


# --------------------------------------------------------------------------- #
# Function-adapter authentication: provider admits only the platform's identity.
# --------------------------------------------------------------------------- #

_RPC_HEADERS = {
    "content-type": "application/json",
    "x-caravan-rpc-version": "2",
    "x-caravan-rpc-interface": "ValidateExtraction",
}
_RPC_BODY = json.dumps({"args": {"payload": {"name": "doc", "data": "AAE="}}})


def test_function_adapter_auth_unset_admits_iam_identity_only():
    provide(ValidateExtraction, ValidatorImpl())
    handler = lh_mod.make_lambda_handler(ValidateExtraction)

    served = handler(
        _make_event("/_caravan/rpc/ValidateExtraction/validate", headers=_RPC_HEADERS, body=_RPC_BODY),
        None,
    )
    assert served["statusCode"] == 200

    # The same event from a Function URL with auth type NONE carries no authorizer.
    known = handler(
        _make_event(
            "/_caravan/rpc/ValidateExtraction/validate",
            headers=_RPC_HEADERS,
            body=_RPC_BODY,
            iam=False,
        ),
        None,
    )
    unknown = handler(
        _make_event(
            "/_caravan/rpc/Unknown/validate",
            headers={**_RPC_HEADERS, "x-caravan-rpc-interface": "Unknown"},
            body=_RPC_BODY,
            iam=False,
        ),
        None,
    )
    assert known["statusCode"] == unknown["statusCode"] == 401
    assert known["body"] == unknown["body"]
    assert json.loads(known["body"])["error"]["code"] == "unauthenticated"
    assert "ValidateExtraction" not in known["body"]


@pytest.mark.parametrize("authorizer", [None, {}, {"iam": None}, {"iam": {}}, {"lambda": {"x": 1}}])
def test_function_adapter_provider_rejects_events_without_iam(authorizer):
    provide(ValidateExtraction, ValidatorImpl())
    handler = lh_mod.make_lambda_handler(ValidateExtraction)
    event = _make_event(
        "/_caravan/rpc/ValidateExtraction/validate", headers=_RPC_HEADERS, body=_RPC_BODY, iam=False
    )
    if authorizer is not None:
        event["requestContext"]["authorizer"] = authorizer
    assert handler(event, None)["statusCode"] == 401


def test_function_adapter_explicit_bearer_and_none():
    provide(ValidateExtraction, ValidatorImpl())
    os.environ["CARAVAN_RPC_AUTH"] = "bearer"
    os.environ["CARAVAN_RPC_TOKEN_VALIDATE_EXTRACTION"] = "tok"
    try:
        handler = lh_mod.make_lambda_handler(ValidateExtraction)
        no_token = handler(
            _make_event("/_caravan/rpc/ValidateExtraction/validate", headers=_RPC_HEADERS, body=_RPC_BODY),
            None,
        )
        assert no_token["statusCode"] == 401  # an IAM identity is not a bearer token
        with_token = handler(
            _make_event(
                "/_caravan/rpc/ValidateExtraction/validate",
                headers={**_RPC_HEADERS, "authorization": "Bearer tok"},
                body=_RPC_BODY,
                iam=False,
            ),
            None,
        )
        assert with_token["statusCode"] == 200
    finally:
        os.environ.pop("CARAVAN_RPC_AUTH", None)
        os.environ.pop("CARAVAN_RPC_TOKEN_VALIDATE_EXTRACTION", None)


def test_function_adapter_explicit_none_and_bearer_without_token(monkeypatch):
    provide(ValidateExtraction, ValidatorImpl())
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    handler = lh_mod.make_lambda_handler(ValidateExtraction)
    open_event = _make_event(
        "/_caravan/rpc/ValidateExtraction/validate", headers=_RPC_HEADERS, body=_RPC_BODY, iam=False
    )
    assert handler(open_event, None)["statusCode"] == 200

    _startup._reset_for_tests()
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "bearer")
    with pytest.raises(StartupRefusal) as refused:
        lh_mod.make_lambda_handler(ValidateExtraction)
    assert (refused.value.code, refused.value.names) == ("token-missing", ("ValidateExtraction",))


def test_function_adapter_ignores_listen_settings_and_reads_role(monkeypatch):
    # The compiler sets peer-<I> on function units; a function never binds.
    monkeypatch.setenv("CARAVAN_RPC_ROLE", "peer-ValidateExtraction")
    monkeypatch.setenv("PORT", "not-a-port")
    monkeypatch.setenv("CARAVAN_RPC_BIND_ADDR", "nowhere")
    provide(ValidateExtraction, ValidatorImpl())
    handler = lh_mod.make_lambda_handler(ValidateExtraction)
    assert handler(_make_event("/_caravan/health", method="GET"), None)["statusCode"] == 200


def test_function_adapter_provider_on_http_listener_is_refused(monkeypatch):
    from caravan_rpc import serve as serve_mod

    monkeypatch.setenv("CARAVAN_RPC_AUTH", "provider")
    provide(ValidateExtraction, ValidatorImpl())
    with pytest.raises(SystemExit) as exited:
        serve_mod(ValidateExtraction, port=0)
    assert exited.value.code == 2
