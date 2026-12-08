// Types a `#[wagon]` trait names by `super::` paths, one or more levels up,
// keep resolving: every generated item that names them stays in the
// declaring module, where the paths were written.
use caravan_rpc::{ClientOptions, client_with};

pub mod shared {
    pub type Label = String;
}

pub mod outer {
    pub mod errors {
        #[derive(Debug)]
        pub struct LedgerError(pub caravan_rpc::RpcError);

        impl From<caravan_rpc::RpcError> for LedgerError {
            fn from(e: caravan_rpc::RpcError) -> Self {
                Self(e)
            }
        }

        impl std::fmt::Display for LedgerError {
            fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                write!(f, "{}", self.0)
            }
        }
    }

    pub mod inner {
        use caravan_rpc::wagon;

        #[wagon]
        pub trait Ledger: Send + Sync {
            async fn label(
                &self,
                name: super::super::shared::Label,
                #[default = None] suffix: Option<super::super::shared::Label>,
            ) -> Result<super::super::shared::Label, super::errors::LedgerError>;
        }
    }
}

#[allow(dead_code)]
async fn wire_call() -> Result<String, Box<dyn std::error::Error>> {
    use outer::inner::Ledger as _;
    let ledger = client_with::<outer::inner::LedgerHttpClient>(
        ClientOptions::new().url("http://127.0.0.1:9"),
    )?;
    let sent: Result<shared::Label, outer::errors::LedgerError> =
        ledger.label_call("a".to_string()).suffix(Some("b".to_string())).send().await;
    let _ = ledger.label("a".to_string(), None).await;
    Ok(sent.map_err(|e| e.0)?)
}

fn main() {}
