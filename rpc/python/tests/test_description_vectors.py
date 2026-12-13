"""The shared description fixtures, read as bytes, against the Python reader, writer and formatter.

- ``conformance/wire/testdata/canonical/``: byte vectors for steps 1 and 2,
  with the binding rule, line, column and expected text, and the file the
  formatter must produce.
- ``testdata/interface/semantic/``: one fault of meaning (or a step-1 or
  step-2 fault) each, with the binding rule name.
- ``testdata/interface/schema/``: structural fixtures; the folder is the verdict, and
  ``reject-rules.json`` names the rule of each rejected one.
- ``conformance/testdata/descriptions/``: the ``Conformance`` descriptions.
- ``wire/interface.md`` §2: the worked description.
"""

from __future__ import annotations

import hashlib
import json
import re
from pathlib import Path

import pytest

from caravan_rpc._description import RULES, Description, Diagnostic, format, read, write

REPO = Path(__file__).resolve().parents[3]
CANONICAL = REPO / "conformance" / "wire" / "testdata" / "canonical"
SEMANTIC = REPO / "testdata" / "interface" / "semantic"
SCHEMA = REPO / "testdata" / "interface" / "schema"
DESCRIPTIONS = REPO / "conformance" / "testdata" / "descriptions"
DOCUMENT = REPO / "wire" / "interface.md"


def _expect(folder: Path) -> dict:
    return json.loads((folder / "expect.json").read_bytes().decode("utf-8"))


def _fixture_path(folder: Path, name: str) -> Path:
    for sub in ("accept", "reject", ""):
        path = folder / sub / name if sub else folder / name
        if path.is_file():
            return path
    raise AssertionError(f"{name} is listed in {folder / 'expect.json'} but no such file exists")


CANONICAL_EXPECT = _expect(CANONICAL)
SEMANTIC_EXPECT = _expect(SEMANTIC)
SCHEMA_ACCEPT = sorted(path.name for path in (SCHEMA / "accept").iterdir())
SCHEMA_REJECT = sorted(path.name for path in (SCHEMA / "reject").iterdir())
# The rule each structural reject is refused with. Not named expect.json: the JSON Schema
# check reads a folder holding an expect.json as a manifest instead of as accept/ and reject/.
SCHEMA_REJECT_RULES = json.loads((SCHEMA / "reject-rules.json").read_bytes().decode("utf-8"))


def _sha256(data: bytes) -> str:
    return "sha256:" + hashlib.sha256(data).hexdigest()


def _accepted(data: bytes) -> Description:
    description = read(data)
    assert write(description) == data, "write(read(b)) must be b"
    assert read(write(description)) == description, "read(write(d)) must be d"
    assert format(data) == data, "formatting an accepted file returns it unchanged"
    return description


# --------------------------------------------------------------------------- #
# The fixture sets are what this file expects                                  #
# --------------------------------------------------------------------------- #


def test_fixture_sets_were_found():
    # A lower bound, so a path that resolves to an empty or partial folder
    # fails here; the shared sets may grow without this file changing.
    assert len(CANONICAL_EXPECT) >= 65
    assert len(SEMANTIC_EXPECT) >= 67
    assert len(SCHEMA_ACCEPT) + len(SCHEMA_REJECT) >= 146


def test_every_canonical_file_is_listed():
    on_disk = {path.name for sub in ("accept", "reject") for path in (CANONICAL / sub).iterdir()}
    assert on_disk == set(CANONICAL_EXPECT)


def test_every_semantic_file_is_listed():
    on_disk = {path.name for path in SEMANTIC.iterdir() if path.name != "expect.json"}
    assert on_disk == set(SEMANTIC_EXPECT)


# --------------------------------------------------------------------------- #
# Canonical byte vectors                                                        #
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("name", sorted(CANONICAL_EXPECT))
def test_canonical_vector(name):
    expect = CANONICAL_EXPECT[name]
    data = _fixture_path(CANONICAL, name).read_bytes()
    if expect["verdict"] == "accept":
        description = _accepted(data)
        assert _sha256(data) == expect["digest"]
        assert description.digest == expect["digest"]
        return
    with pytest.raises(Diagnostic) as caught:
        read(data)
    diagnostic = caught.value
    assert (diagnostic.rule, diagnostic.line, diagnostic.column, diagnostic.expected) == (
        expect["rule"],
        expect["line"],
        expect["column"],
        expect["expected"],
    ), diagnostic.message
    assert diagnostic.message
    formatted = expect["formatted"]
    if formatted is None:
        assert not diagnostic.formattable
        with pytest.raises(Diagnostic) as refused:
            format(data)
        assert refused.value.rule == expect["rule"]
    else:
        assert diagnostic.formattable
        want = (CANONICAL / "accept" / formatted).read_bytes()
        assert format(data) == want


# --------------------------------------------------------------------------- #
# Semantic fixtures                                                             #
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("name", sorted(SEMANTIC_EXPECT))
def test_semantic_fixture(name):
    expect = SEMANTIC_EXPECT[name]
    data = (SEMANTIC / name).read_bytes()
    if expect["verdict"] == "accept":
        _accepted(data)
        return
    with pytest.raises(Diagnostic) as caught:
        read(data)
    assert caught.value.rule == expect["rule"], caught.value.message


# --------------------------------------------------------------------------- #
# Structural fixtures                                                           #
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("name", SCHEMA_ACCEPT)
def test_structural_accept(name):
    _accepted((SCHEMA / "accept" / name).read_bytes())


def test_every_structural_reject_has_a_rule():
    # Both directions: a file in reject/ with no rule, and a rule for a file that is not there.
    assert set(SCHEMA_REJECT) == set(SCHEMA_REJECT_RULES)
    assert set(SCHEMA_REJECT_RULES.values()) <= set(RULES)


@pytest.mark.parametrize("name", SCHEMA_REJECT)
def test_structural_reject(name):
    with pytest.raises(Diagnostic) as caught:
        read((SCHEMA / "reject" / name).read_bytes())
    assert caught.value.rule == SCHEMA_REJECT_RULES[name], caught.value.message


# --------------------------------------------------------------------------- #
# The Conformance descriptions and the worked description                      #
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("name", sorted(path.name for path in DESCRIPTIONS.glob("*.interface.json")))
def test_conformance_description_round_trips(name):
    data = (DESCRIPTIONS / name).read_bytes()
    description = _accepted(data)
    assert description.name == "Conformance"
    assert f"{description.identity}.interface.json".lower() == name.replace("conformance-", "conformance@")


def test_conformance_descriptions_present():
    assert len(list(DESCRIPTIONS.glob("*.interface.json"))) == 3


def _document_section(heading: bytes) -> bytes:
    text = DOCUMENT.read_bytes()
    start = text.index(heading)
    end = text.find(b"\n## ", start + len(heading))
    return text[start:] if end < 0 else text[start:end]


def test_worked_description_is_the_comments_file_and_round_trips():
    section = _document_section(b"## 2. A worked description")
    block = section[section.index(b"```json\n") + len(b"```json\n") :]
    block = block[: block.index(b"```\n")]
    assert block == (CANONICAL / "accept" / "comments.interface.json").read_bytes()
    description = _accepted(block)
    assert str(description.identity) == "Comments@1.4.0"
    assert description.digest == "sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440"
    assert description.digest.encode() in section


def test_rule_names_are_the_documents():
    section = _document_section(b"## 13. Diagnostics")
    names = re.findall(rb"^\| `([a-z0-9-]+)` \|", section, flags=re.MULTILINE)
    assert len(names) == 37
    assert [name.decode() for name in names] == list(RULES)
