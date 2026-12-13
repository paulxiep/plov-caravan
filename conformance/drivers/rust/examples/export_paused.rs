//! Exports the described `Conformance` to a path, pausing at a point of the
//! export, for tests that overlap it with other commands writing the same
//! description file:
//!
//! `export_paused <path> <version|-> <point>`
//!
//! `-` means no version (the file's version is kept). `<point>` is `none`,
//! `chosen` (the version is chosen, under the description lock) or
//! `replacing` (immediately before the file is replaced, after the second
//! read). At the point it prints `paused`, and waits for one line on its
//! input before going on. When another command holds the description lock it
//! prints `waiting`, once. At the end it prints `done <version>`, the version
//! the file then states, and exits 0, or `refused <the error>` and exits 1.
//!
//! It runs in an ordinary build:
//! `cargo build --manifest-path conformance/drivers/rust/Cargo.toml --example export_paused`.

use std::io::{BufRead as _, Write as _};
use std::path::PathBuf;

use caravan_rpc::__macro_support::export::{Step, export_watched};

#[path = "../src/described/mod.rs"]
#[allow(dead_code)] // the export reads only the trait's declarations
mod described;

fn say(line: &str) {
    let mut out = std::io::stdout().lock();
    let _ = writeln!(out, "{line}");
    let _ = out.flush();
}

fn main() {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let [path, version, point] = &args[..] else {
        eprintln!("usage: export_paused <path> <version|-> <none|chosen|replacing>");
        std::process::exit(2);
    };
    let version = (version != "-").then_some(version.as_str());
    let pause = match point.as_str() {
        "none" => None,
        "chosen" => Some(Step::Chosen),
        "replacing" => Some(Step::Replacing),
        other => {
            eprintln!("no point {other}: none, chosen or replacing");
            std::process::exit(2);
        }
    };
    let path = PathBuf::from(path);
    let mut waited = false;
    let mut paused = false;
    // The version written or kept: given, or the one the file states when
    // the export chooses it, read under the lock.
    let mut chosen = version.map(String::from);
    let outcome = export_watched::<dyn described::Conformance>(&path, version, &mut |step| {
        if step == Step::Waiting && !waited {
            waited = true;
            say("waiting");
        }
        if step == Step::Chosen && version.is_none() {
            chosen = std::fs::read(&path)
                .ok()
                .and_then(|bytes| serde_json::from_slice::<serde_json::Value>(&bytes).ok())
                .and_then(|v| v.get("version").and_then(|v| v.as_str()).map(String::from));
        }
        if Some(step) == pause && !paused {
            paused = true;
            say("paused");
            let mut line = String::new();
            let _ = std::io::stdin().lock().read_line(&mut line);
        }
    });
    match outcome {
        Ok(_) => say(&format!("done {}", chosen.unwrap_or_default())),
        Err(e) => {
            say(&format!("refused {e}"));
            std::process::exit(1);
        }
    }
}
