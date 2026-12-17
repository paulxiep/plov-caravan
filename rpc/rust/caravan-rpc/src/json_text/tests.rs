use serde::Deserialize;
use serde_json::Value;
use serde_json::value::RawValue;

use super::*;

/// `depth` arrays and objects in turn around `core`.
fn nested(depth: usize, core: &str) -> String {
    let (mut open, mut close) = (String::new(), String::new());
    for level in 0..depth {
        let (o, c) = if level % 2 == 0 { ("[", "]") } else { ("{\"a\":", "}") };
        open.push_str(o);
        close.insert_str(0, c);
    }
    open + core + &close
}

fn faults(text: &str) -> (Option<String>, Option<String>) {
    let checked = check(text).unwrap_or_else(|e| panic!("{text}: {e}"));
    (checked.envelope, checked.inside)
}

#[test]
fn texts_that_follow_the_rules_have_no_fault() {
    for text in [
        "null",
        " [ ] ",
        "\t{\r\n}",
        r#"{"a":{"a":1},"b":[{"a":1},{"a":1}]}"#,
        // Names that only look alike.
        r#"{"k":1,"K":2,"\u00e9":3,"e\u0301":4,"":5," ":6}"#,
        // A pair, in either case of its digits, as a name and as a value.
        r#"{"\ud83d\ude00":"\uD83D\uDE00"}"#,
        // The ends of the range a pair can spell: U+10000 and U+10FFFF.
        r#"{"\ud800\udc00":"\udbff\udfff","\uDBFF\uDFFF":"\uD800\uDC00"}"#,
        // U+FFFD, a backslash before `ud800`, and brackets in a string.
        "{\"\u{fffd}\":\"\\ufffd\",\"\\\\ud800\":\"\\\\ud800\",\"b\":\"[[{{\\\"[\"}",
        "[0,-0,1.50,-1e+5,1E-2,1e308,1e-999,0e999,12345678901234567890]",
    ] {
        assert_eq!(faults(text), (None, None), "{text}");
    }
}

#[test]
fn a_fault_names_its_place_and_its_side_of_the_envelope() {
    for (text, message) in [
        (r#"{"args":{},"args":{}}"#, r#"repeated name "args" in the outermost value"#),
        (r#"{"args":1,"\u0061rgs":1}"#, r#"repeated name "args" in the outermost value"#),
        (r#"{"\ud800":1}"#, "unpaired surrogate in a name of the outermost value"),
    ] {
        assert_eq!(faults(text), (Some(message.to_string()), None), "{text}");
    }
    for (text, message) in [
        (r#"{"args":{"a":1,"\u0061":1}}"#, r#"repeated name "a" in args"#),
        (r#"{"args":{"m":[0,{"x y":{"k":1,"k":2}}]}}"#, r#"repeated name "k" in args.m[1]["x y"]"#),
        (r#"{"args":{"a":{"b":1},"t":"\ud800"}}"#, "unpaired surrogate in args.t"),
        (r#"{"args":["\udc00\ud800"]}"#, "unpaired surrogate in args[0]"),
        (r#"{"a":"\ud800x"}"#, "unpaired surrogate in a"),
        (r#"{"a":"\uD800"}"#, "unpaired surrogate in a"),
        (r#"{"a":"\uDC00"}"#, "unpaired surrogate in a"),
        (r#"{"a":"\uDBFF\uD800"}"#, "unpaired surrogate in a"),
        (r#"{"args":{"\uD800":1}}"#, "unpaired surrogate in a name of args"),
        (r#"{"args":{"\uDFFF":1}}"#, "unpaired surrogate in a name of args"),
        (r#"{"a":"\ud800\u0041"}"#, "unpaired surrogate in a"),
        (r#"{"a":"\ud800\ud83d\ude00"}"#, "unpaired surrogate in a"),
        (r#"{"args":{"\udfff":1}}"#, "unpaired surrogate in a name of args"),
        (r#""\ud800""#, "unpaired surrogate in the outermost value"),
        (r#"{"args":{"n":[-1e999]}}"#, "number out of range in args.n[0]"),
    ] {
        assert_eq!(faults(text), (None, Some(message.to_string())), "{text}");
    }
}

#[test]
fn a_number_is_out_of_range_where_no_double_holds_it() {
    let digits = |n: usize| format!("1{}", "0".repeat(n));
    for text in [digits(308), format!("{}.5", digits(308)), format!("0.{}", digits(400))] {
        assert_eq!(faults(&text), (None, None), "{text}");
        assert!(serde_json::from_str::<f64>(&text).is_ok(), "{text}");
    }
    for text in [digits(309), format!("-{}.5", digits(309)), "1.8e308".to_string()] {
        assert!(faults(&text).1.is_some(), "{text}");
        assert!(serde_json::from_str::<f64>(&text).is_err(), "{text}");
    }
}

#[test]
fn each_side_reports_its_first_fault() {
    let (envelope, inside) = faults(r#"{"a":{"x":"\ud800","x":1,"x":2},"a":{},"b":1,"b":1}"#);
    assert_eq!(envelope.as_deref(), Some(r#"repeated name "a" in the outermost value"#));
    assert_eq!(inside.as_deref(), Some("unpaired surrogate in a.x"));

    // A name that is not whole is still a step on the way to what it holds.
    let (envelope, inside) = faults(r#"{"\ud800":["\udc00"],"\ud800":{"a":1,"a":1}}"#);
    assert_eq!(envelope.as_deref(), Some("unpaired surrogate in a name of the outermost value"));
    assert_eq!(inside.as_deref(), Some(r#"unpaired surrogate in ["\\ud800"][0]"#));
}

/// Only the first fault is described, so a text full of them costs no more
/// than any other.
#[test]
fn a_text_full_of_faults_is_read_once() {
    let name = "n".repeat(50);
    let text = format!("[{}{{{}}}{}]", "[".repeat(200), vec![format!("\"{name}\":0"); 50_000].join(","), "]".repeat(200));
    let started = std::time::Instant::now();
    assert!(faults(&text).1.is_some());
    assert!(started.elapsed() < std::time::Duration::from_secs(2), "{:?}", started.elapsed());
}

#[test]
fn a_repeated_name_is_found_among_any_number_of_names() {
    for count in [1, 7, 8, 9, 10, 1000] {
        let names: Vec<String> = (0..count).map(|i| format!("\"n{i}\":{{\"n0\":0}}")).collect();
        assert_eq!(faults(&format!("[{{{}}}]", names.join(","))), (None, None), "{count}");
        for again in [0, count / 2, count - 1] {
            let text = format!("[{{{},\"n{again}\":0}}]", names.join(","));
            let message = format!("repeated name \"n{again}\" in [0]");
            assert_eq!(faults(&text), (None, Some(message)), "{count}");
        }
    }
}

#[test]
fn a_place_after_many_names_is_the_current_one() {
    let names: Vec<String> = (0..20).map(|i| format!("\"n{i}\":0")).collect();
    let text = format!("{{\"a\":{{{},\"last\":{{\"t\":\"\\ud800\"}}}}}}", names.join(","));
    assert_eq!(faults(&text).1.as_deref(), Some("unpaired surrogate in a.last.t"));
}

#[test]
fn the_limit_is_256_open_arrays_and_objects() {
    for core in ["1", "\"[[[[\"", "null"] {
        assert!(check(&nested(255, core)).is_ok());
        assert!(check(&nested(256, core)).is_ok());
        let refused = check(&nested(257, core)).err().expect("257 levels");
        assert!(refused.starts_with("more than 256 arrays and objects are open at once"), "{refused}");
    }
    // An empty one counts as any other, and one that is closed does not.
    assert!(check(&nested(255, "[]")).is_ok());
    assert!(check(&nested(256, "[]")).is_err());
    assert!(check(&nested(256, "{}")).is_err());
    let siblings = vec!["[[]]"; 10_000].join(",");
    assert!(check(&format!("[{siblings}]")).is_ok());
}

/// A text of any depth costs the check no stack.
#[test]
fn a_text_nested_a_million_deep_is_refused() {
    assert!(check(&"[".repeat(1_000_000)).is_err());
}

#[test]
fn syntax_and_depth_come_before_the_other_faults() {
    for text in [
        r#"{"a":1,"a":2"#.to_string(),
        r#"{"a":"\ud800"} x"#.to_string(),
        format!("[\"\\ud800\",{}]", nested(256, "1")),
    ] {
        assert!(check(&text).is_err(), "{text}");
    }
}

/// The check takes the JSON serde_json takes: every text one edit away from a
/// few that use the whole grammar gets the same answer from both.
#[test]
fn the_check_reads_the_same_grammar_as_serde_json() {
    let seeds = [
        r#"{"a":[1,-0,-0.5e+1,2E3],"b":{"c":null,"d":true},"e":false}"#,
        r#" [ "\u00e9\n\"\\\/" , "é" , { } , [ ] , 10 ] "#,
        "\"\\ud83d\\ude00\"",
        r#"{"\ud800":[{"\udc00":"\ud800"}]}"#,
        "-12.75e-3",
    ];
    let edits = [
        "", "\"", "\\", "\\u", "\\ud800", "\\x", "{", "}", "[", "]", ",", ":", "0", "1", "-", "+",
        ".", "e", "E", "t", "true", "null", "nul", " ", "\n", "\t", "\u{0}", "\u{1f}", "\u{7f}",
        "\u{a0}", "\u{feff}", "é", "/", "'",
    ];
    let mut read = 0;
    for seed in seeds {
        let bounds: Vec<usize> = (0..=seed.len()).filter(|&i| seed.is_char_boundary(i)).collect();
        for (n, &at) in bounds.iter().enumerate() {
            for &to in bounds[n..].iter().take(3) {
                for edit in edits {
                    let text = format!("{}{edit}{}", &seed[..at], &seed[to..]);
                    let expected = serde_json::from_str::<&RawValue>(&text).is_ok();
                    assert_eq!(check(&text).is_ok(), expected, "{text:?}");
                    read += 1;
                }
            }
        }
    }
    assert!(read > 10_000, "{read}");
}

#[test]
fn the_token_minus_zero_is_found_outside_strings_only() {
    for (text, found) in [
        ("-0", true),
        ("[1,-0]", true),
        ("{\"a\":-0 }", true),
        ("-0.0", false),
        ("-0e0", false),
        ("[\"-0\",0,-1]", false),
        ("{\"-0\":10}", false),
    ] {
        assert_eq!(check(text).unwrap().minus_zero, found, "{text}");
    }
}

/// Names and paths can be as long as the body; a message about them is not,
/// and it never repeats a value.
#[test]
fn a_fault_is_short_and_repeats_no_value() {
    let long = "n".repeat(100_000);
    let text = format!("{{\"{long}\":{{\"{long}\":\"secret\",\"{long}\":\"secret\"}}}}");
    let message = faults(&text).1.unwrap();
    assert!(message.len() < 300 && !message.contains("secret"), "{message}");

    let message = faults(&nested(256, "\"secret\\ud800\"")).1.unwrap();
    assert_eq!(message, "unpaired surrogate in [0].a[0].a…[0].a[0].a");
}

/// The names serde_json gives a meaning of its own.
const HIDDEN: [&str; 2] = ["$serde_json::private::RawValue", "$serde_json::private::Number"];

#[test]
fn an_untyped_value_is_the_one_serde_json_reads() {
    for text in [
        "null",
        "[true,false,-0,-0.0,0,1.50,-7,9007199254740993,18446744073709551615,-9223372036854775808,1e300]",
        r#"{"b":[{"x":"\ud83d\ude00 \ufffd"},{}],"a":[],"":null,"é":"\\ud800"}"#,
        &nested(256, "1"),
    ] {
        let mut de = deserializer(text);
        let expected = Value::deserialize(&mut de).unwrap();
        let read = untyped(text).unwrap();
        // The order of the members and the form of the numbers too.
        assert_eq!(read.to_string(), expected.to_string());
        assert_eq!(read, expected);
    }
}

#[test]
fn an_untyped_value_keeps_every_name() {
    for name in HIDDEN {
        for held in [r#""[1]""#, r#""{\"a\":1,\"a\":2}""#, r#""no JSON""#, r#""1.5""#, "7", "{}"] {
            for text in [
                format!("{{\"{name}\":{held}}}"),
                format!("[{{\"x\":{{\"{name}\":{held},\"b\":1}}}}]"),
            ] {
                assert_eq!(untyped(&text).unwrap().to_string(), text);
            }
        }
    }
}

#[test]
fn the_members_of_an_object_come_with_their_texts() {
    let text = r#" { "a" : [ 1 , {"b":"]"} ] ,"\u0062":"x,\"}" , "" : -1.5e3,"c":{},"d":null} "#;
    let members = members(text).unwrap().unwrap();
    let expected = [
        ("a", r#"[ 1 , {"b":"]"} ]"#),
        ("b", r#""x,\"}""#),
        ("", "-1.5e3"),
        ("c", "{}"),
        ("d", "null"),
    ];
    assert_eq!(members, expected.map(|(name, value)| (name.to_string(), value)));
    assert!(super::members(" { } ").unwrap().unwrap().is_empty());
    for other in ["[]", "null", "\"{\"", "1"] {
        assert!(super::members(other).unwrap().is_none(), "{other}");
    }
    // Whatever serde_json takes the names for.
    for name in HIDDEN {
        let value = format!("{{\"{name}\":[\"1\"]}}");
        let text = format!("{{\"{name}\":{value}}}");
        let expected = vec![(name.to_string(), value.as_str())];
        assert_eq!(super::members(&text).unwrap().unwrap(), expected);
    }
}

#[cfg(feature = "server")]
#[test]
fn a_value_of_any_depth_is_taken_apart() {
    let mut value = Value::Null;
    for _ in 0..500_000 {
        let object = std::iter::once(("a".to_string(), value)).collect();
        value = Value::Array(vec![Value::Object(object), Value::Null]);
    }
    take_apart(value);
}

#[test]
fn a_message_is_written_compact_when_it_follows_the_rules() {
    let value: Value = serde_json::from_str(r#"{ "b" : [ 1, "é\n" ], "a" : {} }"#).unwrap();
    assert_eq!(write(&value).unwrap(), serde_json::to_vec(&value).unwrap());
    let deep = RawValue::from_string(nested(256, "1")).unwrap();
    assert_eq!(write(&deep).unwrap(), deep.get().as_bytes());
}

/// Raw JSON goes into a message as it is, so the finished text is checked.
#[test]
fn raw_json_that_breaks_a_rule_is_not_written() {
    for (raw, fault) in [
        (r#"{"a":1,"a":2}"#.to_string(), "repeated name"),
        (r#""\ud800""#.to_string(), "unpaired surrogate"),
        (nested(256, "1"), "more than 256"),
    ] {
        let raw = RawValue::from_string(raw).unwrap();
        let refused = write(&[&raw]).unwrap_err();
        assert!(refused.starts_with(fault), "{refused}");
    }
}

/// Writing stops at the limit instead of following the value down.
#[test]
fn a_value_of_any_depth_is_refused_before_the_stack_ends() {
    let mut value = Value::Null;
    for _ in 0..1_000_000 {
        value = Value::Array(vec![value]);
    }
    let refused = write(&value).unwrap_err();
    // Dropping it would go all the way down.
    std::mem::forget(value);
    assert_eq!(refused, "more than 256 arrays and objects are open at once");
}
