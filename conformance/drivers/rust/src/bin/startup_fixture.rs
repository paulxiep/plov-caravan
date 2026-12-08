//! Rust start-up fixture: speaks the process-driver protocol
//! (`conformance/startup-driver.md`).
//!
//! Invocation:
//!
//! ```text
//! conformance-rust-startup --entry run|serve|cli [args...]
//! ```
//!
//! * `run`: `caravan_rpc::Runner::run(main)`; the role setting decides.
//! * `serve`: `caravan_rpc::Serve` for `Conformance` in code, with no port.
//! * `cli`: the emitted serve command's argument shape
//!   (`--interface … --impl … --port …`). The Rust SDK has no separate serve
//!   command: a Rust process serves through `run` or `Serve`, so this entry
//!   provides the implementation `--impl` names (the vectors write it as
//!   `{impl}`; this fixture's reference is `FixtureConformance`) and serves
//!   `--interface` in code with the explicit `--port` (and `--host`,
//!   `--max-body-bytes` when given).
//!
//! The same source runs `main` in process in one launch and serves in another.
//! Events go to standard output as JSON lines; controls arrive on standard
//! input as lines. The fixture adds no route and changes no SDK behavior: it
//! only holds the SDK's before-ready hook, `main` and one wagon call until
//! released.

use std::collections::BTreeMap;
use std::io::{BufRead, Write};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, LazyLock, Mutex};

use async_trait::async_trait;
use serde_json::{Value, json};
use tokio::sync::{mpsc, watch};

use caravan_conformance_rust::{
    BinaryRecord, Conformance, ConformanceImpl, EchoCollections, EchoOptional, EchoScalars, Mode,
    TraceReport,
};
use caravan_rpc::{RpcError, Runner, Serve, ServingHandle, client, provide, wagon};

const HELD_TEXT: &str = "held";
/// What `{impl}` in a cli case's args stands for in this SDK.
const IMPL_REF: &str = "FixtureConformance";

static OUT: Mutex<()> = Mutex::new(());
static READY_RELEASED: LazyLock<watch::Sender<bool>> = LazyLock::new(|| watch::channel(false).0);
static HELD_RELEASED: LazyLock<watch::Sender<bool>> = LazyLock::new(|| watch::channel(false).0);
type MainControls = (mpsc::UnboundedSender<String>, Mutex<Option<mpsc::UnboundedReceiver<String>>>);
static MAIN_CONTROLS: LazyLock<MainControls> = LazyLock::new(|| {
    let (tx, rx) = mpsc::unbounded_channel();
    (tx, Mutex::new(Some(rx)))
});
/// Set when `main`'s own call reached the implementation in its own task.
static CALLED_IN_MAIN: AtomicBool = AtomicBool::new(false);

tokio::task_local! {
    static IN_MAIN: ();
}

fn emit(event: &str, fields: Value) {
    let mut obj = serde_json::Map::new();
    obj.insert("event".into(), json!(event));
    if let Value::Object(more) = fields {
        obj.extend(more);
    }
    let _guard = OUT.lock().unwrap_or_else(|p| p.into_inner());
    let mut out = std::io::stdout().lock();
    let _ = writeln!(out, "{}", Value::Object(obj));
    let _ = out.flush();
}

fn read_controls() {
    let stdin = std::io::stdin();
    for line in stdin.lock().lines() {
        let Ok(line) = line else {
            return;
        };
        match line.trim() {
            "release-ready" => {
                READY_RELEASED.send_replace(true);
            }
            "release-held" => {
                HELD_RELEASED.send_replace(true);
            }
            control @ ("main-return" | "main-raise") => {
                let _ = MAIN_CONTROLS.0.send(control.to_string());
            }
            "" => {}
            other => emit("unknown-control", json!({"control": other})),
        }
    }
}

async fn released(flag: &watch::Sender<bool>) {
    let mut rx = flag.subscribe();
    let _ = rx.wait_for(|v| *v).await;
}

/// The reference implementation, with one call the driver can hold.
struct FixtureConformance(ConformanceImpl);

#[async_trait]
impl Conformance for FixtureConformance {
    async fn ping(&self) -> Result<(), RpcError> {
        self.0.ping().await
    }

    async fn echo_scalars(
        &self,
        s: String,
        n: i64,
        f: f64,
        flag: bool,
        maybe: Option<String>,
    ) -> Result<EchoScalars, RpcError> {
        self.0.echo_scalars(s, n, f, flag, maybe).await
    }

    async fn echo_optional(
        &self,
        req: String,
        label: String,
        tag: Option<String>,
        count: i64,
    ) -> Result<EchoOptional, RpcError> {
        self.0.echo_optional(req, label, tag, count).await
    }

    async fn echo_bytes(&self, data: Vec<u8>) -> Result<Vec<u8>, RpcError> {
        // Records where the call ran: main's own task means it stayed in process.
        if IN_MAIN.try_with(|_| ()).is_ok() {
            CALLED_IN_MAIN.store(true, Ordering::SeqCst);
        }
        self.0.echo_bytes(data).await
    }

    async fn echo_collections(
        &self,
        items: Vec<String>,
        counts: BTreeMap<String, i64>,
        mode: Mode,
        record: BinaryRecord,
    ) -> Result<EchoCollections, RpcError> {
        self.0.echo_collections(items, counts, mode, record).await
    }

    async fn fail_logical(
        &self,
        code: String,
        message: String,
        with_details: bool,
    ) -> Result<String, RpcError> {
        self.0.fail_logical(code, message, with_details).await
    }

    async fn async_echo(&self, text: String, delay_ms: i64) -> Result<String, RpcError> {
        if text == HELD_TEXT {
            emit("call-entered", json!({"method": "async_echo"}));
            released(&HELD_RELEASED).await;
            return Ok(text);
        }
        self.0.async_echo(text, delay_ms).await
    }

    async fn echo_trace(&self, forward: bool, text: String) -> Result<TraceReport, RpcError> {
        self.0.echo_trace(forward, text).await
    }
}

/// A wagon marked local: settings that split it are a refusal.
#[wagon(local)]
#[allow(dead_code)]
trait LocalLedger: Send + Sync {
    fn balance(&self, account: &str) -> i64;
}

struct LocalLedgerImpl;

impl LocalLedger for LocalLedgerImpl {
    fn balance(&self, _account: &str) -> i64 {
        0
    }
}

/// A wagon this fixture declares and never provides.
#[wagon]
#[allow(dead_code)]
trait Unprovided: Send + Sync {
    fn anything(&self) -> Result<(), RpcError>;
}

fn fixture_impl() -> Arc<dyn Conformance> {
    Arc::new(FixtureConformance(ConformanceImpl::new(None, None)))
}

async fn before_ready(handle: ServingHandle) {
    let (host, port) = handle.address();
    emit("listening", json!({"address": format!("{host}:{port}"), "port": port}));
    released(&READY_RELEASED).await;
}

async fn fixture_main() -> Result<(), String> {
    emit("main-entered", json!({}));
    let conformance = client::<dyn Conformance>();
    let result = IN_MAIN
        .scope((), conformance.echo_bytes(b"pong".to_vec()))
        .await
        .map_err(|e| format!("main's call failed: {e}"))?;
    let mode = if CALLED_IN_MAIN.swap(false, Ordering::SeqCst) {
        "local"
    } else {
        "wire"
    };
    emit(
        "main-called",
        json!({"mode": mode, "result": String::from_utf8_lossy(&result)}),
    );
    let receiver = MAIN_CONTROLS.1.lock().unwrap_or_else(|p| p.into_inner()).take();
    let Some(mut receiver) = receiver else {
        return Err("main ran twice".to_string());
    };
    loop {
        match receiver.recv().await.as_deref() {
            Some("main-return") => return Ok(()),
            Some(_) => return Err("main raised as the driver asked".to_string()),
            None => std::future::pending::<()>().await,
        }
    }
}

fn usage() -> ! {
    eprintln!(
        "usage: conformance-rust-startup --entry run|serve|cli [--interface Conformance --impl {IMPL_REF} [--host H] [--port N] [--max-body-bytes N]]"
    );
    std::process::exit(64)
}

/// The emitted serve command's arguments, served in code.
async fn serve_command(args: &[String]) -> i32 {
    let mut interface = None;
    let mut impl_ref = None;
    let mut serve = Serve::new();
    let mut it = args.iter();
    while let Some(flag) = it.next() {
        let Some(value) = it.next() else { usage() };
        match flag.as_str() {
            "--interface" => interface = Some(value.clone()),
            "--impl" => impl_ref = Some(if value == "{impl}" { IMPL_REF } else { value.as_str() }.to_string()),
            "--host" => serve = serve.host(value.clone()),
            "--port" => serve = serve.port(value.parse().unwrap_or_else(|_| usage())),
            "--max-body-bytes" => serve = serve.max_body_bytes(value.parse().unwrap_or_else(|_| usage())),
            _ => usage(),
        }
    }
    if interface.as_deref() != Some("Conformance") || impl_ref.as_deref() != Some(IMPL_REF) {
        usage();
    }
    provide::<dyn Conformance>(fixture_impl());
    match serve
        .interface::<dyn Conformance>()
        .before_ready(before_ready)
        .run()
        .await
    {
        Ok(()) => 0,
        Err(e) => {
            eprintln!("cannot serve: {e}");
            1
        }
    }
}

#[tokio::main]
async fn main() {
    let argv: Vec<String> = std::env::args().skip(1).collect();
    if argv.len() < 2 || argv[0] != "--entry" {
        usage();
    }
    let (entry, rest) = (argv[1].as_str(), &argv[2..]);
    std::thread::spawn(read_controls);
    provide::<dyn LocalLedger>(Arc::new(LocalLedgerImpl));
    let status = match entry {
        "cli" => serve_command(rest).await,
        "run" => {
            provide::<dyn Conformance>(fixture_impl());
            match Runner::new().before_ready(before_ready).run(fixture_main).await {
                Ok(()) => 0,
                Err(e) => {
                    eprintln!("{e}");
                    1
                }
            }
        }
        "serve" => {
            provide::<dyn Conformance>(fixture_impl());
            match Serve::new()
                .interface::<dyn Conformance>()
                .before_ready(before_ready)
                .run()
                .await
            {
                Ok(()) => 0,
                Err(e) => {
                    eprintln!("cannot serve: {e}");
                    1
                }
            }
        }
        _ => usage(),
    };
    std::process::exit(status);
}
