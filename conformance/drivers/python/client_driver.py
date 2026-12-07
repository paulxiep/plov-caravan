"""Conformance external client driver backed by ``caravan_rpc``."""

from __future__ import annotations

import argparse
import asyncio
import inspect
import json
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
    _codec,
    client,
    trace_context,
)


def _execute_vector(target_url: str, default_token: str, vector: dict[str, Any]) -> dict[str, Any]:
    vid = vector["id"]
    method_name = vector["method"]
    token = vector["token"] if "token" in vector and vector["token"] is not None else default_token
    timeout_ms = vector.get("timeout_ms") or 0
    timeout_s = float(timeout_ms) / 1000.0 if timeout_ms > 0 else 30.0

    omit = set(vector.get("omit_args") or [])
    raw_args = {k: v for k, v in (vector.get("args") or {}).items() if k not in omit}
    # Decode JSON vector args into typed Python values so the real SDK codec
    # exercises full Python -> Wire 2 encoding (bytes base64, BaseModel, Enum, etc.),
    # while keeping omitted optional args absent on outbound wire requests.
    typed_kwargs = _codec.decode_call(
        Conformance, method_name, {"args": raw_args}, apply_defaults=False
    )

    proxy = client(Conformance, url=target_url, token=token, timeout=timeout_s)
    fn = getattr(proxy, method_name)

    trace = vector.get("trace") or {}
    tp = trace.get("traceparent") or ""
    ts = trace.get("tracestate") or ""

    try:
        if inspect.iscoroutinefunction(fn):
            async def _run() -> Any:
                with trace_context(tp, ts):
                    return await fn(**typed_kwargs)

            res = asyncio.run(_run())
        else:
            with trace_context(tp, ts):
                res = fn(**typed_kwargs)
        return {
            "id": vid,
            "outcome": "ok",
            "result": _codec.to_wire_json(res, "result"),
        }
    except RpcRemoteError as exc:
        out: dict[str, Any] = {
            "id": vid,
            "outcome": "error",
            "category": "remote",
            "status": 200,
            "code": exc.code,
            "message": exc.message,
        }
        if exc.has_details:
            out["details"] = _codec.to_wire_json(exc.details, "details")
        return out
    except RpcAuthError as exc:
        return {
            "id": vid,
            "outcome": "error",
            "category": "auth",
            "status": exc.status,
            "code": exc.code,
            "message": exc.message,
        }
    except RpcContractError as exc:
        return {
            "id": vid,
            "outcome": "error",
            "category": "contract",
            "status": exc.status,
            "code": exc.code,
            "message": exc.message,
        }
    except RpcTransportError as exc:
        return {
            "id": vid,
            "outcome": "error",
            "category": "transport",
            "status": exc.status,
            "code": exc.code,
            "message": exc.message,
        }
    except Exception as exc:  # noqa: BLE001
        return {
            "id": vid,
            "outcome": "error",
            "category": "transport",
            "status": 0,
            "code": "",
            "message": str(exc),
        }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Python Wire 2 conformance client driver.")
    parser.add_argument("--target-url", required=True)
    parser.add_argument("--vectors", required=True)
    parser.add_argument("--skip-faults", action="store_true")
    parser.add_argument("--skip-forward", action="store_true")
    args = parser.parse_args(argv)

    suite = json.loads(Path(args.vectors).read_text(encoding="utf-8"))
    default_token = suite.get("sharedToken", "")

    for vector in suite.get("vectors", []):
        if vector.get("kind") != "call":
            continue
        if args.skip_faults and vector.get("peer_fault") is not None:
            continue
        if args.skip_forward and vector.get("requires_forward_peer"):
            continue
        outcome = _execute_vector(args.target_url, default_token, vector)
        sys.stdout.write(json.dumps(outcome, allow_nan=False) + "\n")
        sys.stdout.flush()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
