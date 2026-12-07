"""AWS Lambda Function URL (v2.0) entry point backed by the shared Wire 2 core.

Used as the container image's CMD when hosting a ``@wagon`` impl on Lambda::

    CMD ["caravan_rpc.lambda_handler.lambda_handler"]

Cold start reads the compiler-emitted environment variables:

* ``CARAVAN_RPC_LAMBDA_INTERFACE`` — name of the ``@wagon`` class.
* ``CARAVAN_RPC_LAMBDA_INTERFACE_MODULE`` — Python module containing the
  ``@wagon`` interface class (empty or unset defaults to the impl module).
* ``CARAVAN_RPC_LAMBDA_IMPL`` — ``module.path:ClassName`` of the concrete impl
  to register via :func:`caravan_rpc.provide`.
* ``CARAVAN_RPC_MAX_BODY_BYTES`` — optional maximum request body size in bytes.

Auth is enforced by the Lambda Function URL's ``AuthType: AWS_IAM`` (SigV4),
so the underlying :class:`WireServer` runs in ``AUTH_PROVIDER`` mode.
"""

from __future__ import annotations

import base64
import binascii
import importlib
import os
from collections.abc import Callable
from typing import Any
from urllib.parse import urlsplit

from . import provide
from ._wire import (
    AUTH_PROVIDER,
    CODE_INTERNAL,
    DEFAULT_MAX_BODY_BYTES,
    HEADER_WIRE_VERSION,
    WIRE_VERSION,
    WireServer,
    dump_json_strict,
    parse_max_body_bytes,
)


def _resolve_and_register(
    interface_name: str, impl_ref: str, interface_module_path: str | None
) -> type:
    """Import + register the impl, return the ``@wagon`` interface class."""
    if ":" not in impl_ref:
        raise SystemExit(
            f"CARAVAN_RPC_LAMBDA_IMPL must be 'module.path:ClassName'; got {impl_ref!r}"
        )
    impl_module_path, impl_class_name = impl_ref.split(":", 1)
    if not impl_module_path or not impl_class_name:
        raise SystemExit(
            f"CARAVAN_RPC_LAMBDA_IMPL must be 'module.path:ClassName'; got {impl_ref!r}"
        )

    impl_module = importlib.import_module(impl_module_path)
    impl_class = getattr(impl_module, impl_class_name)

    iface_module_path = interface_module_path or impl_module_path
    iface_module = importlib.import_module(iface_module_path)
    interface_cls = getattr(iface_module, interface_name)
    if not getattr(interface_cls, "__caravan_wagon__", False):
        raise SystemExit(
            f"{iface_module_path}.{interface_name} is not @wagon-decorated"
        )

    provide(interface_cls, impl_class())
    return interface_cls


def _decode_event_body(event: dict[str, Any], limit: int) -> tuple[bytes, bool]:
    """Decode Lambda Function URL v2.0 body lazily at Step 6."""
    raw = event.get("body")
    if raw is None or raw == "":
        return b"", False
    if event.get("isBase64Encoded"):
        try:
            raw_bytes = base64.b64decode(raw, validate=True)
        except (binascii.Error, ValueError) as exc:
            raise ValueError(f"invalid base64 event body: {exc}") from exc
    elif isinstance(raw, bytes):
        raw_bytes = raw
    elif isinstance(raw, str):
        raw_bytes = raw.encode("utf-8")
    else:
        raise ValueError("event body must be string or bytes")
    if len(raw_bytes) > limit:
        return b"", True
    return raw_bytes, False


def make_lambda_handler(
    interface_cls: type,
    *,
    max_body_bytes: int | None = None,
    wire_server: WireServer | None = None,
) -> Callable[[dict[str, Any], Any], dict[str, Any]]:
    """Build a Lambda Function URL v2.0 handler backed by :class:`WireServer`."""
    if wire_server is None:
        limit = (
            max_body_bytes
            if max_body_bytes is not None
            else parse_max_body_bytes(DEFAULT_MAX_BODY_BYTES)
        )
        wire_server = WireServer(auth_mode=AUTH_PROVIDER, max_body_bytes=limit)
        wire_server.register(interface_cls)

    srv = wire_server

    def _handler(event: dict[str, Any], context: Any) -> dict[str, Any]:  # noqa: ARG001
        request_ctx = event.get("requestContext") or {}
        http_ctx = request_ctx.get("http") or {}
        method = str(http_ctx.get("method") or "POST")
        raw_path = str(http_ctx.get("path") or event.get("rawPath") or "")
        path = urlsplit(raw_path).path
        headers = event.get("headers") or {}

        resp = srv.handle_request(
            method,
            path,
            headers,
            lambda limit: _decode_event_body(event, limit),
        )
        return {
            "statusCode": resp.status,
            "headers": resp.headers,
            "body": resp.body.decode("utf-8"),
        }

    return _handler


def _init_from_env() -> Callable[[dict[str, Any], Any], dict[str, Any]] | None:
    iface_name = os.environ.get("CARAVAN_RPC_LAMBDA_INTERFACE")
    impl_ref = os.environ.get("CARAVAN_RPC_LAMBDA_IMPL")
    if not iface_name or not impl_ref:
        return None
    iface_module = os.environ.get("CARAVAN_RPC_LAMBDA_INTERFACE_MODULE") or None
    iface_cls = _resolve_and_register(iface_name, impl_ref, iface_module)
    return make_lambda_handler(iface_cls)


_HANDLER: Callable[[dict[str, Any], Any], dict[str, Any]] | None = _init_from_env()


def reload_from_env() -> None:
    """Re-initialize the module-level Lambda handler from environment variables."""
    global _HANDLER
    _HANDLER = _init_from_env()


def lambda_handler(event: dict[str, Any], context: Any) -> dict[str, Any]:
    """AWS Lambda Function URL v2.0 entry point speaking Wire 2."""
    global _HANDLER
    if _HANDLER is None:
        _HANDLER = _init_from_env()
    if _HANDLER is None:
        return {
            "statusCode": 500,
            "headers": {
                "Content-Type": "application/json",
                HEADER_WIRE_VERSION: WIRE_VERSION,
            },
            "body": dump_json_strict(
                {
                    "ok": False,
                    "error": {
                        "code": CODE_INTERNAL,
                        "message": (
                            "CARAVAN_RPC_LAMBDA_INTERFACE and "
                            "CARAVAN_RPC_LAMBDA_IMPL must be set"
                        ),
                    },
                }
            ).decode("utf-8"),
        }
    return _HANDLER(event, context)
