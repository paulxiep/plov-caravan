"""Reproducible benchmark for Wire 2 Python message reading and writing.

Covers shallow, deep, wide, deep-and-wide, large typed collections (including
the per-encoding observed-field cache), and multi-threaded contention, without
any deployment-specific setting.

Usage:
    python rpc/python/benchmarks/wire_messages.py [--json] [--quick]
"""

from __future__ import annotations

import argparse
import concurrent.futures
import dataclasses
import json
import os
import statistics
import subprocess
import sys
import threading
import time
import tracemalloc
from typing import Any, TypedDict

from pydantic import BaseModel

from caravan_rpc import _codec, _jsontext, _stack, wagon
from caravan_rpc._wire import WireServer

type Lists = list[Lists]


class Order(BaseModel):
    id: int
    customer: str
    amount_cents: int
    currency: str = "EUR"
    note: str | None = None


@dataclasses.dataclass
class OrderRecord:
    id: int
    customer: str
    amount_cents: int
    currency: str = "EUR"
    note: str | None = None


class OrderMap(TypedDict):
    id: int
    customer: str
    amount_cents: int
    currency: str
    note: str | None


class ComputedOrder(BaseModel):
    id: int
    amount_cents: int

    @property
    def tag(self) -> str:
        return f"ord-{self.id}"


class Tree(BaseModel):
    child: Tree | None = None


Tree.model_rebuild()


class OwnInit(BaseModel):
    child: OwnInit | None = None

    def __init__(self, **data: Any) -> None:
        super().__init__(**data)


OwnInit.model_rebuild()


@wagon
class BenchSeam:
    def echo_lists(self, xs: list[Lists]) -> int:
        raise NotImplementedError

    def echo_orders(self, xs: list[Order]) -> int:
        raise NotImplementedError


class BenchSeamImpl:
    def echo_lists(self, xs: list[Lists]) -> int:
        return len(xs)

    def echo_orders(self, xs: list[Order]) -> int:
        return len(xs)


def make_arrays(depth: int) -> Any:
    value: Any = []
    for _ in range(depth):
        value = [value]
    return value


def make_objects(depth: int) -> dict[str, Any]:
    value: dict[str, Any] = {"child": None}
    for _ in range(depth - 1):
        value = {"child": value}
    return value


class _ThreadCounter:
    def __init__(self) -> None:
        self.starts = 0
        self.handoffs = 0
        self._lock = threading.Lock()
        self._orig_init: Any = None
        self._orig_call: Any = None

    def __enter__(self) -> _ThreadCounter:
        self._orig_init = _stack._Thread.__init__
        self._orig_call = _stack._Thread.call
        counter = self

        def _counted_init(inst: Any, *args: Any, **kwargs: Any) -> Any:
            with counter._lock:
                counter.starts += 1
            return counter._orig_init(inst, *args, **kwargs)

        def _counted_call(inst: Any, *args: Any, **kwargs: Any) -> Any:
            with counter._lock:
                counter.handoffs += 1
            return counter._orig_call(inst, *args, **kwargs)

        _stack._Thread.__init__ = _counted_init  # type: ignore[method-assign]
        _stack._Thread.call = _counted_call  # type: ignore[method-assign]
        return self

    def __exit__(self, *_exc: Any) -> None:
        _stack._Thread.__init__ = self._orig_init  # type: ignore[method-assign]
        _stack._Thread.call = self._orig_call  # type: ignore[method-assign]


class _ReadsTracker:
    def __init__(self) -> None:
        self.last_entries = 0
        self._orig_init: Any = None
        self._instances: list[_codec._Reads] = []

    def __enter__(self) -> _ReadsTracker:
        self._orig_init = _codec._Reads.__init__
        tracker = self

        def _tracked_init(inst: _codec._Reads) -> None:
            tracker._orig_init(inst)
            tracker._instances.append(inst)

        _codec._Reads.__init__ = _tracked_init  # type: ignore[method-assign]
        return self

    def __exit__(self, *_exc: Any) -> None:
        _codec._Reads.__init__ = self._orig_init  # type: ignore[method-assign]
        if self._instances:
            self.last_entries = max(len(inst._cache) for inst in self._instances)


def _with_little_stack_left(fn: Any, left: int = 120) -> Any:
    limit = sys.getrecursionlimit()
    depth = 0
    frame = sys._getframe()
    while frame is not None:
        depth += 1
        frame = frame.f_back
    spare = max(limit - depth - left, 0)

    def _descend(remaining: int) -> Any:
        if remaining <= 0:
            return fn()
        return _descend(remaining - 1)

    return _descend(spare)


def _measure_vmhwm_subprocess(case_name: str) -> float | None:
    if not os.path.exists("/proc/self/status"):
        return None
    script = (
        "import json, sys\n"
        f"sys.path.insert(0, {os.path.dirname(os.path.abspath(__file__))!r})\n"
        "import wire_messages as bm\n"
        f"bm._run_subprocess_target({case_name!r})\n"
        "hwm = [int(l.split()[1]) for l in open('/proc/self/status') if l.startswith('VmHWM:')][0]\n"
        "print(json.dumps({'vmhwm_mib': round(hwm / 1024.0, 1)}))\n"
    )
    proc = subprocess.run(
        [sys.executable, "-c", script],
        capture_output=True,
        text=True,
        check=True,
        timeout=120,
    )
    return float(json.loads(proc.stdout.strip())["vmhwm_mib"])


def _run_subprocess_target(case_name: str) -> None:
    if case_name == "both_60":
        raw = json.dumps([make_arrays(59) for _ in range(34_000)], separators=(",", ":")).encode()
        ans = _jsontext.read(raw)
        _codec.from_wire_json(ans.value, list[Lists], "xs", nesting=ans.nesting)
    elif case_name == "both_200":
        raw = json.dumps([make_arrays(199) for _ in range(8_000)], separators=(",", ":")).encode()
        ans = _jsontext.read(raw)
        _codec.from_wire_json(ans.value, list[Lists], "xs", nesting=ans.nesting)
    elif case_name == "large_typed_collections":
        orders = [
            Order(id=i, customer="alice", amount_cents=1250, currency="EUR", note=None)
            for i in range(100_000)
        ]
        _codec.to_wire_json(orders, "orders", hint=list[Order])


def _surviving_worker_threads() -> int:
    return sum(1 for t in threading.enumerate() if t.name == "caravan-nested-value" and t.is_alive())


def run_benchmarks(*, quick: bool = False, include_subprocess_hwm: bool = True) -> dict[str, Any]:
    results: dict[str, Any] = {}

    # 1. shallow
    iters = 200 if quick else 2_000
    sample_order = Order(id=1, customer="alice", amount_cents=1250, currency="EUR", note="ok")
    raw_order = _jsontext.write(_codec.to_wire_json(sample_order, "o", hint=Order))
    with _ThreadCounter() as tc, _ReadsTracker() as rt:
        tracemalloc.start()
        t0 = time.perf_counter()
        for _ in range(iters):
            ans = _jsontext.read(raw_order)
            decoded = _codec.from_wire_json(ans.value, Order, "o", nesting=ans.nesting)
            _jsontext.write(_codec.to_wire_json(decoded, "o", hint=Order))
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
        _, peak = tracemalloc.get_traced_memory()
        tracemalloc.stop()
    results["shallow"] = {
        "iterations": iters,
        "elapsed_ms": round(elapsed_ms, 2),
        "threads_started": tc.starts,
        "thread_handoffs": tc.handoffs,
        "peak_traced_mib": round(peak / (1024 * 1024), 2),
        "reads_cache_entries": rt.last_entries,
    }

    # 2. deep (254 levels, normal and low stack)
    deep_obj = make_objects(254)
    deep_arr = make_arrays(253)
    with _ThreadCounter() as tc:
        t0 = time.perf_counter()
        _codec.from_wire_json(deep_obj, Tree, "t", nesting=254)
        _codec.from_wire_json(deep_arr, Lists, "l", nesting=254)
        _codec.from_wire_json(deep_obj, OwnInit, "o", nesting=254)
        _with_little_stack_left(lambda: _codec.from_wire_json(deep_obj, Tree, "t", nesting=254))
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
    deadline = time.monotonic() + 2.0
    while _surviving_worker_threads() > 0 and time.monotonic() < deadline:
        time.sleep(0.01)
    results["deep"] = {
        "elapsed_ms": round(elapsed_ms, 2),
        "threads_started": tc.starts,
        "thread_handoffs": tc.handoffs,
        "surviving_workers": _surviving_worker_threads(),
    }

    # 3. wide (flat list & dict)
    list_n = 20_000 if quick else 500_000
    dict_n = 10_000 if quick else 100_000
    wide_list_raw = json.dumps(list(range(list_n)), separators=(",", ":")).encode()
    wide_dict_raw = json.dumps({f"k{i}": i for i in range(dict_n)}, separators=(",", ":")).encode()
    with _ThreadCounter() as tc, _ReadsTracker() as rt:
        t0 = time.perf_counter()
        ans_l = _jsontext.read(wide_list_raw)
        dl = _codec.from_wire_json(ans_l.value, list[int], "xs", nesting=ans_l.nesting)
        _codec.to_wire_json(dl, "xs", hint=list[int])
        ans_d = _jsontext.read(wide_dict_raw)
        dd = _codec.from_wire_json(ans_d.value, dict[str, int], "m", nesting=ans_d.nesting)
        _codec.to_wire_json(dd, "m", hint=dict[str, int])
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
    results["wide"] = {
        "list_items": list_n,
        "dict_items": dict_n,
        "elapsed_ms": round(elapsed_ms, 2),
        "threads_started": tc.starts,
        "thread_handoffs": tc.handoffs,
        "reads_cache_entries": rt.last_entries,
    }

    # 4. both_60 (4 MiB of 34,000 chains x 60 deep in full mode)
    chains_60 = 1_000 if quick else 34_000
    raw_60 = json.dumps([make_arrays(59) for _ in range(chains_60)], separators=(",", ":")).encode()
    with _ThreadCounter() as tc:
        t0 = time.perf_counter()
        ans_60 = _jsontext.read(raw_60)
        decoded_60 = _codec.from_wire_json(ans_60.value, list[Lists], "xs", nesting=ans_60.nesting)
        elapsed_read_ms = (time.perf_counter() - t0) * 1000.0
        t1 = time.perf_counter()
        _jsontext.write(_codec.to_wire_json(decoded_60, "xs", hint=list[Lists]))
        elapsed_write_ms = (time.perf_counter() - t1) * 1000.0
    results["both_60"] = {
        "chains": chains_60,
        "bytes": len(raw_60),
        "nesting": ans_60.nesting,
        "read_and_decode_ms": round(elapsed_read_ms, 2),
        "encode_and_write_ms": round(elapsed_write_ms, 2),
        "threads_started": tc.starts,
        "thread_handoffs": tc.handoffs,
        "subprocess_vmhwm_mib": (
            _measure_vmhwm_subprocess("both_60") if (include_subprocess_hwm and not quick) else None
        ),
    }

    # 5. both_200 (multi-thread deep + wide)
    chains_200 = 200 if quick else 8_000
    raw_200 = json.dumps(
        [make_arrays(199) for _ in range(chains_200)], separators=(",", ":")
    ).encode()
    with _ThreadCounter() as tc:
        t0 = time.perf_counter()
        ans_200 = _jsontext.read(raw_200)
        _codec.from_wire_json(ans_200.value, list[Lists], "xs", nesting=ans_200.nesting)
        elapsed_200_ms = (time.perf_counter() - t0) * 1000.0
    results["both_200"] = {
        "chains": chains_200,
        "bytes": len(raw_200),
        "nesting": ans_200.nesting,
        "read_and_decode_ms": round(elapsed_200_ms, 2),
        "threads_started": tc.starts,
        "thread_handoffs": tc.handoffs,
        "subprocess_vmhwm_mib": (
            _measure_vmhwm_subprocess("both_200")
            if (include_subprocess_hwm and not quick)
            else None
        ),
    }

    # 6. large_typed_collections (including _Reads observed-field cache + @property control)
    typed_n = 2_000 if quick else 100_000
    orders = [
        Order(id=i, customer="alice", amount_cents=1250, currency="EUR", note=None)
        for i in range(typed_n)
    ]
    records = [
        OrderRecord(id=i, customer="alice", amount_cents=1250, currency="EUR", note=None)
        for i in range(typed_n)
    ]
    maps: list[OrderMap] = [
        {"id": i, "customer": "alice", "amount_cents": 1250, "currency": "EUR", "note": None}
        for i in range(typed_n)
    ]
    with _ReadsTracker() as rt_plain:
        t0 = time.perf_counter()
        _codec.to_wire_json(orders, "orders", hint=list[Order] | None)
        _codec.to_wire_json(records, "records", hint=list[OrderRecord] | None)
        _codec.to_wire_json(maps, "maps", hint=list[OrderMap] | None)
        elapsed_typed_ms = (time.perf_counter() - t0) * 1000.0

    # Positive control: a @property on a union branch must still be cached once in _Reads._cache.
    class PropHolder:
        def __init__(self, n: int) -> None:
            self.n = n
            self.prop_calls = 0

        @property
        def x(self) -> int:
            self.prop_calls += 1
            return self.n

    prop_count = 500
    holders = [PropHolder(i) for i in range(prop_count)]
    reads_ctrl = _codec._Reads()
    for h in holders:
        assert reads_ctrl.field(h, "x") == h.n
        assert reads_ctrl.field(h, "x") == h.n
    assert all(h.prop_calls == 1 for h in holders)

    results["large_typed_collections"] = {
        "items_per_kind": typed_n,
        "elapsed_ms": round(elapsed_typed_ms, 2),
        "plain_reads_cache_entries": rt_plain.last_entries,
        "property_control_cache_entries": len(reads_ctrl._cache),
        "subprocess_vmhwm_mib": (
            _measure_vmhwm_subprocess("large_typed_collections")
            if (include_subprocess_hwm and not quick)
            else None
        ),
    }

    # 7. contention (8 concurrent workers across WireServer)
    server = WireServer(auth_mode="none")
    server.register(BenchSeam, impl=BenchSeamImpl())
    req_lists = json.dumps(
        {"args": {"xs": [make_arrays(59) for _ in range(100 if quick else 500)]}},
        separators=(",", ":"),
    ).encode()
    req_orders = json.dumps(
        {
            "args": {
                "xs": [
                    {
                        "id": i,
                        "customer": "alice",
                        "amount_cents": 100,
                        "currency": "EUR",
                        "note": None,
                    }
                    for i in range(200 if quick else 2_000)
                ]
            }
        },
        separators=(",", ":"),
    ).encode()
    headers = {
        "content-type": "application/json",
        "X-Caravan-Rpc-Version": "2",
        "X-Caravan-Rpc-Interface": "BenchSeam",
    }

    def _worker(idx: int) -> float:
        t_start = time.perf_counter()
        if idx % 2 == 0:
            resp = server.handle_request(
                "POST", "/_caravan/rpc/BenchSeam/echo_lists", headers, lambda _l: (req_lists, False)
            )
        else:
            resp = server.handle_request(
                "POST",
                "/_caravan/rpc/BenchSeam/echo_orders",
                headers,
                lambda _l: (req_orders, False),
            )
        assert resp.status == 200
        return (time.perf_counter() - t_start) * 1000.0

    with _ThreadCounter() as tc:
        t0 = time.perf_counter()
        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
            latencies = list(pool.map(_worker, range(16)))
        total_ms = (time.perf_counter() - t0) * 1000.0
    # Allow daemon worker threads to finish their close message.
    deadline = time.monotonic() + 2.0
    while _surviving_worker_threads() > 0 and time.monotonic() < deadline:
        time.sleep(0.01)

    results["contention"] = {
        "workers": 8,
        "requests": len(latencies),
        "total_ms": round(total_ms, 2),
        "median_ms": round(statistics.median(latencies), 2),
        "max_ms": round(max(latencies), 2),
        "threads_started": tc.starts,
        "thread_handoffs": tc.handoffs,
        "surviving_workers": _surviving_worker_threads(),
    }
    return results


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Wire 2 Python message benchmark")
    parser.add_argument("--json", action="store_true", help="Emit JSON output")
    parser.add_argument("--quick", action="store_true", help="Run scaled-down CI sizes")
    args = parser.parse_args(argv)
    out = run_benchmarks(quick=args.quick, include_subprocess_hwm=not args.quick)
    if args.json:
        print(json.dumps(out, indent=2))
    else:
        for name, metrics in out.items():
            print(f"{name}: {json.dumps(metrics)}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
