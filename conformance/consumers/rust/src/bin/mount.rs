//! Builds the wire routes of `Orchard` for an application's own axum server,
//! and prints what `Mount::build` returned.

use caravan_rpc::BuildError;
use caravan_rpc::mount::Mount;

fn main() {
    caravan_consumer::provide_all();
    match Mount::new()
        .interface::<dyn caravan_consumer::Orchard>()
        .build()
    {
        Ok(_) => println!("mount: built"),
        Err(e @ BuildError::ExportBuild { .. }) => {
            if let BuildError::ExportBuild { wagon, .. } = &e {
                println!("mount: export build, wagon {wagon}");
            }
            println!("{e}");
        }
        Err(e) => {
            println!("mount: {e}");
            std::process::exit(1);
        }
    }
}
