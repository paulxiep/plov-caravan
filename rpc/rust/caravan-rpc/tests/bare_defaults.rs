//! A wagon without a description applies `#[default = …]` as the author's
//! tokens, unchanged, evaluated where the author's scope gives each name its
//! meaning, at the parameter's type (the borrowed type for a borrowed
//! parameter): the macro rewrites nothing and reads nothing from the form.
//!
//! Of 53 forms (`3`, `"x"`, `[1, 2]`, `&[1, 2]`, `b"Hi"`, `"x".into()`, `&5`,
//! …) at 71 parameter types (arrays and references to arrays, aliases, a type
//! of the author's with `From<&str>`, `serde_json::Value`, tuples, `Option`
//! and `Box` of those, borrowed types), each pair in `rows!` is one that
//! builds, 107 in all. The second part,
//! `shadowed!`, gives names the author's scope a meaning of its own: a
//! module's own `vec!`, aliases and types of the author's named `Vec`,
//! `String`, `Option`, `Box`, `Bytes`, `HashMap` and `BTreeMap`, constants and
//! functions named `None` and `Some`, and `use … as` renames, 55 in all. The
//! provider returns the argument as Serde writes it; a call that leaves the
//! argument out must return the value the author's tokens evaluate to there.

#![cfg(all(feature = "client", feature = "server"))]
// `Decoding` writes a default in braces and in parentheses on purpose.
#![allow(unused_braces, unused_parens)]

use std::collections::{BTreeMap, HashMap};
use std::net::TcpListener;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, OnceLock};

use caravan_rpc::codec::from_wire_str;
use caravan_rpc::mount::Mount;
use caravan_rpc::{Bytes, ClientOptions, RpcError, client_with, provide, wagon};
use serde::{Deserialize, Serialize};
use serde_json::Value;

pub type Ints = Vec<i64>;
pub type Pair = [i64; 2];
pub type Text = String;

/// A type of the author's, built from a string.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Name(pub String);

impl From<&str> for Name {
    fn from(s: &str) -> Self {
        Name(s.to_string())
    }
}

pub struct Provider;

macro_rules! rows {
    ($(
        $name:ident $client:ident [$t:ty] {
            $( $m:ident $c:ident [$($attr:tt)*] $want:literal; )*
        }
    )*) => {
        $(
            #[wagon]
            pub trait $name: Send + Sync {
                $( fn $m(&self, #[$($attr)*] p: $t) -> Result<Value, RpcError>; )*
            }

            impl $name for Provider {
                $(
                    fn $m(&self, p: $t) -> Result<Value, RpcError> {
                        Ok(serde_json::to_value(&p).expect("a JSON value"))
                    }
                )*
            }
        )*

        fn mount() -> Mount {
            let mut mount = Mount::new();
            $(
                provide::<dyn $name>(Arc::new(Provider));
                mount = mount.interface::<dyn $name>();
            )*
            mount
        }

        /// Each row: `(where, what the call returned, what it should have)`.
        fn calls(url: &str) -> Vec<(String, String, String)> {
            let mut out = Vec::new();
            $(
                let client = client_with::<$client>(ClientOptions::new().url(url)).expect("the client");
                $(
                    let got = match client.$c().send() {
                        Ok(value) => value.to_string(),
                        Err(e) => format!("error: {e}"),
                    };
                    out.push((
                        format!("#[{}] p: {}", stringify!($($attr)*), stringify!($t)),
                        got,
                        $want.to_string(),
                    ));
                )*
            )*
            out
        }
    };
}

rows! {
    B0 B0HttpClient [i64] {
        m0 m0_call [default = 3] r#"3"#;
        m1 m1_call [default = -3] r#"-3"#;
    }
    B1 B1HttpClient [u8] {
        m0 m0_call [default = 3] r#"3"#;
    }
    B2 B2HttpClient [f64] {
        m2 m2_call [default = 0.5] r#"0.5"#;
        m3 m3_call [default = -0.5] r#"-0.5"#;
        m4 m4_call [default = 1e3] r#"1000.0"#;
        m5 m5_call [default = 2.0] r#"2.0"#;
    }
    B3 B3HttpClient [f32] {
        m2 m2_call [default = 0.5] r#"0.5"#;
        m3 m3_call [default = -0.5] r#"-0.5"#;
        m4 m4_call [default = 1e3] r#"1000.0"#;
        m5 m5_call [default = 2.0] r#"2.0"#;
    }
    B4 B4HttpClient [bool] {
        m6 m6_call [default = true] r#"true"#;
    }
    B5 B5HttpClient [String] {
        m12 m12_call [default = "x".to_string()] r#""x""#;
        m13 m13_call [default = "x".to_owned()] r#""x""#;
        m14 m14_call [default = "x".into()] r#""x""#;
        m15 m15_call [default = String::from("x")] r#""x""#;
        m16 m16_call [default = String::new()] r#""""#;
    }
    B6 B6HttpClient [&str] {
        m7 m7_call [default = "x"] r#""x""#;
        m14 m14_call [default = "x".into()] r#""x""#;
        m41 m41_call [default = &"x"] r#""x""#;
        m45 m45_call [default = &String::new()] r#""""#;
    }
    B7 B7HttpClient [Text] {
        m12 m12_call [default = "x".to_string()] r#""x""#;
        m13 m13_call [default = "x".to_owned()] r#""x""#;
        m14 m14_call [default = "x".into()] r#""x""#;
        m15 m15_call [default = String::from("x")] r#""x""#;
        m16 m16_call [default = String::new()] r#""""#;
    }
    B8 B8HttpClient [Option<i64>] {
        m8 m8_call [default = None] r#"null"#;
        m9 m9_call [default = Some(3)] r#"3"#;
    }
    B9 B9HttpClient [Option<String>] {
        m8 m8_call [default = None] r#"null"#;
    }
    B10 B10HttpClient [Option<&str>] {
        m8 m8_call [default = None] r#"null"#;
        m10 m10_call [default = Some("x")] r#""x""#;
        m14 m14_call [default = "x".into()] r#""x""#;
    }
    B11 B11HttpClient [Option<f64>] {
        m8 m8_call [default = None] r#"null"#;
        m11 m11_call [default = Some(0.5)] r#"0.5"#;
    }
    B12 B12HttpClient [Vec<i64>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
        m20 m20_call [default = vec![1, 2]] r#"[1,2]"#;
    }
    B13 B13HttpClient [&[i64]] {
        m24 m24_call [default = &[1, 2]] r#"[1,2]"#;
        m44 m44_call [default = &vec![1, 2]] r#"[1,2]"#;
        m46 m46_call [default = &Vec::new()] r#"[]"#;
    }
    B14 B14HttpClient [&Vec<i64>] {
        m44 m44_call [default = &vec![1, 2]] r#"[1,2]"#;
        m46 m46_call [default = &Vec::new()] r#"[]"#;
    }
    B15 B15HttpClient [Vec<String>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
    }
    B16 B16HttpClient [&[&str]] {
        m26 m26_call [default = &["a", "b"]] r#"["a","b"]"#;
        m46 m46_call [default = &Vec::new()] r#"[]"#;
    }
    B17 B17HttpClient [Vec<u8>] {
        m14 m14_call [default = "x".into()] r#"[120]"#;
        m17 m17_call [default = Vec::new()] r#"[]"#;
        m20 m20_call [default = vec![1, 2]] r#"[1,2]"#;
    }
    B18 B18HttpClient [&[u8]] {
        m24 m24_call [default = &[1, 2]] r#"[1,2]"#;
        m29 m29_call [default = b"Hi"] r#"[72,105]"#;
        m30 m30_call [default = &b"Hi"[..]] r#"[72,105]"#;
        m44 m44_call [default = &vec![1, 2]] r#"[1,2]"#;
        m46 m46_call [default = &Vec::new()] r#"[]"#;
    }
    B19 B19HttpClient [Option<&[u8]>] {
        m8 m8_call [default = None] r#"null"#;
        m32 m32_call [default = Some(&[1, 2])] r#"[1,2]"#;
        m34 m34_call [default = Some(b"Hi")] r#"[72,105]"#;
        m35 m35_call [default = Some(&b"Hi"[..])] r#"[72,105]"#;
    }
    B20 B20HttpClient [&[&[u8]]] {
        m46 m46_call [default = &Vec::new()] r#"[]"#;
        m48 m48_call [default = &[b"Hi"]] r#"[[72,105]]"#;
        m49 m49_call [default = &[&b"Hi"[..]]] r#"[[72,105]]"#;
    }
    B21 B21HttpClient [Vec<Vec<u8>>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
        m22 m22_call [default = vec![vec![1], vec![2]]] r#"[[1],[2]]"#;
    }
    B22 B22HttpClient [Option<Vec<u8>>] {
        m8 m8_call [default = None] r#"null"#;
        m33 m33_call [default = Some(vec![1, 2])] r#"[1,2]"#;
    }
    B24 B24HttpClient [Option<Bytes>] {
        m8 m8_call [default = None] r#"null"#;
    }
    B25 B25HttpClient [[i64; 2]] {
        m23 m23_call [default = [1, 2]] r#"[1,2]"#;
    }
    B26 B26HttpClient [&[i64; 2]] {
        m24 m24_call [default = &[1, 2]] r#"[1,2]"#;
    }
    B27 B27HttpClient [[u8; 2]] {
        m23 m23_call [default = [1, 2]] r#"[1,2]"#;
    }
    B28 B28HttpClient [&[u8; 2]] {
        m24 m24_call [default = &[1, 2]] r#"[1,2]"#;
        m29 m29_call [default = b"Hi"] r#"[72,105]"#;
    }
    B30 B30HttpClient [Option<[i64; 2]>] {
        m8 m8_call [default = None] r#"null"#;
        m31 m31_call [default = Some([1, 2])] r#"[1,2]"#;
    }
    B31 B31HttpClient [[[i64; 1]; 2]] {
        m27 m27_call [default = [[1], [2]]] r#"[[1],[2]]"#;
    }
    B32 B32HttpClient [&[[i64; 1]; 2]] {
        m28 m28_call [default = &[[1], [2]]] r#"[[1],[2]]"#;
    }
    B33 B33HttpClient [Vec<Vec<i64>>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
        m22 m22_call [default = vec![vec![1], vec![2]]] r#"[[1],[2]]"#;
    }
    B34 B34HttpClient [Vec<[i64; 1]>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
    }
    B35 B35HttpClient [Ints] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
        m20 m20_call [default = vec![1, 2]] r#"[1,2]"#;
    }
    B36 B36HttpClient [Pair] {
        m23 m23_call [default = [1, 2]] r#"[1,2]"#;
    }
    B37 B37HttpClient [&Ints] {
        m44 m44_call [default = &vec![1, 2]] r#"[1,2]"#;
        m46 m46_call [default = &Vec::new()] r#"[]"#;
    }
    B38 B38HttpClient [&Pair] {
        m24 m24_call [default = &[1, 2]] r#"[1,2]"#;
    }
    B39 B39HttpClient [Option<Ints>] {
        m8 m8_call [default = None] r#"null"#;
        m33 m33_call [default = Some(vec![1, 2])] r#"[1,2]"#;
    }
    B40 B40HttpClient [Name] {
        m14 m14_call [default = "x".into()] r#""x""#;
    }
    B41 B41HttpClient [Option<Name>] {
        m8 m8_call [default = None] r#"null"#;
    }
    B44 B44HttpClient [Value] {
        m14 m14_call [default = "x".into()] r#""x""#;
    }
    B46 B46HttpClient [Option<Value>] {
        m8 m8_call [default = None] r#"null"#;
    }
    B50 B50HttpClient [Option<(i64, String)>] {
        m8 m8_call [default = None] r#"null"#;
    }
    B51 B51HttpClient [Vec<(i64, String)>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
    }
    B52 B52HttpClient [Option<Vec<i64>>] {
        m8 m8_call [default = None] r#"null"#;
        m33 m33_call [default = Some(vec![1, 2])] r#"[1,2]"#;
    }
    B53 B53HttpClient [Option<Option<i64>>] {
        m8 m8_call [default = None] r#"null"#;
        m36 m36_call [default = Some(Some(3))] r#"3"#;
    }
    B54 B54HttpClient [Vec<Option<i64>>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
    }
    B55 B55HttpClient [Vec<Option<String>>] {
        m17 m17_call [default = Vec::new()] r#"[]"#;
    }
    B56 B56HttpClient [Option<Vec<String>>] {
        m8 m8_call [default = None] r#"null"#;
    }
    B61 B61HttpClient [Option<Box<i64>>] {
        m8 m8_call [default = None] r#"null"#;
    }
    B63 B63HttpClient [&i64] {
        m40 m40_call [default = &5] r#"5"#;
    }
    B64 B64HttpClient [&String] {
        m45 m45_call [default = &String::new()] r#""""#;
    }
    B65 B65HttpClient [&Option<i64>] {
        m42 m42_call [default = &None] r#"null"#;
        m43 m43_call [default = &Some(3)] r#"3"#;
    }
    B66 B66HttpClient [&Option<String>] {
        m42 m42_call [default = &None] r#"null"#;
    }
    B67 B67HttpClient [&Vec<u8>] {
        m44 m44_call [default = &vec![1, 2]] r#"[1,2]"#;
        m46 m46_call [default = &Vec::new()] r#"[]"#;
    }
    B69 B69HttpClient [HashMap<String, i64>] {
        m18 m18_call [default = HashMap::new()] r#"{}"#;
    }
    B70 B70HttpClient [BTreeMap<String, i64>] {
        m19 m19_call [default = BTreeMap::new()] r#"{}"#;
    }
}

/// A wagon of its own module: trait `$name`, one method whose parameter has
/// the default `#[$attr]`, and the provider, which returns the argument.
macro_rules! shadowed_wagon {
    ($name:ident [$($attr:tt)*] [$($t:tt)*]) => {
        #[wagon]
        pub trait $name: Send + Sync {
            fn m(&self, #[$($attr)*] p: $($t)*) -> Result<Value, RpcError>;
        }

        impl $name for super::Provider {
            fn m(&self, p: $($t)*) -> Result<Value, RpcError> {
                Ok(::serde_json::to_value(&p).expect("a JSON value"))
            }
        }
    };
}

/// The wagons of the modules below: each serves, and a call that leaves the
/// argument out returns the value given.
macro_rules! shadowed {
    ($( $module:ident :: $name:ident $client:ident $want:literal; )*) => {
        fn shadowed_mount(mut mount: Mount) -> Mount {
            $(
                provide::<dyn $module::$name>(Arc::new(Provider));
                mount = mount.interface::<dyn $module::$name>();
            )*
            mount
        }

        /// Each case: `(where, what the call returned, what it should have)`.
        fn shadowed_calls(url: &str) -> Vec<(String, String, String)> {
            let mut out = Vec::new();
            $(
                let client = client_with::<$module::$client>(ClientOptions::new().url(url)).expect("the client");
                let got = match client.m_call().send() {
                    Ok(value) => value.to_string(),
                    Err(e) => format!("error: {e}"),
                };
                out.push((stringify!($module).to_string(), got, $want.to_string()));
            )*
            out
        }
    };
}

// A `vec!` of the module's own.
pub mod lv_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    macro_rules! vec { ($($x:expr),* $(,)?) => { ::std::vec::Vec::from([$($x + 10),*]) }; }
    shadowed_wagon!(LvVec [default = vec![1, 2]] [Vec<i64>]);
}
pub mod lv_opt {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    macro_rules! vec { ($($x:expr),* $(,)?) => { ::std::vec::Vec::from([$($x + 10),*]) }; }
    shadowed_wagon!(LvOpt [default = Some(vec![1, 2])] [Option<Vec<i64>>]);
}
pub mod lv_u8 {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    macro_rules! vec { ($($x:expr),* $(,)?) => { ::std::vec::Vec::from([$($x + 10),*]) }; }
    shadowed_wagon!(LvU8 [default = vec![72, 95]] [Vec<u8>]);
}
pub mod lv_ref {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    macro_rules! vec { ($($x:expr),* $(,)?) => { ::std::vec::Vec::from([$($x + 10),*]) }; }
    shadowed_wagon!(LvRef [default = &vec![1, 2]] [&Vec<i64>]);
}
pub mod lv_slice {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    macro_rules! vec { ($($x:expr),* $(,)?) => { ::std::vec::Vec::from([$($x + 10),*]) }; }
    shadowed_wagon!(LvSlice [default = &vec![1, 2]] [&[i64]]);
}
pub mod lv_bytes_alias {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    macro_rules! vec { ($($x:expr),* $(,)?) => { ::std::vec::Vec::from([$($x + 10),*]) }; }
    pub type Bytes = ::std::vec::Vec<u8>;
    shadowed_wagon!(LvBytesAlias [default = vec![72, 95]] [Bytes]);
}
// An alias named `Vec`.
pub mod al_vec_array {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Vec<T> = [T; 2];
    shadowed_wagon!(AlVecArray [default = [1, 2]] [Vec<i64>]);
}
pub mod al_vec_ref {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Vec<T> = [T; 2];
    shadowed_wagon!(AlVecRef [default = &[1, 2]] [&Vec<i64>]);
}
pub mod al_vec_opt {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Vec<T> = [T; 2];
    shadowed_wagon!(AlVecOpt [default = Some([1, 2])] [Option<Vec<i64>>]);
}
pub mod al_vec_string {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Vec = ::std::string::String;
    shadowed_wagon!(AlVecString [default = Vec::new()] [Vec]);
}
pub mod al_vec_string_from {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Vec = ::std::string::String;
    shadowed_wagon!(AlVecStringFrom [default = Vec::from("x")] [Vec]);
}
// A type of the author's named `Vec`.
pub mod ty_vec_new {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct Vec(pub i64);
    impl Vec { pub fn new() -> Self { Vec(9) } }
    shadowed_wagon!(TyVecNew [default = Vec::new()] [Vec]);
}
// Aliases and types named `String`.
pub mod al_string_box {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type String = ::std::boxed::Box<str>;
    shadowed_wagon!(AlStringBox [default = "x".into()] [String]);
}
pub mod al_string_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type String = ::std::vec::Vec<u8>;
    shadowed_wagon!(AlStringVec [default = String::new()] [String]);
}
pub mod al_string_vec_from {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type String = ::std::vec::Vec<u8>;
    shadowed_wagon!(AlStringVecFrom [default = String::from("x")] [String]);
}
pub mod ty_string_new {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct String(pub ::std::string::String);
    impl String { pub fn new() -> Self { String(::std::string::String::from("new")) } }
    shadowed_wagon!(TyStringNew [default = String::new()] [String]);
}
pub mod ty_string_from {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct String(pub ::std::string::String);
    impl ::core::convert::From<&str> for String { fn from(s: &str) -> Self { String(::std::format!("from {s}")) } }
    shadowed_wagon!(TyStringFrom [default = String::from("x")] [String]);
}
pub mod ty_string_into {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct String(pub ::std::string::String);
    impl ::core::convert::From<&str> for String { fn from(s: &str) -> Self { String(::std::format!("from {s}")) } }
    shadowed_wagon!(TyStringInto [default = "x".into()] [String]);
}
// Aliases and types named `Option`.
pub mod al_option_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Option<T> = ::std::vec::Vec<T>;
    shadowed_wagon!(AlOptionVec [default = ::std::vec![1, 2]] [Option<i64>]);
}
pub mod al_option_vec_new {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Option<T> = ::std::vec::Vec<T>;
    shadowed_wagon!(AlOptionVecNew [default = Option::new()] [Option<i64>]);
}
pub mod ty_option {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct Option(pub i64);
    shadowed_wagon!(TyOption [default = Option(4)] [Option]);
}
// Aliases and types named `Box`.
pub mod al_box_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Box<T> = ::std::vec::Vec<T>;
    shadowed_wagon!(AlBoxVec [default = Box::new()] [Box<i64>]);
}
pub mod al_box_option {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Box<T> = ::core::option::Option<T>;
    shadowed_wagon!(AlBoxOption [default = Some(5)] [Box<i64>]);
}
pub mod al_box_none {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Box<T> = ::core::option::Option<T>;
    shadowed_wagon!(AlBoxNone [default = None] [Box<i64>]);
}
pub mod ty_box_new {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct Box(pub i64);
    impl Box { pub fn new(v: i64) -> Self { Box(v * 3) } }
    shadowed_wagon!(TyBoxNew [default = Box::new(5)] [Box]);
}
// Aliases and types named `Bytes`; a byte string dereferenced.
pub mod al_bytes_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Bytes = ::std::vec::Vec<u8>;
    shadowed_wagon!(AlBytesVec [default = vec![72, 105]] [Bytes]);
}
pub mod al_bytes_vec_new {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Bytes = ::std::vec::Vec<u8>;
    shadowed_wagon!(AlBytesVecNew [default = Vec::new()] [Bytes]);
}
pub mod al_bytes_to_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Bytes = ::std::vec::Vec<u8>;
    shadowed_wagon!(AlBytesToVec [default = b"Hi".to_vec()] [Bytes]);
}
pub mod al_bytes_i64 {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Bytes = ::std::vec::Vec<i64>;
    shadowed_wagon!(AlBytesI64 [default = vec![1, 2]] [Bytes]);
}
pub mod al_bytes_wide {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Bytes = ::std::vec::Vec<i64>;
    shadowed_wagon!(AlBytesWide [default = vec![1000, 2]] [Bytes]);
}
pub mod al_bytes_string {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Bytes = ::std::string::String;
    shadowed_wagon!(AlBytesString [default = Bytes::new()] [Bytes]);
}
pub mod al_bytes_opt {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type Bytes = ::std::vec::Vec<u8>;
    shadowed_wagon!(AlBytesOpt [default = Some(vec![72, 105])] [Option<Bytes>]);
}
pub mod ty_bytes {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct Bytes(pub ::std::vec::Vec<i64>);
    shadowed_wagon!(TyBytes [default = Bytes(vec![300])] [Bytes]);
}
pub mod deref_bstr {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    shadowed_wagon!(DerefBstr [default = *b"Hi"] [[u8; 2]]);
}
// Aliases and types named `HashMap` and `BTreeMap`.
pub mod al_hashmap_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type HashMap<K, V> = ::std::vec::Vec<(K, V)>;
    shadowed_wagon!(AlHashmapVec [default = HashMap::new()] [HashMap<::std::string::String, i64>]);
}
pub mod al_btreemap_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    pub type BTreeMap<K, V> = ::std::vec::Vec<(K, V)>;
    shadowed_wagon!(AlBtreemapVec [default = BTreeMap::new()] [BTreeMap<::std::string::String, i64>]);
}
pub mod ty_hashmap_new {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct HashMap(pub i64);
    impl HashMap { pub fn new() -> Self { HashMap(1) } }
    shadowed_wagon!(TyHashmapNew [default = HashMap::new()] [HashMap]);
}
pub mod ty_btreemap_new {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[derive(Debug, Clone, PartialEq, ::serde::Serialize, ::serde::Deserialize)]
    pub struct BTreeMap(pub i64);
    impl BTreeMap { pub fn new() -> Self { BTreeMap(2) } }
    shadowed_wagon!(TyBtreemapNew [default = BTreeMap::new()] [BTreeMap]);
}
// Constants and functions named `None` and `Some`.
pub mod const_none_int {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_upper_case_globals)] pub const None: i64 = 7;
    shadowed_wagon!(ConstNoneInt [default = None] [i64]);
}
pub mod const_none_opt {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_upper_case_globals)] pub const None: ::core::option::Option<i64> = ::core::option::Option::Some(5);
    shadowed_wagon!(ConstNoneOpt [default = None] [Option<i64>]);
}
pub mod fn_some_int {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_snake_case)] pub fn Some(x: i64) -> i64 { x * 2 }
    shadowed_wagon!(FnSomeInt [default = Some(3)] [i64]);
}
pub mod fn_some_opt {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_snake_case)] pub fn Some(x: i64) -> ::core::option::Option<i64> { ::core::option::Option::Some(x * 2) }
    shadowed_wagon!(FnSomeOpt [default = Some(3)] [Option<i64>]);
}
pub mod fn_some_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_snake_case)] pub fn Some(x: i64) -> ::std::vec::Vec<i64> { ::std::vec![x, x] }
    shadowed_wagon!(FnSomeVec [default = Some(3)] [Vec<i64>]);
}
pub mod fn_some_opt_str {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_snake_case)] pub fn Some(_x: &str) -> ::core::option::Option<&str> { ::core::option::Option::Some("user") }
    shadowed_wagon!(FnSomeOptStr [default = Some("x")] [Option<&str>]);
}
pub mod fn_some_opt_string {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_snake_case)] pub fn Some(_x: &str) -> ::core::option::Option<::std::string::String> { ::core::option::Option::Some(::std::string::String::from("user")) }
    shadowed_wagon!(FnSomeOptString [default = Some("x")] [Option<String>]);
}
pub mod const_none_ref {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_upper_case_globals)] pub const None: &str = "none";
    shadowed_wagon!(ConstNoneRef [default = None] [&str]);
}
pub mod fn_some_str {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    #[allow(non_snake_case)] pub fn Some(x: &'static str) -> &'static str { if x.is_empty() { "empty" } else { "some" } }
    shadowed_wagon!(FnSomeStr [default = Some("x")] [&str]);
}
// `use … as`.
pub mod use_vec_as_list {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::std::vec::Vec as List;
    shadowed_wagon!(UseVecAsList [default = List::new()] [List<i64>]);
}
pub mod use_string_as_vec {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::std::string::String as Vec;
    shadowed_wagon!(UseStringAsVec [default = Vec::new()] [Vec]);
}
pub mod use_string_as_vec_from {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::std::string::String as Vec;
    shadowed_wagon!(UseStringAsVecFrom [default = Vec::from("x")] [Vec]);
}
pub mod use_btree_as_hash {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::std::collections::BTreeMap as HashMap;
    shadowed_wagon!(UseBtreeAsHash [default = HashMap::new()] [HashMap<::std::string::String, i64>]);
}
pub mod use_some_as_none {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::core::option::Option::Some as None;
    shadowed_wagon!(UseSomeAsNone [default = None(3)] [::core::option::Option<i64>]);
}
pub mod use_none_as_some {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::core::option::Option::None as Some;
    shadowed_wagon!(UseNoneAsSome [default = Some] [::core::option::Option<i64>]);
}
pub mod use_vec_as_string {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::std::vec::Vec as String;
    shadowed_wagon!(UseVecAsString [default = String::new()] [String<u8>]);
}
pub mod use_vec_macro_as {
    use caravan_rpc::{RpcError, wagon};
    use serde_json::Value;
    use ::std::vec as list;
    shadowed_wagon!(UseVecMacroAs [default = list![1, 2]] [::std::vec::Vec<i64>]);
}

shadowed! {
    lv_vec::LvVec LvVecHttpClient r#"[11,12]"#;
    lv_opt::LvOpt LvOptHttpClient r#"[11,12]"#;
    lv_u8::LvU8 LvU8HttpClient r#"[82,105]"#;
    lv_ref::LvRef LvRefHttpClient r#"[11,12]"#;
    lv_slice::LvSlice LvSliceHttpClient r#"[11,12]"#;
    lv_bytes_alias::LvBytesAlias LvBytesAliasHttpClient r#"[82,105]"#;
    al_vec_array::AlVecArray AlVecArrayHttpClient r#"[1,2]"#;
    al_vec_ref::AlVecRef AlVecRefHttpClient r#"[1,2]"#;
    al_vec_opt::AlVecOpt AlVecOptHttpClient r#"[1,2]"#;
    al_vec_string::AlVecString AlVecStringHttpClient r#""""#;
    al_vec_string_from::AlVecStringFrom AlVecStringFromHttpClient r#""x""#;
    ty_vec_new::TyVecNew TyVecNewHttpClient r#"9"#;
    al_string_box::AlStringBox AlStringBoxHttpClient r#""x""#;
    al_string_vec::AlStringVec AlStringVecHttpClient r#"[]"#;
    al_string_vec_from::AlStringVecFrom AlStringVecFromHttpClient r#"[120]"#;
    ty_string_new::TyStringNew TyStringNewHttpClient r#""new""#;
    ty_string_from::TyStringFrom TyStringFromHttpClient r#""from x""#;
    ty_string_into::TyStringInto TyStringIntoHttpClient r#""from x""#;
    al_option_vec::AlOptionVec AlOptionVecHttpClient r#"[1,2]"#;
    al_option_vec_new::AlOptionVecNew AlOptionVecNewHttpClient r#"[]"#;
    ty_option::TyOption TyOptionHttpClient r#"4"#;
    al_box_vec::AlBoxVec AlBoxVecHttpClient r#"[]"#;
    al_box_option::AlBoxOption AlBoxOptionHttpClient r#"5"#;
    al_box_none::AlBoxNone AlBoxNoneHttpClient r#"null"#;
    ty_box_new::TyBoxNew TyBoxNewHttpClient r#"15"#;
    al_bytes_vec::AlBytesVec AlBytesVecHttpClient r#"[72,105]"#;
    al_bytes_vec_new::AlBytesVecNew AlBytesVecNewHttpClient r#"[]"#;
    al_bytes_to_vec::AlBytesToVec AlBytesToVecHttpClient r#"[72,105]"#;
    al_bytes_i64::AlBytesI64 AlBytesI64HttpClient r#"[1,2]"#;
    al_bytes_wide::AlBytesWide AlBytesWideHttpClient r#"[1000,2]"#;
    al_bytes_string::AlBytesString AlBytesStringHttpClient r#""""#;
    al_bytes_opt::AlBytesOpt AlBytesOptHttpClient r#"[72,105]"#;
    ty_bytes::TyBytes TyBytesHttpClient r#"[300]"#;
    deref_bstr::DerefBstr DerefBstrHttpClient r#"[72,105]"#;
    al_hashmap_vec::AlHashmapVec AlHashmapVecHttpClient r#"[]"#;
    al_btreemap_vec::AlBtreemapVec AlBtreemapVecHttpClient r#"[]"#;
    ty_hashmap_new::TyHashmapNew TyHashmapNewHttpClient r#"1"#;
    ty_btreemap_new::TyBtreemapNew TyBtreemapNewHttpClient r#"2"#;
    const_none_int::ConstNoneInt ConstNoneIntHttpClient r#"7"#;
    const_none_opt::ConstNoneOpt ConstNoneOptHttpClient r#"5"#;
    fn_some_int::FnSomeInt FnSomeIntHttpClient r#"6"#;
    fn_some_opt::FnSomeOpt FnSomeOptHttpClient r#"6"#;
    fn_some_vec::FnSomeVec FnSomeVecHttpClient r#"[3,3]"#;
    fn_some_opt_str::FnSomeOptStr FnSomeOptStrHttpClient r#""user""#;
    fn_some_opt_string::FnSomeOptString FnSomeOptStringHttpClient r#""user""#;
    const_none_ref::ConstNoneRef ConstNoneRefHttpClient r#""none""#;
    fn_some_str::FnSomeStr FnSomeStrHttpClient r#""some""#;
    use_vec_as_list::UseVecAsList UseVecAsListHttpClient r#"[]"#;
    use_string_as_vec::UseStringAsVec UseStringAsVecHttpClient r#""""#;
    use_string_as_vec_from::UseStringAsVecFrom UseStringAsVecFromHttpClient r#""x""#;
    use_btree_as_hash::UseBtreeAsHash UseBtreeAsHashHttpClient r#"{}"#;
    use_some_as_none::UseSomeAsNone UseSomeAsNoneHttpClient r#"3"#;
    use_none_as_some::UseNoneAsSome UseNoneAsSomeHttpClient r#"null"#;
    use_vec_as_string::UseVecAsString UseVecAsStringHttpClient r#"[]"#;
    use_vec_macro_as::UseVecMacroAs UseVecMacroAsHttpClient r#"[1,2]"#;
}

/// The JSON form on a wagon without a description: decoded at each call that
/// leaves the argument out, as an argument is; there is no file, so negative
/// zero is a default of a float like any other value.
#[wagon]
pub trait BareJson: Send + Sync {
    fn zero(&self, #[default(json = "-0.0")] p: f64) -> Result<String, RpcError>;
    fn zero_int(&self, #[default(json = "-0")] p: i64) -> Result<String, RpcError>;
    fn wide(&self, #[default(json = "1e300")] p: f32) -> Result<String, RpcError>;
    fn text(&self, #[default(json = "\"x\"")] p: i64) -> Result<String, RpcError>;
    fn large(&self, #[default(json = "300")] p: u8) -> Result<String, RpcError>;
}

impl BareJson for Provider {
    fn zero(&self, p: f64) -> Result<String, RpcError> {
        Ok(format!("{p:?}"))
    }
    fn zero_int(&self, p: i64) -> Result<String, RpcError> {
        Ok(format!("{p:?}"))
    }
    fn wide(&self, p: f32) -> Result<String, RpcError> {
        Ok(format!("{p:?}"))
    }
    fn text(&self, p: i64) -> Result<String, RpcError> {
        Ok(format!("{p:?}"))
    }
    fn large(&self, p: u8) -> Result<String, RpcError> {
        Ok(format!("{p:?}"))
    }
}

/// How many times the message argument of `counted`'s default was evaluated.
static MESSAGES: AtomicUsize = AtomicUsize::new(0);

/// Expressions that decode JSON text themselves, as the JSON form's value is
/// decoded: each is the author's expression, evaluated as written, whatever
/// its path or its wrapping. A `Vec<u8>` decoded from `[72,105]` by Serde is
/// those two bytes, while the JSON form's value would be base64 text.
#[wagon]
pub trait Decoding: Send + Sync {
    fn plain(
        &self,
        #[default = core::result::Result::expect(caravan_rpc::codec::from_wire_str("[72,105]"), "constant byte list")]
        p: Vec<u8>,
    ) -> Result<Value, RpcError>;
    fn counted(
        &self,
        #[default = core::result::Result::expect(
            caravan_rpc::codec::from_wire_str("[72,105]"),
            { MESSAGES.fetch_add(1, Ordering::SeqCst); "counted" },
        )]
        p: Vec<u8>,
    ) -> Result<Value, RpcError>;
    fn rooted(
        &self,
        #[default = ::core::result::Result::expect(::caravan_rpc::codec::from_wire_str("[72,105]"), "m")]
        p: Vec<u8>,
    ) -> Result<Value, RpcError>;
    fn std_path(
        &self,
        #[default = std::result::Result::expect(caravan_rpc::codec::from_wire_str("[72,105]"), "m")]
        p: Vec<u8>,
    ) -> Result<Value, RpcError>;
    fn used(
        &self,
        #[default = core::result::Result::expect(from_wire_str("[72,105]"), "m")]
        p: Vec<u8>,
    ) -> Result<Value, RpcError>;
    fn block(
        &self,
        #[default = { core::result::Result::expect(caravan_rpc::codec::from_wire_str("[72,105]"), "m") }]
        p: Vec<u8>,
    ) -> Result<Value, RpcError>;
    fn paren(
        &self,
        #[default = (core::result::Result::expect(caravan_rpc::codec::from_wire_str("[72,105]"), "m"))]
        p: Vec<u8>,
    ) -> Result<Value, RpcError>;
    fn text(
        &self,
        #[default = core::result::Result::expect(caravan_rpc::codec::from_wire_str("\"x\""), "m")]
        p: String,
    ) -> Result<Value, RpcError>;
}

impl Decoding for Provider {
    fn plain(&self, p: Vec<u8>) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
    fn counted(&self, p: Vec<u8>) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
    fn rooted(&self, p: Vec<u8>) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
    fn std_path(&self, p: Vec<u8>) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
    fn used(&self, p: Vec<u8>) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
    fn block(&self, p: Vec<u8>) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
    fn paren(&self, p: Vec<u8>) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
    fn text(&self, p: String) -> Result<Value, RpcError> {
        Ok(serde_json::to_value(&p).expect("a JSON value"))
    }
}

/// Serve every trait, with no authentication, and return the URL.
fn serve() -> String {
    // SAFETY: called before any other thread of this process starts.
    unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
    provide::<dyn BareJson>(Arc::new(Provider));
    provide::<dyn Decoding>(Arc::new(Provider));
    let mounted = shadowed_mount(mount())
        .interface::<dyn BareJson>()
        .interface::<dyn Decoding>()
        .build()
        .expect("the serving checks pass");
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

fn url() -> &'static str {
    static URL: OnceLock<String> = OnceLock::new();
    URL.get_or_init(serve)
}

fn faults(calls: &[(String, String, String)]) -> Vec<String> {
    calls
        .iter()
        .filter(|(_, got, want)| got != want)
        .map(|(row, got, want)| format!("{row}: got {got}, want {want}"))
        .collect()
}

#[test]
fn every_default_applies_the_value_its_tokens_denote() {
    let calls = calls(url());
    let faults = faults(&calls);
    assert!(faults.is_empty(), "{} wrong values:\n{}", faults.len(), faults.join("\n"));
    assert_eq!(calls.len(), 107);
}

/// A name the author's scope gives a meaning of its own keeps it in a
/// default: `vec![1, 2]` under a module's own `vec!` that adds 10 to each
/// element is `[11, 12]`, and `[1, 2]` for a `Vec<i64>` where `Vec<T>` is
/// `[T; 2]` is that array.
#[test]
fn a_default_means_what_its_names_mean_where_it_is_written() {
    let calls = shadowed_calls(url());
    let faults = faults(&calls);
    assert!(faults.is_empty(), "{} wrong values:\n{}", faults.len(), faults.join("\n"));
    assert_eq!(calls.len(), 55);
}

/// An expression that decodes JSON text itself is the author's, evaluated as
/// written: the bytes Serde decodes from `[72,105]`, each argument evaluated
/// (the message of `counted` once, at the one call that leaves its argument
/// out), however the paths are spelled and whatever wraps the call. Which
/// attribute the author wrote decides how a default is applied, never the
/// shape of the expression.
#[test]
fn an_expression_that_decodes_json_is_evaluated_as_written() {
    let client = client_with::<DecodingHttpClient>(ClientOptions::new().url(url())).expect("the client");
    let bytes = |got: Result<Value, RpcError>| match got {
        Ok(value) => value.to_string(),
        Err(e) => format!("error: {e}"),
    };
    let before = MESSAGES.load(Ordering::SeqCst);
    let calls = vec![
        ("plain".to_string(), bytes(client.plain_call().send()), "[72,105]".to_string()),
        ("counted".to_string(), bytes(client.counted_call().send()), "[72,105]".to_string()),
        ("rooted".to_string(), bytes(client.rooted_call().send()), "[72,105]".to_string()),
        ("std_path".to_string(), bytes(client.std_path_call().send()), "[72,105]".to_string()),
        ("used".to_string(), bytes(client.used_call().send()), "[72,105]".to_string()),
        ("block".to_string(), bytes(client.block_call().send()), "[72,105]".to_string()),
        ("paren".to_string(), bytes(client.paren_call().send()), "[72,105]".to_string()),
        ("text".to_string(), bytes(client.text_call().send()), "\"x\"".to_string()),
    ];
    let faults = faults(&calls);
    assert!(faults.is_empty(), "{} wrong values:\n{}", faults.len(), faults.join("\n"));
    assert_eq!(MESSAGES.load(Ordering::SeqCst) - before, 1, "the message argument is evaluated");
    // An argument the call sends is the argument: the default is not evaluated.
    let sent = bytes(client.counted_call().p(vec![1]).send());
    assert_eq!(sent, "[1]");
    assert_eq!(MESSAGES.load(Ordering::SeqCst) - before, 1);
}

/// A JSON default the type holds is applied, negative zero included; one it
/// does not hold fails each call that leaves the argument out as an internal
/// error of the provider, which says why.
#[test]
fn a_json_default_is_decoded_at_each_call() {
    let client = client_with::<BareJsonHttpClient>(ClientOptions::new().url(url())).expect("the client");
    assert_eq!(client.zero_call().send().unwrap(), "-0.0");
    assert_eq!(client.zero_int_call().send().unwrap(), "0");
    for (got, why) in [
        (client.wide_call().send(), "of wide is not a value of its Rust type: the number 1e300 is outside the range of f32"),
        (client.text_call().send(), "of text is not a value of its Rust type"),
        (client.large_call().send(), "of large is not a value of its Rust type"),
    ] {
        let e = got.expect_err("an internal error").to_string();
        assert!(e.contains("HTTP 500") && e.contains(why), "{e}");
    }
    // What the provider says of `1e300` for an `f32`: finite, and outside
    // the type.
    let e = caravan_rpc::codec::from_wire_str::<f32>("1e300").unwrap_err().to_string();
    assert!(e.contains("the number 1e300 is outside the range of f32"), "{e}");
    let e = caravan_rpc::codec::from_wire_str::<Vec<f32>>("[1e300]").unwrap_err().to_string();
    assert!(e.contains("the number 1e300 is outside the range of f32"), "{e}");
}
