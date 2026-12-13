//! A name an author or a description gives cannot collide with a name the
//! macros use in the code they generate.
//!
//! Every method, parameter, type, field, enum value and declared error of
//! `tests/internal_names/common.rs` is named after an identifier the
//! generated code once bound or declared without the `__caravan` prefix
//! (`method`, `args`, `client`, `remote`, `over`, `construct_client`,
//! `wire_name`, `Method`) or after a local name a reader would expect there
//! (`value`, `result`, `e`, `err`, `ok`, `out`, `inner`, `request`,
//! `response`, `this`, `send`, `raw`, `map`, `target`). Here: the described
//! wagon, sync, and wagons without a description, sync and async;
//! `internal_names_async.rs` holds the described async wagon and
//! `internal_names_generated.rs` the one `include_interface!` generates from
//! the same description. Each is served and called with every argument
//! supplied and with the defaults left out, and each described one exports
//! the description.

#![cfg(all(feature = "client", feature = "server"))]

mod exported;

include!("internal_names/common.rs");

names_trait!(described Names);
names_impl!(Names, []);
names_trait!(bare NamesSync);
names_impl!(NamesSync, []);
names_trait!(bare NamesAsync async);
names_impl!(NamesAsync, [#[async_trait]] async);

fn url() -> &'static str {
    static URL: std::sync::OnceLock<String> = std::sync::OnceLock::new();
    URL.get_or_init(|| {
        provide::<dyn Names>(Arc::new(Provider));
        provide::<dyn NamesSync>(Arc::new(Provider));
        provide::<dyn NamesAsync>(Arc::new(Provider));
        serve(
            Mount::new()
                .interface::<dyn Names>()
                .interface::<dyn NamesSync>()
                .interface::<dyn NamesAsync>(),
        )
    })
}

#[test]
fn sync_wagons_take_the_internal_names() {
    let options = || ClientOptions::new().url(url());
    check!(&client_with::<NamesHttpClient>(options()).unwrap(), Kind, client_body(), Args);
    check!(&client_with::<NamesSyncHttpClient>(options()).unwrap(), Kind, client_body(), Args);
    let dynamic = client_with::<dyn Names>(options()).unwrap();
    assert_eq!(dynamic.remote(3).unwrap(), 3);
    assert_eq!(dynamic.client().unwrap(), client_body());
}

#[tokio::test(flavor = "multi_thread")]
async fn an_async_wagon_without_a_description_takes_the_internal_names() {
    let options = ClientOptions::new().url(url());
    check!(&client_with::<NamesAsyncHttpClient>(options).unwrap(), Kind, client_body(), Args, await);
}

#[test]
fn the_export_is_the_description() {
    exports_the_description::<dyn Names>();
}

use std::sync::Arc;
