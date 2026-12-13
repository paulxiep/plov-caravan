"""Export from annotations, the one comparison, the test helper and the describe command.

* The hand-written ``Conformance`` at ``1.2.0`` exports the committed bytes.
* Each form a description cannot state is refused at export, naming where;
  the same code keeps working on a wagon with no description.
* The comparison tells a missing, invalid or foreign file (``description-invalid``)
  from code that disagrees with it (``description-mismatch``), with a diff.
* ``python -m caravan_rpc.describe`` export, check and format.
"""

from __future__ import annotations

import dataclasses
import datetime
import enum
import os
import shutil
import subprocess
import sys
import typing
import uuid
from typing import Any, Literal, NamedTuple, NotRequired, TypedDict

import pytest
from interface_support import COMMITTED, PACKAGE_DIR, SHIPPED, TESTS_DIR, described, package
from pydantic import BaseModel, Field, RootModel

from caravan_rpc import RpcDeclaredError, _codec, _interface, raises, wagon
from caravan_rpc._description import ListOf, MapOf, Scalar, read, write
from caravan_rpc._interface import ExportError, export
from caravan_rpc.testing import assert_description

pkg = package()
Mode = pkg.Mode


def _bytes(path: str) -> bytes:
    with open(path, "rb") as handle:
        return handle.read()


# --------------------------------------------------------------------------- #
# The hand-written provider exports the committed file
# --------------------------------------------------------------------------- #


def test_shipped_copy_is_the_committed_file() -> None:
    assert _bytes(SHIPPED) == _bytes(COMMITTED)


def test_hand_written_provider_exports_the_committed_bytes_and_digest() -> None:
    committed = _bytes(COMMITTED)
    produced = write(export(pkg.Conformance, "1.2.0"))
    assert produced == committed
    assert export(pkg.Conformance, "1.2.0").digest == read(committed).digest
    assert read(committed).digest == "sha256:9a0f4acd1e391494fbfc30b4798719bc36689b7a3a082d73976059d40e084b14"
    assert_description(pkg.Conformance)


def test_marker_resolves_against_the_marker_file() -> None:
    assert _interface.description_path(pkg.Conformance) == os.path.normpath(SHIPPED)
    with pytest.raises(ValueError, match=r"\.interface\.json"):
        wagon(description="conformance.json")
    with pytest.raises(ValueError, match="relative"):
        wagon(description=os.path.abspath(SHIPPED))
    with pytest.raises(TypeError):
        wagon(description=b"x.interface.json")  # type: ignore[arg-type]


# --------------------------------------------------------------------------- #
# One declaration changed, the file held fixed
# --------------------------------------------------------------------------- #


class BinaryRecord(BaseModel):
    name: str
    payload: bytes
    note: str | None  # the file: omittable


class EchoCollections(BaseModel):
    items: list[str]
    counts: dict[str, int]
    mode: Mode
    record: BinaryRecord


@dataclasses.dataclass
class OtherDetails:
    field: str


class CardDeclined(RpcDeclaredError[OtherDetails]):
    pass


class ParamTypeChanged(pkg.Conformance):
    def echo_bytes(self, data: str) -> bytes: ...


class DefaultChanged(pkg.Conformance):
    async def async_echo(self, text: str, delay_ms: int = 5) -> str: ...


class NestedFieldChanged(pkg.Conformance):
    def echo_collections(
        self, items: list[str], counts: dict[str, int], mode: Mode, record: BinaryRecord
    ) -> EchoCollections: ...


class DetailsChanged(pkg.Conformance):
    @raises(CardDeclined, pkg.LimitExceeded)
    def fail_logical(self, code: str, message: str, with_details: bool = False) -> str: ...


class MethodAdded(pkg.Conformance):
    def extra(self) -> None: ...


CHANGED = {
    "parameter type": (ParamTypeChanged, '"contentEncoding": "base64",'),
    "default": (DefaultChanged, '"default": 5,'),
    "field of a nested named type": (NestedFieldChanged, '"note",'),
    "error details": (DetailsChanged, '"$ref": "#/$defs/OtherDetails"'),
    "method added": (MethodAdded, '"name": "extra",'),
}


@pytest.mark.parametrize("base, changed_line", list(CHANGED.values()), ids=list(CHANGED))
def test_one_declaration_changed_fails_with_a_diff(base: type, changed_line: str) -> None:
    cls = described(base, SHIPPED)
    with pytest.raises(AssertionError) as failed:
        assert_description(cls)
    message = str(failed.value)
    assert message.startswith("description-mismatch: Conformance: the code disagrees with ")
    assert "python -m caravan_rpc.describe check" in message
    assert f"--- {os.path.normpath(SHIPPED)}" in message and "+++ exported from " in message
    assert any(changed_line in line and line[:1] in "+-" for line in message.splitlines()), message
    comparison = _interface.compare(cls)
    assert comparison is not None and comparison.code == "description-mismatch"
    assert comparison.diff and comparison.diff in comparison.detail


# --------------------------------------------------------------------------- #
# Invalid files
# --------------------------------------------------------------------------- #


def _variant(tmp_path, data: bytes) -> type:
    path = tmp_path / "conformance.interface.json"
    path.write_bytes(data)
    return described(pkg.Conformance, str(path))


def _replace(old: str, new: str) -> bytes:
    text = _bytes(COMMITTED).decode()
    assert text.count(old) == 1
    return text.replace(old, new).encode()


INVALID = {
    "missing": (None, "there is no description file at"),
    "line endings": (_bytes(COMMITTED).replace(b"\n", b"\r\n"), ":1:2: line-ending:"),
    "four-space indent": (_replace('\n  "$defs"', '\n    "$defs"'), ":2:1: indentation:"),
    "unused type": (
        _replace(
            '"type": "object"\n    }\n  },\n  "errors"',
            '"type": "object"\n    },\n    "Zed": {\n      "enum": [\n        "a"\n      ],\n'
            '      "type": "string"\n    }\n  },\n  "errors"',
        ),
        "unused-type",
    ),
    "unused error": (_replace('"LimitExceeded": {}', '"LimitExceeded": {},\n    "Unused": {}'), "unused-error"),
    "another interface": (_replace('"name": "Conformance"', '"name": "Billing"'), "describes Billing, not Conformance"),
    "patch above the bound": (
        _replace('"version": "1.2.0"', '"version": "1.2.9007199254740992"'),
        "version-grammar",
    ),
}


@pytest.mark.parametrize("data, fault", list(INVALID.values()), ids=list(INVALID))
def test_invalid_file(tmp_path, data: bytes | None, fault: str) -> None:
    if data is None:
        cls = described(pkg.Conformance, str(tmp_path / "absent.interface.json"))
    else:
        cls = _variant(tmp_path, data)
    comparison = _interface.compare(cls)
    assert comparison is not None
    assert comparison.code == "description-invalid", comparison.detail
    assert fault in comparison.detail
    with pytest.raises(AssertionError, match="^description-invalid: Conformance: "):
        assert_description(cls)


def test_version_at_the_bound_is_accepted(tmp_path) -> None:
    cls = _variant(tmp_path, _replace('"version": "1.2.0"', '"version": "1.2.9007199254740991"'))
    comparison = _interface.compare(cls)
    assert comparison is not None and comparison.code is None
    assert str(comparison.described.identity) == "Conformance@1.2.9007199254740991"


def test_another_version_in_the_file_is_kept(tmp_path) -> None:
    # The version lives only in the file: the code exports at the file's version.
    cls = _variant(tmp_path, _replace('"version": "1.2.0"', '"version": "1.4.7"'))
    assert_description(cls)


def test_undescribed_wagon_has_no_comparison() -> None:
    @wagon
    class Plain:
        def ping(self) -> None: ...

    assert _interface.compare(Plain) is None
    assert _interface.verdicts([Plain]) == ()
    with pytest.raises(AssertionError, match="names no description"):
        assert_description(Plain)


# --------------------------------------------------------------------------- #
# Refused at export, naming where; fine without a description
# --------------------------------------------------------------------------- #


class WithFieldDefault(BaseModel):
    w: int = 5


@dataclasses.dataclass
class DataclassFieldDefault:
    label: str | None = "x"


class NotRequiredNotNullable(TypedDict):
    v: NotRequired[str]


class OmittableNotNullable(BaseModel):
    v: str = None  # type: ignore[assignment]


class Inner(BaseModel):
    when: datetime.datetime


class Middle(BaseModel):
    inner: Inner


class Outer(BaseModel):
    middle: Middle


class InnerId(BaseModel):
    id: uuid.UUID


class MiddleId(BaseModel):
    inner: InnerId


class OuterId(BaseModel):
    middle: MiddleId


class Level(enum.Enum):
    LOW = "low"


class Pair(NamedTuple):
    left: int
    right: int


class Root(RootModel[list[int]]):
    pass


class Box[T](BaseModel):
    item: T


@dataclasses.dataclass
class BareListField:
    items: typing.List  # noqa: UP006 - the bare alias is the subject


class Refusals:
    def typing_list_param(self, a: typing.List) -> None: ...  # noqa: UP006
    def typing_dict_param(self, a: typing.Dict) -> None: ...  # noqa: UP006
    def typing_list_result(self) -> typing.List: ...  # noqa: UP006
    def typing_list_field(self, a: BareListField) -> None: ...
    def field_default(self, a: WithFieldDefault) -> None: ...
    def dataclass_field_default(self, a: DataclassFieldDefault) -> None: ...
    def not_required(self, a: NotRequiredNotNullable) -> None: ...
    def omittable_not_nullable(self, a: OmittableNotNullable) -> None: ...
    def union(self, a: int | str) -> None: ...
    def union_with_none(self, a: int | str | None) -> None: ...
    def tuple_param(self, a: tuple[int, str]) -> None: ...
    def tuple_result(self) -> tuple[int, ...]: ...
    def set_param(self, a: set[str]) -> None: ...
    def frozenset_field(self, a: list[frozenset[int]]) -> None: ...
    def any_param(self, a: Any) -> None: ...
    def untyped_param(self, a) -> None: ...
    def untyped_result(self): ...
    def literal(self, a: Literal["a", "b"]) -> None: ...
    def default_invalid(self, n: int = "oops") -> None: ...  # type: ignore[assignment]
    def default_enum_invalid(self, level: Level = "high") -> None: ...  # type: ignore[assignment]
    def date_param(self, when: datetime.date) -> None: ...
    def date_result(self) -> datetime.datetime: ...
    def date_nested(self, a: Outer) -> None: ...
    def uuid_param(self, id: uuid.UUID) -> None: ...
    def uuid_result(self) -> uuid.UUID: ...
    def uuid_nested(self) -> OuterId: ...
    def kwargs(self, **rest: int) -> None: ...
    def named_tuple(self, a: Pair) -> None: ...
    def time_param(self, at: datetime.time) -> None: ...
    def timedelta_result(self) -> datetime.timedelta: ...
    def root_model(self, a: Root) -> None: ...
    def generic_model(self, a: Box[int]) -> None: ...


REFUSED = {
    "typing_list_param": "method typing_list_param, parameter a: an untyped list cannot be described",
    "typing_dict_param": "method typing_dict_param, parameter a: an untyped dict cannot be described",
    "typing_list_result": "method typing_list_result, result: an untyped list cannot be described",
    "typing_list_field": "named type BareListField, field items: an untyped list cannot be described",
    "named_tuple": "method named_tuple, parameter a: Pair: tuples cannot be described",
    "time_param": "method time_param, parameter at: datetime.time cannot be described; declare str",
    "timedelta_result": "method timedelta_result, result: datetime.timedelta cannot be described; declare str",
    "root_model": "method root_model, parameter a: Root: a RootModel cannot be described",
    "generic_model": "method generic_model, parameter a: Box[int]: a generic model cannot be described",
    "field_default": "named type WithFieldDefault, field w: a field default other than None",
    "dataclass_field_default": "named type DataclassFieldDefault, field label: a field default other than None",
    "not_required": "named type NotRequiredNotNullable, field v: a field that may be left out must be nullable",
    "omittable_not_nullable": "named type OmittableNotNullable, field v: a field that may be left out must be nullable",
    "union": "method union, parameter a: the union",
    "union_with_none": "method union_with_none, parameter a: the union",
    "tuple_param": "method tuple_param, parameter a: tuple[int, str]: tuples cannot be described",
    "tuple_result": "method tuple_result, result: tuple[int, ...]: tuples cannot be described",
    "set_param": "method set_param, parameter a: set[str]: sets cannot be described",
    "frozenset_field": "method frozenset_field, parameter a: frozenset[int]: sets cannot be described",
    "any_param": "method any_param, parameter a: an untyped value cannot be described",
    "untyped_param": "method untyped_param, parameter a: an untyped value cannot be described",
    "untyped_result": "method untyped_result, result: an untyped value cannot be described",
    "literal": "method literal, parameter a: Literal['a', 'b'] cannot be described; declare an enum.Enum",
    "default_invalid": "method default_invalid, parameter n: the default 'oops' is not a valid value of its type",
    "default_enum_invalid": "method default_enum_invalid, parameter level: the default 'high' is not a valid value",
    "date_param": "method date_param, parameter when: datetime.date cannot be described; declare str and convert at the boundary",
    "date_result": "method date_result, result: datetime.datetime cannot be described; declare str",
    "date_nested": "named type Inner, field when: datetime.datetime cannot be described; declare str and convert at the boundary",
    "uuid_param": "method uuid_param, parameter id: uuid.UUID cannot be described; declare str and convert at the boundary",
    "uuid_result": "method uuid_result, result: uuid.UUID cannot be described; declare str",
    "uuid_nested": "named type InnerId, field id: uuid.UUID cannot be described; declare str and convert at the boundary",
    "kwargs": "method kwargs, parameter rest: *args and **kwargs cannot be described",
}


def _one_method(name: str, described_: bool) -> type:
    member = Refusals.__dict__[name]
    cls = type("Refused", (), {name: member, "__module__": __name__})
    return wagon(cls) if not described_ else wagon(description="refused.interface.json")(cls)


@pytest.mark.parametrize("method, where", list(REFUSED.items()), ids=list(REFUSED))
def test_refused_at_export_naming_where(method: str, where: str) -> None:
    cls = _one_method(method, described_=True)
    with pytest.raises(ExportError) as refused:
        export(cls, "1.0.0")
    assert str(refused.value).startswith(f"Refused: {where}"), str(refused.value)


@pytest.mark.parametrize("method", [m for m in REFUSED if m != "kwargs"])
def test_refused_forms_keep_working_without_a_description(method: str) -> None:
    cls = _one_method(method, described_=False)
    _codec.bind_interface(cls)
    assert _interface.compare(cls) is None


def test_export_refusal_is_a_mismatch(tmp_path) -> None:
    cls = described(type("Base", (pkg.Conformance,), {"stamp": Refusals.__dict__["date_param"]}), SHIPPED)
    comparison = _interface.compare(cls)
    assert comparison is not None and comparison.code == "description-mismatch"
    assert "method stamp, parameter when: datetime.date cannot be described" in comparison.detail
    assert "python -m caravan_rpc.describe check" in comparison.detail


# --------------------------------------------------------------------------- #
# What export states: struct kinds, presence, enums, recursion, defaults
# --------------------------------------------------------------------------- #


class Status(enum.Enum):
    OPEN = "open"
    SHUT = "shut"


class Rank(enum.IntEnum):
    LOW = 1
    HIGH = 2


@dataclasses.dataclass
class Node:
    name: str
    children: list[Node]
    parent: Node | None = None


class Model(BaseModel):
    required: str
    nullable: str | None
    omittable: bytes | None = None
    aliased: int = Field(alias="wire_name")
    status: Status
    rank: Rank | None = None
    labels: dict[str, list[float]] | None


class Typed(TypedDict):
    required: str
    nullable: str | None
    omittable: NotRequired[Node | None]


class Kinds:
    def model(self, a: Model, b: Typed) -> Node | None: ...
    def defaults(
        self,
        limit: int = 20,
        *,
        query: str,
        tags: list[str] = ["a", "b"],  # noqa: B006 — a list default, as an author writes it
        status: Status = Status.SHUT,
        blob: bytes = b"hi",
        ratio: float = 1,
        maybe: str | None = None,
    ) -> list[Model]: ...


def test_export_states_what_the_codec_binds() -> None:
    cls = wagon(type("Kinds", (Kinds,), {}))
    description = export(cls, "0.1.0")
    assert read(write(description)) == description
    types = description.types
    model = types["Model"]
    assert {f.name: f.required for f in model.fields} == {
        "required": True,
        "nullable": True,
        "omittable": False,
        "wire_name": True,
        "status": True,
        "rank": False,
        "labels": True,
    }
    assert types["Status"].values == ("open", "shut")
    assert types["Rank"].values == ("HIGH", "LOW")  # an int enum travels by member name
    assert {f.name: f.required for f in types["Typed"].fields} == {
        "required": True,
        "nullable": True,
        "omittable": False,
    }
    node = types["Node"]
    assert node.field("children").schema.items.name == "Node"  # recursion by name
    assert node.field("parent").schema.nullable and not node.field("parent").required
    assert model.field("omittable").schema == Scalar("bytes", nullable=True)
    assert model.field("labels").schema == MapOf(ListOf(Scalar("number")), nullable=True)
    defaults = description.method("defaults")
    assert [p.name for p in defaults.params] == ["limit", "query", "tags", "status", "blob", "ratio", "maybe"]
    assert [p.default for p in defaults.params if p.has_default] == [20, ("a", "b"), "shut", "aGk=", 1, None]
    assert not defaults.params[1].has_default
    assert description.method("model").result.nullable


def test_declared_errors_are_exported_per_method() -> None:
    description = export(pkg.Conformance, "1.2.0")
    assert description.method("fail_logical").errors == ("CardDeclined", "LimitExceeded")
    assert description.errors["LimitExceeded"].details is None
    assert description.errors["CardDeclined"].details.name == "CardDeclinedDetails"
    assert description.method("ping").errors == ()


def test_raises_takes_declared_errors_only() -> None:
    with pytest.raises(TypeError):
        raises(ValueError)
    with pytest.raises(TypeError):
        raises(RpcDeclaredError)


# --------------------------------------------------------------------------- #
# python -m caravan_rpc.describe
# --------------------------------------------------------------------------- #

MODULE = '''
from __future__ import annotations

import typing

from caravan_rpc import wagon


@wagon(description="{path}")
class Notes:
    def add(self, text: str, pinned: bool = False) -> int: ...
{extra}
'''


def _module(tmp_path, *, path: str = "notes.interface.json", extra: str = "") -> None:
    (tmp_path / "notes_mod.py").write_text(MODULE.format(path=path, extra=extra))


def _describe(cwd, *args: str, stdout: Any = subprocess.PIPE) -> subprocess.CompletedProcess[str]:
    env = dict(os.environ, PYTHONPATH=str(cwd), PYTHONDONTWRITEBYTECODE="1")
    return subprocess.run(
        [sys.executable, "-m", "caravan_rpc.describe", *args],
        cwd=cwd,
        env=env,
        stdout=stdout,
        stderr=subprocess.PIPE,
        text=True,
        check=False,
    )


def test_describe_export_creates_keeps_and_bumps_the_version(tmp_path) -> None:
    _module(tmp_path)
    first = _describe(tmp_path, "export", "notes_mod:Notes")
    assert first.returncode == 2 and "the first export needs --version" in first.stderr
    assert not (tmp_path / "notes.interface.json").exists()

    created = _describe(tmp_path, "export", "notes_mod:Notes", "--version", "1.0.0")
    assert created.returncode == 0, created.stderr
    data = (tmp_path / "notes.interface.json").read_bytes()
    assert read(data).version.minor == 0 and created.stdout.startswith("wrote ")

    kept = _describe(tmp_path, "export", "notes_mod:Notes")
    assert kept.returncode == 0 and kept.stdout.startswith("unchanged ") and "Notes@1.0.0" in kept.stdout

    _module(tmp_path, extra="    def count(self) -> int: ...\n")
    again = _describe(tmp_path, "export", "notes_mod:Notes")
    assert again.returncode == 0 and "Notes@1.0.0" in again.stdout
    assert str(read((tmp_path / "notes.interface.json").read_bytes()).version) == "1.0.0"

    bumped = _describe(tmp_path, "export", "notes_mod:Notes", "--version", "1.1.0")
    assert bumped.returncode == 0 and "Notes@1.1.0" in bumped.stdout
    assert str(read((tmp_path / "notes.interface.json").read_bytes()).version) == "1.1.0"

    bad = _describe(tmp_path, "export", "notes_mod:Notes", "--version", "1.01.0")
    assert bad.returncode == 2 and "--version" in bad.stderr


def test_describe_check_prints_the_verdict(tmp_path) -> None:
    _module(tmp_path)
    assert _describe(tmp_path, "export", "notes_mod:Notes", "--version", "2.0.0").returncode == 0
    ok = _describe(tmp_path, "check", "notes_mod:Notes")
    assert ok.returncode == 0 and ok.stdout.startswith("Notes@2.0.0 sha256:")

    _module(tmp_path, extra="    def count(self) -> int: ...\n")
    changed = _describe(tmp_path, "check", "notes_mod:Notes")
    assert changed.returncode == 1 and changed.stdout == ""
    assert changed.stderr.startswith("description-mismatch: Notes: the code disagrees with ")
    assert '+      "name": "count",' in changed.stderr

    (tmp_path / "notes.interface.json").write_bytes(b"{}\n")
    broken = _describe(tmp_path, "check", "notes_mod:Notes")
    assert broken.returncode == 1 and "description-invalid: Notes:" in broken.stderr
    assert "notes.interface.json:1:1: missing-member:" in broken.stderr

    os.remove(tmp_path / "notes.interface.json")
    missing = _describe(tmp_path, "check", "notes_mod:Notes")
    assert missing.returncode == 1 and "there is no description file at" in missing.stderr

    assert _describe(tmp_path, "check", "notes_mod:Nope").returncode == 2
    assert _describe(tmp_path, "check", "no_such_module:Notes").returncode == 2


def test_describe_never_exits_zero_when_it_could_not_write(tmp_path) -> None:
    (tmp_path / "blocked").write_text("a file where a directory belongs")
    _module(tmp_path, path="blocked/notes.interface.json")
    failed = _describe(tmp_path, "export", "notes_mod:Notes", "--version", "1.0.0")
    assert failed.returncode == 2 and "cannot write" in failed.stderr

    _module(tmp_path)
    assert _describe(tmp_path, "export", "notes_mod:Notes", "--version", "1.0.0").returncode == 0
    with open(os.devnull if sys.platform == "win32" else "/dev/full", "w") as full:
        for args in (("check", "notes_mod:Notes"), ("format", "notes.interface.json")):
            result = _describe(tmp_path, *args, stdout=full)
            assert result.returncode == 2, (args, result.stderr)
            assert "cannot write the output" in result.stderr


def test_describe_format(tmp_path) -> None:
    crlf = tmp_path / "crlf.interface.json"
    crlf.write_bytes(_bytes(COMMITTED).replace(b"\n", b"\r\n"))
    shown = subprocess.run(
        [sys.executable, "-m", "caravan_rpc.describe", "format", str(crlf)],
        capture_output=True,
        check=False,
    )
    assert shown.returncode == 0 and shown.stdout == _bytes(COMMITTED)
    assert crlf.read_bytes() != _bytes(COMMITTED)
    assert _describe(tmp_path, "format", "--write", str(crlf)).returncode == 0
    assert crlf.read_bytes() == _bytes(COMMITTED)

    unused = tmp_path / "unused.interface.json"
    unused.write_bytes(_replace('"LimitExceeded": {}', '"LimitExceeded": {},\n    "Unused": {}'))
    refused = _describe(tmp_path, "format", str(unused))
    assert refused.returncode == 1 and ": unused-error: " in refused.stderr
    assert _describe(tmp_path, "format", str(tmp_path / "absent.interface.json")).returncode == 2


def test_describe_check_from_another_directory(tmp_path) -> None:
    copy = tmp_path / "pkg"
    shutil.copytree(PACKAGE_DIR, copy / "conformance_described")
    elsewhere = tmp_path / "elsewhere"
    elsewhere.mkdir()
    env = dict(os.environ, PYTHONPATH=str(copy))
    run = subprocess.run(
        [sys.executable, "-m", "caravan_rpc.describe", "check", "conformance_described:Conformance"],
        cwd=elsewhere,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    assert run.returncode == 0, run.stderr
    assert run.stdout.startswith("Conformance@1.2.0 sha256:9a0f4acd")
    assert TESTS_DIR not in run.stdout


BARE_ALIASES = {
    "typing.List": ("    def bad(self, a: typing.List) -> None: ...\n", "method bad, parameter a: an untyped list"),
    "typing.Dict": ("    def bad(self, a: typing.Dict) -> None: ...\n", "method bad, parameter a: an untyped dict"),
}


def _one_line_refusal(run: subprocess.CompletedProcess[str], text: str) -> None:
    assert run.returncode == 1 and run.stdout == "", (run.stdout, run.stderr)
    assert "Traceback" not in run.stderr
    assert len(run.stderr.splitlines()) == 1 and text in run.stderr, run.stderr


@pytest.mark.parametrize("alias", list(BARE_ALIASES))
def test_describe_export_and_check_refuse_a_bare_alias_in_one_line(tmp_path, alias: str) -> None:
    extra, text = BARE_ALIASES[alias]
    _module(tmp_path, extra=extra)
    exported = _describe(tmp_path, "export", "notes_mod:Notes", "--version", "1.0.0")
    _one_line_refusal(exported, text)
    assert not (tmp_path / "notes.interface.json").exists()

    _module(tmp_path)
    assert _describe(tmp_path, "export", "notes_mod:Notes", "--version", "1.0.0").returncode == 0
    _module(tmp_path, extra=extra)
    _one_line_refusal(_describe(tmp_path, "export", "notes_mod:Notes"), text)
    checked = _describe(tmp_path, "check", "notes_mod:Notes")
    _one_line_refusal(checked, text)
    assert checked.stderr.startswith("description-mismatch: Notes: ")
