// A valid description whose result nests far deeper than Rust typed bindings
// support: refused by the rule `#[wagon]` applies and in its words, naming the
// file and the declaration, before any Rust type is written for it.
caravan_rpc::include_interface!(
    "../../../../../../conformance/wire/testdata/canonical/accept/nesting-type-limit.interface.json"
);

fn main() {}
