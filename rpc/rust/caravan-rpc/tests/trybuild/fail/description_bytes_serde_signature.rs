// A `Vec<u8>` in a parameter or a result is bytes on the wire where the
// signature spells it, itself or inside `Option`, `Vec`, `HashMap` and
// `BTreeMap`. Behind a `Box` or a type alias, or spelled with a path, the
// codec cannot see it and Serde writes a list of integers, so it is refused.
// The description states bytes in each place (`Box`, an alias and a path all
// describe as bytes); `Fine` shows the spellings that are carried as bytes.
use caravan_rpc::{RpcError, wagon};

pub type Raw = Vec<u8>;

#[wagon(description = "../descriptions/serde-bytes.interface.json")]
pub trait Uploads: Send + Sync {
    fn boxed(&self, data: Box<Vec<u8>>) -> Result<Box<Vec<u8>>, RpcError>;
    fn alias(&self, data: Raw) -> Result<Raw, RpcError>;
    fn listed(&self, data: Vec<Box<Vec<u8>>>) -> Result<Option<Box<Vec<u8>>>, RpcError>;
    fn spelled(&self, data: Vec<core::primitive::u8>) -> Result<(), RpcError>;
    fn fine(&self, data: Option<Vec<Vec<u8>>>, borrowed: &[u8]) -> Result<Vec<u8>, RpcError>;
}

fn main() {}
