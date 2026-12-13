//! Exporting a description from a described trait's Rust declarations.
//!
//! The first group exports traits written to match descriptions committed in
//! the repository and compares the bytes and the digest. Each trait compiles
//! only if it agrees with its file, so the build's check and the export agree.
//! The second group is the version rules. The third builds a small crate in a
//! temporary directory and follows the author's steps in it: the build asks for
//! the file, the export refuses without a version, writes with one, the
//! ordinary build then passes, and the unsupported forms are refused.
//!
//! Nothing here writes into the repository.

use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::{Duration, SystemTime};

use caravan_rpc::__macro_support::digest::digest;
use caravan_rpc::__macro_support::export::Described;
use caravan_rpc::{ExportError, RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};
use serde_json::Value;

// Every export here is read back by the reader (and kept for the kit when
// asked): `export_to` checks what it wrote, and `exported::accepted` checks a
// file the crate below wrote.
mod exported;
use exported::export_to;

fn root() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../../..")
}

fn version_of(committed: &[u8]) -> String {
    let value: Value = serde_json::from_slice(committed).unwrap();
    value["version"].as_str().unwrap().to_string()
}

/// Export `T` to a temporary file and compare it with the committed file at
/// `rel` (a path from the repository root): the same bytes, the same digest,
/// and the same bytes again from an export that keeps the file's version.
fn reproduces<T: ?Sized + Described>(rel: &str) {
    let committed = fs::read(root().join(rel)).unwrap_or_else(|e| panic!("{rel}: {e}"));
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("out.interface.json");
    let version = version_of(&committed);
    let wrote = export_to::<T>(&path, Some(&version)).unwrap_or_else(|e| panic!("{rel}: {e}"));
    assert_eq!(wrote, path);
    let written = fs::read(&path).unwrap();
    assert!(
        written == committed,
        "{rel}: the exported bytes differ from the committed bytes\n--- exported\n{}\n--- committed\n{}",
        String::from_utf8_lossy(&written),
        String::from_utf8_lossy(&committed)
    );
    assert_eq!(digest(&written), digest(&committed));
    if let Some(name) = rel.strip_prefix("conformance/wire/testdata/canonical/accept/") {
        let expect: Value = serde_json::from_slice(
            &fs::read(root().join("conformance/wire/testdata/canonical/expect.json")).unwrap(),
        )
        .unwrap();
        assert_eq!(digest(&written), expect[name]["digest"].as_str().unwrap(), "{rel}");
    }
    export_to::<T>(&path, None).unwrap();
    assert!(fs::read(&path).unwrap() == committed, "{rel}: a second export changed the file");
}

const CANONICAL: &str = "conformance/wire/testdata/canonical/accept";
const SEMANTIC: &str = "testdata/interface/semantic";
const TRYBUILD: &str = "rpc/rust/caravan-rpc/tests/trybuild/descriptions";

// ---------------------------------------------------------------------------
// Traits written to match committed descriptions
// ---------------------------------------------------------------------------

mod minimal {
    use super::*;

    #[wagon(description = "../../../../conformance/wire/testdata/canonical/accept/minimal.interface.json")]
    pub trait Sample: Send + Sync {
        fn ping(&self) -> Result<(), RpcError>;
    }
}

#[test]
fn a_method_that_returns_nothing_and_takes_nothing() {
    reproduces::<dyn minimal::Sample>(&format!("{CANONICAL}/minimal.interface.json"));
}

mod optional_fields {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Filter {
        #[serde(default)]
        pub author: Option<String>,
    }

    #[wagon(
        description = "../../../../conformance/wire/testdata/canonical/accept/optional-fields.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn search(&self, filter: Filter) -> Result<Vec<String>, RpcError>;
    }
}

#[test]
fn an_omittable_field_and_a_list_result() {
    reproduces::<dyn optional_fields::Sample>(&format!("{CANONICAL}/optional-fields.interface.json"));
}

mod params_order {
    use super::*;

    #[wagon(
        description = "../../../../conformance/wire/testdata/canonical/accept/params-declared-order.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn r#move(&self, to: String, from: String) -> Result<(), RpcError>;
    }
}

#[test]
fn parameters_keep_their_declared_order() {
    reproduces::<dyn params_order::Sample>(&format!("{CANONICAL}/params-declared-order.interface.json"));
}

mod composed {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub enum Spelling {
        #[serde(rename = "\u{e9}")]
        Composed,
        #[serde(rename = "e\u{301}")]
        Decomposed,
    }

    #[wagon(
        description = "../../../../conformance/wire/testdata/canonical/accept/enum-composed-decomposed.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn set(&self, value: Spelling) -> Result<(), RpcError>;
    }
}

#[test]
fn enum_values_sort_without_normalization() {
    reproduces::<dyn composed::Sample>(&format!("{CANONICAL}/enum-composed-decomposed.interface.json"));
}

mod glyphs {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub enum Glyph {
        #[serde(rename = "\u{e000}")]
        PrivateUse,
        #[serde(rename = "\u{10000}")]
        LinearB,
    }

    #[wagon(
        description = "../../../../conformance/wire/testdata/canonical/accept/enum-utf16-order.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn set(&self, value: Glyph) -> Result<(), RpcError>;
    }
}

#[test]
fn enum_values_sort_by_utf16_code_units() {
    reproduces::<dyn glyphs::Sample>(&format!("{CANONICAL}/enum-utf16-order.interface.json"));
}

mod reserved {
    use super::*;

    #[wagon(
        description = "../../../../conformance/wire/testdata/canonical/accept/reserved-names.interface.json"
    )]
    pub trait Names: Send + Sync {
        fn call(&self, #[wire(name = "self")] self_: String, cls: bool) -> Result<String, RpcError>;
        fn r#move(&self, from: String, to: String) -> Result<String, RpcError>;
        fn put(&self, self_: i64, from_: String) -> Result<String, RpcError>;
        #[wire(name = "self")]
        fn self_(&self) -> Result<String, RpcError>;
    }
}

#[test]
fn names_rust_cannot_spell_keep_their_wire_names() {
    reproduces::<dyn reserved::Names>(&format!("{CANONICAL}/reserved-names.interface.json"));
}

mod camel {
    use super::*;

    #[wagon(description = "../../../../testdata/interface/semantic/camel-forms-distinct.interface.json")]
    pub trait Sample: Send + Sync {
        fn lookup(&self, user_id: String, userid: String) -> Result<(), RpcError>;
    }
}

#[test]
fn names_with_distinct_camel_case_forms() {
    reproduces::<dyn camel::Sample>(&format!("{SEMANTIC}/camel-forms-distinct.interface.json"));
}

mod empty {
    use super::*;

    #[wagon(description = "../../../../testdata/interface/semantic/empty-methods.interface.json")]
    pub trait Sample: Send + Sync {}
}

#[test]
fn a_trait_with_no_methods() {
    reproduces::<dyn empty::Sample>(&format!("{SEMANTIC}/empty-methods.interface.json"));
}

mod at_bound {
    use super::*;

    #[wagon(
        description = "../../../../testdata/interface/semantic/version-components-at-bound.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn ping(&self) -> Result<(), RpcError>;
    }
}

#[test]
fn a_version_at_the_bound() {
    reproduces::<dyn at_bound::Sample>(&format!("{SEMANTIC}/version-components-at-bound.interface.json"));
}

mod through_map {
    use super::*;
    use std::collections::HashMap;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Tree {
        pub children: HashMap<String, Tree>,
    }

    #[wagon(
        description = "../../../../testdata/interface/semantic/recursion-through-map.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn get_tree(&self) -> Result<Tree, RpcError>;
    }
}

#[test]
fn a_type_that_contains_itself_through_a_map() {
    reproduces::<dyn through_map::Sample>(&format!("{SEMANTIC}/recursion-through-map.interface.json"));
}

mod through_list {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Node {
        pub children: Vec<Node>,
        pub label: String,
    }

    #[wagon(
        description = "../../../../testdata/interface/semantic/node-recursion-through-list.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn get_tree(&self) -> Result<Node, RpcError>;
    }
}

#[test]
fn a_type_that_contains_itself_through_a_list() {
    reproduces::<dyn through_list::Sample>(&format!("{SEMANTIC}/node-recursion-through-list.interface.json"));
}

mod omittable_link {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Link {
        #[serde(default)]
        pub next: Option<Box<Link>>,
        pub value: i64,
    }

    #[wagon(
        description = "../../../../testdata/interface/semantic/recursion-through-omittable-field.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn get_chain(&self) -> Result<Link, RpcError>;
    }
}

#[test]
fn a_type_that_contains_itself_through_an_omittable_nullable_field() {
    reproduces::<dyn omittable_link::Sample>(&format!(
        "{SEMANTIC}/recursion-through-omittable-field.interface.json"
    ));
}

mod mutual {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Employee {
        pub name: String,
        pub team: Team,
    }

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Team {
        pub lead: Option<Box<Employee>>,
    }

    #[wagon(
        description = "../../../../testdata/interface/semantic/mutual-recursion-through-nullable-reference.interface.json"
    )]
    pub trait Sample: Send + Sync {
        fn get_employee(&self, id: String) -> Result<Employee, RpcError>;
    }
}

#[test]
fn two_types_that_contain_each_other_through_a_nullable_reference() {
    reproduces::<dyn mutual::Sample>(&format!(
        "{SEMANTIC}/mutual-recursion-through-nullable-reference.interface.json"
    ));
}

mod charges {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Receipt {
        pub id: String,
    }

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct CardDeclinedDetails {
        pub reason: String,
    }

    #[derive(Debug, WagonError)]
    pub enum ChargeError {
        CardDeclined {
            message: String,
            details: CardDeclinedDetails,
        },
        LimitExceeded {
            message: String,
        },
        Other(RpcError),
    }

    #[wagon(description = "trybuild/descriptions/charges.interface.json")]
    pub trait Charges: Send + Sync {
        fn charge(&self, amount_cents: i64) -> Result<Receipt, ChargeError>;
    }
}

#[test]
fn declared_errors_with_and_without_details() {
    reproduces::<dyn charges::Charges>(&format!("{TRYBUILD}/charges.interface.json"));
}

mod tuning {
    use super::*;
    use std::collections::HashMap;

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

    /// A default of every form the build compares with a description.
    #[wagon(description = "trybuild/descriptions/tuning.interface.json")]
    pub trait Tuning: Send + Sync {
        #[allow(clippy::too_many_arguments)]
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
}

#[test]
fn parameter_defaults_of_every_form() {
    let rel = format!("{TRYBUILD}/tuning.interface.json");
    reproduces::<dyn tuning::Tuning>(&rel);
}

mod number_ties {
    use super::*;
    use std::collections::HashMap;

    /// The shared vector's defaults, written as Rust literals: decimals
    /// exactly halfway between two shortest spellings (the format writes the
    /// even one), the 1e21 and 1e-6 layout thresholds and their neighbors,
    /// 2^53 and its neighbor, the smallest and largest doubles, and `0.1`.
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
}

#[test]
fn number_defaults_are_spelled_as_the_format_spells_them() {
    reproduces::<dyn number_ties::Numbers>(&format!("{CANONICAL}/number-ties.interface.json"));
}

mod pairs {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct A {
        pub name: String,
        pub b: Option<Box<B>>,
    }

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct B {
        pub a: Vec<A>,
        pub leaf: Leaf,
        pub tag: String,
    }

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Leaf {
        pub weight: i64,
    }

    #[wagon(description = "trybuild/descriptions/pairs.interface.json")]
    pub trait Pairs: Send + Sync {
        fn pair(&self, a: A) -> Result<A, RpcError>;
    }
}

#[test]
fn types_reached_only_through_other_types() {
    reproduces::<dyn pairs::Pairs>(&format!("{TRYBUILD}/pairs.interface.json"));
}

mod reserved_types {
    use super::*;

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub enum Mode {
        #[serde(rename = "Self")]
        Upper,
        #[serde(rename = "self")]
        Lower,
    }

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    #[wire(name = "Self")]
    pub struct SelfRecord {
        #[serde(rename = "self")]
        pub self_: String,
        #[serde(rename = "crate")]
        pub crate_: String,
        #[serde(rename = "super")]
        pub super_: String,
        pub mode: Mode,
    }

    #[wagon(description = "trybuild/descriptions/reserved-types.interface.json", name = "Self")]
    pub trait SelfApi: Send + Sync {
        #[wire(name = "self")]
        fn self_(&self, #[wire(name = "self")] record: SelfRecord) -> Result<SelfRecord, RpcError>;
    }

    #[derive(Debug, WagonError)]
    pub enum FailError {
        #[wire(name = "Self")]
        SelfError { message: String },
        Other(RpcError),
    }

    #[wagon(description = "trybuild/descriptions/reserved-errors.interface.json")]
    pub trait Failing: Send + Sync {
        fn fail(&self) -> Result<(), FailError>;
    }
}

#[test]
fn type_and_error_names_rust_cannot_spell() {
    reproduces::<dyn reserved_types::SelfApi>(&format!("{TRYBUILD}/reserved-types.interface.json"));
    reproduces::<dyn reserved_types::Failing>(&format!("{TRYBUILD}/reserved-errors.interface.json"));
}

// ---------------------------------------------------------------------------
// The version rules
// ---------------------------------------------------------------------------

/// The path `T` names, as the macro baked it in.
fn declared_file<T: ?Sized + Described>() -> &'static str {
    T::FILE
}

#[test]
fn the_described_path_is_beside_the_source_file_that_holds_the_attribute() {
    let file = Path::new(declared_file::<dyn minimal::Sample>());
    assert!(file.is_absolute(), "{}", file.display());
    assert_eq!(
        fs::canonicalize(file).unwrap(),
        fs::canonicalize(root().join(format!("{CANONICAL}/minimal.interface.json"))).unwrap()
    );
}

fn minimal_at(version: Option<&str>, path: &Path) -> Result<PathBuf, ExportError> {
    export_to::<dyn minimal::Sample>(path, version)
}

const MINIMAL: &str = "{\n  \"format\": \"build.caravanserai.interface\",\n  \"methods\": [\n    {\n      \"name\": \"ping\",\n      \"params\": []\n    }\n  ],\n  \"name\": \"Sample\",\n  \"schemaVersion\": \"0.1.0\",\n  \"version\": \"VERSION\"\n}\n";

fn minimal_bytes(version: &str) -> Vec<u8> {
    MINIMAL.replace("VERSION", version).into_bytes()
}

#[test]
fn a_first_export_without_a_version_is_refused() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    let error = minimal_at(None, &path).unwrap_err();
    assert_eq!(
        error.to_string(),
        format!(
            "{} does not exist yet: the first export needs a version; call caravan_rpc::export::<dyn Sample>(Some(\"1.0.0\")) (or the version you want)",
            path.display()
        )
    );
    assert!(matches!(error, ExportError::VersionNeeded { .. }));
    assert!(!path.exists(), "nothing is written when the export is refused");
}

#[test]
fn a_version_is_checked_against_the_grammar_and_the_bound() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    let cases = [
        (
            "1.2",
            "version: \"1.2\" is not a version: three components of ASCII digits separated by '.', with no leading zero on a component of more than one digit",
        ),
        (
            "01.2.0",
            "version: \"01.2.0\" is not a version: three components of ASCII digits separated by '.', with no leading zero on a component of more than one digit",
        ),
        (
            "1.2.0-rc1",
            "version: \"1.2.0-rc1\" is not a version: three components of ASCII digits separated by '.', with no leading zero on a component of more than one digit",
        ),
        (
            "1.2.9007199254740992",
            "version: \"1.2.9007199254740992\" is not a version: each component is at most 9007199254740991",
        ),
        (
            "",
            "version: \"\" is not a version: three components of ASCII digits separated by '.', with no leading zero on a component of more than one digit",
        ),
    ];
    for (version, message) in cases {
        let error = minimal_at(Some(version), &path).unwrap_err();
        assert_eq!(error.to_string(), message, "{version:?}");
        assert!(matches!(error, ExportError::InvalidVersion { .. }));
        assert!(!path.exists());
    }
    // The bound itself is accepted.
    minimal_at(Some("9007199254740991.0.0"), &path).unwrap();
    assert_eq!(fs::read(&path).unwrap(), minimal_bytes("9007199254740991.0.0"));
}

#[test]
fn a_later_export_keeps_the_files_version_unless_one_is_given() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    assert_eq!(minimal_at(Some("2.3.4"), &path).unwrap(), path);
    assert_eq!(fs::read(&path).unwrap(), minimal_bytes("2.3.4"));

    assert_eq!(minimal_at(None, &path).unwrap(), path);
    assert_eq!(fs::read(&path).unwrap(), minimal_bytes("2.3.4"));

    assert_eq!(minimal_at(Some("2.4.0"), &path).unwrap(), path);
    assert_eq!(fs::read(&path).unwrap(), minimal_bytes("2.4.0"));
}

#[test]
fn an_export_never_checks_the_existing_file_against_the_code() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    // Not a valid description, not in the exact form, and out of date: only its
    // version is read.
    fs::write(&path, "{\"version\":   \"3.1.4\", \"methods\": 7, \"extra\": null}").unwrap();
    minimal_at(None, &path).unwrap();
    assert_eq!(fs::read(&path).unwrap(), minimal_bytes("3.1.4"));

    // With a version given, the existing file is not read at all.
    fs::write(&path, b"\xff\xfe not even text").unwrap();
    minimal_at(Some("1.0.0"), &path).unwrap();
    assert_eq!(fs::read(&path).unwrap(), minimal_bytes("1.0.0"));
}

#[test]
fn a_version_that_cannot_be_kept_is_refused_whole() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    let shown = path.display();
    const AFTER: &str = "; nothing was written; an export given no version keeps the version the file states in its top-level \"version\" string, and an export given a version writes that version over the file's, so give one only to publish it";
    let cases: [(&[u8], String); 6] = [
        (
            b"{",
            format!("{shown}: the file's version cannot be kept: the file is not JSON: a key was expected at line 1, column 2{AFTER}"),
        ),
        (
            b"{}",
            format!("{shown}: the file's version cannot be kept: the file has no \"version\" string{AFTER}"),
        ),
        (
            b"{\"version\": 3}",
            format!("{shown}: the file's version cannot be kept: the file has no \"version\" string{AFTER}"),
        ),
        (
            b"{\"version\": \"1.2\"}",
            format!("{shown}: the file's version cannot be kept: \"1.2\" is not a version: three components of ASCII digits separated by '.', with no leading zero on a component of more than one digit{AFTER}"),
        ),
        (
            b"{\"version\": \"2.0.0\", \"version\": \"3.0.0\"}",
            format!("{shown}: the file's version cannot be kept: the file has more than one \"version\" member{AFTER}"),
        ),
        (
            b"\xEF\xBB\xBF\xEF\xBB\xBF{\"version\": \"2.0.0\"}",
            format!("{shown}: the file's version cannot be kept: the file is not JSON: a value was expected at line 1, column 4{AFTER}"),
        ),
    ];
    for (contents, message) in cases {
        fs::write(&path, contents).unwrap();
        let error = minimal_at(None, &path).unwrap_err();
        assert_eq!(error.to_string(), message);
        assert!(matches!(error, ExportError::FileVersion { .. }));
        assert_eq!(fs::read(&path).unwrap(), contents, "a refused export leaves the file alone");
    }
}

#[test]
fn a_file_that_already_holds_the_bytes_is_not_rewritten() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("sample.interface.json");
    minimal_at(Some("1.0.0"), &path).unwrap();
    let long_ago = SystemTime::UNIX_EPOCH + Duration::from_secs(1_000_000);
    fs::File::options()
        .write(true)
        .open(&path)
        .unwrap()
        .set_modified(long_ago)
        .unwrap();
    minimal_at(None, &path).unwrap();
    assert_eq!(fs::metadata(&path).unwrap().modified().unwrap(), long_ago);
    // A changed version is a write.
    minimal_at(Some("1.0.1"), &path).unwrap();
    assert_ne!(fs::metadata(&path).unwrap().modified().unwrap(), long_ago);
}

#[test]
fn a_missing_directory_is_created_and_an_unwritable_path_is_reported() {
    let dir = tempfile::tempdir().unwrap();
    let nested = dir.path().join("a").join("b").join("sample.interface.json");
    minimal_at(Some("1.0.0"), &nested).unwrap();
    assert!(nested.exists());

    // A directory where the file belongs.
    let blocked = dir.path().join("blocked.interface.json");
    fs::create_dir(&blocked).unwrap();
    let error = minimal_at(Some("1.0.0"), &blocked).unwrap_err();
    assert!(matches!(&error, ExportError::Io { action: "write", .. }), "{error}");
    assert!(error.to_string().starts_with(&format!("cannot write {}: ", blocked.display())), "{error}");
    let error = minimal_at(None, &blocked).unwrap_err();
    assert!(matches!(&error, ExportError::Io { action: "read", .. }), "{error}");
}

// ---------------------------------------------------------------------------
// A crate of its own: the author's steps
// ---------------------------------------------------------------------------

const CRATE_LIB: &str = r#"//! A described wagon with every case of the type model that needs no default.
use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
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
        status: Status,
    ) -> Result<Comment, PostError>;
    fn get_thread(&self, id: String, depth: i64) -> Result<Option<Comment>, RpcError>;
    fn delete_comment(&self, id: String) -> Result<(), DeleteError>;
}
"#;

const CRATE_EXPORT: &str = r#"use caravan_rpc::__macro_support::export::Described;

fn main() {
    let arg = std::env::args().nth(1);
    if arg.as_deref() == Some("--file") {
        println!("{}", <dyn nested::Comments as Described>::FILE);
        return;
    }
    match caravan_rpc::export::<dyn nested::Comments>(arg.as_deref()) {
        Ok(path) => println!("{}", path.display()),
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(1);
        }
    }
}
"#;

const CRATE_REFUSE: &str = r#"use std::collections::HashMap;

use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
use serde::{Deserialize, Serialize};

#[wagon(description = "double_option.interface.json")]
pub trait DoubleOption: Send + Sync {
    fn f(&self, x: Option<Option<String>>) -> Result<(), RpcError>;
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Loop {
    pub me: Box<Loop>,
}

#[wagon(description = "required_cycle.interface.json")]
pub trait RequiredCycle: Send + Sync {
    fn f(&self) -> Result<Loop, RpcError>;
}

mod left {
    use super::*;
    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Item {
        pub a: String,
    }
}

mod right {
    use super::*;
    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Item {
        pub b: String,
    }
}

#[wagon(description = "two_types.interface.json")]
pub trait TwoTypes: Send + Sync {
    fn f(&self, a: left::Item, b: right::Item) -> Result<(), RpcError>;
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Why {
    pub reason: String,
}

#[derive(Debug, WagonError)]
pub enum NullableDetailsError {
    Busy { message: String, details: Option<Why> },
    Other(RpcError),
}

#[wagon(description = "nullable_details.interface.json")]
pub trait NullableDetails: Send + Sync {
    fn f(&self) -> Result<(), NullableDetailsError>;
}

#[derive(Debug, WagonError)]
pub enum FirstError {
    Busy { message: String, details: Why },
    Other(RpcError),
}

#[derive(Debug, WagonError)]
pub enum SecondError {
    Busy { message: String },
    Other(RpcError),
}

#[wagon(description = "error_conflict.interface.json")]
pub trait ErrorConflict: Send + Sync {
    fn first(&self) -> Result<(), FirstError>;
    fn second(&self) -> Result<(), SecondError>;
}

#[wagon(description = "camel.interface.json")]
pub trait Camel: Send + Sync {
    fn f(&self, user_id: String, user__id: String) -> Result<(), RpcError>;
}

#[wagon(description = "default.interface.json")]
pub trait WithDefault: Send + Sync {
    fn f(&self, #[default = 3] depth: i64) -> Result<(), RpcError>;
}

#[wagon(description = "fine.interface.json")]
pub trait Fine: Send + Sync {
    fn f(&self, m: HashMap<String, Vec<Option<String>>>) -> Result<(), RpcError>;
}

// Defaults no reader accepts for their parameter's type: the export refuses
// each before writing anything.

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "lowercase")]
pub enum Tint {
    Red,
    Blue,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Span {
    pub start: i64,
    pub end: i64,
    #[serde(default)]
    pub note: Option<String>,
}

#[wagon(description = "bool_for_integer.interface.json")]
pub trait BoolForInteger: Send + Sync {
    fn f(&self, #[default(json = "true")] depth: i64) -> Result<(), RpcError>;
}

#[wagon(description = "fraction_for_integer.interface.json")]
pub trait FractionForInteger: Send + Sync {
    fn f(&self, #[default(json = "0.5")] depth: i64) -> Result<(), RpcError>;
}

#[wagon(description = "integer_too_large.interface.json")]
pub trait IntegerTooLarge: Send + Sync {
    fn f(&self, #[default(json = "1e+300")] depth: i64) -> Result<(), RpcError>;
}

#[wagon(description = "null_not_nullable.interface.json")]
pub trait NullNotNullable: Send + Sync {
    fn f(&self, #[default(json = "null")] depth: i64) -> Result<(), RpcError>;
}

#[wagon(description = "string_for_number.interface.json")]
pub trait StringForNumber: Send + Sync {
    fn f(&self, #[default(json = "\"0.5\"")] ratio: f64) -> Result<(), RpcError>;
}

#[wagon(description = "enum_value_unknown.interface.json")]
pub trait EnumValueUnknown: Send + Sync {
    fn f(&self, #[default(json = "\"purple\"")] tint: Tint) -> Result<(), RpcError>;
}

#[wagon(description = "struct_field_missing.interface.json")]
pub trait StructFieldMissing: Send + Sync {
    fn f(&self, #[default(json = "{\"start\": 1}")] span: Span) -> Result<(), RpcError>;
}

#[wagon(description = "struct_field_unknown.interface.json")]
pub trait StructFieldUnknown: Send + Sync {
    fn f(
        &self,
        #[default(json = "{\"end\": 2, \"start\": 1, \"width\": 1}")] span: Span,
    ) -> Result<(), RpcError>;
}

#[wagon(description = "struct_field_null.interface.json")]
pub trait StructFieldNull: Send + Sync {
    fn f(&self, #[default(json = "{\"end\": null, \"start\": 1}")] span: Span) -> Result<(), RpcError>;
}

#[wagon(description = "bytes_not_canonical.interface.json")]
pub trait BytesNotCanonical: Send + Sync {
    fn f(&self, #[default(json = "\"QR==\"")] data: Vec<u8>) -> Result<(), RpcError>;
}

#[wagon(description = "list_element.interface.json")]
pub trait ListElement: Send + Sync {
    fn f(&self, #[default(json = "[1, \"two\"]")] items: Vec<i64>) -> Result<(), RpcError>;
}

#[wagon(description = "map_value.interface.json")]
pub trait MapValue: Send + Sync {
    fn f(&self, #[default(json = "{\"a\": 1}")] flags: HashMap<String, bool>) -> Result<(), RpcError>;
}

#[wagon(description = "nested_in_list.interface.json")]
pub trait NestedInList: Send + Sync {
    fn f(
        &self,
        #[default(json = "[{\"end\": 2, \"start\": 1}, {\"end\": 2, \"start\": 1, \"note\": 3}]")]
        spans: Vec<Span>,
    ) -> Result<(), RpcError>;
}

#[wagon(description = "f32_rounded.interface.json")]
pub trait F32Rounded: Send + Sync {
    fn f(&self, #[default = 0.1] ratio: f32) -> Result<(), RpcError>;
}

// Defaults the wire carries and the Rust type that receives them cannot
// hold: the export refuses each, as the next ordinary build would.

pub type Ratio = f32;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Small {
    pub a: u8,
}

#[wagon(description = "u8_range.interface.json")]
pub trait U8Range: Send + Sync {
    fn f(&self, #[default(json = "300")] v: u8) -> Result<(), RpcError>;
}

#[wagon(description = "f32_alias.interface.json")]
pub trait F32Alias: Send + Sync {
    fn f(&self, #[default = 0.1] v: Ratio) -> Result<(), RpcError>;
}

#[wagon(description = "f32_json.interface.json")]
pub trait F32Json: Send + Sync {
    fn f(&self, #[default(json = "[0.5, 0.1]")] v: Vec<f32>) -> Result<(), RpcError>;
}

#[wagon(description = "field_range.interface.json")]
pub trait FieldRange: Send + Sync {
    fn f(&self, #[default(json = "[{\"a\": 1}, {\"a\": 256}]")] v: Vec<Small>) -> Result<(), RpcError>;
}

#[wagon(description = "negative_zero.interface.json")]
pub trait NegativeZero: Send + Sync {
    fn f(&self, #[default = -0.0] x: f64) -> Result<(), RpcError>;
}

#[wagon(description = "negative_zero_json.interface.json")]
pub trait NegativeZeroJson: Send + Sync {
    fn f(&self, #[default(json = "{\"k\": -0}")] x: HashMap<String, f32>) -> Result<(), RpcError>;
}

// The integer token `-0` is the integer 0.
#[wagon(description = "integer_minus_zero.interface.json")]
pub trait IntegerMinusZero: Send + Sync {
    fn f(&self, #[default(json = "-0")] n: i64) -> Result<(), RpcError>;
}

fn run(case: &str) -> Result<std::path::PathBuf, caravan_rpc::ExportError> {
    match case {
        "f32_rounded" => caravan_rpc::export::<dyn F32Rounded>(Some("1.0.0")),
        "u8_range" => caravan_rpc::export::<dyn U8Range>(Some("1.0.0")),
        "f32_alias" => caravan_rpc::export::<dyn F32Alias>(Some("1.0.0")),
        "f32_json" => caravan_rpc::export::<dyn F32Json>(Some("1.0.0")),
        "field_range" => caravan_rpc::export::<dyn FieldRange>(Some("1.0.0")),
        "negative_zero" => caravan_rpc::export::<dyn NegativeZero>(Some("1.0.0")),
        "negative_zero_json" => caravan_rpc::export::<dyn NegativeZeroJson>(Some("1.0.0")),
        "integer_minus_zero" => caravan_rpc::export::<dyn IntegerMinusZero>(Some("1.0.0")),
        "bool_for_integer" => caravan_rpc::export::<dyn BoolForInteger>(Some("1.0.0")),
        "fraction_for_integer" => caravan_rpc::export::<dyn FractionForInteger>(Some("1.0.0")),
        "integer_too_large" => caravan_rpc::export::<dyn IntegerTooLarge>(Some("1.0.0")),
        "null_not_nullable" => caravan_rpc::export::<dyn NullNotNullable>(Some("1.0.0")),
        "string_for_number" => caravan_rpc::export::<dyn StringForNumber>(Some("1.0.0")),
        "enum_value_unknown" => caravan_rpc::export::<dyn EnumValueUnknown>(Some("1.0.0")),
        "struct_field_missing" => caravan_rpc::export::<dyn StructFieldMissing>(Some("1.0.0")),
        "struct_field_unknown" => caravan_rpc::export::<dyn StructFieldUnknown>(Some("1.0.0")),
        "struct_field_null" => caravan_rpc::export::<dyn StructFieldNull>(Some("1.0.0")),
        "bytes_not_canonical" => caravan_rpc::export::<dyn BytesNotCanonical>(Some("1.0.0")),
        "list_element" => caravan_rpc::export::<dyn ListElement>(Some("1.0.0")),
        "map_value" => caravan_rpc::export::<dyn MapValue>(Some("1.0.0")),
        "nested_in_list" => caravan_rpc::export::<dyn NestedInList>(Some("1.0.0")),
        "double_option" => caravan_rpc::export::<dyn DoubleOption>(Some("1.0.0")),
        "required_cycle" => caravan_rpc::export::<dyn RequiredCycle>(Some("1.0.0")),
        "two_types" => caravan_rpc::export::<dyn TwoTypes>(Some("1.0.0")),
        "nullable_details" => caravan_rpc::export::<dyn NullableDetails>(Some("1.0.0")),
        "error_conflict" => caravan_rpc::export::<dyn ErrorConflict>(Some("1.0.0")),
        "camel" => caravan_rpc::export::<dyn Camel>(Some("1.0.0")),
        "default" => caravan_rpc::export::<dyn WithDefault>(Some("1.0.0")),
        "fine" => caravan_rpc::export::<dyn Fine>(Some("1.0.0")),
        other => panic!("no case {other}"),
    }
}

fn main() {
    let case = std::env::args().nth(1).expect("a case");
    match run(&case) {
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
        let crate_dir = dir.path();
        let caravan = fs::canonicalize(env!("CARGO_MANIFEST_DIR")).unwrap();
        fs::create_dir_all(crate_dir.join("src")).unwrap();
        fs::create_dir_all(crate_dir.join("examples")).unwrap();
        fs::write(
            crate_dir.join("Cargo.toml"),
            format!(
                "[package]\nname = \"nested\"\nversion = \"0.0.0\"\nedition = \"2024\"\n\n[workspace]\n\n[lib]\npath = \"src/lib.rs\"\n\n[dependencies]\ncaravan-rpc = {{ path = '{}', default-features = false }}\nserde = {{ version = \"1\", features = [\"derive\"] }}\n",
                caravan.display()
            ),
        )
        .unwrap();
        // Build against the versions the workspace already resolved.
        let lock = caravan.join("../Cargo.lock");
        if lock.exists() {
            fs::copy(&lock, crate_dir.join("Cargo.lock")).unwrap();
        }
        fs::write(crate_dir.join("src/lib.rs"), CRATE_LIB).unwrap();
        fs::write(crate_dir.join("examples/export.rs"), CRATE_EXPORT).unwrap();
        fs::write(crate_dir.join("examples/refuse.rs"), CRATE_REFUSE).unwrap();
        let target = Path::new(env!("CARGO_TARGET_TMPDIR")).join("export-crate-target");
        Nested { dir, target }
    }

    fn cargo(&self, export: bool, args: &[&str]) -> std::process::Output {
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

    fn example(&self, name: &str, args: &[&str]) -> std::process::Output {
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

/// The committed `Comments` description with its two defaults taken out: the
/// bytes the crate above must export.
fn comments_without_defaults() -> Vec<u8> {
    let committed = fs::read(root().join(format!("{CANONICAL}/comments.interface.json"))).unwrap();
    let kept: String = text(&committed)
        .lines()
        .filter(|line| !line.trim_start().starts_with("\"default\":"))
        .map(|line| format!("{line}\n"))
        .collect();
    kept.into_bytes()
}

#[test]
fn the_authors_first_export_in_a_crate_of_its_own() {
    let nested = Nested::new();
    let manifest = ["--manifest-path", "Cargo.toml"];

    // 1. The ordinary build with no file says how to create it.
    let out = nested.cargo(false, &["build", "--example", "export", manifest[0], manifest[1]]);
    assert!(!out.status.success(), "the build must ask for the file");
    let stderr = text(&out.stderr);
    assert!(
        stderr.contains("cannot read interface description comments.interface.json")
            && stderr.contains("to create it, add an example whose main calls caravan_rpc::export::<dyn Comments>(std::env::args().nth(1).as_deref())")
            && stderr.contains("an example sees the items of a library target, not of a binary")
            && stderr.contains("run `CARAVAN_EXPORT=1 cargo run --example export -- 1.0.0`"),
        "{stderr}"
    );

    // 2. An export build runs with the file missing; with no version it refuses.
    let out = nested.cargo(true, &["build", "--examples", manifest[0], manifest[1]]);
    assert!(out.status.success(), "{}", text(&out.stderr));
    let file = text(&nested.example("export", &["--file"]).stdout).trim().to_string();
    assert!(file.ends_with("comments.interface.json"), "{file}");
    assert!(Path::new(&file).starts_with(fs::canonicalize(nested.dir.path()).unwrap()), "{file}");
    assert!(!Path::new(&file).exists());
    let out = nested.example("export", &[]);
    assert_eq!(out.status.code(), Some(1));
    assert_eq!(
        text(&out.stderr),
        format!(
            "{file} does not exist yet: the first export needs a version; call caravan_rpc::export::<dyn Comments>(Some(\"1.0.0\")) (or the version you want)\n"
        )
    );
    assert!(!Path::new(&file).exists());

    // 3. With a version it writes the file: the committed Comments, less its defaults.
    let out = nested.example("export", &["1.4.0"]);
    assert!(out.status.success(), "{}", text(&out.stderr));
    assert_eq!(text(&out.stdout).trim(), file);
    let written = exported::accepted(Path::new(&file));
    let expected = comments_without_defaults();
    assert!(
        written == expected,
        "--- exported\n{}\n--- expected\n{}",
        text(&written),
        text(&expected)
    );
    assert_eq!(digest(&written), digest(&expected));

    // 4. The next ordinary build passes: the code agrees with the file.
    let out = nested.cargo(false, &["build", "--example", "export", manifest[0], manifest[1]]);
    assert!(out.status.success(), "{}", text(&out.stderr));

    // 5. A later export keeps the version; a given one replaces it.
    let out = nested.cargo(true, &["build", "--examples", manifest[0], manifest[1]]);
    assert!(out.status.success(), "{}", text(&out.stderr));
    assert!(nested.example("export", &[]).status.success());
    assert!(fs::read(&file).unwrap() == expected);
    assert!(nested.example("export", &["1.5.0"]).status.success());
    assert_eq!(
        text(&exported::accepted(Path::new(&file))),
        text(&expected).replace("\"version\": \"1.4.0\"", "\"version\": \"1.5.0\"")
    );
    // ... and the ordinary build still passes at the new version.
    let out = nested.cargo(false, &["build", "--example", "export", manifest[0], manifest[1]]);
    assert!(out.status.success(), "{}", text(&out.stderr));

    // 6. What a description cannot state is refused, naming where and why.
    // The example binary was built in step 5 with the export variable set.
    let refusals = [
        (
            "double_option",
            "DoubleOption: method f, parameter x: an Option inside an Option cannot be described: the wire cannot tell the two nulls apart; use one Option\n",
        ),
        (
            "required_cycle",
            "RequiredCycle: type Loop, field me: a struct that holds itself in a required, non-null field has no finite value (cycle Loop -> Loop): only an Option, a list or a map along it ends it\n",
        ),
        (
            "two_types",
            "TwoTypes: method f, parameter b: two types are named Item (`refuse::left::Item` and `refuse::right::Item`); rename one with #[wire(name = \"...\")]\n",
        ),
        (
            "nullable_details",
            "NullableDetails: error Busy, details: a details type is not nullable (details: null means no details), and this one is an Option\n",
        ),
        (
            "error_conflict",
            "ErrorConflict: method second, error Busy: the error Busy has different details here and in method first; one name declares one thing\n",
        ),
        (
            "camel",
            "Camel: method f, parameter user__id: parameters user_id and user__id have one camelCase form, userId\n",
        ),
    ];
    for (case, message) in refusals {
        let out = nested.example("refuse", &[case]);
        assert_eq!(out.status.code(), Some(1), "{case}: {}", text(&out.stdout));
        assert_eq!(text(&out.stderr), message, "{case}");
        assert!(!nested.dir.path().join(format!("{case}.interface.json")).exists(), "{case}");
    }

    // 7. A default no reader accepts for its type, or one an `f32` cannot
    // hold (which the ordinary build would refuse), is refused before anything
    // is written: no description and no temporary file is left behind.
    let invalid = |interface: &str, param: &str, why: &str| {
        format!(
            "{interface}: method f, parameter {param}: the default is not a value of the parameter's type, so a reader refuses the description (default-invalid): {why}\n"
        )
    };
    // The ordinary build's message, after the place.
    let beyond = |interface: &str, case: &str, param: &str, why: &str| {
        format!(
            "{interface}: method f, parameter {param}: {case}.interface.json: methods.f.params.{param} has a default whose value {why} (the Rust type there in parameter `{param}` of `f`), so a call that leaves the argument out could not be given the default\n"
        )
    };
    const NEGATIVE_ZERO: &str = " is negative zero, which a description cannot state (it writes zero as 0), so a call that leaves the argument out would be given -0.0 where the file states 0";
    assert_eq!(caravan_rpc::__macro_support::check::NEGATIVE_ZERO, NEGATIVE_ZERO);
    let invalid_defaults = [
        ("bool_for_integer", invalid("BoolForInteger", "depth", "a boolean where an integer belongs")),
        (
            "fraction_for_integer",
            "FractionForInteger: method f, parameter depth: fraction_for_integer.interface.json: methods.f.params.depth has a default whose value 0.5 is not an integer token (digits alone, with no fraction and no exponent), and the number there in parameter `depth` of `f` is an `i64`, which holds an integer, so a call that leaves the argument out could not be given the default\n".to_string(),
        ),
        (
            "integer_too_large",
            "IntegerTooLarge: method f, parameter depth: integer_too_large.interface.json: methods.f.params.depth has a default whose value 1e+300 is not an integer token (digits alone, with no fraction and no exponent), and the number there in parameter `depth` of `f` is an `i64`, which holds an integer, so a call that leaves the argument out could not be given the default\n".to_string(),
        ),
        (
            "null_not_nullable",
            "NullNotNullable: method f, parameter depth: the default is null, but the type is not nullable\n".to_string(),
        ),
        ("string_for_number", invalid("StringForNumber", "ratio", "a string where a number belongs")),
        ("enum_value_unknown", invalid("EnumValueUnknown", "tint", "\"purple\" is not a value of the enum Tint")),
        ("struct_field_missing", invalid("StructFieldMissing", "span", "the struct Span requires the field \"end\"")),
        ("struct_field_unknown", invalid("StructFieldUnknown", "span", "the struct Span has no field \"width\"")),
        ("struct_field_null", invalid("StructFieldNull", "span", "at end: null, for a type that is not nullable")),
        (
            "bytes_not_canonical",
            invalid("BytesNotCanonical", "data", "\"QR==\", bytes that are not padded standard base64 with zero unused bits"),
        ),
        ("list_element", invalid("ListElement", "items", "at [1]: a string where an integer belongs")),
        ("map_value", invalid("MapValue", "flags", "at [\"a\"]: a number where a boolean belongs")),
        ("nested_in_list", invalid("NestedInList", "spans", "at [1].note: a number where a string belongs")),
        (
            "f32_rounded",
            beyond("F32Rounded", "f32_rounded", "ratio", "0.1 is not a value of `f32`: it would be rounded"),
        ),
        ("u8_range", beyond("U8Range", "u8_range", "v", "300 does not fit `u8`, which holds 0 to 255")),
        ("f32_alias", beyond("F32Alias", "f32_alias", "v", "0.1 is not a value of `f32`: it would be rounded")),
        (
            "f32_json",
            beyond("F32Json", "f32_json", "v", "0.1 (at `[1]`) is not a value of `f32`: it would be rounded"),
        ),
        (
            "field_range",
            beyond("FieldRange", "field_range", "v", "256 (at `[1].a`) does not fit `u8`, which holds 0 to 255"),
        ),
        (
            "negative_zero",
            format!("NegativeZero: method f, parameter x: negative_zero.interface.json: methods.f.params.x has a default whose value -0.0{NEGATIVE_ZERO}\n"),
        ),
        (
            "negative_zero_json",
            format!("NegativeZeroJson: method f, parameter x: negative_zero_json.interface.json: methods.f.params.x has a default whose value -0 (at `[\"k\"]`){NEGATIVE_ZERO}\n"),
        ),
    ];
    for (case, message) in invalid_defaults {
        let out = nested.example("refuse", &[case]);
        assert_eq!(out.status.code(), Some(1), "{case}: {}", text(&out.stdout));
        assert_eq!(text(&out.stderr), message, "{case}");
        assert!(!nested.dir.path().join(format!("{case}.interface.json")).exists(), "{case}");
    }
    let left: Vec<String> = fs::read_dir(nested.dir.path())
        .unwrap()
        .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
        .filter(|name| name.ends_with(".tmp"))
        .collect();
    assert!(left.is_empty(), "temporary files left behind: {left:?}");

    // A map of lists of nullable strings is stated, in a file of its own.
    let out = nested.example("refuse", &["fine"]);
    assert!(out.status.success(), "{}", text(&out.stderr));
    let fine = exported::accepted(Path::new(text(&out.stdout).trim()));
    assert!(text(&fine).contains("\"additionalProperties\": {\n"), "{}", text(&fine));
    // A parameter's default is written as the description's value.
    let out = nested.example("refuse", &["default"]);
    assert!(out.status.success(), "{}", text(&out.stderr));
    let with_default = exported::accepted(Path::new(text(&out.stdout).trim()));
    assert!(text(&with_default).contains("\"default\": 3,\n"), "{}", text(&with_default));
    // The integer token `-0` is the integer 0, written `0`.
    let out = nested.example("refuse", &["integer_minus_zero"]);
    assert!(out.status.success(), "{}", text(&out.stderr));
    let zero = exported::accepted(Path::new(text(&out.stdout).trim()));
    assert!(text(&zero).contains("\"default\": 0,\n"), "{}", text(&zero));
}
