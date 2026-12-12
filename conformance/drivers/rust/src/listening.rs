//! The runner's server-command protocol (`conformance/startup-driver.md`,
//! "Server commands"), for the server binaries.
//!
//! It is a module of its own, which each server binary includes with
//! `#[path]`, so that it brings no wagon with it: the described server must
//! not link the library's undescribed `Conformance`.

/// Once the SDK has bound the socket, and before it is ready, report the bound
/// address on standard output as one `listening` line, flushed, then go on
/// serving. Install it with `Serve::before_ready`.
pub async fn announce_listening(handle: caravan_rpc::ServingHandle) {
    use std::io::Write;
    let (host, port) = handle.address();
    let line = serde_json::json!({"event": "listening", "address": format!("{host}:{port}"), "port": port});
    let mut out = std::io::stdout().lock();
    let _ = writeln!(out, "{line}");
    let _ = out.flush();
}
