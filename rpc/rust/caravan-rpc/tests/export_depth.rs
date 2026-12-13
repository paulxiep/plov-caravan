//! An export writes a description exactly when the next ordinary build
//! accepts it, for the depth limit of Rust typed bindings.
//!
//! A small crate in a temporary directory declares one described wagon,
//! `Deep`, whose one path nests 30 or 31 levels, through each kind of
//! container and their mixtures, a chain of structs, a recursive struct, a
//! result and an error's details. For each kind, with real export builds,
//! real exports and real ordinary builds:
//!
//! - at 30, the first export writes the file, the ordinary build accepts it,
//!   and an export given no version leaves its bytes as they are;
//! - at 31, over that file, an export refuses, naming the path with the
//!   build's own sentence, and leaves the bytes and no temporary file; with
//!   no file, it writes none;
//! - the description the code states at 31, written without the export's
//!   check, is refused by the ordinary build with the same sentence.
//!
//! Nothing here writes into the repository.

use std::fs;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};

mod exported;

const LIB_HEAD: &str = r#"#![allow(dead_code, unused_imports)]
use std::collections::{BTreeMap, HashMap};

use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};
"#;

const EXPORT: &str = r#"fn main() {
    match caravan_rpc::export::<dyn nested::Deep>(std::env::args().nth(1).as_deref()) {
        Ok(path) => println!("{}", path.display()),
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(1);
        }
    }
}
"#;

/// Writes the description the code states, with no depth limit: what an
/// export wrote before it applied the build's limit.
const UNCHECKED: &str = r#"use caravan_rpc::__macro_support::export::{Described, describe};
use caravan_rpc::__macro_support::writer::write;

fn main() {
    let description = describe::<dyn nested::Deep>("1.0.0").expect("the code's description");
    let bytes = write(&description).expect("its bytes");
    std::fs::write(<dyn nested::Deep as Described>::FILE, bytes).expect("written");
}
"#;

struct Nested {
    dir: tempfile::TempDir,
    target: PathBuf,
}

impl Nested {
    fn new() -> Self {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        let caravan = fs::canonicalize(env!("CARGO_MANIFEST_DIR")).unwrap();
        for sub in ["src", "examples", "desc"] {
            fs::create_dir_all(root.join(sub)).unwrap();
        }
        fs::write(
            root.join("Cargo.toml"),
            format!(
                "[package]\nname = \"nested\"\nversion = \"0.0.0\"\nedition = \"2024\"\n\n[workspace]\n\n[lib]\npath = \"src/lib.rs\"\n\n[dependencies]\ncaravan-rpc = {{ path = '{}', default-features = false }}\nserde = {{ version = \"1\", features = [\"derive\"] }}\n",
                caravan.display()
            ),
        )
        .unwrap();
        let lock = caravan.join("../Cargo.lock");
        if lock.exists() {
            fs::copy(&lock, root.join("Cargo.lock")).unwrap();
        }
        fs::write(root.join("examples/export.rs"), EXPORT).unwrap();
        fs::write(root.join("examples/unchecked.rs"), UNCHECKED).unwrap();
        let target = Path::new(env!("CARGO_TARGET_TMPDIR")).join("export-depth-target");
        Nested { dir, target }
    }

    fn file(&self) -> PathBuf {
        self.dir.path().join("desc/deep.interface.json")
    }

    /// The names in the description's directory.
    fn listing(&self) -> Vec<String> {
        let mut names: Vec<String> = fs::read_dir(self.dir.path().join("desc"))
            .unwrap()
            .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
            .collect();
        names.sort();
        names
    }

    fn cargo(&self, export: bool, args: &[&str]) -> Output {
        let cargo = std::env::var_os("CARGO").unwrap_or_else(|| "cargo".into());
        let mut command = Command::new(cargo);
        command
            .current_dir(self.dir.path())
            .args(args)
            .env("CARGO_TARGET_DIR", &self.target)
            .env("CARGO_TERM_COLOR", "never")
            .env_remove("CARAVAN_EXPORT");
        if export {
            command.env("CARAVAN_EXPORT", "1");
        }
        command.output().expect("cargo runs")
    }

    fn example(&self, name: &str, args: &[&str]) -> Output {
        let mut path = self.target.join("debug").join("examples").join(name);
        if cfg!(windows) {
            path.set_extension("exe");
        }
        Command::new(path)
            .args(args)
            .current_dir(self.dir.path())
            .output()
            .expect("the example runs")
    }
}

fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

/// The Rust type of `levels` (outermost first: V a `Vec`, H a `HashMap`, B a
/// `BTreeMap`, O an `Option`) around `leaf`.
fn rust_type(levels: &str, leaf: &str) -> String {
    let mut out = String::new();
    for c in levels.chars() {
        out.push_str(match c {
            'V' => "Vec<",
            'H' => "HashMap<String, ",
            'B' => "BTreeMap<String, ",
            'O' => "Option<",
            other => panic!("no level {other}"),
        });
    }
    out.push_str(leaf);
    out.push_str(&">".repeat(levels.len()));
    out
}

/// `pair` repeated to `depth` levels, the first one cut when `depth` is odd.
fn alternate(pair: &str, depth: usize) -> String {
    let whole = pair.repeat(depth.div_ceil(2));
    whole[whole.len() - depth..].to_string()
}

const DERIVE: &str = "#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]";

/// The crate's source for `kind` at `depth`.
fn lib(kind: &str, depth: usize) -> String {
    let (items, method) = match kind {
        "vec" => (String::new(), format!("fn f(&self, value: {}) -> Result<(), RpcError>;", rust_type(&"V".repeat(depth), "i64"))),
        "hashmap" => (String::new(), format!("fn f(&self, value: {}) -> Result<(), RpcError>;", rust_type(&"H".repeat(depth), "i64"))),
        "btreemap" => (String::new(), format!("fn f(&self, value: {}) -> Result<(), RpcError>;", rust_type(&"B".repeat(depth), "i64"))),
        "option-vec" => (String::new(), format!("fn f(&self, value: {}) -> Result<(), RpcError>;", rust_type(&alternate("OV", depth), "i64"))),
        "vec-hashmap" => (String::new(), format!("fn f(&self, value: {}) -> Result<(), RpcError>;", rust_type(&alternate("VH", depth), "i64"))),
        "chain" => {
            let mut items = String::new();
            for i in 1..=depth {
                let ty = if i == depth { "i64".to_string() } else { format!("S{:02}", i + 1) };
                items.push_str(&format!("{DERIVE}\npub struct S{i:02} {{\n    pub f: {ty},\n}}\n"));
            }
            (items, "fn f(&self, value: S01) -> Result<(), RpcError>;".to_string())
        }
        "tree" => (
            format!(
                "{DERIVE}\npub struct Tree {{\n    pub label: String,\n    pub next: {},\n}}\n",
                rust_type(&"H".repeat(depth - 3), "Option<Box<Tree>>")
            ),
            "fn f(&self, value: Tree) -> Result<(), RpcError>;".to_string(),
        ),
        "result" => (String::new(), format!("fn f(&self) -> Result<{}, RpcError>;", rust_type(&"H".repeat(depth), "i64"))),
        "details" => (
            format!(
                "{DERIVE}\npub struct Holder {{\n    pub field: {},\n}}\n\n#[derive(Debug, WagonError)]\npub enum FailError {{\n    Fail {{ message: String, details: Holder }},\n    Other(RpcError),\n}}\n",
                rust_type(&"H".repeat(depth - 1), "i64")
            ),
            "fn f(&self) -> Result<(), FailError>;".to_string(),
        ),
        other => panic!("no kind {other}"),
    };
    format!(
        "{LIB_HEAD}\n{items}\n#[wagon(description = \"../desc/deep.interface.json\")]\npub trait Deep: Send + Sync {{\n    {method}\n}}\n"
    )
}

/// Where the path starts and what the build says of it at 31.
fn refusal(kind: &str) -> String {
    const TAIL: &str = "nests 31 levels, counting each list, map and nullable level and each struct it enters, and Rust typed bindings support at most 30 along one path; the description is valid, but deeper than this SDK supports";
    match kind {
        "chain" => format!(
            "method `f`, parameter `value`: the path through {}, then 16 more fields {TAIL}",
            (1..=15).map(|i| format!("$defs.S{i:02}.f")).collect::<Vec<_>>().join(", then ")
        ),
        "tree" => format!("method `f`, parameter `value`: the path through $defs.Tree.next (back to $defs.Tree) {TAIL}"),
        "result" => format!("method `f`, result: the type {TAIL}"),
        "details" => format!("errors.Fail.details: the path through $defs.Holder.field {TAIL}"),
        _ => format!("method `f`, parameter `value`: the type {TAIL}"),
    }
}

const KINDS: [&str; 9] = [
    "vec",
    "hashmap",
    "btreemap",
    "option-vec",
    "vec-hashmap",
    "chain",
    "tree",
    "result",
    "details",
];

#[test]
fn an_export_writes_exactly_what_the_next_build_accepts() {
    let nested = Nested::new();
    let src = nested.dir.path().join("src/lib.rs");
    let file = nested.file();
    let examples = ["build", "--examples"];
    let ordinary = ["build", "--lib"];
    for kind in KINDS {
        // At 30: the export writes, the build accepts, a second export keeps
        // the bytes.
        fs::write(&src, lib(kind, 30)).unwrap();
        let _ = fs::remove_file(&file);
        let out = nested.cargo(true, &examples);
        assert!(out.status.success(), "{kind} 30, export build: {}", text(&out.stderr));
        let out = nested.example("export", &["1.0.0"]);
        assert!(out.status.success(), "{kind} 30: {}", text(&out.stderr));
        let working = exported::accepted(&file);
        let out = nested.cargo(false, &ordinary);
        assert!(out.status.success(), "{kind} 30, ordinary build: {}", text(&out.stderr));
        let out = nested.example("export", &[]);
        assert!(out.status.success(), "{kind} 30, again: {}", text(&out.stderr));
        assert!(fs::read(&file).unwrap() == working, "{kind} 30: the bytes changed");
        assert_eq!(nested.listing(), vec!["deep.interface.json"], "{kind} 30");

        // At 31, over the working file: refused with the build's sentence,
        // the bytes kept, nothing left beside them.
        fs::write(&src, lib(kind, 31)).unwrap();
        let out = nested.cargo(true, &examples);
        assert!(out.status.success(), "{kind} 31, export build: {}", text(&out.stderr));
        let said = refusal(kind);
        for args in [&[][..], &["1.0.0"][..], &["2.0.0"][..]] {
            let out = nested.example("export", args);
            assert_eq!(out.status.code(), Some(1), "{kind} 31 {args:?}: {}", text(&out.stdout));
            assert_eq!(text(&out.stderr), format!("Deep: {said}\n"), "{kind} 31 {args:?}");
            assert!(fs::read(&file).unwrap() == working, "{kind} 31 {args:?}: the bytes changed");
            assert_eq!(nested.listing(), vec!["deep.interface.json"], "{kind} 31 {args:?}");
        }
        // With no file: none is written.
        fs::remove_file(&file).unwrap();
        let out = nested.example("export", &["1.0.0"]);
        assert_eq!(out.status.code(), Some(1), "{kind} 31, first export");
        assert_eq!(text(&out.stderr), format!("Deep: {said}\n"), "{kind} 31, first export");
        assert!(nested.listing().is_empty(), "{kind} 31, first export");

        // The description the code states at 31 is one the build refuses,
        // with the same sentence.
        let out = nested.example("unchecked", &[]);
        assert!(out.status.success(), "{kind} 31, unchecked: {}", text(&out.stderr));
        assert!(exported::verdict(&fs::read(&file).unwrap()).is_ok(), "{kind}: the reader accepts it");
        let out = nested.cargo(false, &ordinary);
        assert!(!out.status.success(), "{kind} 31: the ordinary build accepted it");
        let stderr = text(&out.stderr);
        assert!(
            stderr.contains(&format!("error: ../desc/deep.interface.json: {said}\n")),
            "{kind} 31: {stderr}"
        );
        fs::remove_file(&file).unwrap();
    }
}

/// Not run by default: for each kind, the export build at increasing depths,
/// to find where rustc refuses the export binary before the export can
/// refuse at run time. `CARAVAN_DEPTH_LEVELS` lists the depths and
/// `CARAVAN_DEPTH_KINDS` the kinds.
#[test]
#[ignore]
fn where_rustc_takes_over() {
    let depths: Vec<usize> = std::env::var("CARAVAN_DEPTH_LEVELS")
        .unwrap_or_else(|_| "31,40,48,64,96,128".to_string())
        .split(',')
        .map(|d| d.trim().parse().unwrap())
        .collect();
    let kinds: Vec<String> = std::env::var("CARAVAN_DEPTH_KINDS")
        .map(|k| k.split(',').map(str::to_string).collect())
        .unwrap_or_else(|_| KINDS.iter().map(|k| k.to_string()).collect());
    let nested = Nested::new();
    let src = nested.dir.path().join("src/lib.rs");
    for kind in &kinds {
        for &depth in &depths {
            fs::write(&src, lib(kind, depth)).unwrap();
            let _ = fs::remove_file(nested.file());
            let out = nested.cargo(true, &["build", "--example", "export"]);
            let verdict = if out.status.success() {
                let run = nested.example("export", &["1.0.0"]);
                let said = text(&run.stderr);
                if run.status.code() == Some(1) && said.contains(&format!("nests {depth} levels")) {
                    "builds; the export refuses with the depth sentence".to_string()
                } else {
                    format!("builds; the export: {:?} {}", run.status.code(), said.trim())
                }
            } else {
                let stderr = text(&out.stderr);
                let code = ["E0275", "E0391", "recursion limit", "overflow"]
                    .iter()
                    .find(|c| stderr.contains(*c))
                    .copied()
                    .unwrap_or("another error");
                let first = stderr.lines().find(|l| l.starts_with("error")).unwrap_or("");
                format!("rustc refuses ({code}): {first}")
            };
            println!("depth {kind} {depth}: {verdict}");
        }
    }
}
