//! Shows that a provider answers a refused interface header without reading
//! the request body, from outside the provider's process.
//!
//! ```text
//! conformance-rust-unsent-body --server-cmd <path> --identity <Name@M.n.p>
//!     --refused <header> --served <header>
//! ```
//!
//! It starts the provider on a free port with a shared token, waits until
//! `/_caravan/health` answers `200`, then sends two calls to `ping` over plain
//! TCP, each with a `Content-Length` of a small body:
//!
//! - with `--refused` as `X-Caravan-Rpc-Interface`, it sends the headers and
//!   none of the body, and must get the whole answer: `400`,
//!   `interface-mismatch`, and a message naming `--identity` exactly once as a
//!   token (not next to a letter, a digit, `@`, `.`, `_`, `-` or `+`). The
//!   provider cannot have read a byte of a body that was never sent.
//! - with `--served`, the control: no answer may arrive while the body is
//!   unsent, because the provider must read it; after the body is sent, the
//!   answer is `200` with a `null` result.
//!
//! It prints what it observed and exits `0` only if both hold. It uses only
//! the standard library: no client of the SDK is involved.

use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::process::{Child, Command};
use std::time::{Duration, Instant};

const TOKEN: &str = "unsent-body-token";
const BODY: &str = r#"{"args":{}}"#;

struct Cli {
    server_cmd: String,
    identity: String,
    refused: String,
    served: String,
}

fn parse_cli() -> Result<Cli, String> {
    let (mut server_cmd, mut identity, mut refused, mut served) = (None, None, None, None);
    let mut args = std::env::args().skip(1);
    while let Some(flag) = args.next() {
        let slot = match flag.as_str() {
            "--server-cmd" => &mut server_cmd,
            "--identity" => &mut identity,
            "--refused" => &mut refused,
            "--served" => &mut served,
            other => return Err(format!("unknown argument {other:?}")),
        };
        *slot = Some(args.next().ok_or_else(|| format!("{flag} requires a value"))?);
    }
    let need = |v: Option<String>, name: &str| v.ok_or_else(|| format!("missing {name}"));
    Ok(Cli {
        server_cmd: need(server_cmd, "--server-cmd")?,
        identity: need(identity, "--identity")?,
        refused: need(refused, "--refused")?,
        served: need(served, "--served")?,
    })
}

/// Stops the provider when this check ends, whichever way it ends.
struct Provider(Child);

impl Drop for Provider {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

fn free_port() -> Result<u16, String> {
    let listener = TcpListener::bind("127.0.0.1:0").map_err(|e| format!("bind: {e}"))?;
    Ok(listener
        .local_addr()
        .map_err(|e| format!("local address: {e}"))?
        .port())
}

/// An HTTP/1.1 answer: its status and its body.
struct Answer {
    status: u16,
    body: String,
}

/// Read one answer from `stream`: the head, then as many body bytes as its
/// `Content-Length` says, or to the end of the stream without one.
fn read_answer(stream: &mut TcpStream) -> std::io::Result<Answer> {
    let mut buf = Vec::new();
    let mut chunk = [0u8; 4096];
    let head_end = loop {
        if let Some(at) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
            break at + 4;
        }
        let n = stream.read(&mut chunk)?;
        if n == 0 {
            return Err(std::io::Error::new(
                std::io::ErrorKind::UnexpectedEof,
                "the connection closed before an answer's head",
            ));
        }
        buf.extend_from_slice(&chunk[..n]);
    };
    let head = String::from_utf8_lossy(&buf[..head_end]).into_owned();
    let status = head
        .split_whitespace()
        .nth(1)
        .and_then(|s| s.parse::<u16>().ok())
        .ok_or_else(|| std::io::Error::other(format!("no status in {head:?}")))?;
    let length = head.lines().find_map(|line| {
        let (name, value) = line.split_once(':')?;
        name.trim()
            .eq_ignore_ascii_case("content-length")
            .then(|| value.trim().parse::<usize>().ok())
            .flatten()
    });
    let mut body = buf[head_end..].to_vec();
    match length {
        Some(len) => {
            while body.len() < len {
                let n = stream.read(&mut chunk)?;
                if n == 0 {
                    break;
                }
                body.extend_from_slice(&chunk[..n]);
            }
            body.truncate(len);
        }
        None => {
            stream.read_to_end(&mut body)?;
        }
    }
    Ok(Answer {
        status,
        body: String::from_utf8_lossy(&body).into_owned(),
    })
}

fn wait_healthy(port: u16, deadline: Duration) -> Result<(), String> {
    let start = Instant::now();
    loop {
        let ok = TcpStream::connect(("127.0.0.1", port)).and_then(|mut s| {
            s.set_read_timeout(Some(Duration::from_secs(2)))?;
            s.write_all(
                format!("GET /_caravan/health HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nConnection: close\r\n\r\n")
                    .as_bytes(),
            )?;
            read_answer(&mut s)
        });
        if matches!(ok, Ok(Answer { status: 200, .. })) {
            return Ok(());
        }
        if start.elapsed() > deadline {
            return Err(format!("the provider was not healthy within {deadline:?}"));
        }
        std::thread::sleep(Duration::from_millis(100));
    }
}

/// The request head for `ping` with `header`, announcing [`BODY`].
fn head(port: u16, header: &str) -> String {
    format!(
        "POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\n\
         Host: 127.0.0.1:{port}\r\n\
         Content-Type: application/json\r\n\
         X-Caravan-Rpc-Version: 2\r\n\
         X-Caravan-Rpc-Interface: {header}\r\n\
         Authorization: Bearer {TOKEN}\r\n\
         Content-Length: {}\r\n\
         Connection: close\r\n\r\n",
        BODY.len()
    )
}

/// Whether `b` can belong to an identity.
fn in_identity(b: u8) -> bool {
    b.is_ascii_alphanumeric() || matches!(b, b'@' | b'.' | b'_' | b'-' | b'+')
}

/// How many times `identity` appears in `s` as a token of its own.
fn token_count(s: &str, identity: &str) -> usize {
    let bytes = s.as_bytes();
    s.match_indices(identity)
        .filter(|&(at, _)| {
            let end = at + identity.len();
            let starts = at == 0 || !in_identity(bytes[at - 1]);
            let ends = end == bytes.len() || !in_identity(bytes[end]);
            starts && ends
        })
        .count()
}

fn refused_without_body(port: u16, header: &str, identity: &str) -> Result<(), String> {
    let mut stream =
        TcpStream::connect(("127.0.0.1", port)).map_err(|e| format!("connect: {e}"))?;
    stream
        .set_read_timeout(Some(Duration::from_secs(5)))
        .map_err(|e| e.to_string())?;
    stream
        .write_all(head(port, header).as_bytes())
        .map_err(|e| format!("send the head: {e}"))?;
    let answer = read_answer(&mut stream).map_err(|e| {
        format!("{header}: no answer while the body was unsent ({e}): the provider waited for the body")
    })?;
    println!(
        "refused {header}: answered with 0 of {} body bytes sent: HTTP {} {}",
        BODY.len(),
        answer.status,
        answer.body
    );
    if answer.status != 400 {
        return Err(format!("{header}: expected HTTP 400, got {}", answer.status));
    }
    let value: serde_json::Value =
        serde_json::from_str(&answer.body).map_err(|e| format!("{header}: the answer is not JSON: {e}"))?;
    let code = value["error"]["code"].as_str().unwrap_or_default();
    if code != "interface-mismatch" {
        return Err(format!("{header}: expected code interface-mismatch, got {code:?}"));
    }
    let message = value["error"]["message"].as_str().unwrap_or_default();
    let n = token_count(message, identity);
    if n != 1 {
        return Err(format!(
            "{header}: the message {message:?} names {identity} {n} time(s) as a token, expected once"
        ));
    }
    Ok(())
}

fn served_reads_body(port: u16, header: &str) -> Result<(), String> {
    let mut stream =
        TcpStream::connect(("127.0.0.1", port)).map_err(|e| format!("connect: {e}"))?;
    stream
        .write_all(head(port, header).as_bytes())
        .map_err(|e| format!("send the head: {e}"))?;
    stream
        .set_read_timeout(Some(Duration::from_secs(1)))
        .map_err(|e| e.to_string())?;
    let mut one = [0u8; 1];
    match stream.read(&mut one) {
        Ok(0) => return Err(format!("{header}: the connection closed while the body was unsent")),
        Ok(_) => return Err(format!("{header}: an answer arrived before the body was sent")),
        Err(e) if matches!(e.kind(), std::io::ErrorKind::WouldBlock | std::io::ErrorKind::TimedOut) => {}
        Err(e) => return Err(format!("{header}: {e}")),
    }
    stream
        .write_all(BODY.as_bytes())
        .map_err(|e| format!("send the body: {e}"))?;
    stream
        .set_read_timeout(Some(Duration::from_secs(5)))
        .map_err(|e| e.to_string())?;
    let answer = read_answer(&mut stream).map_err(|e| format!("{header}: {e}"))?;
    println!(
        "served {header}: no answer within 1s while the body was unsent; after it: HTTP {} {}",
        answer.status, answer.body
    );
    if answer.status != 200 || answer.body != r#"{"ok":true,"result":null}"# {
        return Err(format!("{header}: expected HTTP 200 with a null result"));
    }
    Ok(())
}

fn run(cli: &Cli) -> Result<(), String> {
    let port = free_port()?;
    let child = Command::new(&cli.server_cmd)
        .env("PORT", port.to_string())
        .env("CARAVAN_RPC_BIND_ADDR", format!("127.0.0.1:{port}"))
        .env("CARAVAN_RPC_SHARED_SECRET", TOKEN)
        .spawn()
        .map_err(|e| format!("start {}: {e}", cli.server_cmd))?;
    let _provider = Provider(child);
    wait_healthy(port, Duration::from_secs(15))?;
    refused_without_body(port, &cli.refused, &cli.identity)?;
    served_reads_body(port, &cli.served)
}

fn main() {
    let cli = match parse_cli() {
        Ok(c) => c,
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(2);
        }
    };
    if let Err(e) = run(&cli) {
        eprintln!("FAIL: {e}");
        std::process::exit(1);
    }
    println!("OK: {} was refused before a body byte was read", cli.refused);
}
