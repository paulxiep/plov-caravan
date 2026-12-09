"""The reader and the formatter (``wire/interface.md`` §1, §12).

``read`` takes a file's bytes and returns the description or raises one
``Diagnostic``, checking in the document's order: the bytes as a JSON text,
the byte form, the structure, the meaning. ``format`` rewrites a file whose
only faults are byte-form faults. Neither touches a file or the environment;
``load`` is the one helper that opens a file.
"""

from __future__ import annotations

import os

from ._form import check_form, normalize
from ._json import read_text
from ._meaning import check_meaning
from ._model import Description
from ._roles import Role
from ._structure import build
from ._writer import digest_of, write


def read(data: bytes) -> Description:
    """The description ``data`` states, or the ``Diagnostic`` of its first fault.

    A fault of an earlier step is always the one reported. The description's
    ``digest`` is the SHA-256 of ``data``.
    """
    if not isinstance(data, (bytes, bytearray, memoryview)):
        raise TypeError(f"read takes the file's bytes, not {type(data).__name__}")
    data = bytes(data)
    root = read_text(data)
    check_form(data, root)
    located = build(data, root)
    check_meaning(located)
    description = located.description
    description.__dict__["digest"] = digest_of(data)
    return description


def format(data: bytes) -> bytes:
    """The accepted bytes of a file whose only faults are in its byte form.

    A byte-order mark is removed; whitespace, line endings, escapes, number
    spellings, key and list order, the pairs and empty members are rewritten.
    A file that is not one JSON value, or that is wrong in structure or
    meaning, raises the ``Diagnostic`` that ``read`` would give for it. An
    accepted file is returned unchanged.
    """
    if not isinstance(data, (bytes, bytearray, memoryview)):
        raise TypeError(f"format takes the file's bytes, not {type(data).__name__}")
    data = bytes(data)
    root = normalize(read_text(data, allow_bom=True), Role.ROOT)
    located = build(data, root)
    check_meaning(located)
    return write(located.description)


def load(path: str | os.PathLike[str]) -> Description:
    """Read the description file at ``path`` (its bytes, as they are)."""
    with open(path, "rb") as handle:
        return read(handle.read())
