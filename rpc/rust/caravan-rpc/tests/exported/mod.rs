//! Every description an export test writes is read by a real reader.
//!
//! The reader is the macro crate's own (`caravan-rpc-macros/src/description`),
//! compiled into the test binary from its source: the code that reads a
//! description at build time, here run on the exported bytes. A test exports
//! through [`export_to`] (or checks a file another process wrote with
//! [`accepted`]), so a description the exporter writes and a reader refuses
//! fails the test that wrote it.
//!
//! When `CARAVAN_EXPORTED_DIR` names a directory, a copy of every exported
//! file is also kept there, under a name of its own, so that another reader
//! can check the same bytes afterwards; the conformance kit's
//! `describe check` is run over them that way.

#![allow(dead_code)]

use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};

use caravan_rpc::ExportError;
use caravan_rpc::__macro_support::export::Described;

#[path = "../../../caravan-rpc-macros/src/description/mod.rs"]
#[allow(dead_code, unused_imports, clippy::all)]
mod reader;

/// `caravan_rpc`'s `export_to`, followed by the reader's check of what it
/// wrote.
pub fn export_to<T: ?Sized + Described>(
    path: &Path,
    version: Option<&str>,
) -> Result<PathBuf, ExportError> {
    let wrote = caravan_rpc::__macro_support::export::export_to::<T>(path, version)?;
    accepted(&wrote);
    Ok(wrote)
}

/// Read the description at `path` with the reader and panic, naming the rule,
/// the line and the column, if it refuses the file. Returns the bytes.
pub fn accepted(path: &Path) -> Vec<u8> {
    let bytes = std::fs::read(path).unwrap_or_else(|e| panic!("{}: {e}", path.display()));
    if let Err(fault) = reader::read(&bytes) {
        panic!(
            "{}: the exporter wrote a description the reader refuses: {}:{}: {}: {}\n{}",
            path.display(),
            fault.line,
            fault.column,
            fault.rule,
            fault.message,
            String::from_utf8_lossy(&bytes)
        );
    }
    keep(&bytes);
    bytes
}

/// The reader's verdict on `bytes`: `Ok(())`, or the rule it refuses them
/// under.
pub fn verdict(bytes: &[u8]) -> Result<(), &'static str> {
    reader::read(bytes).map(|_| ()).map_err(|fault| fault.rule)
}

/// The rules whose faults a description formatter repairs, as the reader
/// lists them.
pub fn formattable_rules() -> Vec<&'static str> {
    reader::rule::FORMATTABLE.to_vec()
}

/// Keep a copy of `bytes` in `CARAVAN_EXPORTED_DIR`, if it is set.
fn keep(bytes: &[u8]) {
    static KEPT: AtomicU64 = AtomicU64::new(0);
    let Some(dir) = std::env::var_os("CARAVAN_EXPORTED_DIR") else {
        return;
    };
    let dir = PathBuf::from(dir);
    std::fs::create_dir_all(&dir).unwrap_or_else(|e| panic!("{}: {e}", dir.display()));
    let binary = std::env::current_exe()
        .ok()
        .and_then(|p| p.file_stem().map(|s| s.to_string_lossy().into_owned()))
        .unwrap_or_default();
    let name = format!(
        "{binary}-{}-{}.interface.json",
        std::process::id(),
        KEPT.fetch_add(1, Ordering::Relaxed)
    );
    std::fs::write(dir.join(&name), bytes).unwrap_or_else(|e| panic!("{name}: {e}"));
}
