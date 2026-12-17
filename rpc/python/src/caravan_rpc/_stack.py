"""Stack room for decoding a value that nests as deep as a message may.

Decoding runs through Pydantic, which enters a recursive type once per level and
calls back into Python on the way, so a value 256 levels deep could meet the
interpreter's recursion limit, Pydantic's own count of entries (255, fewer on
some platforms) or the end of a small thread stack, sooner the deeper the
caller's own stack is. None of them is raised here, as all are process-wide or
fixed. A deeply nested value is decoded on a thread of its own instead, whose
stack starts empty; :func:`step` moves the rest of it to a further thread while
there is room left on this one.

A value that is not deep is decoded where the caller runs, as it always was.
"""

from __future__ import annotations

import contextvars
import queue
import sys
import threading
from collections.abc import Callable
from typing import Any

# Values nested no deeper than this are decoded the ordinary way.
ORDINARY_NESTING = 32

# Python frames an ordinary value may take.
_ORDINARY_FRAMES = 400

# Entries of recursive types on one thread before the value at hand moves on.
_STEPS = 16


class NoThreadError(Exception):
    """The process can start no more threads, and the work at hand needs one.

    Not a ``ValueError``, so that Pydantic passes it through a validation.
    """


class _Thread:
    """A thread that runs what one other thread hands it, until it is closed."""

    def __init__(self) -> None:
        self._calls: queue.SimpleQueue[Any] = queue.SimpleQueue()
        self._results: queue.SimpleQueue[tuple[Any, BaseException | None]] = queue.SimpleQueue()
        try:
            threading.Thread(target=self._run, name="caravan-nested-value", daemon=True).start()
        except RuntimeError as exc:
            raise NoThreadError(f"no thread can be started to decode a nested value: {exc}") from exc

    def call[T](self, fn: Callable[..., T], *args: Any) -> T:
        """``fn(*args)`` on this thread, in the caller's context variables."""
        self._calls.put((contextvars.copy_context(), fn, args))
        result, error = self._results.get()
        if error is not None:
            raise error
        return result

    def close(self) -> None:
        self._calls.put(None)

    def _run(self) -> None:
        while (call := self._calls.get()) is not None:
            context, fn, args = call
            try:
                self._results.put((context.run(fn, *args), None))
            except BaseException as exc:  # noqa: BLE001 — raised again by ``call``
                self._results.put((None, exc))
            del call, context, fn, args
        if _local.next is not None:
            _local.next.close()


class _Local(threading.local):
    # Entries so far on this thread, or None outside a deeply nested value.
    steps: int | None = None
    # Where this thread's deeply nested values move on to, once one has.
    next: _Thread | None = None


_local = _Local()


def nearly_full() -> bool:
    """Whether the caller left less room than an ordinary value may take."""
    try:
        sys._getframe(max(sys.getrecursionlimit() - _ORDINARY_FRAMES, 0))
    except ValueError:
        return False
    return True


def on_fresh_stack[T](fn: Callable[..., T], *args: Any) -> T:
    """``fn(*args)`` on a thread of its own, in this thread's context variables."""
    thread = _Thread()
    try:
        return thread.call(fn, *args)
    finally:
        thread.close()


def in_deep_value() -> bool:
    """Whether this thread is decoding a deeply nested value."""
    return _local.steps is not None


def deep[T](fn: Callable[[Any], T], value: Any) -> T:
    """``fn(value)`` for a deeply nested value, with room for all its levels."""
    return on_fresh_stack(_from_the_first_step, fn, value)


def _from_the_first_step[T](fn: Callable[[Any], T], value: Any) -> T:
    _local.steps = 0
    return fn(value)


def step[T](fn: Callable[[Any], T], value: Any, ordinary: Callable[[Any], T]) -> T:
    """``fn(value)``, one entry of a recursive type further inside a deeply nested
    value; ``ordinary(value)`` once what is left of it is not deeply nested."""
    steps = _local.steps
    if steps is None:
        return ordinary(value)
    if steps < _STEPS:
        _local.steps = steps + 1
    elif nests_more_than(value, ORDINARY_NESTING):
        if _local.next is None:
            _local.next = _Thread()
        return _local.next.call(_from_the_first_step, fn, value)
    else:
        _local.steps = None
        fn = ordinary
    try:
        return fn(value)
    finally:
        _local.steps = steps


_CONTAINERS = (dict, list, tuple)


def nests_more_than(value: Any, levels: int) -> bool:
    """Whether more than ``levels`` arrays and objects are open at once in ``value``."""
    level = [value]
    for _ in range(levels):
        level = [
            child
            for node in level
            if isinstance(node, _CONTAINERS)
            for child in (node.values() if isinstance(node, dict) else node)
            if isinstance(child, _CONTAINERS)
        ]
        if not level:
            return False
    return True
