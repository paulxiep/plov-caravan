//! Wire 2 HTTP and Lambda Function URL client dispatchers.
//!
//! Guarantees:
//! - Default client timeout of 30 seconds (overridable via [`DispatchOptions`]).
//! - Zero automatic retries and zero automatic HTTP `3xx` redirects.
//! - Strict HTTP `200` header (`X-Caravan-Rpc-Version: 2`, `Content-Type: application/json`)
//!   and envelope validation (violations map to `RpcError::Transport`, never `Remote`).
//! - W3C `traceparent` / `tracestate` propagation from [`crate::trace::current_trace_context`].
//! - Zero `.expect()` or `.unwrap()` panics on wire paths.

#![cfg(feature = "client")]

use std::sync::OnceLock;
use std::time::{Duration, SystemTime};

use reqwest::redirect::Policy;
use serde_json::{Map, Value};

use crate::codec::{
    CODE_BAD_ARGUMENT, HEADER_AUTHORIZATION, HEADER_INTERFACE, HEADER_TRACEPARENT,
    HEADER_TRACESTATE, HEADER_WIRE_VERSION, ResponseEnvelope, WIRE_VERSION, encode_request_envelope,
    is_json_content_type_bytes, parse_error_envelope, parse_response_envelope, path_for,
};
use crate::errors::{
    CallFailure, RpcAuthError, RpcContractError, RpcError, RpcTransportError,
};

/// What a call receives: the result's JSON text, or the failure, with a
/// remote error's details as they arrived.
pub(crate) type Reply = Result<Box<str>, CallFailure>;
use crate::peers::PeerEntry;
use crate::trace::{TraceContext, current_trace_context, with_trace_context};

/// Default client timeout per Wire 2 specification (30 seconds).
pub(crate) const DEFAULT_CLIENT_TIMEOUT: Duration = Duration::from_secs(30);

/// A client's dispatch options, from its resolved callee. Its `Debug` output
/// shows whether the token is set, never its value.
#[derive(Clone, Default)]
pub(crate) struct DispatchOptions {
    /// The bearer token to send; `None` or empty sends no `Authorization` header.
    pub(crate) token: Option<String>,
    /// Per-call deadline. Defaults to [`DEFAULT_CLIENT_TIMEOUT`] (30s).
    pub(crate) timeout: Option<Duration>,
}

impl std::fmt::Debug for DispatchOptions {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("DispatchOptions")
            .field("token", &crate::resolve::redacted(&self.token))
            .field("timeout", &self.timeout)
            .finish()
    }
}

impl DispatchOptions {
    fn resolved_timeout(&self) -> Duration {
        match self.timeout {
            Some(d) if !d.is_zero() => d,
            _ => DEFAULT_CLIENT_TIMEOUT,
        }
    }

    fn resolved_token(&self) -> Option<String> {
        self.token.clone().filter(|t| !t.is_empty())
    }
}

/// Where a remote call goes and how: made only by the start-up runtime, from a
/// callee the caller checks resolved.
#[derive(Debug, Clone)]
pub(crate) struct Endpoint {
    pub(crate) peer: PeerEntry,
    pub(crate) options: DispatchOptions,
}

impl Endpoint {
    pub(crate) fn dispatch_sync(
        &self,
        interface: &str,
        method: &str,
        args: &Map<String, Value>,
    ) -> Reply {
        dispatch_sync_by_peer(&self.peer, interface, method, args, &self.options)
    }

    pub(crate) async fn dispatch_async(
        &self,
        interface: &str,
        method: &str,
        args: &Map<String, Value>,
    ) -> Reply {
        dispatch_async_by_peer(&self.peer, interface, method, args, &self.options).await
    }
}

fn async_http_client() -> Result<&'static reqwest::Client, RpcTransportError> {
    static CLIENT: OnceLock<Result<reqwest::Client, String>> = OnceLock::new();
    let res = CLIENT.get_or_init(|| {
        reqwest::Client::builder()
            .redirect(Policy::none())
            .build()
            .map_err(|e| format!("build async http client: {e}"))
    });
    res.as_ref()
        .map_err(|msg| RpcTransportError::new(0, "", msg.clone()))
}

fn blocking_http_client() -> Result<&'static reqwest::blocking::Client, RpcTransportError> {
    static CLIENT: OnceLock<Result<reqwest::blocking::Client, String>> = OnceLock::new();
    let res = CLIENT.get_or_init(|| {
        reqwest::blocking::Client::builder()
            .redirect(Policy::none())
            .build()
            .map_err(|e| format!("build blocking http client: {e}"))
    });
    res.as_ref()
        .map_err(|msg| RpcTransportError::new(0, "", msg.clone()))
}

fn join_url(base_url: &str, interface: &str, method: &str) -> String {
    let trimmed = base_url.trim_end_matches('/');
    let path = path_for(interface, method);
    format!("{trimmed}{path}")
}

/// The start of a body that is no error envelope, or nothing when it is not
/// text: no byte is replaced.
fn truncate_utf8_body(bytes: &[u8], max_chars: usize) -> String {
    let text = std::str::from_utf8(bytes).unwrap_or_default();
    text.trim().chars().take(max_chars).collect()
}

fn map_reqwest_error(e: reqwest::Error) -> RpcError {
    if e.is_timeout() {
        RpcTransportError::timeout(e.to_string()).into()
    } else {
        RpcTransportError::new(0, "", e.to_string()).into()
    }
}

fn single_header_bytes<'a>(
    headers: &'a reqwest::header::HeaderMap,
    name: impl reqwest::header::AsHeaderName,
) -> Option<&'a [u8]> {
    let mut vals = headers.get_all(name).iter();
    let first = vals.next()?;
    if vals.next().is_some() {
        return None;
    }
    Some(first.as_bytes())
}

fn single_header_str<'a>(
    headers: &'a reqwest::header::HeaderMap,
    name: impl reqwest::header::AsHeaderName,
) -> Option<&'a str> {
    let bytes = single_header_bytes(headers, name)?;
    std::str::from_utf8(bytes).ok()
}

fn truncate_chars(text: &str, max_chars: usize) -> String {
    text.trim().chars().take(max_chars).collect()
}

fn map_non_200_status(status: u16, code: String, message: String) -> Reply {
    match status {
        401 => Err(RpcAuthError::new(401, code, message).into()),
        400 | 404 | 413 => Err(RpcContractError::new(status, code, message).into()),
        _ => Err(RpcTransportError::new(status, code, message).into()),
    }
}

fn validate_and_map_response(
    status: u16,
    version_hdr: Option<&str>,
    content_type_hdr: Option<&[u8]>,
    body: &[u8],
) -> Reply {
    let trimmed_ver = version_hdr.map(|v| v.trim_matches([' ', '\t']));
    let valid_ct = content_type_hdr.is_some_and(is_json_content_type_bytes);
    if status == 200 {
        if trimmed_ver != Some(WIRE_VERSION) {
            return Err(RpcTransportError::new(
                200,
                "",
                format!(
                    "missing or invalid {HEADER_WIRE_VERSION} header (got {:?})",
                    version_hdr.unwrap_or("")
                ),
            )
            .into());
        }
        if !valid_ct {
            let ct_display = content_type_hdr
                .map(|b| String::from_utf8_lossy(b).into_owned())
                .unwrap_or_default();
            return Err(RpcTransportError::new(
                200,
                "",
                format!("missing or invalid Content-Type header (got {ct_display:?})"),
            )
            .into());
        }
        return match parse_response_envelope(body) {
            Ok(ResponseEnvelope::Result(raw)) => Ok(raw),
            Ok(ResponseEnvelope::Error(rem, details)) => Err(CallFailure::remote(rem, details)),
            Err(msg) => Err(RpcTransportError::new(200, "", msg).into()),
        };
    }

    let (code, message) = if trimmed_ver == Some(WIRE_VERSION) && valid_ct {
        parse_error_envelope(body)
            .unwrap_or_else(|| (String::new(), truncate_utf8_body(body, 512)))
    } else {
        (String::new(), truncate_utf8_body(body, 512))
    };
    map_non_200_status(status, code, message)
}

/// The `X-Caravan-Rpc-Interface` value a caller of `interface` sends:
/// `<Interface>@<M.n.p>` for a wagon declared with a description, the bare
/// name for one without.
pub(crate) fn interface_header(interface: &str) -> String {
    match crate::wagon_metadata(interface).and_then(|m| m.version) {
        Some(version) => format!("{interface}@{version}"),
        None => interface.to_owned(),
    }
}

/// The code of the error a call gets when its wagon was compiled in an export
/// build.
pub(crate) const CODE_EXPORT_BUILD: &str = "export-build";

/// A call to a wagon compiled in an export build is not attempted: nothing is
/// sent, since the identity it would send was never checked against the code.
/// The error is the one for a fault found locally before sending (status `0`).
pub(crate) fn refuse_export_build(interface: &str) -> Result<(), RpcError> {
    let marked = inventory::iter::<crate::WagonMetadata>
        .into_iter()
        .any(|m| m.interface_name == interface && m.__export_build());
    if marked {
        return Err(RpcContractError::new(
            0,
            CODE_EXPORT_BUILD,
            crate::startup::export_build_line("call", interface),
        )
        .into());
    }
    Ok(())
}

fn encode_args_body(args: &Map<String, Value>) -> Result<Vec<u8>, RpcError> {
    encode_request_envelope(args)
        .map_err(|e| RpcContractError::new(0, CODE_BAD_ARGUMENT, e.to_string()).into())
}

/// Synchronous HTTP Wire 2 dispatcher with explicit [`DispatchOptions`].
pub(crate) fn dispatch_sync_with_options(
    base_url: &str,
    interface: &str,
    method: &str,
    args: &Map<String, Value>,
    opts: &DispatchOptions,
) -> Reply {
    refuse_export_build(interface)?;
    let body = encode_args_body(args)?;
    let url = join_url(base_url, interface, method);
    let iface_hdr = interface_header(interface);
    let token = opts.resolved_token();
    let timeout = opts.resolved_timeout();
    let trace = current_trace_context();

    let run = move || -> Reply {
        let client = blocking_http_client()?;
        let mut req = client
            .post(&url)
            .timeout(timeout)
            .header("Content-Type", "application/json")
            .header(HEADER_WIRE_VERSION, WIRE_VERSION)
            .header(HEADER_INTERFACE, &iface_hdr)
            .body(body);
        if let Some(tok) = token {
            req = req.header(HEADER_AUTHORIZATION, format!("Bearer {tok}"));
        }
        if !trace.traceparent.is_empty() {
            req = req.header(HEADER_TRACEPARENT, &trace.traceparent);
        }
        if !trace.tracestate.is_empty() {
            req = req.header(HEADER_TRACESTATE, &trace.tracestate);
        }
        let resp = req.send().map_err(map_reqwest_error)?;
        let status = resp.status().as_u16();
        let ver_hdr = single_header_str(resp.headers(), HEADER_WIRE_VERSION).map(str::to_owned);
        let ct_hdr =
            single_header_bytes(resp.headers(), reqwest::header::CONTENT_TYPE).map(<[u8]>::to_vec);
        let bytes = match resp.bytes() {
            Ok(b) => b,
            Err(e) => {
                if !e.is_timeout() && status != 200 {
                    return map_non_200_status(
                        status,
                        String::new(),
                        truncate_chars(&e.to_string(), 512),
                    );
                }
                return Err(map_reqwest_error(e).into());
            }
        };
        validate_and_map_response(status, ver_hdr.as_deref(), ct_hdr.as_deref(), &bytes)
    };

    if tokio::runtime::Handle::try_current().is_ok() {
        let trace_clone = current_trace_context();
        std::thread::scope(|s| {
            let handle = s.spawn(move || with_trace_context(trace_clone, run));
            match handle.join() {
                Ok(res) => res,
                Err(_) => Err(RpcTransportError::new(
                    0,
                    "",
                    "blocking dispatch thread panicked",
                )
                .into()),
            }
        })
    } else {
        run()
    }
}

/// Asynchronous HTTP Wire 2 dispatcher with explicit [`DispatchOptions`].
pub(crate) async fn dispatch_async_with_options(
    base_url: &str,
    interface: &str,
    method: &str,
    args: &Map<String, Value>,
    opts: &DispatchOptions,
) -> Reply {
    refuse_export_build(interface)?;
    let body = encode_args_body(args)?;
    let url = join_url(base_url, interface, method);
    let iface_hdr = interface_header(interface);
    let token = opts.resolved_token();
    let timeout = opts.resolved_timeout();
    let trace = current_trace_context();
    let client = async_http_client()?;

    let mut req = client
        .post(&url)
        .timeout(timeout)
        .header("Content-Type", "application/json")
        .header(HEADER_WIRE_VERSION, WIRE_VERSION)
        .header(HEADER_INTERFACE, &iface_hdr)
        .body(body);
    if let Some(tok) = token {
        req = req.header(HEADER_AUTHORIZATION, format!("Bearer {tok}"));
    }
    if !trace.traceparent.is_empty() {
        req = req.header(HEADER_TRACEPARENT, &trace.traceparent);
    }
    if !trace.tracestate.is_empty() {
        req = req.header(HEADER_TRACESTATE, &trace.tracestate);
    }

    let io_future = async move {
        let resp = req.send().await.map_err(map_reqwest_error)?;
        let status = resp.status().as_u16();
        let ver_hdr = single_header_str(resp.headers(), HEADER_WIRE_VERSION).map(str::to_owned);
        let ct_hdr =
            single_header_bytes(resp.headers(), reqwest::header::CONTENT_TYPE).map(<[u8]>::to_vec);
        let bytes = match resp.bytes().await {
            Ok(b) => b,
            Err(e) => {
                if !e.is_timeout() && status != 200 {
                    return map_non_200_status(
                        status,
                        String::new(),
                        truncate_chars(&e.to_string(), 512),
                    );
                }
                return Err(map_reqwest_error(e).into());
            }
        };
        validate_and_map_response(status, ver_hdr.as_deref(), ct_hdr.as_deref(), &bytes)
    };

    match tokio::time::timeout(timeout, io_future).await {
        Ok(res) => res,
        Err(_) => Err(RpcTransportError::timeout(format!(
            "request to {url} exceeded deadline of {}ms",
            timeout.as_millis()
        ))
        .into()),
    }
}

/// Unified sync entry point dispatching based on [`PeerEntry`].
pub(crate) fn dispatch_sync_by_peer(
    peer: &PeerEntry,
    interface: &str,
    method: &str,
    args: &Map<String, Value>,
    opts: &DispatchOptions,
) -> Reply {
    match peer {
        PeerEntry::Http { url } => dispatch_sync_with_options(url, interface, method, args, opts),
        PeerEntry::Lambda { function_url } => {
            dispatch_sync_sigv4(function_url, interface, method, args, opts)
        }
        PeerEntry::Inproc => Err(RpcTransportError::new(
            0,
            "",
            "caravan-rpc: inproc peer reached HTTP dispatch (internal bug)",
        )
        .into()),
    }
}

/// Unified async entry point dispatching based on [`PeerEntry`].
pub(crate) async fn dispatch_async_by_peer(
    peer: &PeerEntry,
    interface: &str,
    method: &str,
    args: &Map<String, Value>,
    opts: &DispatchOptions,
) -> Reply {
    match peer {
        PeerEntry::Http { url } => {
            dispatch_async_with_options(url, interface, method, args, opts).await
        }
        PeerEntry::Lambda { function_url } => {
            dispatch_async_sigv4(function_url, interface, method, args, opts).await
        }
        PeerEntry::Inproc => Err(RpcTransportError::new(
            0,
            "",
            "caravan-rpc: inproc peer reached HTTP dispatch (internal bug)",
        )
        .into()),
    }
}

/// Extract the AWS region from a Function URL of the form
/// `https://<id>.lambda-url.<region>.on.aws/` (with optional `:port`).
fn region_from_function_url(function_url: &str) -> Option<String> {
    let after_scheme = function_url.split("://").nth(1)?;
    let host = after_scheme.split('/').next()?.split(':').next()?;
    let parts: Vec<&str> = host.split('.').collect();
    if parts.len() >= 5 && parts[1] == "lambda-url" && parts[3] == "on" && parts[4] == "aws" {
        Some(parts[2].to_string())
    } else {
        None
    }
}

fn resolve_lambda_region(function_url: &str) -> Option<String> {
    region_from_function_url(function_url)
        .or_else(|| std::env::var("AWS_REGION").ok().filter(|s| !s.is_empty()))
        .or_else(|| {
            std::env::var("AWS_DEFAULT_REGION")
                .ok()
                .filter(|s| !s.is_empty())
        })
}

type SigV4Runtime = Result<tokio::runtime::Runtime, String>;
type RuntimeJob = Box<dyn FnOnce(&SigV4Runtime) + Send>;

fn on_sigv4_runtime(
    job: impl FnOnce(&SigV4Runtime) + Send + 'static,
) -> Result<(), RpcTransportError> {
    static RUNTIME: OnceLock<SigV4Runtime> = OnceLock::new();
    static PENDING: std::sync::Mutex<Vec<RuntimeJob>> = std::sync::Mutex::new(Vec::new());
    if let Some(ready) = RUNTIME.get() {
        job(ready);
        return Ok(());
    }
    // Concurrent cold callers share one initializer and keep their own timers.
    let mut pending = PENDING.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(ready) = RUNTIME.get() {
        drop(pending);
        job(ready);
        return Ok(());
    }
    if pending.is_empty() {
        std::thread::Builder::new()
            .name("caravan-sigv4-init".into())
            .spawn(|| {
                let ready = RUNTIME.get_or_init(|| {
                    tokio::runtime::Builder::new_multi_thread()
                        .worker_threads(2)
                        .enable_all()
                        .thread_name("caravan-rpc-sigv4")
                        .build()
                        .map_err(|e| format!("build SigV4 runtime: {e}"))
                });
                let jobs = std::mem::take(&mut *PENDING.lock().unwrap_or_else(|e| e.into_inner()));
                for job in jobs {
                    job(ready);
                }
            })
            .map_err(|e| RpcTransportError::new(0, "", format!("start SigV4 runtime: {e}")))?;
    }
    pending.push(Box::new(job));
    Ok(())
}

// An AWS config or credential provider may do blocking work during a future poll.
// Keep those polls off the executor driving the caller's timer. Dropping the wait
// cancels pending provider I/O; this worker only prepares credentials and a client.
async fn prepare_sigv4<T: Send + 'static>(
    setup: impl Future<Output = Result<T, RpcTransportError>> + Send + 'static,
) -> Result<T, RpcTransportError> {
    let (mut complete, result) = tokio::sync::oneshot::channel();
    on_sigv4_runtime(move |ready| match ready {
        Ok(runtime) => {
            runtime.spawn(async move {
                tokio::select! {
                    biased;
                    _ = complete.closed() => {}
                    prepared = setup => {
                        let _ = complete.send(prepared);
                    }
                }
            });
        }
        Err(e) => {
            let _ = complete.send(Err(RpcTransportError::new(0, "", e.clone())));
        }
    })?;
    result.await
        .map_err(|_| RpcTransportError::new(0, "", "SigV4 preparation stopped"))?
}

fn sync_sigv4_http_client() -> Result<&'static reqwest::Client, RpcTransportError> {
    static CLIENT: OnceLock<Result<reqwest::Client, String>> = OnceLock::new();
    let res = CLIENT.get_or_init(|| {
        reqwest::Client::builder()
            .redirect(Policy::none())
            .build()
            .map_err(|e| format!("build sync sigv4 http client: {e}"))
    });
    res.as_ref()
        .map_err(|msg| RpcTransportError::new(0, "", msg.clone()))
}

type CachedAwsConfig = tokio::sync::Mutex<Option<(Vec<(String, String)>, aws_config::SdkConfig)>>;

fn capture_aws_env_fingerprint() -> Vec<(String, String)> {
    let mut vars: Vec<(String, String)> = std::env::vars()
        .filter(|(k, _)| k.starts_with("AWS_"))
        .collect();
    vars.sort_unstable();
    vars
}

async fn resolve_credentials_async() -> Result<aws_credential_types::Credentials, RpcTransportError> {
    use aws_credential_types::provider::ProvideCredentials;

    static AWS_CONFIG: CachedAwsConfig = tokio::sync::Mutex::const_new(None);
    let env_key = capture_aws_env_fingerprint();
    let cfg = {
        let mut guard = AWS_CONFIG.lock().await;
        if let Some((cached_key, cached_cfg)) = guard.as_ref()
            && *cached_key == env_key
        {
            cached_cfg.clone()
        } else {
            let loaded = aws_config::defaults(aws_config::BehaviorVersion::latest())
                .load()
                .await;
            *guard = Some((env_key, loaded.clone()));
            loaded
        }
    };

    let provider = cfg
        .credentials_provider()
        .ok_or_else(|| RpcTransportError::new(0, "", "aws credentials provider missing"))?;
    provider
        .provide_credentials()
        .await
        .map_err(|e| RpcTransportError::new(0, "", format!("resolve aws credentials: {e}")))
}

fn sigv4_sign(
    function_url: &str,
    region: &str,
    body: &[u8],
    creds: &aws_credential_types::Credentials,
) -> Result<Vec<(String, String)>, RpcTransportError> {
    use aws_sigv4::http_request::{SignableBody, SignableRequest, SigningSettings, sign};
    use aws_sigv4::sign::v4;

    let identity = creds.clone().into();
    let signing_settings = SigningSettings::default();
    let signing_params: aws_sigv4::http_request::SigningParams = v4::SigningParams::builder()
        .identity(&identity)
        .region(region)
        .name("lambda")
        .time(SystemTime::now())
        .settings(signing_settings)
        .build()
        .map_err(|e| RpcTransportError::new(0, "", format!("sigv4 params: {e}")))?
        .into();

    let signable = SignableRequest::new(
        "POST",
        function_url,
        std::iter::empty(),
        SignableBody::Bytes(body),
    )
    .map_err(|e| RpcTransportError::new(0, "", format!("sigv4 signable: {e}")))?;

    let (instructions, _signature) = sign(signable, &signing_params)
        .map_err(|e| RpcTransportError::new(0, "", format!("sigv4 sign: {e}")))?
        .into_parts();
    let (signing_headers, _params) = instructions.into_parts();
    Ok(signing_headers
        .into_iter()
        .map(|h| (h.name().to_string(), h.value().to_string()))
        .collect())
}

#[allow(clippy::too_many_arguments)]
async fn execute_sigv4_call(
    use_sync_cache: bool,
    url: String,
    region: String,
    iface_hdr: String,
    body: Vec<u8>,
    trace: TraceContext,
    timeout: Duration,
    deadline: tokio::time::Instant,
) -> Reply {
    let url_for_err = url.clone();
    let make_timeout_err = move || -> CallFailure {
        RpcTransportError::timeout(format!(
            "request to {url_for_err} exceeded deadline of {}ms",
            timeout.as_millis()
        ))
        .into()
    };

    if tokio::time::Instant::now() >= deadline {
        return Err(make_timeout_err());
    }

    let make_timeout_err_inner = make_timeout_err.clone();
    let fut = async move {
        let setup = prepare_sigv4(async move {
            let client = if use_sync_cache {
                sync_sigv4_http_client()?
            } else {
                async_http_client()?
            };
            Ok((client, resolve_credentials_async().await?))
        });
        let (client, creds) = match setup.await {
            Ok(c) => c,
            Err(e) => {
                if tokio::time::Instant::now() >= deadline {
                    return Err(make_timeout_err_inner());
                }
                return Err(e.into());
            }
        };
        if tokio::time::Instant::now() >= deadline {
            return Err(make_timeout_err_inner());
        }
        let signed_headers = sigv4_sign(&url, &region, &body, &creds)?;
        let now = tokio::time::Instant::now();
        if now >= deadline {
            return Err(make_timeout_err_inner());
        }
        let remaining = deadline - now;

        let mut req = client
            .post(&url)
            .timeout(remaining)
            .header("Content-Type", "application/json")
            .header(HEADER_WIRE_VERSION, WIRE_VERSION)
            .header(HEADER_INTERFACE, &iface_hdr)
            .body(body);
        if !trace.traceparent.is_empty() {
            req = req.header(HEADER_TRACEPARENT, &trace.traceparent);
        }
        if !trace.tracestate.is_empty() {
            req = req.header(HEADER_TRACESTATE, &trace.tracestate);
        }
        for (name, value) in signed_headers {
            req = req.header(name, value);
        }
        if tokio::time::Instant::now() >= deadline {
            return Err(make_timeout_err_inner());
        }
        let resp = req.send().await.map_err(|e| {
            if e.is_timeout() || tokio::time::Instant::now() >= deadline {
                make_timeout_err_inner()
            } else {
                map_reqwest_error(e).into()
            }
        })?;
        let status = resp.status().as_u16();
        let ver_hdr = single_header_str(resp.headers(), HEADER_WIRE_VERSION).map(str::to_owned);
        let ct_hdr =
            single_header_bytes(resp.headers(), reqwest::header::CONTENT_TYPE).map(<[u8]>::to_vec);
        let bytes = match resp.bytes().await {
            Ok(b) => b,
            Err(e) => {
                if e.is_timeout() || tokio::time::Instant::now() >= deadline {
                    return Err(make_timeout_err_inner());
                }
                if status != 200 {
                    return map_non_200_status(
                        status,
                        String::new(),
                        truncate_chars(&e.to_string(), 512),
                    );
                }
                return Err(map_reqwest_error(e).into());
            }
        };
        validate_and_map_response(status, ver_hdr.as_deref(), ct_hdr.as_deref(), &bytes)
    };

    match tokio::time::timeout_at(deadline, fut).await {
        Ok(res) => res,
        Err(_) => Err(make_timeout_err()),
    }
}

/// Synchronous Lambda Function URL SigV4 Wire 2 dispatcher.
pub(crate) fn dispatch_sync_sigv4(
    function_url: &str,
    interface: &str,
    method: &str,
    args: &Map<String, Value>,
    opts: &DispatchOptions,
) -> Reply {
    refuse_export_build(interface)?;
    let timeout = opts.resolved_timeout();
    let deadline = tokio::time::Instant::from_std(
        std::time::Instant::now()
            .checked_add(timeout)
            .unwrap_or_else(|| std::time::Instant::now() + DEFAULT_CLIENT_TIMEOUT),
    );
    let body = encode_args_body(args)?;
    let url = join_url(function_url, interface, method);
    let region = resolve_lambda_region(function_url)
        .ok_or_else(|| RpcTransportError::new(0, "", format!("can't extract region from {url}")))?;
    let iface_hdr = interface_header(interface);
    let trace = current_trace_context();

    let (complete, result) = std::sync::mpsc::sync_channel(1);
    on_sigv4_runtime(move |ready| match ready {
        Ok(rt) => {
            rt.spawn(async move {
                let reply = execute_sigv4_call(
                    true, url, region, iface_hdr, body, trace, timeout, deadline,
                )
                .await;
                let _ = complete.send(reply);
            });
        }
        Err(e) => {
            let _ = complete.send(Err(RpcTransportError::new(0, "", e.clone()).into()));
        }
    })?;
    match result.recv_timeout(deadline.saturating_duration_since(tokio::time::Instant::now())) {
        Ok(reply) => reply,
        Err(std::sync::mpsc::RecvTimeoutError::Timeout) => Err(RpcTransportError::timeout(format!(
            "request to {function_url} exceeded deadline of {}ms",
            timeout.as_millis()
        )).into()),
        Err(std::sync::mpsc::RecvTimeoutError::Disconnected) => {
            Err(RpcTransportError::new(0, "", "SigV4 dispatch worker stopped").into())
        }
    }
}

/// Asynchronous Lambda Function URL SigV4 Wire 2 dispatcher.
pub(crate) async fn dispatch_async_sigv4(
    function_url: &str,
    interface: &str,
    method: &str,
    args: &Map<String, Value>,
    opts: &DispatchOptions,
) -> Reply {
    refuse_export_build(interface)?;
    let timeout = opts.resolved_timeout();
    let deadline = tokio::time::Instant::from_std(
        std::time::Instant::now()
            .checked_add(timeout)
            .unwrap_or_else(|| std::time::Instant::now() + DEFAULT_CLIENT_TIMEOUT),
    );
    let body = encode_args_body(args)?;
    let url = join_url(function_url, interface, method);
    let region = resolve_lambda_region(function_url)
        .ok_or_else(|| RpcTransportError::new(0, "", format!("can't extract region from {url}")))?;
    let iface_hdr = interface_header(interface);
    let trace = current_trace_context();
    execute_sigv4_call(
        false, url, region, iface_hdr, body, trace, timeout, deadline,
    )
    .await
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test(flavor = "current_thread")]
    async fn blocking_sigv4_setup_keeps_timer_live_and_cancels_pending_lookup() {
        let (started, entered) = tokio::sync::oneshot::channel();
        let (release, blocked) = std::sync::mpsc::channel();
        let (lookup, dropped) = tokio::sync::oneshot::channel::<()>();
        let mut task = tokio::spawn(prepare_sigv4(async move {
            let _lookup_lifetime = lookup;
            started.send(()).unwrap();
            blocked.recv_timeout(Duration::from_secs(2)).expect("setup release");
            std::future::pending::<Result<(), RpcTransportError>>().await
        }));
        entered.await.unwrap();
        assert!(
            tokio::time::timeout(Duration::from_millis(20), &mut task).await.is_err()
        );
        task.abort();
        assert!(task.await.unwrap_err().is_cancelled());
        release.send(()).unwrap();
        assert!(
            tokio::time::timeout(Duration::from_secs(2), dropped).await.unwrap().is_err()
        );
    }

    #[test]
    fn sigv4_setup_supports_callers_with_one_blocking_thread() {
        let runtime = tokio::runtime::Builder::new_current_thread()
            .max_blocking_threads(1)
            .enable_all()
            .build()
            .unwrap();
        runtime.block_on(async {
            let setup = prepare_sigv4(async {
                Ok(tokio::task::spawn_blocking(|| 42).await.unwrap())
            });
            let value = tokio::time::timeout(Duration::from_secs(2), setup).await.unwrap().unwrap();
            assert_eq!(value, 42);
        });
    }

    inventory::submit! {
        crate::WagonMetadata::__new("MarkedForExportUnit", Some("1.0.0")).__in_export_build()
    }

    const EXPORT_LINE: &str = "caravan-rpc: cannot call: this executable was built with CARAVAN_EXPORT set (wagon MarkedForExportUnit); such a build only writes the interface description; build again without CARAVAN_EXPORT";

    fn assert_export_refusal(result: Reply) {
        match result.map_err(CallFailure::into_error) {
            Err(RpcError::Contract(e)) => {
                assert_eq!(e.status, 0);
                assert_eq!(e.code, "export-build");
                assert_eq!(e.message, EXPORT_LINE);
            }
            other => panic!("expected the export-build refusal, got {other:?}"),
        }
    }

    /// Every path that sends a call stops first when the wagon was compiled in
    /// an export build. The addresses are unreachable, so a call that was sent
    /// would fail some other way.
    #[tokio::test]
    async fn a_call_to_a_wagon_built_for_export_is_not_attempted_on_any_path() {
        let args = Map::new();
        let opts = DispatchOptions::default();
        let name = "MarkedForExportUnit";
        assert_export_refusal(dispatch_sync_with_options("http://127.0.0.1:1", name, "ping", &args, &opts));
        assert_export_refusal(dispatch_async_with_options("http://127.0.0.1:1", name, "ping", &args, &opts).await);
        let lambda = "https://abc.lambda-url.us-east-1.on.aws";
        assert_export_refusal(dispatch_sync_sigv4(lambda, name, "ping", &args, &opts));
        assert_export_refusal(dispatch_async_sigv4(lambda, name, "ping", &args, &opts).await);
        assert_eq!(
            crate::startup::export_build_wagon(),
            Some(name),
            "the mark is read from the registered metadata"
        );
    }

    #[test]
    fn an_interface_without_a_description_sends_its_bare_name() {
        assert_eq!(interface_header("Embedder"), "Embedder");
        assert_eq!(interface_header("NoSuchInterface"), "NoSuchInterface");
    }

    #[test]
    fn url_joining_trims_trailing_slash() {
        assert_eq!(
            join_url("http://embedder:8080/", "Embedder", "embed_one"),
            "http://embedder:8080/_caravan/rpc/Embedder/embed_one"
        );
        assert_eq!(
            join_url("http://embedder:8080", "Embedder", "embed_one"),
            "http://embedder:8080/_caravan/rpc/Embedder/embed_one"
        );
    }

    /// A remote error keeps its details' text as it arrived, beside the
    /// `serde_json::Value` of `RpcRemoteError::details`.
    #[test]
    fn a_remote_error_keeps_its_details_text() {
        for details in ["-0", "0", "-0.0", "-0e0", "{\"n\":[-0, 1.50]}", "null"] {
            let body = format!(
                "{{\"ok\":false,\"error\":{{\"code\":\"E\",\"message\":\"m\",\"details\":{details}}}}}"
            );
            let failure = super::validate_and_map_response(
                200,
                Some("2"),
                Some(b"application/json"),
                body.as_bytes(),
            )
            .unwrap_err();
            let (error, text) = failure.into_parts();
            assert_eq!(text.as_deref(), Some(details));
            let RpcError::Remote(remote) = error else {
                panic!("a remote error");
            };
            assert_eq!(remote.details, Some(serde_json::from_str(details).unwrap()));
        }
        let failure = super::validate_and_map_response(
            200,
            Some("2"),
            Some(b"application/json"),
            br#"{"ok":false,"error":{"code":"E","message":"m"}}"#,
        )
        .unwrap_err();
        assert!(failure.into_parts().1.is_none());
    }

    #[test]
    fn status_mapping_matches_wire_v2() {
        fn validate_and_map_response(
            status: u16,
            version: Option<&str>,
            content_type: Option<&str>,
            body: &[u8],
        ) -> Result<Box<str>, RpcError> {
            super::validate_and_map_response(status, version, content_type.map(str::as_bytes), body)
                .map_err(CallFailure::into_error)
        }
        let ok_res = validate_and_map_response(
            200,
            Some("2"),
            Some("application/json"),
            br#"{"ok":true,"result":42}"#,
        )
        .unwrap();
        assert_eq!(&*ok_res, "42");

        let rem_err = validate_and_map_response(
            200,
            Some("2"),
            Some("application/json"),
            br#"{"ok":false,"error":{"code":"CardDeclined","message":"nope"}}"#,
        )
        .unwrap_err();
        assert!(matches!(rem_err, RpcError::Remote(_)));

        // Missing header on 200 -> Transport
        let missing_ver = validate_and_map_response(
            200,
            None,
            Some("application/json"),
            br#"{"ok":true,"result":null}"#,
        )
        .unwrap_err();
        assert!(matches!(
            missing_ver,
            RpcError::Transport(RpcTransportError { status: 200, .. })
        ));

        // 401 -> Auth
        let auth = validate_and_map_response(
            401,
            Some("2"),
            Some("application/json"),
            br#"{"ok":false,"error":{"code":"unauthenticated","message":"denied"}}"#,
        )
        .unwrap_err();
        assert!(matches!(auth, RpcError::Auth(_)));

        // 400 / 404 / 413 -> Contract
        for status in [400_u16, 404, 413] {
            let err = validate_and_map_response(
                status,
                Some("2"),
                Some("application/json"),
                br#"{"ok":false,"error":{"code":"bad-request","message":"bad"}}"#,
            )
            .unwrap_err();
            assert!(matches!(err, RpcError::Contract(_)));
        }

        // A body that is no envelope is the message when it is text.
        for (body, message) in [(&b" Bad Gateway\n"[..], "Bad Gateway"), (b"\xff\xfe bad", "")] {
            match validate_and_map_response(502, None, None, body).unwrap_err() {
                RpcError::Transport(e) => assert_eq!((e.status, e.code.as_str(), e.message.as_str()), (502, "", message)),
                other => panic!("{other:?}"),
            }
        }

        // 307 / 500 / 503 -> Transport
        for status in [307_u16, 500, 503] {
            let err = validate_and_map_response(
                status,
                Some("2"),
                Some("application/json"),
                br#"{"ok":false,"error":{"code":"internal","message":"err"}}"#,
            )
            .unwrap_err();
            assert!(matches!(err, RpcError::Transport(_)));
        }
    }

    #[test]
    fn region_extracted_from_function_url() {
        assert_eq!(
            region_from_function_url("https://abc123.lambda-url.us-east-1.on.aws/").as_deref(),
            Some("us-east-1")
        );
        assert_eq!(
            region_from_function_url(
                "https://abc123.lambda-url.ap-southeast-2.on.aws/_caravan/rpc/X/m"
            )
            .as_deref(),
            Some("ap-southeast-2")
        );
        assert_eq!(
            region_from_function_url("https://example.com/").as_deref(),
            None
        );
    }
}
