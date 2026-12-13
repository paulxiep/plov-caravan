"""Typed callers generated from a description (``python -m caravan_rpc.describe generate``).

Every accepted description of the shared corpus is generated, imported,
type-checked, generated again with no difference, and exported back to its
own bytes. A generated caller is pinned to the description it was generated
from: its header comes from the module's literals, and a shipped file that
differs stops the client before any request.
"""

from __future__ import annotations

import base64
import importlib.util
import inspect
import json
import os
import shutil
import subprocess
import sys
import uuid
from pathlib import Path
from types import ModuleType
from typing import Any

import pytest
from interface_support import REPO, Stub, only

from caravan_rpc import RpcContractError, RpcDeclaredError, RpcRemoteError, _generate, _interface, _registry
from caravan_rpc._description import (
    DeclaredError,
    Description,
    Diagnostic,
    Enum,
    Field,
    ListOf,
    MapOf,
    Method,
    Param,
    Ref,
    Scalar,
    Struct,
    Version,
    read,
    write,
)
from caravan_rpc.describe import main as describe

DESCRIPTIONS = Path(REPO, "conformance", "testdata", "descriptions")
CANONICAL_ACCEPT = Path(REPO, "conformance", "wire", "testdata", "canonical", "accept")
SCHEMA_ACCEPT = Path(REPO, "testdata", "interface", "schema", "accept")
SEMANTIC = Path(REPO, "testdata", "interface", "semantic")


def _corpus() -> list[Path]:
    semantic = json.loads((SEMANTIC / "expect.json").read_bytes())
    files = sorted(DESCRIPTIONS.glob("*.interface.json"))
    files += sorted(CANONICAL_ACCEPT.glob("*.interface.json"))
    files += sorted(SCHEMA_ACCEPT.glob("*.interface.json"))
    files += sorted(SEMANTIC / name for name, entry in semantic.items() if entry["verdict"] == "accept")
    return files


CORPUS = _corpus()
CORPUS_IDS = [f"{path.parent.name}/{path.name}" for path in CORPUS]


# A description whose names collide with Python: keywords as a method, as
# parameters, as struct fields, as a named type and as an error; a named type
# with the interface's name; methods and fields named like builtins; enum
# values that are no identifiers.
ESCAPES = Description(
    "Item",
    Version(1, 0, 0),
    methods=(
        Method(
            "import",
            (
                Param("from", Scalar("string")),
                Param("class_", Scalar("integer"), 2),
                Param("lambda", Ref("None")),
            ),
            Ref("Item"),
            ("True",),
        ),
        Method("list", (), MapOf(Ref("Kind"))),
        Method("str", (Param("list", ListOf(Scalar("string"))),), Scalar("string")),
    ),
    errors={"True": DeclaredError(Ref("None"))},
    types={
        "Item": Struct((Field("int", Scalar("integer")), Field("kind", Ref("Kind")), Field("str", Scalar("string")))),
        "Kind": Enum(("", "1x", "A", "a", "a-b", "a_b", "class")),
        "None": Struct(
            (
                Field("class", Scalar("integer", nullable=True), required=False),
                Field("from", Scalar("string")),
                Field("str", Scalar("string")),
            )
        ),
    },
)
ESCAPES_BYTES = write(ESCAPES)
ESCAPES_FILE = "item.interface.json"


def _nested(depth: int) -> dict:
    value: dict = {}
    for _ in range(depth - 1):
        value = {"next": value}
    return value


# Defaults at the boundary of the literal rule: nested 32 deep (one literal)
# and 33 deep (built in steps), a nullable list among the steps.
DEEP = Description(
    "Deep",
    Version(1, 0, 0),
    methods=(
        Method("at_limit", (Param("tree", Ref("Tree"), _nested(32)),)),
        Method("over_limit", (Param("tree", Ref("Tree", nullable=True), _nested(33)),)),
        Method("listed", (Param("trees", ListOf(Ref("Tree"), nullable=True), [_nested(33), {}]),)),
    ),
    types={"Tree": Struct((Field("next", Ref("Tree", nullable=True), required=False),))},
)
DEEP_BYTES = write(DEEP)
DEEP_FILE = "deep.interface.json"


# Wire names that a generated method would otherwise collide with: a
# parameter "self" (the receiver's name) and, in another method, "self_"; a
# keyword and, in another method, its escaped form; "cls"; a method named
# "self". (Siblings "self" and "self_" share one camelCase form, which the
# format refuses.) The same bytes are the shared accept vector
# reserved-names.interface.json.
RESERVED = Description(
    "Names",
    Version(1, 0, 0),
    methods=(
        Method("call", (Param("self", Scalar("string")), Param("cls", Scalar("boolean"))), Scalar("string")),
        Method("move", (Param("from", Scalar("string")), Param("to", Scalar("string"))), Scalar("string")),
        Method("put", (Param("self_", Scalar("integer")), Param("from_", Scalar("string"))), Scalar("string")),
        Method("self", (), Scalar("string")),
    ),
)
RESERVED_BYTES = write(RESERVED)
RESERVED_FILE = "names.interface.json"
# A method named "self_", whose parameter is "self__".
RESERVED_METHOD = Description(
    "Names",
    Version(1, 0, 0),
    methods=(Method("self_", (Param("self__", Scalar("string")),), Scalar("string")),),
)
RESERVED_METHOD_BYTES = write(RESERVED_METHOD)


# Types whose lists and maps nest as deep as the format allows, in every
# position an annotation takes. The depth is found by construction: the
# deepest the reader accepts, one more level being refused.
def _deep_type(depth: int, mixed: bool = False) -> Any:
    schema: Any = Scalar("string")
    for level in range(depth):
        if mixed and level % 2:
            schema = MapOf(schema, nullable=level % 3 == 0)
        else:
            schema = ListOf(schema, nullable=mixed and level % 3 == 0)
    return schema


def _deep_value(depth: int) -> Any:
    value: Any = "x"
    for _ in range(depth):
        value = [value]
    return value


DEEP_POSITIONS: dict[str, Any] = {
    "result": lambda n: Description("Deep", Version(1, 0, 0), (Method("get", (), _deep_type(n)),)),
    "parameter": lambda n: Description("Deep", Version(1, 0, 0), (Method("put", (Param("value", _deep_type(n)),)),)),
    "struct field": lambda n: Description(
        "Deep",
        Version(1, 0, 0),
        (Method("get", (), Ref("Box")),),
        types={"Box": Struct((Field("value", _deep_type(n)),))},
    ),
    "error details": lambda n: Description(
        "Deep",
        Version(1, 0, 0),
        (Method("get", (), None, ("Oops",)),),
        errors={"Oops": DeclaredError(_deep_type(n))},
    ),
    "mixed lists and maps": lambda n: Description(
        "Deep", Version(1, 0, 0), (Method("get", (), _deep_type(n, mixed=True)),)
    ),
    "parameter with a default": lambda n: Description(
        "Deep", Version(1, 0, 0), (Method("put", (Param("value", _deep_type(n), _deep_value(n)),)),)
    ),
}


def _deepest(build: Any) -> int:
    depth = 1
    while True:
        try:
            read(write(build(depth + 1)))
        except Diagnostic as refused:
            assert refused.rule == "json-syntax", refused
            return depth
        depth += 1


DEEP_CASES = {position: build(_deepest(build)) for position, build in DEEP_POSITIONS.items()}
# The reported case: a result of 201 nested lists.
DEEP_CASES["201 nested lists as a result"] = DEEP_POSITIONS["result"](201)


# --------------------------------------------------------------------------- #
# Helpers
# --------------------------------------------------------------------------- #


def _write_package(root: Path, package: str, data: bytes, file_name: str) -> Path:
    """Generate the caller of ``data`` into ``root/package`` as the command does."""
    directory = root / package
    directory.mkdir(parents=True)
    (directory / "__init__.py").write_bytes(b"")
    source = root / f"source-{package}" / file_name
    source.parent.mkdir()
    source.write_bytes(data)
    assert describe(["generate", str(source), "--out", str(directory)]) == 0
    return directory


@pytest.fixture
def load(tmp_path: Path):
    """Generate a caller into a fresh package and import it; forgotten afterwards."""
    names: list[str] = []

    def _load(data: bytes, file_name: str, edit: Any = None) -> ModuleType:
        package = f"generated_{uuid.uuid4().hex}"
        directory = _write_package(tmp_path, package, data, file_name)
        module_file = directory / (_generate.module_name(read(data)) + ".py")
        if edit is not None:
            module_file.write_bytes(edit(module_file.read_bytes()))
        package_module = importlib.util.module_from_spec(
            importlib.util.spec_from_file_location(package, directory / "__init__.py")
        )
        sys.modules[package] = package_module
        name = f"{package}.{module_file.stem}"
        spec = importlib.util.spec_from_file_location(name, module_file)
        module = importlib.util.module_from_spec(spec)
        sys.modules[name] = module
        names.extend([package, name])
        spec.loader.exec_module(module)
        module.__dict__["DIRECTORY"] = directory
        return module

    yield _load
    for name in names:
        sys.modules.pop(name, None)


@pytest.fixture
def stub():
    peer = Stub()
    yield peer
    peer.close()


def _interface_class(module: ModuleType) -> type:
    found = [
        value
        for value in vars(module).values()
        if isinstance(value, type) and value.__dict__.get("__caravan_pin__") is not None
    ]
    assert len(found) == 1
    return found[0]


def _conformance(version: str) -> bytes:
    return (DESCRIPTIONS / f"conformance-{version}.interface.json").read_bytes()


# --------------------------------------------------------------------------- #
# The corpus: generate, import, export; regenerate; type-check
# --------------------------------------------------------------------------- #


def test_the_corpus_is_all_there() -> None:
    # Every file of the four folders that the reader accepts is in the corpus,
    # so a description added later is generated too; and the corpus never
    # shrinks below what it held when this test was written.
    covered = set(CORPUS)
    for folder in (DESCRIPTIONS, CANONICAL_ACCEPT, CANONICAL_ACCEPT.parent / "reject", SCHEMA_ACCEPT, SEMANTIC):
        for path in folder.glob("*.json"):
            if path.name == "expect.json":
                continue
            try:
                read(path.read_bytes())
            except ValueError:
                continue
            assert path in covered, path
    assert len(CORPUS) >= 43, CORPUS_IDS


@pytest.mark.parametrize("path", CORPUS, ids=CORPUS_IDS)
def test_generate_import_export_gives_the_same_bytes(load, path: Path) -> None:
    data = path.read_bytes()
    described = read(data)
    module = load(data, path.name)
    cls = _interface_class(module)
    assert (module.INTERFACE_NAME, module.INTERFACE_VERSION, module.INTERFACE_DIGEST) == (
        described.name,
        str(described.version),
        described.digest,
    )
    assert cls.__caravan_pin__ == (described.name, str(described.version), described.digest)
    assert write(_interface.export(cls, described.version)) == data
    assert (module.DIRECTORY / path.name).read_bytes() == data


@pytest.mark.parametrize("path", CORPUS, ids=CORPUS_IDS)
def test_generating_again_gives_no_difference(tmp_path: Path, path: Path, monkeypatch) -> None:
    data = path.read_bytes()
    module = _generate.module_name(read(data)) + ".py"
    first, second = tmp_path / "first", tmp_path / "second"
    assert describe(["generate", str(path), "--out", str(first)]) == 0
    # Again, from another working directory and with a relative path.
    monkeypatch.chdir(path.parent)
    assert describe(["generate", path.name, "--out", str(second)]) == 0
    text = (first / module).read_bytes()
    assert text == (second / module).read_bytes()
    assert (first / path.name).read_bytes() == (second / path.name).read_bytes() == data
    assert b"\r" not in text and text.endswith(b"\n") and not text.endswith(b"\n\n")
    assert text.decode("ascii")  # every literal is escaped to ASCII
    assert text.decode() == _generate.generate(read(data), data, path.name)


@pytest.fixture(scope="module")
def generated_corpus(tmp_path_factory) -> Path:
    """Every corpus caller and the callers built in this file, each in its own package."""
    root = tmp_path_factory.mktemp("callers")
    for index, path in enumerate(CORPUS):
        _write_package(root, f"caller_{index}", path.read_bytes(), path.name)
    _write_package(root, "caller_escapes", ESCAPES_BYTES, ESCAPES_FILE)
    _write_package(root, "caller_deep", DEEP_BYTES, DEEP_FILE)
    _write_package(root, "caller_reserved", RESERVED_BYTES, RESERVED_FILE)
    _write_package(root, "caller_reserved_method", RESERVED_METHOD_BYTES, RESERVED_FILE)
    for index, described in enumerate(DEEP_CASES.values()):
        _write_package(root, f"caller_nested_{index}", write(described), DEEP_FILE)
    return root


def test_generated_callers_pass_the_type_checker_in_strict_mode(generated_corpus: Path) -> None:
    pytest.importorskip("mypy", reason="the type checker is installed in the development image")
    modules = sorted(generated_corpus.glob("caller_*/*_caller.py"))
    assert len(modules) == len(CORPUS) + 4 + len(DEEP_CASES)
    result = subprocess.run(
        [sys.executable, "-m", "mypy", "--strict", "--no-incremental", "--cache-dir", os.devnull, "."],
        cwd=generated_corpus,
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == 0, result.stdout + result.stderr
    assert f"no issues found in {2 * len(modules)} source files" in result.stdout


def test_generated_callers_pass_the_linter(generated_corpus: Path) -> None:
    ruff = shutil.which("ruff")
    if ruff is None:
        pytest.skip("ruff is installed in the development image")
    result = subprocess.run(
        [ruff, "check", "--no-cache", "--target-version", "py312", "--select", "E,F,W,B,UP", "--ignore", "E501", "."],
        cwd=generated_corpus,
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == 0, result.stdout + result.stderr


def test_generated_text_does_not_depend_on_mapping_order() -> None:
    reordered = Description(
        ESCAPES.name,
        ESCAPES.version,
        tuple(reversed(ESCAPES.methods)),
        dict(reversed(list(ESCAPES.errors.items()))),
        dict(reversed(list(ESCAPES.types.items()))),
    )
    assert write(reordered) == ESCAPES_BYTES
    assert _generate.generate(reordered, ESCAPES_BYTES, ESCAPES_FILE) == _generate.generate(
        ESCAPES, ESCAPES_BYTES, ESCAPES_FILE
    )


def test_the_generator_takes_only_the_exact_bytes_and_a_bare_file_name() -> None:
    data = _conformance("1.2.0")
    described = read(data)
    with pytest.raises(ValueError, match="exact form"):
        _generate.generate(described, data.replace(b"\n", b"\r\n"), "c.interface.json")
    for name in ("c.json", ".interface.json", "dir/c.interface.json", "dir\\c.interface.json"):
        with pytest.raises(ValueError, match="bare name"):
            _generate.generate(described, data, name)


# --------------------------------------------------------------------------- #
# What a generated module states
# --------------------------------------------------------------------------- #


def test_the_conformance_caller(load) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    assert module.__name__.endswith(".conformance_caller")
    cls = module.Conformance
    assert cls.__caravan_description__ == str(module.DIRECTORY / "conformance-1.2.0.interface.json")
    # Structs are TypedDicts keyed by wire names, in the three field states.
    record = module.BinaryRecord
    assert record.__required_keys__ == {"name", "payload"} and record.__optional_keys__ == {"note"}
    assert module.EchoScalars.__required_keys__ == {"s", "n", "f", "flag", "maybe"}
    assert [m.value for m in module.Mode] == ["fast", "safe"]
    assert module.CardDeclined.details_type() is module.CardDeclinedDetails
    assert module.LimitExceeded.details_type() is None
    assert issubclass(module.CardDeclined, RpcDeclaredError)
    assert _interface.raises_of(cls, "fail_logical") == (module.CardDeclined, module.LimitExceeded)
    # Parameters keep their declared order and defaults.
    signature = inspect.signature(cls.echo_optional)
    assert list(signature.parameters) == ["self", "req", "label", "tag", "count"]
    assert [p.default for p in list(signature.parameters.values())[2:]] == ["default", None, 7]


def test_a_required_parameter_after_a_defaulted_one_is_keyword_only(load, stub) -> None:
    data = (SEMANTIC / "default-before-required.interface.json").read_bytes()
    module = load(data, "default-before-required.interface.json")
    parameters = inspect.signature(module.Sample.set).parameters
    assert list(parameters) == ["self", "mode", "value"]
    assert parameters["mode"].default == "fast"
    assert parameters["value"].kind is inspect.Parameter.KEYWORD_ONLY
    only(module.Sample)
    module.connect(url=stub.url).set(value=3)
    module.connect(url=stub.url).set("safe", value=4)
    assert [r["body"] for r in stub.requests] == [{"args": {"value": 3}}, {"args": {"mode": "safe", "value": 4}}]


def test_a_defaulted_parameter_left_out_is_not_sent(load, stub) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    only(module.Conformance)
    stub.answer = {"ok": True, "result": {"req": "r", "label": "default", "tag": None, "count": 7}}
    result = module.connect(url=stub.url).echo_optional("r")
    assert result == {"req": "r", "label": "default", "tag": None, "count": 7}
    assert stub.requests[0]["body"] == {"args": {"req": "r"}}


def test_names_that_collide_with_python_are_escaped_and_keep_their_wire_names(load, stub) -> None:
    module = load(ESCAPES_BYTES, ESCAPES_FILE)
    cls = module.Item
    assert write(_interface.export(cls, "1.0.0")) == ESCAPES_BYTES
    # Classes: a keyword gains "_", a named type with the interface's name too;
    # each keeps its wire name as __name__.
    assert (module.None_.__name__, module.True_.__name__, module.Item_.__name__) == ("None", "True", "Item")
    assert module.True_.details_type() is module.None_
    # Struct fields are the wire keys.
    assert module.None_.__required_keys__ == {"from", "str"}
    assert module.None_.__optional_keys__ == {"class"}
    # Enum members are named after their values.
    assert {m.name: m.value for m in module.Kind} == {
        "V_": "",
        "V_1X": "1x",
        "A": "A",
        "A_": "a",
        "A_B": "a-b",
        "A_B_": "a_b",
        "CLASS": "class",
    }
    # Methods and parameters: a keyword gains "_"; one ending in "_" gains one more.
    parameters = inspect.signature(cls.import_).parameters
    assert list(parameters) == ["self", "from_", "class__", "lambda_"]
    assert parameters["lambda_"].kind is inspect.Parameter.KEYWORD_ONLY
    assert sorted(cls.__caravan_methods__) == ["import_", "list", "str"]
    text = (module.DIRECTORY / "item_caller.py").read_text()
    assert "* the method ``import_`` is ``import``" in text
    assert "* the parameter ``class__`` of ``import_`` is ``class_``" in text
    assert "* the class ``Item_`` is ``Item``" in text

    only(cls)
    stub.answer = {"ok": True, "result": {"int": 1, "kind": "a-b", "str": "s"}}
    caller = module.connect(url=stub.url)
    result = caller.import_("x", lambda_={"from": "f", "str": "s"})
    assert result == {"int": 1, "kind": module.Kind.A_B, "str": "s"}
    caller.import_("x", class__=5, lambda_={"from": "f", "str": "s", "class": None})
    request, second = stub.requests
    assert request["path"] == "/_caravan/rpc/Item/import"
    assert request["body"] == {"args": {"from": "x", "lambda": {"from": "f", "str": "s"}}}
    assert second["body"]["args"]["class_"] == 5
    assert second["body"]["args"]["lambda"] == {"from": "f", "str": "s", "class": None}

    stub.answer = {"ok": False, "error": {"code": "True", "message": "m", "details": {"from": "a", "str": "b"}}}
    with pytest.raises(module.True_) as raised:
        caller.import_("x", lambda_={"from": "f", "str": "s"})
    assert raised.value.code == "True" and raised.value.details == {"from": "a", "str": "b"}


def test_a_default_nested_past_the_literal_limit_is_built_in_steps(load, stub) -> None:
    module = load(DEEP_BYTES, DEEP_FILE)
    assert write(_interface.export(module.Deep, "1.0.0")) == DEEP_BYTES
    text = (module.DIRECTORY / "deep_caller.py").read_text()
    # 32 deep: one literal. 33 deep: one constant per object, innermost first.
    # Methods are written in name order: listed (steps 0-34), then over_limit (35-67).
    assert "tree: Tree = " + '{"next": ' * 31 + "{}" + "}" * 31 + ",  # noqa: B006" in text
    assert text.count("\n    _DEFAULT_0: Tree = {}\n") == 1
    assert "trees: list[Tree] | None = _DEFAULT_34,\n" in text
    assert "\n    _DEFAULT_34: list[Tree] = [_DEFAULT_32, _DEFAULT_33]\n" in text
    assert "tree: Tree | None = _DEFAULT_67,\n" in text
    assert '\n    _DEFAULT_67: Tree = {"next": _DEFAULT_66}\n' in text
    assert "_DEFAULT_68" not in text
    defaults = inspect.signature(module.Deep.over_limit).parameters["tree"].default
    assert defaults == _nested(33)
    # A default is never sent.
    only(module.Deep)
    module.connect(url=stub.url).over_limit()
    assert stub.requests[0]["body"] == {"args": {}}


def test_a_parameter_or_method_named_self_is_escaped_and_keeps_its_wire_name(load, stub) -> None:
    assert (CANONICAL_ACCEPT / "reserved-names.interface.json").read_bytes() == RESERVED_BYTES
    module = load(RESERVED_BYTES, RESERVED_FILE)
    cls = module.Names
    assert write(_interface.export(cls, "1.0.0")) == RESERVED_BYTES
    assert sorted(cls.__caravan_methods__) == ["call", "move", "put", "self_"]
    assert list(inspect.signature(cls.call).parameters) == ["self", "self_", "cls"]
    assert list(inspect.signature(cls.move).parameters) == ["self", "from_", "to"]
    assert list(inspect.signature(cls.put).parameters) == ["self", "self__", "from__"]
    assert list(inspect.signature(cls.self_).parameters) == ["self"]
    text = (module.DIRECTORY / "names_caller.py").read_text()
    assert "* the parameter ``self_`` of ``call`` is ``self``" in text
    assert "* the parameter ``self__`` of ``put`` is ``self_``" in text
    assert "* the parameter ``from__`` of ``put`` is ``from_``" in text
    assert "* the method ``self_`` is ``self``" in text

    only(cls)
    stub.answer = {"ok": True, "result": "r"}
    caller = module.connect(url=stub.url)
    assert caller.call("a", True) == "r"
    caller.call(cls=False, self_="b")
    caller.move("c", "d")
    caller.put(1, "e")
    caller.put(from__="f", self__=2)
    assert caller.self_() == "r"
    assert [(r["path"], r["body"]) for r in stub.requests] == [
        ("/_caravan/rpc/Names/call", {"args": {"self": "a", "cls": True}}),
        ("/_caravan/rpc/Names/call", {"args": {"self": "b", "cls": False}}),
        ("/_caravan/rpc/Names/move", {"args": {"from": "c", "to": "d"}}),
        ("/_caravan/rpc/Names/put", {"args": {"self_": 1, "from_": "e"}}),
        ("/_caravan/rpc/Names/put", {"args": {"self_": 2, "from_": "f"}}),
        ("/_caravan/rpc/Names/self", {"args": {}}),
    ]


def test_a_method_named_self_underscore_gains_one_more(load, stub) -> None:
    module = load(RESERVED_METHOD_BYTES, RESERVED_FILE)
    cls = module.Names
    assert write(_interface.export(cls, "1.0.0")) == RESERVED_METHOD_BYTES
    assert list(cls.__caravan_methods__) == ["self__"]
    assert list(inspect.signature(cls.self__).parameters) == ["self", "self___"]
    only(cls)
    stub.answer = {"ok": True, "result": "r"}
    module.connect(url=stub.url).self__(self___="g")
    assert [(r["path"], r["body"]) for r in stub.requests] == [
        ("/_caravan/rpc/Names/self_", {"args": {"self__": "g"}}),
    ]


def _bare_annotation(schema: Any) -> Any:
    """The run-time type of ``schema`` written out, as the generated aliases must give it."""
    if isinstance(schema, ListOf):
        hint: Any = list[_bare_annotation(schema.items)]
    elif isinstance(schema, MapOf):
        hint = dict[str, _bare_annotation(schema.values)]
    else:
        hint = {"string": str}[schema.kind]
    return hint | None if schema.nullable else hint


@pytest.mark.parametrize("name, described", list(DEEP_CASES.items()), ids=list(DEEP_CASES))
def test_a_type_nested_to_the_format_limit_generates_a_module_that_imports(load, name: str, described: Description) -> None:
    import typing

    data = write(described)
    module = load(data, DEEP_FILE)
    text = (module.DIRECTORY / "deep_caller.py").read_text()
    # Past 32 levels, every list and map is an alias of its own, innermost first.
    assert "\n    _TYPE_0 = " in text and "[[" * 33 not in text
    if name != "mixed lists and maps":  # a nullable level costs the file two levels of its own
        assert "\n    _TYPE_199 = " in text, "nested past the 200 brackets Python's parser takes"
    method = described.methods[0]
    if method.result is not None and not isinstance(method.result, Ref):
        assert typing.get_type_hints(getattr(module.Deep, method.name))["return"] == _bare_annotation(method.result)
    for param in method.params:
        hints = typing.get_type_hints(getattr(module.Deep, method.name))
        assert hints[param.name] == _bare_annotation(param.schema)
        if param.has_default:
            default = inspect.signature(getattr(module.Deep, method.name)).parameters[param.name].default
            assert json.dumps(default) == json.dumps(param.default)
    if described.types:
        box = described.types["Box"]
        assert typing.get_type_hints(module.Box)["value"] == _bare_annotation(box.fields[0].schema)
    if described.errors:
        assert module.Oops.details_type() == _bare_annotation(described.errors["Oops"].details)


def test_a_result_of_201_nested_lists_is_written_as_aliases(load) -> None:
    module = load(write(DEEP_CASES["201 nested lists as a result"]), DEEP_FILE)
    text = (module.DIRECTORY / "deep_caller.py").read_text()
    assert "\n    _TYPE_0 = list[str]\n" in text
    assert "\n    _TYPE_200 = list[_TYPE_199]\n" in text and "_TYPE_201" not in text
    assert "        def get(self) -> _TYPE_200: ..." in text
    assert module._TYPE_200 == _bare_annotation(_deep_type(201))


def _at_depth(frames: int, step: Any) -> Any:
    """``step()`` run beneath ``frames`` more frames, as from deep in an application."""
    if frames == 0:
        return step()
    return _at_depth(frames - 1, step)


def _value_of(schema: Any) -> Any:
    """A value of ``schema`` (lists and maps around a string), no level null."""
    levels = []
    while isinstance(schema, (ListOf, MapOf)):
        levels.append(schema)
        schema = schema.items if isinstance(schema, ListOf) else schema.values
    value: Any = "x"
    for level in reversed(levels):
        value = [value] if isinstance(level, ListOf) else {"k": value}
    return value


@pytest.mark.parametrize("described", list(DEEP_CASES.values()), ids=list(DEEP_CASES))
def test_a_type_nested_to_the_format_limit_binds_calls_and_exports_its_own_bytes(
    load, stub, described: Description
) -> None:
    data = write(described)
    module = load(data, DEEP_FILE)
    assert _at_depth(200, lambda: write(_interface.export(module.Deep, "1.0.0"))) == data
    only(module.Deep)
    caller = _at_depth(200, lambda: module.connect(url=stub.url))
    method = described.methods[0]
    call = getattr(caller, method.name)
    if method.errors:
        details = _value_of(described.errors["Oops"].details)
        stub.answer = {"ok": False, "error": {"code": "Oops", "message": "m", "details": details}}
        with pytest.raises(module.Oops) as raised:
            _at_depth(200, call)
        assert raised.value.details == details
    elif method.params:
        value = _value_of(method.params[0].schema)
        _at_depth(200, lambda: call(value))
        assert stub.requests[-1]["body"] == {"args": {"value": value}}
    else:
        if isinstance(method.result, Ref):
            result = {"value": _value_of(described.types["Box"].fields[0].schema)}
        else:
            result = _value_of(method.result)
        stub.answer = {"ok": True, "result": result}
        assert _at_depth(200, call) == result


def test_the_escape_rule_is_for_generated_callers_only() -> None:
    from caravan_rpc import _pinned

    class Plain:
        pass

    assert _pinned.wire_name(Plain, "from_") == "from_"
    assert _pinned.wire_name(Plain, "self_") == "self_"
    names = ("from", "from_", "None", "type", "match", "name", "self", "self_", "self__", "selfish", "cls")
    assert [_pinned.escape(n) for n in names] == [
        "from_",
        "from__",
        "None_",
        "type",
        "match",
        "name",
        "self_",
        "self__",
        "self___",
        "selfish",
        "cls",
    ]


def test_reserved_words_escape_and_reverse_by_one_rule() -> None:
    from caravan_rpc import _pinned

    class Pinned:
        __caravan_pin__ = ("Pinned", "1.0.0", "sha256:" + "0" * 64)

    for wire in ("from", "from_", "None", "self", "self_", "self__", "selfish", "cls", "type", "a_"):
        assert _pinned.wire_name(Pinned, _pinned.escape(wire)) == wire


# --------------------------------------------------------------------------- #
# The pinned check
# --------------------------------------------------------------------------- #


def test_the_header_is_the_generated_identity(load, stub) -> None:
    for version in ("1.1.0", "1.2.0", "1.3.0"):
        module = load(_conformance(version), f"conformance-{version}.interface.json")
        only(module.Conformance)
        module.connect(url=stub.url).ping()
        assert stub.requests[-1]["headers"]["X-Caravan-Rpc-Interface"] == f"Conformance@{version}"
        assert _registry.version_of(module.Conformance) == version
        assert stub.requests[-1]["path"] == "/_caravan/rpc/Conformance/ping"


EDITS = {
    "the version alone": lambda data: data.replace(b'"version": "1.2.0"', b'"version": "1.2.1"'),
    "another valid version of the interface": lambda _data: _conformance("1.3.0"),
    "a byte of the layout": lambda data: data.replace(b"\n", b"\r\n", 1),
}


@pytest.mark.parametrize("edit", list(EDITS.values()), ids=list(EDITS))
def test_an_edited_shipped_file_stops_the_client(load, stub, edit) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    shipped = module.DIRECTORY / "conformance-1.2.0.interface.json"
    shipped.write_bytes(edit(shipped.read_bytes()))
    only(module.Conformance)
    with pytest.raises(RpcContractError) as raised:
        module.connect(url=stub.url)
    error = raised.value
    assert (error.status, error.code) == (0, "description-mismatch")
    assert "python -m caravan_rpc.describe generate" in error.message
    assert module.INTERFACE_DIGEST in error.message
    assert stub.requests == []
    assert _registry.version_of(module.Conformance) is None


def test_a_missing_shipped_file_stops_the_client(load, stub) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    (module.DIRECTORY / "conformance-1.2.0.interface.json").unlink()
    only(module.Conformance)
    with pytest.raises(RpcContractError) as raised:
        module.connect(url=stub.url)
    assert (raised.value.status, raised.value.code) == (0, "description-invalid")
    assert "python -m caravan_rpc.describe generate" in raised.value.message
    assert stub.requests == []


def test_an_edited_literal_stops_the_client(load, stub) -> None:
    # The header comes from the literals; literals that disagree with the
    # file they were generated beside send nothing.
    module = load(
        _conformance("1.2.0"),
        "conformance-1.2.0.interface.json",
        edit=lambda text: text.replace(b'INTERFACE_VERSION: _typing.Final = "1.2.0"', b'INTERFACE_VERSION: _typing.Final = "1.3.0"'),
    )
    assert module.Conformance.__caravan_pin__[1] == "1.3.0"
    only(module.Conformance)
    with pytest.raises(RpcContractError) as raised:
        module.connect(url=stub.url)
    assert raised.value.code == "description-mismatch"
    assert stub.requests == []


def test_the_check_is_made_once_per_process(load, stub) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    only(module.Conformance)
    module.connect(url=stub.url).ping()
    (module.DIRECTORY / "conformance-1.2.0.interface.json").unlink()
    module.connect(url=stub.url).ping()
    assert len(stub.requests) == 2


def test_describe_check_reports_the_pinned_verdict(load, capsys) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    target = f"{module.__name__}:Conformance"
    capsys.readouterr()
    assert describe(["check", target]) == 0
    assert capsys.readouterr().out.startswith(f"Conformance@1.2.0 {module.INTERFACE_DIGEST} ")
    shipped = module.DIRECTORY / "conformance-1.2.0.interface.json"
    shipped.write_bytes(shipped.read_bytes().replace(b'"1.2.0"', b'"1.2.1"'))
    _interface._forget_verdicts()
    assert describe(["check", target]) == 1
    assert capsys.readouterr().err.startswith("description-mismatch: Conformance: ")


# --------------------------------------------------------------------------- #
# Declared errors through a generated caller (wire/interface.md §6)
# --------------------------------------------------------------------------- #

DETAILS = {"field": "amount", "retryable": False}
TYPED, GENERIC = "typed", "generic"
OUTCOMES = {
    "CardDeclined with details": ({"code": "CardDeclined", "message": "declined", "details": DETAILS}, TYPED),
    "LimitExceeded without details": ({"code": "LimitExceeded", "message": "over"}, TYPED),
    "LimitExceeded with details null": ({"code": "LimitExceeded", "message": "over", "details": None}, TYPED),
    "CardDeclined without details": ({"code": "CardDeclined", "message": "declined"}, GENERIC),
    "CardDeclined with details that do not decode": (
        {"code": "CardDeclined", "message": "declined", "details": {"field": 1, "retryable": False}},
        GENERIC,
    ),
    "CardDeclined with an unknown details field": (
        {"code": "CardDeclined", "message": "declined", "details": {**DETAILS, "extra": 1}},
        GENERIC,
    ),
    "LimitExceeded with details": ({"code": "LimitExceeded", "message": "over", "details": DETAILS}, GENERIC),
    "an undeclared code": ({"code": "Teapot", "message": "short", "details": [1, 2]}, GENERIC),
}


@pytest.mark.parametrize("error, outcome", list(OUTCOMES.values()), ids=list(OUTCOMES))
def test_a_generated_caller_receives_the_outcome_the_description_gives(load, stub, error: dict, outcome: str) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    only(module.Conformance)
    stub.answer = {"ok": False, "error": error}
    with pytest.raises(RpcRemoteError) as raised:
        module.connect(url=stub.url).fail_logical(error["code"], error["message"])
    received = raised.value
    assert (received.code, received.message) == (error["code"], error["message"])
    if outcome == TYPED:
        assert type(received) is getattr(module, error["code"])
        if error.get("details") is None:
            assert received.details is None and not received.has_details
        else:
            assert received.details == error["details"] and received.has_details
    else:
        assert type(received) is RpcRemoteError
        assert received.has_details == ("details" in error)
        assert received.details == error.get("details")


def test_a_declared_code_on_a_method_that_does_not_list_it_is_generic(load, stub) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    only(module.Conformance)
    stub.answer = {"ok": False, "error": {"code": "CardDeclined", "message": "declined", "details": DETAILS}}
    with pytest.raises(RpcRemoteError) as raised:
        module.connect(url=stub.url).ping()
    assert type(raised.value) is RpcRemoteError and raised.value.details == DETAILS


@pytest.mark.parametrize("code", ["CardDeclined", "LimitExceeded"])
def test_the_older_caller_gets_the_generic_error(load, stub, code: str) -> None:
    module = load(_conformance("1.1.0"), "conformance-1.1.0.interface.json")
    assert not hasattr(module, code)
    only(module.Conformance)
    stub.answer = {"ok": False, "error": {"code": code, "message": "m"}}
    with pytest.raises(RpcRemoteError) as raised:
        module.connect(url=stub.url).fail_logical(code, "m")
    assert type(raised.value) is RpcRemoteError and raised.value.message == "m"


def test_a_result_missing_a_required_nullable_field_is_a_decoding_failure(load, stub) -> None:
    from caravan_rpc import RpcTransportError

    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    only(module.Conformance)
    stub.answer = {"ok": True, "result": {"s": "a", "n": 1, "f": 1.5, "flag": True}}
    with pytest.raises(RpcTransportError) as raised:
        module.connect(url=stub.url).echo_scalars("a", 1, 1.5, True, None)
    assert raised.value.status == 200


def test_bytes_and_omittable_fields_decode_to_the_typed_dict(load, stub) -> None:
    module = load(_conformance("1.2.0"), "conformance-1.2.0.interface.json")
    only(module.Conformance)
    payload = base64.b64encode(b"\x00\xff").decode()
    record = {"name": "n", "payload": payload}
    stub.answer = {"ok": True, "result": {"items": [], "counts": {}, "mode": "safe", "record": record}}
    result = module.connect(url=stub.url).echo_collections([], {}, module.Mode.SAFE, {"name": "n", "payload": b"\x00\xff"})
    assert result == {"items": [], "counts": {}, "mode": module.Mode.SAFE, "record": {"name": "n", "payload": b"\x00\xff"}}
    assert "note" not in result["record"]
    assert stub.requests[0]["body"]["args"]["record"] == record


# --------------------------------------------------------------------------- #
# The command
# --------------------------------------------------------------------------- #


def test_generate_writes_the_module_and_the_description(tmp_path: Path, capsys) -> None:
    source = DESCRIPTIONS / "conformance-1.2.0.interface.json"
    out = tmp_path / "new" / "callers"
    assert describe(["generate", str(source), "--out", str(out)]) == 0
    assert sorted(p.name for p in out.iterdir()) == ["conformance-1.2.0.interface.json", "conformance_caller.py"]
    digest = read(source.read_bytes()).digest
    assert capsys.readouterr().out == f"wrote {out / 'conformance_caller.py'} Conformance@1.2.0 {digest}\n"


def test_generate_refuses_what_it_cannot_generate(tmp_path: Path, capsys) -> None:
    out = tmp_path / "out"
    assert describe(["generate", str(tmp_path / "absent.interface.json"), "--out", str(out)]) == 2
    assert "no such file" in capsys.readouterr().err
    other = tmp_path / "conformance.json"
    other.write_bytes(_conformance("1.2.0"))
    assert describe(["generate", str(other), "--out", str(out)]) == 2
    assert ".interface.json" in capsys.readouterr().err
    invalid = tmp_path / "unused.interface.json"
    invalid.write_bytes((SEMANTIC / "unused-type.json").read_bytes())
    assert describe(["generate", str(invalid), "--out", str(out)]) == 1
    assert "unused-type" in capsys.readouterr().err
    assert not out.exists()


def test_generate_fails_when_it_cannot_write(tmp_path: Path, capsys) -> None:
    blocker = tmp_path / "file"
    blocker.write_bytes(b"")
    source = DESCRIPTIONS / "conformance-1.2.0.interface.json"
    assert describe(["generate", str(source), "--out", str(blocker)]) == 2
    captured = capsys.readouterr()
    assert captured.out == "" and "cannot write" in captured.err
