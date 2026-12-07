"""Reference ``Conformance`` interface and implementation for the Python Wire 2 driver."""

from __future__ import annotations

import asyncio
import enum
from dataclasses import dataclass

from pydantic import BaseModel

from caravan_rpc import RpcRemoteError, client, current_trace_context, wagon


class Mode(enum.Enum):
    FAST = "fast"
    SAFE = "safe"


class EchoScalars(BaseModel):
    s: str
    n: int
    f: float
    flag: bool
    maybe: str | None


@dataclass
class EchoOptional:
    req: str
    label: str
    tag: str | None
    count: int


class BinaryRecord(BaseModel):
    name: str
    payload: bytes
    note: str | None = None


class EchoCollections(BaseModel):
    items: list[str]
    counts: dict[str, int]
    mode: Mode
    record: BinaryRecord


@dataclass
class ForwardedTrace:
    traceparent: str
    tracestate: str
    text: str


class TraceReport(BaseModel):
    traceparent: str
    tracestate: str
    forwarded: ForwardedTrace | None = None


@wagon
class Conformance:
    def ping(self) -> None: ...

    def echo_scalars(
        self,
        s: str,
        n: int,
        f: float,
        flag: bool,
        maybe: str | None,
    ) -> EchoScalars: ...

    def echo_optional(
        self,
        req: str,
        label: str = "default",
        tag: str | None = None,
        count: int = 7,
    ) -> EchoOptional: ...

    def echo_bytes(self, data: bytes) -> bytes: ...

    def echo_collections(
        self,
        items: list[str],
        counts: dict[str, int],
        mode: Mode,
        record: BinaryRecord,
    ) -> EchoCollections: ...

    def fail_logical(
        self,
        code: str,
        message: str,
        with_details: bool = False,
    ) -> str: ...

    async def async_echo(self, text: str, delay_ms: int = 0) -> str: ...

    def echo_trace(self, forward: bool = False, text: str = "") -> TraceReport: ...


class ConformanceImpl:
    """Reference Python implementation of ``Conformance`` backed by ``caravan_rpc``."""

    def __init__(
        self,
        downstream_url: str | None = None,
        shared_token: str | None = None,
    ) -> None:
        self._downstream_url = downstream_url
        self._shared_token = shared_token

    def ping(self) -> None:
        return None

    def echo_scalars(
        self,
        s: str,
        n: int,
        f: float,
        flag: bool,
        maybe: str | None,
    ) -> EchoScalars:
        return EchoScalars(s=s, n=n, f=f, flag=flag, maybe=maybe)

    def echo_optional(
        self,
        req: str,
        label: str = "default",
        tag: str | None = None,
        count: int = 7,
    ) -> EchoOptional:
        return EchoOptional(req=req, label=label, tag=tag, count=count)

    def echo_bytes(self, data: bytes) -> bytes:
        return data

    def echo_collections(
        self,
        items: list[str],
        counts: dict[str, int],
        mode: Mode,
        record: BinaryRecord,
    ) -> EchoCollections:
        return EchoCollections(items=items, counts=counts, mode=mode, record=record)

    def fail_logical(
        self,
        code: str,
        message: str,
        with_details: bool = False,
    ) -> str:
        if with_details:
            raise RpcRemoteError(
                code,
                message,
                details={"field": "amount", "retryable": False},
                has_details=True,
            )
        raise RpcRemoteError(code, message, has_details=False)

    async def async_echo(self, text: str, delay_ms: int = 0) -> str:
        if delay_ms < 0:
            raise ValueError("delay_ms must be non-negative")
        if delay_ms > 0:
            await asyncio.sleep(delay_ms / 1000.0)
        return text

    def echo_trace(self, forward: bool = False, text: str = "") -> TraceReport:
        tc = current_trace_context()
        forwarded: ForwardedTrace | None = None
        if forward:
            if not self._downstream_url:
                raise RuntimeError("downstream peer not configured")
            downstream = client(
                Conformance,
                url=self._downstream_url,
                token=self._shared_token,
            )
            sub = downstream.echo_trace(forward=False, text=text)
            forwarded = ForwardedTrace(
                traceparent=sub.traceparent,
                tracestate=sub.tracestate,
                text=text,
            )
        return TraceReport(
            traceparent=tc.traceparent,
            tracestate=tc.tracestate,
            forwarded=forwarded,
        )
