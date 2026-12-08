"""The start-up contract in process: read-once settings, run/serve, the serve command, refusals.

The resolver's choices are covered by ``test_resolve.py`` against the shared
vectors, and the process lifecycle (signals, drain, exit codes) by the
conformance runner's process cases. These tests cover what only an in-process
test can see.
"""

from __future__ import annotations

import json
import os
import threading
import urllib.error
import urllib.request

import pytest

from caravan_rpc import (
    RpcAuthError,
    StartupRefusal,
    _registry,
    _startup,
    client,
    provide,
    run,
    serve,
    wagon,
)
from caravan_rpc import serve as serve_module
from caravan_rpc.serve import main as serve_command


@wagon
class StartupGreeter:
    def greet(self, name: str) -> str: ...


@wagon
class StartupNeverProvided:
    def ping(self) -> str: ...


class Greeter:
    def __init__(self) -> None:
        self.calls = 0

    def greet(self, name: str) -> str:
        self.calls += 1
        return f"hello {name}"


@pytest.fixture(autouse=True)
def _clean(monkeypatch):
    _registry.clear()
    for key in list(os.environ):
        if key.startswith("CARAVAN_RPC_") or key in ("PORT",):
            monkeypatch.delenv(key, raising=False)
    yield
    _registry.clear()


class _Served:
    """Serve in a background thread and stop through the serving handle."""

    def __init__(self, target, *args, **kwargs) -> None:
        self.ready = threading.Event()
        self.handle = None
        self.result: list[object] = []

        def before_ready(handle) -> None:
            self.handle = handle
            self.ready.set()

        def body() -> None:
            try:
                self.result.append(target(*args, before_ready=before_ready, **kwargs))
            except BaseException as exc:  # noqa: BLE001 - reported to the test
                self.result.append(exc)
                self.ready.set()

        self.thread = threading.Thread(target=body, daemon=True)
        self.thread.start()
        assert self.ready.wait(10), "server did not bind"
        assert self.handle is not None, self.result

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.handle.port}"

    def stop(self) -> object:
        self.handle.drain()
        self.thread.join(10)
        assert not self.thread.is_alive()
        return self.result[0]


def _post(url: str, interface: str, method: str, args: dict, token: str | None) -> tuple[int, dict]:
    headers = {
        "content-type": "application/json",
        "x-caravan-rpc-version": "2",
        "x-caravan-rpc-interface": interface,
    }
    if token is not None:
        headers["authorization"] = f"Bearer {token}"
    req = urllib.request.Request(
        f"{url}/_caravan/rpc/{interface}/{method}",
        data=json.dumps({"args": args}).encode(),
        headers=headers,
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, json.loads(resp.read())
    except urllib.error.HTTPError as exc:
        return exc.code, json.loads(exc.read())


def _health(url: str) -> int:
    try:
        with urllib.request.urlopen(f"{url}/_caravan/health", timeout=10) as resp:
            return resp.status
    except urllib.error.HTTPError as exc:
        return exc.code


# --------------------------------------------------------------------------- #
# Settings are read once
# --------------------------------------------------------------------------- #


def test_settings_are_an_immutable_snapshot(monkeypatch):
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "first")
    snapshot = _startup.settings()
    assert isinstance(snapshot, _startup.SettingsSnapshot)
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "second")
    assert _startup.settings()["CARAVAN_RPC_SHARED_SECRET"] == "first"
    with pytest.raises(TypeError):
        snapshot["CARAVAN_RPC_SHARED_SECRET"] = "third"  # type: ignore[index]


def test_client_then_environment_change_then_provide_serves_original_settings(monkeypatch):
    # First use: client() resolves a remote callee and reads the settings.
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "first")
    monkeypatch.setenv("CARAVAN_RPC_PEER_STARTUP_GREETER", "http://127.0.0.1:9")
    remote = client(StartupGreeter)
    assert remote._route()[0].mode == "http"

    # A later environment change is not seen by anything in this process.
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "second")
    monkeypatch.delenv("CARAVAN_RPC_PEER_STARTUP_GREETER")
    impl = Greeter()
    provide(StartupGreeter, impl)

    served = _Served(serve_module.serve_standalone, [StartupGreeter], port=0, host="127.0.0.1")
    try:
        assert _health(served.url) == 200
        assert _post(served.url, "StartupGreeter", "greet", {"name": "a"}, "first") == (
            200,
            {"ok": True, "result": "hello a"},
        )
        status, body = _post(served.url, "StartupGreeter", "greet", {"name": "a"}, "second")
        assert status == 401 and body["error"]["code"] == "unauthenticated"

        # Serving makes the interface local to this process: no self-dispatch over HTTP.
        before = impl.calls
        assert client(StartupGreeter).greet("b") == "hello b"
        assert impl.calls == before + 1
    finally:
        assert served.stop() == 0


def test_a_client_keeps_its_decision_until_the_route_changes(monkeypatch):
    monkeypatch.setenv("CARAVAN_RPC_PEER_STARTUP_GREETER", "http://127.0.0.1:9")
    proxy = client(StartupGreeter)
    first, _ = proxy._route()
    assert first.mode == "http"
    assert proxy._route()[0] is first
    explicit = client(StartupGreeter, url="http://127.0.0.1:10")
    assert explicit._route()[0].url == "http://127.0.0.1:10"
    # A change in what the process serves is a new decision for the same client.
    _startup._acquire_serving(["StartupGreeter"])
    assert proxy._route()[0].mode == "local"
    _startup._release_serving(["StartupGreeter"])
    assert proxy._route()[0].mode == "http"
    assert explicit._route()[0].url == "http://127.0.0.1:10"


def test_many_short_lived_clients_leave_nothing_behind(monkeypatch):
    import gc
    import weakref

    monkeypatch.setenv("CARAVAN_RPC_PEER_STARTUP_GREETER", "http://127.0.0.1:9")

    def held_state() -> int:
        total = 0
        for module in (_startup, _registry):
            for value in vars(module).values():
                if isinstance(value, dict | set | list):
                    total += len(value)
        return total

    client(StartupGreeter, timeout=0.5)._route()
    before = held_state()
    refs = []
    for i in range(500):
        proxy = client(StartupGreeter, timeout=1.0 + i / 1000)
        proxy._route()
        refs.append(weakref.ref(proxy))
        if i % 100 == 0:
            _startup._acquire_serving(["StartupGreeter"])
            _startup._release_serving(["StartupGreeter"])
    del proxy
    gc.collect()
    assert all(r() is None for r in refs)
    assert held_state() == before


# --------------------------------------------------------------------------- #
# run(main)
# --------------------------------------------------------------------------- #


def test_run_without_role_returns_or_raises_what_main_does():
    assert run(lambda: 42) == 42

    def boom() -> None:
        raise ValueError("from main")

    with pytest.raises(ValueError, match="from main"):
        run(boom)


def test_run_without_role_reads_no_serving_settings(monkeypatch):
    monkeypatch.setenv("PORT", "not-a-port")
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "open")
    monkeypatch.setenv("CARAVAN_RPC_MAX_BODY_BYTES", "-1")
    assert run(lambda: "in process") == "in process"


def test_run_refusal_prints_one_line_and_exits_2(monkeypatch, capsys):
    monkeypatch.setenv("CARAVAN_RPC_ROLE", "serve:StartupNeverProvided")
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    monkeypatch.setenv("PORT", "18080")
    entered = []
    with pytest.raises(SystemExit) as exited:
        run(lambda: entered.append(True))
    assert exited.value.code == 2
    assert entered == []
    assert capsys.readouterr().err == "caravan-rpc: refused: no-provider: StartupNeverProvided\n"


def test_peer_role_is_an_alias_for_serve(monkeypatch, capsys):
    monkeypatch.setenv("CARAVAN_RPC_ROLE", "peer-StartupNeverProvided")
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    with pytest.raises(SystemExit) as exited:
        run(lambda: None)
    assert exited.value.code == 2
    assert capsys.readouterr().err.strip() == "caravan-rpc: refused: no-provider: StartupNeverProvided"


# --------------------------------------------------------------------------- #
# serve(...) in code
# --------------------------------------------------------------------------- #


def test_serve_in_code_fails_closed_without_a_token(capsys):
    provide(StartupGreeter, Greeter())
    with pytest.raises(SystemExit) as exited:
        serve(StartupGreeter, port=0)
    assert exited.value.code == 2
    assert capsys.readouterr().err == "caravan-rpc: refused: token-missing: StartupGreeter\n"


def test_serve_is_the_callable_serve_module():
    assert serve is serve_module
    assert callable(serve)


def test_mount_refusal_raises_instead_of_exiting():
    from caravan_rpc.asgi import mount

    async def app(scope, receive, send) -> None:  # pragma: no cover - never called
        raise AssertionError

    provide(StartupGreeter, Greeter())
    with pytest.raises(StartupRefusal) as refused:
        mount(app, StartupGreeter)
    assert refused.value.line == "caravan-rpc: refused: token-missing: StartupGreeter"


# --------------------------------------------------------------------------- #
# The serve command, as the compiler emits it, and a direct client(I, url=...)
# --------------------------------------------------------------------------- #


def test_emitted_serve_command_shape_and_direct_client_url(monkeypatch):
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    monkeypatch.setenv("PORT", "65000")  # an explicit --port wins over PORT
    served = _Served(
        serve_command,
        ["--interface", "StartupGreeter", "--impl", f"{__name__}:Greeter", "--port", "0"],
    )
    try:
        assert served.handle.port not in (0, 65000)
        assert served.handle.address[0] == "0.0.0.0"
        assert _health(served.url) == 200

        # A direct client with an explicit url goes over HTTP even in the serving process.
        direct = client(StartupGreeter, url=served.url, token="s")
        assert direct.greet("c") == "hello c"
        with pytest.raises(RpcAuthError):
            client(StartupGreeter, url=served.url, token="wrong").greet("d")
    finally:
        assert served.stop() == 0


def test_serve_command_host_alone_keeps_the_port_order(monkeypatch):
    # An explicit --host without --port keeps the host; the port follows the
    # normal order: PORT, else CARAVAN_RPC_BIND_ADDR, else 8080.
    import socket

    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    args = ["--interface", "StartupGreeter", "--impl", f"{__name__}:Greeter", "--host", "127.0.0.1"]

    served = _Served(serve_command, list(args))
    try:
        assert served.handle.address == ("127.0.0.1", 8080)
        assert _health("http://127.0.0.1:8080") == 200
    finally:
        assert served.stop() == 0

    _startup._reset_for_tests()
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        port = probe.getsockname()[1]
    monkeypatch.setenv("PORT", str(port))
    served = _Served(serve_command, list(args))
    try:
        assert served.handle.address == ("127.0.0.1", port)
        assert _health(served.url) == 200
    finally:
        assert served.stop() == 0


def test_serve_command_refusal_exits_2(capsys):
    with pytest.raises(SystemExit) as exited:
        serve_command(["--interface", "StartupGreeter", "--impl", f"{__name__}:Greeter", "--port", "0"])
    assert exited.value.code == 2
    assert capsys.readouterr().err.endswith("caravan-rpc: refused: token-missing: StartupGreeter\n")


def test_drain_stops_the_listener_with_status_0(monkeypatch):
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    provide(StartupGreeter, Greeter())
    served = _Served(serve_module.serve_standalone, [StartupGreeter], port=0, host="127.0.0.1")
    url = served.url
    served.handle.drain()
    assert served.handle.stopping
    served.thread.join(10)
    assert served.result == [0]
    with pytest.raises(urllib.error.URLError):
        urllib.request.urlopen(f"{url}/_caravan/health", timeout=2)


# --------------------------------------------------------------------------- #
# Two wagons with one name
# --------------------------------------------------------------------------- #


def test_two_wagon_classes_with_one_name_are_a_collision():
    def declare():
        @wagon
        class Duplicated:
            def ping(self) -> str: ...

        return Duplicated

    first, second = declare(), declare()
    assert first is not second
    with pytest.raises(StartupRefusal) as refused:
        client(first)
    assert (refused.value.code, refused.value.names) == ("setting-collision", ("Duplicated",))


# --------------------------------------------------------------------------- #
# Repeated Authorization on the standalone listener
# --------------------------------------------------------------------------- #


def test_repeated_authorization_header_is_unauthenticated(monkeypatch):
    import http.client

    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    provide(StartupGreeter, Greeter())
    served = _Served(serve_module.serve_standalone, [StartupGreeter], port=0, host="127.0.0.1")
    try:
        conn = http.client.HTTPConnection("127.0.0.1", served.handle.port, timeout=10)
        body = json.dumps({"args": {"name": "x"}})
        conn.putrequest("POST", "/_caravan/rpc/StartupGreeter/greet")
        for name, value in (
            ("Content-Type", "application/json"),
            ("X-Caravan-Rpc-Version", "2"),
            ("X-Caravan-Rpc-Interface", "StartupGreeter"),
            ("Authorization", "Bearer s"),
            ("Authorization", "Bearer s"),
            ("Content-Length", str(len(body))),
        ):
            conn.putheader(name, value)
        conn.endheaders(body.encode())
        resp = conn.getresponse()
        assert resp.status == 401
        assert json.loads(resp.read())["error"]["code"] == "unauthenticated"
        conn.close()
    finally:
        assert served.stop() == 0


# --------------------------------------------------------------------------- #
# Signals: main+serve interrupts main; a serve outside the main thread has none
# --------------------------------------------------------------------------- #

_SUPPRESSING_MAIN = """
import sys, time
from caravan_rpc import provide, run, wagon

@wagon
class Suppressor:
    def ping(self) -> str: ...

class Impl:
    def ping(self) -> str:
        return "pong"

provide(Suppressor, Impl())

def ready(handle):
    print("listening", handle.port, flush=True)

def main():
    print("main-entered", flush=True)
    while True:
        try:
            time.sleep(0.02)
        except BaseException as exc:
            # The stop signal arrives in main as an exception; this main keeps going.
            print("suppressed", type(exc).__name__, flush=True)

run(main, before_ready=ready)
"""


def test_main_serve_signal_interrupts_main_and_a_second_signal_exits(tmp_path):
    import signal
    import socket
    import subprocess
    import sys

    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        port = probe.getsockname()[1]
    script = tmp_path / "suppressing_main.py"
    script.write_text(_SUPPRESSING_MAIN, encoding="utf-8")
    env = {
        "PATH": os.environ.get("PATH", ""),
        "CARAVAN_RPC_ROLE": "main+serve:Suppressor",
        "CARAVAN_RPC_BIND_ADDR": f"127.0.0.1:{port}",
        "CARAVAN_RPC_SHARED_SECRET": "s",
    }
    proc = subprocess.Popen(
        [sys.executable, "-I", str(script)],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    try:
        assert proc.stdout.readline().split() == ["listening", str(port)]
        assert proc.stdout.readline().strip() == "main-entered"
        url = f"http://127.0.0.1:{port}"
        assert _health(url) == 200

        proc.send_signal(signal.SIGTERM)
        assert proc.stdout.readline().split()[0] == "suppressed"
        # Draining has begun; main swallowed its interruption and keeps running.
        assert _health(url) == 503
        with pytest.raises(subprocess.TimeoutExpired):
            proc.wait(timeout=0.5)

        # The second signal exits at once, with 128 + the signal number.
        proc.send_signal(signal.SIGTERM)
        assert proc.wait(timeout=10) == 128 + signal.SIGTERM
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait()
        proc.stdout.close()
        proc.stderr.close()


def test_serve_outside_the_main_thread_installs_no_signal_handler(monkeypatch):
    import signal

    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    provide(StartupGreeter, Greeter())
    before = signal.getsignal(signal.SIGTERM), signal.getsignal(signal.SIGINT)
    served = _Served(serve_module.serve_standalone, [StartupGreeter], port=0, host="127.0.0.1")
    try:
        assert _health(served.url) == 200
        # Only the host can stop it, through the handle.
        assert (signal.getsignal(signal.SIGTERM), signal.getsignal(signal.SIGINT)) == before
        assert not served.handle.stopping
    finally:
        assert served.stop() == 0
    assert served.handle.stopping


# --------------------------------------------------------------------------- #
# What the process serves now decides self-dispatch
# --------------------------------------------------------------------------- #


@wagon
class ServedAlpha:
    def where(self) -> int: ...


@wagon
class ServedBeta:
    def where(self) -> int: ...


class Where:
    def where(self) -> int:
        return threading.get_ident()


class _Peer:
    """A peer at a known address for ``interfaces``, built by the serving path from
    settings of its own and not marked as served in this process."""

    def __init__(self, *interfaces: type) -> None:
        from http.server import ThreadingHTTPServer

        from caravan_rpc._resolve import ServeArgs
        from caravan_rpc.serve import _make_handler

        plan = _startup.prepare(
            runtime="process",
            serve_args=ServeArgs(interfaces=tuple(c.__name__ for c in interfaces), port=0, host="127.0.0.1"),
            classes=list(interfaces),
            ready=True,
            with_settings={"CARAVAN_RPC_SHARED_SECRET": "s"},
        )
        self.server = ThreadingHTTPServer(
            ("127.0.0.1", 0), _make_handler(list(interfaces), wire_server=plan.wire_server)
        )
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(5)


def _is_local(proxy) -> bool:
    return proxy.where() == threading.get_ident()


def test_mounting_makes_the_mounted_set_authoritative_over_the_role(monkeypatch):
    from caravan_rpc.asgi import mount

    provide(ServedAlpha, Where())
    provide(ServedBeta, Where())
    peer = _Peer(ServedAlpha, ServedBeta)
    try:
        monkeypatch.setenv("CARAVAN_RPC_ROLE", "serve:ServedBeta")
        monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_ALPHA", peer.url)
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_BETA", peer.url)
        alpha_before, beta_before = client(ServedAlpha), client(ServedBeta)
        # Before serving begins, the role says what is local.
        assert not _is_local(alpha_before)
        assert _is_local(beta_before)

        async def app(scope, receive, send) -> None:  # pragma: no cover - never called
            raise AssertionError

        # The mount owns ServedAlpha only while it is alive: hold it throughout.
        mounted = mount(app, ServedAlpha)
        # Clients made before and after mounting follow what is mounted now.
        for alpha, beta in ((alpha_before, beta_before), (client(ServedAlpha), client(ServedBeta))):
            assert _is_local(alpha)
            assert not _is_local(beta)
        assert mounted.handle.ready
    finally:
        peer.close()


def test_function_adapter_serving_set_is_authoritative(monkeypatch):
    # Imported here, inside the test: importing the adapter reads no setting.
    from caravan_rpc import lambda_handler

    provide(ServedAlpha, Where())
    provide(ServedBeta, Where())
    peer = _Peer(ServedAlpha, ServedBeta)
    try:
        monkeypatch.setenv("CARAVAN_RPC_ROLE", "peer-ServedBeta")
        monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_ALPHA", peer.url)
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_BETA", peer.url)
        beta_before = client(ServedBeta)
        # The handler owns ServedAlpha only while it is alive: hold it throughout.
        handler = lambda_handler.make_lambda_handler(ServedAlpha)
        for alpha, beta in ((client(ServedAlpha), beta_before), (client(ServedAlpha), client(ServedBeta))):
            assert _is_local(alpha)
            assert not _is_local(beta)
        assert callable(handler)
    finally:
        peer.close()


def _where_event() -> dict:
    return {
        "version": "2.0",
        "rawPath": "/_caravan/rpc/ServedAlpha/where",
        "headers": {
            "content-type": "application/json",
            "x-caravan-rpc-version": "2",
            "x-caravan-rpc-interface": "ServedAlpha",
        },
        "requestContext": {"http": {"method": "POST", "path": "/_caravan/rpc/ServedAlpha/where"}},
        "body": '{"args":{}}',
        "isBase64Encoded": False,
    }


def test_function_adapter_handlers_own_their_interface_while_alive(monkeypatch):
    import gc

    from caravan_rpc import lambda_handler

    provide(ServedAlpha, Where())
    peer = _Peer(ServedAlpha)
    try:
        monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_ALPHA", peer.url)
        call = client(ServedAlpha).where
        here = threading.get_ident()
        assert call() != here  # before any handler: the peer

        first = lambda_handler.make_lambda_handler(ServedAlpha)
        second = lambda_handler.make_lambda_handler(ServedAlpha)
        assert call() == here and _is_local(client(ServedAlpha))
        del first
        gc.collect()
        # The second handler still owns it.
        assert call() == here and _is_local(client(ServedAlpha))
        assert callable(second)
        del second
        gc.collect()
        # The last owner is gone: the saved method and a fresh client reach the peer.
        assert not _startup.is_serving("ServedAlpha")
        assert call() != here
        assert not _is_local(client(ServedAlpha))
    finally:
        peer.close()


def _iam_event(interface: str, method: str) -> dict:
    """A Function URL event with the platform's caller identity (auth type ``AWS_IAM``)."""
    event = _where_event()
    path = f"/_caravan/rpc/{interface}/{method}"
    event["rawPath"] = path
    event["requestContext"] = {
        "http": {"method": "POST", "path": path},
        "authorizer": {"iam": {"accountId": "111122223333", "callerId": "AIDACKCEVSQ6C2EXAMPLE"}},
    }
    event["headers"] = {**event["headers"], "x-caravan-rpc-interface": interface}
    return event


def test_a_function_handler_serves_and_owns_its_interface_only(monkeypatch):
    import gc

    from caravan_rpc import lambda_handler

    # Every handler is built by the serving path: none can be built over a
    # server from code, which could route more interfaces than it owns.
    with pytest.raises(TypeError):
        lambda_handler.make_lambda_handler(ServedAlpha, wire_server=object())

    provide(ServedAlpha, Where())
    provide(ServedBeta, Where())
    peer = _Peer(ServedAlpha, ServedBeta)
    try:
        monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_ALPHA", peer.url)
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_BETA", peer.url)
        alpha, beta = client(ServedAlpha).where, client(ServedBeta).where
        here = threading.get_ident()
        assert alpha() != here and beta() != here

        handler = lambda_handler.make_lambda_handler(ServedAlpha)
        # Routes: Alpha only. Beta gets the wire's unknown-interface answer.
        assert handler(_iam_event("ServedAlpha", "where"), None)["statusCode"] == 200
        beta_resp = handler(_iam_event("ServedBeta", "where"), None)
        assert beta_resp["statusCode"] == 404
        assert json.loads(beta_resp["body"])["error"]["code"] == "unknown-interface"
        # Ownership: Alpha only. Beta's clients keep using the configured peer.
        assert _startup._serving == {"ServedAlpha": 1}
        assert alpha() == here and _is_local(client(ServedAlpha))
        assert beta() != here and not _is_local(client(ServedBeta))

        # Discarding the last Alpha handler restores peer routing for both a
        # saved client method and a new client.
        del handler
        gc.collect()
        assert not _startup.is_serving("ServedAlpha")
        assert alpha() != here and not _is_local(client(ServedAlpha))
        assert beta() != here
    finally:
        peer.close()


# --------------------------------------------------------------------------- #
# Routes and local clients call the provider registered at call time
# --------------------------------------------------------------------------- #


@wagon
class Swappable:
    def which(self) -> str: ...


class _Named:
    def __init__(self, name: str) -> None:
        self.name = name

    def which(self) -> str:
        return self.name


def test_a_replaced_provider_serves_handlers_listeners_and_saved_methods(monkeypatch):
    from caravan_rpc import lambda_handler

    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
    event = _iam_event("Swappable", "which")

    def through_handler(handler) -> str:
        resp = handler(event, None)
        assert resp["statusCode"] == 200, resp
        return json.loads(resp["body"])["result"]

    provide(Swappable, _Named("A"))
    handler = lambda_handler.make_lambda_handler(Swappable)
    saved = client(Swappable).which
    assert through_handler(handler) == saved() == "A"

    # The same handler and the same saved method both reach the replacement.
    provide(Swappable, _Named("B"))
    assert through_handler(handler) == "B"
    assert saved() == "B"

    # And so does a standalone listener that is already running (the shared path).
    served = _Served(serve_module.serve_standalone, [Swappable], port=0, host="127.0.0.1")
    try:
        assert _post(served.url, "Swappable", "which", {}, "s") == (200, {"ok": True, "result": "B"})
        provide(Swappable, _Named("C"))
        assert _post(served.url, "Swappable", "which", {}, "s") == (200, {"ok": True, "result": "C"})
        assert through_handler(handler) == saved() == "C"
    finally:
        assert served.stop() == 0

    # The serving checks still require a provider when serving begins.
    with pytest.raises(StartupRefusal) as refused:
        lambda_handler.make_lambda_handler(StartupNeverProvided)
    assert (refused.value.code, refused.value.names) == ("no-provider", ("StartupNeverProvided",))
    with pytest.raises(SystemExit) as exited:
        serve_module.serve_standalone([StartupNeverProvided], port=0, host="127.0.0.1")
    assert exited.value.code == 2


def test_function_adapter_reload_releases_the_replaced_handler(monkeypatch):
    import gc
    import weakref

    from caravan_rpc import lambda_handler

    # Restored at teardown, which discards the handlers this test builds.
    monkeypatch.setattr(lambda_handler, "_HANDLER", None)
    monkeypatch.setenv("CARAVAN_RPC_LAMBDA_INTERFACE", "ServedAlpha")
    monkeypatch.setenv("CARAVAN_RPC_LAMBDA_IMPL", f"{__name__}:Where")
    lambda_handler.reload_from_env()
    replaced = weakref.ref(lambda_handler._HANDLER)
    assert _startup._serving == {"ServedAlpha": 1}

    lambda_handler.reload_from_env()
    gc.collect()
    assert replaced() is None
    # The new handler owns ServedAlpha; the replaced one gave its ownership up.
    assert _startup._serving == {"ServedAlpha": 1}
    assert lambda_handler.lambda_handler(_where_event(), None)["statusCode"] == 401  # provider, no IAM

    # Discarding the module's handler releases the last owner. (Not with
    # monkeypatch, whose undo list would keep the handler alive.)
    lambda_handler._HANDLER = None
    gc.collect()
    assert not _startup.is_serving("ServedAlpha")


# A process that imports the adapter first and configures its peer afterwards.
_IMPORT_THEN_CONFIGURE = """
import os, sys
from caravan_rpc.lambda_handler import make_lambda_handler  # noqa: F401  (imported first)
from caravan_rpc import client, provide, wagon

@wagon
class ServedAlpha:
    def where(self) -> int: ...

class LocalWhere:
    def where(self) -> int:
        return -1

provide(ServedAlpha, LocalWhere())
os.environ["CARAVAN_RPC_SHARED_SECRET"] = "s"
os.environ["CARAVAN_RPC_PEER_SERVED_ALPHA"] = sys.argv[1]
print(client(ServedAlpha).where(), flush=True)
"""


class _Answer:
    def where(self) -> int:
        return 7


def test_importing_the_function_adapter_reads_no_setting(tmp_path):
    import subprocess
    import sys

    provide(ServedAlpha, _Answer())
    peer = _Peer(ServedAlpha)
    try:
        script = tmp_path / "import_then_configure.py"
        script.write_text(_IMPORT_THEN_CONFIGURE, encoding="utf-8")
        done = subprocess.run(
            [sys.executable, "-I", str(script), peer.url],
            env={"PATH": os.environ.get("PATH", "")},
            capture_output=True,
            text=True,
            timeout=60,
        )
        assert done.returncode == 0, done.stderr
        # 7 is the peer's answer; -1 would be the process's own local provider.
        assert done.stdout.strip() == "7"
    finally:
        peer.close()


# A fresh process: the first handler fixes the settings; a later change is not seen.
_FIRST_HANDLER_READS = """
import os, sys
from caravan_rpc import _startup, client, provide, wagon
from caravan_rpc.lambda_handler import make_lambda_handler

assert _startup._settings is None, "importing the factory read the settings"

@wagon
class ServedAlpha:
    def where(self) -> int: ...

@wagon
class ServedBeta:
    def where(self) -> int: ...

class LocalWhere:
    def where(self) -> int:
        return -1

provide(ServedAlpha, LocalWhere())
provide(ServedBeta, LocalWhere())

# No handler can skip the snapshot: the factory takes no server built in code.
try:
    make_lambda_handler(ServedAlpha, wire_server=object())
except TypeError:
    pass
else:
    sys.exit("a handler was built over a server from code")
assert _startup._settings is None, "settings read before the first handler"

handler = make_lambda_handler(ServedAlpha)
assert _startup._settings is not None, "building the first handler did not read the settings"
original = os.environ["CARAVAN_RPC_PEER_SERVED_BETA"]
assert _startup._settings["CARAVAN_RPC_PEER_SERVED_BETA"] == original

# An unrelated peer address changes after the first handler: the original stays.
os.environ["CARAVAN_RPC_PEER_SERVED_BETA"] = "http://127.0.0.1:9"
print(client(ServedBeta).where(), flush=True)
"""


def test_the_first_handler_fixes_the_settings_in_a_fresh_process(tmp_path):
    import subprocess
    import sys

    provide(ServedBeta, _Answer())
    peer = _Peer(ServedBeta)
    try:
        script = tmp_path / "first_handler_reads.py"
        script.write_text(_FIRST_HANDLER_READS, encoding="utf-8")
        done = subprocess.run(
            [sys.executable, "-I", str(script)],
            env={
                "PATH": os.environ.get("PATH", ""),
                "CARAVAN_RPC_SHARED_SECRET": "s",
                "CARAVAN_RPC_PEER_SERVED_BETA": peer.url,
            },
            capture_output=True,
            text=True,
            timeout=60,
        )
        assert done.returncode == 0, done.stderr
        # 7 is the original peer's answer; the changed address would refuse the call.
        assert done.stdout.strip() == "7"
    finally:
        peer.close()


_COLD_START_IMPL = """
from caravan_rpc import wagon

@wagon
class ColdStart:
    def ping(self) -> str: ...

class Impl:
    def ping(self) -> str:
        return "pong"
"""


@pytest.mark.parametrize(
    ("settings", "first_line"),
    [
        # A refusal of the serving checks fails the import, after the one line.
        ({"CARAVAN_RPC_AUTH": "bearer"}, "caravan-rpc: refused: token-missing: ColdStart"),
        # A bad bootstrap setting fails the import too.
        (
            {"CARAVAN_RPC_LAMBDA_IMPL": "cold_start_impl"},
            "CARAVAN_RPC_LAMBDA_IMPL must be 'module.path:ClassName'; got 'cold_start_impl'",
        ),
    ],
)
def test_a_configured_function_still_validates_at_import(tmp_path, settings, first_line):
    import subprocess
    import sys

    (tmp_path / "cold_start_impl.py").write_text(_COLD_START_IMPL, encoding="utf-8")
    env = {
        "PATH": os.environ.get("PATH", ""),
        "PYTHONPATH": str(tmp_path),
        "CARAVAN_RPC_LAMBDA_INTERFACE": "ColdStart",
        "CARAVAN_RPC_LAMBDA_IMPL": "cold_start_impl:Impl",
        **settings,
    }
    done = subprocess.run(
        [sys.executable, "-c", "import caravan_rpc.lambda_handler"],
        env=env,
        cwd=tmp_path,
        capture_output=True,
        text=True,
        timeout=60,
    )
    assert done.returncode == 1
    assert done.stderr.splitlines()[0] == first_line


def test_closing_the_last_listener_releases_its_interfaces(monkeypatch):
    provide(ServedAlpha, Where())
    peer = _Peer(ServedAlpha)
    try:
        monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
        monkeypatch.setenv("CARAVAN_RPC_PEER_SERVED_ALPHA", peer.url)
        existing = client(ServedAlpha)
        assert not _is_local(existing)

        first = _Served(serve_module.serve_standalone, [ServedAlpha], port=0, host="127.0.0.1")
        second = _Served(serve_module.serve_standalone, [ServedAlpha], port=0, host="127.0.0.1")
        assert _is_local(existing) and _is_local(client(ServedAlpha))
        assert first.stop() == 0
        # Another listener still serves it.
        assert _is_local(existing) and _is_local(client(ServedAlpha))
        assert second.stop() == 0
        assert not _startup.is_serving("ServedAlpha")
        assert not _is_local(existing)
        assert not _is_local(client(ServedAlpha))
    finally:
        peer.close()


# --------------------------------------------------------------------------- #
# A saved method picks its target at each call
# --------------------------------------------------------------------------- #


@wagon
class SavedRoute:
    def where(self) -> int: ...

    async def where_async(self) -> int: ...


class SavedRouteImpl:
    def where(self) -> int:
        return threading.get_ident()

    async def where_async(self) -> int:
        return threading.get_ident()


def test_a_saved_method_follows_serving_changes(monkeypatch):
    import asyncio

    provide(SavedRoute, SavedRouteImpl())
    peer = _Peer(SavedRoute)
    try:
        monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "s")
        monkeypatch.setenv("CARAVAN_RPC_PEER_SAVED_ROUTE", peer.url)
        proxy = client(SavedRoute)
        call, call_async = proxy.where, proxy.where_async
        here = threading.get_ident()

        def local_async() -> bool:
            return asyncio.run(call_async()) == threading.get_ident()

        # Before serving: both saved methods reach the peer.
        assert call() != here
        assert not local_async()

        served = _Served(serve_module.serve_standalone, [SavedRoute], port=0, host="127.0.0.1")
        try:
            # While this process serves it: the same saved methods run in process.
            assert call() == here
            assert local_async()
        finally:
            assert served.stop() == 0

        # After the last owner closes: back to the peer.
        assert call() != here
        assert not local_async()
    finally:
        peer.close()


# --------------------------------------------------------------------------- #
# A repeated Authorization field on the standalone listener
# --------------------------------------------------------------------------- #


def test_repeated_authorization_fails_even_if_each_field_is_the_token(monkeypatch):
    import http.client

    # A token two joined fields could spell (it has a space) is refused at
    # start-up (spec §7.4); a repeated field still gets the identical 401.
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "b")
    provide(StartupGreeter, Greeter())
    served = _Served(serve_module.serve_standalone, [StartupGreeter], port=0, host="127.0.0.1")

    def post(*authorizations: str) -> tuple[int, bytes]:
        conn = http.client.HTTPConnection("127.0.0.1", served.handle.port, timeout=10)
        body = json.dumps({"args": {"name": "x"}}).encode()
        conn.putrequest("POST", "/_caravan/rpc/StartupGreeter/greet")
        for name, value in (
            ("Content-Type", "application/json"),
            ("X-Caravan-Rpc-Version", "2"),
            ("X-Caravan-Rpc-Interface", "StartupGreeter"),
            *(("Authorization", a) for a in authorizations),
            ("Content-Length", str(len(body))),
        ):
            conn.putheader(name, value)
        conn.endheaders(body)
        resp = conn.getresponse()
        result = resp.status, resp.read()
        conn.close()
        return result

    try:
        assert post("Bearer b")[0] == 200
        repeated = post("Bearer b", "Bearer b")
        missing = post()
        assert repeated[0] == missing[0] == 401
        assert repeated[1] == missing[1]
    finally:
        assert served.stop() == 0


def test_a_target_is_cached_only_in_the_decision_it_was_built_from(monkeypatch):
    # Interleaving: a call takes the current decision (route: peer), then, before
    # it has built and cached its target, another caller sees a serving change
    # and refreshes the decision (route: local). The first call's target must be
    # cached in the decision it was built from, never in the refreshed one.
    from caravan_rpc import _proxy

    monkeypatch.setenv("CARAVAN_RPC_PEER_SAVED_ROUTE", "http://127.0.0.1:9")
    impl = SavedRouteImpl()
    provide(SavedRoute, impl)
    proxy = client(SavedRoute)
    assert proxy._route()[0].mode == "http"

    real_decide = _proxy._ClientProxy._decide
    interleaved: list[tuple] = []

    def decide_then_another_caller_refreshes(self):
        decision = real_decide(self)
        if not interleaved:
            interleaved.append(decision)
            _startup._acquire_serving(["SavedRoute"])
            assert real_decide(self)[1].mode == "local"  # the other caller's refresh
        return decision

    monkeypatch.setattr(_proxy._ClientProxy, "_decide", decide_then_another_caller_refreshes)
    stale = proxy._target("where")
    old_decision = interleaved[0]
    assert old_decision[1].mode == "http"
    assert getattr(stale, "__self__", None) is not impl  # built from the old decision
    assert old_decision[3]["where"] is stale  # and cached there

    # The current decision routes locally, and its cache holds no stale target.
    current = proxy._decision
    assert current is not old_decision and current[1].mode == "local"
    assert "where" not in current[3]
    assert proxy._target("where") == impl.where
    assert proxy.where() == threading.get_ident()
