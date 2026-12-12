//! Conformance external client driver for the described `Conformance` at
//! `1.2.0`, backed by `caravan-rpc`.
//!
//! The caller is built from the kit's published description, so its identity,
//! `Conformance@1.2.0`, is built in and the driver takes no `--description`.
//! It speaks the driver protocol of `wire/wire-v2.md` §7 and adds `"declared"`
//! to every remote error line: `true` when the call's error type received the
//! error as one of its declared variants, `false` when the error arrived in
//! the catch-all as the generic remote error.
//!
//! Everything the driver needs from the interface comes through the module
//! `interface` below: the wire client `ConformanceHttpClient`, the argument
//! types and `fail_logical`'s error enum. That module is the hand-written
//! described trait today; a caller generated from the same description can
//! take its place by changing that one module.

#[path = "../described/mod.rs"]
#[allow(dead_code)] // the provider's implementation is not used by a caller
mod described;

use std::collections::{BTreeMap, HashSet};
use std::io::{self, Write};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::Value;
use serde_json::value::RawValue;

use caravan_rpc::codec::{ByteSliceRef, from_wire_str, to_wire_value};
use caravan_rpc::{
    Bytes, ClientOptions, RpcContractError, RpcError, RpcTransportError, TraceContext, WireError,
    client_with, with_trace_context_async,
};

use described as interface;
use interface::{BinaryRecord, ConformanceHttpClient, FailLogicalError, Mode};

#[derive(Debug, Deserialize)]
struct VectorSuite {
    #[serde(rename = "sharedToken")]
    shared_token: String,
    vectors: Vec<Vector>,
}

#[derive(Debug, Deserialize)]
struct TraceSpec {
    #[serde(default)]
    traceparent: String,
    #[serde(default)]
    tracestate: String,
}

#[derive(Debug, Deserialize)]
struct Vector {
    id: String,
    kind: String,
    #[serde(default)]
    method: String,
    #[serde(default)]
    args: BTreeMap<String, Box<RawValue>>,
    #[serde(default)]
    omit_args: Vec<String>,
    #[serde(default)]
    token: Option<String>,
    #[serde(default)]
    timeout_ms: u64,
    #[serde(default)]
    trace: Option<TraceSpec>,
    #[serde(default)]
    requires_forward_peer: bool,
    #[serde(default)]
    peer_fault: Option<Value>,
}

#[derive(Debug, Serialize)]
struct OkOutcome {
    id: String,
    outcome: &'static str,
    result: Value,
}

#[derive(Debug, Serialize)]
struct ErrOutcome {
    id: String,
    outcome: &'static str,
    category: &'static str,
    status: u16,
    code: String,
    message: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    details: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    declared: Option<bool>,
}

/// How a call failed: an error the SDK reports as it does for any wagon, or
/// a declared error, received as its variant.
enum Failure {
    Rpc(RpcError),
    Declared {
        code: String,
        message: String,
        details: Option<Value>,
    },
}

impl From<RpcError> for Failure {
    fn from(e: RpcError) -> Self {
        Failure::Rpc(e)
    }
}

impl From<FailLogicalError> for Failure {
    fn from(e: FailLogicalError) -> Self {
        match e {
            // The catch-all: the generic remote error, or an error that is
            // not a remote one, as the SDK reported it.
            FailLogicalError::Undeclared(inner) => Failure::Rpc(inner),
            // A declared variant: its code, the message it holds and its
            // details, as the SDK puts them on the wire.
            declared => Failure::Declared {
                code: declared.wire_code(),
                message: declared.wire_message(),
                details: declared.wire_details(),
            },
        }
    }
}

struct CliArgs {
    target_url: String,
    vectors_path: String,
    skip_faults: bool,
    skip_forward: bool,
}

fn parse_cli() -> Result<CliArgs, String> {
    let mut target_url = None;
    let mut vectors_path = None;
    let mut skip_faults = false;
    let mut skip_forward = false;

    let mut iter = std::env::args().skip(1);
    while let Some(arg) = iter.next() {
        match arg.as_str() {
            "--target-url" => {
                target_url = Some(
                    iter.next()
                        .ok_or_else(|| "--target-url requires a value".to_string())?,
                );
            }
            "--vectors" => {
                vectors_path = Some(
                    iter.next()
                        .ok_or_else(|| "--vectors requires a value".to_string())?,
                );
            }
            "--skip-faults" => skip_faults = true,
            "--skip-forward" => skip_forward = true,
            other => return Err(format!("unknown argument {other:?}")),
        }
    }

    Ok(CliArgs {
        target_url: target_url.ok_or_else(|| "missing --target-url".to_string())?,
        vectors_path: vectors_path.ok_or_else(|| "missing --vectors".to_string())?,
        skip_faults,
        skip_forward,
    })
}

fn bad_vector(message: String) -> RpcError {
    RpcContractError::new(0, caravan_rpc::codec::CODE_BAD_ARGUMENT, message).into()
}

fn decode_required<T: serde::de::DeserializeOwned>(
    args: &BTreeMap<String, Box<RawValue>>,
    key: &str,
) -> Result<T, RpcError> {
    let raw = args
        .get(key)
        .ok_or_else(|| bad_vector(format!("vector missing required arg {key:?}")))?;
    from_wire_str(raw.get()).map_err(|e| bad_vector(format!("vector arg {key:?}: {e}")))
}

fn decode_optional<T: serde::de::DeserializeOwned>(
    args: &BTreeMap<String, Box<RawValue>>,
    omit: &HashSet<&str>,
    key: &str,
) -> Result<Option<T>, RpcError> {
    if omit.contains(key) {
        return Ok(None);
    }
    match args.get(key) {
        Some(raw) => from_wire_str(raw.get())
            .map(Some)
            .map_err(|e| bad_vector(format!("vector arg {key:?}: {e}"))),
        None => Ok(None),
    }
}

/// A decoded result as the wire's JSON, for the outcome line.
fn wire_json<T: Serialize>(value: &T) -> Result<Value, Failure> {
    to_wire_value(value)
        .map_err(|e| Failure::Rpc(RpcTransportError::new(200, "", e.to_string()).into()))
}

async fn execute_call(client: &ConformanceHttpClient, v: &Vector) -> Result<Value, Failure> {
    let omit: HashSet<&str> = v.omit_args.iter().map(String::as_str).collect();
    match v.method.as_str() {
        "ping" => {
            client.ping_call().send().await?;
            Ok(Value::Null)
        }
        "echo_scalars" => {
            let res = client
                .echo_scalars_call(
                    decode_required(&v.args, "s")?,
                    decode_required(&v.args, "n")?,
                    decode_required(&v.args, "f")?,
                    decode_required(&v.args, "flag")?,
                    decode_required::<Option<String>>(&v.args, "maybe")?,
                )
                .send()
                .await?;
            wire_json(&res)
        }
        "echo_optional" => {
            let mut call = client.echo_optional_call(decode_required(&v.args, "req")?);
            if let Some(label) = decode_optional::<String>(&v.args, &omit, "label")? {
                call = call.label(label);
            }
            if let Some(tag) = decode_optional::<Option<String>>(&v.args, &omit, "tag")? {
                call = call.tag(tag);
            }
            if let Some(count) = decode_optional::<i64>(&v.args, &omit, "count")? {
                call = call.count(count);
            }
            wire_json(&call.send().await?)
        }
        "echo_bytes" => {
            let data: Bytes = decode_required(&v.args, "data")?;
            let res = client.echo_bytes_call(data.into_vec()).send().await?;
            wire_json(&ByteSliceRef(&res))
        }
        "echo_collections" => {
            let res = client
                .echo_collections_call(
                    decode_required::<Vec<String>>(&v.args, "items")?,
                    decode_required::<BTreeMap<String, i64>>(&v.args, "counts")?,
                    decode_required::<Mode>(&v.args, "mode")?,
                    decode_required::<BinaryRecord>(&v.args, "record")?,
                )
                .send()
                .await?;
            wire_json(&res)
        }
        "fail_logical" => {
            let mut call = client.fail_logical_call(
                decode_required(&v.args, "code")?,
                decode_required(&v.args, "message")?,
            );
            if let Some(with_details) = decode_optional::<bool>(&v.args, &omit, "with_details")? {
                call = call.with_details(with_details);
            }
            wire_json(&call.send().await?)
        }
        "async_echo" => {
            let mut call = client.async_echo_call(decode_required(&v.args, "text")?);
            if let Some(delay_ms) = decode_optional::<i64>(&v.args, &omit, "delay_ms")? {
                call = call.delay_ms(delay_ms);
            }
            wire_json(&call.send().await?)
        }
        "echo_trace" => {
            let mut call = client.echo_trace_call();
            if let Some(forward) = decode_optional::<bool>(&v.args, &omit, "forward")? {
                call = call.forward(forward);
            }
            if let Some(text) = decode_optional::<String>(&v.args, &omit, "text")? {
                call = call.text(text);
            }
            wire_json(&call.send().await?)
        }
        other => Err(Failure::Rpc(
            RpcContractError::new(
                0,
                caravan_rpc::codec::CODE_UNKNOWN_METHOD,
                format!("unknown Conformance method {other:?}"),
            )
            .into(),
        )),
    }
}

fn error_line(
    id: String,
    category: &'static str,
    status: u16,
    code: String,
    message: String,
) -> ErrOutcome {
    ErrOutcome {
        id,
        outcome: "error",
        category,
        status,
        code,
        message,
        details: None,
        declared: None,
    }
}

fn outcome_json(id: String, res: Result<Value, Failure>) -> Result<String, serde_json::Error> {
    let line = match res {
        Ok(result) => {
            return serde_json::to_string(&OkOutcome {
                id,
                outcome: "ok",
                result,
            });
        }
        Err(Failure::Declared {
            code,
            message,
            details,
        }) => ErrOutcome {
            details,
            declared: Some(true),
            ..error_line(id, "remote", 200, code, message)
        },
        Err(Failure::Rpc(RpcError::Remote(rem))) => ErrOutcome {
            details: rem.details,
            declared: Some(false),
            ..error_line(id, "remote", 200, rem.code, rem.message)
        },
        Err(Failure::Rpc(RpcError::Auth(a))) => error_line(id, "auth", a.status, a.code, a.message),
        Err(Failure::Rpc(RpcError::Contract(c))) => {
            error_line(id, "contract", c.status, c.code, c.message)
        }
        Err(Failure::Rpc(RpcError::Transport(t))) => {
            error_line(id, "transport", t.status, t.code, t.message)
        }
    };
    serde_json::to_string(&line)
}

#[tokio::main]
async fn main() {
    let cli = match parse_cli() {
        Ok(c) => c,
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(2);
        }
    };

    let raw_suite = match std::fs::read_to_string(&cli.vectors_path) {
        Ok(s) => s,
        Err(e) => {
            eprintln!("read vectors {}: {e}", cli.vectors_path);
            std::process::exit(1);
        }
    };
    let suite: VectorSuite = match serde_json::from_str(&raw_suite) {
        Ok(s) => s,
        Err(e) => {
            eprintln!("parse vectors {}: {e}", cli.vectors_path);
            std::process::exit(1);
        }
    };

    let mut stdout = io::BufWriter::new(io::stdout().lock());
    for v in &suite.vectors {
        if v.kind != "call" {
            continue;
        }
        if cli.skip_faults && v.peer_fault.is_some() {
            continue;
        }
        if cli.skip_forward && v.requires_forward_peer {
            continue;
        }

        let token = v
            .token
            .clone()
            .unwrap_or_else(|| suite.shared_token.clone());
        let timeout = if v.timeout_ms > 0 {
            Duration::from_millis(v.timeout_ms)
        } else {
            Duration::from_secs(30)
        };
        // An explicitly addressed wire client, after the caller checks; its
        // call builders leave an omitted optional argument off the wire.
        let options = ClientOptions::new()
            .url(cli.target_url.clone())
            .token(token)
            .timeout(timeout);
        let client = match client_with::<ConformanceHttpClient>(options) {
            Ok(c) => c,
            Err(e) => {
                eprintln!("client for {}: {e}", v.id);
                std::process::exit(1);
            }
        };

        let tc = match &v.trace {
            Some(t) => TraceContext::new(t.traceparent.clone(), t.tracestate.clone()),
            None => TraceContext::default(),
        };

        let result = with_trace_context_async(tc, execute_call(&client, v)).await;
        let line = match outcome_json(v.id.clone(), result) {
            Ok(l) => l,
            Err(e) => {
                eprintln!("encode outcome for {}: {e}", v.id);
                std::process::exit(1);
            }
        };
        if let Err(e) = writeln!(stdout, "{line}").and_then(|()| stdout.flush()) {
            eprintln!("write stdout: {e}");
            std::process::exit(1);
        }
    }
}
