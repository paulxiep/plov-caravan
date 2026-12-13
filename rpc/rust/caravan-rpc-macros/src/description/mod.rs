//! The reader of a description file's bytes (`wire/interface.md` §12, §13).
//!
//! [`read`] takes the file's bytes and returns the description or the first
//! fault, with the format's rule name. It checks in the order the format
//! binds, and a fault of an earlier step is always the one reported:
//!
//! 1. the bytes as a JSON text ([`json`]): UTF-8, no byte-order mark, one JSON
//!    value nested at most 256 deep, no duplicate key, no lone surrogate, no
//!    two equal entries in a sorted list;
//! 2. the byte form ([`form`]): the file is compared with the accepted bytes
//!    of the same value, and the first departure is reported with the text
//!    the accepted form has there;
//! 3. the structure ([`structure`]): what `schema/interface.json` states, with
//!    the version grammar in full;
//! 4. the meaning ([`meaning`]): references, cycles, unused entries, names
//!    and defaults.
//!
//! The parser of step 1 keeps an explicit stack instead of recursing, so a
//! file nested arbitrarily deep is refused without deep recursion; every later
//! step walks a value already known to nest at most 256 deep.

mod form;
mod json;
mod meaning;
pub(crate) mod model;
mod role;
mod structure;
pub(crate) mod text;

#[cfg(test)]
mod tests;

pub(crate) use form::REWRITE;

/// Why a file is not an accepted description: one diagnostic.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Fault {
    /// The format's rule name, such as `json-syntax` or `dangling-reference`.
    pub(crate) rule: &'static str,
    /// The line, counted from 1.
    pub(crate) line: usize,
    /// The column, in bytes, counted from 1.
    pub(crate) column: usize,
    /// The text expected at that place.
    pub(crate) expected: String,
    /// What is wrong and how to fix it.
    pub(crate) message: String,
}

/// Read a description from a file's bytes.
pub(crate) fn read(bytes: &[u8]) -> Result<model::Description, Fault> {
    let tree = json::read_text(bytes)?;
    form::check(&tree)?;
    let built = structure::build(&tree)?;
    meaning::check(&tree, &built)?;
    Ok(built.into_model(&tree))
}

/// The rule names of `wire/interface.md` §13. They are stable: a later
/// version of the format may add one but never renames one.
pub(crate) mod rule {
    // Step 1: the bytes as a JSON text.
    pub(crate) const UTF8: &str = "utf8";
    pub(crate) const BOM: &str = "bom";
    pub(crate) const JSON_SYNTAX: &str = "json-syntax";
    pub(crate) const DUPLICATE_KEY: &str = "duplicate-key";
    pub(crate) const LONE_SURROGATE: &str = "lone-surrogate";
    pub(crate) const DUPLICATE_ENTRY: &str = "duplicate-entry";

    // Step 2: the byte form.
    pub(crate) const LINE_ENDING: &str = "line-ending";
    pub(crate) const FINAL_NEWLINE: &str = "final-newline";
    pub(crate) const INDENTATION: &str = "indentation";
    pub(crate) const LAYOUT: &str = "layout";
    pub(crate) const STRING_ESCAPE: &str = "string-escape";
    pub(crate) const NUMBER_SPELLING: &str = "number-spelling";
    pub(crate) const KEY_ORDER: &str = "key-order";
    pub(crate) const LIST_ORDER: &str = "list-order";
    pub(crate) const PAIR_ORDER: &str = "pair-order";
    pub(crate) const EMPTY_MEMBER: &str = "empty-member";
    pub(crate) const VOID_RESULT: &str = "void-result";

    // Step 3: the structure.
    pub(crate) const MEMBER_TYPE: &str = "member-type";
    pub(crate) const MISSING_MEMBER: &str = "missing-member";
    pub(crate) const UNKNOWN_MEMBER: &str = "unknown-member";
    pub(crate) const FORMAT_VALUE: &str = "format-value";
    pub(crate) const NAME_PATTERN: &str = "name-pattern";
    pub(crate) const VERSION_GRAMMAR: &str = "version-grammar";
    pub(crate) const TYPE_SHAPE: &str = "type-shape";
    pub(crate) const INLINE_NAMED_TYPE: &str = "inline-named-type";
    pub(crate) const NAMED_TYPE_SHAPE: &str = "named-type-shape";
    pub(crate) const NULLABLE_DETAILS: &str = "nullable-details";

    // Step 4: the meaning.
    pub(crate) const DANGLING_REFERENCE: &str = "dangling-reference";
    pub(crate) const DANGLING_ERROR: &str = "dangling-error";
    pub(crate) const UNUSED_TYPE: &str = "unused-type";
    pub(crate) const UNUSED_ERROR: &str = "unused-error";
    pub(crate) const DUPLICATE_NAME: &str = "duplicate-name";
    pub(crate) const CAMEL_COLLISION: &str = "camel-collision";
    pub(crate) const UNKNOWN_REQUIRED: &str = "unknown-required";
    pub(crate) const OMITTABLE_NOT_NULLABLE: &str = "omittable-not-nullable";
    pub(crate) const REQUIRED_CYCLE: &str = "required-cycle";
    pub(crate) const DEFAULT_INVALID: &str = "default-invalid";

    /// Every rule, in the order of the format's tables.
    #[cfg(test)]
    pub(crate) const ALL: [&str; 37] = [
        UTF8,
        BOM,
        JSON_SYNTAX,
        DUPLICATE_KEY,
        LONE_SURROGATE,
        DUPLICATE_ENTRY,
        LINE_ENDING,
        FINAL_NEWLINE,
        INDENTATION,
        LAYOUT,
        STRING_ESCAPE,
        NUMBER_SPELLING,
        KEY_ORDER,
        LIST_ORDER,
        PAIR_ORDER,
        EMPTY_MEMBER,
        VOID_RESULT,
        MEMBER_TYPE,
        MISSING_MEMBER,
        UNKNOWN_MEMBER,
        FORMAT_VALUE,
        NAME_PATTERN,
        VERSION_GRAMMAR,
        TYPE_SHAPE,
        INLINE_NAMED_TYPE,
        NAMED_TYPE_SHAPE,
        NULLABLE_DETAILS,
        DANGLING_REFERENCE,
        DANGLING_ERROR,
        UNUSED_TYPE,
        UNUSED_ERROR,
        DUPLICATE_NAME,
        CAMEL_COLLISION,
        UNKNOWN_REQUIRED,
        OMITTABLE_NOT_NULLABLE,
        REQUIRED_CYCLE,
        DEFAULT_INVALID,
    ];

    /// The rules whose faults a description formatter repairs: the
    /// byte-order mark and every byte-form rule. A file refused under one of
    /// them holds a JSON value, but not in the accepted byte form.
    pub(crate) const FORMATTABLE: [&str; 12] = [
        BOM,
        LINE_ENDING,
        FINAL_NEWLINE,
        INDENTATION,
        LAYOUT,
        STRING_ESCAPE,
        NUMBER_SPELLING,
        KEY_ORDER,
        LIST_ORDER,
        PAIR_ORDER,
        EMPTY_MEMBER,
        VOID_RESULT,
    ];

    /// Whether `rule` is one of [`FORMATTABLE`].
    pub(crate) fn formattable(rule: &str) -> bool {
        FORMATTABLE.contains(&rule)
    }
}

/// Whether `text` is a version by the format's grammar (`M.n.p`).
pub(crate) fn is_version(text: &str) -> bool {
    structure::parse_version(text).is_ok()
}

/// A diagnostic at byte offset `at` of `data`.
fn fault(
    data: &[u8],
    at: usize,
    rule: &'static str,
    expected: impl Into<String>,
    message: impl Into<String>,
) -> Fault {
    let (line, column) = position(data, at);
    Fault {
        rule,
        line,
        column,
        expected: expected.into(),
        message: message.into(),
    }
}

/// The line and column, both from 1, of byte offset `at`. Lines end at each
/// LF; columns count bytes. `data.len()` is the end of the file.
fn position(data: &[u8], at: usize) -> (usize, usize) {
    let before = &data[..at.min(data.len())];
    let line = before.iter().filter(|&&b| b == b'\n').count() + 1;
    let line_start = before
        .iter()
        .rposition(|&b| b == b'\n')
        .map_or(0, |nl| nl + 1);
    (line, at - line_start + 1)
}
