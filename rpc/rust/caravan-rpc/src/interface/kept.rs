//! The version a description file states, read as an export that is given
//! no version reads it to keep it.
//!
//! One rule, for the export and for the build that offers that export: one
//! leading UTF-8 byte-order mark is skipped; the rest is one JSON text (RFC
//! 8259: UTF-8; space, tab, line feed and carriage return between tokens; any
//! nesting depth); its value is an object; and that object has exactly one
//! member whose key is `version`, a string. The string is returned decoded,
//! for the caller to check against the version grammar. Nothing else of the
//! file is read: other keys may repeat, numbers may be of any size, and a
//! lone surrogate escape is let through everywhere but in the version itself.
//!
//! This file is the same, byte for byte, in `caravan-rpc`
//! (`src/interface/kept.rs`) and in `caravan-rpc-macros` (`src/kept.rs`),
//! which cannot share code: a test of `caravan-rpc` compares the two, and the
//! tests of both read the table `testdata/interface/kept-version.txt`.

/// The decoded string of the top-level `"version"` member of `bytes`, or why
/// there is none.
pub(crate) fn stated_version(bytes: &[u8]) -> Result<String, String> {
    let skipped = if bytes.starts_with(b"\xEF\xBB\xBF") {
        3
    } else {
        0
    };
    let body = &bytes[skipped..];
    if let Err(e) = std::str::from_utf8(body) {
        let (line, column) = position(bytes, skipped + e.valid_up_to());
        return Err(format!(
            "the file is not UTF-8 (line {line}, column {column})"
        ));
    }
    let mut scan = Scan {
        bytes,
        at: skipped,
    };
    let mut stack: Vec<u8> = Vec::new();
    let mut found: Vec<Member> = Vec::new();
    // Whether the value about to be read is a top-level "version" member's.
    let mut wanted = false;
    scan.space();
    let object = scan.peek() == Some(b'{');
    'value: loop {
        let for_version = std::mem::take(&mut wanted);
        if for_version && scan.peek() != Some(b'"') {
            found.push(Member::Other);
        }
        match scan.peek() {
            Some(b'{') => {
                scan.at += 1;
                scan.space();
                if scan.peek() == Some(b'}') {
                    scan.at += 1;
                } else {
                    stack.push(b'}');
                    wanted = scan.key(stack.len() == 1)?;
                    continue 'value;
                }
            }
            Some(b'[') => {
                scan.at += 1;
                scan.space();
                if scan.peek() == Some(b']') {
                    scan.at += 1;
                } else {
                    stack.push(b']');
                    continue 'value;
                }
            }
            Some(b'"') => {
                let text = scan.string()?;
                if for_version {
                    found.push(match text {
                        Some(text) => Member::String(text),
                        None => Member::LoneSurrogate,
                    });
                }
            }
            Some(b't') => scan.word("true")?,
            Some(b'f') => scan.word("false")?,
            Some(b'n') => scan.word("null")?,
            Some(b'-' | b'0'..=b'9') => scan.number()?,
            _ => return Err(scan.fault("a value")),
        }
        // After a value: close what it ends, or go on to the next one.
        loop {
            scan.space();
            let Some(&close) = stack.last() else {
                if scan.at != bytes.len() {
                    return Err(scan.fault("the end of the file after the value"));
                }
                break 'value;
            };
            match scan.peek() {
                Some(b',') => {
                    scan.at += 1;
                    scan.space();
                    if close == b'}' {
                        wanted = scan.key(stack.len() == 1)?;
                    }
                    continue 'value;
                }
                Some(b) if b == close => {
                    scan.at += 1;
                    stack.pop();
                }
                _ if close == b'}' => return Err(scan.fault("',' or '}'")),
                _ => return Err(scan.fault("',' or ']'")),
            }
        }
    }
    if !object {
        return Err(String::from("the file's JSON value is not an object"));
    }
    match found.as_slice() {
        [Member::String(text)] => Ok(text.clone()),
        [Member::LoneSurrogate] => Err(String::from(
            "the file's \"version\" string holds a lone surrogate",
        )),
        [] | [Member::Other] => Err(String::from("the file has no \"version\" string")),
        _ => Err(String::from("the file has more than one \"version\" member")),
    }
}

/// A top-level `"version"` member's value.
enum Member {
    String(String),
    LoneSurrogate,
    Other,
}

/// The line and column, both from 1, of byte offset `at`; columns count bytes.
fn position(bytes: &[u8], at: usize) -> (usize, usize) {
    let before = &bytes[..at.min(bytes.len())];
    let line = before.iter().filter(|&&b| b == b'\n').count() + 1;
    let start = before.iter().rposition(|&b| b == b'\n').map_or(0, |i| i + 1);
    (line, at - start + 1)
}

/// A position in the file's bytes, which are UTF-8 after the mark.
struct Scan<'b> {
    bytes: &'b [u8],
    at: usize,
}

impl Scan<'_> {
    fn peek(&self) -> Option<u8> {
        self.bytes.get(self.at).copied()
    }

    fn fault(&self, expected: &str) -> String {
        let (line, column) = position(self.bytes, self.at);
        format!("the file is not JSON: {expected} was expected at line {line}, column {column}")
    }

    fn space(&mut self) {
        while matches!(self.peek(), Some(b' ' | b'\t' | b'\n' | b'\r')) {
            self.at += 1;
        }
    }

    fn word(&mut self, word: &str) -> Result<(), String> {
        if self.bytes[self.at..].starts_with(word.as_bytes()) {
            self.at += word.len();
            Ok(())
        } else {
            Err(self.fault(word))
        }
    }

    fn digits(&mut self) -> usize {
        let from = self.at;
        while matches!(self.peek(), Some(b'0'..=b'9')) {
            self.at += 1;
        }
        self.at - from
    }

    fn number(&mut self) -> Result<(), String> {
        if self.peek() == Some(b'-') {
            self.at += 1;
        }
        match self.peek() {
            Some(b'0') => self.at += 1,
            Some(b'1'..=b'9') => {
                self.digits();
            }
            _ => return Err(self.fault("a digit")),
        }
        if self.peek() == Some(b'.') {
            self.at += 1;
            if self.digits() == 0 {
                return Err(self.fault("a digit"));
            }
        }
        if matches!(self.peek(), Some(b'e' | b'E')) {
            self.at += 1;
            if matches!(self.peek(), Some(b'+' | b'-')) {
                self.at += 1;
            }
            if self.digits() == 0 {
                return Err(self.fault("a digit"));
            }
        }
        Ok(())
    }

    /// A member's key and its colon; whether it is a top-level `"version"`.
    fn key(&mut self, top: bool) -> Result<bool, String> {
        if self.peek() != Some(b'"') {
            return Err(self.fault("a key"));
        }
        let key = self.string()?;
        self.space();
        if self.peek() != Some(b':') {
            return Err(self.fault("':'"));
        }
        self.at += 1;
        self.space();
        Ok(top && key.as_deref() == Some("version"))
    }

    /// A string, decoded; `None` when it holds a lone surrogate escape.
    fn string(&mut self) -> Result<Option<String>, String> {
        self.at += 1;
        let mut out: Vec<u8> = Vec::new();
        let mut lone = false;
        loop {
            let Some(b) = self.peek() else {
                return Err(self.fault("'\"'"));
            };
            match b {
                b'"' => {
                    self.at += 1;
                    break;
                }
                b'\\' => {
                    self.at += 1;
                    let simple = match self.peek() {
                        Some(b'"') => b'"',
                        Some(b'\\') => b'\\',
                        Some(b'/') => b'/',
                        Some(b'b') => 0x08,
                        Some(b'f') => 0x0c,
                        Some(b'n') => b'\n',
                        Some(b'r') => b'\r',
                        Some(b't') => b'\t',
                        Some(b'u') => {
                            self.at += 1;
                            let unit = self.hex()?;
                            let code = if (0xD800..0xDC00).contains(&unit)
                                && self.bytes[self.at..].starts_with(b"\\u")
                            {
                                let back = self.at;
                                self.at += 2;
                                let low = self.hex()?;
                                if (0xDC00..0xE000).contains(&low) {
                                    Some(0x10000 + ((unit - 0xD800) << 10) + (low - 0xDC00))
                                } else {
                                    self.at = back;
                                    None
                                }
                            } else if (0xD800..0xE000).contains(&unit) {
                                None
                            } else {
                                Some(unit)
                            };
                            match code.and_then(char::from_u32) {
                                Some(c) => {
                                    let mut buf = [0u8; 4];
                                    out.extend_from_slice(c.encode_utf8(&mut buf).as_bytes());
                                }
                                None => lone = true,
                            }
                            continue;
                        }
                        _ => return Err(self.fault("an escape")),
                    };
                    out.push(simple);
                    self.at += 1;
                }
                0x00..=0x1f => return Err(self.fault("a character other than a control character")),
                _ => {
                    out.push(b);
                    self.at += 1;
                }
            }
        }
        if lone {
            return Ok(None);
        }
        // The bytes copied are UTF-8 and the escapes were encoded as UTF-8.
        Ok(String::from_utf8(out).ok())
    }

    fn hex(&mut self) -> Result<u32, String> {
        let mut unit = 0;
        for _ in 0..4 {
            let digit = match self.peek() {
                Some(b @ b'0'..=b'9') => b - b'0',
                Some(b @ b'a'..=b'f') => b - b'a' + 10,
                Some(b @ b'A'..=b'F') => b - b'A' + 10,
                _ => return Err(self.fault("a hexadecimal digit")),
            };
            unit = unit * 16 + u32::from(digit);
            self.at += 1;
        }
        Ok(unit)
    }
}
