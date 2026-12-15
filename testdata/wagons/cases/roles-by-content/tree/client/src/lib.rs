//! Provides neither interface, but declares both: no marker here says "caller".

pub mod sample {
    caravan_rpc::include_interface!("sample.interface.json");
}

#[caravan_rpc::wagon]
pub trait Audit: Send + Sync {
    fn record(&self, entry: String) -> Result<(), caravan_rpc::RpcError>;
}
