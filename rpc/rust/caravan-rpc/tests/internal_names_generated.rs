//! The wagon `include_interface!` generates from the internal-names
//! description (`internal_names.rs`): its methods, parameters, types, fields,
//! enum values and errors are named after the generated code's own former
//! names.

#![cfg(all(feature = "client", feature = "server"))]

mod exported;

include!("internal_names/common.rs");

mod generated {
    caravan_rpc::include_interface!("matrix/internal-names.interface.json");
}

use generated::{ArgsError, Names};

/// A value of one type as the same wire value of another.
fn convert<A: Serialize, B: serde::de::DeserializeOwned>(a: A) -> B {
    serde_json::from_value(serde_json::to_value(a).unwrap()).unwrap()
}

struct GeneratedProvider;

#[async_trait]
impl Names for GeneratedProvider {
    async fn method(
        &self,
        method: i64,
        args: i64,
        client: generated::Method,
        remote: i64,
        over: generated::Kind,
        construct_client: i64,
        wire_name: i64,
        value: i64,
        result: i64,
        e: i64,
        err: i64,
        ok: i64,
        out: i64,
        inner: i64,
        request: i64,
        response: i64,
        this: i64,
        raw: i64,
        map: i64,
        target: i64,
        send: i64,
    ) -> Result<Vec<i64>, RpcError> {
        Ok(method_body(
            method, args, convert(client), remote, convert(over), construct_client, wire_name,
            value, result, e, err, ok, out, inner, request, response, this, raw, map, target, send,
        ))
    }
    async fn args(&self, args: generated::Kind) -> Result<generated::Kind, ArgsError> {
        match args_body(convert(args)) {
            Ok(kind) => Ok(convert(kind)),
            Err(Args::Remote { message, details }) => {
                Err(ArgsError::Remote { message, details: convert(details) })
            }
            Err(Args::Client { message }) => Err(ArgsError::Client { message }),
            Err(Args::Other(e)) => Err(ArgsError::Other(e)),
        }
    }
    async fn client(&self) -> Result<generated::Method, RpcError> {
        Ok(convert(client_body()))
    }
    async fn remote(&self, remote: i64) -> Result<i64, RpcError> {
        Ok(remote)
    }
    async fn over(&self) -> Result<(), RpcError> {
        Ok(())
    }
    async fn construct_client(&self) -> Result<(), RpcError> {
        Ok(())
    }
    async fn wire_name(&self) -> Result<(), RpcError> {
        Ok(())
    }
    async fn send(&self, send: i64) -> Result<i64, RpcError> {
        Ok(send)
    }
    async fn value(&self, value: i64) -> Result<i64, RpcError> {
        Ok(value)
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn a_generated_wagon_takes_the_internal_names() {
    provide::<dyn Names>(std::sync::Arc::new(GeneratedProvider));
    let url = serve(Mount::new().interface::<dyn Names>());
    let options = || ClientOptions::new().url(&url);
    let client = client_with::<generated::NamesHttpClient>(options()).unwrap();
    let method: generated::Method = convert(client_body());
    check!(&client, generated::Kind, method.clone(), ArgsError, await);
    let dynamic = client_with::<dyn Names>(options()).unwrap();
    assert_eq!(dynamic.remote(3).await.unwrap(), 3);
    exports_the_description::<dyn Names>();
}
