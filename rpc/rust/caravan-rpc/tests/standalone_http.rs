//! The standalone listener with real HTTP clients: an oversized upload gets its
//! `413` promptly and the unread body is discarded within a bound, so a stalled
//! upload cannot hold a connection or shutdown open, and the discard stops at
//! its byte bound; repeated `Authorization` and conflicting
//! `Content-Length` fields are refused.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::io::{Read, Write};
use std::net::TcpStream;
use std::sync::Arc;
use std::time::{Duration, Instant};

use caravan_rpc::server::{DISCARD_MAX_BYTES, DISCARD_MAX_TIME};
use caravan_rpc::{RpcError, Serve, ServingHandle, provide, wagon};
use tokio::sync::mpsc;

#[wagon]
trait Sink: Send + Sync {
    fn put(&self, data: Vec<u8>) -> Result<u64, RpcError>;
}

struct Counter;

impl Sink for Counter {
    fn put(&self, data: Vec<u8>) -> Result<u64, RpcError> {
        Ok(data.len() as u64)
    }
}

const LIMIT: usize = 65536;

async fn start() -> (ServingHandle, tokio::task::JoinHandle<()>) {
    provide::<dyn Sink>(Arc::new(Counter));
    let (tx, mut rx) = mpsc::unbounded_channel();
    let task = tokio::spawn(async move {
        Serve::new()
            .interface::<dyn Sink>()
            .host("127.0.0.1")
            .port(0)
            .before_ready(move |h| async move {
                let _ = tx.send(h);
            })
            .run()
            .await
            .unwrap();
    });
    (rx.recv().await.unwrap(), task)
}

fn head(port: u16, extra: &str, length: usize) -> String {
    format!(
        "POST /_caravan/rpc/Sink/put HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\n\
         X-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: Sink\r\n\
         Content-Type: application/json\r\n{extra}Content-Length: {length}\r\n\r\n"
    )
}

/// Read one response from a raw socket: its status and its body.
fn read_response(stream: &mut TcpStream) -> (u16, String) {
    let mut buf = Vec::new();
    let mut chunk = [0u8; 4096];
    loop {
        let n = stream.read(&mut chunk).unwrap_or(0);
        if n == 0 {
            break;
        }
        buf.extend_from_slice(&chunk[..n]);
        let text = String::from_utf8_lossy(&buf);
        if let Some(end) = text.find("\r\n\r\n") {
            let length: usize = text[..end]
                .lines()
                .find_map(|l| l.to_ascii_lowercase().strip_prefix("content-length:").map(|v| v.trim().parse().unwrap()))
                .unwrap_or(0);
            if buf.len() >= end + 4 + length {
                break;
            }
        }
    }
    let text = String::from_utf8(buf).expect("UTF-8");
    let status = text.split(' ').nth(1).and_then(|s| s.parse().ok()).unwrap_or(0);
    let body = text.split_once("\r\n\r\n").map(|(_, b)| b.to_string()).unwrap_or_default();
    (status, body)
}

/// A real HTTP client uploading an oversized body receives the `413` and its
/// wire code, promptly, not a broken connection.
#[test]
fn an_oversized_upload_gets_its_413() {
    if support::child("an_oversized_upload_gets_its_413") {
        support::runtime().block_on(async {
            let (handle, task) = start().await;
            let port = handle.port();
            let url = format!("http://127.0.0.1:{port}/_caravan/rpc/Sink/put");
            let big = vec![b'x'; 8 * 1024 * 1024];
            for _ in 0..5 {
                let started = Instant::now();
                let resp = reqwest::Client::new()
                    .post(&url)
                    .header("X-Caravan-Rpc-Version", "2")
                    .header("X-Caravan-Rpc-Interface", "Sink")
                    .header("Content-Type", "application/json")
                    .header("Authorization", "Bearer s")
                    .body(big.clone())
                    .send()
                    .await
                    .expect("a response, not a broken connection");
                assert_eq!(resp.status(), 413);
                let body = support::answer(413, &resp.bytes().await.unwrap());
                assert_eq!(body["error"]["code"], "payload-too-large");
                assert!(started.elapsed() < Duration::from_secs(5));
            }

            // A client that writes the whole body before it reads.
            let raw = tokio::task::spawn_blocking(move || {
                let mut stream = TcpStream::connect(("127.0.0.1", port)).unwrap();
                let body = vec![b'y'; 4 * 1024 * 1024];
                stream
                    .write_all(head(port, "Authorization: Bearer s\r\n", body.len()).as_bytes())
                    .unwrap();
                stream.write_all(&body).unwrap();
                read_response(&mut stream)
            })
            .await
            .unwrap();
            assert_eq!(raw.0, 413);
            support::answer(raw.0, raw.1.as_bytes());
            assert!(raw.1.contains("payload-too-large"), "{}", raw.1);

            // A body within the limit is still served.
            let ok = reqwest::Client::new()
                .post(&url)
                .header("X-Caravan-Rpc-Version", "2")
                .header("X-Caravan-Rpc-Interface", "Sink")
                .header("Content-Type", "application/json")
                .header("Authorization", "Bearer s")
                .body(format!(r#"{{"args":{{"data":"{}"}}}}"#, "eHh4".repeat(100)))
                .send()
                .await
                .unwrap();
            assert_eq!(ok.status(), 200);
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    let out = support::spawn(
        "an_oversized_upload_gets_its_413",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_MAX_BODY_BYTES", &LIMIT.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

/// A stalled upload gets its `413` at once, and the drain does not wait for it
/// past the discard bound.
#[test]
fn a_stalled_upload_does_not_hold_shutdown_open() {
    if support::child("a_stalled_upload_does_not_hold_shutdown_open") {
        support::runtime().block_on(async {
            let (handle, task) = start().await;
            let port = handle.port();
            let (stream, response) = tokio::task::spawn_blocking(move || {
                let mut stream = TcpStream::connect(("127.0.0.1", port)).unwrap();
                stream
                    .write_all(head(port, "Authorization: Bearer s\r\n", 10 * 1024 * 1024).as_bytes())
                    .unwrap();
                stream.write_all(&[b'z'; 1024]).unwrap();
                stream.set_read_timeout(Some(Duration::from_secs(2))).unwrap();
                let response = read_response(&mut stream);
                (stream, response)
            })
            .await
            .unwrap();
            assert_eq!(response.0, 413);
            support::answer(response.0, response.1.as_bytes());
            assert!(response.1.contains("payload-too-large"));

            // The client keeps its connection open and sends nothing more.
            let started = Instant::now();
            handle.drain();
            tokio::time::timeout(DISCARD_MAX_TIME + Duration::from_secs(3), task)
                .await
                .expect("the drain ends within the discard bound")
                .unwrap();
            assert!(started.elapsed() < DISCARD_MAX_TIME + Duration::from_secs(3));
            drop(stream);
        });
        return;
    }
    let out = support::spawn(
        "a_stalled_upload_does_not_hold_shutdown_open",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_MAX_BODY_BYTES", &LIMIT.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

/// Socket buffers between the client and the server (both kernels' and the
/// server's read buffer): bytes a client can hand over that the server has not
/// read.
const BUFFERED: u64 = 16 * 1024 * 1024;

/// Send the head of an oversized upload and a little of its body, and read the
/// `413` that comes back at once.
fn oversized_upload(port: u16, declared: u64) -> TcpStream {
    let mut stream = TcpStream::connect(("127.0.0.1", port)).unwrap();
    stream
        .write_all(head(port, "Authorization: Bearer s\r\n", declared as usize).as_bytes())
        .unwrap();
    stream.write_all(&[b'z'; 1024]).unwrap();
    stream.set_read_timeout(Some(DISCARD_MAX_TIME + Duration::from_secs(10))).unwrap();
    stream.set_write_timeout(Some(Duration::from_secs(10))).unwrap();
    let (status, body) = read_response(&mut stream);
    assert_eq!(status, 413, "{body}");
    support::answer(status, body.as_bytes());
    assert!(body.contains("payload-too-large"), "{body}");
    stream
}

/// With no drain at all, a client that declares a large body, sends a little
/// and then stalls gets its `413` at once, and the server closes the
/// connection when the discard's time bound runs out: the stalled upload holds
/// no connection open.
#[test]
fn a_stalled_upload_is_closed_within_the_time_bound() {
    if support::child("a_stalled_upload_is_closed_within_the_time_bound") {
        support::runtime().block_on(async {
            let (handle, task) = start().await;
            let port = handle.port();
            let (outcome, waited) = tokio::task::spawn_blocking(move || {
                let mut stream = oversized_upload(port, 10 * 1024 * 1024);
                // The client sends nothing more and waits for the server.
                let started = Instant::now();
                let mut rest = [0u8; 1];
                let outcome = stream.read(&mut rest).map_err(|e| e.kind());
                (outcome, started.elapsed())
            })
            .await
            .unwrap();
            println!("closed after {waited:?}: {outcome:?}");
            assert!(
                matches!(outcome, Ok(0) | Err(std::io::ErrorKind::ConnectionReset)),
                "the server closes the stalled connection, got {outcome:?} after {waited:?}"
            );
            assert!(
                waited < DISCARD_MAX_TIME + Duration::from_secs(2),
                "closed after {waited:?}, past the {DISCARD_MAX_TIME:?} bound"
            );
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    let out = support::spawn(
        "a_stalled_upload_is_closed_within_the_time_bound",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_MAX_BODY_BYTES", &LIMIT.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

/// The discard stops at its byte bound: a client that keeps sending after its
/// `413` sees the connection closed, and the server read no more than
/// `DISCARD_MAX_BYTES` of it (what the client handed over, less what socket
/// buffers can hold).
#[test]
fn the_discard_stops_at_the_byte_bound() {
    if support::child("the_discard_stops_at_the_byte_bound") {
        support::runtime().block_on(async {
            let (handle, task) = start().await;
            let port = handle.port();
            let declared: u64 = 1 << 30;
            let (outcome, sent, took) = tokio::task::spawn_blocking(move || {
                let mut stream = oversized_upload(port, declared);
                let chunk = vec![b'w'; 64 * 1024];
                let mut sent: u64 = 1024;
                let started = Instant::now();
                let outcome = loop {
                    match stream.write(&chunk) {
                        Ok(n) => sent += n as u64,
                        Err(e) => break Err(e.kind()),
                    }
                    if sent >= declared {
                        break Ok(());
                    }
                };
                (outcome, sent, started.elapsed())
            })
            .await
            .unwrap();
            println!("sent {sent} bytes in {took:?}: {outcome:?}");
            assert!(
                matches!(
                    outcome,
                    Err(std::io::ErrorKind::BrokenPipe | std::io::ErrorKind::ConnectionReset)
                ),
                "the server closes the connection, got {outcome:?} after {sent} bytes"
            );
            assert!(
                sent <= DISCARD_MAX_BYTES + BUFFERED,
                "the client handed over {sent} bytes; the bound is {DISCARD_MAX_BYTES}"
            );
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    let out = support::spawn(
        "the_discard_stops_at_the_byte_bound",
        &[
            ("CARAVAN_RPC_SHARED_SECRET", "s"),
            ("CARAVAN_RPC_MAX_BODY_BYTES", &LIMIT.to_string()),
        ],
    );
    support::assert_exit(&out, 0);
}

/// A repeated `Authorization` fails with the same `401` as a missing token;
/// conflicting `Content-Length` values are refused with `400` (by the HTTP
/// layer, before wire dispatch: spec §10); agreeing values in repeated
/// fields are accepted.
#[test]
fn repeated_fields_are_refused() {
    if support::child("repeated_fields_are_refused") {
        support::runtime().block_on(async {
            let (handle, task) = start().await;
            let port = handle.port();
            let body = r#"{"args":{"data":""}}"#;
            let exchange = move |extra: String, length: usize| {
                let mut stream = TcpStream::connect(("127.0.0.1", port)).unwrap();
                stream.write_all(head(port, &extra, length).as_bytes()).unwrap();
                stream.write_all(body.as_bytes()).unwrap();
                read_response(&mut stream)
            };
            let results = tokio::task::spawn_blocking(move || {
                (
                    exchange("Authorization: Bearer s\r\n".into(), body.len()),
                    exchange(String::new(), body.len()),
                    exchange("Authorization: Bearer s\r\nAuthorization: Bearer s\r\n".into(), body.len()),
                    exchange(
                        format!("Authorization: Bearer s\r\nContent-Length: {}\r\n", body.len() + 1),
                        body.len(),
                    ),
                    exchange(
                        format!("Authorization: Bearer s\r\nContent-Length: {}\r\n", body.len()),
                        body.len(),
                    ),
                )
            })
            .await
            .unwrap();
            let (served, missing, repeated, conflicting, agreeing) = results;
            assert_eq!(served.0, 200, "{}", served.1);
            assert_eq!(missing.0, 401);
            support::answer(missing.0, missing.1.as_bytes());
            assert_eq!(repeated, missing);
            assert_eq!(conflicting.0, 400);
            assert_eq!(agreeing, served);
            handle.drain();
            task.await.unwrap();
        });
        return;
    }
    let out = support::spawn("repeated_fields_are_refused", &[("CARAVAN_RPC_SHARED_SECRET", "s")]);
    support::assert_exit(&out, 0);
}
