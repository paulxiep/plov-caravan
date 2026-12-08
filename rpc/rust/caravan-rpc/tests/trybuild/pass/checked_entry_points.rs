// The checked entry points a downstream crate uses instead: a wire client
// from `client_with` (call builders leave optional arguments off the wire),
// serving through `Serve`, and mounting.
use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, Serve, client_with, wagon};

#[wagon]
pub trait Ledger: Send + Sync {
    fn balance(&self, #[default = 0] floor: i64) -> Result<i64, RpcError>;
}

#[allow(dead_code)]
async fn uses() -> Result<(), Box<dyn std::error::Error>> {
    let ledger = client_with::<LedgerHttpClient>(ClientOptions::new().url("http://127.0.0.1:9"))?;
    let _ = ledger.balance_call().send();
    let _ = client_with::<dyn Ledger>(ClientOptions::new())?;
    let _mounted = Mount::new().interface::<dyn Ledger>().build()?;
    Serve::new().interface::<dyn Ledger>().run().await?;
    Ok(())
}

fn main() {}
