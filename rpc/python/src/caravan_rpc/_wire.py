"""Transport-neutral Wire 2 server core shared by HTTP, ASGI and Lambda entry points.

Implements the canonical 8-step Wire 2 server check order:
1. ``X-Caravan-Rpc-Version`` == ``"2"`` (``400 unsupported-version``; body unread)
2. Authentication when active (``401 unauthenticated``; body unread): a bearer
   token, or under ``provider`` the platform's caller identity on the request
3. Readiness / drain (``503 unavailable``; zero interface names; body unread)
4. ``{Interface}`` / ``{method}`` lookup (``404 unknown-interface`` / ``unknown-method``; body unread)
5. ``X-Caravan-Rpc-Interface`` check (``400 interface-mismatch``; body unread)
6. Bounded body read (``413 payload-too-large``) + ``Content-Type`` & envelope syntax (``400 bad-request``)
7. Argument decoding & bounds (``400 bad-argument``)
8. Method invocation (sync ``def`` or ``async def``) with W3C trace context

Synchronous adapters (the standalone HTTP listener, the function adapter) call
:meth:`WireServer.handle_request`; an ``async def`` method then runs on a loop
of its own in the request's thread. The ASGI mount calls
:meth:`WireServer.handle_request_async`, which awaits ``async def`` methods on
the application's own event loop and runs plain ``def`` methods in a worker
thread.
"""

from __future__ import annotations

import asyncio
import concurrent.futures
import contextvars
import hmac
import inspect
import json
import re
import sys
import threading
import traceback
from collections.abc import Awaitable, Callable, Iterable, Mapping
from dataclasses import dataclass
from typing import Any

from . import _codec, _registry
from ._errors import BadArgumentError, RpcRemoteError
from ._trace import trace_context

WIRE_VERSION = "2"
PATH_PREFIX = "/_caravan/rpc/"
HEALTH_PATH = "/_caravan/health"
ROUTE_PREFIX = "/_caravan/"

HEADER_WIRE_VERSION = "X-Caravan-Rpc-Version"
HEADER_INTERFACE = "X-Caravan-Rpc-Interface"
HEADER_AUTHORIZATION = "Authorization"
HEADER_TRACEPARENT = "traceparent"
HEADER_TRACESTATE = "tracestate"

DEFAULT_MAX_BODY_BYTES = 4 * 1024 * 1024  # 4 MiB

AUTH_BEARER = "bearer"
AUTH_NONE = "none"
AUTH_PROVIDER = "provider"
VALID_AUTH_MODES = frozenset({AUTH_BEARER, AUTH_NONE, AUTH_PROVIDER})

CODE_UNSUPPORTED_VERSION = "unsupported-version"
CODE_INTERFACE_MISMATCH = "interface-mismatch"
CODE_BAD_REQUEST = "bad-request"
CODE_BAD_ARGUMENT = "bad-argument"
CODE_UNAUTHENTICATED = "unauthenticated"
CODE_UNKNOWN_INTERFACE = "unknown-interface"
CODE_UNKNOWN_METHOD = "unknown-method"
CODE_PAYLOAD_TOO_LARGE = "payload-too-large"
CODE_INTERNAL = "internal"
CODE_UNAVAILABLE = "unavailable"

_DUMMY_TOKEN = "caravan-dummy-constant-time-token"
_SEMVER_RE = re.compile(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)", re.ASCII)
# HTTP parameter values are tokens or quoted strings (RFC 9110 section 5.6.6).
_HTTP_TOKEN = r"[A-Za-z0-9!#$%&'*+.^_`|~-]+"
_HTTP_QUOTED_STRING = r'"(?:[\t !#-\[\]-~\x80-\xff]|\\[\t -~\x80-\xff])*"'
_JSON_CONTENT_TYPE = re.compile(
    rf"application/json(?:[ \t]*;[ \t]*{_HTTP_TOKEN}=(?:{_HTTP_TOKEN}|{_HTTP_QUOTED_STRING}))*",
    re.IGNORECASE | re.ASCII,
)


def _reject_json_constant(constant: str) -> Any:
    raise ValueError(f"non-finite JSON constant {constant!r} is not allowed")


def is_json_content_type(header_val: str | None) -> bool:
    """Return True iff ``header_val`` has media type ``application/json``."""
    return header_val is not None and _JSON_CONTENT_TYPE.fullmatch(header_val.strip(" \t")) is not None


def parse_json_strict(raw_bytes: bytes) -> Any:
    """Decode strict UTF-8 JSON rejecting ``NaN`` and ``±Infinity``."""
    text = raw_bytes.decode("utf-8")
    return json.loads(text, parse_constant=_reject_json_constant)


def dump_json_strict(obj: Any) -> bytes:
    """Serialize ``obj`` to UTF-8 JSON rejecting ``NaN`` and ``±Infinity``."""
    return json.dumps(obj, allow_nan=False).encode("utf-8")


def _parse_semver(ver: str) -> tuple[int, int, int] | None:
    m = _SEMVER_RE.fullmatch(ver)
    if m is None:
        return None
    return int(m.group(1)), int(m.group(2)), int(m.group(3))


def check_interface_header(
    header_val: str, iface_name: str, provider_version: str | None
) -> str | None:
    """Validate ``X-Caravan-Rpc-Interface``; return error message or ``None`` if valid."""
    if not header_val:
        if provider_version:
            return (
                f"missing {HEADER_INTERFACE} header; "
                f"provider serves {iface_name}@{provider_version}"
            )
        return f"missing {HEADER_INTERFACE} header; expected {iface_name}"

    if not provider_version:
        if header_val != iface_name:
            return f"interface mismatch: expected {iface_name!r}, got {header_val!r}"
        return None

    if "@" not in header_val:
        return f"provider serves {iface_name}@{provider_version}; got {header_val!r}"
    hdr_iface, hdr_ver = header_val.split("@", 1)
    if hdr_iface != iface_name:
        return f"provider serves {iface_name}@{provider_version}; got {header_val!r}"
    prov = _parse_semver(provider_version)
    req = _parse_semver(hdr_ver)
    if prov is None or req is None or req[0] != prov[0] or req[1] > prov[1]:
        return f"provider serves {iface_name}@{provider_version}; incompatible client {header_val!r}"
    return None


def _check_bearer_token(auth_header: str, expected_token: str | None) -> bool:
    """Constant-time Bearer token check; never short-circuits on missing expected token."""
    provided = ""
    has_bearer = auth_header.startswith("Bearer ")
    if has_bearer:
        provided = auth_header[len("Bearer ") :]
    target = expected_token if expected_token else _DUMMY_TOKEN
    match = hmac.compare_digest(provided.encode("utf-8"), target.encode("utf-8"))
    return bool(has_bearer and provided and expected_token and match)


@dataclass(frozen=True)
class WireResponse:
    """Transport-neutral HTTP/Lambda response produced by :class:`WireServer`."""

    status: int
    headers: dict[str, str]
    body: bytes


@dataclass
class InterfaceEntry:
    """Registered ``@wagon`` interface hosted by a :class:`WireServer`.

    Its representation shows whether the token is set, never its value.
    """

    interface_cls: type
    version: str | None = None
    token: str | None = None
    impl: Any = None

    def __repr__(self) -> str:
        token = None if self.token is None else "<redacted>"
        return (
            f"InterfaceEntry(interface_cls={self.interface_cls!r}, version={self.version!r}, "
            f"token={token}, impl={self.impl!r})"
        )


class InFlight:
    """Counts requests in progress so a drain can wait for them to complete."""

    def __init__(self) -> None:
        self._cond = threading.Condition()
        self._count = 0

    def __enter__(self) -> InFlight:
        with self._cond:
            self._count += 1
        return self

    def __exit__(self, *exc: Any) -> None:
        with self._cond:
            self._leave_locked()

    def _leave_locked(self) -> None:
        self._count -= 1
        if self._count == 0:
            self._cond.notify_all()

    def lease(self) -> InFlightLease:
        """Count one request now; it stops counting when its lease is fully released."""
        with self._cond:
            self._count += 1
        return InFlightLease(self)

    @property
    def count(self) -> int:
        with self._cond:
            return self._count

    def wait_idle(self, timeout: float | None = None) -> bool:
        """Block until no request is in progress; ``False`` if ``timeout`` expired first."""
        with self._cond:
            return self._cond.wait_for(lambda: self._count == 0, timeout=timeout)


class InFlightLease:
    """One request's place in an :class:`InFlight` count, which can outlast the request.

    The request holds the lease; a worker thread running the request's method
    takes a hold of its own with ``retain``. The count drops once, when the last
    hold is released, so a request counts as one however many hold it.
    """

    def __init__(self, inflight: InFlight) -> None:
        self._inflight = inflight
        self._holds = 1

    def retain(self) -> None:
        with self._inflight._cond:
            self._holds += 1

    def release(self) -> None:
        with self._inflight._cond:
            self._holds -= 1
            if self._holds == 0:
                self._inflight._leave_locked()

    def __enter__(self) -> InFlightLease:
        return self

    def __exit__(self, *exc: Any) -> None:
        self.release()


def _make_response(status: int, payload: dict[str, Any]) -> WireResponse:
    return WireResponse(
        status=status,
        headers={
            "Content-Type": "application/json",
            HEADER_WIRE_VERSION: WIRE_VERSION,
        },
        body=dump_json_strict(payload),
    )


def _error_response(
    status: int,
    code: str,
    message: str,
    *,
    details: Any = None,
    has_details: bool = False,
) -> WireResponse:
    err_obj: dict[str, Any] = {"code": code, "message": message}
    if has_details:
        err_obj["details"] = _codec.to_wire_json(details, "error.details")
    return _make_response(status, {"ok": False, "error": err_obj})


def _split_positional(signature: inspect.Signature, kwargs: dict[str, Any]) -> list[Any]:
    return [
        kwargs.pop(name)
        for name, param in signature.parameters.items()
        if param.kind is inspect.Parameter.POSITIONAL_ONLY and name != "self"
    ]


def _invoke_method(
    fn: Callable[..., Any],
    signature: inspect.Signature,
    kwargs: dict[str, Any],
    traceparent: str,
    tracestate: str,
) -> Any:
    """Invoke a sync ``def`` or ``async def`` wagon method with W3C trace context bound."""
    args = _split_positional(signature, kwargs)
    if inspect.iscoroutinefunction(fn):
        async def _run_coro() -> Any:
            with trace_context(traceparent, tracestate):
                return await fn(*args, **kwargs)

        return _run_async(_run_coro)

    with trace_context(traceparent, tracestate):
        result = fn(*args, **kwargs)

    if inspect.isawaitable(result):
        async def _await_result() -> Any:
            with trace_context(traceparent, tracestate):
                return await result

        return _run_async(_await_result)
    return result


async def _invoke_method_async(
    fn: Callable[..., Any],
    signature: inspect.Signature,
    kwargs: dict[str, Any],
    traceparent: str,
    tracestate: str,
    lease: InFlightLease | None = None,
) -> Any:
    """Invoke a wagon method from an event loop: ``async def`` is awaited on this loop."""
    args = _split_positional(signature, kwargs)
    if inspect.iscoroutinefunction(fn):
        with trace_context(traceparent, tracestate):
            return await fn(*args, **kwargs)

    # A plain ``def`` runs in a worker thread, which cancelling the request
    # cannot stop. The thread takes its own hold on the request's lease and
    # releases it when it returns, so the request stays counted until the method
    # has really finished. ``shield`` lets a cancellation reach the caller at
    # once without cancelling the work item, which would skip that release if
    # it had not started; an item whose request is gone skips the method.
    abandoned = threading.Event()

    def _call() -> Any:
        try:
            if abandoned.is_set():
                return None
            with trace_context(traceparent, tracestate):
                return fn(*args, **kwargs)
        finally:
            if lease is not None:
                lease.release()

    if lease is not None:
        lease.retain()
    try:
        work = asyncio.get_running_loop().run_in_executor(
            None, contextvars.copy_context().run, _call
        )
    except BaseException:
        if lease is not None:
            lease.release()
        raise
    try:
        result = await asyncio.shield(work)
    except asyncio.CancelledError:
        abandoned.set()
        # No one awaits the work now: retrieve its outcome so a method that
        # fails after its request is gone is not reported as never retrieved.
        work.add_done_callback(lambda done: done.cancelled() or done.exception())
        raise
    if inspect.isawaitable(result):
        with trace_context(traceparent, tracestate):
            return await result
    return result


def _run_async(coro_factory: Callable[[], Any]) -> Any:
    """Run a coroutine from synchronous code: on a fresh loop, or in a worker thread
    when this thread already runs a loop. Only synchronous adapters reach this."""
    try:
        asyncio.get_running_loop()
    except RuntimeError:
        return asyncio.run(coro_factory())

    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
        return pool.submit(lambda: asyncio.run(coro_factory())).result()


@dataclass(frozen=True)
class _Route:
    entry: InterfaceEntry
    method_name: str
    headers: dict[str, str]


class RequestFields(dict[str, str]):
    """Request fields by lower-case name, for adapters that receive raw pairs.

    A repeated field's values are joined with ``", "``, and its name is kept in
    ``repeated`` so the wire core still knows it occurred more than once.
    """

    def __init__(self, pairs: Iterable[tuple[str, str]] = ()) -> None:
        super().__init__()
        self.repeated: set[str] = set()
        for name, value in pairs:
            self.add(name, value)

    def add(self, name: str, value: str) -> None:
        key = name.lower()
        if key in self:
            self.repeated.add(key)
            self[key] = f"{self[key]}, {value}"
        else:
            self[key] = value


class WireServer:
    """Multi-interface Wire 2 server core shared by HTTP, ASGI and Lambda adapters."""

    def __init__(
        self,
        *,
        auth_mode: str = AUTH_BEARER,
        shared_token: str | None = None,
        max_body_bytes: int = DEFAULT_MAX_BODY_BYTES,
        ready: bool = True,
    ) -> None:
        if auth_mode not in VALID_AUTH_MODES:
            raise ValueError(
                f"invalid auth_mode {auth_mode!r}; expected one of {sorted(VALID_AUTH_MODES)}"
            )
        if max_body_bytes <= 0:
            raise ValueError(f"max_body_bytes must be positive; got {max_body_bytes}")
        self._auth_mode = auth_mode
        self._shared_token = shared_token
        self._max_body_bytes = max_body_bytes
        self._lock = threading.RLock()
        self._ready = ready
        self._draining = False
        self._interfaces: dict[str, InterfaceEntry] = {}
        self.inflight = InFlight()

    @property
    def max_body_bytes(self) -> int:
        return self._max_body_bytes

    @property
    def auth_mode(self) -> str:
        return self._auth_mode

    @property
    def draining(self) -> bool:
        with self._lock:
            return self._draining

    def register(
        self,
        interface_cls: type,
        *,
        version: str | None = None,
        token: str | None = None,
        impl: Any = None,
    ) -> None:
        """Register a ``@wagon`` interface class on this server.

        Without ``impl`` each call looks up the provider registered for the
        interface at that moment, as a local client does; this is how the
        serving path registers every route. ``impl`` pins one object instead,
        for driving the wire core directly (tests).
        """
        if not getattr(interface_cls, "__caravan_wagon__", False):
            raise TypeError(f"{interface_cls.__name__} is not @wagon-decorated")
        _codec.bind_interface(interface_cls)
        with self._lock:
            self._interfaces[interface_cls.__name__] = InterfaceEntry(
                interface_cls=interface_cls,
                version=version,
                token=token,
                impl=impl,
            )

    def set_ready(self, ready: bool) -> None:
        with self._lock:
            self._ready = ready

    def set_draining(self, draining: bool) -> None:
        with self._lock:
            self._draining = draining

    def _has_all_providers_locked(self) -> bool:
        if not self._interfaces:
            return False
        for entry in self._interfaces.values():
            if entry.impl is not None:
                continue
            try:
                _registry.lookup(entry.interface_cls)
            except LookupError:
                return False
        return True

    def is_ready(self) -> bool:
        with self._lock:
            if not self._ready or self._draining:
                return False
            return self._has_all_providers_locked()

    # ----------------------------------------------------------------- #
    # Steps 1-5: no body bytes are read.
    # ----------------------------------------------------------------- #

    def _precheck(
        self,
        method: str,
        path: str,
        headers: Mapping[str, str],
        platform_identity: bool,
    ) -> WireResponse | _Route:
        upper_method = method.upper()
        # A repeated field is combined with ", " as HTTP allows, never resolved
        # to one of its values, and the fields that repeated are remembered:
        # bearer authentication refuses a repeated Authorization outright.
        lower_headers: dict[str, str] = {}
        repeated: set[str] = set(getattr(headers, "repeated", ()))
        for k, v in headers.items():
            name = k.lower()
            if name in lower_headers:
                repeated.add(name)
                lower_headers[name] = f"{lower_headers[name]}, {v}"
            else:
                lower_headers[name] = v

        if path == HEALTH_PATH:
            if upper_method != "GET":
                return _error_response(405, CODE_BAD_REQUEST, "health endpoint requires GET")
            if not self.is_ready():
                return _error_response(503, CODE_UNAVAILABLE, "server is unavailable")
            return _make_response(200, {"ok": True})

        if not path.startswith(PATH_PREFIX):
            return _error_response(404, CODE_UNKNOWN_INTERFACE, "unknown rpc endpoint")

        # Parse /{Interface}/{method} without revealing route existence before Step 2.
        tail = path[len(PATH_PREFIX) :]
        parts = tail.split("/")
        valid_route = len(parts) == 2 and bool(parts[0]) and bool(parts[1])
        iface_name = parts[0] if valid_route else ""
        method_name = parts[1] if valid_route else ""

        # Step 1: Wire version (body unread).
        if lower_headers.get(HEADER_WIRE_VERSION.lower()) != WIRE_VERSION:
            return _error_response(
                400,
                CODE_UNSUPPORTED_VERSION,
                f"expected {HEADER_WIRE_VERSION}: {WIRE_VERSION}",
            )

        with self._lock:
            entry = self._interfaces.get(iface_name) if valid_route else None

        # Step 2: Authentication (body unread). The same 401 for every failure.
        if self._auth_mode == AUTH_NONE:
            pass
        elif self._auth_mode == AUTH_PROVIDER:
            # The platform authenticated the caller only when it says so on the request.
            if not platform_identity:
                return _error_response(
                    401, CODE_UNAUTHENTICATED, "missing or invalid bearer token"
                )
        elif self._auth_mode == AUTH_BEARER:
            expected_token = (
                entry.token
                if (entry is not None and entry.token)
                else self._shared_token
            )
            # A repeated Authorization field fails like a missing one: its joined
            # value could otherwise equal a token that itself contains ", ".
            authorization_repeated = HEADER_AUTHORIZATION.lower() in repeated
            if not _check_bearer_token(
                lower_headers.get(HEADER_AUTHORIZATION.lower(), ""),
                expected_token,
            ) or authorization_repeated:
                return _error_response(
                    401, CODE_UNAUTHENTICATED, "missing or invalid bearer token"
                )
        else:
            return _error_response(401, CODE_UNAUTHENTICATED, "invalid authentication mode")

        # Step 3: Readiness / drain (body unread; zero interface/method names).
        if not self.is_ready():
            return _error_response(503, CODE_UNAVAILABLE, "server is unavailable")

        # Step 4: Interface and method lookup (body unread).
        if not valid_route or entry is None:
            return _error_response(404, CODE_UNKNOWN_INTERFACE, "unknown interface")
        if upper_method != "POST":
            return _error_response(405, CODE_BAD_REQUEST, "rpc endpoint requires POST")
        if method_name not in entry.interface_cls.__caravan_methods__:
            return _error_response(404, CODE_UNKNOWN_METHOD, "unknown method")

        # Step 5: Interface version header (body unread).
        iface_err = check_interface_header(
            lower_headers.get(HEADER_INTERFACE.lower(), ""),
            entry.interface_cls.__name__,
            entry.version,
        )
        if iface_err is not None:
            return _error_response(400, CODE_INTERFACE_MISMATCH, iface_err)
        return _Route(entry=entry, method_name=method_name, headers=lower_headers)

    # ----------------------------------------------------------------- #
    # Steps 6-7: the body, already read under the limit.
    # ----------------------------------------------------------------- #

    def _decode(
        self, route: _Route, raw_body: bytes, too_large: bool
    ) -> WireResponse | dict[str, Any]:
        if too_large or len(raw_body) > self._max_body_bytes:
            return _error_response(
                413,
                CODE_PAYLOAD_TOO_LARGE,
                f"request body exceeds limit of {self._max_body_bytes} bytes",
            )

        if not is_json_content_type(route.headers.get("content-type")):
            return _error_response(400, CODE_BAD_REQUEST, "Content-Type must be application/json")

        try:
            envelope = parse_json_strict(raw_body)
        except (ValueError, RecursionError) as exc:
            return _error_response(400, CODE_BAD_REQUEST, f"invalid JSON request body: {exc}")

        if type(envelope) is not dict or set(envelope.keys()) != {"args"}:
            return _error_response(
                400, CODE_BAD_REQUEST, "request body must be an object with sole key 'args'"
            )
        if type(envelope["args"]) is not dict:
            return _error_response(400, CODE_BAD_REQUEST, "envelope 'args' must be a JSON object")

        # Step 7: Argument decoding & bounds (400 bad-argument).
        try:
            return _codec.decode_call(
                route.entry.interface_cls, route.method_name, envelope, apply_defaults=True
            )
        except (BadArgumentError, RecursionError) as exc:
            return _error_response(400, CODE_BAD_ARGUMENT, str(exc))

    # ----------------------------------------------------------------- #
    # Step 8: the call.
    # ----------------------------------------------------------------- #

    def _target(self, route: _Route) -> WireResponse | tuple[Callable[..., Any], inspect.Signature]:
        try:
            entry = route.entry
            impl = entry.impl if entry.impl is not None else _registry.lookup(entry.interface_cls)
            fn = getattr(impl, route.method_name)
        except Exception as exc:
            return _error_response(500, CODE_INTERNAL, str(exc))
        return fn, route.entry.interface_cls.__caravan_methods__[route.method_name]

    @staticmethod
    def _remote_error(exc: RpcRemoteError) -> WireResponse:
        if not isinstance(exc.code, str) or not exc.code or not isinstance(exc.message, str):
            return _error_response(
                500, CODE_INTERNAL, "logical error requires a non-empty string code and a string message"
            )
        try:
            return _error_response(
                200,
                exc.code,
                exc.message,
                details=exc.details,
                has_details=exc.has_details,
            )
        except Exception as enc_exc:
            return _error_response(500, CODE_INTERNAL, f"encode error details: {enc_exc}")

    @staticmethod
    def _result(route: _Route, result: Any) -> WireResponse:
        try:
            encoded = _codec.encode_return(route.entry.interface_cls, route.method_name, result)
            return _make_response(200, {"ok": True, "result": encoded})
        except Exception as exc:
            return _error_response(500, CODE_INTERNAL, f"encode result: {exc}")

    # ----------------------------------------------------------------- #
    # Entry points.
    # ----------------------------------------------------------------- #

    def handle_request(
        self,
        method: str,
        path: str,
        headers: Mapping[str, str],
        read_body: Callable[[int], tuple[bytes, bool]],
        *,
        platform_identity: bool = False,
    ) -> WireResponse:
        """Dispatch ``/_caravan/health`` or ``/_caravan/rpc/{Interface}/{method}``.

        ``platform_identity`` is true only when the platform that delivered the
        request says it authenticated the caller (``provider`` mode).
        """
        route = self._precheck(method, path, headers, platform_identity)
        if isinstance(route, WireResponse):
            return route

        # Step 6: Bounded body read (413) + Content-Type & envelope syntax (400 bad-request).
        try:
            raw_body, too_large = read_body(self._max_body_bytes)
        except ValueError as exc:
            return _error_response(400, CODE_BAD_REQUEST, str(exc))
        except Exception:
            return _error_response(400, CODE_BAD_REQUEST, "failed to read request body")
        kwargs = self._decode(route, raw_body, too_large)
        if isinstance(kwargs, WireResponse):
            return kwargs

        target = self._target(route)
        if isinstance(target, WireResponse):
            return target
        fn, signature = target
        try:
            result = _invoke_method(
                fn,
                signature,
                kwargs,
                route.headers.get(HEADER_TRACEPARENT, ""),
                route.headers.get(HEADER_TRACESTATE, ""),
            )
        except RpcRemoteError as exc:
            return self._remote_error(exc)
        except Exception as exc:
            traceback.print_exc(file=sys.stderr)
            return _error_response(200, type(exc).__name__, str(exc))
        return self._result(route, result)

    async def handle_request_async(
        self,
        method: str,
        path: str,
        headers: Mapping[str, str],
        read_body: Callable[[int], Awaitable[tuple[bytes, bool]]],
        *,
        platform_identity: bool = False,
        lease: InFlightLease | None = None,
    ) -> WireResponse:
        """As :meth:`handle_request`, on the caller's event loop.

        ``lease`` is the request's in-flight lease; a plain ``def`` method's
        worker thread holds it until the method returns.
        """
        route = self._precheck(method, path, headers, platform_identity)
        if isinstance(route, WireResponse):
            return route

        try:
            raw_body, too_large = await read_body(self._max_body_bytes)
        except ValueError as exc:
            return _error_response(400, CODE_BAD_REQUEST, str(exc))
        except Exception:
            return _error_response(400, CODE_BAD_REQUEST, "failed to read request body")
        kwargs = self._decode(route, raw_body, too_large)
        if isinstance(kwargs, WireResponse):
            return kwargs

        target = self._target(route)
        if isinstance(target, WireResponse):
            return target
        fn, signature = target
        try:
            result = await _invoke_method_async(
                fn,
                signature,
                kwargs,
                route.headers.get(HEADER_TRACEPARENT, ""),
                route.headers.get(HEADER_TRACESTATE, ""),
                lease,
            )
        except RpcRemoteError as exc:
            return self._remote_error(exc)
        except Exception as exc:
            traceback.print_exc(file=sys.stderr)
            return _error_response(200, type(exc).__name__, str(exc))
        return self._result(route, result)
