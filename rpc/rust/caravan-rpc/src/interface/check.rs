//! The build-time checks `#[wagon(description = "…")]` emits.
//!
//! Each check is a `const` item that calls one of these functions with a type
//! the macro reached by following [`WireType`] and [`Field`] from a signature,
//! and with what the description states at that place. A function returns
//! the message of the first disagreement; the item raises it, so the build
//! stops with a message that names the description file, the place in it and
//! the Rust field:
//!
//! ```ignore
//! const _: () = match check::kind::<T, P>(&site, Kind::String, false) {
//!     Ok(()) => (),
//!     Err(m) => panic!("{}", m.as_str()),
//! };
//! ```
//!
//! [`Field`]: super::shape::Field

// A verdict carries its message inline (a `const fn` cannot allocate), and it
// only ever exists while the compiler evaluates a check.
#![allow(clippy::result_large_err)]

use super::shape::{DeclaredErrors, Form, Kind, MAP_MEMBER, NO_INDEX, Numeric, WireType};

/// The outcome of one check: the message of a disagreement.
pub type Verdict = Result<(), Msg>;

/// Where a check is, for its message.
#[derive(Clone, Copy, Debug)]
pub struct Site {
    /// The description file, as the attribute names it.
    pub file: &'static str,
    /// The place in the description, such as `$defs.Node.children[]`.
    pub at: &'static str,
    /// The wire name of the field that holds the value, or empty for a
    /// parameter, a result or an error's details.
    pub field: &'static str,
    /// For a parameter, a result or an error's details: the Rust place, such
    /// as ``parameter `root` of `grow` ``.
    pub slot: &'static str,
    /// The way into the value from the field or the slot, such as `[]` or
    /// `{}[]`.
    pub suffix: &'static str,
}

/// Check that `T`, found at `site` in a field of `P` (or in a slot), is the
/// leaf, list or map kind `want`, nullable or not.
pub const fn kind<T: WireType + ?Sized, P: WireType + ?Sized>(
    site: &Site,
    want: Kind,
    nullable: bool,
) -> Verdict {
    if T::KIND.is(Kind::Absent) {
        return Ok(());
    }
    if !T::KIND.is(want) {
        return Err(Msg::start(site)
            .push(" is ")
            .push(if nullable { "nullable " } else { "" })
            .push(want.name())
            .push(", but ")
            .rust::<P>(site)
            .push(" is ")
            .actual::<T>());
    }
    nullability::<T, P>(site, nullable)
}

/// Check that `T`, found at `site`, is the named type `want`, nullable or not:
/// the first place the checks reach that named type.
pub const fn named<T: WireType + ?Sized, P: WireType + ?Sized>(
    site: &Site,
    want: &str,
    nullable: bool,
) -> Verdict {
    if T::KIND.is(Kind::Absent) {
        return Ok(());
    }
    if !T::KIND.is(Kind::Named) || !text_eq(T::NAME, want) {
        return Err(Msg::start(site)
            .push(" refers to $defs.")
            .push(want)
            .push(", but ")
            .rust::<P>(site)
            .push(" is ")
            .actual::<T>());
    }
    nullability::<T, P>(site, nullable)
}

/// At a later place that refers to a named type, check only whether it may be
/// null: whether it is the same Rust type is an edge check, a trait bound.
pub const fn reference<T: WireType + ?Sized, P: WireType + ?Sized>(
    site: &Site,
    nullable: bool,
) -> Verdict {
    if T::KIND.is(Kind::Named) {
        nullability::<T, P>(site, nullable)
    } else {
        Ok(())
    }
}

const fn nullability<T: WireType + ?Sized, P: WireType + ?Sized>(
    site: &Site,
    nullable: bool,
) -> Verdict {
    if T::NULLABLE_TWICE {
        return Err(Msg::start(site)
            .push(" may be null once, but ")
            .rust::<P>(site)
            .push(" is an Option inside an Option, which the wire cannot tell apart"));
    }
    if nullable && !T::NULLABLE {
        return Err(Msg::start(site)
            .push(" may be null, but ")
            .rust::<P>(site)
            .push(" is not an Option"));
    }
    if !nullable && T::NULLABLE {
        return Err(Msg::start(site)
            .push(" is never null, but ")
            .rust::<P>(site)
            .push(" is an Option"));
    }
    Ok(())
}

/// Check a struct's fields: the same wire names, each required or omittable
/// as the description states. `expected` is `(wire name, required)`.
pub const fn fields<T: WireType + ?Sized>(
    file: &str,
    name: &str,
    expected: &[(&str, bool)],
) -> Verdict {
    let actual = match T::FORM {
        Form::Struct(fields) => fields,
        Form::Enum(_) => {
            return Err(Msg::new()
                .push(file)
                .push(": $defs.")
                .push(name)
                .push(" is a struct, but `")
                .push(T::RUST_NAME)
                .push("` is an enum"));
        }
        Form::Other => return Ok(()),
    };
    let mut i = 0;
    let mut from = 0;
    while i < expected.len() {
        let (wire, required) = expected[i];
        let mut found = false;
        let mut k = 0;
        while k < actual.len() && !found {
            let j = (from + k) % actual.len();
            k += 1;
            if text_eq(actual[j].wire, wire) {
                found = true;
                from = j + 1;
                if actual[j].required != required {
                    let msg = Msg::new()
                        .push(file)
                        .push(": $defs.")
                        .push(name)
                        .push(".")
                        .push(wire);
                    return Err(if required {
                        msg.push(" must be present, but `")
                            .push(T::RUST_NAME)
                            .push(".")
                            .push(actual[j].rust)
                            .push("` may be absent (it has #[serde(default)])")
                    } else {
                        msg.push(" may be absent, but `")
                            .push(T::RUST_NAME)
                            .push(".")
                            .push(actual[j].rust)
                            .push("` must be present (it has no #[serde(default)])")
                    });
                }
            }
        }
        if !found {
            return Err(Msg::new()
                .push(file)
                .push(": $defs.")
                .push(name)
                .push(".")
                .push(wire)
                .push(" is described, but `")
                .push(T::RUST_NAME)
                .push("` has no field with that wire name"));
        }
        i += 1;
    }
    // Every name described was found, each in a field of its own (the
    // derive gives each field its own wire name, as the description each
    // entry): with as many fields as entries, none is left undescribed.
    let mut j = if actual.len() == expected.len() { actual.len() } else { 0 };
    while j < actual.len() {
        let mut found = false;
        let mut i = 0;
        while i < expected.len() {
            if text_eq(actual[j].wire, expected[i].0) {
                found = true;
            }
            i += 1;
        }
        if !found {
            return Err(Msg::new()
                .push(file)
                .push(": `")
                .push(T::RUST_NAME)
                .push(".")
                .push(actual[j].rust)
                .push("` (wire name \"")
                .push(actual[j].wire)
                .push("\") is not described in $defs.")
                .push(name));
        }
        j += 1;
    }
    Ok(())
}

/// Check an enum's values: the same wire values.
pub const fn values<T: WireType + ?Sized>(file: &str, name: &str, expected: &[&str]) -> Verdict {
    let actual = match T::FORM {
        Form::Enum(values) => values,
        Form::Struct(_) => {
            return Err(Msg::new()
                .push(file)
                .push(": $defs.")
                .push(name)
                .push(" is an enum, but `")
                .push(T::RUST_NAME)
                .push("` is a struct"));
        }
        Form::Other => return Ok(()),
    };
    let mut i = 0;
    let mut from = 0;
    while i < expected.len() {
        let mut found = false;
        let mut k = 0;
        while k < actual.len() && !found {
            let j = (from + k) % actual.len();
            k += 1;
            if text_eq(actual[j].wire, expected[i]) {
                found = true;
                from = j + 1;
            }
        }
        if !found {
            return Err(Msg::new()
                .push(file)
                .push(": $defs.")
                .push(name)
                .push(" lists \"")
                .push(expected[i])
                .push("\", but `")
                .push(T::RUST_NAME)
                .push("` has no variant with that wire name"));
        }
        i += 1;
    }
    // Two variants may share a value, so each is looked for, from where the
    // last was found.
    let mut j = 0;
    let mut from = 0;
    while j < actual.len() {
        let mut found = false;
        let mut k = 0;
        while k < expected.len() && !found {
            let i = (from + k) % expected.len();
            k += 1;
            if text_eq(actual[j].wire, expected[i]) {
                found = true;
                from = i + 1;
            }
        }
        if !found {
            return Err(Msg::new()
                .push(file)
                .push(": `")
                .push(T::RUST_NAME)
                .push("::")
                .push(actual[j].rust)
                .push("` (wire name \"")
                .push(actual[j].wire)
                .push("\") is not listed in $defs.")
                .push(name));
        }
        j += 1;
    }
    Ok(())
}

/// Check a method's error type against the errors the description lists for
/// it. `expected` is `(error name, declared with details)`.
pub const fn errors<E: DeclaredErrors + ?Sized>(
    file: &str,
    method: &str,
    expected: &[(&str, bool)],
) -> Verdict {
    if E::REFUSED {
        return Ok(());
    }
    let actual = E::ERRORS;
    let mut i = 0;
    let mut from = 0;
    while i < expected.len() {
        let (wire, details) = expected[i];
        let mut found = false;
        let mut k = 0;
        while k < actual.len() && !found {
            let j = (from + k) % actual.len();
            k += 1;
            if text_eq(actual[j].wire, wire) {
                found = true;
                from = j + 1;
                if actual[j].details && !details {
                    return Err(Msg::new()
                        .push(file)
                        .push(": errors.")
                        .push(wire)
                        .push(" is declared with no details, but `")
                        .push(E::RUST_NAME)
                        .push("::")
                        .push(actual[j].rust)
                        .push("` has a `details` field; write `")
                        .push(actual[j].rust)
                        .push(" { message: String }`"));
                }
                if !actual[j].details && details {
                    return Err(Msg::new()
                        .push(file)
                        .push(": errors.")
                        .push(wire)
                        .push(" is declared with details, but `")
                        .push(E::RUST_NAME)
                        .push("::")
                        .push(actual[j].rust)
                        .push("` has no `details` field"));
                }
            }
        }
        if !found {
            return Err(Msg::new()
                .push(file)
                .push(": methods.")
                .push(method)
                .push(".errors lists \"")
                .push(wire)
                .push("\", but `")
                .push(E::RUST_NAME)
                .push("` has no variant with that name"));
        }
        i += 1;
    }
    // Each variant looked for, from where the last was found.
    let mut j = 0;
    let mut from = 0;
    while j < actual.len() {
        let mut found = false;
        let mut k = 0;
        while k < expected.len() && !found {
            let i = (from + k) % expected.len();
            k += 1;
            if text_eq(actual[j].wire, expected[i].0) {
                found = true;
                from = i + 1;
            }
        }
        if !found {
            return Err(Msg::new()
                .push(file)
                .push(": `")
                .push(E::RUST_NAME)
                .push("::")
                .push(actual[j].rust)
                .push("` (error name \"")
                .push(actual[j].wire)
                .push("\") is not listed in methods.")
                .push(method)
                .push(".errors"));
        }
        j += 1;
    }
    Ok(())
}

/// Check that `T`, the type at `place`, holds no `Vec<u8>` that Serde would
/// write as a list of integers ([`WireType::RAW_BYTES`]). `place` names the
/// place in Rust; `advice` is what to write instead.
pub const fn serde_bytes<T: WireType + ?Sized>(place: &str, advice: &str) -> Verdict {
    if !T::RAW_BYTES {
        return Ok(());
    }
    Err(Msg::new()
        .push(place)
        .push(" holds a `Vec<u8>` (itself, or inside an Option, a Box, a list or a map, or through a type alias), which Serde writes as a list of integers, not as bytes; ")
        .push(advice))
}

/// One step into a parameter's default, for a message: `(as a map's member,
/// as a struct's field, whether the value stepped into is a map)`. A step into
/// a list is `("[1]", "[1]", false)`; a step to member `k` of an object is
/// `("[\"k\"]", ".k", <whether the Rust type there is a map>)`, so the message
/// spells the step as the Rust type it reaches takes it.
pub type DefaultStep = (&'static str, &'static str, bool);

/// How many of a default's checks refuse it, each given as whether it does:
/// one flat list, however many checks there are.
pub const fn refusals(refused: &[bool]) -> usize {
    let (mut count, mut i) = (0, 0);
    while i < refused.len() {
        count += refused[i] as usize;
        i += 1;
    }
    count
}

/// The index of the Rust type to follow into member `key` of an object in a
/// parameter's default, `T` being the type that receives the object with
/// `Option` and `Box` removed: the field's index for a struct with
/// `#[derive(WireShape)]` (or [`NO_INDEX`] when it has no such field), and
/// [`MAP_MEMBER`] for a map, whose member is its value type.
pub const fn member_index<T: WireType + ?Sized>(key: &str) -> usize {
    if T::KIND.is(Kind::Map) {
        MAP_MEMBER
    } else {
        field_index::<T>(key)
    }
}

/// Check that each integer of a parameter's default fits `T`, the Rust type
/// that receives it. `values` is `(the value's text, the value, where in the
/// default)`; `site.suffix` is unused. Only a value the wire carries as an
/// integer is listed: the wire's own check of the default refuses any other.
///
/// The same call checks a default in an ordinary build, where the compiler
/// evaluates it and a disagreement stops the build, and in an export, where
/// it runs before the file is written and a disagreement refuses the export;
/// either way it is given the default the Rust code states and the types the
/// Rust code names, so the two builds apply one rule.
pub const fn default_integers<T: WireType + ?Sized>(
    site: &Site,
    values: &[(&str, i64, &[DefaultStep])],
) -> Verdict {
    let Numeric::Integer { rust, min, max } = T::NUMERIC else {
        return Ok(());
    };
    let mut i = 0;
    while i < values.len() {
        let (text, value, at) = values[i];
        if value < min || value > max {
            let msg = default_start(site, text, at)
                .push(" does not fit `")
                .push(rust)
                .push("`, which holds ")
                .int(min)
                .push(" to ")
                .int(max);
            return Err(default_end(msg, site));
        }
        i += 1;
    }
    Ok(())
}

/// Check that no number of a parameter's default that is not an integer
/// token (`1.0`, `1e2`, `3.5`, `1e39`: a value of a float, written any way
/// JSON or Rust writes one) sits where `T`, the Rust type that receives it,
/// is an integer type: the wire carries an integer as digits alone
/// (`wire/wire-v2.md`), so a call that leaves the argument out could not be
/// given it. `values` is `(the value's text, where in the default)`.
pub const fn default_not_integers<T: WireType + ?Sized>(
    site: &Site,
    values: &[(&str, &[DefaultStep])],
) -> Verdict {
    let Numeric::Integer { rust, .. } = T::NUMERIC else {
        return Ok(());
    };
    if values.is_empty() {
        return Ok(());
    }
    let (text, at) = values[0];
    Err(default_start(site, text, at)
        .push(" is not an integer token (digits alone, with no fraction and no exponent), and the number there in ")
        .push(site.slot)
        .push(" is ")
        .push(article(rust))
        .push(rust)
        .push("`, which holds an integer, so a call that leaves the argument out could not be given the default"))
}

/// What a default of negative zero is told, in an ordinary build and in an
/// export.
pub const NEGATIVE_ZERO: &str = " is negative zero, which a description cannot state (it writes zero as 0), so a call that leaves the argument out would be given -0.0 where the file states 0";

/// Check that each number of a parameter's default is held exactly by `T`, the
/// Rust type that receives it: an `f32` holds fewer values than the wire's
/// numbers, and neither `f32` nor `f64` may default to negative zero, which a
/// description cannot state. `values` is as for [`default_integers`], and
/// lists every number of the default.
pub const fn default_numbers<T: WireType + ?Sized>(
    site: &Site,
    values: &[(&str, f64, &[DefaultStep])],
) -> Verdict {
    let Numeric::Float { rust, single } = T::NUMERIC else {
        return Ok(());
    };
    let mut i = 0;
    while i < values.len() {
        let (text, value, at) = values[i];
        if value == 0.0 && value.is_sign_negative() {
            return Err(default_start(site, text, at).push(NEGATIVE_ZERO));
        }
        let narrowed = value as f32;
        if single && (!narrowed.is_finite() || narrowed as f64 != value) {
            let msg = default_start(site, text, at)
                .push(" is not a value of `")
                .push(rust)
                .push(if narrowed.is_finite() {
                    "`: it would be rounded"
                } else {
                    "`: it is out of its range"
                });
            return Err(default_end(msg, site));
        }
        i += 1;
    }
    Ok(())
}

/// Check that an integer token of a parameter's default beyond ±(2^53 − 1)
/// does not sit where `T`, the Rust type that receives it, is an integer type:
/// no integer on the wire is that large, while a float holds it as a number.
/// `values` is `(the value's text, where in the default)`.
pub const fn default_beyond<T: WireType + ?Sized>(
    site: &Site,
    values: &[(&str, &[DefaultStep])],
) -> Verdict {
    let Numeric::Integer { rust, .. } = T::NUMERIC else {
        return Ok(());
    };
    if values.is_empty() {
        return Ok(());
    }
    let (text, at) = values[0];
    Err(default_start(site, text, at)
        .push(" is outside ±(2^53 - 1), the range of the wire's integers, and `")
        .push(rust)
        .push("` (the Rust type there in ")
        .push(site.slot)
        .push(") holds an integer, so a call that leaves the argument out could not be given the default; a float holds it, as a number"))
}

/// Check that a number literal with a suffix (`5u8`, `2.5f32`), as a default
/// written in Rust states it, is of `T`, the Rust type that receives it: Rust
/// reads the literal as a value of the suffix's type, and of no other. `bare`
/// is the literal with no suffix; it is advised where `advise` says this is
/// the one check that refuses the default, so the value fits the type and
/// the literal with no suffix is the whole correction.
pub const fn default_suffix<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    suffix: &str,
    bare: &str,
    at: &[DefaultStep],
    advise: bool,
) -> Verdict {
    let rust = match T::NUMERIC {
        Numeric::Integer { rust, .. } | Numeric::Float { rust, .. } => rust,
        Numeric::Other => return Ok(()),
    };
    if text_eq(rust, suffix) {
        return Ok(());
    }
    let msg = written_start(site, written, at)
        .push(", ")
        .push(article(suffix))
        .push(suffix)
        .push("` literal, and the number there in ")
        .push(site.slot)
        .push(" is ")
        .push(article(rust))
        .push(rust)
        .push("`");
    if !advise {
        return Err(msg);
    }
    Err(msg.push("; write `").push(bare).push("`"))
}

/// "a `" or "an `", before a Rust number type's name.
const fn article(name: &str) -> &'static str {
    let b = name.as_bytes();
    if !b.is_empty() && b[0] == b'i' {
        "an `"
    } else {
        "a `"
    }
}

/// What a value of `T` is, for a message that says what a type takes.
const fn takes<T: WireType + ?Sized>(msg: Msg) -> Msg {
    match T::KIND {
        Kind::Boolean => msg.push("`true` or `false`"),
        Kind::Integer => msg.push("an integer"),
        Kind::Number => msg.push("a number"),
        Kind::String => msg.push("a string"),
        Kind::Bytes => msg.push("bytes"),
        Kind::List => msg.push("a list"),
        Kind::Map => msg.push("a map"),
        Kind::Named => match T::FORM {
            Form::Enum(_) => msg.push("a value of the enum `").push(T::RUST_NAME).push("`"),
            _ => msg.push("a value of the struct `").push(T::RUST_NAME).push("`"),
        },
        Kind::Absent => msg,
    }
}

/// Check that a negated integer literal of a default written in Rust (`-1`,
/// `-0`) is not received by an unsigned type, which Rust does not negate.
/// `unsigned` is the literal with no `-`, advised where `advise` says this is
/// the one check that refuses the default (`-0`, whose value `0` fits).
pub const fn default_negated<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    unsigned: &str,
    at: &[DefaultStep],
    advise: bool,
) -> Verdict {
    let Numeric::Integer { rust, min, .. } = T::NUMERIC else {
        return Ok(());
    };
    if min < 0 {
        return Ok(());
    }
    let msg = written_start(site, written, at)
        .push(", a negated integer, and the number there in ")
        .push(site.slot)
        .push(" is ")
        .push(article(rust))
        .push(rust)
        .push("`, which is unsigned");
    if !advise {
        return Err(msg);
    }
    Err(msg.push("; write `").push(unsigned).push("`"))
}

/// Check that a string form of a default written in Rust (`"x"`,
/// `String::from("x")`, `"x".into()`) is received by a string: an enum value
/// and bytes are no strings in Rust. `text` is the string and `json` the
/// same as JSON: where it is a value of an enum, the whole default, and
/// `advise` says this is the one check that refuses it, the JSON form is
/// advised.
pub const fn default_text<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    text: &str,
    json: &str,
    at: &[DefaultStep],
    advise: bool,
) -> Verdict {
    if T::KIND.is(Kind::String) || T::KIND.is(Kind::Absent) {
        return Ok(());
    }
    let msg = takes::<T>(
        written_start(site, written, at)
            .push(", a string, and the Rust type there in ")
            .push(site.slot)
            .push(" takes "),
    )
    .push(", not a string");
    let mut value = false;
    if let Form::Enum(variants) = T::FORM {
        let mut i = 0;
        while i < variants.len() {
            if text_eq(variants[i].wire, text) {
                value = true;
            }
            i += 1;
        }
    }
    // The JSON form writes a whole default: it is advised for the whole of
    // one, not for a place inside a list.
    if !value || !at.is_empty() || !advise {
        return Err(msg);
    }
    Err(msg
        .push("; write the value in the JSON form, `#[default(json = \"")
        .escaped(json)
        .push("\")]`"))
}

/// Check that `HashMap::new()` or `BTreeMap::new()` in a default written in
/// Rust is received by a map. Where it is a struct with no required field,
/// whose value `{}` is, the whole default, and `advise` says this is the one
/// check that refuses it, the JSON form is advised.
pub const fn default_map<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    at: &[DefaultStep],
    advise: bool,
) -> Verdict {
    if T::KIND.is(Kind::Map) || T::KIND.is(Kind::Absent) {
        return Ok(());
    }
    let msg = takes::<T>(
        written_start(site, written, at)
            .push(", an empty map, and the Rust type there in ")
            .push(site.slot)
            .push(" takes "),
    )
    .push(", not a map");
    let Form::Struct(fields) = T::FORM else {
        return Err(msg);
    };
    if !at.is_empty() || !advise {
        return Err(msg);
    }
    let mut i = 0;
    while i < fields.len() {
        if fields[i].required {
            return Err(msg);
        }
        i += 1;
    }
    Err(msg.push("; write the value in the JSON form, `#[default(json = \"{}\")]`"))
}

/// The number of `Option`s of `T`, `Box` seen through.
const fn options<T: WireType + ?Sized>() -> usize {
    if T::NULLABLE_TWICE {
        2
    } else if T::NULLABLE {
        1
    } else {
        0
    }
}

/// Whether a value of kind `value`, as a default written in Rust reads it,
/// is of the kind `T` takes: an integer token or another number for a
/// number, a list for a list, and so on. The checks before this one have
/// held the value's numbers and claims against `T`; this is what is left of
/// it being a value of `T`.
const fn kind_fits<T: WireType + ?Sized>(value: Kind) -> bool {
    match value {
        Kind::Integer | Kind::Number => T::KIND.is(Kind::Integer) || T::KIND.is(Kind::Number),
        other => T::KIND.is(other),
    }
}

/// Check that a value of a default written in Rust, other than `None`, is
/// written under exactly as many `Some`s as `T`, the Rust type that receives
/// it, has `Option`s: Rust reads `5` as no `Option<i64>`, `Some(1)` as no
/// `i64`, and `Some(Some(1))` as neither. `inner` is the value without its
/// `Some`s and `kind` its kind, for the advice: the value under the type's
/// number of `Some`s is advised only where it is of the kind the type takes,
/// the checks before this one having held the rest of it against the type.
///
/// A value under the type's number of `Some`s whose kind is not the type's
/// (a list where a map belongs) is refused here too. `advise` is whether the
/// advice may be given: the macro passes whether this is the one check that
/// refuses the default, so the spelling advised is the whole correction.
pub const fn default_options<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    inner: &str,
    kind: Kind,
    depth: usize,
    at: &[DefaultStep],
    advise: bool,
) -> Verdict {
    let levels = options::<T>();
    if T::KIND.is(Kind::Absent) {
        return Ok(());
    }
    if depth == levels {
        if kind_fits::<T>(kind) {
            return Ok(());
        }
        let msg = written_start(site, written, at)
            .push(", ")
            .push(match kind {
                Kind::Boolean => "a boolean",
                Kind::Integer | Kind::Number => "a number",
                Kind::String => "a string",
                Kind::Bytes => "bytes",
                Kind::List => "a list",
                _ => "a map",
            })
            .push(", and the Rust type there in ")
            .push(site.slot)
            .push(" takes ");
        return Err(takes::<T>(msg));
    }
    let mut msg = written_start(site, written, at).push(match depth {
        0 => ", with no `Some`",
        1 => ", under one `Some`",
        _ => ", under more than one `Some`",
    });
    msg = msg
        .push(", and the Rust type there in ")
        .push(site.slot)
        .push(match levels {
            0 => " is no `Option`",
            1 => " is an `Option`",
            _ => " is an `Option` of an `Option`",
        });
    if !kind_fits::<T>(kind) || !advise {
        return Err(takes::<T>(msg.push(": it takes ")));
    }
    msg = msg.push("; write `");
    let mut i = 0;
    while i < levels {
        msg = msg.push("Some(");
        i += 1;
    }
    msg = msg.push(inner);
    let mut i = 0;
    while i < levels {
        msg = msg.push(")");
        i += 1;
    }
    Err(msg.push("`"))
}

/// Check a byte string (`b"…"`) of a default written in Rust at a type the
/// build cannot see into, such as an alias or a type named `Bytes`: at a
/// type that is bytes, the whole default, under `Some` or an element of a
/// list, it is its bytes (`json`, their base64, is the value the build read,
/// compared with the file's where the file states bytes, and recorded by an
/// export); anywhere else it is no value. `advise` is unused: no spelling is
/// advised.
pub const fn default_byte_string<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    json: &str,
    at: &[DefaultStep],
    advise: bool,
) -> Verdict {
    let _ = (json, advise);
    if T::KIND.is(Kind::Absent) || T::KIND.is(Kind::Bytes) {
        return Ok(());
    }
    let msg = written_start(site, written, at).push(", a byte string");
    Err(takes::<T>(
        msg.push(", which is a default for bytes, and the Rust type there in ")
            .push(site.slot)
            .push(" is not bytes: it takes "),
    ))
}

/// Check that a list form read as bytes because the type at its place is
/// written `Bytes` (`vec![72, 105]`) is received by bytes: the name may be
/// the author's own type. Where the whole default is the empty list
/// (`Vec::new()`) at a type that takes a list, the JSON form `[]` is advised,
/// a value of any list; `list` is the form read as a list.
pub const fn default_named_bytes<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    list: &str,
    at: &[DefaultStep],
) -> Verdict {
    if T::KIND.is(Kind::Bytes) || T::KIND.is(Kind::Absent) {
        return Ok(());
    }
    let msg = takes::<T>(
        written_start(site, written, at)
            .push(", read as bytes, as the type there is named `Bytes`, and the Rust type there in ")
            .push(site.slot)
            .push(" is not bytes: it takes "),
    );
    if !at.is_empty() || !T::KIND.is(Kind::List) || !text_eq(list, "[]") {
        return Err(msg);
    }
    Err(msg.push("; write the value in the JSON form, `#[default(json = \"[]\")]`"))
}

/// Check a list form at a type written `Bytes` one of whose values is no
/// byte (`vec![300, 2]`, `vec![5u16]`): where the type is bytes, the list is
/// read as bytes, and refused for that byte, told as at a type written as
/// bytes (`told`: which byte, its value, how it is written). `advised` is the
/// same with the byte that corrects it, where one byte does and the list is
/// the whole default, given only where `advise` holds; empty where no byte
/// is advised. Where the type is not bytes, the list is read as a list, by
/// the other reading, and this check takes it.
pub const fn default_not_bytes<T: WireType + ?Sized>(
    site: &Site,
    told: &str,
    advised: &str,
    at: &[DefaultStep],
    advise: bool,
) -> Verdict {
    let _ = at;
    if !T::KIND.is(Kind::Bytes) {
        return Ok(());
    }
    let text = if advise && !advised.is_empty() { advised } else { told };
    Err(Msg::start(site).push(": ").push(text))
}

/// Check that `None`, in a default written in Rust, is received by an
/// `Option`.
pub const fn default_none<T: WireType + ?Sized>(
    site: &Site,
    written: &str,
    at: &[DefaultStep],
) -> Verdict {
    if T::NULLABLE || T::KIND.is(Kind::Absent) {
        return Ok(());
    }
    Err(takes::<T>(
        written_start(site, written, at)
            .push(", and the Rust type there in ")
            .push(site.slot)
            .push(" is no `Option`: it takes "),
    ))
}

/// `<file>: <place> has a default written <written> (at <where>)`.
const fn written_start(site: &Site, written: &str, at: &[DefaultStep]) -> Msg {
    let mut msg = Msg::start(site)
        .push(" has a default written `")
        .push(written)
        .push("`");
    if at.is_empty() {
        return msg;
    }
    msg = msg.push(" (at `");
    let mut i = 0;
    while i < at.len() {
        let (member, field, map) = at[i];
        msg = msg.push(if map { member } else { field });
        i += 1;
    }
    msg.push("`)")
}

/// `<file>: <place> has a default whose value <text> (at <where>)`.
const fn default_start(site: &Site, text: &str, at: &[DefaultStep]) -> Msg {
    let mut msg = Msg::start(site)
        .push(" has a default whose value ")
        .push(text);
    if at.is_empty() {
        return msg;
    }
    msg = msg.push(" (at `");
    let mut i = 0;
    while i < at.len() {
        let (member, field, map) = at[i];
        msg = msg.push(if map { member } else { field });
        i += 1;
    }
    msg.push("`)")
}

/// The end of a default's message: the Rust place, and what follows.
const fn default_end(msg: Msg, site: &Site) -> Msg {
    msg.push(" (the Rust type there in ")
        .push(site.slot)
        .push("), so a call that leaves the argument out could not be given the default")
}

/// The index of the field of `T` with wire name `wire`, or [`NO_INDEX`].
pub const fn field_index<T: WireType + ?Sized>(wire: &str) -> usize {
    if let Form::Struct(fields) = T::FORM {
        let mut i = 0;
        while i < fields.len() {
            if text_eq(fields[i].wire, wire) {
                return i;
            }
            i += 1;
        }
    }
    NO_INDEX
}

/// The index of `E`'s declared error `wire` when its variant has a `details`
/// field, or [`NO_INDEX`]. A variant without one reaches no details type, so
/// the walk of the description's details stops at once: [`errors`] has
/// already reported that the two disagree.
pub const fn error_index<E: DeclaredErrors + ?Sized>(wire: &str) -> usize {
    let errors = E::ERRORS;
    let mut i = 0;
    while i < errors.len() {
        if text_eq(errors[i].wire, wire) {
            return if errors[i].details { i } else { NO_INDEX };
        }
        i += 1;
    }
    NO_INDEX
}

/// String equality usable in a constant.
pub const fn text_eq(a: &str, b: &str) -> bool {
    let (a, b) = (a.as_bytes(), b.as_bytes());
    if a.len() != b.len() {
        return false;
    }
    let mut i = 0;
    while i < a.len() {
        if a[i] != b[i] {
            return false;
        }
        i += 1;
    }
    true
}

const MSG_CAPACITY: usize = 1024;

/// A message built in a constant.
pub struct Msg {
    buf: [u8; MSG_CAPACITY],
    len: usize,
}

impl Msg {
    const fn new() -> Self {
        Msg {
            buf: [0; MSG_CAPACITY],
            len: 0,
        }
    }

    /// `<file>: <place in the description>`.
    const fn start(site: &Site) -> Self {
        Msg::new().push(site.file).push(": ").push(site.at)
    }

    const fn push(mut self, text: &str) -> Self {
        let bytes = text.as_bytes();
        let mut i = 0;
        while i < bytes.len() && self.len < MSG_CAPACITY {
            self.buf[self.len] = bytes[i];
            self.len += 1;
            i += 1;
        }
        // Past the capacity the message is cut at a character boundary.
        if i < bytes.len() {
            while i > 0 && (bytes[i] & 0xC0) == 0x80 {
                self.len -= 1;
                i -= 1;
            }
        }
        self
    }

    /// `text` as the inside of a Rust string literal: `"` and `\` escaped.
    const fn escaped(mut self, text: &str) -> Self {
        let bytes = text.as_bytes();
        let mut i = 0;
        while i < bytes.len() {
            if bytes[i] == b'"' {
                self = self.push("\\\"");
                i += 1;
                continue;
            }
            if bytes[i] == b'\\' {
                self = self.push("\\\\");
                i += 1;
                continue;
            }
            // A whole character, so the message stays UTF-8.
            let mut end = i + 1;
            while end < bytes.len() && (bytes[end] & 0xC0) == 0x80 {
                end += 1;
            }
            let (_, rest) = bytes.split_at(i);
            let (chunk, _) = rest.split_at(end - i);
            if let Ok(s) = core::str::from_utf8(chunk) {
                self = self.push(s);
            }
            i = end;
        }
        self
    }

    /// An integer, in decimal.
    const fn int(self, value: i64) -> Self {
        let mut digits = [0u8; 20];
        let mut n = value.unsigned_abs();
        let mut len = 0;
        loop {
            digits[len] = b'0' + (n % 10) as u8;
            len += 1;
            n /= 10;
            if n == 0 {
                break;
            }
        }
        let mut msg = if value < 0 { self.push("-") } else { self };
        while len > 0 {
            len -= 1;
            if msg.len < MSG_CAPACITY {
                msg.buf[msg.len] = digits[len];
                msg.len += 1;
            }
        }
        msg
    }

    /// The Rust place of the value at `site`, in backticks.
    const fn rust<P: WireType + ?Sized>(self, site: &Site) -> Self {
        if site.field.is_empty() {
            let msg = self.push(site.slot);
            if site.suffix.is_empty() {
                msg
            } else {
                msg.push(" (at `").push(site.suffix).push("`)")
            }
        } else {
            self.push("`")
                .push(P::RUST_NAME)
                .push(".")
                .push(rust_field::<P>(site.field))
                .push(site.suffix)
                .push("`")
        }
    }

    /// What `T` is, as the message says it.
    const fn actual<T: WireType + ?Sized>(self) -> Self {
        let msg = self.push(if T::NULLABLE { "nullable " } else { "" });
        if T::KIND.is(Kind::Named) {
            msg.push("`").push(T::RUST_NAME).push("`")
        } else {
            msg.push(T::KIND.name())
        }
    }

    /// The message's text.
    pub const fn as_str(&self) -> &str {
        match core::str::from_utf8(self.buf.split_at(self.len).0) {
            Ok(text) => text,
            Err(_) => "the description does not match the Rust types",
        }
    }
}

/// The Rust name of `P`'s field with wire name `wire`.
const fn rust_field<P: WireType + ?Sized>(wire: &str) -> &'static str {
    if let Form::Struct(fields) = P::FORM {
        let mut i = 0;
        while i < fields.len() {
            if text_eq(fields[i].wire, wire) {
                return fields[i].rust;
            }
            i += 1;
        }
    }
    "?"
}
