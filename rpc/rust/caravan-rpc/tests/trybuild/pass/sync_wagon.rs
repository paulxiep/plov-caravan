use std::fmt;

use caravan_rpc::{BlobError, BlobStore, MessageQueue, QueueError, RpcError, wagon};
use serde_json::Value;

#[derive(Debug)]
pub enum SampleError {
    Invalid,
    Rpc(RpcError),
}

impl fmt::Display for SampleError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            SampleError::Invalid => f.write_str("invalid"),
            SampleError::Rpc(e) => write!(f, "{e}"),
        }
    }
}

impl From<RpcError> for SampleError {
    fn from(e: RpcError) -> Self {
        SampleError::Rpc(e)
    }
}

#[wagon]
pub trait SyncService: Send + Sync {
    fn echo(&self, text: &str, #[default = 1] count: i64) -> Result<String, SampleError>;
    fn hash_bytes(&self, data: &[u8]) -> Result<Vec<u8>, SampleError>;
    fn batch(&self, items: &[&str], meta: &Value) -> Result<Vec<String>, SampleError>;
}

fn check_resource_traits() {
    fn assert_blob<T: BlobStore + ?Sized>() {}
    fn assert_queue<T: MessageQueue + ?Sized>() {}
    fn assert_from_rpc<E: From<RpcError> + fmt::Display>() {}

    assert_blob::<dyn BlobStore>();
    assert_queue::<dyn MessageQueue>();
    assert_from_rpc::<BlobError>();
    assert_from_rpc::<QueueError>();
}

fn main() {
    check_resource_traits();
}
