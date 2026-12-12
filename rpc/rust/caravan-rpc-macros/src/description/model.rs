//! An accepted interface description, in memory (`wire/interface.md` §3, §4).
//!
//! A reference is kept by name and never expanded; a type nests its list
//! element or map value in a `Box`, so the model of a type nested to the
//! format's 256 levels is a chain of 256 boxes.

use std::fmt;

/// An accepted description.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Description {
    /// The interface name.
    pub(crate) name: String,
    /// The interface's own version.
    pub(crate) version: Version,
    /// The methods, sorted by name.
    pub(crate) methods: Vec<Method>,
    /// The declared errors (`errors`), sorted by name.
    pub(crate) errors: Vec<DeclaredError>,
    /// The named types (`$defs`), sorted by name.
    pub(crate) types: Vec<NamedType>,
}

impl Description {
    /// The named type called `name`.
    pub(crate) fn named_type(&self, name: &str) -> Option<&NamedType> {
        self.types.iter().find(|t| t.name == name)
    }

    /// The declared error called `name`.
    pub(crate) fn error(&self, name: &str) -> Option<&DeclaredError> {
        self.errors.iter().find(|e| e.name == name)
    }

    /// Why `value` is not a value of `ty` in this description, as an export
    /// says it of a default it would write (where in the value, and what is
    /// wrong there); `None` when it is one.
    pub(crate) fn unfit(&self, value: &Json, ty: &Type) -> Option<String> {
        const MAX_SAFE_INTEGER: f64 = 9_007_199_254_740_991.0;
        let mut stack: Vec<(&Json, &Type, String)> = vec![(value, ty, String::new())];
        while let Some((value, ty, at)) = stack.pop() {
            let place = if at.is_empty() {
                String::new()
            } else {
                format!("at {at}: ")
            };
            let wrong = |what: &str| Some(format!("{place}{} where {what} belongs", value.kind_name()));
            if *value == Json::Null {
                if ty.nullable {
                    continue;
                }
                return Some(format!("{place}null, for a type that is not nullable"));
            }
            match &ty.kind {
                Kind::Boolean => {
                    if !matches!(value, Json::Bool(_)) {
                        return wrong("a boolean");
                    }
                }
                Kind::Integer => {
                    let Json::Number(n) = value else {
                        return wrong("an integer");
                    };
                    let x = n.value();
                    if x.trunc() != x {
                        return Some(format!("{place}{n}, a number that is not an integer"));
                    }
                    if x.abs() > MAX_SAFE_INTEGER {
                        return Some(format!("{place}{n}, an integer outside ±(2^53−1)"));
                    }
                }
                Kind::Number => {
                    if !matches!(value, Json::Number(_)) {
                        return wrong("a number");
                    }
                }
                Kind::String => {
                    if !matches!(value, Json::String(_)) {
                        return wrong("a string");
                    }
                }
                Kind::Bytes => {
                    let Json::String(text) = value else {
                        return wrong("bytes (a base64 string)");
                    };
                    if !super::meaning::is_padded_base64(text) {
                        return Some(format!(
                            "{place}{text:?}, bytes that are not padded standard base64 with zero unused bits"
                        ));
                    }
                }
                Kind::List(items) => {
                    let Json::Array(values) = value else {
                        return wrong("a list");
                    };
                    for (i, item) in values.iter().enumerate().rev() {
                        stack.push((item, items, format!("{at}[{i}]")));
                    }
                }
                Kind::Map(values) => {
                    let Json::Object(members) = value else {
                        return wrong("a map");
                    };
                    for (key, item) in members.iter().rev() {
                        stack.push((item, values, format!("{at}[{key:?}]")));
                    }
                }
                Kind::Ref(name) => match self.named_type(name).map(|t| &t.form) {
                    None => {}
                    Some(NamedForm::Enum(values)) => {
                        let Json::String(text) = value else {
                            return wrong(&format!("a value of the enum {name}"));
                        };
                        if !values.contains(text) {
                            return Some(format!("{place}{text:?} is not a value of the enum {name}"));
                        }
                    }
                    Some(NamedForm::Struct(fields)) => {
                        let Json::Object(members) = value else {
                            return wrong(&format!("the struct {name}"));
                        };
                        for (key, _) in members {
                            if !fields.iter().any(|f| f.name == *key) {
                                return Some(format!("{place}the struct {name} has no field {key:?}"));
                            }
                        }
                        for field in fields {
                            if field.required && !members.iter().any(|(k, _)| *k == field.name) {
                                return Some(format!(
                                    "{place}the struct {name} requires the field {:?}",
                                    field.name
                                ));
                            }
                        }
                        for field in fields.iter().rev() {
                            if let Some((_, item)) = members.iter().find(|(k, _)| *k == field.name) {
                                let inner = if at.is_empty() {
                                    field.name.clone()
                                } else {
                                    format!("{at}.{}", field.name)
                                };
                                stack.push((item, &field.ty, inner));
                            }
                        }
                    }
                },
            }
        }
        None
    }
}

impl Json {
    /// The JSON type of the value, as a message names it.
    fn kind_name(&self) -> &'static str {
        match self {
            Json::Null => "null",
            Json::Bool(_) => "a boolean",
            Json::Number(_) => "a number",
            Json::String(_) => "a string",
            Json::Array(_) => "a list",
            Json::Object(_) => "an object",
        }
    }
}

/// An interface version, `M.n.p`, each component at most 2^53 − 1.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) struct Version {
    pub(crate) major: u64,
    pub(crate) minor: u64,
    pub(crate) patch: u64,
}

impl fmt::Display for Version {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}.{}.{}", self.major, self.minor, self.patch)
    }
}

/// One method.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Method {
    pub(crate) name: String,
    /// The parameters, in the order the method declares them.
    pub(crate) params: Vec<Param>,
    /// `None` for a method that returns nothing.
    pub(crate) result: Option<Type>,
    /// The names of the declared errors the method lists, sorted.
    pub(crate) errors: Vec<String>,
}

/// One parameter.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Param {
    pub(crate) name: String,
    pub(crate) schema: Type,
    /// The default of an optional parameter; `None` for a required one.
    pub(crate) default: Option<Json>,
}

/// A type: a parameter's, a result's, a field's, a list element's, a map
/// value's or an error's details.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Type {
    pub(crate) kind: Kind,
    /// Whether `null` is also a value of the type.
    pub(crate) nullable: bool,
}

/// What a type is, apart from whether it may be null.
#[derive(Clone, Debug, PartialEq)]
pub(crate) enum Kind {
    Boolean,
    Integer,
    Number,
    String,
    Bytes,
    /// A list, with its element type.
    List(Box<Type>),
    /// A map with string keys, with its value type.
    Map(Box<Type>),
    /// A named struct or enum, by its `$defs` name.
    Ref(String),
}

/// An entry of `$defs`.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct NamedType {
    pub(crate) name: String,
    pub(crate) form: NamedForm,
}

/// A closed struct or a string enum.
#[derive(Clone, Debug, PartialEq)]
pub(crate) enum NamedForm {
    /// The fields, sorted by name.
    Struct(Vec<Field>),
    /// The wire values, sorted.
    Enum(Vec<String>),
}

/// One field of a struct. A field that is not `required` is omittable, and
/// its type is nullable.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Field {
    pub(crate) name: String,
    pub(crate) ty: Type,
    pub(crate) required: bool,
}

/// An entry of `errors`.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct DeclaredError {
    pub(crate) name: String,
    /// `None` for an error declared without details.
    pub(crate) details: Option<Type>,
}

/// A JSON value: a parameter's default. The macro crate has no JSON library,
/// so the reader builds this itself.
#[derive(Clone, Debug, PartialEq)]
pub(crate) enum Json {
    Null,
    Bool(bool),
    /// A number, spelled as the file spells it (in an accepted file, as
    /// `wire/interface.md` §10 spells it), and its token kind.
    Number(Number),
    String(String),
    Array(Vec<Json>),
    /// Members in the file's order; an accepted file sorts them.
    Object(Vec<(String, Json)>),
}

/// A number of a JSON value: its text, which is JSON, and whether it is an
/// integer token. The kind is the token's, not the value's: `1.0` and `1e2`
/// are no integer tokens (`wire/wire-v2.md`), and a Rust float literal is
/// none, `-0.0` among them, whatever text spells it; JSON text says which by
/// its grammar ([`Number::json`]), a Rust literal by its own kind.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Number {
    pub(crate) text: String,
    pub(crate) token: Token,
}

/// Whether a number is an integer token.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Token {
    /// Digits, with an optional `-`, and nothing else.
    Integer,
    /// A fraction or an exponent in JSON; a float literal in Rust.
    Fraction,
}

impl Number {
    /// The number JSON text `text` spells: an integer token when it has
    /// neither a fraction nor an exponent.
    pub(crate) fn json(text: &str) -> Self {
        let token = if text.contains(['.', 'e', 'E']) {
            Token::Fraction
        } else {
            Token::Integer
        };
        Number {
            text: text.to_string(),
            token,
        }
    }

    /// The double the number denotes (infinite past the double's range).
    pub(crate) fn value(&self) -> f64 {
        self.text.parse().unwrap_or(f64::NAN)
    }
}

impl fmt::Display for Number {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.text)
    }
}
