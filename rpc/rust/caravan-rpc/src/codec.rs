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

use std::collections::{BTreeMap, HashSet};
use std::fmt;
use std::ops::Deref;

use serde::Deserialize;

use serde::de::{
    self, DeserializeOwned, DeserializeSeed, Deserializer, EnumAccess, IntoDeserializer, MapAccess,
    SeqAccess, Visitor,
};
use serde::ser::{self, Serialize, Serializer};
use serde_json::value::RawValue;
use serde_json::{Map, Number, Value};
use thiserror::Error;

use crate::errors::RpcRemoteError;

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

/// Return `true` iff `ct` has media type `application/json` (case-insensitive,
/// optional `; key=value` parameters allowed).
pub fn is_json_content_type(ct: Option<&str>) -> bool {
    let Some(raw) = ct else {
        return false;
    };
    let (media_type, mut rest) = raw.split_at(raw.find(';').unwrap_or(raw.len()));
    if !media_type.trim_matches([' ', '\t']).eq_ignore_ascii_case("application/json") {
        return false;
    }
    while !rest.is_empty() {
        let Some(param) = rest.strip_prefix(';') else {
            return false;
        };
        let Some((name, value)) = param.trim_start_matches([' ', '\t']).split_once('=') else {
            return false;
        };
        if name.is_empty() || !name.bytes().all(is_http_token_byte) {
            return false;
        }
        let Some(tail) = after_parameter_value(value) else {
            return false;
        };
        rest = tail.trim_start_matches([' ', '\t']);
    }
    true
}

// HTTP parameter-value = token / quoted-string (RFC 9110 section 5.6.6).
fn after_parameter_value(value: &str) -> Option<&str> {
    if let Some(quoted) = value.strip_prefix('"') {
        let mut bytes = quoted.bytes().enumerate();
        while let Some((index, byte)) = bytes.next() {
            let ch = match byte {
                b'"' => return Some(&quoted[index + 1..]),
                b'\\' => bytes.next()?.1,
                other => other,
            };
            if (ch < b' ' && ch != b'\t') || ch == 0x7f {
                return None;
            }
        }
        return None;
    }
    let len = value.bytes().take_while(|&b| is_http_token_byte(b)).count();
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
    value.serialize(WireSerializer)
}

struct WireSerializer;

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
            vec: Vec::with_capacity(len.unwrap_or(0)),
        })
    }

    fn serialize_tuple(self, len: usize) -> Result<Self::SerializeTuple, CodecError> {
        Ok(WireSeqSerializer {
            vec: Vec::with_capacity(len),
        })
    }

    fn serialize_tuple_struct(
        self,
        _name: &'static str,
        len: usize,
    ) -> Result<Self::SerializeTupleStruct, CodecError> {
        Ok(WireSeqSerializer {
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
    vec: Vec<Value>,
}

impl ser::SerializeSeq for WireSeqSerializer {
    type Ok = Value;
    type Error = CodecError;

    fn serialize_element<T: ?Sized + Serialize>(&mut self, value: &T) -> Result<(), CodecError> {
        self.vec.push(value.serialize(WireSerializer)?);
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
        self.vec.push(value.serialize(WireSerializer)?);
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
        self.vec.push(value.serialize(WireSerializer)?);
        Ok(())
    }

    fn end(self) -> Result<Value, CodecError> {
        Ok(Value::Array(self.vec))
    }
}

struct WireMapSerializer {
    map: Map<String, Value>,
    next_key: Option<String>,
}

impl ser::SerializeMap for WireMapSerializer {
    type Ok = Value;
    type Error = CodecError;

    fn serialize_key<T: ?Sized + Serialize>(&mut self, key: &T) -> Result<(), CodecError> {
        match key.serialize(WireSerializer)? {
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
        let val = value.serialize(WireSerializer)?;
        self.map.insert(key, val);
        Ok(())
    }

    fn end(self) -> Result<Value, CodecError> {
        Ok(Value::Object(self.map))
    }
}

struct WireStructSerializer {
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
        let val = value.serialize(WireSerializer)?;
        self.map.insert(key.to_owned(), val);
        Ok(())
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
/// canonical field names, string unit enums, string-only map keys, and no
/// trailing tokens.
pub fn from_wire_str<T: DeserializeOwned>(raw: &str) -> Result<T, CodecError> {
    let mut de = serde_json::Deserializer::from_str(raw);
    let value = T::deserialize(WireDeserializer(&mut de))?;
    de.end()
        .map_err(|e| CodecError::InvalidValue(format!("trailing JSON tokens: {e}")))?;
    Ok(value)
}

struct WireDeserializer<D>(D);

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
        if !v.is_finite() || (self.is_f32 && !(v as f32).is_finite()) {
            return Err(E::custom("non-finite float is not allowed in Wire 2"));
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

struct WireSeed<T>(T);

impl<'de, T: DeserializeSeed<'de>> DeserializeSeed<'de> for WireSeed<T> {
    type Value = T::Value;

    fn deserialize<D: Deserializer<'de>>(self, deserializer: D) -> Result<Self::Value, D::Error> {
        self.0
            .deserialize(WireDeserializer(deserializer))
            .map_err(de::Error::custom)
    }
}

struct WireOptionVisitor<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireOptionVisitor<V> {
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
            .visit_some(WireDeserializer(deserializer))
            .map_err(de::Error::custom)
    }
}

struct WireNewtypeVisitor<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireNewtypeVisitor<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_newtype_struct<D: Deserializer<'de>>(
        self,
        deserializer: D,
    ) -> Result<Self::Value, D::Error> {
        self.0
            .visit_newtype_struct(WireDeserializer(deserializer))
            .map_err(de::Error::custom)
    }
}

struct WireSeqVisitor<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireSeqVisitor<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_seq<A: SeqAccess<'de>>(self, seq: A) -> Result<Self::Value, A::Error> {
        self.0.visit_seq(WireSeqAccess(seq))
    }
}

struct WireSeqAccess<A>(A);

impl<'de, A: SeqAccess<'de>> SeqAccess<'de> for WireSeqAccess<A> {
    type Error = A::Error;

    fn next_element_seed<T: DeserializeSeed<'de>>(
        &mut self,
        seed: T,
    ) -> Result<Option<T::Value>, Self::Error> {
        self.0.next_element_seed(WireSeed(seed))
    }

    fn size_hint(&self) -> Option<usize> {
        self.0.size_hint()
    }
}

struct WireMapVisitor<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for WireMapVisitor<V> {
    type Value = V::Value;

    fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.expecting(f)
    }

    fn visit_map<A: MapAccess<'de>>(self, map: A) -> Result<Self::Value, A::Error> {
        self.0.visit_map(WireMapAccess {
            inner: map,
            seen: HashSet::new(),
        })
    }
}

struct WireMapAccess<A> {
    inner: A,
    seen: HashSet<String>,
}

impl<'de, A: MapAccess<'de>> MapAccess<'de> for WireMapAccess<A> {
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
        seed.deserialize(StringKeyOnlyDeserializer(key_str))
            .map(Some)
            .map_err(de::Error::custom)
    }

    fn next_value_seed<V: DeserializeSeed<'de>>(
        &mut self,
        seed: V,
    ) -> Result<V::Value, Self::Error> {
        self.inner.next_value_seed(WireSeed(seed))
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

struct ClosedStructVisitor<V> {
    struct_name: &'static str,
    allowed_fields: &'static [&'static str],
    inner: V,
}

impl<'de, V: Visitor<'de>> Visitor<'de> for ClosedStructVisitor<V> {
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
        })
    }
}

struct ClosedStructMapAccess<A> {
    struct_name: &'static str,
    allowed_fields: &'static [&'static str],
    inner: A,
    seen: HashSet<String>,
}

impl<'de, A: MapAccess<'de>> MapAccess<'de> for ClosedStructMapAccess<A> {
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
        seed.deserialize(canonical.into_deserializer()).map(Some)
    }

    fn next_value_seed<V: DeserializeSeed<'de>>(
        &mut self,
        seed: V,
    ) -> Result<V::Value, Self::Error> {
        self.inner.next_value_seed(WireSeed(seed))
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

struct SafeAnyVisitor<V>(V);

impl<'de, V: Visitor<'de>> Visitor<'de> for SafeAnyVisitor<V> {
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
            .visit_some(WireDeserializer(deserializer))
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
            .visit_newtype_struct(WireDeserializer(deserializer))
            .map_err(de::Error::custom)
    }

    fn visit_seq<A: SeqAccess<'de>>(self, seq: A) -> Result<Self::Value, A::Error> {
        self.0.visit_seq(WireSeqAccess(seq))
    }

    fn visit_map<A: MapAccess<'de>>(self, map: A) -> Result<Self::Value, A::Error> {
        self.0.visit_map(WireMapAccess {
            inner: map,
            seen: HashSet::new(),
        })
    }
}

impl<'de, D: Deserializer<'de>> Deserializer<'de> for WireDeserializer<D> {
    type Error = CodecError;

    fn deserialize_any<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_any(SafeAnyVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_bool<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0.deserialize_bool(visitor).map_err(map_de_err)
    }

    fn deserialize_i8<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_i8(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_i16<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_i16(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_i32<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_i32(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_i64<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_i64(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_i128<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_i128(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_u8<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_u8(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_u16<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_u16(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_u32<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_u32(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_u64<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_u64(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_u128<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_u128(SafeIntVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_f32<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_f64(FiniteFloatVisitor {
                inner: visitor,
                is_f32: true,
            })
            .map_err(map_de_err)
    }

    fn deserialize_f64<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_f64(FiniteFloatVisitor {
                inner: visitor,
                is_f32: false,
            })
            .map_err(map_de_err)
    }

    fn deserialize_char<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0.deserialize_char(visitor).map_err(map_de_err)
    }

    fn deserialize_str<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0.deserialize_str(visitor).map_err(map_de_err)
    }

    fn deserialize_string<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0.deserialize_string(visitor).map_err(map_de_err)
    }

    fn deserialize_bytes<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_str(StrictBase64Visitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_byte_buf<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_str(StrictBase64Visitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_option<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_option(WireOptionVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_unit<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0.deserialize_unit(visitor).map_err(map_de_err)
    }

    fn deserialize_unit_struct<V: Visitor<'de>>(
        self,
        name: &'static str,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_unit_struct(name, visitor)
            .map_err(map_de_err)
    }

    fn deserialize_newtype_struct<V: Visitor<'de>>(
        self,
        name: &'static str,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_newtype_struct(name, WireNewtypeVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_seq<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_seq(WireSeqVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_tuple<V: Visitor<'de>>(
        self,
        len: usize,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_tuple(len, WireSeqVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_tuple_struct<V: Visitor<'de>>(
        self,
        name: &'static str,
        len: usize,
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_tuple_struct(name, len, WireSeqVisitor(visitor))
            .map_err(map_de_err)
    }

    fn deserialize_map<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_map(WireMapVisitor(visitor))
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
        self.0
            .deserialize_map(ClosedStructVisitor {
                struct_name: name,
                allowed_fields: fields,
                inner: visitor,
            })
            .map_err(map_de_err)
    }

    fn deserialize_enum<V: Visitor<'de>>(
        self,
        name: &'static str,
        variants: &'static [&'static str],
        visitor: V,
    ) -> Result<V::Value, CodecError> {
        self.0
            .deserialize_str(StringEnumVisitor {
                enum_name: name,
                allowed_variants: variants,
                inner: visitor,
            })
            .map_err(map_de_err)
    }

    fn deserialize_identifier<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0.deserialize_identifier(visitor).map_err(map_de_err)
    }

    fn deserialize_ignored_any<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value, CodecError> {
        self.0.deserialize_ignored_any(visitor).map_err(map_de_err)
    }
}

// ---------------------------------------------------------------------------
// Strict JSON object / Wire 2 envelope parsers
// ---------------------------------------------------------------------------

/// Parse a strict UTF-8 JSON object with no duplicate keys and no trailing
/// tokens into a map of raw JSON values.
fn decode_strict_raw_object(raw: &[u8]) -> Result<BTreeMap<String, Box<RawValue>>, String> {
    let text = std::str::from_utf8(raw).map_err(|_| "body must be valid UTF-8".to_string())?;
    let mut de = serde_json::Deserializer::from_str(text);
    struct RawObjectVisitor;
    impl<'de> Visitor<'de> for RawObjectVisitor {
        type Value = BTreeMap<String, Box<RawValue>>;

        fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.write_str("a JSON object")
        }

        fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self::Value, A::Error> {
            let mut out = BTreeMap::new();
            while let Some((k, v)) = map.next_entry::<String, Box<RawValue>>()? {
                if out.contains_key(&k) {
                    return Err(de::Error::custom(format!("duplicate JSON key {k:?}")));
                }
                out.insert(k, v);
            }
            Ok(out)
        }
    }
    let obj = de
        .deserialize_map(RawObjectVisitor)
        .map_err(|e| format!("invalid JSON object: {e}"))?;
    de.end()
        .map_err(|e| format!("unexpected trailing tokens after JSON object: {e}"))?;
    Ok(obj)
}

/// Error returned while validating a Wire 2 request envelope.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum EnvelopeError {
    BadRequest(String),
    BadArgument(String),
}

/// Validate a Wire 2 request body `{"args": {...}}` and return raw JSON values
/// keyed by parameter name.
pub fn decode_request_envelope(raw: &[u8]) -> Result<BTreeMap<String, Box<RawValue>>, EnvelopeError> {
    let mut top = decode_strict_raw_object(raw).map_err(EnvelopeError::BadRequest)?;
    if top.len() != 1 {
        return Err(EnvelopeError::BadRequest(
            r#"request envelope must contain only the "args" key"#.to_string(),
        ));
    }
    let Some(args_raw) = top.remove("args") else {
        return Err(EnvelopeError::BadRequest(
            r#"request envelope missing required "args" key"#.to_string(),
        ));
    };
    let args = decode_strict_raw_object(args_raw.get().as_bytes())
        .map_err(|e| EnvelopeError::BadRequest(format!(r#""args" must be a JSON object: {e}"#)))?;
    for (k, v) in &args {
        if let Err(e) = validate_raw_json_value(v.get()) {
            return Err(EnvelopeError::BadArgument(format!("argument {k:?}: {e}")));
        }
    }
    Ok(args)
}

fn validate_raw_json_value(raw: &str) -> Result<(), String> {
    let mut de = serde_json::Deserializer::from_str(raw);
    let _: Value = serde::Deserialize::deserialize(&mut de).map_err(|e| e.to_string())?;
    de.end().map_err(|e| e.to_string())?;
    Ok(())
}

/// Parsed HTTP `200` Wire 2 response envelope.
#[derive(Debug)]
pub enum ParsedOkEnvelope {
    ResultRaw(Box<RawValue>),
    LogicalError(RpcRemoteError),
}

/// Validate a strict HTTP `200` Wire 2 response envelope. Any violation
/// returns `Err(msg)` so the client maps it to `RpcError::Transport` (`200`).
pub fn parse_ok_response_envelope(raw: &[u8]) -> Result<ParsedOkEnvelope, String> {
    let mut top = decode_strict_raw_object(raw)?;
    let Some(ok_raw) = top.remove("ok") else {
        return Err(r#"200 response missing "ok" field"#.to_string());
    };
    let ok_trim = ok_raw.get().trim();
    match ok_trim {
        "true" => {
            if top.len() != 1 {
                return Err(r#"200 ok:true response must contain only "ok" and "result""#.to_string());
            }
            let Some(res_raw) = top.remove("result") else {
                return Err(r#"200 ok:true response missing "result" field"#.to_string());
            };
            validate_raw_json_value(res_raw.get())?;
            Ok(ParsedOkEnvelope::ResultRaw(res_raw))
        }
        "false" => {
            if top.len() != 1 {
                return Err(r#"200 ok:false response must contain only "ok" and "error""#.to_string());
            }
            let Some(err_raw) = top.remove("error") else {
                return Err(r#"200 ok:false response missing "error" field"#.to_string());
            };
            let rem = parse_strict_error_body(err_raw.get().as_bytes())?;
            Ok(ParsedOkEnvelope::LogicalError(rem))
        }
        _ => Err(r#"200 response "ok" field must be boolean true or false"#.to_string()),
    }
}

fn parse_strict_error_body(raw: &[u8]) -> Result<RpcRemoteError, String> {
    let mut fields = decode_strict_raw_object(raw).map_err(|e| format!("error field: {e}"))?;
    for k in fields.keys() {
        if k != "code" && k != "message" && k != "details" {
            return Err(format!("error object contains unknown field {k:?}"));
        }
    }
    let Some(code_raw) = fields.remove("code") else {
        return Err(r#"error object missing "code""#.to_string());
    };
    let code: String = serde_json::from_str(code_raw.get())
        .map_err(|_| r#"error.code must be a string"#.to_string())?;
    if code.is_empty() {
        return Err(r#"error.code must be a non-empty string"#.to_string());
    }

    let Some(msg_raw) = fields.remove("message") else {
        return Err(r#"error object missing "message""#.to_string());
    };
    let message: String = serde_json::from_str(msg_raw.get())
        .map_err(|_| r#"error.message must be a string"#.to_string())?;

    let details = match fields.remove("details") {
        Some(d_raw) => {
            let val: Value = serde_json::from_str(d_raw.get())
                .map_err(|e| format!("invalid error.details: {e}"))?;
            Some(val)
        }
        None => None,
    };

    Ok(RpcRemoteError {
        code,
        message,
        details,
    })
}

/// Best-effort strict Wire 2 error-envelope extraction for non-`200` HTTP
/// responses. Returns `Some((code, message))` when the body is a valid Wire 2
/// error envelope.
pub fn parse_error_envelope(raw: &[u8]) -> Option<(String, String)> {
    match parse_ok_response_envelope(raw) {
        Ok(ParsedOkEnvelope::LogicalError(rem)) => Some((rem.code, rem.message)),
        _ => None,
    }
}

/// Serialize a Wire 2 request envelope `{"args": {...}}` to JSON bytes.
pub fn encode_request_envelope(args: &Map<String, Value>) -> Result<Vec<u8>, CodecError> {
    let mut top = Map::with_capacity(1);
    top.insert("args".to_string(), Value::Object(args.clone()));
    serde_json::to_vec(&Value::Object(top)).map_err(|e| CodecError::InvalidValue(e.to_string()))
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
            Err(EnvelopeError::BadRequest(_))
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
