"""caravan-rpc — Wire 2 runtime SDK for the Caravan application-definition compiler.

A user decorates a seam-interface class with ``@wagon``, registers a concrete
implementation via ``provide(I, impl)``, and dispatches through ``client(I)``.
Dispatch mode (inproc / http / lambda) is read from the ``CARAVAN_RPC_PEERS``
env var at process start; when the env var is unset, ``client(I).method`` is a
direct call on the registered impl with no overhead.
"""

from __future__ import annotations

import inspect

from . import _registry
from ._errors import (
    ContractBindingError,
    RpcAuthError,
    RpcContractError,
    RpcError,
    RpcRemoteError,
    RpcTransportError,
)
from ._proxy import client
from ._trace import TraceContext, current_trace_context, trace_context

__version__ = "0.1.1"


def wagon(cls):
    """Mark a class as a seam interface.

    Captures public method signatures (both ``def`` and ``async def``) on the
    class for later use by the Wire 2 codec. The class itself is returned
    unchanged for ``isinstance`` purposes; only ``__caravan_wagon__`` and
    ``__caravan_methods__`` metadata is attached.
    """
    cls.__caravan_wagon__ = True
    cls.__caravan_methods__ = {
        name: inspect.signature(member)
        for name, member in inspect.getmembers(cls, predicate=inspect.isfunction)
        if not name.startswith("_")
    }
    return cls


def provide(interface_cls, impl):
    """Register ``impl`` as the provider for ``interface_cls`` in this process.

    Raises ``TypeError`` if ``interface_cls`` is not ``@wagon``-decorated.
    """
    _registry.register(interface_cls, impl)


# Resources re-export lives after `provide` (which the resource adapters
# call internally during auto_register). E402 is suppressed because the
# load-order dependency is structural, not stylistic.
from .resources import (  # noqa: E402
    BlobStore,
    LocalFsBlobStore,
    MessageQueue,
    RabbitMQQueue,
    RedisStreamQueue,
    S3BlobStore,
    SqsQueue,
    auto_register_resources,
)

__all__ = [
    "wagon",
    "provide",
    "client",
    "RpcError",
    "ContractBindingError",
    "RpcRemoteError",
    "RpcContractError",
    "RpcAuthError",
    "RpcTransportError",
    "TraceContext",
    "current_trace_context",
    "trace_context",
    # Resource seams (Caravan-shipped; users import + call client(BlobStore) etc.).
    "BlobStore",
    "MessageQueue",
    # Concrete impls.
    "LocalFsBlobStore",
    "S3BlobStore",
    "RedisStreamQueue",
    "RabbitMQQueue",
    "SqsQueue",
    # Bootstrap helper.
    "auto_register_resources",
    "__version__",
]
