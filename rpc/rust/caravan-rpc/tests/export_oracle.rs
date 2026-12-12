//! The exporter writes only what a reader accepts, and every export writes
//! through a temporary file of its own.
//!
//! 1. A property: for random parameter types (scalars, bytes, lists, maps and
//!    named enums and structs, nullable or not) and random defaults (valid
//!    ones, valid ones with one part replaced, and arbitrary JSON), the model's
//!    rules accept the description exactly when the reader does, and when they
//!    refuse it the reader refuses it as `default-invalid`. The export is
//!    those rules followed by the writer, so an export succeeds exactly when a
//!    reader accepts what it would write.
//! 2. Exports racing to one path, in threads and in processes: each succeeds,
//!    a reader of the path sees one complete file or another, never part of
//!    one, and nothing but the description is left in the directory.
//!
//! `CARAVAN_PROPERTY_CASES` sets the number of cases of 1 (2000 by default).
//! `CARAVAN_PROPERTY_DUMP`, when set, names a directory where each case's bytes
//! are written as `<case>-accept.interface.json` or
//! `<case>-refuse.interface.json`, for another reader to judge.

use std::collections::BTreeMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::{Arc, Barrier};

use caravan_rpc::__macro_support::export::export_to;
use caravan_rpc::__macro_support::model::{
    Description, Field, Method, NamedType, Param, Type, TypeKind,
};
use caravan_rpc::__macro_support::writer::write;
use caravan_rpc::codec::encode_base64;
use caravan_rpc::{RpcError, wagon};
use serde_json::{Map, Value};

mod exported;

// ---------------------------------------------------------------------------
// 1. Export succeeds exactly when a reader accepts
// ---------------------------------------------------------------------------

/// A small deterministic generator (xorshift64*).
struct Rng(u64);

impl Rng {
    fn next(&mut self) -> u64 {
        let mut x = self.0;
        x ^= x >> 12;
        x ^= x << 25;
        x ^= x >> 27;
        self.0 = x;
        x.wrapping_mul(0x2545_F491_4F6C_DD1D)
    }

    fn below(&mut self, n: u64) -> u64 {
        self.next() % n
    }

    fn chance(&mut self, percent: u64) -> bool {
        self.below(100) < percent
    }

    fn pick<'a, T>(&mut self, items: &'a [T]) -> &'a T {
        &items[self.below(items.len() as u64) as usize]
    }
}

const COLORS: [&str; 3] = ["blue", "green", "red"];

fn t(kind: TypeKind) -> Type {
    Type::new(kind)
}

fn reference(name: &str) -> Type {
    t(TypeKind::Ref(name.to_string()))
}

fn field(name: &str, schema: Type, required: bool) -> Field {
    Field {
        name: name.to_string(),
        schema,
        required,
    }
}

/// The named types every case uses: an enum and two structs, one holding the
/// other.
fn named_types() -> BTreeMap<String, NamedType> {
    let mut types = BTreeMap::new();
    types.insert(
        "Color".to_string(),
        NamedType::Enum(COLORS.iter().map(|c| c.to_string()).collect()),
    );
    types.insert(
        "Point".to_string(),
        NamedType::Struct(vec![
            field("x", t(TypeKind::Integer), true),
            field("y", t(TypeKind::Number), true),
            field("label", t(TypeKind::String).nullable(), false),
            field("tags", t(TypeKind::List(Box::new(t(TypeKind::String)))), true),
        ]),
    );
    types.insert(
        "Frame".to_string(),
        NamedType::Struct(vec![
            field("at", reference("Point").nullable(), true),
            field("colors", t(TypeKind::List(Box::new(reference("Color")))), true),
            field(
                "scale",
                t(TypeKind::Map(Box::new(t(TypeKind::Number)))).nullable(),
                false,
            ),
        ]),
    );
    types
}

fn random_type(rng: &mut Rng, depth: usize) -> Type {
    let choices = if depth >= 2 { 8 } else { 10 };
    let kind = match rng.below(choices) {
        0 => TypeKind::Boolean,
        1 => TypeKind::Integer,
        2 => TypeKind::Number,
        3 => TypeKind::String,
        4 => TypeKind::Bytes,
        5 => TypeKind::Ref("Color".to_string()),
        6 => TypeKind::Ref("Point".to_string()),
        7 => TypeKind::Ref("Frame".to_string()),
        8 => TypeKind::List(Box::new(random_type(rng, depth + 1))),
        _ => TypeKind::Map(Box::new(random_type(rng, depth + 1))),
    };
    let ty = t(kind);
    if rng.chance(25) { ty.nullable() } else { ty }
}

const MAX_SAFE: i64 = 9_007_199_254_740_991;

fn random_number(rng: &mut Rng) -> Value {
    match rng.below(6) {
        0 => Value::from(rng.below(2001) as i64 - 1000),
        1 => Value::from(*rng.pick(&[MAX_SAFE, -MAX_SAFE, MAX_SAFE + 1, -MAX_SAFE - 1, 0])),
        2 => Value::from(*rng.pick(&[0.5, -0.25, 1e21, 1e-7, 1000000000000000.25, 3.0, 1e300])),
        _ => loop {
            let x = f64::from_bits(rng.next());
            if x.is_finite() {
                break Value::from(x);
            }
        },
    }
}

fn random_string(rng: &mut Rng) -> Value {
    Value::from(*rng.pick(&[
        "", "red", "purple", "QQ==", "QR==", "AQID", "QQ", "x", "\u{e9}", "\u{1}\"\\",
    ]))
}

const KEYS: [&str; 10] = ["x", "y", "label", "tags", "at", "colors", "scale", "a", "10", "2"];

/// Any JSON value, of any kind.
fn random_value(rng: &mut Rng, depth: usize) -> Value {
    let kinds = if depth >= 3 { 4 } else { 6 };
    match rng.below(kinds) {
        0 => Value::Null,
        1 => Value::Bool(rng.chance(50)),
        2 => random_number(rng),
        3 => random_string(rng),
        4 => Value::Array(
            (0..rng.below(4))
                .map(|_| random_value(rng, depth + 1))
                .collect(),
        ),
        _ => {
            let mut map = Map::new();
            for _ in 0..rng.below(4) {
                map.insert(rng.pick(&KEYS).to_string(), random_value(rng, depth + 1));
            }
            Value::Object(map)
        }
    }
}

/// A value of `ty`.
fn valid_value(rng: &mut Rng, ty: &Type, types: &BTreeMap<String, NamedType>) -> Value {
    if ty.nullable && rng.chance(20) {
        return Value::Null;
    }
    match &ty.kind {
        TypeKind::Boolean => Value::Bool(rng.chance(50)),
        TypeKind::Integer => {
            if rng.chance(20) {
                Value::from((rng.below(100) as f64) - 50.0)
            } else {
                Value::from((rng.below(2 * MAX_SAFE as u64 + 1)) as i64 - MAX_SAFE)
            }
        }
        TypeKind::Number => loop {
            let v = random_number(rng);
            if v.as_f64().is_some_and(f64::is_finite) {
                break v;
            }
        },
        TypeKind::String => random_string(rng),
        TypeKind::Bytes => {
            let bytes: Vec<u8> = (0..rng.below(5)).map(|_| rng.next() as u8).collect();
            Value::from(encode_base64(&bytes))
        }
        TypeKind::List(items) => Value::Array(
            (0..rng.below(3))
                .map(|_| valid_value(rng, items, types))
                .collect(),
        ),
        TypeKind::Map(values) => {
            let mut map = Map::new();
            for _ in 0..rng.below(3) {
                map.insert(rng.pick(&KEYS).to_string(), valid_value(rng, values, types));
            }
            Value::Object(map)
        }
        TypeKind::Ref(name) => match &types[name] {
            NamedType::Enum(values) => Value::from(rng.pick(values).clone()),
            NamedType::Struct(fields) => {
                let mut map = Map::new();
                for f in fields {
                    if f.required || rng.chance(50) {
                        map.insert(f.name.clone(), valid_value(rng, &f.schema, types));
                    }
                }
                Value::Object(map)
            }
        },
    }
}

/// `value` with one part, chosen at random, replaced by any JSON value.
fn perturbed(rng: &mut Rng, value: Value) -> Value {
    match value {
        Value::Array(mut items) if !items.is_empty() && rng.chance(70) => {
            let i = rng.below(items.len() as u64) as usize;
            let item = std::mem::take(&mut items[i]);
            items[i] = perturbed(rng, item);
            Value::Array(items)
        }
        Value::Object(mut map) if !map.is_empty() && rng.chance(70) => {
            let keys: Vec<String> = map.keys().cloned().collect();
            let key = rng.pick(&keys).clone();
            match rng.below(3) {
                0 => {
                    map.remove(&key);
                }
                1 => {
                    map.insert(rng.pick(&KEYS).to_string(), random_value(rng, 2));
                }
                _ => {
                    let inner = map.remove(&key).unwrap_or(Value::Null);
                    map.insert(key, perturbed(rng, inner));
                }
            }
            Value::Object(map)
        }
        _ => random_value(rng, 1),
    }
}

fn random_description(rng: &mut Rng) -> Description {
    let types = named_types();
    let mut params = Vec::new();
    for i in 0..1 + rng.below(3) {
        let schema = random_type(rng, 0);
        let default = match rng.below(10) {
            0..=4 => valid_value(rng, &schema, &types),
            5..=7 => {
                let v = valid_value(rng, &schema, &types);
                perturbed(rng, v)
            }
            _ => random_value(rng, 0),
        };
        params.push(Param {
            name: format!("p{i}"),
            schema,
            default: Some(default),
        });
    }
    // Every named type is used, whatever the random parameters are.
    for (name, rust) in [("Color", "use_color"), ("Point", "use_point"), ("Frame", "use_frame")] {
        params.push(Param {
            name: rust.to_string(),
            schema: reference(name),
            default: None,
        });
    }
    Description {
        name: "Prop".to_string(),
        version: "1.0.0".to_string(),
        methods: vec![Method {
            name: "f".to_string(),
            params,
            result: None,
            errors: Vec::new(),
        }],
        errors: BTreeMap::new(),
        types,
    }
}

#[test]
fn an_export_succeeds_exactly_when_a_reader_accepts_what_it_writes() {
    let cases: usize = std::env::var("CARAVAN_PROPERTY_CASES")
        .ok()
        .and_then(|n| n.parse().ok())
        .unwrap_or(2000);
    let dump = std::env::var_os("CARAVAN_PROPERTY_DUMP").map(PathBuf::from);
    if let Some(dir) = &dump {
        fs::create_dir_all(dir).unwrap();
    }
    let mut rng = Rng(0x5EED_CA5E_0000_0001);
    let (mut accepted, mut refused) = (0, 0);
    for case in 0..cases {
        let description = random_description(&mut rng);
        let model = description.validate();
        // The writer writes what it is given; the model's rules decide whether
        // an export may.
        let bytes = write(&description).unwrap_or_else(|e| panic!("case {case}: {e}"));
        let reader = exported::verdict(&bytes);
        let shown = || String::from_utf8_lossy(&bytes).into_owned();
        match (&model, reader) {
            (Ok(()), Ok(())) => accepted += 1,
            (Err(_), Err("default-invalid")) => refused += 1,
            (Ok(()), Err(rule)) => {
                panic!("case {case}: the model accepts what the reader refuses as {rule}\n{}", shown())
            }
            (Err(why), Ok(())) => {
                panic!("case {case}: the model refuses what the reader accepts: {why}\n{}", shown())
            }
            (Err(why), Err(rule)) => {
                panic!("case {case}: the model refuses ({why}) and the reader refuses as {rule}, not default-invalid\n{}", shown())
            }
        }
        if let Some(dir) = &dump {
            let verdict = if model.is_ok() { "accept" } else { "refuse" };
            fs::write(dir.join(format!("{case}-{verdict}.interface.json")), &bytes).unwrap();
        }
    }
    println!("{cases} cases: {accepted} accepted by both, {refused} refused by both");
    assert_eq!(accepted + refused, cases);
    assert!(accepted >= cases / 5 && refused >= cases / 5, "{accepted} accepted, {refused} refused");
}

// ---------------------------------------------------------------------------
// 2. Racing exports
// ---------------------------------------------------------------------------

mod minimal {
    use super::*;

    #[wagon(description = "../../../../conformance/wire/testdata/canonical/accept/minimal.interface.json")]
    pub trait Sample: Send + Sync {
        fn ping(&self) -> Result<(), RpcError>;
    }
}

const MINIMAL: &str = "{\n  \"format\": \"build.caravanserai.interface\",\n  \"methods\": [\n    {\n      \"name\": \"ping\",\n      \"params\": []\n    }\n  ],\n  \"name\": \"Sample\",\n  \"schemaVersion\": \"0.1.0\",\n  \"version\": \"VERSION\"\n}\n";

fn minimal_bytes(version: &str) -> Vec<u8> {
    MINIMAL.replace("VERSION", version).into_bytes()
}

/// The names in `dir`, sorted.
fn names_in(dir: &Path) -> Vec<String> {
    let mut names: Vec<String> = fs::read_dir(dir)
        .unwrap()
        .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
        .collect();
    names.sort();
    names
}

/// `threads` threads, released together, each exporting `rounds` times with
/// the version `version(thread, round)`, while one more thread reads the path
/// and checks that each read is one of `complete`.
fn race(path: &Path, threads: usize, rounds: usize, version: fn(usize, usize) -> &'static str, complete: &[Vec<u8>]) {
    for round in 0..rounds {
        let _ = fs::remove_file(path);
        let start = Arc::new(Barrier::new(threads + 1));
        let done = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let reader = {
            let (path, done, complete) = (path.to_path_buf(), Arc::clone(&done), complete.to_vec());
            std::thread::spawn(move || {
                let mut reads = 0;
                while !done.load(std::sync::atomic::Ordering::Relaxed) {
                    if let Ok(bytes) = fs::read(&path) {
                        assert!(complete.contains(&bytes), "a partial file: {:?}", String::from_utf8_lossy(&bytes));
                        reads += 1;
                    }
                }
                reads
            })
        };
        let exporters: Vec<_> = (0..threads)
            .map(|thread| {
                let (path, start) = (path.to_path_buf(), Arc::clone(&start));
                std::thread::spawn(move || {
                    start.wait();
                    export_to::<dyn minimal::Sample>(&path, Some(version(thread, round)))
                })
            })
            .collect();
        start.wait();
        for exporter in exporters {
            let wrote = exporter.join().unwrap();
            assert_eq!(wrote.as_deref().ok(), Some(path), "round {round}: {wrote:?}");
        }
        done.store(true, std::sync::atomic::Ordering::Relaxed);
        reader.join().unwrap();
        assert!(complete.contains(&fs::read(path).unwrap()), "round {round}");
    }
}

#[test]
fn threads_exporting_one_description_to_one_path_all_succeed() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    race(&path, 16, 20, |_, _| "1.0.0", &[minimal_bytes("1.0.0")]);
    assert_eq!(names_in(dir.path()), ["sample.interface.json"]);
    assert_eq!(exported::accepted(&path), minimal_bytes("1.0.0"));
}

#[test]
fn exports_of_two_versions_racing_leave_one_complete_file() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    let both = [minimal_bytes("1.0.0"), minimal_bytes("2.0.0")];
    race(&path, 16, 20, |thread, _| if thread % 2 == 0 { "1.0.0" } else { "2.0.0" }, &both);
    assert_eq!(names_in(dir.path()), ["sample.interface.json"]);
    assert!(both.contains(&exported::accepted(&path)));
}

#[test]
fn a_failed_write_leaves_no_temporary_file() {
    let dir = tempfile::tempdir().unwrap();
    // A directory where the file belongs: the rename into place fails.
    let path = dir.path().join("sample.interface.json");
    fs::create_dir(&path).unwrap();
    fs::write(path.join("keep"), b"x").unwrap();
    let error = export_to::<dyn minimal::Sample>(&path, Some("1.0.0")).unwrap_err();
    assert!(error.to_string().starts_with(&format!("cannot write {}: ", path.display())), "{error}");
    assert_eq!(names_in(dir.path()), ["sample.interface.json"]);
}

/// The body of each process of the test below; a no-op when run on its own.
#[test]
fn a_racing_export_process() {
    let Some(path) = std::env::var_os("CARAVAN_EXPORT_RACE_PATH") else {
        return;
    };
    let version = std::env::var("CARAVAN_EXPORT_RACE_VERSION").unwrap();
    for _ in 0..50 {
        export_to::<dyn minimal::Sample>(Path::new(&path), Some(&version)).unwrap();
        // Make the next export write again rather than find its bytes there.
        let _ = fs::remove_file(&path);
    }
    export_to::<dyn minimal::Sample>(Path::new(&path), Some(&version)).unwrap();
}

#[test]
fn processes_exporting_to_one_path_all_succeed() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    let children: Vec<_> = (0..6)
        .map(|i| {
            Command::new(std::env::current_exe().unwrap())
                .args(["a_racing_export_process", "--exact", "--test-threads", "1"])
                .env("CARAVAN_EXPORT_RACE_PATH", &path)
                .env("CARAVAN_EXPORT_RACE_VERSION", if i % 2 == 0 { "1.0.0" } else { "2.0.0" })
                .stdout(std::process::Stdio::piped())
                .stderr(std::process::Stdio::piped())
                .spawn()
                .unwrap()
        })
        .collect();
    for child in children {
        let out = child.wait_with_output().unwrap();
        assert!(
            out.status.success(),
            "{}\n{}",
            String::from_utf8_lossy(&out.stdout),
            String::from_utf8_lossy(&out.stderr)
        );
    }
    assert_eq!(names_in(dir.path()), ["sample.interface.json"]);
    let both = [minimal_bytes("1.0.0"), minimal_bytes("2.0.0")];
    assert!(both.contains(&exported::accepted(&path)));
}
