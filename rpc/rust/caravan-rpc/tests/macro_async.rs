//! Verify the proc-macro's async-trait path on Wire 2, including structured
//! `WireError` details, plain `Display` errors, and `#[default = ...]`
//! optional parameters.

#![cfg(all(feature = "client", feature = "server"))]

#[macro_use]
mod support;

use std::sync::Arc;

use async_trait::async_trait;
use serde_json::json;
use thiserror::Error;

use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, RpcRemoteError, WireError, client_with, provide, wagon};

#[derive(Debug, Clone, PartialEq, Error)]
pub enum DemoLlmError {
    #[error("prompt was empty")]
    Empty,
    #[error("rate limited")]
    RateLimited,
    #[error(transparent)]
    Rpc(#[from] RpcError),
}

impl WireError for DemoLlmError {
    fn wire_code(&self) -> String {
        match self {
            DemoLlmError::Empty => "EmptyPrompt".to_string(),
            DemoLlmError::RateLimited => "RateLimited".to_string(),
            DemoLlmError::Rpc(e) => e.wire_code(),
        }
    }

    fn wire_message(&self) -> String {
        self.to_string()
    }

    fn wire_details(&self) -> Option<serde_json::Value> {
        match self {
            DemoLlmError::RateLimited => Some(json!({"retry_after_ms": 500})),
            _ => None,
        }
    }
}

#[wagon]
#[async_trait]
pub trait DemoLlmClient: Send + Sync {
    async fn generate(
        &self,
        prompt: &str,
        #[default = "default-model".to_string()] model: String,
    ) -> Result<String, DemoLlmError>;
    async fn classify(
        &self,
        #[default = "world"] name: &str,
        r#type: String,
    ) -> Result<String, DemoLlmError>;
}

struct EchoLlm;

#[async_trait]
impl DemoLlmClient for EchoLlm {
    async fn generate(&self, prompt: &str, model: String) -> Result<String, DemoLlmError> {
        if prompt.is_empty() {
            return Err(DemoLlmError::Empty);
        }
        if prompt == "limit" {
            return Err(DemoLlmError::RateLimited);
        }
        Ok(format!("{model}: {prompt}"))
    }

    async fn classify(&self, name: &str, r#type: String) -> Result<String, DemoLlmError> {
        Ok(format!("{}:{name}", r#type))
    }
}

async fn spawn_server(impl_arc: Arc<dyn DemoLlmClient>) -> u16 {
    provide::<dyn DemoLlmClient>(impl_arc);
    let mounted = Mount::new().interface::<dyn DemoLlmClient>().build().unwrap();
    support::serve_routes(mounted.routes()).await
}

#[test]
fn async_trait_generate_roundtrip_and_optional_default() {
    in_child!("async_trait_generate_roundtrip_and_optional_default", &[("CARAVAN_RPC_AUTH", "none")], async_trait_generate_roundtrip_and_optional_default_body())
}

async fn async_trait_generate_roundtrip_and_optional_default_body() {
    let server_impl: Arc<dyn DemoLlmClient> = Arc::new(EchoLlm);
    let port = spawn_server(server_impl).await;
    let base_url = format!("http://127.0.0.1:{port}");

    let client = client_with::<DemoLlmClientHttpClient>(ClientOptions::new().url(base_url)).unwrap();
    assert_eq!(
        client.generate("hi", "fast".into()).await,
        Ok("fast: hi".to_string())
    );
    // Omitting `model` via generated call builder applies server default.
    assert_eq!(
        client.generate_call("hi").send().await,
        Ok("default-model: hi".to_string())
    );
    // Async borrowed `&str` natural default and raw identifier `r#type`.
    assert_eq!(
        client.classify_call("kind".into()).send().await,
        Ok("kind:world".to_string())
    );
    assert_eq!(
        client.classify("alice", "kind".into()).await,
        Ok("kind:alice".to_string())
    );
}

#[test]
fn async_trait_structured_wire_error_and_details() {
    in_child!("async_trait_structured_wire_error_and_details", &[("CARAVAN_RPC_AUTH", "none")], async_trait_structured_wire_error_and_details_body())
}

async fn async_trait_structured_wire_error_and_details_body() {
    let server_impl: Arc<dyn DemoLlmClient> = Arc::new(EchoLlm);
    let port = spawn_server(server_impl).await;
    let base_url = format!("http://127.0.0.1:{port}");

    let client = client_with::<DemoLlmClientHttpClient>(ClientOptions::new().url(base_url)).unwrap();

    let err_empty = client.generate("", "m".into()).await.unwrap_err();
    assert_eq!(
        err_empty,
        DemoLlmError::Rpc(RpcError::Remote(RpcRemoteError::new(
            "EmptyPrompt",
            "prompt was empty"
        )))
    );

    let err_rate = client.generate("limit", "m".into()).await.unwrap_err();
    assert_eq!(
        err_rate,
        DemoLlmError::Rpc(RpcError::Remote(RpcRemoteError::with_details(
            "RateLimited",
            "rate limited",
            json!({"retry_after_ms": 500})
        )))
    );
}
