// Every form of a parameter default the build compares with the description,
// each against the file's value, and the provider applies each when a caller
// leaves the argument out. Values are compared as JSON values: `1.0` is the
// file's `1`, a struct or an enum value or a map is written as JSON.
#[path = "../support/loopback.rs"]
mod loopback;

use std::collections::{BTreeMap, HashMap};
use std::sync::Arc;

use caravan_rpc::{RpcError, WireShape, provide, wagon};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub enum Mode {
    #[serde(rename = "fast")]
    Fast,
    #[serde(rename = "slow")]
    Slow,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Limits {
    pub max: i64,
    pub min: i64,
}

#[wagon(description = "../descriptions/tuning.interface.json")]
pub trait Tuning: Send + Sync {
    fn configure(
        &self,
        #[default = 3] retries: i64,
        #[default = 2.5] timeout: f64,
        #[default = 1.0] scale: f64,
        #[default = false] verbose: bool,
        #[default = "plain".to_string()] label: String,
        #[default = String::new()] owner: String,
        #[default = None] note: Option<String>,
        #[default = Vec::new()] tags: Vec<String>,
        #[default = vec![1, 2, 3]] levels: Vec<i64>,
        #[default = -5] offset: i64,
        #[default = Vec::new()] payload: Vec<u8>,
        #[default = vec![72, 105]] greeting_bytes: Vec<u8>,
        #[default(json = "\"fast\"")] mode: Mode,
        #[default(json = "{\"min\": 1, \"max\": 10}")] limits: Limits,
        #[default(json = "{\"b\": 1, \"a\": 0.5}")] weights: HashMap<String, f64>,
        #[default = "Say \"hi\"\\ \n\t\u{1} é 日本語 😀".to_string()] title: String,
        #[default = 9007199254740991] big: i64,
        #[default = "hello".to_owned()] owned: String,
        #[default = "bye".into()] converted: String,
        #[default = String::from("from")] built: String,
        #[default = Some(7)] maybe: Option<i64>,
        #[default = 1e21] huge: f64,
        #[default = vec![vec![1], Vec::new()]] grid: Vec<Vec<i64>>,
        required_last: String,
    ) -> Result<String, RpcError>;
}

#[derive(Debug, PartialEq)]
#[allow(dead_code)]
struct Seen {
    retries: i64,
    timeout: f64,
    scale: f64,
    verbose: bool,
    label: String,
    owner: String,
    note: Option<String>,
    tags: Vec<String>,
    levels: Vec<i64>,
    offset: i64,
    payload: Vec<u8>,
    greeting_bytes: Vec<u8>,
    mode: Mode,
    limits: Limits,
    weights: BTreeMap<String, f64>,
    title: String,
    big: i64,
    owned: String,
    converted: String,
    built: String,
    maybe: Option<i64>,
    huge: f64,
    grid: Vec<Vec<i64>>,
    required_last: String,
}

struct Provider;

impl Tuning for Provider {
    fn configure(
        &self,
        retries: i64,
        timeout: f64,
        scale: f64,
        verbose: bool,
        label: String,
        owner: String,
        note: Option<String>,
        tags: Vec<String>,
        levels: Vec<i64>,
        offset: i64,
        payload: Vec<u8>,
        greeting_bytes: Vec<u8>,
        mode: Mode,
        limits: Limits,
        weights: HashMap<String, f64>,
        title: String,
        big: i64,
        owned: String,
        converted: String,
        built: String,
        maybe: Option<i64>,
        huge: f64,
        grid: Vec<Vec<i64>>,
        required_last: String,
    ) -> Result<String, RpcError> {
        Ok(format!(
            "{:?}",
            Seen {
                retries,
                timeout,
                scale,
                verbose,
                label,
                owner,
                note,
                tags,
                levels,
                offset,
                payload,
                greeting_bytes,
                mode,
                limits,
                weights: weights.into_iter().collect(),
                title,
                big,
                owned,
                converted,
                built,
                maybe,
                huge,
                grid,
                required_last,
            }
        ))
    }
}

fn defaults(required_last: &str) -> Seen {
    Seen {
        retries: 3,
        timeout: 2.5,
        scale: 1.0,
        verbose: false,
        label: "plain".to_string(),
        owner: String::new(),
        note: None,
        tags: Vec::new(),
        levels: vec![1, 2, 3],
        offset: -5,
        payload: Vec::new(),
        greeting_bytes: b"Hi".to_vec(),
        mode: Mode::Fast,
        limits: Limits { max: 10, min: 1 },
        weights: BTreeMap::from([("a".to_string(), 0.5), ("b".to_string(), 1.0)]),
        title: "Say \"hi\"\\ \n\t\u{1} é 日本語 😀".to_string(),
        big: 9_007_199_254_740_991,
        owned: "hello".to_string(),
        converted: "bye".to_string(),
        built: "from".to_string(),
        maybe: Some(7),
        huge: 1e21,
        grid: vec![vec![1], Vec::new()],
        required_last: required_last.to_string(),
    }
}

fn call(base: &str, args: Value) -> String {
    let text = reqwest::blocking::Client::new()
        .post(format!("{base}/_caravan/rpc/Tuning/configure"))
        .header("Content-Type", "application/json")
        .header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", "Tuning@1.0.0")
        .body(json!({ "args": args }).to_string())
        .send()
        .expect("a raw call")
        .text()
        .expect("a body");
    let answer: Value = serde_json::from_str(&text).expect("JSON");
    assert_eq!(answer["ok"], json!(true), "{text}");
    answer["result"].as_str().expect("a string result").to_string()
}

fn main() {
    provide::<dyn Tuning>(Arc::new(Provider));
    let base = loopback::serve::<dyn Tuning>();

    // Every optional argument left out: each takes its default.
    let seen = call(&base, json!({ "required_last": "z" }));
    assert_eq!(seen, format!("{:?}", defaults("z")));

    // Some given: those are used, the rest are still the defaults.
    let seen = call(
        &base,
        json!({
            "required_last": "z",
            "retries": 9,
            "mode": "slow",
            "limits": {"max": 5, "min": 4},
            "payload": "AQID",
            "note": "n",
        }),
    );
    let mut expected = defaults("z");
    expected.retries = 9;
    expected.mode = Mode::Slow;
    expected.limits = Limits { max: 5, min: 4 };
    expected.payload = vec![1, 2, 3];
    expected.note = Some("n".to_string());
    assert_eq!(seen, format!("{:?}", expected));
}
