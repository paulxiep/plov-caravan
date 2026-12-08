"""Pair-case caller backed by ``caravan_rpc``.

It reaches ``Conformance`` the way an application would: ``client(Conformance)``
with no address and no token, so both come from the settings. It makes one
``async_echo`` call with ``text="pong"`` and writes one outcome line on standard
output. Exit status: 0 once the line is written; 2 when the settings are
unusable: no peer address, or the SDK refuses them when the client is built.
"""

from __future__ import annotations

import asyncio
import json
import os
import sys
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

from conformance_iface import Conformance  # noqa: E402

from caravan_rpc import (  # noqa: E402
    RpcAuthError,
    RpcContractError,
    RpcRemoteError,
    RpcTransportError,
    StartupRefusal,
    client,
)


def _error(category: str, status: int, code: str, message: str) -> dict[str, Any]:
    return {
        "outcome": "error",
        "category": category,
        "status": status,
        "code": code,
        "message": message,
    }


async def _call(proxy: Any) -> dict[str, Any]:
    try:
        result = await proxy.async_echo(text="pong")
    except RpcAuthError as exc:
        return _error("auth", exc.status, exc.code, exc.message)
    except RpcContractError as exc:
        return _error("contract", exc.status, exc.code, exc.message)
    except RpcRemoteError as exc:
        return _error("remote", 200, exc.code, exc.message)
    except RpcTransportError as exc:
        return _error("transport", exc.status, exc.code, exc.message)
    return {"outcome": "ok", "result": result}


def main() -> int:
    if not os.environ.get("CARAVAN_RPC_PEER_CONFORMANCE"):
        print("CARAVAN_RPC_PEER_CONFORMANCE is not set", file=sys.stderr)
        return 2
    try:
        proxy = client(Conformance)
    except StartupRefusal as refusal:
        print(refusal.line, file=sys.stderr)
        return 2
    outcome = asyncio.run(_call(proxy))
    sys.stdout.write(json.dumps(outcome, separators=(",", ":")) + "\n")
    sys.stdout.flush()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
