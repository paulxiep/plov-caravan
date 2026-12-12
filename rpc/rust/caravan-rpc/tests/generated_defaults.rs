//! A caller generated from any valid description takes its defaults as the
//! file states them.
//!
//! A deterministic generator writes valid descriptions (the SDK's writer, so
//! each file is spelled as a description is), each with one method whose one
//! parameter has a default and whose result is the parameter's type: every
//! type of the format (`integer` at 0 and ±(2^53 − 1); `number` across the
//! whole double range, integers above 2^53 that the format spells as plain
//! digits among them, `1e+21`, `5e-324` and a tie; strings with escapes;
//! bytes; an enum; nullable types; lists, maps and structs of all of those,
//! nested; a recursive struct), with the default at depth. The fixed cases
//! come first, beginning with a map of `number` whose default is
//! `{"rate":1000000000000000000}`. For each description:
//!
//! 1. the macro crate's own reader accepts the file;
//! 2. `include_interface!` builds from it (one crate holds them all);
//! 3. the generated caller, leaving the argument out, calls a provider that
//!    implements the generated trait and returns its argument, and gets the
//!    file's default back, every number bit for bit;
//! 4. the export of the generated trait is the file byte for byte.
//!
//! `CARAVAN_GENERATED_DEFAULTS` (default 300) sets how many random
//! descriptions join the fixed ones, and `CARAVAN_GENERATED_DEFAULTS_SEED`
//! the seed.

#![cfg(all(feature = "client", feature = "server"))]

mod exported;

use std::collections::BTreeMap;
use std::fmt::Write as _;
use std::fs;
use std::path::Path;
use std::process::Command;

use caravan_rpc::__macro_support::model::{
    Description, Field, Method, NamedType, Param, Type, TypeKind,
};
use caravan_rpc::__macro_support::writer;
use serde_json::{Value, json};

const MAX_SAFE: i64 = 9_007_199_254_740_991;

/// A deterministic random source (xorshift64*).
struct Rng(u64);

impl Rng {
    fn next(&mut self) -> u64 {
        self.0 ^= self.0 >> 12;
        self.0 ^= self.0 << 25;
        self.0 ^= self.0 >> 27;
        self.0.wrapping_mul(0x2545_F491_4F6C_DD1D)
    }

    fn below(&mut self, n: usize) -> usize {
        (self.next() % n as u64) as usize
    }

    fn chance(&mut self, percent: u64) -> bool {
        self.next() % 100 < percent
    }

    fn pick<T: Clone>(&mut self, items: &[T]) -> T {
        items[self.below(items.len())].clone()
    }
}

fn t(kind: TypeKind) -> Type {
    Type::new(kind)
}

fn list(of: Type) -> Type {
    t(TypeKind::List(Box::new(of)))
}

fn map(of: Type) -> Type {
    t(TypeKind::Map(Box::new(of)))
}

fn named(name: &str) -> Type {
    t(TypeKind::Ref(name.into()))
}

/// The recursive struct `S` and the enum `E` it holds.
fn s_fields() -> Vec<Field> {
    let field = |name: &str, schema: Type, required: bool| Field { name: name.into(), schema, required };
    vec![
        field("a", t(TypeKind::Integer), true),
        field("b", t(TypeKind::Number), true),
        field("c", t(TypeKind::String).nullable(), false),
        field("kids", list(named("S")), true),
        field("next", named("S").nullable(), false),
        field("shade", named("E"), true),
    ]
}

const E_VALUES: [&str; 3] = ["x-y", "b", "\u{e9}t\u{e9}"];

/// A random type, `depth` levels down.
fn random_type(rng: &mut Rng, depth: usize) -> Type {
    let ty = if depth < 3 && rng.chance(45) {
        match rng.below(2) {
            0 => list(random_type(rng, depth + 1)),
            _ => map(random_type(rng, depth + 1)),
        }
    } else {
        match rng.below(9) {
            0 => t(TypeKind::Boolean),
            1 | 2 => t(TypeKind::Integer),
            3 | 4 => t(TypeKind::Number),
            5 => t(TypeKind::String),
            6 => t(TypeKind::Bytes),
            7 => named("S"),
            _ => named("E"),
        }
    };
    if rng.chance(20) { ty.nullable() } else { ty }
}

const NUMBERS: [f64; 20] = [
    0.0,
    1.0,
    -1.5,
    0.1,
    1e18,
    123456789012345680000.0,
    9007199254740992.0,
    9007199254740994.0,
    -1e20,
    1e21,
    1.5e21,
    1e-7,
    5e-324,
    1.7976931348623157e308,
    -1.7976931348623157e308,
    1000000000000000.2,
    0.30000000000000004,
    2.5e-300,
    65504.0,
    3.4028234663852886e38,
];

const STRINGS: [&str; 8] = [
    "",
    "x",
    "a\"b\\c",
    "line\nfeed\ttab\rret",
    "\u{1}\u{1f}\u{7f}",
    "\u{e9}\u{1f600}",
    "</script>",
    "\u{2028}\u{2029}",
];

/// A random default of `ty`, `depth` levels down.
fn random_value(rng: &mut Rng, ty: &Type, depth: usize) -> Value {
    if ty.nullable && rng.chance(20) {
        return Value::Null;
    }
    match &ty.kind {
        TypeKind::Boolean => Value::Bool(rng.chance(50)),
        TypeKind::Integer => match rng.below(6) {
            0 => json!(0),
            1 => json!(MAX_SAFE),
            2 => json!(-MAX_SAFE),
            3 => json!(-1),
            _ => json!((rng.next() % (2 * MAX_SAFE as u64)) as i64 - MAX_SAFE),
        },
        TypeKind::Number => {
            let v = if rng.chance(25) {
                // A random finite double, from its bits.
                loop {
                    let v = f64::from_bits(rng.next());
                    if v.is_finite() && v != 0.0 {
                        break v;
                    }
                }
            } else {
                rng.pick(&NUMBERS)
            };
            json!(v)
        }
        TypeKind::String => json!(rng.pick(&STRINGS)),
        TypeKind::Bytes => {
            let bytes: Vec<u8> = (0..rng.below(5)).map(|_| rng.next() as u8).collect();
            json!(caravan_rpc::codec::encode_base64(&bytes))
        }
        TypeKind::List(of) => {
            let n = if depth > 4 { 0 } else { rng.below(3) };
            Value::Array((0..n).map(|_| random_value(rng, of, depth + 1)).collect())
        }
        TypeKind::Map(of) => {
            let n = if depth > 4 { 0 } else { rng.below(3) };
            let keys = ["k", "", "a\"b", "\u{e9}", "1"];
            let mut out = serde_json::Map::new();
            for i in 0..n {
                out.insert(keys[i % keys.len()].to_string(), random_value(rng, of, depth + 1));
            }
            Value::Object(out)
        }
        TypeKind::Ref(name) if name == "E" => json!(rng.pick(&E_VALUES)),
        TypeKind::Ref(_) => {
            let mut out = serde_json::Map::new();
            out.insert("a".into(), random_value(rng, &t(TypeKind::Integer), depth + 1));
            out.insert("b".into(), random_value(rng, &t(TypeKind::Number), depth + 1));
            if rng.chance(50) {
                out.insert("c".into(), random_value(rng, &t(TypeKind::String).nullable(), depth + 1));
            }
            let kids = if depth > 2 { 0 } else { rng.below(2) };
            out.insert(
                "kids".into(),
                Value::Array((0..kids).map(|_| random_value(rng, &named("S"), depth + 1)).collect()),
            );
            if depth <= 2 && rng.chance(40) {
                out.insert("next".into(), random_value(rng, &named("S").nullable(), depth + 1));
            }
            out.insert("shade".into(), json!(rng.pick(&E_VALUES)));
            Value::Object(out)
        }
    }
}

/// Which named types `ty` reaches: `S` (and through it `E`), and `E`.
fn reaches(ty: &Type, s: &mut bool, e: &mut bool) {
    match &ty.kind {
        TypeKind::List(of) | TypeKind::Map(of) => reaches(of, s, e),
        TypeKind::Ref(name) if name == "S" => {
            *s = true;
            *e = true;
        }
        TypeKind::Ref(_) => *e = true,
        _ => {}
    }
}

/// The Rust type the generator writes for `ty`, from the crate's root.
fn rust(ty: &Type, module: &str) -> String {
    let inner = match &ty.kind {
        TypeKind::Boolean => "bool".to_string(),
        TypeKind::Integer => "i64".to_string(),
        TypeKind::Number => "f64".to_string(),
        TypeKind::String => "String".to_string(),
        TypeKind::Bytes => "caravan_rpc::Bytes".to_string(),
        TypeKind::List(of) => format!("Vec<{}>", rust(of, module)),
        TypeKind::Map(of) => format!("std::collections::BTreeMap<String, {}>", rust(of, module)),
        TypeKind::Ref(name) => format!("{module}::{name}"),
    };
    if ty.nullable { format!("Option<{inner}>") } else { inner }
}

/// One description: its type and its default.
struct Case {
    schema: Type,
    default: Value,
}

impl Case {
    fn description(&self, i: usize) -> Vec<u8> {
        let (mut s, mut e) = (false, false);
        reaches(&self.schema, &mut s, &mut e);
        let mut types = BTreeMap::new();
        if s {
            types.insert("S".to_string(), NamedType::Struct(s_fields()));
        }
        if e {
            types.insert(
                "E".to_string(),
                NamedType::Enum(E_VALUES.iter().map(|v| v.to_string()).collect()),
            );
        }
        let description = Description {
            name: format!("G{i}"),
            version: "1.0.0".into(),
            methods: vec![Method {
                name: "f".into(),
                params: vec![Param {
                    name: "p".into(),
                    schema: self.schema.clone(),
                    default: Some(self.default.clone()),
                }],
                result: Some(self.schema.clone()),
                errors: Vec::new(),
            }],
            errors: BTreeMap::new(),
            types,
        };
        writer::write(&description).expect("the writer writes it")
    }
}

/// The fixed cases: numbers beyond 2^53 and in other spellings, at depth.
fn fixed() -> Vec<Case> {
    let number = || t(TypeKind::Number);
    let case = |schema: Type, default: Value| Case { schema, default };
    vec![
        case(map(number()), json!({"rate": 1e18})),
        case(map(number()), json!({"rate": 1})),
        case(number(), json!(1e18)),
        case(list(number()), json!([1e18, 1e21, 5e-324, 1000000000000000.2, 9007199254740994.0, -1e20])),
        case(map(list(number().nullable())), json!({"k": [1e20, null, 0.1], "": []})),
        case(list(map(number())), json!([{"a": 123456789012345680000.0}])),
        case(
            named("S"),
            json!({"a": MAX_SAFE, "b": 1e18, "kids": [{"a": -MAX_SAFE, "b": 1e21, "kids": [], "shade": "b"}], "shade": "x-y"}),
        ),
        case(map(named("S")), json!({"k": {"a": 0, "b": 5e-324, "c": "a\"b", "kids": [], "next": {"a": 1, "b": 1e300, "kids": [], "shade": "b"}, "shade": "x-y"}})),
        case(map(t(TypeKind::Integer)), json!({"max": MAX_SAFE, "min": -MAX_SAFE, "zero": 0})),
        case(list(t(TypeKind::String)), json!(["a\"b\\c", "line\nfeed", "\u{1}"])),
        case(map(t(TypeKind::Bytes)), json!({"k": "SGk=", "e": ""})),
        // Numbers at the edges of the integer types Rust has, and of the
        // double, in every position: none is an integer of the wire, each a
        // number.
        case(number(), json!(-P127)),
        case(number(), json!(P127)),
        case(number().nullable(), json!(-P127)),
        case(list(number()), json!(EXTREMES)),
        case(list(number().nullable()), json!(EXTREMES)),
        case(map(number()), json!({"min": -P127, "max": P127, "u": 2f64.powi(128), "big": 1e39})),
        case(
            named("S"),
            json!({"a": 0, "b": -P127, "kids": [{"a": 1, "b": 1.1111111111111111e39, "kids": [], "shade": "b"}], "shade": "x-y"}),
        ),
    ]
}

/// −2^127, the least `i128`, whose digits once overflowed the build.
const P127: f64 = 170141183460469231731687303715884105728.0;

/// ±2^63, ±2^64, ±2^127, ±2^128, 10^38, 10^39 and a number of 40 digits.
const EXTREMES: [f64; 13] = [
    9223372036854775808.0,
    -9223372036854775808.0,
    18446744073709551616.0,
    -18446744073709551616.0,
    P127,
    -P127,
    340282366920938463463374607431768211456.0,
    -340282366920938463463374607431768211456.0,
    1e38,
    1e39,
    -1e39,
    1111111111111111111111111111111111111111.0,
    -1111111111111111111111111111111111111111.0,
];

/// A description states −2^127 in the format's one spelling of a number,
/// `-1.7014118346046923e+38`, which the reader takes (and the test above
/// builds, calls and exports); its digits, which a Rust default may write
/// (`default_agreement.rs`, `default_spellings.rs`), are no spelling of a
/// description's, and the reader refuses a file that uses them.
#[test]
fn a_description_states_minus_two_to_the_127_in_one_spelling() {
    let file = Case { schema: t(TypeKind::Number), default: json!(-P127) }.description(0);
    let text = String::from_utf8(file.clone()).unwrap();
    assert!(text.contains("\"default\": -1.7014118346046923e+38"), "{text}");
    assert_eq!(exported::verdict(&file), Ok(()));
    let digits = text.replace("-1.7014118346046923e+38", "-170141183460469231731687303715884105728");
    assert!(exported::verdict(digits.as_bytes()).is_err(), "{digits}");
}

fn generate(random: usize, seed: u64) -> Vec<Case> {
    let mut cases = fixed();
    let mut rng = Rng(seed | 1);
    for _ in 0..random {
        let schema = random_type(&mut rng, 0);
        let default = random_value(&mut rng, &schema, 0);
        cases.push(Case { schema, default });
    }
    cases
}

/// Whether two JSON values are the same: numbers by their doubles' bits, an
/// object's members without regard to order, a member that is absent the same
/// as one that is null.
fn same(a: &Value, b: &Value) -> bool {
    match (a, b) {
        (Value::Number(x), Value::Number(y)) => match (x.as_f64(), y.as_f64()) {
            (Some(x), Some(y)) => x.to_bits() == y.to_bits(),
            _ => false,
        },
        (Value::Array(x), Value::Array(y)) => x.len() == y.len() && x.iter().zip(y).all(|(x, y)| same(x, y)),
        (Value::Object(x), Value::Object(y)) => x
            .keys()
            .chain(y.keys())
            .all(|k| same(x.get(k).unwrap_or(&Value::Null), y.get(k).unwrap_or(&Value::Null))),
        _ => a == b,
    }
}

const MAIN_HEAD: &str = r#"use caravan_rpc::__macro_support::{axum, tokio};
use caravan_rpc::codec::to_wire_value;
use caravan_rpc::{ClientOptions, client_with};

fn main() {
    // Hundreds of interfaces in one function: give it room.
    std::thread::Builder::new()
        .stack_size(512 << 20)
        .spawn(run)
        .unwrap()
        .join()
        .unwrap();
}

fn run() {
    let out = std::env::args().nth(1).expect("the export directory");
    let out = std::path::Path::new(&out);
    /* EXPORT */
    let mut mount = caravan_rpc::mount::Mount::new();
    /* PROVIDE */
    let mounted = mount.build().expect("the serving checks pass");
    let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    listener.set_nonblocking(true).unwrap();
    std::thread::spawn(move || {
        let runtime = tokio::runtime::Builder::new_multi_thread().enable_all().build().unwrap();
        runtime.block_on(async move {
            let listener = tokio::net::TcpListener::from_std(listener).unwrap();
            axum::serve(listener, mounted.routes::<()>()).await.unwrap();
        });
    });
    let runtime = tokio::runtime::Builder::new_multi_thread().enable_all().build().unwrap();
    runtime.block_on(Box::pin(async move {
        /* CALL */
    }));
}
"#;

#[test]
fn a_generated_caller_takes_every_valid_default_as_the_file_states_it() {
    let random: usize = std::env::var("CARAVAN_GENERATED_DEFAULTS")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(300);
    let seed: u64 = std::env::var("CARAVAN_GENERATED_DEFAULTS_SEED")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(0x9e4e_2026);
    let cases = generate(random, seed);
    let n = cases.len();

    let dir = tempfile::tempdir().unwrap();
    let root = dir.path();
    let caravan = fs::canonicalize(env!("CARGO_MANIFEST_DIR")).unwrap();
    fs::create_dir_all(root.join("src")).unwrap();
    fs::create_dir_all(root.join("examples")).unwrap();
    fs::write(
        root.join("Cargo.toml"),
        format!(
            "[package]\nname = \"generated\"\nversion = \"0.0.0\"\nedition = \"2024\"\n\n[workspace]\n\n[lib]\npath = \"src/lib.rs\"\n\n[dependencies]\ncaravan-rpc = {{ path = '{}' }}\n",
            caravan.display()
        ),
    )
    .unwrap();
    let lock = caravan.join("../Cargo.lock");
    if lock.exists() {
        fs::copy(&lock, root.join("Cargo.lock")).unwrap();
    }

    // 1. The files, and the reader.
    let mut files = Vec::new();
    let mut faults = Vec::new();
    for (i, case) in cases.iter().enumerate() {
        let bytes = case.description(i);
        if let Err(rule) = exported::verdict(&bytes) {
            faults.push(format!("{i}: the reader refuses the file ({rule}):\n{}", String::from_utf8_lossy(&bytes)));
        }
        fs::write(root.join(format!("src/g{i}.interface.json")), &bytes).unwrap();
        files.push(bytes);
    }
    assert!(faults.is_empty(), "{}", faults.join("\n"));

    // 2. One crate: each trait generated, and a provider that returns its
    // argument.
    let mut lib = String::from("#![allow(clippy::all, dead_code, unused)]\npub struct P;\n");
    let mut main_export = String::new();
    let mut main_provide = String::new();
    let mut main_call = String::new();
    for (i, case) in cases.iter().enumerate() {
        let ty = rust(&case.schema, &format!("crate::g{i}"));
        write!(
            lib,
            "pub mod g{i} {{ caravan_rpc::include_interface!(\"g{i}.interface.json\"); }}\n#[caravan_rpc::__macro_support::async_trait::async_trait]\nimpl g{i}::G{i} for P {{ async fn f(&self, p: {ty}) -> Result<{ty}, caravan_rpc::RpcError> {{ Ok(p) }} }}\n"
        )
        .unwrap();
        writeln!(
            main_export,
            "    caravan_rpc::__macro_support::export::export_to::<dyn generated::g{i}::G{i}>(&out.join(\"g{i}.interface.json\"), Some(\"1.0.0\")).expect(\"the export\");"
        )
        .unwrap();
        writeln!(
            main_provide,
            "    caravan_rpc::provide::<dyn generated::g{i}::G{i}>(std::sync::Arc::new(generated::P));\n    mount = mount.interface::<dyn generated::g{i}::G{i}>();"
        )
        .unwrap();
        writeln!(
            main_call,
            "        let client = client_with::<generated::g{i}::G{i}HttpClient>(ClientOptions::new().url(&url)).unwrap();\n        match client.f_call().send().await {{\n            Ok(v) => println!(\"{i} {{}}\", to_wire_value(&v).unwrap()),\n            Err(e) => println!(\"{i} ERR {{}}\", e.to_string().replace('\\n', \" \")),\n        }}"
        )
        .unwrap();
    }
    fs::write(root.join("src/lib.rs"), lib).unwrap();
    let main = MAIN_HEAD
        .replace("    /* EXPORT */\n", &main_export)
        .replace("    /* PROVIDE */\n", &main_provide)
        .replace("        /* CALL */\n", &main_call);
    fs::write(root.join("examples/run.rs"), main).unwrap();

    let target = Path::new(env!("CARGO_TARGET_TMPDIR")).join("generated-defaults-target");
    let cargo = std::env::var_os("CARGO").unwrap_or_else(|| "cargo".into());
    let out = Command::new(cargo)
        .current_dir(root)
        .args(["build", "--example", "run"])
        .env("CARGO_TARGET_DIR", &target)
        .env("CARGO_TERM_COLOR", "never")
        .env_remove("CARAVAN_EXPORT")
        .output()
        .expect("cargo runs");
    assert!(
        out.status.success(),
        "include_interface! refused a valid description:\n{}",
        String::from_utf8_lossy(&out.stderr)
    );

    // 3 and 4. The calls, and the exports.
    let exports = root.join("exports");
    fs::create_dir_all(&exports).unwrap();
    let mut binary = target.join("debug").join("examples").join("run");
    if cfg!(windows) {
        binary.set_extension("exe");
    }
    let out = Command::new(binary)
        .arg(&exports)
        .env("CARAVAN_RPC_AUTH", "none")
        .env_remove("CARAVAN_EXPORT")
        .output()
        .expect("the example runs");
    assert!(out.status.success(), "{}", String::from_utf8_lossy(&out.stderr));
    let stdout = String::from_utf8_lossy(&out.stdout).into_owned();
    let mut answered = 0;
    for line in stdout.lines() {
        let (i, body) = line.split_once(' ').expect("an answer");
        let i: usize = i.parse().expect("a case number");
        answered += 1;
        let ok = serde_json::from_str::<Value>(body).is_ok_and(|got| same(&got, &cases[i].default));
        if !ok {
            faults.push(format!("{i}: the default {} came back as {body}", cases[i].default));
        }
    }
    assert_eq!(answered, n, "every case answered");
    for (i, file) in files.iter().enumerate() {
        let path = exports.join(format!("g{i}.interface.json"));
        let written = fs::read(&path).unwrap();
        if &written != file {
            faults.push(format!(
                "{i}: the export differs from the file\n--- file\n{}\n--- export\n{}",
                String::from_utf8_lossy(file),
                String::from_utf8_lossy(&written)
            ));
        } else {
            exported::accepted(&path);
        }
    }
    assert!(faults.is_empty(), "{} faults:\n{}", faults.len(), faults.join("\n"));
    println!("{n} descriptions generated, called and exported back");
}
