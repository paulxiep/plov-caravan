"""Conformance HTTP server entrypoint backed by ``caravan_rpc``.

It serves ``Conformance`` in code with ``serve(Conformance)``, so it listens
where the start-up contract says: ``PORT``, else ``CARAVAN_RPC_BIND_ADDR``,
else ``0.0.0.0:8080``, with tokens and the body limit from the settings. Once
bound it announces ``listening`` on standard output, as the runner's server
commands do.
"""

from __future__ import annotations

import json
import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from conformance_iface import Conformance, ConformanceImpl  # noqa: E402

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
    # The downstream hop is a direct client with an explicit address and token.
    downstream_token = os.environ.get("CARAVAN_RPC_SHARED_SECRET")
    provide(Conformance, ConformanceImpl(downstream_url=downstream_url, shared_token=downstream_token))
    serve(Conformance, before_ready=announce_listening)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
