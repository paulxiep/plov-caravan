//! The writer produces the exact bytes of every accepted description the kit
//! publishes, and the digest of those bytes; the model's rules refuse the
//! semantic faults a model can state.
//!
//! The loader below turns a description's JSON into the model. It is a test
//! aid, not a reader: it assumes the structure is right.

use std::fs;
use std::path::{Path, PathBuf};

use caravan_rpc::__macro_support::digest::digest;
use caravan_rpc::__macro_support::model::{
    DeclaredError, Description, Field, Method, NamedType, Param, Type, TypeKind, parse_version,
};
use caravan_rpc::__macro_support::writer::{WriteError, write};
use serde_json::Value;

fn root() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../../..")
}

fn files(dir: &Path, suffix: &str) -> Vec<PathBuf> {
    let mut found: Vec<PathBuf> = fs::read_dir(dir)
        .unwrap_or_else(|e| panic!("{}: {e}", dir.display()))
        .map(|entry| entry.unwrap().path())
        .filter(|p| p.file_name().unwrap().to_string_lossy().ends_with(suffix))
        .collect();
    found.sort();
    found
}

fn type_of(v: &Value) -> Type {
    let object = v.as_object().expect("a type is an object");
    if let Some(any) = object.get("anyOf") {
        let first = &any.as_array().unwrap()[0];
        return Type::new(TypeKind::Ref(ref_name(first))).nullable();
    }
    if object.contains_key("$ref") {
        return Type::new(TypeKind::Ref(ref_name(v)));
    }
    let (base, nullable) = match &object["type"] {
        Value::String(s) => (s.as_str(), false),
        Value::Array(pair) => (pair[0].as_str().unwrap(), true),
        other => panic!("type {other}"),
    };
    let kind = match base {
        "boolean" => TypeKind::Boolean,
        "integer" => TypeKind::Integer,
        "number" => TypeKind::Number,
        "string" if object.contains_key("contentEncoding") => TypeKind::Bytes,
        "string" => TypeKind::String,
        "array" => TypeKind::List(Box::new(type_of(&object["items"]))),
        "object" => TypeKind::Map(Box::new(type_of(&object["additionalProperties"]))),
        other => panic!("type {other}"),
    };
    Type { kind, nullable }
}

fn ref_name(v: &Value) -> String {
    v["$ref"]
        .as_str()
        .unwrap()
        .strip_prefix("#/$defs/")
        .unwrap()
        .to_string()
}

/// A JSON parser for the fixtures. `serde_json` refuses a value nested more
/// than 128 deep, and a description may nest 256 deep, so the two deep
/// fixtures need a parser with no such limit. It reads valid JSON only.
struct Parser<'a> {
    bytes: &'a [u8],
    at: usize,
}

impl Parser<'_> {
    fn skip(&mut self) {
        while matches!(self.bytes.get(self.at), Some(b' ' | b'\n' | b'\r' | b'\t')) {
            self.at += 1;
        }
    }

    fn eat(&mut self, byte: u8) {
        self.skip();
        assert_eq!(self.bytes[self.at], byte, "at byte {}", self.at);
        self.at += 1;
    }

    fn value(&mut self) -> Value {
        self.skip();
        match self.bytes[self.at] {
            b'{' => {
                self.at += 1;
                let mut map = serde_json::Map::new();
                self.skip();
                if self.bytes[self.at] == b'}' {
                    self.at += 1;
                    return Value::Object(map);
                }
                loop {
                    self.skip();
                    let key = self.string();
                    self.eat(b':');
                    let value = self.value();
                    map.insert(key, value);
                    self.skip();
                    let next = self.bytes[self.at];
                    self.at += 1;
                    if next == b'}' {
                        return Value::Object(map);
                    }
                    assert_eq!(next, b',');
                }
            }
            b'[' => {
                self.at += 1;
                let mut items = Vec::new();
                self.skip();
                if self.bytes[self.at] == b']' {
                    self.at += 1;
                    return Value::Array(items);
                }
                loop {
                    items.push(self.value());
                    self.skip();
                    let next = self.bytes[self.at];
                    self.at += 1;
                    if next == b']' {
                        return Value::Array(items);
                    }
                    assert_eq!(next, b',');
                }
            }
            b'"' => Value::String(self.string()),
            b't' => {
                self.at += 4;
                Value::Bool(true)
            }
            b'f' => {
                self.at += 5;
                Value::Bool(false)
            }
            b'n' => {
                self.at += 4;
                Value::Null
            }
            _ => {
                let start = self.at;
                while matches!(self.bytes.get(self.at), Some(b'-' | b'+' | b'.' | b'e' | b'E' | b'0'..=b'9')) {
                    self.at += 1;
                }
                let text = std::str::from_utf8(&self.bytes[start..self.at]).unwrap();
                if !text.contains(['.', 'e', 'E']) {
                    if let Ok(n) = text.parse::<i64>() {
                        return Value::from(n);
                    }
                    if let Ok(n) = text.parse::<u64>() {
                        return Value::from(n);
                    }
                }
                Value::from(text.parse::<f64>().unwrap())
            }
        }
    }

    fn string(&mut self) -> String {
        assert_eq!(self.bytes[self.at], b'"');
        self.at += 1;
        let mut out: Vec<u16> = Vec::new();
        let mut plain = String::new();
        loop {
            let b = self.bytes[self.at];
            match b {
                b'"' => {
                    self.at += 1;
                    break;
                }
                b'\\' => {
                    let e = self.bytes[self.at + 1];
                    self.at += 2;
                    let unit = match e {
                        b'"' => 0x22,
                        b'\\' => 0x5c,
                        b'/' => 0x2f,
                        b'b' => 0x08,
                        b't' => 0x09,
                        b'n' => 0x0a,
                        b'f' => 0x0c,
                        b'r' => 0x0d,
                        b'u' => {
                            let hex = std::str::from_utf8(&self.bytes[self.at..self.at + 4]).unwrap();
                            self.at += 4;
                            u16::from_str_radix(hex, 16).unwrap()
                        }
                        other => panic!("escape {other}"),
                    };
                    out.extend(plain.encode_utf16());
                    plain.clear();
                    out.push(unit);
                }
                _ => {
                    // Copy one UTF-8 character.
                    let len = match b {
                        0..=0x7f => 1,
                        0xc0..=0xdf => 2,
                        0xe0..=0xef => 3,
                        _ => 4,
                    };
                    plain.push_str(std::str::from_utf8(&self.bytes[self.at..self.at + len]).unwrap());
                    self.at += len;
                }
            }
        }
        out.extend(plain.encode_utf16());
        String::from_utf16(&out).expect("fixtures hold no lone surrogate")
    }
}

fn parse(bytes: &[u8]) -> Value {
    let mut parser = Parser { bytes, at: 0 };
    parser.value()
}

fn load(bytes: &[u8]) -> Description {
    let v: Value = parse(bytes);
    let methods = v["methods"]
        .as_array()
        .unwrap()
        .iter()
        .map(|m| Method {
            name: m["name"].as_str().unwrap().to_string(),
            params: m["params"]
                .as_array()
                .unwrap()
                .iter()
                .map(|p| Param {
                    name: p["name"].as_str().unwrap().to_string(),
                    schema: type_of(&p["schema"]),
                    default: p.get("default").cloned(),
                })
                .collect(),
            result: m.get("result").map(type_of),
            errors: m
                .get("errors")
                .map(|e| {
                    e.as_array()
                        .unwrap()
                        .iter()
                        .map(|n| n.as_str().unwrap().to_string())
                        .collect()
                })
                .unwrap_or_default(),
        })
        .collect();
    let errors = v
        .get("errors")
        .map(|e| {
            e.as_object()
                .unwrap()
                .iter()
                .map(|(name, d)| {
                    (
                        name.clone(),
                        DeclaredError {
                            details: d.get("details").map(type_of),
                        },
                    )
                })
                .collect()
        })
        .unwrap_or_default();
    let types = v
        .get("$defs")
        .map(|defs| {
            defs.as_object()
                .unwrap()
                .iter()
                .map(|(name, d)| {
                    let named = if let Some(values) = d.get("enum") {
                        NamedType::Enum(
                            values
                                .as_array()
                                .unwrap()
                                .iter()
                                .map(|s| s.as_str().unwrap().to_string())
                                .collect(),
                        )
                    } else {
                        let required: Vec<&str> = d
                            .get("required")
                            .map(|r| r.as_array().unwrap().iter().map(|s| s.as_str().unwrap()).collect())
                            .unwrap_or_default();
                        NamedType::Struct(
                            d["properties"]
                                .as_object()
                                .unwrap()
                                .iter()
                                .map(|(field, ty)| Field {
                                    name: field.clone(),
                                    schema: type_of(ty),
                                    required: required.contains(&field.as_str()),
                                })
                                .collect(),
                        )
                    };
                    (name.clone(), named)
                })
                .collect()
        })
        .unwrap_or_default();
    Description {
        name: v["name"].as_str().unwrap().to_string(),
        version: v["version"].as_str().unwrap().to_string(),
        methods,
        errors,
        types,
    }
}

#[test]
fn every_accepted_canonical_description_is_reproduced_byte_for_byte() {
    let dir = root().join("conformance/wire/testdata/canonical");
    let expect: Value = serde_json::from_slice(&fs::read(dir.join("expect.json")).unwrap()).unwrap();
    let accepted: Vec<(&String, &Value)> = expect
        .as_object()
        .unwrap()
        .iter()
        .filter(|(_, v)| v["verdict"] == "accept")
        .collect();
    assert_eq!(accepted.len(), 22, "expect.json lists 22 accepted descriptions");

    let found = files(&dir.join("accept"), ".interface.json");
    assert_eq!(found.len(), 22, "22 accepted descriptions are on disk");

    for path in &found {
        let name = path.file_name().unwrap().to_string_lossy().into_owned();
        let committed = fs::read(path).unwrap();
        let description = load(&committed);
        description
            .validate()
            .unwrap_or_else(|e| panic!("{name}: a valid description is refused: {e}"));
        let written = write(&description).unwrap_or_else(|e| panic!("{name}: {e}"));
        assert!(
            written == committed,
            "{name}: the written bytes differ from the committed bytes\n--- written\n{}\n--- committed\n{}",
            String::from_utf8_lossy(&written),
            String::from_utf8_lossy(&committed)
        );
        let want = expect[&name]["digest"].as_str().unwrap();
        assert_eq!(digest(&written), want, "{name}");
    }
}

#[test]
fn the_conformance_descriptions_are_reproduced_byte_for_byte() {
    let found = files(&root().join("conformance/testdata/descriptions"), ".interface.json");
    assert_eq!(found.len(), 3);
    for path in &found {
        let name = path.file_name().unwrap().to_string_lossy().into_owned();
        let committed = fs::read(path).unwrap();
        let description = load(&committed);
        description.validate().unwrap_or_else(|e| panic!("{name}: {e}"));
        let written = write(&description).unwrap();
        assert!(written == committed, "{name}: the written bytes differ from the committed bytes");
        assert_eq!(digest(&written), digest(&committed), "{name}");
    }
}

/// The semantic fixtures: each accepted description is reproduced and valid;
/// each rejected one whose fault a model can state is refused by `validate`.
#[test]
fn the_semantic_fixtures_agree_with_the_models_rules() {
    let dir = root().join("testdata/interface/semantic");
    let expect: Value = serde_json::from_slice(&fs::read(dir.join("expect.json")).unwrap()).unwrap();
    let expect = expect.as_object().unwrap();
    let accepted = expect.values().filter(|v| v["verdict"] == "accept").count();
    assert_eq!(accepted, 13);
    assert_eq!(expect.len(), 68);

    let model_rules = [
        "camel-collision",
        "dangling-error",
        "dangling-reference",
        "duplicate-name",
        "nullable-details",
        "omittable-not-nullable",
        "required-cycle",
        "unused-error",
        "unused-type",
    ];
    let (mut accepts, mut refused, mut versions) = (0, 0, 0);
    for (name, verdict) in expect {
        let bytes = fs::read(dir.join(name)).unwrap();
        if verdict["verdict"] == "accept" {
            let description = load(&bytes);
            description.validate().unwrap_or_else(|e| panic!("{name}: {e}"));
            let written = write(&description).unwrap();
            assert!(written == bytes, "{name}: the written bytes differ from the committed bytes");
            accepts += 1;
            continue;
        }
        let rule = verdict["rule"].as_str().unwrap();
        if rule == "version-grammar" {
            let v = parse(&bytes);
            let version = v["version"].as_str().unwrap();
            assert!(parse_version(version).is_err(), "{name}: {version:?} is accepted");
            versions += 1;
        } else if model_rules.contains(&rule) {
            let description = load(&bytes);
            assert!(description.validate().is_err(), "{name}: {rule} is not refused");
            refused += 1;
        }
    }
    assert_eq!(accepts, 13);
    assert_eq!(versions, 13);
    // camel-collision 3, dangling-error 1, dangling-reference 2, duplicate-name 3,
    // nullable-details 2, omittable-not-nullable 2, required-cycle 2, unused 3.
    assert_eq!(refused, 18);
}

#[test]
fn a_description_nested_past_the_limit_is_refused_by_the_writer() {
    let mut ty = Type::new(TypeKind::String);
    for _ in 0..300 {
        ty = Type::new(TypeKind::List(Box::new(ty)));
    }
    let description = Description {
        name: "Deep".to_string(),
        version: "1.0.0".to_string(),
        methods: vec![Method {
            name: "f".to_string(),
            params: Vec::new(),
            result: Some(ty),
            errors: Vec::new(),
        }],
        errors: Default::default(),
        types: Default::default(),
    };
    assert!(matches!(
        write(&description),
        Err(WriteError::TooDeep { max: 256, .. })
    ));
}

#[test]
fn a_default_is_written_with_its_keys_sorted_and_its_numbers_spelled() {
    let default: Value = serde_json::from_str(r#"{"b": [1.0, 1e21, 0.1, -0.0], "a": {"10": 1, "2": 2}}"#).unwrap();
    let description = Description {
        name: "Defaults".to_string(),
        version: "1.0.0".to_string(),
        methods: vec![Method {
            name: "f".to_string(),
            params: vec![Param {
                name: "x".to_string(),
                schema: Type::new(TypeKind::Map(Box::new(Type::new(TypeKind::String)))),
                default: Some(default),
            }],
            result: None,
            errors: Vec::new(),
        }],
        errors: Default::default(),
        types: Default::default(),
    };
    let text = String::from_utf8(write(&description).unwrap()).unwrap();
    let want = r#"          "default": {
            "a": {
              "10": 1,
              "2": 2
            },
            "b": [
              1,
              1e+21,
              0.1,
              0
            ]
          },"#;
    assert!(text.contains(want), "{text}");
}
