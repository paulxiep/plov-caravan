//! What the build says of a published description whose bytes are not in the
//! accepted form, and what following it does.
//!
//! A small crate in a temporary directory publishes the `Comments`
//! description at 2.0.0 and at 0.3.1. For every rule of the byte form, the
//! list taken from the reader, the published file is given a fault of that
//! rule; the ordinary build names the formatters and the export given no
//! version, and gives no version of its own; the export command it prints,
//! run as printed, writes the published bytes back, version included.
//!
//! Then the two repairs are told apart: with a method added to the code
//! since the file was published, the formatter's rewrite is the published
//! file (the next build reports the new method), and the export's is the
//! code's description at the file's version. And a description path that is
//! a directory is not advised to be created by an export.
//!
//! Nothing here writes into the repository.

use std::fs;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};

mod exported;

const LIB: &str = r#"use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Comment {
    pub id: String,
    pub body: String,
    pub parent_id: Option<String>,
    #[serde(default)]
    pub edited_by: Option<String>,
    pub replies: Vec<Comment>,
    pub status: Status,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "lowercase")]
pub enum Status {
    Hidden,
    Visible,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct RetryAfter {
    pub wait_ms: i64,
}

#[derive(Debug, WagonError)]
pub enum DeleteError {
    NotFound { message: String },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum PostError {
    NotFound { message: String },
    RateLimited { message: String, details: RetryAfter },
    Other(RpcError),
}

#[wagon(description = "comments.interface.json")]
pub trait Comments: Send + Sync {
    fn post_comment(
        &self,
        body: String,
        parent_id: Option<String>,
        #[default(json = "\"visible\"")] status: Status,
    ) -> Result<Comment, PostError>;
    fn get_thread(&self, id: String, #[default = 3] depth: i64) -> Result<Option<Comment>, RpcError>;
    fn delete_comment(&self, id: String) -> Result<(), DeleteError>;
    // ADDED
}
"#;

const EXPORT: &str = r#"fn main() {
    match caravan_rpc::export::<dyn nested::Comments>(std::env::args().nth(1).as_deref()) {
        Ok(path) => println!("{}", path.display()),
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(1);
        }
    }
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
        fs::create_dir_all(root.join("src")).unwrap();
        fs::create_dir_all(root.join("examples")).unwrap();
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
        fs::write(root.join("src/lib.rs"), LIB).unwrap();
        fs::write(root.join("examples/export.rs"), EXPORT).unwrap();
        // A target directory of its own: the tests run at once, and each
        // crate's export binary names its own file.
        let target = Path::new(env!("CARGO_TARGET_TMPDIR")).join(format!(
            "export-repair-{}",
            dir.path().file_name().unwrap().to_string_lossy()
        ));
        Nested { dir, target }
    }

    fn file(&self) -> PathBuf {
        self.dir.path().join("src/comments.interface.json")
    }

    fn command(&self, program: &str) -> Command {
        let program = if program == "cargo" {
            std::env::var_os("CARGO").unwrap_or_else(|| "cargo".into())
        } else {
            program.into()
        };
        let mut command = Command::new(program);
        command
            .current_dir(self.dir.path())
            .env("CARGO_TARGET_DIR", &self.target)
            .env("CARGO_TERM_COLOR", "never")
            .env_remove("CARAVAN_EXPORT");
        command
    }

    /// The ordinary build.
    fn build(&self) -> Output {
        self.command("cargo")
            .args(["build", "--example", "export"])
            .output()
            .expect("cargo runs")
    }

    /// An export at `version`, from an export build.
    fn export_at(&self, version: &str) -> Output {
        self.command("cargo")
            .env("CARAVAN_EXPORT", "1")
            .args(["run", "--example", "export", "--", version])
            .output()
            .expect("cargo runs")
    }

    /// `command` as a shell runs it: leading `NAME=value` words set the
    /// environment, then the program and its arguments.
    fn run_as_printed(&self, command: &str) -> Output {
        let mut words = command.split(' ');
        let mut env = Vec::new();
        let program = loop {
            let word = words.next().expect("a program");
            match word.split_once('=') {
                Some((name, value)) => env.push((name, value)),
                None => break word,
            }
        };
        let mut run = self.command(program);
        run.envs(env).args(words);
        run.output().expect("the command runs")
    }
}

fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

/// The command in the one build error about the description, after
/// "run `"; none when it prints none.
fn printed_command(stderr: &str) -> Option<String> {
    let line = stderr
        .lines()
        .find(|l| l.starts_with("error: comments.interface.json:"))?;
    let at = line.rfind("run `")?;
    let rest = &line[at + 5..];
    Some(rest[..rest.find('`')?].to_string())
}

/// Whether `text` holds `-- ` followed by a digit: a version given on a
/// command line.
fn gives_a_version(text: &str) -> bool {
    text.match_indices("-- ")
        .any(|(i, _)| text[i + 3..].starts_with(|c: char| c.is_ascii_digit()))
}

/// The published file with one fault of `rule`.
fn with_fault(rule: &str, published: &str) -> String {
    let swap = |a: &str, b: &str| -> String {
        assert!(published.contains(a), "{rule}: {a:?}");
        published.replacen(a, b, 1)
    };
    let faulty = match rule {
        "bom" => format!("\u{feff}{published}"),
        "line-ending" => published.replace('\n', "\r\n"),
        "final-newline" => published.strip_suffix('\n').unwrap().to_string(),
        "indentation" => published
            .lines()
            .map(|l| {
                let spaces = l.len() - l.trim_start().len();
                format!("{}{}\n", " ".repeat(spaces * 2), l.trim_start())
            })
            .collect(),
        "layout" => swap("\"format\": ", "\"format\" : "),
        "string-escape" => swap("\"name\": \"Comments\"", "\"name\": \"\\u0043omments\""),
        "number-spelling" => swap("\"default\": 3,", "\"default\": 3.0,"),
        "key-order" => swap(
            "  \"name\": \"Comments\",\n  \"schemaVersion\": \"0.1.0\",\n",
            "  \"schemaVersion\": \"0.1.0\",\n  \"name\": \"Comments\",\n",
        ),
        "list-order" => swap(
            "        \"body\",\n        \"id\",\n",
            "        \"id\",\n        \"body\",\n",
        ),
        "pair-order" => swap(
            "\"string\",\n            \"null\"",
            "\"null\",\n            \"string\"",
        ),
        "empty-member" => swap(
            "      \"name\": \"get_thread\",",
            "      \"errors\": [],\n      \"name\": \"get_thread\",",
        ),
        "void-result" => swap(
            "        }\n      ]\n    },\n    {\n      \"name\": \"get_thread\"",
            "        }\n      ],\n      \"result\": {\n        \"type\": \"null\"\n      }\n    },\n    {\n      \"name\": \"get_thread\"",
        ),
        other => panic!("no fault of the rule {other}"),
    };
    assert_ne!(faulty, published, "{rule}");
    faulty
}

const FORMATTERS: &str = "a description formatter rewrites a file whose only faults are of the byte form into the accepted form, as it is, keeping all it states, its version included, and refuses a file with any other fault, naming it: the conformance kit's `describe format --write <file>` (conformance/describe) and the Python SDK's `python -m caravan_rpc.describe format --write <file>`, with <file> this file's path";

/// The committed `Comments` description at `version`.
fn committed_at(version: &str) -> String {
    let committed = fs::read_to_string(
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../../conformance/wire/testdata/canonical/accept/comments.interface.json"),
    )
    .unwrap();
    committed.replace("\"version\": \"1.4.0\"", &format!("\"version\": \"{version}\""))
}

#[test]
fn every_byte_form_fault_is_repaired_by_the_command_the_build_prints() {
    let nested = Nested::new();
    let file = nested.file();
    let rules = exported::formattable_rules();
    assert_eq!(rules.len(), 12);
    for version in ["2.0.0", "0.3.1"] {
        let _ = fs::remove_file(&file);
        let out = nested.export_at(version);
        assert!(out.status.success(), "{version}: {}", text(&out.stderr));
        let published = text(&exported::accepted(&file));
        assert_eq!(published, committed_at(version));
        for rule in &rules {
            let case = format!("{rule} at {version}");
            fs::write(&file, with_fault(rule, &published)).unwrap();
            let out = nested.build();
            assert!(!out.status.success(), "{case}: the build accepted the file");
            let stderr = text(&out.stderr);
            assert!(stderr.contains(&format!(": {rule}: ")), "{case}: {stderr}");
            assert!(stderr.contains(FORMATTERS), "{case}: {stderr}");
            // Said once: the reader's own shorter sentence is left out.
            assert_eq!(stderr.matches("formatter").count(), 1, "{case}: {stderr}");
            assert!(
                stderr.contains(&format!("an export given no version writes something else: the description of the code as it is now, at the version the file states, {version}, which is the file as published only if the code has not changed since; to export, add an example")),
                "{case}: {stderr}"
            );
            assert!(!gives_a_version(&stderr), "{case}: {stderr}");
            let command = printed_command(&stderr).expect("a command");
            assert_eq!(command, "CARAVAN_EXPORT=1 cargo run --example export", "{case}");
            let out = nested.run_as_printed(&command);
            assert!(out.status.success(), "{case}: {}", text(&out.stderr));
            assert!(
                text(&fs::read(&file).unwrap()) == published,
                "{case}: the export did not write the published bytes back"
            );
        }
    }
    let out = nested.build();
    assert!(out.status.success(), "{}", text(&out.stderr));
}

/// The case first reported: published at 2.0.0, a method added to the code
/// since, the file saved with CRLF. The formatter's rewrite is the published
/// file, and the next build reports the new method; the export's is the
/// code's description at 2.0.0, as the message says.
#[test]
fn the_formatter_rewrites_the_file_and_the_export_writes_the_code() {
    let nested = Nested::new();
    let file = nested.file();
    let out = nested.export_at("2.0.0");
    assert!(out.status.success(), "{}", text(&out.stderr));
    let published = text(&fs::read(&file).unwrap());
    fs::write(
        nested.dir.path().join("src/lib.rs"),
        LIB.replace("    // ADDED", "    fn ping(&self) -> Result<(), RpcError>;"),
    )
    .unwrap();
    let crlf = published.replace('\n', "\r\n");
    fs::write(&file, &crlf).unwrap();

    let out = nested.build();
    let stderr = text(&out.stderr);
    assert!(stderr.contains(": line-ending: "), "{stderr}");
    let formatter = stderr.find("describe format --write").expect("the formatters");
    let export = stderr.find("cargo run --example export").expect("the export");
    assert!(formatter < export, "the formatter first: {stderr}");
    assert!(stderr.contains("at the version the file states, 2.0.0, which is the file as published only if the code has not changed since"), "{stderr}");

    // What a formatter does to this file (the conformance kit's, run on the
    // same bytes, writes these): the file as it is, in the accepted form.
    fs::write(&file, crlf.replace("\r\n", "\n")).unwrap();
    assert!(text(&fs::read(&file).unwrap()) == published);
    let out = nested.build();
    assert!(!out.status.success());
    let stderr = text(&out.stderr);
    assert!(
        stderr.contains("comments.interface.json: method `ping` (wire name \"ping\") is not described"),
        "{stderr}"
    );

    // The export: the code's description, at the file's version.
    fs::write(&file, &crlf).unwrap();
    let out = nested.run_as_printed(&printed_command(&text(&nested.build().stderr)).expect("a command"));
    assert!(out.status.success(), "{}", text(&out.stderr));
    let written = text(&exported::accepted(&file));
    assert!(written != published, "the export wrote the published file");
    assert!(written.contains("\"name\": \"ping\""), "{written}");
    assert!(written.contains("\"version\": \"2.0.0\""), "{written}");
    let out = nested.build();
    assert!(out.status.success(), "{}", text(&out.stderr));
}

/// A published file with a fault of the byte form and no `version` member:
/// the formatters only, and no version of the build's own.
#[test]
fn a_file_with_no_version_is_given_the_formatters_only() {
    let nested = Nested::new();
    let file = nested.file();
    let out = nested.export_at("2.0.0");
    assert!(out.status.success(), "{}", text(&out.stderr));
    let published = text(&fs::read(&file).unwrap());
    let unversioned = published.replace(",\n  \"version\": \"2.0.0\"", "");
    assert_ne!(unversioned, published);
    fs::write(&file, unversioned.replace('\n', "\r\n")).unwrap();
    let out = nested.build();
    let stderr = text(&out.stderr);
    assert!(stderr.contains(": line-ending: "), "{stderr}");
    assert!(stderr.contains(FORMATTERS), "{stderr}");
    assert_eq!(printed_command(&stderr), None, "{stderr}");
    assert!(!gives_a_version(&stderr), "{stderr}");
}

/// A description path that cannot be read for another reason than its
/// absence is not advised to be created by an export.
#[test]
fn a_directory_where_the_file_belongs_is_not_advised_to_be_exported() {
    let nested = Nested::new();
    fs::create_dir(nested.file()).unwrap();
    let out = nested.build();
    assert!(!out.status.success());
    let stderr = text(&out.stderr);
    assert!(stderr.contains("cannot read interface description comments.interface.json ("), "{stderr}");
    assert!(!stderr.contains("to create it"), "{stderr}");
    assert!(!stderr.contains("cargo run"), "{stderr}");
}
