//! The pure resolver against the shared start-up vectors
//! (`conformance/vectors/startup.json`).
//!
//! The cases are read from the vector file, not copied: every SDK runs the same
//! casing, resolve and sequence cases and must make the same choices.

mod support;

use std::collections::BTreeMap;
use std::path::PathBuf;

use caravan_rpc::resolve::{
    self, ClientArgs, Explicit, Inputs, Phase, RefusalCode, Registration, Runtime, ServeArgs,
    Settings, Snapshot, Refusal,
};
use serde_json::Value;

fn suite() -> Value {
    let path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../../conformance/vectors/startup.json");
    let text = std::fs::read_to_string(&path).expect("read startup.json");
    serde_json::from_str(&text).expect("parse startup.json")
}

fn registration(r: &Value) -> Registration {
    let keys = r.as_object().expect("a registration is an object").keys();
    for key in keys {
        assert!(
            ["interface", "provided", "version"].contains(&key.as_str()),
            "unknown registration field {key:?}"
        );
    }
    Registration {
        interface: r["interface"].as_str().expect("interface").to_string(),
        provided: r["provided"].as_bool().expect("provided"),
        version: r["version"].as_str().map(str::to_string),
    }
}

fn registrations(case: &Value) -> Vec<Registration> {
    case["registrations"]
        .as_array()
        .expect("registrations")
        .iter()
        .map(registration)
        .collect()
}

fn settings(case: &Value) -> Settings {
    case["settings"]
        .as_object()
        .expect("settings")
        .iter()
        .map(|(k, v)| (k.clone(), v.as_str().expect("a setting is a string").to_string()))
        .collect()
}

fn runtime(case: &Value) -> Runtime {
    match case["runtime"].as_str() {
        Some("process") => Runtime::Process,
        Some("function") => Runtime::Function,
        other => panic!("unknown runtime {other:?}"),
    }
}

fn phase(raw: &Value, serving: Option<&Value>) -> Phase {
    match raw.as_str() {
        Some("client") => Phase::Client {
            serving: serving.map(|s| {
                s.as_array()
                    .expect("serving is a list")
                    .iter()
                    .map(|n| n.as_str().expect("an interface name").to_string())
                    .collect()
            }),
        },
        Some("serve") => {
            assert!(serving.is_none(), "serving is an input of phase client");
            Phase::Serve
        }
        other => panic!("unknown phase {other:?}"),
    }
}

fn explicit(raw: Option<&Value>) -> Explicit {
    let Some(raw) = raw else {
        return Explicit::default();
    };
    let clients: BTreeMap<String, ClientArgs> = raw
        .get("clients")
        .and_then(Value::as_object)
        .map(|clients| {
            clients
                .iter()
                .map(|(name, args)| {
                    (
                        name.clone(),
                        ClientArgs {
                            url: args.get("url").and_then(Value::as_str).map(str::to_string),
                            token: args.get("token").and_then(Value::as_str).map(str::to_string),
                            timeout_ms: args.get("timeout_ms").and_then(Value::as_f64),
                        },
                    )
                })
                .collect()
        })
        .unwrap_or_default();
    let names = |v: &Value| -> Vec<String> {
        v.get("interfaces")
            .and_then(Value::as_array)
            .map(|a| a.iter().map(|n| n.as_str().unwrap().to_string()).collect())
            .unwrap_or_default()
    };
    let serve = if let Some(s) = raw.get("serve") {
        Some(ServeArgs {
            mounted: false,
            interfaces: names(s),
            port: s.get("port").and_then(Value::as_u64).map(|p| p as u16),
            host: s.get("host").and_then(Value::as_str).map(str::to_string),
            max_body_bytes: s.get("maxBodyBytes").and_then(Value::as_u64),
        })
    } else {
        raw.get("mount").map(|m| ServeArgs {
            mounted: true,
            interfaces: names(m),
            ..ServeArgs::default()
        })
    };
    Explicit { clients, serve }
}

/// JSON equality where numbers compare by value (`500` equals `500.0`).
fn same(a: &Value, b: &Value) -> bool {
    match (a, b) {
        (Value::Number(x), Value::Number(y)) => x.as_f64() == y.as_f64(),
        (Value::Array(x), Value::Array(y)) => {
            x.len() == y.len() && x.iter().zip(y).all(|(p, q)| same(p, q))
        }
        (Value::Object(x), Value::Object(y)) => {
            x.len() == y.len() && x.iter().all(|(k, v)| y.get(k).is_some_and(|w| same(v, w)))
        }
        _ => a == b,
    }
}

fn check(result: &Result<Snapshot, Refusal>, expect: &Value, at: &str) {
    match expect["outcome"].as_str() {
        Some("refusal") => {
            let refusal = result
                .as_ref()
                .err()
                .unwrap_or_else(|| panic!("{at}: expected a refusal, got {result:?}"));
            let mut want = expect.clone();
            want.as_object_mut().unwrap().insert("outcome".into(), "refusal".into());
            assert!(same(&refusal.to_json(), &want), "{at}: {} vs {}", refusal.to_json(), want);
        }
        Some("snapshot") => {
            let snapshot = result
                .as_ref()
                .unwrap_or_else(|r| panic!("{at}: expected a snapshot, got {}", r.line()));
            let actual = snapshot.to_json();
            for (key, want) in expect["snapshot"].as_object().expect("snapshot") {
                assert!(
                    same(&actual[key], want),
                    "{at}: snapshot[{key:?}]\n  actual {}\n  expect {}",
                    actual[key],
                    want
                );
            }
        }
        other => panic!("{at}: unknown outcome {other:?}"),
    }
}

#[test]
fn vector_file_identity_and_codes() {
    let suite = suite();
    assert_eq!(suite["format"], "build.caravanserai.rpc.startup-vectors");
    assert_eq!(suite["wireVersion"], 2);
    for case in suite["resolve"].as_array().unwrap() {
        if case["expect"]["outcome"] == "refusal" {
            let code = case["expect"]["code"].as_str().unwrap();
            assert!(RefusalCode::parse(code).is_some(), "unknown code {code}");
        }
    }
    for code in RefusalCode::ALL {
        assert_eq!(RefusalCode::parse(code.as_str()), Some(code));
    }
}

#[test]
fn casing_cases() {
    let suite = suite();
    let cases = suite["casing"].as_array().unwrap();
    assert!(!cases.is_empty());
    for case in cases {
        let interface = case["interface"].as_str().unwrap();
        assert_eq!(
            resolve::setting_suffix(interface),
            case["suffix"].as_str().unwrap(),
            "{interface}"
        );
        assert_eq!(caravan_rpc::peers::to_upper_snake_case(interface), case["suffix"]);
    }
}

#[test]
fn resolve_cases() {
    let suite = suite();
    let cases = suite["resolve"].as_array().unwrap();
    assert!(cases.len() > 100);
    for case in cases {
        let id = case["id"].as_str().unwrap();
        let settings = settings(case);
        let phase = phase(&case["phase"], case.get("serving"));
        let registrations = registrations(case);
        let explicit = explicit(case.get("explicit"));
        let result = resolve::resolve(Inputs {
            settings: &settings,
            runtime: runtime(case),
            phase: &phase,
            registrations: &registrations,
            explicit: &explicit,
        });
        check(&result, &case["expect"], id);
    }
}

#[test]
fn resolver_is_pure_and_repeatable() {
    let suite = suite();
    let case = suite["resolve"]
        .as_array()
        .unwrap()
        .iter()
        .find(|c| c["id"] == "serve-port-beats-bind-addr")
        .unwrap();
    let settings = settings(case);
    let registrations = registrations(case);
    let explicit = Explicit::default();
    let inputs = Inputs {
        settings: &settings,
        runtime: Runtime::Process,
        phase: &Phase::Serve,
        registrations: &registrations,
        explicit: &explicit,
    };
    assert_eq!(resolve::resolve(inputs), resolve::resolve(inputs));
}

const SEQUENCE_CASE: &str = "CARAVAN_SDK_TEST_SEQUENCE";

/// Run a sequence through the runtime layer in a fresh process: the settings
/// are the process environment, read once at the first resolve; later
/// environment steps change the real environment, which the later resolves
/// must not see.
#[test]
fn sequence_cases() {
    let suite = suite();
    if support::child("sequence_cases") {
        let id = std::env::var(SEQUENCE_CASE).unwrap();
        let case = suite["sequence"]
            .as_array()
            .unwrap()
            .iter()
            .find(|c| c["id"] == id.as_str())
            .unwrap();
        run_sequence(case);
        return;
    }
    let cases = suite["sequence"].as_array().unwrap();
    assert!(!cases.is_empty());
    for case in cases {
        let id = case["id"].as_str().unwrap();
        let mut env: Vec<(String, String)> = settings(case).into_iter().collect();
        env.push((SEQUENCE_CASE.to_string(), id.to_string()));
        let pairs: Vec<(&str, &str)> = env.iter().map(|(k, v)| (k.as_str(), v.as_str())).collect();
        let out = support::spawn("sequence_cases", &pairs);
        support::assert_exit(&out, 0);
    }
}

fn run_sequence(case: &Value) {
    let id = case["id"].as_str().unwrap();
    let mut registrations = registrations(case);
    let steps = case["steps"].as_array().unwrap();
    assert!(steps[0].get("resolve").is_some(), "a sequence starts with a resolve");
    for (i, step) in steps.iter().enumerate() {
        if let Some(env) = step.get("environment") {
            for (name, value) in env.as_object().unwrap() {
                let value = value.as_str().unwrap();
                // The child runs this one test on one thread.
                unsafe {
                    if value.is_empty() {
                        std::env::remove_var(name);
                    } else {
                        std::env::set_var(name, value);
                    }
                }
            }
        } else if let Some(register) = step.get("register") {
            for raw in register.as_array().unwrap() {
                let reg = registration(raw);
                registrations.retain(|r| r.interface != reg.interface);
                registrations.push(reg);
            }
        } else {
            let res = &step["resolve"];
            let phase = phase(&res["phase"], None);
            let explicit = explicit(res.get("explicit"));
            let result = resolve::resolve(Inputs {
                settings: caravan_rpc::startup::settings(),
                runtime: runtime(case),
                phase: &phase,
                registrations: &registrations,
                explicit: &explicit,
            });
            check(&result, &res["expect"], &format!("{id} steps[{i}]"));
        }
    }
}
