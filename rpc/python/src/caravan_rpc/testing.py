"""Test helpers for code that uses ``caravan_rpc``."""

from __future__ import annotations

from . import _interface

__all__ = ["assert_description"]


def assert_description(interface_cls: type) -> None:
    """Assert that ``interface_cls`` agrees with its committed description.

    The comparison is the one every serving entry makes before it serves: the
    description exported from the code, in the exact byte form, against the
    bytes of the file named by ``@wagon(description=...)``. On a difference
    the ``AssertionError`` shows a unified diff of the file and the export;
    on an invalid or missing file, the reader's diagnostic.
    """
    comparison = _interface.compare(interface_cls)
    if comparison is None:
        raise AssertionError(
            f"{interface_cls.__name__} names no description: declare it with "
            '@wagon(description="<name>.interface.json")'
        )
    if comparison.code is not None:
        raise AssertionError(f"{comparison.code}: {comparison.interface}: {comparison.detail}")
