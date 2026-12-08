"""A credential's value never appears in a default representation (spec §7.4).

Every credential source holds a synthetic marker: a per-interface token, the
shared secret, the setting a ``tokenSetting`` names, and the explicit ``token``
argument. The representation of every type that holds one says at most whether
it is set.
"""

from __future__ import annotations

import json

from caravan_rpc import _resolve, _startup, client, provide, wagon

MARKER = "marker"


@wagon
class Alpha:
    def ping(self) -> int: ...


@wagon
class Beta:
    def ping(self) -> int: ...


class _Provider:
    def ping(self) -> int:
        return 1


def test_no_default_representation_shows_a_credential(monkeypatch):
    peers = {"Alpha": {"mode": "http", "url": "http://127.0.0.1:9", "tokenSetting": "ALPHA_KEY"}}
    monkeypatch.setenv("CARAVAN_RPC_PEERS", json.dumps(peers))
    monkeypatch.setenv("ALPHA_KEY", f"{MARKER}-token-setting")
    monkeypatch.setenv("CARAVAN_RPC_TOKEN_ALPHA", f"{MARKER}-per-interface")
    monkeypatch.setenv("CARAVAN_RPC_SHARED_SECRET", f"{MARKER}-shared")

    # The settings snapshot holds every marker that comes from a setting.
    snapshot = _startup.settings()
    assert snapshot["ALPHA_KEY"] == f"{MARKER}-token-setting"
    assert snapshot["CARAVAN_RPC_SHARED_SECRET"] == f"{MARKER}-shared"

    args = _resolve.ClientArgs(url="http://127.0.0.1:9", token=f"{MARKER}-argument")
    explicit = _resolve.Explicit(clients={"Alpha": args})
    resolved = _resolve.resolve(
        settings=snapshot,
        runtime="process",
        phase="client",
        registrations=_startup.registrations(),
        explicit=explicit,
    )
    by_argument = client(Alpha, token=f"{MARKER}-argument")
    by_setting = client(Alpha)

    # The server: Alpha's own token, and the shared secret as Beta's.
    provide(Alpha, _Provider())
    provide(Beta, _Provider())
    plan = _startup.prepare(
        runtime="process",
        serve_args=_resolve.ServeArgs(mounted=True, interfaces=("Alpha", "Beta")),
    )
    assert plan.wire_server is not None
    entries = list(plan.wire_server._interfaces.values())
    assert [e.token for e in entries] == [f"{MARKER}-per-interface", None]
    assert plan.wire_server._shared_token == f"{MARKER}-shared"

    outputs = [
        repr(snapshot),
        str(snapshot),
        repr(args),
        repr(explicit),
        repr(resolved),
        repr(by_argument),
        repr(by_setting),
        repr(plan),
        repr(plan.wire_server),
        *(repr(e) for e in entries),
    ]
    for out in outputs:
        assert MARKER not in out, out

    # Whether a token is set is still shown.
    assert "token=<redacted>" in repr(args)
    assert "token=<redacted>" in repr(entries[0])
    assert "token=None" in repr(_resolve.ClientArgs())
    assert "'ALPHA_KEY': <redacted>" in repr(snapshot)
