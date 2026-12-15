// The second argument can only be `caller`, and there is no third.
mod wrong {
    caravan_rpc::include_interface!("../../caller/billing.interface.json", provider);
}

mod third {
    caravan_rpc::include_interface!("../../caller/billing.interface.json", caller, caller);
}

fn main() {}
