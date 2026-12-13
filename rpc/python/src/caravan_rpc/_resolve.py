"""Pure start-up resolver for the Caravan RPC start-up contract (``wire/startup-v2.md``).

The resolver turns one immutable set of inputs into either a snapshot or a
refusal. It performs no I/O: it never reads the environment, imports modules,
opens sockets or touches the registry. The runtime (``_startup.py``) gathers
the inputs and acts on the result.

Inputs:

* ``settings``: the process settings read once (a mapping of name to string);
  an empty value is the same as an absent one.
* ``runtime``: ``"process"`` or ``"function"`` (entered through a function
  adapter).
* ``phase``: ``"client"`` (the caller checks at ``client(I)``) or ``"serve"``
  (the serving checks at ``run``, ``serve`` or mounting, which repeat the
  caller checks).
* ``registrations``: every wagon known in that phase.
* ``explicit``: arguments given in code, which win for their own object only.
* ``serving``: in phase ``client``, the interfaces this process serves now, or
  ``None`` before it has begun serving. Once serving has begun, this active
  set, not the role, says what is local to the process.

The check order is part of the contract: the first failing check refuses, and
the refusal names every setting or interface that fails that check, sorted.
"""

from __future__ import annotations

import ipaddress
import json
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from typing import Any

RUNTIMES = ("process", "function")
PHASES = ("client", "serve")

REFUSAL_CODES = (
    "role-invalid",
    "bind-invalid",
    "bind-missing",
    "bind-conflict",
    "no-provider",
    "local-only",
    "token-missing",
    "token-invalid",
    "auth-invalid",
    "auth-provider-on-http",
    "peers-invalid",
    "indirection-unset",
    "setting-collision",
    "body-limit-invalid",
    "type-unsupported",
    "description-invalid",
    "description-mismatch",
)

# Checks 17 and 18 (spec §4.3): a wagon's committed interface description.
DESCRIPTION_INVALID = "description-invalid"
DESCRIPTION_MISMATCH = "description-mismatch"

ROLE = "CARAVAN_RPC_ROLE"
PEERS = "CARAVAN_RPC_PEERS"
PEER_PREFIX = "CARAVAN_RPC_PEER_"
TOKEN_PREFIX = "CARAVAN_RPC_TOKEN_"
SHARED_SECRET = "CARAVAN_RPC_SHARED_SECRET"
AUTH = "CARAVAN_RPC_AUTH"
PORT = "PORT"
BIND_ADDR = "CARAVAN_RPC_BIND_ADDR"
MAX_BODY_BYTES = "CARAVAN_RPC_MAX_BODY_BYTES"

DEFAULT_BIND = "0.0.0.0:8080"
DEFAULT_HOST = "0.0.0.0"
DEFAULT_MAX_BODY_BYTES = 4 * 1024 * 1024
DEFAULT_TIMEOUT_MS = 30000

AUTH_MODES = ("bearer", "none", "provider")

# How a refusal names the explicit ``token`` argument (spec §7.4).
TOKEN_ARGUMENT = "token"


def valid_credential(value: str) -> bool:
    """Caravan's credential grammar (spec §7.4): only the bytes 0x21 through 0x7E.

    Wider than RFC 6750's ``b64token`` (punctuation such as ``!`` and ``#`` is
    kept); the space, control characters, DEL and every non-ASCII character
    fail it. A value that was not valid UTF-8 in the environment reaches the
    resolver with lone surrogates (``surrogateescape``) and fails it too.
    """
    return all("\x21" <= ch <= "\x7e" for ch in value)


class ExplicitToken:
    """The source of a caller's token when it is the explicit ``token`` argument.

    A setting is named by its string; the argument is this type, never a
    string, so a ``tokenSetting`` may name any valid setting name, ``explicit`` included.
    """

    __slots__ = ()

    def __repr__(self) -> str:
        return "EXPLICIT_TOKEN"


EXPLICIT_TOKEN = ExplicitToken()

# What a default representation shows in place of a credential, or of a value
# that may be one.
REDACTED = "<redacted>"


def token_from_json(source: str | ExplicitToken) -> str:
    """The JSON form the vectors compare for a caller token's source (spec §4.4).

    The explicit argument is ``"explicit"``; a setting is its name, and a
    setting called ``explicit`` is ``"setting:explicit"``. A setting name
    matches ``[A-Za-z_][A-Za-z0-9_]*`` (spec §8), so no name contains ``:``
    and no two sources share a form.
    """
    if isinstance(source, ExplicitToken):
        return "explicit"
    if source == "explicit":
        return "setting:explicit"
    return source

_INTERFACE_RE = re.compile(r"[A-Z][A-Za-z0-9]*", re.ASCII)
_SETTING_NAME_RE = re.compile(r"[A-Za-z_][A-Za-z0-9_]*", re.ASCII)
_PORT_RE = re.compile(r"[1-9][0-9]{0,4}", re.ASCII)
_POSITIVE_INT_RE = re.compile(r"[1-9][0-9]*", re.ASCII)
_HOST = r"(?:\[[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*\]|[A-Za-z0-9.-]+)"
_BIND_RE = re.compile(rf"({_HOST}):([1-9][0-9]{{0,4}})", re.ASCII)
_URL_RE = re.compile(rf"https?://({_HOST})(?::([0-9]{{1,5}}))?/?", re.ASCII)

_ENTRY_KEYS = {
    "inproc": frozenset({"mode"}),
    "http": frozenset({"mode", "url", "urlSetting", "tokenSetting", "timeout_ms"}),
    "function": frozenset({"mode", "url", "function_url", "timeout_ms"}),
}
_MODE_ALIASES = {"inproc": "inproc", "http": "http", "function": "function", "lambda": "function"}


# --------------------------------------------------------------------------- #
# Inputs
# --------------------------------------------------------------------------- #


@dataclass(frozen=True)
class Registration:
    """One wagon known to the process in this phase."""

    interface: str
    local_only: bool = False
    provided: bool = False
    version: str | None = None


@dataclass(frozen=True)
class ClientArgs:
    """Explicit ``client(I, url=, token=, timeout=)`` arguments.

    Its representation shows whether the token is set, never its value.
    """

    url: str | None = None
    # The explicit token. The resolver only checks it against the credential
    # grammar (§7.4); an empty one is selected but sends no header.
    token: str | None = None
    timeout_ms: float | None = None

    def __repr__(self) -> str:
        token = None if self.token is None else REDACTED
        return f"ClientArgs(url={self.url!r}, token={token}, timeout_ms={self.timeout_ms!r})"


@dataclass(frozen=True)
class ServeArgs:
    """Explicit serving arguments: ``serve(*interfaces, port=)``, the serve command, or a mount."""

    mounted: bool = False
    interfaces: tuple[str, ...] = ()
    port: int | None = None
    host: str | None = None
    max_body_bytes: int | None = None


@dataclass(frozen=True)
class Explicit:
    clients: Mapping[str, ClientArgs] = field(default_factory=dict)
    serve: ServeArgs | None = None


# --------------------------------------------------------------------------- #
# Outputs
# --------------------------------------------------------------------------- #


@dataclass(frozen=True)
class Refusal:
    code: str
    names: tuple[str, ...]

    def line(self) -> str:
        return f"caravan-rpc: refused: {self.code}: {','.join(self.names)}"

    def to_json(self) -> dict[str, Any]:
        return {"outcome": "refusal", "code": self.code, "names": list(self.names)}


@dataclass(frozen=True)
class DescriptionVerdict:
    """The outcome of comparing one wagon's code with its committed description.

    ``code`` is ``None`` when they agree, :data:`DESCRIPTION_INVALID` when the
    file is missing, not in the exact form or for another interface, and
    :data:`DESCRIPTION_MISMATCH` when the code disagrees with the file.
    ``detail`` says what failed (a diagnostic, or the difference), for the
    author; a refusal line never carries it.
    """

    interface: str
    code: str | None = None
    detail: str = ""

    def __post_init__(self) -> None:
        if self.code not in (None, DESCRIPTION_INVALID, DESCRIPTION_MISMATCH):
            raise ValueError(f"not a description verdict code: {self.code!r}")


def description_refusal(verdicts: Sequence[DescriptionVerdict]) -> Refusal | None:
    """Checks 17 and 18 (spec §4.3) over the verdicts of the wagons being bound.

    ``description-invalid`` first, then ``description-mismatch``; each names
    every interface that fails it, sorted and without repeats. ``None`` when
    every verdict agrees.
    """
    for code in (DESCRIPTION_INVALID, DESCRIPTION_MISMATCH):
        names = sorted({v.interface for v in verdicts if v.code == code})
        if names:
            return Refusal(code, tuple(names))
    return None


@dataclass(frozen=True)
class Callee:
    """How a caller reaches one interface."""

    mode: str  # "local", "http", "function"
    reason: str | None = None  # local only: "self", "inproc", "unset"
    url: str | None = None
    url_from: str | None = None
    # http only: a setting's name, or EXPLICIT_TOKEN for the argument; None
    # means no Authorization header.
    token_from: str | ExplicitToken | None = None
    timeout_ms: float = DEFAULT_TIMEOUT_MS

    @property
    def remote(self) -> bool:
        return self.mode != "local"

    def to_json(self) -> dict[str, Any]:
        if self.mode == "local":
            return {"mode": "local", "reason": self.reason}
        out: dict[str, Any] = {"mode": self.mode, "url": self.url, "urlFrom": self.url_from}
        if self.mode == "http":
            if self.token_from is None:
                out["token"] = None
            else:
                out["token"] = {"from": token_from_json(self.token_from)}
        out["timeoutMs"] = _json_number(self.timeout_ms)
        return out


@dataclass(frozen=True)
class Role:
    kind: str  # "none", "serve", "main+serve"
    interfaces: tuple[str, ...] = ()

    def to_json(self) -> dict[str, Any]:
        return {"kind": self.kind, "interfaces": list(self.interfaces)}


@dataclass(frozen=True)
class Bind:
    host: str
    port: int
    source: str  # "PORT", "CARAVAN_RPC_BIND_ADDR", "default", "explicit"

    @property
    def address(self) -> str:
        return f"{self.host}:{self.port}"

    def to_json(self) -> dict[str, Any]:
        return {"address": self.address, "from": self.source}


@dataclass(frozen=True)
class Auth:
    mode: str
    source: str  # "CARAVAN_RPC_AUTH" or "default"
    served: Mapping[str, str] = field(default_factory=dict)  # interface -> token setting

    def to_json(self) -> dict[str, Any]:
        return {
            "mode": self.mode,
            "from": self.source,
            "served": {name: {"from": src} for name, src in sorted(self.served.items())},
        }


@dataclass(frozen=True)
class BodyLimit:
    value: int
    source: str  # "CARAVAN_RPC_MAX_BODY_BYTES", "default", "explicit"

    def to_json(self) -> dict[str, Any]:
        return {"value": self.value, "from": self.source}


@dataclass(frozen=True)
class Snapshot:
    role: Role
    served: tuple[str, ...]
    bind: Bind | None
    auth: Auth | None
    max_body_bytes: BodyLimit | None
    callees: Mapping[str, Callee]
    clients: Mapping[str, Callee]

    def to_json(self) -> dict[str, Any]:
        return {
            "role": self.role.to_json(),
            "served": list(self.served),
            "bind": None if self.bind is None else self.bind.to_json(),
            "auth": None if self.auth is None else self.auth.to_json(),
            "maxBodyBytes": None if self.max_body_bytes is None else self.max_body_bytes.to_json(),
            "callees": {k: v.to_json() for k, v in sorted(self.callees.items())},
            "clients": {k: v.to_json() for k, v in sorted(self.clients.items())},
        }


class _Refused(Exception):
    def __init__(self, code: str, names: Sequence[str]) -> None:
        super().__init__(code)
        self.refusal = Refusal(code, tuple(sorted(set(names))))


def _json_number(value: float) -> int | float:
    return int(value) if float(value).is_integer() else value


# --------------------------------------------------------------------------- #
# Names
# --------------------------------------------------------------------------- #


def setting_suffix(interface: str) -> str:
    """Acronym-aware ASCII upper snake case (``LLMExtraction`` -> ``LLM_EXTRACTION``)."""
    out: list[str] = []
    for i, ch in enumerate(interface):
        if "A" <= ch <= "Z" and i > 0:
            prev = interface[i - 1]
            nxt = interface[i + 1] if i + 1 < len(interface) else ""
            prev_lower_or_digit = ("a" <= prev <= "z") or ("0" <= prev <= "9")
            prev_upper = "A" <= prev <= "Z"
            next_lower = "a" <= nxt <= "z" if nxt else False
            if prev != "_" and (prev_lower_or_digit or (prev_upper and next_lower)):
                out.append("_")
        out.append(ch.upper() if "a" <= ch <= "z" else ch)
    return "".join(out)


def _get(settings: Mapping[str, str], name: str) -> str | None:
    value = settings.get(name)
    return value if value else None


def _check_credentials(
    settings: Mapping[str, str],
    explicit: Explicit,
    clients: Mapping[str, Callee],
    served: Mapping[str, str],
) -> None:
    """Check 15, ``token-invalid``: every selected, non-empty bearer credential.

    Selected means what the caller's order picks for each client being built
    (an explicit argument included) and what the server's order picks for each
    served interface. A credential an earlier source shadows, a local callee
    and a function callee are not looked at. An explicit empty token is
    selected but sends no header, so it is not checked. The refusal names the
    setting, or ``token`` for the argument, never the value.
    """
    bad: list[str] = []
    for name, callee in clients.items():
        source = callee.token_from
        if callee.mode != "http" or source is None:
            continue
        if isinstance(source, ExplicitToken):
            value = explicit.clients[name].token or ""
            if value and not valid_credential(value):
                bad.append(TOKEN_ARGUMENT)
        else:
            value = _get(settings, source)
            if value is not None and not valid_credential(value):
                bad.append(source)
    for setting in served.values():
        value = _get(settings, setting)
        if value is not None and not valid_credential(value):
            bad.append(setting)
    if bad:
        raise _Refused("token-invalid", bad)


# --------------------------------------------------------------------------- #
# Parsers
# --------------------------------------------------------------------------- #


def parse_role(raw: str | None) -> Role | None:
    """Parse ``CARAVAN_RPC_ROLE``; ``None`` when it does not parse."""
    if raw is None:
        return Role("none")
    if raw.startswith("peer-"):
        name = raw[len("peer-") :]
        return Role("serve", (name,)) if _INTERFACE_RE.fullmatch(name) else None
    for prefix, kind in (("main+serve:", "main+serve"), ("serve:", "serve")):
        if raw.startswith(prefix):
            names = raw[len(prefix) :].split(",")
            if not all(_INTERFACE_RE.fullmatch(n) for n in names):
                return None
            if len(set(names)) != len(names):
                return None
            return Role(kind, tuple(names))
    return None


def _parse_port(raw: str) -> int | None:
    if not _PORT_RE.fullmatch(raw):
        return None
    port = int(raw)
    return port if port <= 65535 else None


def _valid_host(host: str) -> bool:
    """A bracketed host must hold a valid IPv6 address (RFC 4291 text form)."""
    if not host.startswith("["):
        return True
    try:
        ipaddress.IPv6Address(host[1:-1])
    except ValueError:
        return False
    return True


def _parse_bind_addr(raw: str) -> tuple[str, int] | None:
    m = _BIND_RE.fullmatch(raw)
    if m is None or not _valid_host(m.group(1)):
        return None
    port = int(m.group(2))
    if port > 65535:
        return None
    return m.group(1), port


def _valid_url(raw: Any) -> bool:
    """An ``http`` or ``https`` base address: host, optional port, no path, query or fragment."""
    if not isinstance(raw, str):
        return False
    m = _URL_RE.fullmatch(raw)
    if m is None or not _valid_host(m.group(1)):
        return False
    return m.group(2) is None or 1 <= int(m.group(2)) <= 65535


def _reject_duplicates(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    out: dict[str, Any] = {}
    for key, value in pairs:
        if key in out:
            raise ValueError(f"duplicate key {key!r}")
        out[key] = value
    return out


def _reject_constant(constant: str) -> Any:
    raise ValueError(f"non-finite JSON constant {constant!r}")


@dataclass(frozen=True)
class PeerEntry:
    mode: str  # "inproc", "http", "function"
    url: str | None = None
    url_setting: str | None = None
    token_setting: str | None = None
    timeout_ms: int | None = None


def _parse_entry(raw: Any) -> PeerEntry | None:
    if not isinstance(raw, dict):
        return None
    mode_raw = raw.get("mode")
    if not isinstance(mode_raw, str) or mode_raw not in _MODE_ALIASES:
        return None
    mode = _MODE_ALIASES[mode_raw]
    if not set(raw) <= _ENTRY_KEYS[mode]:
        return None
    timeout = raw.get("timeout_ms")
    if "timeout_ms" in raw and (type(timeout) is not int or timeout < 1):
        return None
    if mode == "inproc":
        return PeerEntry("inproc")
    if mode == "http":
        has_url, has_setting = "url" in raw, "urlSetting" in raw
        if has_url == has_setting:
            return None
        if has_url and not _valid_url(raw["url"]):
            return None
        for key in ("urlSetting", "tokenSetting"):
            if key in raw and (
                not isinstance(raw[key], str) or not _SETTING_NAME_RE.fullmatch(raw[key])
            ):
                return None
        return PeerEntry(
            "http",
            url=raw.get("url"),
            url_setting=raw.get("urlSetting"),
            token_setting=raw.get("tokenSetting"),
            timeout_ms=timeout,
        )
    has_url, has_fn = "url" in raw, "function_url" in raw
    if has_url == has_fn:
        return None
    url = raw["url"] if has_url else raw["function_url"]
    if not _valid_url(url):
        return None
    return PeerEntry("function", url=url, timeout_ms=timeout)


def parse_peers(raw: str | None) -> dict[str, PeerEntry] | None:
    """Parse ``CARAVAN_RPC_PEERS``; ``None`` when the table or any entry does not parse."""
    if raw is None:
        return {}
    try:
        table = json.loads(
            raw, object_pairs_hook=_reject_duplicates, parse_constant=_reject_constant
        )
    except (ValueError, RecursionError):
        return None
    if not isinstance(table, dict):
        return None
    out: dict[str, PeerEntry] = {}
    for name, entry_raw in table.items():
        if not _INTERFACE_RE.fullmatch(name):
            return None
        entry = _parse_entry(entry_raw)
        if entry is None:
            return None
        out[name] = entry
    return out


# --------------------------------------------------------------------------- #
# Resolution
# --------------------------------------------------------------------------- #


def resolve(
    *,
    settings: Mapping[str, str],
    runtime: str,
    phase: str,
    registrations: Sequence[Registration],
    explicit: Explicit | None = None,
    serving: Sequence[str] | None = None,
) -> Snapshot | Refusal:
    """Resolve one snapshot or refusal. Pure: the same inputs give the same output."""
    if runtime not in RUNTIMES:
        raise ValueError(f"unknown runtime {runtime!r}")
    if phase not in PHASES:
        raise ValueError(f"unknown phase {phase!r}")
    if serving is not None and phase != "client":
        raise ValueError("serving is an input of phase client")
    explicit = explicit if explicit is not None else Explicit()
    try:
        return _resolve(settings, runtime, phase, registrations, explicit, serving)
    except _Refused as exc:
        return exc.refusal


def _resolve(
    settings: Mapping[str, str],
    runtime: str,
    phase: str,
    registrations: Sequence[Registration],
    explicit: Explicit,
    serving: Sequence[str] | None,
) -> Snapshot:
    # Two registrations with one name are two distinct wagons (for example two
    # classes in different modules): a collision, refused at check 2.
    known: dict[str, Registration] = {}
    repeated: list[str] = []
    for reg in registrations:
        if reg.interface in known:
            repeated.append(reg.interface)
        else:
            known[reg.interface] = reg

    # 1. role-invalid
    role = parse_role(_get(settings, ROLE))
    if role is None:
        raise _Refused("role-invalid", [ROLE])
    # What this process serves, and so dispatches to itself. Serving requested in
    # code (or by a function adapter) with no interfaces takes the role's; a
    # role naming none is invalid.
    serve_args = explicit.serve if phase == "serve" else None
    served: tuple[str, ...] = ()
    if phase == "serve":
        if serve_args is not None:
            served = serve_args.interfaces or role.interfaces
            if not served:
                raise _Refused("role-invalid", [ROLE])
        else:
            served = role.interfaces
    # Self-dispatch covers only what is served. Once serving has begun, the
    # active serving set says so; before it (phase client), a process's role
    # says what it will serve; a function adapter serves its own interface, so
    # there the role names nothing local.
    if phase == "serve":
        self_served = set(served)
    elif serving is not None:
        self_served = set(serving)
    elif runtime == "process":
        self_served = set(role.interfaces)
    else:
        self_served = set()

    # 2. setting-collision
    by_suffix: dict[str, list[str]] = {}
    for name in known:
        by_suffix.setdefault(setting_suffix(name), []).append(name)
    colliding = [n for names in by_suffix.values() if len(names) > 1 for n in names]
    colliding += repeated
    if colliding:
        raise _Refused("setting-collision", colliding)
    suffix = {name: setting_suffix(name) for name in known}

    # 3. peers-invalid
    bad_peers: list[str] = []
    table = parse_peers(_get(settings, PEERS))
    if table is None:
        bad_peers.append(PEERS)
        table = {}
    direct: dict[str, str] = {}
    for name in known:
        setting = PEER_PREFIX + suffix[name]
        value = _get(settings, setting)
        if value is None:
            continue
        if _valid_url(value):
            direct[name] = value
        else:
            bad_peers.append(setting)
    for name in known:
        entry = table.get(name)
        if name in self_served or entry is None or entry.url_setting is None:
            continue
        target = _get(settings, entry.url_setting)
        if target is not None and not _valid_url(target):
            bad_peers.append(entry.url_setting)
    if bad_peers:
        raise _Refused("peers-invalid", bad_peers)

    # 4. indirection-unset
    unset: list[str] = []
    for name in known:
        entry = table.get(name)
        if name in self_served or entry is None:
            continue
        for ref in (entry.url_setting, entry.token_setting):
            if ref is not None and _get(settings, ref) is None:
                unset.append(ref)
    if unset:
        raise _Refused("indirection-unset", unset)

    # Callees from settings.
    def caller_token(name: str, entry: PeerEntry | None) -> str | None:
        per_interface = TOKEN_PREFIX + suffix[name]
        if _get(settings, per_interface) is not None:
            return per_interface
        if entry is not None and entry.token_setting is not None:
            if _get(settings, entry.token_setting) is not None:
                return entry.token_setting
        if _get(settings, SHARED_SECRET) is not None:
            return SHARED_SECRET
        return None

    callees: dict[str, Callee] = {}
    for name in known:
        entry = table.get(name)
        timeout = entry.timeout_ms if entry is not None and entry.timeout_ms else DEFAULT_TIMEOUT_MS
        if name in self_served:
            callees[name] = Callee("local", reason="self")
        elif name in direct:
            callees[name] = Callee(
                "http",
                url=direct[name],
                url_from=PEER_PREFIX + suffix[name],
                token_from=caller_token(name, entry if entry and entry.mode == "http" else None),
                timeout_ms=timeout,
            )
        elif entry is None:
            callees[name] = Callee("local", reason="unset")
        elif entry.mode == "inproc":
            callees[name] = Callee("local", reason="inproc")
        elif entry.mode == "http":
            if entry.url is not None:
                url, url_from = entry.url, PEERS
            else:
                url, url_from = _get(settings, entry.url_setting or ""), entry.url_setting
            callees[name] = Callee(
                "http",
                url=url,
                url_from=url_from,
                token_from=caller_token(name, entry),
                timeout_ms=timeout,
            )
        else:
            callees[name] = Callee("function", url=entry.url, url_from=PEERS, timeout_ms=timeout)

    clients: dict[str, Callee] = {}
    for name, args in explicit.clients.items():
        if name not in known:
            raise ValueError(f"explicit client for unknown wagon {name!r}")
        base = callees[name]
        entry = table.get(name)
        if args.url is not None:
            # An explicit address wins over every setting, self-dispatch included.
            http_entry = entry if entry is not None and entry.mode == "http" else None
            timeout = (
                args.timeout_ms
                if args.timeout_ms is not None
                else (entry.timeout_ms if entry is not None and entry.timeout_ms else DEFAULT_TIMEOUT_MS)
            )
            clients[name] = Callee(
                "http",
                url=args.url,
                url_from="explicit",
                token_from=EXPLICIT_TOKEN if args.token is not None else caller_token(name, http_entry),
                timeout_ms=timeout,
            )
        elif base.remote:
            clients[name] = Callee(
                base.mode,
                url=base.url,
                url_from=base.url_from,
                token_from=(
                    EXPLICIT_TOKEN
                    if args.token is not None and base.mode == "http"
                    else base.token_from
                ),
                timeout_ms=args.timeout_ms if args.timeout_ms is not None else base.timeout_ms,
            )
        else:
            clients[name] = base

    # 5. local-only (caller side)
    split_local = [
        name
        for name, reg in known.items()
        if reg.local_only
        and (callees[name].remote or (name in clients and clients[name].remote))
    ]
    if split_local:
        raise _Refused("local-only", split_local)

    if phase == "client" or not served:
        # 15. token-invalid (the clients being built)
        _check_credentials(settings, explicit, clients, {})
        return Snapshot(
            role=role,
            served=(),
            bind=None,
            auth=None,
            max_body_bytes=None,
            callees=callees,
            clients=clients,
        )

    mounted = serve_args is not None and serve_args.mounted

    # 6. auth-invalid, 7. auth-provider-on-http
    auth_raw = _get(settings, AUTH)
    if auth_raw is not None and auth_raw not in AUTH_MODES:
        raise _Refused("auth-invalid", [AUTH])
    if auth_raw is None:
        auth_mode, auth_source = ("provider" if runtime == "function" else "bearer"), "default"
    else:
        auth_mode, auth_source = auth_raw, AUTH
    if auth_mode == "provider" and runtime != "function":
        raise _Refused("auth-provider-on-http", [AUTH])

    # 8. bind-invalid, 9. bind-missing, 10. bind-conflict
    bind: Bind | None = None
    if runtime == "process" and not mounted:
        port_raw = _get(settings, PORT)
        addr_raw = _get(settings, BIND_ADDR)
        bad_bind: list[str] = []
        port = _parse_port(port_raw) if port_raw is not None else None
        if port_raw is not None and port is None:
            bad_bind.append(PORT)
        addr = _parse_bind_addr(addr_raw) if addr_raw is not None else None
        if addr_raw is not None and addr is None:
            bad_bind.append(BIND_ADDR)
        if bad_bind:
            raise _Refused("bind-invalid", bad_bind)
        if serve_args is None and role.kind == "main+serve":
            if addr is None:
                raise _Refused("bind-missing", [BIND_ADDR])
            if port is not None and addr[1] == port:
                raise _Refused("bind-conflict", [BIND_ADDR, PORT])
            bind = Bind(addr[0], addr[1], BIND_ADDR)
        elif serve_args is not None and serve_args.port is not None:
            bind = Bind(serve_args.host or DEFAULT_HOST, serve_args.port, "explicit")
        else:
            # An explicit host alone keeps the host; the port follows the order.
            host = serve_args.host if serve_args is not None and serve_args.host else None
            if port is not None:
                bind = Bind(host or DEFAULT_HOST, port, PORT)
            elif addr is not None:
                bind = Bind(host or addr[0], addr[1], BIND_ADDR)
            else:
                bind = Bind(host or DEFAULT_HOST, 8080, "default")

    # 11. body-limit-invalid
    body_raw = _get(settings, MAX_BODY_BYTES)
    if body_raw is not None and not _POSITIVE_INT_RE.fullmatch(body_raw):
        raise _Refused("body-limit-invalid", [MAX_BODY_BYTES])
    if serve_args is not None and serve_args.max_body_bytes is not None:
        body = BodyLimit(serve_args.max_body_bytes, "explicit")
    elif body_raw is not None:
        body = BodyLimit(int(body_raw), MAX_BODY_BYTES)
    else:
        body = BodyLimit(DEFAULT_MAX_BODY_BYTES, "default")

    # 12. no-provider
    unprovided = [n for n in served if n not in known or not known[n].provided]
    if unprovided:
        raise _Refused("no-provider", unprovided)

    # 13. local-only (serving side)
    local_served = [n for n in served if known[n].local_only]
    if local_served:
        raise _Refused("local-only", local_served)

    # 14. token-missing
    tokens: dict[str, str] = {}
    if auth_mode == "bearer":
        missing: list[str] = []
        for name in served:
            per_interface = TOKEN_PREFIX + suffix[name]
            if _get(settings, per_interface) is not None:
                tokens[name] = per_interface
            elif _get(settings, SHARED_SECRET) is not None:
                tokens[name] = SHARED_SECRET
            else:
                missing.append(name)
        if missing:
            raise _Refused("token-missing", missing)

    # 15. token-invalid (the clients being built, and each served token)
    _check_credentials(settings, explicit, clients, tokens)

    return Snapshot(
        role=role,
        served=tuple(sorted(served)),
        bind=bind,
        auth=Auth(auth_mode, auth_source, tokens),
        max_body_bytes=body,
        callees=callees,
        clients=clients,
    )
