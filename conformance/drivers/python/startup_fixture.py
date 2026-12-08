"""Python start-up fixture: speaks the process-driver protocol (``conformance/startup-driver.md``).

Invocation::

    startup_fixture.py --entry run|serve|cli [args...]

* ``run``: ``run(main)`` from ``caravan_rpc``; the role setting decides.
* ``serve``: ``serve(Conformance)`` in code, with no role needed.
* ``cli``: the serve command, ``caravan_rpc.serve.main(args)``, with the
  emitted argument shape (``--interface … --impl … --port …``). The vectors
  write the implementation as ``{impl}``; this fixture fills in its own.

The same source runs ``main`` in process in one launch and serves in another.
Events go to standard output as JSON lines; controls arrive on standard input
as lines. The fixture adds no route and changes no SDK behavior: it only holds
the SDK's ``before_ready`` hook, ``main`` and one wagon call until released.
"""

from __future__ import annotations

import asyncio
import json
import queue
import sys
import threading
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
# The serve command imports ``startup_fixture:FixtureConformance`` by name; make
# that name this very module so the controls and events are shared.
sys.modules.setdefault("startup_fixture", sys.modules[__name__])

from conformance_iface import Conformance, ConformanceImpl  # noqa: E402

from caravan_rpc import client, provide, run, wagon  # noqa: E402

HELD_TEXT = "held"
# What ``{impl}`` in a cli case's args stands for in this SDK.
IMPL_REF = "startup_fixture:FixtureConformance"

_out_lock = threading.Lock()
_ready_released = threading.Event()
_held_released = threading.Event()
_main_controls: queue.Queue[str] = queue.Queue()


def emit(event: str, **fields: object) -> None:
    with _out_lock:
        sys.stdout.write(json.dumps({"event": event, **fields}) + "\n")
        sys.stdout.flush()


def _read_controls() -> None:
    for raw in sys.stdin:
        line = raw.strip()
        if line == "release-ready":
            _ready_released.set()
        elif line == "release-held":
            _held_released.set()
        elif line in ("main-return", "main-raise"):
            _main_controls.put(line)
        elif line:
            emit("unknown-control", control=line)


class FixtureConformance(ConformanceImpl):
    """The reference implementation, with one call the driver can hold."""

    last_thread: int | None = None

    def echo_bytes(self, data: bytes) -> bytes:
        # Records where the call ran: main's own thread means it stayed in process.
        self.last_thread = threading.get_ident()
        return super().echo_bytes(data)

    async def async_echo(self, text: str, delay_ms: int = 0) -> str:
        if text == HELD_TEXT:
            emit("call-entered", method="async_echo")
            while not _held_released.is_set():
                await asyncio.sleep(0.01)
            return text
        return await super().async_echo(text, delay_ms)


@wagon(local=True)
class LocalLedger:
    """A wagon marked local: settings that split it are a refusal."""

    def balance(self, account: str) -> int: ...


class LocalLedgerImpl:
    def balance(self, account: str) -> int:
        return 0


@wagon
class Unprovided:
    """A wagon this fixture declares and never provides."""

    def anything(self) -> None: ...


IMPL = FixtureConformance()


def before_ready(handle) -> None:
    host, port = handle.address
    emit("listening", address=f"{host}:{port}", port=port)
    while not _ready_released.wait(0.05):
        pass


def main() -> None:
    emit("main-entered")
    result = client(Conformance).echo_bytes(b"pong")
    mode = "local" if IMPL.last_thread == threading.get_ident() else "wire"
    emit("main-called", mode=mode, result=result.decode("utf-8"))
    while True:
        try:
            control = _main_controls.get(timeout=0.05)
        except queue.Empty:
            time.sleep(0)
            continue
        if control == "main-return":
            return
        raise RuntimeError("main raised as the driver asked")


def _entry(argv: list[str]) -> int:
    if len(argv) < 2 or argv[0] != "--entry":
        sys.stderr.write("usage: startup_fixture.py --entry run|serve|cli [args...]\n")
        return 64
    entry, rest = argv[1], argv[2:]
    threading.Thread(target=_read_controls, daemon=True).start()
    provide(LocalLedger, LocalLedgerImpl())
    if entry == "cli":
        from caravan_rpc.serve import main as serve_command

        args = [IMPL_REF if a == "{impl}" else a for a in rest]
        return serve_command(args, before_ready=before_ready)
    provide(Conformance, IMPL)
    if entry == "run":
        run(main, before_ready=before_ready)
        return 0
    if entry == "serve":
        from caravan_rpc import serve

        serve(Conformance, before_ready=before_ready)
        return 0
    sys.stderr.write(f"unknown entry {entry!r}\n")
    return 64


if __name__ == "__main__":
    raise SystemExit(_entry(sys.argv[1:]))
