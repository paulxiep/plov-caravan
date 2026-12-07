use std::fmt;

use caravan_rpc::{RpcError, WireError, wagon};

#[derive(Debug)]
pub enum AsyncErr {
    Denied,
    Rpc(RpcError),
}

impl fmt::Display for AsyncErr {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            AsyncErr::Denied => f.write_str("denied"),
            AsyncErr::Rpc(e) => write!(f, "{e}"),
        }
    }
}

impl From<RpcError> for AsyncErr {
    fn from(e: RpcError) -> Self {
        AsyncErr::Rpc(e)
    }
}

impl WireError for AsyncErr {
    fn wire_code(&self) -> String {
        match self {
            AsyncErr::Denied => "Denied".to_string(),
            AsyncErr::Rpc(e) => e.wire_code(),
        }
    }

    fn wire_message(&self) -> String {
        self.to_string()
    }
}

#[wagon]
pub trait AsyncService: Send + Sync {
    async fn run<'a>(&self, input: &'a str, #[default = None] send: Option<&'a str>) -> Result<String, AsyncErr>;
}

fn main() {}
