"""Conformance HTTP server for the described ``Conformance`` at ``1.2.0``.

It serves ``Conformance`` with ``serve(Conformance)``. Before the port opens
the SDK compares the code with the description shipped beside the package, and
the provider answers to ``Conformance@1.2.0``. Where it listens is the start-up
contract's: ``PORT``, else ``CARAVAN_RPC_BIND_ADDR``, else ``0.0.0.0:8080``.
Once bound it announces ``listening`` on standard output, as the runner's
server commands do.
"""

from __future__ import annotations

import json
import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from conformance_described import Conformance, ConformanceImpl  # noqa: E402

from caravan_rpc import provide, serve  # noqa: E402


def announce_listening(handle) -> None:
    """The runner's server-command protocol (``conformance/startup-driver.md``,
    "Server commands"): once the SDK has bound the socket, and before it is
    ready, report the bound address as one ``listening`` line, flushed, then
    go on serving."""
    host, port = handle.address
    sys.stdout.write(json.dumps({"event": "listening", "address": f"{host}:{port}", "port": port}) + "\n")
    sys.stdout.flush()


def main() -> int:
    downstream_url = os.environ.get("CARAVAN_CONFORMANCE_DOWNSTREAM_URL")
    downstream_token = os.environ.get("CARAVAN_RPC_SHARED_SECRET")
    provide(Conformance, ConformanceImpl(downstream_url=downstream_url, shared_token=downstream_token))
    serve(Conformance, before_ready=announce_listening)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
