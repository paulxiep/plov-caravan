"""caravan-rpc — Wire 2 runtime SDK for the Caravan application-definition compiler.

A user decorates a seam-interface class with ``@wagon``, registers a concrete
implementation via ``provide(I, impl)``, and dispatches through ``client(I)``.
How a process starts, serves and reaches its callees follows the start-up
contract (``wire/startup-v2.md``): the settings are read once, at the first of
``run``, ``serve``, mounting or ``client()``. With no peer configuration,
``client(I).method`` is a direct call on the registered impl with no overhead.
"""

from __future__ import annotations

import inspect
from typing import TYPE_CHECKING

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
from ._startup import ServingHandle, StartupRefusal, run
from ._trace import TraceContext, current_trace_context, trace_context

__version__ = "0.1.1"

if TYPE_CHECKING:
    # The typing view of ``caravan_rpc.serve``: the function. At run time the
    # name is the callable module of the same name (see ``__getattr__`` below).
    from ._startup import serve as serve


def wagon(cls=None, *, local: bool = False):
    """Mark a class as a seam interface: ``@wagon`` or ``@wagon(local=True)``.

    Captures public method signatures (both ``def`` and ``async def``) on the
    class for later use by the Wire 2 codec, and records the wagon's metadata
    for the start-up resolver. The class itself is returned unchanged for
    ``isinstance`` purposes.

    ``local=True`` marks a wagon that can never be split: settings that would
    send its calls over the wire, or serve it, are a start-up refusal
    (``local-only``) naming it.
    """

    def _mark(target):
        target.__caravan_wagon__ = True
        target.__caravan_local__ = bool(local)
        target.__caravan_methods__ = {
            name: inspect.signature(member)
            for name, member in inspect.getmembers(target, predicate=inspect.isfunction)
            if not name.startswith("_")
        }
        _registry.record_wagon(target, local_only=bool(local))
        return target

    if cls is None:
        return _mark
    return _mark(cls)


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


def __getattr__(name: str):
    # ``serve(*interfaces, port=None)`` serves in code. The serve command lives
    # in the module of the same name (``python -m caravan_rpc.serve``), and a
    # package attribute and a submodule cannot hold different objects under one
    # name: importing the submodule would replace the function. So the module
    # itself is made callable (``serve._ServeModule``) and is what
    # ``caravan_rpc.serve`` names. It is imported on first use, so running the
    # command with ``-m`` does not import it twice.
    if name == "serve":
        import importlib

        return importlib.import_module(".serve", __name__)
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


__all__ = [
    "wagon",
    "provide",
    "client",
    "run",
    "serve",
    "ServingHandle",
    "StartupRefusal",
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
