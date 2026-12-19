"""Regression tests for deep-and-wide decoding, _Reads cache, and the message benchmark."""

from __future__ import annotations

import importlib.util
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Annotated, Any

from caravan_rpc import _stack


@dataclass
class _GenericBox[T]:
    value: T


def _load_benchmark_module() -> Any:
    bench_path = Path(__file__).resolve().parents[1] / "benchmarks" / "wire_messages.py"
    spec = importlib.util.spec_from_file_location("wire_messages_bench", bench_path)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules["wire_messages_bench"] = mod
    spec.loader.exec_module(mod)
    return mod


def test_nests_more_than_dfs_handles_wide_shallow_and_deep_chains() -> None:
    bm = _load_benchmark_module()
    wide_shallow = [[1, 2, 3] for _ in range(10_000)]
    assert not _stack.nests_more_than(wide_shallow, _stack.ORDINARY_NESTING)

    wide_deep = [bm.make_arrays(59) for _ in range(1_000)]
    assert _stack.nests_more_than(wide_deep, _stack.ORDINARY_NESTING)


def test_message_benchmark_quick_invariants() -> None:
    bm = _load_benchmark_module()
    results = bm.run_benchmarks(quick=True, include_subprocess_hwm=False)

    # Shallow and wide payloads never spawn worker threads or populate _Reads._cache.
    assert results["shallow"]["threads_started"] == 0
    assert results["shallow"]["thread_handoffs"] == 0
    assert results["shallow"]["reads_cache_entries"] == 0

    assert results["wide"]["threads_started"] == 0
    assert results["wide"]["thread_handoffs"] == 0
    assert results["wide"]["reads_cache_entries"] == 0

    # 60-deep chains fit on one fresh worker thread with zero worker-to-worker handoffs.
    assert results["both_60"]["threads_started"] == 1
    assert results["both_60"]["thread_handoffs"] == 1

    # 200-deep chains reuse bounded threads and keep handoffs minimal.
    assert 1 <= results["both_200"]["threads_started"] <= 256 // _stack._STEPS + 1

    # Large typed collections bypass _Reads._cache for plain stored attributes while
    # preserving single-observation caching for @property descriptors.
    assert results["large_typed_collections"]["plain_reads_cache_entries"] == 0
    assert results["large_typed_collections"]["property_control_cache_entries"] == 500

    # Contention leaves zero surviving worker threads.
    assert results["deep"]["surviving_workers"] == 0
    assert results["contention"]["surviving_workers"] == 0


def test_generic_dataclass_unhashable_annotated_metadata_round_trips() -> None:
    from caravan_rpc._codec import from_wire_json, to_wire_json

    for hint in (_GenericBox[int], _GenericBox[Annotated[int, {}]], _GenericBox[int]):
        decoded = from_wire_json({"value": 1}, hint)
        assert decoded == _GenericBox(1)
        assert to_wire_json(decoded, hint=hint) == {"value": 1}

    # Union branch order in generic dataclass type arguments stays distinct.
    assert to_wire_json(_GenericBox("a"), hint=_GenericBox[str | bytes]) == {"value": "a"}
    assert to_wire_json(_GenericBox(b"a"), hint=_GenericBox[bytes | str]) == {"value": "YQ=="}
