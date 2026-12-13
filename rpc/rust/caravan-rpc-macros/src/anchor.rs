//! Where a description file is, and how a build tracks it.
//!
//! The path in `#[wagon(description = "…")]` is resolved against the directory
//! of the source file that holds the attribute, as `include_str!` resolves its
//! path: `Span::local_file()` gives that file, relative to the compiler's
//! current directory when it is not absolute. The expansion includes the file's
//! bytes and reads `CARAVAN_EXPORT` with `option_env!`, so the compiler reruns
//! the macro when the file or the variable changes.
//!
//! With `CARAVAN_EXPORT` set to a non-empty value, the build is an export
//! build: the file may be missing or stale, because the export is about to
//! write it, no check is emitted, and the wagon's metadata is marked so that
//! the binary refuses to serve or call.

use std::path::{Path, PathBuf};

use proc_macro2::{Span, TokenStream as TokenStream2};
use quote::quote;
use syn::LitStr;

use crate::description::{self, model::Description};

/// The environment variable that makes a build an export build.
pub(crate) const EXPORT_VAR: &str = "CARAVAN_EXPORT";

/// Whether the build checks the code against the file or exports the file.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub(crate) enum Mode {
    Check,
    Export,
}

/// A wagon's description: where it is and what it says.
pub(crate) struct Described {
    /// The path as the attribute writes it; messages name the file by it.
    pub(crate) lit: LitStr,
    /// The path resolved against the source file.
    pub(crate) path: PathBuf,
    pub(crate) mode: Mode,
    /// The description read from the file. Always present in a check build;
    /// in an export build, absent when the file is missing or not valid.
    pub(crate) description: Option<Description>,
}

impl Described {
    /// The file as messages name it: the path the attribute writes.
    pub(crate) fn file(&self) -> String {
        self.lit.value()
    }

    /// The interface's version, as the description states it.
    pub(crate) fn version(&self) -> Option<String> {
        self.description.as_ref().map(|d| d.version.to_string())
    }
}

/// The build's mode. The one rule, used both to switch the checks off and to
/// mark the wagon's metadata, so a build is either checked or marked: a build
/// is an export build when `CARAVAN_EXPORT` is set to a non-empty value (any
/// value, `0` included); unset or empty, it is checked.
pub(crate) fn mode() -> Mode {
    match std::env::var_os(EXPORT_VAR) {
        Some(value) if !value.is_empty() => Mode::Export,
        _ => Mode::Check,
    }
}

/// What an author runs to write the first description of `trait_name`, for
/// a file that does not exist: there is no version to keep, so the command
/// gives `1.0.0`, the version to publish. The message ends with the command.
fn export_how(trait_name: &str) -> String {
    format!(
        "add an example whose main calls caravan_rpc::export::<dyn {trait_name}>(std::env::args().nth(1).as_deref()) (with the trait's path in your crate; an example sees the items of a library target, not of a binary, so the trait is in a library; the 1.0.0 in the command is the version to publish), and run `{EXPORT_VAR}=1 cargo run --example export -- 1.0.0`"
    )
}

/// What an author runs to write the description of `trait_name` again over a
/// file whose version an export keeps: the export given no version, which
/// keeps the file's version by the rule this build read it with
/// ([`kept_version`]).
fn export_again(trait_name: &str) -> String {
    format!(
        "add an example whose main calls caravan_rpc::export::<dyn {trait_name}>(std::env::args().nth(1).as_deref()) (with the trait's path in your crate; an example sees the items of a library target, not of a binary, so the trait is in a library), and run `{EXPORT_VAR}=1 cargo run --example export`"
    )
}

/// What an export given no version writes over a file that states
/// `version`, told apart from what a formatter writes: the code's
/// description, not the file's.
fn export_writes(version: &str) -> String {
    format!(
        "an export given no version writes something else: the description of the code as it is now, at the version the file states, {version}, which is the file as published only if the code has not changed since"
    )
}

/// The description formatters, as their own documents spell them: the
/// conformance kit's command (`conformance/describe`) and the Python SDK's
/// (`rpc/python/README.md`). The reader reports the first fault only, so a
/// file with a fault of its byte form may have another behind it; the
/// sentence states what a formatter does in either case, and holds for every
/// file.
pub(crate) const FORMATTERS: &str = "a description formatter rewrites a file whose only faults are of the byte form into the accepted form, as it is, keeping all it states, its version included, and refuses a file with any other fault, naming it: the conformance kit's `describe format --write <file>` (conformance/describe) and the Python SDK's `python -m caravan_rpc.describe format --write <file>`, with <file> this file's path";

/// The build error for a description file that cannot be read. Only a file
/// that does not exist is created by the first export; any other error is
/// stated alone, since the export build reads the same path and fails the
/// same way.
fn unreadable(file: &str, path: &Path, trait_name: &str, e: &std::io::Error) -> String {
    if e.kind() == std::io::ErrorKind::NotFound {
        format!(
            "cannot read interface description {file} ({}): {e}; to create it, {}",
            path.display(),
            export_how(trait_name),
        )
    } else {
        format!("cannot read interface description {file} ({}): {e}", path.display())
    }
}

/// The version an export given no version keeps from a file's bytes, when it
/// keeps one: the export's own rule ([`crate::kept`]), then the version
/// grammar, which this crate's reader and the export's are both held to.
pub(crate) fn kept_version(bytes: &[u8]) -> Option<String> {
    crate::kept::stated_version(bytes)
        .ok()
        .filter(|version| description::is_version(version))
}

/// `text` as a JSON string, so that a newline, a run of spaces or nothing at
/// all reads on one line.
pub(crate) fn quoted(text: &str) -> String {
    let mut out = String::with_capacity(text.len() + 2);
    out.push('"');
    for c in text.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// The build error for a file the reader refuses, laid out as the format's
/// command-line reader prints a fault:
/// `<file>:<line>:<column>: <rule>: <message> (expected "<text>")`.
///
/// A fault of the byte form also names the formatters, which keep all the
/// file states, and, when an export given no version would keep the file's
/// version (`kept`, read by the export's own rule), that export too. No
/// message about a file that exists gives a version to export with: only the
/// file's own version is ever kept.
fn fault_message(
    file: &str,
    trait_name: &str,
    kept: Option<&str>,
    fault: &description::Fault,
) -> String {
    let head = format!("{file}:{}:{}: {}: ", fault.line, fault.column, fault.rule);
    let expected = quoted(&fault.expected);
    if !description::rule::formattable(fault.rule) {
        return format!("{head}{} (expected {expected})", fault.message);
    }
    // The reader's own sentence about a formatter is left out: FORMATTERS
    // says it in full, once.
    let said = fault
        .message
        .strip_suffix(description::REWRITE)
        .and_then(|m| m.strip_suffix("; "))
        .unwrap_or(&fault.message);
    let message = format!("{head}{said} (expected {expected}); {FORMATTERS}");
    match kept {
        Some(version) => format!(
            "{message}; {}; to export, {}",
            export_writes(version),
            export_again(trait_name)
        ),
        None => message,
    }
}

/// Resolve and read the description `lit` names, for the trait `trait_name`.
pub(crate) fn load(lit: &LitStr, trait_name: &str) -> syn::Result<Described> {
    let mode = mode();
    let path = resolve(lit)?;
    let bytes = match std::fs::read(&path) {
        Ok(bytes) => Some(bytes),
        Err(e) if mode == Mode::Check => {
            return Err(syn::Error::new_spanned(
                lit,
                unreadable(&lit.value(), &path, trait_name, &e),
            ));
        }
        Err(_) => None,
    };
    let description = match bytes {
        Some(bytes) => match description::read(&bytes) {
            Ok(d) => Some(d),
            Err(fault) if mode == Mode::Check => {
                let kept = kept_version(&bytes);
                return Err(syn::Error::new_spanned(
                    lit,
                    fault_message(&lit.value(), trait_name, kept.as_deref(), &fault),
                ));
            }
            Err(_) => None,
        },
        None => None,
    };
    Ok(Described {
        lit: lit.clone(),
        path,
        mode,
        description,
    })
}

/// The path `lit` names, resolved against the directory of the source file
/// that holds it.
fn resolve(lit: &LitStr) -> syn::Result<PathBuf> {
    beside_source(lit).map_err(|why| match why {
        Unresolved::Absolute => syn::Error::new_spanned(
            lit,
            "#[wagon(description = ...)] takes a path relative to the source file that holds it",
        ),
        Unresolved::NoSource => syn::Error::new(
            Span::call_site(),
            "cannot tell which source file holds #[wagon(description = ...)], so its path cannot be resolved",
        ),
        Unresolved::Cwd(e) => {
            syn::Error::new_spanned(lit, format!("cannot read the current directory: {e}"))
        }
    })
}

/// Why a path could not be resolved against its source file.
pub(crate) enum Unresolved {
    /// The path is absolute.
    Absolute,
    /// The compiler does not say which source file holds the macro call.
    NoSource,
    /// The source file is relative, and the current directory cannot be read.
    Cwd(std::io::Error),
}

/// The path `lit` names, resolved against the directory of the source file
/// that holds the macro call, as `include_str!` resolves its path:
/// `Span::local_file()` gives that file, relative to the compiler's current
/// directory when it is not absolute. `#[wagon(description = …)]` and
/// `include_interface!` both resolve their paths here.
pub(crate) fn beside_source(lit: &LitStr) -> Result<PathBuf, Unresolved> {
    let written = PathBuf::from(lit.value());
    if written.is_absolute() {
        return Err(Unresolved::Absolute);
    }
    let Some(source) = proc_macro::Span::call_site().local_file() else {
        return Err(Unresolved::NoSource);
    };
    let source = if source.is_absolute() {
        source
    } else {
        std::env::current_dir()
            .map_err(Unresolved::Cwd)?
            .join(source)
    };
    let dir = source.parent().unwrap_or(Path::new("."));
    Ok(dir.join(written))
}

/// Items that make the compiler track the file and the export variable.
pub(crate) fn emit_tracking(described: &Described) -> TokenStream2 {
    let Some(path) = described.path.to_str() else {
        return quote! {};
    };
    // `include_bytes!` rather than `include_str!`: a file that is not UTF-8 is
    // still tracked, so that fixing it reruns the reader that reported it.
    let include = if described.description.is_some() || described.path.exists() {
        quote! {
            const _: &[u8] = ::core::include_bytes!(#path);
        }
    } else {
        quote! {}
    };
    let var = EXPORT_VAR;
    quote! {
        #include
        const _: ::core::option::Option<&str> = ::core::option_env!(#var);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::description::rule;

    /// The bytes of a case of `testdata/interface/kept-version.txt`.
    fn unescape(text: &str) -> Vec<u8> {
        let b = text.as_bytes();
        let mut out = Vec::new();
        let mut i = 0;
        while i < b.len() {
            if b[i] != b'\\' {
                out.push(b[i]);
                i += 1;
                continue;
            }
            match b[i + 1] {
                b'\\' => out.push(b'\\'),
                b'n' => out.push(b'\n'),
                b'r' => out.push(b'\r'),
                b't' => out.push(b'\t'),
                b'x' => {
                    out.push(u8::from_str_radix(&text[i + 2..i + 4], 16).expect("two hex digits"));
                    i += 2;
                }
                other => panic!("no escape \\{}", other as char),
            }
            i += 2;
        }
        out
    }

    /// The shared table: the version the build reads is the version the
    /// export keeps, case by case.
    #[test]
    fn the_kept_version_is_read_by_the_shared_table() {
        let table = include_str!("../../../../testdata/interface/kept-version.txt");
        let mut cases = 0;
        for line in table.lines().filter(|l| !l.starts_with('#')) {
            let (want, bytes) = line.split_once('\t').unwrap_or((line, ""));
            let want = (want != "-").then(|| want.to_string());
            assert_eq!(kept_version(&unescape(bytes)), want, "{line}");
            cases += 1;
        }
        assert!(cases > 60, "{cases}");
    }

    /// The version is found at any depth of the rest of the file, with no
    /// recursion.
    #[test]
    fn a_deep_file_keeps_its_version() {
        let deep = format!(
            "{{\"x\": {}1{}, \"version\": \"4.5.6\"}}",
            "[".repeat(100_000),
            "]".repeat(100_000)
        );
        assert_eq!(kept_version(deep.as_bytes()).as_deref(), Some("4.5.6"));
    }

    fn fault(rule: &'static str) -> description::Fault {
        description::Fault {
            rule,
            line: 2,
            column: 1,
            expected: String::from("  "),
            message: format!("what the reader says; {}", description::REWRITE),
        }
    }

    /// Every byte-form rule, the list taken from the reader: the message
    /// names the formatters and offers the export with no version, which
    /// keeps the file's version, and gives no version of its own.
    #[test]
    fn a_byte_form_fault_names_the_formatters_and_the_export_that_keeps_the_version() {
        for rule in rule::FORMATTABLE {
            for version in ["2.0.0", "0.3.1"] {
                let bytes = format!("{{\n    \"version\": \"{version}\"\n}}\n");
                let kept = kept_version(bytes.as_bytes());
                assert_eq!(kept.as_deref(), Some(version));
                let message = fault_message("f.interface.json", "Forest", kept.as_deref(), &fault(rule));
                assert_eq!(
                    message,
                    format!(
                        "f.interface.json:2:1: {rule}: what the reader says (expected \"  \"); a description formatter rewrites a file whose only faults are of the byte form into the accepted form, as it is, keeping all it states, its version included, and refuses a file with any other fault, naming it: the conformance kit's `describe format --write <file>` (conformance/describe) and the Python SDK's `python -m caravan_rpc.describe format --write <file>`, with <file> this file's path; an export given no version writes something else: the description of the code as it is now, at the version the file states, {version}, which is the file as published only if the code has not changed since; to export, add an example whose main calls caravan_rpc::export::<dyn Forest>(std::env::args().nth(1).as_deref()) (with the trait's path in your crate; an example sees the items of a library target, not of a binary, so the trait is in a library), and run `CARAVAN_EXPORT=1 cargo run --example export`"
                    )
                );
                assert!(!message.contains("-- "), "{message}");
                // The advice about a formatter is said once.
                assert!(!message.contains(description::REWRITE), "{message}");
                // The formatter comes first.
                assert!(message.find("describe format").unwrap() < message.find("cargo run").unwrap());
            }
            // A version the export would not keep, none among them: the
            // formatters only.
            for bytes in [
                &b"{\"version\": \"2.0\"}"[..],
                b"{\"version\": \"2.0.0\"",
                b"[]",
                b"{\n    \"format\": \"build.caravanserai.interface\",\n    \"methods\": [],\n    \"name\": \"Sample\",\n    \"schemaVersion\": \"0.1.0\"\n}\n",
                b"{\"version\": \"2.0.0\", \"version\": \"3.0.0\"}",
            ] {
                let kept = kept_version(bytes);
                assert_eq!(kept, None);
                let message = fault_message("f.interface.json", "Forest", None, &fault(rule));
                assert!(message.ends_with(FORMATTERS), "{message}");
                assert!(!message.contains("cargo"), "{message}");
            }
        }
    }

    /// A fault that is not of the byte form prints no command.
    #[test]
    fn any_other_fault_prints_no_command() {
        for rule in rule::ALL.into_iter().filter(|r| !rule::formattable(r)) {
            let message = fault_message("f.interface.json", "Forest", Some("2.0.0"), &fault(rule));
            assert_eq!(
                message,
                format!(
                    "f.interface.json:2:1: {rule}: what the reader says; {} (expected \"  \")",
                    description::REWRITE
                )
            );
        }
    }

    /// The case first reported: a description published at 2.0.0, then saved
    /// with a byte-order mark. The build offers the export that keeps 2.0.0
    /// and gives no version of its own.
    #[test]
    fn a_published_2_0_0_file_with_a_byte_order_mark_is_rewritten_at_2_0_0() {
        let committed = include_str!(
            "../../../../conformance/wire/testdata/canonical/accept/comments.interface.json"
        );
        let published = committed.replace("\"version\": \"1.4.0\"", "\"version\": \"2.0.0\"");
        assert_ne!(published, committed);
        let mut bytes = b"\xEF\xBB\xBF".to_vec();
        bytes.extend_from_slice(published.as_bytes());
        let fault = description::read(&bytes).expect_err("a byte-order mark");
        assert_eq!(fault.rule, rule::BOM);
        let kept = kept_version(&bytes);
        assert_eq!(kept.as_deref(), Some("2.0.0"));
        let message = fault_message("comments.interface.json", "Comments", kept.as_deref(), &fault);
        assert!(message.starts_with("comments.interface.json:1:1: bom: "), "{message}");
        assert!(message.contains(FORMATTERS), "{message}");
        assert!(
            message.contains("at the version the file states, 2.0.0, which is the file as published only if the code has not changed since"),
            "{message}"
        );
        assert!(message.ends_with("and run `CARAVAN_EXPORT=1 cargo run --example export`"), "{message}");
        assert!(!message.contains("-- "), "{message}");
        assert!(!message.contains("1.0.0"), "{message}");
    }

    /// A file with a fault of its byte form and no `version` member: the
    /// formatters, and no export, since an export given no version keeps
    /// nothing from it, and no version of the build's own.
    #[test]
    fn a_byte_form_fault_in_a_file_with_no_version_names_the_formatters_only() {
        let committed = include_str!(
            "../../../../conformance/wire/testdata/canonical/accept/comments.interface.json"
        );
        let unversioned = committed
            .replace(",\n  \"version\": \"1.4.0\"", "")
            .replace('\n', "\r\n");
        assert!(!unversioned.contains("version\""));
        let fault = description::read(unversioned.as_bytes()).expect_err("CRLF");
        assert_eq!(fault.rule, rule::LINE_ENDING);
        let kept = kept_version(unversioned.as_bytes());
        assert_eq!(kept, None);
        let message = fault_message("comments.interface.json", "Comments", kept.as_deref(), &fault);
        assert!(message.ends_with(FORMATTERS), "{message}");
        assert!(!message.contains("cargo"), "{message}");
        assert!(!message.contains("1.0.0"), "{message}");
    }

    /// A file with a fault of its byte form and another behind it, CRLF and
    /// an unknown member: the build reports the first, and the sentence
    /// about the formatters holds for it too, since it says a formatter
    /// refuses a file with any other fault. The reader's own sentence about
    /// a formatter is not said a second time.
    #[test]
    fn a_file_with_another_fault_behind_the_byte_form_is_told_what_a_formatter_does() {
        let committed = include_str!(
            "../../../../conformance/wire/testdata/canonical/accept/comments.interface.json"
        );
        let published = committed.replace("\"version\": \"1.4.0\"", "\"version\": \"2.0.0\"");
        let unknown = published.replacen("\n  \"errors\"", "\n  \"color\": \"red\",\n  \"errors\"", 1);
        assert_ne!(unknown, published);
        // In LF, as a formatter would leave it, the file still has a fault,
        // and not of the byte form.
        let behind = description::read(unknown.as_bytes()).expect_err("an unknown member");
        assert!(!rule::formattable(behind.rule), "{behind:?}");
        let bytes = unknown.replace('\n', "\r\n");
        let fault = description::read(bytes.as_bytes()).expect_err("CRLF");
        assert_eq!(fault.rule, rule::LINE_ENDING);
        assert!(fault.message.ends_with(description::REWRITE), "{fault:?}");
        let kept = kept_version(bytes.as_bytes());
        assert_eq!(kept.as_deref(), Some("2.0.0"));
        let message = fault_message("comments.interface.json", "Comments", kept.as_deref(), &fault);
        assert!(
            message.contains(
                "; a description formatter rewrites a file whose only faults are of the byte form into the accepted form, as it is, keeping all it states, its version included, and refuses a file with any other fault, naming it: "
            ),
            "{message}"
        );
        assert!(
            message.starts_with("comments.interface.json:1:2: line-ending: lines end in LF only; remove the CR (expected "),
            "{message}"
        );
        assert!(!message.contains(description::REWRITE), "{message}");
        assert_eq!(message.matches("formatter").count(), 1, "{message}");
    }

    /// Only a missing file is advised to be created by the first export.
    #[test]
    fn only_a_missing_file_is_advised_to_be_created() {
        let path = Path::new("/crate/src/comments.interface.json");
        let missing = std::io::Error::from(std::io::ErrorKind::NotFound);
        let message = unreadable("comments.interface.json", path, "Comments", &missing);
        assert!(
            message.contains("; to create it, add an example")
                && message.ends_with("run `CARAVAN_EXPORT=1 cargo run --example export -- 1.0.0`"),
            "{message}"
        );
        for kind in [
            std::io::ErrorKind::IsADirectory,
            std::io::ErrorKind::PermissionDenied,
            std::io::ErrorKind::InvalidData,
        ] {
            let e = std::io::Error::from(kind);
            let message = unreadable("comments.interface.json", path, "Comments", &e);
            assert_eq!(
                message,
                format!("cannot read interface description comments.interface.json (/crate/src/comments.interface.json): {e}")
            );
        }
    }

    /// For a file that does not exist, the command is unchanged: there is no
    /// version to keep, and the one to publish is given.
    #[test]
    fn the_first_export_gives_the_version_to_publish() {
        assert!(export_how("Comments").ends_with(
            ", and run `CARAVAN_EXPORT=1 cargo run --example export -- 1.0.0`"
        ));
    }
}
