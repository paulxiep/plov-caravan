"""Tests for the ``@wagon`` decorator (B0 step 1a).

The shape under test mirrors invoice-parse's real ``LLMExtraction`` interface:
optional dataclass arguments with ``None`` defaults, a non-trivial return type,
``from __future__ import annotations`` causing annotations to be string forms.
"""

from __future__ import annotations

import inspect
from dataclasses import dataclass

import pytest

from caravan_rpc import _registry, wagon


# ---------------------------------------------------------------------------
# Fixtures shaped like real invoice-parse types.

@dataclass
class FakeRawOcr:
    text: str = ""


@dataclass
class FakeTableExtraction:
    rows: list[list[str]] | None = None


@dataclass
class FakeInvoiceExtraction:
    vendor: str
    total: float


# ---------------------------------------------------------------------------
# Marker + identity.

def test_wagon_returns_same_class():
    @wagon
    class Greet:
        def hi(self, who: str) -> str: ...

    assert isinstance(Greet(), Greet)
    assert Greet.__name__ == "Greet"


def test_wagon_sets_marker():
    @wagon
    class Greet:
        def hi(self, who: str) -> str: ...

    assert Greet.__caravan_wagon__ is True


def test_wagon_empty_interface():
    @wagon
    class Empty:
        pass

    assert Empty.__caravan_wagon__ is True
    assert Empty.__caravan_methods__ == {}


# ---------------------------------------------------------------------------
# Real-shape: LLMExtraction.

@wagon
class LLMExtraction:
    """Mirror of invoice-parse's real interface, defined at module scope to match real use."""

    def extract(
        self,
        raw_ocr: FakeRawOcr | None = None,
        table_extraction: FakeTableExtraction | None = None,
    ) -> FakeInvoiceExtraction:
        ...


def test_real_seam_methods_captured():
    methods = LLMExtraction.__caravan_methods__
    assert set(methods) == {"extract"}


def test_real_seam_parameter_shape():
    sig = LLMExtraction.__caravan_methods__["extract"]
    assert list(sig.parameters) == ["self", "raw_ocr", "table_extraction"]
    # Real-world defaults: both args optional, default None.
    assert sig.parameters["raw_ocr"].default is None
    assert sig.parameters["table_extraction"].default is None
    # Both args are positional-or-keyword (no keyword-only marker in the real source).
    assert sig.parameters["raw_ocr"].kind is inspect.Parameter.POSITIONAL_OR_KEYWORD
    assert sig.parameters["table_extraction"].kind is inspect.Parameter.POSITIONAL_OR_KEYWORD


def test_real_seam_signature_supports_kwarg_bind():
    """The proxy at step 1d will call `sig.bind(**kwargs)` to normalize args.

    invoice-parse worker.py calls `extract(raw_ocr=..., table_extraction=...)` —
    keyword form. The captured signature must accept that.
    """
    sig = LLMExtraction.__caravan_methods__["extract"]
    raw = FakeRawOcr(text="hello")
    tab = FakeTableExtraction(rows=[["a", "b"]])

    bound = sig.bind(None, raw_ocr=raw, table_extraction=tab)  # `None` stands in for self
    bound.apply_defaults()
    assert bound.arguments["raw_ocr"] is raw
    assert bound.arguments["table_extraction"] is tab


def test_real_seam_signature_fills_defaults_on_partial_call():
    """Real call sites sometimes pass only one of the two args. Defaults must fill in."""
    sig = LLMExtraction.__caravan_methods__["extract"]
    raw = FakeRawOcr(text="only-raw")

    bound = sig.bind(None, raw_ocr=raw)
    bound.apply_defaults()
    assert bound.arguments["raw_ocr"] is raw
    assert bound.arguments["table_extraction"] is None


def test_real_seam_annotations_are_strings_under_future_annotations():
    """Sanity check: this test file uses `from __future__ import annotations`,
    so the captured signature carries string annotations, not resolved types.
    The codec at step 1c is responsible for resolution; wagon just preserves
    whatever ``inspect.signature`` returns.
    """
    sig = LLMExtraction.__caravan_methods__["extract"]
    raw_ann = sig.parameters["raw_ocr"].annotation
    # Under PEP 563 / `from __future__ import annotations`, this is a string form
    # like "FakeRawOcr | None". The exact form is Python-version-dependent but
    # always a string.
    assert isinstance(raw_ann, str)
    assert "FakeRawOcr" in raw_ann


# ---------------------------------------------------------------------------
# Underscore-prefix exclusion.

def test_wagon_excludes_underscore_methods():
    @wagon
    class WithUnderscored:
        def public(self) -> int: ...
        def _private(self) -> int: ...
        def __dunder__(self) -> int: ...

    assert set(WithUnderscored.__caravan_methods__) == {"public"}


# ---------------------------------------------------------------------------
# The calling forms.

def test_wagon_takes_the_class_by_position_by_name_or_not_at_all():
    class ByPosition:
        def run(self) -> None: ...

    class ByName:
        def run(self) -> None: ...

    class Later:
        def run(self) -> None: ...

    assert wagon(ByPosition, description=None) is ByPosition
    assert wagon(cls=ByName) is ByName
    assert wagon(cls=None, description=None)(Later) is Later
    assert {ByPosition, ByName, Later} <= set(_registry.wagon_classes())


# ---------------------------------------------------------------------------
# The retired ``local`` argument.

def test_local_false_is_retired_with_the_remedy_to_leave_it_out():
    with pytest.raises(TypeError) as raised:
        wagon(local=False)  # type: ignore[call-overload]
    assert str(raised.value) == "@wagon(local=False): the local argument is retired; leave it out."


@pytest.mark.parametrize("value", [True, "yes"], ids=["True", "another value"])
def test_any_other_local_is_retired_with_the_remedy_for_an_in_process_interface(value):
    known = _registry.wagon_classes()
    with pytest.raises(TypeError) as raised:

        @wagon(local=value)  # type: ignore[call-overload]
        class Ledger:
            def balance(self, account: str) -> int: ...

    assert str(raised.value) == (
        f"@wagon(local={value!r}): the local argument is retired, because every wagon can be called "
        "across processes. For an interface that must stay in its process, remove @wagon and use an "
        "ordinary class; to make it a wagon, give it a wire-compatible contract and write @wagon."
    )
    assert _registry.wagon_classes() == known


def test_an_unrelated_unknown_keyword_keeps_the_ordinary_error():
    with pytest.raises(TypeError, match=r"^wagon\(\) got an unexpected keyword argument 'locale'$"):
        wagon(locale=True)  # type: ignore[call-overload]


def test_a_marked_wagon_carries_no_local_attribute():
    @wagon
    class Greet:
        def hi(self, who: str) -> str: ...

    assert not hasattr(Greet, "__caravan_local__")


def test_a_plain_class_works_without_caravan():
    class Ledger:
        def balance(self, account: str) -> int:
            return 7

    assert Ledger().balance("a") == 7
    assert not hasattr(Ledger, "__caravan_wagon__")
    assert Ledger not in _registry.wagon_classes()
