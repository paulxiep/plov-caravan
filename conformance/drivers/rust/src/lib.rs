//! Reference `Conformance` interface and implementation backed by `caravan-rpc`.

use std::collections::BTreeMap;
use std::time::Duration;

use async_trait::async_trait;
use serde::{Deserialize, Serialize};
use serde_json::json;

use caravan_rpc::{
    Bytes, ClientError, ClientOptions, RpcError, RpcRemoteError, client_with, current_trace_context,
    wagon,
};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Mode {
    Fast,
    Safe,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct EchoScalars {
    pub s: String,
    pub n: i64,
    pub f: f64,
    pub flag: bool,
    pub maybe: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EchoOptional {
    pub req: String,
    pub label: String,
    pub tag: Option<String>,
    pub count: i64,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct BinaryRecord {
    pub name: String,
    pub payload: Bytes,
    #[serde(default)]
    pub note: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EchoCollections {
    pub items: Vec<String>,
    pub counts: BTreeMap<String, i64>,
    pub mode: Mode,
    pub record: BinaryRecord,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ForwardedTrace {
    pub traceparent: String,
    pub tracestate: String,
    pub text: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct TraceReport {
    pub traceparent: String,
    pub tracestate: String,
    pub forwarded: Option<ForwardedTrace>,
}

#[wagon]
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
    ) -> Result<String, RpcError>;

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

/// A client the caller checks refused, as the error a method returns.
pub fn client_error(e: ClientError) -> RpcError {
    RpcError::Remote(RpcRemoteError::new("ClientError", e.to_string()))
}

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

    async fn fail_logical(
        &self,
        code: String,
        message: String,
        with_details: bool,
    ) -> Result<String, RpcError> {
        if with_details {
            Err(RpcError::Remote(RpcRemoteError::with_details(
                code,
                message,
                json!({
                    "field": "amount",
                    "retryable": false,
                }),
            )))
        } else {
            Err(RpcError::Remote(RpcRemoteError::new(code, message)))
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
            // The second hop: a wire client with an explicit address, after
            // the caller checks; the trace context goes with it.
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
