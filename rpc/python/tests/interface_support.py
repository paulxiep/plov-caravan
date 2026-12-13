"""Helpers shared by the ``test_interface_*`` modules (not collected as tests)."""

from __future__ import annotations

import importlib
import json
import os
import re
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from types import ModuleType
from typing import Any

from caravan_rpc import _registry, wagon

TESTS_DIR = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.normpath(os.path.join(TESTS_DIR, "..", "..", ".."))
DESCRIBED_DIR = os.path.join(REPO, "conformance", "drivers", "python", "described")
PACKAGE_DIR = os.path.join(DESCRIBED_DIR, "conformance_described")
SHIPPED = os.path.join(PACKAGE_DIR, "conformance-1.2.0.interface.json")
COMMITTED = os.path.join(REPO, "conformance", "testdata", "descriptions", "conformance-1.2.0.interface.json")


def package() -> ModuleType:
    """The hand-written described ``Conformance`` package, imported once.

    Importing it records its wagon; that record is taken out again here, so a
    test that uses it says so with :func:`only` and other tests never see a
    second ``Conformance``.
    """
    if DESCRIBED_DIR not in sys.path:
        sys.path.insert(0, DESCRIBED_DIR)
    first = "conformance_described" not in sys.modules
    module = importlib.import_module("conformance_described")
    if first:
        with _registry._lock:
            _registry._wagons.pop(module.Conformance, None)
            _registry._bump()
    return module


def only(*classes: type) -> None:
    """Make ``classes`` the known wagons of their names, for this test."""
    names = {cls.__name__ for cls in classes}
    with _registry._lock:
        for known in list(_registry._wagons):
            if known.__name__ in names and known not in classes:
                del _registry._wagons[known]
        _registry._bump()
    for cls in classes:
        if cls not in _registry.wagon_classes():
            _registry.record_wagon(cls, local_only=False)


def described(base: type, path: str, name: str = "Conformance") -> type:
    """A ``@wagon`` named ``name`` with ``base``'s methods, described by the file at ``path``."""
    relative = os.path.relpath(path, TESTS_DIR)
    cls = type(name, (base,), {})
    return wagon(description=relative)(cls)


def bare(base: type, name: str) -> type:
    """A ``@wagon`` named ``name`` with ``base``'s methods and no description."""
    return wagon(type(name, (base,), {}))


# What may not touch an identity token (``wire/wire-v2.md`` §4, Step 5).
_IN_IDENTITY = frozenset("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@._-+")


def identity_count(text: str, identity: str) -> int:
    """How often ``identity`` stands in ``text`` as a token, not inside a longer name or version."""
    count, start = 0, 0
    while (at := text.find(identity, start)) >= 0:
        end = at + len(identity)
        if (at == 0 or text[at - 1] not in _IN_IDENTITY) and (end == len(text) or text[end] not in _IN_IDENTITY):
            count += 1
        start = at + 1
    return count


def names_word(text: str, word: str) -> bool:
    """Whether ``word`` stands in ``text`` as a whole word (no letter, digit or ``_`` beside it)."""
    return re.search(rf"(?<![A-Za-z0-9_]){re.escape(word)}(?![A-Za-z0-9_])", text) is not None


class Stub:
    """An HTTP peer that answers every call with one canned envelope and counts requests."""

    def __init__(self) -> None:
        self.answer: Any = {"ok": True, "result": None}
        self.requests: list[dict[str, Any]] = []
        stub = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                length = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(length)
                stub.requests.append(
                    {"path": self.path, "headers": dict(self.headers), "body": json.loads(body or b"{}")}
                )
                data = json.dumps(stub.answer).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("X-Caravan-Rpc-Version", "2")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *args: Any) -> None:
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
