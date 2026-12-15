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
import sys
from collections.abc import Callable
from typing import TYPE_CHECKING, Any, overload

from . import _generated as _generated  # the entry check every generated caller begins with
from . import _interface, _pinned, _registry
from ._errors import (
    ContractBindingError,
    RpcAuthError,
    RpcContractError,
    RpcDeclaredError,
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


# The default of ``local``: the argument was not given.
_NOT_GIVEN: Any = object()


def _retired_local(value: object) -> str:
    """The remedy for ``@wagon(local=...)``, an argument that is retired."""
    if value is False:
        return "@wagon(local=False): the local argument is retired; leave it out."
    return (
        f"@wagon(local={value!r}): the local argument is retired, because every wagon can be called "
        "across processes. For an interface that must stay in its process, remove @wagon and use an "
        "ordinary class; to make it a wagon, give it a wire-compatible contract and write @wagon."
    )


@overload
def wagon[C: type](cls: C, *, description: str | None = None) -> C: ...


@overload
def wagon[C: type](cls: None = None, *, description: str | None = None) -> Callable[[C], C]: ...


def wagon(cls: Any = None, *, description: str | None = None, local: Any = _NOT_GIVEN) -> Any:
    """Mark a class as a seam interface: ``@wagon`` or ``@wagon(description=...)``.

    Captures public method signatures (both ``def`` and ``async def``) on the
    class for later use by the Wire 2 codec, and records the wagon's metadata
    for the start-up resolver. The class itself is returned unchanged for
    ``isinstance`` purposes. A wagon declared with it can be provided, served
    and called; the settings say which process serves it. (A caller generated
    from a description can only call.)

    ``description="<name>.interface.json"`` names the wagon's committed
    interface description (``wire/interface.md``), a path relative to the
    directory of the file that holds this marker, as loaded (the module's
    ``__file__``, else its spec's origin where that names the file, as a
    location or as the path of its standard file loader: bytecode moved after it was compiled
    finds its description beside it). The code is compared with
    it before the wagon is served or called remotely, and the wagon is served
    and called as ``<Interface>@<version>``, the version written in the file.
    """
    if local is not _NOT_GIVEN:
        raise TypeError(_retired_local(local))
    caller = sys._getframe(1)
    described = None
    if description is not None:
        # The directory of the module as loaded (the one lookup the entry check
        # uses too); the file name compiled into the code only without one.
        marker_file = _generated.loaded_file(caller.f_globals) or caller.f_code.co_filename
        described = _interface.marker_path(description, marker_file)
    # Whether the class is being declared while a generated caller's entry check
    # runs its namespace, read now: the class carries it, not its module.
    entry = _generated.entry_of(caller.f_globals)
    del caller

    def _mark(target):
        if _pinned.pin_of(target) is not None:
            target.__caravan_entry__ = entry
        target.__caravan_wagon__ = True
        target.__caravan_description__ = described
        target.__caravan_methods__ = {
            name: inspect.signature(member)
            for name, member in inspect.getmembers(target, predicate=inspect.isfunction)
            if not name.startswith("_")
        }
        _registry.record_wagon(target)
        return target

    if cls is None:
        return _mark
    return _mark(cls)


def raises[F: Callable[..., Any]](*errors: type[RpcDeclaredError]) -> Callable[[F], F]:
    """List the declared errors a ``@wagon`` method may raise: ``@raises(CardDeclined)``.

    Each is a subclass of :class:`RpcDeclaredError`. A listed error raised by
    the provider reaches a caller as that error, details included; one the
    method does not list is answered as any other undeclared exception.
    """
    for error in errors:
        if not (isinstance(error, type) and issubclass(error, RpcDeclaredError)) or error is RpcDeclaredError:
            raise TypeError(f"@raises takes subclasses of RpcDeclaredError, not {error!r}")

    def _mark(method: F) -> F:
        method.__caravan_raises__ = tuple(dict.fromkeys(errors))
        return method

    return _mark


def provide(interface_cls, impl):
    """Register ``impl`` as the provider for ``interface_cls`` in this process.

    Raises ``TypeError`` if ``interface_cls`` is not ``@wagon``-decorated, or
    is a caller generated from a description, which can only call.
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
    "raises",
    "provide",
    "client",
    "run",
    "serve",
    "ServingHandle",
    "StartupRefusal",
    "RpcError",
    "ContractBindingError",
    "RpcRemoteError",
    "RpcDeclaredError",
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
