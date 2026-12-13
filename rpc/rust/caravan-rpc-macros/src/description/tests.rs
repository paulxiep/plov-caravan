//! The shared description fixtures, read as bytes, against this reader.
//!
//! - `conformance/wire/testdata/canonical/`: byte vectors for steps 1 and 2,
//!   with the binding rule, line, column and expected text.
//! - `testdata/interface/semantic/`: one fault of meaning (or of an earlier
//!   step) each, with the binding rule name.
//! - `testdata/interface/schema/`: structural fixtures; the folder is the
//!   verdict, and `reject-rules.json` names the rule of each rejected one.
//! - `conformance/testdata/descriptions/`: the `Conformance` descriptions.
//! - `wire/interface.md`: the worked description and the rule table.
//!
//! Each fixture test reads its whole set, reports every failing entry and
//! asserts the set's size, so a set that is not found fails.

use std::collections::{BTreeMap, BTreeSet};
use std::path::{Path, PathBuf};

use super::json::{self, Kind, Tree};
use super::model::{Json, Kind as TypeKind, NamedForm, Type};
use super::{Fault, read, rule};

fn repo() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../../..")
}

fn canonical_dir() -> PathBuf {
    repo().join("conformance/wire/testdata/canonical")
}

fn load(path: &Path) -> Vec<u8> {
    std::fs::read(path).unwrap_or_else(|e| panic!("read {}: {e}", path.display()))
}

/// The names of the files in `dir`, sorted.
fn files(dir: &Path) -> BTreeSet<String> {
    std::fs::read_dir(dir)
        .unwrap_or_else(|e| panic!("read {}: {e}", dir.display()))
        .map(|entry| entry.expect("a directory entry"))
        .filter(|entry| entry.file_type().is_ok_and(|t| t.is_file()))
        .map(|entry| entry.file_name().to_string_lossy().into_owned())
        .collect()
}

/// A JSON object file read with this reader's own JSON layer: each member's
/// value, as a [`Json`].
fn json_object(path: &Path) -> BTreeMap<String, Json> {
    let data = load(path);
    let tree = json::read_text(&data).unwrap_or_else(|f| panic!("{}: {f:?}", path.display()));
    let root = tree.node(tree.root);
    assert_eq!(root.kind, Kind::Object, "{} is an object", path.display());
    root.members
        .iter()
        .map(|m| (tree.key(m).to_string(), tree.to_json(m.value)))
        .collect()
}

fn field<'j>(entry: &'j Json, key: &str) -> Option<&'j Json> {
    match entry {
        Json::Object(members) => members.iter().find(|(k, _)| k == key).map(|(_, v)| v),
        _ => None,
    }
}

fn text_field<'j>(entry: &'j Json, key: &str) -> Option<&'j str> {
    match field(entry, key) {
        Some(Json::String(s)) => Some(s),
        _ => None,
    }
}

fn number_field(entry: &Json, key: &str) -> Option<usize> {
    match field(entry, key) {
        Some(Json::Number(n)) => n.text.parse().ok(),
        _ => None,
    }
}

/// Fail with every entry in `failures`, after `passed` of `total` passed.
fn report(set: &str, passed: usize, total: usize, failures: &[String]) {
    assert!(
        failures.is_empty(),
        "{set}: {passed}/{total} passed; failing:\n{}",
        failures.join("\n")
    );
    assert_eq!(passed, total, "{set}: every entry was checked");
}

fn describe(f: &Fault) -> String {
    format!(
        "{} {}:{} expected {:?} ({})",
        f.rule, f.line, f.column, f.expected, f.message
    )
}

#[test]
fn canonical_vectors() {
    let dir = canonical_dir();
    let expect = json_object(&dir.join("expect.json"));
    let accept = files(&dir.join("accept"));
    let reject = files(&dir.join("reject"));
    assert_eq!(expect.len(), 77, "canonical expect.json entries");
    assert_eq!(accept.len(), 22, "canonical accept/ files");
    assert_eq!(reject.len(), 55, "canonical reject/ files");
    let on_disk: BTreeSet<&String> = accept.iter().chain(&reject).collect();
    let listed: BTreeSet<&String> = expect.keys().collect();
    assert_eq!(on_disk, listed, "expect.json lists exactly the files");

    let mut failures = Vec::new();
    let mut passed = 0;
    for (name, want) in &expect {
        let verdict = text_field(want, "verdict");
        let (folder, verdict_ok) = if accept.contains(name) {
            ("accept", verdict == Some("accept"))
        } else {
            ("reject", verdict == Some("reject"))
        };
        if !verdict_ok {
            failures.push(format!(
                "{name}: in {folder}/ but its verdict is {verdict:?}"
            ));
            continue;
        }
        let data = load(&dir.join(folder).join(name));
        let got = read(&data);
        if folder == "accept" {
            let digest = format!("sha256:{}", sha256_hex(&data));
            match got {
                Err(f) => failures.push(format!("{name}: refused: {}", describe(&f))),
                Ok(_) if text_field(want, "digest") != Some(digest.as_str()) => failures.push(
                    format!("{name}: the file's digest {digest} is not the listed one"),
                ),
                Ok(_) => passed += 1,
            }
            continue;
        }
        let (Some(rule), Some(line), Some(column), Some(expected)) = (
            text_field(want, "rule"),
            number_field(want, "line"),
            number_field(want, "column"),
            text_field(want, "expected"),
        ) else {
            failures.push(format!("{name}: an incomplete expect.json entry"));
            continue;
        };
        let f = match got {
            Ok(_) => {
                failures.push(format!("{name}: accepted, want {rule}"));
                continue;
            }
            Err(f) => f,
        };
        if (f.rule, f.line, f.column, f.expected.as_str()) != (rule, line, column, expected) {
            failures.push(format!(
                "{name}: got {}; want {rule} {line}:{column} expected {expected:?}",
                describe(&f)
            ));
            continue;
        }
        if f.message.is_empty() {
            failures.push(format!("{name}: the fault has no message"));
            continue;
        }
        // The rule says whether a formatter repairs the file; the vector names
        // the accepted file it produces, or none.
        match field(want, "formatted") {
            Some(Json::Null) if !rule::formattable(f.rule) => passed += 1,
            Some(Json::String(target)) if rule::formattable(f.rule) => {
                if !accept.contains(target) {
                    failures.push(format!("{name}: formats to {target}, which is not in accept/"));
                } else {
                    passed += 1;
                }
            }
            other => failures.push(format!(
                "{name}: rule {} and \"formatted\" {other:?} disagree on whether a formatter repairs it",
                f.rule
            )),
        }
    }
    report("canonical vectors", passed, expect.len(), &failures);
}

#[test]
fn semantic_fixtures() {
    let dir = repo().join("testdata/interface/semantic");
    let expect = json_object(&dir.join("expect.json"));
    let mut on_disk = files(&dir);
    on_disk.remove("expect.json");
    assert_eq!(expect.len(), 68, "semantic expect.json entries");
    let listed: BTreeSet<String> = expect.keys().cloned().collect();
    assert_eq!(on_disk, listed, "expect.json lists exactly the files");
    let accepted = expect
        .values()
        .filter(|w| text_field(w, "verdict") == Some("accept"))
        .count();
    assert_eq!(accepted, 13, "semantic accept entries");

    let mut failures = Vec::new();
    let mut passed = 0;
    for (name, want) in &expect {
        let got = read(&load(&dir.join(name)));
        match (text_field(want, "verdict"), got) {
            (Some("accept"), Ok(_)) => {
                if name.ends_with(".interface.json") {
                    passed += 1;
                } else {
                    failures.push(format!(
                        "{name}: an accepted fixture is named *.interface.json"
                    ));
                }
            }
            (Some("accept"), Err(f)) => {
                failures.push(format!("{name}: refused: {}", describe(&f)));
            }
            (Some("reject"), result) => {
                let want_rule = text_field(want, "rule").unwrap_or("");
                if !matches!(text_field(want, "schema"), Some("accept" | "reject")) {
                    failures.push(format!("{name}: \"schema\" is not accept or reject"));
                    continue;
                }
                match result {
                    Ok(_) => failures.push(format!("{name}: accepted, want {want_rule}")),
                    Err(f) if f.rule == want_rule => passed += 1,
                    Err(f) => {
                        failures.push(format!("{name}: got {}, want {want_rule}", describe(&f)));
                    }
                }
            }
            (verdict, _) => failures.push(format!("{name}: verdict {verdict:?}")),
        }
    }
    report("semantic fixtures", passed, expect.len(), &failures);
}

#[test]
fn structural_fixtures() {
    let dir = repo().join("testdata/interface/schema");
    let rules = json_object(&dir.join("reject-rules.json"));
    let accept = files(&dir.join("accept"));
    let reject = files(&dir.join("reject"));
    assert_eq!(accept.len(), 9, "structural accept/ files");
    assert_eq!(reject.len(), 144, "structural reject/ files");

    let mut failures = Vec::new();
    for name in &reject {
        if !rules.contains_key(name) {
            failures.push(format!(
                "reject/{name}: reject-rules.json names no rule for it"
            ));
        }
    }
    for name in rules.keys() {
        if !reject.contains(name) {
            failures.push(format!(
                "reject-rules.json names {name}, which is not in reject/"
            ));
        }
    }
    let mut passed = 0;
    for name in &accept {
        match read(&load(&dir.join("accept").join(name))) {
            Ok(_) => passed += 1,
            Err(f) => failures.push(format!("accept/{name}: refused: {}", describe(&f))),
        }
    }
    for name in &reject {
        let Some(Json::String(want)) = rules.get(name) else {
            continue;
        };
        match read(&load(&dir.join("reject").join(name))) {
            Ok(_) => failures.push(format!("reject/{name}: accepted, want {want}")),
            Err(f) if f.rule == want => passed += 1,
            Err(f) => failures.push(format!("reject/{name}: got {}, want {want}", describe(&f))),
        }
    }
    report(
        "structural fixtures",
        passed,
        accept.len() + reject.len(),
        &failures,
    );
}

#[test]
fn conformance_descriptions() {
    let dir = repo().join("conformance/testdata/descriptions");
    let names: Vec<String> = files(&dir)
        .into_iter()
        .filter(|n| n.ends_with(".interface.json"))
        .collect();
    assert_eq!(names.len(), 3, "the Conformance descriptions");
    for name in names {
        let d = read(&load(&dir.join(&name)))
            .unwrap_or_else(|f| panic!("{name}: refused: {}", describe(&f)));
        assert_eq!(d.name, "Conformance");
        assert_eq!(name, format!("conformance-{}.interface.json", d.version));
    }
}

#[test]
fn rule_names_are_the_documents() {
    let doc = String::from_utf8(load(&repo().join("wire/interface.md"))).expect("UTF-8");
    let section = &doc[doc.find("## 13. Diagnostics").expect("the rule table")..];
    let names: Vec<&str> = section
        .lines()
        .filter_map(|line| line.strip_prefix("| `"))
        .filter_map(|rest| rest.split_once("` |").map(|(name, _)| name))
        .collect();
    assert_eq!(names, rule::ALL);
}

#[test]
fn worked_description_is_the_comments_file() {
    let doc = load(&repo().join("wire/interface.md"));
    let doc = String::from_utf8(doc).expect("UTF-8");
    let section = &doc[doc.find("## 2. A worked description").expect("section 2")..];
    let block = &section[section.find("```json\n").expect("a json block") + "```json\n".len()..];
    let block = &block[..block.find("```\n").expect("the block's end")];
    let file = load(&canonical_dir().join("accept/comments.interface.json"));
    assert_eq!(block.as_bytes(), file.as_slice());
}

fn ty(kind: TypeKind, nullable: bool) -> Type {
    Type { kind, nullable }
}

#[test]
fn comments_is_read_into_the_model() {
    let d = read(&load(
        &canonical_dir().join("accept/comments.interface.json"),
    ))
    .expect("accepted");
    assert_eq!(d.name, "Comments");
    assert_eq!(d.version.to_string(), "1.4.0");
    let methods: Vec<&str> = d.methods.iter().map(|m| m.name.as_str()).collect();
    assert_eq!(methods, ["delete_comment", "get_thread", "post_comment"]);

    let delete = &d.methods[0];
    assert_eq!(delete.result, None);
    assert_eq!(delete.errors, ["NotFound"]);

    let get = &d.methods[1];
    let params: Vec<&str> = get.params.iter().map(|p| p.name.as_str()).collect();
    assert_eq!(params, ["id", "depth"]);
    assert_eq!(get.params[0].default, None);
    assert_eq!(get.params[1].default, Some(Json::Number(super::model::Number::json("3"))));
    assert_eq!(get.params[1].schema, ty(TypeKind::Integer, false));
    assert_eq!(
        get.result,
        Some(ty(TypeKind::Ref("Comment".to_string()), true))
    );

    let post = &d.methods[2];
    assert_eq!(post.errors, ["NotFound", "RateLimited"]);
    assert_eq!(post.params[1].schema, ty(TypeKind::String, true));
    assert_eq!(
        post.params[2].default,
        Some(Json::String("visible".to_string()))
    );
    assert_eq!(
        post.params[2].schema,
        ty(TypeKind::Ref("Status".to_string()), false)
    );

    let errors: Vec<(&str, bool)> = d
        .errors
        .iter()
        .map(|e| (e.name.as_str(), e.details.is_some()))
        .collect();
    assert_eq!(errors, [("NotFound", false), ("RateLimited", true)]);

    let NamedForm::Struct(fields) = &d.named_type("Comment").expect("Comment").form else {
        panic!("Comment is a struct");
    };
    let shape: Vec<(&str, bool, bool)> = fields
        .iter()
        .map(|f| (f.name.as_str(), f.required, f.ty.nullable))
        .collect();
    assert_eq!(
        shape,
        [
            ("body", true, false),
            ("edited_by", false, true),
            ("id", true, false),
            ("parent_id", true, true),
            ("replies", true, false),
            ("status", true, false),
        ]
    );
    assert_eq!(
        fields[4].ty,
        ty(
            TypeKind::List(Box::new(ty(TypeKind::Ref("Comment".to_string()), false))),
            false
        )
    );
    assert_eq!(
        d.named_type("Status").expect("Status").form,
        NamedForm::Enum(vec!["hidden".to_string(), "visible".to_string()])
    );
}

#[test]
fn a_type_nested_252_levels_is_modeled_to_its_depth() {
    let d = read(&load(
        &canonical_dir().join("accept/nesting-type-limit.interface.json"),
    ))
    .expect("accepted");
    let mut levels = 0;
    let mut t = d.methods[0].result.as_ref().expect("a result");
    while let TypeKind::List(inner) | TypeKind::Map(inner) = &t.kind {
        levels += 1;
        t = inner;
    }
    assert_eq!(levels, 252);
}

#[test]
fn reserved_names_are_names() {
    let d = read(&load(
        &canonical_dir().join("accept/reserved-names.interface.json"),
    ))
    .expect("accepted");
    assert!(d.methods.iter().any(|m| m.name == "self"));
    assert!(
        d.methods
            .iter()
            .flat_map(|m| &m.params)
            .any(|p| p.name == "self")
    );
}

/// `minimal.interface.json` with its version replaced by `version`.
fn minimal_with_version(version: &str) -> Vec<u8> {
    let data = String::from_utf8(load(&canonical_dir().join("accept/minimal.interface.json")))
        .expect("UTF-8");
    let replaced = data.replace(
        "\"version\": \"1.0.0\"",
        &format!("\"version\": \"{version}\""),
    );
    assert_ne!(replaced, data, "the version was replaced");
    replaced.into_bytes()
}

/// The version strings every version reader of the SDK is tested against: a
/// copy of `version_table` in `caravan-rpc/src/interface/model.rs`, which
/// this crate cannot share code with. A change there is made here too.
const VERSIONS_READ: &[(&str, [u64; 3])] = &[
    ("0.0.0", [0, 0, 0]),
    ("1.2.0", [1, 2, 0]),
    ("1.2.3", [1, 2, 3]),
    ("10.20.30", [10, 20, 30]),
    ("1.2.9007199254740991", [1, 2, 9_007_199_254_740_991]),
    (
        "9007199254740991.9007199254740991.9007199254740991",
        [
            9_007_199_254_740_991,
            9_007_199_254_740_991,
            9_007_199_254_740_991,
        ],
    ),
];

/// Strings that are not versions; see [`VERSIONS_READ`].
const VERSIONS_REFUSED: &[&str] = &[
    "",
    "1",
    "1.2",
    "1.2.",
    ".1.2",
    "1..2",
    "1..3",
    "1.2.3.4",
    "01.2.0",
    "1.02.0",
    "1.2.00",
    "+1.2.0",
    "1.+2.0",
    "1.2.+0",
    "-1.2.0",
    "1.2.-0",
    "1.2.-3",
    "1.2.0-rc1",
    "1.2.0+build",
    "1_0.2.0",
    " 1.2.0",
    "1.2.0 ",
    "1. 2.0",
    "1.2.\u{0662}",
    "\u{0661}.2.0",
    "1.2.9007199254740992",
    "9007199254740992.0.0",
    "0.9007199254740992.0",
    "1.2.18446744073709551616",
    "1.2.99999999999999999999999999",
    "v1.2.0",
    "1.2.0\n",
];

#[test]
fn versions_read_as_the_runtime_crate_reads_them() {
    for (text, [major, minor, patch]) in VERSIONS_READ {
        let v = super::structure::parse_version(text).expect(text);
        assert_eq!(
            (v.major, v.minor, v.patch),
            (*major, *minor, *patch),
            "{text}"
        );
    }
    for text in VERSIONS_REFUSED {
        assert!(super::structure::parse_version(text).is_err(), "{text:?}");
    }
}

#[test]
fn version_components_are_bounded_at_2_pow_53_minus_1() {
    let d = read(&minimal_with_version("1.2.9007199254740991")).expect("the bound is accepted");
    assert_eq!(d.version.patch, 9_007_199_254_740_991);
    let d = read(&minimal_with_version(
        "9007199254740991.9007199254740991.9007199254740991",
    ))
    .expect("every component at the bound is accepted");
    assert_eq!(d.version.major, 9_007_199_254_740_991);
    for refused in [
        "1.2.9007199254740992",
        "9007199254740992.0.0",
        "1.9007199254740992.0",
        "1.2.18446744073709551616",
        "1.2.99999999999999999999",
    ] {
        let f = read(&minimal_with_version(refused)).expect_err(refused);
        assert_eq!(f.rule, rule::VERSION_GRAMMAR, "{refused}: {}", describe(&f));
        assert_eq!((f.line, f.column), (11, 14), "{refused}");
    }
}

/// A canonical file whose top-level object holds, under `"x"`, `depth - 1`
/// nested lists, so that its deepest list is at `depth`.
fn nested(depth: usize) -> Vec<u8> {
    let mut out = String::from("{\n  \"x\": ");
    let lists = depth - 1;
    for level in 1..lists {
        out.push_str("[\n");
        out.push_str(&"  ".repeat(level + 1));
    }
    out.push_str("[]");
    for level in (1..lists).rev() {
        out.push('\n');
        out.push_str(&"  ".repeat(level));
        out.push(']');
    }
    out.push_str("\n}\n");
    out.into_bytes()
}

#[test]
fn nesting_is_at_most_256_deep() {
    // At 256 the file passes steps 1 and 2 and is refused for its structure.
    let f = read(&nested(256)).expect_err("not a description");
    assert_eq!(f.rule, rule::MISSING_MEMBER, "{}", describe(&f));
    // At 257 the list that would open at depth 257 is a syntax fault there.
    let data = nested(257);
    let f = read(&data).expect_err("too deep");
    let opening = data
        .iter()
        .enumerate()
        .filter(|&(_, &b)| b == b'[')
        .map(|(i, _)| i)
        .nth(255)
        .expect("the 256th list");
    assert_eq!(f.rule, rule::JSON_SYNTAX);
    assert_eq!(f.expected, "JSON");
    assert_eq!(
        (f.line, f.column),
        super::position(&data, opening),
        "{}",
        describe(&f)
    );
    // Far deeper, the parser still refuses without recursion.
    let mut deep = b"{\"x\": ".to_vec();
    deep.extend(std::iter::repeat_n(b'[', 1_000_000));
    let f = read(&deep).expect_err("far too deep");
    // The first list opens at offset 6, so the 256th, at depth 257, opens at
    // offset 261, column 262.
    assert_eq!((f.rule, f.line, f.column), (rule::JSON_SYNTAX, 1, 262));
}

/// `minimal.interface.json` with a `$defs` entry no method reaches.
#[test]
fn an_unused_defs_entry_is_refused() {
    let data = String::from_utf8(load(&canonical_dir().join("accept/minimal.interface.json")))
        .expect("UTF-8");
    let with_defs = data.replacen(
        "{\n",
        "{\n  \"$defs\": {\n    \"Orphan\": {\n      \"enum\": [\n        \"a\"\n      ],\n      \"type\": \"string\"\n    }\n  },\n",
        1,
    );
    let f = read(with_defs.as_bytes()).expect_err("unused");
    assert_eq!(f.rule, rule::UNUSED_TYPE, "{}", describe(&f));
    assert_eq!((f.line, f.column), (3, 5));
}

#[test]
fn a_byte_form_message_shows_the_difference() {
    let f = read(&load(
        &canonical_dir().join("reject/layout-two-members-on-one-line.json"),
    ))
    .expect_err("refused");
    assert_eq!(f.rule, rule::LAYOUT);
    assert!(
        f.message.contains("\"\\n  \\\"schemaVersion\\\"\""),
        "{}",
        f.message
    );
}

#[test]
fn an_empty_file_and_trailing_content_are_syntax_faults() {
    for (data, at) in [
        (&b""[..], (1, 1)),
        (b"{}\n}", (2, 1)),
        (b"{\"a\": tru}", (1, 7)),
        (b"{\"a\": \"\\x\"}", (1, 8)),
        (b"{\"a\": \"\\u12\"}", (1, 8)),
        (b"{\"a\": 01}", (1, 8)),
        (b"{\"a\": 1.}", (1, 9)),
        (b"{\"a\" 1}", (1, 6)),
        (b"{\"a\": 1 \"b\": 2}", (1, 9)),
    ] {
        let f = read(data).expect_err("refused");
        assert_eq!(
            (f.rule, (f.line, f.column)),
            (rule::JSON_SYNTAX, at),
            "{:?}: {}",
            String::from_utf8_lossy(data),
            describe(&f)
        );
    }
}

/// The parse alone keeps what a decoder erases: a key's escaped spelling.
#[test]
fn the_parse_keeps_spellings_and_positions() {
    let data = b"{\"a\\u0062\": [1.0, \"x\"]}";
    let tree: Tree<'_> = json::parse(data).expect("one JSON value");
    let root = tree.node(tree.root);
    let m = root.members[0];
    assert_eq!(tree.key(&m), "ab");
    assert_eq!(tree.raw(m.key), "\"a\\u0062\"");
    let list = tree.node(m.value);
    assert_eq!(list.items.len(), 2);
    assert_eq!(tree.raw(list.items[0]), "1.0");
    assert_eq!(tree.first_token(list.items[0]), "1");
    assert_eq!(tree.node(list.items[1]).start, 18);
}

// ---------------------------------------------------------------------------
// SHA-256 (FIPS 180-4), for the digests the canonical vectors state
// ---------------------------------------------------------------------------

fn sha256_hex(data: &[u8]) -> String {
    const K: [u32; 64] = [
        0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4,
        0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe,
        0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f,
        0x4a7484aa, 0x5cb0a9dc, 0x76f988da, 0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7,
        0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc,
        0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b,
        0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070, 0x19a4c116,
        0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
        0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7,
        0xc67178f2,
    ];
    let mut h: [u32; 8] = [
        0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab,
        0x5be0cd19,
    ];
    let mut message = data.to_vec();
    message.push(0x80);
    while message.len() % 64 != 56 {
        message.push(0);
    }
    message.extend_from_slice(&((data.len() as u64) * 8).to_be_bytes());
    for block in message.chunks_exact(64) {
        let mut w = [0u32; 64];
        for (i, word) in block.chunks_exact(4).enumerate() {
            w[i] = u32::from_be_bytes([word[0], word[1], word[2], word[3]]);
        }
        for i in 16..64 {
            let s0 = w[i - 15].rotate_right(7) ^ w[i - 15].rotate_right(18) ^ (w[i - 15] >> 3);
            let s1 = w[i - 2].rotate_right(17) ^ w[i - 2].rotate_right(19) ^ (w[i - 2] >> 10);
            w[i] = w[i - 16]
                .wrapping_add(s0)
                .wrapping_add(w[i - 7])
                .wrapping_add(s1);
        }
        let [mut a, mut b, mut c, mut d, mut e, mut f, mut g, mut hh] = h;
        for i in 0..64 {
            let s1 = e.rotate_right(6) ^ e.rotate_right(11) ^ e.rotate_right(25);
            let ch = (e & f) ^ (!e & g);
            let t1 = hh
                .wrapping_add(s1)
                .wrapping_add(ch)
                .wrapping_add(K[i])
                .wrapping_add(w[i]);
            let s0 = a.rotate_right(2) ^ a.rotate_right(13) ^ a.rotate_right(22);
            let maj = (a & b) ^ (a & c) ^ (b & c);
            let t2 = s0.wrapping_add(maj);
            hh = g;
            g = f;
            f = e;
            e = d.wrapping_add(t1);
            d = c;
            c = b;
            b = a;
            a = t1.wrapping_add(t2);
        }
        for (slot, value) in h.iter_mut().zip([a, b, c, d, e, f, g, hh]) {
            *slot = slot.wrapping_add(value);
        }
    }
    h.iter().map(|word| format!("{word:08x}")).collect()
}

#[test]
fn sha256_matches_known_digests() {
    assert_eq!(
        sha256_hex(b""),
        "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    );
    assert_eq!(
        sha256_hex(b"abc"),
        "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
    );
}
