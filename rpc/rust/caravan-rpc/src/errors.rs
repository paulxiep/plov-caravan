//! Caravan RPC Wire 2 error types and autoref logical-error encoding.
//!
//! Wire 2 splits RPC failures into four categories:
//! - [`RpcRemoteError`] (`Remote`): logical error returned over HTTP `200`
//!   with `{"ok": false, "error": {"code", "message", "details"?}}`.
//! - [`RpcAuthError`] (`Auth`): authentication rejection (HTTP `401`).
//! - [`RpcContractError`] (`Contract`): protocol or contract violation
//!   (HTTP `400`, `404`, `413`, or client-side outbound argument validation).
//! - [`RpcTransportError`] (`Transport`): infrastructure, timeout, redirect,
//!   `5xx`, or malformed HTTP `200` header/envelope/result failure.

use serde::{Deserialize, Serialize};
use serde_json::Value;
use thiserror::Error;

/// Logical failure returned by a peer over HTTP `200` in the
/// `{"ok": false, "error": {"code", "message", "details"?}}` envelope.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, Error)]
#[error("remote error [{code}]: {message}")]
pub struct RpcRemoteError {
    pub code: String,
    pub message: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub details: Option<Value>,
}

impl RpcRemoteError {
    /// Construct a logical error without structured details.
    pub fn new(code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            code: code.into(),
            message: message.into(),
            details: None,
        }
    }

    /// Construct a logical error with structured JSON details.
    pub fn with_details(
        code: impl Into<String>,
        message: impl Into<String>,
        details: Value,
    ) -> Self {
        Self {
            code: code.into(),
            message: message.into(),
            details: Some(details),
        }
    }
}

/// Contract or protocol failure (HTTP `400`, `404`, `413`, or client-side
/// outbound argument encoding rejection with `status == 0`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, Error)]
#[error("contract error (HTTP {status} [{code}]): {message}")]
pub struct RpcContractError {
    pub status: u16,
    pub code: String,
    pub message: String,
}

impl RpcContractError {
    pub fn new(status: u16, code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            status,
            code: code.into(),
            message: message.into(),
        }
    }
}

/// Authentication failure (HTTP `401`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, Error)]
#[error("authentication error (HTTP {status} [{code}]): {message}")]
pub struct RpcAuthError {
    pub status: u16,
    pub code: String,
    pub message: String,
}

impl RpcAuthError {
    pub fn new(status: u16, code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            status,
            code: code.into(),
            message: message.into(),
        }
    }
}

/// Transport-level failure: connection failure, deadline expiry, HTTP `3xx`
/// redirect, `5xx`, or malformed HTTP `200` headers, envelope, or result.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, Error)]
#[error("transport error (HTTP {status}): {message}")]
pub struct RpcTransportError {
    pub status: u16,
    pub code: String,
    pub message: String,
    #[serde(default)]
    pub is_timeout: bool,
}

impl RpcTransportError {
    pub fn new(status: u16, code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            status,
            code: code.into(),
            message: message.into(),
            is_timeout: false,
        }
    }

    pub fn timeout(message: impl Into<String>) -> Self {
        Self {
            status: 0,
            code: String::new(),
            message: message.into(),
            is_timeout: true,
        }
    }
}

/// Unified 4-category Wire 2 error returned by Caravan RPC clients.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, Error)]
pub enum RpcError {
    #[error(transparent)]
    Remote(#[from] RpcRemoteError),
    #[error(transparent)]
    Contract(#[from] RpcContractError),
    #[error(transparent)]
    Auth(#[from] RpcAuthError),
    #[error(transparent)]
    Transport(#[from] RpcTransportError),
}

/// Optional trait for domain errors that supply an explicit Wire 2 error code
/// and optional structured `details` payload on logical failure (`200 ok: false`).
///
/// Error types that only implement [`std::fmt::Display`] do not need to
/// implement this trait; the server automatically encodes them using their
/// short Rust type name as `code` and `Display` output as `message`.
pub trait WireError {
    fn wire_code(&self) -> String;
    fn wire_message(&self) -> String;
    fn wire_details(&self) -> Option<Value> {
        None
    }
}

impl WireError for RpcRemoteError {
    fn wire_code(&self) -> String {
        self.code.clone()
    }

    fn wire_message(&self) -> String {
        self.message.clone()
    }

    fn wire_details(&self) -> Option<Value> {
        self.details.clone()
    }
}

impl WireError for RpcError {
    fn wire_code(&self) -> String {
        match self {
            RpcError::Remote(r) => r.code.clone(),
            RpcError::Contract(c) => {
                if c.code.is_empty() {
                    "RpcContractError".to_string()
                } else {
                    c.code.clone()
                }
            }
            RpcError::Auth(a) => {
                if a.code.is_empty() {
                    "RpcAuthError".to_string()
                } else {
                    a.code.clone()
                }
            }
            RpcError::Transport(t) => {
                if t.code.is_empty() {
                    "RpcTransportError".to_string()
                } else {
                    t.code.clone()
                }
            }
        }
    }

    fn wire_message(&self) -> String {
        match self {
            RpcError::Remote(r) => r.message.clone(),
            RpcError::Contract(c) => c.message.clone(),
            RpcError::Auth(a) => a.message.clone(),
            RpcError::Transport(t) => t.message.clone(),
        }
    }

    fn wire_details(&self) -> Option<Value> {
        match self {
            RpcError::Remote(r) => r.details.clone(),
            _ => None,
        }
    }
}

/// Return the unqualified Rust type name of `T` (stripping module paths and
/// generic parameter lists).
pub fn short_type_name<T: ?Sized>() -> String {
    let full = std::any::type_name::<T>();
    let base = full.split('<').next().unwrap_or(full);
    let short = base.rsplit("::").next().unwrap_or(base).trim();
    if short.is_empty() {
        "Error".to_string()
    } else {
        short.to_string()
    }
}

/// Autoref helper used by `#[wagon]`-generated server handlers to prefer
/// [`WireError`] when implemented and fall back to [`std::fmt::Display`].
#[doc(hidden)]
pub struct WireErrorEncoder<'a, E>(pub &'a E);

#[doc(hidden)]
pub trait EncodeStructuredWireError {
    fn encode_wire_error(&self) -> RpcRemoteError;
}

impl<E: WireError> EncodeStructuredWireError for &WireErrorEncoder<'_, E> {
    fn encode_wire_error(&self) -> RpcRemoteError {
        RpcRemoteError {
            code: self.0.wire_code(),
            message: self.0.wire_message(),
            details: self.0.wire_details(),
        }
    }
}

#[doc(hidden)]
pub trait EncodeDisplayWireError {
    fn encode_wire_error(&self) -> RpcRemoteError;
}

impl<E: std::fmt::Display> EncodeDisplayWireError for WireErrorEncoder<'_, E> {
    fn encode_wire_error(&self) -> RpcRemoteError {
        RpcRemoteError {
            code: short_type_name::<E>(),
            message: self.0.to_string(),
            details: None,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[derive(Debug, Error)]
    #[error("plain failure: {0}")]
    struct PlainErr(String);

    #[derive(Debug, Error)]
    #[error("structured failure")]
    struct StructuredErr;

    impl WireError for StructuredErr {
        fn wire_code(&self) -> String {
            "CardDeclined".to_string()
        }

        fn wire_message(&self) -> String {
            "insufficient funds".to_string()
        }

        fn wire_details(&self) -> Option<Value> {
            Some(json!({"retryable": false}))
        }
    }

    #[test]
    fn autoref_encodes_plain_display_error() {
        let e = PlainErr("bad input".into());
        let encoded = (&&WireErrorEncoder(&e)).encode_wire_error();
        assert_eq!(encoded.code, "PlainErr");
        assert_eq!(encoded.message, "plain failure: bad input");
        assert_eq!(encoded.details, None);
    }

    #[test]
    fn autoref_encodes_structured_wire_error() {
        let e = StructuredErr;
        let encoded = (&&WireErrorEncoder(&e)).encode_wire_error();
        assert_eq!(encoded.code, "CardDeclined");
        assert_eq!(encoded.message, "insufficient funds");
        assert_eq!(encoded.details, Some(json!({"retryable": false})));
    }

    #[test]
    fn autoref_encodes_rpc_remote_error() {
        let e = RpcError::Remote(RpcRemoteError::with_details(
            "ValidationFailed",
            "invalid amount",
            json!({"field": "amount"}),
        ));
        let encoded = (&&WireErrorEncoder(&e)).encode_wire_error();
        assert_eq!(encoded.code, "ValidationFailed");
        assert_eq!(encoded.message, "invalid amount");
        assert_eq!(encoded.details, Some(json!({"field": "amount"})));
    }

    #[test]
    fn structured_empty_code_reaches_server_validation() {
        let e = RpcError::Remote(RpcRemoteError::new("", "invalid code"));
        assert!((&&WireErrorEncoder(&e)).encode_wire_error().code.is_empty());
    }
}
