//! Every fragment of every message the checks of a description, of a
//! default, of the derives and of a wagon's signature can give is registered
//! here, with what it does: it states facts,
//! or it advises one spelling in one recognizable form.
//!
//! The fragments are read from the sources themselves: every string literal
//! with a space and a letter in it, outside attributes (documentation
//! included) and test code, of the files below. A fragment that is not
//! registered, or a registered one no source holds any more, fails the test;
//! so does a fragment registered as facts that tells the author to do
//! something, and an advice that names no spelling in backticks.

use std::path::Path;

use proc_macro2::{Delimiter, TokenStream, TokenTree};

/// What a fragment does.
#[derive(Clone, Copy, Debug, PartialEq)]
enum Says {
    /// States facts: what is written, where, and what the type there takes.
    Facts,
    /// Advises a default: the text in backticks after "write `" replaces
    /// the text the message says was written (after "has a default written
    /// `" or " is written `"), or the whole default where it says none.
    /// `default_spellings.rs` takes it out of each refusal that carries it,
    /// and builds and calls the wagon with it in place.
    Default,
    /// Advises the JSON form: the attribute in backticks,
    /// "`#[default(json = \"…\")]`", replaces the whole attribute;
    /// `default_spellings.rs` builds and calls it the same way.
    Json,
    /// Advises a declaration: the text in backticks after "write `" is the
    /// type, the variant or the attribute argument the message names, as
    /// the compile-fail case of the message shows.
    Declaration,
    /// The rest of the spelling a `Declaration` fragment before it starts.
    Tail,
    /// Advises how to write a description: the example's call after "calls",
    /// and the command in backticks after "run `", which
    /// `interface_export.rs` and the scenario of an author's crate run.
    Command,
    /// Names the description formatters, each command in backticks as the
    /// repository's own documents spell it (`conformance/describe/main.go`,
    /// `rpc/python/README.md`).
    Formatters,
}

use Says::{Command, Declaration, Default, Facts, Formatters, Json, Tail};

/// The formatter commands a `Formatters` fragment names.
const FORMATTER_COMMANDS: [&str; 2] = [
    "`describe format --write <file>`",
    "`python -m caravan_rpc.describe format --write <file>`",
];

/// What a `Formatters` fragment says of the files a formatter rewrites and
/// the ones it refuses.
const FORMATTER_SCOPE: &str = "a file whose only faults are of the byte form into the accepted form, as it is, keeping all it states, its version included, and refuses a file with any other fault, naming it";

/// The files, from this crate's directory, and the name the registry uses.
const FILES: [(&str, &str); 8] = [
    ("src/defaults.rs", "defaults"),
    ("src/check.rs", "check"),
    ("src/shape.rs", "shape"),
    ("src/wagon_error.rs", "wagon_error"),
    ("src/anchor.rs", "anchor"),
    ("src/expand.rs", "expand"),
    ("../caravan-rpc/src/interface/check.rs", "interface/check"),
    ("../caravan-rpc/src/interface/model.rs", "interface/model"),
];

/// Words that tell an author to do something: a fragment that states facts
/// holds none of them.
const DIRECTIVES: [&str; 8] = [
    "write", "use", "remove", "without", "instead", "change", "try", "or with",
];

/// Every fragment, by file.
const REGISTRY: &[(&str, &str, Says)] = &[
    ("defaults", "#[default(json = ...)] is not valid JSON for the wire: {e}", Facts),
    ("defaults", "#[default(json = ...)] takes a string literal holding JSON", Facts),
    ("defaults", "#[default(json = {:?})]", Facts),
    ("defaults", "`Some(None)` is not a default: the wire cannot tell it from `None`", Facts),
    ("defaults", "`vec!` is accepted as a list of the forms below, `vec![a, b]`; `vec![x; n]` is not", Facts),
    ("defaults", "`{written}` has the suffix `{suffix}`, which is no Rust number type", Facts),
    ("defaults", "`{written}` is a float literal with an integer suffix, which is no Rust number", Facts),
    ("defaults", "`{written}` is beyond the range of a double (about ±1.8e308), so no number on the wire, of any type, holds it", Facts),
    ("defaults", "`{}` is not a form this check can read; the forms read are {FORMS}", Facts),
    ("defaults", "`{}`: only a number literal can be negated (`-3`, `-0.5`)", Facts),
    ("defaults", "a byte string is a default for bytes (`Vec<u8>`, `&[u8]`, `caravan_rpc::Bytes`), and the type here is not bytes", Facts),
    ("defaults", "a control character in a string, which JSON escapes", Facts),
    ("defaults", "a second reading", Facts),
    ("defaults", "a literal (`3`, `-3`, `0.5`, `true`, `\"x\"`), `None`, `Some(<form>)`, `\"x\".to_string()`, `\"x\".to_owned()`, `\"x\".into()`, `String::from(\"x\")`, `String::new()`, `Vec::new()`, `HashMap::new()`, `BTreeMap::new()`, `vec![<form>, ...]`, an array `[<form>, ...]` or `&[<form>, ...]`, `b\"...\"` for bytes, or `#[default(json = \"<JSON>\")]` for any other value (a struct, an enum value, a map, bytes)", Facts),
    ("defaults", "a lone surrogate", Facts),
    ("defaults", "an unknown escape", Facts),
    ("defaults", "expected #[default = <expr>] or #[default(json = \"<JSON>\")]", Facts),
    ("defaults", "expected `,` or `]`", Facts),
    ("defaults", "expected `,` or `}`", Facts),
    ("defaults", "expected `:`", Facts),
    ("defaults", "expected a JSON value", Facts),
    ("defaults", "expected a digit", Facts),
    ("defaults", "expected a digit after `.`", Facts),
    ("defaults", "expected a digit in the exponent", Facts),
    ("defaults", "expected a member name", Facts),
    ("defaults", "expected four hexadecimal digits", Facts),
    ("defaults", "invalid JSON: {e}", Facts),
    ("defaults", "nesting deeper than 100 levels", Facts),
    ("defaults", "not a character", Facts),
    ("defaults", "not a number", Facts),
    ("defaults", "text after the JSON value", Facts),
    ("defaults", "the byte at `{at}` is `None`, and a byte is a `u8`, which is no `Option`", Facts),
    ("defaults", "the byte at `{at}` is written `{written}`, a negated integer, and a byte is a `u8`, which is unsigned", Facts),
    ("defaults", "the byte at `{at}` is written `{written}`, under `Some`, and a byte is a `u8`, which is no `Option`", Facts),
    ("defaults", "the byte at `{at}` is written `{written}`, {} literal, and a byte is a `u8`", Facts),
    ("defaults", "the byte at `{at}` is {is}, written `{written}`, and a byte is a `u8`, an integer from 0 to 255", Facts),
    ("defaults", "the byte string `{}` has the suffix `{}`, and a byte string takes none", Facts),
    ("defaults", "the default nests lists more than {} levels deep, and a described wagon binds a type at most {} levels deep", Facts),
    ("defaults", "the default of parameter `{}` cannot be written to a description: {}", Facts),
    ("defaults", "the integer {text} is beyond the range of a double (about ±1.8e308), so no number on the wire, of any type, holds it", Facts),
    ("defaults", "the member {key:?} is repeated", Facts),
    ("defaults", "the number {spelled} is beyond the range of a double (about ±1.8e308), so no number on the wire, of any type, holds it", Facts),
    ("defaults", "the string literal {:?} has the suffix `{}`, and a string literal takes none", Facts),
    ("defaults", "the text ends before a value", Facts),
    ("defaults", "the text ends inside a string", Facts),
    ("defaults", "the text of a default is JSON", Facts),
    ("defaults", "this literal is not a default form; the forms read are {FORMS}", Facts),
    ("defaults", "{file}: {at} has the default {} in the file, but parameter `{}` defaults to {} in Rust ({})", Facts),
    ("defaults", "{file}: {at}: the default of parameter `{}` cannot be compared with the description: {}", Facts),
    ("defaults", "{file}: {at}: the default of parameter `{}` is not a value of the parameter's type: {why}", Facts),
    ("defaults", "{told}; write `{byte}`", Default),
    ("defaults", "{what} at byte {}", Facts),
    ("defaults", "{} `{name}`", Facts),
    ("check", " (back to $defs.{})", Facts),
    ("check", ", then ", Facts),
    ("check", "a group's fields lead to groups counted before it", Facts),
    ("check", "every struct a start enters is counted", Facts),
    ("check", "field `{field}{suffix}` of `{{P}}`", Facts),
    ("check", "leaf kinds return above", Facts),
    ("check", "method `{method}`, parameter `{param}`", Facts),
    ("check", "method `{method}`, result", Facts),
    ("check", "parameter `{}` of `{}`", Facts),
    ("check", "the details of `{err_text}` for {name}", Facts),
    ("check", "the path through {}", Facts),
    ("check", "the recursive types {} hold too many paths to count one by one, and by a bound on them, a path from here may nest {most} levels, counting each list, map and nullable level and each struct it enters, where Rust typed bindings support at most {MAX_DEPTH}; the description is valid, but this SDK cannot show that it is within its limit", Facts),
    ("check", "the result of `{}`", Facts),
    ("check", "the type", Facts),
    ("check", "this is not the Rust type $defs.{} is bound to", Facts),
    ("check", "v is on the stack", Facts),
    ("check", "write `caravan_rpc::Bytes` there; a `Vec<u8>` is bytes on the wire only as a parameter's or a result's type itself, or inside `Option`, `Vec`, `HashMap` and `BTreeMap` written in the signature", Declaration),
    ("check", "{file}: $defs has no entry {name:?}", Facts),
    ("check", "{file}: method `{}` (wire name {:?}) is not described", Facts),
    ("check", "{file}: methods.{} has a result, but `{}` returns ()", Facts),
    ("check", "{file}: methods.{} has {} parameters, but `{}` has {}", Facts),
    ("check", "{file}: methods.{} is described, but this trait has no method with that wire name", Facts),
    ("check", "{file}: methods.{} returns nothing, but `{}` returns a value", Facts),
    ("check", "{file}: methods.{}.params[{i}] is {:?}, but parameter {} of `{}` has the wire name {:?}", Facts),
    ("check", "{file}: the file describes the interface {:?}, and this trait's interface name is {:?}; with `name = {:?}` in its `#[wagon(...)]`, this trait is that interface; its methods and parameters agree with the file's, and the Rust types they name are compared with the file's by the checks this build makes beside this error", Facts),
    ("check", "{file}: the file describes the interface {:?}, and this trait's interface name is {:?}; the two differ in more than the name, as the other errors here state", Facts),
    ("check", "{file}: {at} has a default, but parameter `{}` has no #[default = ...]", Facts),
    ("check", "{file}: {at} has no default, but parameter `{}` has #[default = ...]", Facts),
    ("check", "{file}: {}: {}", Facts),
    ("check", "{slot} (at `{suffix}`)", Facts),
    ("check", "{what} nests {found} levels, counting each list, map and nullable level and each struct it enters, and Rust typed bindings support at most {MAX_DEPTH} along one path; the description is valid, but deeper than this SDK supports", Facts),
    ("check", "{} and {} more", Facts),
    ("check", "{} more fields", Facts),
    ("check", "{}: {} refers to $defs.{}, but {} is `{{Self}}`, not `{{T}}`, the Rust type $defs.{} is bound to", Facts),
    ("interface/check", " (at `", Facts),
    ("interface/check", " (the Rust type there in ", Facts),
    ("interface/check", " does not fit `", Facts),
    ("interface/check", " has a default whose value ", Facts),
    ("interface/check", " has a default written `", Facts),
    ("interface/check", " holds a `Vec<u8>` (itself, or inside an Option, a Box, a list or a map, or through a type alias), which Serde writes as a list of integers, not as bytes; ", Facts),
    ("interface/check", " is ", Facts),
    ("interface/check", " is a struct, but `", Facts),
    ("interface/check", " is an Option", Facts),
    ("interface/check", " is an Option inside an Option, which the wire cannot tell apart", Facts),
    ("interface/check", " is an `Option`", Facts),
    ("interface/check", " is an `Option` of an `Option`", Facts),
    ("interface/check", " is an enum, but `", Facts),
    ("interface/check", " is declared with details, but `", Facts),
    ("interface/check", " is declared with no details, but `", Facts),
    ("interface/check", " is described, but `", Facts),
    ("interface/check", " is negative zero, which a description cannot state (it writes zero as 0), so a call that leaves the argument out would be given -0.0 where the file states 0", Facts),
    ("interface/check", " is never null, but ", Facts),
    ("interface/check", " is no `Option`", Facts),
    ("interface/check", " is no `Option`: it takes ", Facts),
    ("interface/check", " is not a value of `", Facts),
    ("interface/check", " is not an Option", Facts),
    ("interface/check", " is not an integer token (digits alone, with no fraction and no exponent), and the number there in ", Facts),
    ("interface/check", " is not bytes: it takes ", Facts),
    ("interface/check", " is outside ±(2^53 - 1), the range of the wire's integers, and `", Facts),
    ("interface/check", " lists \"", Facts),
    ("interface/check", " may be absent, but `", Facts),
    ("interface/check", " may be null once, but ", Facts),
    ("interface/check", " may be null, but ", Facts),
    ("interface/check", " must be present, but `", Facts),
    ("interface/check", " refers to $defs.", Facts),
    ("interface/check", " takes ", Facts),
    ("interface/check", " to ", Facts),
    ("interface/check", " { message: String }`", Tail),
    ("interface/check", "\") is not described in $defs.", Facts),
    ("interface/check", "\") is not listed in $defs.", Facts),
    ("interface/check", "\") is not listed in methods.", Facts),
    ("interface/check", "\", but `", Facts),
    ("interface/check", ") holds an integer, so a call that leaves the argument out could not be given the default; a float holds it, as a number", Facts),
    ("interface/check", "), so a call that leaves the argument out could not be given the default", Facts),
    ("interface/check", ", a byte string", Facts),
    ("interface/check", ", a negated integer, and the number there in ", Facts),
    ("interface/check", ", a string, and the Rust type there in ", Facts),
    ("interface/check", ", an empty map, and the Rust type there in ", Facts),
    ("interface/check", ", and the Rust type there in ", Facts),
    ("interface/check", ", but ", Facts),
    ("interface/check", ", not a map", Facts),
    ("interface/check", ", not a string", Facts),
    ("interface/check", ", under more than one `Some`", Facts),
    ("interface/check", ", under one `Some`", Facts),
    ("interface/check", ", which is a default for bytes, and the Rust type there in ", Facts),
    ("interface/check", ", with no `Some`", Facts),
    ("interface/check", ".errors lists \"", Facts),
    ("interface/check", ": $defs.", Facts),
    ("interface/check", ": errors.", Facts),
    ("interface/check", ": it takes ", Facts),
    ("interface/check", ": methods.", Facts),
    ("interface/check", "; write `", Default),
    ("interface/check", ", read as bytes, as the type there is named `Bytes`, and the Rust type there in ", Facts),
    ("interface/check", "; write the value in the JSON form, `#[default(json = \"[]\")]`", Json),
    ("interface/check", "; write the value in the JSON form, `#[default(json = \"", Json),
    ("interface/check", "; write the value in the JSON form, `#[default(json = \"{}\")]`", Json),
    ("interface/check", "` (error name \"", Facts),
    ("interface/check", "` (the Rust type there in ", Facts),
    ("interface/check", "` (wire name \"", Facts),
    ("interface/check", "` has a `details` field; write `", Declaration),
    ("interface/check", "` has no `details` field", Facts),
    ("interface/check", "` has no field with that wire name", Facts),
    ("interface/check", "` has no variant with that name", Facts),
    ("interface/check", "` has no variant with that wire name", Facts),
    ("interface/check", "` is a struct", Facts),
    ("interface/check", "` is an enum", Facts),
    ("interface/check", "` literal, and the number there in ", Facts),
    ("interface/check", "` may be absent (it has #[serde(default)])", Facts),
    ("interface/check", "` must be present (it has no #[serde(default)])", Facts),
    ("interface/check", "`, which holds ", Facts),
    ("interface/check", "`, which holds an integer, so a call that leaves the argument out could not be given the default", Facts),
    ("interface/check", "`, which is unsigned", Facts),
    ("interface/check", "`: it is out of its range", Facts),
    ("interface/check", "`: it would be rounded", Facts),
    ("interface/check", "`true` or `false`", Facts),
    ("interface/check", "a `", Facts),
    ("interface/check", "a boolean", Facts),
    ("interface/check", "a list", Facts),
    ("interface/check", "a map", Facts),
    ("interface/check", "a number", Facts),
    ("interface/check", "a string", Facts),
    ("interface/check", "a value of the enum `", Facts),
    ("interface/check", "a value of the struct `", Facts),
    ("interface/check", "an `", Facts),
    ("interface/check", "an integer", Facts),
    ("interface/check", "nullable ", Facts),
    ("interface/check", "the description does not match the Rust types", Facts),
    ("shape", "WireShape: #[serde(default = \"...\")] is refused: an absent field means null, it has no other default", Facts),
    ("shape", "WireShape: #[serde(default)] on `{rust}` is refused: only an Option<T> field may be absent (absent means null)", Facts),
    ("shape", "WireShape: #[serde(with = ...)] is refused except for the SDK's base64 adapters on a field whose type is written `Vec<u8>` or `Option<Vec<u8>>` (not through a type alias, which the derive cannot see into)", Facts),
    ("shape", "WireShape: #[serde({key}(...))] must give one name for both directions: a description has one name", Facts),
    ("shape", "WireShape: #[serde({key})] on an enum value changes the values on the wire, so it is refused on a type a description names", Facts),
    ("shape", "WireShape: #[serde({other})] changes the value's shape on the wire, so it is refused on a type a description names", Facts),
    ("shape", "WireShape: #[serde({other})] on a field changes or hides it on the wire, so it is refused on a type a description names", Facts),
    ("shape", "WireShape: #[wire(name = ...)] on a type must match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("shape", "WireShape: `{rust}` is Option<Vec<u8>>, which Serde writes as a list of integers; write `#[serde(with = \"caravan_rpc::codec::option_base64_bytes\")]` on it, with that full path, or `Option<caravan_rpc::Bytes>` as its type, to send bytes", Declaration),
    ("shape", "WireShape: `{rust}` is Vec<u8>, which Serde writes as a list of integers; write `#[serde(with = \"caravan_rpc::codec::base64_bytes\")]` on it, with that full path, or `caravan_rpc::Bytes` as its type, to send bytes", Declaration),
    ("shape", "WireShape: a container #[serde(default)] is refused: a field may be absent only where it is an Option<T> with #[serde(default)] of its own (absent means null)", Facts),
    ("shape", "WireShape: a field's wire name is Serde's, given by #[serde(rename = \"...\")]; #[wire(name = ...)] has no meaning on a field", Facts),
    ("shape", "WireShape: a generic type is refused: a description names one concrete type", Facts),
    ("shape", "WireShape: a struct needs named fields: a description's struct is a JSON object", Facts),
    ("shape", "WireShape: a type's name in a description must match ^[A-Z][A-Za-z0-9]*$, and #[wire(name = \"...\")] on the type gives it another", Facts),
    ("shape", "WireShape: a union has no wire shape", Facts),
    ("shape", "WireShape: an enum needs at least one value", Facts),
    ("shape", "WireShape: an enum value is Serde's, given by #[serde(rename = \"...\")]; #[wire(name = ...)] has no meaning on a value", Facts),
    ("shape", "WireShape: an enum's variants must be unit variants: a description's enum is a set of strings", Facts),
    ("shape", "WireShape: field `{rust}` has the wire name {wire:?}, which does not match ^[a-z][a-z0-9_]*$", Facts),
    ("shape", "WireShape: field `{rust}` of `{rust_name}`", Facts),
    ("shape", "WireShape: only #[serde(default, skip_serializing_if = \"Option::is_none\")] on an Option<T> field leaves the wire meaning unchanged", Facts),
    ("shape", "WireShape: skip_serializing_if on `{rust}` is refused: a field left off the wire must be one that may be absent, #[serde(default, skip_serializing_if = \"Option::is_none\")] on an Option<T>", Facts),
    ("shape", "WireShape: two fields have the wire name {wire:?}", Facts),
    ("shape", "WireShape: two variants have the wire value {wire:?}", Facts),
    ("shape", "expected serialize or deserialize", Facts),
    ("shape", "named field", Facts),
    ("shape", "unknown rename_all rule; expected one of {}", Facts),
    ("shape", "write `caravan_rpc::Bytes` there", Declaration),
    ("wagon_error", ", details: {}", Facts),
    ("wagon_error", "WagonError: #[wire(name = \"...\")] goes on a variant, not on a field", Facts),
    ("wagon_error", "WagonError: #[wire(name = \"...\")] goes on a variant, to name the declared error it stands for", Facts),
    ("wagon_error", "WagonError: `{first}` already holds RpcError; an error enum has one catch-all variant", Facts),
    ("wagon_error", "WagonError: `{rust}` is a tuple variant whose field is not written `RpcError`: the catch-all is the one tuple variant whose one field is written `RpcError` or a path ending in `RpcError` (a type alias of it is not seen as one), and a declared error is a variant with named fields, `message: String` and, when the description declares details, `details`", Facts),
    ("wagon_error", "WagonError: `{rust}` is the catch-all: it holds any error code, so it has no error name to give", Facts),
    ("wagon_error", "WagonError: `{rust}`'s message is a String: write `message: String`", Declaration),
    ("wagon_error", "WagonError: a declared error has two fields, `message: String` and, when the description declares details, `details: T`; `{rust}` has `{name}`", Facts),
    ("wagon_error", "WagonError: a method's declared errors are an enum: one variant per declared error, and one catch-all variant holding RpcError, e.g. `Other(RpcError)`", Facts),
    ("wagon_error", "WagonError: an error enum has no type parameters and no lifetimes: its variants hold the provider's message and typed details, owned", Facts),
    ("wagon_error", "WagonError: an error enum has one catch-all variant, where an error code this caller does not know, or details that do not fit, arrive, and this one has none; write `Other(caravan_rpc::RpcError)` as a variant", Declaration),
    ("wagon_error", "WagonError: declared error `{rust}` carries the provider's message in a named field; write `{rust} {{ message: String }}`", Declaration),
    ("wagon_error", "WagonError: declared error `{rust}` carries the provider's message: write `{rust} {{ message: String{details_text} }}`", Declaration),
    ("wagon_error", "WagonError: the details type of `{rust_name}::{}`", Facts),
    ("wagon_error", "WagonError: the error name {wire:?} does not match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("wagon_error", "WagonError: the variant's name is the error's name unless `#[wire(name = \"...\")]` on the variant gives another, and {wire:?} does not match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("wagon_error", "WagonError: two variants have the error name {wire:?}", Facts),
    ("wagon_error", "a refused #[derive(WagonError)] is never built", Facts),
    ("wagon_error", "the details of {} cannot be encoded for the wire: {}", Facts),
    ("wagon_error", "write `caravan_rpc::Bytes` there", Declaration),
    ("anchor", "#[wagon(description = ...)] takes a path relative to the source file that holds it", Facts),
    ("anchor", "add an example whose main calls caravan_rpc::export::<dyn {trait_name}>(std::env::args().nth(1).as_deref()) (with the trait's path in your crate; an example sees the items of a library target, not of a binary, so the trait is in a library; the 1.0.0 in the command is the version to publish), and run `{EXPORT_VAR}=1 cargo run --example export -- 1.0.0`", Command),
    ("anchor", "add an example whose main calls caravan_rpc::export::<dyn {trait_name}>(std::env::args().nth(1).as_deref()) (with the trait's path in your crate; an example sees the items of a library target, not of a binary, so the trait is in a library), and run `{EXPORT_VAR}=1 cargo run --example export`", Command),
    ("anchor", "a description formatter rewrites a file whose only faults are of the byte form into the accepted form, as it is, keeping all it states, its version included, and refuses a file with any other fault, naming it: the conformance kit's `describe format --write <file>` (conformance/describe) and the Python SDK's `python -m caravan_rpc.describe format --write <file>`, with <file> this file's path", Formatters),
    ("anchor", "an export given no version writes something else: the description of the code as it is now, at the version the file states, {version}, which is the file as published only if the code has not changed since", Facts),
    ("anchor", "cannot read interface description {file} ({}): {e}; to create it, {}", Facts),
    ("anchor", "cannot read interface description {file} ({}): {e}", Facts),
    ("anchor", "cannot read the current directory: {e}", Facts),
    ("anchor", "cannot tell which source file holds #[wagon(description = ...)], so its path cannot be resolved", Facts),
    ("anchor", "{file}:{}:{}: {}: ", Facts),
    ("anchor", "{head}{} (expected {expected})", Facts),
    ("anchor", "{head}{said} (expected {expected}); {FORMATTERS}", Facts),
    ("anchor", "{message}; {}; to export, {}", Facts),
    ("expand", "#[async_trait] #[wagon] traits require every method to be async fn", Facts),
    ("expand", "#[default] belongs on a parameter after `&self`, as in `fn m(&self, #[default = 3] n: i64)`; the method and `&self` take none", Facts),
    ("expand", "#[wagon(name = ...)] must match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("expand", "#[wagon] method error type cannot borrow data", Facts),
    ("expand", "#[wagon] method name must match ^[a-z][a-z0-9_]*$", Facts),
    ("expand", "#[wagon] method parameters must be simple identifiers", Facts),
    ("expand", "#[wagon] method return type cannot borrow data", Facts),
    ("expand", "#[wagon] methods cannot have generic type or const parameters", Facts),
    ("expand", "#[wagon] methods must return Result<T, E> where E: From<caravan_rpc::RpcError> + Display (a trait that stays in its process is an ordinary trait, not a wagon)", Facts),
    ("expand", "#[wagon] methods must return Result<T, E> with explicit Ok and Err types where E: From<caravan_rpc::RpcError> + Display (a trait that stays in its process is an ordinary trait, not a wagon)", Facts),
    ("expand", "#[wagon] methods must take `&self` (not `self` or `&mut self`)", Facts),
    ("expand", "#[wagon] methods must take `&self` as their first parameter", Facts),
    ("expand", "#[wagon] parameter name must match ^[a-z][a-z0-9_]*$", Facts),
    ("expand", "#[wagon] parameter type cannot contain references or lifetimes", Facts),
    ("expand", "#[wagon] parameters cannot be mutable references (&mut T)", Facts),
    ("expand", "#[wagon] trait name must match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("expand", "#[wagon] traits cannot declare associated constants; a trait that stays in its process is an ordinary trait, not a wagon", Facts),
    ("expand", "#[wagon] traits cannot declare associated types; a trait that stays in its process is an ordinary trait, not a wagon", Facts),
    ("expand", "#[wagon] traits cannot have generic or lifetime parameters; a trait that stays in its process is an ordinary trait, not a wagon", Facts),
    ("expand", "#[wire(name = ...)] on a #[wagon] method must match ^[a-z][a-z0-9_]*$", Facts),
    ("expand", "#[wire(name = ...)] on a #[wagon] parameter must match ^[a-z][a-z0-9_]*$", Facts),
    ("expand", "A call of `{method_wire}`: set the arguments that have defaults, then `send` it.", Facts),
    ("expand", "Send `{p_wire}`; a call that does not set it leaves it off the wire, and the provider applies its default.", Facts),
    ("expand", "Send the call of `{method_wire}` and return its result.", Facts),
    ("expand", "Start a call of `{method_wire}` with its required arguments; set the others on the builder, then `send` it.", Facts),
    ("expand", "a #[wagon] method cannot be bounded `where Self: Sized`: the provider is served as `dyn Trait`, on which such a method cannot be called; a trait that stays in its process is an ordinary trait, not a wagon", Facts),
    ("expand", "all methods in a #[wagon] trait must be uniformly sync or uniformly async; mixing sync and async methods is not supported", Facts),
    ("expand", "argument {:?}: {}", Facts),
    ("expand", "duplicate #[default = ...] attribute on parameter", Facts),
    ("expand", "encode result: {}", Facts),
    ("expand", "expected #[default = <expr>] or #[default(json = \"<JSON>\")]", Facts),
    ("expand", "failed to decode result: {}", Facts),
    ("expand", "internal server error", Facts),
    ("expand", "methods `{}` and `{}` have one camelCase form, `{}`, from which the code this trait generates is named (`{}`); rename one", Facts),
    ("expand", "missing required parameter {:?}", Facts),
    ("expand", "no provider is registered for {}", Facts),
    ("expand", "place #[wagon] above #[async_trait]", Facts),
    ("expand", "the JSON form is always applied as JSON", Facts),
    ("expand", "the default of parameter {:?} of {} is not a value of its Rust type: {}", Facts),
    ("expand", "two methods of this #[wagon] trait have the wire name {:?}", Facts),
    ("expand", "two parameters of this method have the wire name {wire_name:?}", Facts),
    ("expand", "unexpected receiver parameter", Facts),
    ("expand", "unknown parameter {:?}", Facts),
    ("expand", "unsupported borrowed parameter type in #[wagon] trait", Facts),
    ("expand", "unsupported borrowed slice parameter type in #[wagon] trait", Facts),
    ("expand", "unsupported item in #[wagon] trait", Facts),
    ("interface/model", "a boolean", Facts),
    ("interface/model", "a list", Facts),
    ("interface/model", "a map", Facts),
    ("interface/model", "a number", Facts),
    ("interface/model", "a string", Facts),
    ("interface/model", "a value of the enum {name}", Facts),
    ("interface/model", "an integer", Facts),
    ("interface/model", "an object", Facts),
    ("interface/model", "at {at}: ", Facts),
    ("interface/model", "bytes (a base64 string)", Facts),
    ("interface/model", "error {name}", Facts),
    ("interface/model", "error {name}: no method lists it", Facts),
    ("interface/model", "interface: the name {:?} does not match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("interface/model", "method {}", Facts),
    ("interface/model", "method {}, parameter {}: the default is not a value of the parameter's type, so a reader refuses the description (default-invalid): {why}", Facts),
    ("interface/model", "the struct {name}", Facts),
    ("interface/model", "type {name}", Facts),
    ("interface/model", "type {name}, field {field}: a struct that holds itself in a required, non-null field has no finite value (cycle {}): only an Option, a list or a map along it ends it", Facts),
    ("interface/model", "type {name}: no method or declared error uses it", Facts),
    ("interface/model", "version: {e}", Facts),
    ("interface/model", "{at}, details", Facts),
    ("interface/model", "{at}, details: a details type is not nullable (details: null means no details), and this one is an Option", Facts),
    ("interface/model", "{at}, field {}", Facts),
    ("interface/model", "{at}, parameter {}", Facts),
    ("interface/model", "{at}, result", Facts),
    ("interface/model", "{at}: a declared error's name must match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("interface/model", "{at}: a field name must match ^[a-z][a-z0-9_]*$", Facts),
    ("interface/model", "{at}: a field that may be left out must be nullable: absent means null, and this field is no Option", Facts),
    ("interface/model", "{at}: a method name must match ^[a-z][a-z0-9_]*$", Facts),
    ("interface/model", "{at}: a named type's name must match ^[A-Z][A-Za-z0-9]*$", Facts),
    ("interface/model", "{at}: a parameter name must match ^[a-z][a-z0-9_]*$", Facts),
    ("interface/model", "{at}: an enum has at least one value", Facts),
    ("interface/model", "{at}: fields {other} and {} have one camelCase form, {}", Facts),
    ("interface/model", "{at}: methods {other} and {} have one camelCase form, {}", Facts),
    ("interface/model", "{at}: parameters {other} and {} have one camelCase form, {}", Facts),
    ("interface/model", "{at}: refers to {name}, which is not a named type", Facts),
    ("interface/model", "{at}: the default is null, but the type is not nullable", Facts),
    ("interface/model", "{at}: the error {error} is listed twice", Facts),
    ("interface/model", "{at}: the error {error} is not declared", Facts),
    ("interface/model", "{at}: two fields have the wire name {:?}", Facts),
    ("interface/model", "{at}: two methods have the wire name {:?}", Facts),
    ("interface/model", "{at}: two parameters have the wire name {:?}", Facts),
    ("interface/model", "{at}: two values are {value:?}", Facts),
    ("interface/model", "{at}: {name} is both a declared error and a named type", Facts),
    ("interface/model", "{place}a list where bytes (a base64 string) belongs: in #[default(json = ...)], bytes are a base64 string, and a list of byte values is bytes only in #[default = ...], where the signature writes the type as bytes (`Vec<u8>`, `&[u8]`, `caravan_rpc::Bytes`)", Facts),
    ("interface/model", "{place}null, for a type that is not nullable", Facts),
    ("interface/model", "{place}the struct {name} has no field {key:?}", Facts),
    ("interface/model", "{place}the struct {name} requires the field {:?}", Facts),
    ("interface/model", "{place}{spelled}, a number that is not an integer", Facts),
    ("interface/model", "{place}{spelled}, an integer outside ±(2^53−1)", Facts),
    ("interface/model", "{place}{text:?} is not a value of the enum {name}", Facts),
    ("interface/model", "{place}{text:?}, bytes that are not padded standard base64 with zero unused bits", Facts),
    ("interface/model", "{place}{} where {what} belongs", Facts),
    ("interface/model", "{text:?} is not a version: each component is at most {MAX_SAFE_INTEGER}", Facts),
    ("interface/model", "{text:?} is not a version: three components of ASCII digits separated by '.', with no leading zero on a component of more than one digit", Facts),
];

/// The string literals with a space in them in `source`, outside attributes
/// and outside items marked `#[cfg(test)]`, walked with a work list.
fn fragments(source: &str) -> Vec<String> {
    let tokens: TokenStream = source.parse().expect("the source is Rust tokens");
    let mut out = Vec::new();
    let mut work = vec![tokens];
    while let Some(stream) = work.pop() {
        let trees: Vec<TokenTree> = stream.into_iter().collect();
        let mut i = 0;
        while i < trees.len() {
            match &trees[i] {
                // An attribute: `#[…]` or `#![…]`.
                TokenTree::Punct(p) if p.as_char() == '#' => {
                    let mut j = i + 1;
                    if matches!(trees.get(j), Some(TokenTree::Punct(p)) if p.as_char() == '!') {
                        j += 1;
                    }
                    if let Some(TokenTree::Group(g)) = trees.get(j)
                        && g.delimiter() == Delimiter::Bracket
                    {
                        let text: String = g.stream().to_string().split_whitespace().collect();
                        i = j + 1;
                        // A `#[cfg(test)]` item is skipped to the end of its
                        // body: the first brace group, or `;`.
                        if text == "cfg(test)" {
                            while i < trees.len() {
                                let end = match &trees[i] {
                                    TokenTree::Group(g) => g.delimiter() == Delimiter::Brace,
                                    TokenTree::Punct(p) => p.as_char() == ';',
                                    _ => false,
                                };
                                i += 1;
                                if end {
                                    break;
                                }
                            }
                        }
                        continue;
                    }
                }
                TokenTree::Group(g) => work.push(g.stream()),
                TokenTree::Literal(lit) => {
                    if let Ok(s) = syn::parse_str::<syn::LitStr>(&lit.to_string()) {
                        let value = s.value();
                        if value.contains(' ') && value.chars().any(|c| c.is_ascii_alphabetic()) {
                            out.push(value);
                        }
                    }
                }
                _ => {}
            }
            i += 1;
        }
    }
    out.sort();
    out.dedup();
    out
}

/// Whether `text` holds `word` as a word, in any case.
fn has_word(text: &str, word: &str) -> bool {
    let text = text.to_ascii_lowercase();
    let bytes = text.as_bytes();
    let mut from = 0;
    while let Some(found) = text[from..].find(word) {
        let start = from + found;
        let end = start + word.len();
        let before = start == 0 || !bytes[start - 1].is_ascii_alphanumeric();
        let after = end == bytes.len() || !bytes[end].is_ascii_alphanumeric();
        if before && after {
            return true;
        }
        from = start + 1;
    }
    false
}

#[test]
fn every_message_fragment_states_facts_or_advises_one_spelling() {
    let root = Path::new(env!("CARGO_MANIFEST_DIR"));
    let mut faults = Vec::new();
    let mut unregistered = Vec::new();
    let mut counts = [0usize; 7];
    for (path, name) in FILES {
        let source = std::fs::read_to_string(root.join(path))
            .unwrap_or_else(|e| panic!("read {path}: {e}"));
        let found = fragments(&source);
        for fragment in &found {
            let Some(&(_, _, says)) = REGISTRY
                .iter()
                .find(|(file, text, _)| *file == name && text == fragment)
            else {
                unregistered.push(format!("    ({name:?}, {fragment:?}, Facts),"));
                continue;
            };
            counts[says as usize] += 1;
            match says {
                Facts | Tail => {
                    for word in DIRECTIVES {
                        if has_word(fragment, word) {
                            faults.push(format!("{name}: states facts, yet says {word:?}: {fragment:?}"));
                        }
                    }
                }
                Default | Declaration => {
                    // One spelling: "write `" once, and no second directive.
                    if fragment.matches("write `").count() != 1 || has_word(fragment, "or with") {
                        faults.push(format!("{name}: advises no one spelling in backticks: {fragment:?}"));
                    }
                }
                Json => {
                    if fragment.matches("`#[default(json = ").count() != 1 {
                        faults.push(format!("{name}: advises no one JSON form: {fragment:?}"));
                    }
                }
                Command => {
                    if !fragment.contains("calls caravan_rpc::export::") || fragment.matches("run `").count() != 1 {
                        faults.push(format!("{name}: advises no one call and command: {fragment:?}"));
                    }
                    // A command gives a version only where there is no file
                    // whose version an export would keep.
                    if fragment.contains("-- ") && !fragment.contains("the version to publish") {
                        faults.push(format!("{name}: gives a version over a file's own: {fragment:?}"));
                    }
                }
                Formatters => {
                    if FORMATTER_COMMANDS.iter().any(|c| fragment.matches(c).count() != 1) {
                        faults.push(format!("{name}: names the formatters not as documented: {fragment:?}"));
                    }
                    // The build reports the first fault only, so the
                    // sentence holds for a file with another fault behind
                    // the byte form's: it says what a formatter does then.
                    if !fragment.contains(FORMATTER_SCOPE) {
                        faults.push(format!("{name}: says not what a formatter does with a file that has another fault: {fragment:?}"));
                    }
                }
            }
        }
        for (file, text, _) in REGISTRY.iter().filter(|(file, _, _)| *file == name) {
            if !found.iter().any(|f| f == text) {
                faults.push(format!("{file}: registered, and in no source: {text:?}"));
            }
        }
    }
    assert!(
        unregistered.is_empty(),
        "{} fragments are not registered:\n{}",
        unregistered.len(),
        unregistered.join("\n")
    );
    assert!(faults.is_empty(), "{}", faults.join("\n"));
    println!(
        "{} fragments state facts, {} advise a default, {} the JSON form, {} a declaration ({} tails)",
        counts[0], counts[1], counts[2], counts[3], counts[4]
    );
    assert!(counts[1] > 0 && counts[2] > 0 && counts[3] > 0);
}

/// The words are found as words, whatever their case.
#[test]
fn directives_are_words() {
    assert!(has_word("; write `5`", "write"));
    assert!(has_word("Use one Option", "use"));
    assert!(has_word("x or with y", "or with"));
    assert!(!has_word("it was written `5`", "write"));
    assert!(!has_word("because", "use"));
    assert!(!has_word("the user's", "use"));
}
