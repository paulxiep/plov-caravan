// The macro takes one string literal.
mod a {
    caravan_rpc::include_interface!();
}

mod b {
    const PATH: &str = "../../generate/calls.interface.json";
    caravan_rpc::include_interface!(PATH);
}

mod c {
    caravan_rpc::include_interface!("../../generate/calls.interface.json", "again");
}

fn main() {}
