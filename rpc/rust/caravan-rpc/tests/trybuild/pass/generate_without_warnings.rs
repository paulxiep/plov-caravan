// Generated code builds without a warning in a binary that uses only part of
// it, for descriptions whose names are keywords, collide with other items or
// with the prelude, and nest as deep as allowed; and a provider implements a
// generated trait with nothing but the trait in scope.
#![deny(warnings)]

mod calls {
    caravan_rpc::include_interface!("../../generate/calls.interface.json");
}

mod keywords {
    caravan_rpc::include_interface!("../../generate/keywords.interface.json");
}

mod collisions {
    caravan_rpc::include_interface!("../../generate/collisions.interface.json");
}

mod reserved {
    caravan_rpc::include_interface!("../../generate/reserved-types.interface.json");
}

mod prelude {
    caravan_rpc::include_interface!("../../generate/prelude.interface.json");
}

mod deep {
    caravan_rpc::include_interface!("../../generate/depth-mixed.interface.json");
}

mod graphs {
    caravan_rpc::include_interface!("../../generate/recursion.interface.json");
}

struct Pinger;

#[caravan_rpc::__macro_support::async_trait::async_trait]
impl calls::Calls for Pinger {
    async fn bytes(&self, data: caravan_rpc::Bytes) -> Result<caravan_rpc::Bytes, caravan_rpc::RpcError> {
        Ok(data)
    }

    async fn defaults(
        &self,
        text: String,
        _count: i64,
        _label: Option<String>,
        _mode: calls::Mode,
        _filter: calls::Filter,
        _blob: caravan_rpc::Bytes,
        _tags: Vec<String>,
        _after: String,
    ) -> Result<String, caravan_rpc::RpcError> {
        Ok(text)
    }

    async fn echo(&self, value: calls::Presence) -> Result<calls::Presence, caravan_rpc::RpcError> {
        Ok(value)
    }

    async fn fail(&self, code: String) -> Result<String, calls::FailError> {
        Err(calls::FailError::Plain { message: code })
    }

    async fn ping(&self) -> Result<(), caravan_rpc::RpcError> {
        Ok(())
    }
}

fn main() {
    caravan_rpc::provide::<dyn calls::Calls>(std::sync::Arc::new(Pinger));
}
