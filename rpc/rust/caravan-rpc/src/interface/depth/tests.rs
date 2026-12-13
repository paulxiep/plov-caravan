use std::collections::BTreeMap;

use super::*;
use crate::interface::model::{DeclaredError, Method, Param};

fn scalar(kind: TypeKind) -> Type {
    Type::new(kind)
}

fn list(inner: Type) -> Type {
    Type::new(TypeKind::List(Box::new(inner)))
}

fn named(name: &str) -> Type {
    Type::new(TypeKind::Ref(name.to_string()))
}

fn structure(fields: Vec<(&str, Type)>) -> NamedType {
    NamedType::Struct(
        fields
            .into_iter()
            .map(|(name, schema)| Field {
                name: name.to_string(),
                schema,
                required: true,
            })
            .collect(),
    )
}

fn empty() -> Description {
    Description {
        name: "Deep".to_string(),
        version: "1.0.0".to_string(),
        methods: Vec::new(),
        errors: BTreeMap::new(),
        types: BTreeMap::new(),
    }
}

/// A type of `testdata/interface/depth.txt`: `<levels>:<leaf>`.
fn table_type(text: &str) -> Type {
    let (levels, leaf) = text.rsplit_once(':').expect("<levels>:<leaf>");
    let mut chars: Vec<char> = Vec::new();
    let mut rest = levels;
    while let Some(c) = rest.chars().next() {
        if c == '[' {
            let (group, after) = rest[1..].split_once("]*").expect("[...]*n");
            let digits: String = after.chars().take_while(char::is_ascii_digit).collect();
            let n: usize = digits.parse().expect("a count");
            for _ in 0..n {
                chars.extend(group.chars());
            }
            rest = &after[digits.len()..];
        } else {
            chars.push(c);
            rest = &rest[1..];
        }
    }
    let mut ty = match leaf {
        "i" => scalar(TypeKind::Integer),
        "n" => scalar(TypeKind::Number),
        "s" => scalar(TypeKind::String),
        "b" => scalar(TypeKind::Bytes),
        name => named(name.strip_prefix('@').expect("a leaf")),
    };
    for c in chars.into_iter().rev() {
        match c {
            'L' => ty = list(ty),
            'M' => ty = Type::new(TypeKind::Map(Box::new(ty))),
            '?' => {
                assert!(!ty.nullable, "{text}");
                ty = ty.nullable();
            }
            other => panic!("no level {other}"),
        }
    }
    ty
}

/// `n` structs, each with a field to every struct, every field `levels`
/// lists deep.
fn complete(desc: &mut Description, n: usize, levels: usize) {
    let name = |i: usize| format!("S{i:03}");
    for i in 0..n {
        let fields: Vec<(String, Type)> = (0..n)
            .map(|j| {
                let mut ty = named(&name(j));
                for _ in 0..levels {
                    ty = list(ty);
                }
                (format!("f{j:03}"), ty)
            })
            .collect();
        desc.types.insert(
            name(i),
            structure(fields.iter().map(|(f, t)| (f.as_str(), t.clone())).collect()),
        );
    }
}

/// The shared table of the depth limit: every count and every message the
/// ordinary build gives.
#[test]
fn the_depth_limit_is_the_shared_tables() {
    let table = include_str!("../../../../../../testdata/interface/depth.txt");
    let mut cases: Vec<(String, Vec<&str>)> = Vec::new();
    for line in table.lines() {
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        if let Some(name) = line.strip_prefix("case ") {
            cases.push((name.to_string(), Vec::new()));
        } else {
            cases.last_mut().expect("a case").1.push(line);
        }
    }
    assert!(cases.len() >= 25, "{}", cases.len());
    let mut starts_seen = 0;
    for (name, lines) in &cases {
        let mut desc = empty();
        let mut want: Vec<(usize, usize, Option<String>)> = Vec::new();
        for line in lines {
            let (word, rest) = line.split_once(' ').unwrap_or((line, ""));
            match word {
                "type" => {
                    let mut parts = rest.split(' ');
                    let ty_name = parts.next().expect("a name");
                    // In the model's own order, reversed: the rule takes
                    // the fields in the order of the file.
                    let mut fields: Vec<(&str, Type)> = parts
                        .map(|f| {
                            let (n, t) = f.split_once('=').expect("<field>=<type>");
                            (n, table_type(t))
                        })
                        .collect();
                    fields.reverse();
                    desc.types.insert(ty_name.to_string(), structure(fields));
                }
                "enum" => {
                    desc.types.insert(
                        rest.to_string(),
                        NamedType::Enum(vec!["a".to_string(), "b".to_string()]),
                    );
                }
                "chain" => {
                    let n: usize = rest.parse().unwrap();
                    for i in 1..=n {
                        let ty = if i == n {
                            scalar(TypeKind::Integer)
                        } else {
                            named(&format!("S{:02}", i + 1))
                        };
                        desc.types.insert(format!("S{i:02}"), structure(vec![("f", ty)]));
                    }
                }
                "complete" => {
                    let (n, levels) = rest.split_once(' ').unwrap();
                    complete(&mut desc, n.parse().unwrap(), levels.parse().unwrap());
                }
                "param" | "result" => {
                    let (ty, default) = match rest.split_once(" default ") {
                        Some((ty, json)) => (ty, Some(serde_json::from_str(json).unwrap())),
                        None => (rest, None),
                    };
                    let schema = table_type(ty);
                    let k = desc.methods.len();
                    desc.methods.push(Method {
                        name: format!("m{k}"),
                        params: if word == "param" {
                            vec![Param {
                                name: "value".to_string(),
                                schema: schema.clone(),
                                default,
                            }]
                        } else {
                            Vec::new()
                        },
                        result: (word == "result").then_some(schema),
                        errors: Vec::new(),
                    });
                }
                "details" => {
                    let (error, ty) = rest.split_once(' ').unwrap();
                    desc.errors.insert(
                        error.to_string(),
                        DeclaredError {
                            details: Some(table_type(ty)),
                        },
                    );
                }
                "ok" | "refuse" => {
                    let mut parts = rest.splitn(3, ' ');
                    let found: usize = parts.next().unwrap().parse().unwrap();
                    let most: usize = parts.next().unwrap().parse().unwrap();
                    want.push((found, most, parts.next().map(str::to_string)));
                }
                other => panic!("{name}: no line {other}"),
            }
        }
        assert!(desc.methods.len() <= 10, "{name}");
        // The model holds methods in any order: the rule takes them sorted.
        desc.methods.reverse();
        let mut sorted: Vec<&Method> = desc.methods.iter().collect();
        sorted.sort_by(|a, b| a.name.cmp(&b.name));
        let mut starts: Vec<&Type> = Vec::new();
        for m in sorted {
            starts.extend(m.params.iter().map(|p| &p.schema));
            starts.extend(m.result.iter());
        }
        starts.extend(desc.errors.values().filter_map(|e| e.details.as_ref()));
        assert_eq!(starts.len(), want.len(), "{name}");
        let paths = Paths::new(&desc, starts.iter().copied());
        let mut messages = deep_paths(&desc)
            .into_iter()
            .map(|d| format!("{}: {}", d.start, d.message));
        for (ty, (found, most, message)) in starts.iter().zip(&want) {
            let (f, m, _) = paths.count(ty);
            assert_eq!((f, m), (*found, *most), "{name}");
            if let Some(message) = message {
                assert_eq!(messages.next().as_ref(), Some(message), "{name}");
            }
            starts_seen += 1;
        }
        assert_eq!(messages.next(), None, "{name}");
    }
    assert!(starts_seen > 80, "{starts_seen}");
}

/// A small deterministic generator.
struct Lcg(u64);

impl Lcg {
    fn below(&mut self, n: u64) -> u64 {
        self.0 = self
            .0
            .wrapping_mul(6_364_136_223_846_793_005)
            .wrapping_add(1_442_695_040_888_963_407);
        (self.0 >> 33) % n
    }
}

/// The deepest path from inside struct `s` by the rule, every simple path
/// tried (recursive, for small descriptions only).
fn brute(desc: &Description, s: &str, on_path: &mut Vec<String>) -> usize {
    let Some(NamedType::Struct(fields)) = desc.types.get(s) else {
        return 0;
    };
    on_path.push(s.to_string());
    let mut best = 0;
    for f in fields {
        let (levels, end) = levels_to(&f.schema);
        let here = match end {
            Some(t) if matches!(desc.types.get(t), Some(NamedType::Struct(_))) => {
                if on_path.iter().any(|p| p == t) {
                    levels + 1
                } else {
                    levels + 1 + brute(desc, t, on_path)
                }
            }
            _ => levels,
        };
        best = best.max(here);
    }
    on_path.pop();
    best
}

#[test]
fn the_count_is_every_simple_paths_largest() {
    let mut rng = Lcg(7);
    for _ in 0..400 {
        let n = 1 + rng.below(7) as usize;
        let name = |i: usize| format!("T{i}");
        let mut desc = empty();
        for i in 0..n {
            let fields: Vec<(&str, Type)> = (0..1 + rng.below(3))
                .map(|k| {
                    let inner = match rng.below(4) {
                        0 => scalar(TypeKind::Integer),
                        1 => named("E"),
                        _ => named(&name(rng.below(n as u64) as usize)),
                    };
                    let mut ty = inner;
                    for _ in 0..rng.below(2) {
                        ty = list(ty);
                    }
                    if rng.below(3) == 0 {
                        ty = ty.nullable();
                    }
                    (["a", "b", "c"][k as usize], ty)
                })
                .collect();
            desc.types.insert(name(i), structure(fields));
        }
        desc.types
            .insert("E".to_string(), NamedType::Enum(vec!["x".to_string()]));
        let starts: Vec<Type> = (0..n).map(|i| named(&name(i))).collect();
        let paths = Paths::new(&desc, starts.iter());
        for (i, ty) in starts.iter().enumerate() {
            let (found, most, _) = paths.count(ty);
            let want = 1 + brute(&desc, &name(i), &mut Vec::new());
            assert_eq!((found, most), (want, want), "T{i} of {:?}", desc.types);
        }
    }
}
