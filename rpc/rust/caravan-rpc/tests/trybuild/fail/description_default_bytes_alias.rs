// Through an alias of `Bytes`, a byte string is the bytes the alias's type
// is found to be, and they are compared with the file's: `b"Hi"` is the
// file's `SGk=`, and `b"Ho"` is not.
use caravan_rpc::{Bytes, wagon};

pub type B = Bytes;

#[wagon(description = "../descriptions/bytes-spelled.interface.json")]
pub trait Spelled: Send + Sync {
    fn run(
        &self,
        #[default(json = "\"QQ==\"")] a: B,
        #[default = b"\xfb\xff"] b: B,
        #[default = b"Ho"] c: B,
    ) -> Result<String, caravan_rpc::RpcError>;
}

fn main() {}
