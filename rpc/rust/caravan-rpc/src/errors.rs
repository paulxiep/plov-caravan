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

    /// [`wire_details`](Self::wire_details) of an error that is about to be
    /// dropped, which can give them away. Generated code calls it: details
    /// may nest deeper than a clone of them has stack for.
    #[doc(hidden)]
    fn __caravan_take_details(&mut self) -> Option<Value> {
        self.wire_details()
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

    fn __caravan_take_details(&mut self) -> Option<Value> {
        self.details.take()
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

    fn __caravan_take_details(&mut self) -> Option<Value> {
        match self {
            RpcError::Remote(r) => r.details.take(),
            _ => None,
        }
    }
}

/// A call's failure as a wire client receives it: the [`RpcError`], and for a
/// remote error that carries details, the details' JSON text as it arrived.
///
/// [`RpcRemoteError::details`] holds the details as a `serde_json::Value`,
/// which cannot keep every token: the integer token `-0` becomes the float
/// negative zero there, as `-0.0` does. A declared error's typed details are
/// decoded from the text, as a result is, so that details a conforming peer
/// sends as `-0` for an integer reach the declared error.
#[doc(hidden)]
#[derive(Debug)]
pub struct CallFailure {
    error: RpcError,
    details: Option<Box<str>>,
}

impl CallFailure {
    /// A remote error and the text of its details.
    #[cfg(feature = "client")]
    pub(crate) fn remote(
        error: RpcRemoteError,
        details: Option<Box<str>>,
    ) -> Self {
        Self {
            error: RpcError::Remote(error),
            details,
        }
    }

    /// The error, without the text of its details.
    pub fn into_error(self) -> RpcError {
        self.error
    }

    /// The error, and the text of a remote error's details when the call
    /// received some.
    pub fn into_parts(self) -> (RpcError, Option<Box<str>>) {
        (self.error, self.details)
    }
}

impl From<RpcError> for CallFailure {
    fn from(error: RpcError) -> Self {
        Self {
            error,
            details: None,
        }
    }
}

impl From<RpcTransportError> for CallFailure {
    fn from(error: RpcTransportError) -> Self {
        RpcError::from(error).into()
    }
}

impl From<RpcContractError> for CallFailure {
    fn from(error: RpcContractError) -> Self {
        RpcError::from(error).into()
    }
}

impl From<RpcAuthError> for CallFailure {
    fn from(error: RpcAuthError) -> Self {
        RpcError::from(error).into()
    }
}

/// An error type that decodes a declared error's details from their text:
/// `#[derive(WagonError)]` implements it beside `From<RpcError>`.
#[doc(hidden)]
pub trait FromCallFailure: Sized {
    fn from_call_failure(failure: CallFailure) -> Self;
}

/// How a wire client turns a [`CallFailure`] into a method's error type:
/// through [`FromCallFailure`] when the type has it, else through
/// `From<RpcError>`. Generated code calls
/// `(&&Convert::<E>::new()).__caravan_convert(failure)` with both traits in
/// scope: the choice needs method syntax, and the prefixed name keeps a trait
/// of the author's in scope from answering it.
#[doc(hidden)]
pub struct Convert<E>(std::marker::PhantomData<fn() -> E>);

impl<E> Convert<E> {
    #[allow(clippy::new_without_default)]
    pub fn new() -> Self {
        Self(std::marker::PhantomData)
    }
}

#[doc(hidden)]
pub trait ConvertTyped<E> {
    fn __caravan_convert(&self, failure: CallFailure) -> E;
}

impl<E: FromCallFailure> ConvertTyped<E> for &Convert<E> {
    fn __caravan_convert(&self, failure: CallFailure) -> E {
        E::from_call_failure(failure)
    }
}

/// The fallback, for every error type: its bound is on the method, so an
/// error type without `From<RpcError>` is refused with that bound alone, the
/// one the wagon states.
#[doc(hidden)]
pub trait ConvertPlain<E> {
    fn __caravan_convert(&self, failure: CallFailure) -> E
    where
        E: From<RpcError>;
}

impl<E> ConvertPlain<E> for Convert<E> {
    fn __caravan_convert(&self, failure: CallFailure) -> E
    where
        E: From<RpcError>,
    {
        E::from(failure.into_error())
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
/// [`WireError`] when implemented and fall back to [`std::fmt::Display`]. The
/// error is spent: its details may be taken out of it.
#[doc(hidden)]
pub struct WireErrorEncoder<'a, E>(pub &'a mut E);

#[doc(hidden)]
pub trait EncodeStructuredWireError {
    fn __caravan_encode_wire_error(&mut self) -> RpcRemoteError;
}

impl<E: WireError> EncodeStructuredWireError for &mut WireErrorEncoder<'_, E> {
    fn __caravan_encode_wire_error(&mut self) -> RpcRemoteError {
        RpcRemoteError {
            code: self.0.wire_code(),
            message: self.0.wire_message(),
            details: self.0.__caravan_take_details(),
        }
    }
}

#[doc(hidden)]
pub trait EncodeDisplayWireError {
    fn __caravan_encode_wire_error(&mut self) -> RpcRemoteError;
}

impl<E: std::fmt::Display> EncodeDisplayWireError for WireErrorEncoder<'_, E> {
    fn __caravan_encode_wire_error(&mut self) -> RpcRemoteError {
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
        let mut e = PlainErr("bad input".into());
        let encoded = (&mut &mut WireErrorEncoder(&mut e)).__caravan_encode_wire_error();
        assert_eq!(encoded.code, "PlainErr");
        assert_eq!(encoded.message, "plain failure: bad input");
        assert_eq!(encoded.details, None);
    }

    #[test]
    fn autoref_encodes_structured_wire_error() {
        let mut e = StructuredErr;
        let encoded = (&mut &mut WireErrorEncoder(&mut e)).__caravan_encode_wire_error();
        assert_eq!(encoded.code, "CardDeclined");
        assert_eq!(encoded.message, "insufficient funds");
        assert_eq!(encoded.details, Some(json!({"retryable": false})));
    }

    #[test]
    fn autoref_encodes_rpc_remote_error() {
        let mut e = RpcError::Remote(RpcRemoteError::with_details(
            "ValidationFailed",
            "invalid amount",
            json!({"field": "amount"}),
        ));
        let encoded = (&mut &mut WireErrorEncoder(&mut e)).__caravan_encode_wire_error();
        assert_eq!(encoded.code, "ValidationFailed");
        assert_eq!(encoded.message, "invalid amount");
        assert_eq!(encoded.details, Some(json!({"field": "amount"})));
    }

    #[test]
    fn structured_empty_code_reaches_server_validation() {
        let mut e = RpcError::Remote(RpcRemoteError::new("", "invalid code"));
        assert!((&mut &mut WireErrorEncoder(&mut e)).__caravan_encode_wire_error().code.is_empty());
    }
}
