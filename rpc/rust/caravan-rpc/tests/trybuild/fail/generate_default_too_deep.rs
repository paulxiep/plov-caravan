// A valid description whose parameter default nests deeper than a
// `#[default(json = "...")]` carries: refused, naming the file and the
// parameter.
caravan_rpc::include_interface!(
    "../../../../../../conformance/wire/testdata/canonical/accept/nesting-256.interface.json"
);

fn main() {}
