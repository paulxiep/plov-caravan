"""The caller's credential (``wire/startup-v2.md`` §7.2, §7.4) against a loopback receiver.

An explicit ``token`` argument and a setting are told apart by type: a
``tokenSetting`` may name a setting called ``explicit``, and its value is then
sent and checked like any other setting's. The credential grammar (bytes 0x21
through 0x7E) applies to the selected credential, the explicit argument
included; an explicit empty argument still sends no ``Authorization`` header.
"""

from __future__ import annotations

import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest

from caravan_rpc import StartupRefusal, client, wagon


@wagon
class Receipts:
    def origin(self) -> str: ...


class _Receiver:
    """A loopback callee that records each request's ``Authorization`` field."""

    def __init__(self) -> None:
        seen: list[str | None] = []

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                seen.append(self.headers.get("Authorization"))
                body = json.dumps({"ok": True, "result": "remote"}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("X-Caravan-Rpc-Version", "2")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args: object) -> None:
                pass

        self.seen = seen
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture
def receiver():
    r = _Receiver()
    yield r
    r.close()


def _named_explicit(monkeypatch, receiver, value: str) -> None:
    entry = {"mode": "http", "url": receiver.url, "tokenSetting": "explicit"}
    monkeypatch.setenv("CARAVAN_RPC_PEERS", json.dumps({"Receipts": entry}))
    monkeypatch.setenv("explicit", value)


def test_a_token_setting_named_explicit_is_sent(monkeypatch, receiver):
    _named_explicit(monkeypatch, receiver, "from-setting")
    assert client(Receipts).origin() == "remote"
    assert receiver.seen == ["Bearer from-setting"]


def test_an_invalid_value_in_a_token_setting_named_explicit_is_refused(monkeypatch, receiver):
    _named_explicit(monkeypatch, receiver, "from setting")
    with pytest.raises(StartupRefusal) as refused:
        client(Receipts)
    assert refused.value.line == "caravan-rpc: refused: token-invalid: explicit"
    assert receiver.seen == []


def test_an_explicit_argument_wins_over_a_token_setting_named_explicit(monkeypatch, receiver):
    _named_explicit(monkeypatch, receiver, "from-setting")
    assert client(Receipts, token="from-argument").origin() == "remote"
    assert receiver.seen == ["Bearer from-argument"]


def test_an_explicit_empty_argument_sends_no_header(monkeypatch, receiver):
    # Selected, so the malformed setting it shadows is not checked; empty, so
    # nothing is sent.
    _named_explicit(monkeypatch, receiver, "from setting")
    assert client(Receipts, token="").origin() == "remote"
    assert receiver.seen == [None]


@pytest.mark.parametrize("value", ["a b", "a\tb", "a\x7fb", "sécret", "a, Bearer b"])
def test_an_explicit_argument_outside_the_grammar_is_refused(monkeypatch, receiver, value):
    monkeypatch.setenv("CARAVAN_RPC_PEER_RECEIPTS", receiver.url)
    with pytest.raises(StartupRefusal) as refused:
        client(Receipts, token=value)
    # Named as the argument, never by its value.
    assert refused.value.line == "caravan-rpc: refused: token-invalid: token"
    assert receiver.seen == []


def test_the_grammar_boundaries_are_sent(monkeypatch, receiver):
    monkeypatch.setenv("CARAVAN_RPC_PEER_RECEIPTS", receiver.url)
    monkeypatch.setenv("CARAVAN_RPC_TOKEN_RECEIPTS", "!#~")
    assert client(Receipts).origin() == "remote"
    assert receiver.seen == ["Bearer !#~"]
