"""Mount the Wire 2 routes into an ASGI 3 application.

``mount(app, *interfaces)`` returns one ASGI 3 middleware around ``app``:

* ``/_caravan/rpc/{Interface}/{method}`` and ``/_caravan/health`` (every
  ``/_caravan/`` path) go to the Wire 2 core;
* every other path, and the ``lifespan`` protocol, pass through to ``app``.

Paths are matched below the application's ``root_path``: with ``root_path``
``/api`` the wire routes are ``/api/_caravan/...``, where a framework mounted at
``/api`` would see its own routes. ``root_path`` is stripped from ``path`` only
when ``path`` starts with it, as ASGI servers pass the full path.

Repeated request fields are combined with ``", "`` as HTTP allows, and the
core remembers which repeated: a repeated ``Authorization`` fails bearer
authentication with the same ``401`` as a missing one, and repeated
``Content-Length`` values must agree, as on the standalone listener.

Ownership: while an owner is active, the mounted interfaces are local to this
process's clients.

* The mount itself owns them from ``mount`` until the first lifespan startup
  completes, the application reports ``lifespan.startup.failed``, or the mount
  object is discarded, whichever comes first. A server that runs no lifespan
  protocol therefore serves them for as long as it keeps the mount.
* Each lifespan scope (ASGI runs one per event loop) is then an owner of its
  own, from its ``lifespan.startup.complete`` until it completes its shutdown or
  its scope ends. Stopping one event loop leaves the others serving.
* After the last lifespan stops, the interfaces are not local again until
  another lifespan startup completes. Another owner of the same interface (a
  second mount, a listener) keeps it local until it stops too.

The application owns its port, its routes and its shutdown. The SDK installs
no signal handler in mounted mode. The wire routes drain when either of two
inputs says so, and each is cleared only by what set it:

* the host's request, set and cleared with the middleware's ``handle``;
* the lifespan drain, set once no started lifespan is still running (the last
  one has received ``lifespan.shutdown``) and cleared when a lifespan startup
  completes.

An ``async def`` wagon method is awaited on the application's own event loop;
a plain ``def`` method runs in a worker thread so it does not block the loop,
and its request counts as in flight (``handle.inflight``) until the method
returns, even if the request is cancelled first.

The serving checks run at ``mount``: a refusal raises
:class:`caravan_rpc.StartupRefusal` before the routes exist. No framework is
required; any ASGI 3 server (for example uvicorn) can serve the result.
"""

from __future__ import annotations

import threading
import weakref
from collections.abc import Awaitable, Callable, MutableMapping, Sequence
from typing import Any

from . import _pinned, _resolve, _startup
from ._wire import ROUTE_PREFIX, InFlightLease, RequestFields, WireServer

Scope = MutableMapping[str, Any]
Message = MutableMapping[str, Any]
Receive = Callable[[], Awaitable[Message]]
Send = Callable[[Message], Awaitable[None]]
ASGIApp = Callable[[Scope, Receive, Send], Awaitable[None]]


class _DrainState:
    """The mount's two drain inputs, shared by the mount and its handle.

    It holds no reference to the mount, so a handle does not keep a discarded
    mount alive.
    """

    def __init__(self, wire_server: WireServer) -> None:
        self.lock = threading.Lock()
        self.wire_server = wire_server
        self.host_draining = False
        # Lifespans between their completed startup and their lifespan.shutdown.
        self.running = 0
        self.ever_ran = False

    def draining_locked(self) -> bool:
        return self.host_draining or (self.ever_ran and self.running == 0)

    def push_locked(self) -> None:
        self.wire_server.set_draining(self.draining_locked())


class MountHandle:
    """Readiness controls for mounted serving: the application decides when.

    ``set_draining`` sets the host's own drain request; only the host clears
    it. ``draining`` reports the combined state, the host's request or the
    lifespan drain.
    """

    def __init__(self, state: _DrainState) -> None:
        self._state = state

    def set_ready(self, ready: bool = True) -> None:
        self._state.wire_server.set_ready(ready)

    def set_draining(self, draining: bool = True) -> None:
        with self._state.lock:
            self._state.host_draining = draining
            self._state.push_locked()

    @property
    def ready(self) -> bool:
        return self._state.wire_server.is_ready()

    @property
    def draining(self) -> bool:
        with self._state.lock:
            return self._state.draining_locked()

    @property
    def inflight(self) -> int:
        return self._state.wire_server.inflight.count


class _LifespanOwner:
    """One lifespan scope: an owner from its completed startup to its shutdown."""

    def __init__(self, served: tuple[str, ...], state: _DrainState) -> None:
        self._served = served
        self._state = state
        self._epoch: int | None = None
        self._running = False

    def started(self) -> None:
        state = self._state
        with state.lock:
            if self._epoch is None:
                self._epoch = _startup._acquire_serving(self._served)
            if not self._running:
                self._running = True
                state.running += 1
                state.ever_ran = True
                state.push_locked()

    def stopping(self) -> None:
        state = self._state
        with state.lock:
            if self._running:
                self._running = False
                state.running -= 1
                state.push_locked()

    def stopped(self) -> None:
        self.stopping()
        with self._state.lock:
            if self._epoch is not None:
                _startup._release_serving(self._served, self._epoch)
                self._epoch = None


class CaravanMount:
    """The ASGI 3 middleware ``mount`` returns.

    The mount owns its interfaces (they are local to this process's clients)
    from ``mount`` until the first lifespan startup completes, an explicit
    ``lifespan.startup.failed``, or the mount being discarded. Each lifespan
    scope then owns them from its completed startup until its shutdown
    completes. Another owner of the same interface (a second mount, a
    listener) keeps it local until it stops too.

    The wire routes drain on the host's request (``handle.set_draining``) or
    once no started lifespan is running; each input is cleared only by what
    set it.
    """

    def __init__(self, app: ASGIApp, wire_server: WireServer, served: Sequence[str]) -> None:
        self.app = app
        self.wire_server = wire_server
        self._served = tuple(served)
        self._state = _DrainState(wire_server)
        self.handle = MountHandle(self._state)
        epoch = _startup._acquire_serving(self._served)
        # The mount's own ownership, released exactly once: by the first
        # completed lifespan startup, an explicit startup failure, or the mount
        # being garbage-collected. The callback holds no reference to the mount.
        self._own = weakref.finalize(self, _startup._release_serving, self._served, epoch)
        self._own.atexit = False

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] == "http":
            path = _route_path(scope)
            if path.startswith(ROUTE_PREFIX):
                # A lease, not the bare count: a plain ``def`` method's worker
                # thread holds it too, past a cancelled request.
                with self.wire_server.inflight.lease() as lease:
                    await self._wire(scope, path, receive, send, lease)
                return
        if scope["type"] == "lifespan":
            await self._lifespan(scope, receive, send)
            return
        await self.app(scope, receive, send)

    async def _lifespan(self, scope: Scope, receive: Receive, send: Send) -> None:
        owner = _LifespanOwner(self._served, self._state)

        async def _receive() -> Message:
            message = await receive()
            if message.get("type") == "lifespan.shutdown":
                owner.stopping()
            return message

        async def _send(message: Message) -> None:
            kind = message.get("type")
            if kind == "lifespan.startup.complete":
                # Take this lifespan's ownership before the mount gives up its
                # own, so the interfaces never pass through unowned.
                owner.started()
                self._own()
            elif kind == "lifespan.startup.failed":
                self._own()
            await send(message)
            if kind in ("lifespan.shutdown.complete", "lifespan.shutdown.failed"):
                owner.stopped()

        try:
            await self.app(scope, _receive, _send)
        finally:
            # An application that raises without a startup reply leaves the
            # mount's own ownership as it was: servers read that as "lifespan
            # unsupported" and keep serving.
            owner.stopped()

    async def _wire(
        self, scope: Scope, path: str, receive: Receive, send: Send, lease: InFlightLease
    ) -> None:
        headers = RequestFields(
            (raw_name.decode("latin-1"), raw_value.decode("latin-1"))
            for raw_name, raw_value in scope.get("headers") or []
        )
        method = scope.get("method", "GET")

        async def read_body(limit: int) -> tuple[bytes, bool]:
            # Wire 2 Step 6: the first and only body read, bounded by ``limit``.
            declared = headers.get("content-length")
            if declared is not None:
                # Repeated or comma-combined lengths must give the same decimal value.
                size: str | None = None
                for part in declared.split(","):
                    digits = part.strip(" \t")
                    if not digits.isascii() or not digits.isdecimal():
                        raise ValueError("invalid Content-Length")
                    digits = digits.lstrip("0") or "0"
                    if size is not None and digits != size:
                        raise ValueError("conflicting Content-Length values")
                    size = digits
                if size is not None and int(size) > limit:
                    return b"", True
            buf = bytearray()
            while True:
                message = await receive()
                if message["type"] == "http.disconnect":
                    raise ValueError("client disconnected before the request body ended")
                buf.extend(message.get("body", b""))
                if len(buf) > limit:
                    return b"", True
                if not message.get("more_body", False):
                    return bytes(buf), False

        resp = await self.wire_server.handle_request_async(
            method, path, headers, read_body, lease=lease
        )
        response_headers = [
            (name.lower().encode("latin-1"), value.encode("latin-1"))
            for name, value in resp.headers.items()
        ]
        response_headers.append((b"content-length", str(len(resp.body)).encode("ascii")))
        await send(
            {"type": "http.response.start", "status": resp.status, "headers": response_headers}
        )
        await send(
            {"type": "http.response.body", "body": b"" if method == "HEAD" else resp.body}
        )


def _route_path(scope: Scope) -> str:
    path: str = scope["path"]
    root = scope.get("root_path") or ""
    if root and path.startswith(root):
        return path[len(root) :] or "/"
    return path


def mount(app: ASGIApp, *interfaces: type) -> CaravanMount:
    """Wrap ``app`` so it also serves ``interfaces`` (or the role's) on the wire routes.

    Runs the start-up contract's serving checks now, against the registrations
    made by now, and raises :class:`caravan_rpc.StartupRefusal` on a refusal.
    The routes report ready once mounted; use ``.handle`` to change that.
    A generated caller among ``interfaces`` raises ``TypeError`` first: it
    can only call.
    """
    for cls in interfaces:
        _pinned.refuse_caller(cls, "mount")
    plan = _startup.prepare(
        runtime="process",
        serve_args=_resolve.ServeArgs(
            mounted=True, interfaces=tuple(cls.__name__ for cls in interfaces)
        ),
        classes=interfaces,
        ready=True,
    )
    assert plan.wire_server is not None
    return CaravanMount(app, plan.wire_server, plan.snapshot.served)
