"""``python -m caravan_rpc.serve`` — the serve command, and the standalone HTTP handler.

The command is a thin adapter over the SDK's one serving path (the same one
``serve(...)`` and ``run(main)`` use): it imports an implementation, provides
it, and serves it under the start-up contract (``wire/startup-v2.md``).

The HTTP socket has a 30-second inactivity timeout. Reading an incomplete
request body times out at Step 6 and closes the connection.

Usage::

    python -m caravan_rpc.serve \\
        --interface LLMExtraction \\
        --impl my_app.extraction:Extractor \\
        [--interface-module my_app.extraction] \\
        [--host 0.0.0.0] [--port 8080] \\
        [--max-body-bytes 4194304]
"""

from __future__ import annotations

import argparse
import importlib
import re
import sys
import time
import types
from collections.abc import Callable, Iterable
from http.client import HTTPMessage
from http.server import BaseHTTPRequestHandler
from typing import Any
from urllib.parse import urlsplit

from . import provide
from ._pinned import caller_of
from ._startup import ServingHandle, serve_standalone
from ._startup import serve as _serve_in_code
from ._wire import (
    WireServer,
    _HTTP_QUOTED_STRING,
    _HTTP_TOKEN,
)

# RFC 9112 section 7.1. Optional chunk extensions use the HTTP token and
# quoted-string grammar. Their values and any trailer fields are discarded.
_CHUNK_HEADER = re.compile((
    rf"([0-9A-Fa-f]+)(?:[ \t]*;[ \t]*{_HTTP_TOKEN}"
    rf"(?:[ \t]*=[ \t]*(?:{_HTTP_TOKEN}|{_HTTP_QUOTED_STRING}))?)*\r\n"
).encode("ascii"))
_TRAILER_FIELD = re.compile(rf"{_HTTP_TOKEN}:[\t -~\x80-\xff]*\r\n".encode("ascii"))
_MAX_LINE = 65536

# After an error response that left the request body unread (an oversized
# upload, a refused request), the handler reads and drops what the client still
# sends, up to these bounds, before it closes the connection. Closing with
# unread data would reset the connection, and a client that writes its whole
# body before it reads would see the reset instead of the response.
_DISCARD_MAX_BYTES = 16 * 1024 * 1024
_DISCARD_MAX_TIME = 2.0


def _parse_impl_ref(ref: str) -> tuple[str, str]:
    """Parse ``module.path:ClassName`` -> ``(module_path, class_name)``."""
    if ":" not in ref:
        raise SystemExit(
            f"--impl must be of the form 'module.path:ClassName'; got {ref!r}"
        )
    module_path, class_name = ref.split(":", 1)
    if not module_path or not class_name:
        raise SystemExit(
            f"--impl must be of the form 'module.path:ClassName'; got {ref!r}"
        )
    return module_path, class_name


def _resolve_interface_and_impl(
    interface_name: str, impl_ref: str, interface_module: str | None
) -> tuple[type, type]:
    """Import the impl module + class, locate the matching ``@wagon`` interface."""
    impl_module_path, impl_class_name = _parse_impl_ref(impl_ref)
    try:
        impl_module = importlib.import_module(impl_module_path)
    except ImportError as exc:
        raise SystemExit(f"cannot import impl module {impl_module_path!r}: {exc}") from exc
    try:
        impl_class = getattr(impl_module, impl_class_name)
    except AttributeError:
        raise SystemExit(
            f"module {impl_module_path!r} has no attribute {impl_class_name!r}"
        ) from None

    iface_module_path = interface_module or impl_module_path
    try:
        iface_module = importlib.import_module(iface_module_path)
    except ImportError as exc:
        raise SystemExit(
            f"cannot import interface module {iface_module_path!r}: {exc}"
        ) from exc
    try:
        interface_cls = getattr(iface_module, interface_name)
    except AttributeError:
        raise SystemExit(
            f"module {iface_module_path!r} has no attribute {interface_name!r}; "
            f"pass --interface-module to point at a different module"
        ) from None

    if not getattr(interface_cls, "__caravan_wagon__", False):
        raise SystemExit(
            f"{iface_module_path}.{interface_name} is not @wagon-decorated"
        )
    return interface_cls, impl_class


def _read_exact(rfile: Any, length: int) -> bytes:
    chunks: list[bytes] = []
    remaining = length
    while remaining > 0:
        chunk = rfile.read(remaining)
        if not chunk:
            raise ValueError("unexpected EOF in request body")
        chunks.append(chunk)
        remaining -= len(chunk)
    return b"".join(chunks)


def _read_chunked(rfile: Any, max_bytes: int) -> tuple[bytes, bool]:
    buf = bytearray()
    while True:
        line = rfile.readline(_MAX_LINE + 1)
        header = _CHUNK_HEADER.fullmatch(line)
        if len(line) > _MAX_LINE or header is None:
            raise ValueError("invalid chunk header")
        chunk_size = int(header[1], 16)
        if chunk_size == 0:
            # Consume trailing headers / final CRLF.
            while True:
                trailer = rfile.readline(_MAX_LINE + 1)
                if trailer == b"\r\n":
                    return bytes(buf), False
                if len(trailer) > _MAX_LINE or not _TRAILER_FIELD.fullmatch(trailer):
                    raise ValueError("invalid chunked trailer")
        if len(buf) + chunk_size > max_bytes:
            return b"", True
        buf.extend(_read_exact(rfile, chunk_size))
        if _read_exact(rfile, 2) != b"\r\n":
            raise ValueError("missing CRLF after chunk")


def _read_http_body(rfile: Any, headers: HTTPMessage, limit: int) -> tuple[bytes, bool]:
    lengths = headers.get_all("Content-Length", [])
    codings = headers.get_all("Transfer-Encoding", [])
    if codings:
        if lengths:
            raise ValueError("both Transfer-Encoding and Content-Length present")
        if len(codings) != 1 or codings[0].strip(" \t").lower() != "chunked":
            raise ValueError("unsupported Transfer-Encoding")
        return _read_chunked(rfile, limit)

    # Repeated or comma-combined lengths must give the same decimal value.
    size = None
    for field in lengths:
        for part in field.split(","):
            digits = part.strip(" \t")
            if not digits.isascii() or not digits.isdecimal():
                raise ValueError("invalid Content-Length")
            digits = digits.lstrip("0") or "0"
            if size is not None and digits != size:
                raise ValueError("conflicting Content-Length values")
            size = digits
    if size is None:
        return b"", False
    if len(size) > len(str(limit)) or int(size) > limit:
        return b"", True
    return _read_exact(rfile, int(size)), False


def _declared_length(headers: HTTPMessage) -> int | None:
    """The request's one ``Content-Length`` value, or ``None`` if it has none,
    is chunked, or its framing is invalid."""
    if headers.get_all("Transfer-Encoding", []):
        return None
    values = {
        part.strip(" \t")
        for field in headers.get_all("Content-Length", [])
        for part in field.split(",")
    }
    if len(values) != 1:
        return None
    (value,) = values
    return int(value) if value.isascii() and value.isdecimal() else None


def _discard_unread(handler: Any) -> None:
    """Read and drop the rest of an unread request body, bounded by bytes and time.

    Called after the response is written, on a connection that will close. It
    stops at the declared length, at end of stream, after
    ``_DISCARD_MAX_BYTES`` or after ``_DISCARD_MAX_TIME`` seconds, whichever
    comes first, so a stalled upload cannot hold the handler open.
    """
    declared = _declared_length(handler.headers)
    if declared is None and not handler.headers.get_all("Transfer-Encoding", []):
        return  # no body, or framing too unclear to read past
    remaining = _DISCARD_MAX_BYTES if declared is None else min(declared, _DISCARD_MAX_BYTES)
    deadline = time.monotonic() + _DISCARD_MAX_TIME
    try:
        while remaining > 0:
            left = deadline - time.monotonic()
            if left <= 0:
                return
            handler.connection.settimeout(left)
            chunk = handler.rfile.read1(min(65536, remaining))
            if not chunk:
                return
            remaining -= len(chunk)
    except (OSError, ValueError):
        return


def _make_handler(interface_cls: type | Iterable[type], *, wire_server: WireServer) -> type:
    """Build a ``BaseHTTPRequestHandler`` subclass over an already-built :class:`WireServer`.

    The wire server (auth mode, tokens, body limit, registrations) comes from
    the serving path's resolved snapshot (``_startup.prepare``); this module
    never builds one itself.
    """
    srv = wire_server

    def _respond(handler: Any, method: str) -> None:
        body_drained = False
        # Whether the body is unread and the stream still sound: the body was
        # never read, or was refused by its declared size. A read that failed
        # (bad framing, early end, timeout) leaves nothing safe to discard.
        body_unread = True

        def read_body(limit: int) -> tuple[bytes, bool]:
            nonlocal body_drained, body_unread
            body_unread = False
            raw, too_large = _read_http_body(handler.rfile, handler.headers, limit)
            body_drained = not too_large
            body_unread = too_large
            return raw, too_large

        path = urlsplit(handler.path).path
        resp = srv.handle_request(method, path, handler.headers, read_body)
        if not body_drained or srv.draining:
            # Reusing the connection requires a complete request body, and a
            # draining server takes no further requests on it.
            handler.close_connection = True

        handler.send_response(resp.status)
        for k, v in resp.headers.items():
            handler.send_header(k, v)
        handler.send_header("Content-Length", str(len(resp.body)))
        handler.end_headers()
        if method != "HEAD":
            handler.wfile.write(resp.body)
        handler.wfile.flush()
        if body_unread:
            _discard_unread(handler)

    class Handler(BaseHTTPRequestHandler):
        timeout = 30.0

        def log_message(self, fmt: str, *args: Any) -> None:
            sys.stderr.write(f"{self.address_string()} - {fmt % args}\n")

        def _dispatch(self, method: str) -> None:
            # A request counts as in flight until its response is written, so a
            # drain waits for it.
            with srv.inflight:
                _respond(self, method)

        def do_GET(self) -> None:  # noqa: N802
            self._dispatch("GET")

        def do_POST(self) -> None:  # noqa: N802
            self._dispatch("POST")

        def do_PUT(self) -> None:  # noqa: N802
            self._dispatch("PUT")

        def do_DELETE(self) -> None:  # noqa: N802
            self._dispatch("DELETE")

        def do_PATCH(self) -> None:  # noqa: N802
            self._dispatch("PATCH")

        def do_HEAD(self) -> None:  # noqa: N802
            self._dispatch("HEAD")

    return Handler


def main(
    argv: list[str] | None = None,
    *,
    before_ready: Callable[[ServingHandle], Any] | None = None,
) -> int:
    """The serve command: a thin adapter over the SDK's one serving path.

    It imports the implementation, calls ``provide``, then serves the named
    interface as ``serve(I, port=--port)`` would. An explicit ``--port`` wins
    over ``PORT`` and ``CARAVAN_RPC_BIND_ADDR``; without it the start-up
    contract's bind order applies. Settings (tokens, auth mode, body limit)
    come from the start-up contract.
    """
    parser = argparse.ArgumentParser(
        prog="python -m caravan_rpc.serve",
        description="Host a @wagon impl over HTTP for caravan-rpc Wire 2 clients.",
    )
    parser.add_argument(
        "--interface",
        required=True,
        help="Name of the @wagon-decorated interface class.",
    )
    parser.add_argument(
        "--impl",
        required=True,
        help="'module.path:ClassName' of the concrete impl to register.",
    )
    parser.add_argument(
        "--interface-module",
        default=None,
        help="Module containing the @wagon interface (default: same module as --impl).",
    )
    parser.add_argument(
        "--host",
        default=None,
        help="Listen host (default 0.0.0.0); the port still follows --port, PORT, CARAVAN_RPC_BIND_ADDR, 8080.",
    )
    parser.add_argument(
        "--port",
        type=int,
        default=None,
        help="Listen port; wins over PORT and CARAVAN_RPC_BIND_ADDR.",
    )
    parser.add_argument("--max-body-bytes", type=int, default=None)
    args = parser.parse_args(argv)
    if args.max_body_bytes is not None and args.max_body_bytes <= 0:
        parser.error("--max-body-bytes must be positive")

    interface_cls, impl_class = _resolve_interface_and_impl(
        args.interface, args.impl, args.interface_module
    )
    # A generated caller can have no provider: nothing is constructed or
    # registered, and the serving checks refuse it (no-provider).
    if caller_of(interface_cls) is None:
        provide(interface_cls, impl_class())

    def _announce(handle: ServingHandle) -> None:
        host, port = handle.address
        print(
            f"[caravan_rpc.serve] serving {interface_cls.__name__} on {host}:{port}",
            file=sys.stderr,
        )
        if before_ready is not None:
            before_ready(handle)

    return serve_standalone(
        [interface_cls],
        port=args.port,
        host=args.host,
        max_body_bytes=args.max_body_bytes,
        before_ready=_announce,
    )


class _ServeModule(types.ModuleType):
    """Makes ``caravan_rpc.serve`` callable: ``serve(*interfaces, port=None)``.

    The module keeps the serve command's name (``python -m caravan_rpc.serve``)
    and, called, serves in code through the same path.
    """

    def __call__(
        self,
        *interfaces: type,
        port: int | None = None,
        before_ready: Callable[[ServingHandle], Any] | None = None,
    ) -> None:
        _serve_in_code(*interfaces, port=port, before_ready=before_ready)


# Swap this module's class so ``caravan_rpc.serve(...)`` calls ``serve`` in code
# while ``python -m caravan_rpc.serve`` stays the command a compiler emits.
# Type checkers see the function through ``caravan_rpc.__init__``.
sys.modules[__name__].__class__ = _ServeModule


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
