//! Fresh-process test harness.
//!
//! The start-up contract reads the process settings once, so a test that needs
//! particular settings runs its body in a fresh process: the test binary runs
//! itself again with only that test selected, a clean environment and exactly
//! the settings given.
//!
//! ```ignore
//! #[test]
//! fn some_case() {
//!     if support::child("some_case") {
//!         body();
//!         return;
//!     }
//!     let out = support::spawn("some_case", &[("CARAVAN_RPC_SHARED_SECRET", "s")]);
//!     support::assert_exit(&out, 0);
//! }
//! ```

#![allow(dead_code)]

use std::process::{Command, Output, Stdio};

const CHILD: &str = "CARAVAN_SDK_TEST_CHILD";

/// Whether this process is the fresh child for `test`.
pub fn child(test: &str) -> bool {
    std::env::var(CHILD).is_ok_and(|v| v == test)
}

/// Run `test` in a fresh process whose environment is only `PATH`, `HOME` and
/// `settings`, and wait for it.
pub fn spawn(test: &str, settings: &[(&str, &str)]) -> Output {
    command(test, settings)
        .stdin(Stdio::null())
        .output()
        .expect("run the test binary again")
}

/// The command [`spawn`] runs, for tests that drive the child themselves.
pub fn command(test: &str, settings: &[(&str, &str)]) -> Command {
    let mut cmd = Command::new(std::env::current_exe().expect("test binary path"));
    cmd.args([test, "--exact", "--nocapture", "--test-threads=1"])
        .env_clear()
        .env(CHILD, test);
    for name in ["PATH", "HOME"] {
        if let Some(v) = std::env::var_os(name) {
            cmd.env(name, v);
        }
    }
    for (name, value) in settings {
        cmd.env(name, value);
    }
    cmd
}

/// Assert the child's exit status, showing its output when it differs.
pub fn assert_exit(out: &Output, status: i32) {
    assert_eq!(
        out.status.code(),
        Some(status),
        "child exit {:?}\n--- stdout\n{}\n--- stderr\n{}",
        out.status,
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr),
    );
}

/// The lines the child wrote to standard error that are refusal lines.
pub fn refusal_lines(out: &Output) -> Vec<String> {
    String::from_utf8_lossy(&out.stderr)
        .lines()
        .filter(|l| l.starts_with("caravan-rpc: refused:"))
        .map(str::to_string)
        .collect()
}

/// A TCP port that was free a moment ago.
pub fn free_port() -> u16 {
    std::net::TcpListener::bind("127.0.0.1:0")
        .and_then(|l| l.local_addr())
        .map(|a| a.port())
        .expect("a free port")
}

/// A multi-threaded runtime for a child's body.
pub fn runtime() -> tokio::runtime::Runtime {
    tokio::runtime::Builder::new_multi_thread()
        .worker_threads(4)
        .enable_all()
        .build()
        .expect("tokio runtime")
}

/// Wait until `GET /_caravan/health` on `127.0.0.1:port` answers `200`.
pub fn wait_ready(port: u16) {
    use std::io::{Read, Write};
    for _ in 0..1000 {
        if let Ok(mut s) = std::net::TcpStream::connect(("127.0.0.1", port)) {
            let _ = s.write_all(
                format!("GET /_caravan/health HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nConnection: close\r\n\r\n")
                    .as_bytes(),
            );
            let mut text = String::new();
            let _ = s.read_to_string(&mut text);
            if text.starts_with("HTTP/1.1 200") {
                return;
            }
        }
        std::thread::sleep(std::time::Duration::from_millis(10));
    }
    panic!("nothing became ready on port {port}");
}

/// Another process, killed when this is dropped.
pub struct Peer(std::process::Child);

impl Drop for Peer {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

/// Run `test` as a separate serving process with `settings` (which give it
/// its `PORT`), and wait until it is ready on `port`.
pub fn start_peer(test: &str, port: u16, settings: &[(&str, &str)]) -> Peer {
    let port_text = port.to_string();
    let mut all: Vec<(&str, &str)> = settings.to_vec();
    all.push(("PORT", &port_text));
    let child = command(test, &all)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::inherit())
        .spawn()
        .expect("run the test binary again");
    let peer = Peer(child);
    wait_ready(port);
    peer
}

/// Serve `routes` (a mount's) on a free loopback port in the background.
#[cfg(feature = "server")]
pub async fn serve_routes(routes: axum::Router) -> u16 {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.expect("bind");
    let port = listener.local_addr().expect("addr").port();
    tokio::spawn(async move {
        axum::serve(listener, routes).await.expect("serve");
    });
    port
}

/// The body of a test that runs in a fresh child: `in_child!("name", &[settings], async { ... })`.
#[allow(unused_macros)]
macro_rules! in_child {
    ($name:expr, $settings:expr, $body:expr) => {{
        if support::child($name) {
            support::runtime().block_on($body);
            return;
        }
        let out = support::spawn($name, $settings);
        support::assert_exit(&out, 0);
    }};
}
