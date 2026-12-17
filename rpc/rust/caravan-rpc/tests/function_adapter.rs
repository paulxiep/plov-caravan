//! The function adapter under `lambda_http`, driven with Lambda Function URL
//! (payload 2.0) events, as the Python adapter's event tests are.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::sync::Arc;

use axum::Router;
use caravan_rpc::function::FunctionAdapter;
use caravan_rpc::{BuildError, RpcError, provide, wagon};
use serde_json::{Value, json};
use tower::ServiceExt;

#[wagon]
trait ValidateExtraction: Send + Sync {
    fn validate(&self, text: String) -> Result<bool, RpcError>;
}

struct Validator;

impl ValidateExtraction for Validator {
    fn validate(&self, text: String) -> Result<bool, RpcError> {
        Ok(!text.is_empty())
    }
}

const BODY: &str = r#"{"args":{"text":"x"}}"#;

/// A Function URL event; `iam` adds the caller identity AWS sets under `AWS_IAM`.
fn event(path: &str, interface: &str, method: &str, headers: Value, iam: bool) -> Value {
    let mut all = json!({
        "content-type": "application/json",
        "x-caravan-rpc-version": "2",
        "x-caravan-rpc-interface": interface,
        "host": "abc.lambda-url.us-east-1.on.aws",
    });
    all.as_object_mut()
        .unwrap()
        .extend(headers.as_object().unwrap().clone());
    let mut request_context = json!({
        "accountId": "anonymous",
        "apiId": "abc",
        "domainName": "abc.lambda-url.us-east-1.on.aws",
        "domainPrefix": "abc",
        "http": {
            "method": method,
            "path": path,
            "protocol": "HTTP/1.1",
            "sourceIp": "127.0.0.1",
            "userAgent": "test"
        },
        "requestId": "id",
        "routeKey": "$default",
        "stage": "$default",
        "time": "01/Jan/2026:00:00:00 +0000",
        "timeEpoch": 0
    });
    if iam {
        request_context["authorizer"] = json!({
            "iam": {
                "accessKey": "AKIAIOSFODNN7EXAMPLE",
                "accountId": "111122223333",
                "callerId": "AIDACKCEVSQ6C2EXAMPLE",
                "userArn": "arn:aws:iam::111122223333:user/caller",
                "userId": "AIDACKCEVSQ6C2EXAMPLE"
            }
        });
    }
    json!({
        "version": "2.0",
        "routeKey": "$default",
        "rawPath": path,
        "rawQueryString": "",
        "headers": all,
        "requestContext": request_context,
        "body": if method == "GET" { Value::Null } else { json!(BODY) },
        "isBase64Encoded": false
    })
}

fn rpc_event(interface: &str, headers: Value, iam: bool) -> Value {
    event(
        &format!("/_caravan/rpc/{interface}/validate"),
        interface,
        "POST",
        headers,
        iam,
    )
}

/// Serve one event through the handler's router, as `lambda_http` would.
async fn handle(router: &Router, event: &Value) -> (u16, String) {
    let request = lambda_http::request::from_str(&event.to_string()).expect("a Function URL event");
    let (parts, body) = request.into_parts();
    let path = parts.uri.path().to_owned();
    let request = axum::http::Request::from_parts(parts, axum::body::Body::from(body.to_vec()));
    let resp = router.clone().oneshot(request).await.unwrap();
    let status = resp.status().as_u16();
    let body = axum::body::to_bytes(resp.into_body(), usize::MAX).await.unwrap();
    let text = String::from_utf8(body.to_vec()).expect("UTF-8");
    if path.starts_with("/_caravan/rpc/") {
        support::answer(status, &body);
    }
    (status, text)
}

fn handler() -> Router {
    provide::<dyn ValidateExtraction>(Arc::new(Validator));
    FunctionAdapter::new()
        .interface::<dyn ValidateExtraction>()
        .build()
        .unwrap()
        .router()
}

/// `CARAVAN_RPC_AUTH` unset is `provider`: an event with an IAM identity is
/// served; the same event without `authorizer` answers 401, identically for
/// known and unknown interfaces. Run in a fresh process with no settings, so
/// the test's own environment cannot change it.
#[test]
fn auth_unset_admits_an_iam_identity_only() {
    if support::child("auth_unset_admits_an_iam_identity_only") {
        support::runtime().block_on(async {
            let router = handler();
            let served = handle(&router, &rpc_event("ValidateExtraction", json!({}), true)).await;
            assert_eq!(served, (200, r#"{"ok":true,"result":true}"#.into()));

            let known = handle(&router, &rpc_event("ValidateExtraction", json!({}), false)).await;
            let unknown = handle(&router, &rpc_event("Unknown", json!({}), false)).await;
            assert_eq!(known.0, 401);
            assert_eq!(known, unknown);
            assert!(known.1.contains("unauthenticated"));
            assert!(!known.1.contains("ValidateExtraction"));
        });
        return;
    }
    let out = support::spawn("auth_unset_admits_an_iam_identity_only", &[]);
    support::assert_exit(&out, 0);
}

/// Without an IAM identity in `authorizer`, `provider` answers 401. Run in a
/// fresh process with no settings.
#[test]
fn provider_rejects_events_without_an_iam_identity() {
    if support::child("provider_rejects_events_without_an_iam_identity") {
        support::runtime().block_on(async {
            let router = handler();
            for authorizer in [
                json!({}),
                json!({"iam": null}),
                json!({"iam": {}}),
                json!({"lambda": {"x": 1}}),
            ] {
                let mut ev = rpc_event("ValidateExtraction", json!({}), false);
                ev["requestContext"]["authorizer"] = authorizer.clone();
                assert_eq!(handle(&router, &ev).await.0, 401, "{authorizer}");
            }
        });
        return;
    }
    let out = support::spawn("provider_rejects_events_without_an_iam_identity", &[]);
    support::assert_exit(&out, 0);
}

#[test]
fn explicit_bearer_needs_its_token() {
    if support::child("explicit_bearer_needs_its_token") {
        support::runtime().block_on(async {
            let router = handler();
            // An IAM identity is not a bearer token.
            let no_token = handle(&router, &rpc_event("ValidateExtraction", json!({}), true)).await;
            assert_eq!(no_token.0, 401);
            let with_token = handle(
                &router,
                &rpc_event("ValidateExtraction", json!({"authorization": "Bearer tok"}), false),
            )
            .await;
            assert_eq!(with_token.0, 200);
        });
        return;
    }
    let out = support::spawn(
        "explicit_bearer_needs_its_token",
        &[
            ("CARAVAN_RPC_AUTH", "bearer"),
            ("CARAVAN_RPC_TOKEN_VALIDATE_EXTRACTION", "tok"),
        ],
    );
    support::assert_exit(&out, 0);
}

#[test]
fn explicit_none_is_honored() {
    if support::child("explicit_none_is_honored") {
        support::runtime().block_on(async {
            let router = handler();
            let open = handle(&router, &rpc_event("ValidateExtraction", json!({}), false)).await;
            assert_eq!(open.0, 200);
        });
        return;
    }
    let out = support::spawn("explicit_none_is_honored", &[("CARAVAN_RPC_AUTH", "none")]);
    support::assert_exit(&out, 0);
}

#[test]
fn explicit_bearer_without_a_token_is_refused() {
    if support::child("explicit_bearer_without_a_token_is_refused") {
        provide::<dyn ValidateExtraction>(Arc::new(Validator));
        let refusal = FunctionAdapter::new()
            .interface::<dyn ValidateExtraction>()
            .build()
            .unwrap_err()
            .refusal()
            .cloned()
            .expect("a start-up refusal");
        assert_eq!(
            refusal.line(),
            "caravan-rpc: refused: token-missing: ValidateExtraction"
        );
        return;
    }
    let out = support::spawn(
        "explicit_bearer_without_a_token_is_refused",
        &[("CARAVAN_RPC_AUTH", "bearer")],
    );
    support::assert_exit(&out, 0);
}

/// A start-up refusal comes back inside `BuildError::Refused` with its code,
/// names and line unchanged, and `?` into `Box<dyn Error>` prints the same.
#[test]
fn a_function_refusal_keeps_its_code_inside_the_build_error() {
    const TEST: &str = "a_function_refusal_keeps_its_code_inside_the_build_error";
    if support::child(TEST) {
        provide::<dyn ValidateExtraction>(Arc::new(Validator));
        let error = FunctionAdapter::new()
            .interface::<dyn ValidateExtraction>()
            .build()
            .unwrap_err();
        let BuildError::Refused(refusal) = &error else {
            panic!("expected a refusal, got {error:?}");
        };
        assert_eq!(refusal.code.as_str(), "token-missing");
        assert_eq!(refusal.names, vec!["ValidateExtraction".to_string()]);
        let line = "caravan-rpc: refused: token-missing: ValidateExtraction";
        assert_eq!(refusal.line(), line);
        assert_eq!(error.to_string(), line);
        assert_eq!(error.refusal(), Some(refusal));
        fn build() -> Result<(), Box<dyn std::error::Error>> {
            FunctionAdapter::new().interface::<dyn ValidateExtraction>().build()?;
            Ok(())
        }
        assert_eq!(build().unwrap_err().to_string(), line);
        assert_eq!(caravan_rpc::startup::__serving_now(), None, "nothing is served");
        return;
    }
    let out = support::spawn(TEST, &[("CARAVAN_RPC_AUTH", "bearer")]);
    support::assert_exit(&out, 0);
}

/// A function never binds: listen settings are not read; the role is.
#[test]
fn listen_settings_are_ignored_and_the_role_is_read() {
    if support::child("listen_settings_are_ignored_and_the_role_is_read") {
        support::runtime().block_on(async {
            provide::<dyn ValidateExtraction>(Arc::new(Validator));
            let handler = FunctionAdapter::new().build().unwrap();
            assert_eq!(handler.served(), ["ValidateExtraction".to_string()]);
            let health = event("/_caravan/health", "", "GET", json!({}), false);
            assert_eq!(handle(&handler.router(), &health).await, (200, r#"{"ok":true}"#.into()));
        });
        return;
    }
    let out = support::spawn(
        "listen_settings_are_ignored_and_the_role_is_read",
        &[
            ("CARAVAN_RPC_ROLE", "peer-ValidateExtraction"),
            ("PORT", "not-a-port"),
            ("CARAVAN_RPC_BIND_ADDR", "nowhere"),
        ],
    );
    support::assert_exit(&out, 0);
}

/// `provider` belongs to the function adapter; on a listener it is refused.
#[test]
fn provider_on_a_listener_is_refused() {
    if support::child("provider_on_a_listener_is_refused") {
        provide::<dyn ValidateExtraction>(Arc::new(Validator));
        support::runtime()
            .block_on(
                caravan_rpc::Serve::new()
                    .interface::<dyn ValidateExtraction>()
                    .port(0)
                    .run(),
            )
            .unwrap();
        unreachable!("a refusal exits");
    }
    let out = support::spawn(
        "provider_on_a_listener_is_refused",
        &[("CARAVAN_RPC_AUTH", "provider")],
    );
    support::assert_exit(&out, 2);
    assert_eq!(
        support::refusal_lines(&out),
        ["caravan-rpc: refused: auth-provider-on-http: CARAVAN_RPC_AUTH"]
    );
}
