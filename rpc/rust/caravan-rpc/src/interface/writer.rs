//! The exact bytes of an interface description (`wire/interface.md` §10):
//! sorted keys, the format's string escapes and number spelling, two-space
//! layout and one final LF.
//!
//! The writer emits every object's members itself, in the order of their
//! UTF-16 code units, and spells each string and number as ECMAScript's
//! `JSON.stringify` does. It does not rely on a map's iteration order and
//! does not use a JSON library's output.

use serde_json::Value;

use super::model::{
    DeclaredError, Description, FORMAT, Field, MAX_JSON_DEPTH, Method, NamedType, Param,
    SCHEMA_VERSION, Type, TypeKind,
};

/// Why a description could not be written.
#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
#[non_exhaustive]
pub enum WriteError {
    /// A type or a default nests arrays and objects deeper than the format
    /// allows.
    #[error(
        "a type or a default nests deeper than the format allows: a description nests arrays and objects at most {max} deep, and this one needs {depth}; nest it less deeply"
    )]
    TooDeep { depth: usize, max: usize },
}

/// A JSON value being written. Objects are built with their members in the
/// order they are written.
enum Node {
    Null,
    Bool(bool),
    Num(f64),
    Str(String),
    Arr(Vec<Node>),
    Obj(Vec<(String, Node)>),
}

/// The exact bytes of `description`, which is assumed valid (the model's
/// `validate`). Fails only when the file would nest deeper than the format
/// allows.
pub fn write(description: &Description) -> Result<Vec<u8>, WriteError> {
    // Bound the recursion below before it starts: whatever nests deeper than
    // this cannot fit in a valid file anyway.
    let limit = MAX_JSON_DEPTH + 64;
    for method in &description.methods {
        for param in &method.params {
            guard_type(&param.schema, limit)?;
            if let Some(default) = &param.default {
                guard_value(default, limit)?;
            }
        }
        if let Some(result) = &method.result {
            guard_type(result, limit)?;
        }
    }
    for named in description.types.values() {
        if let NamedType::Struct(fields) = named {
            for field in fields {
                guard_type(&field.schema, limit)?;
            }
        }
    }
    for declared in description.errors.values() {
        if let Some(details) = &declared.details {
            guard_type(details, limit)?;
        }
    }

    let root = description_node(description);
    let depth = node_depth(&root);
    if depth > MAX_JSON_DEPTH {
        return Err(WriteError::TooDeep {
            depth,
            max: MAX_JSON_DEPTH,
        });
    }
    let mut out = String::new();
    render(&root, 0, &mut out);
    out.push('\n');
    Ok(out.into_bytes())
}

/// `description`'s bytes and their digest.
pub fn write_with_digest(description: &Description) -> Result<(Vec<u8>, String), WriteError> {
    let bytes = write(description)?;
    let digest = super::digest::digest(&bytes);
    Ok((bytes, digest))
}

// ---------------------------------------------------------------------------
// The model as JSON
// ---------------------------------------------------------------------------

/// An object from its members, sorted by UTF-16 code units.
fn object(mut members: Vec<(String, Node)>) -> Node {
    members.sort_by(|a, b| a.0.encode_utf16().cmp(b.0.encode_utf16()));
    Node::Obj(members)
}

fn key(text: &str) -> String {
    text.to_string()
}

fn sorted_strings<'a>(items: impl IntoIterator<Item = &'a String>) -> Vec<Node> {
    let mut list: Vec<&String> = items.into_iter().collect();
    list.sort_by(|a, b| a.encode_utf16().cmp(b.encode_utf16()));
    list.into_iter().map(|s| Node::Str(s.clone())).collect()
}

fn description_node(d: &Description) -> Node {
    let mut methods: Vec<&Method> = d.methods.iter().collect();
    methods.sort_by(|a, b| a.name.encode_utf16().cmp(b.name.encode_utf16()));
    let mut members = vec![
        (key("format"), Node::Str(FORMAT.to_string())),
        (
            key("methods"),
            Node::Arr(methods.into_iter().map(method_node).collect()),
        ),
        (key("name"), Node::Str(d.name.clone())),
        (key("schemaVersion"), Node::Str(SCHEMA_VERSION.to_string())),
        (key("version"), Node::Str(d.version.clone())),
    ];
    if !d.errors.is_empty() {
        members.push((
            key("errors"),
            object(
                d.errors
                    .iter()
                    .map(|(name, declared)| (name.clone(), error_node(declared)))
                    .collect(),
            ),
        ));
    }
    if !d.types.is_empty() {
        members.push((
            key("$defs"),
            object(
                d.types
                    .iter()
                    .map(|(name, named)| (name.clone(), named_node(named)))
                    .collect(),
            ),
        ));
    }
    object(members)
}

fn method_node(m: &Method) -> Node {
    let mut members = vec![
        (key("name"), Node::Str(m.name.clone())),
        (
            key("params"),
            Node::Arr(m.params.iter().map(param_node).collect()),
        ),
    ];
    if let Some(result) = &m.result {
        members.push((key("result"), type_node(result)));
    }
    if !m.errors.is_empty() {
        members.push((key("errors"), Node::Arr(sorted_strings(&m.errors))));
    }
    object(members)
}

fn param_node(p: &Param) -> Node {
    let mut members = vec![
        (key("name"), Node::Str(p.name.clone())),
        (key("schema"), type_node(&p.schema)),
    ];
    if let Some(default) = &p.default {
        members.push((key("default"), value_node(default)));
    }
    object(members)
}

fn error_node(e: &DeclaredError) -> Node {
    match &e.details {
        None => Node::Obj(Vec::new()),
        Some(details) => object(vec![(key("details"), type_node(details))]),
    }
}

fn named_node(named: &NamedType) -> Node {
    match named {
        NamedType::Enum(values) => object(vec![
            (key("enum"), Node::Arr(sorted_strings(values))),
            (key("type"), Node::Str("string".to_string())),
        ]),
        NamedType::Struct(fields) => {
            let properties = object(
                fields
                    .iter()
                    .map(|f: &Field| (f.name.clone(), type_node(&f.schema)))
                    .collect(),
            );
            let mut members = vec![
                (key("additionalProperties"), Node::Bool(false)),
                (key("properties"), properties),
                (key("type"), Node::Str("object".to_string())),
            ];
            let required = sorted_strings(fields.iter().filter(|f| f.required).map(|f| &f.name));
            if !required.is_empty() {
                members.push((key("required"), Node::Arr(required)));
            }
            object(members)
        }
    }
}

/// The JSON object of a type (§4), with the pairs in their fixed order.
fn type_node(ty: &Type) -> Node {
    let pair = |base: &str| {
        if ty.nullable {
            Node::Arr(vec![
                Node::Str(base.to_string()),
                Node::Str("null".to_string()),
            ])
        } else {
            Node::Str(base.to_string())
        }
    };
    match &ty.kind {
        TypeKind::Boolean => object(vec![(key("type"), pair("boolean"))]),
        TypeKind::Integer => object(vec![(key("type"), pair("integer"))]),
        TypeKind::Number => object(vec![(key("type"), pair("number"))]),
        TypeKind::String => object(vec![(key("type"), pair("string"))]),
        TypeKind::Bytes => object(vec![
            (key("contentEncoding"), Node::Str("base64".to_string())),
            (key("type"), pair("string")),
        ]),
        TypeKind::List(items) => object(vec![
            (key("items"), type_node(items)),
            (key("type"), pair("array")),
        ]),
        TypeKind::Map(values) => object(vec![
            (key("additionalProperties"), type_node(values)),
            (key("type"), pair("object")),
        ]),
        TypeKind::Ref(name) => {
            let reference = object(vec![(key("$ref"), Node::Str(format!("#/$defs/{name}")))]);
            if ty.nullable {
                object(vec![(
                    key("anyOf"),
                    Node::Arr(vec![
                        reference,
                        object(vec![(key("type"), Node::Str("null".to_string()))]),
                    ]),
                )])
            } else {
                reference
            }
        }
    }
}

/// A default, written as the format writes any JSON value: objects with their
/// keys sorted here, lists in the order given.
fn value_node(value: &Value) -> Node {
    match value {
        Value::Null => Node::Null,
        Value::Bool(b) => Node::Bool(*b),
        Value::Number(n) => Node::Num(n.as_f64().unwrap_or(0.0)),
        Value::String(s) => Node::Str(s.clone()),
        Value::Array(items) => Node::Arr(items.iter().map(value_node).collect()),
        Value::Object(map) => object(
            map.iter()
                .map(|(k, v)| (k.clone(), value_node(v)))
                .collect(),
        ),
    }
}

// ---------------------------------------------------------------------------
// Depth
// ---------------------------------------------------------------------------

/// Refuse a type nested past `limit` list and map levels, with a loop.
fn guard_type(ty: &Type, limit: usize) -> Result<(), WriteError> {
    let mut levels = 0;
    let mut current = ty;
    while let TypeKind::List(inner) | TypeKind::Map(inner) = &current.kind {
        levels += 1;
        if levels > limit {
            return Err(WriteError::TooDeep {
                depth: levels,
                max: MAX_JSON_DEPTH,
            });
        }
        current = inner;
    }
    Ok(())
}

/// Refuse a JSON value nested past `limit` levels, with a stack.
fn guard_value(value: &Value, limit: usize) -> Result<(), WriteError> {
    let mut stack = vec![(value, 1usize)];
    while let Some((v, depth)) = stack.pop() {
        match v {
            Value::Array(items) => {
                if depth > limit {
                    return Err(WriteError::TooDeep {
                        depth,
                        max: MAX_JSON_DEPTH,
                    });
                }
                stack.extend(items.iter().map(|i| (i, depth + 1)));
            }
            Value::Object(map) => {
                if depth > limit {
                    return Err(WriteError::TooDeep {
                        depth,
                        max: MAX_JSON_DEPTH,
                    });
                }
                stack.extend(map.values().map(|i| (i, depth + 1)));
            }
            _ => {}
        }
    }
    Ok(())
}

/// How deeply arrays and objects nest in `root`, the root being depth 1.
fn node_depth(root: &Node) -> usize {
    let mut deepest = 0;
    let mut stack = vec![(root, 1usize)];
    while let Some((node, depth)) = stack.pop() {
        match node {
            Node::Arr(items) => {
                deepest = deepest.max(depth);
                stack.extend(items.iter().map(|n| (n, depth + 1)));
            }
            Node::Obj(members) => {
                deepest = deepest.max(depth);
                stack.extend(members.iter().map(|(_, n)| (n, depth + 1)));
            }
            _ => {}
        }
    }
    deepest
}

// ---------------------------------------------------------------------------
// Layout and spellings
// ---------------------------------------------------------------------------

/// Write `node` at indentation `depth`: two spaces per level, one member or
/// element per line, `{}` and `[]` for the empty ones.
fn render(node: &Node, depth: usize, out: &mut String) {
    match node {
        Node::Null => out.push_str("null"),
        Node::Bool(true) => out.push_str("true"),
        Node::Bool(false) => out.push_str("false"),
        Node::Num(n) => out.push_str(&spell_number(*n)),
        Node::Str(s) => spell_string(s, out),
        Node::Arr(items) => {
            if items.is_empty() {
                out.push_str("[]");
                return;
            }
            out.push('[');
            for (i, item) in items.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                newline(depth + 1, out);
                render(item, depth + 1, out);
            }
            newline(depth, out);
            out.push(']');
        }
        Node::Obj(members) => {
            if members.is_empty() {
                out.push_str("{}");
                return;
            }
            out.push('{');
            for (i, (name, value)) in members.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                newline(depth + 1, out);
                spell_string(name, out);
                out.push_str(": ");
                render(value, depth + 1, out);
            }
            newline(depth, out);
            out.push('}');
        }
    }
}

fn newline(depth: usize, out: &mut String) {
    out.push('\n');
    for _ in 0..depth {
        out.push_str("  ");
    }
}

/// `text` as a JSON string, quotes included, escaped as ECMAScript's
/// `JSON.stringify` escapes it (RFC 8785 §3.2.2.2).
fn spell_string(text: &str, out: &mut String) {
    out.push('"');
    for c in text.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\u{08}' => out.push_str("\\b"),
            '\t' => out.push_str("\\t"),
            '\n' => out.push_str("\\n"),
            '\u{0c}' => out.push_str("\\f"),
            '\r' => out.push_str("\\r"),
            c if (c as u32) < 0x20 => {
                out.push_str(&format!("\\u{:04x}", c as u32));
            }
            c => out.push(c),
        }
    }
    out.push('"');
}

/// The number as ECMAScript's Number-to-String spells it for the IEEE-754
/// double it is (RFC 8785 §3.2.2.3): `1`, `0` (never `-0`), `0.1`,
/// `9007199254740991`, `1e+21`, `1000000000000000.2`. A non-finite value has
/// no spelling in the format; it is written as `0`, and the model's `validate`
/// refuses it before anything is written.
///
/// The macro crate holds a copy of this function (`description::text::number`
/// in `caravan-rpc-macros`), since the two crates cannot share code; both are
/// tested against one table of values and their spellings,
/// `testdata/interface/number-spellings.txt`, made with ECMAScript itself.
pub fn spell_number(value: f64) -> String {
    if value == 0.0 || !value.is_finite() {
        return "0".to_string();
    }
    if value < 0.0 {
        return format!("-{}", spell_number(-value));
    }
    let (digits, exponent) = ecmascript_digits(value);
    let k = digits.len() as i32;
    // value = 0.<digits> * 10^n
    let n = exponent + 1;
    if k <= n && n <= 21 {
        format!("{digits}{}", "0".repeat((n - k) as usize))
    } else if 0 < n && n <= 21 {
        format!("{}.{}", &digits[..n as usize], &digits[n as usize..])
    } else if -6 < n && n <= 0 {
        format!("0.{}{digits}", "0".repeat((-n) as usize))
    } else {
        let e = n - 1;
        let sign = if e >= 0 { '+' } else { '-' };
        if k == 1 {
            format!("{digits}e{sign}{}", e.abs())
        } else {
            format!("{}.{}e{sign}{}", &digits[..1], &digits[1..], e.abs())
        }
    }
}

/// The digits ECMAScript's Number-to-String chooses for a finite, positive
/// `value`, with no trailing zero, and the decimal exponent of the first
/// digit: `value` is about `d.ddd × 10^exponent`.
///
/// ECMAScript takes the fewest digits that read back as `value`, and among the
/// decimals of that many digits that do, the one nearest `value`; of two
/// equally near, the one whose last digit is even. Rust's `{:e}` gives the
/// fewest digits too, but not always that choice among them:
/// `1000000000000000.25` lies exactly halfway between `1000000000000000.2` and
/// `1000000000000000.3`, which both read back as it, and Rust writes the
/// second where ECMAScript writes the first. So Rust's digits give the count,
/// and the choice is made here against the exact value, with decimal text only.
fn ecmascript_digits(value: f64) -> (String, i32) {
    let shortest = format!("{value:e}");
    let (mantissa, exponent) = shortest.split_once('e').unwrap_or((&shortest, "0"));
    let exponent: i32 = exponent.parse().unwrap_or(0);
    let digits: String = mantissa.chars().filter(|c| *c != '.').collect();
    // At most 17 digits, so the candidates fit in a u64: each is `m × 10^unit`.
    let unit = exponent - digits.len() as i32 + 1;
    let chosen: u64 = digits.parse().unwrap_or(0);
    let reads_back = |m: u64| m > 0 && format!("{m}e{unit}").parse::<f64>() == Ok(value);
    // The candidates that read back are consecutive multiples of 10^unit; when
    // neither neighbor of Rust's choice is one, its choice is the only one.
    if !reads_back(chosen - 1) && !reads_back(chosen + 1) {
        return (digits, exponent);
    }

    // The exact decimal value of the double: it has at most 767 significant
    // digits, so 801 hold it with nothing rounded.
    let exact = format!("{value:.800e}");
    let (mantissa, top) = exact.split_once('e').unwrap_or((&exact, "0"));
    let top: i32 = top.parse().unwrap_or(0);
    let all: Vec<u8> = mantissa.bytes().filter(u8::is_ascii_digit).map(|b| b - b'0').collect();
    // The digits at the places 10^top down to 10^unit make the candidate just
    // below the value; the rest decide how far above it the value lies.
    let kept = usize::try_from(top - unit + 1).unwrap_or(0).min(all.len());
    let below = all[..kept].iter().fold(0u64, |m, d| m * 10 + u64::from(*d));
    let rest = &all[kept..];
    let nonzero_after_first = rest.iter().skip(1).any(|d| *d != 0);
    let pick = match rest.first().copied().unwrap_or(0) {
        0 if !nonzero_after_first => below,
        first if first < 5 => {
            if reads_back(below) {
                below
            } else {
                below + 1
            }
        }
        5 if !nonzero_after_first => {
            let (even, odd) = if below % 2 == 0 {
                (below, below + 1)
            } else {
                (below + 1, below)
            };
            if reads_back(even) { even } else { odd }
        }
        _ => {
            if reads_back(below + 1) {
                below + 1
            } else {
                below
            }
        }
    };
    let text = pick.to_string();
    let first_exponent = unit + text.len() as i32 - 1;
    (text.trim_end_matches('0').to_string(), first_exponent)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Every value of the shared table is spelled as ECMAScript spells it. The
    /// table was written by Node's `JSON.stringify`; the macro crate's copy of
    /// the spelling is tested against the same file.
    #[test]
    fn the_shared_table_of_number_spellings() {
        let table = include_str!("../../../../../testdata/interface/number-spellings.txt");
        let mut count = 0;
        for line in table.lines() {
            if line.is_empty() || line.starts_with('#') {
                continue;
            }
            let (bits, want) = line.split_once(' ').expect("a line is `<bits> <spelling>`");
            let value = f64::from_bits(u64::from_str_radix(bits, 16).expect("hexadecimal bits"));
            assert_eq!(spell_number(value), want, "{bits} ({value:e})");
            assert_eq!(want.parse::<f64>().ok(), Some(value), "{bits}");
            count += 1;
        }
        assert!(count >= 300, "the table holds {count} values");
    }

    #[test]
    fn numbers_are_spelled_as_ecmascript_spells_them() {
        let cases: [(f64, &str); 16] = [
            (1.0, "1"),
            (-0.0, "0"),
            (0.1, "0.1"),
            (-1.5, "-1.5"),
            (9007199254740991.0, "9007199254740991"),
            (1e21, "1e+21"),
            (1e20, "100000000000000000000"),
            (1.5e21, "1.5e+21"),
            (123456789012345680000.0, "123456789012345680000"),
            (0.000001, "0.000001"),
            (0.0000001, "1e-7"),
            (1.2345e-7, "1.2345e-7"),
            (5e-324, "5e-324"),
            (1.7976931348623157e308, "1.7976931348623157e+308"),
            (100.0, "100"),
            (12.5, "12.5"),
        ];
        for (value, want) in cases {
            assert_eq!(spell_number(value), want, "{value:e}");
        }
    }

    #[test]
    fn strings_are_escaped_as_json_stringify_escapes_them() {
        let mut out = String::new();
        spell_string(
            "a\"b\\c\u{08}\t\n\u{0c}\r\u{01}\u{1f}é\u{7f}\u{2028}😀",
            &mut out,
        );
        assert_eq!(
            out,
            "\"a\\\"b\\\\c\\b\\t\\n\\f\\r\\u0001\\u001fé\u{7f}\u{2028}😀\""
        );
    }

    #[test]
    fn keys_sort_by_utf16_code_units() {
        // U+10000 is the pair D800 DC00, so it sorts before U+E000.
        let node = object(vec![
            ("\u{e000}".to_string(), Node::Null),
            ("\u{10000}".to_string(), Node::Null),
            ("10".to_string(), Node::Null),
            ("2".to_string(), Node::Null),
        ]);
        let Node::Obj(members) = node else { panic!() };
        let names: Vec<&str> = members.iter().map(|(k, _)| k.as_str()).collect();
        assert_eq!(names, ["10", "2", "\u{10000}", "\u{e000}"]);
    }
}
