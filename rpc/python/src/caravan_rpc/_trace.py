"""W3C Trace Context propagation backed by ``contextvars.ContextVar``.

Works transparently across threads and ``asyncio`` coroutines. Servers bind
inbound ``traceparent`` and ``tracestate`` headers via :func:`trace_context`;
outbound clients read :func:`current_trace_context` and forward them.
"""

from __future__ import annotations

from collections.abc import Iterator
from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass

_traceparent_var: ContextVar[str] = ContextVar("caravan_rpc_traceparent", default="")
_tracestate_var: ContextVar[str] = ContextVar("caravan_rpc_tracestate", default="")


@dataclass(frozen=True)
class TraceContext:
    """Ambient W3C Trace Context values (empty strings when absent)."""

    traceparent: str = ""
    tracestate: str = ""


def current_trace_context() -> TraceContext:
    """Return the active W3C trace context for the current thread or task."""
    return TraceContext(
        traceparent=_traceparent_var.get(),
        tracestate=_tracestate_var.get(),
    )


@contextmanager
def trace_context(traceparent: str = "", tracestate: str = "") -> Iterator[TraceContext]:
    """Bind ``traceparent`` and ``tracestate`` for the duration of the block."""
    tp_token = _traceparent_var.set(traceparent)
    ts_token = _tracestate_var.set(tracestate)
    try:
        yield TraceContext(traceparent=traceparent, tracestate=tracestate)
    finally:
        _traceparent_var.reset(tp_token)
        _tracestate_var.reset(ts_token)
