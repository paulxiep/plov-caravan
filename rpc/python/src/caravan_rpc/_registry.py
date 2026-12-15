"""Process registries: wagon metadata and the implementations provided for them.

``@wagon`` records each interface's metadata here when the class is decorated
(its name and, for a wagon with a committed description, its version);
``provide(I, impl)`` registers the implementation. The start-up resolver
reads both as its ``registrations`` input: every known wagon with
``{interface, provided, version}``. The proxy returned by ``client(I)`` looks up the
implementation here when dispatch for ``I`` is local.

Thread-safe via a module-level lock. The registries are process-global by
design — every process builds its own.
"""

from __future__ import annotations

import threading
from collections.abc import Collection
from dataclasses import dataclass, replace
from typing import Any

from ._description import Version
from ._pinned import refuse_caller
from ._resolve import PEER_PREFIX, setting_suffix

_lock = threading.Lock()
_impls: dict[type, Any] = {}
_wagons: dict[type, WagonMeta] = {}
_generation = 0


@dataclass(frozen=True)
class WagonMeta:
    """Metadata ``@wagon`` records for one interface class.

    ``version`` is the ``M.n.p`` of the interface's committed description, or
    ``None`` for a wagon with no description. A described wagon is served and
    called under its identity ``<name>@<version>``; an undescribed one under
    its bare name.
    """

    name: str
    version: str | None = None

    @property
    def identity(self) -> str:
        """``<name>@<version>`` for a described wagon, the bare name otherwise."""
        return self.name if self.version is None else f"{self.name}@{self.version}"


def _bump() -> None:
    global _generation
    _generation += 1


def record_wagon(interface_cls: type) -> None:
    """Record ``interface_cls`` as a known wagon (called by ``@wagon``)."""
    with _lock:
        _wagons[interface_cls] = WagonMeta(interface_cls.__name__)
        _bump()


def set_version(interface_cls: type, version: str | None) -> None:
    """Give a known wagon the version of its committed description, or ``None``.

    The version follows the interface version grammar (``wire/interface.md``
    §8); anything else raises ``ValueError`` and leaves the wagon unchanged.
    Raises ``TypeError`` if ``interface_cls`` is not a known wagon.
    """
    if version is not None:
        try:
            Version.parse(version)
        except ValueError as exc:
            raise ValueError(f"{interface_cls.__name__}: version is not M.n.p: {exc}") from None
    with _lock:
        meta = _wagons.get(interface_cls)
        if meta is None:
            raise TypeError(f"{interface_cls.__name__} is not @wagon-decorated")
        _wagons[interface_cls] = replace(meta, version=version)
        _bump()


def version_of(interface_cls: type) -> str | None:
    """The version of ``interface_cls``'s description, or ``None`` when it has none."""
    with _lock:
        meta = _wagons.get(interface_cls)
    return None if meta is None else meta.version


def identity_of(interface_cls: type) -> str:
    """What ``X-Caravan-Rpc-Interface`` carries for ``interface_cls`` now.

    ``<name>@<version>`` when its registration has a version, the bare name
    otherwise (also for a class that is not a known wagon).
    """
    with _lock:
        meta = _wagons.get(interface_cls)
    return interface_cls.__name__ if meta is None else meta.identity


def known(selected: Collection[type] = ()) -> list[tuple[str, bool, str | None]]:
    """Every known wagon as ``(interface, provided, version)``.

    A name counts as provided when a class of that name has an implementation.
    ``selected`` are the classes a process was asked to serve: each one's name
    counts as provided only when that class itself has an implementation, not
    another class of the same name.
    """
    with _lock:
        provided = {cls.__name__ for cls in _impls}
        provided -= {cls.__name__ for cls in selected if cls not in _impls}
        return [(meta.name, meta.name in provided, meta.version) for meta in _wagons.values()]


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

    Raises ``TypeError``, changing nothing, if ``interface_cls`` is not a
    ``@wagon``-decorated class or is a generated caller, which can only call.
    Re-registering an interface replaces the prior impl (last-write-wins) — this
    is intentional for test isolation; production code should ``provide()`` once.
    """
    if not getattr(interface_cls, "__caravan_wagon__", False):
        raise TypeError(
            f"{interface_cls.__name__} is not @wagon-decorated; "
            "decorate the interface class with @wagon before calling provide()."
        )
    refuse_caller(interface_cls, "provide")
    with _lock:
        _impls[interface_cls] = impl
        if interface_cls not in _wagons:
            _wagons[interface_cls] = WagonMeta(interface_cls.__name__)
        _bump()


def lookup(interface_cls: type) -> Any:
    """Return the registered impl for ``interface_cls``.

    Raises ``LookupError`` if no impl is registered: an in-process call, or a
    served route, has nothing to call.
    """
    with _lock:
        try:
            return _impls[interface_cls]
        except KeyError:
            pass
    name = interface_cls.__name__
    raise LookupError(
        f"{name} has no provider in this process; provide one where {name} is declared, "
        f"or name a remote one in its {PEER_PREFIX}{setting_suffix(name)} setting."
    )


def clear() -> None:
    """Reset the implementation registry. For tests only; wagon metadata is kept."""
    with _lock:
        _impls.clear()
        _bump()
