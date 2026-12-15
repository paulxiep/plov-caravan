pub mod sample {
    caravan_rpc::include_interface!("sample.interface.json", caller);
}

#[caravan_rpc::wagon]
pub trait Orders: Send + Sync {
    fn place(&self, item: String) -> Result<String, caravan_rpc::RpcError>;
}
