"""AWS Lambda Function URL (v2.0) entry point backed by the shared Wire 2 core.

Used as the container image's CMD when hosting a ``@wagon`` impl on Lambda::

    CMD ["caravan_rpc.lambda_handler.lambda_handler"]

Entering through this adapter makes the runtime kind ``function`` in the
start-up contract (``wire/startup-v2.md``): no socket is opened, listen
settings are ignored, and the authentication mode defaults to ``provider``.

The function-adapter bootstrap settings (adapter-scoped) configure the cold
start:

* ``CARAVAN_RPC_LAMBDA_INTERFACE`` — name of the ``@wagon`` class.
* ``CARAVAN_RPC_LAMBDA_INTERFACE_MODULE`` — Python module containing the
  ``@wagon`` interface class (empty or unset defaults to the impl module).
* ``CARAVAN_RPC_LAMBDA_IMPL`` — ``module.path:ClassName`` of the concrete impl
  to register via :func:`caravan_rpc.provide`.

Importing this module reads nothing unless ``CARAVAN_RPC_LAMBDA_INTERFACE`` and
``CARAVAN_RPC_LAMBDA_IMPL`` are both present in the environment. When they
are, the import is the cold start: it reads the process settings (once, as
``run`` or ``client()`` would), runs the serving checks, and on a refusal
writes the one refusal line to standard error and raises, so a misconfigured
function fails at import. Without them, a process that only imports
:func:`make_lambda_handler` keeps its settings unread until its own first
``client()``, ``run`` or ``serve``.

Ownership: a handler owns the interface it serves for as long as it is alive.
While some handler (or another owner, such as a listener or a mount) serves an
interface, it is local to this process's clients; once the last handler for it
is garbage-collected, clients reach it through their settings again.

Providers: a handler's route calls the provider registered with
:func:`caravan_rpc.provide` at the time of each call, the same one a local
``client(I)`` calls. The serving checks still require one when the handler is
built.

Authentication follows ``CARAVAN_RPC_AUTH``:

* unset or ``provider``: a request is admitted only when the event carries the
  platform's caller identity, ``requestContext.authorizer.iam``, which AWS sets
  only for a Function URL with ``AuthType: AWS_IAM``. Without it the request
  gets the same ``401 unauthenticated`` as a bad bearer token, on known and
  unknown interfaces alike. Being a function is not authentication: the same
  adapter can sit behind a Function URL with ``AuthType: NONE``.
* ``bearer``: a token as on any server (``CARAVAN_RPC_TOKEN_<I>``, then
  ``CARAVAN_RPC_SHARED_SECRET``), for a function address that does not sign.
* ``none``: no check.
"""

from __future__ import annotations

import base64
import binascii
import importlib
import sys
import weakref
from collections.abc import Callable
from typing import Any
from urllib.parse import urlsplit

from . import _pinned, _resolve, _startup, provide
from ._wire import (
    CODE_INTERNAL,
    HEADER_WIRE_VERSION,
    WIRE_VERSION,
    dump_json_strict,
)


def _resolve_and_register(
    interface_name: str, impl_ref: str, interface_module_path: str | None
) -> type:
    """Import + register the impl, return the ``@wagon`` interface class.

    For a generated caller, which can have no provider, nothing is constructed
    or registered: the serving checks then refuse it with ``no-provider``.
    """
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

    if _pinned.caller_of(interface_cls) is None:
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


def platform_identity(event: dict[str, Any]) -> bool:
    """True when the event carries the platform's caller identity.

    For a Function URL this is ``requestContext.authorizer.iam``: AWS fills it
    when the URL's auth type is ``AWS_IAM`` and leaves ``authorizer`` out under
    ``NONE``.
    """
    request_ctx = event.get("requestContext")
    if not isinstance(request_ctx, dict):
        return False
    authorizer = request_ctx.get("authorizer")
    if not isinstance(authorizer, dict):
        return False
    iam = authorizer.get("iam")
    return isinstance(iam, dict) and bool(iam)


def make_lambda_handler(
    interface_cls: type,
    *,
    max_body_bytes: int | None = None,
) -> Callable[[dict[str, Any], Any], dict[str, Any]]:
    """Build a Lambda Function URL v2.0 handler for ``interface_cls``.

    The handler is built by the SDK's one serving path from the process
    settings, which are read once, at the first of this, ``client()``, ``run``
    or ``serve``. It runs the start-up contract's serving checks for
    ``interface_cls`` under the ``function`` runtime kind and raises
    :class:`caravan_rpc.StartupRefusal` if they refuse. Register the
    implementation with :func:`caravan_rpc.provide` first; authentication and
    tokens come from the settings. ``max_body_bytes``, if given, sets the body
    limit for this handler only.

    The returned handler serves and owns ``interface_cls`` only, for as long as
    it is alive: the interface is local to this process's clients until the
    handler is garbage-collected. Each call goes to the provider registered at
    that time. A generated caller raises ``TypeError`` first: it can only call.
    """
    _pinned.refuse_caller(interface_cls, "make_lambda_handler")
    return _build_handler(interface_cls, max_body_bytes=max_body_bytes)


def _build_handler(
    interface_cls: type,
    *,
    max_body_bytes: int | None = None,
) -> Callable[[dict[str, Any], Any], dict[str, Any]]:
    """The handler :func:`make_lambda_handler` builds, also built by the cold start.

    The cold start's interface comes from the settings, not from code: a
    generated caller named there is refused by the serving checks
    (``no-provider``), not with the ``TypeError`` meant for code.
    """
    plan = _startup.prepare(
        runtime="function",
        serve_args=_resolve.ServeArgs(
            interfaces=(interface_cls.__name__,), max_body_bytes=max_body_bytes
        ),
        classes=[interface_cls],
        ready=True,
    )
    assert plan.wire_server is not None
    served = tuple(plan.snapshot.served)
    srv = plan.wire_server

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
            platform_identity=platform_identity(event),
        )
        return {
            "statusCode": resp.status,
            "headers": resp.headers,
            "body": resp.body.decode("utf-8"),
        }

    # The handler's ownership, released exactly once, with its epoch, when the
    # handler is garbage-collected. The callback holds no reference to it.
    epoch = _startup._acquire_serving(served)
    weakref.finalize(_handler, _startup._release_serving, served, epoch).atexit = False
    return _handler


def _init_from_env() -> Callable[[dict[str, Any], Any], dict[str, Any]] | None:
    # Without the bootstrap settings this process is not a function: read
    # nothing, so importing the module does not fix the process settings.
    if not _startup.function_adapter_configured():
        return None
    # Adapter bootstrap settings come from the process settings, read once.
    cfg = _startup.settings()
    iface_name = cfg.get("CARAVAN_RPC_LAMBDA_INTERFACE")
    impl_ref = cfg.get("CARAVAN_RPC_LAMBDA_IMPL")
    if not iface_name or not impl_ref:
        return None
    iface_module = cfg.get("CARAVAN_RPC_LAMBDA_INTERFACE_MODULE") or None
    iface_cls = _resolve_and_register(iface_name, impl_ref, iface_module)
    try:
        return _build_handler(iface_cls)
    except _startup.StartupRefusal as exc:
        sys.stderr.write(exc.line + "\n")
        sys.stderr.flush()
        raise


# The cold start of a configured function; a no-op import otherwise.
_HANDLER: Callable[[dict[str, Any], Any], dict[str, Any]] | None = _init_from_env()


def reload_from_env() -> None:
    """Re-initialize the module-level Lambda handler from the process settings.

    The settings are read once per process; once read, this re-reads the
    adapter bootstrap settings from them, not from a changed environment. The
    replaced handler gives up its ownership when it is garbage-collected.
    """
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
