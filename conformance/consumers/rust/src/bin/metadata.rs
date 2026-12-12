//! Prints the metadata each wagon of this crate registered, one line each.

// The registrations are in the library; a binary that names nothing from it
// would not link it, and would see none of them.
use caravan_consumer as _;

fn main() {
    for name in ["Bell", "Cache", "Orchard", "Tally"] {
        match caravan_rpc::wagon_metadata(name) {
            Some(m) => println!(
                "{} local_only={} version={}",
                m.interface_name,
                m.local_only,
                m.version.unwrap_or("none")
            ),
            None => println!("{name} not registered"),
        }
    }
}
