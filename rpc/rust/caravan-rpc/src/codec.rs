//! Strict Wire 2 value codec and envelope validation for Caravan RPC.
//!
//! Wire 2 envelopes:
//! - Request:  `{"args": {<param_name>: <value>}}`
//! - Success:  `{"ok": true, "result": <value>}`
//! - Failure:  `{"ok": false, "error": {"code": "<str>", "message": "<str>", "details"?: <val>}}`
//!
//! Value rules enforced in both directions:
//! - Integers (`i64`, `u64`, `isize`, `usize`, `i128`, `u128`) must lie within
//!   `[-9007199254740991, 9007199254740991]` (`±(2^53 - 1)`).
//! - Floats (`f32`, `f64`) must be finite IEEE-754 numbers.
//! - Byte values encode and decode as strict RFC 4648 §4 standard padded
//!   base64 strings (no whitespace, no URL-safe alphabet, zeroed pad bits).
//! - Structs are closed JSON objects whose wire field names match
//!   `^[a-z][a-z0-9_]*$`; undeclared fields and positional arrays are rejected.
//! - Enums are JSON strings matching a declared unit variant.
//! - Maps require string keys (`map<string, T>`).
//!
//! Every message also follows the rules of a JSON text (`json_text`): unique
//! names, no unpaired surrogate, at most 256 levels.
//!
//! A described wagon's arguments and results are also decoded against their
//! description, in the same pass: a struct must carry every field the
//! description lists as required (see `interface::presence`).

use std::cell::RefCell;
use std::collections::{BTreeMap, HashSet};
use std::fmt;
use std::ops::Deref;

use serde::Deserialize;

use serde::de::{
    self, DeserializeOwned, DeserializeSeed, Deserializer, EnumAccess, IntoDeserializer, MapAccess,
    SeqAccess, Visitor,
};
use serde::ser::{self, Serialize, Serializer};
use serde_json::map::Entry;
use serde_json::{Map, Number, Value};
use thiserror::Error;

use crate::errors::RpcRemoteError;
use crate::interface::presence::{self, Node};
use crate::json_text;

/// Wire 2 protocol version header value.
pub const WIRE_VERSION: &str = "2";

/// HTTP path prefix for Caravan RPC calls (`/_caravan/rpc/{Interface}/{method}`).
pub const PATH_PREFIX: &str = "/_caravan/rpc/";

/// HTTP path for the unauthenticated readiness probe.
pub const HEALTH_PATH: &str = "/_caravan/health";

/// Wire 2 header names.
pub const HEADER_WIRE_VERSION: &str = "X-Caravan-Rpc-Version";
pub const HEADER_INTERFACE: &str = "X-Caravan-Rpc-Interface";
pub const HEADER_AUTHORIZATION: &str = "Authorization";
pub const HEADER_TRACEPARENT: &str = "traceparent";
pub const HEADER_TRACESTATE: &str = "tracestate";

/// Standard Wire 2 infrastructure error codes.
pub const CODE_UNSUPPORTED_VERSION: &str = "unsupported-version";
pub const CODE_INTERFACE_MISMATCH: &str = "interface-mismatch";
pub const CODE_BAD_REQUEST: &str = "bad-request";
pub const CODE_BAD_ARGUMENT: &str = "bad-argument";
pub const CODE_UNAUTHENTICATED: &str = "unauthenticated";
pub const CODE_UNKNOWN_INTERFACE: &str = "unknown-interface";
pub const CODE_UNKNOWN_METHOD: &str = "unknown-method";
pub const CODE_PAYLOAD_TOO_LARGE: &str = "payload-too-large";
pub const CODE_INTERNAL: &str = "internal";
pub const CODE_UNAVAILABLE: &str = "unavailable";

/// Minimum safe Wire 2 integer (`-(2^53 - 1)`).
pub const MIN_SAFE_INT: i64 = -9_007_199_254_740_991;

/// Maximum safe Wire 2 integer (`2^53 - 1`).
pub const MAX_SAFE_INT: i64 = 9_007_199_254_740_991;

/// Construct the wire path for a method call.
pub fn path_for(interface: &str, method: &str) -> String {
    format!("{PATH_PREFIX}{interface}/{method}")
}

/// Return `true` iff `s` matches `^[a-z][a-z0-9_]*$`.
pub fn is_wire_identifier(s: &str) -> bool {
    let mut bytes = s.bytes();
    let Some(first) = bytes.next() else {
        return false;
    };
    if !first.is_ascii_lowercase() {
        return false;
    }
    bytes.all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_')
}

/// Return `true` iff `s` matches `^[A-Z][A-Za-z0-9]*$`.
pub fn is_interface_identifier(s: &str) -> bool {
    let mut bytes = s.bytes();
    let Some(first) = bytes.next() else {
        return false;
    };
    if !first.is_ascii_uppercase() {
        return false;
    }
    bytes.all(|b| b.is_ascii_alphanumeric())
}

/// Return `true` iff `ct` has media type `application/json` (ASCII
/// case-insensitive, optional non-repeating RFC 9110 `; name=value` parameters
/// allowed, including `obs-text` bytes `0x80..=0xFF` in quoted strings).
pub fn is_json_content_type(ct: Option<&str>) -> bool {
    ct.is_some_and(|raw| is_json_content_type_bytes(raw.as_bytes()))
}

/// Byte-level version of [`is_json_content_type`] for raw HTTP header values
/// that may contain RFC 9110 `obs-text` bytes (`0x80..=0xFF`) in quoted
/// parameter values.
pub fn is_json_content_type_bytes(raw: &[u8]) -> bool {
    let raw = trim_ows_bytes(raw);
    let split = raw.iter().position(|&b| b == b';').unwrap_or(raw.len());
    let (media_type, mut rest) = raw.split_at(split);
    if !trim_ows_bytes(media_type).eq_ignore_ascii_case(b"application/json") {
        return false;
    }
    let mut seen: Vec<&[u8]> = Vec::new();
    while !rest.is_empty() {
        let Some(param) = rest.strip_prefix(b";") else {
            return false;
        };
        let param = trim_start_ows_bytes(param);
        let Some(eq) = param.iter().position(|&b| b == b'=') else {
            return false;
        };
        let name = &param[..eq];
        let value = &param[eq + 1..];
        if name.is_empty() || !name.iter().copied().all(is_http_token_byte) {
            return false;
        }
        if seen.iter().any(|prev| prev.eq_ignore_ascii_case(name)) {
            return false;
        }
        seen.push(name);
        let Some(tail) = after_parameter_value_bytes(value) else {
            return false;
        };
        rest = trim_start_ows_bytes(tail);
    }
    true
}

fn trim_start_ows_bytes(mut bytes: &[u8]) -> &[u8] {
    while let Some((&first, rest)) = bytes.split_first() {
        if first == b' ' || first == b'\t' {
            bytes = rest;
        } else {
            break;
        }
    }
    bytes
}

fn trim_ows_bytes(mut bytes: &[u8]) -> &[u8] {
    bytes = trim_start_ows_bytes(bytes);
    while let Some((&last, rest)) = bytes.split_last() {
        if last == b' ' || last == b'\t' {
            bytes = rest;
        } else {
            break;
        }
    }
    bytes
}

// HTTP parameter-value = token / quoted-string (RFC 9110 section 5.6.6).
fn after_parameter_value_bytes(value: &[u8]) -> Option<&[u8]> {
    if let Some(quoted) = value.strip_prefix(b"\"") {
        let mut iter = quoted.iter().copied().enumerate();
        while let Some((index, byte)) = iter.next() {
            let ch = match byte {
                b'"' => return Some(&quoted[index + 1..]),
                b'\\' => iter.next()?.1,
                other => other,
            };
            if (ch < b' ' && ch != b'\t') || ch == 0x7f {
                return None;
            }
        }
        return None;
    }
    let len = value.iter().copied().take_while(|&b| is_http_token_byte(b)).count();
    (len > 0).then(|| &value[len..])
}

fn is_http_token_byte(b: u8) -> bool {
    b.is_ascii_alphanumeric()
        || matches!(
            b,
            b'!' | b'#'
                | b'$'
                | b'%'
                | b'&'
                | b'\''
                | b'*'
                | b'+'
                | b'-'
                | b'.'
                | b'^'
                | b'_'
                | b'`'
                | b'|'
                | b'~'
        )
}

// ---------------------------------------------------------------------------
// Strict RFC 4648 §4 standard padded base64
// ---------------------------------------------------------------------------

const B64_ALPHABET: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

/// Encode raw bytes as RFC 4648 §4 standard base64 with `=` padding.
pub fn encode_base64(input: &[u8]) -> String {
    if input.is_empty() {
        return String::new();
    }
    let mut out = String::with_capacity(input.len().div_ceil(3) * 4);
    let mut chunks = input.chunks_exact(3);
    for chunk in &mut chunks {
        let n = ((chunk[0] as u32) << 16) | ((chunk[1] as u32) << 8) | (chunk[2] as u32);
        out.push(B64_ALPHABET[((n >> 18) & 0x3f) as usize] as char);
        out.push(B64_ALPHABET[((n >> 12) & 0x3f) as usize] as char);
        out.push(B64_ALPHABET[((n >> 6) & 0x3f) as usize] as char);
        out.push(B64_ALPHABET[(n & 0x3f) as usize] as char);
    }
    let rem = chunks.remainder();
    match rem.len() {
        1 => {
            let n = (rem[0] as u32) << 16;
            out.push(B64_ALPHABET[((n >> 18) & 0x3f) as usize] as char);
            out.push(B64_ALPHABET[((n >> 12) & 0x3f) as usize] as char);
            out.push('=');
            out.push('=');
        }
        2 => {
            let n = ((rem[0] as u32) << 16) | ((rem[1] as u32) << 8);
            out.push(B64_ALPHABET[((n >> 18) & 0x3f) as usize] as char);
            out.push(B64_ALPHABET[((n >> 12) & 0x3f) as usize] as char);
            out.push(B64_ALPHABET[((n >> 6) & 0x3f) as usize] as char);
            out.push('=');
        }
        _ => {}
    }
    out
}

fn b64_val(b: u8) -> Option<u8> {
    match b {
        b'A'..=b'Z' => Some(b - b'A'),
        b'a'..=b'z' => Some(b - b'a' + 26),
        b'0'..=b'9' => Some(b - b'0' + 52),
        b'+' => Some(62),
        b'/' => Some(63),
        _ => None,
    }
}

/// Decode a strict RFC 4648 §4 standard padded base64 string (no whitespace,
/// no URL-safe `-_`, required `=` padding, canonical zeroed trailing pad bits).
pub fn decode_base64_strict(input: &str) -> Result<Vec<u8>, String> {
    if input.is_empty() {
        return Ok(Vec::new());
    }
    let bytes = input.as_bytes();
    if bytes.len() % 4 != 0 {
        return Err("base64 value must be padded to a multiple of 4 characters".to_string());
    }
    let mut out = Vec::with_capacity((bytes.len() / 4) * 3);
    let num_chunks = bytes.len() / 4;
    for (idx, chunk) in bytes.chunks_exact(4).enumerate() {
        let is_last = idx + 1 == num_chunks;
        let c0 = chunk[0];
        let c1 = chunk[1];
        let c2 = chunk[2];
        let c3 = chunk[3];

        let Some(v0) = b64_val(c0) else {
            return Err("invalid standard padded base64 character".to_string());
        };
        let Some(v1) = b64_val(c1) else {
            return Err("invalid standard padded base64 character".to_string());
        };

        if c2 == b'=' {
            if !is_last || c3 != b'=' {
                return Err("misplaced base64 padding".to_string());
            }
            if (v1 & 0x0f) != 0 {
                return Err("non-canonical base64 padding bits".to_string());
            }
            out.push((v0 << 2) | (v1 >> 4));
        } else if c3 == b'=' {
            if !is_last {
                return Err("misplaced base64 padding".to_string());
            }
            let Some(v2) = b64_val(c2) else {
                return Err("invalid standard padded base64 character".to_string());
            };
            if (v2 & 0x03) != 0 {
                return Err("non-canonical base64 padding bits".to_string());
            }
            out.push((v0 << 2) | (v1 >> 4));
            out.push(((v1 & 0x0f) << 4) | (v2 >> 2));
        } else {
            let Some(v2) = b64_val(c2) else {
                return Err("invalid standard padded base64 character".to_string());
            };
            let Some(v3) = b64_val(c3) else {
                return Err("invalid standard padded base64 character".to_string());
            };
            out.push((v0 << 2) | (v1 >> 4));
            out.push(((v1 & 0x0f) << 4) | (v2 >> 2));
            out.push(((v2 & 0x03) << 6) | v3);
        }
    }
    Ok(out)
}

// ---------------------------------------------------------------------------
// Wire 2 Bytes wrapper and serde helpers
// ---------------------------------------------------------------------------

/// Owned byte buffer that serializes and deserializes strictly as RFC 4648 §4
/// standard padded base64 strings.
#[derive(Clone, Debug, Default, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub struct Bytes(pub Vec<u8>);

impl Bytes {
    pub fn into_vec(self) -> Vec<u8> {
        self.0
    }
}

impl From<Vec<u8>> for Bytes {
    fn from(v: Vec<u8>) -> Self {
        Self(v)
    }
}

impl From<&[u8]> for Bytes {
    fn from(s: &[u8]) -> Self {
        Self(s.to_vec())
    }
}

impl From<Bytes> for Vec<u8> {
    fn from(b: Bytes) -> Self {
        b.0
    }
}

impl Deref for Bytes {
    type Target = [u8];

    fn deref(&self) -> &Self::Target {
        &self.0
    }
}

impl AsRef<[u8]> for Bytes {
    fn as_ref(&self) -> &[u8] {
        &self.0
    }
}

impl Serialize for Bytes {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_bytes(&self.0)
    }
}

impl<'de> serde::Deserialize<'de> for Bytes {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        struct BytesVisitor;
        impl<'de> Visitor<'de> for BytesVisitor {
            type Value = Bytes;

            fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
                f.write_str("a standard padded base64 string")
            }

            fn visit_bytes<E: de::Error>(self, v: &[u8]) -> Result<Self::Value, E> {
                Ok(Bytes(v.to_vec()))
            }

            fn visit_byte_buf<E: de::Error>(self, v: Vec<u8>) -> Result<Self::Value, E> {
                Ok(Bytes(v))
            }

            fn visit_str<E: de::Error>(self, v: &str) -> Result<Self::Value, E> {
                decode_base64_strict(v).map(Bytes).map_err(E::custom)
            }
        }
        deserializer.deserialize_byte_buf(BytesVisitor)
    }
}

/// Serde adapter for `Vec<u8>` struct fields using strict padded base64:
/// `#[serde(with = "caravan_rpc::codec::base64_bytes")]`.
pub mod base64_bytes {
    use super::*;

    pub fn serialize<S: Serializer>(bytes: &[u8], serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_bytes(bytes)
    }

    pub fn deserialize<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Vec<u8>, D::Error> {
        Bytes::deserialize(deserializer).map(|b| b.0)
    }
}

/// Serde adapter for `Option<Vec<u8>>` struct fields using strict padded base64:
/// `#[serde(with = "caravan_rpc::codec::option_base64_bytes")]`.
pub mod option_base64_bytes {
    use super::*;

    pub fn serialize<S: Serializer>(
        bytes: &Option<Vec<u8>>,
        serializer: S,
    ) -> Result<S::Ok, S::Error> {
        match bytes {
            Some(b) => serializer.serialize_some(&ByteSliceRef(b)),
            None => serializer.serialize_none(),
        }
    }

    pub fn deserialize<'de, D: Deserializer<'de>>(
        deserializer: D,
    ) -> Result<Option<Vec<u8>>, D::Error> {
        Option::<Bytes>::deserialize(deserializer).map(|opt| opt.map(|b| b.0))
    }
}

/// Borrowed byte-slice wrapper used by macro-generated client serialization
/// for `&[u8]` and `Vec<u8>` parameters.
#[doc(hidden)]
pub struct ByteSliceRef<'a>(pub &'a [u8]);

impl Serialize for ByteSliceRef<'_> {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_bytes(self.0)
    }
}

// ---------------------------------------------------------------------------
// Codec errors
// ---------------------------------------------------------------------------

/// Failure encoding or decoding a Wire 2 value.
#[derive(Debug, Clone, PartialEq, Eq, Error)]
pub enum CodecError {
    #[error("{0}")]
    InvalidValue(String),
    #[error("invalid Wire 2 contract: {0}")]
    InvalidContract(String),
    /// The value needs more stack than the caller has, and the system refused
    /// the memory for it.
    #[error("{0}")]
    NoMemory(String),
}

impl ser::Error for CodecError {
    fn custom<T: fmt::Display>(msg: T) -> Self {
        CodecError::InvalidValue(msg.to_string())
    }
}

impl de::Error for CodecError {
    fn custom<T: fmt::Display>(msg: T) -> Self {
        CodecError::InvalidValue(msg.to_string())
    }
}

// ---------------------------------------------------------------------------
// WireSerializer -> serde_json::Value
// ---------------------------------------------------------------------------

/// Encode a Rust value into a Wire 2 JSON [`Value`], enforcing safe integers,
/// finite floats, padded base64 bytes, canonical struct field names, string
/// unit enums, and string-keyed maps.
pub fn to_wire_value<T: Serialize + ?Sized>(value: &T) -> Result<Value, CodecError> {
    json_text::start_writing(|| value.serialize(WireSerializer::default()))
}

/// Encodes a value that has `open` arrays and objects around it.
#[derive(Clone, Copy, Default)]
struct WireSerializer {
    open: usize,
}

impl WireSerializer {
    /// The serializer of what an array or object opened here holds. Encoding
    /// calls itself once per level, so the limit is kept on the way down; the
    /// whole message, envelope included, is checked where it is written.
    fn enter(self) -> Result<Self, CodecError> {
        if self.open == json_text::MAX_DEPTH {
            return Err(CodecError::InvalidValue(json_text::too_deep()));
        }
        Ok(WireSerializer {
            open: self.open + 1,
        })
    }

    /// Encode what the innermost array or object holds.
    fn encode<T: Serialize + ?Sized>(self, value: &T) -> Result<Value, CodecError> {
        json_text::writing(self.open, || value.serialize(self))
            .map_err(CodecError::NoMemory)?
    }
}

fn check_safe_i64(v: i64) -> Result<Number, CodecError> {
    if !(MIN_SAFE_INT..=MAX_SAFE_INT).contains(&v) {
        return Err(CodecError::InvalidValue(format!(
            "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
        )));
    }
    Ok(Number::from(v))
}

fn check_safe_u64(v: u64) -> Result<Number, CodecError> {
    if v > MAX_SAFE_INT as u64 {
        return Err(CodecError::InvalidValue(format!(
            "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
        )));
    }
    Ok(Number::from(v))
}

impl Serializer for WireSerializer {
    type Ok = Value;
    type Error = CodecError;

    type SerializeSeq = WireSeqSerializer;
    type SerializeTuple = WireSeqSerializer;
    type SerializeTupleStruct = WireSeqSerializer;
    type SerializeTupleVariant = WireImpossibleVariant;
    type SerializeMap = WireMapSerializer;
    type SerializeStruct = WireStructSerializer;
    type SerializeStructVariant = WireImpossibleVariant;

    fn serialize_bool(self, v: bool) -> Result<Value, CodecError> {
        Ok(Value::Bool(v))
    }

    fn serialize_i8(self, v: i8) -> Result<Value, CodecError> {
        Ok(Value::Number(Number::from(v)))
    }

    fn serialize_i16(self, v: i16) -> Result<Value, CodecError> {
        Ok(Value::Number(Number::from(v)))
    }

    fn serialize_i32(self, v: i32) -> Result<Value, CodecError> {
        Ok(Value::Number(Number::from(v)))
    }

    fn serialize_i64(self, v: i64) -> Result<Value, CodecError> {
        check_safe_i64(v).map(Value::Number)
    }

    fn serialize_i128(self, v: i128) -> Result<Value, CodecError> {
        if !(MIN_SAFE_INT as i128..=MAX_SAFE_INT as i128).contains(&v) {
            return Err(CodecError::InvalidValue(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        Ok(Value::Number(Number::from(v as i64)))
    }

    fn serialize_u8(self, v: u8) -> Result<Value, CodecError> {
        Ok(Value::Number(Number::from(v)))
    }

    fn serialize_u16(self, v: u16) -> Result<Value, CodecError> {
        Ok(Value::Number(Number::from(v)))
    }

    fn serialize_u32(self, v: u32) -> Result<Value, CodecError> {
        Ok(Value::Number(Number::from(v)))
    }

    fn serialize_u64(self, v: u64) -> Result<Value, CodecError> {
        check_safe_u64(v).map(Value::Number)
    }

    fn serialize_u128(self, v: u128) -> Result<Value, CodecError> {
        if v > MAX_SAFE_INT as u128 {
            return Err(CodecError::InvalidValue(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        Ok(Value::Number(Number::from(v as u64)))
    }

    fn serialize_f32(self, v: f32) -> Result<Value, CodecError> {
        if !v.is_finite() {
            return Err(CodecError::InvalidValue(format!(
                "non-finite float {v} is not allowed in Wire 2"
            )));
        }
        Number::from_f64(v as f64)
            .map(Value::Number)
            .ok_or_else(|| CodecError::InvalidValue(format!("non-finite float {v}")))
    }

    fn serialize_f64(self, v: f64) -> Result<Value, CodecError> {
        if !v.is_finite() {
            return Err(CodecError::InvalidValue(format!(
                "non-finite float {v} is not allowed in Wire 2"
            )));
        }
        Number::from_f64(v)
            .map(Value::Number)
            .ok_or_else(|| CodecError::InvalidValue(format!("non-finite float {v}")))
    }

    fn serialize_char(self, v: char) -> Result<Value, CodecError> {
        Ok(Value::String(v.to_string()))
    }

    fn serialize_str(self, v: &str) -> Result<Value, CodecError> {
        Ok(Value::String(v.to_owned()))
    }

    fn serialize_bytes(self, v: &[u8]) -> Result<Value, CodecError> {
        Ok(Value::String(encode_base64(v)))
    }

    fn serialize_none(self) -> Result<Value, CodecError> {
        Ok(Value::Null)
    }

    fn serialize_some<T: ?Sized + Serialize>(self, value: &T) -> Result<Value, CodecError> {
        value.serialize(self)
    }

    fn serialize_unit(self) -> Result<Value, CodecError> {
        Ok(Value::Null)
    }

    fn serialize_unit_struct(self, _name: &'static str) -> Result<Value, CodecError> {
        Ok(Value::Null)
    }

    fn serialize_unit_variant(
        self,
        _name: &'static str,
        _variant_index: u32,
        variant: &'static str,
    ) -> Result<Value, CodecError> {
        Ok(Value::String(variant.to_owned()))
    }

    fn serialize_newtype_struct<T: ?Sized + Serialize>(
        self,
        _name: &'static str,
        value: &T,
    ) -> Result<Value, CodecError> {
        value.serialize(self)
    }

    fn serialize_newtype_variant<T: ?Sized + Serialize>(
        self,
        name: &'static str,
        _variant_index: u32,
        variant: &'static str,
        _value: &T,
    ) -> Result<Value, CodecError> {
        Err(CodecError::InvalidContract(format!(
            "enum {name}::{variant} carries data; Wire 2 enums must be string unit variants"
        )))
    }

    fn serialize_seq(self, len: Option<usize>) -> Result<Self::SerializeSeq, CodecError> {
        Ok(WireSeqSerializer {
            inner: self.enter()?,
            vec: Vec::with_capacity(len.unwrap_or(0)),
        })
    }

    fn serialize_tuple(self, len: usize) -> Result<Self::SerializeTuple, CodecError> {
        Ok(WireSeqSerializer {
            inner: self.enter()?,
            vec: Vec::with_capacity(len),
        })
    }

    fn serialize_tuple_struct(
        self,
        _name: &'static str,
        len: usize,
    ) -> Result<Self::SerializeTupleStruct, CodecError> {
        Ok(WireSeqSerializer {
            inner: self.enter()?,
            vec: Vec::with_capacity(len),
        })
    }

    fn serialize_tuple_variant(
        self,
        name: &'static str,
        _variant_index: u32,
        variant: &'static str,
        _len: usize,
    ) -> Result<Self::SerializeTupleVariant, CodecError> {
        Err(CodecError::InvalidContract(format!(
            "enum {name}::{variant} carries tuple data; Wire 2 enums must be string unit variants"
        )))
    }

    fn serialize_map(self, len: Option<usize>) -> Result<Self::SerializeMap, CodecError> {
        Ok(WireMapSerializer {
            inner: self.enter()?,
            map: Map::with_capacity(len.unwrap_or(0)),
            next_key: None,
        })
    }

    fn serialize_struct(
        self,
        name: &'static str,
        len: usize,
    ) -> Result<Self::SerializeStruct, CodecError> {
        Ok(WireStructSerializer {
            inner: self.enter()?,
            name,
            map: Map::with_capacity(len),
        })
    }

    fn serialize_struct_variant(
        self,
        name: &'static str,
        _variant_index: u32,
        variant: &'static str,
        _len: usize,
    ) -> Result<Self::SerializeStructVariant, CodecError> {
        Err(CodecError::InvalidContract(format!(
            "enum {name}::{variant} carries struct data; Wire 2 enums must be string unit variants"
        )))
    }
}

struct WireImpossibleVariant;

impl ser::SerializeTupleVariant for WireImpossibleVariant {
    type Ok = Value;
    type Error = CodecError;
    fn serialize_field<T: ?Sized + Serialize>(&mut self, _value: &T) -> Result<(), CodecError> {
        unreachable!()
    }
    fn end(self) -> Result<Value, CodecError> {
        unreachable!()
    }
}

impl ser::SerializeStructVariant for WireImpossibleVariant {
    type Ok = Value;
    type Error = CodecError;
    fn serialize_field<T: ?Sized + Serialize>(
        &mut self,
        _key: &'static str,
        _value: &T,
    ) -> Result<(), CodecError> {
        unreachable!()
    }
    fn end(self) -> Result<Value, CodecError> {
        unreachable!()
    }
}

struct WireSeqSerializer {
    inner: WireSerializer,
    vec: Vec<Value>,
}

impl ser::SerializeSeq for WireSeqSerializer {
    type Ok = Value;
    type Error = CodecError;

    fn serialize_element<T: ?Sized + Serialize>(&mut self, value: &T) -> Result<(), CodecError> {
        self.vec.push(self.inner.encode(value)?);
        Ok(())
    }

    fn end(self) -> Result<Value, CodecError> {
        Ok(Value::Array(self.vec))
    }
}

impl ser::SerializeTuple for WireSeqSerializer {
    type Ok = Value;
    type Error = CodecError;

    fn serialize_element<T: ?Sized + Serialize>(&mut self, value: &T) -> Result<(), CodecError> {
        self.vec.push(self.inner.encode(value)?);
        Ok(())
    }

    fn end(self) -> Result<Value, CodecError> {
        Ok(Value::Array(self.vec))
    }
}

impl ser::SerializeTupleStruct for WireSeqSerializer {
    type Ok = Value;
    type Error = CodecError;

    fn serialize_field<T: ?Sized + Serialize>(&mut self, value: &T) -> Result<(), CodecError> {
        self.vec.push(self.inner.encode(value)?);
        Ok(())
    }

    fn end(self) -> Result<Value, CodecError> {
        Ok(Value::Array(self.vec))
    }
}

/// Add a member, refusing a name the object has: two keys of a map may be
/// written as one name, and so may two fields of a struct.
fn insert_once(map: &mut Map<String, Value>, name: String, value: Value) -> Result<(), CodecError> {
    match map.entry(name) {
        Entry::Vacant(free) => {
            free.insert(value);
            Ok(())
        }
        Entry::Occupied(taken) => Err(CodecError::InvalidValue(format!(
            "repeated name {}",
            json_text::shown(taken.key())
        ))),
    }
}

struct WireMapSerializer {
    inner: WireSerializer,
    map: Map<String, Value>,
    next_key: Option<String>,
}

impl WireMapSerializer {
    /// A key that no value follows would be missing from the object, with
    /// nobody told.
    fn every_key_has_a_value(&self) -> Result<(), CodecError> {
        match &self.next_key {
            None => Ok(()),
            Some(key) => Err(CodecError::InvalidValue(format!(
                "name {} has no value",
                json_text::shown(key)
            ))),
        }
    }
}

impl ser::SerializeMap for WireMapSerializer {
    type Ok = Value;
    type Error = CodecError;

    fn serialize_key<T: ?Sized + Serialize>(&mut self, key: &T) -> Result<(), CodecError> {
        self.every_key_has_a_value()?;
        match key.serialize(self.inner)? {
            Value::String(s) => {
                self.next_key = Some(s);
                Ok(())
            }
            other => Err(CodecError::InvalidContract(format!(
                "Wire 2 map keys must be strings, got {other}"
            ))),
        }
    }

    fn serialize_value<T: ?Sized + Serialize>(&mut self, value: &T) -> Result<(), CodecError> {
        let Some(key) = self.next_key.take() else {
            return Err(CodecError::InvalidValue(
                "serialize_value called before serialize_key".to_string(),
            ));
        };
        let val = self.inner.encode(value)?;
        insert_once(&mut self.map, key, val)
    }

    fn end(self) -> Result<Value, CodecError> {
        self.every_key_has_a_value()?;
        Ok(Value::Object(self.map))
    }
}

struct WireStructSerializer {
    inner: WireSerializer,
    name: &'static str,
    map: Map<String, Value>,
}

impl ser::SerializeStruct for WireStructSerializer {
    type Ok = Value;
    type Error = CodecError;

    fn serialize_field<T: ?Sized + Serialize>(
        &mut self,
        key: &'static str,
        value: &T,
    ) -> Result<(), CodecError> {
        if !is_wire_identifier(key) {
            return Err(CodecError::InvalidContract(format!(
                "struct {}.{} wire field name must match ^[a-z][a-z0-9_]*$",
                self.name, key
            )));
        }
        let val = self.inner.encode(value)?;
        insert_once(&mut self.map, key.to_owned(), val)
    }

    fn end(self) -> Result<Value, CodecError> {
        Ok(Value::Object(self.map))
    }
}

// ---------------------------------------------------------------------------
// WireDeserializer wrapping serde_json::Deserializer
// ---------------------------------------------------------------------------

/// Decode a single Wire 2 JSON value from `raw` into `T`, enforcing safe
/// integer bounds, finite floats, strict padded base64, closed structs with
/// canonical field names, string unit enums, string-only map keys, no trailing
/// tokens, and the rules of a message's JSON text: unique names, no unpaired
/// surrogate, at most 256 levels.
pub fn from_wire_str<T: DeserializeOwned>(raw: &str) -> Result<T, CodecError> {
    decode_str(raw, None)
}

/// [`from_wire_str`], also refusing a struct at a place `root` describes that
/// lacks a required field (see [`crate::interface::presence`]).
pub(crate) fn from_wire_str_described<T: DeserializeOwned>(
    raw: &str,
    root: &'static Node,
) -> Result<T, CodecError> {
    decode_str(raw, Some(root))
}

fn decode_str<T: DeserializeOwned>(raw: &str, root: Option<&'static Node>) -> Result<T, CodecError> {
    let checked = json_text::check(raw).map_err(CodecError::InvalidValue)?;
    let depth = checked.depth;
    let _minus_zero = MinusZero::enter(checked.minus_zero);
    if let Some(fault) = checked.fault() {
        return Err(CodecError::InvalidValue(fault));
    }
    let refusal = Refusal::default();
    let at = root.and_then(Node::live).map(|node| At {
        node,
        path: None,
        refusal: &refusal,
    });
    let mut de = json_text::deserializer(raw);
    let read = json_text::reading(depth, || T::deserialize(WireDeserializer { de: &mut de, at }))
        .map_err(CodecError::NoMemory)?;
    let value = match read {
        Ok(value) => value,
        // The refusal is reported as it was made: on its way out, the error
        // passed through every enclosing level, which added positions.
        Err(e) => return Err(refusal.take().map_or(e, CodecError::InvalidValue)),
    };
    de.end()
        .map_err(|e| CodecError::InvalidValue(format!("trailing JSON tokens: {e}")))?;
    Ok(value)
}

// ---------------------------------------------------------------------------
// The integer token `-0`
// ---------------------------------------------------------------------------
//
// `wire/wire-v2.md`: an integer token has no fraction or exponent, so `-0` is
// an integer token, the integer 0, while `-0.0` and `-0e0` are not. serde_json
// reads all three as the float negative zero, so their values cannot tell them
// apart; their text can. A decoding whose text holds the token `-0` (which
// [`json_text::check`] finds) reads each integer position through its
// token ([`IntegerToken`]); every other decoding, nearly all of them,
// reads integers exactly as before.

thread_local! {
    /// Whether the text being decoded on this thread holds the token `-0`.
    static MINUS_ZERO: std::cell::Cell<bool> = const { std::cell::Cell::new(false) };
}

/// For the length of one decoding: whether its text holds the token `-0`.
/// The previous state is restored on drop, so a decoding nested in another
/// (a `Deserialize` that decodes text of its own) leaves the outer one's.
struct MinusZero(bool);

impl MinusZero {
    fn enter(present: bool) -> Self {
        MinusZero(MINUS_ZERO.with(|flag| flag.replace(present)))
    }
}

impl Drop for MinusZero {
    fn drop(&mut self) {
        let previous = self.0;
        MINUS_ZERO.with(|flag| flag.set(previous));
    }
}

/// What an integer position of a decoding whose text holds the token `-0`
/// gets: the integer its token spells, read as an `i128` because serde_json
/// takes only there `-0` for an integer.
struct IntegerToken<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for IntegerToken<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_i128<E: de::Error>(self, v: i128) -> Result<Self::Value, E> {
        // As serde_json hands over the same integer elsewhere.
        let visitor = SafeIntVisitor(self.0);
        match (u64::try_from(v), i64::try_from(v)) {
            (Ok(v), _) => visitor.visit_u64(v),
            (_, Ok(v)) => visitor.visit_i64(v),
            _ => visitor.visit_i128(v),
        }
    }
}

// ---------------------------------------------------------------------------
// Required fields of a described value
// ---------------------------------------------------------------------------

/// Where the decoder is in a described value: the node of the value being
/// decoded and the path to it. Each wrapper below carries an `Option<At>`,
/// `None` for a value no description reaches: a wagon with no description, a
/// place that holds no struct with a required field, or a value whose shape
/// differs from its node (left to the type's own decoding).
#[derive(Clone, Copy)]
struct At<'p> {
    node: &'static Node,
    path: Option<&'p Step<'p>>,
    refusal: &'p Refusal,
}

/// One step of the path from the decoded value to the current place, kept on
/// the stack of the call that decodes the place.
struct Step<'p> {
    parent: Option<&'p Step<'p>>,
    seg: Seg<'p>,
}

enum Seg<'p> {
    Field(&'static str),
    Index(usize),
    Key(&'p str),
}

/// The first refusal of a decoding, kept so that it is reported as made.
#[derive(Default)]
struct Refusal(RefCell<Option<String>>);

impl Refusal {
    fn set(&self, message: &str) {
        let mut slot = self.0.borrow_mut();
        if slot.is_none() {
            *slot = Some(message.to_owned());
        }
    }

    fn take(&self) -> Option<String> {
        self.0.borrow_mut().take()
    }
}

/// `at`, moved to `node` by `step`.
fn enter<'q>(at: At<'q>, node: &'static Node, step: &'q Step<'q>) -> At<'q> {
    At {
        node,
        path: Some(step),
        refusal: at.refusal,
    }
}

/// The path to a place, as `field.list[2]["key"]`; empty for the value
/// itself.
fn render_path(path: Option<&Step<'_>>) -> String {
    let mut segs = Vec::new();
    let mut current = path;
    while let Some(step) = current {
        segs.push(&step.seg);
        current = step.parent;
    }
    let mut out = String::new();
    for seg in segs.into_iter().rev() {
        match seg {
            Seg::Field(name) => {
                if !out.is_empty() {
                    out.push('.');
                }
                out.push_str(name);
            }
            Seg::Index(i) => {
                out.push('[');
                out.push_str(&i.to_string());
                out.push(']');
            }
            Seg::Key(key) => {
                out.push('[');
                out.push_str(&Value::from(*key).to_string());
                out.push(']');
            }
        }
    }
    out
}

/// The first required field of described struct `s` at `at` that `seen`
/// lacks, as a refusal message.
fn missing_required(
    at: &At<'_>,
    s: &presence::Struct,
    seen: &HashSet<String>,
) -> Option<String> {
    let field = s.fields.iter().find(|f| f.required && !seen.contains(f.wire))?;
    let mut message = format!("missing required field {:?} of {}", field.wire, s.name);
    let path = render_path(at.path);
    if !path.is_empty() {
        message.push_str(" at ");
        message.push_str(&path);
    }
    Some(message)
}

// ---------------------------------------------------------------------------
// The wrappers
// ---------------------------------------------------------------------------

struct WireDeserializer<'p, D> {
    de: D,
    at: Option<At<'p>>,
}

fn map_de_err<E: fmt::Display>(e: E) -> CodecError {
    CodecError::InvalidValue(e.to_string())
}

struct SafeIntVisitor<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for SafeIntVisitor<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_i8<E: de::Error>(self, v: i8) -> Result<Self::Value, E> {
        self.0.visit_i8(v)
    }

    fn visit_i16<E: de::Error>(self, v: i16) -> Result<Self::Value, E> {
        self.0.visit_i16(v)
    }

    fn visit_i32<E: de::Error>(self, v: i32) -> Result<Self::Value, E> {
        self.0.visit_i32(v)
    }

    fn visit_i64<E: de::Error>(self, v: i64) -> Result<Self::Value, E> {
        if !(MIN_SAFE_INT..=MAX_SAFE_INT).contains(&v) {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_i64(v)
    }

    fn visit_i128<E: de::Error>(self, v: i128) -> Result<Self::Value, E> {
        if !(MIN_SAFE_INT as i128..=MAX_SAFE_INT as i128).contains(&v) {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_i128(v)
    }

    fn visit_u8<E: de::Error>(self, v: u8) -> Result<Self::Value, E> {
        self.0.visit_u8(v)
    }

    fn visit_u16<E: de::Error>(self, v: u16) -> Result<Self::Value, E> {
        self.0.visit_u16(v)
    }

    fn visit_u32<E: de::Error>(self, v: u32) -> Result<Self::Value, E> {
        self.0.visit_u32(v)
    }

    fn visit_u64<E: de::Error>(self, v: u64) -> Result<Self::Value, E> {
        if v > MAX_SAFE_INT as u64 {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_u64(v)
    }

    fn visit_u128<E: de::Error>(self, v: u128) -> Result<Self::Value, E> {
        if v > MAX_SAFE_INT as u128 {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_u128(v)
    }
}

struct FiniteFloatVisitor<V> {
    inner: V,
    is_f32: bool,
}

impl<'de, V: Visitor<'de>> Visitor<'de> for FiniteFloatVisitor<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.inner.expecting(f)
    }

    fn visit_i64<E: de::Error>(self, v: i64) -> Result<Self::Value, E> {
        self.inner.visit_f64(v as f64)
    }

    fn visit_u64<E: de::Error>(self, v: u64) -> Result<Self::Value, E> {
        self.inner.visit_f64(v as f64)
    }

    fn visit_f32<E: de::Error>(self, v: f32) -> Result<Self::Value, E> {
        if !v.is_finite() {
            return Err(E::custom("non-finite float is not allowed in Wire 2"));
        }
        self.inner.visit_f32(v)
    }

    fn visit_f64<E: de::Error>(self, v: f64) -> Result<Self::Value, E> {
        if !v.is_finite() {
            return Err(E::custom("non-finite float is not allowed in Wire 2"));
        }
        if self.is_f32 && !(v as f32).is_finite() {
            return Err(E::custom(format_args!(
                "the number {v:e} is outside the range of f32 (about ±3.4e38)"
            )));
        }
        self.inner.visit_f64(v)
    }
}

struct StrictBase64Visitor<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for StrictBase64Visitor<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("a standard padded base64 string")
    }

    fn visit_str<E: de::Error>(self, v: &str) -> Result<Self::Value, E> {
        let bytes = decode_base64_strict(v).map_err(E::custom)?;
        self.0.visit_byte_buf(bytes)
    }

    fn visit_string<E: de::Error>(self, v: String) -> Result<Self::Value, E> {
        let bytes = decode_base64_strict(&v).map_err(E::custom)?;
        self.0.visit_byte_buf(bytes)
    }
}

struct WireSeed<'p, T>(T, Option<At<'p>>);

impl<'de, T: DeserializeSeed<'de>> DeserializeSeed<'de> for WireSeed<'_, T> {
    type Value = T::Value;

    fn deserialize<D: Deserializer<'de>>(self, deserializer: D) -> Result<Self::Value, D::Error> {
        self.0
            .deserialize(WireDeserializer {
                de: deserializer,
                at: self.1,
            })
            .map_err(de::Error::custom)
    }
}

struct WireOptionVisitor<'p, V>(V, Option<At<'p>>);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireOptionVisitor<'_, V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_none<E: de::Error>(self) -> Result<Self::Value, E> {
        self.0.visit_none()
    }

    fn visit_unit<E: de::Error>(self) -> Result<Self::Value, E> {
        self.0.visit_unit()
    }

    fn visit_some<D: Deserializer<'de>>(self, deserializer: D) -> Result<Self::Value, D::Error> {
        self.0
            .visit_some(WireDeserializer {
                de: deserializer,
                at: self.1,
            })
            .map_err(de::Error::custom)
    }
}

struct WireNewtypeVisitor<'p, V>(V, Option<At<'p>>);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireNewtypeVisitor<'_, V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_newtype_struct<D: Deserializer<'de>>(
        self,
        deserializer: D,
    ) -> Result<Self::Value, D::Error> {
        self.0
            .visit_newtype_struct(WireDeserializer {
                de: deserializer,
                at: self.1,
            })
            .map_err(de::Error::custom)
    }
}

struct WireSeqVisitor<'p, V>(V, Option<At<'p>>);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireSeqVisitor<'_, V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_seq<A: SeqAccess<'de>>(self, seq: A) -> Result<Self::Value, A::Error> {
        self.0.visit_seq(WireSeqAccess::new(seq, self.1))
    }
}

struct WireSeqAccess<'p, A> {
    inner: A,
    /// The list's place, when it is a described list.
    at: Option<At<'p>>,
    /// The element node of a described list.
    elem: Option<&'static Node>,
    index: usize,
}

impl<'p, A> WireSeqAccess<'p, A> {
    fn new(inner: A, at: Option<At<'p>>) -> Self {
        let elem = match at {
            Some(At {
                node: Node::List(elem),
                ..
            }) => elem.live(),
            _ => None,
        };
        WireSeqAccess {
            inner,
            at: at.filter(|_| elem.is_some()),
            elem,
            index: 0,
        }
    }
}

impl<'de, A: SeqAccess<'de>> SeqAccess<'de> for WireSeqAccess<'_, A> {
    type Error = A::Error;

    fn next_element_seed<T: DeserializeSeed<'de>>(
        &mut self,
        seed: T,
    ) -> Result<Option<T::Value>, Self::Error> {
        let (Some(at), Some(elem)) = (self.at, self.elem) else {
            return self.inner.next_element_seed(WireSeed(seed, None));
        };
        let step = Step {
            parent: at.path,
            seg: Seg::Index(self.index),
        };
        self.index += 1;
        self.inner
            .next_element_seed(WireSeed(seed, Some(enter(at, elem, &step))))
    }

    fn size_hint(&self) -> Option<usize> {
        self.inner.size_hint()
    }
}

struct WireMapVisitor<'p, V>(V, Option<At<'p>>);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireMapVisitor<'_, V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_map<A: MapAccess<'de>>(self, map: A) -> Result<Self::Value, A::Error> {
        self.0.visit_map(WireMapAccess::new(map, self.1))
    }
}

struct WireMapAccess<'p, A> {
    inner: A,
    seen: HashSet<String>,
    /// The map's place, when it is a described map.
    at: Option<At<'p>>,
    /// The value node of a described map.
    value: Option<&'static Node>,
    /// The key of the entry being decoded, in a described map.
    key: String,
}

impl<'p, A> WireMapAccess<'p, A> {
    fn new(inner: A, at: Option<At<'p>>) -> Self {
        let value = match at {
            Some(At {
                node: Node::Map(value),
                ..
            }) => value.live(),
            _ => None,
        };
        WireMapAccess {
            inner,
            seen: HashSet::new(),
            at: at.filter(|_| value.is_some()),
            value,
            key: String::new(),
        }
    }
}

impl<'de, A: MapAccess<'de>> MapAccess<'de> for WireMapAccess<'_, A> {
    type Error = A::Error;

    fn next_key_seed<K: DeserializeSeed<'de>>(
        &mut self,
        seed: K,
    ) -> Result<Option<K::Value>, Self::Error> {
        let Some(key_str) = self.inner.next_key::<String>()? else {
            return Ok(None);
        };
        if !self.seen.insert(key_str.clone()) {
            return Err(de::Error::custom(format!(
                "duplicate JSON object key {key_str:?}"
            )));
        }
        if self.at.is_some() {
            self.key.clone_from(&key_str);
        }
        seed.deserialize(StringKeyOnlyDeserializer(key_str))
            .map(Some)
            .map_err(de::Error::custom)
    }

    fn next_value_seed<V: DeserializeSeed<'de>>(
        &mut self,
        seed: V,
    ) -> Result<V::Value, Self::Error> {
        let (Some(at), Some(value)) = (self.at, self.value) else {
            return self.inner.next_value_seed(WireSeed(seed, None));
        };
        let step = Step {
            parent: at.path,
            seg: Seg::Key(&self.key),
        };
        self.inner
            .next_value_seed(WireSeed(seed, Some(enter(at, value, &step))))
    }

    fn size_hint(&self) -> Option<usize> {
        self.inner.size_hint()
    }
}

struct StringKeyOnlyDeserializer(String);

impl<'de> Deserializer<'de> for StringKeyOnlyDeserializer {
    type Error = CodecError;

    fn deserialize_any<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, Self::Error> {
        visitor.visit_string(self.0)
    }

    fn deserialize_str<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, Self::Error> {
        visitor.visit_string(self.0)
    }

    fn deserialize_string<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, Self::Error> {
        visitor.visit_string(self.0)
    }

    fn deserialize_identifier<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, Self::Error> {
        visitor.visit_string(self.0)
    }

    fn deserialize_ignored_any<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, Self::Error> {
        visitor.visit_unit()
    }

    serde::forward_to_deserialize_any! {
        bool i8 i16 i32 i64 i128 u8 u16 u32 u64 u128 f32 f64 char bytes byte_buf
        option unit unit_struct newtype_struct seq tuple tuple_struct map struct enum
    }
}

struct ClosedStructVisitor<'p, V> {
    struct_name: &'static str,
    allowed_fields: &'static [&'static str],
    inner: V,
    /// The struct's place and description, when it is a described struct.
    described: Option<(At<'p>, &'static presence::Struct)>,
}

impl<'de, V: Visitor<'de>> Visitor<'de> for ClosedStructVisitor<'_, V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "JSON object for struct {}", self.struct_name)
    }

    fn visit_map<A: MapAccess<'de>>(self, map: A) -> Result<Self::Value, A::Error> {
        self.inner.visit_map(ClosedStructMapAccess {
            struct_name: self.struct_name,
            allowed_fields: self.allowed_fields,
            inner: map,
            seen: HashSet::new(),
            described: self.described,
            field: None,
        })
    }
}

struct ClosedStructMapAccess<'p, A> {
    struct_name: &'static str,
    allowed_fields: &'static [&'static str],
    inner: A,
    seen: HashSet<String>,
    described: Option<(At<'p>, &'static presence::Struct)>,
    /// The described field whose value comes next.
    field: Option<&'static presence::Field>,
}

impl<'de, A: MapAccess<'de>> MapAccess<'de> for ClosedStructMapAccess<'_, A> {
    type Error = A::Error;

    fn next_key_seed<K: DeserializeSeed<'de>>(
        &mut self,
        seed: K,
    ) -> Result<Option<K::Value>, Self::Error> {
        let Some(key_str) = self.inner.next_key::<String>()? else {
            // The closing brace: every required field must have been seen.
            if let Some((at, s)) = &self.described
                && let Some(message) = missing_required(at, s, &self.seen)
            {
                at.refusal.set(&message);
                return Err(de::Error::custom(message));
            }
            return Ok(None);
        };
        if !self.seen.insert(key_str.clone()) {
            return Err(de::Error::custom(format!(
                "duplicate field {key_str:?} in struct {}",
                self.struct_name
            )));
        }
        let Some(&canonical) = self.allowed_fields.iter().find(|&&f| f == key_str) else {
            return Err(de::Error::custom(format!(
                "unknown field {key_str:?} for struct {}",
                self.struct_name
            )));
        };
        if let Some((_, s)) = &self.described {
            self.field = s.field(canonical);
        }
        seed.deserialize(canonical.into_deserializer()).map(Some)
    }

    fn next_value_seed<V: DeserializeSeed<'de>>(
        &mut self,
        seed: V,
    ) -> Result<V::Value, Self::Error> {
        let field = self.field.take();
        let (Some((at, _)), Some(field)) = (self.described, field) else {
            return self.inner.next_value_seed(WireSeed(seed, None));
        };
        let Some(value) = field.value.and_then(Node::live) else {
            return self.inner.next_value_seed(WireSeed(seed, None));
        };
        let step = Step {
            parent: at.path,
            seg: Seg::Field(field.wire),
        };
        self.inner
            .next_value_seed(WireSeed(seed, Some(enter(at, value, &step))))
    }

    fn size_hint(&self) -> Option<usize> {
        self.inner.size_hint()
    }
}

struct StringEnumVisitor<V> {
    enum_name: &'static str,
    allowed_variants: &'static [&'static str],
    inner: V,
}

impl<'de, V: Visitor<'de>> Visitor<'de> for StringEnumVisitor<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "a declared JSON string enum member for {}", self.enum_name)
    }

    fn visit_str<E: de::Error>(self, v: &str) -> Result<Self::Value, E> {
        if !self.allowed_variants.contains(&v) {
            return Err(E::custom(format!(
                "unknown variant {v:?} for enum {}",
                self.enum_name
            )));
        }
        self.inner
            .visit_enum(StringEnumAccess(v.to_owned()))
            .map_err(E::custom)
    }

    fn visit_string<E: de::Error>(self, v: String) -> Result<Self::Value, E> {
        if !self.allowed_variants.contains(&v.as_str()) {
            return Err(E::custom(format!(
                "unknown variant {v:?} for enum {}",
                self.enum_name
            )));
        }
        self.inner
            .visit_enum(StringEnumAccess(v))
            .map_err(E::custom)
    }
}

struct StringEnumAccess(String);

impl<'de> EnumAccess<'de> for StringEnumAccess {
    type Error = de::value::Error;
    type Variant = UnitOnlyVariantAccess;

    fn variant_seed<V: DeserializeSeed<'de>>(
        self,
        seed: V,
    ) -> Result<(V::Value, Self::Variant), Self::Error> {
        let v = seed.deserialize(self.0.into_deserializer())?;
        Ok((v, UnitOnlyVariantAccess))
    }
}

struct UnitOnlyVariantAccess;

impl<'de> de::VariantAccess<'de> for UnitOnlyVariantAccess {
    type Error = de::value::Error;

    fn unit_variant(self) -> Result<(), Self::Error> {
        Ok(())
    }

    fn newtype_variant_seed<T: DeserializeSeed<'de>>(
        self,
        _seed: T,
    ) -> Result<T::Value, Self::Error> {
        Err(de::Error::custom(
            "Wire 2 enums must be string unit variants",
        ))
    }

    fn tuple_variant<V: Visitor<'de>>(
        self,
        _len: usize,
        _visitor: V,
    ) -> Result<V::Value, Self::Error> {
        Err(de::Error::custom(
            "Wire 2 enums must be string unit variants",
        ))
    }

    fn struct_variant<V: Visitor<'de>>(
        self,
        _fields: &'static [&'static str],
        _visitor: V,
    ) -> Result<V::Value, Self::Error> {
        Err(de::Error::custom(
            "Wire 2 enums must be string unit variants",
        ))
    }
}

struct SafeAnyVisitor<'p, V>(V, Option<At<'p>>);

impl<'de, V: Visitor<'de>> Visitor<'de> for SafeAnyVisitor<'_, V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_bool<E: de::Error>(self, v: bool) -> Result<Self::Value, E> {
        self.0.visit_bool(v)
    }

    fn visit_i8<E: de::Error>(self, v: i8) -> Result<Self::Value, E> {
        self.0.visit_i8(v)
    }

    fn visit_i16<E: de::Error>(self, v: i16) -> Result<Self::Value, E> {
        self.0.visit_i16(v)
    }

    fn visit_i32<E: de::Error>(self, v: i32) -> Result<Self::Value, E> {
        self.0.visit_i32(v)
    }

    fn visit_i64<E: de::Error>(self, v: i64) -> Result<Self::Value, E> {
        if !(MIN_SAFE_INT..=MAX_SAFE_INT).contains(&v) {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_i64(v)
    }

    fn visit_i128<E: de::Error>(self, v: i128) -> Result<Self::Value, E> {
        if !(MIN_SAFE_INT as i128..=MAX_SAFE_INT as i128).contains(&v) {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_i128(v)
    }

    fn visit_u8<E: de::Error>(self, v: u8) -> Result<Self::Value, E> {
        self.0.visit_u8(v)
    }

    fn visit_u16<E: de::Error>(self, v: u16) -> Result<Self::Value, E> {
        self.0.visit_u16(v)
    }

    fn visit_u32<E: de::Error>(self, v: u32) -> Result<Self::Value, E> {
        self.0.visit_u32(v)
    }

    fn visit_u64<E: de::Error>(self, v: u64) -> Result<Self::Value, E> {
        if v > MAX_SAFE_INT as u64 {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_u64(v)
    }

    fn visit_u128<E: de::Error>(self, v: u128) -> Result<Self::Value, E> {
        if v > MAX_SAFE_INT as u128 {
            return Err(E::custom(format!(
                "integer {v} out of Wire 2 safe range [{MIN_SAFE_INT}, {MAX_SAFE_INT}]"
            )));
        }
        self.0.visit_u128(v)
    }

    fn visit_f32<E: de::Error>(self, v: f32) -> Result<Self::Value, E> {
        if !v.is_finite() {
            return Err(E::custom("non-finite float is not allowed in Wire 2"));
        }
        self.0.visit_f32(v)
    }

    fn visit_f64<E: de::Error>(self, v: f64) -> Result<Self::Value, E> {
        if !v.is_finite() {
            return Err(E::custom("non-finite float is not allowed in Wire 2"));
        }
        self.0.visit_f64(v)
    }

    fn visit_char<E: de::Error>(self, v: char) -> Result<Self::Value, E> {
        self.0.visit_char(v)
    }

    fn visit_str<E: de::Error>(self, v: &str) -> Result<Self::Value, E> {
        self.0.visit_str(v)
    }

    fn visit_borrowed_str<E: de::Error>(self, v: &'de str) -> Result<Self::Value, E> {
        self.0.visit_borrowed_str(v)
    }

    fn visit_string<E: de::Error>(self, v: String) -> Result<Self::Value, E> {
        self.0.visit_string(v)
    }

    fn visit_bytes<E: de::Error>(self, v: &[u8]) -> Result<Self::Value, E> {
        self.0.visit_bytes(v)
    }

    fn visit_borrowed_bytes<E: de::Error>(self, v: &'de [u8]) -> Result<Self::Value, E> {
        self.0.visit_borrowed_bytes(v)
    }

    fn visit_byte_buf<E: de::Error>(self, v: Vec<u8>) -> Result<Self::Value, E> {
        self.0.visit_byte_buf(v)
    }

    fn visit_none<E: de::Error>(self) -> Result<Self::Value, E> {
        self.0.visit_none()
    }

    fn visit_some<D: Deserializer<'de>>(self, deserializer: D) -> Result<Self::Value, D::Error> {
        self.0
            .visit_some(WireDeserializer {
                de: deserializer,
                at: self.1,
            })
            .map_err(de::Error::custom)
    }

    fn visit_unit<E: de::Error>(self) -> Result<Self::Value, E> {
        self.0.visit_unit()
    }

    fn visit_newtype_struct<D: Deserializer<'de>>(
        self,
        deserializer: D,
    ) -> Result<Self::Value, D::Error> {
        self.0
            .visit_newtype_struct(WireDeserializer {
                de: deserializer,
                at: self.1,
            })
            .map_err(de::Error::custom)
    }

    fn visit_seq<A: SeqAccess<'de>>(self, seq: A) -> Result<Self::Value, A::Error> {
        self.0.visit_seq(WireSeqAccess::new(seq, self.1))
    }

    fn visit_map<A: MapAccess<'de>>(self, map: A) -> Result<Self::Value, A::Error> {
        self.0.visit_map(WireMapAccess::new(map, self.1))
    }
}

/// The integer positions of [`WireDeserializer`]: within the wire's safe
/// range, and the token `-0` read as the integer 0 (see [`IntegerToken`]).
macro_rules! integer_positions {
    ($($method:ident),*) => {
        $(
            fn $method<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
                if MINUS_ZERO.with(std::cell::Cell::get) {
                    return self
                        .de
                        .deserialize_i128(IntegerToken(visitor))
                        .map_err(map_de_err);
                }
                self.de
                    .$method(SafeIntVisitor(visitor))
                    .map_err(map_de_err)
            }
        )*
    };
}

impl<'de, D: Deserializer<'de>> Deserializer<'de> for WireDeserializer<'_, D> {
    type Error = CodecError;

    fn deserialize_any<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_any(SafeAnyVisitor(visitor, self.at))
            .map_err(map_de_err)
    }

    fn deserialize_bool<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de.deserialize_bool(visitor).map_err(map_de_err)
    }

    integer_positions!(
        deserialize_i8,
        deserialize_i16,
        deserialize_i32,
        deserialize_i64,
        deserialize_i128,
        deserialize_u8,
        deserialize_u16,
        deserialize_u32,
        deserialize_u64,
        deserialize_u128
    );

    fn deserialize_f32<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_f64(FiniteFloatVisitor {
                inner: visitor,
                is_f32: true,
            })
            .map_err(map_de_err)
    }

    fn deserialize_f64<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_f64(FiniteFloatVisitor {
                inner: visitor,
                is_f32: false,
            })
            .map_err(map_de_err)
    }

    fn deserialize_char<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de.deserialize_char(visitor).map_err(map_de_err)
    }

    fn deserialize_str<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de.deserialize_str(visitor).map_err(map_de_err)
    }

    fn deserialize_string<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de.deserialize_string(visitor).map_err(map_de_err)
    }

    fn deserialize_bytes<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_str(StrictBase64Visitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_byte_buf<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_str(StrictBase64Visitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_option<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_option(WireOptionVisitor(visitor, self.at))
            .map_err(map_de_err)
    }

    fn deserialize_unit<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de.deserialize_unit(visitor).map_err(map_de_err)
    }

    fn deserialize_unit_struct<V: Visitor<'de>>(
        self,
        name: &'static str,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_unit_struct(name, visitor)
            .map_err(map_de_err)
    }

    fn deserialize_newtype_struct<V: Visitor<'de>>(
        self,
        name: &'static str,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_newtype_struct(name, WireNewtypeVisitor(visitor, self.at))
            .map_err(map_de_err)
    }

    fn deserialize_seq<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_seq(WireSeqVisitor(visitor, self.at))
            .map_err(map_de_err)
    }

    fn deserialize_tuple<V: Visitor<'de>>(
        self,
        len: usize,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_tuple(len, WireSeqVisitor(visitor, self.at))
            .map_err(map_de_err)
    }

    fn deserialize_tuple_struct<V: Visitor<'de>>(
        self,
        name: &'static str,
        len: usize,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_tuple_struct(name, len, WireSeqVisitor(visitor, self.at))
            .map_err(map_de_err)
    }

    fn deserialize_map<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_map(WireMapVisitor(visitor, self.at))
            .map_err(map_de_err)
    }

    fn deserialize_struct<V: Visitor<'de>>(
        self,
        name: &'static str,
        fields: &'static [&'static str],
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        for &field in fields {
            if !is_wire_identifier(field) {
                return Err(CodecError::InvalidContract(format!(
                    "struct {name}.{field} wire field name must match ^[a-z][a-z0-9_]*$"
                )));
            }
        }
        let described = match self.at {
            Some(at) => match at.node {
                Node::Struct(s) => Some((at, *s)),
                // A place's node is always followed past `Defer` and `Leaf`
                // (`Node::live`) before it is entered.
                Node::Leaf | Node::Defer(_) | Node::List(_) | Node::Map(_) => None,
            },
            None => None,
        };
        self.de
            .deserialize_map(ClosedStructVisitor {
                struct_name: name,
                allowed_fields: fields,
                inner: visitor,
                described,
            })
            .map_err(map_de_err)
    }

    fn deserialize_enum<V: Visitor<'de>>(
        self,
        name: &'static str,
        variants: &'static [&'static str],
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.de
            .deserialize_str(StringEnumVisitor {
                enum_name: name,
                allowed_variants: variants,
                inner: visitor,
            })
            .map_err(map_de_err)
    }

    fn deserialize_identifier<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de.deserialize_identifier(visitor).map_err(map_de_err)
    }

    fn deserialize_ignored_any<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.de.deserialize_ignored_any(visitor).map_err(map_de_err)
    }
}

// ---------------------------------------------------------------------------
// Wire 2 envelopes
// ---------------------------------------------------------------------------

/// A complete message as text, with what [`json_text::check`] found in it.
fn checked_message(raw: &[u8]) -> Result<(&str, json_text::Checked), String> {
    let text = std::str::from_utf8(raw).map_err(|_| "body must be valid UTF-8".to_string())?;
    let checked = json_text::check(text).map_err(|e| format!("invalid JSON: {e}"))?;
    Ok((text, checked))
}

/// The members of the JSON object `text` is, from a text [`json_text::check`]
/// accepted with no fault in their names.
fn members(text: &str) -> Result<BTreeMap<String, &str>, String> {
    let members = json_text::members(text)?.ok_or_else(|| "expected a JSON object".to_string())?;
    Ok(members.into_iter().collect())
}

/// Error returned while validating a Wire 2 request envelope.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum EnvelopeError {
    BadRequest(String),
    BadArgument(String),
}

/// Validate a Wire 2 request body `{"args": {...}}` and return raw JSON values
/// keyed by parameter name.
///
/// A fault inside an otherwise valid `"args"` object is a
/// [`EnvelopeError::BadArgument`]; every other fault, wherever it sits, comes
/// before it.
pub fn decode_request_envelope(raw: &[u8]) -> Result<BTreeMap<String, Box<str>>, EnvelopeError> {
    let (text, checked) = checked_message(raw).map_err(EnvelopeError::BadRequest)?;
    if let Some(fault) = checked.envelope {
        return Err(EnvelopeError::BadRequest(fault));
    }
    let mut top = members(text).map_err(EnvelopeError::BadRequest)?;
    if top.len() != 1 {
        return Err(EnvelopeError::BadRequest(
            r#"request envelope must contain only the "args" key"#.to_string(),
        ));
    }
    let Some(args) = top.remove("args") else {
        return Err(EnvelopeError::BadRequest(
            r#"request envelope missing required "args" key"#.to_string(),
        ));
    };
    if !args.starts_with('{') {
        return Err(EnvelopeError::BadRequest(
            r#""args" must be a JSON object"#.to_string(),
        ));
    }
    if let Some(fault) = checked.inside {
        return Err(EnvelopeError::BadArgument(fault));
    }
    let args = members(args).map_err(EnvelopeError::BadRequest)?;
    Ok(args.into_iter().map(|(name, value)| (name, value.into())).collect())
}

/// Parsed HTTP `200` Wire 2 response envelope.
#[derive(Debug)]
pub enum ParsedOkEnvelope {
    ResultRaw(Box<str>),
    LogicalError(RpcRemoteError),
}

/// Validate a strict HTTP `200` Wire 2 response envelope. Any violation
/// returns `Err(msg)` so the client maps it to `RpcError::Transport` (`200`).
pub fn parse_ok_response_envelope(raw: &[u8]) -> Result<ParsedOkEnvelope, String> {
    Ok(match parse_response_envelope(raw)? {
        ResponseEnvelope::Result(raw) => ParsedOkEnvelope::ResultRaw(raw),
        ResponseEnvelope::Error(error, _) => ParsedOkEnvelope::LogicalError(error),
    })
}

/// A strict HTTP `200` Wire 2 response envelope, as a wire client reads it.
pub(crate) enum ResponseEnvelope {
    /// The result's JSON text.
    Result(Box<str>),
    /// A logical error, and its details' JSON text as it arrived: the
    /// error's `serde_json::Value` cannot keep every number's token (`-0` is
    /// read as the float negative zero), and a declared error's typed details
    /// are decoded from the text. Only a wire client reads the text.
    Error(
        RpcRemoteError,
        #[cfg_attr(not(feature = "client"), allow(dead_code))] Option<Box<str>>,
    ),
}

/// [`parse_ok_response_envelope`], keeping a logical error's details' text.
pub(crate) fn parse_response_envelope(raw: &[u8]) -> Result<ResponseEnvelope, String> {
    let (text, checked) = checked_message(raw)?;
    if let Some(fault) = checked.fault() {
        return Err(fault);
    }
    let mut top = members(text)?;
    let Some(ok_raw) = top.remove("ok") else {
        return Err(r#"200 response missing "ok" field"#.to_string());
    };
    match ok_raw {
        "true" => {
            if top.len() != 1 {
                return Err(r#"200 ok:true response must contain only "ok" and "result""#.to_string());
            }
            let Some(res_raw) = top.remove("result") else {
                return Err(r#"200 ok:true response missing "result" field"#.to_string());
            };
            Ok(ResponseEnvelope::Result(res_raw.into()))
        }
        "false" => {
            if top.len() != 1 {
                return Err(r#"200 ok:false response must contain only "ok" and "error""#.to_string());
            }
            let Some(err_raw) = top.remove("error") else {
                return Err(r#"200 ok:false response missing "error" field"#.to_string());
            };
            let (rem, details) = parse_strict_error_body(err_raw)?;
            Ok(ResponseEnvelope::Error(rem, details))
        }
        _ => Err(r#"200 response "ok" field must be boolean true or false"#.to_string()),
    }
}

/// The error object of a response: the error, and its details' JSON text.
fn parse_strict_error_body(text: &str) -> Result<(RpcRemoteError, Option<Box<str>>), String> {
    let mut fields = members(text).map_err(|e| format!("error field: {e}"))?;
    for k in fields.keys() {
        if k != "code" && k != "message" && k != "details" {
            return Err(format!("error object contains unknown field {k:?}"));
        }
    }
    let Some(code_raw) = fields.remove("code") else {
        return Err(r#"error object missing "code""#.to_string());
    };
    let code: String = json_text::string(code_raw)?.ok_or_else(|| r#"error.code must be a string"#.to_string())?;
    if code.is_empty() {
        return Err(r#"error.code must be a non-empty string"#.to_string());
    }

    let Some(msg_raw) = fields.remove("message") else {
        return Err(r#"error object missing "message""#.to_string());
    };
    let message: String = json_text::string(msg_raw)?.ok_or_else(|| r#"error.message must be a string"#.to_string())?;

    let (details, text) = match fields.remove("details") {
        Some(d_raw) => {
            let val = json_text::untyped(d_raw)
                .map_err(|e| format!("invalid error.details: {e}"))?;
            (Some(val), Some(d_raw.into()))
        }
        None => (None, None),
    };

    Ok((
        RpcRemoteError {
            code,
            message,
            details,
        },
        text,
    ))
}

/// Best-effort strict Wire 2 error-envelope extraction for non-`200` HTTP
/// responses. Returns `Some((code, message))` when the body is a valid Wire 2
/// error envelope.
pub fn parse_error_envelope(raw: &[u8]) -> Option<(String, String)> {
    match parse_response_envelope(raw) {
        Ok(ResponseEnvelope::Error(rem, _)) => Some((rem.code, rem.message)),
        _ => None,
    }
}

/// Serialize a Wire 2 request envelope `{"args": {...}}` to JSON bytes.
pub fn encode_request_envelope(args: &Map<String, Value>) -> Result<Vec<u8>, CodecError> {
    #[derive(serde::Serialize)]
    struct Request<'a> {
        args: &'a Map<String, Value>,
    }
    json_text::write(&Request { args }).map_err(CodecError::InvalidValue)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde::{Deserialize, Serialize};
    use serde_json::json;

    #[test]
    fn base64_roundtrip_and_strict_rejections() {
        let raw = vec![0xff, 0x00, 0xfe, 0x80];
        let enc = encode_base64(&raw);
        assert_eq!(enc, "/wD+gA==");
        assert_eq!(decode_base64_strict(&enc).unwrap(), raw);
        assert_eq!(decode_base64_strict("").unwrap(), Vec::<u8>::new());

        // Reject unpadded, URL-safe, whitespace, non-zero pad bits, misplaced '='
        assert!(decode_base64_strict("aGVsbG8").is_err());
        assert!(decode_base64_strict("-_8=").is_err());
        assert!(decode_base64_strict("/wD+gA==\n").is_err());
        assert!(decode_base64_strict("AB==").is_err()); // non-zero pad bits
        assert!(decode_base64_strict("====").is_err());
    }

    #[test]
    fn safe_integer_bounds_enforced_both_directions() {
        assert_eq!(from_wire_str::<i64>("9007199254740991").unwrap(), MAX_SAFE_INT);
        assert_eq!(from_wire_str::<i64>("-9007199254740991").unwrap(), MIN_SAFE_INT);
        assert!(from_wire_str::<i64>("9007199254740992").is_err());
        assert!(from_wire_str::<i64>("-9007199254740992").is_err());
        assert!(from_wire_str::<i64>("1.0").is_err());
        assert!(from_wire_str::<i64>("1e5").is_err());
        assert!(from_wire_str::<u64>("9007199254740992").is_err());

        assert_eq!(to_wire_value(&MAX_SAFE_INT).unwrap(), json!(MAX_SAFE_INT));
        assert!(to_wire_value(&(MAX_SAFE_INT + 1)).is_err());
        assert!(to_wire_value(&(MIN_SAFE_INT - 1)).is_err());
        assert!(to_wire_value(&((MAX_SAFE_INT as u64) + 1)).is_err());
    }

    #[test]
    fn floats_accept_large_integer_literals_and_reject_non_finite() {
        assert_eq!(from_wire_str::<f64>("1000000000000000000").unwrap(), 1e18);
        assert_eq!(from_wire_str::<f64>("1e18").unwrap(), 1e18);
        assert!(to_wire_value(&f64::NAN).is_err());
        assert!(to_wire_value(&f64::INFINITY).is_err());
        assert!(to_wire_value(&f32::NEG_INFINITY).is_err());
    }

    #[derive(Debug, PartialEq, Serialize, Deserialize)]
    struct SampleStruct {
        label: String,
        #[serde(rename = "short_code")]
        code: i64,
        #[serde(skip)]
        server_only: String,
    }

    #[test]
    fn closed_struct_and_skip_enforced() {
        let ok: SampleStruct =
            from_wire_str(r#"{"label":"keep","short_code":42}"#).expect("valid");
        assert_eq!(ok.label, "keep");
        assert_eq!(ok.code, 42);
        assert_eq!(ok.server_only, "");

        // Undeclared field rejected even without #[serde(deny_unknown_fields)]
        assert!(from_wire_str::<SampleStruct>(r#"{"label":"keep","short_code":42,"extra":1}"#).is_err());
        // Skipped field rejected on input
        assert!(from_wire_str::<SampleStruct>(
            r#"{"label":"keep","short_code":42,"server_only":"x"}"#
        )
        .is_err());
        // Positional array rejected for structs
        assert!(from_wire_str::<SampleStruct>(r#"["keep",42]"#).is_err());

        // Output omits skipped field and uses renamed wire key
        let with_local = SampleStruct {
            label: "keep".into(),
            code: 42,
            server_only: "secret".into(),
        };
        assert_eq!(
            to_wire_value(&with_local).unwrap(),
            json!({"label": "keep", "short_code": 42})
        );
    }

    #[derive(Debug, Serialize, Deserialize)]
    struct BadFieldStruct {
        #[serde(rename = "shortLabel")]
        label: String,
    }

    #[test]
    fn non_canonical_struct_field_name_rejected() {
        let s = BadFieldStruct {
            label: "x".into(),
        };
        assert!(matches!(
            to_wire_value(&s),
            Err(CodecError::InvalidContract(_))
        ));
        assert!(matches!(
            from_wire_str::<BadFieldStruct>(r#"{"shortLabel":"x"}"#),
            Err(CodecError::InvalidContract(_))
        ));
    }

    #[derive(Debug, PartialEq, Serialize, Deserialize)]
    #[serde(rename_all = "lowercase")]
    enum Mode {
        Fast,
        Safe,
    }

    #[test]
    fn enum_requires_string_member() {
        assert_eq!(from_wire_str::<Mode>(r#""fast""#).unwrap(), Mode::Fast);
        assert!(from_wire_str::<Mode>("0").is_err());
        assert!(from_wire_str::<Mode>(r#""unknown""#).is_err());
        assert_eq!(to_wire_value(&Mode::Safe).unwrap(), json!("safe"));
    }

    #[test]
    fn request_envelope_validation() {
        assert!(decode_request_envelope(br#"{"args":{}}"#).is_ok());
        assert!(matches!(
            decode_request_envelope(br#"{"args":[],"kwargs":{}}"#),
            Err(EnvelopeError::BadRequest(_))
        ));
        assert!(matches!(
            decode_request_envelope(br#"{"args":{},"kwargs":{}}"#),
            Err(EnvelopeError::BadRequest(_))
        ));
        assert!(matches!(
            decode_request_envelope(br#"{"args":[]}"#),
            Err(EnvelopeError::BadRequest(_))
        ));
        assert!(matches!(
            decode_request_envelope(br#"{"args":{"a":1,"a":2}}"#),
            Err(EnvelopeError::BadArgument(_))
        ));
    }

    #[test]
    fn ok_response_envelope_validation() {
        assert!(matches!(
            parse_ok_response_envelope(br#"{"ok":true,"result":null}"#),
            Ok(ParsedOkEnvelope::ResultRaw(_))
        ));
        assert!(parse_ok_response_envelope(br#"{"ok":true}"#).is_err());
        assert!(parse_ok_response_envelope(br#"{"ok":null,"error":{"code":"E","message":"m"}}"#).is_err());
        assert!(parse_ok_response_envelope(br#"{"ok":false,"error":{"code":"E"}}"#).is_err());
        assert!(parse_ok_response_envelope(br#"{"ok":false,"error":{"code":"E","message":null}}"#).is_err());
        assert!(parse_ok_response_envelope(br#"{"ok":false,"error":{"code":"","message":"m"}}"#).is_err());
    }

    #[test]
    fn content_type_validation() {
        assert!(is_json_content_type(Some("application/json")));
        assert!(is_json_content_type(Some("Application/JSON; charset=utf-8")));
        assert!(is_json_content_type(Some(r#"application/json; profile="a;b""#)));
        assert!(is_json_content_type(Some(r#"application/json; profile="a\";b"; charset=utf-8"#)));
        assert!(!is_json_content_type(Some(r#"application/json; profile="a;b"#)));
        assert!(!is_json_content_type(Some(r#"application/json; profile="a;b"junk"#)));
        assert!(!is_json_content_type(Some("text/plain")));
        assert!(!is_json_content_type(None));
        assert!(is_json_content_type(Some("application/json; note=\"cafe\"")));
        assert!(is_json_content_type(Some("application/json; note=\"caf\u{00e9}\"")));
        assert!(is_json_content_type_bytes(b"application/json; note=\"caf\xe9\""));
        assert!(!is_json_content_type(Some("application/j\u{017f}on")));
        assert!(!is_json_content_type_bytes("application/j\u{017f}on".as_bytes()));
    }

    /// Writes these keys, each with its value where it has one.
    struct Halves<'a>(&'a [(&'a str, Option<i64>)]);

    impl Serialize for Halves<'_> {
        fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
            let mut map = serializer.serialize_map(None)?;
            for (key, value) in self.0 {
                ser::SerializeMap::serialize_key(&mut map, key)?;
                if let Some(value) = value {
                    ser::SerializeMap::serialize_value(&mut map, value)?;
                }
            }
            ser::SerializeMap::end(map)
        }
    }

    #[test]
    fn a_key_without_a_value_is_not_dropped() {
        assert_eq!(to_wire_value(&Halves(&[("a", Some(1)), ("b", Some(2))])), Ok(json!({"a": 1, "b": 2})));
        let refused = Err(CodecError::InvalidValue(r#"name "b" has no value"#.to_string()));
        for keys in [
            [("a", Some(1)), ("b", None)],
            [("b", None), ("a", Some(1))],
            [("b", None), ("b", Some(1))],
        ] {
            assert_eq!(to_wire_value(&Halves(&keys)), refused, "{keys:?}");
        }
    }

    #[derive(Debug, PartialEq, Serialize, Deserialize)]
    enum ModeWithOther {
        Known,
        #[serde(other)]
        Other,
    }

    #[test]
    fn enum_rejects_undeclared_variants_even_with_serde_other() {
        assert_eq!(
            from_wire_str::<ModeWithOther>(r#""Known""#).unwrap(),
            ModeWithOther::Known
        );
        assert!(matches!(
            from_wire_str::<ModeWithOther>(r#""Unknown""#),
            Err(CodecError::InvalidValue(_))
        ));
    }

    #[test]
    fn deserialize_any_enforces_safe_ints_and_unique_keys() {
        assert!(from_wire_str::<Value>(r#"{"n":9007199254740992}"#).is_err());
        assert!(from_wire_str::<Value>(r#"{"n":-9007199254740992}"#).is_err());
        assert!(from_wire_str::<Value>(r#"{"a":1,"a":2}"#).is_err());
        let ok = from_wire_str::<Value>(r#"{"n":9007199254740991,"f":1e18}"#).unwrap();
        let reencoded = to_wire_value(&ok).unwrap();
        assert_eq!(reencoded, ok);
    }
}
