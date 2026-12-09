"""Checks 17 and 18 in every serving entry and in a caller's ``client(I)``.

* ``run``, ``serve``, ``asgi.mount`` and ``make_lambda_handler`` refuse a
  described wagon whose code disagrees with its file (``description-mismatch``)
  or whose file is missing, not in the exact form or has an unused entry
  (``description-invalid``), before a port is bound, a mount is ready or a
  handler is used; the cause carries the fault and what to run.
* A process that only calls gets a contract error with the same code from
  ``client(I)`` for a remote callee, before any request is sent.
* A wagon that agrees is served and called as ``<Interface>@<version>``, the
  version taken from the file; the comparison is made once per process.
* An undescribed wagon, and an in-process call, are as before.
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import typing

import pytest
from interface_support import (
    COMMITTED,
    DESCRIBED_DIR,
    PACKAGE_DIR,
    Stub,
    bare,
    described,
    identity_count,
    only,
    package,
)

from caravan_rpc import (
    RpcContractError,
    StartupRefusal,
    _interface,
    _registry,
    _startup,
    client,
    provide,
    run,
    serve,
)
from caravan_rpc.asgi import mount
from caravan_rpc.lambda_handler import make_lambda_handler

pkg = package()


class Changed(pkg.Conformance):
    def extra(self) -> None: ...


class BareList(pkg.Conformance):
    def bare(self, a: typing.List) -> None: ...  # noqa: UP006


class BareDict(pkg.Conformance):
    def bare(self, a: typing.Dict) -> None: ...  # noqa: UP006


@pytest.fixture(autouse=True)
def _clean(monkeypatch):
    _registry.clear()
    for key in list(os.environ):
        if key.startswith("CARAVAN_RPC_") or key == "PORT":
            monkeypatch.delenv(key, raising=False)
    monkeypatch.setenv("CARAVAN_RPC_AUTH", "none")
    yield
    _registry.clear()


@pytest.fixture
def stub():
    peer = Stub()
    yield peer
    peer.close()


def _committed() -> bytes:
    with open(COMMITTED, "rb") as handle:
        return handle.read()


def _file(tmp_path, kind: str) -> str:
    path = tmp_path / "conformance.interface.json"
    if kind == "missing":
        return str(path)
    data = _committed()
    if kind == "non-canonical":
        data = data.replace(b'"version": "1.2.0"', b'"version":  "1.2.0"')
    elif kind == "unused entry":
        data = data.replace(b'"LimitExceeded": {}', b'"LimitExceeded": {},\n    "Unused": {}')
    path.write_bytes(data)
    return str(path)


FAULTS = {
    "description-mismatch": lambda tmp_path: described(Changed, _file(tmp_path, "as committed")),
    "description-mismatch, bare typing.List": lambda tmp_path: described(BareList, _file(tmp_path, "as committed")),
    "description-mismatch, bare typing.Dict": lambda tmp_path: described(BareDict, _file(tmp_path, "as committed")),
    "description-invalid, missing": lambda tmp_path: described(pkg.Conformance, _file(tmp_path, "missing")),
    "description-invalid, non-canonical": lambda tmp_path: described(pkg.Conformance, _file(tmp_path, "non-canonical")),
    "description-invalid, unused entry": lambda tmp_path: described(pkg.Conformance, _file(tmp_path, "unused entry")),
}
FAULT_TEXT = {
    "description-mismatch": '+      "name": "extra",',
    "description-mismatch, bare typing.List": "method bare, parameter a: an untyped list cannot be described",
    "description-mismatch, bare typing.Dict": "method bare, parameter a: an untyped dict cannot be described",
    "description-invalid, missing": "there is no description file at",
    "description-invalid, non-canonical": ": layout: ",
    "description-invalid, unused entry": ": unused-error: ",
}


def _serving(cls: type) -> None:
    only(cls)
    provide(cls, pkg.ConformanceImpl())


def _no_listener(monkeypatch) -> list[object]:
    started: list[object] = []
    monkeypatch.setattr(_startup, "_run_standalone", lambda plan, *rest: started.append(plan) or 0)
    return started


# --------------------------------------------------------------------------- #
# Every serving entry refuses before it serves
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("fault", list(FAULTS), ids=list(FAULTS))
@pytest.mark.parametrize("entry", ["run", "serve"])
def test_standalone_entries_refuse_before_binding(monkeypatch, capsys, tmp_path, entry: str, fault: str) -> None:
    cls = FAULTS[fault](tmp_path)
    _serving(cls)
    started = _no_listener(monkeypatch)
    ran: list[bool] = []
    with pytest.raises(SystemExit) as exited:
        if entry == "run":
            monkeypatch.setenv("CARAVAN_RPC_ROLE", "serve:Conformance")
            run(lambda: ran.append(True))
        else:
            serve(cls, port=0)
    code = fault.partition(",")[0]
    assert exited.value.code == 2 and not ran and not started
    assert capsys.readouterr().err == f"caravan-rpc: refused: {code}: Conformance\n"
    assert not _startup.is_serving("Conformance")


@pytest.mark.parametrize("fault", list(FAULTS), ids=list(FAULTS))
@pytest.mark.parametrize("entry", ["mount", "function"])
def test_mount_and_function_adapter_refuse_with_the_fault_as_cause(tmp_path, entry: str, fault: str) -> None:
    cls = FAULTS[fault](tmp_path)
    _serving(cls)
    with pytest.raises(StartupRefusal) as refused:
        if entry == "mount":
            mount(lambda scope, receive, send: None, cls)
        else:
            make_lambda_handler(cls)
    code = fault.partition(",")[0]
    assert (refused.value.code, refused.value.names) == (code, ("Conformance",))
    cause = refused.value.__cause__
    assert isinstance(cause, RpcContractError) and (cause.status, cause.code) == (0, code)
    assert cause.message.startswith("Conformance: ")
    assert FAULT_TEXT[fault] in cause.message, cause.message
    assert "python -m caravan_rpc.describe " in cause.message
    assert not _startup.is_serving("Conformance")


def _ping(plan, header: str | None) -> tuple[int, dict]:
    headers = {"X-Caravan-Rpc-Version": "2", "Content-Type": "application/json"}
    if header is not None:
        headers["X-Caravan-Rpc-Interface"] = header
    plan.wire_server.set_ready(True)
    response = plan.wire_server.handle_request(
        "POST",
        "/_caravan/rpc/Conformance/ping",
        headers,
        lambda limit: (b'{"args":{}}', False),
    )
    return response.status, json.loads(response.body)


@pytest.mark.parametrize("entry", ["run", "serve"])
def test_an_agreeing_wagon_is_served_at_the_file_version(monkeypatch, entry: str) -> None:
    _serving(pkg.Conformance)
    started = _no_listener(monkeypatch)
    with pytest.raises(SystemExit) as exited:
        if entry == "run":
            monkeypatch.setenv("CARAVAN_RPC_ROLE", "serve:Conformance")
            run(lambda: None)
        else:
            serve(pkg.Conformance, port=0)
            raise SystemExit(0)
    assert exited.value.code == 0 and len(started) == 1
    assert _registry.identity_of(pkg.Conformance) == "Conformance@1.2.0"
    assert _ping(started[0], "Conformance@1.2.0")[0] == 200
    assert _ping(started[0], "Conformance@1.1.0")[0] == 200
    status, answer = _ping(started[0], "Conformance")
    assert status == 400 and answer["error"]["code"] == "interface-mismatch"
    assert identity_count(answer["error"]["message"], "Conformance@1.2.0") == 1, answer


def test_the_identity_matcher_is_a_token_match() -> None:
    # A substring test would wrongly find the identity inside a longer version or name.
    for text in ("serves Conformance@1.2.0.1", "serves Conformance@1.2.01", "serves XConformance@1.2.0"):
        assert "Conformance@1.2.0" in text and identity_count(text, "Conformance@1.2.0") == 0
    assert identity_count("provider serves Conformance@1.2.0; caller", "Conformance@1.2.0") == 1


def test_a_mount_and_a_handler_serve_an_agreeing_wagon() -> None:
    _serving(pkg.Conformance)
    mount(lambda scope, receive, send: None, pkg.Conformance)
    make_lambda_handler(pkg.Conformance)
    assert _registry.identity_of(pkg.Conformance) == "Conformance@1.2.0"


def test_an_undescribed_wagon_is_served_as_before(monkeypatch) -> None:
    plain = bare(pkg.ConformanceImpl, "Conformance")
    _serving(plain)
    started = _no_listener(monkeypatch)
    with pytest.raises(SystemExit):
        serve(plain, port=0)
        raise SystemExit(0)
    assert _startup.description_verdicts([plain]) == ()
    assert _registry.version_of(plain) is None
    assert _ping(started[0], "Conformance")[0] == 200
    assert _ping(started[0], "Conformance@1.2.0")[0] == 400


def test_a_split_callee_is_checked_at_serve(monkeypatch, tmp_path) -> None:
    caller = bare(pkg.ConformanceImpl, "Caller")
    callee = described(Changed, _file(tmp_path, "as committed"))
    only(caller, callee)
    provide(caller, pkg.ConformanceImpl())
    monkeypatch.setenv("CARAVAN_RPC_PEER_CONFORMANCE", "http://127.0.0.1:9")
    with pytest.raises(StartupRefusal) as refused:
        mount(lambda scope, receive, send: None, caller)
    assert (refused.value.code, refused.value.names) == ("description-mismatch", ("Conformance",))


# --------------------------------------------------------------------------- #
# A process that only calls
# --------------------------------------------------------------------------- #


@pytest.mark.parametrize("fault", list(FAULTS), ids=list(FAULTS))
@pytest.mark.parametrize("how", ["url", "peer setting"])
def test_caller_only_client_raises_the_contract_error_before_any_request(
    monkeypatch, tmp_path, stub, fault: str, how: str
) -> None:
    cls = FAULTS[fault](tmp_path)
    only(cls)
    with pytest.raises(RpcContractError) as failed:
        if how == "url":
            client(cls, url=stub.url)
        else:
            monkeypatch.setenv("CARAVAN_RPC_PEER_CONFORMANCE", stub.url)
            client(cls)
    code = fault.partition(",")[0]
    assert not isinstance(failed.value, StartupRefusal)
    assert (failed.value.status, failed.value.code) == (0, code)
    assert FAULT_TEXT[fault] in failed.value.message
    assert stub.requests == []


def test_caller_sends_the_file_identity(stub) -> None:
    only(pkg.Conformance)
    proxy = client(pkg.Conformance, url=stub.url)
    assert proxy.ping() is None
    assert stub.requests[0]["headers"]["X-Caravan-Rpc-Interface"] == "Conformance@1.2.0"


def test_the_comparison_is_made_once_per_interface(monkeypatch, stub) -> None:
    calls: list[type] = []
    compare = _interface.compare

    def counting(cls: type):
        calls.append(cls)
        return compare(cls)

    monkeypatch.setattr(_interface, "compare", counting)
    only(pkg.Conformance)
    first = client(pkg.Conformance, url=stub.url)
    second = client(pkg.Conformance, url=stub.url)
    first.ping()
    second.ping()
    second.ping()
    provide(pkg.Conformance, pkg.ConformanceImpl())
    mount(lambda scope, receive, send: None, pkg.Conformance)
    assert calls == [pkg.Conformance]
    assert len(stub.requests) == 3


def test_a_local_callee_is_not_compared(tmp_path) -> None:
    cls = described(pkg.Conformance, _file(tmp_path, "missing"))
    only(cls)
    impl = pkg.ConformanceImpl()
    provide(cls, impl)
    assert client(cls).echo_bytes(b"in process") == b"in process"
    with pytest.raises(pkg.CardDeclined) as declined:
        client(cls).fail_logical("CardDeclined", "no", with_details=True)
    assert declined.value.details == pkg.CardDeclinedDetails("amount", False)
    assert _registry.version_of(cls) is None


# --------------------------------------------------------------------------- #
# From another working directory
# --------------------------------------------------------------------------- #

SERVE = """
from caravan_rpc import _registry, _startup, provide, run
import conformance_described as c

provide(c.Conformance, c.ConformanceImpl())
print(_startup.description_verdicts([c.Conformance]), _registry.identity_of(c.Conformance))
run(lambda: None)
"""


def test_the_file_is_found_from_another_working_directory(tmp_path) -> None:
    elsewhere = tmp_path / "elsewhere"
    elsewhere.mkdir()
    env = {k: v for k, v in os.environ.items() if not k.startswith("CARAVAN_RPC_")}
    env.update(CARAVAN_RPC_AUTH="none", PYTHONPATH=DESCRIBED_DIR, PYTHONDONTWRITEBYTECODE="1")
    agreeing = subprocess.run(
        [sys.executable, "-c", SERVE], cwd=elsewhere, env=env, capture_output=True, text=True, check=False
    )
    assert agreeing.returncode == 0, agreeing.stderr
    assert "code=None" in agreeing.stdout and agreeing.stdout.rstrip().endswith("Conformance@1.2.0")

    copy = tmp_path / "copy"
    shutil.copytree(PACKAGE_DIR, copy / "conformance_described")
    shipped = copy / "conformance_described" / "conformance-1.2.0.interface.json"
    shipped.write_bytes(_committed().replace(b'"default": 7,', b'"default": 8,'))
    env.update(PYTHONPATH=str(copy), CARAVAN_RPC_ROLE="serve:Conformance")
    refused = subprocess.run(
        [sys.executable, "-c", SERVE], cwd=elsewhere, env=env, capture_output=True, text=True, check=False
    )
    assert refused.returncode == 2
    assert refused.stderr == "caravan-rpc: refused: description-mismatch: Conformance\n"

    shipped.unlink()
    missing = subprocess.run(
        [sys.executable, "-c", SERVE], cwd=elsewhere, env=env, capture_output=True, text=True, check=False
    )
    assert missing.returncode == 2
    assert missing.stderr == "caravan-rpc: refused: description-invalid: Conformance\n"
