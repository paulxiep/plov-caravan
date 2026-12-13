//! Writes the description of the described `Conformance` from its Rust trait,
//! as an SDK user's export example does. The trait names the kit's published
//! file, so the export overwrites that file; the verifier runs it in its own
//! working copy, from a separate target directory, and compares the result
//! with the published bytes:
//!
//! `CARAVAN_EXPORT=1 cargo run --example export_described -- 1.2.0`

#[path = "../src/described/mod.rs"]
#[allow(dead_code)] // the export reads only the trait's declarations
mod described;

fn main() {
    let version = std::env::args().nth(1);
    match caravan_rpc::export::<dyn described::Conformance>(version.as_deref()) {
        Ok(path) => println!("wrote {}", path.display()),
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(1);
        }
    }
}
