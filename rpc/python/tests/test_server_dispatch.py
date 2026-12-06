"""Wire 2 request framing and Python method binding."""

import asyncio
import json
from http.server import ThreadingHTTPServer
from io import BytesIO
from threading import Thread
from unittest.mock import Mock

import pytest

from caravan_rpc import client, wagon
from caravan_rpc._wire import AUTH_NONE, WireServer
from caravan_rpc.lambda_handler import make_lambda_handler
from caravan_rpc.serve import _make_handler


@wagon
class Labels:
    def join(self, first: str, second: str = "default", /, *, suffix: str) -> str: ...

    async def join_async(self, first: str, second: str = "default", /, *, suffix: str) -> str: ...


class LabelService:
    def __init__(self):
        self.calls = 0

    def join(self, a: str, b: str = "local", /, *, suffix: str) -> str:
        self.calls += 1
        return f"{a}:{b}:{suffix}"

    async def join_async(self, a: str, b: str = "local", /, *, suffix: str) -> str:
        return self.join(a, b, suffix=suffix)


@pytest.fixture
def labels():
    service = LabelService()
    server = WireServer(auth_mode=AUTH_NONE)
    server.register(Labels, impl=service)
    return server, service


@pytest.mark.parametrize("chunked", [False, True], ids=["fixed-length", "chunked"])
@pytest.mark.parametrize("complete", [False, True], ids=["interrupted", "complete"])
def test_http_dispatch_requires_complete_body(labels, chunked, complete):
    server, service = labels
    handler_cls = _make_handler(Labels, wire_server=server)
    handler = Mock(spec=handler_cls)
    handler.path = "/_caravan/rpc/Labels/join"
    handler.close_connection = False
    handler.wfile = BytesIO()
    handler.headers = {
        "X-Caravan-Rpc-Version": "2",
        "X-Caravan-Rpc-Interface": "Labels",
        "Content-Type": "application/json",
    }
    data = json.dumps({"args": {"first": "a", "suffix": "z"}}).encode()
    if chunked:
        handler.headers["Transfer-Encoding"] = "chunked"
        chunk = f"{len(data):x}\r\n".encode() + data + b"\r\n0\r\nNote: ok\r\n"
        handler.rfile = BytesIO(chunk + (b"\r\n" if complete else b""))
    else:
        handler.headers["Content-Length"] = str(len(data) + 1)
        handler.rfile = BytesIO(data + (b" " if complete else b""))

    handler_cls._dispatch(handler, "POST")

    result = json.loads(handler.wfile.getvalue())
    if complete:
        handler.send_response.assert_called_once_with(200)
        assert result == {"ok": True, "result": "a:default:z"}
        assert service.calls == 1
    else:
        handler.send_response.assert_called_once_with(400)
        assert result["error"]["code"] == "bad-request"
        assert handler.close_connection
        assert service.calls == 0


def test_positional_only_methods_over_http(labels):
    server, service = labels
    handler = _make_handler(Labels, wire_server=server)
    with ThreadingHTTPServer(("127.0.0.1", 0), handler) as httpd:
        thread = Thread(target=httpd.serve_forever)
        thread.start()
        try:
            proxy = client(Labels, url=f"http://127.0.0.1:{httpd.server_port}")
            assert proxy.join("a", suffix="z") == "a:default:z"
            assert asyncio.run(proxy.join_async("a", "b", suffix="z")) == "a:b:z"
        finally:
            httpd.shutdown()
            thread.join()
    assert service.calls == 2


@pytest.mark.parametrize("method", ["join", "join_async"])
def test_positional_only_methods_over_lambda(labels, method):
    server, service = labels
    handler = make_lambda_handler(Labels, wire_server=server)
    event = {
        "version": "2.0",
        "rawPath": f"/_caravan/rpc/Labels/{method}",
        "requestContext": {"http": {"method": "POST"}},
        "headers": {
            "X-Caravan-Rpc-Version": "2",
            "X-Caravan-Rpc-Interface": "Labels",
            "Content-Type": "application/json",
        },
        "body": json.dumps({"args": {"suffix": "z", "second": "b", "first": "a"}}),
    }
    response = handler(event, None)
    assert response["statusCode"] == 200
    assert json.loads(response["body"]) == {"ok": True, "result": "a:b:z"}
    assert service.calls == 1
