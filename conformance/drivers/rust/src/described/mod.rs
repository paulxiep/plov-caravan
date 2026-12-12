//! The `Conformance` interface at `1.2.0`, described, with its Rust
//! implementation.
//!
//! The trait names the kit's published description,
//! `conformance/testdata/descriptions/conformance-1.2.0.interface.json`, by a
//! path relative to this file, so every build compares this code with the
//! published bytes and fails if they differ. The wagon is served and called as
//! `Conformance@1.2.0`.
//!
//! The wire behavior is that of the undescribed fixture (`../lib.rs`) apart
//! from what the description states: `TraceReport.forwarded` is required and
//! may be null, `BinaryRecord.note` may be left out, and `fail_logical`
//! answers `CardDeclined` and `LimitExceeded` as declared errors when their
//! details agree with the declaration. Any other answer it is asked for, any
//! code included, goes out through the error enum's catch-all, as the
//! undescribed fixture sends every code.
//!
//! The binaries that serve or call the described interface include this
//! module with `#[path]`; the undescribed binaries never link it, so each
//! binary holds exactly one wagon named `Conformance`.

use std::collections::BTreeMap;
use std::time::Duration;

use async_trait::async_trait;
use serde::{Deserialize, Serialize};
use serde_json::json;

use caravan_rpc::{
    Bytes, ClientError, ClientOptions, RpcError, RpcRemoteError, WagonError, WireShape,
    client_with, current_trace_context, wagon,
};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "lowercase")]
pub enum Mode {
    Fast,
    Safe,
}

/// `maybe` is required and may be null: present on the wire, as a string or
/// `null`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct EchoScalars {
    pub s: String,
    pub n: i64,
    pub f: f64,
    pub flag: bool,
    pub maybe: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, WireShape)]
pub struct EchoOptional {
    pub req: String,
    pub label: String,
    pub tag: Option<String>,
    pub count: i64,
}

/// `note` may be left out: absent and `null` are the same.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, WireShape)]
pub struct BinaryRecord {
    pub name: String,
    pub payload: Bytes,
    #[serde(default)]
    pub note: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, WireShape)]
pub struct EchoCollections {
    pub items: Vec<String>,
    pub counts: BTreeMap<String, i64>,
    pub mode: Mode,
    pub record: BinaryRecord,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, WireShape)]
pub struct ForwardedTrace {
    pub traceparent: String,
    pub tracestate: String,
    pub text: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, WireShape)]
pub struct TraceReport {
    pub traceparent: String,
    pub tracestate: String,
    pub forwarded: Option<ForwardedTrace>,
}

/// What `CardDeclined` carries as details.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, WireShape)]
pub struct CardDeclinedDetails {
    pub field: String,
    pub retryable: bool,
}

/// The errors `fail_logical` declares, and the catch-all for every other
/// answer: an undeclared code, a declared code whose details do not fit the
/// declaration, or an error that is not a remote one.
#[derive(Debug, WagonError)]
pub enum FailLogicalError {
    CardDeclined {
        message: String,
        details: CardDeclinedDetails,
    },
    LimitExceeded {
        message: String,
    },
    Undeclared(RpcError),
}

#[wagon(description = "../../../../testdata/descriptions/conformance-1.2.0.interface.json")]
#[async_trait]
pub trait Conformance: Send + Sync {
    async fn ping(&self) -> Result<(), RpcError>;

    async fn echo_scalars(
        &self,
        s: String,
        n: i64,
        f: f64,
        flag: bool,
        maybe: Option<String>,
    ) -> Result<EchoScalars, RpcError>;

    async fn echo_optional(
        &self,
        req: String,
        #[default = "default".to_string()] label: String,
        #[default = None] tag: Option<String>,
        #[default = 7] count: i64,
    ) -> Result<EchoOptional, RpcError>;

    async fn echo_bytes(&self, data: Vec<u8>) -> Result<Vec<u8>, RpcError>;

    async fn echo_collections(
        &self,
        items: Vec<String>,
        counts: BTreeMap<String, i64>,
        mode: Mode,
        record: BinaryRecord,
    ) -> Result<EchoCollections, RpcError>;

    async fn fail_logical(
        &self,
        code: String,
        message: String,
        #[default = false] with_details: bool,
    ) -> Result<String, FailLogicalError>;

    async fn async_echo(
        &self,
        text: String,
        #[default = 0] delay_ms: i64,
    ) -> Result<String, RpcError>;

    async fn echo_trace(
        &self,
        #[default = false] forward: bool,
        #[default = String::new()] text: String,
    ) -> Result<TraceReport, RpcError>;
}

/// The details `fail_logical` answers when `with_details` is true.
pub fn fixture_details() -> CardDeclinedDetails {
    CardDeclinedDetails {
        field: "amount".to_string(),
        retryable: false,
    }
}

/// A client the caller checks refused, as the error a method returns.
fn client_error(e: ClientError) -> RpcError {
    RpcError::Remote(RpcRemoteError::new("ClientError", e.to_string()))
}

/// The Rust implementation of the described `Conformance`.
pub struct ConformanceImpl {
    downstream_url: Option<String>,
    shared_token: Option<String>,
}

impl ConformanceImpl {
    pub fn new(downstream_url: Option<String>, shared_token: Option<String>) -> Self {
        Self {
            downstream_url: downstream_url.filter(|s| !s.is_empty()),
            shared_token: shared_token.filter(|s| !s.is_empty()),
        }
    }
}

#[async_trait]
impl Conformance for ConformanceImpl {
    async fn ping(&self) -> Result<(), RpcError> {
        Ok(())
    }

    async fn echo_scalars(
        &self,
        s: String,
        n: i64,
        f: f64,
        flag: bool,
        maybe: Option<String>,
    ) -> Result<EchoScalars, RpcError> {
        Ok(EchoScalars {
            s,
            n,
            f,
            flag,
            maybe,
        })
    }

    async fn echo_optional(
        &self,
        req: String,
        label: String,
        tag: Option<String>,
        count: i64,
    ) -> Result<EchoOptional, RpcError> {
        Ok(EchoOptional {
            req,
            label,
            tag,
            count,
        })
    }

    async fn echo_bytes(&self, data: Vec<u8>) -> Result<Vec<u8>, RpcError> {
        Ok(data)
    }

    async fn echo_collections(
        &self,
        items: Vec<String>,
        counts: BTreeMap<String, i64>,
        mode: Mode,
        record: BinaryRecord,
    ) -> Result<EchoCollections, RpcError> {
        Ok(EchoCollections {
            items,
            counts,
            mode,
            record,
        })
    }

    /// Answers with the code and message the caller gives, unchanged.
    /// `CardDeclined` with details and `LimitExceeded` without them are the
    /// declared errors; everything else, `CardDeclined` without details,
    /// `LimitExceeded` with details and any other code, goes through the
    /// catch-all as a remote error with exactly that code, message and details.
    async fn fail_logical(
        &self,
        code: String,
        message: String,
        with_details: bool,
    ) -> Result<String, FailLogicalError> {
        match (code.as_str(), with_details) {
            ("CardDeclined", true) => Err(FailLogicalError::CardDeclined {
                message,
                details: fixture_details(),
            }),
            ("LimitExceeded", false) => Err(FailLogicalError::LimitExceeded { message }),
            (_, true) => Err(FailLogicalError::Undeclared(RpcError::Remote(
                RpcRemoteError::with_details(
                    code,
                    message,
                    json!({
                        "field": "amount",
                        "retryable": false,
                    }),
                ),
            ))),
            (_, false) => Err(FailLogicalError::Undeclared(RpcError::Remote(
                RpcRemoteError::new(code, message),
            ))),
        }
    }

    async fn async_echo(&self, text: String, delay_ms: i64) -> Result<String, RpcError> {
        if delay_ms < 0 {
            return Err(RpcError::Remote(RpcRemoteError::new(
                "ValueError",
                "delay_ms must be non-negative",
            )));
        }
        if delay_ms > 0 {
            tokio::time::sleep(Duration::from_millis(delay_ms as u64)).await;
        }
        Ok(text)
    }

    async fn echo_trace(&self, forward: bool, text: String) -> Result<TraceReport, RpcError> {
        let tc = current_trace_context();
        let forwarded = if forward {
            let Some(ref url) = self.downstream_url else {
                return Err(RpcError::Remote(RpcRemoteError::new(
                    "RuntimeError",
                    "downstream peer not configured",
                )));
            };
            // The second hop: the described wire client, which sends this
            // provider's identity, `Conformance@1.2.0`, with the trace context.
            let mut options = ClientOptions::new().url(url.clone());
            if let Some(token) = &self.shared_token {
                options = options.token(token.clone());
            }
            let downstream = client_with::<ConformanceHttpClient>(options).map_err(client_error)?;
            let sub = downstream
                .echo_trace_call()
                .forward(false)
                .text(text.clone())
                .send()
                .await?;
            Some(ForwardedTrace {
                traceparent: sub.traceparent,
                tracestate: sub.tracestate,
                text,
            })
        } else {
            None
        };

        Ok(TraceReport {
            traceparent: tc.traceparent,
            tracestate: tc.tracestate,
            forwarded,
        })
    }
}
