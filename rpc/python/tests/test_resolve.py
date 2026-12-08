"""The pure resolver against the shared start-up vectors (``conformance/vectors/startup.json``).

The cases are read from the vector file, not copied: every SDK runs the same
casing and resolve cases and must make the same choices.
"""

from __future__ import annotations

import json
import os
from pathlib import Path
from types import MappingProxyType

import pytest

from caravan_rpc import _resolve, _startup

VECTORS = Path(__file__).resolve().parents[3] / "conformance" / "vectors" / "startup.json"
SUITE = json.loads(VECTORS.read_text(encoding="utf-8"))


def _registration(r: dict) -> _resolve.Registration:
    return _resolve.Registration(
        interface=r["interface"],
        local_only=r["localOnly"],
        provided=r["provided"],
        version=r["version"],
    )


def _registrations(case: dict) -> list[_resolve.Registration]:
    return [_registration(r) for r in case["registrations"]]


def _explicit(case: dict) -> _resolve.Explicit:
    raw = case.get("explicit") or {}
    clients = {
        name: _resolve.ClientArgs(
            url=args.get("url"),
            token=args.get("token"),
            timeout_ms=args.get("timeout_ms"),
        )
        for name, args in (raw.get("clients") or {}).items()
    }
    serve = None
    if "serve" in raw:
        s = raw["serve"]
        serve = _resolve.ServeArgs(
            interfaces=tuple(s.get("interfaces") or ()),
            port=s.get("port"),
            host=s.get("host"),
            max_body_bytes=s.get("maxBodyBytes"),
        )
    elif "mount" in raw:
        serve = _resolve.ServeArgs(
            mounted=True, interfaces=tuple(raw["mount"].get("interfaces") or ())
        )
    return _resolve.Explicit(clients=clients, serve=serve)


def test_vector_file_identity():
    assert SUITE["format"] == "build.caravanserai.rpc.startup-vectors"
    assert SUITE["wireVersion"] == 2
    assert {c["code"] for c in _codes()} <= set(_resolve.REFUSAL_CODES)


def _codes():
    return [c["expect"] for c in SUITE["resolve"] if c["expect"]["outcome"] == "refusal"]


@pytest.mark.parametrize("case", SUITE["casing"], ids=lambda c: c["interface"])
def test_casing(case):
    assert _resolve.setting_suffix(case["interface"]) == case["suffix"]


@pytest.mark.parametrize("case", SUITE["resolve"], ids=lambda c: c["id"])
def test_resolve_case(case):
    result = _resolve.resolve(
        settings=MappingProxyType(dict(case["settings"])),
        runtime=case["runtime"],
        phase=case["phase"],
        registrations=_registrations(case),
        explicit=_explicit(case),
        serving=case.get("serving"),
    )
    _check(result, case["expect"], case["id"])


def _check(result, expect: dict, where: str) -> None:
    if expect["outcome"] == "refusal":
        assert isinstance(result, _resolve.Refusal), f"{where}: {result}"
        assert result.to_json() == {
            "outcome": "refusal",
            "code": expect["code"],
            "names": expect["names"],
        }, where
        return
    assert isinstance(result, _resolve.Snapshot), f"{where}: {result}"
    actual = result.to_json()
    for key, value in expect["snapshot"].items():
        assert actual[key] == value, f"{where}: snapshot[{key!r}]"


@pytest.mark.parametrize("case", SUITE["sequence"], ids=lambda c: c["id"])
def test_sequence_case(case, monkeypatch):
    """Run a sequence through the runtime layer: the settings are the process
    environment, read once at the first resolve; later environment steps change
    the real environment, which the later resolves must not see."""
    for key in list(os.environ):
        if key.startswith("CARAVAN_RPC_") or key == "PORT":
            monkeypatch.delenv(key)
    for name, value in case["settings"].items():
        monkeypatch.setenv(name, value)
    _startup._reset_for_tests()
    registrations = _registrations(case)
    for i, step in enumerate(case["steps"]):
        if "environment" in step:
            for name, value in step["environment"].items():
                if value:
                    monkeypatch.setenv(name, value)
                else:
                    monkeypatch.delenv(name, raising=False)
        elif "register" in step:
            for raw in step["register"]:
                reg = _registration(raw)
                registrations = [r for r in registrations if r.interface != reg.interface] + [reg]
        else:
            res = step["resolve"]
            result = _resolve.resolve(
                settings=_startup.settings(),
                runtime=case["runtime"],
                phase=res["phase"],
                registrations=registrations,
                explicit=_explicit(res),
            )
            _check(result, res["expect"], f"{case['id']} steps[{i}]")


def test_resolver_is_pure_and_repeatable():
    case = next(c for c in SUITE["resolve"] if c["id"] == "serve-port-beats-bind-addr")
    settings = dict(case["settings"])
    first = _resolve.resolve(
        settings=settings, runtime="process", phase="serve", registrations=_registrations(case)
    )
    second = _resolve.resolve(
        settings=settings, runtime="process", phase="serve", registrations=_registrations(case)
    )
    assert first == second
    assert settings == case["settings"]


def test_refusal_line_format():
    refusal = _resolve.Refusal("bind-conflict", ("CARAVAN_RPC_BIND_ADDR", "PORT"))
    assert refusal.line() == "caravan-rpc: refused: bind-conflict: CARAVAN_RPC_BIND_ADDR,PORT"


def test_token_sources_have_distinct_json_forms():
    # Spec §4.4: no two token sources share a JSON form.
    assert _resolve.token_from_json(_resolve.EXPLICIT_TOKEN) == "explicit"
    assert _resolve.token_from_json("explicit") == "setting:explicit"
    assert _resolve.token_from_json("CARAVAN_RPC_TOKEN_BILLING") == "CARAVAN_RPC_TOKEN_BILLING"
    assert _resolve.token_from_json("explicit_key") == "explicit_key"
