// The path is relative to the source file that holds the call, never
// absolute, so that the crate builds wherever it is checked out.
caravan_rpc::include_interface!("/calls.interface.json");

fn main() {}
