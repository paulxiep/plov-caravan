// Bytes written as JSON must be padded standard base64 with zero unused
// bits: the build says so, as an export would, rather than only that the
// value differs from the file's.
use caravan_rpc::wagon;

#[wagon(description = "../descriptions/bytes-spelled.interface.json")]
pub trait Spelled: Send + Sync {
    fn run(
        &self,
        #[default(json = "\"QQ\"")] a: caravan_rpc::Bytes,
        #[default(json = "\"-_8=\"")] b: caravan_rpc::Bytes,
        #[default = b"Hi"] c: caravan_rpc::Bytes,
    ) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
