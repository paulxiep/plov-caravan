"""Typed Wire 2 RPC error hierarchy for ``caravan_rpc``."""

from __future__ import annotations

from typing import Any


class RpcError(RuntimeError):
    """Base class for all Caravan RPC errors."""


class RpcRemoteError(RpcError):
    """Logical method failure returned on HTTP 200 with ``{"ok": false, "error": ...}``."""

    def __init__(
        self,
        code: str,
        message: str,
        *,
        details: Any = None,
        has_details: bool | None = None,
    ) -> None:
        super().__init__(f"{code}: {message}")
        self.code = code
        self.message = message
        self.details = details
        if has_details is None:
            self.has_details = details is not None
        else:
            self.has_details = has_details


class RpcContractError(RpcError):
    """Wire or interface contract failure (HTTP 400, 404, 413)."""

    def __init__(self, status: int, code: str, message: str) -> None:
        super().__init__(f"HTTP {status} ({code}): {message}" if code else f"HTTP {status}: {message}")
        self.status = status
        self.code = code
        self.message = message


class RpcAuthError(RpcContractError):
    """Authentication failure (HTTP 401 ``unauthenticated``)."""

    def __init__(
        self,
        status: int = 401,
        code: str = "unauthenticated",
        message: str = "missing or invalid bearer token",
    ) -> None:
        super().__init__(status=status, code=code, message=message)


class RpcTransportError(RpcError):
    """Network, timeout, redirect, 5xx, or malformed-envelope failure."""

    def __init__(self, message: str, *, status: int = 0, code: str = "") -> None:
        super().__init__(message)
        self.status = status
        self.code = code
        self.message = message


class BadArgumentError(ValueError):
    """Invalid RPC argument type, value, range, or encoding (maps to HTTP 400 ``bad-argument``)."""


class ContractBindingError(RpcError, TypeError):
    """Declared Python type cannot be bound to a Wire 2 contract."""
