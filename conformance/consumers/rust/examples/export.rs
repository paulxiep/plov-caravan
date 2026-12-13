//! Writes `src/orchard.interface.json` from the code. Run it in an export
//! build: `CARAVAN_EXPORT=1 cargo run --example export -- 1.0.0`.

fn main() {
    let version = std::env::args().nth(1);
    match caravan_rpc::export::<dyn caravan_consumer::Orchard>(version.as_deref()) {
        Ok(path) => println!("wrote {}", path.display()),
        Err(e) => {
            eprintln!("{e}");
            std::process::exit(1);
        }
    }
}
