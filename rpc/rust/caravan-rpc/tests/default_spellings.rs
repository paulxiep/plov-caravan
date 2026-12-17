//! Every spelling of a number default, at every numeric type and position, is
//! taken or refused as a reference rule written here says, by an export and
//! by an ordinary build alike, with the reason the rule gives.
//!
//! The cells: Rust spellings (`0`, `-0`, `0.0`, `-0.0`, `0e0`, `-0e0`, `0.`,
//! `1_000`, `0x10`, `0b1`, `0o7`, suffixed ones, `1e2`, `3.5`, integers
//! beyond ±(2^53 − 1) and beyond `i128`, a suffix that is no Rust type) as
//! the parameter, inside `Some(…)` and as a `vec![…]` element; and JSON
//! spellings (`0`, `-0`, `0.0`, `-0.0`, `1E2`, `1e+2`, `3.5`, the extremes)
//! as the parameter, inside an `Option`, as a list element, as a map value and
//! as a struct field; each at every integer type, `f32` and `f64`. Beside
//! them, forms that are no value of the type in Rust: `Some(Some(1))` for an
//! `Option<i64>`, `Some(1)` for an `i64`, `String::new()` for bytes, a string
//! for an enum, a suffix on a string. One wagon per cell, in one crate:
//!
//! 1. the export (`CARAVAN_EXPORT=1`), built until it builds without the
//!    wagons the macro refuses, then run;
//! 2. the ordinary build against the file the rule says the export writes
//!    (or, for a refused cell, a file stating the value the spelling
//!    denotes), repeated without the wagons it refuses until it passes;
//! 3. a call to each wagon built, leaving the argument out.
//!
//! For each cell: both builds take it or both refuse it, as the rule says;
//! a refusal says the rule's reason; a call returns the rule's value, bit for
//! bit. The rule is [`expected`].

#![cfg(feature = "server")]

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
use serde_json::{Value, json};

const MAX_SAFE: i64 = 9_007_199_254_740_991;

/// A numeric Rust type: its name, and for an integer its range on the wire.
#[derive(Clone, Copy, Debug)]
struct Num {
    name: &'static str,
    range: Option<(i64, i64)>,
}

const NUMS: [Num; 12] = [
    Num { name: "i8", range: Some((-128, 127)) },
    Num { name: "i16", range: Some((-32768, 32767)) },
    Num { name: "i32", range: Some((-2147483648, 2147483647)) },
    Num { name: "i64", range: Some((-MAX_SAFE, MAX_SAFE)) },
    Num { name: "isize", range: Some((-MAX_SAFE, MAX_SAFE)) },
    Num { name: "u8", range: Some((0, 255)) },
    Num { name: "u16", range: Some((0, 65535)) },
    Num { name: "u32", range: Some((0, 4294967295)) },
    Num { name: "u64", range: Some((0, MAX_SAFE)) },
    Num { name: "usize", range: Some((0, MAX_SAFE)) },
    Num { name: "f32", range: None },
    Num { name: "f64", range: None },
];

/// Where the number stands.
#[derive(Clone, Copy, Debug, PartialEq)]
enum Pos {
    Param,
    Opt,
    /// An `Option`, the Rust value written with no `Some`.
    OptBare,
    List,
    Map,
    Field,
}

/// A spelling's token, as the reference reads it.
#[derive(Clone, Copy, Debug, PartialEq)]
enum Tok {
    /// An integer token (a Rust integer literal; JSON digits alone): its
    /// value when within ±(2^53 − 1), and the double it denotes.
    Int(Option<i64>, f64),
    /// Any other token (a Rust float literal; JSON with a fraction or an
    /// exponent): the double.
    Frac(f64),
    /// No number any type holds: a suffix that is no Rust type, or a value
    /// beyond the double's range.
    Bad,
}

/// One spelling: its text, its token, its suffix, and whether a Rust
/// spelling is negated.
#[derive(Clone, Copy, Debug)]
struct Spelling {
    text: &'static str,
    tok: Tok,
    suffix: Option<&'static str>,
    negated: bool,
}

const fn s(text: &'static str, tok: Tok, suffix: Option<&'static str>, negated: bool) -> Spelling {
    Spelling { text, tok, suffix, negated }
}

const P127: f64 = 170141183460469231731687303715884105728.0;

const RUST: [Spelling; 26] = [
    s("0", Tok::Int(Some(0), 0.0), None, false),
    s("-0", Tok::Int(Some(0), 0.0), None, true),
    s("0.0", Tok::Frac(0.0), None, false),
    s("-0.0", Tok::Frac(-0.0), None, true),
    s("0e0", Tok::Frac(0.0), None, false),
    s("-0e0", Tok::Frac(-0.0), None, true),
    s("0.", Tok::Frac(0.0), None, false),
    s("1_000", Tok::Int(Some(1000), 1000.0), None, false),
    s("0x10", Tok::Int(Some(16), 16.0), None, false),
    s("0b1", Tok::Int(Some(1), 1.0), None, false),
    s("0o7", Tok::Int(Some(7), 7.0), None, false),
    s("5i64", Tok::Int(Some(5), 5.0), Some("i64"), false),
    s("5u8", Tok::Int(Some(5), 5.0), Some("u8"), false),
    s("300u8", Tok::Int(Some(300), 300.0), Some("u8"), false),
    s("5f64", Tok::Frac(5.0), Some("f64"), false),
    s("5.0f32", Tok::Frac(5.0), Some("f32"), false),
    s("1e2", Tok::Frac(100.0), None, false),
    s("-1e2", Tok::Frac(-100.0), None, true),
    s("1.0", Tok::Frac(1.0), None, false),
    s("-1.0", Tok::Frac(-1.0), None, true),
    s("3.5", Tok::Frac(3.5), None, false),
    s("-5", Tok::Int(Some(-5), -5.0), None, true),
    s("1000000000000000000", Tok::Int(None, 1e18), None, false),
    s("-170141183460469231731687303715884105728", Tok::Int(None, -P127), None, true),
    s("170141183460469231731687303715884105728", Tok::Int(None, P127), None, false),
    s("5zz", Tok::Bad, None, false),
];

const JSON: [Spelling; 15] = [
    s("0", Tok::Int(Some(0), 0.0), None, false),
    s("-0", Tok::Int(Some(0), -0.0), None, false),
    s("0.0", Tok::Frac(0.0), None, false),
    s("-0.0", Tok::Frac(-0.0), None, false),
    s("0e0", Tok::Frac(0.0), None, false),
    s("-0e0", Tok::Frac(-0.0), None, false),
    s("1E2", Tok::Frac(100.0), None, false),
    s("1e+2", Tok::Frac(100.0), None, false),
    s("1.0", Tok::Frac(1.0), None, false),
    s("-1.0", Tok::Frac(-1.0), None, false),
    s("3.5", Tok::Frac(3.5), None, false),
    s("1000000000000000000", Tok::Int(None, 1e18), None, false),
    s("-170141183460469231731687303715884105728", Tok::Int(None, -P127), None, false),
    s("-1.7014118346046923e38", Tok::Frac(-P127), None, false),
    s("1e400", Tok::Bad, None, false),
];

/// Why a cell is refused: each says itself in the message by the words
/// [`Class::words`] lists.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
enum Class {
    /// No type takes the form: refused before any type is known.
    Form,
    /// A suffix that is not the receiving type.
    Suffix,
    /// A negated integer for an unsigned type.
    Negated,
    /// An integer token beyond ±(2^53 − 1) for an integer type.
    Beyond,
    /// An integer outside the integer type's range.
    Fit,
    /// No integer token, for an integer type, where the value is one.
    Token,
    /// Negative zero, for a float.
    NegativeZero,
    /// A value `f32` does not hold exactly.
    Rounded,
    /// A list of byte values that are not bytes, or a list where bytes go.
    Bytes,
    /// A value no description states at an integer type (`3.5`, `1e18`):
    /// the export's check of its model says so, and the ordinary build's
    /// reader of the file.
    NoInteger,
    /// A value under more or fewer `Some`s than the type has `Option`s.
    Options,
    /// `None` where the type is no `Option`.
    NotOption,
    /// A string form where no string goes.
    Text,
    /// An empty map constructor where no map goes.
    Map,
    /// A refusal of its own, told by these words.
    Says(&'static str),
}

impl Class {
    fn words(self, export: bool) -> Vec<&'static str> {
        match self {
            Class::Form => vec!["is no Rust number type", "beyond the range of a double", "is not valid JSON", "takes none"],
            Class::Suffix => vec!["literal, and "],
            Class::Negated => vec!["a negated integer, and "],
            Class::Beyond if export => vec!["the range of the wire's integers, and `"],
            Class::Beyond => vec!["an integer outside ±(2^53−1)"],
            Class::Fit => vec!["does not fit `"],
            Class::Token => vec!["is not an integer token"],
            Class::NegativeZero => vec!["is negative zero"],
            Class::Rounded => vec!["it would be rounded", "it is out of its range"],
            Class::Bytes => vec!["and a byte is a `u8`, an integer from 0 to 255", "where bytes (a base64 string) belongs"],
            Class::NoInteger if export => vec!["a number that is not an integer", "is not an integer token"],
            Class::NoInteger => vec!["a number that is not an integer"],
            Class::Options => vec!["with no `Some`, and", "under one `Some`, and", "under more than one `Some`, and"],
            Class::NotOption => vec!["is no `Option`: it takes"],
            Class::Text => vec!["not a string"],
            Class::Map => vec!["not a map"],
            Class::Says(words) => vec![words],
        }
    }
}

/// What the rule says of a cell: taken, with the value a call that leaves
/// the argument out is given (the file's default), or refused, why.
#[derive(Clone, Debug, PartialEq)]
enum Verdict {
    Taken(Value),
    Refused(Class),
    /// No verdict is stated: a form at a type, for what its refusal advises
    /// (step 4), and, where the export takes it, for the build of the file
    /// it wrote and the value a call is given.
    Open,
}

/// One cell.
#[derive(Clone, Debug)]
struct Cell {
    rust_form: bool,
    spelling: Spelling,
    num: Num,
    pos: Pos,
}

/// Whether `v` is a value of `f32`.
fn f32_holds(v: f64) -> bool {
    (v as f32) as f64 == v
}

/// The number, as JSON, an integer type is given for `v`, or a float type.
fn number(num: Num, v: f64) -> Value {
    if num.range.is_some() && v.fract() == 0.0 && v.abs() <= MAX_SAFE as f64 {
        json!(v as i64)
    } else {
        json!(v)
    }
}

/// The rule, for a number at a number place of `num` (not bytes).
fn at_number(sp: &Spelling, num: Num, rust_form: bool) -> Verdict {
    let value = match sp.tok {
        Tok::Bad => return Verdict::Refused(Class::Form),
        Tok::Int(_, v) | Tok::Frac(v) => v,
    };
    // A form of Rust is a value of the type as Rust reads it: a suffix
    // names the type, an unsigned type is not negated.
    if let Some(suffix) = sp.suffix
        && suffix != num.name
    {
        return Verdict::Refused(Class::Suffix);
    }
    match (sp.tok, num.range) {
        (Tok::Int(..), Some(_)) if rust_form && sp.negated && num.range.unwrap().0 == 0 => {
            Verdict::Refused(Class::Negated)
        }
        (Tok::Int(None, _), Some(_)) => Verdict::Refused(Class::Beyond),
        (Tok::Int(Some(i), _), Some((lo, hi))) => {
            if (lo..=hi).contains(&i) {
                Verdict::Taken(json!(i))
            } else {
                Verdict::Refused(Class::Fit)
            }
        }
        (Tok::Frac(v), Some(_)) => {
            if v.fract() == 0.0 && v.abs() <= MAX_SAFE as f64 {
                Verdict::Refused(Class::Token)
            } else {
                Verdict::Refused(Class::NoInteger)
            }
        }
        // A float: the double; an unsuffixed Rust integer literal is taken
        // as the JSON form takes the same digits.
        (_, None) => {
            if value == 0.0 && value.is_sign_negative() {
                Verdict::Refused(Class::NegativeZero)
            } else if num.name == "f32" && !f32_holds(value) {
                Verdict::Refused(Class::Rounded)
            } else {
                Verdict::Taken(json!(value))
            }
        }
        _ => unreachable!(),
    }
}

/// The rule.
fn expected(cell: &Cell) -> Verdict {
    let sp = &cell.spelling;
    if cell.pos == Pos::OptBare {
        return bare_option(sp, cell.num);
    }
    let bytes = cell.pos == Pos::List && cell.num.name == "u8";
    if !bytes {
        return match at_number(sp, cell.num, cell.rust_form) {
            Verdict::Taken(v) => Verdict::Taken(placed(cell.pos, v)),
            refused => refused,
        };
    }
    if matches!(sp.tok, Tok::Bad) {
        return Verdict::Refused(Class::Form);
    }
    // `Vec<u8>` is bytes: in Rust, a list of integer literals 0 to 255 is,
    // each of `u8` as Rust reads it; in JSON, bytes are a base64 string.
    if !cell.rust_form {
        return Verdict::Refused(Class::Bytes);
    }
    // Each byte is a `u8` as Rust reads it: its value first, which no one
    // edit corrects, then its suffix and its sign.
    let byte = match sp.tok {
        Tok::Int(Some(i), _) if (0..=255).contains(&i) => i as u8,
        _ => return Verdict::Refused(Class::Bytes),
    };
    if sp.suffix.is_some_and(|s| s != "u8") {
        return Verdict::Refused(Class::Suffix);
    }
    if sp.negated {
        return Verdict::Refused(Class::Negated);
    }
    Verdict::Taken(json!(caravan_rpc::codec::encode_base64(&[byte])))
}

/// The rule for a value written with no `Some` where the type is an
/// `Option`: Rust reads it as no value of the type. A default is told one
/// reason, the first: what is wrong with the value itself comes before the
/// `Option` it is not under, so the advice `Some(…)` is a value of the type.
fn bare_option(sp: &Spelling, num: Num) -> Verdict {
    match at_number(sp, num, true) {
        Verdict::Taken(_) => Verdict::Refused(Class::Options),
        refused => refused,
    }
}

/// A number at `pos`: inside a list, a map or a struct, or itself.
fn placed(pos: Pos, v: Value) -> Value {
    match pos {
        Pos::Param | Pos::Opt | Pos::OptBare => v,
        Pos::List => json!([v]),
        Pos::Map => json!({ "k": v }),
        Pos::Field => json!({ "v": v }),
    }
}

/// The struct of the field position for `num`.
fn field_struct(num: Num) -> String {
    let mut chars = num.name.chars();
    let first = chars.next().unwrap().to_ascii_uppercase();
    format!("F{first}{}", chars.as_str())
}

impl Cell {
    fn rust_type(&self) -> String {
        let t = self.num.name;
        match self.pos {
            Pos::Param => t.to_string(),
            Pos::Opt | Pos::OptBare => format!("Option<{t}>"),
            Pos::List => format!("Vec<{t}>"),
            Pos::Map => format!("std::collections::BTreeMap<String, {t}>"),
            Pos::Field => format!("crate::{}", field_struct(self.num)),
        }
    }

    fn attribute(&self) -> String {
        let t = self.spelling.text;
        if self.rust_form {
            return match self.pos {
                Pos::Param | Pos::OptBare => format!("#[default = {t}]"),
                Pos::Opt => format!("#[default = Some({t})]"),
                Pos::List => format!("#[default = vec![{t}]]"),
                _ => unreachable!(),
            };
        }
        let json = match self.pos {
            Pos::Param | Pos::Opt | Pos::OptBare => t.to_string(),
            Pos::List => format!("[{t}]"),
            Pos::Map => format!("{{\"k\":{t}}}"),
            Pos::Field => format!("{{\"v\":{t}}}"),
        };
        format!("#[default(json = {json:?})]")
    }

    fn schema(&self) -> Type {
        let leaf = Type::new(if self.num.range.is_some() { TypeKind::Integer } else { TypeKind::Number });
        match self.pos {
            Pos::Param => leaf,
            Pos::Opt | Pos::OptBare => leaf.nullable(),
            Pos::List if self.num.name == "u8" => Type::new(TypeKind::Bytes),
            Pos::List => Type::new(TypeKind::List(Box::new(leaf))),
            Pos::Map => Type::new(TypeKind::Map(Box::new(leaf))),
            Pos::Field => Type::new(TypeKind::Ref(field_struct(self.num))),
        }
    }

    /// The file's default: the rule's value for a cell it takes; else the
    /// value the spelling denotes, which the type may or may not hold (for
    /// a negative zero, `0`, the file's spelling of it).
    fn file_default(&self) -> Value {
        if let Verdict::Taken(v) = expected(self) {
            return v;
        }
        if self.pos == Pos::List && self.num.name == "u8" {
            let byte = match self.spelling.tok {
                Tok::Int(Some(i), _) if (0..=255).contains(&i) => i as u8,
                _ => 0,
            };
            return json!(caravan_rpc::codec::encode_base64(&[byte]));
        }
        let v = match self.spelling.tok {
            Tok::Int(_, v) | Tok::Frac(v) if v != 0.0 => v,
            _ => 0.0,
        };
        placed(self.pos, number(self.num, v))
    }
}

/// A cell beside the numbers: a form at a type, the file's type and default,
/// the rule's verdict, and, where the file states no value of its type, the
/// reader's reason the ordinary build refuses it with.
struct Other {
    rust_type: &'static str,
    attribute: &'static str,
    schema: Type,
    default: Value,
    verdict: Verdict,
    file_class: Option<Class>,
}

fn other(rust_type: &'static str, attribute: &'static str, schema: Type, default: Value, class: Class) -> Other {
    Other { rust_type, attribute, schema, default, verdict: Verdict::Refused(class), file_class: None }
}

/// The same, where the file cannot state the value the form denotes: the
/// reader refuses the file the ordinary build reads.
fn unstated(rust_type: &'static str, attribute: &'static str, schema: Type, default: Value, class: Class) -> Other {
    Other { file_class: Some(Class::Says("default-invalid")), ..other(rust_type, attribute, schema, default, class) }
}

fn taken(rust_type: &'static str, attribute: &'static str, schema: Type, default: Value) -> Other {
    Other { verdict: Verdict::Taken(default.clone()), ..other(rust_type, attribute, schema, default, Class::Form) }
}

/// Forms that are no value of the type in Rust, or whose refusal says
/// something of its own, at each kind of type: `Option`s written without
/// their `Some`s (through an alias, a `Box` and a borrow), string and map
/// forms at every kind, byte strings and byte lists, and echoed expressions.
fn others() -> Vec<Other> {
    let t = Type::new;
    let int = || t(TypeKind::Integer);
    let list = |x: Type| t(TypeKind::List(Box::new(x)));
    let map = |x: Type| t(TypeKind::Map(Box::new(x)));
    let named = |n: &str| t(TypeKind::Ref(n.into()));
    let tree = "std::collections::BTreeMap<String, i64>";
    let hash = "std::collections::HashMap<String, i64>";
    vec![
        other("Option<i64>", "#[default = Some(Some(1))]", int().nullable(), json!(1), Class::Options),
        other("i64", "#[default = Some(1)]", int(), json!(1), Class::Options),
        other("Vec<i64>", "#[default = vec![5f64]]", list(int()), json!([5]), Class::Suffix),
        other("String", "#[default = \"x\"suf]", t(TypeKind::String), json!("x"), Class::Form),
        other("i64", "#[default(json = \"1\"suf)]", int(), json!(1), Class::Form),
        // An `Option` takes a value only under its `Some`, through an
        // alias, a `Box` and a borrow, at every kind of value.
        other("crate::OI", "#[default = 5]", int().nullable(), json!(5), Class::Options),
        other("Box<Option<i64>>", "#[default = 5]", int().nullable(), json!(5), Class::Options),
        other("Option<Box<i64>>", "#[default = 5]", int().nullable(), json!(5), Class::Options),
        other("&Option<i64>", "#[default = 5]", int().nullable(), json!(5), Class::Options),
        other("Option<i64>", "#[default = (5)]", int().nullable(), json!(5), Class::Options),
        other("Option<String>", "#[default = \"x\"]", t(TypeKind::String).nullable(), json!("x"), Class::Options),
        other("Option<Vec<i64>>", "#[default = vec![1]]", list(int()).nullable(), json!([1]), Class::Options),
        other("Option<Vec<u8>>", "#[default = vec![72, 105]]", t(TypeKind::Bytes).nullable(), json!("SGk="), Class::Options),
        other("Option<Vec<u8>>", "#[default = b\"Hi\"]", t(TypeKind::Bytes).nullable(), json!("SGk="), Class::Options),
        other("Option<std::collections::BTreeMap<String, i64>>", "#[default = BTreeMap::new()]", map(int()).nullable(), json!({}), Class::Options),
        other("Vec<Option<i64>>", "#[default = vec![1]]", list(int().nullable()), json!([1]), Class::Options),
        taken("Vec<Option<i64>>", "#[default = vec![Some(1), None]]", list(int().nullable()), json!([1, null])),
        taken("crate::OI", "#[default = Some(5)]", int().nullable(), json!(5)),
        taken("Box<Option<i64>>", "#[default = Some(5)]", int().nullable(), json!(5)),
        taken("Option<i64>", "#[default(json = \"5\")]", int().nullable(), json!(5)),
        unstated("i64", "#[default = None]", int(), Value::Null, Class::NotOption),
        // A string form at every kind of type: the JSON form is advised only
        // for a value of an enum.
        unstated("i64", "#[default = \"x\"]", int(), json!("x"), Class::Text),
        unstated("bool", "#[default = \"x\"]", t(TypeKind::Boolean), json!("x"), Class::Text),
        unstated("f64", "#[default = \"x\"]", t(TypeKind::Number), json!("x"), Class::Text),
        unstated("Vec<u8>", "#[default = \"x\"]", t(TypeKind::Bytes), json!("x"), Class::Text),
        unstated("caravan_rpc::Bytes", "#[default = \"x\"]", t(TypeKind::Bytes), json!("x"), Class::Text),
        other("Vec<u8>", "#[default = String::new()]", t(TypeKind::Bytes), json!(""), Class::Text),
        unstated("Vec<i64>", "#[default = \"x\"]", list(int()), json!("x"), Class::Text),
        unstated(tree, "#[default = \"x\"]", map(int()), json!("x"), Class::Text),
        other("crate::Mode", "#[default = \"fast\".into()]", named("Mode"), json!("fast"), Class::Text),
        other("crate::Mode", "#[default = String::from(\"fast\")]", named("Mode"), json!("fast"), Class::Text),
        unstated("crate::Mode", "#[default = \"slow\"]", named("Mode"), json!("slow"), Class::Text),
        unstated("crate::Empty", "#[default = \"x\"]", named("Empty"), json!("x"), Class::Text),
        // An empty map constructor at every kind: the JSON form is advised
        // only for a struct with no required field.
        taken(tree, "#[default = HashMap::new()]", map(int()), json!({})),
        taken(hash, "#[default = BTreeMap::new()]", map(int()), json!({})),
        unstated("i64", "#[default = HashMap::new()]", int(), json!({}), Class::Map),
        unstated("bool", "#[default = BTreeMap::new()]", t(TypeKind::Boolean), json!({}), Class::Map),
        unstated("Vec<i64>", "#[default = HashMap::new()]", list(int()), json!({}), Class::Map),
        unstated("String", "#[default = HashMap::new()]", t(TypeKind::String), json!({}), Class::Map),
        unstated("crate::Mode", "#[default = HashMap::new()]", named("Mode"), json!({}), Class::Map),
        unstated("crate::Req", "#[default = HashMap::new()]", named("Req"), json!({}), Class::Map),
        other("crate::Empty", "#[default = HashMap::new()]", named("Empty"), json!({}), Class::Map),
        // Byte strings and byte values.
        other("Vec<u8>", "#[default = b\"x\"suf]", t(TypeKind::Bytes), json!("eA=="), Class::Says("a byte string takes none")),
        other("String", "#[default = b\"hi\"]", t(TypeKind::String), json!("hi"), Class::Says("is a default for bytes")),
        other("Vec<u8>", "#[default = vec![300]]", t(TypeKind::Bytes), json!(""), Class::Says("the byte at `[0]` is 300")),
        other("Vec<Vec<u8>>", "#[default = vec![vec![1, 300]]]", list(t(TypeKind::Bytes)), json!([""]), Class::Says("the byte at `[0][1]` is 300")),
        other("Option<Vec<u8>>", "#[default = Some(vec![300])]", t(TypeKind::Bytes).nullable(), json!(""), Class::Says("the byte at `[0]` is 300")),
        other("Vec<u8>", "#[default = vec![-1]]", t(TypeKind::Bytes), json!(""), Class::Says("the byte at `[0]` is -1, written `-1`, and")),
        // A byte out of range under a suffix: the value and the index first,
        // and no spelling, since none corrects it.
        other(
            "Vec<u8>",
            "#[default = vec![300u16]]",
            t(TypeKind::Bytes),
            json!(""),
            Class::Says("the byte at `[0]` is 300, written `300u16`, and a byte is a `u8`, an integer from 0 to 255"),
        ),
        // Echoed expressions, spaced as written.
        other("Vec<i64>", "#[default = <Vec<i64>>::new()]", list(int()), json!([]), Class::Says("`<Vec<i64>>::new()` is not a form")),
        other("i64", "#[default = - -5]", int(), json!(5), Class::Says("`- -5`: only a number literal can be negated")),
        other("i64", "#[default = -true]", int(), json!(1), Class::Says("`-true`: only a number literal can be negated")),
        // `Some`s around a value of another kind than the type takes, and a
        // byte string at an enum the build cannot see into: no spelling is
        // advised.
        Other {
            file_class: Some(Class::Says("a number where a list belongs")),
            ..other("Vec<Option<i64>>", "#[default = Some(-0)]", list(int().nullable()), json!([]), Class::Says("is no `Option`: it takes a list"))
        },
        other("crate::Mode", "#[default = b\"hi\"]", named("Mode"), json!("fast"), Class::Says("is not bytes: it takes a value of the enum `Mode`")),
        // A float beyond 2^53 at an integer type is no integer token.
        Other {
            file_class: Some(Class::Says("default-invalid")),
            ..other("i64", "#[default = 1e39]", int(), json!(1e39), Class::Says("is not an integer token (digits alone, with no fraction and no exponent), and the number there"))
        },
    ]
}

/// A wagon of the crate: its Rust type, its attribute, its file's type and
/// default, and the rule's verdict.
struct Wagon {
    label: String,
    rust_type: String,
    attribute: String,
    schema: Type,
    default: Value,
    verdict: Verdict,
    /// Why the ordinary build refuses it, where that is not the export's
    /// reason: a file that states, at an integer type, a value no integer
    /// type holds is refused by the reader of the file, before the default.
    file_class: Option<Class>,
}

/// The reader's reason for the file of `cell`, when the rule refuses the
/// cell and the file states, at an integer type, no integer of the wire.
fn file_class(cell: &Cell) -> Option<Class> {
    let bytes = cell.pos == Pos::List && cell.num.name == "u8";
    let v = match cell.spelling.tok {
        Tok::Int(_, v) | Tok::Frac(v) => v,
        Tok::Bad => return None,
    };
    if bytes || cell.num.range.is_none() || matches!(expected(cell), Verdict::Taken(_)) {
        return None;
    }
    if v.fract() != 0.0 {
        Some(Class::NoInteger)
    } else if v.abs() > MAX_SAFE as f64 {
        Some(Class::Beyond)
    } else {
        None
    }
}

/// The forms a refusal advises a spelling for, or would: under too many or
/// too few `Some`s, `None`, a string, an empty map, a byte string, each of
/// several kinds of value, and in a list.
const OPEN_FORMS: [&str; 23] = [
    "Some(vec![Some(1)])",
    "5",
    "Some(5)",
    "Some(Some(5))",
    "Some(-0)",
    "None",
    "\"fast\"",
    "Some(\"fast\")",
    "\"x\"",
    "HashMap::new()",
    "Some(HashMap::new())",
    "b\"hi\"",
    "Some(b\"hi\")",
    "vec![1]",
    "Some(vec![1])",
    "vec![Some(1)]",
    "true",
    "Some(true)",
    "0.5",
    "-0.0",
    "vec![\"fast\"]",
    "vec![HashMap::new()]",
    "vec![b\"hi\"]",
];

/// The types each open form is written at: every leaf kind through an
/// alias the build cannot see into, and lists, maps, `Option`s and an enum,
/// and an `Option` of an enum and of a struct, written and through an alias.
const OPEN_TYPES: [&str; 25] = [
    "Option<crate::Mode>",
    "Option<crate::Empty>",
    "crate::AOptMode",
    "crate::AI64",
    "crate::AU8",
    "crate::AF32",
    "crate::AF64",
    "crate::ABool",
    "crate::AString",
    "crate::ABytes",
    "crate::AVec",
    "crate::AMap",
    "crate::AOpt",
    "crate::AMode",
    "crate::AEmpty",
    "Vec<i64>",
    "std::collections::BTreeMap<String, i64>",
    "Option<i64>",
    "Option<String>",
    "Option<Vec<i64>>",
    "Vec<Option<i64>>",
    "crate::Mode",
    "Vec<crate::Mode>",
    "Vec<crate::ABytes>",
    "Vec<crate::Empty>",
];

/// Faults of one place, alone and in pairs, at a plain parameter, at a list
/// element and at a byte element: a wrong suffix (S), a value out of range
/// (R), a negated literal for an unsigned type (N), no integer token (T), a
/// value `f32` does not hold (F), negative zero (Z), a missing `Some` (M),
/// an excess `Some` (E), a wrong kind (K). Each is refused; it advises no
/// spelling, or the one that corrects everything, which step 4 builds. A
/// pair one place cannot hold (T with N: a negated literal that is an
/// integer token; R with F or Z; M with E) is left out, and so are F, Z and
/// M at a byte, which is a `u8`. `(faults, Rust type, form)`.
const PAIRS: [(&str, &str, &str); 79] = [
    // A negated integer beyond ±(2^53 − 1) for an unsigned type: without
    // its `-`, still beyond.
    ("N+R", "u64", "-9007199254740993"),
    // A plain parameter.
    ("S", "u8", "5i16"),
    ("R", "u8", "300"),
    ("N", "u8", "-0"),
    ("T", "u8", "5.0"),
    ("F", "f32", "0.1"),
    ("Z", "f64", "-0.0"),
    ("M", "Option<u8>", "5"),
    ("E", "u8", "Some(5)"),
    ("K", "u8", "true"),
    ("S+R", "u8", "300i16"),
    ("S+N", "u8", "-0i16"),
    ("S+T", "u8", "5f64"),
    ("S+F", "f32", "0.1f64"),
    ("S+Z", "f64", "-0.0f32"),
    ("S+M", "Option<u8>", "5i16"),
    ("S+E", "u8", "Some(5i16)"),
    ("S+K", "bool", "5i16"),
    ("R+N", "u8", "-300"),
    ("R+T", "u8", "300.0"),
    ("R+M", "Option<u8>", "300"),
    ("R+E", "u8", "Some(300)"),
    ("N+M", "Option<u8>", "-0"),
    ("N+E", "u8", "Some(-0)"),
    ("N+K", "String", "-0"),
    ("T+M", "Option<u8>", "5.0"),
    ("T+E", "u8", "Some(5.0)"),
    ("F+M", "Option<f32>", "0.1"),
    ("F+E", "f32", "Some(0.1)"),
    ("Z+M", "Option<f64>", "-0.0"),
    ("Z+E", "f64", "Some(-0.0)"),
    ("M+K", "Option<u8>", "\"x\""),
    ("E+K", "u8", "Some(\"x\")"),
    // A list element.
    ("S", "Vec<u16>", "vec![5i16]"),
    ("R", "Vec<u16>", "vec![70000]"),
    ("N", "Vec<u16>", "vec![-0]"),
    ("T", "Vec<u16>", "vec![5.0]"),
    ("F", "Vec<f32>", "vec![0.1]"),
    ("Z", "Vec<f64>", "vec![-0.0]"),
    ("M", "Vec<Option<u16>>", "vec![5]"),
    ("E", "Vec<u16>", "vec![Some(5)]"),
    ("K", "Vec<u16>", "vec![true]"),
    ("S+R", "Vec<u16>", "vec![70000i32]"),
    ("S+N", "Vec<u16>", "vec![-0i16]"),
    ("S+T", "Vec<u16>", "vec![5f64]"),
    ("S+F", "Vec<f32>", "vec![0.1f64]"),
    ("S+Z", "Vec<f64>", "vec![-0.0f32]"),
    ("S+M", "Vec<Option<u16>>", "vec![5i16]"),
    ("S+E", "Vec<u16>", "vec![Some(5i16)]"),
    ("R+N", "Vec<u16>", "vec![-70000]"),
    ("R+T", "Vec<u16>", "vec![70000.0]"),
    ("R+M", "Vec<Option<u16>>", "vec![70000]"),
    ("R+E", "Vec<u16>", "vec![Some(70000)]"),
    ("N+M", "Vec<Option<u16>>", "vec![-0]"),
    ("N+E", "Vec<u16>", "vec![Some(-0)]"),
    ("T+M", "Vec<Option<u16>>", "vec![5.0]"),
    ("T+E", "Vec<u16>", "vec![Some(5.0)]"),
    ("F+E", "Vec<f32>", "vec![Some(0.1)]"),
    ("Z+E", "Vec<f64>", "vec![Some(-0.0)]"),
    ("E+K", "Vec<u16>", "vec![Some(\"x\")]"),
    // A byte element.
    ("S", "Vec<u8>", "vec![72i16]"),
    ("R", "Vec<u8>", "vec![300]"),
    ("N", "Vec<u8>", "vec![-0]"),
    ("T", "Vec<u8>", "vec![72.0]"),
    ("E", "Vec<u8>", "vec![Some(72)]"),
    ("K", "Vec<u8>", "vec![true]"),
    ("S+R", "Vec<u8>", "vec![300u16]"),
    ("S+N", "Vec<u8>", "vec![-0i16]"),
    ("S+T", "Vec<u8>", "vec![72f64]"),
    ("S+E", "Vec<u8>", "vec![Some(72i16)]"),
    ("R+N", "Vec<u8>", "vec![-300]"),
    ("R+T", "Vec<u8>", "vec![300.0]"),
    ("R+E", "Vec<u8>", "vec![Some(300)]"),
    ("N+E", "Vec<u8>", "vec![Some(-0)]"),
    ("T+E", "Vec<u8>", "vec![Some(72.0)]"),
    ("E+K", "Vec<u8>", "vec![Some(true)]"),
    // Two places of one default, each with one fault.
    ("S, S", "Vec<u16>", "vec![5i16, 6i16]"),
    ("S, S", "Vec<u8>", "vec![72i16, 105i16]"),
    ("S, E", "Vec<u8>", "vec![72i16, Some(105)]"),
];

fn wagons() -> Vec<Wagon> {
    let mut out = Vec::new();
    for (rust_form, spellings, positions) in [
        (true, &RUST[..], &[Pos::Param, Pos::Opt, Pos::OptBare, Pos::List][..]),
        (false, &JSON[..], &[Pos::Param, Pos::Opt, Pos::List, Pos::Map, Pos::Field][..]),
    ] {
        for spelling in spellings {
            for num in NUMS {
                for pos in positions {
                    let cell = Cell { rust_form, spelling: *spelling, num, pos: *pos };
                    out.push(Wagon {
                        label: format!("{} {} at {:?} of {}", if rust_form { "Rust" } else { "JSON" }, spelling.text, pos, num.name),
                        rust_type: cell.rust_type(),
                        attribute: cell.attribute(),
                        schema: cell.schema(),
                        default: cell.file_default(),
                        verdict: expected(&cell),
                        file_class: file_class(&cell),
                    });
                }
            }
        }
    }
    for o in others() {
        out.push(Wagon {
            label: format!("{} {}", o.attribute, o.rust_type),
            rust_type: o.rust_type.to_string(),
            attribute: o.attribute.to_string(),
            schema: o.schema,
            default: o.default,
            verdict: o.verdict,
            file_class: o.file_class,
        });
    }
    for rust_type in OPEN_TYPES {
        for form in OPEN_FORMS {
            let attribute = format!("#[default = {form}]");
            out.push(Wagon {
                label: format!("{attribute} {rust_type}"),
                rust_type: rust_type.to_string(),
                attribute,
                schema: Type::new(TypeKind::Integer),
                default: Value::Null,
                verdict: Verdict::Open,
                file_class: None,
            });
        }
    }
    for (rust_type, form) in ALIASED {
        let attribute = format!("#[default = {form}]");
        out.push(Wagon {
            label: format!("{ALIAS}{attribute} {rust_type}"),
            rust_type: rust_type.to_string(),
            attribute,
            schema: Type::new(TypeKind::Integer),
            default: Value::Null,
            verdict: Verdict::Open,
            file_class: None,
        });
    }
    for (rust_type, form, _) in named_cells() {
        let attribute = format!("#[default = {form}]");
        out.push(Wagon {
            label: format!("{NAMED}{attribute} {rust_type}"),
            rust_type,
            attribute,
            schema: Type::new(TypeKind::Integer),
            default: Value::Null,
            verdict: Verdict::Open,
            file_class: None,
        });
    }
    for (named, full, form) in byte_cells() {
        for (kind, rust_type) in [("named", named), ("full", full)] {
            let attribute = format!("#[default = {form}]");
            out.push(Wagon {
                label: format!("{BYTE}{kind} {attribute} {rust_type}"),
                rust_type,
                attribute,
                schema: Type::new(TypeKind::Integer),
                default: Value::Null,
                verdict: Verdict::Open,
                file_class: None,
            });
        }
    }
    for (faults, rust_type, form) in PAIRS {
        let attribute = format!("#[default = {form}]");
        out.push(Wagon {
            label: format!("{PAIR}{faults}: {attribute} {rust_type}"),
            rust_type: rust_type.to_string(),
            attribute,
            schema: Type::new(TypeKind::Integer),
            default: Value::Null,
            verdict: Verdict::Open,
            file_class: None,
        });
    }
    out
}

/// The start of the label of a cell of [`PAIRS`].
const PAIR: &str = "faults ";

/// The start of the label of a cell of [`ALIASED`].
const ALIAS: &str = "alias ";

/// The start of the label of a cell of [`named_cells`].
const NAMED: &str = "named ";

/// A list form, and byte strings, at a type the build cannot see into: a
/// type written `Bytes` that is an alias of `Vec<i64>`, of `Vec<u16>`, of
/// `Vec<u8>` or of `String`, or `caravan_rpc::Bytes` imported, and an alias
/// `B` of `caravan_rpc::Bytes`; each as the parameter, inside `Some` and
/// inside a list. `(type, form, the value a call is given)`, `None` where
/// the export refuses it: a list form there is bytes or a list, whichever
/// the type is, whatever its values, and a byte string is bytes wherever
/// the type is bytes.
fn named_cells() -> Vec<(String, String, Option<Value>)> {
    // Each form, its value as a list, and as bytes where its values are bytes.
    let forms: [(&str, Value, Option<&str>); 5] = [
        ("vec![72, 105]", json!([72, 105]), Some("SGk=")),
        ("[72, 105]", json!([72, 105]), Some("SGk=")),
        ("vec![300, 2]", json!([300, 2]), None),
        ("Vec::new()", json!([]), Some("")),
        ("vec![]", json!([]), Some("")),
    ];
    let places = |module: &str, name: &str, form: &str, value: Option<Value>| {
        [
            (format!("{module}|{name}"), form.to_string(), value.clone()),
            (format!("{module}|Option<{name}>"), format!("Some({form})"), value.clone()),
            (format!("{module}|Vec<{name}>"), format!("vec![{form}]"), value.map(|v| json!([v]))),
        ]
    };
    let mut out = Vec::new();
    for (form, list, bytes) in &forms {
        for module in ["bytes_list", "bytes_u16"] {
            out.extend(places(module, "Bytes", form, Some(list.clone())));
        }
        out.extend(places("bytes_sdk", "Bytes", form, bytes.map(|b| json!(b))));
        for module in ["bytes_u8", "bytes_string"] {
            out.extend(places(module, "Bytes", form, None));
        }
    }
    out.extend(places("bytes_alias", "B", "b\"Hi\"", Some(json!("SGk="))));
    out
}

/// The start of the labels of a cell of [`byte_cells`].
const BYTE: &str = "byte ";

/// A list with a value that is no byte (out of range, negative, suffixed),
/// at `caravan_rpc::Bytes` imported as `Bytes` and written in full; as the
/// parameter, inside `Some`, inside a list and borrowed. `(type written
/// `Bytes`, the same type written in full, form)`: the two are told the
/// same, and the export refuses both.
fn byte_cells() -> Vec<(String, String, String)> {
    let mut out = Vec::new();
    for form in ["vec![300, 2]", "vec![-1]", "vec![300u16]", "vec![5u16]"] {
        for (named, full, written) in [
            ("Bytes", "caravan_rpc::Bytes", form.to_string()),
            ("Option<Bytes>", "Option<caravan_rpc::Bytes>", format!("Some({form})")),
            ("Vec<Bytes>", "Vec<caravan_rpc::Bytes>", format!("vec![{form}]")),
            ("&Bytes", "&caravan_rpc::Bytes", form.to_string()),
        ] {
            out.push((format!("bytes_sdk|{named}"), full.to_string(), written));
        }
    }
    out
}

/// What a refusal tells of a byte: from "the byte at" to the end of its line.
fn byte_told(messages: Option<&Vec<String>>) -> Option<String> {
    messages?.iter().find_map(|m| {
        let at = m.find("the byte at")?;
        Some(m[at..].lines().next().unwrap_or("").trim_end().to_string())
    })
}

/// Forms at a type named as one of the standard library's or the SDK's
/// (`Bytes`, `Vec`, `Option`, `Box`, `String`, `HashMap`) that is the
/// author's alias of another, imported in its place: each is open, so the
/// export refuses it, or it writes a file the ordinary build takes and whose
/// value a call is given.
const ALIASED: [(&str, &str); 24] = [
    ("bytes_string|Bytes", "\"x\""),
    ("bytes_string|Bytes", "String::from(\"x\")"),
    ("bytes_string|Option<Bytes>", "Some(\"x\")"),
    ("bytes_string|Bytes", "b\"x\""),
    ("bytes_list|Bytes", "vec![1, 2]"),
    ("bytes_list|Bytes", "Vec::new()"),
    ("bytes_list|Bytes", "[300, 2]"),
    ("bytes_sdk|Bytes", "b\"Hi\""),
    ("bytes_sdk|Bytes", "vec![72, 105]"),
    ("bytes_sdk|Option<Bytes>", "Some(b\"Hi\")"),
    ("bytes_sdk|Vec<Bytes>", "vec![b\"Hi\"]"),
    ("vec_map|Vec", "Vec::new()"),
    ("vec_map|Vec", "vec![1]"),
    ("option_int|Option", "5"),
    ("option_int|Option", "Some(5)"),
    ("option_int|Option", "None"),
    ("box_string|Box", "\"x\""),
    ("box_string|Box", "5"),
    ("string_bytes|String", "\"x\""),
    ("string_bytes|String", "b\"x\""),
    ("string_bytes|String", "String::new()"),
    ("hashmap_list|HashMap", "HashMap::new()"),
    ("hashmap_list|HashMap", "vec![1]"),
    ("hashmap_list|HashMap", "Vec::new()"),
];

// ---------------------------------------------------------------------------
// The crate
// ---------------------------------------------------------------------------

fn lib_head() -> String {
    let mut out = String::from(
        "#![allow(clippy::all, dead_code, unused)]\nuse caravan_rpc::WireShape;\nuse serde::{Deserialize, Serialize};\n\n#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize, WireShape)]\npub enum Mode {\n    #[serde(rename = \"fast\")]\n    Fast,\n}\n\npub struct P;\n\npub type OI = Option<i64>;\n\n#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]\npub struct Empty {}\n\n#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]\npub struct Req {\n    pub a: i64,\n}\n\npub type AI64 = i64;\npub type AU8 = u8;\npub type AF32 = f32;\npub type AF64 = f64;\npub type ABool = bool;\npub type AString = String;\npub type ABytes = caravan_rpc::Bytes;\npub type AVec = Vec<i64>;\npub type AMap = std::collections::BTreeMap<String, i64>;\npub type AOpt = Option<i64>;\npub type AMode = Mode;\npub type AEmpty = Empty;\npub type AOptMode = Option<Mode>;\n\npub mod bytes_string {\n    pub type Bytes = String;\n}\npub mod bytes_list {\n    pub type Bytes = Vec<i64>;\n}\npub mod bytes_sdk {\n    pub use caravan_rpc::Bytes;\n}\npub mod bytes_u16 {\n    pub type Bytes = Vec<u16>;\n}\npub mod bytes_u8 {\n    pub type Bytes = Vec<u8>;\n}\npub mod bytes_alias {\n    pub type B = caravan_rpc::Bytes;\n}\npub mod vec_map {\n    pub type Vec = std::collections::BTreeMap<String, i64>;\n}\npub mod option_int {\n    pub type Option = i64;\n}\npub mod box_string {\n    pub type Box = String;\n}\npub mod string_bytes {\n    pub type String = caravan_rpc::Bytes;\n}\npub mod hashmap_list {\n    pub type HashMap = Vec<i64>;\n}\n",
    );
    for num in NUMS {
        writeln!(
            out,
            "#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]\npub struct {} {{\n    pub v: {},\n}}",
            field_struct(num),
            num.name
        )
        .unwrap();
    }
    out
}

fn types_of(schema: &Type) -> BTreeMap<String, NamedType> {
    let mut types = BTreeMap::new();
    if let TypeKind::Ref(name) = &schema.kind {
        if name == "Mode" {
            types.insert(name.clone(), NamedType::Enum(vec!["fast".into()]));
        } else if name == "Empty" {
            types.insert(name.clone(), NamedType::Struct(Vec::new()));
        } else if name == "Req" {
            let a = Field { name: "a".into(), schema: Type::new(TypeKind::Integer), required: true };
            types.insert(name.clone(), NamedType::Struct(vec![a]));
        } else {
            let num = NUMS.iter().find(|n| field_struct(**n) == *name).unwrap();
            let leaf = Type::new(if num.range.is_some() { TypeKind::Integer } else { TypeKind::Number });
            types.insert(
                name.clone(),
                NamedType::Struct(vec![Field { name: "v".into(), schema: leaf, required: true }]),
            );
        }
    }
    types
}

fn file(i: usize, w: &Wagon) -> Vec<u8> {
    let description = Description {
        name: format!("T{i}"),
        version: "1.0.0".into(),
        methods: vec![Method {
            name: "f".into(),
            params: vec![Param { name: "p".into(), schema: w.schema.clone(), default: Some(w.default.clone()) }],
            result: Some(w.schema.clone()),
            errors: Vec::new(),
        }],
        errors: BTreeMap::new(),
        types: types_of(&w.schema),
    };
    writer::write(&description).expect("the writer writes it")
}

fn wagon_source(i: usize, w: &Wagon) -> String {
    // A type written `<module>|<name>` is a name the module `crate::<module>`
    // gives (an alias named as a type of the standard library), imported in
    // place of the standard library's.
    let (imports, ty) = match w.rust_type.split_once('|') {
        Some((module, name)) => (format!("#[allow(unused_imports)]\nuse crate::{module}::*;\n"), name.to_string()),
        None => ("use std::collections::{BTreeMap, HashMap};\n".to_string(), w.rust_type.clone()),
    };
    let (ty, attribute) = (&ty, &w.attribute);
    let result = ty.strip_prefix('&').unwrap_or(ty);
    format!(
        "use caravan_rpc::{{RpcError, wagon}};\n{imports}\n#[wagon(description = \"d{i}.interface.json\")]\npub trait T{i}: Send + Sync {{\n    fn f(&self, {attribute} p: {ty}) -> Result<{result}, RpcError>;\n}}\n\nimpl T{i} for crate::P {{\n    fn f(&self, p: {ty}) -> Result<{result}, RpcError> {{\n        Ok(p.clone())\n    }}\n}}\n"
    )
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

    fn write_lib(&self, live: &BTreeSet<usize>) {
        let mut out = lib_head();
        for i in live {
            writeln!(out, "pub mod w{i};").unwrap();
        }
        fs::write(self.dir.join("src/lib.rs"), out).unwrap();
    }

    /// Build with `args` until it builds, leaving out each wagon an error
    /// points at; the messages of the errors each wagon was refused with.
    fn build_until_it_builds(
        &self,
        export: bool,
        args: &[&str],
        live: &mut BTreeSet<usize>,
        before: impl Fn(&BTreeSet<usize>),
    ) -> BTreeMap<usize, Vec<String>> {
        let mut refused: BTreeMap<usize, Vec<String>> = BTreeMap::new();
        for round in 1.. {
            self.write_lib(live);
            before(live);
            let out = self.cargo(export, args);
            if out.status.success() {
                break;
            }
            let stderr = text(&out.stderr);
            let errors = errors_by_wagon(&stderr);
            assert!(
                !errors.is_empty() && errors.keys().all(|i| live.contains(i)) && round < 8,
                "round {round}: a build error names no live wagon:\n{stderr}"
            );
            for (i, messages) in errors {
                live.remove(&i);
                refused.entry(i).or_default().extend(messages);
            }
        }
        refused
    }
}

fn text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

/// Each error of a failed build by the wagon it points at
/// (`--> src/w<i>.rs`): the error's text up to that line.
fn errors_by_wagon(stderr: &str) -> BTreeMap<usize, Vec<String>> {
    let mut out: BTreeMap<usize, Vec<String>> = BTreeMap::new();
    for block in stderr.split("\nerror").map(|b| b.trim_start_matches("error")) {
        let Some(at) = block.find("--> src/w") else {
            continue;
        };
        let rest = &block[at + "--> src/w".len()..];
        let digits: String = rest.chars().take_while(char::is_ascii_digit).collect();
        if !rest[digits.len()..].starts_with(".rs") {
            continue;
        }
        out.entry(digits.parse().unwrap()).or_default().push(block[..at].to_string());
    }
    out
}

/// Whether two JSON values are the same: numbers by their doubles' bits.
fn same(a: &Value, b: &Value) -> bool {
    match (a, b) {
        (Value::Number(x), Value::Number(y)) => match (x.as_f64(), y.as_f64()) {
            (Some(x), Some(y)) => x.to_bits() == y.to_bits(),
            _ => false,
        },
        (Value::Array(x), Value::Array(y)) => x.len() == y.len() && x.iter().zip(y).all(|(x, y)| same(x, y)),
        (Value::Object(x), Value::Object(y)) => {
            x.len() == y.len() && x.iter().all(|(k, v)| y.get(k).is_some_and(|w| same(v, w)))
        }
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

/// What one round of the three steps found, for the wagons it ran.
struct Round {
    /// The wagons whose export wrote a file.
    wrote: BTreeSet<usize>,
    /// The files the export wrote.
    files: BTreeMap<usize, Vec<u8>>,
    export_refused: BTreeMap<usize, Vec<String>>,
    /// The wagons the ordinary build took.
    built: BTreeSet<usize>,
    build_refused: BTreeMap<usize, Vec<String>>,
    /// What a call that leaves the argument out answered, by wagon.
    answers: BTreeMap<usize, String>,
}

/// Run the export, the ordinary build and a call over the wagons `ids`. The
/// ordinary build reads, for each, the file `file_of` gives, or, when it
/// gives none, the file the export wrote.
fn round(krate: &Crate, ids: &BTreeSet<usize>, file_of: impl Fn(usize) -> Option<Vec<u8>>) -> Round {
    let root = krate.dir.clone();
    // 1. The export: built until it builds, then run.
    let mut live = ids.clone();
    let export_main = |live: &BTreeSet<usize>| {
        let mut out = String::from("fn main() {\n");
        for i in live {
            writeln!(
                out,
                "    match caravan_rpc::export::<dyn spell::w{i}::T{i}>(Some(\"1.0.0\")) {{\n        Ok(_) => println!(\"{i} wrote\"),\n        Err(e) => println!(\"{i} refused {{}}\", e.to_string().replace('\\n', \" \")),\n    }}"
            )
            .unwrap();
        }
        out.push_str("}\n");
        fs::write(root.join("examples/export.rs"), out).unwrap();
    };
    let mut export_refused = krate.build_until_it_builds(true, &["build", "--example", "export"], &mut live, export_main);
    let mut wrote = BTreeSet::new();
    if !live.is_empty() {
        let out = krate.example("export");
        assert!(out.status.success(), "{}", text(&out.stderr));
        for line in text(&out.stdout).lines() {
            let (i, rest) = line.split_once(' ').expect("a verdict");
            let i: usize = i.parse().unwrap();
            match rest.strip_prefix("refused ") {
                Some(why) => export_refused.entry(i).or_default().push(why.to_string()),
                None => {
                    wrote.insert(i);
                }
            }
        }
    }

    // 2. The ordinary build, against the files.
    let mut live = BTreeSet::new();
    let mut files = BTreeMap::new();
    for &i in ids {
        let path = root.join(format!("src/d{i}.interface.json"));
        if wrote.contains(&i) {
            files.insert(i, exported::accepted(&path));
        }
        match file_of(i) {
            Some(bytes) => fs::write(&path, bytes).unwrap(),
            None if wrote.contains(&i) => {}
            None => continue,
        }
        live.insert(i);
    }
    let build_refused = krate.build_until_it_builds(false, &["build", "--lib"], &mut live, |_| {});

    // 3. A call to each wagon the ordinary build took.
    let mut provide = String::new();
    let mut call = String::new();
    for i in &live {
        writeln!(
            provide,
            "    caravan_rpc::provide::<dyn spell::w{i}::T{i}>(std::sync::Arc::new(spell::P));\n    mount = mount.interface::<dyn spell::w{i}::T{i}>();"
        )
        .unwrap();
        writeln!(call, "    println!(\"{i} {{}}\", post(port, {i}));").unwrap();
    }
    fs::write(
        root.join("examples/call.rs"),
        CALL_MAIN.replace("    /* PROVIDE */\n", &provide).replace("    /* CALL */\n", &call),
    )
    .unwrap();
    let out = krate.cargo(false, &["build", "--example", "call"]);
    assert!(out.status.success(), "the call example failed to build:\n{}", text(&out.stderr));
    let out = krate.example("call");
    assert!(out.status.success(), "{}", text(&out.stderr));
    let mut answers: BTreeMap<usize, String> = BTreeMap::new();
    for line in text(&out.stdout).lines() {
        let (i, rest) = line.split_once(' ').unwrap();
        answers.insert(i.parse().unwrap(), rest.to_string());
    }
    Round { wrote, files, export_refused, built: live, build_refused, answers }
}

/// Whether a call answered `200` with `value`.
fn applied(answer: Option<&String>, value: &Value) -> bool {
    answer
        .and_then(|a| a.strip_prefix("200 "))
        .map(|b| support::answer(200, b.as_bytes()))
        .is_some_and(|b| b["ok"] == Value::Bool(true) && same(&b["result"], value))
}

/// The spelling a refusal of `attribute` advises, as an attribute: the JSON
/// form it names, or `; write `<form>``, which stands where the message
/// says the default is written `<written>` (an element of a list, or the
/// whole). `None` when it advises no spelling (the list of forms names the
/// JSON form only as `<JSON>`).
///
/// An advice that cannot be put in place of what it is for is an error: a
/// JSON form advised for a place inside a list (the JSON form writes a whole
/// default), or a spelling for a text the default does not hold once.
fn advised(message: &str, attribute: &str) -> Result<Option<String>, String> {
    let written = message
        .split_once("has a default written `")
        .or_else(|| message.split_once(" is written `"))
        .and_then(|(_, rest)| rest.split_once('`'))
        .map(|(written, _)| written);
    let inside = (message.contains("default written `") && message.contains("` (at `")) || message.contains("the byte at `");
    if let Some(at) = message.find("`#[default(json = ") {
        let rest = &message[at + 1..];
        let end = rest.find(")]`").ok_or("an unterminated JSON form")?;
        let json = &rest[..end + 2];
        if json.contains("<JSON>") {
            return Ok(None);
        }
        if inside {
            return Err("the JSON form is advised for a place inside a list".into());
        }
        return Ok(Some(json.to_string()));
    }
    let Some(at) = message.find("; write `") else {
        return Ok(None);
    };
    let rest = &message[at + "; write `".len()..];
    let end = rest.find('`').ok_or("an unterminated spelling")?;
    let form = &rest[..end];
    // A declaration advised (a type to write `there`, in the signature) is
    // no default.
    if rest[end + 1..].starts_with(" there") {
        return Ok(None);
    }
    match written {
        Some(written) if attribute.matches(written).count() == 1 => Ok(Some(attribute.replacen(written, form, 1))),
        Some(written) => Err(format!("the advice is for `{written}`, which `{attribute}` does not hold once")),
        None => Ok(Some(format!("#[default = {form}]"))),
    }
}

/// The default a description states for the parameter of its one method.
fn stated(file: &[u8]) -> Value {
    let v: Value = serde_json::from_slice(file).unwrap();
    v["methods"][0]["params"][0]["default"].clone()
}

#[test]
fn every_number_spelling_is_taken_or_refused_by_the_rule_in_both_builds() {
    let wagons = wagons();
    let n = wagons.len();
    let dir = tempfile::tempdir().unwrap();
    let caravan = fs::canonicalize(env!("CARGO_MANIFEST_DIR")).unwrap();
    let root = dir.path();
    fs::create_dir_all(root.join("src")).unwrap();
    fs::create_dir_all(root.join("examples")).unwrap();
    fs::write(
        root.join("Cargo.toml"),
        format!(
            "[package]\nname = \"spell\"\nversion = \"0.0.0\"\nedition = \"2024\"\n\n[workspace]\n\n[lib]\npath = \"src/lib.rs\"\n\n[dependencies]\ncaravan-rpc = {{ path = '{}', default-features = false, features = [\"server\"] }}\nserde = {{ version = \"1\", features = [\"derive\"] }}\n",
            caravan.display()
        ),
    )
    .unwrap();
    let lock = caravan.join("../Cargo.lock");
    if lock.exists() {
        fs::copy(&lock, root.join("Cargo.lock")).unwrap();
    }
    for (i, w) in wagons.iter().enumerate() {
        fs::write(root.join(format!("src/w{i}.rs")), wagon_source(i, w)).unwrap();
    }
    let krate = Crate {
        dir: root.to_path_buf(),
        target: Path::new(env!("CARGO_TARGET_TMPDIR")).join("default-spellings-target"),
    };

    let all: BTreeSet<usize> = (0..n).collect();
    let Round { wrote, files, export_refused, built: live, build_refused, answers } =
        round(&krate, &all, |i| (wagons[i].verdict != Verdict::Open).then(|| file(i, &wagons[i])));
    let mut faults = Vec::new();
    for (i, written) in &files {
        if wagons[*i].verdict == Verdict::Open {
            continue;
        }
        let expected_file = file(*i, &wagons[*i]);
        if *written != expected_file {
            faults.push(format!("{}: the export wrote\n{}\nnot\n{}", wagons[*i].label, text(written), text(&expected_file)));
        }
    }

    // The verdicts.
    let mut counts: BTreeMap<String, usize> = BTreeMap::new();
    for (i, w) in wagons.iter().enumerate() {
        let (exported, built) = (wrote.contains(&i), live.contains(&i));
        let key = match &w.verdict {
            Verdict::Taken(_) => "taken".to_string(),
            Verdict::Refused(class) => format!("refused: {class:?}"),
            Verdict::Open if w.label.starts_with(PAIR) => "faults of one place".to_string(),
            Verdict::Open if exported => "open, taken".to_string(),
            Verdict::Open => "open, refused".to_string(),
        };
        *counts.entry(key).or_default() += 1;
        match &w.verdict {
            // An open cell the export takes: the build takes the file it wrote,
            // and a call is given its value.
            Verdict::Open => {
                // A cell of faults is refused, by the export and the build.
                if w.label.starts_with(PAIR) && (exported || built) {
                    faults.push(format!("{}: taken (export: {exported}, build: {built})", w.label));
                    continue;
                }
                if !exported {
                    continue;
                }
                if !built {
                    faults.push(format!("{}: the export took it, and the build refused: {:?}", w.label, build_refused.get(&i)));
                } else if !applied(answers.get(&i), &stated(&files[&i])) {
                    faults.push(format!("{}: the call answered {:?}, not the file's value", w.label, answers.get(&i)));
                }
            }
            Verdict::Taken(value) => {
                if !exported || !built {
                    faults.push(format!(
                        "{}: the rule takes it; export: {:?}; build: {:?}",
                        w.label,
                        export_refused.get(&i),
                        build_refused.get(&i)
                    ));
                    continue;
                }
                if !applied(answers.get(&i), value) {
                    faults.push(format!("{}: the call answered {:?}, not {value}", w.label, answers.get(&i)));
                }
            }
            Verdict::Refused(class) => {
                for (build, export, refused) in [("export", true, exported), ("build", false, built)] {
                    if refused {
                        faults.push(format!("{}: the rule refuses it ({class:?}), and the {build} took it", w.label));
                        continue;
                    }
                    let messages = if export { export_refused.get(&i) } else { build_refused.get(&i) };
                    let messages = messages.map(|m| m.join(" | ")).unwrap_or_default();
                    let class = if export { *class } else { w.file_class.unwrap_or(*class) };
                    if !class.words(export).iter().any(|word| messages.contains(word)) {
                        faults.push(format!("{}: the {build} refused it, not for {class:?}: {messages}", w.label));
                    }
                }
            }
        }
    }
    // A list form or a byte string at a type the build cannot see into: taken
    // as the type's value, by the export and by the ordinary build of the
    // file it wrote, and given to a call; or refused by the export.
    let named: BTreeMap<String, Option<Value>> = named_cells()
        .into_iter()
        .map(|(rust_type, form, value)| (format!("{NAMED}#[default = {form}] {rust_type}"), value))
        .collect();
    for (i, w) in wagons.iter().enumerate() {
        let Some(value) = named.get(&w.label) else {
            continue;
        };
        let (exported, built) = (wrote.contains(&i), live.contains(&i));
        match value {
            Some(value) => {
                if !exported || !built {
                    faults.push(format!(
                        "{}: taken as {value}; export: {:?}; build: {:?}",
                        w.label,
                        export_refused.get(&i),
                        build_refused.get(&i)
                    ));
                } else if !same(&stated(&files[&i]), value) {
                    faults.push(format!("{}: the export wrote {}, not {value}", w.label, stated(&files[&i])));
                }
            }
            None if exported => faults.push(format!("{}: refused, and the export wrote {}", w.label, stated(&files[&i]))),
            None => {}
        }
    }
    // A byte that is no byte at `Bytes` imported is told as at
    // `caravan_rpc::Bytes` written in full, and both are refused.
    let index: BTreeMap<&str, usize> = wagons.iter().enumerate().map(|(i, w)| (w.label.as_str(), i)).collect();
    for (named, full, form) in byte_cells() {
        let label = |kind: &str, ty: &str| format!("{BYTE}{kind} #[default = {form}] {ty}");
        let (a, b) = (index[label("named", &named).as_str()], index[label("full", &full).as_str()]);
        if wrote.contains(&a) || wrote.contains(&b) {
            faults.push(format!("{form} at {named} or {full}: the export took it"));
            continue;
        }
        let (told_a, told_b) = (byte_told(export_refused.get(&a)), byte_told(export_refused.get(&b)));
        println!("{form} at {named} | {}", told_a.as_deref().unwrap_or("-"));
        if told_a.is_none() || told_a != told_b {
            faults.push(format!(
                "{form}: at {named} told {told_a:?}, at {full} told {told_b:?}; export: {:?}",
                export_refused.get(&a)
            ));
        }
    }
    let summary: Vec<String> = counts.iter().map(|(k, v)| format!("{v} {k}")).collect();
    println!("{n} cells:\n{}", summary.join("\n"));

    // 4. Each spelling a refusal advises, at the type it was advised for:
    // the export writes it, the ordinary build takes the file it wrote, and
    // a call is given that file's value.
    let mut advice: Vec<(usize, String)> = Vec::new();
    let mut seen = BTreeSet::new();
    let mut advising = 0;
    for (i, w) in wagons.iter().enumerate() {
        let messages = export_refused.get(&i).into_iter().chain(build_refused.get(&i)).flatten();
        for message in messages {
            let attribute = match advised(message, &w.attribute) {
                Ok(Some(attribute)) => attribute,
                Ok(None) => continue,
                Err(why) => {
                    faults.push(format!("{}: {why}: {message}", w.label));
                    continue;
                }
            };
            advising += 1;
            if seen.insert((w.rust_type.clone(), attribute.clone())) {
                advice.push((i, attribute));
            }
        }
    }
    println!("{advising} refusals advise a spelling");
    // What each cell of faults and each aliased cell is told, and advised.
    let told_of = |label: &str| [PAIR, ALIAS, NAMED].iter().any(|p| label.starts_with(p));
    for (i, w) in wagons.iter().enumerate().filter(|(_, w)| told_of(&w.label)) {
        if !w.label.starts_with(PAIR) && wrote.contains(&i) {
            println!("{} | taken: {:?}", w.label, answers.get(&i));
            continue;
        }
        let told = export_refused.get(&i).and_then(|m| m.first()).cloned().unwrap_or_default();
        let advice = match advised(&told, &w.attribute) {
            Ok(Some(attribute)) => attribute,
            Ok(None) => "none".to_string(),
            Err(why) => format!("error: {why}"),
        };
        let told = told
            .split_once("params.p ")
            .or_else(|| told.split_once("to a description: "))
            .map_or(told.as_str(), |(_, rest)| rest);
        println!("{} | told: {} | advised: {advice}", w.label, told.chars().take(200).collect::<String>());
    }
    let mut advised_ids = BTreeSet::new();
    let mut advised_wagons = Vec::new();
    for (k, (i, attribute)) in advice.iter().enumerate() {
        let id = n + k;
        let w = &wagons[*i];
        let advised = Wagon {
            label: format!("{} {} (advised for {})", attribute, w.rust_type, w.attribute),
            rust_type: w.rust_type.clone(),
            attribute: attribute.clone(),
            schema: w.schema.clone(),
            default: Value::Null,
            verdict: Verdict::Refused(Class::Form),
            file_class: None,
        };
        fs::write(root.join(format!("src/w{id}.rs")), wagon_source(id, &advised)).unwrap();
        advised_ids.insert(id);
        advised_wagons.push(advised);
    }
    let advised_round = round(&krate, &advised_ids, |_| None);
    for (k, w) in advised_wagons.iter().enumerate() {
        let id = n + k;
        let Some(file) = advised_round.files.get(&id) else {
            faults.push(format!("{}: the export refused the advised spelling: {:?}", w.label, advised_round.export_refused.get(&id)));
            continue;
        };
        if !advised_round.built.contains(&id) {
            faults.push(format!("{}: the build refused the advised spelling: {:?}", w.label, advised_round.build_refused.get(&id)));
            continue;
        }
        let value = stated(file);
        if !applied(advised_round.answers.get(&id), &value) {
            faults.push(format!("{}: the call answered {:?}, not {value}", w.label, advised_round.answers.get(&id)));
        }
    }
    println!("{} advised spellings, each built and applied", advised_wagons.len());
    assert!(advised_wagons.len() >= 20, "{} advised spellings", advised_wagons.len());
    assert!(faults.is_empty(), "{} faults:\n{}", faults.len(), faults.join("\n"));
}
