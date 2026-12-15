"""Start-up runtime: the only part of the SDK that reads settings, discovers
registrations, opens sockets and handles signals.

It feeds the pure resolver (``_resolve.py``) and acts on its answer:

* the process settings are read once, at the first of ``run``, ``serve``,
  mounting, the function adapter or ``client()``, and never again;
* ``client(I)`` runs the caller checks against the wagons known then;
* ``run``, ``serve`` and mounting run the serving checks (the boot checks)
  against the registrations made by then, before any socket opens;
* a refusal prints ``caravan-rpc: refused: <code>: <names>`` on standard error
  and exits with status 2 (a mount raises :class:`StartupRefusal` instead,
  since the application owns the process).

See ``wire/startup-v2.md`` for the contract.
"""

from __future__ import annotations

import os
import signal
import socket
import sys
import threading
import traceback
from collections.abc import Callable, Iterator, Mapping, Sequence
from dataclasses import dataclass
from http.server import ThreadingHTTPServer
from typing import Any, NoReturn

from . import _codec, _interface, _pinned, _registry, _resolve
from ._errors import ContractBindingError, RpcContractError
from ._wire import AUTH_BEARER, WireServer

_lock = threading.RLock()
_settings: Mapping[str, str] | None = None
# Interfaces served now, counted per active owner (listener, mount, adapter).
# ``None`` until serving first begins; from then on this set, not the role,
# says what is local to the process.
_serving: dict[str, int] | None = None
_serving_generation = 0
# Changes only when the serving state is forgotten (tests): an owner that
# acquired before then has nothing left to release.
_serving_epoch = 0


class StartupRefusal(RuntimeError):
    """The start-up contract refused the settings or registrations."""

    def __init__(self, refusal: _resolve.Refusal) -> None:
        super().__init__(refusal.line())
        self.refusal = refusal

    @property
    def code(self) -> str:
        return self.refusal.code

    @property
    def names(self) -> tuple[str, ...]:
        return self.refusal.names

    @property
    def line(self) -> str:
        return self.refusal.line()


class _StopRequested(BaseException):
    """Raised in the main thread by the first stop signal to end ``main`` or a hold."""


# --------------------------------------------------------------------------- #
# Settings and registrations
# --------------------------------------------------------------------------- #


class SettingsSnapshot(Mapping[str, str]):
    """The process settings, read once: a read-only mapping of name to value.

    Its representation names the settings and never shows a value: any setting
    may hold a credential (a ``tokenSetting`` may name any setting), and the
    snapshot holds the whole environment.
    """

    __slots__ = ("_values",)

    def __init__(self, values: Mapping[str, str]) -> None:
        self._values = dict(values)

    def __getitem__(self, name: str) -> str:
        return self._values[name]

    def __iter__(self) -> Iterator[str]:
        return iter(self._values)

    def __len__(self) -> int:
        return len(self._values)

    def __repr__(self) -> str:
        names = ", ".join(f"{name!r}: {_resolve.REDACTED}" for name in sorted(self._values))
        return f"SettingsSnapshot({{{names}}})"


def settings() -> Mapping[str, str]:
    """The process settings, read from the environment once, at first use."""
    global _settings
    with _lock:
        if _settings is None:
            _settings = SettingsSnapshot(os.environ)
        return _settings


# The function adapter's bootstrap settings that make a process a function.
_FUNCTION_ADAPTER_BOOTSTRAP = ("CARAVAN_RPC_LAMBDA_INTERFACE", "CARAVAN_RPC_LAMBDA_IMPL")


def function_adapter_configured() -> bool:
    """True when the function adapter's bootstrap settings are present.

    Once the settings are read this answers from them. Before that it looks at
    the environment **without** reading the settings, so a process that only
    imports the adapter module, and is not a function, keeps its first read
    for later.
    """
    with _lock:
        source: Mapping[str, str] = _settings if _settings is not None else os.environ
        return all(source.get(name) for name in _FUNCTION_ADAPTER_BOOTSTRAP)


def registrations(selected: Sequence[type] = ()) -> list[_resolve.Registration]:
    """The resolver's registrations; each class in ``selected`` needs a provider of its own."""
    return [
        _resolve.Registration(name, provided, version)
        for name, provided, version in _registry.known(selected)
    ]


def is_serving(interface_name: str) -> bool:
    """True when this process serves ``interface_name`` now (self-dispatch)."""
    with _lock:
        return _serving is not None and _serving.get(interface_name, 0) > 0


def _active_serving() -> tuple[tuple[str, ...] | None, int]:
    with _lock:
        if _serving is None:
            return None, _serving_generation
        return tuple(sorted(n for n, c in _serving.items() if c > 0)), _serving_generation


def serving_generation() -> int:
    """A counter that changes whenever what the process serves changes."""
    with _lock:
        return _serving_generation


def _acquire_serving(names: Sequence[str]) -> int:
    """An owner (a listener, a mount, a function adapter) starts serving ``names``.

    Returns the epoch to pass back to :func:`_release_serving`.
    """
    global _serving, _serving_generation
    with _lock:
        if _serving is None:
            _serving = {}
        for name in names:
            _serving[name] = _serving.get(name, 0) + 1
        _serving_generation += 1
        return _serving_epoch


def _release_serving(names: Sequence[str], epoch: int | None = None) -> None:
    """An owner stopped serving ``names``; another active owner keeps them served.

    With the ``epoch`` its acquire returned, a release from before the serving
    state was forgotten is ignored.
    """
    global _serving_generation
    with _lock:
        if epoch is not None and epoch != _serving_epoch:
            return
        assert _serving is not None
        for name in names:
            count = _serving.get(name, 0) - 1
            if count > 0:
                _serving[name] = count
            else:
                _serving.pop(name, None)
        _serving_generation += 1


def _reset_for_tests() -> None:
    """Forget the settings snapshot, serving state and description verdicts, as a new process would. Tests only."""
    global _settings, _serving, _serving_epoch
    with _lock:
        _settings = None
        _serving = None
        _serving_epoch += 1
    _interface._forget_verdicts()


def _refusal_or(result: _resolve.Snapshot | _resolve.Refusal) -> _resolve.Snapshot:
    if isinstance(result, _resolve.Refusal):
        raise StartupRefusal(result)
    return result


def refuse_and_exit(exc: StartupRefusal) -> NoReturn:
    """Print the one refusal line and exit with status 2."""
    sys.stderr.write(exc.line + "\n")
    sys.stderr.flush()
    raise SystemExit(2)


# --------------------------------------------------------------------------- #
# Interface descriptions: checks 15 and 16
# --------------------------------------------------------------------------- #


def description_verdicts(classes: Sequence[type]) -> tuple[_resolve.DescriptionVerdict, ...]:
    """The verdict of each wagon in ``classes`` that has a committed description.

    This is where the comparison of a wagon's code with its description file
    is made; a wagon with no description has no verdict. Both the serving
    checks and a caller's ``client(I)`` ask here, and the verdict is kept for
    the process. A wagon that agrees with its file is registered at the file's
    version.
    """
    return _interface.verdicts(classes)


def description_contract_error(verdict: _resolve.DescriptionVerdict) -> RpcContractError | None:
    """What a caller raises for ``verdict``: a contract error with the verdict's code.

    A process that only calls is not refused; its ``client(I)`` raises this
    (status 0, as for an error found before any request is sent). ``None``
    when the code agrees with the description.
    """
    if verdict.code is None:
        return None
    message = f"{verdict.interface}: {verdict.detail}" if verdict.detail else verdict.interface
    return RpcContractError(status=0, code=verdict.code, message=message)


def refuse_descriptions(verdicts: Sequence[_resolve.DescriptionVerdict]) -> None:
    """Checks 15 and 16: raise :class:`StartupRefusal` if any verdict fails.

    The refusal line names the interfaces only; the first failing verdict's
    contract error, which carries the detail, is the refusal's cause.
    """
    refusal = _resolve.description_refusal(verdicts)
    if refusal is None:
        return
    first = next(v for v in verdicts if v.code == refusal.code)
    raise StartupRefusal(refusal) from description_contract_error(first)


def check_caller_description(interface_cls: type) -> None:
    """A caller's check of a remote callee's description: raise its contract error."""
    for verdict in description_verdicts([interface_cls]):
        error = description_contract_error(verdict)
        if error is not None:
            raise error


# --------------------------------------------------------------------------- #
# Callers
# --------------------------------------------------------------------------- #


def resolve_client(
    interface_cls: type,
    *,
    url: str | None = None,
    token: str | None = None,
    timeout: float | None = None,
) -> tuple[_resolve.Callee, str | None]:
    """Caller checks for ``client(I)``: the callee for ``I`` and the token value to send.

    The decision depends on the settings (read once), the wagons known now and
    what the process serves now. Nothing is kept here: each client keeps its
    own current decision and asks again when the registrations or the serving
    set change.
    """
    name = interface_cls.__name__
    serving, _ = _active_serving()
    timeout_ms = None if timeout is None else float(timeout) * 1000.0
    snap = settings()
    explicit = _resolve.Explicit(
        clients={name: _resolve.ClientArgs(url=url, token=token, timeout_ms=timeout_ms)}
    )
    snapshot = _refusal_or(
        _resolve.resolve(
            settings=snap,
            runtime="process",
            phase="client",
            registrations=registrations(),
            explicit=explicit,
            serving=serving,
        )
    )
    # The resolver checked the credential this client would send (check 13).
    callee = snapshot.clients[name]
    if callee.token_from is None:
        token_value = None
    elif isinstance(callee.token_from, _resolve.ExplicitToken):
        token_value = token
    else:
        token_value = snap.get(callee.token_from) or None
    return callee, token_value


# --------------------------------------------------------------------------- #
# Serving: the boot checks
# --------------------------------------------------------------------------- #


@dataclass
class ServingPlan:
    snapshot: _resolve.Snapshot
    classes: dict[str, type]
    wire_server: WireServer | None


def prepare(
    *,
    runtime: str,
    serve_args: _resolve.ServeArgs | None,
    classes: Sequence[type] = (),
    ready: bool = False,
    with_settings: Mapping[str, str] | None = None,
) -> ServingPlan:
    """Resolve the serving phase and run the boot checks. Raises :class:`StartupRefusal`.

    This is the one serving path: the standalone listener, a mount and the
    function adapter all build their wire server here, from the snapshot. The
    served routes resolve their provider from the process registry at call
    time, as ``client(I)`` does; ``no-provider`` is still checked now. Each of
    ``classes`` needs a provider of its own: one registered for another class
    of the same name does not count. A name only a role gives is served by the
    class of that name that has a provider.

    ``with_settings`` resolves against the given settings instead of the
    process snapshot (an embedding host, or a test server); nothing else in the
    process sees them.
    """
    for cls in classes:
        if not getattr(cls, "__caravan_wagon__", False):
            raise TypeError(f"{cls.__name__} is not @wagon-decorated")
    snap = settings() if with_settings is None else SettingsSnapshot(with_settings)
    snapshot = _refusal_or(
        _resolve.resolve(
            settings=snap,
            runtime=runtime,
            phase="serve",
            registrations=registrations(classes),
            explicit=_resolve.Explicit(serve=serve_args),
        )
    )
    by_name = {cls.__name__: cls for cls in classes}
    for name in snapshot.served:
        if name not in by_name:
            cls = _registry.provided_class(name)
            assert cls is not None  # the resolver refused no-provider
            by_name[name] = cls

    # Type binding: every served wagon, and every wagon the snapshot splits.
    unsupported: list[str] = []
    first_error: Exception | None = None
    split = {n for n, c in snapshot.callees.items() if c.remote}
    split_classes = [c for c in _registry.wagon_classes() if c.__name__ in split]
    bound = [*by_name.values(), *split_classes]
    for cls in bound:
        try:
            _codec.bind_interface(cls)
        except (ContractBindingError, TypeError) as exc:
            unsupported.append(cls.__name__)
            first_error = first_error or exc
    if unsupported:
        raise StartupRefusal(
            _resolve.Refusal("type-unsupported", tuple(sorted(set(unsupported))))
        ) from first_error

    # Checks 15 and 16: each bound wagon's code against its committed
    # description, before a port opens, a mount is ready or a handler is used.
    refuse_descriptions(description_verdicts(bound))

    wire_server: WireServer | None = None
    if snapshot.served:
        auth = snapshot.auth
        assert auth is not None and snapshot.max_body_bytes is not None
        # The shared secret is the server's fallback (Wire 2 Step 2) only when
        # some served interface selects it: one that every served interface's
        # own token shadows is not read, so it is never checked either.
        shared_selected = auth.mode == AUTH_BEARER and _resolve.SHARED_SECRET in auth.served.values()
        wire_server = WireServer(
            auth_mode=auth.mode,
            shared_token=(snap.get(_resolve.SHARED_SECRET) or None) if shared_selected else None,
            max_body_bytes=snapshot.max_body_bytes.value,
            ready=ready,
        )
        for name in snapshot.served:
            source = auth.served.get(name)
            per_interface = (
                snap.get(source) or None
                if source is not None and source != _resolve.SHARED_SECRET
                else None
            )
            # No provider is bound here: a route looks up the provider registered
            # for its interface at each call, as a local client does, so both
            # call the same one. The serving checks above required one now.
            # A described wagon's route serves its identity (Step 5); an
            # undescribed one's, its bare name.
            wire_server.register(
                by_name[name],
                token=per_interface,
                version=_registry.version_of(by_name[name]),
            )
    return ServingPlan(snapshot=snapshot, classes=by_name, wire_server=wire_server)


# --------------------------------------------------------------------------- #
# Standalone listener
# --------------------------------------------------------------------------- #


class ServingHandle:
    """What ``before_ready`` receives: the bound address and the readiness controls."""

    def __init__(self, listener: _Standalone) -> None:
        self._listener = listener

    @property
    def address(self) -> tuple[str, int]:
        return self._listener.address

    @property
    def port(self) -> int:
        return self._listener.address[1]

    @property
    def stopping(self) -> bool:
        return self._listener.stop.is_set()

    def drain(self) -> None:
        """Begin the drain, as a stop signal would."""
        self._listener.request_stop()


class _HTTPServer(ThreadingHTTPServer):
    daemon_threads = True


class _HTTPServer6(_HTTPServer):
    address_family = socket.AF_INET6


class _Standalone:
    """The SDK-owned listener: port, signals and drain."""

    def __init__(self, plan: ServingPlan) -> None:
        from .serve import _make_handler

        assert plan.wire_server is not None and plan.snapshot.bind is not None
        self.plan = plan
        self.wire_server = plan.wire_server
        bind = plan.snapshot.bind
        host = bind.host
        server_cls: type[_HTTPServer] = _HTTPServer
        if host.startswith("["):
            host, server_cls = host[1:-1], _HTTPServer6
        handler = _make_handler(list(plan.classes.values()), wire_server=self.wire_server)
        self.server = server_cls((host, bind.port), handler)
        self.address: tuple[str, int] = (host, self.server.server_address[1])
        self.stop = threading.Event()
        self._interruptible = False
        self._signals = 0
        self._thread: threading.Thread | None = None

    def request_stop(self) -> None:
        self.wire_server.set_draining(True)
        self.stop.set()

    def _on_signal(self, signum: int, frame: Any) -> None:
        # Delivered stop signals are counted apart from the drain: a drain that
        # main returning began is not a signal, so the first signal never exits.
        self._signals += 1
        if self._signals > 1:
            # A second delivered signal: exit at once.
            os._exit(128 + signum)
        self.request_stop()
        if self._interruptible:
            raise _StopRequested()

    def run(
        self,
        main: Callable[[], Any] | None,
        before_ready: Callable[[ServingHandle], Any] | None,
    ) -> int:
        served = list(self.plan.snapshot.served)
        _acquire_serving(served)
        self._thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self._thread.start()
        previous: dict[int, Any] = {}
        if threading.current_thread() is threading.main_thread():
            for sig in (signal.SIGTERM, signal.SIGINT):
                previous[sig] = signal.signal(sig, self._on_signal)
        status = 0
        try:
            try:
                self._interruptible = True
                if before_ready is not None:
                    before_ready(ServingHandle(self))
                self._interruptible = False
                if not self.stop.is_set():
                    self.wire_server.set_ready(True)
                if main is None:
                    while not self.stop.wait(0.2):
                        pass
                else:
                    self._interruptible = True
                    try:
                        main()
                    except _StopRequested:
                        raise
                    except Exception:
                        traceback.print_exc(file=sys.stderr)
                        status = 1
                    finally:
                        self._interruptible = False
            except _StopRequested:
                self._interruptible = False
                status = 0
            self.request_stop()
            self.wire_server.inflight.wait_idle()
        finally:
            self._interruptible = False
            self.server.shutdown()
            self.server.server_close()
            _release_serving(served)
            for sig, handler in previous.items():
                signal.signal(sig, handler)
        return status


def _run_standalone(
    plan: ServingPlan,
    main: Callable[[], Any] | None,
    before_ready: Callable[[ServingHandle], Any] | None,
) -> int:
    return _Standalone(plan).run(main, before_ready)


# --------------------------------------------------------------------------- #
# Entry points
# --------------------------------------------------------------------------- #


def run(main: Callable[[], Any], *, before_ready: Callable[[ServingHandle], Any] | None = None) -> Any:
    """Run ``main``, serve, or both, as ``CARAVAN_RPC_ROLE`` says.

    * No role: run ``main`` and return or raise what it does.
    * ``serve:A[,B]`` (``peer-A`` is read as ``serve:A``): serve and never run
      ``main``; exit 0 after the drain that a stop signal begins.
    * ``main+serve:A[,B]``: serve beside ``main``; when ``main`` returns, drain
      and exit 0; when it raises, drain and exit 1.

    ``before_ready``, if given, is called with a :class:`ServingHandle` after
    the socket is bound and before the server reports ready.
    """
    try:
        plan = prepare(runtime="process", serve_args=None)
    except StartupRefusal as exc:
        refuse_and_exit(exc)
    if not plan.snapshot.served:
        return main()
    with_main = main if plan.snapshot.role.kind == "main+serve" else None
    raise SystemExit(_run_standalone(plan, with_main, before_ready))


def serve(
    *interfaces: type,
    port: int | None = None,
    before_ready: Callable[[ServingHandle], Any] | None = None,
) -> None:
    """Serve ``interfaces`` (or the role's, when none are given) in code, standalone.

    Binds ``port`` if given, else ``PORT``, else ``CARAVAN_RPC_BIND_ADDR``,
    else ``0.0.0.0:8080``; returns after the drain a stop signal begins. A
    refusal exits with status 2 before any socket opens. A generated caller
    among ``interfaces`` raises ``TypeError`` first: it can only call.
    """
    for cls in interfaces:
        _pinned.refuse_caller(cls, "serve")
    status = serve_standalone(interfaces, port=port, before_ready=before_ready)
    if status != 0:
        raise SystemExit(status)


def serve_standalone(
    interfaces: Sequence[type],
    *,
    port: int | None = None,
    host: str | None = None,
    max_body_bytes: int | None = None,
    before_ready: Callable[[ServingHandle], Any] | None = None,
) -> int:
    args = _resolve.ServeArgs(
        interfaces=tuple(cls.__name__ for cls in interfaces),
        port=port,
        host=host,
        max_body_bytes=max_body_bytes,
    )
    try:
        plan = prepare(runtime="process", serve_args=args, classes=interfaces)
    except StartupRefusal as exc:
        refuse_and_exit(exc)
    return _run_standalone(plan, None, before_ready)
