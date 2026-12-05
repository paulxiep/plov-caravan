"""Tests for the Wire 2 value codec."""

from __future__ import annotations

import collections
import dataclasses
import enum
import json
import math
from dataclasses import dataclass, field
from typing import Annotated, Any, NamedTuple, NewType, NotRequired, Required, TypedDict

import pytest
import typing_extensions
from pydantic import (
    AfterValidator,
    BaseModel,
    BeforeValidator,
    ConfigDict,
    Field,
    PlainValidator,
    RootModel,
    TypeAdapter,
    WrapValidator,
    field_validator,
    model_validator,
)
from pydantic.dataclasses import dataclass as pydantic_dataclass

from caravan_rpc import ContractBindingError, wagon
from caravan_rpc._adapters import DataclassAdapter, PydanticModelAdapter
from caravan_rpc._codec import (
    MAX_SAFE_INT,
    MIN_SAFE_INT,
    _clear_cache,
    bind_interface,
    decode_call,
    decode_return,
    encode_call,
    encode_return,
)
from caravan_rpc._errors import BadArgumentError


@dataclass
class FakeRawOcr:
    text: str = ""
    confidence: float = 0.0
    boxes: list[list[float]] = field(default_factory=list)


@dataclass
class FakeTableExtraction:
    rows: list[list[str]] | None = None
    page_index: int = 0


class FakeLineItem(BaseModel):
    description: str
    amount: float


class FakeInvoiceExtraction(BaseModel):
    vendor: str
    total: float
    line_items: list[FakeLineItem] = []


class Mode(enum.Enum):
    FAST = "fast"
    SAFE = "safe"


class BinaryRecordModel(BaseModel):
    name: str
    payload: bytes
    note: str | None = None


@dataclass
class BinaryRecordDataclass:
    name: str
    payload: bytes


class BinaryRecordTypedDict(TypedDict):
    name: str
    payload: bytes


@wagon
class LLMExtraction:
    def extract(
        self,
        raw_ocr: FakeRawOcr | None = None,
        table_extraction: FakeTableExtraction | None = None,
    ) -> FakeInvoiceExtraction: ...


@wagon
class StrictSeam:
    def scalars(
        self,
        s: str,
        n: int,
        f: float,
        flag: bool,
        maybe: str | None,
    ) -> int: ...

    def optional_args(
        self,
        req: str,
        label: str = "default",
        tag: str | None = None,
        count: int = 7,
    ) -> str: ...

    def nested_bytes(
        self,
        model: BinaryRecordModel,
        dc: BinaryRecordDataclass,
        td: BinaryRecordTypedDict,
        items: list[str],
        mode: Mode,
    ) -> BinaryRecordModel: ...


@pytest.fixture(autouse=True)
def _isolate_cache():
    _clear_cache()
    yield
    _clear_cache()


def test_encode_call_dataclass_args_to_wire2_args():
    raw = FakeRawOcr(text="invoice text", confidence=0.92, boxes=[[1.0, 2.0]])
    tab = FakeTableExtraction(rows=[["a", "b"]], page_index=1)
    envelope = encode_call(LLMExtraction, "extract", raw_ocr=raw, table_extraction=tab)

    assert set(envelope.keys()) == {"args"}
    assert set(envelope["args"]) == {"raw_ocr", "table_extraction"}
    assert envelope["args"]["raw_ocr"] == {
        "text": "invoice text",
        "confidence": 0.92,
        "boxes": [[1.0, 2.0]],
    }
    assert envelope["args"]["table_extraction"] == {
        "rows": [["a", "b"]],
        "page_index": 1,
    }


def test_encode_call_omits_unspecified_optional_defaults():
    envelope = encode_call(LLMExtraction, "extract")
    assert envelope == {"args": {}}

    raw = FakeRawOcr(text="only-raw")
    partial = encode_call(LLMExtraction, "extract", raw_ocr=raw)
    assert set(partial["args"].keys()) == {"raw_ocr"}
    assert partial["args"]["raw_ocr"]["text"] == "only-raw"


def test_encode_call_explicit_none_is_preserved():
    envelope = encode_call(LLMExtraction, "extract", raw_ocr=None)
    assert envelope == {"args": {"raw_ocr": None}}


def test_encode_call_positional_args_bound_to_named_args():
    raw = FakeRawOcr(text="positional")
    envelope = encode_call(LLMExtraction, "extract", raw)
    assert envelope == {
        "args": {"raw_ocr": {"text": "positional", "confidence": 0.0, "boxes": []}}
    }


def test_decode_call_reconstructs_dataclass_and_optional_none():
    envelope = {
        "args": {
            "raw_ocr": {"text": "decoded", "confidence": 0.5, "boxes": []},
            "table_extraction": None,
        }
    }
    kwargs = decode_call(LLMExtraction, "extract", envelope)
    assert isinstance(kwargs["raw_ocr"], FakeRawOcr)
    assert kwargs["raw_ocr"].text == "decoded"
    assert kwargs["raw_ocr"].confidence == 0.5
    assert kwargs["table_extraction"] is None


def test_full_wire_roundtrip_dataclass_args_and_pydantic_return():
    raw = FakeRawOcr(text="wire", confidence=0.7, boxes=[[0.0, 0.0], [1.0, 1.0]])
    tab = FakeTableExtraction(rows=[["x"]], page_index=3)

    encoded = encode_call(LLMExtraction, "extract", raw_ocr=raw, table_extraction=tab)
    received = json.loads(json.dumps(encoded))
    kwargs = decode_call(LLMExtraction, "extract", received)
    assert kwargs["raw_ocr"] == raw
    assert kwargs["table_extraction"] == tab

    result = FakeInvoiceExtraction(
        vendor="ACME",
        total=123.45,
        line_items=[FakeLineItem(description="widget", amount=12.34)],
    )
    encoded_ret = encode_return(LLMExtraction, "extract", result)
    decoded_ret = decode_return(LLMExtraction, "extract", json.loads(json.dumps(encoded_ret)))
    assert isinstance(decoded_ret, FakeInvoiceExtraction)
    assert decoded_ret == result


def test_nested_binary_bytes_base64_across_model_dataclass_typeddict():
    raw_bytes = b"\xff\x00\xfe\x80"
    model = BinaryRecordModel(name="m", payload=raw_bytes, note=None)
    dc = BinaryRecordDataclass(name="d", payload=raw_bytes)
    td: BinaryRecordTypedDict = {"name": "t", "payload": raw_bytes}

    env = encode_call(
        StrictSeam,
        "nested_bytes",
        model=model,
        dc=dc,
        td=td,
        items=["a", "b"],
        mode=Mode.SAFE,
    )
    assert env["args"]["model"]["payload"] == "/wD+gA=="
    assert env["args"]["dc"]["payload"] == "/wD+gA=="
    assert env["args"]["td"]["payload"] == "/wD+gA=="
    assert env["args"]["mode"] == "safe"

    decoded = decode_call(StrictSeam, "nested_bytes", json.loads(json.dumps(env)))
    assert decoded["model"] == model
    assert decoded["dc"] == dc
    assert decoded["td"] == td
    assert decoded["mode"] is Mode.SAFE


def test_strict_base64_and_null_list_element_rejections():
    base_args = {
        "model": {"name": "m", "payload": "/wD+gA==", "note": None},
        "dc": {"name": "d", "payload": "/wD+gA=="},
        "td": {"name": "t", "payload": "/wD+gA=="},
        "items": ["ok"],
        "mode": "fast",
    }
    # Unpadded base64 rejected.
    bad_unpadded = json.loads(json.dumps(base_args))
    bad_unpadded["model"]["payload"] = "aGVsbG8"
    with pytest.raises(BadArgumentError):
        decode_call(StrictSeam, "nested_bytes", {"args": bad_unpadded})

    # URL-safe base64 rejected.
    bad_urlsafe = json.loads(json.dumps(base_args))
    bad_urlsafe["dc"]["payload"] = "-_8="
    with pytest.raises(BadArgumentError):
        decode_call(StrictSeam, "nested_bytes", {"args": bad_urlsafe})

    # Null element inside list[str] rejected.
    bad_list = json.loads(json.dumps(base_args))
    bad_list["items"] = [None]
    with pytest.raises(BadArgumentError):
        decode_call(StrictSeam, "nested_bytes", {"args": bad_list})


def test_safe_int_bounds_bool_exclusion_and_large_finite_floats():
    ok_env = {
        "args": {
            "s": "hi",
            "n": MAX_SAFE_INT,
            "f": 1000000000000000000,
            "flag": True,
            "maybe": None,
        }
    }
    decoded = decode_call(StrictSeam, "scalars", ok_env)
    assert decoded["n"] == MAX_SAFE_INT
    assert decoded["f"] == 1e18

    # Integer above 2^53 - 1 rejected.
    with pytest.raises(BadArgumentError):
        decode_call(
            StrictSeam,
            "scalars",
            {"args": {"s": "hi", "n": MAX_SAFE_INT + 1, "f": 1.0, "flag": False, "maybe": None}},
        )

    # Integer below -(2^53 - 1) rejected.
    with pytest.raises(BadArgumentError):
        decode_call(
            StrictSeam,
            "scalars",
            {"args": {"s": "hi", "n": MIN_SAFE_INT - 1, "f": 1.0, "flag": False, "maybe": None}},
        )

    # Bool rejected for int parameter.
    with pytest.raises(BadArgumentError):
        decode_call(
            StrictSeam,
            "scalars",
            {"args": {"s": "hi", "n": True, "f": 1.0, "flag": False, "maybe": None}},
        )

    # Non-finite float rejected on encode and decode.
    with pytest.raises(BadArgumentError):
        encode_call(StrictSeam, "scalars", s="hi", n=1, f=math.nan, flag=False, maybe=None)


def test_optional_vs_required_nullable_semantics():
    # Missing required nullable `maybe` rejected.
    with pytest.raises(BadArgumentError, match="missing required parameter 'maybe'"):
        decode_call(StrictSeam, "scalars", {"args": {"s": "hi", "n": 1, "f": 1.0, "flag": True}})

    # Null for non-nullable optional `label` rejected.
    with pytest.raises(BadArgumentError):
        decode_call(StrictSeam, "optional_args", {"args": {"req": "x", "label": None}})

    # Unknown argument rejected.
    with pytest.raises(BadArgumentError, match="unknown parameter 'extra'"):
        decode_call(StrictSeam, "optional_args", {"args": {"req": "x", "extra": 1}})


def test_codec_rejects_non_wagon_and_unknown_method():
    class NotAnInterface:
        def method(self) -> int: ...

    with pytest.raises(TypeError, match="not @wagon-decorated"):
        encode_call(NotAnInterface, "method")

    with pytest.raises(LookupError, match="extract_typo"):
        encode_call(LLMExtraction, "extract_typo")


@wagon
class UnannotatedSeam:
    def passthrough(self, x): ...


def test_codec_unannotated_param_passes_through():
    envelope = encode_call(UnannotatedSeam, "passthrough", x={"any": "shape"})
    assert envelope == {"args": {"x": {"any": "shape"}}}
    kwargs = decode_call(UnannotatedSeam, "passthrough", envelope)
    assert kwargs == {"x": {"any": "shape"}}


class Card(BaseModel):
    title: str
    payload: bytes = b""
    hidden: str = Field(default="secret", exclude=True)


class ColoredCard(Card):
    color: str = "red"


class OptionalBytesTD(TypedDict):
    name: str
    payload: NotRequired[bytes]


class ExtBytesTD(typing_extensions.TypedDict):
    name: str
    payload: bytes
    extra_blob: typing_extensions.NotRequired[bytes]


@wagon
class ProjectionAndTypedDictSeam:
    def get_card(self) -> Card: ...

    def echo_floats(self, values: list[float]) -> float: ...

    def echo_tds(
        self,
        std_td: OptionalBytesTD,
        ext_td: ExtBytesTD,
    ) -> ExtBytesTD: ...

    def constrained(
        self,
        positive: Annotated[int, Field(ge=1)],
        blobs: list[Annotated[bytes, Field(min_length=2)]],
    ) -> int: ...

    def with_default(self, label: str = "declared") -> str: ...


def test_declared_return_type_omits_subclass_and_excluded_fields():
    sub = ColoredCard(title="ace", payload=b"\xff\x00", hidden="top-secret", color="spades")
    encoded = encode_return(ProjectionAndTypedDictSeam, "get_card", sub)
    assert encoded == {"title": "ace", "payload": "/wA="}
    assert "color" not in encoded
    assert "hidden" not in encoded

    decoded = decode_return(ProjectionAndTypedDictSeam, "get_card", encoded)
    assert type(decoded) is Card
    assert decoded.title == "ace"
    assert decoded.payload == b"\xff\x00"
    assert decoded.hidden == "secret"


def test_recursive_float_encoding_and_overflow_decoding():
    env = encode_call(ProjectionAndTypedDictSeam, "echo_floats", values=[10**18, 2])
    assert env == {"args": {"values": [1e18, 2.0]}}

    ret = encode_return(ProjectionAndTypedDictSeam, "echo_floats", 10**18)
    assert ret == 1e18

    with pytest.raises(BadArgumentError, match="overflows"):
        decode_call(ProjectionAndTypedDictSeam, "echo_floats", {"args": {"values": [10**400]}})


def test_typeddict_stdlib_notrequired_and_typing_extensions_bytes():
    raw_env = {
        "args": {
            "std_td": {"name": "s", "payload": "/wA="},
            "ext_td": {"name": "e", "payload": "/wA=", "extra_blob": "AA=="},
        }
    }
    decoded = decode_call(ProjectionAndTypedDictSeam, "echo_tds", raw_env)
    assert decoded["std_td"] == {"name": "s", "payload": b"\xff\x00"}
    assert decoded["ext_td"] == {"name": "e", "payload": b"\xff\x00", "extra_blob": b"\x00"}

    encoded = encode_return(ProjectionAndTypedDictSeam, "echo_tds", decoded["ext_td"])
    assert encoded == {"name": "e", "payload": "/wA=", "extra_blob": "AA=="}


def test_annotated_constraints_preserved_after_strict_wire_decoding():
    ok = decode_call(
        ProjectionAndTypedDictSeam,
        "constrained",
        {"args": {"positive": 1, "blobs": ["/wA="]}},
    )
    assert ok == {"positive": 1, "blobs": [b"\xff\x00"]}

    with pytest.raises(BadArgumentError):
        decode_call(
            ProjectionAndTypedDictSeam,
            "constrained",
            {"args": {"positive": 0, "blobs": ["/wA="]}},
        )

    with pytest.raises(BadArgumentError):
        decode_call(
            ProjectionAndTypedDictSeam,
            "constrained",
            {"args": {"positive": 1, "blobs": ["AA=="]}},
        )


def test_decode_call_applies_declared_interface_default():
    assert encode_call(ProjectionAndTypedDictSeam, "with_default") == {"args": {}}
    assert decode_call(ProjectionAndTypedDictSeam, "with_default", {"args": {}}) == {"label": "declared"}
    assert (
        decode_call(ProjectionAndTypedDictSeam, "with_default", {"args": {}}, apply_defaults=False) == {}
    )


class Box[T](BaseModel):
    item: T
    hidden: str = Field(default="secret", exclude=True)


class TotalFalseTD(TypedDict, total=False):
    req: Required[int]
    opt: bytes


class ExtTotalFalseTD(typing_extensions.TypedDict, total=False):
    req: typing_extensions.Required[int]
    opt: typing_extensions.NotRequired[bytes]


class MixedChildTD(OptionalBytesTD, total=False):
    extra: str
    must: Required[int]


class LeftTD(TypedDict):
    name: str


class RightTD(TypedDict):
    count: int


class OptLeftTD(TypedDict, total=False):
    name: str


class OptRightTD(TypedDict, total=False):
    count: int
    blob: bytes


def _inc(v: int) -> int:
    return v + 1


IncInt = Annotated[int, AfterValidator(_inc)]


class IncrementModel(BaseModel):
    x: IncInt
    xs: list[IncInt] = []
    maybe: IncInt | None = None


class OuterIncrementModel(BaseModel):
    inner: IncrementModel


@wagon
class GenericAndPresenceSeam:
    def echo_card_box(self, box: Box[Card]) -> Box[Card]: ...

    def echo_bytes_box(self, box: Box[bytes]) -> Box[bytes]: ...

    def echo_list_bytes_box(self, box: Box[list[bytes]]) -> Box[list[bytes]]: ...

    def echo_presence_tds(
        self,
        std_td: OptionalBytesTD,
        total_false: TotalFalseTD,
        ext_tf: ExtTotalFalseTD,
        mixed: MixedChildTD,
    ) -> TotalFalseTD: ...

    def echo_td_union(self, payload: LeftTD | RightTD) -> LeftTD | RightTD: ...

    def echo_opt_td_union(self, payload: OptLeftTD | OptRightTD) -> OptLeftTD | OptRightTD: ...

    def accept_inc_model(self, m: IncrementModel) -> IncrementModel: ...

    def accept_outer_inc(self, o: OuterIncrementModel) -> OuterIncrementModel: ...

    def accept_inc_box(self, b: Box[IncInt]) -> Box[IncInt]: ...


def test_generic_pydantic_models_omit_subclass_fields_and_decode_bytes():
    sub = ColoredCard(title="queen", payload=b"\xff\x00", hidden="top-secret", color="hearts")

    # Specialized Box[Card] and unspecialized Box(...) both project to Card.
    for boxed in (Box[Card](item=sub), Box(item=sub), Box[ColoredCard](item=sub)):
        encoded = encode_return(GenericAndPresenceSeam, "echo_card_box", boxed)
        assert encoded == {"item": {"title": "queen", "payload": "/wA="}}
        assert "color" not in encoded["item"]
        assert "hidden" not in encoded
        assert "hidden" not in encoded["item"]

        decoded = decode_return(GenericAndPresenceSeam, "echo_card_box", encoded)
        assert type(decoded.item) is Card
        assert decoded.item.title == "queen"
        assert decoded.item.payload == b"\xff\x00"

    # Box[bytes] encodes and decodes base64 (never ASCII bytes b"/wA=").
    b_env = encode_call(GenericAndPresenceSeam, "echo_bytes_box", box=Box[bytes](item=b"\xff\x00"))
    assert b_env == {"args": {"box": {"item": "/wA="}}}
    b_dec = decode_call(GenericAndPresenceSeam, "echo_bytes_box", b_env)
    assert b_dec["box"].item == b"\xff\x00"
    assert b_dec["box"].item != b"/wA="

    with pytest.raises(BadArgumentError):
        decode_call(GenericAndPresenceSeam, "echo_bytes_box", {"args": {"box": {"item": "not-b64"}}})

    # Box[list[bytes]] round-trips nested base64 cleanly.
    lb_env = encode_call(
        GenericAndPresenceSeam, "echo_list_bytes_box", box=Box[list[bytes]](item=[b"\xff\x00", b"\x01"])
    )
    assert lb_env == {"args": {"box": {"item": ["/wA=", "AQ=="]}}}
    lb_dec = decode_call(GenericAndPresenceSeam, "echo_list_bytes_box", lb_env)
    assert lb_dec["box"].item == [b"\xff\x00", b"\x01"]


def test_typeddict_presence_with_postponed_annotations():
    # Omitting NotRequired[bytes] on total=True and omitting non-required opt on total=False succeed.
    ok_env = {
        "args": {
            "std_td": {"name": "only-name"},
            "total_false": {"req": 1},
            "ext_tf": {"req": 2},
            "mixed": {"name": "m", "must": 3},
        }
    }
    decoded = decode_call(GenericAndPresenceSeam, "echo_presence_tds", ok_env)
    assert decoded["std_td"] == {"name": "only-name"}
    assert decoded["total_false"] == {"req": 1}
    assert decoded["ext_tf"] == {"req": 2}
    assert decoded["mixed"] == {"name": "m", "must": 3}

    # Omitting Required[int] on total=False TypedDict is rejected.
    bad_tf = json.loads(json.dumps(ok_env))
    bad_tf["args"]["total_false"] = {"opt": "/wA="}
    with pytest.raises(BadArgumentError, match="missing required field 'req'"):
        decode_call(GenericAndPresenceSeam, "echo_presence_tds", bad_tf)

    # Omitting typing_extensions.Required[int] on total=False TypedDict is rejected.
    bad_ext = json.loads(json.dumps(ok_env))
    bad_ext["args"]["ext_tf"] = {"opt": "/wA="}
    with pytest.raises(BadArgumentError, match="missing required field 'req'"):
        decode_call(GenericAndPresenceSeam, "echo_presence_tds", bad_ext)

    # Omitting inherited required key or child Required[int] on MixedChildTD is rejected.
    bad_mixed = json.loads(json.dumps(ok_env))
    bad_mixed["args"]["mixed"] = {"name": "m"}
    with pytest.raises(BadArgumentError, match="missing required field 'must'"):
        decode_call(GenericAndPresenceSeam, "echo_presence_tds", bad_mixed)


def test_typeddict_union_preserves_payload_on_args_and_return():
    # Required-key TypedDict union: second branch {"count": 7} must not encode as {}.
    env_r = encode_call(GenericAndPresenceSeam, "echo_td_union", payload={"count": 7})
    assert env_r == {"args": {"payload": {"count": 7}}}
    assert decode_call(GenericAndPresenceSeam, "echo_td_union", env_r) == {"payload": {"count": 7}}
    ret_r = encode_return(GenericAndPresenceSeam, "echo_td_union", {"count": 7})
    assert ret_r == {"count": 7}
    assert decode_return(GenericAndPresenceSeam, "echo_td_union", ret_r) == {"count": 7}

    env_l = encode_call(GenericAndPresenceSeam, "echo_td_union", payload={"name": "alice"})
    assert env_l == {"args": {"payload": {"name": "alice"}}}
    assert decode_call(GenericAndPresenceSeam, "echo_td_union", env_l) == {"payload": {"name": "alice"}}

    # total=False TypedDict union with bytes field selects matching branch by declared keys.
    opt_env = encode_call(
        GenericAndPresenceSeam, "echo_opt_td_union", payload={"count": 7, "blob": b"\xff\x00"}
    )
    assert opt_env == {"args": {"payload": {"count": 7, "blob": "/wA="}}}
    opt_dec = decode_call(GenericAndPresenceSeam, "echo_opt_td_union", opt_env)
    assert opt_dec == {"payload": {"count": 7, "blob": b"\xff\x00"}}
    opt_ret = encode_return(GenericAndPresenceSeam, "echo_opt_td_union", {"count": 7, "blob": b"\xff\x00"})
    assert opt_ret == {"count": 7, "blob": "/wA="}


def test_nested_annotated_after_validator_runs_once_inside_basemodel():
    direct = IncrementModel(x=4, xs=[4], maybe=4)
    assert direct.x == 5
    assert direct.xs == [5]
    assert direct.maybe == 5

    decoded = decode_call(
        GenericAndPresenceSeam,
        "accept_inc_model",
        {"args": {"m": {"x": 4, "xs": [4], "maybe": 4}}},
    )["m"]
    assert decoded.x == 5
    assert decoded.xs == [5]
    assert decoded.maybe == 5

    outer = decode_call(
        GenericAndPresenceSeam,
        "accept_outer_inc",
        {"args": {"o": {"inner": {"x": 4, "xs": [4], "maybe": 4}}}},
    )["o"]
    assert outer.inner.x == 5
    assert outer.inner.xs == [5]
    assert outer.inner.maybe == 5

    boxed = decode_call(GenericAndPresenceSeam, "accept_inc_box", {"args": {"b": {"item": 4}}})["b"]
    assert boxed.item == 5

    # Strict wire decoding still rejects stringified ints and booleans.
    with pytest.raises(BadArgumentError):
        decode_call(GenericAndPresenceSeam, "accept_inc_model", {"args": {"m": {"x": "4"}}})
    with pytest.raises(BadArgumentError):
        decode_call(GenericAndPresenceSeam, "accept_inc_model", {"args": {"m": {"x": True}}})


class StrTD(TypedDict):
    label: str


class WrapLeftTD(TypedDict):
    item: OptLeftTD | StrTD


class WrapRightTD(TypedDict):
    item: RightTD


class BumpModel(BaseModel):
    x: int

    @model_validator(mode="after")
    def bump(self) -> BumpModel:
        self.x += 1
        return self


class OuterBumpModel(BaseModel):
    inner: BumpModel


class OuterRevalidateModel(BaseModel):
    model_config = ConfigDict(revalidate_instances="always")
    inner: BumpModel


AnnotatedIncList = Annotated[list[IncInt], Field(min_length=1)]


@wagon
class ModelProjectionSeam:
    def nested_td_union(
        self, payload: WrapLeftTD | WrapRightTD
    ) -> WrapLeftTD | WrapRightTD: ...

    def card_union(self, c: Card | ColoredCard) -> Card | ColoredCard: ...

    def box_card_union(self, b: Box[Card] | Box[ColoredCard]) -> Box[Card] | Box[ColoredCard]: ...

    def annotated_inc_list(self, xs: AnnotatedIncList) -> list[int]: ...

    def nested_after_model(self, o: OuterBumpModel) -> int: ...

    def nested_revalidate_model(self, o: OuterRevalidateModel) -> int: ...

    def annotated_outer_model(
        self, o: Annotated[OuterBumpModel, AfterValidator(lambda v: v)]
    ) -> int: ...

    def any_union(self, x: int | Any) -> int | Any: ...

    def any_bytes_union(self, x: Any | bytes) -> Any | bytes: ...


def test_nested_typeddict_union_and_model_variant_preserve_declared_fields():
    # Nested TypedDict union: inner OptLeftTD | StrTD must not hijack {"item": {"count": 7}}.
    env = encode_call(ModelProjectionSeam, "nested_td_union", payload={"item": {"count": 7}})
    assert env == {"args": {"payload": {"item": {"count": 7}}}}
    assert decode_call(ModelProjectionSeam, "nested_td_union", env) == {
        "payload": {"item": {"count": 7}}
    }
    ret = encode_return(ModelProjectionSeam, "nested_td_union", {"item": {"count": 7}})
    assert ret == {"item": {"count": 7}}
    assert decode_return(ModelProjectionSeam, "nested_td_union", ret) == {"item": {"count": 7}}

    # Card | ColoredCard preserves concrete ColoredCard fields while honoring Field(exclude=True).
    sub = ColoredCard(title="ace", payload=b"\xff\x00", hidden="top-secret", color="spades")
    ret_card = encode_return(ModelProjectionSeam, "card_union", sub)
    assert ret_card == {"title": "ace", "payload": "/wA=", "color": "spades"}
    assert "hidden" not in ret_card
    dec_card = decode_return(ModelProjectionSeam, "card_union", ret_card)
    assert type(dec_card) is ColoredCard
    assert dec_card.color == "spades"
    assert dec_card.payload == b"\xff\x00"

    # Box[Card] | Box[ColoredCard] preserves color for Box(item=ColoredCard(...)).
    ret_box = encode_return(ModelProjectionSeam, "box_card_union", Box(item=sub))
    assert ret_box == {"item": {"title": "ace", "payload": "/wA=", "color": "spades"}}

    # Standalone -> Card (not a union with ColoredCard) still projects away color.
    assert encode_return(ProjectionAndTypedDictSeam, "get_card", sub) == {
        "title": "ace",
        "payload": "/wA=",
    }


def test_annotated_list_and_nested_after_model_validators_run_once():
    # 1. Annotated list with item AfterValidator matches direct TypeAdapter validation.
    assert TypeAdapter(AnnotatedIncList).validate_python([4]) == [5]
    decoded_list = decode_call(ModelProjectionSeam, "annotated_inc_list", {"args": {"xs": [4]}})["xs"]
    assert decoded_list == [5]
    with pytest.raises(BadArgumentError):
        decode_call(ModelProjectionSeam, "annotated_inc_list", {"args": {"xs": []}})
    with pytest.raises(BadArgumentError):
        decode_call(ModelProjectionSeam, "annotated_inc_list", {"args": {"xs": ["4"]}})

    # 2. Nested model with @model_validator(mode="after") matches direct validation.
    assert OuterBumpModel.model_validate({"inner": {"x": 4}}).inner.x == 5
    dec_outer = decode_call(
        ModelProjectionSeam, "nested_after_model", {"args": {"o": {"inner": {"x": 4}}}}
    )["o"]
    assert dec_outer.inner.x == 5

    # 3. Same with revalidate_instances="always" and outer Annotated wrapper.
    assert OuterRevalidateModel.model_validate({"inner": {"x": 4}}).inner.x == 5
    dec_reval = decode_call(
        ModelProjectionSeam, "nested_revalidate_model", {"args": {"o": {"inner": {"x": 4}}}}
    )["o"]
    assert dec_reval.inner.x == 5

    dec_ann_outer = decode_call(
        ModelProjectionSeam, "annotated_outer_model", {"args": {"o": {"inner": {"x": 4}}}}
    )["o"]
    assert dec_ann_outer.inner.x == 5


def test_union_with_any_falls_back_after_concrete_members():
    assert encode_call(ModelProjectionSeam, "any_union", x="hello") == {"args": {"x": "hello"}}
    assert decode_call(ModelProjectionSeam, "any_union", {"args": {"x": "hello"}}) == {"x": "hello"}
    assert encode_return(ModelProjectionSeam, "any_union", "hello") == "hello"
    assert decode_return(ModelProjectionSeam, "any_union", "hello") == "hello"
    assert encode_return(ModelProjectionSeam, "any_union", 42) == 42

    # Concrete bytes branch runs before Any fallback.
    assert encode_return(ModelProjectionSeam, "any_bytes_union", b"\xff\x00") == "/wA="
    assert decode_return(ModelProjectionSeam, "any_bytes_union", "/wA=") == b"\xff\x00"
    assert decode_return(ModelProjectionSeam, "any_bytes_union", {"k": 1}) == {"k": 1}


type Chunk = bytes
type Seq[T] = list[T]
type PosInt = Annotated[int, Field(ge=1)]
type NoteOrBytes = Annotated[str, Field(pattern="^note:")] | bytes


class NoteOrBytesModel(BaseModel):
    v: NoteOrBytes


class SubRightTD(RightTD):
    extra: str


@wagon
class NestedBytesUnionSeam:
    def echo_chunk(self, data: Chunk) -> Chunk: ...

    def echo_seq_chunk(self, items: Seq[Chunk]) -> Seq[Chunk]: ...

    def echo_box_chunk(self, box: Box[Chunk]) -> Box[Chunk]: ...

    def accept_pos_int(self, n: PosInt) -> PosInt: ...

    def echo_note_or_bytes(self, v: NoteOrBytes) -> NoteOrBytes: ...

    def echo_note_or_bytes_model(self, m: NoteOrBytesModel) -> NoteOrBytesModel: ...

    def echo_sub_right_union(self, p: RightTD | SubRightTD) -> RightTD | SubRightTD: ...


def test_pep695_type_aliases_preserve_bytes_and_constraints():
    # type Chunk = bytes decodes "/wA=" to 2 raw bytes (not b"/wA=" / "L3dBPQ==").
    dec = decode_call(NestedBytesUnionSeam, "echo_chunk", {"args": {"data": "/wA="}})
    assert dec["data"] == b"\xff\x00"
    assert encode_return(NestedBytesUnionSeam, "echo_chunk", dec["data"]) == "/wA="

    # Parameterized generic alias type Seq[T] = list[T] and Box[Chunk].
    dec_seq = decode_call(NestedBytesUnionSeam, "echo_seq_chunk", {"args": {"items": ["/wA=", "AQ=="]}})
    assert dec_seq["items"] == [b"\xff\x00", b"\x01"]
    assert encode_return(NestedBytesUnionSeam, "echo_seq_chunk", dec_seq["items"]) == ["/wA=", "AQ=="]

    dec_box = decode_call(NestedBytesUnionSeam, "echo_box_chunk", {"args": {"box": {"item": "/wA="}}})
    assert dec_box["box"].item == b"\xff\x00"
    assert encode_return(NestedBytesUnionSeam, "echo_box_chunk", dec_box["box"]) == {"item": "/wA="}

    # Aliased Annotated constraint enforces bounds and rejects strings.
    assert decode_call(NestedBytesUnionSeam, "accept_pos_int", {"args": {"n": 3}}) == {"n": 3}
    with pytest.raises(BadArgumentError):
        decode_call(NestedBytesUnionSeam, "accept_pos_int", {"args": {"n": 0}})
    with pytest.raises(BadArgumentError):
        decode_call(NestedBytesUnionSeam, "accept_pos_int", {"args": {"n": "3"}})


def test_union_fallback_decodes_original_wire_bytes_after_constraint_failure():
    # Top-level Annotated[str, Field(pattern="^note:")] | bytes.
    dec_bytes = decode_call(NestedBytesUnionSeam, "echo_note_or_bytes", {"args": {"v": "/wA="}})
    assert dec_bytes["v"] == b"\xff\x00"
    assert encode_return(NestedBytesUnionSeam, "echo_note_or_bytes", dec_bytes["v"]) == "/wA="

    dec_note = decode_call(NestedBytesUnionSeam, "echo_note_or_bytes", {"args": {"v": "note:ok"}})
    assert dec_note["v"] == "note:ok"

    with pytest.raises(BadArgumentError):
        decode_call(NestedBytesUnionSeam, "echo_note_or_bytes", {"args": {"v": "not-note-or-b64"}})

    # Nested inside BaseModel.
    dec_m = decode_call(
        NestedBytesUnionSeam, "echo_note_or_bytes_model", {"args": {"m": {"v": "/wA="}}}
    )["m"]
    assert dec_m.v == b"\xff\x00"
    assert encode_return(NestedBytesUnionSeam, "echo_note_or_bytes_model", dec_m) == {"v": "/wA="}

    dec_m_note = decode_call(
        NestedBytesUnionSeam, "echo_note_or_bytes_model", {"args": {"m": {"v": "note:hi"}}}
    )["m"]
    assert dec_m_note.v == "note:hi"

    with pytest.raises(BadArgumentError):
        decode_call(
            NestedBytesUnionSeam,
            "echo_note_or_bytes_model",
            {"args": {"m": {"v": "not-note-or-b64"}}},
        )


def test_projecting_typeddict_subtype_through_union_does_not_raise_typeerror():
    sub_val: SubRightTD = {"count": 7, "extra": "drop"}

    # Subtype of RightTD projected through LeftTD | RightTD on args and return.
    assert encode_call(GenericAndPresenceSeam, "echo_td_union", payload=sub_val) == {
        "args": {"payload": {"count": 7}}
    }
    assert encode_return(GenericAndPresenceSeam, "echo_td_union", sub_val) == {"count": 7}

    # Subtype projected through OptLeftTD | RightTD must select RightTD (not {}).
    assert encode_call(GenericAndPresenceSeam, "echo_opt_td_union", payload=sub_val) == {
        "args": {"payload": {"count": 7}}
    }
    assert encode_return(GenericAndPresenceSeam, "echo_opt_td_union", sub_val) == {"count": 7}

    # Superset dict projected through RightTD | SubRightTD selects the more specific SubRightTD.
    bigger = {"count": 7, "extra": "keep", "more": 1}
    assert encode_return(NestedBytesUnionSeam, "echo_sub_right_union", bigger) == {
        "count": 7,
        "extra": "keep",
    }


type Packet[T] = Box[T]
type NestedPacket[T] = Box[list[T]]
type DoublePacket[T] = Packet[Box[T]]


class LeftToRightNoteOrBytes(BaseModel):
    v: Annotated[str, Field(pattern="^note:")] | bytes = Field(union_mode="left_to_right")


class BatchNoteOrBytes(BaseModel):
    items: list[Annotated[str, Field(pattern="^note:")] | bytes]


_validator_call_log: list[Any] = []


def _counting_inc(v: int) -> int:
    _validator_call_log.append(("inc", v))
    return v + 1


def _counting_accept_str(v: str) -> str:
    _validator_call_log.append(("accept_str", v))
    return v


def _counting_note_only(v: str) -> str:
    _validator_call_log.append(("note_only", v))
    if not v.startswith("note:"):
        raise ValueError("must start with note:")
    return v


class CountingIntStrModel(BaseModel):
    v: Annotated[int, AfterValidator(_counting_inc)] | str


class CountingAcceptStrBytesModel(BaseModel):
    v: Annotated[str, AfterValidator(_counting_accept_str)] | bytes


class CountingNoteOnlyBytesModel(BaseModel):
    v: Annotated[str, AfterValidator(_counting_note_only)] | bytes = Field(
        union_mode="left_to_right"
    )


@wagon
class LeftToRightUnionSeam:
    def echo_ltr(self, m: LeftToRightNoteOrBytes) -> LeftToRightNoteOrBytes: ...

    def echo_batch(self, b: BatchNoteOrBytes) -> BatchNoteOrBytes: ...

    def echo_counting_int(self, m: CountingIntStrModel) -> int: ...

    def echo_counting_accept_str(self, m: CountingAcceptStrBytesModel) -> str | bytes: ...

    def echo_counting_note_only(self, m: CountingNoteOnlyBytesModel) -> str | bytes: ...

    def echo_packet_bytes(self, p: Packet[bytes]) -> Packet[bytes]: ...

    def echo_packet_card(self, p: Packet[Card]) -> Packet[Card]: ...

    def echo_nested_packet(self, p: NestedPacket[bytes]) -> NestedPacket[bytes]: ...

    def echo_double_packet(self, p: DoublePacket[bytes]) -> DoublePacket[bytes]: ...

    def due(self, deadline: int) -> int: ...

    def meta(self, method_name: str, interface_cls: str, aborted: bool = False) -> str: ...


def test_enclosing_model_preserves_union_branch_and_calls_after_validator_once():
    # "bm90ZTpvaw==" is base64 for b"note:ok". Under left_to_right, strict=True must keep bytes.
    dec = decode_call(
        LeftToRightUnionSeam, "echo_ltr", {"args": {"m": {"v": "bm90ZTpvaw=="}}}
    )["m"]
    assert type(dec.v) is bytes
    assert dec.v == b"note:ok"
    assert encode_return(LeftToRightUnionSeam, "echo_ltr", dec) == {"v": "bm90ZTpvaw=="}

    dec_note = decode_call(LeftToRightUnionSeam, "echo_ltr", {"args": {"m": {"v": "note:ok"}}})["m"]
    assert type(dec_note.v) is str
    assert dec_note.v == "note:ok"

    # 20-element list of constrained str | bytes decodes in O(N) without blowing up.
    dec_batch = decode_call(
        LeftToRightUnionSeam, "echo_batch", {"args": {"b": {"items": ["bm90ZTpvaw=="] * 20}}}
    )["b"]
    assert dec_batch.items == [b"note:ok"] * 20

    # Counting AfterValidator runs EXACTLY ONCE in all nested union shapes.
    _validator_call_log.clear()
    dec_int = decode_call(LeftToRightUnionSeam, "echo_counting_int", {"args": {"m": {"v": 4}}})["m"]
    assert dec_int.v == 5
    assert _validator_call_log == [("inc", 4)]

    _validator_call_log.clear()
    dec_acc = decode_call(
        LeftToRightUnionSeam, "echo_counting_accept_str", {"args": {"m": {"v": "/wA="}}}
    )["m"]
    assert dec_acc.v == "/wA="
    assert _validator_call_log == [("accept_str", "/wA=")]

    _validator_call_log.clear()
    dec_fb = decode_call(
        LeftToRightUnionSeam, "echo_counting_note_only", {"args": {"m": {"v": "bm90ZTpvaw=="}}}
    )["m"]
    assert type(dec_fb.v) is bytes
    assert dec_fb.v == b"note:ok"
    assert _validator_call_log == [("note_only", "bm90ZTpvaw==")]


def test_generic_alias_around_pydantic_model_preserves_bytes_and_projection():
    dec = decode_call(
        LeftToRightUnionSeam, "echo_packet_bytes", {"args": {"p": {"item": "/wA="}}}
    )["p"]
    assert type(dec.item) is bytes
    assert dec.item == b"\xff\x00"
    assert encode_return(LeftToRightUnionSeam, "echo_packet_bytes", dec) == {"item": "/wA="}

    sub = ColoredCard(title="jack", payload=b"\xff\x00", hidden="hide", color="clubs")
    enc_card = encode_return(LeftToRightUnionSeam, "echo_packet_card", Box(item=sub))
    assert enc_card == {"item": {"title": "jack", "payload": "/wA="}}
    assert "color" not in enc_card["item"]
    assert "hidden" not in enc_card["item"]

    dec_nested = decode_call(
        LeftToRightUnionSeam, "echo_nested_packet", {"args": {"p": {"item": ["/wA=", "AQ=="]}}}
    )["p"]
    assert dec_nested.item == [b"\xff\x00", b"\x01"]

    dec_double = decode_call(
        LeftToRightUnionSeam, "echo_double_packet", {"args": {"p": {"item": {"item": "/wA="}}}}
    )["p"]
    assert dec_double.item.item == b"\xff\x00"


def test_encode_call_allows_rpc_keywords_matching_sdk_parameter_names():
    assert encode_call(LeftToRightUnionSeam, "due", deadline=7) == {"args": {"deadline": 7}}
    assert encode_call(
        LeftToRightUnionSeam, "meta", method_name="count", interface_cls="X", aborted=False
    ) == {"args": {"method_name": "count", "interface_cls": "X", "aborted": False}}


type CustomNoteOrBytes = Annotated[str, AfterValidator(_counting_note_only)] | bytes
type TwoPatternStrOrBytes = (
    Annotated[str, Field(pattern="^note:")]
    | Annotated[str, Field(pattern="^[A-Z]{4}$")]
    | bytes
)


def _four_caps_only(v: str) -> str:
    _validator_call_log.append(("four_caps", v))
    if len(v) != 4 or not v.isupper():
        raise ValueError("must be 4 uppercase letters")
    return v


type TwoValidatorStrOrBytes = (
    Annotated[str, AfterValidator(_counting_note_only)]
    | Annotated[str, AfterValidator(_four_caps_only)]
    | bytes
)


def _audit_label(v: str) -> str:
    _validator_call_log.append(("label", v))
    return v


class CustomBatchModel(BaseModel):
    items: list[CustomNoteOrBytes]


class TwoPatternModel(BaseModel):
    v: TwoPatternStrOrBytes


class TwoValidatorModel(BaseModel):
    v: TwoValidatorStrOrBytes


class AuditedSiblingModel(BaseModel):
    label: Annotated[str, AfterValidator(_audit_label)]
    payload: CustomNoteOrBytes


@dataclass
class ValidatedBytesDC:
    n: Annotated[int, AfterValidator(_counting_inc)]
    data: bytes


class OuterWithValidatedDC(BaseModel):
    dc: ValidatedBytesDC


@pydantic_dataclass
class PydanticValidatedBytesDC:
    n: Annotated[int, AfterValidator(_counting_inc)]
    data: bytes


class OuterWithPydanticDC(BaseModel):
    dc: PydanticValidatedBytesDC


class RecursiveBytesNode(BaseModel):
    data: bytes
    child: RecursiveBytesNode | None = None


RecursiveBytesNode.model_rebuild()


class ValidateDefaultBytesModel(BaseModel):
    model_config = ConfigDict(validate_default=True)
    data: bytes = b"\xff\x00"
    n: Annotated[int, AfterValidator(_counting_inc)] = 4


@wagon
class BatchAndAuditUnionSeam:
    def echo_custom_batch(self, items: list[CustomNoteOrBytes]) -> list[CustomNoteOrBytes]: ...

    def echo_custom_batch_model(self, m: CustomBatchModel) -> CustomBatchModel: ...

    def echo_two_pat(self, v: TwoPatternStrOrBytes) -> TwoPatternStrOrBytes: ...

    def echo_two_pat_model(self, m: TwoPatternModel) -> TwoPatternModel: ...

    def echo_two_val(self, v: TwoValidatorStrOrBytes) -> TwoValidatorStrOrBytes: ...

    def echo_two_val_model(self, m: TwoValidatorModel) -> TwoValidatorModel: ...

    def echo_audited_sibling(self, m: AuditedSiblingModel) -> AuditedSiblingModel: ...

    def echo_validated_dc(self, dc: ValidatedBytesDC) -> ValidatedBytesDC: ...

    def echo_outer_validated_dc(self, o: OuterWithValidatedDC) -> OuterWithValidatedDC: ...

    def echo_pydantic_dc(self, dc: PydanticValidatedBytesDC) -> PydanticValidatedBytesDC: ...

    def echo_outer_pydantic_dc(self, o: OuterWithPydanticDC) -> OuterWithPydanticDC: ...

    def echo_recursive_node(self, node: RecursiveBytesNode) -> RecursiveBytesNode: ...

    def echo_validate_default_model(
        self, m: ValidateDefaultBytesModel
    ) -> ValidateDefaultBytesModel: ...


def test_custom_validated_batch_scales_past_seven_items():
    for count in (7, 20):
        _validator_call_log.clear()
        dec = decode_call(
            BatchAndAuditUnionSeam, "echo_custom_batch", {"args": {"items": ["/wA="] * count}}
        )["items"]
        assert dec == [b"\xff\x00"] * count
        assert len(_validator_call_log) == count

    _validator_call_log.clear()
    mixed = ["note:ok", "/wA=", "note:two", "/wA=", "/wA=", "/wA=", "/wA=", "/wA="]
    dec_m = decode_call(
        BatchAndAuditUnionSeam, "echo_custom_batch_model", {"args": {"m": {"items": mixed}}}
    )["m"]
    assert dec_m.items == ["note:ok", b"\xff\x00", "note:two", b"\xff\x00", b"\xff\x00", b"\xff\x00", b"\xff\x00", b"\xff\x00"]
    assert len(_validator_call_log) == len(mixed)


def test_nested_multi_string_union_does_not_turn_matching_text_into_bytes():
    # "ABCD" is valid base64 (b"\x00\x10\x83") AND matches the second string branch.
    for seam_method, arg_name, extract in (
        ("echo_two_pat", "v", lambda d: d["v"]),
        ("echo_two_pat_model", "m", lambda d: d["m"].v),
        ("echo_two_val", "v", lambda d: d["v"]),
        ("echo_two_val_model", "m", lambda d: d["m"].v),
    ):
        payload = {"v": "ABCD"} if arg_name == "m" else "ABCD"
        got = extract(decode_call(BatchAndAuditUnionSeam, seam_method, {"args": {arg_name: payload}}))
        assert type(got) is str
        assert got == "ABCD"

        b_payload = {"v": "/wA="} if arg_name == "m" else "/wA="
        got_b = extract(decode_call(BatchAndAuditUnionSeam, seam_method, {"args": {arg_name: b_payload}}))
        assert type(got_b) is bytes
        assert got_b == b"\xff\x00"


def test_sibling_field_validator_runs_once_when_union_field_falls_back_to_bytes():
    _validator_call_log.clear()
    dec = decode_call(
        BatchAndAuditUnionSeam,
        "echo_audited_sibling",
        {"args": {"m": {"label": "blue", "payload": "/wA="}}},
    )["m"]
    assert dec.label == "blue"
    assert dec.payload == b"\xff\x00"
    assert [entry for entry in _validator_call_log if entry[0] == "label"] == [("label", "blue")]
    assert [entry for entry in _validator_call_log if entry[0] == "note_only"] == [
        ("note_only", "/wA=")
    ]


def test_stdlib_dataclass_with_validator_and_bytes_works_directly_and_in_model():
    _validator_call_log.clear()
    dec_direct = decode_call(
        BatchAndAuditUnionSeam, "echo_validated_dc", {"args": {"dc": {"n": 4, "data": "/wA="}}}
    )["dc"]
    assert type(dec_direct) is ValidatedBytesDC
    assert dec_direct.n == 5
    assert dec_direct.data == b"\xff\x00"
    assert _validator_call_log == [("inc", 4)]

    _validator_call_log.clear()
    dec_nested = decode_call(
        BatchAndAuditUnionSeam,
        "echo_outer_validated_dc",
        {"args": {"o": {"dc": {"n": 4, "data": "/wA="}}}},
    )["o"]
    assert type(dec_nested) is OuterWithValidatedDC
    assert type(dec_nested.dc) is ValidatedBytesDC
    assert dec_nested.dc.n == 5
    assert dec_nested.dc.data == b"\xff\x00"
    assert _validator_call_log == [("inc", 4)]

    with pytest.raises(BadArgumentError):
        decode_call(
            BatchAndAuditUnionSeam, "echo_validated_dc", {"args": {"dc": {"n": "4", "data": "/wA="}}}
        )
    with pytest.raises(BadArgumentError):
        decode_call(
            BatchAndAuditUnionSeam,
            "echo_validated_dc",
            {"args": {"dc": {"n": 4, "data": "/wA=", "extra": 1}}},
        )


def test_pydantic_dataclass_recursive_model_and_validate_default_bytes():
    # Pydantic dataclass with validator + bytes works directly and inside BaseModel.
    _validator_call_log.clear()
    dec_pdc = decode_call(
        BatchAndAuditUnionSeam, "echo_pydantic_dc", {"args": {"dc": {"n": 4, "data": "/wA="}}}
    )["dc"]
    assert type(dec_pdc) is PydanticValidatedBytesDC
    assert dec_pdc.n == 5
    assert dec_pdc.data == b"\xff\x00"
    assert _validator_call_log == [("inc", 4)]

    _validator_call_log.clear()
    dec_outer_pdc = decode_call(
        BatchAndAuditUnionSeam,
        "echo_outer_pydantic_dc",
        {"args": {"o": {"dc": {"n": 4, "data": "/wA="}}}},
    )["o"]
    assert type(dec_outer_pdc.dc) is PydanticValidatedBytesDC
    assert dec_outer_pdc.dc.n == 5
    assert dec_outer_pdc.dc.data == b"\xff\x00"
    assert _validator_call_log == [("inc", 4)]

    # Recursive BaseModel hoists ref onto before-validator wrapper and decodes nested bytes.
    dec_node = decode_call(
        BatchAndAuditUnionSeam,
        "echo_recursive_node",
        {"args": {"node": {"data": "/wA=", "child": {"data": "AQ=="}}}},
    )["node"]
    assert dec_node.data == b"\xff\x00"
    assert dec_node.child is not None
    assert dec_node.child.data == b"\x01"
    assert dec_node.child.child is None

    with pytest.raises(BadArgumentError):
        decode_call(
            BatchAndAuditUnionSeam,
            "echo_recursive_node",
            {"args": {"node": {"data": "/wA=", "child": {"data": "not-b64"}}}},
        )

    # validate_default=True validates Python bytes/int defaults once while rejecting raw wire bytes.
    _validator_call_log.clear()
    dec_def = decode_call(
        BatchAndAuditUnionSeam, "echo_validate_default_model", {"args": {"m": {}}}
    )["m"]
    assert dec_def.data == b"\xff\x00"
    assert dec_def.n == 5
    assert _validator_call_log == [("inc", 4)]

    _validator_call_log.clear()
    dec_wire = decode_call(
        BatchAndAuditUnionSeam,
        "echo_validate_default_model",
        {"args": {"m": {"data": "AQ==", "n": 10}}},
    )["m"]
    assert dec_wire.data == b"\x01"
    assert dec_wire.n == 11
    assert _validator_call_log == [("inc", 10)]

    with pytest.raises(BadArgumentError):
        decode_call(
            BatchAndAuditUnionSeam,
            "echo_validate_default_model",
            {"args": {"m": {"data": b"raw"}}},
        )


_before_validator_events: list[tuple[str, str, Any]] = []


def _check_before_int(v: Any) -> Any:
    _before_validator_events.append(("before_int", type(v).__name__, v))
    return int(v)


def _check_before_bytes(v: Any) -> Any:
    _before_validator_events.append(("before_bytes", type(v).__name__, v))
    assert type(v) is bytes
    return v


def _check_wrap_bytes(v: Any, handler: Any) -> Any:
    _before_validator_events.append(("wrap_bytes", type(v).__name__, v))
    assert type(v) is bytes
    return handler(v)


class BeforeValidatedModel(BaseModel):
    n: int
    b: bytes

    @field_validator("b", mode="before")
    @classmethod
    def check_b(cls, v: Any) -> Any:
        _before_validator_events.append(("field_before_b", type(v).__name__, v))
        assert type(v) is bytes
        return v

    @model_validator(mode="before")
    @classmethod
    def check_model(cls, data: Any) -> Any:
        _before_validator_events.append(("model_before", type(data).__name__, data))
        assert isinstance(data, dict)
        if "b" in data:
            assert type(data["b"]) is bytes
        if "n" in data:
            assert type(data["n"]) is int
        return data


class BytesNamedTuple(NamedTuple):
    payload: bytes
    count: int


class ExtraAllowBytesModel(BaseModel):
    model_config = ConfigDict(extra="allow")
    payload: bytes


@wagon
class UnionCacheAndCollectionSeam:
    def str_first(self, v: str | bytes) -> str | bytes: ...

    def bytes_first(self, v: bytes | str) -> bytes | str: ...

    def list_str_first(self, xs: list[str | bytes]) -> list[str | bytes]: ...

    def list_bytes_first(self, xs: list[bytes | str]) -> list[bytes | str]: ...

    def before_int(self, n: Annotated[int, BeforeValidator(_check_before_int)]) -> int: ...

    def before_int_ge(
        self, n: Annotated[int, Field(ge=10), BeforeValidator(lambda v: v + 5)]
    ) -> int: ...

    def plain_int(self, n: Annotated[int, PlainValidator(int)]) -> int: ...

    def before_int_or_str(
        self, v: Annotated[int, BeforeValidator(_check_before_int)] | str
    ) -> int | str: ...

    def before_bytes(
        self, b: Annotated[bytes, BeforeValidator(_check_before_bytes)]
    ) -> bytes: ...

    def wrap_bytes(self, b: Annotated[bytes, WrapValidator(_check_wrap_bytes)]) -> bytes: ...

    def before_model(self, m: BeforeValidatedModel) -> BeforeValidatedModel: ...

    def echo_root_bytes_list(
        self, r: RootModel[list[bytes]]
    ) -> RootModel[list[bytes]]: ...

    def echo_set_bytes(self, s: set[bytes]) -> set[bytes]: ...

    def echo_frozenset_bytes(self, s: frozenset[bytes]) -> frozenset[bytes]: ...

    def echo_deque_bytes(
        self, d: collections.deque[bytes]
    ) -> collections.deque[bytes]: ...

    def echo_named_tuple(self, p: BytesNamedTuple) -> BytesNamedTuple: ...

    def echo_extra_allow(self, m: ExtraAllowBytesModel) -> ExtraAllowBytesModel: ...


def test_union_decoding_is_independent_of_validator_cache_order():
    # Order A: str | bytes first, then bytes | str, then str | bytes again.
    _clear_cache()
    assert decode_call(UnionCacheAndCollectionSeam, "str_first", {"args": {"v": "YWJj"}})["v"] == "YWJj"
    assert decode_call(UnionCacheAndCollectionSeam, "bytes_first", {"args": {"v": "YWJj"}})["v"] == b"abc"
    assert decode_call(UnionCacheAndCollectionSeam, "str_first", {"args": {"v": "YWJj"}})["v"] == "YWJj"
    assert decode_call(UnionCacheAndCollectionSeam, "list_str_first", {"args": {"xs": ["YWJj"]}})["xs"] == [
        "YWJj"
    ]
    assert decode_call(UnionCacheAndCollectionSeam, "list_bytes_first", {"args": {"xs": ["YWJj"]}})["xs"] == [
        b"abc"
    ]

    # Order B: bytes | str first, then str | bytes, then bytes | str again.
    _clear_cache()
    assert decode_call(UnionCacheAndCollectionSeam, "bytes_first", {"args": {"v": "YWJj"}})["v"] == b"abc"
    assert decode_call(UnionCacheAndCollectionSeam, "str_first", {"args": {"v": "YWJj"}})["v"] == "YWJj"
    assert decode_call(UnionCacheAndCollectionSeam, "bytes_first", {"args": {"v": "YWJj"}})["v"] == b"abc"
    assert decode_call(UnionCacheAndCollectionSeam, "list_bytes_first", {"args": {"xs": ["YWJj"]}})["xs"] == [
        b"abc"
    ]
    assert decode_call(UnionCacheAndCollectionSeam, "list_str_first", {"args": {"xs": ["YWJj"]}})["xs"] == [
        "YWJj"
    ]


def test_wire_type_checks_and_bytes_decode_run_before_application_validators():
    # Annotated[int, BeforeValidator(int)] rejects JSON string "7" and bool True.
    _before_validator_events.clear()
    with pytest.raises(BadArgumentError):
        decode_call(UnionCacheAndCollectionSeam, "before_int", {"args": {"n": "7"}})
    assert _before_validator_events == []

    with pytest.raises(BadArgumentError):
        decode_call(UnionCacheAndCollectionSeam, "before_int", {"args": {"n": True}})
    assert _before_validator_events == []

    # Valid JSON integer 7 reaches the application validator as int.
    assert decode_call(UnionCacheAndCollectionSeam, "before_int", {"args": {"n": 7}}) == {"n": 7}
    assert _before_validator_events == [("before_int", "int", 7)]

    # BeforeValidator can transform a valid wire int before Pydantic ge=10 runs.
    assert decode_call(UnionCacheAndCollectionSeam, "before_int_ge", {"args": {"n": 7}}) == {"n": 12}
    with pytest.raises(BadArgumentError):
        decode_call(UnionCacheAndCollectionSeam, "before_int_ge", {"args": {"n": "7"}})
    with pytest.raises(BadArgumentError):
        decode_call(UnionCacheAndCollectionSeam, "before_int_ge", {"args": {"n": 4}})

    # PlainValidator(int) also cannot bypass Wire 2 type checks.
    assert decode_call(UnionCacheAndCollectionSeam, "plain_int", {"args": {"n": 7}}) == {"n": 7}
    with pytest.raises(BadArgumentError):
        decode_call(UnionCacheAndCollectionSeam, "plain_int", {"args": {"n": "7"}})

    # In a union, "7" fails int branch pre-check and matches str branch.
    _before_validator_events.clear()
    assert decode_call(UnionCacheAndCollectionSeam, "before_int_or_str", {"args": {"v": "7"}}) == {"v": "7"}
    assert _before_validator_events == []
    assert decode_call(UnionCacheAndCollectionSeam, "before_int_or_str", {"args": {"v": 7}}) == {"v": 7}
    assert _before_validator_events == [("before_int", "int", 7)]

    # Bytes BeforeValidator and WrapValidator receive decoded bytes (not base64 text).
    _before_validator_events.clear()
    assert decode_call(UnionCacheAndCollectionSeam, "before_bytes", {"args": {"b": "/wA="}}) == {
        "b": b"\xff\x00"
    }
    assert _before_validator_events == [("before_bytes", "bytes", b"\xff\x00")]
    with pytest.raises(BadArgumentError):
        decode_call(UnionCacheAndCollectionSeam, "before_bytes", {"args": {"b": "not-b64"}})

    _before_validator_events.clear()
    assert decode_call(UnionCacheAndCollectionSeam, "wrap_bytes", {"args": {"b": "/wA="}}) == {
        "b": b"\xff\x00"
    }
    assert _before_validator_events == [("wrap_bytes", "bytes", b"\xff\x00")]

    # Model-level and field-level mode="before" validators see wire-checked ints and decoded bytes.
    _before_validator_events.clear()
    with pytest.raises(BadArgumentError):
        decode_call(
            UnionCacheAndCollectionSeam, "before_model", {"args": {"m": {"n": "7", "b": "/wA="}}}
        )
    assert _before_validator_events == []

    dec_m = decode_call(
        UnionCacheAndCollectionSeam, "before_model", {"args": {"m": {"n": 7, "b": "/wA="}}}
    )["m"]
    assert [ev[0] for ev in _before_validator_events] == ["model_before", "field_before_b"]
    assert type(dec_m) is BeforeValidatedModel
    assert dec_m.n == 7
    assert dec_m.b == b"\xff\x00"


def test_rootmodel_collections_namedtuple_and_extra_allow_roundtrip_wire_shape():
    # RootModel[list[bytes]] encodes/decodes as JSON array (never {"root": [...]}).
    root_val = RootModel[list[bytes]]([b"\xff\x00", b"\x01"])
    enc_root_call = encode_call(UnionCacheAndCollectionSeam, "echo_root_bytes_list", r=root_val)
    assert enc_root_call == {"args": {"r": ["/wA=", "AQ=="]}}
    dec_root_call = decode_call(UnionCacheAndCollectionSeam, "echo_root_bytes_list", enc_root_call)["r"]
    assert dec_root_call == root_val
    enc_root_ret = encode_return(UnionCacheAndCollectionSeam, "echo_root_bytes_list", dec_root_call)
    assert enc_root_ret == ["/wA=", "AQ=="]
    assert decode_return(UnionCacheAndCollectionSeam, "echo_root_bytes_list", enc_root_ret) == root_val

    # set[bytes] with non-UTF-8 bytes encodes/decodes as JSON array of base64 strings.
    enc_set = encode_return(UnionCacheAndCollectionSeam, "echo_set_bytes", {b"\xff\x00"})
    assert enc_set == ["/wA="]
    assert decode_return(UnionCacheAndCollectionSeam, "echo_set_bytes", enc_set) == {b"\xff\x00"}
    assert encode_call(UnionCacheAndCollectionSeam, "echo_set_bytes", s={b"\xff\x00"}) == {
        "args": {"s": ["/wA="]}
    }

    # frozenset[bytes] round-trips non-UTF-8 bytes cleanly.
    enc_fset = encode_return(UnionCacheAndCollectionSeam, "echo_frozenset_bytes", frozenset({b"\xff\x00"}))
    assert enc_fset == ["/wA="]
    assert decode_return(UnionCacheAndCollectionSeam, "echo_frozenset_bytes", enc_fset) == frozenset(
        {b"\xff\x00"}
    )

    # collections.deque[bytes] preserves order and non-UTF-8 bytes in both directions.
    dq = collections.deque([b"\xff\x00", b"\x01"])
    enc_dq_call = encode_call(UnionCacheAndCollectionSeam, "echo_deque_bytes", d=dq)
    assert enc_dq_call == {"args": {"d": ["/wA=", "AQ=="]}}
    dec_dq = decode_call(UnionCacheAndCollectionSeam, "echo_deque_bytes", enc_dq_call)["d"]
    assert type(dec_dq) is collections.deque
    assert dec_dq == dq
    assert encode_return(UnionCacheAndCollectionSeam, "echo_deque_bytes", dec_dq) == ["/wA=", "AQ=="]

    # NamedTuple round-trips as JSON array.
    nt = BytesNamedTuple(payload=b"\xff\x00", count=7)
    enc_nt = encode_return(UnionCacheAndCollectionSeam, "echo_named_tuple", nt)
    assert enc_nt == ["/wA=", 7]
    assert decode_return(UnionCacheAndCollectionSeam, "echo_named_tuple", enc_nt) == nt

    # BaseModel with local extra="allow" is a closed Wire 2 struct:
    # undeclared input keys are rejected, and local extras never cross the wire.
    with pytest.raises(BadArgumentError):
        decode_call(
            UnionCacheAndCollectionSeam,
            "echo_extra_allow",
            {"args": {"m": {"payload": "/wA=", "note": "rejected"}}},
        )
    dec_extra = decode_call(
        UnionCacheAndCollectionSeam,
        "echo_extra_allow",
        {"args": {"m": {"payload": "/wA="}}},
    )["m"]
    assert dec_extra.payload == b"\xff\x00"
    dec_extra.local_note = "server-only"
    assert dec_extra.model_extra == {"local_note": "server-only"}
    assert encode_return(UnionCacheAndCollectionSeam, "echo_extra_allow", dec_extra) == {
        "payload": "/wA=",
    }
    fresh_extra = ExtraAllowBytesModel(payload=b"\xff\x00", local_note="fresh-local")
    assert encode_call(UnionCacheAndCollectionSeam, "echo_extra_allow", m=fresh_extra) == {
        "args": {"m": {"payload": "/wA="}}
    }
    assert encode_return(UnionCacheAndCollectionSeam, "echo_extra_allow", fresh_extra) == {
        "payload": "/wA=",
    }


class PublicRecord(BaseModel):
    label: str


class SecretRecord(PublicRecord):
    extra_field: str = "hidden"


PublicView = NewType("PublicView", PublicRecord)
NestedPublicView = NewType("NestedPublicView", PublicView)


class IdentityBeforeUnionModel(BaseModel):
    v: CustomNoteOrBytes

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class CustomInitIncModel(BaseModel):
    x: Annotated[int, AfterValidator(_counting_inc)]

    def __init__(self, **data: Any) -> None:
        super().__init__(**data)


class PriorityIntEnum(enum.IntEnum):
    LOW = 1
    HIGH = 2


class StatusStrEnum(enum.StrEnum):
    OK = "ok"
    FAIL = "fail"


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class ExtraAllowPydanticDC:
    n: int


@wagon
class NewTypeEnumAndInitSeam:
    def get_public_view(self) -> PublicView: ...

    def get_nested_public_views(self) -> list[NestedPublicView]: ...

    def echo_identity_before_union(
        self, m: IdentityBeforeUnionModel
    ) -> IdentityBeforeUnionModel: ...

    def echo_custom_init(self, m: CustomInitIncModel) -> int: ...

    def echo_priority(self, p: PriorityIntEnum) -> PriorityIntEnum: ...

    def echo_status(self, s: StatusStrEnum) -> StatusStrEnum: ...

    def echo_extra_dc(self, d: ExtraAllowPydanticDC) -> ExtraAllowPydanticDC: ...


def test_newtype_encodes_against_declared_supertype_omitting_subclass_fields():
    sub = SecretRecord(label="visible", extra_field="leak")
    encoded = encode_return(NewTypeEnumAndInitSeam, "get_public_view", sub)
    assert encoded == {"label": "visible"}
    assert "extra_field" not in encoded

    encoded_list = encode_return(NewTypeEnumAndInitSeam, "get_nested_public_views", [sub])
    assert encoded_list == [{"label": "visible"}]


def test_identity_before_model_validator_preserves_union_bytes_fallback():
    _validator_call_log.clear()
    dec_bytes = decode_call(
        NewTypeEnumAndInitSeam,
        "echo_identity_before_union",
        {"args": {"m": {"v": "/wA="}}},
    )["m"]
    assert type(dec_bytes.v) is bytes
    assert dec_bytes.v == b"\xff\x00"
    assert _validator_call_log == [("note_only", "/wA=")]
    assert encode_return(NewTypeEnumAndInitSeam, "echo_identity_before_union", dec_bytes) == {
        "v": "/wA="
    }

    _validator_call_log.clear()
    dec_str = decode_call(
        NewTypeEnumAndInitSeam,
        "echo_identity_before_union",
        {"args": {"m": {"v": "note:ok"}}},
    )["m"]
    assert type(dec_str.v) is str
    assert dec_str.v == "note:ok"
    assert _validator_call_log == [("note_only", "note:ok")]

    with pytest.raises(BadArgumentError):
        decode_call(
            NewTypeEnumAndInitSeam,
            "echo_identity_before_union",
            {"args": {"m": {"v": "not-note-or-b64"}}},
        )


def test_custom_model_init_runs_field_validation_once():
    _validator_call_log.clear()
    dec = decode_call(NewTypeEnumAndInitSeam, "echo_custom_init", {"args": {"m": {"x": 4}}})["m"]
    assert type(dec) is CustomInitIncModel
    assert dec.x == 5
    assert _validator_call_log == [("inc", 4)]


def test_wire2_enforces_string_representation_for_intenum_and_strenum():
    # IntEnum rejects JSON integer 1 and accepts/emits declared string member name "LOW".
    with pytest.raises(BadArgumentError):
        decode_call(NewTypeEnumAndInitSeam, "echo_priority", {"args": {"p": 1}})
    with pytest.raises(BadArgumentError):
        decode_call(NewTypeEnumAndInitSeam, "echo_priority", {"args": {"p": "1"}})
    assert decode_call(NewTypeEnumAndInitSeam, "echo_priority", {"args": {"p": "LOW"}}) == {
        "p": PriorityIntEnum.LOW
    }
    assert encode_return(NewTypeEnumAndInitSeam, "echo_priority", PriorityIntEnum.LOW) == "LOW"
    assert encode_call(NewTypeEnumAndInitSeam, "echo_priority", p=PriorityIntEnum.HIGH) == {
        "args": {"p": "HIGH"}
    }

    # StrEnum uses its declared string value.
    assert decode_call(NewTypeEnumAndInitSeam, "echo_status", {"args": {"s": "ok"}}) == {
        "s": StatusStrEnum.OK
    }
    assert encode_return(NewTypeEnumAndInitSeam, "echo_status", StatusStrEnum.OK) == "ok"


def test_pydantic_dataclass_extra_allow_is_closed_on_wire():
    with pytest.raises(BadArgumentError):
        decode_call(
            NewTypeEnumAndInitSeam,
            "echo_extra_dc",
            {"args": {"d": {"n": 1, "label": "rejected"}}},
        )
    dec = decode_call(
        NewTypeEnumAndInitSeam,
        "echo_extra_dc",
        {"args": {"d": {"n": 1}}},
    )["d"]
    assert dec.n == 1
    # Server-added attributes attached after decoding must never leak on echo.
    dec._cached_label = "server-only"
    dec.runtime_note = "server-only"
    assert encode_return(NewTypeEnumAndInitSeam, "echo_extra_dc", dec) == {"n": 1}
    fresh = ExtraAllowPydanticDC(n=2, label="local-only")  # type: ignore[call-arg]
    assert encode_return(NewTypeEnumAndInitSeam, "echo_extra_dc", fresh) == {"n": 2}


_custom_init_calls: list[Any] = []


class CheckedCustomInitModel(BaseModel):
    n: Annotated[int, AfterValidator(_counting_inc)]

    def __init__(self, **data: Any) -> None:
        _custom_init_calls.append(("init", data))
        super().__init__(**data)
        if self.n < 0:
            raise ValueError("n must be non-negative")


class FrozenCheckedCustomInitModel(BaseModel):
    model_config = ConfigDict(frozen=True)
    n: Annotated[int, AfterValidator(_counting_inc)]
    payload: bytes = b""

    def __init__(self, **data: Any) -> None:
        _custom_init_calls.append(("frozen_init", data))
        super().__init__(**data)
        if self.n < 0:
            raise ValueError("n must be non-negative")


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class PostInitExtraDC:
    n: int
    labels: dict[str, str] = Field(default_factory=dict)

    def __post_init__(self) -> None:
        self._cached_label = "server-only"
        self.computed_note = "server-only"


@pydantic_dataclass
class StrictNoExtraDC:
    n: int


def _reject_two_byte_blobs(v: bytes) -> bytes:
    _validator_call_log.append(("bytes_check", v))
    if len(v) >= 2:
        raise ValueError("blob too long")
    return v


type ValidatedBytesOrStr = Annotated[bytes, AfterValidator(_reject_two_byte_blobs)] | str
type TwoListUnionBytesFirst = list[Annotated[bytes, AfterValidator(_reject_two_byte_blobs)]] | list[str]
type TwoListUnionStrFirst = list[Annotated[str, AfterValidator(_counting_note_only)]] | list[bytes]


class IdentityBeforeReverseUnionModel(BaseModel):
    v: ValidatedBytesOrStr

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class IdentityBeforeTwoListsModel(BaseModel):
    bf: TwoListUnionBytesFirst
    sf: TwoListUnionStrFirst

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class IdentityBeforeIntOrStrModel(BaseModel):
    v: Annotated[int, BeforeValidator(_check_before_int)] | str

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


@wagon
class InitAndNestedUnionSeam:
    def accept_checked_init(self, m: CheckedCustomInitModel) -> int: ...

    def accept_frozen_init(self, m: FrozenCheckedCustomInitModel) -> int: ...

    def echo_post_init_dc(self, d: PostInitExtraDC) -> PostInitExtraDC: ...

    def echo_strict_dc(self, d: StrictNoExtraDC) -> StrictNoExtraDC: ...

    def direct_bytes_or_str(self, v: ValidatedBytesOrStr) -> ValidatedBytesOrStr: ...

    def nested_bytes_or_str(
        self, m: IdentityBeforeReverseUnionModel
    ) -> IdentityBeforeReverseUnionModel: ...

    def direct_two_lists_bf(
        self, xs: TwoListUnionBytesFirst
    ) -> TwoListUnionBytesFirst: ...

    def direct_two_lists_sf(
        self, xs: TwoListUnionStrFirst
    ) -> TwoListUnionStrFirst: ...

    def nested_two_lists(
        self, m: IdentityBeforeTwoListsModel
    ) -> IdentityBeforeTwoListsModel: ...

    def nested_before_int_or_str(
        self, m: IdentityBeforeIntOrStrModel
    ) -> IdentityBeforeIntOrStrModel: ...


def test_custom_init_runs_once_enforces_checks_and_validates_fields_once():
    # Must happen: valid input runs __init__ once and AfterValidator once (4 -> 5).
    _custom_init_calls.clear()
    _validator_call_log.clear()
    dec = decode_call(
        InitAndNestedUnionSeam, "accept_checked_init", {"args": {"m": {"n": 4}}}
    )["m"]
    assert dec.n == 5
    assert len(_custom_init_calls) == 1
    assert _validator_call_log == [("inc", 4)]

    # Must never happen: invalid input rejected by __init__ raises BadArgumentError.
    _custom_init_calls.clear()
    _validator_call_log.clear()
    with pytest.raises(BadArgumentError, match="non-negative"):
        decode_call(
            InitAndNestedUnionSeam, "accept_checked_init", {"args": {"m": {"n": -5}}}
        )
    assert len(_custom_init_calls) == 1
    assert _validator_call_log == [("inc", -5)]

    # Must never happen: invalid wire type "4" rejected before __init__ runs.
    _custom_init_calls.clear()
    _validator_call_log.clear()
    with pytest.raises(BadArgumentError):
        decode_call(
            InitAndNestedUnionSeam, "accept_checked_init", {"args": {"m": {"n": "4"}}}
        )
    assert _custom_init_calls == []
    assert _validator_call_log == []

    # Frozen custom-init model with bytes also runs __init__ and field validators once each.
    _custom_init_calls.clear()
    _validator_call_log.clear()
    dec_f = decode_call(
        InitAndNestedUnionSeam,
        "accept_frozen_init",
        {"args": {"m": {"n": 4, "payload": "/wA="}}},
    )["m"]
    assert dec_f.n == 5
    assert dec_f.payload == b"\xff\x00"
    assert len(_custom_init_calls) == 1
    assert _validator_call_log == [("inc", 4)]

    with pytest.raises(BadArgumentError, match="non-negative"):
        decode_call(
            InitAndNestedUnionSeam,
            "accept_frozen_init",
            {"args": {"m": {"n": -5, "payload": "/wA="}}},
        )


def test_closed_dataclass_preserves_declared_labels_and_excludes_local_state():
    # Undeclared input keys are rejected even when extra="allow" is set locally.
    with pytest.raises(BadArgumentError):
        decode_call(
            InitAndNestedUnionSeam,
            "echo_post_init_dc",
            {"args": {"d": {"n": 1, "undeclared": "reject"}}},
        )

    # Declared extension map "labels" survives; __post_init__ and service attrs stay off wire.
    dec = decode_call(
        InitAndNestedUnionSeam,
        "echo_post_init_dc",
        {"args": {"d": {"n": 1, "labels": {"team": "blue"}}}},
    )["d"]
    assert dec.n == 1
    assert dec.labels == {"team": "blue"}
    assert dec._cached_label == "server-only"
    assert dec.computed_note == "server-only"
    dec.method_attr = "server-only"

    encoded = encode_return(InitAndNestedUnionSeam, "echo_post_init_dc", dec)
    assert encoded == {"n": 1, "labels": {"team": "blue"}}
    assert "_cached_label" not in encoded
    assert "computed_note" not in encoded
    assert "method_attr" not in encoded

    # Freshly constructed return value with local extra also emits only declared fields.
    fresh = PostInitExtraDC(n=2, labels={"team": "blue"}, local_extra="internal")  # type: ignore[call-arg]
    assert encode_return(InitAndNestedUnionSeam, "echo_post_init_dc", fresh) == {
        "n": 2,
        "labels": {"team": "blue"},
    }

    # Strict dataclass also rejects unknown fields.
    with pytest.raises(BadArgumentError):
        decode_call(
            InitAndNestedUnionSeam,
            "echo_strict_dc",
            {"args": {"d": {"n": 1, "label": "reject"}}},
        )


def test_union_branches_retry_original_json_regardless_of_order_or_nesting():
    # validated bytes | str: "/wA=" (2 bytes -> rejected by bytes branch) falls back to str
    # identically both directly and inside a model with an identity mode="before" validator.
    for call_fn in (
        lambda val: decode_call(InitAndNestedUnionSeam, "direct_bytes_or_str", {"args": {"v": val}})["v"],
        lambda val: decode_call(
            InitAndNestedUnionSeam, "nested_bytes_or_str", {"args": {"m": {"v": val}}}
        )["m"].v,
    ):
        _validator_call_log.clear()
        got_str = call_fn("/wA=")
        assert type(got_str) is str
        assert got_str == "/wA="
        assert _validator_call_log == [("bytes_check", b"\xff\x00")]

        _validator_call_log.clear()
        got_bytes = call_fn("AQ==")
        assert type(got_bytes) is bytes
        assert got_bytes == b"\x01"
        assert _validator_call_log == [("bytes_check", b"\x01")]

        # Must never happen: invalid wire type (int) must be rejected.
        with pytest.raises(BadArgumentError):
            call_fn(123)

    # Union of two list types: direct and nested inside model with identity mode="before".
    assert decode_call(
        InitAndNestedUnionSeam, "direct_two_lists_bf", {"args": {"xs": ["/wA="]}}
    )["xs"] == ["/wA="]
    assert decode_call(
        InitAndNestedUnionSeam, "direct_two_lists_sf", {"args": {"xs": ["/wA="]}}
    )["xs"] == [b"\xff\x00"]

    nested_lists = decode_call(
        InitAndNestedUnionSeam,
        "nested_two_lists",
        {"args": {"m": {"bf": ["/wA="], "sf": ["/wA="]}}},
    )["m"]
    assert nested_lists.bf == ["/wA="]
    assert all(type(item) is str for item in nested_lists.bf)
    assert nested_lists.sf == [b"\xff\x00"]
    assert all(type(item) is bytes for item in nested_lists.sf)

    # Must never happen: invalid element type inside list union still rejected.
    with pytest.raises(BadArgumentError):
        decode_call(
            InitAndNestedUnionSeam,
            "nested_two_lists",
            {"args": {"m": {"bf": [123], "sf": ["/wA="]}}},
        )

    # Annotated[int, BeforeValidator(int)] | str inside identity mode="before" model:
    # "7" must stay str (never coerced to int 7 by BeforeValidator(int)).
    _before_validator_events.clear()
    got_s = decode_call(
        InitAndNestedUnionSeam, "nested_before_int_or_str", {"args": {"m": {"v": "7"}}}
    )["m"].v
    assert type(got_s) is str
    assert got_s == "7"
    assert _before_validator_events == []

    got_i = decode_call(
        InitAndNestedUnionSeam, "nested_before_int_or_str", {"args": {"m": {"v": 7}}}
    )["m"].v
    assert type(got_i) is int
    assert got_i == 7
    assert _before_validator_events == [("before_int", "int", 7)]


def _count_entry_name(v: str) -> str:
    _validator_call_log.append(("entry_field", v))
    if v == "bad-field":
        raise ValueError("invalid entry field")
    return v


class RecursiveEntry(BaseModel):
    name: Annotated[str, AfterValidator(_count_entry_name)]
    child: RecursiveEntry | None = None
    children: list[RecursiveEntry] = Field(default_factory=list)

    def __init__(self, **data: Any) -> None:
        _custom_init_calls.append(("entry_init", data.get("name")))
        super().__init__(**data)
        if not self.name:
            raise ValueError("name must be non-empty")


RecursiveEntry.model_rebuild()


@pydantic_dataclass(config=ConfigDict(extra="allow"))
class ClientBagDC:
    n: int
    labels: dict[str, str] = Field(default_factory=dict)

    def __post_init__(self) -> None:
        self._cached_label = "server-only"


@dataclasses.dataclass
class MutableStdlibDC:
    n: int
    payload: bytes
    items: list[bytes]
    labels: dict[str, str] = dataclasses.field(default_factory=dict)


@dataclasses.dataclass(frozen=True)
class FrozenStdlibDC:
    n: int
    payload: bytes
    items: list[bytes]


@dataclasses.dataclass(slots=True)
class SlottedStdlibDC:
    n: int
    payload: bytes
    items: list[bytes]
    labels: dict[str, str] = dataclasses.field(default_factory=dict)
    _cached: str = dataclasses.field(init=False, repr=False)

    def __post_init__(self) -> None:
        self._cached = "server-only"


@dataclasses.dataclass(frozen=True, slots=True)
class FrozenSlottedStdlibDC:
    n: int
    payload: bytes
    items: list[bytes]


@pydantic_dataclass(frozen=True, slots=True)
class FrozenSlottedPydanticDC:
    n: int
    payload: bytes
    items: list[bytes]
    secret: str = Field(default="local", exclude=True)


type ReusedTextOrBytes = str | bytes
type ReusedBlob = bytes


class StrMinLenUnionDirect(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: str | bytes
    items: list[str | bytes] = []


class StrMinLenUnionBefore(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: str | bytes
    items: list[str | bytes] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class AliasedStrMinLenDirect(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: ReusedTextOrBytes
    items: list[ReusedTextOrBytes] = []


class AliasedStrMinLenBefore(BaseModel):
    model_config = ConfigDict(str_min_length=6)
    v: ReusedTextOrBytes
    items: list[ReusedTextOrBytes] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class AliasedBlobBefore(BaseModel):
    v: ReusedBlob
    items: list[ReusedBlob] = []

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


@wagon
class ClosedStructAndAliasSeam:
    def echo_entry(self, entry: RecursiveEntry) -> RecursiveEntry: ...

    def echo_bag(self, bag: ClientBagDC) -> ClientBagDC: ...

    def echo_mutable_dc(self, d: MutableStdlibDC) -> MutableStdlibDC: ...

    def echo_frozen_dc(self, d: FrozenStdlibDC) -> FrozenStdlibDC: ...

    def echo_slotted_dc(self, d: SlottedStdlibDC) -> SlottedStdlibDC: ...

    def echo_frozen_slotted_dc(self, d: FrozenSlottedStdlibDC) -> FrozenSlottedStdlibDC: ...

    def echo_frozen_slotted_pydantic_dc(
        self, d: FrozenSlottedPydanticDC
    ) -> FrozenSlottedPydanticDC: ...

    def echo_minlen_direct(self, m: StrMinLenUnionDirect) -> StrMinLenUnionDirect: ...

    def echo_minlen_before(self, m: StrMinLenUnionBefore) -> StrMinLenUnionBefore: ...

    def echo_aliased_minlen_direct(
        self, m: AliasedStrMinLenDirect
    ) -> AliasedStrMinLenDirect: ...

    def echo_aliased_minlen_before(
        self, m: AliasedStrMinLenBefore
    ) -> AliasedStrMinLenBefore: ...

    def echo_aliased_blob_before(self, m: AliasedBlobBefore) -> AliasedBlobBefore: ...


def test_recursive_custom_init_model_compiles_and_runs_init_and_field_validator_once_per_node():
    # Leaf node: compiles without RecursionError and calls __init__ and field validator once.
    _custom_init_calls.clear()
    _validator_call_log.clear()
    leaf = decode_call(
        ClosedStructAndAliasSeam, "echo_entry", {"args": {"entry": {"name": "leaf"}}}
    )["entry"]
    assert leaf.name == "leaf"
    assert leaf.child is None
    assert leaf.children == []
    assert _custom_init_calls == [("entry_init", "leaf")]
    assert _validator_call_log == [("entry_field", "leaf")]

    # Multi-node tree: calls __init__ and field validator once per node.
    _custom_init_calls.clear()
    _validator_call_log.clear()
    tree = decode_call(
        ClosedStructAndAliasSeam,
        "echo_entry",
        {
            "args": {
                "entry": {
                    "name": "root",
                    "child": {"name": "left"},
                    "children": [{"name": "right"}],
                }
            }
        },
    )["entry"]
    assert tree.name == "root"
    assert tree.child is not None and tree.child.name == "left"
    assert len(tree.children) == 1 and tree.children[0].name == "right"
    assert len(_custom_init_calls) == 3
    assert len(_validator_call_log) == 3

    # Invalid child rejected by custom __init__.
    with pytest.raises(BadArgumentError, match="non-empty"):
        decode_call(
            ClosedStructAndAliasSeam,
            "echo_entry",
            {"args": {"entry": {"name": "root", "child": {"name": ""}}}},
        )

    # Invalid child rejected by field validator.
    with pytest.raises(BadArgumentError, match="invalid entry field"):
        decode_call(
            ClosedStructAndAliasSeam,
            "echo_entry",
            {"args": {"entry": {"name": "root", "children": [{"name": "bad-field"}]}}},
        )


def test_closed_dataclass_client_send_echo_and_fresh_return_exclude_local_state():
    # Direct Python construction on client emits only declared fields (excluding local extras and _cached_label).
    bag = ClientBagDC(n=1, labels={"team": "blue"}, local_extra="ignored")  # type: ignore[call-arg]
    assert encode_call(ClosedStructAndAliasSeam, "echo_bag", bag=bag) == {
        "args": {"bag": {"n": 1, "labels": {"team": "blue"}}}
    }

    # Undeclared wire input key is rejected.
    with pytest.raises(BadArgumentError):
        decode_call(
            ClosedStructAndAliasSeam,
            "echo_bag",
            {"args": {"bag": {"n": 1, "undeclared": "nope"}}},
        )

    # Wire-decoded instance excludes __post_init__ and server-added attrs on echo.
    dec = decode_call(
        ClosedStructAndAliasSeam, "echo_bag", {"args": {"bag": {"n": 2, "labels": {"team": "blue"}}}}
    )["bag"]
    dec.server_note = "internal"
    assert encode_return(ClosedStructAndAliasSeam, "echo_bag", dec) == {
        "n": 2,
        "labels": {"team": "blue"},
    }


def test_mutable_frozen_and_slotted_dataclasses_roundtrip_with_bytes_and_lists():
    m_in = MutableStdlibDC(
        n=1, payload=b"\xff\x00", items=[b"\x01", b"\x02"], labels={"team": "blue"}
    )
    m_env = encode_call(ClosedStructAndAliasSeam, "echo_mutable_dc", d=m_in)
    assert m_env == {
        "args": {
            "d": {
                "n": 1,
                "payload": "/wA=",
                "items": ["AQ==", "Ag=="],
                "labels": {"team": "blue"},
            }
        }
    }
    assert decode_call(ClosedStructAndAliasSeam, "echo_mutable_dc", m_env)["d"] == m_in

    f_in = FrozenStdlibDC(n=2, payload=b"\xff\x00", items=[b"\x03"])
    f_env = encode_call(ClosedStructAndAliasSeam, "echo_frozen_dc", d=f_in)
    assert decode_call(ClosedStructAndAliasSeam, "echo_frozen_dc", f_env)["d"] == f_in

    s_in = SlottedStdlibDC(
        n=3, payload=b"\xff\x00", items=[b"\x04"], labels={"team": "blue"}
    )
    s_env = encode_call(ClosedStructAndAliasSeam, "echo_slotted_dc", d=s_in)
    assert s_env == {
        "args": {
            "d": {
                "n": 3,
                "payload": "/wA=",
                "items": ["BA=="],
                "labels": {"team": "blue"},
            }
        }
    }
    assert "_cached" not in s_env["args"]["d"]
    s_dec = decode_call(ClosedStructAndAliasSeam, "echo_slotted_dc", s_env)["d"]
    assert s_dec == s_in
    assert s_dec._cached == "server-only"
    with pytest.raises(BadArgumentError):
        decode_call(
            ClosedStructAndAliasSeam,
            "echo_slotted_dc",
            {"args": {"d": {"n": 3, "payload": "/wA=", "items": [], "_cached": "inject"}}},
        )

    fs_in = FrozenSlottedStdlibDC(n=4, payload=b"\xff\x00", items=[b"\x05"])
    fs_env = encode_call(ClosedStructAndAliasSeam, "echo_frozen_slotted_dc", d=fs_in)
    assert decode_call(ClosedStructAndAliasSeam, "echo_frozen_slotted_dc", fs_env)["d"] == fs_in

    fsp_in = FrozenSlottedPydanticDC(n=5, payload=b"\xff\x00", items=[b"\x06"], secret="top")
    fsp_env = encode_call(ClosedStructAndAliasSeam, "echo_frozen_slotted_pydantic_dc", d=fsp_in)
    assert fsp_env == {"args": {"d": {"n": 5, "payload": "/wA=", "items": ["Bg=="]}}}
    fsp_dec = decode_call(ClosedStructAndAliasSeam, "echo_frozen_slotted_pydantic_dc", fsp_env)["d"]
    assert fsp_dec.n == 5
    assert fsp_dec.payload == b"\xff\x00"
    assert fsp_dec.items == [b"\x06"]
    assert fsp_dec.secret == "local"


def test_model_level_str_min_length_inline_and_reused_alias_match_with_and_without_before_validator():
    for method in (
        "echo_minlen_direct",
        "echo_minlen_before",
        "echo_aliased_minlen_direct",
        "echo_aliased_minlen_before",
    ):
        dec_b = decode_call(
            ClosedStructAndAliasSeam,
            method,
            {"args": {"m": {"v": "/wA=", "items": ["/wA=", "abcdef"]}}},
        )["m"]
        assert type(dec_b.v) is bytes and dec_b.v == b"\xff\x00"
        assert dec_b.items == [b"\xff\x00", "abcdef"]
        assert type(dec_b.items[0]) is bytes and type(dec_b.items[1]) is str
        assert encode_return(ClosedStructAndAliasSeam, method, dec_b) == {
            "v": "/wA=",
            "items": ["/wA=", "abcdef"],
        }

        dec_s = decode_call(
            ClosedStructAndAliasSeam, method, {"args": {"m": {"v": "abcdef"}}}
        )["m"]
        assert type(dec_s.v) is str and dec_s.v == "abcdef"

        with pytest.raises(BadArgumentError):
            decode_call(ClosedStructAndAliasSeam, method, {"args": {"m": {"v": "bad"}}})

    # Reused non-deferred bytes alias inside a model with mode="before" validator.
    dec_blob = decode_call(
        ClosedStructAndAliasSeam,
        "echo_aliased_blob_before",
        {"args": {"m": {"v": "/wA=", "items": ["/wA=", "AQ=="]}}},
    )["m"]
    assert dec_blob.v == b"\xff\x00"
    assert dec_blob.items == [b"\xff\x00", b"\x01"]



class ExcludedFieldModel(BaseModel):
    label: str
    secret: str = Field(default="local-default", exclude=True)
    tags: list[str] = Field(default_factory=list, exclude=True)


class ExcludedBeforeModel(BaseModel):
    label: str
    secret: str = Field(default="local-default", exclude=True)

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class ExcludedCustomInitModel(BaseModel):
    label: str
    secret: str = Field(default="local-default", exclude=True)

    def __init__(self, **data: Any) -> None:
        super().__init__(**data)
        assert self.secret == "local-default"


@pydantic_dataclass
class ExcludedFieldPydanticDC:
    label: str
    secret: str = Field(default="local-default", exclude=True)
    tags: list[str] = Field(default_factory=list, exclude=True)


class RequiredExcludedModel(BaseModel):
    label: str
    secret: str = Field(exclude=True)


class AliasedFieldModel(BaseModel):
    label: str = Field(alias="short_label")
    payload: bytes = b""


class AliasedPopulateByNameModel(BaseModel):
    model_config = ConfigDict(populate_by_name=True)
    label: str = Field(alias="short_label")


class AliasedBeforeModel(BaseModel):
    label: str = Field(alias="short_label")

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


class AliasedCustomInitModel(BaseModel):
    label: str = Field(alias="short_label")
    secret: str = Field(default="local-default", exclude=True)

    def __init__(self, **data: Any) -> None:
        super().__init__(**data)


@pydantic_dataclass
class AliasedFieldPydanticDC:
    label: str = Field(alias="short_label")
    secret: str = Field(default="local-default", exclude=True)


class DuplicateWireNameModel(BaseModel):
    first: str = Field(alias="same")
    second: str = Field(alias="same")


@dataclasses.dataclass
class InitFalseCacheDC:
    n: int
    cache: list[str] = dataclasses.field(init=False, default_factory=list)


_pos_only_init_calls: list[int] = []


@dataclasses.dataclass
class PositionalOnlyInitDC:
    n: int

    def __init__(self, n: int, /) -> None:
        _pos_only_init_calls.append(n)
        if n < 0:
            raise ValueError("n must be non-negative")
        self.n = n + 1


@dataclasses.dataclass
class MixedInitDC:
    a: int
    b: str
    cache: list[str] = dataclasses.field(init=False, default_factory=list)

    def __init__(self, a: int, /, *, b: str = "ok") -> None:
        self.a = a + 10
        self.b = b
        self.cache = ["init"]


@dataclasses.dataclass
class RequiredInitVarDC:
    n: int
    seed: dataclasses.InitVar[int]

    def __post_init__(self, seed: int) -> None:
        self.n += seed


@pydantic_dataclass
class RequiredInitVarPydanticDC:
    n: int
    seed: dataclasses.InitVar[int]

    def __post_init__(self, seed: int) -> None:
        self.n += seed


@dataclasses.dataclass
class OptionalInitVarDC:
    n: int
    seed: dataclasses.InitVar[int] = 10

    def __post_init__(self, seed: int) -> None:
        self.n += seed


@pydantic_dataclass
class OptionalInitVarPydanticDC:
    n: int
    seed: dataclasses.InitVar[int] = 10

    def __post_init__(self, seed: int) -> None:
        self.n += seed


@wagon
class AdapterFieldMappingSeam:
    def echo_excluded_model(self, m: ExcludedFieldModel) -> ExcludedFieldModel: ...

    def echo_excluded_before(self, m: ExcludedBeforeModel) -> ExcludedBeforeModel: ...

    def echo_excluded_init(self, m: ExcludedCustomInitModel) -> ExcludedCustomInitModel: ...

    def echo_excluded_dc(self, d: ExcludedFieldPydanticDC) -> ExcludedFieldPydanticDC: ...

    def echo_aliased_model(self, m: AliasedFieldModel) -> AliasedFieldModel: ...

    def echo_aliased_pbn(
        self, m: AliasedPopulateByNameModel
    ) -> AliasedPopulateByNameModel: ...

    def echo_aliased_before(self, m: AliasedBeforeModel) -> AliasedBeforeModel: ...

    def echo_aliased_init(self, m: AliasedCustomInitModel) -> AliasedCustomInitModel: ...

    def echo_aliased_dc(self, d: AliasedFieldPydanticDC) -> AliasedFieldPydanticDC: ...

    def echo_init_false_dc(self, d: InitFalseCacheDC) -> InitFalseCacheDC: ...

    def echo_pos_only_dc(self, d: PositionalOnlyInitDC) -> PositionalOnlyInitDC: ...

    def echo_mixed_init_dc(self, d: MixedInitDC) -> MixedInitDC: ...

    def echo_opt_initvar_dc(self, d: OptionalInitVarDC) -> OptionalInitVarDC: ...

    def echo_opt_initvar_pdc(
        self, d: OptionalInitVarPydanticDC
    ) -> OptionalInitVarPydanticDC: ...


@wagon
class BadRequiredInitVarSeam:
    def echo(self, d: RequiredInitVarDC) -> RequiredInitVarDC: ...


@wagon
class BadNestedRequiredInitVarSeam:
    def echo(self, items: list[RequiredInitVarPydanticDC]) -> list[RequiredInitVarPydanticDC]: ...


@wagon
class BadRequiredExcludedSeam:
    def echo(self, m: RequiredExcludedModel) -> RequiredExcludedModel: ...


@wagon
class BadDuplicateWireNameSeam:
    def echo(self, m: DuplicateWireNameModel) -> DuplicateWireNameModel: ...


def test_excluded_fields_are_rejected_on_decode_and_preserve_local_defaults():
    # BaseModel (normal, mode="before", custom __init__) and Pydantic dataclass
    # reject excluded keys on input and preserve local defaults when omitted.
    for method in ("echo_excluded_model", "echo_excluded_before", "echo_excluded_init"):
        with pytest.raises(BadArgumentError):
            decode_call(
                AdapterFieldMappingSeam,
                method,
                {"args": {"m": {"label": "ok", "secret": "injected"}}},
            )
        dec = decode_call(
            AdapterFieldMappingSeam,
            method,
            {"args": {"m": {"label": "ok"}}},
        )["m"]
        assert dec.label == "ok"
        assert dec.secret == "local-default"
        assert encode_return(AdapterFieldMappingSeam, method, dec) == {"label": "ok"}

    # default_factory on excluded field yields distinct lists per decode.
    dec1 = decode_call(
        AdapterFieldMappingSeam, "echo_excluded_model", {"args": {"m": {"label": "a"}}}
    )["m"]
    dec2 = decode_call(
        AdapterFieldMappingSeam, "echo_excluded_model", {"args": {"m": {"label": "b"}}}
    )["m"]
    dec1.tags.append("local")
    assert dec2.tags == []

    # Pydantic dataclass with Field(exclude=True).
    with pytest.raises(BadArgumentError):
        decode_call(
            AdapterFieldMappingSeam,
            "echo_excluded_dc",
            {"args": {"d": {"label": "ok", "secret": "injected"}}},
        )
    dec_dc = decode_call(
        AdapterFieldMappingSeam,
        "echo_excluded_dc",
        {"args": {"d": {"label": "ok"}}},
    )["d"]
    assert dec_dc.label == "ok"
    assert dec_dc.secret == "local-default"
    assert dec_dc.tags == []
    assert encode_return(AdapterFieldMappingSeam, "echo_excluded_dc", dec_dc) == {"label": "ok"}


def test_aliased_fields_use_one_canonical_wire_name_symmetrically():
    m = AliasedFieldModel(short_label="hi", payload=b"\xff\x00")
    enc = encode_call(AdapterFieldMappingSeam, "echo_aliased_model", m=m)
    assert enc == {"args": {"m": {"short_label": "hi", "payload": "/wA="}}}
    dec = decode_call(AdapterFieldMappingSeam, "echo_aliased_model", enc)["m"]
    assert dec == m
    assert encode_return(AdapterFieldMappingSeam, "echo_aliased_model", dec) == {
        "short_label": "hi",
        "payload": "/wA=",
    }

    # Python attribute name is rejected when alias is the canonical wire name.
    with pytest.raises(BadArgumentError):
        decode_call(
            AdapterFieldMappingSeam,
            "echo_aliased_model",
            {"args": {"m": {"label": "hi"}}},
        )

    # Same canonical wire name holds with populate_by_name, mode="before", custom __init__, and Pydantic dataclass.
    pbn = AliasedPopulateByNameModel(label="hi")
    enc_pbn = encode_call(AdapterFieldMappingSeam, "echo_aliased_pbn", m=pbn)
    assert enc_pbn == {"args": {"m": {"short_label": "hi"}}}
    assert decode_call(AdapterFieldMappingSeam, "echo_aliased_pbn", enc_pbn)["m"].label == "hi"
    with pytest.raises(BadArgumentError):
        decode_call(AdapterFieldMappingSeam, "echo_aliased_pbn", {"args": {"m": {"label": "hi"}}})

    for method in ("echo_aliased_before", "echo_aliased_init"):
        dec_m = decode_call(
            AdapterFieldMappingSeam, method, {"args": {"m": {"short_label": "hi"}}}
        )["m"]
        assert dec_m.label == "hi"
        assert encode_return(AdapterFieldMappingSeam, method, dec_m) == {"short_label": "hi"}
        with pytest.raises(BadArgumentError):
            decode_call(AdapterFieldMappingSeam, method, {"args": {"m": {"label": "hi"}}})

    dc = AliasedFieldPydanticDC(short_label="hi", secret="top")
    enc_dc = encode_call(AdapterFieldMappingSeam, "echo_aliased_dc", d=dc)
    assert enc_dc == {"args": {"d": {"short_label": "hi"}}}
    dec_dc = decode_call(AdapterFieldMappingSeam, "echo_aliased_dc", enc_dc)["d"]
    assert dec_dc.label == "hi" and dec_dc.secret == "local-default"
    with pytest.raises(BadArgumentError):
        decode_call(AdapterFieldMappingSeam, "echo_aliased_dc", {"args": {"d": {"label": "hi"}}})
    with pytest.raises(BadArgumentError):
        decode_call(
            AdapterFieldMappingSeam,
            "echo_aliased_dc",
            {"args": {"d": {"short_label": "hi", "secret": "injected"}}},
        )


def test_stdlib_dataclass_init_false_positional_only_init_and_initvar_binding():
    # init=False with default_factory is never passed to __init__ and rejected on wire input.
    d1 = InitFalseCacheDC(n=7)
    d1.cache.append("server-only")
    enc1 = encode_call(AdapterFieldMappingSeam, "echo_init_false_dc", d=d1)
    assert enc1 == {"args": {"d": {"n": 7}}}
    dec1 = decode_call(AdapterFieldMappingSeam, "echo_init_false_dc", enc1)["d"]
    assert dec1.n == 7 and dec1.cache == []
    with pytest.raises(BadArgumentError):
        decode_call(
            AdapterFieldMappingSeam,
            "echo_init_false_dc",
            {"args": {"d": {"n": 7, "cache": ["injected"]}}},
        )

    # Positional-only __init__ is invoked once (4 -> 5) and enforces its checks.
    _pos_only_init_calls.clear()
    dec_pos = decode_call(
        AdapterFieldMappingSeam, "echo_pos_only_dc", {"args": {"d": {"n": 4}}}
    )["d"]
    assert dec_pos.n == 5
    assert _pos_only_init_calls == [4]
    with pytest.raises(BadArgumentError, match="non-negative"):
        decode_call(AdapterFieldMappingSeam, "echo_pos_only_dc", {"args": {"d": {"n": -1}}})

    # Mixed positional-only + keyword-only __init__ with init=False field.
    dec_mix = decode_call(
        AdapterFieldMappingSeam, "echo_mixed_init_dc", {"args": {"d": {"a": 2, "b": "hi"}}}
    )["d"]
    assert dec_mix.a == 12 and dec_mix.b == "hi" and dec_mix.cache == ["init"]

    # Optional InitVar applies its local default and rejects wire input for the InitVar.
    for method in ("echo_opt_initvar_dc", "echo_opt_initvar_pdc"):
        dec_opt = decode_call(
            AdapterFieldMappingSeam, method, {"args": {"d": {"n": 3}}}
        )["d"]
        assert dec_opt.n == 13
        assert encode_return(AdapterFieldMappingSeam, method, dec_opt) == {"n": 13}
        with pytest.raises(BadArgumentError):
            decode_call(
                AdapterFieldMappingSeam, method, {"args": {"d": {"n": 3, "seed": 99}}}
            )

    # Unrepresentable types fail immediately with TypeError (ContractBindingError) on bind.
    with pytest.raises(TypeError, match="required InitVar"):
        bind_interface(BadRequiredInitVarSeam)
    with pytest.raises(TypeError, match="required InitVar"):
        bind_interface(BadNestedRequiredInitVarSeam)
    with pytest.raises(TypeError, match="required InitVar"):
        encode_call(BadRequiredInitVarSeam, "echo", d=RequiredInitVarDC(n=1, seed=2))
    with pytest.raises(TypeError, match="required InitVar"):
        decode_call(BadRequiredInitVarSeam, "echo", {"args": {"d": {"n": 1}}})
    with pytest.raises(TypeError, match=r"Field\(exclude=True\)"):
        bind_interface(BadRequiredExcludedSeam)
    with pytest.raises(TypeError, match="duplicate Wire 2 field name"):
        bind_interface(BadDuplicateWireNameSeam)



@dataclasses.dataclass
class StdlibAnnotatedExcludedDC:
    n: int
    secret: Annotated[str, Field(exclude=True)] = "local"


@dataclasses.dataclass(frozen=True, slots=True)
class StdlibFrozenSlottedAnnotatedExcludedDC:
    n: int
    secret: Annotated[str, Field(exclude=True)] = "local"


@dataclasses.dataclass
class PosDefaultKwOnlyDC:
    units: str = "cm"
    n: int = 10

    def __init__(self, units: str = "cm", /, *, n: int = 10) -> None:
        self.units = units
        self.n = n


class PosDefaultKwOnlyModel(BaseModel):
    units: str = "cm"
    n: int = 10

    def __init__(self, units: str = "cm", /, *, n: int = 10) -> None:
        super().__init__(units=units, n=n)


_label_init_log: list[str] = []


class AliasedLabelCustomInitModel(BaseModel):
    label: str = Field(alias="short_label")

    def __init__(self, label: str) -> None:
        _label_init_log.append(label)
        super().__init__(short_label=label)


class AliasedLabelCustomInitByNameModel(BaseModel):
    model_config = ConfigDict(populate_by_name=True)
    label: str = Field(alias="short_label")

    def __init__(self, label: str) -> None:
        _label_init_log.append(label)
        super().__init__(label=label)


@dataclasses.dataclass
class AliasedLabelCustomInitDC:
    label: Annotated[str, Field(alias="short_label")]

    def __init__(self, label: str) -> None:
        _label_init_log.append(label)
        self.label = label


class ExcludedValidatedAndDependentModel(BaseModel):
    name: str
    units: Annotated[str, AfterValidator(str.upper)] = Field(
        default="cm", exclude=True, validate_default=True
    )
    base: int = Field(default=8, exclude=True)
    derived: int = Field(default_factory=lambda data: data["base"] + 1, exclude=True)


class ExcludedValidatedConfigBeforeModel(BaseModel):
    model_config = ConfigDict(validate_default=True)
    name: str
    units: Annotated[str, AfterValidator(str.upper)] = Field(default="cm", exclude=True)
    base: int = Field(default=8, exclude=True)
    derived: int = Field(default_factory=lambda data: data["base"] + 1, exclude=True)

    @model_validator(mode="before")
    @classmethod
    def identity(cls, data: Any) -> Any:
        return data


@pydantic_dataclass
class ExcludedValidatedAndDependentPydanticDC:
    name: str
    units: Annotated[str, AfterValidator(str.upper)] = Field(
        default="cm", exclude=True, validate_default=True
    )
    base: int = Field(default=8, exclude=True)
    derived: int = Field(default_factory=lambda data: data["base"] + 1, exclude=True)


class CamelAliasValidModel(BaseModel):
    shortLabel: str = Field(alias="short_label")


@dataclasses.dataclass
class CamelAliasValidDC:
    shortLabel: Annotated[str, Field(alias="short_label")]


class BadCamelFieldModel(BaseModel):
    shortLabel: str


class BadCamelAliasModel(BaseModel):
    label: str = Field(alias="shortLabel")


@dataclasses.dataclass
class BadCamelFieldDC:
    shortLabel: str


@pydantic_dataclass
class BadCamelAliasPydanticDC:
    label: str = Field(alias="shortLabel")


@wagon
class NativeConstructionSignoffSeam:
    def echo_std_annot_excl(
        self, d: StdlibAnnotatedExcludedDC
    ) -> StdlibAnnotatedExcludedDC: ...

    def echo_std_fs_annot_excl(
        self, d: StdlibFrozenSlottedAnnotatedExcludedDC
    ) -> StdlibFrozenSlottedAnnotatedExcludedDC: ...

    def echo_pos_kw_dc(self, d: PosDefaultKwOnlyDC) -> PosDefaultKwOnlyDC: ...

    def echo_pos_kw_model(self, m: PosDefaultKwOnlyModel) -> PosDefaultKwOnlyModel: ...

    def echo_aliased_label_init(
        self, m: AliasedLabelCustomInitModel
    ) -> AliasedLabelCustomInitModel: ...

    def echo_aliased_label_init_byname(
        self, m: AliasedLabelCustomInitByNameModel
    ) -> AliasedLabelCustomInitByNameModel: ...

    def echo_aliased_label_dc(
        self, d: AliasedLabelCustomInitDC
    ) -> AliasedLabelCustomInitDC: ...

    def echo_excl_val_dep_model(
        self, m: ExcludedValidatedAndDependentModel
    ) -> ExcludedValidatedAndDependentModel: ...

    def echo_excl_val_dep_before(
        self, m: ExcludedValidatedConfigBeforeModel
    ) -> ExcludedValidatedConfigBeforeModel: ...

    def echo_excl_val_dep_pdc(
        self, d: ExcludedValidatedAndDependentPydanticDC
    ) -> ExcludedValidatedAndDependentPydanticDC: ...

    def echo_valid_alias_model(self, m: CamelAliasValidModel) -> CamelAliasValidModel: ...

    def echo_valid_alias_dc(self, d: CamelAliasValidDC) -> CamelAliasValidDC: ...


def test_five_native_adapter_contract_cases():
    # Case 1: Stdlib dataclass with Annotated[..., Field(exclude=True)].
    for method, cls in (
        ("echo_std_annot_excl", StdlibAnnotatedExcludedDC),
        ("echo_std_fs_annot_excl", StdlibFrozenSlottedAnnotatedExcludedDC),
    ):
        inst = cls(n=3, secret="client-only")
        enc = encode_call(NativeConstructionSignoffSeam, method, d=inst)
        assert enc == {"args": {"d": {"n": 3}}}
        dec = decode_call(NativeConstructionSignoffSeam, method, enc)["d"]
        assert dec == cls(n=3)
        assert encode_return(NativeConstructionSignoffSeam, method, inst) == {"n": 3}
        with pytest.raises(BadArgumentError):
            decode_call(
                NativeConstructionSignoffSeam,
                method,
                {"args": {"d": {"n": 3, "secret": "injected"}}},
            )

    # Case 2: __init__(self, units="cm", /, *, n=10) on stdlib dataclass and BaseModel.
    for method, cls in (
        ("echo_pos_kw_dc", PosDefaultKwOnlyDC),
        ("echo_pos_kw_model", PosDefaultKwOnlyModel),
    ):
        dec_7 = decode_call(
            NativeConstructionSignoffSeam, method, {"args": {"d" if "dc" in method else "m": {"n": 7}}}
        )["d" if "dc" in method else "m"]
        assert dec_7 == cls(n=7)
        assert dec_7.units == "cm" and dec_7.n == 7

        dec_default = decode_call(
            NativeConstructionSignoffSeam, method, {"args": {"d" if "dc" in method else "m": {}}}
        )["d" if "dc" in method else "m"]
        assert dec_default == cls()
        assert dec_default.units == "cm" and dec_default.n == 10

        dec_both = decode_call(
            NativeConstructionSignoffSeam,
            method,
            {"args": {"d" if "dc" in method else "m": {"units": "mm", "n": 7}}},
        )["d" if "dc" in method else "m"]
        assert dec_both == cls("mm", n=7)

    # Case 3: Python field label, wire alias short_label, custom __init__(self, label: str).
    for method, cls in (
        ("echo_aliased_label_init", AliasedLabelCustomInitModel),
        ("echo_aliased_label_init_byname", AliasedLabelCustomInitByNameModel),
        ("echo_aliased_label_dc", AliasedLabelCustomInitDC),
    ):
        arg_name = "d" if "dc" in method else "m"
        _label_init_log.clear()
        native = cls("hello")
        assert _label_init_log == ["hello"]
        enc = encode_call(NativeConstructionSignoffSeam, method, **{arg_name: native})
        assert enc == {"args": {arg_name: {"short_label": "hello"}}}

        _label_init_log.clear()
        dec = decode_call(NativeConstructionSignoffSeam, method, enc)[arg_name]
        assert dec == native
        assert _label_init_log == ["hello"]
        assert encode_return(NativeConstructionSignoffSeam, method, dec) == {
            "short_label": "hello"
        }
        with pytest.raises(BadArgumentError):
            decode_call(
                NativeConstructionSignoffSeam,
                method,
                {"args": {arg_name: {"label": "hello"}}},
            )

    # Case 4: Excluded defaults with validation ("cm" -> "CM") and dependent factory (8 -> 9).
    for method, cls, arg_name in (
        ("echo_excl_val_dep_model", ExcludedValidatedAndDependentModel, "m"),
        ("echo_excl_val_dep_before", ExcludedValidatedConfigBeforeModel, "m"),
        ("echo_excl_val_dep_pdc", ExcludedValidatedAndDependentPydanticDC, "d"),
    ):
        native = cls(name="bolt")
        assert native.units == "CM" and native.base == 8 and native.derived == 9
        dec = decode_call(
            NativeConstructionSignoffSeam, method, {"args": {arg_name: {"name": "bolt"}}}
        )[arg_name]
        assert dec == native
        assert dec.units == "CM" and dec.base == 8 and dec.derived == 9
        assert encode_return(NativeConstructionSignoffSeam, method, dec) == {"name": "bolt"}
        for bad_key in ("units", "base", "derived"):
            with pytest.raises(BadArgumentError):
                decode_call(
                    NativeConstructionSignoffSeam,
                    method,
                    {"args": {arg_name: {"name": "bolt", bad_key: 1}}},
                )

    # Case 5: Invalid canonical struct keys (e.g. shortLabel) raise ContractBindingError in both adapters;
    # valid alias short_label round-trips cleanly.
    with pytest.raises(ContractBindingError):
        PydanticModelAdapter.bind(BadCamelFieldModel)
    with pytest.raises(ContractBindingError):
        PydanticModelAdapter.bind(BadCamelAliasModel)
    with pytest.raises(ContractBindingError):
        DataclassAdapter.bind(BadCamelFieldDC)
    with pytest.raises(ContractBindingError):
        DataclassAdapter.bind(BadCamelAliasPydanticDC)

    m_valid = CamelAliasValidModel(short_label="ok")
    enc_vm = encode_call(NativeConstructionSignoffSeam, "echo_valid_alias_model", m=m_valid)
    assert enc_vm == {"args": {"m": {"short_label": "ok"}}}
    assert decode_call(NativeConstructionSignoffSeam, "echo_valid_alias_model", enc_vm)["m"] == m_valid

    d_valid = CamelAliasValidDC(shortLabel="ok")
    enc_vd = encode_call(NativeConstructionSignoffSeam, "echo_valid_alias_dc", d=d_valid)
    assert enc_vd == {"args": {"d": {"short_label": "ok"}}}
    assert decode_call(NativeConstructionSignoffSeam, "echo_valid_alias_dc", enc_vd)["d"] == d_valid
