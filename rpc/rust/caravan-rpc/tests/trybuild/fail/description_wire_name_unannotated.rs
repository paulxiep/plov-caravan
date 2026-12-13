// Nothing is un-escaped implicitly: without `#[wire(name = "self")]`, the
// method `self_` has the wire name `self_`, and the description's `self` is
// not implemented.
use caravan_rpc::wagon;

#[wagon(
    description = "../../../../../../conformance/wire/testdata/canonical/accept/reserved-names.interface.json"
)]
pub trait Names: Send + Sync {
    fn call(
        &self,
        #[wire(name = "self")] self_: String,
        cls: bool,
    ) -> Result<String, caravan_rpc::RpcError>;
    fn r#move(&self, from: String, to: String) -> Result<String, caravan_rpc::RpcError>;
    fn put(&self, self_: i64, from_: String) -> Result<String, caravan_rpc::RpcError>;
    fn self_(&self) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
