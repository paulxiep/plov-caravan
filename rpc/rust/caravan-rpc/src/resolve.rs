//! Pure start-up resolver for the Caravan RPC start-up contract
//! (`wire/startup-v2.md`).
//!
//! The resolver turns one immutable set of inputs into either a [`Snapshot`]
//! or a [`Refusal`]. It performs no I/O: it never reads the environment, opens
//! sockets or touches the registry. The runtime ([`crate::startup`]) gathers
//! the inputs and acts on the result.
//!
//! Inputs ([`Inputs`]):
//!
//! * `settings`: the process settings read once (name to value); an empty
//!   value is the same as an absent one;
//! * `runtime`: [`Runtime::Process`], or [`Runtime::Function`] when the
//!   process entered through the function adapter;
//! * `phase`: [`Phase::Client`] (the caller checks at each client
//!   construction) or [`Phase::Serve`] (the serving checks at `run`, `serve`
//!   or mounting, which repeat the caller checks). A client phase carries the
//!   interfaces the process serves now, or `None` before serving has begun;
//!   once serving has begun, that active set, not the role, says what is local;
//! * `registrations`: every wagon known in that phase;
//! * `explicit`: arguments given in code, which win for their own object only.
//!
//! The check order is part of the contract: the first failing check refuses,
//! and the refusal names every setting or interface that fails that check,
//! sorted and without repeats.

use std::collections::{BTreeMap, BTreeSet};
use std::fmt;
use std::net::Ipv6Addr;

use serde::de::{Deserialize, Deserializer, MapAccess, SeqAccess, Visitor};
use serde_json::{Map, Value, json};

/// `CARAVAN_RPC_ROLE`.
pub const ROLE: &str = "CARAVAN_RPC_ROLE";
/// `CARAVAN_RPC_PEERS`.
pub const PEERS: &str = "CARAVAN_RPC_PEERS";
/// Prefix of the per-callee address setting `CARAVAN_RPC_PEER_<S>`.
pub const PEER_PREFIX: &str = "CARAVAN_RPC_PEER_";
/// Prefix of the per-interface token setting `CARAVAN_RPC_TOKEN_<S>`.
pub const TOKEN_PREFIX: &str = "CARAVAN_RPC_TOKEN_";
/// `CARAVAN_RPC_SHARED_SECRET`.
pub const SHARED_SECRET: &str = "CARAVAN_RPC_SHARED_SECRET";
/// `CARAVAN_RPC_AUTH`.
pub const AUTH: &str = "CARAVAN_RPC_AUTH";
/// `PORT`.
pub const PORT: &str = "PORT";
/// `CARAVAN_RPC_BIND_ADDR`.
pub const BIND_ADDR: &str = "CARAVAN_RPC_BIND_ADDR";
/// `CARAVAN_RPC_MAX_BODY_BYTES`.
pub const MAX_BODY_BYTES: &str = "CARAVAN_RPC_MAX_BODY_BYTES";

/// The default listen host.
pub const DEFAULT_HOST: &str = "0.0.0.0";
/// The default listen port.
pub const DEFAULT_PORT: u16 = 8080;
/// The default request body limit (4 MiB).
pub const DEFAULT_MAX_BODY_BYTES: u64 = 4 * 1024 * 1024;
/// The default client timeout in milliseconds.
pub const DEFAULT_TIMEOUT_MS: f64 = 30000.0;
/// How a refusal names the explicit `token` argument (`wire/startup-v2.md` §7.4).
pub const TOKEN_ARGUMENT: &str = "token";

/// The process settings, read once: setting name to value.
///
/// It reads as the map it holds. Its `Debug` output names the settings and
/// never shows a value: any setting may hold a credential (a `tokenSetting`
/// may name any setting), and the snapshot holds the whole environment.
#[derive(Clone, Default, PartialEq, Eq)]
pub struct Settings(BTreeMap<String, String>);

impl Settings {
    /// The settings in `map`.
    pub fn new(map: BTreeMap<String, String>) -> Self {
        Self(map)
    }
}

impl std::ops::Deref for Settings {
    type Target = BTreeMap<String, String>;

    fn deref(&self) -> &Self::Target {
        &self.0
    }
}

impl From<BTreeMap<String, String>> for Settings {
    fn from(map: BTreeMap<String, String>) -> Self {
        Self(map)
    }
}

impl IntoIterator for Settings {
    type Item = (String, String);
    type IntoIter = std::collections::btree_map::IntoIter<String, String>;

    fn into_iter(self) -> Self::IntoIter {
        self.0.into_iter()
    }
}

impl<'a> IntoIterator for &'a Settings {
    type Item = (&'a String, &'a String);
    type IntoIter = std::collections::btree_map::Iter<'a, String, String>;

    fn into_iter(self) -> Self::IntoIter {
        self.0.iter()
    }
}

impl FromIterator<(String, String)> for Settings {
    fn from_iter<I: IntoIterator<Item = (String, String)>>(iter: I) -> Self {
        Self(iter.into_iter().collect())
    }
}

impl fmt::Debug for Settings {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_map()
            .entries(self.0.keys().map(|name| (name, Redacted)))
            .finish()
    }
}

/// What a `Debug` output shows in place of a credential, or of a value that
/// may be one: `<redacted>`.
#[derive(Clone, Copy)]
pub(crate) struct Redacted;

impl fmt::Debug for Redacted {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("<redacted>")
    }
}

/// Whether a credential is set, for a `Debug` output: `Some(<redacted>)` or
/// `None`, never its value.
pub(crate) fn redacted<T>(value: &Option<T>) -> Option<Redacted> {
    value.as_ref().map(|_| Redacted)
}

// ---------------------------------------------------------------------------
// Inputs
// ---------------------------------------------------------------------------

/// How the process was entered.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Runtime {
    /// An ordinary process: a standalone listener or a mount.
    Process,
    /// The SDK's function adapter.
    Function,
}

/// Which checks run.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Phase {
    /// The caller checks, at each client construction. `serving` is the set of
    /// interfaces this process serves now, or `None` before serving has begun.
    Client { serving: Option<Vec<String>> },
    /// The serving checks, when serving begins. They repeat the caller checks.
    Serve,
}

/// One wagon known to the process in this phase.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Registration {
    pub interface: String,
    pub local_only: bool,
    pub provided: bool,
    pub version: Option<String>,
}

/// Explicit client arguments given in code. Its `Debug` output shows whether
/// the token is set, never its value.
#[derive(Clone, Default, PartialEq)]
pub struct ClientArgs {
    /// An explicit base address.
    pub url: Option<String>,
    /// An explicit token. The resolver only checks it against the credential
    /// grammar (§7.4); an empty one is selected but sends no header.
    pub token: Option<String>,
    /// An explicit timeout in milliseconds.
    pub timeout_ms: Option<f64>,
}

impl fmt::Debug for ClientArgs {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("ClientArgs")
            .field("url", &self.url)
            .field("token", &redacted(&self.token))
            .field("timeout_ms", &self.timeout_ms)
            .finish()
    }
}

/// Explicit serving arguments: serving in code, a mount, or the function adapter.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ServeArgs {
    /// A mount: the application owns the listener.
    pub mounted: bool,
    /// The interfaces to serve; empty means the role's.
    pub interfaces: Vec<String>,
    pub port: Option<u16>,
    pub host: Option<String>,
    pub max_body_bytes: Option<u64>,
}

/// Arguments in code.
#[derive(Debug, Clone, Default, PartialEq)]
pub struct Explicit {
    pub clients: BTreeMap<String, ClientArgs>,
    pub serve: Option<ServeArgs>,
}

/// Everything the resolver reads.
#[derive(Debug, Clone, Copy)]
pub struct Inputs<'a> {
    pub settings: &'a Settings,
    pub runtime: Runtime,
    pub phase: &'a Phase,
    pub registrations: &'a [Registration],
    pub explicit: &'a Explicit,
}

// ---------------------------------------------------------------------------
// Outputs
// ---------------------------------------------------------------------------

/// A refusal code (`wire/startup-v2.md` §11).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord)]
pub enum RefusalCode {
    RoleInvalid,
    SettingCollision,
    PeersInvalid,
    IndirectionUnset,
    LocalOnly,
    AuthInvalid,
    AuthProviderOnHttp,
    BindInvalid,
    BindMissing,
    BindConflict,
    BodyLimitInvalid,
    NoProvider,
    TokenMissing,
    /// The selected, non-empty bearer credential is not made of visible
    /// ASCII (`0x21`–`0x7E`): Caravan's credential grammar. A value that was
    /// not valid UTF-8 in the environment fails it too.
    TokenInvalid,
    TypeUnsupported,
}

impl RefusalCode {
    /// Every refusal code.
    pub const ALL: [RefusalCode; 15] = [
        RefusalCode::RoleInvalid,
        RefusalCode::SettingCollision,
        RefusalCode::PeersInvalid,
        RefusalCode::IndirectionUnset,
        RefusalCode::LocalOnly,
        RefusalCode::AuthInvalid,
        RefusalCode::AuthProviderOnHttp,
        RefusalCode::BindInvalid,
        RefusalCode::BindMissing,
        RefusalCode::BindConflict,
        RefusalCode::BodyLimitInvalid,
        RefusalCode::NoProvider,
        RefusalCode::TokenMissing,
        RefusalCode::TokenInvalid,
        RefusalCode::TypeUnsupported,
    ];

    /// The code as the contract spells it.
    pub fn as_str(self) -> &'static str {
        match self {
            RefusalCode::RoleInvalid => "role-invalid",
            RefusalCode::SettingCollision => "setting-collision",
            RefusalCode::PeersInvalid => "peers-invalid",
            RefusalCode::IndirectionUnset => "indirection-unset",
            RefusalCode::LocalOnly => "local-only",
            RefusalCode::AuthInvalid => "auth-invalid",
            RefusalCode::AuthProviderOnHttp => "auth-provider-on-http",
            RefusalCode::BindInvalid => "bind-invalid",
            RefusalCode::BindMissing => "bind-missing",
            RefusalCode::BindConflict => "bind-conflict",
            RefusalCode::BodyLimitInvalid => "body-limit-invalid",
            RefusalCode::NoProvider => "no-provider",
            RefusalCode::TokenMissing => "token-missing",
            RefusalCode::TokenInvalid => "token-invalid",
            RefusalCode::TypeUnsupported => "type-unsupported",
        }
    }

    /// Parse a code as the contract spells it.
    pub fn parse(raw: &str) -> Option<Self> {
        Self::ALL.into_iter().find(|c| c.as_str() == raw)
    }
}

impl fmt::Display for RefusalCode {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// A refusal: the code and the names that fail it, sorted and without repeats.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Refusal {
    pub code: RefusalCode,
    pub names: Vec<String>,
}

impl Refusal {
    /// Build a refusal; the names are sorted and deduplicated.
    pub fn new<I, S>(code: RefusalCode, names: I) -> Self
    where
        I: IntoIterator<Item = S>,
        S: Into<String>,
    {
        let names: BTreeSet<String> = names.into_iter().map(Into::into).collect();
        Self {
            code,
            names: names.into_iter().collect(),
        }
    }

    /// The one standard-error line: `caravan-rpc: refused: <code>: <names>`.
    pub fn line(&self) -> String {
        format!("caravan-rpc: refused: {}: {}", self.code, self.names.join(","))
    }

    /// The JSON form the vectors compare.
    pub fn to_json(&self) -> Value {
        json!({"outcome": "refusal", "code": self.code.as_str(), "names": self.names})
    }
}

impl fmt::Display for Refusal {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.line())
    }
}

impl std::error::Error for Refusal {}

/// Why a local callee is local.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum LocalReason {
    /// This process serves the interface.
    SelfServed,
    /// The peer table says `inproc`.
    Inproc,
    /// Nothing places it elsewhere.
    Unset,
}

impl LocalReason {
    fn as_str(self) -> &'static str {
        match self {
            LocalReason::SelfServed => "self",
            LocalReason::Inproc => "inproc",
            LocalReason::Unset => "unset",
        }
    }
}

/// Where a caller's bearer token comes from: the explicit argument or a
/// setting. The two are told apart by type, never by name: a `tokenSetting`
/// may name any valid setting name, `explicit` included.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum TokenSource {
    /// The explicit `token` argument given in code.
    Explicit,
    /// The setting of this name.
    Setting(String),
}

impl TokenSource {
    /// The JSON form the vectors compare (`wire/startup-v2.md` §4.4): the
    /// explicit argument is `"explicit"`; a setting is its name, and a setting
    /// called `explicit` is `"setting:explicit"`. A setting name matches
    /// `[A-Za-z_][A-Za-z0-9_]*` (§8), so no name contains `:` and no two
    /// sources share a form.
    pub fn to_json_form(&self) -> String {
        match self {
            TokenSource::Explicit => "explicit".to_string(),
            TokenSource::Setting(name) if name == "explicit" => "setting:explicit".to_string(),
            TokenSource::Setting(name) => name.clone(),
        }
    }
}

/// Caravan's credential grammar (`wire/startup-v2.md` §7.4): a non-empty
/// bearer credential is made of the bytes `0x21` through `0x7E` only. It is
/// wider than RFC 6750's `b64token` (punctuation such as `!` and `#` is kept)
/// and excludes the space, control characters, DEL and every non-ASCII
/// character.
pub fn valid_credential(value: &str) -> bool {
    value.bytes().all(|b| (0x21..=0x7e).contains(&b))
}

/// How a caller reaches one interface.
#[derive(Debug, Clone, PartialEq)]
pub enum Callee {
    /// In process.
    Local { reason: LocalReason },
    /// Over HTTP with an optional bearer token.
    Http {
        url: String,
        url_from: String,
        /// Where the token comes from; `None` sends no `Authorization` header.
        token_from: Option<TokenSource>,
        timeout_ms: f64,
    },
    /// A function address, signed by the platform.
    Function {
        url: String,
        url_from: String,
        timeout_ms: f64,
    },
}

impl Callee {
    /// Whether the callee is reached over the wire.
    pub fn is_remote(&self) -> bool {
        !matches!(self, Callee::Local { .. })
    }

    /// The JSON form the vectors compare.
    pub fn to_json(&self) -> Value {
        match self {
            Callee::Local { reason } => json!({"mode": "local", "reason": reason.as_str()}),
            Callee::Http {
                url,
                url_from,
                token_from,
                timeout_ms,
            } => json!({
                "mode": "http",
                "url": url,
                "urlFrom": url_from,
                "token": token_from.as_ref().map(|from| json!({"from": from.to_json_form()})),
                "timeoutMs": json_number(*timeout_ms),
            }),
            Callee::Function {
                url,
                url_from,
                timeout_ms,
            } => json!({
                "mode": "function",
                "url": url,
                "urlFrom": url_from,
                "timeoutMs": json_number(*timeout_ms),
            }),
        }
    }
}

/// The parsed role.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RoleKind {
    None,
    Serve,
    MainServe,
}

impl RoleKind {
    fn as_str(self) -> &'static str {
        match self {
            RoleKind::None => "none",
            RoleKind::Serve => "serve",
            RoleKind::MainServe => "main+serve",
        }
    }
}

/// `CARAVAN_RPC_ROLE`, parsed.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Role {
    pub kind: RoleKind,
    pub interfaces: Vec<String>,
}

/// Where a standalone listener binds, and which input said so.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Bind {
    /// The host as written (an IPv6 host keeps its brackets).
    pub host: String,
    pub port: u16,
    /// `PORT`, `CARAVAN_RPC_BIND_ADDR`, `default` or `explicit`.
    pub from: String,
}

impl Bind {
    /// `host:port`.
    pub fn address(&self) -> String {
        format!("{}:{}", self.host, self.port)
    }
}

/// The server's authentication mode.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum AuthMode {
    Bearer,
    None,
    Provider,
}

impl AuthMode {
    fn parse(raw: &str) -> Option<Self> {
        match raw {
            "bearer" => Some(AuthMode::Bearer),
            "none" => Some(AuthMode::None),
            "provider" => Some(AuthMode::Provider),
            _ => None,
        }
    }

    fn as_str(self) -> &'static str {
        match self {
            AuthMode::Bearer => "bearer",
            AuthMode::None => "none",
            AuthMode::Provider => "provider",
        }
    }
}

/// The server's authentication, with each served interface's token setting.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Auth {
    pub mode: AuthMode,
    /// `CARAVAN_RPC_AUTH` or `default`.
    pub from: String,
    /// Interface to the setting its bearer token comes from.
    pub served: BTreeMap<String, String>,
}

/// The request body limit and which input set it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct BodyLimit {
    pub value: u64,
    pub from: String,
}

/// The resolved snapshot.
#[derive(Debug, Clone, PartialEq)]
pub struct Snapshot {
    pub role: Role,
    /// The interfaces served, sorted.
    pub served: Vec<String>,
    pub bind: Option<Bind>,
    pub auth: Option<Auth>,
    pub max_body_bytes: Option<BodyLimit>,
    /// For every known wagon, how this process's plain client reaches it.
    pub callees: BTreeMap<String, Callee>,
    /// For each explicit client, how that object reaches its callee.
    pub clients: BTreeMap<String, Callee>,
}

impl Snapshot {
    /// The JSON form the vectors compare (`wire/startup-v2.md` §4.4).
    pub fn to_json(&self) -> Value {
        let mut out = Map::new();
        out.insert(
            "role".into(),
            json!({"kind": self.role.kind.as_str(), "interfaces": self.role.interfaces}),
        );
        out.insert("served".into(), json!(self.served));
        out.insert(
            "bind".into(),
            self.bind
                .as_ref()
                .map_or(Value::Null, |b| json!({"address": b.address(), "from": b.from})),
        );
        out.insert(
            "auth".into(),
            self.auth.as_ref().map_or(Value::Null, |a| {
                let served: Map<String, Value> = a
                    .served
                    .iter()
                    .map(|(name, from)| (name.clone(), json!({"from": from})))
                    .collect();
                json!({"mode": a.mode.as_str(), "from": a.from, "served": served})
            }),
        );
        out.insert(
            "maxBodyBytes".into(),
            self.max_body_bytes
                .as_ref()
                .map_or(Value::Null, |b| json!({"value": b.value, "from": b.from})),
        );
        let callees: Map<String, Value> = self
            .callees
            .iter()
            .map(|(k, v)| (k.clone(), v.to_json()))
            .collect();
        out.insert("callees".into(), Value::Object(callees));
        let clients: Map<String, Value> = self
            .clients
            .iter()
            .map(|(k, v)| (k.clone(), v.to_json()))
            .collect();
        out.insert("clients".into(), Value::Object(clients));
        Value::Object(out)
    }
}

fn json_number(value: f64) -> Value {
    if value.fract() == 0.0 && value.abs() < 9.0e15 {
        json!(value as i64)
    } else {
        json!(value)
    }
}

// ---------------------------------------------------------------------------
// Names
// ---------------------------------------------------------------------------

/// Acronym-aware ASCII upper snake case (`LLMExtraction` -> `LLM_EXTRACTION`).
pub fn setting_suffix(interface: &str) -> String {
    let chars: Vec<char> = interface.chars().collect();
    let mut out = String::with_capacity(interface.len() + 4);
    for (i, &ch) in chars.iter().enumerate() {
        if ch.is_ascii_uppercase() && i > 0 {
            let prev = chars[i - 1];
            let next = chars.get(i + 1).copied();
            let prev_lower_or_digit = prev.is_ascii_lowercase() || prev.is_ascii_digit();
            let next_lower = next.is_some_and(|c| c.is_ascii_lowercase());
            if prev != '_' && (prev_lower_or_digit || (prev.is_ascii_uppercase() && next_lower)) {
                out.push('_');
            }
        }
        out.push(ch.to_ascii_uppercase());
    }
    out
}

/// Whether `name` matches `^[A-Z][A-Za-z0-9]*$`.
pub fn is_interface_name(name: &str) -> bool {
    let mut chars = name.chars();
    chars.next().is_some_and(|c| c.is_ascii_uppercase())
        && chars.all(|c| c.is_ascii_alphanumeric())
}

fn is_setting_name(name: &str) -> bool {
    let mut chars = name.chars();
    chars.next().is_some_and(|c| c.is_ascii_alphabetic() || c == '_')
        && chars.all(|c| c.is_ascii_alphanumeric() || c == '_')
}

fn get<'s>(settings: &'s Settings, name: &str) -> Option<&'s str> {
    settings
        .get(name)
        .map(String::as_str)
        .filter(|v| !v.is_empty())
}

// ---------------------------------------------------------------------------
// Parsers
// ---------------------------------------------------------------------------

/// Parse `CARAVAN_RPC_ROLE`; `None` when it does not parse. Unset is no role.
pub fn parse_role(raw: Option<&str>) -> Option<Role> {
    let Some(raw) = raw else {
        return Some(Role {
            kind: RoleKind::None,
            interfaces: Vec::new(),
        });
    };
    if let Some(name) = raw.strip_prefix("peer-") {
        return is_interface_name(name).then(|| Role {
            kind: RoleKind::Serve,
            interfaces: vec![name.to_string()],
        });
    }
    for (prefix, kind) in [
        ("main+serve:", RoleKind::MainServe),
        ("serve:", RoleKind::Serve),
    ] {
        if let Some(list) = raw.strip_prefix(prefix) {
            let names: Vec<String> = list.split(',').map(str::to_string).collect();
            if !names.iter().all(|n| is_interface_name(n)) {
                return None;
            }
            let distinct: BTreeSet<&String> = names.iter().collect();
            if distinct.len() != names.len() {
                return None;
            }
            return Some(Role {
                kind,
                interfaces: names,
            });
        }
    }
    None
}

/// Decimal `1`–`65535`, no leading zero.
fn parse_port(raw: &str) -> Option<u16> {
    let bytes = raw.as_bytes();
    if bytes.is_empty()
        || bytes.len() > 5
        || bytes[0] == b'0'
        || !bytes.iter().all(u8::is_ascii_digit)
    {
        return None;
    }
    raw.parse::<u32>()
        .ok()
        .filter(|p| *p <= 65535)
        .map(|p| p as u16)
}

/// Split a leading host off `s`: a bracketed IPv6 literal (validated) or a
/// name of `[A-Za-z0-9.-]+`. Returns the host as written and the rest.
fn split_host(s: &str) -> Option<(&str, &str)> {
    if let Some(after) = s.strip_prefix('[') {
        let end = after.find(']')?;
        let inner = &after[..end];
        if !inner.contains(':')
            || !inner
                .chars()
                .all(|c| c.is_ascii_hexdigit() || c == ':' || c == '.')
        {
            return None;
        }
        // What is between the brackets must be an IPv6 address (RFC 4291 text form).
        inner.parse::<Ipv6Addr>().ok()?;
        let host_len = end + 2;
        return Some((&s[..host_len], &s[host_len..]));
    }
    let len = s
        .find(|c: char| !(c.is_ascii_alphanumeric() || c == '.' || c == '-'))
        .unwrap_or(s.len());
    (len > 0).then(|| (&s[..len], &s[len..]))
}

/// `host:port`; an IPv6 host in brackets.
fn parse_bind_addr(raw: &str) -> Option<(String, u16)> {
    let (host, rest) = split_host(raw)?;
    let port = parse_port(rest.strip_prefix(':')?)?;
    Some((host.to_string(), port))
}

/// An `http` or `https` base address: host, optional port, optional trailing
/// `/`, no path, query or fragment.
fn valid_url(raw: &str) -> bool {
    let Some(rest) = raw
        .strip_prefix("http://")
        .or_else(|| raw.strip_prefix("https://"))
    else {
        return false;
    };
    let Some((_, rest)) = split_host(rest) else {
        return false;
    };
    let rest = rest.strip_suffix('/').unwrap_or(rest);
    if rest.is_empty() {
        return true;
    }
    let Some(digits) = rest.strip_prefix(':') else {
        return false;
    };
    !digits.is_empty()
        && digits.len() <= 5
        && digits.bytes().all(|b| b.is_ascii_digit())
        && digits
            .parse::<u32>()
            .is_ok_and(|p| (1..=65535).contains(&p))
}

/// One parsed `CARAVAN_RPC_PEERS` entry.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PeerEntry {
    /// `inproc`, `http` or `function` (`lambda` is read as `function`).
    pub mode: PeerMode,
    pub url: Option<String>,
    pub url_setting: Option<String>,
    pub token_setting: Option<String>,
    pub timeout_ms: Option<u64>,
}

/// A peer table entry's mode.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum PeerMode {
    Inproc,
    Http,
    Function,
}

/// A JSON value parsed with duplicate keys rejected at every depth.
struct StrictValue(Value);

impl<'de> Deserialize<'de> for StrictValue {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        deserializer.deserialize_any(StrictVisitor).map(StrictValue)
    }
}

struct StrictVisitor;

impl<'de> Visitor<'de> for StrictVisitor {
    type Value = Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("a JSON value")
    }

    fn visit_bool<E>(self, v: bool) -> Result<Value, E> {
        Ok(Value::Bool(v))
    }

    fn visit_i64<E>(self, v: i64) -> Result<Value, E> {
        Ok(Value::from(v))
    }

    fn visit_u64<E>(self, v: u64) -> Result<Value, E> {
        Ok(Value::from(v))
    }

    fn visit_f64<E: serde::de::Error>(self, v: f64) -> Result<Value, E> {
        serde_json::Number::from_f64(v)
            .map(Value::Number)
            .ok_or_else(|| E::custom("non-finite number"))
    }

    fn visit_str<E>(self, v: &str) -> Result<Value, E> {
        Ok(Value::String(v.to_string()))
    }

    fn visit_string<E>(self, v: String) -> Result<Value, E> {
        Ok(Value::String(v))
    }

    fn visit_unit<E>(self) -> Result<Value, E> {
        Ok(Value::Null)
    }

    fn visit_none<E>(self) -> Result<Value, E> {
        Ok(Value::Null)
    }

    fn visit_seq<A: SeqAccess<'de>>(self, mut seq: A) -> Result<Value, A::Error> {
        let mut out = Vec::new();
        while let Some(StrictValue(v)) = seq.next_element()? {
            out.push(v);
        }
        Ok(Value::Array(out))
    }

    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Value, A::Error> {
        let mut out = Map::new();
        while let Some(key) = map.next_key::<String>()? {
            let StrictValue(value) = map.next_value()?;
            if out.contains_key(&key) {
                return Err(serde::de::Error::custom(format!("duplicate key {key:?}")));
            }
            out.insert(key, value);
        }
        Ok(Value::Object(out))
    }
}

fn parse_entry(raw: &Value) -> Option<PeerEntry> {
    let obj = raw.as_object()?;
    let mode = match obj.get("mode")?.as_str()? {
        "inproc" => PeerMode::Inproc,
        "http" => PeerMode::Http,
        "function" | "lambda" => PeerMode::Function,
        _ => return None,
    };
    let allowed: &[&str] = match mode {
        PeerMode::Inproc => &["mode"],
        PeerMode::Http => &["mode", "url", "urlSetting", "tokenSetting", "timeout_ms"],
        PeerMode::Function => &["mode", "url", "function_url", "timeout_ms"],
    };
    if !obj.keys().all(|k| allowed.contains(&k.as_str())) {
        return None;
    }
    let timeout_ms = match obj.get("timeout_ms") {
        None => None,
        Some(v) => {
            // A positive JSON integer; a fraction, a boolean or a string is not.
            let n = v.as_u64().filter(|_| v.is_u64())?;
            if n < 1 {
                return None;
            }
            Some(n)
        }
    };
    match mode {
        PeerMode::Inproc => Some(PeerEntry {
            mode,
            url: None,
            url_setting: None,
            token_setting: None,
            timeout_ms: None,
        }),
        PeerMode::Http => {
            let has_url = obj.contains_key("url");
            if has_url == obj.contains_key("urlSetting") {
                return None;
            }
            let url = match obj.get("url") {
                None => None,
                Some(v) => {
                    let s = v.as_str()?;
                    if !valid_url(s) {
                        return None;
                    }
                    Some(s.to_string())
                }
            };
            let setting = |key: &str| -> Result<Option<String>, ()> {
                match obj.get(key) {
                    None => Ok(None),
                    Some(v) => match v.as_str() {
                        Some(s) if is_setting_name(s) => Ok(Some(s.to_string())),
                        _ => Err(()),
                    },
                }
            };
            let url_setting = setting("urlSetting").ok()?;
            let token_setting = setting("tokenSetting").ok()?;
            Some(PeerEntry {
                mode,
                url,
                url_setting,
                token_setting,
                timeout_ms,
            })
        }
        PeerMode::Function => {
            let has_url = obj.contains_key("url");
            if has_url == obj.contains_key("function_url") {
                return None;
            }
            let url = obj
                .get(if has_url { "url" } else { "function_url" })?
                .as_str()?;
            if !valid_url(url) {
                return None;
            }
            Some(PeerEntry {
                mode,
                url: Some(url.to_string()),
                url_setting: None,
                token_setting: None,
                timeout_ms,
            })
        }
    }
}

/// Parse `CARAVAN_RPC_PEERS`; `None` when the table or any entry does not parse.
pub fn parse_peers(raw: Option<&str>) -> Option<BTreeMap<String, PeerEntry>> {
    let Some(raw) = raw else {
        return Some(BTreeMap::new());
    };
    let StrictValue(table) = serde_json::from_str::<StrictValue>(raw).ok()?;
    let table = table.as_object()?;
    let mut out = BTreeMap::new();
    for (name, entry) in table {
        if !is_interface_name(name) {
            return None;
        }
        out.insert(name.clone(), parse_entry(entry)?);
    }
    Some(out)
}

// ---------------------------------------------------------------------------
// Resolution
// ---------------------------------------------------------------------------

/// Resolve one snapshot or refusal. Pure: the same inputs give the same output.
///
/// # Panics
///
/// If `explicit.clients` names an interface that is not among the
/// registrations: a client is always for a known wagon.
pub fn resolve(inputs: Inputs<'_>) -> Result<Snapshot, Refusal> {
    let Inputs {
        settings,
        runtime,
        phase,
        registrations,
        explicit,
    } = inputs;
    let serve_phase = matches!(phase, Phase::Serve);

    // Two registrations with one name are two distinct wagons: a collision,
    // refused at check 2.
    let mut known: BTreeMap<&str, &Registration> = BTreeMap::new();
    let mut repeated: Vec<String> = Vec::new();
    for reg in registrations {
        if known.contains_key(reg.interface.as_str()) {
            repeated.push(reg.interface.clone());
        } else {
            known.insert(reg.interface.as_str(), reg);
        }
    }

    // 1. role-invalid
    let role = parse_role(get(settings, ROLE))
        .ok_or_else(|| Refusal::new(RefusalCode::RoleInvalid, [ROLE]))?;
    // What this process serves. Serving requested in code (or by a function
    // adapter) with no interfaces takes the role's; a role naming none is invalid.
    let serve_args = if serve_phase {
        explicit.serve.as_ref()
    } else {
        None
    };
    let served: Vec<String> = if serve_phase {
        match serve_args {
            Some(args) => {
                let served = if args.interfaces.is_empty() {
                    role.interfaces.clone()
                } else {
                    args.interfaces.clone()
                };
                if served.is_empty() {
                    return Err(Refusal::new(RefusalCode::RoleInvalid, [ROLE]));
                }
                served
            }
            None => role.interfaces.clone(),
        }
    } else {
        Vec::new()
    };
    // Self-dispatch covers only what is served. Once serving has begun the
    // active serving set says so; before it, a process's role says what it will
    // serve; a function adapter serves its own interface, so there the role
    // names nothing local.
    let self_served: BTreeSet<String> = match phase {
        Phase::Serve => served.iter().cloned().collect(),
        Phase::Client {
            serving: Some(serving),
        } => serving.iter().cloned().collect(),
        Phase::Client { serving: None } => match runtime {
            Runtime::Process => role.interfaces.iter().cloned().collect(),
            Runtime::Function => BTreeSet::new(),
        },
    };

    // 2. setting-collision
    let mut by_suffix: BTreeMap<String, Vec<&str>> = BTreeMap::new();
    for name in known.keys() {
        by_suffix.entry(setting_suffix(name)).or_default().push(name);
    }
    let mut colliding: Vec<String> = by_suffix
        .values()
        .filter(|names| names.len() > 1)
        .flatten()
        .map(|n| n.to_string())
        .collect();
    colliding.extend(repeated);
    if !colliding.is_empty() {
        return Err(Refusal::new(RefusalCode::SettingCollision, colliding));
    }
    let suffix = |name: &str| setting_suffix(name);

    // 3. peers-invalid
    let mut bad_peers: Vec<String> = Vec::new();
    let table = match parse_peers(get(settings, PEERS)) {
        Some(t) => t,
        None => {
            bad_peers.push(PEERS.to_string());
            BTreeMap::new()
        }
    };
    let mut direct: BTreeMap<&str, &str> = BTreeMap::new();
    for name in known.keys() {
        let setting = format!("{PEER_PREFIX}{}", suffix(name));
        let Some(value) = get(settings, &setting) else {
            continue;
        };
        if valid_url(value) {
            direct.insert(name, value);
        } else {
            bad_peers.push(setting);
        }
    }
    for name in known.keys() {
        if self_served.contains(*name) {
            continue;
        }
        let Some(url_setting) = table.get(*name).and_then(|e| e.url_setting.as_deref()) else {
            continue;
        };
        if let Some(target) = get(settings, url_setting)
            && !valid_url(target)
        {
            bad_peers.push(url_setting.to_string());
        }
    }
    if !bad_peers.is_empty() {
        return Err(Refusal::new(RefusalCode::PeersInvalid, bad_peers));
    }

    // 4. indirection-unset
    let mut unset: Vec<String> = Vec::new();
    for name in known.keys() {
        if self_served.contains(*name) {
            continue;
        }
        let Some(entry) = table.get(*name) else {
            continue;
        };
        for reference in [&entry.url_setting, &entry.token_setting]
            .into_iter()
            .flatten()
        {
            if get(settings, reference).is_none() {
                unset.push(reference.clone());
            }
        }
    }
    if !unset.is_empty() {
        return Err(Refusal::new(RefusalCode::IndirectionUnset, unset));
    }

    // Callees from settings.
    let caller_token = |name: &str, entry: Option<&PeerEntry>| -> Option<TokenSource> {
        let per_interface = format!("{TOKEN_PREFIX}{}", suffix(name));
        if get(settings, &per_interface).is_some() {
            return Some(TokenSource::Setting(per_interface));
        }
        if let Some(token_setting) = entry.and_then(|e| e.token_setting.as_deref())
            && get(settings, token_setting).is_some()
        {
            return Some(TokenSource::Setting(token_setting.to_string()));
        }
        if get(settings, SHARED_SECRET).is_some() {
            return Some(TokenSource::Setting(SHARED_SECRET.to_string()));
        }
        None
    };
    let entry_timeout = |entry: Option<&PeerEntry>| -> f64 {
        entry
            .and_then(|e| e.timeout_ms)
            .map_or(DEFAULT_TIMEOUT_MS, |t| t as f64)
    };
    fn http_entry(entry: Option<&PeerEntry>) -> Option<&PeerEntry> {
        entry.filter(|e| e.mode == PeerMode::Http)
    }

    let mut callees: BTreeMap<String, Callee> = BTreeMap::new();
    for name in known.keys() {
        let entry = table.get(*name);
        let timeout_ms = entry_timeout(entry);
        let callee = if self_served.contains(*name) {
            Callee::Local {
                reason: LocalReason::SelfServed,
            }
        } else if let Some(url) = direct.get(name) {
            Callee::Http {
                url: url.to_string(),
                url_from: format!("{PEER_PREFIX}{}", suffix(name)),
                token_from: caller_token(name, http_entry(entry)),
                timeout_ms,
            }
        } else {
            match entry {
                None => Callee::Local {
                    reason: LocalReason::Unset,
                },
                Some(e) => match e.mode {
                    PeerMode::Inproc => Callee::Local {
                        reason: LocalReason::Inproc,
                    },
                    PeerMode::Http => {
                        let (url, url_from) = match (&e.url, &e.url_setting) {
                            (Some(url), _) => (url.clone(), PEERS.to_string()),
                            (None, Some(setting)) => (
                                get(settings, setting).unwrap_or_default().to_string(),
                                setting.clone(),
                            ),
                            (None, None) => unreachable!("an http entry has an address"),
                        };
                        Callee::Http {
                            url,
                            url_from,
                            token_from: caller_token(name, Some(e)),
                            timeout_ms,
                        }
                    }
                    PeerMode::Function => Callee::Function {
                        url: e.url.clone().unwrap_or_default(),
                        url_from: PEERS.to_string(),
                        timeout_ms,
                    },
                },
            }
        };
        callees.insert(name.to_string(), callee);
    }

    let mut clients: BTreeMap<String, Callee> = BTreeMap::new();
    for (name, args) in &explicit.clients {
        assert!(
            known.contains_key(name.as_str()),
            "explicit client for unknown wagon {name:?}"
        );
        let base = &callees[name];
        let entry = table.get(name);
        let client = if let Some(url) = &args.url {
            // An explicit address wins over every setting, self-dispatch included.
            Callee::Http {
                url: url.clone(),
                url_from: "explicit".to_string(),
                token_from: if args.token.is_some() {
                    Some(TokenSource::Explicit)
                } else {
                    caller_token(name, http_entry(entry))
                },
                timeout_ms: args.timeout_ms.unwrap_or_else(|| entry_timeout(entry)),
            }
        } else {
            match base {
                Callee::Http {
                    url,
                    url_from,
                    token_from,
                    timeout_ms,
                } => Callee::Http {
                    url: url.clone(),
                    url_from: url_from.clone(),
                    token_from: if args.token.is_some() {
                        Some(TokenSource::Explicit)
                    } else {
                        token_from.clone()
                    },
                    timeout_ms: args.timeout_ms.unwrap_or(*timeout_ms),
                },
                Callee::Function {
                    url,
                    url_from,
                    timeout_ms,
                } => Callee::Function {
                    url: url.clone(),
                    url_from: url_from.clone(),
                    timeout_ms: args.timeout_ms.unwrap_or(*timeout_ms),
                },
                Callee::Local { .. } => base.clone(),
            }
        };
        clients.insert(name.clone(), client);
    }

    // 5. local-only (caller side)
    let split_local: Vec<String> = known
        .iter()
        .filter(|(name, reg)| {
            reg.local_only
                && (callees[**name].is_remote()
                    || clients.get(**name).is_some_and(Callee::is_remote))
        })
        .map(|(name, _)| name.to_string())
        .collect();
    if !split_local.is_empty() {
        return Err(Refusal::new(RefusalCode::LocalOnly, split_local));
    }

    if !serve_phase || served.is_empty() {
        // 15. token-invalid (the clients being built)
        check_credentials(settings, explicit, &clients, None)?;
        return Ok(Snapshot {
            role,
            served: Vec::new(),
            bind: None,
            auth: None,
            max_body_bytes: None,
            callees,
            clients,
        });
    }

    let mounted = serve_args.is_some_and(|a| a.mounted);

    // 6. auth-invalid, 7. auth-provider-on-http
    let (auth_mode, auth_from) = match get(settings, AUTH) {
        Some(raw) => (
            AuthMode::parse(raw).ok_or_else(|| Refusal::new(RefusalCode::AuthInvalid, [AUTH]))?,
            AUTH.to_string(),
        ),
        None => (
            match runtime {
                Runtime::Function => AuthMode::Provider,
                Runtime::Process => AuthMode::Bearer,
            },
            "default".to_string(),
        ),
    };
    if auth_mode == AuthMode::Provider && runtime != Runtime::Function {
        return Err(Refusal::new(RefusalCode::AuthProviderOnHttp, [AUTH]));
    }

    // 8. bind-invalid, 9. bind-missing, 10. bind-conflict
    let mut bind: Option<Bind> = None;
    if runtime == Runtime::Process && !mounted {
        let port_raw = get(settings, PORT);
        let addr_raw = get(settings, BIND_ADDR);
        let mut bad_bind: Vec<&str> = Vec::new();
        let port = port_raw.and_then(parse_port);
        if port_raw.is_some() && port.is_none() {
            bad_bind.push(PORT);
        }
        let addr = addr_raw.and_then(parse_bind_addr);
        if addr_raw.is_some() && addr.is_none() {
            bad_bind.push(BIND_ADDR);
        }
        if !bad_bind.is_empty() {
            return Err(Refusal::new(RefusalCode::BindInvalid, bad_bind));
        }
        let explicit_port = serve_args.and_then(|a| a.port);
        let explicit_host = serve_args.and_then(|a| a.host.clone()).filter(|h| !h.is_empty());
        bind = Some(if serve_args.is_none() && role.kind == RoleKind::MainServe {
            let Some((host, addr_port)) = addr else {
                return Err(Refusal::new(RefusalCode::BindMissing, [BIND_ADDR]));
            };
            if port == Some(addr_port) {
                return Err(Refusal::new(RefusalCode::BindConflict, [BIND_ADDR, PORT]));
            }
            Bind {
                host,
                port: addr_port,
                from: BIND_ADDR.to_string(),
            }
        } else if let Some(p) = explicit_port {
            Bind {
                host: explicit_host.unwrap_or_else(|| DEFAULT_HOST.to_string()),
                port: p,
                from: "explicit".to_string(),
            }
        } else if let Some(p) = port {
            // An explicit host alone keeps the host; the port follows the order.
            Bind {
                host: explicit_host.unwrap_or_else(|| DEFAULT_HOST.to_string()),
                port: p,
                from: PORT.to_string(),
            }
        } else if let Some((host, p)) = addr {
            Bind {
                host: explicit_host.unwrap_or(host),
                port: p,
                from: BIND_ADDR.to_string(),
            }
        } else {
            Bind {
                host: explicit_host.unwrap_or_else(|| DEFAULT_HOST.to_string()),
                port: DEFAULT_PORT,
                from: "default".to_string(),
            }
        });
    }

    // 11. body-limit-invalid
    let body_raw = get(settings, MAX_BODY_BYTES);
    let body_setting = match body_raw {
        None => None,
        Some(raw) => {
            let positive = !raw.is_empty()
                && raw.as_bytes()[0] != b'0'
                && raw.bytes().all(|b| b.is_ascii_digit());
            if !positive {
                return Err(Refusal::new(RefusalCode::BodyLimitInvalid, [MAX_BODY_BYTES]));
            }
            // Larger than any body this process could hold: the limit never binds.
            Some(raw.parse::<u64>().unwrap_or(u64::MAX))
        }
    };
    let max_body_bytes = if let Some(v) = serve_args.and_then(|a| a.max_body_bytes) {
        BodyLimit {
            value: v,
            from: "explicit".to_string(),
        }
    } else if let Some(v) = body_setting {
        BodyLimit {
            value: v,
            from: MAX_BODY_BYTES.to_string(),
        }
    } else {
        BodyLimit {
            value: DEFAULT_MAX_BODY_BYTES,
            from: "default".to_string(),
        }
    };

    // 12. no-provider
    let unprovided: Vec<&String> = served
        .iter()
        .filter(|n| known.get(n.as_str()).is_none_or(|r| !r.provided))
        .collect();
    if !unprovided.is_empty() {
        return Err(Refusal::new(RefusalCode::NoProvider, unprovided.into_iter().cloned()));
    }

    // 13. local-only (serving side)
    let local_served: Vec<&String> = served
        .iter()
        .filter(|n| known[n.as_str()].local_only)
        .collect();
    if !local_served.is_empty() {
        return Err(Refusal::new(RefusalCode::LocalOnly, local_served.into_iter().cloned()));
    }

    // 14. token-missing
    let mut tokens: BTreeMap<String, String> = BTreeMap::new();
    if auth_mode == AuthMode::Bearer {
        let mut missing: Vec<&String> = Vec::new();
        for name in &served {
            let per_interface = format!("{TOKEN_PREFIX}{}", suffix(name));
            if get(settings, &per_interface).is_some() {
                tokens.insert(name.clone(), per_interface);
            } else if get(settings, SHARED_SECRET).is_some() {
                tokens.insert(name.clone(), SHARED_SECRET.to_string());
            } else {
                missing.push(name);
            }
        }
        if !missing.is_empty() {
            return Err(Refusal::new(RefusalCode::TokenMissing, missing.into_iter().cloned()));
        }
    }

    // 15. token-invalid (the clients being built, and each served token)
    check_credentials(settings, explicit, &clients, Some(&tokens))?;

    let mut served_sorted = served;
    served_sorted.sort();
    served_sorted.dedup();
    Ok(Snapshot {
        role,
        served: served_sorted,
        bind,
        auth: Some(Auth {
            mode: auth_mode,
            from: auth_from,
            served: tokens,
        }),
        max_body_bytes: Some(max_body_bytes),
        callees,
        clients,
    })
}

/// Check 15, `token-invalid`: every selected, non-empty bearer credential
/// must follow [`valid_credential`]. Selected means what the caller's order
/// picks for each client being built (an explicit argument included) and what
/// the server's order picks for each served interface; a credential an earlier
/// source shadows, a local callee and a function callee are not looked at. An
/// explicit empty token is selected but sends no header, so it is not checked.
/// The refusal names the setting, or [`TOKEN_ARGUMENT`] for the argument, never
/// the value.
fn check_credentials(
    settings: &Settings,
    explicit: &Explicit,
    clients: &BTreeMap<String, Callee>,
    served: Option<&BTreeMap<String, String>>,
) -> Result<(), Refusal> {
    let mut bad: Vec<String> = Vec::new();
    let check_setting = |name: &str, bad: &mut Vec<String>| {
        if let Some(value) = get(settings, name)
            && !valid_credential(value)
        {
            bad.push(name.to_string());
        }
    };
    for (name, callee) in clients {
        let Callee::Http {
            token_from: Some(from),
            ..
        } = callee
        else {
            continue;
        };
        match from {
            TokenSource::Explicit => {
                let value = explicit
                    .clients
                    .get(name)
                    .and_then(|args| args.token.as_deref())
                    .unwrap_or_default();
                if !value.is_empty() && !valid_credential(value) {
                    bad.push(TOKEN_ARGUMENT.to_string());
                }
            }
            TokenSource::Setting(setting) => check_setting(setting, &mut bad),
        }
    }
    for setting in served.into_iter().flat_map(BTreeMap::values) {
        check_setting(setting, &mut bad);
    }
    if bad.is_empty() {
        Ok(())
    } else {
        Err(Refusal::new(RefusalCode::TokenInvalid, bad))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn urls_and_binds() {
        assert!(valid_url("http://a:8080"));
        assert!(valid_url("https://a.b-c/"));
        assert!(valid_url("http://[::1]:9/"));
        assert!(!valid_url("http://a/x"));
        assert!(!valid_url("http://[:::]:9"));
        assert!(!valid_url("ftp://a"));
        assert!(!valid_url("http://a:0"));
        assert_eq!(parse_bind_addr("[::]:9000"), Some(("[::]".into(), 9000)));
        assert_eq!(parse_bind_addr("127.0.0.1:80"), Some(("127.0.0.1".into(), 80)));
        assert_eq!(parse_bind_addr("::1:9000"), None);
        assert_eq!(parse_bind_addr("[:::]:9000"), None);
        assert_eq!(parse_port("0"), None);
        assert_eq!(parse_port("080"), None);
        assert_eq!(parse_port("65536"), None);
    }

    /// No two token sources share a JSON form (`wire/startup-v2.md` §4.4).
    #[test]
    fn token_sources_have_distinct_json_forms() {
        let form = |name: &str| TokenSource::Setting(name.to_string()).to_json_form();
        assert_eq!(TokenSource::Explicit.to_json_form(), "explicit");
        assert_eq!(form("explicit"), "setting:explicit");
        assert_eq!(form("CARAVAN_RPC_TOKEN_BILLING"), "CARAVAN_RPC_TOKEN_BILLING");
        assert_eq!(form("explicit_key"), "explicit_key");
    }
}
