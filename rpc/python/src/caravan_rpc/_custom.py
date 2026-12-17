"""Values of a type that only Pydantic knows how to write: ``UUID``, ``datetime``,
``Path``, and any class of an author's with a core schema of its own.

Pydantic writes them as a JSON text, which is read back under the rules of
``wire/wire-v2.md`` §3. Its other way, ``dump_python(mode="json")``, hides what
breaks them: of two names written alike its dict keeps the last, and NaN is ``None``.
"""

from __future__ import annotations

from typing import Any

from pydantic import ConfigDict, TypeAdapter

from . import _jsontext

# Write NaN and the infinities as such, for the reader to refuse. A model that a
# serializer returns keeps its own setting: what it writes is its author's.
_CONFIG = ConfigDict(ser_json_inf_nan="constants")


def written(value: Any) -> _jsontext.Message:
    """``value`` as Pydantic writes it, its own code run once."""
    return _jsontext.read(TypeAdapter(type(value), config=_CONFIG).dump_json(value))
