//! Conformance external client driver backed by `caravan-rpc`.

use std::collections::{BTreeMap, HashSet};
use std::io::{self, Write};
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::value::RawValue;
use serde_json::Value;

use caravan_conformance_rust::{
    BinaryRecord, Conformance, ConformanceHttpClient, Mode,
};
use caravan_rpc::codec::{ByteSliceRef, from_wire_str, to_wire_value};
use caravan_rpc::{ClientOptions, RpcError, TraceContext, client_with, with_trace_context_async};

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

fn decode_required<T: serde::de::DeserializeOwned>(
    args: &BTreeMap<String, Box<RawValue>>,
    key: &str,
) -> Result<T, RpcError> {
    let raw = args.get(key).ok_or_else(|| {
        caravan_rpc::RpcContractError::new(
            0,
            caravan_rpc::codec::CODE_BAD_ARGUMENT,
            format!("vector missing required arg {key:?}"),
        )
    })?;
    from_wire_str(raw.get()).map_err(|e| {
        caravan_rpc::RpcContractError::new(
            0,
            caravan_rpc::codec::CODE_BAD_ARGUMENT,
            format!("vector arg {key:?}: {e}"),
        )
        .into()
    })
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
        Some(raw) => from_wire_str(raw.get()).map(Some).map_err(|e| {
            caravan_rpc::RpcContractError::new(
                0,
                caravan_rpc::codec::CODE_BAD_ARGUMENT,
                format!("vector arg {key:?}: {e}"),
            )
            .into()
        }),
        None => Ok(None),
    }
}

async fn execute_call(
    client: &ConformanceHttpClient,
    v: &Vector,
) -> Result<Value, RpcError> {
    let omit: HashSet<&str> = v.omit_args.iter().map(String::as_str).collect();
    match v.method.as_str() {
        "ping" => {
            client.ping().await?;
            Ok(Value::Null)
        }
        "echo_scalars" => {
            let s: String = decode_required(&v.args, "s")?;
            let n: i64 = decode_required(&v.args, "n")?;
            let f: f64 = decode_required(&v.args, "f")?;
            let flag: bool = decode_required(&v.args, "flag")?;
            let maybe: Option<String> = decode_required(&v.args, "maybe")?;
            let res = client.echo_scalars(s, n, f, flag, maybe).await?;
            to_wire_value(&res).map_err(|e| {
                caravan_rpc::RpcTransportError::new(200, "", e.to_string()).into()
            })
        }
        "echo_optional" => {
            let req: String = decode_required(&v.args, "req")?;
            let mut call = client.echo_optional_call(req);
            if let Some(label) = decode_optional::<String>(&v.args, &omit, "label")? {
                call = call.label(label);
            }
            if let Some(tag) = decode_optional::<Option<String>>(&v.args, &omit, "tag")? {
                call = call.tag(tag);
            }
            if let Some(count) = decode_optional::<i64>(&v.args, &omit, "count")? {
                call = call.count(count);
            }
            let res = call.send().await?;
            to_wire_value(&res).map_err(|e| {
                caravan_rpc::RpcTransportError::new(200, "", e.to_string()).into()
            })
        }
        "echo_bytes" => {
            let data: caravan_rpc::Bytes = decode_required(&v.args, "data")?;
            let res = client.echo_bytes(data.into_vec()).await?;
            to_wire_value(&ByteSliceRef(&res)).map_err(|e| {
                caravan_rpc::RpcTransportError::new(200, "", e.to_string()).into()
            })
        }
        "echo_collections" => {
            let items: Vec<String> = decode_required(&v.args, "items")?;
            let counts: BTreeMap<String, i64> = decode_required(&v.args, "counts")?;
            let mode: Mode = decode_required(&v.args, "mode")?;
            let record: BinaryRecord = decode_required(&v.args, "record")?;
            let res = client.echo_collections(items, counts, mode, record).await?;
            to_wire_value(&res).map_err(|e| {
                caravan_rpc::RpcTransportError::new(200, "", e.to_string()).into()
            })
        }
        "fail_logical" => {
            let code: String = decode_required(&v.args, "code")?;
            let message: String = decode_required(&v.args, "message")?;
            let mut call = client.fail_logical_call(code, message);
            if let Some(with_details) =
                decode_optional::<bool>(&v.args, &omit, "with_details")?
            {
                call = call.with_details(with_details);
            }
            let res = call.send().await?;
            to_wire_value(&res).map_err(|e| {
                caravan_rpc::RpcTransportError::new(200, "", e.to_string()).into()
            })
        }
        "async_echo" => {
            let text: String = decode_required(&v.args, "text")?;
            let mut call = client.async_echo_call(text);
            if let Some(delay_ms) = decode_optional::<i64>(&v.args, &omit, "delay_ms")? {
                call = call.delay_ms(delay_ms);
            }
            let res = call.send().await?;
            to_wire_value(&res).map_err(|e| {
                caravan_rpc::RpcTransportError::new(200, "", e.to_string()).into()
            })
        }
        "echo_trace" => {
            let mut call = client.echo_trace_call();
            if let Some(forward) = decode_optional::<bool>(&v.args, &omit, "forward")? {
                call = call.forward(forward);
            }
            if let Some(text) = decode_optional::<String>(&v.args, &omit, "text")? {
                call = call.text(text);
            }
            let res = call.send().await?;
            to_wire_value(&res).map_err(|e| {
                caravan_rpc::RpcTransportError::new(200, "", e.to_string()).into()
            })
        }
        other => Err(caravan_rpc::RpcContractError::new(
            0,
            caravan_rpc::codec::CODE_UNKNOWN_METHOD,
            format!("unknown Conformance method {other:?}"),
        )
        .into()),
    }
}

fn outcome_json(id: String, res: Result<Value, RpcError>) -> Result<String, serde_json::Error> {
    match res {
        Ok(result) => serde_json::to_string(&OkOutcome {
            id,
            outcome: "ok",
            result,
        }),
        Err(RpcError::Remote(rem)) => serde_json::to_string(&ErrOutcome {
            id,
            outcome: "error",
            category: "remote",
            status: 200,
            code: rem.code,
            message: rem.message,
            details: rem.details,
        }),
        Err(RpcError::Auth(a)) => serde_json::to_string(&ErrOutcome {
            id,
            outcome: "error",
            category: "auth",
            status: a.status,
            code: a.code,
            message: a.message,
            details: None,
        }),
        Err(RpcError::Contract(c)) => serde_json::to_string(&ErrOutcome {
            id,
            outcome: "error",
            category: "contract",
            status: c.status,
            code: c.code,
            message: c.message,
            details: None,
        }),
        Err(RpcError::Transport(t)) => serde_json::to_string(&ErrOutcome {
            id,
            outcome: "error",
            category: "transport",
            status: t.status,
            code: t.code,
            message: t.message,
            details: None,
        }),
    }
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
