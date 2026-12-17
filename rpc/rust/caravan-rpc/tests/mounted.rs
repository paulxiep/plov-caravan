//! Mounted routes (spec §10): the wire routes nest in a host axum router that
//! keeps its own ordinary route and its own fallback.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::sync::Arc;

use axum::Router;
use axum::body::Body;
use axum::http::{Request, StatusCode};
use axum::routing::get;
use caravan_rpc::mount::Mount;
use caravan_rpc::{BuildError, RpcError, client, provide, wagon};
use tower::ServiceExt;

#[wagon]
trait Billing: Send + Sync {
    fn charge(&self, cents: i64) -> Result<String, RpcError>;
}

struct Local;

impl Billing for Local {
    fn charge(&self, cents: i64) -> Result<String, RpcError> {
        Ok(format!("charged {cents}"))
    }
}

/// The host application: its own route, its own fallback, then the wire routes.
fn host(wire: Router) -> Router {
    Router::new()
        .route("/", get(|| async { "home" }))
        .fallback(|| async { (StatusCode::IM_A_TEAPOT, "host fallback") })
        .merge(wire)
}

async fn send(app: &Router, req: Request<Body>) -> (u16, String) {
    let path = req.uri().path().to_owned();
    let resp = app.clone().oneshot(req).await.unwrap();
    let status = resp.status().as_u16();
    let body = axum::body::to_bytes(resp.into_body(), usize::MAX).await.unwrap();
    // All the SDK answers is an envelope, but for a health check that passes.
    if path.contains("/_caravan/") && (status != 200 || path.contains("/rpc/")) {
        support::answer(status, &body);
    }
    (status, String::from_utf8(body.to_vec()).expect("UTF-8"))
}

fn get_req(path: &str) -> Request<Body> {
    Request::get(path).body(Body::empty()).unwrap()
}

fn charge(path: &str, auth: &[&str]) -> Request<Body> {
    let mut b = Request::post(path)
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "Billing")
        .header("Content-Type", "application/json");
    for a in auth {
        b = b.header("Authorization", *a);
    }
    b.body(Body::from(r#"{"args":{"cents":5}}"#)).unwrap()
}

#[test]
fn host_fallback_and_route_answer_beside_the_wire_routes() {
    if support::child("host_fallback_and_route_answer_beside_the_wire_routes") {
        support::runtime().block_on(async {
            provide::<dyn Billing>(Arc::new(Local));
            let mounted = Mount::new().interface::<dyn Billing>().build().unwrap();
            assert_eq!(mounted.served(), ["Billing".to_string()]);
            let app = host(mounted.routes());

            assert_eq!(send(&app, get_req("/")).await, (200, "home".into()));
            assert_eq!(send(&app, get_req("/elsewhere")).await, (418, "host fallback".into()));
            assert_eq!(send(&app, get_req("/_caravan/health")).await, (200, r#"{"ok":true}"#.into()));
            assert_eq!(
                send(&app, charge("/_caravan/rpc/Billing/charge", &["Bearer s"])).await,
                (200, r#"{"ok":true,"result":"charged 5"}"#.into())
            );
            // Every /_caravan/ path is the wire core's, not the host's fallback.
            let (status, body) = send(&app, get_req("/_caravan/elsewhere")).await;
            assert_eq!(status, 404);
            assert!(body.contains("unknown-interface"), "{body}");
            let (status, _) = send(&app, charge("/_caravan/rpc/Billing/charge/extra", &["Bearer s"])).await;
            assert_eq!(status, 404);

            // Fail-closed bearer; a repeated Authorization gets the same 401.
            let missing = send(&app, charge("/_caravan/rpc/Billing/charge", &[])).await;
            let repeated = send(&app, charge("/_caravan/rpc/Billing/charge", &["Bearer s", "Bearer s"])).await;
            let unknown = send(&app, charge("/_caravan/rpc/Unknown/charge", &["Bearer wrong"])).await;
            assert_eq!(missing.0, 401);
            assert_eq!(missing, repeated);
            assert_eq!(missing, unknown);

            // Repeated Content-Length values must agree.
            let mut conflicting = charge("/_caravan/rpc/Billing/charge", &["Bearer s"]);
            conflicting.headers_mut().append("Content-Length", "19".parse().unwrap());
            conflicting.headers_mut().append("Content-Length", "20".parse().unwrap());
            let (status, body) = send(&app, conflicting).await;
            assert_eq!(status, 400);
            assert!(body.contains("bad-request"), "{body}");
            // Repeated values that agree are accepted.
            let mut agreeing = charge("/_caravan/rpc/Billing/charge", &["Bearer s"]);
            agreeing.headers_mut().append("Content-Length", "20".parse().unwrap());
            agreeing.headers_mut().append("Content-Length", "20".parse().unwrap());
            assert_eq!(
                send(&app, agreeing).await,
                (200, r#"{"ok":true,"result":"charged 5"}"#.into())
            );

            // The host's drain request: wire routes 503, the host's routes untouched;
            // only the host clears it.
            let handle = mounted.handle();
            handle.set_draining(true);
            assert_eq!(send(&app, get_req("/_caravan/health")).await.0, 503);
            assert_eq!(send(&app, charge("/_caravan/rpc/Billing/charge", &["Bearer s"])).await.0, 503);
            assert_eq!(send(&app, charge("/_caravan/rpc/Billing/charge", &["Bearer x"])).await.0, 401);
            assert_eq!(send(&app, get_req("/")).await, (200, "home".into()));
            assert_eq!(send(&app, get_req("/elsewhere")).await.0, 418);
            handle.set_draining(false);
            assert_eq!(send(&app, get_req("/_caravan/health")).await.0, 200);

            // Nested below a path, the wire routes sit below it.
            let nested = Router::new()
                .route("/", get(|| async { "root" }))
                .nest("/api", host(mounted.routes()));
            assert_eq!(send(&nested, get_req("/api/_caravan/health")).await.0, 200);
            assert_eq!(send(&nested, get_req("/api")).await, (200, "home".into()));
            assert_eq!(send(&nested, get_req("/")).await, (200, "root".into()));
        });
        return;
    }
    let out = support::spawn(
        "host_fallback_and_route_answer_beside_the_wire_routes",
        &[("CARAVAN_RPC_SHARED_SECRET", "s"), ("PORT", "not-a-port")],
    );
    support::assert_exit(&out, 0);
}

/// One owner per live mount, released when the mount is discarded (no explicit
/// stop); a handle the application kept does not keep it alive.
#[test]
fn a_mount_owns_its_interfaces_until_discarded() {
    if support::child("a_mount_owns_its_interfaces_until_discarded") {
        support::runtime().block_on(async {
            provide::<dyn Billing>(Arc::new(Local));
            let saved = client::<dyn Billing>();
            assert!(matches!(saved.charge(1), Err(RpcError::Transport(_))));

            let mounted = Mount::new().interface::<dyn Billing>().build().unwrap();
            let app = host(mounted.routes());
            let handle = mounted.handle();
            assert_eq!(saved.charge(1).unwrap(), "charged 1");
            drop(mounted);
            // The host router still holds the routes: still owned.
            assert_eq!(saved.charge(2).unwrap(), "charged 2");
            drop(app);
            assert!(matches!(saved.charge(3), Err(RpcError::Transport(_))));
            assert!(handle.is_ready());
            assert_eq!(caravan_rpc::startup::__serving_now(), Some(vec![]));
        });
        return;
    }
    let out = support::spawn(
        "a_mount_owns_its_interfaces_until_discarded",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_PEER_BILLING", "http://127.0.0.1:9"),
        ],
    );
    support::assert_exit(&out, 0);
}

/// Mounting runs the serving checks and returns a refusal instead of exiting.
#[test]
fn mounting_is_fail_closed() {
    if support::child("mounting_is_fail_closed") {
        provide::<dyn Billing>(Arc::new(Local));
        let refusal = Mount::new()
            .interface::<dyn Billing>()
            .build()
            .unwrap_err()
            .refusal()
            .cloned()
            .expect("a start-up refusal");
        assert_eq!(refusal.line(), "caravan-rpc: refused: token-missing: Billing");
        return;
    }
    let out = support::spawn("mounting_is_fail_closed", &[]);
    support::assert_exit(&out, 0);
}

/// A start-up refusal comes back inside `BuildError::Refused` with its code,
/// names and line unchanged, and `?` into `Box<dyn Error>` prints the same.
#[test]
fn a_mount_refusal_keeps_its_code_inside_the_build_error() {
    const TEST: &str = "a_mount_refusal_keeps_its_code_inside_the_build_error";
    if support::child(TEST) {
        provide::<dyn Billing>(Arc::new(Local));
        let error = Mount::new().interface::<dyn Billing>().build().unwrap_err();
        let BuildError::Refused(refusal) = &error else {
            panic!("expected a refusal, got {error:?}");
        };
        assert_eq!(refusal.code.as_str(), "token-missing");
        assert_eq!(refusal.names, vec!["Billing".to_string()]);
        let line = "caravan-rpc: refused: token-missing: Billing";
        assert_eq!(refusal.line(), line);
        assert_eq!(error.to_string(), line);
        assert_eq!(error.refusal(), Some(refusal));
        assert_eq!(BuildError::from(refusal.clone()), error);
        fn mount() -> Result<(), Box<dyn std::error::Error>> {
            Mount::new().interface::<dyn Billing>().build()?;
            Ok(())
        }
        assert_eq!(mount().unwrap_err().to_string(), line);
        assert_eq!(caravan_rpc::startup::__serving_now(), None, "nothing is served");
        return;
    }
    let out = support::spawn(TEST, &[]);
    support::assert_exit(&out, 0);
}
