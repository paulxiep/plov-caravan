"""Typed Wire 2 RPC error hierarchy for ``caravan_rpc``."""

from __future__ import annotations

import typing
from typing import Any, ClassVar, TypeVar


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


class RpcDeclaredError[D](RpcRemoteError):
    """Base of an error a method declares, which a caller can catch by its type.

    Subclass it once per error; the class name is the error's name on the wire
    (``error.code``) and in an interface description. Parameterize it with
    the type of its details, or leave it bare for an error that has none::

        class CardDeclined(RpcDeclaredError[CardDeclinedDetails]): ...
        class LimitExceeded(RpcDeclaredError): ...

        raise CardDeclined("card declined", details=CardDeclinedDetails(...))

    A method lists what it may raise with ``@raises(...)``. The message given
    here is the wire ``message``. A declared error is a :class:`RpcRemoteError`,
    so code that catches the remote error catches it too.
    """

    details: D | None
    # The details type, or ``None`` for an error declared without details.
    __caravan_details__: ClassVar[Any] = None

    def __init_subclass__(cls, **kwargs: Any) -> None:
        super().__init_subclass__(**kwargs)
        for base in cls.__dict__.get("__orig_bases__", ()):
            if typing.get_origin(base) is RpcDeclaredError:
                (arg,) = typing.get_args(base)
                none = arg is None or arg is type(None) or isinstance(arg, TypeVar)
                cls.__caravan_details__ = None if none else arg

    def __init__(self, message: str = "", *, details: D | None = None) -> None:
        if details is not None and type(self).details_type() is None:
            raise TypeError(f"{type(self).__name__} is declared without details")
        super().__init__(type(self).__name__, message, details=details, has_details=details is not None)

    @classmethod
    def details_type(cls) -> Any:
        """The declared type of the details, or ``None`` when the error has none."""
        return cls.__caravan_details__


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

    def __init__(
        self,
        message: str,
        *,
        status: int = 0,
        code: str = "",
        display: str | None = None,
    ) -> None:
        super().__init__(display if display is not None else message)
        self.status = status
        self.code = code
        self.message = message


class BadArgumentError(ValueError):
    """Invalid RPC argument type, value, range, or encoding (maps to HTTP 400 ``bad-argument``)."""


class ContractBindingError(RpcError, TypeError):
    """Declared Python type cannot be bound to a Wire 2 contract."""
