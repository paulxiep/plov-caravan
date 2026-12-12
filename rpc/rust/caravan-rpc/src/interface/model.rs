//! The run-time model of an interface description, built from a described
//! trait's Rust declarations for export, and the rules a description must
//! meet before it is written (`wire/interface.md` §3, §4, §7, §8).
//!
//! The model holds owned data only. A named type is held by name in
//! [`Description::types`], and a [`TypeKind::Ref`] is the name of an entry
//! there, never an expansion, so a type that contains itself is an ordinary
//! value. Sets of the format (methods, a method's errors, enum values, struct
//! fields, declared errors and named types) are held in any order: the writer
//! sorts them into the format's one order.

use std::collections::{BTreeMap, BTreeSet};

use serde_json::Value;

/// The largest number a version component, an integer or an integer default
/// may hold: 2^53 - 1.
pub const MAX_SAFE_INTEGER: u64 = 9_007_199_254_740_991;

/// Arrays and objects nest at most this deep in a description file, the
/// top-level object being depth 1.
pub const MAX_JSON_DEPTH: usize = 256;

/// The format's identity (`format`).
pub const FORMAT: &str = "build.caravanserai.interface";

/// The format's version (`schemaVersion`).
pub const SCHEMA_VERSION: &str = "0.1.0";

/// One interface description.
#[derive(Clone, Debug, PartialEq)]
pub struct Description {
    /// The interface name on the wire, `^[A-Z][A-Za-z0-9]*$`.
    pub name: String,
    /// The interface's own version, `M.n.p`.
    pub version: String,
    pub methods: Vec<Method>,
    /// The declared errors, by name.
    pub errors: BTreeMap<String, DeclaredError>,
    /// The named types, by name.
    pub types: BTreeMap<String, NamedType>,
}

/// A method: its parameters in declared order, its result and the errors it
/// lists.
#[derive(Clone, Debug, PartialEq)]
pub struct Method {
    /// The wire name, `^[a-z][a-z0-9_]*$`.
    pub name: String,
    pub params: Vec<Param>,
    /// `None` for a method that returns nothing.
    pub result: Option<Type>,
    /// Names of entries of [`Description::errors`].
    pub errors: Vec<String>,
}

/// A parameter.
#[derive(Clone, Debug, PartialEq)]
pub struct Param {
    pub name: String,
    pub schema: Type,
    /// The default as a JSON value; `None` for a parameter with no default.
    pub default: Option<Value>,
}

/// A declared error, with or without a `details` type.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct DeclaredError {
    /// Never nullable: `details: null` on the wire means no details.
    pub details: Option<Type>,
}

/// A type: a shape and whether `null` is allowed.
#[derive(Clone, Debug, PartialEq)]
pub struct Type {
    pub kind: TypeKind,
    pub nullable: bool,
}

/// The shapes of a type (`wire/interface.md` §4).
#[derive(Clone, Debug, PartialEq)]
pub enum TypeKind {
    Boolean,
    Integer,
    Number,
    String,
    /// Padded standard base64 on the wire.
    Bytes,
    List(Box<Type>),
    /// A map with string keys.
    Map(Box<Type>),
    /// A reference, by name, to an entry of [`Description::types`].
    Ref(String),
}

impl Type {
    /// A type that is not nullable.
    pub fn new(kind: TypeKind) -> Self {
        Type {
            kind,
            nullable: false,
        }
    }

    /// The same type, nullable.
    pub fn nullable(mut self) -> Self {
        self.nullable = true;
        self
    }
}

/// A named type: a struct or a string enum.
#[derive(Clone, Debug, PartialEq)]
pub enum NamedType {
    Struct(Vec<Field>),
    /// The wire values.
    Enum(Vec<String>),
}

/// A struct field.
#[derive(Clone, Debug, PartialEq)]
pub struct Field {
    pub name: String,
    pub schema: Type,
    /// A field that is not required may be left out, and its type must be
    /// nullable: absent means `null`.
    pub required: bool,
}

// ---------------------------------------------------------------------------
// Names and versions
// ---------------------------------------------------------------------------

/// An interface, declared-error or named-type name: `^[A-Z][A-Za-z0-9]*$`.
pub fn is_type_name(text: &str) -> bool {
    let mut bytes = text.bytes();
    matches!(bytes.next(), Some(b) if b.is_ascii_uppercase())
        && bytes.all(|b| b.is_ascii_alphanumeric())
}

/// A method, parameter or struct-field name: `^[a-z][a-z0-9_]*$`.
pub fn is_member_name(text: &str) -> bool {
    let mut bytes = text.bytes();
    matches!(bytes.next(), Some(b) if b.is_ascii_lowercase())
        && bytes.all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_')
}

/// The camelCase form of a name (`wire/interface.md` §7): split at every `_`,
/// drop empty parts, keep the first part, capitalize the first character of
/// each following part, and join.
pub fn camel_case(name: &str) -> String {
    let mut parts = name.split('_').filter(|p| !p.is_empty());
    let mut out = String::new();
    if let Some(first) = parts.next() {
        out.push_str(first);
    }
    for part in parts {
        let mut chars = part.chars();
        if let Some(c) = chars.next() {
            out.extend(c.to_uppercase());
            out.push_str(chars.as_str());
        }
    }
    out
}

/// Parse a version `M.n.p` (`wire/interface.md` §8): three components of ASCII
/// digits separated by `.`, no leading zero on a component of more than one
/// digit, each at most 9007199254740991. The error says which rule it breaks.
pub fn parse_version(text: &str) -> Result<[u64; 3], String> {
    let grammar = || {
        format!(
            "{text:?} is not a version: three components of ASCII digits separated by '.', with no leading zero on a component of more than one digit"
        )
    };
    let parts: Vec<&str> = text.split('.').collect();
    if parts.len() != 3 {
        return Err(grammar());
    }
    let mut out = [0u64; 3];
    for (slot, part) in out.iter_mut().zip(&parts) {
        if part.is_empty()
            || !part.bytes().all(|b| b.is_ascii_digit())
            || (part.len() > 1 && part.starts_with('0'))
        {
            return Err(grammar());
        }
        let bound =
            || format!("{text:?} is not a version: each component is at most {MAX_SAFE_INTEGER}");
        if part.len() > 16 {
            return Err(bound());
        }
        let value: u64 = part.parse().map_err(|_| bound())?;
        if value > MAX_SAFE_INTEGER {
            return Err(bound());
        }
        *slot = value;
    }
    Ok(out)
}

// ---------------------------------------------------------------------------
// The rules a description meets before it is written
// ---------------------------------------------------------------------------

impl Description {
    /// The named type `name`, if there is one.
    pub fn named_type(&self, name: &str) -> Option<&NamedType> {
        self.types.get(name)
    }

    /// Check the description against the format's rules that a model can
    /// break: names, versions, duplicate and camelCase-colliding names,
    /// references, nullable details, omittable fields, required cycles, unused
    /// entries, and each parameter's default against its type, through the
    /// named types (`wire/interface.md` §4, §12 step 4, `default-invalid`).
    /// The error names the place and what is wrong. A description that passes
    /// is one every reader accepts, once the writer has given it the exact
    /// bytes (the writer itself refuses one nested deeper than the format
    /// allows).
    pub fn validate(&self) -> Result<(), String> {
        if !is_type_name(&self.name) {
            return Err(format!(
                "interface: the name {:?} does not match ^[A-Z][A-Za-z0-9]*$",
                self.name
            ));
        }
        parse_version(&self.version).map_err(|e| format!("version: {e}"))?;
        self.check_methods()?;
        self.check_types()?;
        self.check_errors()?;
        self.check_cycles()?;
        self.check_unused()?;
        self.check_defaults()
    }

    /// Every default is a value of its parameter's type (`default-invalid`).
    /// Runs after the references are known to resolve.
    fn check_defaults(&self) -> Result<(), String> {
        for method in &self.methods {
            for param in &method.params {
                let Some(default) = &param.default else {
                    continue;
                };
                if let Err(why) = self.default_fits(default, &param.schema) {
                    return Err(format!(
                        "method {}, parameter {}: the default is not a value of the parameter's type, so a reader refuses the description (default-invalid): {why}",
                        method.name, param.name
                    ));
                }
            }
        }
        Ok(())
    }

    /// Whether `value` is a value of `ty`, as a reader decides it; if not,
    /// where in the value and why. Walks the value with a stack, so a deep
    /// value does not recurse.
    fn default_fits(&self, value: &Value, ty: &Type) -> Result<(), String> {
        let mut stack: Vec<(&Value, &Type, String)> = vec![(value, ty, String::new())];
        while let Some((value, ty, at)) = stack.pop() {
            let place = if at.is_empty() {
                String::new()
            } else {
                format!("at {at}: ")
            };
            let wrong = |what: &str| {
                Err(format!(
                    "{place}{} where {what} belongs",
                    json_type_name(value)
                ))
            };
            if value.is_null() {
                if ty.nullable {
                    continue;
                }
                return Err(format!("{place}null, for a type that is not nullable"));
            }
            match &ty.kind {
                TypeKind::Boolean => {
                    if !value.is_boolean() {
                        return wrong("a boolean");
                    }
                }
                TypeKind::Integer => {
                    let Value::Number(n) = value else {
                        return wrong("an integer");
                    };
                    let (within, spelled) = if let Some(i) = n.as_i64() {
                        (i.unsigned_abs() <= MAX_SAFE_INTEGER, i.to_string())
                    } else if let Some(u) = n.as_u64() {
                        (u <= MAX_SAFE_INTEGER, u.to_string())
                    } else {
                        let x = n.as_f64().unwrap_or(f64::NAN);
                        let spelled = super::writer::spell_number(x);
                        if x.trunc() != x {
                            return Err(format!(
                                "{place}{spelled}, a number that is not an integer"
                            ));
                        }
                        (x.abs() <= MAX_SAFE_INTEGER as f64, spelled)
                    };
                    if !within {
                        return Err(format!(
                            "{place}{spelled}, an integer outside ±(2^53−1)"
                        ));
                    }
                }
                TypeKind::Number => {
                    if !value.as_f64().is_some_and(f64::is_finite) {
                        return wrong("a number");
                    }
                }
                TypeKind::String => {
                    if !value.is_string() {
                        return wrong("a string");
                    }
                }
                TypeKind::Bytes => {
                    let Value::String(text) = value else {
                        if value.is_array() {
                            // The JSON form's value is the value: its bytes
                            // are a base64 string. A list of byte values is
                            // bytes only in the Rust form, and only where the
                            // macro sees a bytes type in the signature (the
                            // Rust form at one it cannot see into is refused
                            // by the checks of the default before this).
                            return Err(format!(
                                "{place}a list where bytes (a base64 string) belongs: in #[default(json = ...)], bytes are a base64 string, and a list of byte values is bytes only in #[default = ...], where the signature writes the type as bytes (`Vec<u8>`, `&[u8]`, `caravan_rpc::Bytes`)"
                            ));
                        }
                        return wrong("bytes (a base64 string)");
                    };
                    if crate::codec::decode_base64_strict(text).is_err() {
                        return Err(format!(
                            "{place}{text:?}, bytes that are not padded standard base64 with zero unused bits"
                        ));
                    }
                }
                TypeKind::List(items) => {
                    let Value::Array(values) = value else {
                        return wrong("a list");
                    };
                    for (i, item) in values.iter().enumerate().rev() {
                        stack.push((item, items, format!("{at}[{i}]")));
                    }
                }
                TypeKind::Map(values) => {
                    let Value::Object(map) = value else {
                        return wrong("a map");
                    };
                    for (key, item) in map.iter().rev() {
                        stack.push((item, values, format!("{at}[{key:?}]")));
                    }
                }
                TypeKind::Ref(name) => match self.types.get(name) {
                    // `check_type` reports a reference to a missing type.
                    None => {}
                    Some(NamedType::Enum(values)) => {
                        let Value::String(text) = value else {
                            return wrong(&format!("a value of the enum {name}"));
                        };
                        if !values.contains(text) {
                            return Err(format!(
                                "{place}{text:?} is not a value of the enum {name}"
                            ));
                        }
                    }
                    Some(NamedType::Struct(fields)) => {
                        let Value::Object(map) = value else {
                            return wrong(&format!("the struct {name}"));
                        };
                        for key in map.keys() {
                            if !fields.iter().any(|f| f.name == *key) {
                                return Err(format!(
                                    "{place}the struct {name} has no field {key:?}"
                                ));
                            }
                        }
                        for field in fields {
                            if field.required && !map.contains_key(&field.name) {
                                return Err(format!(
                                    "{place}the struct {name} requires the field {:?}",
                                    field.name
                                ));
                            }
                        }
                        for field in fields.iter().rev() {
                            if let Some(item) = map.get(&field.name) {
                                let inner = if at.is_empty() {
                                    field.name.clone()
                                } else {
                                    format!("{at}.{}", field.name)
                                };
                                stack.push((item, &field.schema, inner));
                            }
                        }
                    }
                },
            }
        }
        Ok(())
    }

    fn check_methods(&self) -> Result<(), String> {
        let mut names = BTreeSet::new();
        let mut camels: BTreeMap<String, &str> = BTreeMap::new();
        for method in &self.methods {
            let at = format!("method {}", method.name);
            if !is_member_name(&method.name) {
                return Err(format!("{at}: a method name must match ^[a-z][a-z0-9_]*$"));
            }
            if !names.insert(method.name.as_str()) {
                return Err(format!(
                    "{at}: two methods have the wire name {:?}",
                    method.name
                ));
            }
            if let Some(other) = camels.insert(camel_case(&method.name), &method.name) {
                return Err(format!(
                    "{at}: methods {other} and {} have one camelCase form, {}",
                    method.name,
                    camel_case(&method.name)
                ));
            }
            let mut params = BTreeSet::new();
            let mut param_camels: BTreeMap<String, &str> = BTreeMap::new();
            for param in &method.params {
                let at = format!("{at}, parameter {}", param.name);
                if !is_member_name(&param.name) {
                    return Err(format!(
                        "{at}: a parameter name must match ^[a-z][a-z0-9_]*$"
                    ));
                }
                if !params.insert(param.name.as_str()) {
                    return Err(format!(
                        "{at}: two parameters have the wire name {:?}",
                        param.name
                    ));
                }
                if let Some(other) = param_camels.insert(camel_case(&param.name), &param.name) {
                    return Err(format!(
                        "{at}: parameters {other} and {} have one camelCase form, {}",
                        param.name,
                        camel_case(&param.name)
                    ));
                }
                self.check_type(&param.schema, &at)?;
                if let Some(default) = &param.default
                    && default.is_null()
                    && !param.schema.nullable
                {
                    return Err(format!(
                        "{at}: the default is null, but the type is not nullable"
                    ));
                }
            }
            if let Some(result) = &method.result {
                self.check_type(result, &format!("{at}, result"))?;
            }
            let mut listed = BTreeSet::new();
            for error in &method.errors {
                if !self.errors.contains_key(error) {
                    return Err(format!("{at}: the error {error} is not declared"));
                }
                if !listed.insert(error.as_str()) {
                    return Err(format!("{at}: the error {error} is listed twice"));
                }
            }
        }
        Ok(())
    }

    /// A type's references name existing types. Walks the nesting with a loop.
    fn check_type(&self, ty: &Type, at: &str) -> Result<(), String> {
        let mut current = ty;
        loop {
            match &current.kind {
                TypeKind::List(inner) | TypeKind::Map(inner) => current = inner,
                TypeKind::Ref(name) => {
                    if !self.types.contains_key(name) {
                        return Err(format!("{at}: refers to {name}, which is not a named type"));
                    }
                    return Ok(());
                }
                _ => return Ok(()),
            }
        }
    }

    fn check_types(&self) -> Result<(), String> {
        for (name, named) in &self.types {
            let at = format!("type {name}");
            if !is_type_name(name) {
                return Err(format!(
                    "{at}: a named type's name must match ^[A-Z][A-Za-z0-9]*$"
                ));
            }
            if self.errors.contains_key(name) {
                return Err(format!(
                    "{at}: {name} is both a declared error and a named type"
                ));
            }
            match named {
                NamedType::Enum(values) => {
                    if values.is_empty() {
                        return Err(format!("{at}: an enum has at least one value"));
                    }
                    let mut seen = BTreeSet::new();
                    for value in values {
                        if !seen.insert(value.as_str()) {
                            return Err(format!("{at}: two values are {value:?}"));
                        }
                    }
                }
                NamedType::Struct(fields) => {
                    let mut seen = BTreeSet::new();
                    let mut camels: BTreeMap<String, &str> = BTreeMap::new();
                    for field in fields {
                        let at = format!("{at}, field {}", field.name);
                        if !is_member_name(&field.name) {
                            return Err(format!("{at}: a field name must match ^[a-z][a-z0-9_]*$"));
                        }
                        if !seen.insert(field.name.as_str()) {
                            return Err(format!(
                                "{at}: two fields have the wire name {:?}",
                                field.name
                            ));
                        }
                        if let Some(other) = camels.insert(camel_case(&field.name), &field.name) {
                            return Err(format!(
                                "{at}: fields {other} and {} have one camelCase form, {}",
                                field.name,
                                camel_case(&field.name)
                            ));
                        }
                        self.check_type(&field.schema, &at)?;
                        if !field.required && !field.schema.nullable {
                            return Err(format!(
                                "{at}: a field that may be left out must be nullable: absent means null, and this field is no Option"
                            ));
                        }
                    }
                }
            }
        }
        Ok(())
    }

    fn check_errors(&self) -> Result<(), String> {
        for (name, declared) in &self.errors {
            let at = format!("error {name}");
            if !is_type_name(name) {
                return Err(format!(
                    "{at}: a declared error's name must match ^[A-Z][A-Za-z0-9]*$"
                ));
            }
            if let Some(details) = &declared.details {
                self.check_type(details, &format!("{at}, details"))?;
                if details.nullable {
                    return Err(format!(
                        "{at}, details: a details type is not nullable (details: null means no details), and this one is an Option"
                    ));
                }
            }
        }
        Ok(())
    }

    /// A struct that must hold itself, directly or through other structs'
    /// required, non-null fields, has no finite value. Iterative.
    fn check_cycles(&self) -> Result<(), String> {
        #[derive(Clone, Copy, PartialEq)]
        enum Mark {
            Open,
            Done,
        }
        let mut marks: BTreeMap<&str, Mark> = BTreeMap::new();
        for start in self.types.keys() {
            if marks.contains_key(start.as_str()) {
                continue;
            }
            // Each frame: the type, and the index of its next field to visit.
            let mut stack: Vec<(&str, usize)> = vec![(start.as_str(), 0)];
            marks.insert(start.as_str(), Mark::Open);
            while let Some((name, next)) = stack.pop() {
                let edges: Vec<(&str, &str)> = match self.types.get(name) {
                    Some(NamedType::Struct(fields)) => fields
                        .iter()
                        .filter_map(|f| match &f.schema {
                            Type {
                                kind: TypeKind::Ref(target),
                                nullable: false,
                            } => Some((f.name.as_str(), target.as_str())),
                            _ => None,
                        })
                        .collect(),
                    _ => Vec::new(),
                };
                if let Some(&(field, target)) = edges.get(next) {
                    stack.push((name, next + 1));
                    match marks.get(target) {
                        Some(Mark::Open) => {
                            let mut path: Vec<&str> = stack
                                .iter()
                                .map(|(n, _)| *n)
                                .skip_while(|n| *n != target)
                                .collect();
                            path.push(target);
                            return Err(format!(
                                "type {name}, field {field}: a struct that holds itself in a required, non-null field has no finite value (cycle {}): only an Option, a list or a map along it ends it",
                                path.join(" -> ")
                            ));
                        }
                        Some(Mark::Done) => {}
                        None => {
                            marks.insert(target, Mark::Open);
                            stack.push((target, 0));
                        }
                    }
                } else {
                    marks.insert(name, Mark::Done);
                }
            }
        }
        Ok(())
    }

    /// Every named type is reachable from a method or a declared error's
    /// details, and every declared error is listed by a method.
    fn check_unused(&self) -> Result<(), String> {
        let mut used_errors: BTreeSet<&str> = BTreeSet::new();
        let mut reached: BTreeSet<&str> = BTreeSet::new();
        let mut queue: Vec<&str> = Vec::new();
        for method in &self.methods {
            for param in &method.params {
                reach(&param.schema, &mut reached, &mut queue);
            }
            if let Some(result) = &method.result {
                reach(result, &mut reached, &mut queue);
            }
            for error in &method.errors {
                used_errors.insert(error.as_str());
            }
        }
        for declared in self.errors.values() {
            if let Some(details) = &declared.details {
                reach(details, &mut reached, &mut queue);
            }
        }
        while let Some(name) = queue.pop() {
            if let Some(NamedType::Struct(fields)) = self.types.get(name) {
                for field in fields {
                    reach(&field.schema, &mut reached, &mut queue);
                }
            }
        }
        for name in self.types.keys() {
            if !reached.contains(name.as_str()) {
                return Err(format!("type {name}: no method or declared error uses it"));
            }
        }
        for name in self.errors.keys() {
            if !used_errors.contains(name.as_str()) {
                return Err(format!("error {name}: no method lists it"));
            }
        }
        Ok(())
    }
}

/// A JSON value's kind, as a reader names it in a message.
fn json_type_name(value: &Value) -> &'static str {
    match value {
        Value::Object(_) => "an object",
        Value::Array(_) => "a list",
        Value::String(_) => "a string",
        Value::Number(_) => "a number",
        Value::Bool(_) => "a boolean",
        Value::Null => "null",
    }
}

/// Note the named type `ty` refers to, through its list and map levels, as
/// reached; queue it the first time.
fn reach<'a>(ty: &'a Type, reached: &mut BTreeSet<&'a str>, queue: &mut Vec<&'a str>) {
    let mut current = ty;
    loop {
        match &current.kind {
            TypeKind::List(inner) | TypeKind::Map(inner) => current = inner,
            TypeKind::Ref(name) => {
                if reached.insert(name.as_str()) {
                    queue.push(name.as_str());
                }
                return;
            }
            _ => return,
        }
    }
}

/// The version strings every version reader of the SDK is tested against.
/// The macro crate cannot share code with this one, so it holds a copy of
/// these two tables, in `caravan-rpc-macros/src/description/tests.rs`; a
/// change here is made there too.
#[cfg(test)]
pub(crate) mod version_table {
    /// Versions read, with their components.
    pub(crate) const READ: &[(&str, [u64; 3])] = &[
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

    /// Strings that are not versions.
    pub(crate) const REFUSED: &[&str] = &[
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
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn versions() {
        for (text, parsed) in version_table::READ {
            assert_eq!(parse_version(text).as_ref(), Ok(parsed), "{text}");
        }
        for text in version_table::REFUSED {
            assert!(
                parse_version(text)
                    .unwrap_err()
                    .contains("is not a version"),
                "{text:?}"
            );
        }
        assert_eq!(
            parse_version("1.2.9007199254740992").unwrap_err(),
            "\"1.2.9007199254740992\" is not a version: each component is at most 9007199254740991"
        );
        assert!(
            parse_version("1.2.99999999999999999999")
                .unwrap_err()
                .contains("at most")
        );
    }

    /// A list where bytes belong reaches this check only from the JSON form
    /// (a Rust form's list at bytes is refused by the checks of the default
    /// first), and is told what the JSON form takes.
    #[test]
    fn a_list_where_bytes_belong_is_told_the_json_form_of_bytes() {
        let description = |schema: Type| Description {
            name: "T".into(),
            version: "1.0.0".into(),
            methods: vec![Method {
                name: "f".into(),
                params: vec![Param {
                    name: "p".into(),
                    schema,
                    default: Some(serde_json::json!([72, 105])),
                }],
                result: None,
                errors: Vec::new(),
            }],
            errors: BTreeMap::new(),
            types: BTreeMap::new(),
        };
        let why = description(Type::new(TypeKind::Bytes)).validate().unwrap_err();
        assert!(
            why.ends_with(": a list where bytes (a base64 string) belongs: in #[default(json = ...)], bytes are a base64 string, and a list of byte values is bytes only in #[default = ...], where the signature writes the type as bytes (`Vec<u8>`, `&[u8]`, `caravan_rpc::Bytes`)"),
            "{why}"
        );
        let nullable = Type {
            nullable: true,
            ..Type::new(TypeKind::Bytes)
        };
        assert!(description(nullable).validate().unwrap_err().contains("in #[default(json = ...)], bytes are a base64 string"));
    }

    #[test]
    fn camel_forms() {
        assert_eq!(camel_case("user_id"), "userId");
        assert_eq!(camel_case("user__id"), "userId");
        assert_eq!(camel_case("item_2"), "item2");
        assert_eq!(camel_case("name_"), "name");
        assert_eq!(camel_case("userid"), "userid");
    }
}
