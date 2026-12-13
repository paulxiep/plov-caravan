//! The code the macros generate calls no method by a name a trait of the
//! author's could answer. Below, two traits with a blanket impl for every
//! type declare each method name that code might use, one taking `&self` and
//! one taking `self`, each returning a type no generated code expects: were
//! any generated call resolved to one of them, the build would fail. In
//! their scope are a described sync wagon, a described async wagon, a wagon
//! without a description and the wagon `include_interface!` generates, with
//! their types and declared errors; each is served and called with its
//! defaults left out, and answers a declared error.

#![cfg(all(feature = "client", feature = "server"))]

mod scope {
    use caravan_rpc::{RpcError, WagonError, WireShape, wagon};
    use serde::{Deserialize, Serialize};

    /// What a method of the traits below returns: no generated code expects
    /// it. Nothing calls them, which is the point.
    #[allow(dead_code)]
    pub struct Captured;

    macro_rules! hostile {
        ($($name:ident)*) => {
            /// Every name, taking `&self`.
            #[allow(dead_code)]
            pub trait HostileRef {
                $( fn $name(&self) -> Captured { Captured } )*
            }

            impl<T: ?Sized> HostileRef for T {}

            /// Every name, taking `self`.
            #[allow(dead_code)]
            pub trait HostileValue {
                $(
                    fn $name(self) -> Captured
                    where
                        Self: Sized,
                    {
                        Captured
                    }
                )*
            }

            impl<T: ?Sized> HostileValue for T {}
        };
    }

    hostile!(
        add_method and_then as_bytes as_deref as_ref as_slice as_str begin_method borrow build
        call chunks clone cloned collect contains convert declared_error default deref describe
        describe_errors detail dispatch_async dispatch_sync encode_wire_error end_method eq err
        expect extend field filter fmt from from_call_failure get hash insert into into_iter
        into_parts into_vec is is_none is_some iter keys len map map_err method_errors named new
        next note ok param poll push refuse remove result routes run run_call send target
        times to_owned to_string unwrap unwrap_or wire_code wire_details wire_message write_str
    );

    #[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
    pub struct Detail {
        pub code: i64,
    }

    #[derive(Debug, WagonError)]
    pub enum Failure {
        Refused { message: String, details: Detail },
        Other(RpcError),
    }

    #[wagon(description = "matrix/hostile-sync.interface.json")]
    pub trait HostileSync: Send + Sync {
        #[allow(clippy::too_many_arguments)]
        fn run(
            &self,
            text: &str,
            data: &[u8],
            tags: &[&str],
            #[default = 2] times: i64,
            #[default = None] note: Option<&str>,
            #[default = Vec::new()] chunks: &[&[u8]],
            #[default(json = "{\"code\": 7}")] detail: Detail,
        ) -> Result<Vec<String>, Failure>;
    }

    #[wagon(description = "matrix/hostile-async.interface.json")]
    pub trait HostileAsync: Send + Sync {
        #[allow(clippy::too_many_arguments)]
        async fn run(
            &self,
            text: &str,
            data: &[u8],
            tags: &[&str],
            #[default = 2] times: i64,
            #[default = None] note: Option<&str>,
            #[default = Vec::new()] chunks: &[&[u8]],
            #[default(json = "{\"code\": 7}")] detail: Detail,
        ) -> Result<Vec<String>, Failure>;
    }

    #[wagon]
    pub trait HostileBare: Send + Sync {
        #[allow(clippy::too_many_arguments)]
        fn run(
            &self,
            text: &str,
            data: &[u8],
            tags: &[&str],
            #[default = 2] times: i64,
            #[default = None] note: Option<&str>,
            #[default = &[]] chunks: &[&[u8]],
            #[default(json = "{\"code\": 7}")] detail: Detail,
        ) -> Result<Vec<String>, Failure>;
    }

    pub mod generated {
        #[allow(unused_imports)]
        use super::{HostileRef, HostileValue};

        caravan_rpc::include_interface!("matrix/hostile-generated.interface.json");
    }
}

use std::net::TcpListener;
use std::sync::Arc;

use caravan_rpc::__macro_support::async_trait::async_trait;
use caravan_rpc::mount::Mount;
use caravan_rpc::{Bytes, ClientOptions, client_with, provide};
use scope::generated::{self, HostileGenerated, RunError};
use scope::{Detail, Failure, HostileAsync, HostileBare, HostileSync};

/// What arrived, as text; the call is refused when `text` is `refuse`.
#[allow(clippy::too_many_arguments)]
fn body(
    text: &str,
    data: &[u8],
    tags: &[&str],
    times: i64,
    note: Option<&str>,
    chunks: &[&[u8]],
    code: i64,
) -> Result<Vec<String>, Detail> {
    if text == "refuse" {
        return Err(Detail { code: times });
    }
    Ok(vec![
        text.to_string(),
        format!("{data:?}"),
        tags.join(","),
        times.to_string(),
        format!("{note:?}"),
        format!("{chunks:?}"),
        code.to_string(),
    ])
}

fn failure(result: Result<Vec<String>, Detail>) -> Result<Vec<String>, Failure> {
    result.map_err(|details| Failure::Refused { message: "refused".into(), details })
}

pub struct Provider;

impl HostileSync for Provider {
    fn run(
        &self,
        text: &str,
        data: &[u8],
        tags: &[&str],
        times: i64,
        note: Option<&str>,
        chunks: &[&[u8]],
        detail: Detail,
    ) -> Result<Vec<String>, Failure> {
        failure(body(text, data, tags, times, note, chunks, detail.code))
    }
}

#[async_trait]
impl HostileAsync for Provider {
    async fn run(
        &self,
        text: &str,
        data: &[u8],
        tags: &[&str],
        times: i64,
        note: Option<&str>,
        chunks: &[&[u8]],
        detail: Detail,
    ) -> Result<Vec<String>, Failure> {
        failure(body(text, data, tags, times, note, chunks, detail.code))
    }
}

impl HostileBare for Provider {
    fn run(
        &self,
        text: &str,
        data: &[u8],
        tags: &[&str],
        times: i64,
        note: Option<&str>,
        chunks: &[&[u8]],
        detail: Detail,
    ) -> Result<Vec<String>, Failure> {
        failure(body(text, data, tags, times, note, chunks, detail.code))
    }
}

#[async_trait]
impl HostileGenerated for Provider {
    async fn run(
        &self,
        text: String,
        data: Bytes,
        tags: Vec<String>,
        times: i64,
        note: Option<String>,
        chunks: Vec<Bytes>,
        detail: generated::Detail,
    ) -> Result<Vec<String>, RunError> {
        let tags: Vec<&str> = tags.iter().map(String::as_str).collect();
        let chunks: Vec<&[u8]> = chunks.iter().map(|c| c.0.as_slice()).collect();
        body(&text, &data.0, &tags, times, note.as_deref(), &chunks, detail.code).map_err(|d| {
            RunError::Refused {
                message: "refused".into(),
                details: generated::Detail { code: d.code },
            }
        })
    }
}

fn serve() -> String {
    provide::<dyn HostileSync>(Arc::new(Provider));
    provide::<dyn HostileAsync>(Arc::new(Provider));
    provide::<dyn HostileBare>(Arc::new(Provider));
    provide::<dyn HostileGenerated>(Arc::new(Provider));
    let mount = Mount::new()
        .interface::<dyn HostileSync>()
        .interface::<dyn HostileAsync>()
        .interface::<dyn HostileBare>()
        .interface::<dyn HostileGenerated>();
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

/// What every call with its defaults left out returns.
fn defaults() -> Vec<String> {
    ["hi", "[97, 98]", "x,y", "2", "None", "[]", "7"].map(String::from).to_vec()
}

#[test]
fn generated_code_calls_no_method_a_trait_in_scope_can_answer() {
    let url = serve();
    let options = || ClientOptions::new().url(&url);

    let sync = client_with::<scope::HostileSyncHttpClient>(options()).expect("the client");
    assert_eq!(sync.run_call("hi", b"ab", &["x", "y"]).send().unwrap(), defaults());
    match sync.run_call("refuse", b"", &[]).times(5).send() {
        Err(Failure::Refused { details, .. }) => assert_eq!(details.code, 5),
        other => panic!("{other:?}"),
    }
    let bare = client_with::<scope::HostileBareHttpClient>(options()).expect("the client");
    assert_eq!(bare.run_call("hi", b"ab", &["x", "y"]).send().unwrap(), defaults());
    match bare.run_call("refuse", b"", &[]).times(5).send() {
        Err(Failure::Refused { details, .. }) => assert_eq!(details.code, 5),
        other => panic!("{other:?}"),
    }

    let runtime = tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()
        .expect("runtime");
    runtime.block_on(async {
        let described = client_with::<scope::HostileAsyncHttpClient>(options()).expect("the client");
        assert_eq!(described.run_call("hi", b"ab", &["x", "y"]).send().await.unwrap(), defaults());
        match described.run_call("refuse", b"", &[]).times(5).send().await {
            Err(Failure::Refused { details, .. }) => assert_eq!(details.code, 5),
            other => panic!("{other:?}"),
        }
        let generated =
            client_with::<generated::HostileGeneratedHttpClient>(options()).expect("the client");
        let tags = vec!["x".to_string(), "y".to_string()];
        assert_eq!(
            generated.run_call("hi".into(), Bytes(b"ab".to_vec()), tags).send().await.unwrap(),
            defaults()
        );
        match generated.run_call("refuse".into(), Bytes(Vec::new()), Vec::new()).times(5).send().await {
            Err(RunError::Refused { details, .. }) => assert_eq!(details.code, 5),
            other => panic!("{other:?}"),
        }
    });
}
