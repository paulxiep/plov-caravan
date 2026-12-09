"""Unit tests for the description model, writer, reader and formatter (``wire/interface.md``)."""

from __future__ import annotations

import math
import random
import re
import struct
from pathlib import Path

import pytest

from caravan_rpc._description import (
    NO_DEFAULT,
    DeclaredError,
    Description,
    Diagnostic,
    Enum,
    Field,
    Identity,
    JsonObject,
    ListOf,
    MapOf,
    Method,
    Param,
    Ref,
    Scalar,
    Struct,
    Version,
    camel_case,
    digest_of,
    format,
    parse_version,
    read,
    spell_number,
    spell_string,
    utf16_units,
    write,
)

REPO = Path(__file__).resolve().parents[3]
ACCEPT = REPO / "conformance" / "wire" / "testdata" / "canonical" / "accept"


# --------------------------------------------------------------------------- #
# Number spelling: ECMAScript's Number-to-String                               #
# --------------------------------------------------------------------------- #

# Each right-hand side is what JavaScript's String(x) (and JSON.stringify) gives.
ECMASCRIPT_SPELLINGS = [
    (0.0, "0"),
    (-0.0, "0"),
    (1.0, "1"),
    (1, "1"),
    (-1, "-1"),
    (0.1, "0.1"),
    (-1.5, "-1.5"),
    (100.0, "100"),
    (4.35, "4.35"),
    (0.1 + 0.2, "0.30000000000000004"),
    (1e21, "1e+21"),
    (10**21, "1e+21"),
    (1e20, "100000000000000000000"),
    (1.2345678901234568e20, "123456789012345680000"),
    (1e16, "10000000000000000"),
    (9007199254740991, "9007199254740991"),
    (-9007199254740991, "-9007199254740991"),
    (2.0**53, "9007199254740992"),
    (1e-6, "0.000001"),
    (2.5e-5, "0.000025"),
    (0.000123, "0.000123"),
    (1e-7, "1e-7"),
    (1.5e-7, "1.5e-7"),
    (123e-20, "1.23e-18"),
    (1.5e300, "1.5e+300"),
    (5e-324, "5e-324"),
    (1.7976931348623157e308, "1.7976931348623157e+308"),
    (-1e21, "-1e+21"),
    (123456.789, "123456.789"),
    (1.0000000000000002, "1.0000000000000002"),
]


@pytest.mark.parametrize(("value", "spelled"), ECMASCRIPT_SPELLINGS)
def test_spell_number_matches_ecmascript(value, spelled):
    assert spell_number(value) == spelled


def test_spell_number_is_not_json_dumps_or_repr():
    # The cases the format names: Python's own spellings differ from each.
    assert repr(1e21) == "1e+21" and spell_number(1e21) == "1e+21"
    assert repr(1.0) == "1.0" and spell_number(1.0) == "1"
    assert repr(-0.0) == "-0.0" and spell_number(-0.0) == "0"
    assert repr(1e16) == "1e+16" and spell_number(1e16) == "10000000000000000"
    assert repr(1e-5) == "1e-05" and spell_number(1e-5) == "0.00001"


def test_spell_number_round_trips_and_is_shortest_for_random_doubles():
    rng = random.Random(20261209)
    for _ in range(20000):
        value = struct.unpack("<d", rng.getrandbits(64).to_bytes(8, "little"))[0]
        if not math.isfinite(value):
            continue
        spelled = spell_number(value)
        assert float(spelled) == value or (value == 0 and spelled == "0")
        digits = spelled.lstrip("-").split("e")[0].replace(".", "").strip("0")
        shortest = repr(abs(value)).split("e")[0].replace(".", "").strip("0")
        assert digits == shortest
        # ECMAScript writes no exponent exactly when 1e-6 <= |x| < 1e21.
        if value != 0:
            assert ("e" in spelled) == (not 1e-6 <= abs(value) < 1e21)


def test_spell_number_refuses_what_a_description_cannot_hold():
    with pytest.raises(ValueError):
        spell_number(math.inf)
    with pytest.raises(ValueError):
        spell_number(math.nan)
    with pytest.raises(ValueError):
        spell_number(2**53 + 1)  # not a double
    with pytest.raises(TypeError):
        spell_number(True)


# --------------------------------------------------------------------------- #
# UTF-16 order and string escapes                                               #
# --------------------------------------------------------------------------- #


def test_utf16_units_of_a_supplementary_character():
    assert utf16_units("\U00010000") == (0xD800, 0xDC00)
    assert utf16_units("a\U0001f600") == (0x61, 0xD83D, 0xDE00)


def test_utf16_order_differs_from_code_point_order():
    texts = ["", "\U00010000"]
    assert sorted(texts) == ["", "\U00010000"]  # code points
    assert sorted(texts, key=utf16_units) == ["\U00010000", ""]  # code units


def test_utf16_order_has_no_normalization():
    composed, decomposed = "é", "é"
    assert composed != decomposed
    assert sorted([composed, decomposed], key=utf16_units) == [decomposed, composed]


def test_utf16_units_agree_with_an_encoder_on_random_strings():
    rng = random.Random(7)
    alphabet = ["a", "z", "0", "é", "́", "￿", "", "\U00010000", "\U0010ffff", "\U0001f600"]
    for _ in range(2000):
        text = "".join(rng.choice(alphabet) for _ in range(rng.randint(0, 6)))
        encoded = text.encode("utf-16-be")
        units = tuple(int.from_bytes(encoded[i : i + 2], "big") for i in range(0, len(encoded), 2))
        assert utf16_units(text) == units


def test_map_keys_are_written_in_code_unit_order_not_insertion_or_numeric_order():
    description = Description(
        name="Sample",
        version=Version(1, 0, 0),
        methods=(
            Method("set", params=(Param("value", MapOf(Scalar("integer")), default={"2": 2, "10": 1}),)),
        ),
    )
    assert write(description) == (ACCEPT / "map-keys-integer-like.interface.json").read_bytes()
    utf16 = Description(
        name="Sample",
        version=Version(1, 0, 0),
        methods=(
            Method("set", params=(Param("value", MapOf(Scalar("integer")), default={"": 2, "\U00010000": 1}),)),
        ),
    )
    assert write(utf16) == (ACCEPT / "map-keys-utf16-order.interface.json").read_bytes()


@pytest.mark.parametrize(
    ("text", "spelled"),
    [
        ('a"b', '"a\\"b"'),
        ("a\\b", '"a\\\\b"'),
        ("\b\t\n\f\r", '"\\b\\t\\n\\f\\r"'),
        ("\x00\x1f", '"\\u0000\\u001f"'),
        ("\x7f/café\U0001f600", '"\x7f/café\U0001f600"'),
    ],
)
def test_spell_string_escapes_as_rfc_8785(text, spelled):
    assert spell_string(text) == spelled


# --------------------------------------------------------------------------- #
# Versions and identity                                                         #
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("text", ["0.0.0", "1.2.3", "1.2.9007199254740991", "9007199254740991.0.10"])
def test_version_grammar_accepts(text):
    assert str(Version.parse(text)) == text
    assert parse_version(text) == Version.parse(text)


@pytest.mark.parametrize(
    "text",
    [
        "01.2.0",
        "1.02.0",
        "1.2",
        "1.2.0.0",
        "1.2.0-rc1",
        "1.2.0+build",
        "+1.2.0",
        "-1.2.0",
        "1_0.2.0",
        "1.2.9007199254740992",
        "1.2.99999999999999999",
        "1.٢.0",
        " 1.2.0",
        "1.2.0 ",
        "1.2.0\n",
        "1..0",
        "",
        "v1.2.0",
    ],
)
def test_version_grammar_refuses(text):
    with pytest.raises(ValueError):
        Version.parse(text)


def test_version_bound_on_construction():
    with pytest.raises(ValueError):
        Version(0, 0, 2**53)
    with pytest.raises(TypeError):
        Version(True, 0, 0)


def test_version_serves_same_major_and_no_newer_minor_patch_ignored():
    provider = Version(1, 4, 0)
    assert provider.serves(Version(1, 4, 0))
    assert provider.serves(Version(1, 0, 9))
    assert provider.serves(Version(1, 4, 7))
    assert not provider.serves(Version(1, 5, 0))
    assert not provider.serves(Version(2, 0, 0))
    assert not provider.serves(Version(0, 4, 0))


def test_identity():
    identity = Identity.parse("Comments@1.4.0")
    assert identity == Identity("Comments", Version(1, 4, 0))
    assert str(identity) == "Comments@1.4.0"
    for bad in ("Comments", "comments@1.4.0", "Comments@1.4", "@1.4.0", "Comments@1.4.0@1"):
        with pytest.raises(ValueError):
            Identity.parse(bad)


# --------------------------------------------------------------------------- #
# The model and the writer                                                      #
# --------------------------------------------------------------------------- #


def comments() -> Description:
    """The worked description of ``wire/interface.md`` §2, built by hand in a deliberately scrambled order."""
    return Description(
        name="Comments",
        version=Version(1, 4, 0),
        methods=(
            Method(
                "post_comment",
                params=(
                    Param("body", Scalar("string")),
                    Param("parent_id", Scalar("string", nullable=True)),
                    Param("status", Ref("Status"), default="visible"),
                ),
                result=Ref("Comment"),
                errors=("RateLimited", "NotFound"),
            ),
            Method(
                "get_thread",
                params=(Param("id", Scalar("string")), Param("depth", Scalar("integer"), default=3)),
                result=Ref("Comment", nullable=True),
            ),
            Method("delete_comment", params=(Param("id", Scalar("string")),), errors=("NotFound",)),
        ),
        errors={"RateLimited": DeclaredError(Ref("RetryAfter")), "NotFound": DeclaredError()},
        types={
            "Status": Enum(("visible", "hidden")),
            "RetryAfter": Struct((Field("wait_ms", Scalar("integer")),)),
            "Comment": Struct(
                (
                    Field("status", Ref("Status")),
                    Field("replies", ListOf(Ref("Comment"))),
                    Field("parent_id", Scalar("string", nullable=True)),
                    Field("id", Scalar("string")),
                    Field("edited_by", Scalar("string", nullable=True), required=False),
                    Field("body", Scalar("string")),
                )
            ),
        },
    )


def test_writer_gives_the_worked_description_from_a_hand_built_model():
    data = (ACCEPT / "comments.interface.json").read_bytes()
    built = comments()
    assert write(built) == data
    assert read(data) == built
    assert hash(read(data)) == hash(built)
    assert built.digest == digest_of(data) == "sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440"
    assert str(built.identity) == "Comments@1.4.0"


def test_model_keeps_declared_parameter_order_and_references_by_name():
    description = read((ACCEPT / "comments.interface.json").read_bytes())
    get_thread = description.method("get_thread")
    assert [param.name for param in get_thread.params] == ["id", "depth"]
    assert get_thread.params[1].default == 3 and get_thread.params[0].default is NO_DEFAULT
    assert get_thread.result == Ref("Comment", nullable=True)
    replies = description.types["Comment"].field("replies")
    assert replies.schema == ListOf(Ref("Comment"))  # never expanded
    assert description.types["Comment"].field("edited_by").required is False
    assert description.errors["RateLimited"].details == Ref("RetryAfter")
    assert description.errors["NotFound"].details is None
    assert description.method("delete_comment").result is None


def test_model_values_are_immutable():
    description = comments()
    with pytest.raises(AttributeError):
        description.name = "Other"  # type: ignore[misc]
    with pytest.raises(TypeError):
        description.types["Extra"] = Enum(("a",))  # type: ignore[index]
    default = Param("v", MapOf(ListOf(Scalar("integer"))), default={"a": [1, 2]}).default
    assert isinstance(default, JsonObject) and default["a"] == (1, 2)


def test_defaults_compare_by_their_json_spelling():
    integer = Scalar("integer")
    assert Param("x", integer, default=1) == Param("x", integer, default=1.0)
    assert Param("x", integer, default=1) != Param("x", integer, default=True)
    assert Param("x", integer, default=0) != Param("x", integer, default=False)
    assert Param("x", integer, default=None) != Param("x", integer)
    assert Param("x", integer, default=-0.0).default == 0
    assert {Param("x", integer, default=1), Param("x", integer, default=1.0)} == {Param("x", integer, default=1)}


def test_write_leaves_empty_members_out_and_writes_pairs_in_order():
    description = Description(
        name="Sample",
        version=Version(1, 0, 0),
        methods=(Method("ping", params=(Param("x", ListOf(Scalar("bytes", True), nullable=True)),)),),
    )
    text = write(description).decode("utf-8")
    assert '"errors"' not in text and '"$defs"' not in text and '"result"' not in text
    assert re.search(r'"type": \[\n *"array",\n *"null"\n', text)
    assert re.search(r'"type": \[\n *"string",\n *"null"\n', text)
    assert '"contentEncoding": "base64"' in text
    assert read(write(description)) == description


# --------------------------------------------------------------------------- #
# Reader positions beyond the shared vectors                                     #
# --------------------------------------------------------------------------- #

MINIMAL = (ACCEPT / "minimal.interface.json").read_bytes()


def _diagnostic(data: bytes) -> Diagnostic:
    with pytest.raises(Diagnostic) as caught:
        read(data)
    return caught.value


def test_column_counts_utf8_bytes():
    # Line 5 is `      "name": "péng" ,`: the space before the comma is the 21st character but the 22nd byte.
    data = MINIMAL.replace(b'"name": "ping",', b'"name": "p\xc3\xa9ng" ,')
    diagnostic = _diagnostic(data)
    assert (diagnostic.rule, diagnostic.line, diagnostic.column, diagnostic.expected) == ("layout", 5, 22, ",")


def test_layout_expected_text_is_the_rest_of_the_accepted_whitespace_and_the_next_token():
    # A blank line: the departure is the second LF; the accepted form has the indentation and the key there.
    data = MINIMAL.replace(b'"Sample",\n', b'"Sample",\n\n')
    diagnostic = _diagnostic(data)
    assert (diagnostic.rule, diagnostic.line, diagnostic.column, diagnostic.expected) == (
        "layout",
        10,
        1,
        '  "schemaVersion"',
    )
    # No space after a colon: the space, then the value.
    data = MINIMAL.replace(b'"name": "Sample"', b'"name":"Sample"')
    diagnostic = _diagnostic(data)
    assert (diagnostic.rule, diagnostic.line, diagnostic.column, diagnostic.expected) == ("layout", 9, 10, ' "Sample"')


def _with_param(param: Param, **types) -> bytes:
    return write(Description(name="Sample", version=Version(1, 0, 0), methods=(Method("set", params=(param,)),), types=types))


@pytest.mark.parametrize(("value", "valid"), [("", True), ("QQ==", True), ("QUI=", True), ("QR==", False), ("QQ", False), ("QQ=", False), ("Q Q==", False), ("QQ==\n", False)])
def test_bytes_default_is_padded_standard_base64_in_its_one_spelling(value, valid):
    data = _with_param(Param("blob", Scalar("bytes"), default=value))
    if valid:
        assert read(data).methods[0].params[0].default == value
    else:
        assert _diagnostic(data).rule == "default-invalid"


def test_struct_written_in_place_is_inline_named_type_with_or_without_additional_properties():
    data = (ACCEPT / "minimal.interface.json").read_bytes().replace(
        b'"params": []',
        b'"params": [\n        {\n          "name": "x",\n          "schema": {\n            "properties": {},\n'
        b'            "type": "object"\n          }\n        }\n      ]',
    )
    assert _diagnostic(data).rule == "inline-named-type"


@pytest.mark.parametrize(
    ("result", "rule", "line", "column"),
    [
        # "$ref" is recognized by its key, so a number there is a value of the wrong JSON type.
        (b'{\n        "$ref": 5\n      }', "member-type", 8, 17),
        # A map's "additionalProperties" is a type; true is not one, and it does not make the map a struct.
        (b'{\n        "additionalProperties": true,\n        "type": "object"\n      }', "type-shape", 8, 33),
        # "properties" still marks a struct written in place, whatever "additionalProperties" holds.
        (
            b'{\n        "additionalProperties": true,\n        "properties": {},\n        "type": "object"\n      }',
            "inline-named-type",
            7,
            17,
        ),
        (
            b'{\n        "additionalProperties": false,\n        "properties": {},\n        "type": "object"\n      }',
            "inline-named-type",
            7,
            17,
        ),
        # Only a struct says "additionalProperties": false, so that marker is enough
        # even when "type" is absent or is not "object".
        (b'{\n        "additionalProperties": false\n      }', "inline-named-type", 7, 17),
        (b'{\n        "additionalProperties": false,\n        "type": "string"\n      }', "inline-named-type", 7, 17),
        (
            b'{\n        "additionalProperties": false,\n        "type": [\n          "object",\n          "null"\n'
            b"        ]\n      }",
            "inline-named-type",
            7,
            17,
        ),
    ],
)
def test_structure_rule_of_a_method_result(result, rule, line, column):
    assert b'"params": []' in MINIMAL
    data = MINIMAL.replace(b'"params": []', b'"params": [],\n      "result": ' + result, 1)
    diagnostic = _diagnostic(data)
    assert (diagnostic.rule, diagnostic.line, diagnostic.column) == (rule, line, column), diagnostic.message


def test_enum_values_not_a_list_is_member_type():
    # An enum's "enum" member is always a list, so a string there is a value of the wrong JSON type.
    top = b'{\n  "format"'
    assert MINIMAL.startswith(top)
    defs = b'{\n  "$defs": {\n    "Genre": {\n      "enum": "fiction",\n      "type": "string"\n    }\n  },\n  "format"'
    diagnostic = _diagnostic(MINIMAL.replace(top, defs, 1))
    assert (diagnostic.rule, diagnostic.line, diagnostic.column) == ("member-type", 4, 15), diagnostic.message


@pytest.mark.parametrize(
    ("entry", "rule"),
    [
        # An entry that identifies neither a struct nor an enum has no member that could be missing.
        (b"{}", "named-type-shape"),
        (b'{\n      "$ref": "#/$defs/Genre"\n    }', "named-type-shape"),
        (b'{\n      "$ref": 5\n    }', "named-type-shape"),
        # "type": "string" identifies an enum, which is missing "enum".
        (b'{\n      "type": "string"\n    }', "missing-member"),
    ],
)
def test_named_type_is_identified_before_a_member_is_missing(entry, rule):
    top = b'{\n  "format"'
    assert MINIMAL.startswith(top)
    defs = b'{\n  "$defs": {\n    "Genre": ' + entry + b'\n  },\n  "format"'
    diagnostic = _diagnostic(MINIMAL.replace(top, defs, 1))
    assert (diagnostic.rule, diagnostic.line, diagnostic.column) == (rule, 3, 14), diagnostic.message


def test_struct_default_follows_field_presence():
    point = Struct((Field("x", Scalar("integer")), Field("label", Scalar("string", nullable=True), required=False)))
    for value, rule in [
        ({"x": 1}, None),
        ({"x": 1, "label": None}, None),
        ({"x": 1, "label": "a"}, None),
        ({"label": "a"}, "default-invalid"),
        ({"x": 1, "y": 2}, "default-invalid"),
        ({"x": 1.5}, "default-invalid"),
        ({"x": True}, "default-invalid"),
    ]:
        data = _with_param(Param("p", Ref("Point"), default=value), Point=point)
        if rule is None:
            assert read(data).methods[0].params[0].default == value
        else:
            assert _diagnostic(data).rule == rule


def test_end_of_file_is_a_position():
    diagnostic = _diagnostic(MINIMAL[:-1])
    assert (diagnostic.rule, diagnostic.line, diagnostic.column, diagnostic.expected) == ("final-newline", 12, 2, "\n")
    diagnostic = _diagnostic(MINIMAL[:-3])
    assert (diagnostic.rule, diagnostic.line, diagnostic.column) == ("json-syntax", 11, 21)


def test_raw_control_character_in_a_string_is_json_syntax_at_that_byte():
    diagnostic = _diagnostic(MINIMAL.replace(b'"Sample"', b'"Sam\tple"'))
    assert (diagnostic.rule, diagnostic.line, diagnostic.column) == ("json-syntax", 9, 15)


def test_earlier_step_wins_over_earlier_position():
    # A layout fault on line 2 and a duplicate key on line 9: step 1 is reported.
    data = MINIMAL.replace(b'  "format": ', b'  "format":  ').replace(
        b'  "name": "Sample",', b'  "name": "Sample",\n  "name": "Sample",'
    )
    assert _diagnostic(data).rule == "duplicate-key"
    # A step-2 fault after a step-3 fault: step 2 is reported.
    data = MINIMAL.replace(b'"name": "Sample"', b'"name": "sample"').replace(b'"1.0.0"', b'"1.0.0" ')
    assert _diagnostic(data).rule == "layout"


def test_trailing_bytes_after_the_final_newline():
    diagnostic = _diagnostic(MINIMAL + b"  ")
    assert (diagnostic.rule, diagnostic.line, diagnostic.column, diagnostic.expected) == ("final-newline", 13, 1, "")


def test_leading_whitespace_is_layout_at_the_first_byte():
    diagnostic = _diagnostic(b"  " + MINIMAL)
    assert (diagnostic.rule, diagnostic.line, diagnostic.column, diagnostic.expected) == ("layout", 1, 1, "{")


def test_crlf_after_the_final_brace_is_line_ending():
    diagnostic = _diagnostic(MINIMAL[:-1] + b"\r\n")
    assert (diagnostic.rule, diagnostic.line, diagnostic.column) == ("line-ending", 12, 2)


# --------------------------------------------------------------------------- #
# The formatter                                                                 #
# --------------------------------------------------------------------------- #


def test_formatter_refuses_structure_and_meaning_faults():
    for data, rule in [
        (MINIMAL.replace(b'"Sample"', b'"sample"'), "name-pattern"),
        (MINIMAL.replace(b'"1.0.0"', b'"1.0"'), "version-grammar"),
        (
            MINIMAL.replace(b'      "params": []', b'      "params": [],\n      "errors": [\n        "Gone"\n      ]'),
            "dangling-error",
        ),
    ]:
        with pytest.raises(Diagnostic) as caught:
            format(data)
        assert caught.value.rule == rule


def test_formatter_rewrites_several_byte_form_faults_at_once():
    scrambled = b'\xef\xbb\xbf{"version":"1.0.0","name":"Sample","schemaVersion":"0.1.0","errors":{},\r\n'
    scrambled += b'"methods":[{"params":[],"name":"ping","result":{"type":"null"}}],"format":"build.caravanserai.interface"}'
    assert format(scrambled) == MINIMAL
    assert format(format(scrambled)) == MINIMAL


def test_formatter_spells_numbers_and_strings():
    data = (ACCEPT / "number-1e21.interface.json").read_bytes()
    assert format(data.replace(b"1e+21", b"1000000000000000000000.0")) == data
    data = (ACCEPT / "non-ascii-literal.interface.json").read_bytes()
    assert format(data.replace("é".encode(), b"\\u00E9")) == data


def test_camel_case():
    assert camel_case("user_id") == camel_case("user__id") == "userId"
    assert camel_case("item_2") == camel_case("item2") == "item2"
    assert camel_case("name_") == "name"
    assert camel_case("user_id") != camel_case("userid")
