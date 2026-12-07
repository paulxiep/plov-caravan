//! Parse and look up the `CARAVAN_RPC_PEERS` env var.
//!
//! Shape:
//! ```json
//! {
//!   "Embedder":   { "mode": "inproc" },
//!   "Billing":    { "mode": "http",   "url": "http://billing:8080" },
//!   "FraudCheck": { "mode": "lambda", "function_url": "https://.../" }
//! }
//! ```
//!
//! Also accepts `"mode": "function"` and `"url"` as aliases for `"lambda"` and
//! `"function_url"`.

use std::cell::RefCell;
use std::collections::HashMap;
use std::sync::OnceLock;

use serde::Deserialize;

/// Per-interface dispatch mode and endpoint.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum PeerEntry {
    /// Dispatch directly into the local inproc registry.
    Inproc,
    /// Dispatch over HTTP to a peer at `url`.
    Http { url: String },
    /// Dispatch over HTTPS to a Lambda Function URL with SigV4 auth.
    Lambda { function_url: String },
}

#[derive(Debug, Deserialize)]
#[serde(tag = "mode", rename_all = "lowercase")]
enum RawEntry {
    Inproc,
    Http {
        url: String,
    },
    #[serde(alias = "function")]
    Lambda {
        #[serde(alias = "url")]
        function_url: String,
    },
}

impl From<RawEntry> for PeerEntry {
    fn from(raw: RawEntry) -> Self {
        match raw {
            RawEntry::Inproc => PeerEntry::Inproc,
            RawEntry::Http { url } => PeerEntry::Http { url },
            RawEntry::Lambda { function_url } => PeerEntry::Lambda { function_url },
        }
    }
}

/// Convert a PascalCase / CamelCase interface name into acronym-aware
/// `UPPER_SNAKE_CASE` for environment-variable suffixes.
///
/// Examples:
/// - `Embedder` -> `EMBEDDER`
/// - `VectorReader` -> `VECTOR_READER`
/// - `LLMExtraction` -> `LLM_EXTRACTION`
/// - `HTTPClient` -> `HTTP_CLIENT`
pub fn to_upper_snake_case(s: &str) -> String {
    let chars: Vec<char> = s.chars().collect();
    let mut out = String::with_capacity(s.len() + 4);
    for (i, &ch) in chars.iter().enumerate() {
        if ch.is_uppercase() {
            if i > 0 && chars[i - 1] != '_' {
                let prev_is_lower_or_digit =
                    chars[i - 1].is_lowercase() || chars[i - 1].is_ascii_digit();
                let next_is_lower = chars.get(i + 1).is_some_and(|c| c.is_lowercase());
                if prev_is_lower_or_digit || (chars[i - 1].is_uppercase() && next_is_lower) {
                    out.push('_');
                }
            }
            for up in ch.to_uppercase() {
                out.push(up);
            }
        } else {
            for up in ch.to_uppercase() {
                out.push(up);
            }
        }
    }
    out
}

/// Parse a JSON string into the peer table. Returns an empty map when input
/// is empty or `null`.
pub fn parse(raw: &str) -> Result<HashMap<String, PeerEntry>, serde_json::Error> {
    let trimmed = raw.trim();
    if trimmed.is_empty() || trimmed == "null" {
        return Ok(HashMap::new());
    }
    let parsed: HashMap<String, RawEntry> = serde_json::from_str(trimmed)?;
    Ok(parsed.into_iter().map(|(k, v)| (k, v.into())).collect())
}

fn cached_table() -> &'static HashMap<String, PeerEntry> {
    static TABLE: OnceLock<HashMap<String, PeerEntry>> = OnceLock::new();
    TABLE.get_or_init(|| match std::env::var("CARAVAN_RPC_PEERS") {
        Ok(raw) => parse(&raw).unwrap_or_else(|e| {
            panic!(
                "CARAVAN_RPC_PEERS is not valid JSON ({e}). \
                 Expected shape: {{\"InterfaceName\":{{\"mode\":\"inproc|http|lambda|function\",...}}}}"
            )
        }),
        Err(_) => HashMap::new(),
    })
}

thread_local! {
    static PEER_TABLE_OVERRIDE: RefCell<Option<HashMap<String, PeerEntry>>> = const { RefCell::new(None) };
}

/// Look up the dispatch mode for an interface name. Returns `None` when
/// the (override or env-derived) table is empty OR when the interface is
/// absent from it.
pub fn peer_for(interface: &str) -> Option<PeerEntry> {
    let from_override =
        PEER_TABLE_OVERRIDE.with(|cell| cell.borrow().as_ref().map(|t| t.get(interface).cloned()));
    match from_override {
        Some(maybe_entry) => maybe_entry,
        None => cached_table().get(interface).cloned(),
    }
}

#[cfg(feature = "client")]
pub(crate) fn snapshot_thread_override() -> Option<HashMap<String, PeerEntry>> {
    PEER_TABLE_OVERRIDE.with(|cell| cell.borrow().clone())
}

#[cfg(feature = "client")]
pub(crate) fn with_thread_override<F, R>(
    override_table: Option<HashMap<String, PeerEntry>>,
    f: F,
) -> R
where
    F: FnOnce() -> R,
{
    let prev = PEER_TABLE_OVERRIDE.with(|cell| std::mem::replace(&mut *cell.borrow_mut(), override_table));
    struct Guard(Option<HashMap<String, PeerEntry>>);
    impl Drop for Guard {
        fn drop(&mut self) {
            PEER_TABLE_OVERRIDE.with(|cell| {
                *cell.borrow_mut() = self.0.take();
            });
        }
    }
    let _g = Guard(prev);
    f()
}

/// Test-only seam: replace the per-thread peer-table override with `table`.
#[doc(hidden)]
pub fn __set_table_override_for_tests(table: HashMap<String, PeerEntry>) {
    PEER_TABLE_OVERRIDE.with(|cell| {
        *cell.borrow_mut() = Some(table);
    });
}

/// Test-only seam: clear the per-thread override so [`peer_for`] falls
/// back to the env-derived table again.
#[doc(hidden)]
pub fn __clear_table_override_for_tests() {
    PEER_TABLE_OVERRIDE.with(|cell| {
        *cell.borrow_mut() = None;
    });
}

/// Read `CARAVAN_RPC_SHARED_SECRET` lazily at call time.
pub fn shared_secret() -> Option<String> {
    std::env::var("CARAVAN_RPC_SHARED_SECRET").ok()
}

/// Test-only helper: re-read `CARAVAN_RPC_PEERS` from env without touching the
/// process-global cache.
#[doc(hidden)]
pub fn parse_from_env() -> HashMap<String, PeerEntry> {
    match std::env::var("CARAVAN_RPC_PEERS") {
        Ok(raw) => parse(&raw).unwrap_or_default(),
        Err(_) => HashMap::new(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn upper_snake_case_handles_acronyms() {
        assert_eq!(to_upper_snake_case("Embedder"), "EMBEDDER");
        assert_eq!(to_upper_snake_case("VectorReader"), "VECTOR_READER");
        assert_eq!(to_upper_snake_case("LLMExtraction"), "LLM_EXTRACTION");
        assert_eq!(to_upper_snake_case("HTTPClient"), "HTTP_CLIENT");
        assert_eq!(to_upper_snake_case("S3BlobStore"), "S3_BLOB_STORE");
    }

    #[test]
    fn parse_empty_and_null() {
        assert!(parse("").unwrap().is_empty());
        assert!(parse("null").unwrap().is_empty());
    }

    #[test]
    fn parse_all_modes_and_aliases() {
        let raw = r#"{
            "Embedder": {"mode": "inproc"},
            "Billing": {"mode": "http", "url": "http://billing:8080"},
            "FraudCheck": {"mode": "lambda", "function_url": "https://abc.lambda-url.us-east-1.on.aws/"},
            "FnAlias": {"mode": "function", "url": "https://def.lambda-url.us-west-2.on.aws/"}
        }"#;
        let t = parse(raw).unwrap();
        assert_eq!(t.get("Embedder"), Some(&PeerEntry::Inproc));
        assert_eq!(
            t.get("Billing"),
            Some(&PeerEntry::Http {
                url: "http://billing:8080".into()
            })
        );
        assert_eq!(
            t.get("FraudCheck"),
            Some(&PeerEntry::Lambda {
                function_url: "https://abc.lambda-url.us-east-1.on.aws/".into()
            })
        );
        assert_eq!(
            t.get("FnAlias"),
            Some(&PeerEntry::Lambda {
                function_url: "https://def.lambda-url.us-west-2.on.aws/".into()
            })
        );
    }

    #[test]
    fn parse_rejects_unknown_mode_or_missing_url() {
        assert!(parse(r#"{"X":{"mode":"telepathy"}}"#).is_err());
        assert!(parse(r#"{"X":{"mode":"http"}}"#).is_err());
    }
}
