"""``python -m caravan_rpc.serve`` — long-running Wire 2 HTTP server hosting ``@wagon`` impls.

Usage::

    python -m caravan_rpc.serve \\
        --interface LLMExtraction \\
        --impl my_app.extraction:Extractor \\
        [--interface-module my_app.extraction] \\
        [--host 0.0.0.0] \\
        [--port 8080] \\
        [--max-body-bytes 4194304]
"""

from __future__ import annotations

import argparse
import importlib
import os
import sys
from collections.abc import Iterable
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import urlsplit

from . import provide
from ._wire import (
    AUTH_BEARER,
    AUTH_NONE,
    DEFAULT_MAX_BODY_BYTES,
    WireServer,
    parse_max_body_bytes,
)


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
            break
        chunks.append(chunk)
        remaining -= len(chunk)
    return b"".join(chunks)


def _read_chunked(rfile: Any, max_bytes: int) -> tuple[bytes, bool]:
    buf = bytearray()
    while True:
        line = rfile.readline(65536)
        if not line:
            raise ValueError("unexpected EOF in chunked body")
        size_token = line.split(b";", 1)[0].strip()
        try:
            chunk_size = int(size_token, 16)
        except ValueError as exc:
            raise ValueError(f"invalid chunk size {size_token!r}") from exc
        if chunk_size < 0:
            raise ValueError("negative chunk size")
        if chunk_size == 0:
            # Consume trailing headers / final CRLF.
            while True:
                trailer = rfile.readline(65536)
                if not trailer or trailer in (b"\r\n", b"\n"):
                    break
            return bytes(buf), False
        if len(buf) + chunk_size > max_bytes:
            return b"", True
        data = _read_exact(rfile, chunk_size)
        if len(data) != chunk_size:
            raise ValueError("truncated chunked body")
        buf.extend(data)
        crlf = rfile.read(2)
        if crlf not in (b"\r\n", b"\n"):
            raise ValueError("missing CRLF after chunk")


def _make_handler(
    interface_cls: type | Iterable[type],
    secret: str | None = None,
    *,
    max_body_bytes: int | None = None,
    wire_server: WireServer | None = None,
) -> type:
    """Build a ``BaseHTTPRequestHandler`` subclass backed by :class:`WireServer`."""
    if wire_server is None:
        limit = (
            max_body_bytes
            if max_body_bytes is not None
            else parse_max_body_bytes(DEFAULT_MAX_BODY_BYTES)
        )
        wire_server = WireServer(
            auth_mode=AUTH_BEARER if secret is not None else AUTH_NONE,
            shared_token=secret,
            max_body_bytes=limit,
        )
        if isinstance(interface_cls, type):
            wire_server.register(interface_cls)
        else:
            for cls in interface_cls:
                wire_server.register(cls)

    srv = wire_server

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt: str, *args: Any) -> None:
            sys.stderr.write(f"{self.address_string()} - {fmt % args}\n")

        def _dispatch(self, method: str) -> None:
            body_drained = False

            def read_body(limit: int) -> tuple[bytes, bool]:
                nonlocal body_drained
                te = (self.headers.get("Transfer-Encoding") or "").lower()
                if "chunked" in te:
                    raw, too_large = _read_chunked(self.rfile, limit)
                    if too_large:
                        self.close_connection = True
                        return b"", True
                    body_drained = True
                    return raw, False

                cl_raw = self.headers.get("Content-Length")
                if cl_raw is None:
                    body_drained = True
                    return b"", False
                try:
                    length = int(cl_raw)
                except ValueError as exc:
                    self.close_connection = True
                    raise ValueError("invalid Content-Length") from exc
                if length < 0:
                    self.close_connection = True
                    raise ValueError("negative Content-Length")
                if length > limit:
                    self.close_connection = True
                    return b"", True
                raw = _read_exact(self.rfile, length) if length > 0 else b""
                body_drained = True
                return raw, False

            path = urlsplit(self.path).path
            resp = srv.handle_request(method, path, self.headers, read_body)
            if not body_drained:
                # Request was rejected at Steps 1-5 without reading the body.
                self.close_connection = True

            self.send_response(resp.status)
            for k, v in resp.headers.items():
                self.send_header(k, v)
            self.send_header("Content-Length", str(len(resp.body)))
            self.end_headers()
            if method != "HEAD":
                self.wfile.write(resp.body)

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


def serve_blocking(
    interface_cls: type | Iterable[type],
    *,
    host: str = "0.0.0.0",
    port: int = 8080,
    secret: str | None = None,
    max_body_bytes: int | None = None,
    wire_server: WireServer | None = None,
) -> None:
    """Start a ``ThreadingHTTPServer`` bound to ``host:port`` and serve forever."""
    handler_cls = _make_handler(
        interface_cls,
        secret,
        max_body_bytes=max_body_bytes,
        wire_server=wire_server,
    )
    server = ThreadingHTTPServer((host, port), handler_cls)
    try:
        server.serve_forever()
    finally:
        server.server_close()


def main(argv: list[str] | None = None) -> int:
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
    parser.add_argument("--host", default="0.0.0.0")
    parser.add_argument("--port", type=int, default=8080)
    parser.add_argument("--max-body-bytes", type=int, default=None)
    args = parser.parse_args(argv)

    interface_cls, impl_class = _resolve_interface_and_impl(
        args.interface, args.impl, args.interface_module
    )
    provide(interface_cls, impl_class())

    secret = os.environ.get("CARAVAN_RPC_SHARED_SECRET")
    if secret is None:
        print(
            "[caravan_rpc.serve] WARNING: CARAVAN_RPC_SHARED_SECRET unset; "
            "server will accept unauthenticated requests (dev mode).",
            file=sys.stderr,
        )

    print(
        f"[caravan_rpc.serve] serving {interface_cls.__name__} on "
        f"http://{args.host}:{args.port}",
        file=sys.stderr,
    )
    try:
        serve_blocking(
            interface_cls,
            host=args.host,
            port=args.port,
            secret=secret,
            max_body_bytes=args.max_body_bytes,
        )
    except KeyboardInterrupt:
        print("[caravan_rpc.serve] shutting down", file=sys.stderr)
    return 0


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
