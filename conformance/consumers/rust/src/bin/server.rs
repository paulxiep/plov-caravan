//! Serves what `CARAVAN_RPC_ROLE` names (`serve:Orchard,Tally`) through `run`.

#[tokio::main]
async fn main() {
    caravan_consumer::provide_all();
    if let Err(e) = caravan_rpc::run(|| async { Ok::<(), String>(()) }).await {
        eprintln!("{e}");
        std::process::exit(1);
    }
}
