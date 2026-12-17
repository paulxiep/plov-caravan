//! A JSON number's text becomes the double it denotes, correctly rounded, on
//! every path: a provider decoding arguments, a caller decoding results, and
//! a default the description states. Checked against `str::parse::<f64>`,
//! which is correctly rounded, over decimals whose nearest double an
//! approximate parse misses (17 significant digits and more).
//!
//! The described wagon is the shared vector `number-ties.interface.json`:
//! decimals halfway between two shortest spellings, the layout thresholds,
//! and `0.1`. A call that leaves every argument out and a call that passes the
//! file's defaults reach the provider as the same values.

#![cfg(all(feature = "client", feature = "server"))]

mod support;

use std::collections::HashMap;
use std::sync::{Arc, OnceLock};

use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, client_with, provide, wagon};
use serde_json::{Value, json};

mod exported;

/// The described wagon: its provider answers with the bits of what it got.
#[wagon(description = "../../../../conformance/wire/testdata/canonical/accept/number-ties.interface.json")]
pub trait Numbers: Send + Sync {
    #[allow(clippy::too_many_arguments, clippy::excessive_precision)]
    fn tune(
        &self,
        #[default = 1000000000000000.25] tie: f64,
        #[default = -1000000000000000.25] tie_negative: f64,
        #[default = 1000000000000014.75] tie_upper: f64,
        #[default = 100000000000000.125] tie_cents: f64,
        #[default = 1.00000762939453125] tie_small: f64,
        #[default = 999999999999999900000.0] below_e21: f64,
        #[default = 1e21] e21: f64,
        #[default = 1e-6] micro: f64,
        #[default = 9.999999999999997e-7] below_micro: f64,
        #[default = 1e-7] e_minus_7: f64,
        #[default = 9007199254740991.0] safe: f64,
        #[default = 9007199254740992.0] above_safe: f64,
        #[default = 5e-324] smallest: f64,
        #[default = 1.7976931348623157e308] largest: f64,
        #[default = 0.1] tenth: f64,
        #[default = vec![1000000000000000.25, 100000000000000.125, 0.1]] ties: Vec<f64>,
        #[default(json = "{\"a\": 1000000000000000.2, \"b\": 1e+21}")] weights: HashMap<String, f64>,
    ) -> Result<(), RpcError>;
}

/// A wagon with no description, for single values.
#[wagon]
pub trait Echo: Send + Sync {
    /// The bits of the double received, in hexadecimal.
    fn bits(&self, x: f64) -> Result<String, RpcError>;
    /// The bits of the `f32` received, in hexadecimal.
    fn single_bits(&self, x: f32) -> Result<String, RpcError>;
    /// The double whose bits are given, as a result.
    fn from_bits(&self, bits: String) -> Result<f64, RpcError>;
    /// The bits of every number received, in order.
    fn list_bits(&self, xs: Vec<f64>) -> Result<Vec<String>, RpcError>;
}

static SEEN: OnceLock<std::sync::Mutex<Vec<String>>> = OnceLock::new();

fn seen() -> &'static std::sync::Mutex<Vec<String>> {
    SEEN.get_or_init(Default::default)
}

fn hex(x: f64) -> String {
    format!("{:016x}", x.to_bits())
}

struct Provider;

impl Numbers for Provider {
    #[allow(clippy::too_many_arguments)]
    fn tune(
        &self,
        tie: f64,
        tie_negative: f64,
        tie_upper: f64,
        tie_cents: f64,
        tie_small: f64,
        below_e21: f64,
        e21: f64,
        micro: f64,
        below_micro: f64,
        e_minus_7: f64,
        safe: f64,
        above_safe: f64,
        smallest: f64,
        largest: f64,
        tenth: f64,
        ties: Vec<f64>,
        weights: HashMap<String, f64>,
    ) -> Result<(), RpcError> {
        let mut got: Vec<String> = [
            tie, tie_negative, tie_upper, tie_cents, tie_small, below_e21, e21, micro, below_micro,
            e_minus_7, safe, above_safe, smallest, largest, tenth,
        ]
        .iter()
        .map(|x| hex(*x))
        .collect();
        got.extend(ties.iter().map(|x| hex(*x)));
        got.push(hex(weights["a"]));
        got.push(hex(weights["b"]));
        *seen().lock().unwrap() = got;
        Ok(())
    }
}

impl Echo for Provider {
    fn bits(&self, x: f64) -> Result<String, RpcError> {
        Ok(hex(x))
    }

    fn single_bits(&self, x: f32) -> Result<String, RpcError> {
        Ok(format!("{:08x}", x.to_bits()))
    }

    fn from_bits(&self, bits: String) -> Result<f64, RpcError> {
        Ok(f64::from_bits(u64::from_str_radix(&bits, 16).unwrap()))
    }

    fn list_bits(&self, xs: Vec<f64>) -> Result<Vec<String>, RpcError> {
        Ok(xs.iter().map(|x| hex(*x)).collect())
    }
}

/// Both wagons served on a loopback port; the base address.
fn base() -> &'static str {
    static BASE: OnceLock<String> = OnceLock::new();
    BASE.get_or_init(|| {
        // SAFETY: the first thing the tests do, before the server's threads.
        unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
        provide::<dyn Numbers>(Arc::new(Provider));
        provide::<dyn Echo>(Arc::new(Provider));
        let mounted = Mount::new()
            .interface::<dyn Numbers>()
            .interface::<dyn Echo>()
            .build()
            .expect("the serving checks pass");
        let listener = std::net::TcpListener::bind("127.0.0.1:0").expect("bind");
        let port = listener.local_addr().expect("address").port();
        listener.set_nonblocking(true).expect("non-blocking");
        std::thread::spawn(move || {
            let runtime = tokio::runtime::Builder::new_multi_thread()
                .enable_all()
                .build()
                .expect("runtime");
            runtime.block_on(async move {
                let listener = tokio::net::TcpListener::from_std(listener).expect("listener");
                axum::serve(listener, mounted.routes::<()>()).await.expect("serve");
            });
        });
        format!("http://127.0.0.1:{port}")
    })
}

/// A raw call whose body is `body` exactly, as text: the status and the
/// response body.
fn raw(interface: &str, method: &str, body: String) -> (u16, Value) {
    let identity = if interface == "Numbers" {
        "Numbers@1.0.0"
    } else {
        interface
    };
    let response = reqwest::blocking::Client::new()
        .post(format!("{}/_caravan/rpc/{interface}/{method}", base()))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", identity)
        .body(body)
        .send()
        .expect("a raw call");
    let status = response.status().as_u16();
    (status, support::answer(status, &response.bytes().expect("a body")))
}

/// Decimal texts: a value halfway between two shortest spellings, spelled
/// three ways, two decimals an approximate parse is known to miss, and random
/// decimals of 17 to 20 significant digits across the whole exponent range.
fn decimals(n: usize) -> Vec<String> {
    let mut state: u64 = 0x0DDB_1A5E_5BAD_5EED;
    let mut next = move || {
        state ^= state >> 12;
        state ^= state << 25;
        state ^= state >> 27;
        state.wrapping_mul(0x2545_F491_4F6C_DD1D)
    };
    let mut out = vec![
        "1000000000000000.2".to_string(),
        "1000000000000000.25".to_string(),
        "1000000000000000.3".to_string(),
        "7.46961926086926e-202".to_string(),
        "3766693.7694674182".to_string(),
    ];
    while out.len() < n {
        let digits = 17 + (next() % 4) as usize;
        let mut s = String::new();
        s.push(char::from(b'1' + (next() % 9) as u8));
        for _ in 1..digits {
            s.push(char::from(b'0' + (next() % 10) as u8));
        }
        let text = if next() % 2 == 0 {
            let exponent = (next() % 600) as i64 - 300;
            format!("{}.{}e{exponent}", &s[..1], &s[1..])
        } else {
            let point = 1 + (next() % (digits as u64 - 1)) as usize;
            format!("{}.{}", &s[..point], &s[point..])
        };
        out.push(if next() % 3 == 0 { format!("-{text}") } else { text });
    }
    out
}

#[test]
fn a_provider_decodes_each_argument_to_the_nearest_double() {
    let texts = decimals(3000);
    let mut differ = Vec::new();
    for text in &texts {
        let (status, body) = raw("Echo", "bits", format!("{{\"args\": {{\"x\": {text}}}}}"));
        assert_eq!(status, 200, "{text}: {body}");
        let want = hex(text.parse::<f64>().unwrap());
        if body["result"] != want {
            differ.push(format!("{text}: got {} want {want}", body["result"]));
        }
    }
    assert!(differ.is_empty(), "{} of {} decoded to another double: {:?}", differ.len(), texts.len(), &differ[..differ.len().min(10)]);
    // A list of them in one argument, too.
    let list = texts[..200].join(", ");
    let (status, body) = raw("Echo", "list_bits", format!("{{\"args\": {{\"xs\": [{list}]}}}}"));
    assert_eq!(status, 200, "{body}");
    let want: Vec<String> = texts[..200].iter().map(|t| hex(t.parse().unwrap())).collect();
    assert_eq!(body["result"], json!(want));
}

#[test]
fn an_f32_argument_is_the_f32_nearest_its_nearest_double() {
    for text in ["0.1", "1.0000000596046448", "3.4028235e38", "1e-45", "16777217"] {
        let (status, body) = raw("Echo", "single_bits", format!("{{\"args\": {{\"x\": {text}}}}}"));
        assert_eq!(status, 200, "{text}: {body}");
        let want = format!("{:08x}", (text.parse::<f64>().unwrap() as f32).to_bits());
        assert_eq!(body["result"], want, "{text}");
    }
}

#[test]
fn a_caller_decodes_each_result_to_the_double_the_provider_sent() {
    let client = client_with::<EchoHttpClient>(ClientOptions::new().url(base())).expect("the client");
    let mut state: u64 = 0x1234_5678_9ABC_DEF1;
    let mut checked = 0;
    for _ in 0..2000 {
        state ^= state >> 12;
        state ^= state << 25;
        state ^= state >> 27;
        let x = f64::from_bits(state.wrapping_mul(0x2545_F491_4F6C_DD1D));
        if !x.is_finite() {
            continue;
        }
        let got = client.from_bits_call(hex(x)).send().expect("a call");
        assert_eq!(hex(got), hex(x), "{x:e}");
        checked += 1;
    }
    for text in decimals(200) {
        let x: f64 = text.parse().unwrap();
        assert_eq!(hex(client.from_bits_call(hex(x)).send().unwrap()), hex(x), "{text}");
    }
    assert!(checked > 1900);
}

/// The defaults the provider applies when every argument is left out, and
/// the values it decodes when a caller passes the file's defaults: the same
/// bits, and the file's numbers.
#[test]
fn defaults_left_out_and_defaults_passed_reach_the_provider_alike() {
    let file: Value = serde_json::from_slice(
        &std::fs::read(
            std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("../../../conformance/wire/testdata/canonical/accept/number-ties.interface.json"),
        )
        .unwrap(),
    )
    .unwrap();
    let (status, body) = raw("Numbers", "tune", "{\"args\": {}}".to_string());
    assert_eq!(status, 200, "{body}");
    let left_out = seen().lock().unwrap().clone();

    // Every default, passed as the file spells it.
    let raw_file = String::from_utf8(
        std::fs::read(
            std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("../../../conformance/wire/testdata/canonical/accept/number-ties.interface.json"),
        )
        .unwrap(),
    )
    .unwrap();
    let mut args = Vec::new();
    for param in file["methods"][0]["params"].as_array().unwrap() {
        let name = param["name"].as_str().unwrap();
        // The default's own text, cut from the file, so nothing re-spells it.
        let marker = format!("\"name\": \"{name}\",");
        let at = raw_file.find(&marker).unwrap();
        let start = raw_file[..at].rfind("\"default\": ").unwrap() + "\"default\": ".len();
        let text = raw_file[start..at].trim_end().trim_end_matches(',');
        args.push(format!("\"{name}\": {text}"));
    }
    let (status, body) = raw("Numbers", "tune", format!("{{\"args\": {{{}}}}}", args.join(", ")));
    assert_eq!(status, 200, "{body}");
    let passed = seen().lock().unwrap().clone();
    assert_eq!(left_out, passed, "the defaults applied differ from the file's defaults passed");

    // And each is the file's number, read correctly rounded.
    let doubles = [
        "1000000000000000.2", "-1000000000000000.2", "1000000000000014.8", "100000000000000.12",
        "1.0000076293945312", "999999999999999900000", "1e+21", "0.000001", "9.999999999999997e-7",
        "1e-7", "9007199254740991", "9007199254740992", "5e-324", "1.7976931348623157e+308", "0.1",
    ];
    let mut want: Vec<String> = doubles.iter().map(|t| hex(t.parse().unwrap())).collect();
    for t in ["1000000000000000.2", "100000000000000.12", "0.1", "1000000000000000.2", "1e+21"] {
        want.push(hex(t.parse().unwrap()));
    }
    assert_eq!(passed, want);
}

#[test]
fn the_export_writes_the_vector_byte_for_byte() {
    let committed = std::fs::read(
        std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../../conformance/wire/testdata/canonical/accept/number-ties.interface.json"),
    )
    .unwrap();
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("numbers.interface.json");
    exported::export_to::<dyn Numbers>(&path, Some("1.0.0")).expect("the export");
    let written = std::fs::read(&path).unwrap();
    assert!(written == committed, "{}", String::from_utf8_lossy(&written));
    assert_eq!(
        caravan_rpc::__macro_support::digest::digest(&written),
        "sha256:afff372e81d8e7e68a1e9bf5879093a58ae506ee4e2f7e77c6cbc74ade484733"
    );
}
