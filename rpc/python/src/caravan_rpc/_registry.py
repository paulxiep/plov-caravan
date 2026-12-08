"""Process registries: wagon metadata and the implementations provided for them.

``@wagon`` records each interface's metadata here when the class is decorated
(its name and whether it is marked ``local=True``); ``provide(I, impl)``
registers the implementation. The start-up resolver reads both as its
``registrations`` input: every known wagon with ``{interface, localOnly,
provided, version}``. The proxy returned by ``client(I)`` looks up the
implementation here when dispatch for ``I`` is local.

Thread-safe via a module-level lock. The registries are process-global by
design — every process builds its own.
"""

from __future__ import annotations

import threading
from dataclasses import dataclass
from typing import Any

_lock = threading.Lock()
_impls: dict[type, Any] = {}
_wagons: dict[type, WagonMeta] = {}
_generation = 0


@dataclass(frozen=True)
class WagonMeta:
    """Metadata ``@wagon`` records for one interface class."""

    name: str
    local_only: bool
    version: str | None = None


def _bump() -> None:
    global _generation
    _generation += 1


def record_wagon(interface_cls: type, *, local_only: bool) -> None:
    """Record ``interface_cls`` as a known wagon (called by ``@wagon``)."""
    with _lock:
        _wagons[interface_cls] = WagonMeta(interface_cls.__name__, local_only)
        _bump()


def is_local_only(interface_cls: type) -> bool:
    with _lock:
        meta = _wagons.get(interface_cls)
    return bool(meta and meta.local_only)


def known() -> list[tuple[str, bool, bool, str | None]]:
    """Every known wagon as ``(interface, local_only, provided, version)``."""
    with _lock:
        provided = {cls.__name__ for cls in _impls}
        return [
            (meta.name, meta.local_only, meta.name in provided, meta.version)
            for meta in _wagons.values()
        ]


def wagon_classes() -> list[type]:
    """Every class ``@wagon`` has recorded."""
    with _lock:
        return list(_wagons)


def generation() -> int:
    """A counter that changes whenever a wagon is recorded or an implementation provided."""
    with _lock:
        return _generation


def provided_class(name: str) -> type | None:
    """The interface class named ``name`` that has an implementation, if any."""
    with _lock:
        for cls in _impls:
            if cls.__name__ == name:
                return cls
    return None


def register(interface_cls: type, impl: Any) -> None:
    """Register ``impl`` as the provider for ``interface_cls``.

    Raises ``TypeError`` if ``interface_cls`` is not a ``@wagon``-decorated class.
    Re-registering an interface replaces the prior impl (last-write-wins) — this
    is intentional for test isolation; production code should ``provide()`` once.
    """
    if not getattr(interface_cls, "__caravan_wagon__", False):
        raise TypeError(
            f"{interface_cls.__name__} is not @wagon-decorated; "
            "decorate the interface class with @wagon before calling provide()."
        )
    with _lock:
        _impls[interface_cls] = impl
        if interface_cls not in _wagons:
            _wagons[interface_cls] = WagonMeta(
                interface_cls.__name__, bool(getattr(interface_cls, "__caravan_local__", False))
            )
        _bump()


def lookup(interface_cls: type) -> Any:
    """Return the registered impl for ``interface_cls``.

    Raises ``LookupError`` if no impl is registered. The proxy converts this
    into a clearer error message naming the missing interface.
    """
    with _lock:
        try:
            return _impls[interface_cls]
        except KeyError:
            raise LookupError(
                f"no impl registered for @wagon interface {interface_cls.__name__}; "
                f"call provide({interface_cls.__name__}, <impl>) at process startup."
            ) from None


def clear() -> None:
    """Reset the implementation registry. For tests only; wagon metadata is kept."""
    with _lock:
        _impls.clear()
        _bump()
