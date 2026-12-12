//! A bare wagon's methods keep their attributes: `#[wagon]` reads none of
//! them, so an attribute macro of the author's runs on the emitted trait as
//! written, whatever its name (`wire` and `default` among them). A crate of
//! its own, outside the workspace, defines identity attribute macros; a
//! second crate puts them on the methods of a bare wagon and serves it, and
//! a call to each method's Rust name is answered.
//!
//! On a parameter or the receiver, an attribute macro cannot stand (the
//! compiler refuses one there, "expected non-macro attribute", with or
//! without the wagon), so the macro reads `#[default]` and
//! `#[wire(name = …)]` on a parameter of any wagon, and a parameter here
//! takes its `#[default = 7]` though a macro named `default` is in scope.

#![cfg(feature = "server")]

use std::fs;
use std::path::Path;
use std::process::Command;

/// The attribute macros: each returns the item unchanged, so the sign that
/// each ran, and that the wagon did not take it, is that the crate builds and
/// each method keeps its Rust name on the wire.
const AUTHMAC: &str = r#"use proc_macro::TokenStream;

#[proc_macro_attribute]
pub fn wire(_: TokenStream, item: TokenStream) -> TokenStream {
    item
}

#[proc_macro_attribute]
pub fn default(_: TokenStream, item: TokenStream) -> TokenStream {
    item
}

#[proc_macro_attribute]
pub fn serde(_: TokenStream, item: TokenStream) -> TokenStream {
    item
}

#[proc_macro_attribute]
pub fn docs(_: TokenStream, item: TokenStream) -> TokenStream {
    item
}

#[proc_macro_attribute]
pub fn traced(_: TokenStream, item: TokenStream) -> TokenStream {
    item
}
"#;

/// The bare wagon: each method under an attribute macro of the author's.
const WAGON: &str = r#"use caravan_rpc::{RpcError, wagon};
use authmac::{default, docs, serde, traced, wire};

#[wagon]
pub trait K: Send + Sync {
    #[wire(name = "renamed")]
    fn named(&self) -> Result<i64, RpcError>;
    #[wire]
    fn bare_wire(&self) -> Result<i64, RpcError>;
    #[default(note)]
    fn valued(&self, #[default = 7] n: i64) -> Result<i64, RpcError>;
    #[default]
    fn plain_default(&self) -> Result<i64, RpcError>;
    #[serde(rename = "x")]
    fn serded(&self) -> Result<i64, RpcError>;
    #[docs(note = "a note")]
    #[traced]
    fn noted(&self) -> Result<i64, RpcError>;
}

pub struct P;

impl K for P {
    fn named(&self) -> Result<i64, RpcError> {
        Ok(1)
    }
    fn bare_wire(&self) -> Result<i64, RpcError> {
        Ok(2)
    }
    fn valued(&self, n: i64) -> Result<i64, RpcError> {
        Ok(n)
    }
    fn plain_default(&self) -> Result<i64, RpcError> {
        Ok(4)
    }
    fn serded(&self) -> Result<i64, RpcError> {
        Ok(5)
    }
    fn noted(&self) -> Result<i64, RpcError> {
        Ok(6)
    }
}
"#;

const CALL: &str = r#"use std::io::{Read, Write};

fn post(port: u16, method: &str) -> String {
    let mut s = std::net::TcpStream::connect(("127.0.0.1", port)).unwrap();
    let body = "{\"args\":{}}";
    let request = format!(
        "POST /_caravan/rpc/K/{method} HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nX-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: K\r\nConnection: close\r\nContent-Length: {}\r\n\r\n{body}",
        body.len()
    );
    s.write_all(request.as_bytes()).unwrap();
    let mut out = String::new();
    s.read_to_string(&mut out).unwrap();
    let status = out.split(' ').nth(1).unwrap_or("?").to_string();
    format!("{status} {}", out.split("\r\n\r\n").nth(1).unwrap_or(""))
}

fn main() {
    // SAFETY: before any other thread starts.
    unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
    caravan_rpc::provide::<dyn user::K>(std::sync::Arc::new(user::P));
    let mounted = caravan_rpc::mount::Mount::new().interface::<dyn user::K>().build().unwrap();
    let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    listener.set_nonblocking(true).unwrap();
    std::thread::spawn(move || {
        use caravan_rpc::__macro_support::{axum, tokio};
        let runtime = tokio::runtime::Builder::new_multi_thread().enable_all().build().unwrap();
        runtime.block_on(async move {
            let listener = tokio::net::TcpListener::from_std(listener).unwrap();
            axum::serve(listener, mounted.routes::<()>()).await.unwrap();
        });
    });
    std::thread::sleep(std::time::Duration::from_millis(300));
    for method in ["named", "renamed", "bare_wire", "valued", "plain_default", "serded", "noted"] {
        println!("{method} {}", post(port, method));
    }
}
"#;

fn cargo(dir: &Path, target: &Path, args: &[&str]) -> std::process::Output {
    let cargo = std::env::var_os("CARGO").unwrap_or_else(|| "cargo".into());
    Command::new(cargo)
        .current_dir(dir)
        .args(args)
        .env("CARGO_TARGET_DIR", target)
        .env("CARGO_TERM_COLOR", "never")
        .env_remove("CARAVAN_EXPORT")
        .output()
        .expect("cargo runs")
}

#[test]
fn an_attribute_macro_of_the_authors_on_a_bare_wagons_method_runs() {
    let dir = tempfile::tempdir().unwrap();
    let root = dir.path();
    let caravan = fs::canonicalize(env!("CARGO_MANIFEST_DIR")).unwrap();
    fs::create_dir_all(root.join("authmac/src")).unwrap();
    fs::write(
        root.join("authmac/Cargo.toml"),
        "[package]\nname = \"authmac\"\nversion = \"0.0.0\"\nedition = \"2024\"\n\n[lib]\nproc-macro = true\n",
    )
    .unwrap();
    fs::write(root.join("authmac/src/lib.rs"), AUTHMAC).unwrap();
    fs::create_dir_all(root.join("user/src")).unwrap();
    fs::create_dir_all(root.join("user/examples")).unwrap();
    fs::write(
        root.join("user/Cargo.toml"),
        format!(
            "[package]\nname = \"user\"\nversion = \"0.0.0\"\nedition = \"2024\"\n\n[workspace]\n\n[dependencies]\nauthmac = {{ path = \"../authmac\" }}\ncaravan-rpc = {{ path = '{}', default-features = false, features = [\"server\"] }}\n",
            caravan.display()
        ),
    )
    .unwrap();
    let lock = caravan.join("../Cargo.lock");
    if lock.exists() {
        fs::copy(&lock, root.join("user/Cargo.lock")).unwrap();
    }
    fs::write(root.join("user/src/lib.rs"), WAGON).unwrap();
    fs::write(root.join("user/examples/call.rs"), CALL).unwrap();
    let target = Path::new(env!("CARGO_TARGET_TMPDIR")).join("bare-attributes-target");
    let out = cargo(&root.join("user"), &target, &["build", "--example", "call"]);
    assert!(out.status.success(), "the crate did not build:\n{}", String::from_utf8_lossy(&out.stderr));
    let mut path = target.join("debug").join("examples").join("call");
    if cfg!(windows) {
        path.set_extension("exe");
    }
    let out = Command::new(path).output().expect("the example runs");
    assert!(out.status.success(), "{}", String::from_utf8_lossy(&out.stderr));
    let answers = String::from_utf8_lossy(&out.stdout).into_owned();
    let answer = |method: &str| {
        answers
            .lines()
            .find_map(|l| l.strip_prefix(&format!("{method} ")))
            .unwrap_or_else(|| panic!("no answer for {method}:\n{answers}"))
            .to_string()
    };
    // Each method is served at its Rust name, the author's macros having run.
    for (method, value) in [("named", 1), ("bare_wire", 2), ("valued", 7), ("plain_default", 4), ("serded", 5), ("noted", 6)] {
        let got = answer(method);
        let body = got.strip_prefix("200 ").unwrap_or_else(|| panic!("{method}: {got}"));
        let body: serde_json::Value = serde_json::from_str(body).unwrap();
        assert_eq!(body, serde_json::json!({"ok": true, "result": value}), "{method}");
    }
    // No method is served at the name the author's `#[wire]` was given.
    assert!(!answer("renamed").starts_with("200 "), "{}", answer("renamed"));
}
