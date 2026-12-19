"""Bounded validation error responses for ordinary and deeply nested inputs."""

from __future__ import annotations

import asyncio
import collections
import enum
import json
import os
import socket
import subprocess
import sys
import urllib.error
import urllib.request
from typing import Annotated, Any, Literal

import pytest
from pydantic import (
    AfterValidator,
    BaseModel,
    BeforeValidator,
    ValidationError,
    WrapValidator,
    field_validator,
    model_validator,
)

import caravan_rpc
from caravan_rpc import _startup, asgi, lambda_handler, provide, wagon
from caravan_rpc._codec import BadArgumentError, decode_return, from_wire_json
from caravan_rpc._wire import WireServer

HEADER_RPC_VERSION = "X-Caravan-Rpc-Version"
HEADER_RPC_INTERFACE = "X-Caravan-Rpc-Interface"


@wagon
class WideSink:
    def accept(self, xs: list[str]) -> int:
        raise NotImplementedError

    def echo_list(self) -> list[str]:
        raise NotImplementedError


class WideSinkImpl:
    def accept(self, xs: list[str]) -> int:
        return len(xs)

    def echo_list(self) -> list[str]:
        return []


def _four_mib_bad_list_envelope() -> tuple[bytes, int]:
    """Build a valid JSON call envelope just under 4 MiB with ~2.1M bad items."""
    prefix = b'{"args":{"xs":['
    suffix = b"]}}"
    max_body = 4 * 1024 * 1024
    # Each element after the first is b",0" (2 bytes); the first is b"0" (1 byte).
    count = (max_body - len(prefix) - len(suffix) - 1) // 2 + 1
    body = prefix + b"0" + (b",0" * (count - 1)) + suffix
    assert len(body) <= max_body
    return body, count


def _assert_bounded_bad_argument(
    status: int,
    headers: dict[str, str],
    raw_body: bytes,
    expected_count: int,
    *,
    max_body_bytes: int = 4096,
) -> None:
    assert status == 400
    assert len(raw_body) <= max_body_bytes, f"response body too large: {len(raw_body)} bytes"
    lowered = {k.lower(): v for k, v in headers.items()}
    assert lowered.get("content-type", "").split(";", 1)[0].strip().lower() == "application/json"
    assert lowered.get(HEADER_RPC_VERSION.lower()) == "2"

    payload = json.loads(raw_body.decode("utf-8"))
    assert payload["ok"] is False
    err = payload["error"]
    assert err["code"] == "bad-argument"
    msg = err["message"]
    assert f"{expected_count} validation errors" in msg, msg
    assert "showing first 5" in msg, msg
    for idx in range(5):
        assert f"xs[{idx}]" in msg, msg
    assert "xs[5]" not in msg, msg
    assert f"and {expected_count - 5} more" in msg, msg


def _reset_runtime_state() -> None:
    _startup._reset_for_tests()


def test_four_mib_bad_list_wire_server_dispatch_bytes() -> None:
    body, count = _four_mib_bad_list_envelope()
    server = WireServer(auth_mode="none")
    server.register(WideSink, impl=WideSinkImpl())
    resp = server.handle_request(
        "POST",
        f"/_caravan/rpc/{WideSink.__name__}/accept",
        {
            "content-type": "application/json",
            HEADER_RPC_VERSION: "2",
            HEADER_RPC_INTERFACE: WideSink.__name__,
        },
        lambda _limit: (body, False),
    )
    _assert_bounded_bad_argument(resp.status, resp.headers, resp.body, count)


def test_four_mib_bad_list_standalone_http(monkeypatch: pytest.MonkeyPatch) -> None:
    _reset_runtime_state()
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as probe:
        probe.bind(("127.0.0.1", 0))
        port = probe.getsockname()[1]
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    monkeypatch.setenv("CARAVAN_RPC_ROLE", f"main+serve:{WideSink.__name__}")
    monkeypatch.setenv("CARAVAN_RPC_BIND_ADDR", f"127.0.0.1:{port}")
    provide(WideSink, WideSinkImpl())
    body, count = _four_mib_bad_list_envelope()
    bound_port: list[int] = []
    observed: list[tuple[int, dict[str, str], bytes]] = []

    def _on_ready(handle: caravan_rpc.ServingHandle) -> None:
        bound_port.append(handle.port)

    def _main() -> None:
        req = urllib.request.Request(
            f"http://127.0.0.1:{bound_port[0]}/_caravan/rpc/{WideSink.__name__}/accept",
            data=body,
            headers={
                "Content-Type": "application/json",
                HEADER_RPC_VERSION: "2",
                HEADER_RPC_INTERFACE: WideSink.__name__,
            },
            method="POST",
        )
        with pytest.raises(urllib.error.HTTPError) as exc_info:
            urllib.request.urlopen(req, timeout=30)
        err = exc_info.value
        observed.append((err.code, dict(err.headers.items()), err.read()))

    try:
        with pytest.raises(SystemExit) as exited:
            caravan_rpc.run(_main, before_ready=_on_ready)
        assert exited.value.code == 0
        assert len(observed) == 1
        status, headers, resp_body = observed[0]
        _assert_bounded_bad_argument(status, headers, resp_body, count)
    finally:
        _reset_runtime_state()


def test_four_mib_bad_list_asgi_mount(monkeypatch: pytest.MonkeyPatch) -> None:
    _reset_runtime_state()
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    provide(WideSink, WideSinkImpl())
    body, count = _four_mib_bad_list_envelope()

    async def _fallback(scope: Any, receive: Any, send: Any) -> None:
        raise AssertionError("wire route should not reach fallback")

    mounted = asgi.mount(_fallback, WideSink)
    try:
        sent_status = 0
        sent_headers: dict[str, str] = {}
        chunks: list[bytes] = []

        async def _run() -> None:
            nonlocal sent_status
            delivered = False

            async def _receive() -> dict[str, Any]:
                nonlocal delivered
                if not delivered:
                    delivered = True
                    return {"type": "http.request", "body": body, "more_body": False}
                return {"type": "http.request", "body": b"", "more_body": False}

            async def _send(message: dict[str, Any]) -> None:
                nonlocal sent_status
                if message["type"] == "http.response.start":
                    sent_status = message["status"]
                    for k, v in message["headers"]:
                        sent_headers[k.decode("latin-1")] = v.decode("latin-1")
                elif message["type"] == "http.response.body":
                    chunks.append(message.get("body", b""))

            scope = {
                "type": "http",
                "method": "POST",
                "path": f"/_caravan/rpc/{WideSink.__name__}/accept",
                "root_path": "",
                "headers": [
                    (b"content-type", b"application/json"),
                    (HEADER_RPC_VERSION.lower().encode("ascii"), b"2"),
                    (HEADER_RPC_INTERFACE.lower().encode("ascii"), WideSink.__name__.encode("ascii")),
                ],
            }
            await mounted(scope, _receive, _send)

        asyncio.run(_run())
        _assert_bounded_bad_argument(sent_status, sent_headers, b"".join(chunks), count)
    finally:
        _reset_runtime_state()


def test_four_mib_bad_list_lambda_handler(monkeypatch: pytest.MonkeyPatch) -> None:
    _reset_runtime_state()
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    provide(WideSink, WideSinkImpl())
    body, count = _four_mib_bad_list_envelope()
    handler = lambda_handler.make_lambda_handler(WideSink)
    try:
        event = {
            "rawPath": f"/_caravan/rpc/{WideSink.__name__}/accept",
            "requestContext": {"http": {"method": "POST"}},
            "headers": {
                "content-type": "application/json",
                HEADER_RPC_VERSION.lower(): "2",
                HEADER_RPC_INTERFACE.lower(): WideSink.__name__,
            },
            "body": body.decode("ascii"),
            "isBase64Encoded": False,
        }
        resp = handler(event, None)
        _assert_bounded_bad_argument(
            int(resp["statusCode"]),
            resp["headers"],
            resp["body"].encode("utf-8"),
            count,
        )
    finally:
        del handler
        _reset_runtime_state()


def test_four_mib_bad_return_decode_is_bounded() -> None:
    count = 2_000_000
    with pytest.raises(BadArgumentError) as exc_info:
        decode_return(WideSink, "echo_list", [0] * count)
    msg = str(exc_info.value)
    assert f"{count} validation errors" in msg, msg
    assert "showing first 5" in msg, msg
    for idx in range(5):
        assert f"result[{idx}]" in msg, msg
    assert "result[5]" not in msg, msg
    assert len(msg) <= 4096, len(msg)


@pytest.mark.skipif(not os.path.exists("/proc/self/status"), reason="Linux /proc/self/status only")
def test_four_mib_bad_list_peak_memory_is_bounded() -> None:
    script = """
import json
from caravan_rpc import wagon
from caravan_rpc._wire import WireServer

HEADER_RPC_VERSION = "X-Caravan-Rpc-Version"
HEADER_RPC_INTERFACE = "X-Caravan-Rpc-Interface"

@wagon
class Sink:
    def accept(self, xs: list[str]) -> int: ...

class SinkImpl:
    def accept(self, xs: list[str]) -> int:
        return len(xs)

prefix = b'{"args":{"xs":['
suffix = b']}}'
max_body = 4 * 1024 * 1024
count = (max_body - len(prefix) - len(suffix) - 1) // 2 + 1
body = prefix + b'0' + (b',0' * (count - 1)) + suffix

server = WireServer(auth_mode='none')
server.register(Sink, impl=SinkImpl())
resp = server.handle_request(
    'POST',
    '/_caravan/rpc/Sink/accept',
    {'content-type': 'application/json', HEADER_RPC_VERSION: '2', HEADER_RPC_INTERFACE: 'Sink'},
    lambda _limit: (body, False),
)
hwm_kb = -1
with open('/proc/self/status', encoding='utf-8') as f:
    for line in f:
        if line.startswith('VmHWM:'):
            hwm_kb = int(line.split()[1])
            break
print(json.dumps({
    'status': resp.status,
    'resp_len': len(resp.body),
    'count': count,
    'hwm_kb': hwm_kb,
    'message': json.loads(resp.body.decode('utf-8'))['error']['message'],
}))
"""
    proc = subprocess.run(
        [sys.executable, "-c", script],
        capture_output=True,
        text=True,
        check=True,
        timeout=60,
    )
    out = json.loads(proc.stdout.strip())
    assert out["status"] == 400
    assert out["resp_len"] <= 4096
    assert f"{out['count']} validation errors" in out["message"]
    assert 0 < out["hwm_kb"] <= 163_840, f"VmHWM exceeded 160 MiB: {out['hwm_kb']} kB"


def test_nested_lists_models_and_dicts_are_counted_and_bounded() -> None:
    # Nested list[list[str]]: 1000 x 500 = 500,000 bad ints.
    nested = [[0] * 500 for _ in range(1000)]
    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json(nested, list[list[str]], "xs")
    msg = str(exc_info.value)
    assert "500000 validation errors" in msg, msg
    for idx in range(5):
        assert f"xs[0][{idx}]" in msg, msg
    assert "xs[0][5]" not in msg, msg
    assert len(msg) <= 4096

    # list[ItemModel]: 50,000 items each failing 3 fields = 150,000 errors.
    class ItemModel(BaseModel):
        a: str
        b: str
        c: str

    bad_items = [{"a": 1, "b": 2, "c": 3} for _ in range(50_000)]
    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json(bad_items, list[ItemModel], "items")
    msg = str(exc_info.value)
    assert "150000 validation errors" in msg, msg
    assert "items[0].a" in msg and "items[0].b" in msg and "items[0].c" in msg, msg
    assert "items[1].a" in msg and "items[1].b" in msg, msg
    assert "items[1].c" not in msg, msg
    assert len(msg) <= 4096

    # dict[str, int]: 100,000 bad values.
    bad_map = {f"k{i}": "bad" for i in range(100_000)}
    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json(bad_map, dict[str, int], "m")
    msg = str(exc_info.value)
    assert "100000 validation errors" in msg, msg
    assert "showing first 5" in msg, msg
    assert "and 99995 more" in msg, msg
    assert len(msg) <= 4096


def test_custom_init_model_single_run_and_bounded_list() -> None:
    calls: list[int] = []

    class CheckedInit(BaseModel):
        n: int

        def __init__(self, **data: Any) -> None:
            calls.append(data.get("n", -999))
            super().__init__(**data)
            if self.n < 0:
                raise ValueError("n must be non-negative")

    class Holder(BaseModel):
        item: CheckedInit
        xs: list[str]

    # Failing CheckedInit alongside a failing list[str]: CheckedInit.__init__ runs once.
    calls.clear()
    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json({"item": {"n": -1}, "xs": [0] * 10_000}, Holder, "h")
    msg = str(exc_info.value)
    assert calls == [-1], f"expected __init__ to run once, got {calls}"
    assert "10001 validation errors" in msg, msg
    assert "non-negative" in msg, msg
    assert len(msg) <= 4096

    # list[CheckedInit]: passing item 0 and failing items 1 & 2 each run __init__ once.
    calls.clear()
    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json([{"n": 1}, {"n": -1}, {"n": -2}], list[CheckedInit], "items")
    msg = str(exc_info.value)
    assert calls == [1, -1, -2], f"expected each item __init__ once, got {calls}"
    assert "2 validation errors" in msg, msg
    assert len(msg) <= 4096

    # collections.deque[str]: lax-or-strict walks lax_schema and counts exact total.
    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json([0] * 1000, collections.deque[str], "dq")
    msg = str(exc_info.value)
    assert "1000 validation errors" in msg, msg
    assert "dq[0]" in msg and "dq[4]" in msg and "dq[5]" not in msg, msg


def test_deep_valid_union_alongside_failing_sibling_has_no_spurious_errors() -> None:
    class DeepUnion(BaseModel):
        child: DeepUnion | None = None
        tag: str | int = "ok"
        leaves: list[str] = []

    DeepUnion.model_rebuild()

    raw: dict[str, Any] = {"child": None, "tag": "leaf", "leaves": [7] * 10}
    for i in range(45):
        raw = {"child": raw, "tag": i if i % 2 == 0 else "ok", "leaves": []}

    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json(raw, DeepUnion, "u")
    msg = str(exc_info.value)
    assert "10 validation errors" in msg, msg
    assert "tag" not in msg, msg


def test_union_of_lists_bounded_on_failure_and_fast_on_success() -> None:
    hint = list[str] | list[bool]
    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json([0] * 200_000, hint, "u")
    msg = str(exc_info.value)
    assert "validation errors" in msg, msg
    assert "showing first 5" in msg, msg
    assert len(msg) <= 4096

    valid_hint = list[str] | list[int]
    decoded = from_wire_json([1] * 200_000, valid_hint, "u")
    assert len(decoded) == 200_000


def test_deep_recursive_branches_names_first_five_and_total() -> None:
    class Branches(BaseModel):
        child: Branches | None = None
        leaves: list[str] = []

    Branches.model_rebuild()

    raw: dict[str, Any] = {"child": None, "leaves": [7] * 500}
    for _ in range(120):
        raw = {"child": raw, "leaves": [7] * 20}

    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json(raw, Branches, "b")
    msg = str(exc_info.value)
    expected_total = 120 * 20 + 500
    assert f"{expected_total} validation errors" in msg, msg
    assert "showing first 5" in msg, msg
    for idx in range(5):
        assert f"leaves[{idx}]" in msg, msg
    assert "leaves[5]" not in msg, msg
    assert len(msg) <= 4096


class _GiantColor(enum.Enum):
    RED = "red"


class _GiantSmall(BaseModel):
    x: int


def _raise_giant_value_error(v: Any) -> Any:
    raise ValueError("E" * 4_000_000)


_GiantErr = Annotated[int, BeforeValidator(_raise_giant_value_error)]


@wagon
class GiantSeam:
    def take_int(self, x: int) -> int:
        raise NotImplementedError

    def take_lit(self, x: Literal["ok"]) -> str:
        raise NotImplementedError

    def take_enum(self, x: _GiantColor) -> _GiantColor:
        raise NotImplementedError

    def take_small(self, m: _GiantSmall) -> _GiantSmall:
        raise NotImplementedError

    def take_custom(self, x: _GiantErr) -> int:
        raise NotImplementedError


class _GiantImpl:
    def take_int(self, x: int) -> int:
        return x

    def take_lit(self, x: Literal["ok"]) -> str:
        return x

    def take_enum(self, x: _GiantColor) -> _GiantColor:
        return x

    def take_small(self, m: _GiantSmall) -> _GiantSmall:
        return m

    def take_custom(self, x: _GiantErr) -> int:
        return x


def test_single_giant_values_keys_and_custom_validator_messages_are_bounded() -> None:
    giant = "X" * (4 * 1024 * 1024 - 256)

    server = WireServer(auth_mode="none")
    server.register(GiantSeam, impl=_GiantImpl())
    headers = {
        "content-type": "application/json",
        HEADER_RPC_VERSION: "2",
        HEADER_RPC_INTERFACE: "GiantSeam",
    }

    cases = [
        ("take_int", {"args": {"x": giant}}),
        ("take_lit", {"args": {"x": giant}}),
        ("take_enum", {"args": {"x": giant}}),
        ("take_small", {"args": {"m": {giant: 1}}}),
        ("take_int", {"args": {giant: 1}}),
        ("take_custom", {"args": {"x": 1}}),
    ]
    for method, envelope in cases:
        body = json.dumps(envelope).encode("utf-8")
        resp = server.handle_request(
            "POST",
            f"/_caravan/rpc/GiantSeam/{method}",
            headers,
            lambda _limit, b=body: (b, False),
        )
        assert resp.status == 400, (method, resp.status)
        assert len(resp.body) <= 16_384 + 256, (method, len(resp.body))
        payload = json.loads(resp.body.decode("utf-8"))
        assert payload["error"]["code"] == "bad-argument"
        assert len(payload["error"]["message"]) <= 16_384


def test_error_count_boundaries_1_2_5_6() -> None:
    # 1 error -> single "<loc>: <reason>" without "validation errors" summary.
    with pytest.raises(BadArgumentError) as e1:
        from_wire_json([0], list[str], "xs")
    m1 = str(e1.value)
    assert m1.startswith("xs[0]: "), m1
    assert "validation errors" not in m1, m1

    # 2 errors -> both listed, no "and ... more".
    with pytest.raises(BadArgumentError) as e2:
        from_wire_json([0, 1], list[str], "xs")
    m2 = str(e2.value)
    assert "2 validation errors:" in m2, m2
    assert "xs[0]" in m2 and "xs[1]" in m2, m2
    assert "more" not in m2, m2

    # 5 errors -> all 5 listed, no "and ... more".
    with pytest.raises(BadArgumentError) as e5:
        from_wire_json([0, 1, 2, 3, 4], list[str], "xs")
    m5 = str(e5.value)
    assert "5 validation errors:" in m5, m5
    for idx in range(5):
        assert f"xs[{idx}]" in m5, m5
    assert "more" not in m5, m5

    # 6 errors -> first 5 listed + "and 1 more".
    with pytest.raises(BadArgumentError) as e6:
        from_wire_json([0, 1, 2, 3, 4, 5], list[str], "xs")
    m6 = str(e6.value)
    assert "6 validation errors (showing first 5):" in m6, m6
    for idx in range(5):
        assert f"xs[{idx}]" in m6, m6
    assert "xs[5]" not in m6, m6
    assert "and 1 more" in m6, m6


def test_valid_custom_init_with_dictionary() -> None:
    class WithMap(BaseModel):
        values: dict[str, int]

        def __init__(self, **data: Any) -> None:
            super().__init__(**data)

    value = from_wire_json({"values": {"a": 1}}, WithMap)
    assert value.values == {"a": 1}


@pytest.mark.parametrize("kind", ["list", "dict"])
@pytest.mark.parametrize("depth", [0, 40])
def test_mixed_fields_after_the_first_bad_row(kind: str, depth: int) -> None:
    class Row(BaseModel):
        xs: list[str]
        label: str

    class Wrap(BaseModel):
        child: Wrap | None = None
        rows_list: list[Row] = []
        rows_dict: dict[str, Row] = {}

    Wrap.model_rebuild()

    rows = [{"xs": [i], "label": i} for i in range(2)]
    if depth == 0:
        if kind == "list":
            value, hint, last = rows, list[Row], "rows[1].label"
        else:
            value, hint, last = {"a": rows[0], "b": rows[1]}, dict[str, Row], "rows.b.label"
    else:
        leaf: dict[str, Any] = (
            {"child": None, "rows_list": rows}
            if kind == "list"
            else {"child": None, "rows_dict": {"a": rows[0], "b": rows[1]}}
        )
        raw = leaf
        for _ in range(depth):
            raw = {"child": raw}
        value, hint = raw, Wrap
        last = "rows_list[1].label" if kind == "list" else "rows_dict.b.label"

    with pytest.raises(BadArgumentError) as failure:
        from_wire_json(value, hint, "rows")
    message = str(failure.value)
    assert "4 validation errors" in message, message
    assert last in message, message


def test_three_mixed_rows_report_all_nine_errors() -> None:
    class Row(BaseModel):
        xs: list[str]
        label: str

    rows = [{"xs": [i, i + 10], "label": i} for i in range(3)]
    with pytest.raises(BadArgumentError) as failure:
        from_wire_json(rows, list[Row], "rows")
    message = str(failure.value)
    assert "9 validation errors (showing first 5):" in message, message
    assert "and 4 more" in message, message


def test_valid_sibling_constructors_run_once() -> None:
    calls: list[int] = []

    class Record(BaseModel):
        v: int

        def __init__(self, **data: Any) -> None:
            calls.append(data["v"])
            super().__init__(**data)

    class Request(BaseModel):
        rows: list[Record]
        label: str

    with pytest.raises(BadArgumentError):
        from_wire_json({"rows": [{"v": 1}, {"v": 2}], "label": 0}, Request)
    assert calls == [1, 2]


def test_each_failed_leaf_is_validated_once() -> None:
    calls: list[int] = []

    def nonnegative(x: int) -> int:
        calls.append(x)
        if x < 0:
            raise ValueError("negative")
        return x

    with pytest.raises(BadArgumentError) as failure:
        from_wire_json([1, -2, -3], list[Annotated[int, AfterValidator(nonnegative)]])
    assert calls == [1, -2, -3]
    assert "2 validation errors" in str(failure.value)


def test_custom_init_stage2_after_validator_list_counts_all_errors() -> None:
    calls: list[str] = []

    def nonempty(s: str) -> str:
        calls.append(s)
        if not s:
            raise ValueError("must not be empty")
        return s

    class CheckedList(BaseModel):
        xs: list[Annotated[str, AfterValidator(nonempty)]]

        def __init__(self, **data: Any) -> None:
            super().__init__(**data)

    with pytest.raises(BadArgumentError) as failure:
        from_wire_json({"xs": ["ok", "", ""]}, CheckedList, "m")
    assert calls == ["ok", "", ""]
    assert "2 validation errors" in str(failure.value)


@pytest.mark.skipif(not os.path.exists("/proc/self/status"), reason="Linux /proc/self/status only")
def test_hundred_thousand_bad_dict_peak_memory_is_bounded() -> None:
    script = """
import json
import pydantic
from caravan_rpc._codec import BadArgumentError, from_wire_json

bad_map = {f"k{i}": "bad" for i in range(100_000)}
try:
    from_wire_json(bad_map, dict[str, int], "m")
except BadArgumentError as exc:
    msg = str(exc)
else:
    raise AssertionError("expected BadArgumentError")

hwm_kb = -1
with open('/proc/self/status', encoding='utf-8') as f:
    for line in f:
        if line.startswith('VmHWM:'):
            hwm_kb = int(line.split()[1])
            break
print(json.dumps({
    'pydantic': pydantic.__version__,
    'hwm_kb': hwm_kb,
    'msg_len': len(msg),
    'message': msg,
}))
"""
    proc = subprocess.run(
        [sys.executable, "-c", script],
        capture_output=True,
        text=True,
        check=True,
        timeout=60,
    )
    out = json.loads(proc.stdout.strip())
    assert "100000 validation errors" in out["message"]
    assert out["msg_len"] <= 4096
    assert 0 < out["hwm_kb"] <= 163_840, (
        f"VmHWM exceeded 160 MiB on pydantic {out['pydantic']}: {out['hwm_kb']} kB"
    )


def test_rejected_union_does_not_construct_or_validate_twice() -> None:
    calls: list[int] = []

    class Item(BaseModel):
        n: int

        def __init__(self, **data: Any) -> None:
            calls.append(data["n"])
            super().__init__(**data)
            if self.n < 0:
                raise ValueError("negative")

    with pytest.raises(BadArgumentError, match="4 validation errors"):
        from_wire_json([{"n": -1}, {"n": -2}], list[Item] | list[str], "xs")
    assert calls == [-1, -2]

    seen: list[int] = []

    def watch(x: int) -> int:
        seen.append(x)
        return x

    hint = list[Annotated[int, AfterValidator(watch)]] | list[bool]
    with pytest.raises(BadArgumentError, match="6 validation errors"):
        from_wire_json([4, "x", 3, "x"], hint, "xs")
    assert seen == [4, 3]


def test_valid_model_after_failed_row_runs_each_field_validator_once() -> None:
    seen: list[int] = []

    def watch(x: int) -> int:
        seen.append(x)
        return x

    class Row(BaseModel):
        n: Annotated[int, AfterValidator(watch)]
        xs: list[int]

    rows = [{"n": 1, "xs": ["bad"]}, {"n": 2, "xs": [3]}]
    with pytest.raises(BadArgumentError):
        from_wire_json(rows, list[Row], "rows")
    assert seen == [1, 2]


def test_two_union_options_with_identical_display_labels() -> None:
    calls: list[tuple[str, int]] = []

    class A(BaseModel):
        n: int

        def __init__(self, **data: Any) -> None:
            calls.append(("A", data["n"]))
            super().__init__(**data)
            raise ValueError("A refuses this row")

    class B(BaseModel):
        n: int

        def __init__(self, **data: Any) -> None:
            calls.append(("B", data["n"]))
            super().__init__(**data)
            raise ValueError("B refuses this row")

    with pytest.raises(BadArgumentError, match="4 validation errors"):
        from_wire_json([{"n": 1}, {"n": 2}], list[A] | list[B], "rows")
    assert collections.Counter(calls) == collections.Counter(
        [("A", 1), ("A", 2), ("B", 1), ("B", 2)]
    )


def test_before_validator_is_not_called_again_to_explain_a_list_failure() -> None:
    calls: list[Any] = []

    def transform(value: Any) -> Any:
        calls.append(value)
        return ["bad", "bad"]

    hint = Annotated[list[int], BeforeValidator(transform)]
    with pytest.raises(BadArgumentError, match="2 validation errors"):
        from_wire_json([1, 2], hint, "xs")
    assert calls == [[1, 2]]


def test_unvisited_row_before_validator_and_wrap_validator_run_once() -> None:
    before_calls: list[Any] = []

    def transform(value: Any) -> Any:
        before_calls.append(value)
        return ["x", "y"]

    hint = list[Annotated[list[int], BeforeValidator(transform)]]
    with pytest.raises(BadArgumentError, match="4 validation errors"):
        from_wire_json([[1], [2]], hint, "rows")
    assert before_calls == [[1], [2]]

    wrap_calls: list[Any] = []

    def wrap_transform(value: Any, handler: Any) -> Any:
        wrap_calls.append(value)
        return handler(["a", "b"])

    wrap_hint = Annotated[list[int], WrapValidator(wrap_transform)]
    with pytest.raises(BadArgumentError, match="2 validation errors"):
        from_wire_json([1, 2], wrap_hint, "xs")
    assert wrap_calls == [[1, 2]]

    fallback_calls: list[Any] = []

    def wrap_fallback(value: Any, handler: Any) -> Any:
        fallback_calls.append(value)
        try:
            return handler(["bad", "bad"])
        except Exception:
            return []

    class Holder(BaseModel):
        recovered: Annotated[list[int], WrapValidator(wrap_fallback)]
        xs: list[int]

    with pytest.raises(BadArgumentError, match="2 validation errors"):
        from_wire_json({"recovered": [1], "xs": ["a", "b"]}, Holder, "h")
    assert fallback_calls == [[1]]


def test_model_and_field_before_validators_and_custom_init_transform_run_once() -> None:
    field_calls: list[Any] = []
    model_calls: list[Any] = []

    class WithValidators(BaseModel):
        xs: list[int]

        @model_validator(mode="before")
        @classmethod
        def before_model(cls, data: Any) -> Any:
            model_calls.append(data)
            return data

        @field_validator("xs", mode="before")
        @classmethod
        def before_xs(cls, value: Any) -> Any:
            field_calls.append(value)
            return ["bad", "bad"]

    with pytest.raises(BadArgumentError, match="2 validation errors"):
        from_wire_json({"xs": [1, 2]}, WithValidators, "m")
    assert model_calls == [{"xs": [1, 2]}]
    assert field_calls == [[1, 2]]

    init_calls: list[Any] = []
    after_calls: list[int] = []

    def positive(n: int) -> int:
        after_calls.append(n)
        if n <= 0:
            raise ValueError("must be positive")
        return n

    class ShiftInit(BaseModel):
        xs: list[Annotated[int, AfterValidator(positive)]]

        def __init__(self, **data: Any) -> None:
            init_calls.append(list(data["xs"]))
            super().__init__(xs=[x - 10 for x in data["xs"]])

    with pytest.raises(BadArgumentError, match="2 validation errors"):
        from_wire_json({"xs": [1, 2]}, ShiftInit, "s")
    assert init_calls == [[1, 2]]
    assert after_calls == [-9, -8]


def test_union_branch_tap_rollback_keeps_shared_definition_aligned() -> None:
    calls: list[Any] = []

    def fail_first_branch(value: Any) -> Any:
        calls.append(value)
        return ["bad", "bad"]

    class BranchModel(BaseModel):
        xs: Annotated[list[int], BeforeValidator(fail_first_branch)]

    class Pair(BaseModel):
        first: BranchModel | dict[str, Any]
        second: BranchModel | list[int]

    with pytest.raises(BadArgumentError, match="3 validation errors"):
        from_wire_json(
            {"first": {"xs": [1]}, "second": {"xs": [2]}},
            Pair,
            "pair",
        )
    assert calls == [[1], [2]]


@pytest.mark.parametrize(("first_len", "second_len"), [(1, 3), (3, 1)])
def test_wrap_validator_retry_reports_escaping_attempt_errors_and_runs_once(
    first_len: int, second_len: int
) -> None:
    calls: list[Any] = []

    def retry_then_fail(value: Any, handler: Any) -> Any:
        calls.append(value)
        try:
            return handler(["bad"] * first_len)
        except ValidationError:
            return handler(["bad"] * second_len)

    class Holder(BaseModel):
        xs: Annotated[list[int], WrapValidator(retry_then_fail)]

    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json({"xs": [1]}, Holder, "holder")

    msg = str(exc_info.value)
    assert calls == [[1]]
    if second_len == 1:
        assert "validation errors" not in msg
        assert "holder.xs[0]" in msg
    else:
        assert f"{second_len} validation errors" in msg
        for idx in range(second_len):
            assert f"holder.xs[{idx}]" in msg


def test_wrap_validator_reraise_first_attempt_reports_first_attempt_errors() -> None:
    calls: list[Any] = []

    def retry_then_reraise_first(value: Any, handler: Any) -> Any:
        calls.append(value)
        try:
            return handler(["bad", "bad", "bad"])
        except ValidationError as first_exc:
            try:
                return handler(["bad"])
            except ValidationError:
                raise first_exc from None

    class Holder(BaseModel):
        xs: Annotated[list[int], WrapValidator(retry_then_reraise_first)]

    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json({"xs": [1]}, Holder, "holder")

    msg = str(exc_info.value)
    assert calls == [[1]]
    assert "3 validation errors" in msg
    for idx in range(3):
        assert f"holder.xs[{idx}]" in msg


@pytest.mark.parametrize("parents", [1, 2, 60])
def test_recursive_before_model_validator_reports_all_leaf_list_errors(
    parents: int,
) -> None:
    before_calls = 0

    class Node(BaseModel):
        child: Node | None = None
        items: list[int] = []

        @model_validator(mode="before")
        @classmethod
        def _count(cls, data: Any) -> Any:
            nonlocal before_calls
            before_calls += 1
            return data

    Node.model_rebuild()

    payload: dict[str, Any] = {"child": None, "items": ["bad"] * 7}
    for _ in range(parents):
        payload = {"child": payload, "items": []}

    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json(payload, Node, "node")

    msg = str(exc_info.value)
    assert before_calls == 0
    assert "7 validation errors (showing first 5)" in msg
    assert "and 2 more" in msg
    for idx in range(5):
        assert f"items[{idx}]" in msg
    assert "items[5]" not in msg


@pytest.mark.parametrize("parents", [1, 2, 60])
def test_recursive_before_model_validator_stage2_list_errors_and_single_run(
    parents: int,
) -> None:
    before_calls = 0
    after_calls = 0

    def _must_be_positive(x: int) -> int:
        nonlocal after_calls
        after_calls += 1
        if x <= 0:
            raise ValueError("must be positive")
        return x

    class Node(BaseModel):
        child: Node | None = None
        items: list[Annotated[int, AfterValidator(_must_be_positive)]] = []

        @model_validator(mode="before")
        @classmethod
        def _count(cls, data: Any) -> Any:
            nonlocal before_calls
            before_calls += 1
            return data

    Node.model_rebuild()

    payload: dict[str, Any] = {"child": None, "items": [-1, -2, -3, -4, -5, -6, -7]}
    for _ in range(parents):
        payload = {"child": payload, "items": []}

    with pytest.raises(BadArgumentError) as exc_info:
        from_wire_json(payload, Node, "node")

    msg = str(exc_info.value)
    assert before_calls == parents + 1
    assert after_calls == 7
    assert "7 validation errors (showing first 5)" in msg
    assert "and 2 more" in msg
    for idx in range(5):
        assert f"items[{idx}]" in msg
    assert "items[5]" not in msg


@pytest.mark.parametrize("location", ["row", 7, 0])
def test_wrap_validator_outer_location_valid_list(location: str | int) -> None:
    calls: list[Any] = []

    def wrap(value: Any, handler: Any) -> Any:
        calls.append(value)
        return handler(value, location)

    hint = Annotated[list[int], WrapValidator(wrap)]
    assert from_wire_json([1, 2], hint, "xs") == [1, 2]
    assert calls == [[1, 2]]


def test_wrap_validator_named_handler_arguments() -> None:
    def wrap(value: Any, handler: Any, info: Any) -> Any:
        return handler(input_value=value, outer_location="row")

    hint = Annotated[list[int], WrapValidator(wrap)]
    assert from_wire_json([1, 2], hint, "xs") == [1, 2]


@pytest.mark.parametrize("location", ["row", 7, 0])
def test_wrap_validator_outer_location_follows_escaping_attempt(
    location: str | int,
) -> None:
    calls: list[Any] = []

    def wrap(value: Any, handler: Any) -> Any:
        calls.append(value)
        try:
            return handler(["bad"], "discarded")
        except ValidationError:
            return handler(["a", "b", "c"], location)

    hint = Annotated[list[int], WrapValidator(wrap)]
    with pytest.raises(BadArgumentError) as caught:
        from_wire_json([1, 2], hint, "xs")
    msg = str(caught.value)
    assert calls == [[1, 2]]
    assert "3 validation errors" in msg
    assert "discarded" not in msg
    assert str(location) in msg
