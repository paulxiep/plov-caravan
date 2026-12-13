// One level past the limit: a parameter whose path counts 30 list, map and
// nullable levels and then enters a struct, 31 in all. The same description
// one level shallower is `tests/generate/depth-mixed.interface.json`, which
// generates and exports back unchanged.
caravan_rpc::include_interface!("../../generate/invalid/depth-31.interface.json");

fn main() {}
