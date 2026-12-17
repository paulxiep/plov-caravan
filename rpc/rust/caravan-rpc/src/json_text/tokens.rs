//! The tokens of a JSON text, one at a time, from where the reader stands.

/// A place in a text. Each method reads what starts there and moves past it.
pub(super) struct Tokens<'t> {
    pub(super) text: &'t str,
    pub(super) at: usize,
}

/// A string as it stands in the text.
pub(super) struct Text<'t> {
    /// With its quotes.
    raw: &'t str,
    pub(super) escaped: bool,
    /// Whether every surrogate in it is half of a pair.
    pub(super) whole: bool,
}

impl<'t> Text<'t> {
    /// What is written between the quotes.
    pub(super) fn inner(&self) -> &'t str {
        &self.raw[1..self.raw.len() - 1]
    }

    /// What the string says, when it is whole.
    pub(super) fn decoded(&self) -> Result<String, String> {
        match self.escaped {
            true => serde_json::from_str(self.raw).map_err(|e| e.to_string()),
            false => Ok(self.inner().to_string()),
        }
    }
}

impl<'t> Tokens<'t> {
    pub(super) fn new(text: &'t str) -> Self {
        Tokens { text, at: 0 }
    }

    /// The string that starts here.
    pub(super) fn string(&mut self) -> Result<Text<'t>, String> {
        let bytes = self.text.as_bytes();
        let start = self.at;
        let (mut escaped, mut whole) = (false, true);
        self.at += 1;
        loop {
            // Every byte that ends or interrupts a string is ASCII, so `at`
            // stays on a character boundary.
            while let Some(&b) = bytes.get(self.at)
                && b >= b' '
                && b != b'"'
                && b != b'\\'
            {
                self.at += 1;
            }
            match bytes.get(self.at) {
                Some(b'"') => {
                    self.at += 1;
                    return Ok(Text {
                        raw: &self.text[start..self.at],
                        escaped,
                        whole,
                    });
                }
                Some(b'\\') => {
                    escaped = true;
                    whole &= self.escape()?;
                }
                Some(_) => return Err(self.fault("a control character in a string")),
                None => return Err(self.expected("the end of a string")),
            }
        }
    }

    /// The escape that starts here, a pair of surrogates taken together;
    /// `false` for a surrogate without its other half.
    fn escape(&mut self) -> Result<bool, String> {
        let kind = self.text.as_bytes().get(self.at + 1);
        match kind {
            Some(b'"' | b'\\' | b'/' | b'b' | b'f' | b'n' | b'r' | b't') => {
                self.at += 2;
                Ok(true)
            }
            Some(b'u') => {
                let unit = self
                    .code_unit()
                    .ok_or_else(|| self.fault("an escape without four hexadecimal digits"))?;
                self.at += 6;
                match unit {
                    0xd800..=0xdbff => {
                        let paired = self.code_unit().is_some_and(|u| (0xdc00..=0xdfff).contains(&u));
                        if paired {
                            self.at += 6;
                        }
                        Ok(paired)
                    }
                    0xdc00..=0xdfff => Ok(false),
                    _ => Ok(true),
                }
            }
            _ => Err(self.fault("an escape JSON does not have")),
        }
    }

    /// The value of the escape `\uXXXX` here, if one is here.
    fn code_unit(&self) -> Option<u16> {
        let digits = self
            .text
            .as_bytes()
            .get(self.at..self.at + 6)?
            .strip_prefix(b"\\u")?;
        digits.iter().try_fold(0, |unit, &b| {
            let digit = (b as char).to_digit(16)?;
            Some((unit << 4) | digit as u16)
        })
    }

    /// The number that starts here.
    pub(super) fn number(&mut self) -> Result<&'t str, String> {
        let start = self.at;
        self.at += usize::from(self.peek() == Some(b'-'));
        match self.peek() {
            Some(b'0') => self.at += 1,
            _ => self.digits()?,
        }
        if self.peek() == Some(b'.') {
            self.at += 1;
            self.digits()?;
        }
        if matches!(self.peek(), Some(b'e' | b'E')) {
            self.at += 1;
            self.at += usize::from(matches!(self.peek(), Some(b'+' | b'-')));
            self.digits()?;
        }
        Ok(&self.text[start..self.at])
    }

    /// One digit or more.
    fn digits(&mut self) -> Result<(), String> {
        if !matches!(self.peek(), Some(b'0'..=b'9')) {
            return Err(self.expected("a digit"));
        }
        while matches!(self.peek(), Some(b'0'..=b'9')) {
            self.at += 1;
        }
        Ok(())
    }

    pub(super) fn literal(&mut self, literal: &str) -> Result<(), String> {
        if !self.text.as_bytes()[self.at..].starts_with(literal.as_bytes()) {
            return Err(self.expected("a value"));
        }
        self.at += literal.len();
        Ok(())
    }

    /// `true` past the byte `b` when it is the next one after any space.
    pub(super) fn take(&mut self, b: u8) -> bool {
        let found = self.peek_past_space() == Some(b);
        self.at += usize::from(found);
        found
    }

    pub(super) fn peek(&self) -> Option<u8> {
        self.text.as_bytes().get(self.at).copied()
    }

    pub(super) fn peek_past_space(&mut self) -> Option<u8> {
        while matches!(self.peek(), Some(b' ' | b'\t' | b'\n' | b'\r')) {
            self.at += 1;
        }
        self.peek()
    }

    pub(super) fn expected(&self, what: &str) -> String {
        self.fault(&format!("expected {what}"))
    }

    pub(super) fn fault(&self, what: &str) -> String {
        format!("{what} at byte {}", self.at)
    }
}
