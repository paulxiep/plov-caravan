// A method's declared errors are an enum.
use caravan_rpc::WagonError;

#[derive(Debug, WagonError)]
pub struct ChargeError {
    pub message: String,
}

fn main() {}
