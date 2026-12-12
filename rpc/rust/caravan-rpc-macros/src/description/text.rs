//! The spellings of the accepted form (`wire/interface.md` §7, §10): strings
//! and numbers as RFC 8785 writes them (which is ECMAScript's
//! `JSON.stringify`), the order of UTF-16 code units, and the camelCase form
//! of a name.

use std::cmp::Ordering;

/// `s` as a JSON string, quotes included, escaped as RFC 8785 §3.2.2.2
/// escapes it: `"` and `\` with a backslash, U+0008, U+0009, U+000A, U+000C
/// and U+000D as `\b`, `\t`, `\n`, `\f`, `\r`, every other character below
/// U+0020 as `\u00` and two lowercase hexadecimal digits, and every other
/// character as itself.
pub(super) fn string(s: &str) -> String {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\u{8}' => out.push_str("\\b"),
            '\t' => out.push_str("\\t"),
            '\n' => out.push_str("\\n"),
            '\u{c}' => out.push_str("\\f"),
            '\r' => out.push_str("\\r"),
            c if (c as u32) < 0x20 => {
                let code = c as usize;
                out.push_str("\\u00");
                out.push(char::from(HEX[code >> 4]));
                out.push(char::from(HEX[code & 0xf]));
            }
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// A finite double as RFC 8785 §3.2.2.3 spells it, which is ECMAScript's
/// Number-to-String: `1`, `0` (never `-0`), `0.1`, `9007199254740991`,
/// `1e+21`, `1000000000000000.2`. This is the one spelling of a number in this
/// crate: the reader's expected text, the text of a default the exporter
/// records and of `#[default(json = "…")]` all come from it.
///
/// The SDK crate holds a copy of this function (`interface::writer::
/// spell_number` in `caravan-rpc`), since the two crates cannot share code;
/// both are tested against one table of values and their spellings,
/// `testdata/interface/number-spellings.txt`, made with ECMAScript itself.
pub(crate) fn number(value: f64) -> String {
    if value == 0.0 || !value.is_finite() {
        return "0".to_string();
    }
    let (sign, value) = if value < 0.0 {
        ("-", -value)
    } else {
        ("", value)
    };
    let (digits, exponent) = ecmascript_digits(value);
    let exponent = i64::from(exponent);
    let k = digits.len() as i64;
    // value = 0.digits × 10^n
    let n = exponent + 1;
    let out = if k <= n && n <= 21 {
        format!("{digits}{}", "0".repeat((n - k) as usize))
    } else if 0 < n && n <= 21 {
        let (whole, fraction) = digits.split_at(n as usize);
        format!("{whole}.{fraction}")
    } else if -6 < n && n <= 0 {
        format!("0.{}{digits}", "0".repeat((-n) as usize))
    } else {
        let e = n - 1;
        let e_sign = if e < 0 { '-' } else { '+' };
        let (first, rest) = digits.split_at(1);
        if rest.is_empty() {
            format!("{first}e{e_sign}{}", e.abs())
        } else {
            format!("{first}.{rest}e{e_sign}{}", e.abs())
        }
    };
    format!("{sign}{out}")
}

/// The digits ECMAScript's Number-to-String chooses for a finite, positive
/// `value`, with no trailing zero, and the decimal exponent of the first
/// digit: `value` is about `d.ddd × 10^exponent`.
///
/// ECMAScript takes the fewest digits that read back as `value`, and among the
/// decimals of that many digits that do, the one nearest `value`; of two
/// equally near, the one whose last digit is even. Rust's `{:e}` gives the
/// fewest digits too, but not always that choice among them:
/// `1000000000000000.25` lies exactly halfway between `1000000000000000.2` and
/// `1000000000000000.3`, which both read back as it, and Rust writes the
/// second where ECMAScript writes the first. So Rust's digits give the count,
/// and the choice is made here against the exact value, with decimal text only.
fn ecmascript_digits(value: f64) -> (String, i32) {
    let shortest = format!("{value:e}");
    let (mantissa, exponent) = shortest.split_once('e').unwrap_or((&shortest, "0"));
    let exponent: i32 = exponent.parse().unwrap_or(0);
    let digits: String = mantissa.chars().filter(|c| *c != '.').collect();
    // At most 17 digits, so the candidates fit in a u64: each is `m × 10^unit`.
    let unit = exponent - digits.len() as i32 + 1;
    let chosen: u64 = digits.parse().unwrap_or(0);
    let reads_back = |m: u64| m > 0 && format!("{m}e{unit}").parse::<f64>() == Ok(value);
    // The candidates that read back are consecutive multiples of 10^unit; when
    // neither neighbor of Rust's choice is one, its choice is the only one.
    if !reads_back(chosen - 1) && !reads_back(chosen + 1) {
        return (digits, exponent);
    }

    // The exact decimal value of the double: it has at most 767 significant
    // digits, so 801 hold it with nothing rounded.
    let exact = format!("{value:.800e}");
    let (mantissa, top) = exact.split_once('e').unwrap_or((&exact, "0"));
    let top: i32 = top.parse().unwrap_or(0);
    let all: Vec<u8> = mantissa.bytes().filter(u8::is_ascii_digit).map(|b| b - b'0').collect();
    // The digits at the places 10^top down to 10^unit make the candidate just
    // below the value; the rest decide how far above it the value lies.
    let kept = usize::try_from(top - unit + 1).unwrap_or(0).min(all.len());
    let below = all[..kept].iter().fold(0u64, |m, d| m * 10 + u64::from(*d));
    let rest = &all[kept..];
    let nonzero_after_first = rest.iter().skip(1).any(|d| *d != 0);
    let pick = match rest.first().copied().unwrap_or(0) {
        0 if !nonzero_after_first => below,
        first if first < 5 => {
            if reads_back(below) {
                below
            } else {
                below + 1
            }
        }
        5 if !nonzero_after_first => {
            let (even, odd) = if below % 2 == 0 {
                (below, below + 1)
            } else {
                (below + 1, below)
            };
            if reads_back(even) { even } else { odd }
        }
        _ => {
            if reads_back(below + 1) {
                below + 1
            } else {
                below
            }
        }
    };
    let text = pick.to_string();
    let first_exponent = unit + text.len() as i32 - 1;
    (text.trim_end_matches('0').to_string(), first_exponent)
}

/// Two strings compared by their UTF-16 code units, the order RFC 8785 gives
/// object keys and the format gives every sorted list, with no
/// normalization.
pub(super) fn cmp_utf16(a: &str, b: &str) -> Ordering {
    a.encode_utf16().cmp(b.encode_utf16())
}

/// The camelCase form of a name (`wire/interface.md` §7): split at every
/// `_`, drop the empty parts, keep the first part, upper-case the first
/// character of each following part, and join.
pub(super) fn camel_case(name: &str) -> String {
    let mut out = String::with_capacity(name.len());
    for (i, part) in name.split('_').filter(|p| !p.is_empty()).enumerate() {
        if i == 0 {
            out.push_str(part);
            continue;
        }
        let mut chars = part.chars();
        if let Some(first) = chars.next() {
            out.extend(first.to_uppercase());
            out.push_str(chars.as_str());
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn numbers_are_spelled_as_ecmascript_spells_them() {
        let cases: [(f64, &str); 16] = [
            (1.0, "1"),
            (-0.0, "0"),
            (0.1, "0.1"),
            (9007199254740991.0, "9007199254740991"),
            (-9007199254740991.0, "-9007199254740991"),
            (1e21, "1e+21"),
            (1e20, "100000000000000000000"),
            (123.456, "123.456"),
            (1e-6, "0.000001"),
            (1e-7, "1e-7"),
            (1.5e-7, "1.5e-7"),
            (1.2345e25, "1.2345e+25"),
            (5e-324, "5e-324"),
            (1.7976931348623157e308, "1.7976931348623157e+308"),
            (0.000123, "0.000123"),
            (1e16, "10000000000000000"),
        ];
        for (value, want) in cases {
            assert_eq!(number(value), want, "{value:e}");
        }
    }

    /// Every value of the shared table is spelled as ECMAScript spells it. The
    /// table was written by Node's `JSON.stringify`; the SDK crate's copy of
    /// the spelling is tested against the same file.
    #[test]
    fn the_shared_table_of_number_spellings() {
        let table = include_str!("../../../../../testdata/interface/number-spellings.txt");
        let mut count = 0;
        for line in table.lines() {
            if line.is_empty() || line.starts_with('#') {
                continue;
            }
            let (bits, want) = line.split_once(' ').expect("a line is `<bits> <spelling>`");
            let value = f64::from_bits(u64::from_str_radix(bits, 16).expect("hexadecimal bits"));
            assert_eq!(number(value), want, "{bits} ({value:e})");
            assert_eq!(want.parse::<f64>().ok(), Some(value), "{bits}");
            count += 1;
        }
        assert!(count >= 300, "the table holds {count} values");
    }

    #[test]
    fn strings_are_escaped_as_json_stringify_escapes_them() {
        assert_eq!(string("a\"b\\c"), r#""a\"b\\c""#);
        assert_eq!(string("\u{8}\t\n\u{c}\r"), r#""\b\t\n\f\r""#);
        assert_eq!(string("\u{1}\u{1f}"), r#""\u0001\u001f""#);
        assert_eq!(string("café/\u{7f}"), "\"café/\u{7f}\"");
    }

    #[test]
    fn utf16_order_puts_a_supplementary_character_before_u_e000() {
        assert_eq!(cmp_utf16("\u{10000}", "\u{e000}"), Ordering::Less);
        assert_eq!(cmp_utf16("10", "2"), Ordering::Less);
        assert_eq!(cmp_utf16("e\u{301}", "\u{e9}"), Ordering::Less);
        assert_eq!(cmp_utf16("a", "ab"), Ordering::Less);
    }

    #[test]
    fn camel_case_forms() {
        assert_eq!(camel_case("user_id"), "userId");
        assert_eq!(camel_case("user__id"), "userId");
        assert_eq!(camel_case("item_2"), "item2");
        assert_eq!(camel_case("name_"), "name");
        assert_eq!(camel_case("userid"), "userid");
    }
}
