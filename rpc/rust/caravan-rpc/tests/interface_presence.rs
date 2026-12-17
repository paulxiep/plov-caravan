//! Field presence on a described wagon (`wire/interface.md` §5): a required
//! field must be present, as a value or, when it may be null, as `null`; an
//! omittable field may be left out. The generated server handler refuses an
//! argument without a required field with `400 bad-argument`, and the
//! generated client reports a result without one as a result that does not
//! decode, at any depth: in a list, in a map value, in a nested struct and in
//! a recursive type. A wagon with no description keeps accepting a missing
//! `Option<T>` field, as it always has.
//!
//! A declared error's details follow the same rule (`wire/interface.md` §6):
//! details that lack a required field do not decode, so the error arrives in
//! the catch-all with its code, message and raw details intact.

#![cfg(all(feature = "client", feature = "server"))]

#[macro_use]
mod support;

use std::collections::BTreeMap;
use std::sync::{Arc, Mutex};

use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

use caravan_rpc::codec::{HEADER_INTERFACE, HEADER_WIRE_VERSION, PATH_PREFIX, WIRE_VERSION};
use caravan_rpc::mount::Mount;
use caravan_rpc::{
    ClientOptions, RpcError, RpcRemoteError, RpcTransportError, WagonError, WireShape,
    client_with, provide, wagon,
};

// ---------------------------------------------------------------------------
// The described wagons and their types
// ---------------------------------------------------------------------------

/// `$defs.Book`: `isbn` is required and may be null; `author` and `genre` are
/// omittable.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Book {
    #[serde(default)]
    pub author: Option<String>,
    #[serde(default)]
    pub genre: Option<Genre>,
    pub isbn: Option<String>,
    pub tags: Vec<String>,
    pub title: String,
}

#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "lowercase")]
pub enum Genre {
    Fiction,
    Poetry,
}

/// `$defs.Shelf`: books in a list, in a map and, through `parent`, in a
/// shelf of the same type.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Shelf {
    pub books: Vec<Book>,
    #[serde(default)]
    pub index: Option<BTreeMap<String, Book>>,
    #[serde(default)]
    pub parent: Option<Box<Shelf>>,
}

/// `$defs.Node`: a tree.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Node {
    pub children: Vec<Node>,
    pub label: String,
}

#[wagon(description = "../../../../testdata/interface/schema/accept/named-types.interface.json")]
pub trait Sample: Send + Sync {
    fn by_name(
        &self,
        books: Vec<Option<Book>>,
        genres: BTreeMap<String, Genre>,
    ) -> Result<BTreeMap<String, Option<Genre>>, RpcError>;
    fn find_book(
        &self,
        genre: Genre,
        #[default = None] shelf: Option<Shelf>,
    ) -> Result<Option<Book>, RpcError>;
    fn list_books(&self, shelf: Shelf) -> Result<Vec<Book>, RpcError>;
    fn tree(&self) -> Result<Node, RpcError>;
}

struct SampleImpl;

impl Sample for SampleImpl {
    fn by_name(
        &self,
        books: Vec<Option<Book>>,
        _genres: BTreeMap<String, Genre>,
    ) -> Result<BTreeMap<String, Option<Genre>>, RpcError> {
        Ok(books
            .into_iter()
            .flatten()
            .map(|b| (b.title, b.genre))
            .collect())
    }

    fn find_book(&self, genre: Genre, shelf: Option<Shelf>) -> Result<Option<Book>, RpcError> {
        Ok(shelf.and_then(|s| s.books.into_iter().find(|b| b.genre == Some(genre))))
    }

    fn list_books(&self, shelf: Shelf) -> Result<Vec<Book>, RpcError> {
        Ok(shelf.books)
    }

    fn tree(&self) -> Result<Node, RpcError> {
        Ok(Node {
            children: Vec::new(),
            label: "root".to_string(),
        })
    }
}

/// `$defs.A` and `$defs.B` refer to each other: `A.b` is required and may be
/// null, and `B.a` lists more `A`s.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct A {
    pub b: Option<Box<B>>,
    pub name: String,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct B {
    pub a: Vec<A>,
    pub leaf: Leaf,
    pub tag: String,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Leaf {
    pub weight: i64,
}

#[wagon(description = "trybuild/descriptions/pairs.interface.json")]
pub trait Pairs: Send + Sync {
    fn pair(&self, a: A) -> Result<A, RpcError>;
}

struct PairsImpl;

impl Pairs for PairsImpl {
    fn pair(&self, a: A) -> Result<A, RpcError> {
        Ok(a)
    }
}

/// The same types on a wagon with no description.
#[wagon]
pub trait Shelves: Send + Sync {
    fn list_books(&self, shelf: Shelf) -> Result<Vec<Book>, RpcError>;
    fn pair(&self, a: A) -> Result<A, RpcError>;
}

struct ShelvesImpl;

impl Shelves for ShelvesImpl {
    fn list_books(&self, shelf: Shelf) -> Result<Vec<Book>, RpcError> {
        Ok(shelf.books)
    }

    fn pair(&self, a: A) -> Result<A, RpcError> {
        Ok(a)
    }
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

const SAMPLE: &str = "Sample@1.0.0";
const PAIRS: &str = "Pairs@1.0.0";
const SHELVES: &str = "Shelves";

/// Serve every wagon of this file on one loopback port.
async fn serve_all() -> String {
    provide::<dyn Sample>(Arc::new(SampleImpl));
    provide::<dyn Pairs>(Arc::new(PairsImpl));
    provide::<dyn Shelves>(Arc::new(ShelvesImpl));
    let mounted = Mount::new()
        .interface::<dyn Sample>()
        .interface::<dyn Pairs>()
        .interface::<dyn Shelves>()
        .build()
        .expect("mount");
    let port = support::serve_routes(mounted.routes()).await;
    format!("http://127.0.0.1:{port}")
}

/// POST `args` to `method` of the interface `header` names; the status and
/// the body.
async fn call(base: &str, header: &str, method: &str, args: Value) -> (u16, Value) {
    let name = header.split('@').next().unwrap_or(header);
    let resp = reqwest::Client::new()
        .post(format!("{base}{PATH_PREFIX}{name}/{method}"))
        .header(HEADER_WIRE_VERSION, WIRE_VERSION)
        .header(HEADER_INTERFACE, header)
        .header("Content-Type", "application/json")
        .body(json!({ "args": args }).to_string())
        .send()
        .await
        .expect("send");
    let status = resp.status().as_u16();
    (status, support::answer(status, &resp.bytes().await.expect("a body")))
}

/// The answer to an argument refused with `message`.
fn bad_argument(message: &str) -> (u16, Value) {
    (
        400,
        json!({ "ok": false, "error": { "code": "bad-argument", "message": message } }),
    )
}

/// The answer to a call served with `result`.
fn served(result: Value) -> (u16, Value) {
    (200, json!({ "ok": true, "result": result }))
}

/// A book with every required field.
fn book(title: &str) -> Value {
    json!({ "isbn": null, "tags": [], "title": title })
}

/// A book without `isbn`, a required field that may be null.
fn book_without_isbn(title: &str) -> Value {
    json!({ "tags": [], "title": title })
}

/// A provider that answers every call with the body it holds: the client's
/// decoding sees exactly these bytes.
async fn canned_provider() -> (String, Arc<Mutex<String>>) {
    let body = Arc::new(Mutex::new(String::new()));
    let shared = body.clone();
    let routes = axum::Router::new().fallback(move || {
        let shared = shared.clone();
        async move {
            let text = shared.lock().expect("body").clone();
            (
                [
                    ("content-type", "application/json"),
                    (HEADER_WIRE_VERSION, WIRE_VERSION),
                ],
                text,
            )
        }
    });
    let port = support::serve_routes(routes).await;
    (format!("http://127.0.0.1:{port}"), body)
}

/// The client's error for a result that does not decode.
fn undecodable(message: &str) -> RpcError {
    RpcError::Transport(RpcTransportError::new(
        200,
        "",
        format!("failed to decode result: {message}"),
    ))
}

// ---------------------------------------------------------------------------
// Arguments
// ---------------------------------------------------------------------------

#[test]
fn described_arguments_need_their_required_fields() {
    in_child!(
        "described_arguments_need_their_required_fields",
        &[("CARAVAN_RPC_AUTH", "none")],
        described_arguments_body()
    )
}

async fn described_arguments_body() {
    let base = serve_all().await;

    // The four cases of the table, at the top level of an argument's struct:
    // `A.b` is required and may be null; `Shelf.index` is omittable.
    assert_eq!(
        call(&base, PAIRS, "pair", json!({ "a": { "b": null, "name": "x" } })).await,
        served(json!({ "b": null, "name": "x" })),
    );
    assert_eq!(
        call(&base, PAIRS, "pair", json!({ "a": { "name": "x" } })).await,
        bad_argument(r#"argument "a": missing required field "b" of A"#),
    );
    assert_eq!(
        call(&base, SAMPLE, "list_books", json!({ "shelf": { "books": [], "index": null } })).await,
        served(json!([])),
    );
    assert_eq!(
        call(&base, SAMPLE, "list_books", json!({ "shelf": { "books": [] } })).await,
        served(json!([])),
    );

    // The same, one struct down: `Book.isbn` and `Book.author` in a list.
    assert_eq!(
        call(
            &base,
            SAMPLE,
            "list_books",
            json!({ "shelf": { "books": [book("t"), { "author": null, "isbn": "i", "tags": [], "title": "u" }] } }),
        )
        .await,
        served(json!([
            { "author": null, "genre": null, "isbn": null, "tags": [], "title": "t" },
            { "author": null, "genre": null, "isbn": "i", "tags": [], "title": "u" },
        ])),
    );
    assert_eq!(
        call(
            &base,
            SAMPLE,
            "list_books",
            json!({ "shelf": { "books": [book("t"), book_without_isbn("u")] } }),
        )
        .await,
        bad_argument(r#"argument "shelf": missing required field "isbn" of Book at books[1]"#),
    );

    // A list argument of nullable structs: `null` is a value, a book without
    // `isbn` is not.
    assert_eq!(
        call(
            &base,
            SAMPLE,
            "by_name",
            json!({ "books": [null, book_without_isbn("t")], "genres": {} }),
        )
        .await,
        bad_argument(r#"argument "books": missing required field "isbn" of Book at [1]"#),
    );

    // In a map value, with the key written as JSON.
    assert_eq!(
        call(
            &base,
            SAMPLE,
            "list_books",
            json!({ "shelf": { "books": [], "index": { "a\"b": book("t"), "k": book_without_isbn("u") } } }),
        )
        .await,
        bad_argument(r#"argument "shelf": missing required field "isbn" of Book at index["k"]"#),
    );
    assert_eq!(
        call(
            &base,
            SAMPLE,
            "list_books",
            json!({ "shelf": { "books": [], "index": { "a\"b": book_without_isbn("t") } } }),
        )
        .await,
        bad_argument(r#"argument "shelf": missing required field "isbn" of Book at index["a\"b"]"#),
    );

    // In a nested struct: every required field is checked, nullable or not.
    assert_eq!(
        call(
            &base,
            PAIRS,
            "pair",
            json!({ "a": { "b": { "a": [], "leaf": {}, "tag": "t" }, "name": "x" } }),
        )
        .await,
        bad_argument(r#"argument "a": missing required field "weight" of Leaf at b.leaf"#),
    );

    // In recursive types: a shelf's parent, and an `A` inside a `B` inside an
    // `A`.
    assert_eq!(
        call(
            &base,
            SAMPLE,
            "list_books",
            json!({ "shelf": { "books": [], "parent": { "books": [], "parent": { "books": [book_without_isbn("t")] } } } }),
        )
        .await,
        bad_argument(
            r#"argument "shelf": missing required field "isbn" of Book at parent.parent.books[0]"#
        ),
    );
    let deep_a = json!({
        "b": {
            "a": [
                { "b": null, "name": "first" },
                { "b": { "a": [{ "name": "deepest" }], "leaf": { "weight": 1 }, "tag": "t" }, "name": "second" },
            ],
            "leaf": { "weight": 2 },
            "tag": "u",
        },
        "name": "top",
    });
    assert_eq!(
        call(&base, PAIRS, "pair", json!({ "a": deep_a })).await,
        bad_argument(r#"argument "a": missing required field "b" of A at b.a[1].b.a[0]"#),
    );

    // An optional parameter that is present is checked like any other.
    assert_eq!(
        call(
            &base,
            SAMPLE,
            "find_book",
            json!({ "genre": "poetry", "shelf": { "books": [book_without_isbn("t")] } }),
        )
        .await,
        bad_argument(r#"argument "shelf": missing required field "isbn" of Book at books[0]"#),
    );
    assert_eq!(
        call(&base, SAMPLE, "find_book", json!({ "genre": "poetry" })).await,
        served(Value::Null),
    );

    // An unknown key and a wrong type are refused as they are without a
    // description: the same answer as the wagon with no description gives.
    for shelf in [
        json!({ "books": [{ "isbn": null, "tags": [], "title": "t", "extra": 1 }] }),
        json!({ "books": [{ "isbn": 7, "tags": [], "title": "t" }] }),
        json!({ "books": [{ "isbn": null, "tags": [], "title": "t" }], "index": [] }),
    ] {
        let described = call(&base, SAMPLE, "list_books", json!({ "shelf": shelf })).await;
        let bare = call(&base, SHELVES, "list_books", json!({ "shelf": shelf })).await;
        assert_eq!(described.0, 400, "{shelf}: {described:?}");
        assert_eq!(described.1["error"]["code"], "bad-argument", "{shelf}");
        assert_eq!(described, bare, "{shelf}");
    }
    let unknown = call(
        &base,
        SAMPLE,
        "list_books",
        json!({ "shelf": { "books": [{ "isbn": null, "tags": [], "title": "t", "extra": 1 }] } }),
    )
    .await;
    assert!(
        unknown.1["error"]["message"]
            .as_str()
            .is_some_and(|m| m.starts_with(r#"argument "shelf": unknown field "extra" for struct Book"#)),
        "{unknown:?}"
    );
}

// ---------------------------------------------------------------------------
// Results
// ---------------------------------------------------------------------------

#[test]
fn described_results_need_their_required_fields() {
    in_child!(
        "described_results_need_their_required_fields",
        &[("CARAVAN_RPC_AUTH", "none")],
        described_results_body()
    )
}

async fn described_results_body() {
    let (base, body) = canned_provider().await;
    let sample = client_with::<SampleHttpClient>(ClientOptions::new().url(&base)).expect("client");
    let pairs = client_with::<PairsHttpClient>(ClientOptions::new().url(&base)).expect("client");
    let answer = |result: Value| {
        *body.lock().expect("body") = json!({ "ok": true, "result": result }).to_string();
    };
    let found = |title: &str| Book {
        author: None,
        genre: None,
        isbn: None,
        tags: Vec::new(),
        title: title.to_string(),
    };

    // The four cases of the table: `Book.isbn` is required and may be null;
    // `Book.author` is omittable.
    answer(json!({ "isbn": null, "author": null, "tags": [], "title": "t" }));
    assert_eq!(sample.find_book(Genre::Poetry, None), Ok(Some(found("t"))));
    answer(json!({ "tags": [], "title": "t" }));
    assert_eq!(
        sample.find_book(Genre::Poetry, None),
        Err(undecodable(r#"missing required field "isbn" of Book"#)),
    );
    answer(json!({ "isbn": null, "tags": [], "title": "t" }));
    assert_eq!(sample.find_book(Genre::Poetry, None), Ok(Some(found("t"))));
    answer(Value::Null);
    assert_eq!(sample.find_book(Genre::Poetry, None), Ok(None));

    // In a list.
    answer(json!([book("t"), book_without_isbn("u")]));
    let shelf = Shelf {
        books: Vec::new(),
        index: None,
        parent: None,
    };
    assert_eq!(
        sample.list_books(shelf.clone()),
        Err(undecodable(r#"missing required field "isbn" of Book at [1]"#)),
    );
    answer(json!([book("t")]));
    assert_eq!(sample.list_books(shelf), Ok(vec![found("t")]));

    // In a recursive type, every required field.
    answer(json!({ "children": [{ "children": [], "label": "a" }, { "children": [{ "children": [] }], "label": "b" }], "label": "root" }));
    assert_eq!(
        sample.tree(),
        Err(undecodable(r#"missing required field "label" of Node at children[1].children[0]"#)),
    );

    // In a nested struct and in mutually recursive types.
    let a = A {
        b: None,
        name: "x".to_string(),
    };
    answer(json!({ "b": { "a": [{ "name": "inner" }], "leaf": { "weight": 1 }, "tag": "t" }, "name": "x" }));
    assert_eq!(
        pairs.pair(a.clone()),
        Err(undecodable(r#"missing required field "b" of A at b.a[0]"#)),
    );
    answer(json!({ "b": { "a": [{ "b": null, "name": "inner" }], "leaf": { "weight": 1 }, "tag": "t" }, "name": "x" }));
    assert_eq!(
        pairs.pair(a.clone()),
        Ok(A {
            b: Some(Box::new(B {
                a: vec![A {
                    b: None,
                    name: "inner".to_string(),
                }],
                leaf: Leaf { weight: 1 },
                tag: "t".to_string(),
            })),
            name: "x".to_string(),
        }),
    );

    // An unknown key and a wrong type are still refused, as before.
    answer(json!({ "b": null, "name": "x", "extra": 1 }));
    assert!(
        matches!(&pairs.pair(a.clone()), Err(RpcError::Transport(e))
            if e.status == 200 && e.message.starts_with(r#"failed to decode result: unknown field "extra" for struct A"#)),
    );
    answer(json!({ "b": null, "name": 7 }));
    assert!(matches!(&pairs.pair(a), Err(RpcError::Transport(e)) if e.status == 200));
}

// ---------------------------------------------------------------------------
// A wagon with no description
// ---------------------------------------------------------------------------

#[test]
fn a_wagon_with_no_description_accepts_a_missing_option_field() {
    in_child!(
        "a_wagon_with_no_description_accepts_a_missing_option_field",
        &[("CARAVAN_RPC_AUTH", "none")],
        bare_body()
    )
}

async fn bare_body() {
    // On purpose: without a description a missing `Option<T>` field is read as
    // `None`, which is what a wagon with no description has always done.
    let base = serve_all().await;
    assert_eq!(
        call(&base, SHELVES, "list_books", json!({ "shelf": { "books": [book_without_isbn("t")] } })).await,
        served(json!([{ "author": null, "genre": null, "isbn": null, "tags": [], "title": "t" }])),
    );
    assert_eq!(
        call(&base, SHELVES, "pair", json!({ "a": { "name": "x" } })).await,
        served(json!({ "b": null, "name": "x" })),
    );

    let (canned, body) = canned_provider().await;
    let shelves = client_with::<ShelvesHttpClient>(ClientOptions::new().url(&canned)).expect("client");
    *body.lock().expect("body") =
        json!({ "ok": true, "result": [book_without_isbn("t")] }).to_string();
    let shelf = Shelf {
        books: Vec::new(),
        index: None,
        parent: None,
    };
    assert_eq!(
        shelves.list_books(shelf),
        Ok(vec![Book {
            author: None,
            genre: None,
            isbn: None,
            tags: Vec::new(),
            title: "t".to_string(),
        }]),
    );
}

// ---------------------------------------------------------------------------
// A declared error's details
// ---------------------------------------------------------------------------

/// `$defs.Detail`: `code` is required and never null, `hint` required and
/// may be null, `note` omittable; `origin` is a nested struct, `causes` a list
/// of structs and `trail` a recursive type.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Detail {
    pub causes: Vec<Cause>,
    pub code: String,
    pub hint: Option<String>,
    #[serde(default)]
    pub note: Option<String>,
    pub origin: Origin,
    pub trail: Option<Step>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Cause {
    pub reason: String,
    pub retry: Option<bool>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Origin {
    pub host: Option<String>,
    pub port: i64,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Step {
    pub label: Option<String>,
    #[serde(default)]
    pub next: Option<Box<Step>>,
}

/// One error enum, used by both methods.
#[derive(Debug, Clone, PartialEq, WagonError)]
pub enum NoticeError {
    Rejected { message: String, details: Detail },
    Other(RpcError),
}

#[wagon(description = "trybuild/descriptions/notices.interface.json")]
// The error carries its details by value, as the description states them.
#[allow(clippy::result_large_err)]
pub trait Notices: Send + Sync {
    fn retract(&self, id: String) -> Result<(), NoticeError>;
    fn submit(&self, text: String) -> Result<String, NoticeError>;
}

/// The details the provider sends next: `None` sends none.
static NEXT_DETAILS: Mutex<Option<Value>> = Mutex::new(None);

/// A provider that answers every call with `Rejected` and the raw details in
/// [`NEXT_DETAILS`], sent through its catch-all as they are.
struct NoticesImpl;

impl NoticesImpl {
    fn rejected() -> NoticeError {
        let mut remote = RpcRemoteError::new("Rejected", "no");
        remote.details = NEXT_DETAILS.lock().expect("details").clone();
        NoticeError::Other(RpcError::Remote(remote))
    }
}

impl Notices for NoticesImpl {
    fn retract(&self, _id: String) -> Result<(), NoticeError> {
        Err(Self::rejected())
    }

    fn submit(&self, _text: String) -> Result<String, NoticeError> {
        Err(Self::rejected())
    }
}

/// Details with every field, each kind of field holding a value.
fn full_details() -> Value {
    json!({
        "causes": [{ "reason": "r", "retry": null }, { "reason": "s", "retry": true }],
        "code": "C1",
        "hint": "h",
        "note": "n",
        "origin": { "host": null, "port": 80 },
        "trail": { "label": "a", "next": { "label": null, "next": { "label": "c" } } },
    })
}

/// [`full_details`] as the typed details.
fn full_detail() -> Detail {
    Detail {
        causes: vec![
            Cause {
                reason: "r".to_string(),
                retry: None,
            },
            Cause {
                reason: "s".to_string(),
                retry: Some(true),
            },
        ],
        code: "C1".to_string(),
        hint: Some("h".to_string()),
        note: Some("n".to_string()),
        origin: Origin {
            host: None,
            port: 80,
        },
        trail: Some(Step {
            label: Some("a".to_string()),
            next: Some(Box::new(Step {
                label: None,
                next: Some(Box::new(Step {
                    label: Some("c".to_string()),
                    next: None,
                })),
            })),
        }),
    }
}

/// [`full_details`] with the member at `path` removed.
fn details_without(path: &[&str]) -> Value {
    let mut details = full_details();
    let (last, parents) = path.split_last().expect("a path");
    let mut at = &mut details;
    for key in parents {
        at = match key.parse::<usize>() {
            Ok(i) => &mut at[i],
            Err(_) => &mut at[*key],
        };
    }
    at.as_object_mut().expect("an object").remove(*last);
    details
}

/// [`full_details`] with the member at `path` set to `value`.
fn details_with(path: &[&str], value: Value) -> Value {
    let mut details = full_details();
    let mut at = &mut details;
    for key in path {
        at = match key.parse::<usize>() {
            Ok(i) => &mut at[i],
            Err(_) => &mut at[*key],
        };
    }
    *at = value;
    details
}

/// What the caller should receive.
enum Expect {
    Typed(Detail),
    CatchAll,
}

#[test]
fn declared_error_details_need_their_required_fields() {
    in_child!(
        "declared_error_details_need_their_required_fields",
        &[("CARAVAN_RPC_AUTH", "none")],
        declared_error_details_body()
    )
}

async fn declared_error_details_body() {
    provide::<dyn Notices>(Arc::new(NoticesImpl));
    let mounted = Mount::new().interface::<dyn Notices>().build().expect("mount");
    let port = support::serve_routes(mounted.routes()).await;
    let caller = client_with::<NoticesHttpClient>(
        ClientOptions::new().url(format!("http://127.0.0.1:{port}")),
    )
    .expect("client");

    let detail = |edit: fn(&mut Detail)| {
        let mut d = full_detail();
        edit(&mut d);
        Expect::Typed(d)
    };
    let cases: Vec<(&str, Option<Value>, Expect)> = vec![
        ("every field", Some(full_details()), Expect::Typed(full_detail())),
        // (a) to (f), at the top level of the details.
        ("hint, required and nullable, absent", Some(details_without(&["hint"])), Expect::CatchAll),
        ("code, required and not nullable, absent", Some(details_without(&["code"])), Expect::CatchAll),
        ("note, omittable, absent", Some(details_without(&["note"])), detail(|d| d.note = None)),
        ("hint null", Some(details_with(&["hint"], Value::Null)), detail(|d| d.hint = None)),
        ("code null", Some(details_with(&["code"], Value::Null)), Expect::CatchAll),
        ("note null", Some(details_with(&["note"], Value::Null)), detail(|d| d.note = None)),
        ("trail, a nullable struct, null", Some(details_with(&["trail"], Value::Null)), detail(|d| d.trail = None)),
        ("an unknown field", Some(details_with(&["extra"], json!(1))), Expect::CatchAll),
        ("a wrong type", Some(details_with(&["code"], json!(7))), Expect::CatchAll),
        // In a nested struct, a list of structs and a recursive type.
        ("origin.host absent", Some(details_without(&["origin", "host"])), Expect::CatchAll),
        ("origin.host null", Some(details_with(&["origin", "host"], Value::Null)), Expect::Typed(full_detail())),
        ("causes[1].retry absent", Some(details_without(&["causes", "1", "retry"])), Expect::CatchAll),
        ("causes[1].retry null", Some(details_with(&["causes", "1", "retry"], Value::Null)), detail(|d| d.causes[1].retry = None)),
        ("trail.next.next.label absent", Some(details_without(&["trail", "next", "next", "label"])), Expect::CatchAll),
        ("trail.next.next.label null", Some(details_with(&["trail", "next", "next", "label"], Value::Null)), detail(|d| {
            if let Some(next) = d.trail.as_mut().and_then(|t| t.next.as_mut()).and_then(|n| n.next.as_mut()) {
                next.label = None;
            }
        })),
        ("trail.next.next.next, omittable, null", Some(details_with(&["trail", "next", "next", "next"], Value::Null)), Expect::Typed(full_detail())),
        // The details themselves.
        ("details null", Some(Value::Null), Expect::CatchAll),
        ("details absent", None, Expect::CatchAll),
    ];

    for (name, details, expect) in cases {
        *NEXT_DETAILS.lock().expect("details") = details.clone();
        // The same enum on both methods: the same answer from each.
        let answers = [caller.retract("x".to_string()).map(|()| String::new()), caller.submit("x".to_string())];
        for answer in answers {
            match &expect {
                Expect::Typed(want) => assert_eq!(
                    answer,
                    Err(NoticeError::Rejected {
                        message: "no".to_string(),
                        details: want.clone(),
                    }),
                    "{name}",
                ),
                Expect::CatchAll => {
                    let Err(NoticeError::Other(RpcError::Remote(remote))) = &answer else {
                        panic!("{name}: expected the catch-all, got {answer:?}");
                    };
                    assert_eq!((remote.code.as_str(), remote.message.as_str()), ("Rejected", "no"), "{name}");
                    assert_eq!(remote.details, details, "{name}: the raw details, intact");
                }
            }
        }
    }
}
