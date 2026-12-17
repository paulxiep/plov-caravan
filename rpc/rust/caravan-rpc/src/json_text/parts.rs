//! What the SDK takes from a message itself, without an author's type: the
//! members of the envelope, as text, and the details of an error, as a
//! [`Value`].
//!
//! serde_json gives some names a meaning of its own: an object whose first
//! name is `$serde_json::private::RawValue` or `$serde_json::private::Number`
//! may be read as something else, or refused, by its `Value` and its
//! `RawValue`, depending on its version and on the features any crate of the
//! program turns on. So only its strings and numbers are used here, one token
//! at a time, and every name is a name. Nothing here calls itself.
//!
//! The texts have passed [`super::check`], or are part of one that has.

use serde_json::{Map, Number, Value};

use super::tokens::Tokens;

/// The members of the object `text` is, each with its value's text, in order;
/// `None` when it is another value.
pub(crate) fn members(text: &str) -> Result<Option<Vec<(String, &str)>>, String> {
    let mut tokens = Tokens::new(text);
    if !tokens.take(b'{') {
        return Ok(None);
    }
    let mut members = Vec::new();
    if tokens.take(b'}') {
        return Ok(Some(members));
    }
    loop {
        let name = member_name(&mut tokens)?;
        members.push((name, value_text(&mut tokens)?));
        if !tokens.take(b',') {
            return Ok(Some(members));
        }
    }
}

/// What the JSON string `text` says; `None` when it is another value.
pub(crate) fn string(text: &str) -> Result<Option<String>, String> {
    let mut tokens = Tokens::new(text);
    match tokens.peek_past_space() {
        Some(b'"') => tokens.string()?.decoded().map(Some),
        _ => Ok(None),
    }
}

/// An array or object that is being filled.
enum Open {
    Array(Vec<Value>),
    /// With the name of the member that comes next.
    Object(Map<String, Value>, String),
}

/// The untyped value of `text`.
pub(crate) fn untyped(text: &str) -> Result<Value, String> {
    let mut tokens = Tokens::new(text);
    let mut open = Vec::new();
    loop {
        let mut value = match tokens.peek_past_space() {
            Some(b'[') => {
                tokens.at += 1;
                if !tokens.take(b']') {
                    open.push(Open::Array(Vec::new()));
                    continue;
                }
                Value::Array(Vec::new())
            }
            Some(b'{') => {
                tokens.at += 1;
                if !tokens.take(b'}') {
                    let name = member_name(&mut tokens)?;
                    open.push(Open::Object(Map::new(), name));
                    continue;
                }
                Value::Object(Map::new())
            }
            _ => scalar(&mut tokens)?,
        };
        // Put it where it belongs, and so every array and object it ends.
        loop {
            match open.last_mut() {
                None => return Ok(value),
                Some(Open::Array(items)) => items.push(value),
                Some(Open::Object(members, name)) => {
                    members.insert(std::mem::take(name), value);
                }
            }
            if tokens.take(b',') {
                if let Some(Open::Object(_, name)) = open.last_mut() {
                    *name = member_name(&mut tokens)?;
                }
                break;
            }
            // Its end is all that can be here.
            tokens.at += 1;
            value = match open.pop() {
                Some(Open::Array(items)) => Value::Array(items),
                Some(Open::Object(members, _)) => Value::Object(members),
                None => return Err(tokens.expected("the end of the text")),
            };
        }
    }
}

fn scalar(tokens: &mut Tokens<'_>) -> Result<Value, String> {
    Ok(match tokens.peek() {
        Some(b'"') => Value::String(tokens.string()?.decoded()?),
        Some(b't') => tokens.literal("true").map(|()| Value::Bool(true))?,
        Some(b'f') => tokens.literal("false").map(|()| Value::Bool(false))?,
        Some(b'n') => tokens.literal("null").map(|()| Value::Null)?,
        _ => {
            let number = tokens.number()?;
            Value::Number(number.parse::<Number>().map_err(|e| e.to_string())?)
        }
    })
}

/// A member's name, past the colon after it.
fn member_name(tokens: &mut Tokens<'_>) -> Result<String, String> {
    if tokens.peek_past_space() != Some(b'"') {
        return Err(tokens.expected("a name"));
    }
    let name = tokens.string()?.decoded()?;
    match tokens.take(b':') {
        true => Ok(name),
        false => Err(tokens.expected("`:`")),
    }
}

/// The text of the value that comes next.
fn value_text<'t>(tokens: &mut Tokens<'t>) -> Result<&'t str, String> {
    tokens.peek_past_space();
    let start = tokens.at;
    let mut open = 0_usize;
    loop {
        match tokens.peek_past_space() {
            Some(b'"') => {
                tokens.string()?;
            }
            Some(b'[' | b'{') => {
                open += 1;
                tokens.at += 1;
                continue;
            }
            Some(b']' | b'}') if open > 0 => {
                open -= 1;
                tokens.at += 1;
            }
            Some(b',' | b':') if open > 0 => {
                tokens.at += 1;
                continue;
            }
            _ => {
                scalar_text(tokens)?;
            }
        }
        if open == 0 {
            return Ok(&tokens.text[start..tokens.at]);
        }
    }
}

/// Past the number or literal that is here.
fn scalar_text(tokens: &mut Tokens<'_>) -> Result<(), String> {
    match tokens.peek() {
        Some(b't') => tokens.literal("true"),
        Some(b'f') => tokens.literal("false"),
        Some(b'n') => tokens.literal("null"),
        _ => tokens.number().map(|_| ()),
    }
}

/// Drop a value that may nest deeper than its own drop has stack for.
#[cfg(feature = "server")]
pub(crate) fn take_apart(value: Value) {
    let mut parts = vec![value];
    while let Some(part) = parts.pop() {
        match part {
            Value::Array(items) => parts.extend(items),
            Value::Object(members) => parts.extend(members.into_iter().map(|(_, value)| value)),
            _ => {}
        }
    }
}
