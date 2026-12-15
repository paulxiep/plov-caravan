use caravan_rpc::include_interface;

macro_rules! include_interface {
    ($path:literal) => {};
}

include_interface!("sample.interface.json");
