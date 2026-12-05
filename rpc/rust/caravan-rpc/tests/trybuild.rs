//! Compile-pass and compile-fail UI tests for `#[wagon]`.

#[test]
fn wagon_macro_ui_tests() {
    let t = trybuild::TestCases::new();
    t.pass("tests/trybuild/pass/*.rs");
    t.compile_fail("tests/trybuild/fail/*.rs");
}
