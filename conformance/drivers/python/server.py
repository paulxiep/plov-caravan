"""Conformance HTTP server entrypoint backed by ``caravan_rpc``."""

from __future__ import annotations

import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from conformance_iface import Conformance, ConformanceImpl  # noqa: E402

from caravan_rpc import provide  # noqa: E402
from caravan_rpc._wire import DEFAULT_MAX_BODY_BYTES, parse_max_body_bytes  # noqa: E402
from caravan_rpc.serve import serve_blocking  # noqa: E402


def _parse_bind_addr() -> tuple[str, int]:
    bind_addr = os.environ.get("CARAVAN_RPC_BIND_ADDR")
    if bind_addr and ":" in bind_addr:
        host, port_str = bind_addr.rsplit(":", 1)
        return host or "127.0.0.1", int(port_str)
    port = int(os.environ.get("PORT", "8080"))
    return "127.0.0.1", port


def main() -> int:
    host, port = _parse_bind_addr()
    secret = os.environ.get("CARAVAN_RPC_SHARED_SECRET")
    max_body = parse_max_body_bytes(DEFAULT_MAX_BODY_BYTES)
    downstream_url = os.environ.get("CARAVAN_CONFORMANCE_DOWNSTREAM_URL")

    provide(Conformance, ConformanceImpl(downstream_url=downstream_url, shared_token=secret))
    serve_blocking(
        Conformance,
        host=host,
        port=port,
        secret=secret,
        max_body_bytes=max_body,
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
