// Types a `#[wagon]` trait names by `self::` paths keep resolving: every
// generated item that names them stays in the declaring module, where the
// paths were written.
use caravan_rpc::{ClientOptions, RpcError, client_with};

pub mod billing {
    use caravan_rpc::{RpcError, wagon};

    pub mod units {
        pub type Cents = i64;
        pub type Memo = String;
    }

    #[wagon]
    pub trait Ledger: Send + Sync {
        fn charge(
            &self,
            amount: self::units::Cents,
            #[default = 0] tip: self::units::Cents,
            memo: Option<self::units::Memo>,
        ) -> Result<Vec<self::units::Cents>, RpcError>;
    }
}

#[allow(dead_code)]
fn wire_call() -> Result<Vec<i64>, Box<dyn std::error::Error>> {
    use billing::Ledger as _;
    let ledger = client_with::<billing::LedgerHttpClient>(
        ClientOptions::new().url("http://127.0.0.1:9"),
    )?;
    let sent: Result<Vec<billing::units::Cents>, RpcError> =
        ledger.charge_call(500, None).tip(25).send();
    let _ = ledger.charge(500, 0, Some("lunch".to_string()));
    Ok(sent?)
}

fn main() {}
