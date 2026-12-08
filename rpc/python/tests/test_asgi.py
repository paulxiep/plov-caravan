"""Mounted mode under a real ASGI server: ``mount(app, I)`` served by uvicorn.

The host application is framework-free ASGI 3 with its own route and its own
lifespan. It runs with no role: the application owns the port, the SDK only
adds the wire routes.
"""

from __future__ import annotations

import asyncio
import concurrent.futures
import gc
import json
import os
import queue
import threading
import time
import urllib.error
import urllib.request

import pytest

uvicorn = pytest.importorskip("uvicorn")

from caravan_rpc import StartupRefusal, _registry, _startup, client, provide, wagon  # noqa: E402
from caravan_rpc.asgi import mount  # noqa: E402

SECRET = "mounted-secret"


@wagon
class MountedProbe:
    async def where(self) -> dict[str, int]: ...

    def where_sync(self) -> dict[str, int]: ...

    async def hold(self) -> str: ...

    def hold_sync(self) -> str: ...


class Probe:
    def __init__(self) -> None:
        self.entered = threading.Event()
        self.release = threading.Event()

    async def where(self) -> dict[str, int]:
        return {"loop": id(asyncio.get_running_loop()), "thread": threading.get_ident()}

    def where_sync(self) -> dict[str, int]:
        return {"loop": 0, "thread": threading.get_ident()}

    async def hold(self) -> str:
        self.entered.set()
        while not self.release.is_set():
            await asyncio.sleep(0.01)
        return "held"

    def hold_sync(self) -> str:
        self.entered.set()
        self.release.wait(10)
        return "held"


class HostApp:
    """A plain ASGI 3 application with one route of its own and a lifespan."""

    def __init__(self) -> None:
        self.lifespan: list[str] = []

    async def __call__(self, scope, receive, send) -> None:
        if scope["type"] == "lifespan":
            while True:
                message = await receive()
                if message["type"] == "lifespan.startup":
                    self.lifespan.append("startup")
                    await send({"type": "lifespan.startup.complete"})
                elif message["type"] == "lifespan.shutdown":
                    self.lifespan.append("shutdown")
                    await send({"type": "lifespan.shutdown.complete"})
                    return
        assert scope["type"] == "http"
        if scope["path"] == "/host/where":
            body = json.dumps(
                {"loop": id(asyncio.get_running_loop()), "thread": threading.get_ident()}
            ).encode()
            status = 200
        else:
            body, status = b'{"host":"not found"}', 404
        await send(
            {
                "type": "http.response.start",
                "status": status,
                "headers": [(b"content-type", b"application/json")],
            }
        )
        await send({"type": "http.response.body", "body": body})


class _Uvicorn:
    def __init__(self, app) -> None:
        config = uvicorn.Config(app, host="127.0.0.1", port=0, lifespan="on", log_level="warning")
        self.server = uvicorn.Server(config)
        self.thread = threading.Thread(target=self.server.run, daemon=True)
        self.thread.start()
        deadline = time.monotonic() + 10
        while not self.server.started:
            assert time.monotonic() < deadline, "uvicorn did not start"
            assert self.thread.is_alive(), "uvicorn exited"
            time.sleep(0.01)
        port = self.server.servers[0].sockets[0].getsockname()[1]
        self.url = f"http://127.0.0.1:{port}"

    def stop(self) -> None:
        self.server.should_exit = True
        self.thread.join(10)
        assert not self.thread.is_alive()


@pytest.fixture(autouse=True)
def _clean(monkeypatch):
    _registry.clear()
    for key in list(os.environ):
        if key.startswith("CARAVAN_RPC_") or key == "PORT":
            monkeypatch.delenv(key, raising=False)
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", SECRET)
    yield
    _registry.clear()


def _request(url: str, *, method: str = "GET", data: bytes | None = None, headers=None):
    req = urllib.request.Request(url, data=data, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def _call(base: str, method: str, token: str | None = SECRET, interface: str = "MountedProbe"):
    headers = {
        "content-type": "application/json",
        "x-caravan-rpc-version": "2",
        "x-caravan-rpc-interface": interface,
    }
    if token is not None:
        headers["authorization"] = f"Bearer {token}"
    status, body = _request(
        f"{base}/_caravan/rpc/{interface}/{method}",
        method="POST",
        data=b'{"args":{}}',
        headers=headers,
    )
    return status, json.loads(body)


@pytest.fixture()
def mounted():
    probe = Probe()
    provide(MountedProbe, probe)
    host = HostApp()
    app = mount(host, MountedProbe)
    server = _Uvicorn(app)
    try:
        yield server, app, host, probe
    finally:
        probe.release.set()
        if server.thread.is_alive():
            server.stop()


def test_no_role_host_serves_authenticated_call_and_its_own_route(mounted):
    server, app, host, _ = mounted
    assert host.lifespan == ["startup"]
    assert app.handle.ready and not app.handle.draining

    assert _request(f"{server.url}/_caravan/health")[0] == 200
    assert _call(server.url, "where_sync")[0] == 200
    status, body = _request(f"{server.url}/host/where")
    assert status == 200 and "loop" in json.loads(body)
    assert _request(f"{server.url}/host/missing")[0] == 404

    # Authentication first: a missing token and an unknown interface read the same.
    missing = _call(server.url, "where", token=None)
    unknown = _call(server.url, "where", token=None, interface="NotServedHere")
    assert missing[0] == unknown[0] == 401
    assert missing[1] == unknown[1]
    assert _call(server.url, "where", token="wrong")[0] == 401


def test_async_wagon_runs_on_the_application_loop(mounted):
    server, *_ = mounted
    status, wagon_body = _call(server.url, "where")
    assert status == 200
    host_status, host_raw = _request(f"{server.url}/host/where")
    assert host_status == 200
    host_body = json.loads(host_raw)
    assert wagon_body["result"]["loop"] == host_body["loop"]
    assert wagon_body["result"]["thread"] == host_body["thread"]

    # A plain def method runs in a worker thread, off the loop's thread.
    sync_status, sync_body = _call(server.url, "where_sync")
    assert sync_status == 200
    assert sync_body["result"]["thread"] != host_body["thread"]


def test_draining_keeps_host_routes_and_finishes_in_flight_calls(mounted):
    server, app, host, probe = mounted
    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
        held = pool.submit(_call, server.url, "hold")
        assert probe.entered.wait(10)
        assert app.handle.inflight == 1

        app.handle.set_draining()
        assert _request(f"{server.url}/_caravan/health")[0] == 503
        # Authentication still comes first while draining.
        assert _call(server.url, "where", token=None)[0] == 401
        status, body = _call(server.url, "where")
        assert status == 503 and body["error"]["code"] == "unavailable"
        # The application's own route is not the SDK's to stop.
        assert _request(f"{server.url}/host/where")[0] == 200

        probe.release.set()
        assert held.result(10) == (200, {"ok": True, "result": "held"})
    assert app.handle.inflight == 0


def test_lifespan_shutdown_marks_draining(mounted):
    server, app, host, _ = mounted
    assert _startup.is_serving("MountedProbe")
    server.stop()
    assert host.lifespan == ["startup", "shutdown"]
    assert app.handle.draining
    # Once the shutdown completes, the mount no longer owns its interface.
    assert not _startup.is_serving("MountedProbe")


def test_handle_controls_readiness(mounted):
    server, app, *_ = mounted
    app.handle.set_ready(False)
    assert _request(f"{server.url}/_caravan/health")[0] == 503
    assert _call(server.url, "where")[0] == 503
    app.handle.set_ready(True)
    assert _request(f"{server.url}/_caravan/health")[0] == 200


# --------------------------------------------------------------------------- #
# Repeated fields and root_path, driven as raw ASGI calls
# --------------------------------------------------------------------------- #


def _asgi(app, path: str, headers: list[tuple[str, str]], body: bytes = b"", root_path: str = ""):
    return asyncio.run(_asgi_async(app, path, headers, body, root_path))


async def _asgi_async(
    app, path: str, headers: list[tuple[str, str]], body: bytes = b"", root_path: str = ""
):
    scope = {
        "type": "http",
        "asgi": {"version": "3.0"},
        "http_version": "1.1",
        "method": "POST" if body else "GET",
        "scheme": "http",
        "path": path,
        "raw_path": path.encode(),
        "root_path": root_path,
        "query_string": b"",
        "headers": [(k.lower().encode("latin-1"), v.encode("latin-1")) for k, v in headers],
    }
    messages = [{"type": "http.request", "body": body, "more_body": False}]
    sent: list[dict] = []

    async def receive():
        return messages.pop(0) if messages else {"type": "http.disconnect"}

    async def send(message):
        sent.append(message)

    await app(scope, receive, send)
    status = sent[0]["status"]
    payload = b"".join(m.get("body", b"") for m in sent[1:])
    return status, payload


def _rpc_headers(*extra: tuple[str, str]) -> list[tuple[str, str]]:
    return [
        ("content-type", "application/json"),
        ("x-caravan-rpc-version", "2"),
        ("x-caravan-rpc-interface", "MountedProbe"),
        *extra,
    ]


@pytest.fixture()
def raw_mount():
    provide(MountedProbe, Probe())
    host = HostApp()
    return mount(host, MountedProbe)


def test_repeated_authorization_is_unauthenticated(raw_mount):
    body = b'{"args":{}}'
    ok = _asgi(raw_mount, "/_caravan/rpc/MountedProbe/where_sync", _rpc_headers(
        ("authorization", f"Bearer {SECRET}"), ("content-length", str(len(body)))), body)
    assert ok[0] == 200
    status, payload = _asgi(raw_mount, "/_caravan/rpc/MountedProbe/where_sync", _rpc_headers(
        ("authorization", f"Bearer {SECRET}"),
        ("authorization", f"Bearer {SECRET}"),
        ("content-length", str(len(body))),
    ), body)
    assert status == 401
    assert json.loads(payload)["error"]["code"] == "unauthenticated"


def test_repeated_content_length_must_agree(raw_mount):
    body = b'{"args":{}}'
    auth = ("authorization", f"Bearer {SECRET}")
    same = _asgi(raw_mount, "/_caravan/rpc/MountedProbe/where_sync", _rpc_headers(
        auth, ("content-length", str(len(body))), ("content-length", str(len(body)))), body)
    assert same[0] == 200
    status, payload = _asgi(raw_mount, "/_caravan/rpc/MountedProbe/where_sync", _rpc_headers(
        auth, ("content-length", str(len(body))), ("content-length", "3")), body)
    assert status == 400
    assert json.loads(payload)["error"]["code"] == "bad-request"


def test_wire_routes_sit_below_root_path(raw_mount):
    assert _asgi(raw_mount, "/api/_caravan/health", [], root_path="/api")[0] == 200
    # A server that already stripped root_path from path is served the same way.
    status, payload = _asgi(raw_mount, "/_caravan/health", [], root_path="/api")
    assert status == 200 and json.loads(payload) == {"ok": True}
    status, payload = _asgi(raw_mount, "/api/other", [], root_path="/api")
    assert status == 404 and json.loads(payload) == {"host": "not found"}


# --------------------------------------------------------------------------- #
# A repeated Authorization field on the mounted path
# --------------------------------------------------------------------------- #


def test_a_token_that_two_joined_fields_could_spell_is_refused(monkeypatch):
    # A credential is visible ASCII (spec §7.4): one with a space, such as the
    # value two joined Authorization fields would make, refuses before serving.
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "a, Bearer b")
    provide(MountedProbe, Probe())
    with pytest.raises(StartupRefusal) as refused:
        mount(HostApp(), MountedProbe)
    assert refused.value.line == "caravan-rpc: refused: token-invalid: CARAVAN_RPC_SHARED_SECRET"


def test_repeated_authorization_fails_even_if_each_field_is_the_token(monkeypatch):
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", "b")
    provide(MountedProbe, Probe())
    app = mount(HostApp(), MountedProbe)
    body = b'{"args":{}}'
    length = ("content-length", str(len(body)))
    single = _asgi(app, "/_caravan/rpc/MountedProbe/where_sync",
                   _rpc_headers(("authorization", "Bearer b"), length), body)
    assert single[0] == 200
    repeated = _asgi(app, "/_caravan/rpc/MountedProbe/where_sync",
                     _rpc_headers(("authorization", "Bearer b"), ("authorization", "Bearer b"), length), body)
    missing = _asgi(app, "/_caravan/rpc/MountedProbe/where_sync", _rpc_headers(length), body)
    assert repeated[0] == missing[0] == 401
    assert repeated[1] == missing[1]


# --------------------------------------------------------------------------- #
# Ownership: the mount's own, then one owner per lifespan, counted per owner
# --------------------------------------------------------------------------- #


def _lifespan(app, *phases: str) -> list[str]:
    """Drive the ASGI lifespan protocol through the given phases."""
    incoming = [{"type": f"lifespan.{p}"} for p in phases]
    sent: list[str] = []

    async def receive():
        return incoming.pop(0)

    async def send(message):
        sent.append(message["type"])

    asyncio.run(app({"type": "lifespan", "asgi": {"version": "3.0"}}, receive, send))
    return sent


def test_two_mounts_own_one_interface_until_the_last_shuts_down(monkeypatch):
    monkeypatch.setenv("CARAVAN_RPC_PEER_MOUNTED_PROBE", "http://127.0.0.1:9")
    provide(MountedProbe, Probe())
    saved = client(MountedProbe)
    assert saved._route()[0].mode == "http"

    first, second = mount(HostApp(), MountedProbe), mount(HostApp(), MountedProbe)
    assert _lifespan(first, "startup", "shutdown") == ["lifespan.startup.complete", "lifespan.shutdown.complete"]
    # The second mount still owns it: local for old and new clients.
    assert saved._route()[0].mode == "local"
    assert client(MountedProbe)._route()[0].mode == "local"

    assert _lifespan(second, "startup", "shutdown")[-1] == "lifespan.shutdown.complete"
    # The last owner is gone: the configured peer again.
    assert saved._route()[0].mode == "http"
    assert client(MountedProbe)._route()[0].mode == "http"

    # A later lifespan startup takes ownership again.
    restarted: list[str] = []

    async def receive_startup_then_wait():
        if not restarted:
            restarted.append("startup")
            return {"type": "lifespan.startup"}
        assert _startup.is_serving("MountedProbe")
        return {"type": "lifespan.shutdown"}

    async def send(message):
        pass

    asyncio.run(first({"type": "lifespan", "asgi": {"version": "3.0"}}, receive_startup_then_wait, send))
    assert not _startup.is_serving("MountedProbe")


# --------------------------------------------------------------------------- #
# One owner per lifespan; the mount's own ownership; the host's drain request
# --------------------------------------------------------------------------- #


class _LoopThread:
    """An event loop on its own thread, as one server worker runs it."""

    def __init__(self) -> None:
        self.loop = asyncio.new_event_loop()
        self.thread = threading.Thread(target=self.loop.run_forever, daemon=True)
        self.thread.start()

    def run(self, coro, timeout: float = 10):
        return asyncio.run_coroutine_threadsafe(coro, self.loop).result(timeout)

    def close(self) -> None:
        self.loop.call_soon_threadsafe(self.loop.stop)
        self.thread.join(10)
        self.loop.close()


class _LifespanScope:
    """One ASGI lifespan scope running on a worker's loop, driven a phase at a time."""

    def __init__(self, app, worker: _LoopThread) -> None:
        self.worker = worker
        self.sent: queue.Queue[str] = queue.Queue()

        async def make_queue() -> asyncio.Queue:
            return asyncio.Queue()

        self.incoming = worker.run(make_queue())

        async def receive():
            return await self.incoming.get()

        async def send(message):
            self.sent.put(message["type"])

        self.task = asyncio.run_coroutine_threadsafe(
            app({"type": "lifespan", "asgi": {"version": "3.0"}}, receive, send), worker.loop
        )

    def phase(self, name: str) -> str:
        self.worker.loop.call_soon_threadsafe(self.incoming.put_nowait, {"type": f"lifespan.{name}"})
        reply = self.sent.get(timeout=10)
        if name == "shutdown":
            self.task.result(10)
        return reply


def _mode(proxy) -> str:
    return proxy._route()[0].mode


def _peer_setup(monkeypatch):
    monkeypatch.setenv("CARAVAN_RPC_PEER_MOUNTED_PROBE", "http://127.0.0.1:9")
    provide(MountedProbe, Probe())
    saved = client(MountedProbe)
    assert _mode(saved) == "http"
    return saved


def test_one_mount_two_lifespans_stopping_one_keeps_the_other_serving(monkeypatch):
    # Two worker threads, each with its own event loop and its own lifespan
    # scope on the same mount, as a multi-loop server runs them.
    saved = _peer_setup(monkeypatch)
    app = mount(HostApp(), MountedProbe)
    first, second = _LoopThread(), _LoopThread()
    try:
        one, two = _LifespanScope(app, first), _LifespanScope(app, second)
        assert one.phase("startup") == "lifespan.startup.complete"
        assert two.phase("startup") == "lifespan.startup.complete"
        assert second.run(_asgi_async(app, "/_caravan/health", []))[0] == 200

        assert one.phase("shutdown") == "lifespan.shutdown.complete"
        # The surviving loop still serves, and clients old and new stay local.
        assert second.run(_asgi_async(app, "/_caravan/health", []))[0] == 200
        body = b'{"args":{}}'
        status, _ = second.run(_asgi_async(app, "/_caravan/rpc/MountedProbe/where_sync", _rpc_headers(
            ("authorization", f"Bearer {SECRET}"), ("content-length", str(len(body)))), body))
        assert status == 200
        assert not app.handle.draining
        assert _mode(saved) == "local"
        assert _mode(client(MountedProbe)) == "local"

        assert two.phase("shutdown") == "lifespan.shutdown.complete"
        # The last lifespan stopped: draining, and the configured peer again.
        assert _asgi(app, "/_caravan/health", [])[0] == 503
        assert app.handle.draining
        assert _mode(saved) == "http"
        assert _mode(client(MountedProbe)) == "http"
    finally:
        first.close()
        second.close()


class _FailingHost(HostApp):
    async def __call__(self, scope, receive, send) -> None:
        if scope["type"] == "lifespan":
            assert (await receive())["type"] == "lifespan.startup"
            await send({"type": "lifespan.startup.failed", "message": "no database"})
            return
        await super().__call__(scope, receive, send)


class _NoLifespanHost(HostApp):
    async def __call__(self, scope, receive, send) -> None:
        if scope["type"] == "lifespan":
            raise RuntimeError("lifespan is not supported here")
        await super().__call__(scope, receive, send)


def test_explicit_startup_failure_gives_up_the_mount_ownership(monkeypatch):
    saved = _peer_setup(monkeypatch)
    app = mount(_FailingHost(), MountedProbe)
    assert _mode(saved) == "local"
    assert _lifespan(app, "startup") == ["lifespan.startup.failed"]
    assert _mode(saved) == "http"
    assert _mode(client(MountedProbe)) == "http"
    assert app is not None  # held: the release came from the failure, not from garbage collection


def test_lifespan_unsupported_keeps_the_mount_ownership(monkeypatch):
    saved = _peer_setup(monkeypatch)
    app = mount(_NoLifespanHost(), MountedProbe)
    with pytest.raises(RuntimeError):
        _lifespan(app, "startup")
    # No startup reply: the server keeps serving without lifespan, and so does the mount.
    assert _asgi(app, "/_caravan/health", [])[0] == 200
    assert _mode(saved) == "local"
    assert _mode(client(MountedProbe)) == "local"


def test_discarded_mount_without_lifespan_gives_up_ownership(monkeypatch):
    saved = _peer_setup(monkeypatch)
    app = mount(HostApp(), MountedProbe)
    assert _asgi(app, "/_caravan/health", [])[0] == 200
    assert _mode(saved) == "local"
    assert _mode(client(MountedProbe)) == "local"

    del app
    gc.collect()
    assert _mode(saved) == "http"
    assert _mode(client(MountedProbe)) == "http"


def test_discarded_mount_leaves_another_live_owner_serving(monkeypatch):
    saved = _peer_setup(monkeypatch)
    keeper = mount(HostApp(), MountedProbe)
    discarded = mount(HostApp(), MountedProbe)
    assert _asgi(discarded, "/_caravan/health", [])[0] == 200

    del discarded
    gc.collect()
    # The live mount still owns the interface.
    assert _asgi(keeper, "/_caravan/health", [])[0] == 200
    assert _mode(saved) == "local"
    assert _mode(client(MountedProbe)) == "local"

    del keeper
    gc.collect()
    assert _mode(saved) == "http"
    assert _mode(client(MountedProbe)) == "http"


def test_host_drain_request_outlasts_lifespan_startup_and_restart(monkeypatch):
    provide(MountedProbe, Probe())
    app = mount(HostApp(), MountedProbe)
    worker = _LoopThread()
    try:
        app.handle.set_draining(True)
        assert _asgi(app, "/_caravan/health", [])[0] == 503

        first = _LifespanScope(app, worker)
        assert first.phase("startup") == "lifespan.startup.complete"
        # A lifespan startup does not clear the host's request.
        assert _asgi(app, "/_caravan/health", [])[0] == 503
        assert app.handle.draining
        app.handle.set_draining(False)
        assert _asgi(app, "/_caravan/health", [])[0] == 200
        assert not app.handle.draining

        # Host drain, then a lifespan shutdown and a restart: still the host's.
        app.handle.set_draining(True)
        assert first.phase("shutdown") == "lifespan.shutdown.complete"
        assert _asgi(app, "/_caravan/health", [])[0] == 503
        second = _LifespanScope(app, worker)
        assert second.phase("startup") == "lifespan.startup.complete"
        assert _asgi(app, "/_caravan/health", [])[0] == 503
        app.handle.set_draining(False)
        assert _asgi(app, "/_caravan/health", [])[0] == 200

        # And the host clearing its request does not clear the lifespan drain.
        assert second.phase("shutdown") == "lifespan.shutdown.complete"
        app.handle.set_draining(False)
        assert _asgi(app, "/_caravan/health", [])[0] == 503
        assert app.handle.draining
    finally:
        worker.close()


# --------------------------------------------------------------------------- #
# A cancelled request stays in flight while its method still runs
# --------------------------------------------------------------------------- #


async def _cancel_once_entered(app, method: str, entered: threading.Event) -> int:
    """Start one call as a task, cancel it once the method has entered, and
    return ``handle.inflight`` right after the cancellation has completed."""
    body = b'{"args":{}}'
    headers = _rpc_headers(("authorization", f"Bearer {SECRET}"), ("content-length", str(len(body))))
    task = asyncio.create_task(_asgi_async(app, f"/_caravan/rpc/MountedProbe/{method}", headers, body))
    deadline = time.monotonic() + 10
    while not entered.is_set():
        assert time.monotonic() < deadline, "the method did not start"
        await asyncio.sleep(0.01)
    assert app.handle.inflight == 1
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    return app.handle.inflight


def test_cancelled_sync_call_stays_in_flight_until_its_thread_returns():
    probe = Probe()
    provide(MountedProbe, probe)
    app = mount(HostApp(), MountedProbe)
    worker = _LoopThread()
    try:
        # The cancellation reaches the request at once (well inside the timeout),
        # while the method is still blocked in its worker thread.
        assert worker.run(_cancel_once_entered(app, "hold_sync", probe.entered), timeout=5) == 1
        assert app.handle.inflight == 1

        probe.release.set()
        deadline = time.monotonic() + 10
        while app.handle.inflight != 0:
            assert time.monotonic() < deadline, "the count did not drop"
            time.sleep(0.01)
    finally:
        probe.release.set()
        worker.close()


def test_cancelled_async_call_leaves_flight_at_once():
    probe = Probe()
    provide(MountedProbe, probe)
    app = mount(HostApp(), MountedProbe)
    worker = _LoopThread()
    try:
        assert worker.run(_cancel_once_entered(app, "hold", probe.entered), timeout=5) == 0
    finally:
        probe.release.set()
        worker.close()
