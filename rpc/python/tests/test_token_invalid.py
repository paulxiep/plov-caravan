"""``token-invalid`` (``wire/startup-v2.md`` §7.4) with real environment bytes.

Each case runs a fresh interpreter whose environment holds the credential's
raw bytes, so the settings are read exactly as a deployed process reads them.
JSON vectors cannot carry undecodable bytes; these tests are the evidence. A
credential's selected value must be visible ASCII (0x21 through 0x7E); bytes
that are not valid UTF-8 fail that grammar too.
"""

from __future__ import annotations

import os
import subprocess
import sys

import pytest

pytestmark = pytest.mark.skipif(os.name != "posix", reason="environment bytes are POSIX")

_SCRIPT = r'''
import sys
from caravan_rpc import StartupRefusal, client, provide, serve, wagon

@wagon
class Alpha:
    def origin(self) -> str: ...

@wagon
class Beta:
    def origin(self) -> str: ...

class Local:
    def origin(self) -> str:
        return "local"

provide(Alpha, Local())
provide(Beta, Local())
mode = sys.argv[1]

if mode == "serve":
    serve(Alpha, port=0, before_ready=lambda h: (print("served", flush=True), h.drain()))

elif mode == "client":
    kwargs = {"token": "explicit"} if "explicit" in sys.argv[2:] else {}
    try:
        client(Beta, **kwargs)
        print("client built", flush=True)
    except StartupRefusal as exc:
        print("client refused:", exc.line, flush=True)

elif mode == "lambda":
    # A public adapter: the token Alpha selects, and requests for Alpha and
    # for an interface this handler does not serve.
    from caravan_rpc.lambda_handler import make_lambda_handler

    handler = make_lambda_handler(Alpha)

    def event(interface, token):
        path = f"/_caravan/rpc/{interface}/origin"
        headers = {
            "content-type": "application/json",
            "x-caravan-rpc-version": "2",
            "x-caravan-rpc-interface": interface,
        }
        if token is not None:
            headers["authorization"] = "Bearer " + token
        return {
            "version": "2.0",
            "rawPath": path,
            "headers": headers,
            "requestContext": {"http": {"method": "POST", "path": path}},
            "body": '{"args":{}}',
            "isBase64Encoded": False,
        }

    for interface, token in (("Alpha", "t"), ("Unknown", "t"), ("Unknown", "s"), ("Unknown", None)):
        response = handler(event(interface, token), None)
        print(interface, token, response["statusCode"], response["body"], flush=True)
'''

_BAD = b"sec\xffret"
_PEER = b"http://127.0.0.1:9"


def _run(tmp_path, args, settings):
    script = tmp_path / "token_invalid.py"
    script.write_text(_SCRIPT, encoding="utf-8")
    env = {b"PATH": os.environb.get(b"PATH", b"")}
    env.update(settings)
    done = subprocess.run(
        [sys.executable, "-I", str(script), *args],
        env=env,
        capture_output=True,
        timeout=60,
    )
    # The refusal names the setting, never its value.
    assert b"\xffret" not in done.stdout and b"\xffret" not in done.stderr
    assert "\\udcff" not in done.stderr.decode("utf-8", "replace")
    return done


def _refusal_lines(done):
    return [line for line in done.stderr.decode().splitlines() if line.startswith("caravan-rpc: refused:")]


@pytest.mark.parametrize(
    ("settings", "line"),
    [
        ({b"CARAVAN_RPC_SHARED_SECRET": _BAD}, "caravan-rpc: refused: token-invalid: CARAVAN_RPC_SHARED_SECRET"),
        (
            {b"CARAVAN_RPC_SHARED_SECRET": b"s", b"CARAVAN_RPC_TOKEN_ALPHA": _BAD},
            "caravan-rpc: refused: token-invalid: CARAVAN_RPC_TOKEN_ALPHA",
        ),
    ],
)
def test_a_selected_server_token_that_is_not_utf8_is_refused(tmp_path, settings, line):
    done = _run(tmp_path, ["serve"], settings)
    assert done.returncode == 2, done.stderr
    assert _refusal_lines(done) == [line]
    assert b"served" not in done.stdout


def test_a_server_token_that_is_not_selected_is_not_refused(tmp_path):
    # The per-interface token wins; the shared secret is never selected.
    done = _run(
        tmp_path,
        ["serve"],
        {b"CARAVAN_RPC_TOKEN_ALPHA": b"t", b"CARAVAN_RPC_SHARED_SECRET": _BAD},
    )
    assert done.returncode == 0, done.stderr
    assert b"served" in done.stdout


@pytest.mark.parametrize(
    ("args", "settings", "out"),
    [
        (
            [],
            {b"CARAVAN_RPC_PEER_BETA": _PEER, b"CARAVAN_RPC_TOKEN_BETA": _BAD},
            "client refused: caravan-rpc: refused: token-invalid: CARAVAN_RPC_TOKEN_BETA",
        ),
        (
            [],
            {
                b"CARAVAN_RPC_PEERS": b'{"Beta":{"mode":"http","url":"http://127.0.0.1:9","tokenSetting":"APP_TOKEN"}}',
                b"APP_TOKEN": _BAD,
            },
            "client refused: caravan-rpc: refused: token-invalid: APP_TOKEN",
        ),
        # Not selected, so not refused: an explicit token, an earlier valid
        # token, or a callee in process.
        (["explicit"], {b"CARAVAN_RPC_PEER_BETA": _PEER, b"CARAVAN_RPC_TOKEN_BETA": _BAD}, "client built"),
        (
            [],
            {b"CARAVAN_RPC_PEER_BETA": _PEER, b"CARAVAN_RPC_TOKEN_BETA": b"t", b"CARAVAN_RPC_SHARED_SECRET": _BAD},
            "client built",
        ),
        ([], {b"CARAVAN_RPC_SHARED_SECRET": _BAD}, "client built"),
    ],
)
def test_the_callers_selected_token_that_is_not_utf8_is_refused(tmp_path, args, settings, out):
    done = _run(tmp_path, ["client", *args], settings)
    assert done.returncode == 0, done.stderr
    assert done.stdout.decode().strip() == out


@pytest.mark.parametrize(
    ("value", "name"),
    [
        # Latin-1 (Python used to send it as the one byte 0xE9), beyond
        # Latin-1, a space, a control character and DEL.
        ("s\u00e9cret".encode(), "CARAVAN_RPC_SHARED_SECRET"),
        ("s\u20accret".encode(), "CARAVAN_RPC_SHARED_SECRET"),
        (b"a, Bearer b", "CARAVAN_RPC_SHARED_SECRET"),
        (b"a\tb", "CARAVAN_RPC_SHARED_SECRET"),
        (b"a\x7fb", "CARAVAN_RPC_SHARED_SECRET"),
    ],
)
def test_a_selected_server_token_outside_visible_ascii_is_refused(tmp_path, value, name):
    done = _run(tmp_path, ["serve"], {name.encode(): value})
    assert done.returncode == 2, done.stderr
    assert _refusal_lines(done) == [f"caravan-rpc: refused: token-invalid: {name}"]
    assert value not in done.stderr and b"served" not in done.stdout


def test_the_callers_selected_token_outside_visible_ascii_is_refused(tmp_path):
    value = "s\u00e9cret".encode()
    done = _run(tmp_path, ["client"], {b"CARAVAN_RPC_PEER_BETA": _PEER, b"CARAVAN_RPC_TOKEN_BETA": value})
    assert done.returncode == 0, done.stderr
    assert done.stdout.decode().strip() == "client refused: caravan-rpc: refused: token-invalid: CARAVAN_RPC_TOKEN_BETA"
    assert value not in done.stdout


def test_a_shadowed_undecodable_shared_secret_is_never_read(tmp_path):
    """Alpha's own token shadows the shared secret, which is not selected.

    So it is not checked, and the server does not use it as its fallback for
    other interfaces either: Alpha is served, and a request for an interface
    this handler does not serve gets the identical ``401``, whatever it sends.
    """
    done = _run(
        tmp_path,
        ["lambda"],
        {b"CARAVAN_RPC_AUTH": b"bearer", b"CARAVAN_RPC_TOKEN_ALPHA": b"t", b"CARAVAN_RPC_SHARED_SECRET": _BAD},
    )
    assert done.returncode == 0, done.stderr
    lines = done.stdout.decode().splitlines()
    assert lines[0] == 'Alpha t 200 {"ok": true, "result": "local"}', lines
    unknown = [line.split(" ", 2)[2] for line in lines[1:]]
    assert len(unknown) == 3 and len(set(unknown)) == 1, lines
    assert unknown[0].startswith("401 "), lines


def test_a_shadowed_shared_secret_is_not_the_servers_fallback(tmp_path):
    # A valid shared secret that no served interface selects is not read: the
    # unknown interface gets the 401, not the 404 a selected one would allow.
    done = _run(
        tmp_path,
        ["lambda"],
        {b"CARAVAN_RPC_AUTH": b"bearer", b"CARAVAN_RPC_TOKEN_ALPHA": b"t", b"CARAVAN_RPC_SHARED_SECRET": b"s"},
    )
    assert done.returncode == 0, done.stderr
    lines = done.stdout.decode().splitlines()
    assert lines[2].startswith("Unknown s 401 "), lines
    assert lines[1].split(" ", 2)[2] == lines[2].split(" ", 2)[2] == lines[3].split(" ", 2)[2]
