//! Builds the function handler of `Orchard`, as a Lambda Function URL entry
//! does at its cold start, and prints what `FunctionAdapter::build` returned.

use caravan_rpc::BuildError;
use caravan_rpc::function::FunctionAdapter;

fn main() {
    caravan_consumer::provide_all();
    match FunctionAdapter::new()
        .interface::<dyn caravan_consumer::Orchard>()
        .build()
    {
        Ok(_) => println!("function: built"),
        Err(e @ BuildError::ExportBuild { .. }) => {
            if let BuildError::ExportBuild { wagon, .. } = &e {
                println!("function: export build, wagon {wagon}");
            }
            println!("{e}");
        }
        Err(e) => {
            println!("function: {e}");
            std::process::exit(1);
        }
    }
}
