//! The rules every message follows as a JSON text (`wire/wire-v2.md` §3, "JSON
//! text"), through real wagons: what a provider answers and a caller receives
//! when a text breaks one, that nothing breaking one is sent, and that typed
//! values use the whole depth a message may have on the stacks calls run on.

#![cfg(all(feature = "client", feature = "server"))]

#[path = "trybuild/support/loopback.rs"]
mod loopback;
mod support;

use std::collections::{BTreeMap, HashMap};
use std::io::{Read, Write};
use std::net::TcpListener;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, OnceLock};

use async_trait::async_trait;
use caravan_rpc::{
    ClientOptions, RpcError, RpcRemoteError, WagonError, WireShape, client_with, provide, wagon,
};
use serde::{Deserialize, Serialize, Serializer};
use serde_json::value::RawValue;
use serde_json::{Value, json};

#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize, WireShape)]
#[serde(rename_all = "lowercase")]
pub enum Kind {
    Leaf,
    Fork,
}

/// A recursive type that holds itself in each way the macro knows.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize, WireShape)]
pub struct Tree {
    pub name: String,
    pub kind: Kind,
    pub next: Option<Box<Tree>>,
    pub kids: Vec<Tree>,
    pub named: BTreeMap<String, Tree>,
    pub listed: Option<Vec<HashMap<String, Tree>>>,
}

#[derive(Debug, WagonError)]
pub enum TreeError {
    Felled { message: String, details: Tree },
    Other(RpcError),
}

/// Map keys that are different in Rust and one name on the wire.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Deserialize)]
#[serde(from = "String")]
pub struct Label(String);

impl From<String> for Label {
    fn from(name: String) -> Self {
        Label(name)
    }
}

impl Serialize for Label {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(&self.0.to_lowercase())
    }
}

fn labels(names: &[&str]) -> BTreeMap<Label, i64> {
    names.iter().map(|n| (Label(n.to_string()), 1)).collect()
}

#[wagon]
pub trait Grove: Send + Sync {
    fn echo(&self, tree: Tree) -> Result<Tree, TreeError>;
    fn fell(&self, tree: Tree) -> Result<(), TreeError>;
    /// Fails with a tree that nests `levels` deep.
    fn fell_deep(&self, levels: usize) -> Result<(), TreeError>;
    /// Fails as `wrap` does, through the variant for every other error.
    fn fell_other(&self, lists: usize) -> Result<(), TreeError>;
    /// `value` inside as many lists as `lists` says: as the result, or as the
    /// details of an error.
    fn wrap(&self, lists: usize, value: Value, fail: bool) -> Result<Value, RpcError>;
    fn count(&self, labels: BTreeMap<Label, i64>) -> Result<i64, RpcError>;
    fn label(&self, names: Vec<String>) -> Result<BTreeMap<Label, i64>, RpcError>;
    fn raw(&self, value: Box<RawValue>) -> Result<i64, RpcError>;
    fn say(&self, code: String, message: String) -> Result<(), RpcError>;
}

#[wagon]
#[async_trait]
pub trait AsyncGrove: Send + Sync {
    async fn echo(&self, tree: Tree) -> Result<Tree, TreeError>;
    async fn fell(&self, tree: Tree) -> Result<(), TreeError>;
}

/// How many calls reached a provider.
static CALLS: AtomicUsize = AtomicUsize::new(0);

struct Provider;

fn felled(tree: Tree) -> TreeError {
    TreeError::Felled {
        message: "felled".to_string(),
        details: tree,
    }
}

impl Grove for Provider {
    fn echo(&self, tree: Tree) -> Result<Tree, TreeError> {
        CALLS.fetch_add(1, Ordering::SeqCst);
        Ok(tree)
    }

    fn fell(&self, tree: Tree) -> Result<(), TreeError> {
        Err(felled(tree))
    }

    fn fell_deep(&self, levels: usize) -> Result<(), TreeError> {
        Err(felled(tree(levels, Through::Next)))
    }

    fn fell_other(&self, lists: usize) -> Result<(), TreeError> {
        Err(TreeError::Other(RpcRemoteError::with_details("Wrapped", "m", self::lists(lists)).into()))
    }

    fn wrap(&self, lists: usize, value: Value, fail: bool) -> Result<Value, RpcError> {
        let value = (0..lists).fold(value, |v, _| Value::Array(vec![v]));
        if fail {
            return Err(RpcRemoteError::with_details("Wrapped", "m", value).into());
        }
        Ok(value)
    }

    fn count(&self, labels: BTreeMap<Label, i64>) -> Result<i64, RpcError> {
        CALLS.fetch_add(1, Ordering::SeqCst);
        Ok(labels.len() as i64)
    }

    fn label(&self, names: Vec<String>) -> Result<BTreeMap<Label, i64>, RpcError> {
        Ok(labels(&names.iter().map(String::as_str).collect::<Vec<_>>()))
    }

    fn raw(&self, _value: Box<RawValue>) -> Result<i64, RpcError> {
        CALLS.fetch_add(1, Ordering::SeqCst);
        Ok(0)
    }

    fn say(&self, code: String, message: String) -> Result<(), RpcError> {
        Err(RpcRemoteError::new(code, message).into())
    }
}

#[async_trait]
impl AsyncGrove for Provider {
    async fn echo(&self, tree: Tree) -> Result<Tree, TreeError> {
        Ok(tree)
    }

    async fn fell(&self, tree: Tree) -> Result<(), TreeError> {
        Err(felled(tree))
    }
}

/// The address of the two wagons, served by tokio workers of 2 MiB each.
fn base(name: &str) -> &'static str {
    static GROVE: OnceLock<String> = OnceLock::new();
    static ASYNC: OnceLock<String> = OnceLock::new();
    let grove = GROVE.get_or_init(|| {
        provide::<dyn Grove>(Arc::new(Provider));
        loopback::serve::<dyn Grove>()
    });
    if name == "Grove" {
        return grove;
    }
    ASYNC.get_or_init(|| {
        provide::<dyn AsyncGrove>(Arc::new(Provider));
        loopback::serve::<dyn AsyncGrove>()
    })
}

fn grove() -> Arc<dyn Grove> {
    client_with::<dyn Grove>(ClientOptions::new().url(base("Grove"))).expect("the client")
}

// ---------------------------------------------------------------------------
// Depth, with typed values, on the stacks calls run on
// ---------------------------------------------------------------------------

/// The stack of a tokio worker and of a `std::thread` unless told otherwise.
/// Given explicitly, so that `RUST_MIN_STACK` and a test run on the main
/// thread do not change what is shown here.
const STACK: usize = 2 * 1024 * 1024;

fn on_a_thread<T: Send + 'static>(f: impl FnOnce() -> T + Send + 'static) -> T {
    std::thread::Builder::new()
        .stack_size(STACK)
        .spawn(f)
        .expect("a thread")
        .join()
        .expect("the thread ends")
}

/// One runtime serves every test: the SDK keeps one async HTTP client for the
/// process, whose idle connections end with the runtime that opened them.
fn on_a_worker<F>(f: F) -> F::Output
where
    F: Future + Send + 'static,
    F::Output: Send + 'static,
{
    static RUNTIME: OnceLock<tokio::runtime::Runtime> = OnceLock::new();
    let runtime = RUNTIME.get_or_init(|| {
        tokio::runtime::Builder::new_multi_thread()
            .thread_stack_size(STACK)
            .enable_all()
            .build()
            .expect("a runtime")
    });
    runtime.block_on(runtime.spawn(f)).expect("the task ends")
}

#[derive(Debug, Clone, Copy)]
enum Through {
    Next,
    Kids,
    Named,
    Listed,
    Each,
}

const WAYS: [Through; 5] = [
    Through::Next,
    Through::Kids,
    Through::Named,
    Through::Listed,
    Through::Each,
];

fn leaf() -> Tree {
    Tree {
        name: "leaf".to_string(),
        kind: Kind::Leaf,
        next: None,
        kids: Vec::new(),
        named: BTreeMap::new(),
        listed: None,
    }
}

/// A tree whose JSON nests exactly `depth` arrays and objects: each way of
/// holding a tree adds its own levels, and `next`, which adds one, fills up.
fn tree(depth: usize, through: Through) -> Tree {
    // A leaf is an object with an empty list in it.
    let (mut tree, mut levels) = (leaf(), 2);
    let mut turn = 0;
    while levels < depth {
        let way = match through {
            Through::Each => [Through::Next, Through::Kids, Through::Named, Through::Listed][turn % 4],
            way => way,
        };
        turn += 1;
        let mut holder = Tree {
            kind: Kind::Fork,
            ..leaf()
        };
        let room = depth - levels;
        levels += match way {
            Through::Kids if room >= 2 => {
                holder.kids = vec![leaf(), tree];
                2
            }
            Through::Named if room >= 2 => {
                holder.named = BTreeMap::from([("t".to_string(), tree)]);
                2
            }
            Through::Listed if room >= 3 => {
                holder.listed = Some(vec![HashMap::from([("t".to_string(), tree)])]);
                3
            }
            _ => {
                holder.next = Some(Box::new(tree));
                1
            }
        };
        tree = holder;
    }
    tree
}

/// How many arrays and objects deep `text`, which holds no bracket in a
/// string, nests.
fn depth_of(text: &str) -> usize {
    let (mut open, mut most) = (0usize, 0);
    for b in text.bytes() {
        match b {
            b'[' | b'{' => open += 1,
            b']' | b'}' => open -= 1,
            _ => continue,
        }
        most = most.max(open);
    }
    most
}

#[test]
fn the_trees_are_as_deep_as_they_say() {
    on_a_thread(|| {
        for way in WAYS {
            for depth in [2, 3, 4, 5, 253, 254, 255] {
                let text = serde_json::to_string(&tree(depth, way)).unwrap();
                assert_eq!(depth_of(&text), depth, "{way:?}");
            }
        }
    });
}

/// An argument has the envelope and `args` around it, details the envelope and
/// `error`, a result only the envelope. `echo` sends the argument back, so its
/// answer nests one level less than its request.
#[test]
fn typed_values_use_the_whole_depth_from_a_thread() {
    for way in WAYS {
        on_a_thread(move || {
            for depth in [253, 254] {
                let sent = tree(depth, way);
                assert_eq!(grove().echo(sent.clone()).expect("the echo"), sent, "{way:?}");
                match grove().fell(sent.clone()) {
                    Err(TreeError::Felled { details, .. }) => assert_eq!(details, sent, "{way:?}"),
                    other => panic!("{way:?}: {other:?}"),
                }
            }
        });
    }
}

#[test]
fn typed_values_use_the_whole_depth_on_a_tokio_worker() {
    let url = base("AsyncGrove");
    for way in WAYS {
        on_a_worker(async move {
            let client = client_with::<dyn AsyncGrove>(ClientOptions::new().url(url)).unwrap();
            for depth in [253, 254] {
                let sent = tree(depth, way);
                assert_eq!(client.echo(sent.clone()).await.expect("the echo"), sent, "{way:?}");
                match client.fell(sent.clone()).await {
                    Err(TreeError::Felled { details, .. }) => assert_eq!(details, sent, "{way:?}"),
                    other => panic!("{way:?}: {other:?}"),
                }
            }
        });
        // A blocking client used on a worker decodes there too.
        base("Grove");
        on_a_worker(async move {
            let sent = tree(254, way);
            assert_eq!(grove().echo(sent.clone()).expect("the echo"), sent, "{way:?}");
        });
    }
}

fn lists(depth: usize) -> Value {
    (0..depth).fold(Value::Bool(true), |v, _| Value::Array(vec![v]))
}

#[test]
fn a_result_nests_255_deep_and_details_254() {
    on_a_thread(|| {
        assert_eq!(grove().wrap(1, lists(254), false).unwrap(), lists(255));
        match grove().wrap(1, lists(253), true) {
            Err(RpcError::Remote(e)) => assert_eq!(e.details, Some(lists(254))),
            other => panic!("{other:?}"),
        }
    });
}

#[test]
fn one_level_more_is_refused_where_it_is_written() {
    on_a_thread(|| {
        for way in WAYS {
            match grove().echo(tree(255, way)) {
                Err(TreeError::Other(RpcError::Contract(e))) => {
                    assert_eq!((e.status, e.code.as_str()), (0, "bad-argument"), "{way:?}");
                    assert!(e.message.contains("more than 256 arrays and objects"), "{e}");
                }
                other => panic!("{way:?}: {:?}", other.map(|_| ())),
            }
        }
        // Far deeper, too: writing stops at the limit, and the provider neither
        // copies an error's details nor drops them level by level.
        for (lists, fail) in [(2, false), (1, true), (700, false), (100_000, true)] {
            match grove().wrap(lists, self::lists(254), fail) {
                Err(RpcError::Transport(e)) => {
                    assert_eq!((e.status, e.code.as_str()), (500, "internal"), "{e:?}");
                    assert!(e.message.contains("more than 256 arrays and objects"), "{e}");
                }
                other => panic!("{lists} {fail}: {:?}", other.map(|_| ())),
            }
        }
        // Through an enum of `#[derive(WagonError)]` as well.
        match grove().fell_other(100_000) {
            Err(TreeError::Other(RpcError::Transport(e))) => {
                assert_eq!((e.status, e.code.as_str()), (500, "internal"), "{e:?}");
            }
            other => panic!("{other:?}"),
        }
    });
}

// ---------------------------------------------------------------------------
// What is written
// ---------------------------------------------------------------------------

/// An address that counts the connections made to it, and answers each with
/// `response`.
fn counting_peer(status: &str, body: &str) -> (String, Arc<AtomicUsize>) {
    let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
    let url = format!("http://{}", listener.local_addr().expect("address"));
    let seen = Arc::new(AtomicUsize::new(0));
    let count = Arc::clone(&seen);
    let answer = format!(
        "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\n\
         Content-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.len()
    );
    std::thread::spawn(move || {
        for stream in listener.incoming() {
            let mut stream = stream.expect("accept");
            count.fetch_add(1, Ordering::SeqCst);
            let (mut request, mut chunk) = (Vec::new(), [0u8; 4096]);
            while !complete(&request) {
                match stream.read(&mut chunk) {
                    Ok(0) | Err(_) => break,
                    Ok(n) => request.extend_from_slice(&chunk[..n]),
                }
            }
            let _ = stream.write_all(answer.as_bytes());
        }
    });
    (url, seen)
}

/// Whether `request` holds its headers and as much body as they announce.
fn complete(request: &[u8]) -> bool {
    let text = String::from_utf8_lossy(request);
    let Some((head, body)) = text.split_once("\r\n\r\n") else {
        return false;
    };
    let length = head
        .lines()
        .filter_map(|l| l.split_once(':'))
        .find(|(name, _)| name.eq_ignore_ascii_case("content-length"))
        .and_then(|(_, v)| v.trim().parse::<usize>().ok());
    body.len() >= length.unwrap_or(0)
}

fn contract(error: RpcError) -> (u16, String, String) {
    match error {
        RpcError::Contract(e) => (e.status, e.code, e.message),
        other => panic!("expected a contract error, got {other:?}"),
    }
}

#[test]
fn a_caller_sends_nothing_that_breaks_a_rule() {
    base("Grove");
    let (url, seen) = counting_peer("200 OK", r#"{"ok":true,"result":0}"#);
    let client = client_with::<dyn Grove>(ClientOptions::new().url(&url)).expect("the client");

    let refused = contract(client.count(labels(&["Ash", "ash"])).unwrap_err());
    let message = r#"argument "labels": repeated name "ash""#.to_string();
    assert_eq!(refused, (0, "bad-argument".to_string(), message));

    for raw in [r#"{"a":1,"a":2}"#, r#""\ud800""#] {
        let raw = RawValue::from_string(raw.to_string()).unwrap();
        let (status, code, _) = contract(client.raw(raw).unwrap_err());
        assert_eq!((status, code.as_str()), (0, "bad-argument"));
    }
    let (status, code, _) = contract(client.wrap(0, lists(255), false).unwrap_err());
    assert_eq!((status, code.as_str()), (0, "bad-argument"));
    assert_eq!(seen.load(Ordering::SeqCst), 0, "nothing was sent");

    // The same calls with arguments that follow the rules are sent.
    assert_eq!(client.count(labels(&["Ash", "oak"])).unwrap(), 0);
    assert_eq!(client.wrap(0, lists(254), false).unwrap(), json!(0));
    assert_eq!(seen.load(Ordering::SeqCst), 2);
}

/// A provider that cannot send its answer sends a complete `internal` error,
/// and writes a line for each to its own standard error.
#[test]
fn a_provider_answers_internal_and_reports_what_it_cannot_send() {
    const NAME: &str = "a_provider_answers_internal_and_reports_what_it_cannot_send";
    if !support::child(NAME) {
        let out = support::spawn(NAME, &[]);
        support::assert_exit(&out, 0);
        let stderr = String::from_utf8_lossy(&out.stderr);
        let reports: Vec<&str> = stderr.lines().filter(|l| l.starts_with("caravan-rpc: ")).collect();
        assert_eq!(
            reports,
            [
                r#"caravan-rpc: Grove.label: encode result: repeated name "ash""#,
                "caravan-rpc: Grove.wrap: the result cannot be sent: more than 256 arrays and objects are open at once",
                "caravan-rpc: Grove.wrap: the error cannot be sent: more than 256 arrays and objects are open at once",
                "caravan-rpc: Grove.say: logical error code must not be empty",
                "caravan-rpc: Grove.fell_deep: the error cannot be sent: more than 256 arrays and objects are open at once",
                // Typed details too deep to encode at all: the encoding panics,
                // and the panic's own message says why.
                "caravan-rpc: Grove.fell_deep: internal server error",
            ],
            "{stderr}"
        );
        assert!(stderr.contains("the details of Felled cannot be encoded for the wire: more than 256"), "{stderr}");
        return;
    }
    let names = |names: &[&str]| names.iter().map(|n| n.to_string()).collect::<Vec<_>>();
    let felled = |levels| match grove().fell_deep(levels) {
        Err(TreeError::Other(e)) => e,
        other => panic!("{other:?}"),
    };
    for error in [
        grove().label(names(&["Ash", "ash"])).unwrap_err(),
        grove().wrap(2, lists(254), false).unwrap_err(),
        grove().wrap(2, lists(254), true).unwrap_err(),
        grove().say(String::new(), "m".to_string()).unwrap_err(),
        felled(255),
        felled(257),
    ] {
        match error {
            RpcError::Transport(e) => assert_eq!((e.status, e.code.as_str()), (500, "internal")),
            other => panic!("{other:?}"),
        }
    }
    // What follows the rules is sent, and reports nothing.
    assert_eq!(grove().label(names(&["Ash", "oak"])).unwrap().len(), 2);
}

/// Any Rust string is whole characters, in a code and a message too.
#[test]
fn every_rust_string_arrives_as_it_is() {
    let text = "\u{1f600} \u{fffd} \\ud800 \u{0}\u{7f}\" e\u{301} \u{e9} [[[{{{";
    match grove().say(text.to_string(), text.to_string()) {
        Err(RpcError::Remote(e)) => assert_eq!((e.code.as_str(), e.message.as_str()), (text, text)),
        other => panic!("{other:?}"),
    }
    let value = json!({ text: text });
    assert_eq!(grove().wrap(0, value.clone(), false).unwrap(), value);
}

// ---------------------------------------------------------------------------
// What is read
// ---------------------------------------------------------------------------

#[test]
fn a_refused_request_runs_no_provider() {
    const NAME: &str = "a_refused_request_runs_no_provider";
    // Alone in its process: the calls other tests make would be counted.
    if !support::child(NAME) {
        support::assert_exit(&support::spawn(NAME, &[]), 0);
        return;
    }
    let client = raw_client();
    let leaf = r#"{"name":"n","kind":"leaf","next":null,"kids":[],"named":{},"listed":null}"#;
    for (body, code, message) in [
        (r#"{"args":{"labels":{}},"args":{"labels":{}}}"#, "bad-request", r#"repeated name "args""#),
        (r#"{"args":{"labels":{},"labels":{}}}"#, "bad-argument", r#"repeated name "labels" in args"#),
        (r#"{"args":{"labels":{"a":1,"a":1}}}"#, "bad-argument", r#"repeated name "a" in args.labels"#),
        (r#"{"args":{"labels":{"\ud800":1}}}"#, "bad-argument", "unpaired surrogate in a name of args.labels"),
        (r#"{"args":{"labels":{"\uD800":1}}}"#, "bad-argument", "unpaired surrogate in a name of args.labels"),
        (r#"{"args":{"\uDC00":1}}"#, "bad-argument", "unpaired surrogate in a name of args"),
        (r#"{"args":{"labels":{"a":1,"a":1}},"x":1}"#, "bad-request", "only the"),
        (r#"{"args":[{"a":1,"a":1}]}"#, "bad-request", "must be a JSON object"),
        (r#"{"args":{"labels":{"a":1,"a":1}}"#, "bad-request", "invalid JSON"),
    ] {
        let (status, answer) = client("count", body);
        assert_eq!((status, answer["error"]["code"].as_str()), (400, Some(code)), "{body}: {answer}");
        let text = answer["error"]["message"].as_str().unwrap();
        assert!(text.contains(message), "{body}: {text}");
    }
    let twice = leaf.replace(r#""kids":[]"#, r#""kids":[],"kids":[]"#);
    let (status, answer) = client("echo", &format!(r#"{{"args":{{"tree":{twice}}}}}"#));
    assert_eq!((status, answer["error"]["code"].as_str()), (400, Some("bad-argument")), "{answer}");
    assert_eq!(CALLS.load(Ordering::SeqCst), 0);

    let (status, answer) = client("count", r#"{"args":{"labels":{"k":1,"K":2,"é":3,"é":4}}}"#);
    assert_eq!((status, &answer["result"]), (200, &json!(4)));
    assert_eq!(client("echo", &format!(r#"{{"args":{{"tree":{leaf}}}}}"#)).0, 200);
    assert_eq!(CALLS.load(Ordering::SeqCst), 2);
}

/// Sends a body as it is, which no typed client does.
fn raw_client() -> impl Fn(&str, &str) -> (u16, Value) {
    let address = base("Grove").strip_prefix("http://").expect("a plain address");
    move |method, body| {
        let mut stream = std::net::TcpStream::connect(address).expect("connect");
        write!(
            stream,
            "POST /_caravan/rpc/Grove/{method} HTTP/1.1\r\nHost: {address}\r\nConnection: close\r\n\
             Content-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\n\
             X-Caravan-Rpc-Interface: Grove\r\nContent-Length: {}\r\n\r\n{body}",
            body.len()
        )
        .expect("send");
        let mut answer = String::new();
        stream.read_to_string(&mut answer).expect("read");
        let (head, body) = answer.split_once("\r\n\r\n").expect("a response");
        let status = head.split(' ').nth(1).expect("a status").parse().expect("a number");
        (status, support::answer(status, body.as_bytes()))
    }
}

/// An answer that breaks a rule is a transport error of the one call made:
/// no second request, no remote error, no part of a result.
#[test]
fn a_broken_answer_is_a_transport_error_after_one_request() {
    base("Grove");
    for body in [
        r#"{"ok":true,"result":1,"result":2}"#,
        r#"{"ok":true,"ok":true,"result":1}"#,
        r#"{"ok":false,"error":{"code":"E","message":"m","details":{"a":[{"b":1,"b":2}]}}}"#,
        r#"{"ok":false,"error":{"code":"E","message":"\ud800"}}"#,
        &format!(r#"{{"ok":true,"result":{}}}"#, lists(256)),
    ] {
        let (url, seen) = counting_peer("200 OK", body);
        let client = client_with::<dyn Grove>(ClientOptions::new().url(&url)).unwrap();
        match client.count(labels(&["a"])) {
            Err(RpcError::Transport(e)) => assert_eq!(e.status, 200, "{body}"),
            other => panic!("{body}: {other:?}"),
        }
        assert_eq!(seen.load(Ordering::SeqCst), 1, "{body}");
    }
}

/// Untyped details hold what was sent, whatever its names: none of them means
/// anything to the SDK.
#[test]
fn untyped_details_arrive_with_every_name() {
    base("Grove");
    let details = r#"{"list":[{"$serde_json::private::RawValue":"{\"a\":1,\"a\":2}"}]}"#;
    let body = format!(r#"{{"ok":false,"error":{{"code":"E","message":"m","details":{details}}}}}"#);
    let (url, _) = counting_peer("200 OK", &body);
    let client = client_with::<dyn Grove>(ClientOptions::new().url(&url)).unwrap();
    match client.count(labels(&["a"])) {
        Err(RpcError::Remote(e)) => assert_eq!(e.details.unwrap().to_string(), details),
        other => panic!("{other:?}"),
    }
}

/// With any other status the status decides, whatever the body holds.
#[test]
fn a_broken_body_keeps_the_category_of_its_status() {
    base("Grove");
    let body = r#"{"ok":false,"error":{"code":"bad-argument","code":"x","message":"\ud800"}}"#;
    for (status, category) in [("400 Bad Request", "contract"), ("401 Unauthorized", "auth"), ("500 Oops", "transport")] {
        let (url, seen) = counting_peer(status, body);
        let client = client_with::<dyn Grove>(ClientOptions::new().url(&url)).unwrap();
        let (got, code) = match client.count(labels(&["a"])) {
            Err(RpcError::Contract(e)) => ("contract", e.code),
            Err(RpcError::Auth(e)) => ("auth", e.code),
            Err(RpcError::Transport(e)) => ("transport", e.code),
            other => panic!("{other:?}"),
        };
        assert_eq!((got, code.as_str()), (category, ""));
        assert_eq!(seen.load(Ordering::SeqCst), 1);
    }
}

/// The names serde_json uses for itself are names like any other, as the first
/// of an object too, in every place and with every status.
#[test]
fn the_names_serde_json_uses_itself_are_names() {
    base("Grove");
    for name in ["$serde_json::private::RawValue", "$serde_json::private::Number"] {
        let (status, answer) = raw_client()("count", &format!(r#"{{"args":{{"labels":{{"{name}":1}}}}}}"#));
        assert_eq!((status, &answer["result"]), (200, &json!(1)), "{answer}");
        let (status, answer) = raw_client()("count", &format!(r#"{{"args":{{"{name}":1}}}}"#));
        assert_eq!((status, answer["error"]["code"].as_str()), (400, Some("bad-argument")), "{answer}");

        let body = format!(r#"{{"ok":true,"result":{{"{name}":1,"b":2}}}}"#);
        let client = client_with::<dyn Grove>(ClientOptions::new().url(counting_peer("200 OK", &body).0)).unwrap();
        let expected = BTreeMap::from([(Label(name.to_string()), 1), (Label("b".to_string()), 2)]);
        assert_eq!(client.label(Vec::new()).unwrap(), expected);

        let body = format!(r#"{{"ok":false,"error":{{"code":"C","message":"m","details":{{"{name}":[1]}}}}}}"#);
        let client = client_with::<dyn Grove>(ClientOptions::new().url(counting_peer("400 Bad Request", &body).0)).unwrap();
        assert_eq!(contract(client.say("c".into(), "m".into()).unwrap_err()), (400, "C".into(), "m".into()));
    }
}
