//! The described async wagon of the internal-names tests
//! (`internal_names.rs`).

#![cfg(all(feature = "client", feature = "server"))]

mod exported;

include!("internal_names/common.rs");

names_trait!(described Names async);
names_impl!(Names,[#[async_trait]] async);

#[tokio::test(flavor = "multi_thread")]
async fn a_described_async_wagon_takes_the_internal_names() {
    provide::<dyn Names>(std::sync::Arc::new(Provider));
    let url = serve(Mount::new().interface::<dyn Names>());
    let options = || ClientOptions::new().url(&url);
    check!(&client_with::<NamesHttpClient>(options()).unwrap(), Kind, client_body(), Args, await);
    let dynamic = client_with::<dyn Names>(options()).unwrap();
    assert_eq!(dynamic.remote(3).await.unwrap(), 3);
    exports_the_description::<dyn Names>();
}
