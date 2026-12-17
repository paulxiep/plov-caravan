//! An export and an ordinary build apply one rule to a parameter's default.
//!
//! A deterministic generator writes described wagons, each with one method
//! whose one parameter has a default: every leaf and container type the SDK
//! accepts (the integers, `f32`, `f64`, `bool`, `String`, bytes, `Option`,
//! `Vec`, `BTreeMap`, `HashMap`, `Box`, a struct, an enum, type aliases, and
//! the borrowed forms `&str` and `&[u8]`), with defaults that are and are not
//! values of the wire type and of the Rust type, at depth, written as Rust
//! literals or as `#[default(json = "…")]`. One crate holds them all. For each
//! wagon, the four verdicts must agree:
//!
//! 1. the export (`CARAVAN_EXPORT=1`) writes the file;
//! 2. the macro crate's own reader accepts the file;
//! 3. the ordinary build against the file passes;
//! 4. a call that leaves the argument out returns the file's default, bit for
//!    bit.
//!
//! When the export refuses, there is no exported file, so the ordinary build
//! is run against the file the export would have written (this test writes
//! it with the SDK's writer, from the same model the exporter builds), and it
//! must refuse too: an export refuses exactly what the next build would. When
//! the export writes, its bytes must be that file's.
//!
//! The crate is built once for the export; the ordinary build is repeated,
//! leaving out the wagons it refused, until it passes, so that one refused
//! wagon does not hide another; a last build serves the survivors and calls
//! each. `CARAVAN_AGREEMENT_WAGONS` (default 300) sets how many random wagons
//! join the fixed ones, and `CARAVAN_AGREEMENT_SEED` the seed.

mod exported;
mod support;

use std::collections::{BTreeMap, BTreeSet};
use std::fmt::Write as _;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

use caravan_rpc::__macro_support::model::{
    Description, Field, Method, NamedType, Param, Type, TypeKind,
};
use caravan_rpc::__macro_support::writer;
use serde_json::Value;

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

/// A parameter's type.
#[derive(Clone, Debug)]
enum Ty {
    Int(&'static str, i64, i64),
    F32,
    F64,
    Bool,
    Str,
    /// `caravan_rpc::Bytes`.
    Bytes,
    /// `Vec<u8>`, bytes on the wire as a parameter's type.
    VecU8,
    /// `&str`.
    BorrowStr,
    /// `&[u8]`.
    BorrowBytes,
    /// A type alias, by name, and what it stands for.
    Alias(&'static str, Box<Ty>),
    Opt(Box<Ty>),
    List(Box<Ty>),
    BMap(Box<Ty>),
    HMap(Box<Ty>),
    Boxed(Box<Ty>),
    /// The struct `S { a: u8, b: Option<f32> (may be absent), c: Vec<i16> }`.
    S,
    /// The enum `E`, wire values `x-y` and `b`.
    E,
}

const MAX_SAFE: i64 = 9_007_199_254_740_991;

const INTS: [(&str, i64, i64); 10] = [
    ("i8", -128, 127),
    ("i16", -32768, 32767),
    ("i32", -2147483648, 2147483647),
    ("i64", -MAX_SAFE, MAX_SAFE),
    ("isize", -MAX_SAFE, MAX_SAFE),
    ("u8", 0, 255),
    ("u16", 0, 65535),
    ("u32", 0, 4294967295),
    ("u64", 0, MAX_SAFE),
    ("usize", 0, MAX_SAFE),
];

/// The aliases the crate declares.
const ALIASES: [(&str, &str); 3] = [("Ratio", "f32"), ("Small", "u8"), ("Wide", "i16")];

fn int(name: &str) -> Ty {
    let (n, lo, hi) = INTS.iter().copied().find(|(n, _, _)| *n == name).expect("an integer type");
    Ty::Int(n, lo, hi)
}

fn alias(name: &'static str) -> Ty {
    let target = ALIASES.iter().find(|(a, _)| *a == name).expect("an alias").1;
    let inner = if target == "f32" { Ty::F32 } else { int(target) };
    Ty::Alias(name, Box::new(inner))
}

impl Ty {
    /// The type as the signature writes it.
    fn rust(&self) -> String {
        match self {
            Ty::Int(n, _, _) => n.to_string(),
            Ty::F32 => "f32".into(),
            Ty::F64 => "f64".into(),
            Ty::Bool => "bool".into(),
            Ty::Str => "String".into(),
            Ty::Bytes => "caravan_rpc::Bytes".into(),
            Ty::VecU8 => "Vec<u8>".into(),
            Ty::BorrowStr => "&str".into(),
            Ty::BorrowBytes => "&[u8]".into(),
            Ty::Alias(n, _) => format!("crate::{n}"),
            Ty::Opt(t) => format!("Option<{}>", t.rust()),
            Ty::List(t) => format!("Vec<{}>", t.rust()),
            Ty::BMap(t) => format!("std::collections::BTreeMap<String, {}>", t.rust()),
            Ty::HMap(t) => format!("std::collections::HashMap<String, {}>", t.rust()),
            Ty::Boxed(t) => format!("Box<{}>", t.rust()),
            Ty::S => "crate::S".into(),
            Ty::E => "crate::E".into(),
        }
    }

    /// The type the method returns: the owned form, and the expression that
    /// makes it from the parameter `p`.
    fn returned(&self) -> (String, &'static str) {
        match self {
            Ty::BorrowStr => ("String".into(), "p.to_string()"),
            Ty::BorrowBytes => ("Vec<u8>".into(), "p.to_vec()"),
            _ => (self.rust(), "p"),
        }
    }

    /// The description's type.
    fn model(&self) -> Type {
        match self {
            Ty::Int(..) => Type::new(TypeKind::Integer),
            Ty::F32 | Ty::F64 => Type::new(TypeKind::Number),
            Ty::Bool => Type::new(TypeKind::Boolean),
            Ty::Str | Ty::BorrowStr => Type::new(TypeKind::String),
            Ty::Bytes | Ty::VecU8 | Ty::BorrowBytes => Type::new(TypeKind::Bytes),
            Ty::Alias(_, t) | Ty::Boxed(t) => t.model(),
            Ty::Opt(t) => t.model().nullable(),
            Ty::List(t) => Type::new(TypeKind::List(Box::new(t.model()))),
            Ty::BMap(t) | Ty::HMap(t) => Type::new(TypeKind::Map(Box::new(t.model()))),
            Ty::S => Type::new(TypeKind::Ref("S".into())),
            Ty::E => Type::new(TypeKind::Ref("E".into())),
        }
    }

    /// Whether the type reaches `S` (and so, through its fields, nothing
    /// else named) and `E`.
    fn named(&self, s: &mut bool, e: &mut bool) {
        match self {
            Ty::S => *s = true,
            Ty::E => *e = true,
            Ty::Alias(_, t) | Ty::Opt(t) | Ty::List(t) | Ty::BMap(t) | Ty::HMap(t) | Ty::Boxed(t) => {
                t.named(s, e)
            }
            _ => {}
        }
    }
}

// ---------------------------------------------------------------------------
// Givens
// ---------------------------------------------------------------------------

/// A default: its JSON text, as the description spells it, and a Rust
/// expression for `#[default = …]` when one reads as the same value.
#[derive(Clone, Debug)]
struct Given {
    json: String,
    rust: Option<String>,
}

fn d(json: &str, rust: Option<&str>) -> Given {
    Given {
        json: json.to_string(),
        rust: rust.map(str::to_string),
    }
}

/// Integers: canonical JSON text and the value, in and out of each type's
/// range.
const INT_VALUES: [i64; 20] = [
    0, 1, -1, 7, 127, 128, 255, 256, -129, -128, 32767, 32768, 65535, 65536, -32769, 2147483647,
    2147483648, 4294967295, -2147483649, 9007199254740991,
];

/// Numbers an `f32` holds or does not: the JSON text and, when an `f32`
/// literal of it builds, that literal.
const F32_VALUES: [(&str, Option<&str>); 12] = [
    ("0.5", Some("0.5")),
    ("0.1", Some("0.1")),
    ("16777216", Some("16777216.0")),
    ("16777217", Some("16777217.0")),
    ("3.4028234663852886e+38", Some("3.4028234663852886e38")),
    ("1e+39", None),
    ("1.401298464324817e-45", None),
    ("1e-46", None),
    ("0.10000000149011612", Some("0.10000000149011612")),
    ("0", Some("0.0")),
    ("-1.5", Some("-1.5")),
    ("-0", Some("-0.0")),
];

const F64_VALUES: [(&str, Option<&str>); 13] = [
    ("1.50", Some("1.50")),
    ("1e2", Some("1e2")),
    ("100000000000000000000000", Some("100000000000000000000000.0")),
    ("1000000000000000000", None),
    ("0.1", Some("0.1")),
    ("1e+21", Some("1e21")),
    ("5e-324", Some("5e-324")),
    ("1000000000000000.2", Some("1000000000000000.2")),
    ("-1.5", Some("-1.5")),
    ("1.7976931348623157e+308", Some("1.7976931348623157e308")),
    ("0", Some("0.0")),
    ("-0", Some("-0.0")),
    ("7", Some("7.0")),
];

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

/// A random type; `top` for a parameter's own type, where the borrowed forms
/// and `Vec<u8>` may stand.
fn random_type(rng: &mut Rng, depth: usize, top: bool) -> Ty {
    let r = rng.below(100);
    if depth < 2 {
        match r {
            0..=11 => return Ty::Opt(Box::new(random_type(rng, depth + 1, false))),
            12..=23 => {
                // A list of `u8` is bytes (or, through an alias, refused):
                // a list of integers here is never one of `u8`.
                let element = match random_type(rng, depth + 1, false) {
                    Ty::Int("u8", ..) | Ty::Alias("Small", _) => int("u16"),
                    other => other,
                };
                return Ty::List(Box::new(element));
            }
            24..=29 => return Ty::BMap(Box::new(random_type(rng, depth + 1, false))),
            30..=33 => return Ty::HMap(Box::new(random_type(rng, depth + 1, false))),
            34..=36 => return Ty::Boxed(Box::new(random_type(rng, depth + 1, false))),
            _ => {}
        }
    }
    match r {
        37..=44 => Ty::S,
        45..=48 => Ty::E,
        49..=54 => alias(rng.pick(&["Ratio", "Small", "Wide"])),
        55..=57 if top => Ty::VecU8,
        58..=59 if top => Ty::BorrowStr,
        60..=61 if top => Ty::BorrowBytes,
        62..=67 => Ty::F32,
        68..=71 => Ty::F64,
        72..=74 => Ty::Bool,
        75..=77 => Ty::Str,
        78..=79 => Ty::Bytes,
        _ => int(rng.pick(&INTS).0),
    }
}

/// A random default for `ty`: often a value of the Rust type, often one of
/// the wire type the Rust type cannot hold, sometimes not one of the wire
/// type. `literal` says whether a Rust literal may be written for it.
fn random_default(rng: &mut Rng, ty: &Ty) -> Given {
    let wrong = rng.chance(12);
    match ty {
        Ty::Int(_, lo, hi) => {
            if wrong {
                return d(&rng.pick(&["1.5", "true", "\"7\"", "1e+300"]), None);
            }
            let v = if rng.chance(40) {
                rng.pick(&[*lo, *hi, 0])
            } else {
                rng.pick(&INT_VALUES)
            };
            let fits = (*lo..=*hi).contains(&v);
            let text = v.to_string();
            if rng.chance(5) {
                // The integer token `-0`.
                return d("-0", None);
            }
            d(&text, fits.then_some(text.as_str()))
        }
        Ty::F32 => {
            if wrong {
                return d(&rng.pick(&["\"x\"", "true"]), None);
            }
            let (json, lit) = rng.pick(&F32_VALUES);
            d(json, lit)
        }
        Ty::F64 => {
            if wrong {
                return d("\"x\"", None);
            }
            let (json, lit) = rng.pick(&F64_VALUES);
            d(json, lit)
        }
        Ty::Bool => {
            if wrong {
                return d("1", None);
            }
            let b = rng.pick(&["true", "false"]);
            d(b, Some(b))
        }
        Ty::Str => {
            if wrong {
                return d("5", None);
            }
            let (json, lit) = rng.pick(&[
                ("\"x\"", "\"x\".to_string()"),
                ("\"\"", "String::new()"),
                ("\"a\\\"b\"", "String::from(\"a\\\"b\")"),
            ]);
            d(json, Some(lit))
        }
        Ty::BorrowStr => d("\"x\"", Some("\"x\"")),
        Ty::Bytes => {
            let json = if wrong {
                rng.pick(&["\"QR==\"", "\"SGk\"", "[1]"])
            } else {
                rng.pick(&["\"SGk=\"", "\"\"", "\"QQ==\""])
            };
            d(json, None)
        }
        Ty::VecU8 => {
            if wrong {
                return d(&rng.pick(&["\"QR==\"", "[1]"]), None);
            }
            let (json, lit) = rng.pick(&[
                ("\"SGk=\"", "vec![72, 105]"),
                ("\"\"", "Vec::new()"),
                ("\"QQ==\"", "vec![65]"),
                ("\"SGk=\"", "b\"Hi\""),
                ("\"SGk=\"", "&[72, 105]"),
                ("\"SGk=\"", "[72, 105]"),
            ]);
            d(json, Some(lit))
        }
        Ty::BorrowBytes => {
            let (json, lit) = rng.pick(&[
                ("\"SGk=\"", "&[72, 105]"),
                ("\"\"", "&[]"),
                ("\"SGk=\"", "b\"Hi\""),
                ("\"SGk=\"", "vec![72, 105]"),
                ("\"\"", "Vec::new()"),
            ]);
            d(json, Some(lit))
        }
        Ty::Alias(_, t) => random_default(rng, t),
        Ty::Boxed(t) => {
            let inner = random_default(rng, t);
            d(&inner.json, None)
        }
        Ty::Opt(t) => {
            if rng.chance(25) {
                return d("null", Some("None"));
            }
            let inner = random_default(rng, t);
            // `Some(None)` is no default: the wire cannot tell it from `None`.
            let lit = inner.rust.filter(|r| r != "None").map(|r| format!("Some({r})"));
            Given {
                json: inner.json,
                rust: lit,
            }
        }
        Ty::List(t) => {
            let n = rng.below(3);
            let items: Vec<Given> = (0..n).map(|_| random_default(rng, t)).collect();
            let json = format!("[{}]", items.iter().map(|i| i.json.as_str()).collect::<Vec<_>>().join(","));
            let lit = if items.is_empty() {
                Some("Vec::new()".to_string())
            } else {
                items
                    .iter()
                    .map(|i| i.rust.clone())
                    .collect::<Option<Vec<_>>>()
                    .map(|parts| format!("vec![{}]", parts.join(", ")))
            };
            Given { json, rust: lit }
        }
        Ty::BMap(t) | Ty::HMap(t) => {
            let n = rng.below(3);
            let members: Vec<String> = (0..n)
                .map(|i| format!("\"k{i}\":{}", random_default(rng, t).json))
                .collect();
            d(&format!("{{{}}}", members.join(",")), None)
        }
        Ty::S => {
            let mut members = Vec::new();
            if !(wrong && rng.chance(50)) {
                members.push(format!("\"a\":{}", random_default(rng, &int("u8")).json));
            }
            if rng.chance(50) {
                let b = if rng.chance(20) {
                    "null".to_string()
                } else {
                    random_default(rng, &Ty::F32).json
                };
                members.push(format!("\"b\":{b}"));
            }
            let c: Vec<String> = (0..rng.below(3)).map(|_| random_default(rng, &int("i16")).json).collect();
            members.push(format!("\"c\":[{}]", c.join(",")));
            if wrong && rng.chance(50) {
                members.push("\"z\":1".into());
            }
            d(&format!("{{{}}}", members.join(",")), None)
        }
        Ty::E => {
            let json = if wrong { "\"B\"" } else { rng.pick(&["\"x-y\"", "\"b\""]) };
            d(json, None)
        }
    }
}

/// One generated wagon.
struct Case {
    ty: Ty,
    default: Given,
    /// Whether the default is written as a Rust literal.
    literal: bool,
    /// For some fixed wagons, whether the export must write (`Some(true)`)
    /// or refuse (`Some(false)`).
    must_write: Option<bool>,
}

impl Case {
    fn attribute(&self) -> String {
        if self.literal
            && let Some(rust) = &self.default.rust
        {
            return format!("#[default = {rust}]");
        }
        format!("#[default(json = {:?})]", self.default.json)
    }
}

/// The fixed wagons: every shape an export once wrote and the next build
/// refused, and the shapes beside them.
fn fixed() -> Vec<Case> {
    let case = |ty: Ty, json: &str, rust: Option<&str>| Case {
        literal: rust.is_some(),
        ty,
        default: d(json, rust),
        must_write: None,
    };
    let must = |write: bool, ty: Ty, json: &str| Case {
        literal: false,
        ty,
        default: d(json, None),
        must_write: Some(write),
    };
    let b = Box::new;
    vec![
        // Any JSON spelling of a number is a `number` default; an integer
        // position takes only an integer token.
        must(true, Ty::F64, "1.50"),
        must(true, Ty::F64, "1.0"),
        must(true, Ty::F64, "1e2"),
        must(true, Ty::F64, "100000000000000000000000"),
        must(true, Ty::F64, "1000000000000000000"),
        must(true, Ty::BMap(b(Ty::F64)), "{\"rate\":1000000000000000000}"),
        must(true, Ty::List(b(Ty::F64)), "[1E3,0.10,-2e-1]"),
        must(true, Ty::F32, "1.0"),
        must(false, int("i64"), "1.0"),
        must(false, int("i64"), "1e2"),
        must(false, Ty::BMap(b(int("i64"))), "{\"k\":1e2}"),
        must(false, int("i64"), "9007199254740992"),
        must(true, int("i64"), "9007199254740991"),
        // −2^127, the least `i128`, in both spellings, and the numbers
        // beside it: a number default, of any length of digits, in every
        // position; no integer default.
        must(true, Ty::F64, "-170141183460469231731687303715884105728"),
        must(true, Ty::F64, "-1.7014118346046923e+38"),
        must(true, Ty::F32, "-170141183460469231731687303715884105728"),
        must(true, Ty::F32, "-1.7014118346046923e38"),
        must(true, Ty::List(b(Ty::F64)), "[-170141183460469231731687303715884105728,170141183460469231731687303715884105728]"),
        must(true, Ty::BMap(b(Ty::F64)), "{\"k\":-170141183460469231731687303715884105728}"),
        must(true, Ty::Opt(b(Ty::F64)), "-170141183460469231731687303715884105728"),
        must(true, Ty::F64, "-340282366920938463463374607431768211456"),
        must(true, Ty::F64, "1111111111111111111111111111111111111111"),
        must(false, Ty::F32, "1000000000000000000000000000000000000000"),
        must(false, int("i64"), "-170141183460469231731687303715884105728"),
        must(false, int("u8"), "-170141183460469231731687303715884105728"),
        must(false, Ty::List(b(int("i64"))), "[-9223372036854775808]"),
        must(false, Ty::S, "{\"a\":-170141183460469231731687303715884105728,\"c\":[]}"),
        must(true, Ty::S, "{\"a\":1,\"b\":-170141183460469231731687303715884105728,\"c\":[]}"),
        // The same digits as Rust integer literals: a number, as the JSON
        // form takes them.
        case(Ty::F64, "-170141183460469231731687303715884105728", Some("-170141183460469231731687303715884105728")),
        case(Ty::F32, "170141183460469231731687303715884105728", Some("170141183460469231731687303715884105728")),
        case(Ty::F64, "1000000000000000000", Some("1000000000000000000")),
        case(Ty::Opt(b(Ty::F64)), "1000000000000000000", Some("Some(1000000000000000000)")),
        case(Ty::List(b(Ty::F64)), "[1000000000000000000]", Some("vec![1000000000000000000]")),
        case(int("i64"), "1000000000000000000", Some("1000000000000000000")),
        // Bytes written in Rust, in every spelling the type takes.
        case(Ty::VecU8, "\"SGk=\"", Some("b\"Hi\"")),
        case(Ty::VecU8, "\"SGk=\"", Some("[72, 105]")),
        case(Ty::VecU8, "\"SGk=\"", Some("&[72, 105]")),
        case(Ty::BorrowBytes, "\"SGk=\"", Some("b\"Hi\"")),
        case(Ty::BorrowBytes, "\"\"", Some("Vec::new()")),
        case(Ty::BorrowStr, "\"x\"", Some("\"x\".to_string()")),
        case(Ty::Str, "\"x\"", Some("\"x\"")),
        case(Ty::List(b(Ty::Str)), "[\"a\"]", Some("[\"a\"]")),
        case(Ty::Boxed(b(int("i64"))), "5", Some("5")),
        case(Ty::F64, "10000000000000000", None),
        case(int("u8"), "300", None),
        case(Ty::F32, "0.1", None),
        case(alias("Ratio"), "0.1", Some("0.1")),
        case(Ty::F32, "0.1", Some("0.1")),
        case(int("u64"), "-32769", None),
        case(int("i8"), "128", None),
        case(Ty::Opt(b(int("i16"))), "4294967295", None),
        case(Ty::S, "{\"a\":256,\"c\":[]}", None),
        case(Ty::List(b(Ty::S)), "[{\"a\":1,\"b\":1e-46,\"c\":[]}]", None),
        case(Ty::Boxed(b(int("u8"))), "256", None),
        case(Ty::HMap(b(alias("Small"))), "{\"k\":300}", None),
        case(Ty::BMap(b(alias("Wide"))), "{\"k\":32768}", None),
        case(Ty::List(b(Ty::Opt(b(Ty::F32)))), "[0.1]", Some("vec![Some(0.1)]")),
        case(Ty::F64, "-0", Some("-0.0")),
        case(Ty::F64, "-0", None),
        case(Ty::F32, "-0", None),
        case(Ty::BMap(b(Ty::F64)), "{\"k\":-0}", None),
        case(int("i64"), "-0", None),
        case(Ty::List(b(int("u16"))), "[-0]", None),
        case(int("i16"), "7", Some("7")),
        case(Ty::F32, "0.5", Some("0.5")),
        case(Ty::F32, "16777217", None),
        case(Ty::Bytes, "\"SGk=\"", None),
        case(Ty::BorrowStr, "\"x\"", Some("\"x\"")),
        case(Ty::BorrowBytes, "\"SGk=\"", Some("&[72, 105]")),
        case(Ty::VecU8, "\"SGk=\"", Some("vec![72, 105]")),
        case(Ty::E, "\"x-y\"", None),
        case(int("u8"), "1.5", None),
        case(int("usize"), "-1", None),
        case(Ty::F64, "1e+21", Some("1e21")),
    ]
}

fn generate(random: usize, seed: u64) -> Vec<Case> {
    let mut cases = fixed();
    let mut rng = Rng(seed | 1);
    for _ in 0..random {
        let ty = random_type(&mut rng, 0, true);
        let default = random_default(&mut rng, &ty);
        // A borrowed parameter's default is written in Rust: the JSON form
        // decodes an owned value.
        let borrowed = matches!(ty, Ty::BorrowStr | Ty::BorrowBytes);
        let literal = default.rust.is_some() && (borrowed || rng.chance(50));
        cases.push(Case { ty, default, literal, must_write: None });
    }
    cases
}

// ---------------------------------------------------------------------------
// The crate
// ---------------------------------------------------------------------------

const LIB_HEAD: &str = r#"#![allow(clippy::all, dead_code, unused)]
use caravan_rpc::{RpcError, WireShape, wagon};
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct S {
    pub a: u8,
    #[serde(default)]
    pub b: Option<f32>,
    pub c: Vec<i16>,
}

#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize, WireShape)]
pub enum E {
    #[serde(rename = "x-y")]
    A,
    #[serde(rename = "b")]
    B,
}

pub type Ratio = f32;
pub type Small = u8;
pub type Wide = i16;

pub struct P;
"#;

fn wagon_source(i: usize, case: &Case) -> String {
    let ty = case.ty.rust();
    let (returned, make) = case.ty.returned();
    let attribute = case.attribute();
    format!(
        "use caravan_rpc::{{RpcError, wagon}};\n\n#[wagon(description = \"d{i}.interface.json\")]\npub trait T{i}: Send + Sync {{\n    fn f(&self, {attribute} p: {ty}) -> Result<{returned}, RpcError>;\n}}\n\nimpl T{i} for crate::P {{\n    fn f(&self, p: {ty}) -> Result<{returned}, RpcError> {{\n        Ok({make})\n    }}\n}}\n"
    )
}

fn lib_source(live: &BTreeSet<usize>) -> String {
    let mut out = String::from(LIB_HEAD);
    for i in live {
        writeln!(out, "pub mod w{i};").unwrap();
    }
    out
}

/// The description the export writes for `case` when it accepts it: the
/// SDK's writer, on the model the exporter builds.
fn candidate(i: usize, case: &Case) -> Vec<u8> {
    let schema = case.ty.model();
    let default: Value = serde_json::from_str(&case.default.json).expect("the default is JSON");
    let mut types = BTreeMap::new();
    let (mut s, mut e) = (false, false);
    case.ty.named(&mut s, &mut e);
    if s {
        types.insert(
            "S".to_string(),
            NamedType::Struct(vec![
                Field { name: "a".into(), schema: Type::new(TypeKind::Integer), required: true },
                Field { name: "b".into(), schema: Type::new(TypeKind::Number).nullable(), required: false },
                Field {
                    name: "c".into(),
                    schema: Type::new(TypeKind::List(Box::new(Type::new(TypeKind::Integer)))),
                    required: true,
                },
            ]),
        );
    }
    if e {
        types.insert("E".to_string(), NamedType::Enum(vec!["x-y".into(), "b".into()]));
    }
    let description = Description {
        name: format!("T{i}"),
        version: "1.0.0".into(),
        methods: vec![Method {
            name: "f".into(),
            params: vec![Param { name: "p".into(), schema: schema.clone(), default: Some(default) }],
            result: Some(schema),
            errors: Vec::new(),
        }],
        errors: BTreeMap::new(),
        types,
    };
    writer::write(&description).expect("the writer writes it")
}

struct Crate {
    dir: PathBuf,
    target: PathBuf,
}

impl Crate {
    fn cargo(&self, export: bool, args: &[&str]) -> std::process::Output {
        let cargo = std::env::var_os("CARGO").unwrap_or_else(|| "cargo".into());
        let mut command = Command::new(cargo);
        command
            .current_dir(&self.dir)
            .args(args)
            .env("CARGO_TARGET_DIR", &self.target)
            .env("CARGO_TERM_COLOR", "never")
            .env_remove("CARAVAN_EXPORT");
        if export {
            command.env("CARAVAN_EXPORT", "1");
        }
        command.output().expect("cargo runs")
    }

    fn example(&self, name: &str) -> std::process::Output {
        let mut path = self.target.join("debug").join("examples").join(name);
        if cfg!(windows) {
            path.set_extension("exe");
        }
        Command::new(path).current_dir(&self.dir).output().expect("the example runs")
    }
}

fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

/// The wagons a failed build's errors point at (`--> src/w<i>.rs`).
fn failing(stderr: &str) -> BTreeSet<usize> {
    let mut out = BTreeSet::new();
    for (at, _) in stderr.match_indices("--> src/w") {
        let rest = &stderr[at + "--> src/w".len()..];
        let digits: String = rest.chars().take_while(char::is_ascii_digit).collect();
        if rest[digits.len()..].starts_with(".rs") {
            out.insert(digits.parse().expect("a wagon number"));
        }
    }
    out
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

const CALL_MAIN: &str = r#"use std::io::{Read, Write};

fn post(port: u16, i: usize) -> String {
    let mut s = std::net::TcpStream::connect(("127.0.0.1", port)).unwrap();
    let body = "{\"args\":{}}";
    let request = format!(
        "POST /_caravan/rpc/T{i}/f HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: T{i}@1.0.0\r\nConnection: close\r\nContent-Length: {}\r\n\r\n{body}",
        body.len()
    );
    s.write_all(request.as_bytes()).unwrap();
    let mut out = String::new();
    s.read_to_string(&mut out).unwrap();
    let status = out.split(' ').nth(1).unwrap_or("?").to_string();
    let body = out.split("\r\n\r\n").nth(1).unwrap_or("").replace('\n', " ");
    format!("{status} {body}")
}

fn main() {
    // SAFETY: before any other thread starts.
    unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
    let mut mount = caravan_rpc::mount::Mount::new();
    /* PROVIDE */
    let mounted = mount.build().unwrap();
    let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    listener.set_nonblocking(true).unwrap();
    std::thread::spawn(move || {
        use caravan_rpc::__macro_support::{axum, tokio};
        let runtime = tokio::runtime::Builder::new_multi_thread().enable_all().build().unwrap();
        runtime.block_on(async move {
            let listener = tokio::net::TcpListener::from_std(listener).unwrap();
            axum::serve(listener, mounted.routes::<()>()).await.unwrap();
        });
    });
    std::thread::sleep(std::time::Duration::from_millis(300));
    /* CALL */
}
"#;

fn call_source(live: &BTreeSet<usize>) -> String {
    let mut provide = String::new();
    let mut call = String::new();
    for i in live {
        writeln!(
            provide,
            "    caravan_rpc::provide::<dyn agree::w{i}::T{i}>(std::sync::Arc::new(agree::P));\n    mount = mount.interface::<dyn agree::w{i}::T{i}>();"
        )
        .unwrap();
        writeln!(call, "    println!(\"{i} {{}}\", post(port, {i}));").unwrap();
    }
    CALL_MAIN
        .replace("    /* PROVIDE */\n", &provide)
        .replace("    /* CALL */\n", &call)
}

// ---------------------------------------------------------------------------
// The property
// ---------------------------------------------------------------------------

#[test]
fn an_export_writes_exactly_what_the_next_build_accepts() {
    let random: usize = std::env::var("CARAVAN_AGREEMENT_WAGONS")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(300);
    let seed: u64 = std::env::var("CARAVAN_AGREEMENT_SEED")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(0x5eed_2026);
    let cases = generate(random, seed);
    let n = cases.len();

    let dir = tempfile::tempdir().unwrap();
    let caravan = fs::canonicalize(env!("CARGO_MANIFEST_DIR")).unwrap();
    let root = dir.path();
    fs::create_dir_all(root.join("src")).unwrap();
    fs::create_dir_all(root.join("examples")).unwrap();
    fs::write(
        root.join("Cargo.toml"),
        format!(
            "[package]\nname = \"agree\"\nversion = \"0.0.0\"\nedition = \"2024\"\n\n[workspace]\n\n[lib]\npath = \"src/lib.rs\"\n\n[dependencies]\ncaravan-rpc = {{ path = '{}', default-features = false, features = [\"server\"] }}\nserde = {{ version = \"1\", features = [\"derive\"] }}\n",
            caravan.display()
        ),
    )
    .unwrap();
    let lock = caravan.join("../Cargo.lock");
    if lock.exists() {
        fs::copy(&lock, root.join("Cargo.lock")).unwrap();
    }
    for (i, case) in cases.iter().enumerate() {
        fs::write(root.join(format!("src/w{i}.rs")), wagon_source(i, case)).unwrap();
    }
    let all: BTreeSet<usize> = (0..n).collect();
    fs::write(root.join("src/lib.rs"), lib_source(&all)).unwrap();
    let mut export_main = String::from("fn main() {\n");
    for i in 0..n {
        writeln!(
            export_main,
            "    match caravan_rpc::export::<dyn agree::w{i}::T{i}>(Some(\"1.0.0\")) {{\n        Ok(_) => println!(\"{i} wrote\"),\n        Err(e) => println!(\"{i} refused {{}}\", e.to_string().replace('\\n', \" \")),\n    }}"
        )
        .unwrap();
    }
    export_main.push_str("}\n");
    fs::write(root.join("examples/export.rs"), export_main).unwrap();
    let krate = Crate {
        dir: root.to_path_buf(),
        target: Path::new(env!("CARGO_TARGET_TMPDIR")).join("default-agreement-target"),
    };

    // 1. The export: one build, then each wagon's export.
    let out = krate.cargo(true, &["build", "--example", "export"]);
    assert!(out.status.success(), "the export build failed:\n{}", text(&out.stderr));
    let out = krate.example("export");
    assert!(out.status.success(), "{}", text(&out.stderr));
    let mut wrote: BTreeMap<usize, bool> = BTreeMap::new();
    let mut refusals: BTreeMap<usize, String> = BTreeMap::new();
    for line in text(&out.stdout).lines() {
        let (i, rest) = line.split_once(' ').expect("a verdict");
        let i: usize = i.parse().expect("a wagon number");
        wrote.insert(i, rest == "wrote");
        if let Some(why) = rest.strip_prefix("refused ") {
            refusals.insert(i, why.to_string());
        }
    }
    assert_eq!(wrote.len(), n);
    let left: Vec<String> = fs::read_dir(root.join("src"))
        .unwrap()
        .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
        .filter(|name| name.ends_with(".tmp"))
        .collect();
    assert!(left.is_empty(), "temporary files left behind: {left:?}");

    // 2. The file each wagon's export writes or would write, and the reader.
    let mut faults = Vec::new();
    let mut read_ok: BTreeMap<usize, bool> = BTreeMap::new();
    let mut file_defaults: BTreeMap<usize, Value> = BTreeMap::new();
    for (i, case) in cases.iter().enumerate() {
        let path = root.join(format!("src/d{i}.interface.json"));
        let expected = candidate(i, case);
        let file: Value = serde_json::from_slice(&expected).expect("the file is JSON");
        file_defaults.insert(i, file["methods"][0]["params"][0]["default"].clone());
        if wrote[&i] {
            let written = fs::read(&path).unwrap();
            if written != expected {
                faults.push(format!(
                    "{i}: {} = {}: the export wrote\n{}\nnot\n{}",
                    case.ty.rust(),
                    case.default.json,
                    text(&written),
                    text(&expected)
                ));
            }
            exported::accepted(&path);
        } else {
            assert!(!path.exists(), "{i}: the export refused and left {}", path.display());
            fs::write(&path, &expected).unwrap();
        }
        read_ok.insert(i, exported::verdict(&expected).is_ok());
    }

    // 3. The ordinary build, against every file, repeated without the wagons
    // it refuses until it passes.
    let mut live = all.clone();
    let mut built: BTreeMap<usize, bool> = all.iter().map(|i| (*i, true)).collect();
    let mut rounds = 0;
    loop {
        rounds += 1;
        fs::write(root.join("src/lib.rs"), lib_source(&live)).unwrap();
        let out = krate.cargo(false, &["build", "--lib"]);
        if out.status.success() {
            break;
        }
        let stderr = text(&out.stderr);
        let failed = failing(&stderr);
        assert!(
            !failed.is_empty() && failed.is_subset(&live) && rounds < 8,
            "round {rounds}: a build error names no live wagon:\n{stderr}"
        );
        for i in failed {
            built.insert(i, false);
            live.remove(&i);
        }
    }

    // 4. A call to each wagon the build accepted, leaving the argument out.
    fs::write(root.join("examples/call.rs"), call_source(&live)).unwrap();
    let out = krate.cargo(false, &["build", "--example", "call"]);
    assert!(out.status.success(), "the call example failed to build:\n{}", text(&out.stderr));
    let out = krate.example("call");
    assert!(out.status.success(), "{}", text(&out.stderr));
    let mut called: BTreeMap<usize, bool> = BTreeMap::new();
    let mut answers: BTreeMap<usize, String> = BTreeMap::new();
    for line in text(&out.stdout).lines() {
        let mut parts = line.splitn(3, ' ');
        let i: usize = parts.next().unwrap().parse().unwrap();
        let status = parts.next().unwrap_or("");
        let body = parts.next().unwrap_or("");
        let default = &file_defaults[&i];
        let ok = status == "200" && {
            let b = support::answer(200, body.as_bytes());
            b["ok"] == Value::Bool(true) && same(&b["result"], default)
        };
        called.insert(i, ok);
        answers.insert(i, format!("{status} {body}"));
    }

    // The four verdicts agree.
    let mut counts: BTreeMap<String, usize> = BTreeMap::new();
    for (i, case) in cases.iter().enumerate() {
        let (e, r, b) = (wrote[&i], read_ok[&i], built[&i]);
        let c = called.get(&i).copied();
        let agree = (if e { r && b && c == Some(true) } else { !b })
            && case.must_write.is_none_or(|must| must == e);
        let key = format!("export={e} reader={r} build={b} call={c:?}");
        *counts.entry(key.clone()).or_default() += 1;
        if !agree {
            faults.push(format!(
                "{i}: {} {} ({}): {key}; export: {}; call: {}",
                case.ty.rust(),
                case.attribute(),
                case.default.json,
                refusals.get(&i).map_or("wrote", String::as_str),
                answers.get(&i).map_or("-", String::as_str)
            ));
        }
    }
    let summary: Vec<String> = counts.iter().map(|(k, v)| format!("{v} {k}")).collect();
    println!("{n} wagons, {rounds} ordinary builds:\n{}", summary.join("\n"));
    assert!(faults.is_empty(), "{} disagreements:\n{}", faults.len(), faults.join("\n"));
    // Both sides of the property are exercised.
    assert!(wrote.values().any(|w| *w) && wrote.values().any(|w| !*w));
}
