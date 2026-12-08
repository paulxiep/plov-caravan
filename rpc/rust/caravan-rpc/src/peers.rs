//! The `CARAVAN_RPC_PEERS` entry shapes, and a parser for a table's text.
//!
//! Nothing here reads the settings. A client resolves its callee with the
//! start-up contract's resolver ([`crate::resolve`]), which reads the table,
//! `CARAVAN_RPC_PEER_<S>`, `urlSetting` and `tokenSetting` from the settings
//! snapshot once and refuses an invalid table; there is no second reader.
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

use std::collections::HashMap;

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
/// `UPPER_SNAKE_CASE` for setting suffixes: the start-up contract's one
/// algorithm, [`crate::resolve::setting_suffix`].
///
/// Examples:
/// - `Embedder` -> `EMBEDDER`
/// - `VectorReader` -> `VECTOR_READER`
/// - `LLMExtraction` -> `LLM_EXTRACTION`
/// - `HTTPClient` -> `HTTP_CLIENT`
pub fn to_upper_snake_case(s: &str) -> String {
    crate::resolve::setting_suffix(s)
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
