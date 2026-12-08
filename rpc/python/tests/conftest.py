"""Shared test isolation.

The SDK reads its settings once per process. Each test stands for a fresh
process, so the settings snapshot and the serving state are forgotten before
and after every test.

A process knows every ``@wagon`` it has imported, and two known wagons with one
name are a ``setting-collision``. Several test modules declare their own
``LLMExtraction``; each test therefore sees only the wagons of its own module
(plus the SDK's), as a process importing that module alone would, and wagons a
test declares inside its body are forgotten after it.
"""

from __future__ import annotations

import pytest

from caravan_rpc import _registry, _startup


def _other_test_module(owner: str, current: str) -> bool:
    return owner != current and owner.rpartition(".")[2].startswith(("test_", "conftest"))


@pytest.fixture(autouse=True)
def _fresh_startup_state(request):
    current = request.module.__name__
    with _registry._lock:
        saved = dict(_registry._wagons)
        for cls in saved:
            if _other_test_module(cls.__module__, current):
                del _registry._wagons[cls]
        _registry._bump()
    _startup._reset_for_tests()
    yield
    _startup._reset_for_tests()
    with _registry._lock:
        _registry._wagons.clear()
        _registry._wagons.update(saved)
        _registry._bump()
