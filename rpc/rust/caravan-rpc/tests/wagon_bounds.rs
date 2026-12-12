//! A `#[wagon]` trait may declare the supertraits and `where` clauses its
//! generated clients satisfy: `Any`, a marker trait with a blanket impl and
//! `Unpin` as supertraits, `where Self: 'static` on the trait, and
//! `where Self: Send` or `where String: Clone` on a method. Each trait below,
//! sync and async, with a description and without, is served and each of its
//! methods called, through the client and through `dyn Trait`.

#![cfg(all(feature = "client", feature = "server"))]

use std::any::Any;
use std::net::TcpListener;
use std::sync::Arc;

use caravan_rpc::__macro_support::async_trait::async_trait;
use caravan_rpc::mount::Mount;
use caravan_rpc::{ClientOptions, RpcError, client_with, provide, wagon};

/// A marker trait every type has.
pub trait Marker {}

impl<T: ?Sized> Marker for T {}

#[wagon(description = "matrix/bounds-any-sync.interface.json")]
pub trait AnySync: Any + Send + Sync
where
    Self: 'static,
{
    fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon(description = "matrix/bounds-any-async.interface.json")]
pub trait AnyAsync: Any + Send + Sync
where
    Self: 'static,
{
    async fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    async fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    async fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon(description = "matrix/bounds-marker-sync.interface.json")]
pub trait MarkerSync: Marker + Send + Sync
where
    Self: 'static,
{
    fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon(description = "matrix/bounds-marker-async.interface.json")]
pub trait MarkerAsync: Marker + Send + Sync
where
    Self: 'static,
{
    async fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    async fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    async fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon(description = "matrix/bounds-unpin-sync.interface.json")]
pub trait UnpinSync: Unpin + Send + Sync
where
    Self: 'static,
{
    fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon(description = "matrix/bounds-unpin-async.interface.json")]
pub trait UnpinAsync: Unpin + Send + Sync
where
    Self: 'static,
{
    async fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    async fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    async fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon]
pub trait BareAnySync: Any + Send + Sync
where
    Self: 'static,
{
    fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon]
pub trait BareAnyAsync: Any + Send + Sync
where
    Self: 'static,
{
    async fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    async fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    async fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon]
pub trait BareMarkerSync: Marker + Send + Sync
where
    Self: 'static,
{
    fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon]
pub trait BareMarkerAsync: Marker + Send + Sync
where
    Self: 'static,
{
    async fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    async fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    async fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon]
pub trait BareUnpinSync: Unpin + Send + Sync
where
    Self: 'static,
{
    fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

#[wagon]
pub trait BareUnpinAsync: Unpin + Send + Sync
where
    Self: 'static,
{
    async fn echo(&self, text: String, #[default = 2] times: i64) -> Result<String, RpcError>;
    async fn sent(&self) -> Result<String, RpcError>
    where
        Self: Send;
    async fn cloned(&self) -> Result<String, RpcError>
    where
        String: Clone;
}

pub struct Provider;

macro_rules! provider {
    ($($name:ident)*; async $($async_name:ident)*) => {
        $(
            impl $name for Provider {
                fn echo(&self, text: String, times: i64) -> Result<String, RpcError> {
                    Ok(text.repeat(times as usize))
                }
                fn sent(&self) -> Result<String, RpcError> {
                    Ok(format!("{} sent", stringify!($name)))
                }
                fn cloned(&self) -> Result<String, RpcError> {
                    Ok(format!("{} cloned", stringify!($name)))
                }
            }
        )*
        $(
            #[async_trait]
            impl $async_name for Provider {
                async fn echo(&self, text: String, times: i64) -> Result<String, RpcError> {
                    Ok(text.repeat(times as usize))
                }
                async fn sent(&self) -> Result<String, RpcError> {
                    Ok(format!("{} sent", stringify!($async_name)))
                }
                async fn cloned(&self) -> Result<String, RpcError> {
                    Ok(format!("{} cloned", stringify!($async_name)))
                }
            }
        )*
    };
}

provider!(AnySync MarkerSync UnpinSync BareAnySync BareMarkerSync BareUnpinSync;
    async AnyAsync MarkerAsync UnpinAsync BareAnyAsync BareMarkerAsync BareUnpinAsync);

/// Serve every trait, with no authentication, and return the URL.
fn serve() -> String {
    macro_rules! mount {
        ($($name:ident)*) => {{
            let mut mount = Mount::new();
            $(
                provide::<dyn $name>(Arc::new(Provider));
                mount = mount.interface::<dyn $name>();
            )*
            mount
        }};
    }
    let mount = mount!(
        AnySync MarkerSync UnpinSync BareAnySync BareMarkerSync BareUnpinSync
        AnyAsync MarkerAsync UnpinAsync BareAnyAsync BareMarkerAsync BareUnpinAsync
    );
    // SAFETY: called before any other thread of this process starts.
    unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
    let mounted = mount.build().expect("the serving checks pass");
    let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
    let port = listener.local_addr().expect("address").port();
    listener.set_nonblocking(true).expect("non-blocking");
    std::thread::spawn(move || {
        let runtime = tokio::runtime::Builder::new_multi_thread()
            .enable_all()
            .build()
            .expect("runtime");
        runtime.block_on(async move {
            let listener = tokio::net::TcpListener::from_std(listener).expect("listener");
            axum::serve(listener, mounted.routes::<()>()).await.expect("serve");
        });
    });
    format!("http://127.0.0.1:{port}")
}

#[test]
fn every_bound_is_served_and_called() {
    let url = serve();
    let options = || ClientOptions::new().url(&url);
    let mut calls = 0;

    macro_rules! sync_calls {
        ($($name:ident $client:ident),*) => {$(
            let client = client_with::<$client>(options()).expect("the client");
            assert_eq!(client.echo("ab".into(), 3).unwrap(), "ababab");
            assert_eq!(client.echo_call("ab".into()).send().unwrap(), "abab");
            assert_eq!(client.sent().unwrap(), concat!(stringify!($name), " sent"));
            assert_eq!(client.cloned().unwrap(), concat!(stringify!($name), " cloned"));
            let dynamic = client_with::<dyn $name>(options()).expect("the client");
            assert_eq!(dynamic.sent().unwrap(), concat!(stringify!($name), " sent"));
            assert_eq!(dynamic.cloned().unwrap(), concat!(stringify!($name), " cloned"));
            calls += 6;
        )*};
    }
    sync_calls!(
        AnySync AnySyncHttpClient,
        MarkerSync MarkerSyncHttpClient,
        UnpinSync UnpinSyncHttpClient,
        BareAnySync BareAnySyncHttpClient,
        BareMarkerSync BareMarkerSyncHttpClient,
        BareUnpinSync BareUnpinSyncHttpClient
    );

    let runtime = tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()
        .expect("runtime");
    runtime.block_on(async {
        macro_rules! async_calls {
            ($($name:ident $client:ident),*) => {$(
                let client = client_with::<$client>(options()).expect("the client");
                assert_eq!(client.echo("ab".into(), 3).await.unwrap(), "ababab");
                assert_eq!(client.echo_call("ab".into()).send().await.unwrap(), "abab");
                assert_eq!(client.sent().await.unwrap(), concat!(stringify!($name), " sent"));
                assert_eq!(client.cloned().await.unwrap(), concat!(stringify!($name), " cloned"));
                let dynamic = client_with::<dyn $name>(options()).expect("the client");
                assert_eq!(dynamic.sent().await.unwrap(), concat!(stringify!($name), " sent"));
                assert_eq!(dynamic.cloned().await.unwrap(), concat!(stringify!($name), " cloned"));
                calls += 6;
            )*};
        }
        async_calls!(
            AnyAsync AnyAsyncHttpClient,
            MarkerAsync MarkerAsyncHttpClient,
            UnpinAsync UnpinAsyncHttpClient,
            BareAnyAsync BareAnyAsyncHttpClient,
            BareMarkerAsync BareMarkerAsyncHttpClient,
            BareUnpinAsync BareUnpinAsyncHttpClient
        );
    });
    assert_eq!(calls, 12 * 6);
}
