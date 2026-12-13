//! Calls `Orchard` and `Tally` at the address given as the first argument and
//! prints one line per call; exits 1 unless every call gave the expected answer.

fn main() {
    let url = std::env::args().nth(1).expect("usage: caller <base address>");
    let orchard = caravan_consumer::call_orchard(&url);
    let runtime = tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()
        .expect("a runtime");
    let tally = runtime.block_on(caravan_consumer::call_tally(&url));
    if !(orchard && tally) {
        std::process::exit(1);
    }
}
