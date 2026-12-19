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
import re
import sys
import threading
import traceback
from collections.abc import Awaitable, Callable, Iterable, Mapping
from dataclasses import dataclass
from typing import Any

from . import _codec, _interface, _jsontext, _pinned, _registry, _stack
from ._description import Version
from ._errors import BadArgumentError, RpcDeclaredError, RpcRemoteError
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
# What can belong to an identity: a token in a message is bounded on both
# sides by the start or end of the message or a character outside this set.
_IDENTITY_CHARS = frozenset(
    "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789@._-+"
)
# HTTP parameter values are tokens or quoted strings (RFC 9110 section 5.6.6).
_HTTP_TOKEN = r"[A-Za-z0-9!#$%&'*+.^_`|~-]+"
_HTTP_QUOTED_STRING = r'"(?:[\t !#-\[\]-~\x80-\xff]|\\[\t -~\x80-\xff])*"'
_JSON_CONTENT_TYPE = re.compile(
    rf"application/json(?:[ \t]*;[ \t]*{_HTTP_TOKEN}=(?:{_HTTP_TOKEN}|{_HTTP_QUOTED_STRING}))*",
    re.IGNORECASE | re.ASCII,
)


def _reject_json_constant(constant: str) -> Any:
    raise ValueError(f"non-finite JSON constant {constant!r} is not allowed")


_HTTP_PARAM_RE = re.compile(
    rf"[ \t]*;[ \t]*({_HTTP_TOKEN})=(?:{_HTTP_TOKEN}|{_HTTP_QUOTED_STRING})",
    re.ASCII,
)


def is_json_content_type(header_val: str | None) -> bool:
    """Return True iff ``header_val`` has media type ``application/json`` with
    optional non-repeating RFC 9110 ``name=value`` parameters."""
    if header_val is None:
        return False
    trimmed = header_val.strip(" \t")
    if _JSON_CONTENT_TYPE.fullmatch(trimmed) is None:
        return False
    seen: set[str] = set()
    for match in _HTTP_PARAM_RE.finditer(trimmed, len("application/json")):
        pname = match.group(1).lower()
        if pname in seen:
            return False
        seen.add(pname)
    return True


def parse_json_strict(raw_bytes: bytes) -> _jsontext.Message:
    """Read one message (``_jsontext.read``) rejecting ``NaN`` and ``±Infinity``."""
    return _jsontext.read(raw_bytes, parse_constant=_reject_json_constant)


def parse_version(text: str) -> Version | None:
    """Parse an interface version ``M.n.p``, or return ``None`` if it is not one.

    The description model's grammar (``wire/interface.md`` §8), the same for
    a header as for a description file: three components of ASCII digits
    separated by ``.``, nothing before or after, no leading zero on a
    component of more than one digit, each at most 9007199254740991.
    """
    try:
        return Version.parse(text)
    except ValueError:
        return None


def _token_at(text: str, token: str) -> int:
    """Offset of the first occurrence of ``token`` in ``text`` that is a token
    of its own (bounded by the ends of ``text`` or characters outside
    ``_IDENTITY_CHARS``), or -1."""
    start = 0
    while token:
        at = text.find(token, start)
        if at < 0:
            break
        end = at + len(token)
        if (at == 0 or text[at - 1] not in _IDENTITY_CHARS) and (
            end == len(text) or text[end] not in _IDENTITY_CHARS
        ):
            return at
        start = at + 1
    return -1


def _without_echo(message: str, header_val: str, named: str) -> str:
    """``message``, unless it repeats the caller's header as a token of its own.

    ``named`` is what the answer must name (the provider's identity, or the
    bare provider's name); it is taken out before looking, so a header that it
    contains is not mistaken for an echo. A message whose prose happens to spell
    the header (a header ``serves``, say) gives way to ``named`` alone.
    """
    if not header_val:
        return message
    at = _token_at(message, named)
    rest = message if at < 0 else message[:at] + " " + message[at + len(named) :]
    return named if _token_at(rest, header_val) >= 0 else message


def check_interface_header(
    header_val: str, iface_name: str, provider_version: str | None
) -> str | None:
    """Wire 2 Step 5: return the ``interface-mismatch`` message, or ``None`` when served.

    A provider with no version serves the bare name only. A described provider
    at ``M.n.p`` serves ``<name>@<M.k.q>`` with the same name and major and
    ``k <= n``. Every refusal by a described provider names its identity
    ``<name>@<M.n.p>`` exactly once, as a token; no such answer repeats the
    caller's header as a token of its own (a compatible-looking caller version
    alone may appear). A provider with no version answers in its long-standing
    wording, which does quote the header.
    """
    if not provider_version:
        if not header_val:
            return f"missing {HEADER_INTERFACE} header; expected {iface_name}"
        if header_val != iface_name:
            return f"interface mismatch: expected {iface_name!r}, got {header_val!r}"
        return None

    identity = f"{iface_name}@{provider_version}"
    provider = parse_version(provider_version)
    if not header_val:
        message = f"missing {HEADER_INTERFACE} header; provider serves {identity}"
    elif provider is None:
        message = f"provider version is not M.n.p; provider serves {identity}"
    else:
        caller_name, at, caller_version = header_val.partition("@")
        caller = parse_version(caller_version)
        if not at or caller_name != iface_name:
            message = f"interface mismatch: provider serves {identity}"
        elif caller is None:
            message = f"caller version is not M.n.p; provider serves {identity}"
        elif provider.serves(caller):
            return None
        else:
            message = f"incompatible caller version {caller}; provider serves {identity}"
    return _without_echo(message, header_val, identity)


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
        body=_jsontext.write(payload),
    )


_MAX_ERROR_MESSAGE_CHARS = 16384


def _error_response(status: int, code: str, message: str) -> WireResponse:
    """A refusal or failure the server itself reports.

    ``message`` may quote what an implementation raised, which can be any text:
    half of a surrogate pair in it is spelled as its escape, and the text is
    bounded so a single malformed request cannot produce an unbounded reply.
    """
    whole = message.encode("utf-8", "backslashreplace").decode("utf-8")
    if len(whole) > _MAX_ERROR_MESSAGE_CHARS:
        whole = whole[: _MAX_ERROR_MESSAGE_CHARS - 3] + "..."
    return _make_response(status, {"ok": False, "error": {"code": code, "message": whole}})


def _logical_error(
    code: str, message: str, *, details: Any = None, has_details: bool = False
) -> WireResponse:
    """The method's own failure, exactly as raised: text that no message can hold
    raises, and is never changed."""
    err_obj: dict[str, Any] = {"code": code, "message": message}
    if has_details:
        err_obj["details"] = _codec.to_wire_json(details, "error.details")
    return _make_response(200, {"ok": False, "error": err_obj})


def _cannot_encode(what: str, exc: Exception) -> WireResponse:
    """The answer when what a method gave cannot be sent, reported on this side."""
    _report_exception()
    try:
        message = f"encode {what}: {exc}"
    except Exception:
        # The exception itself can fail to format. The provider still owes an answer.
        message = f"cannot encode {what}"
    return _error_response(500, CODE_INTERNAL, message)


def _no_thread(exc: _stack.NoThreadError) -> WireResponse:
    """The answer when this process cannot start a thread the request needs."""
    _report_exception()
    return _error_response(500, CODE_INTERNAL, str(exc))


def _report_exception() -> None:
    """Print the exception being handled to standard error. An answer is owed
    whatever becomes of the report."""
    try:
        traceback.print_exc(file=sys.stderr)
    except Exception:  # noqa: BLE001, S110
        pass


def _undeclared_error(exc: Exception) -> WireResponse:
    """A method raised ``exc``, which its interface does not declare."""
    _report_exception()
    try:
        return _logical_error(type(exc).__name__, str(exc))
    except Exception as enc_exc:
        return _cannot_encode("error", enc_exc)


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
    # Taken by the thread that runs the item, or here when the executor could
    # start none: it keeps the item and may hand it to a thread later.
    claimed = threading.Lock()

    def _call() -> Any:
        if not claimed.acquire(blocking=False):
            return None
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
    except BaseException as exc:
        if claimed.acquire(blocking=False) and lease is not None:
            lease.release()
        if isinstance(exc, RuntimeError):
            raise _stack.NoThreadError(f"no thread can be started for the method: {exc}") from exc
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
        try:
            work = pool.submit(lambda: asyncio.run(coro_factory()))
        except RuntimeError as exc:
            raise _stack.NoThreadError(f"no thread can be started for the method: {exc}") from exc
        return work.result()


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

        ``version`` is the ``M.n.p`` of the interface's description: Step 5
        then serves ``<name>@<M.k.q>`` callers it is compatible with. Without
        it the route serves the bare name only.

        A generated caller raises ``TypeError``, with or without ``impl``, and
        adds no route: it can only call.
        """
        if not getattr(interface_cls, "__caravan_wagon__", False):
            raise TypeError(f"{interface_cls.__name__} is not @wagon-decorated")
        _pinned.refuse_caller(interface_cls, "register")
        if version is not None and parse_version(version) is None:
            raise ValueError(f"{interface_cls.__name__}: version {version!r} is not M.n.p")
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
            request = parse_json_strict(raw_body)
        except (ValueError, RecursionError) as exc:
            return _error_response(400, CODE_BAD_REQUEST, f"invalid JSON request body: {exc}")
        envelope = request.value

        if request.repeats_top_name():
            return _error_response(
                400, CODE_BAD_REQUEST, "request body gives a top-level key more than once"
            )
        if type(envelope) is not dict or set(envelope.keys()) != {"args"}:
            return _error_response(
                400, CODE_BAD_REQUEST, "request body must be an object with sole key 'args'"
            )
        if type(envelope["args"]) is not dict:
            return _error_response(400, CODE_BAD_REQUEST, "envelope 'args' must be a JSON object")

        # Step 7: Argument decoding & bounds (400 bad-argument). The envelope is
        # sound by now, so a fault the reader found is inside "args".
        if not request.sound:
            return _error_response(400, CODE_BAD_ARGUMENT, request.fault())
        try:
            return _codec.decode_call(
                route.entry.interface_cls,
                route.method_name,
                envelope,
                apply_defaults=True,
                nesting=request.nesting,
            )
        except _stack.NoThreadError as exc:
            return _no_thread(exc)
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
    def _remote_error(route: _Route, exc: RpcRemoteError) -> WireResponse:
        declared = isinstance(exc, RpcDeclaredError)
        if declared and not _interface.lists_error(
            route.entry.interface_cls, route.method_name, type(exc)
        ):
            # A declared error the method does not list is the author's bug:
            # it is answered as any other undeclared exception.
            return _undeclared_error(exc)
        try:
            # Read once each: an attribute of an author's class may be a property.
            code, message = exc.code, exc.message
            if not isinstance(code, str) or not code or not isinstance(message, str):
                raise BadArgumentError(
                    "logical error requires a non-empty string code and a string message"
                )
            details, has_details = (
                _interface.wire_details(exc) if declared else (exc.details, exc.has_details)
            )
            return _logical_error(code, message, details=details, has_details=has_details)
        except Exception as enc_exc:
            return _cannot_encode("error", enc_exc)

    @staticmethod
    def _result(route: _Route, result: Any) -> WireResponse:
        try:
            encoded = _codec.encode_return(route.entry.interface_cls, route.method_name, result)
            return _make_response(200, {"ok": True, "result": encoded})
        except Exception as exc:
            return _cannot_encode("result", exc)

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
            return self._remote_error(route, exc)
        except _stack.NoThreadError as exc:
            return _no_thread(exc)
        except Exception as exc:
            return _undeclared_error(exc)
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
            return self._remote_error(route, exc)
        except _stack.NoThreadError as exc:
            return _no_thread(exc)
        except Exception as exc:
            return _undeclared_error(exc)
        return self._result(route, result)
