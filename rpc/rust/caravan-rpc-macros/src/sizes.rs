//! The size of what the macros emit is linear in the size of what the author
//! wrote: each construct is expanded here, in-process, at four sizes, and
//! the tokens it emits are counted. The first two sizes fix a line,
//! `a + b·n`; the two larger sizes must stay within it (with a tenth of
//! slack), so any growth faster than linear fails.

use std::path::PathBuf;

use proc_macro2::{Span, TokenStream as TokenStream2, TokenTree};
use quote::{format_ident, quote};
use syn::{DeriveInput, Expr, ItemTrait, LitStr, Type};

use crate::anchor::{Described, Mode};
use crate::args::WagonArgs;
use crate::defaults;
use crate::description::model::{
    Description, Field, Json, Kind, Method, NamedForm, NamedType, Number, Param, Type as Schema,
    Version,
};
use crate::expand;

/// Every token, the groups' own included, counted with a work list.
fn tokens(stream: TokenStream2) -> usize {
    let mut count = 0;
    let mut work = vec![stream];
    while let Some(stream) = work.pop() {
        for tt in stream {
            count += 1;
            if let TokenTree::Group(g) = tt {
                work.push(g.stream());
            }
        }
    }
    count
}

/// How deep what rustc parses nests, as the tokens tell it: each group one
/// level more, and within one expression, each binary operator (`+`, `*`,
/// `&&`, …; not `<` and `>`, which mostly bracket generics) one level more,
/// as a chain `a + b + c` parses to a tree as deep as it is long. A `,`, a
/// `;` or a block ends the expression. Counted with a work list.
fn nesting(stream: TokenStream2) -> usize {
    use proc_macro2::{Delimiter, Spacing};
    let mut deepest = 0;
    // A stream, and the depth it starts at.
    let mut work = vec![(stream, 0usize)];
    while let Some((stream, base)) = work.pop() {
        let mut chain = 0;
        let mut joint = false;
        for tt in stream {
            match tt {
                TokenTree::Punct(p) => {
                    let c = p.as_char();
                    // The second character of `&&`, `||`, `::` and the like
                    // continues the operator the first began.
                    let continues = joint;
                    joint = p.spacing() == Spacing::Joint;
                    if continues {
                        continue;
                    }
                    match c {
                        ',' | ';' => chain = 0,
                        '+' | '-' | '*' | '/' | '%' | '&' | '|' | '^' => {
                            chain += 1;
                            deepest = deepest.max(base + chain);
                        }
                        _ => {}
                    }
                }
                TokenTree::Group(g) => {
                    joint = false;
                    let brace = g.delimiter() == Delimiter::Brace;
                    work.push((g.stream(), base + chain + 1));
                    deepest = deepest.max(base + chain + 1);
                    if brace {
                        chain = 0;
                    }
                }
                _ => joint = false,
            }
        }
    }
    deepest
}

fn schema(kind: Kind) -> Schema {
    Schema {
        kind,
        nullable: false,
    }
}

fn nullable(kind: Kind) -> Schema {
    Schema {
        kind,
        nullable: true,
    }
}

fn list(of: Schema) -> Kind {
    Kind::List(Box::new(of))
}

fn description(methods: Vec<Method>, types: Vec<NamedType>) -> Description {
    Description {
        name: "Sizes".into(),
        version: Version {
            major: 1,
            minor: 0,
            patch: 0,
        },
        methods,
        errors: Vec::new(),
        types,
    }
}

fn method(name: String, params: Vec<Param>) -> Method {
    Method {
        name,
        params,
        result: None,
        errors: Vec::new(),
    }
}

/// The expansion of `item` as a described wagon of `desc`, in a check build.
fn described(item: ItemTrait, desc: Description) -> TokenStream2 {
    let lit = LitStr::new("sizes.interface.json", Span::call_site());
    let args = WagonArgs {
        caller: false,
        description: Some(lit.clone()),
        name: None,
    };
    let anchored = Described {
        lit,
        path: PathBuf::from("sizes.interface.json"),
        mode: Mode::Check,
        description: Some(desc),
    };
    expand::expand_described(&item, &args, || Ok(Some(anchored)))
        .unwrap_or_else(|e| panic!("the described wagon expands: {e}"))
}

fn bare(item: ItemTrait) -> TokenStream2 {
    expand::expand(WagonArgs::default(), item).unwrap_or_else(|e| panic!("the wagon expands: {e}"))
}

/// A described wagon of one method `m` whose parameter `p` of type `ty` has
/// the default `#[default = <form>]`, the file stating the value the form
/// reads as.
fn rust_default(form: TokenStream2, ty: TokenStream2, kind: Schema) -> TokenStream2 {
    let expr: Expr = syn::parse2(form.clone()).expect("an expression");
    let rust_ty: Type = syn::parse2(ty.clone()).expect("a type");
    let json = defaults::to_json(&expr, Some(&rust_ty))
        .unwrap_or_else(|r| panic!("{form}: {}", r.message));
    let item: ItemTrait = syn::parse_quote! {
        pub trait Sizes: Send + Sync {
            fn m(&self, #[default = #form] p: #ty) -> Result<(), RpcError>;
        }
    };
    let param = Param {
        name: "p".into(),
        schema: kind,
        default: Some(json),
    };
    described(item, description(vec![method("m".into(), vec![param])], Vec::new()))
}

/// As [`rust_default`], with `#[default(json = "<text>")]`.
fn json_default(text: &str, ty: TokenStream2, kind: Schema, types: Vec<NamedType>) -> TokenStream2 {
    let json = defaults::parse_json(text).expect("JSON");
    let item: ItemTrait = syn::parse_quote! {
        pub trait Sizes: Send + Sync {
            fn m(&self, #[default(json = #text)] p: #ty) -> Result<(), RpcError>;
        }
    };
    let param = Param {
        name: "p".into(),
        schema: kind,
        default: Some(json),
    };
    described(item, description(vec![method("m".into(), vec![param])], types))
}

fn int(i: usize) -> Json {
    Json::Number(Number::json(&i.to_string()))
}

/// Each construct, and its expansion at size `n`.
type Construct = (&'static str, fn(usize) -> TokenStream2);

const CONSTRUCTS: [Construct; 17] = [
    ("list default, integers", |n| {
        let items = (0..n).map(|i| proc_macro2::Literal::usize_unsuffixed(i));
        rust_default(
            quote! { vec![#(#items),*] },
            quote! { Vec<i64> },
            schema(list(schema(Kind::Integer))),
        )
    }),
    ("list default, strings", |n| {
        let items = (0..n).map(|i| format!("s{i}"));
        rust_default(
            quote! { vec![#(String::from(#items)),*] },
            quote! { Vec<String> },
            schema(list(schema(Kind::String))),
        )
    }),
    ("list default, Some elements", |n| {
        let items = (0..n).map(|i| proc_macro2::Literal::usize_unsuffixed(i));
        rust_default(
            quote! { vec![#(Some(#items)),*] },
            quote! { Vec<Option<i64>> },
            schema(list(nullable(Kind::Integer))),
        )
    }),
    ("list default, bytes", |n| {
        let items = (0..n).map(|i| proc_macro2::Literal::usize_unsuffixed(i % 256));
        rust_default(
            quote! { vec![#(#items),*] },
            quote! { Vec<u8> },
            schema(Kind::Bytes),
        )
    }),
    ("nested list default", |n| {
        let items = (0..n).map(|i| proc_macro2::Literal::usize_unsuffixed(i));
        rust_default(
            quote! { vec![#(vec![#items]),*] },
            quote! { Vec<Vec<i64>> },
            schema(list(schema(list(schema(Kind::Integer))))),
        )
    }),
    ("map default, JSON form", |n| {
        let members: Vec<String> = (0..n).map(|i| format!("\"k{i:04}\":{i}")).collect();
        json_default(
            &format!("{{{}}}", members.join(",")),
            quote! { ::std::collections::BTreeMap<String, i64> },
            schema(Kind::Map(Box::new(schema(Kind::Integer)))),
            Vec::new(),
        )
    }),
    ("struct default, JSON form", |n| {
        let members: Vec<String> = (0..n).map(|i| format!("\"f{i:04}\":{i}")).collect();
        let fields = (0..n)
            .map(|i| Field {
                name: format!("f{i:04}"),
                ty: schema(Kind::Integer),
                required: true,
            })
            .collect();
        json_default(
            &format!("{{{}}}", members.join(",")),
            quote! { Rec },
            schema(Kind::Ref("Rec".into())),
            vec![NamedType {
                name: "Rec".into(),
                form: NamedForm::Struct(fields),
            }],
        )
    }),
    // A default `n` lists deep: the sizes are depths (`DEPTHS`), the deepest
    // within the depth a described wagon takes.
    ("default at depth", |depth| {
        let mut form = quote! { 1 };
        let mut ty = quote! { i64 };
        let mut kind = schema(Kind::Integer);
        for _ in 0..depth {
            form = quote! { vec![#form] };
            ty = quote! { Vec<#ty> };
            kind = schema(list(kind));
        }
        rust_default(form, ty, kind)
    }),
    ("bare wagon, n methods", |n| {
        let methods = (0..n).map(|i| format_ident!("m{i}"));
        bare(syn::parse_quote! {
            pub trait Sizes: Send + Sync {
                #(fn #methods(&self) -> Result<(), RpcError>;)*
            }
        })
    }),
    ("bare wagon, a method of n parameters", |n| {
        let params = (0..n).map(|i| format_ident!("p{i}"));
        bare(syn::parse_quote! {
            pub trait Sizes: Send + Sync {
                fn m(&self #(, #params: i64)*) -> Result<(), RpcError>;
            }
        })
    }),
    ("bare wagon, n defaulted parameters", |n| {
        let params = (0..n).map(|i| format_ident!("p{i}"));
        bare(syn::parse_quote! {
            pub trait Sizes: Send + Sync {
                fn m(&self #(, #[default = 0] #params: i64)*) -> Result<(), RpcError>;
            }
        })
    }),
    ("described wagon, n methods", |n| {
        let names: Vec<String> = (0..n).map(|i| format!("m{i:04}")).collect();
        let idents = names.iter().map(|m| format_ident!("{m}"));
        let item: ItemTrait = syn::parse_quote! {
            pub trait Sizes: Send + Sync {
                #(fn #idents(&self, #[default = 1] p: i64) -> Result<(), RpcError>;)*
            }
        };
        let methods = names
            .into_iter()
            .map(|m| {
                method(
                    m,
                    vec![Param {
                        name: "p".into(),
                        schema: schema(Kind::Integer),
                        default: Some(int(1)),
                    }],
                )
            })
            .collect();
        described(item, description(methods, Vec::new()))
    }),
    ("described wagon, n defaulted parameters", |n| {
        let names: Vec<String> = (0..n).map(|i| format!("p{i:04}")).collect();
        let idents = names.iter().map(|p| format_ident!("{p}"));
        let item: ItemTrait = syn::parse_quote! {
            pub trait Sizes: Send + Sync {
                fn m(&self #(, #[default = 1] #idents: i64)*) -> Result<(), RpcError>;
            }
        };
        let params = names
            .into_iter()
            .map(|p| Param {
                name: p,
                schema: schema(Kind::Integer),
                default: Some(int(1)),
            })
            .collect();
        described(item, description(vec![method("m".into(), params)], Vec::new()))
    }),
    ("WireShape struct, n fields", |n| {
        let fields = (0..n).map(|i| format_ident!("f{i}"));
        let input: DeriveInput = syn::parse_quote! {
            pub struct S { #(pub #fields: i64,)* }
        };
        crate::shape::derive_or_report(input)
    }),
    ("WireShape enum, n values", |n| {
        let values = (0..n).map(|i| format_ident!("V{i}"));
        let input: DeriveInput = syn::parse_quote! {
            pub enum E { #(#values,)* }
        };
        crate::shape::derive_or_report(input)
    }),
    ("WagonError enum, n variants", |n| {
        let variants = (0..n).map(|i| format_ident!("V{i}"));
        let input: DeriveInput = syn::parse_quote! {
            pub enum Failure { #(#variants { message: String },)* Other(RpcError) }
        };
        crate::wagon_error::derive_or_report(input)
    }),
    ("include_interface!, n types, and its wagon", |n| {
        let names: Vec<String> = (0..n).map(|i| format!("T{i:04}")).collect();
        let types = names
            .iter()
            .map(|t| NamedType {
                name: t.clone(),
                form: NamedForm::Struct(vec![Field {
                    name: "a".into(),
                    ty: schema(Kind::Integer),
                    required: true,
                }]),
            })
            .collect();
        let params = names
            .iter()
            .enumerate()
            .map(|(i, t)| Param {
                name: format!("p{i:04}"),
                schema: schema(Kind::Ref(t.clone())),
                default: None,
            })
            .collect();
        let desc = description(vec![method("m".into(), params)], types);
        let lit = LitStr::new("sizes.interface.json", Span::call_site());
        let code = crate::generate::generated(&lit, &desc, false);
        let file: syn::File = syn::parse2(code.clone()).expect("the generated code parses");
        let mut item = file
            .items
            .into_iter()
            .find_map(|i| match i {
                syn::Item::Trait(t) => Some(t),
                _ => None,
            })
            .expect("the generated trait");
        item.attrs.retain(|a| !a.path().segments.iter().any(|s| s.ident == "wagon"));
        let wagon = described(item, desc);
        quote! { #code #wagon }
    }),
];

const SIZES: [usize; 4] = [8, 32, 128, 512];

/// The depths of "default at depth", which a described wagon takes (its
/// types nest at most `check::MAX_DEPTH` levels).
const DEPTHS: [usize; 4] = [3, 6, 12, 24];

/// Each construct's tokens at each size, and the line the first two fix.
#[test]
fn what_the_macros_emit_grows_linearly() {
    let mut faults = Vec::new();
    println!("| construct | sizes | tokens | b (tokens per unit) |");
    println!("|---|---|---|---|");
    for (name, construct) in CONSTRUCTS {
        if name == "default at depth" {
            continue;
        }
        let counts: Vec<usize> = SIZES.iter().map(|&n| tokens(construct(n))).collect();
        let (x0, x1) = (SIZES[0] as f64, SIZES[1] as f64);
        let (y0, y1) = (counts[0] as f64, counts[1] as f64);
        let b = (y1 - y0) / (x1 - x0);
        let a = y0 - b * x0;
        println!("| {name} | {SIZES:?} | {counts:?} | {b:.1} |");
        for (&n, &count) in SIZES.iter().zip(&counts).skip(2) {
            let bound = (a + b * n as f64) * 1.1;
            if count as f64 > bound {
                faults.push(format!("{name}: {count} tokens at {n}, beyond {bound:.0}"));
            }
        }
    }
    assert!(faults.is_empty(), "superlinear growth:\n{}", faults.join("\n"));
}

/// The sizes the nesting of what is emitted is measured at.
const NESTING_SIZES: [usize; 5] = [8, 32, 128, 512, 2048];

/// The deepest any construct's emitted code nests ([`nesting`]), at any size.
const MAX_NESTING: usize = 32;

/// How deep what each construct emits nests does not grow with its size: at
/// every size it is within [`MAX_NESTING`], so rustc's own recursion over
/// the code (its parser, its checks, the evaluation of a constant) is
/// bounded however long a default, a trait or a type is. A default nested
/// lists deep is measured at its depths, which a described wagon bounds.
#[test]
fn what_the_macros_emit_nests_no_deeper_as_it_grows() {
    let mut faults = Vec::new();
    println!("| construct | sizes | nesting |");
    println!("|---|---|---|");
    for (name, construct) in CONSTRUCTS {
        let sizes: Vec<usize> = if name == "default at depth" {
            vec![3, 6, 12, 24, crate::check::MAX_DEPTH]
        } else {
            NESTING_SIZES.to_vec()
        };
        let depths: Vec<usize> = sizes.iter().map(|&n| nesting(construct(n))).collect();
        println!("| {name} | {sizes:?} | {depths:?} |");
        for (n, depth) in sizes.iter().zip(&depths) {
            if *depth > MAX_NESTING {
                faults.push(format!("{name}: nests {depth} deep at {n}"));
            }
        }
    }
    assert!(faults.is_empty(), "nesting beyond {MAX_NESTING}:\n{}", faults.join("\n"));
}

/// The measure sees what rustc overflowed on: a sum of many terms.
#[test]
fn a_long_sum_nests_as_deep_as_it_is_long() {
    let terms = (0..100).map(|i| quote! { (f(#i) as usize) });
    let sum = quote! { const N: usize = 0usize #(+ #terms)*; };
    assert!(nesting(sum) > 100);
    let list = (0..100).map(|i| quote! { f(#i) });
    let flat = quote! { const N: usize = g(&[#(#list),*]); };
    assert!(nesting(flat) < 6, "{}", nesting(quote! { const N: usize = g(&[f(1), f(2)]); }));
}

/// A default nested `d` lists deep names, at each of its `d` places, the
/// path to it: what is emitted grows with `d²`, and no faster. The depth
/// stops at the most a described wagon's types nest, `check::MAX_DEPTH`:
/// a default nested deeper is refused before anything is emitted for it.
#[test]
fn a_default_at_depth_grows_with_the_square_of_its_depth_and_stops() {
    let construct = CONSTRUCTS
        .iter()
        .find(|(name, _)| *name == "default at depth")
        .expect("the construct")
        .1;
    let counts: Vec<f64> = DEPTHS.iter().map(|&d| tokens(construct(d)) as f64).collect();
    let x: Vec<f64> = DEPTHS.iter().map(|&d| d as f64).collect();
    // The parabola through the first three sizes.
    let c = ((counts[2] - counts[0]) / (x[2] - x[0]) - (counts[1] - counts[0]) / (x[1] - x[0]))
        / (x[2] - x[1]);
    let b = (counts[1] - counts[0]) / (x[1] - x[0]) - c * (x[0] + x[1]);
    let a = counts[0] - b * x[0] - c * x[0] * x[0];
    let bound = (a + b * x[3] + c * x[3] * x[3]) * 1.1;
    println!("| default at depth | {DEPTHS:?} | {counts:?} | {c:.1}·d² + {b:.1}·d |");
    assert!(counts[3] <= bound, "{} tokens at depth {}, beyond {bound:.0}", counts[3], x[3]);
    let deepest = crate::check::MAX_DEPTH;
    let at = |depth: usize| {
        let mut form = quote! { 1 };
        for _ in 0..depth {
            form = quote! { vec![#form] };
        }
        let expr: Expr = syn::parse2(form).expect("an expression");
        defaults::to_json(&expr, None).err().map(|r| r.message)
    };
    assert_eq!(at(deepest), None, "a default {deepest} lists deep is read");
    let refused = at(deepest + 1);
    assert!(
        refused.as_deref().is_some_and(|m| m.contains("more than 30 levels deep")),
        "{refused:?}"
    );
}
