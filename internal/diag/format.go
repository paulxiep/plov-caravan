package diag

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Text returns the form for people: "file:line:column: severity: message
// [code]", with the hint on its own line after it, indented by two spaces and
// led by "hint: ". A part that is absent is left out: no file, no line (shown
// only with a file, and the column only with a line), no code, no hint. The
// pointer is not shown. There is no trailing newline.
func (d Diagnostic) Text() string {
	var b strings.Builder
	d.writeText(&b)
	return b.String()
}

func (d Diagnostic) writeText(b *strings.Builder) {
	var pos []string
	if d.File != "" {
		pos = append(pos, d.File)
	}
	if d.File != "" && d.Line > 0 {
		pos = append(pos, strconv.Itoa(d.Line))
		if d.Column > 0 {
			pos = append(pos, strconv.Itoa(d.Column))
		}
	}
	if len(pos) > 0 {
		b.WriteString(strings.Join(pos, ":"))
		b.WriteString(": ")
	}
	b.WriteString(d.Severity.String())
	b.WriteString(": ")
	b.WriteString(d.Message)
	if d.Code != "" {
		b.WriteString(" [")
		b.WriteString(d.Code)
		b.WriteString("]")
	}
	if d.Hint != "" {
		b.WriteString("\n  hint: ")
		b.WriteString(d.Hint)
	}
}

// Text returns each diagnostic's text form, each ended by a line feed.
func (d Diagnostics) Text() string {
	var b strings.Builder
	for _, x := range d {
		x.writeText(&b)
		b.WriteByte('\n')
	}
	return b.String()
}

// ErrInvalidUTF8 is returned by AppendString, and so by the JSON forms, for a
// string that is not valid UTF-8. A string is never repaired or replaced: RFC
// 8785 serializes only valid strings, so the caller decides what to write
// instead.
var ErrInvalidUTF8 = errors.New("diag: string is not valid UTF-8")

const hexDigits = "0123456789abcdef"

// AppendString appends s to dst as a JSON string written as RFC 8785
// requires: quotation mark and backslash escaped, the control characters
// U+0008, U+0009, U+000A, U+000C and U+000D as \b \t \n \f \r, every other
// control character below U+0020 as \u00xx in lower-case hex, and everything
// else (including <, >, &, U+2028, U+2029, U+007F and non-ASCII) as itself.
// If s is not valid UTF-8 it returns dst unchanged and ErrInvalidUTF8.
func AppendString(dst []byte, s string) ([]byte, error) {
	if !utf8.ValidString(s) {
		return dst, ErrInvalidUTF8
	}
	dst = append(dst, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			dst = append(dst, '\\', '"')
		case c == '\\':
			dst = append(dst, '\\', '\\')
		case c == '\b':
			dst = append(dst, '\\', 'b')
		case c == '\t':
			dst = append(dst, '\\', 't')
		case c == '\n':
			dst = append(dst, '\\', 'n')
		case c == '\f':
			dst = append(dst, '\\', 'f')
		case c == '\r':
			dst = append(dst, '\\', 'r')
		case c < 0x20:
			dst = append(dst, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
		default:
			dst = append(dst, c)
		}
	}
	return append(dst, '"'), nil
}

// AppendJSON appends the diagnostic as a JSON object in RFC 8785 order (keys
// sorted: code, column, file, hint, line, message, pointer, severity) without
// whitespace. file, hint, pointer, line and column are left out when absent
// (line also when there is no file, and column when there is no line);
// code, message and severity are always written. It returns an error, and dst
// unchanged, for an undefined Severity, an empty Code or Message, or a string
// that is not valid UTF-8.
func (d Diagnostic) AppendJSON(dst []byte) ([]byte, error) {
	var sev string
	switch d.Severity {
	case SeverityError, SeverityWarning:
		sev = d.Severity.String()
	default:
		return dst, fmt.Errorf("diag: undefined severity %s", d.Severity)
	}
	if d.Code == "" || d.Message == "" {
		return dst, errors.New("diag: a diagnostic needs a code and a message")
	}
	out := dst
	var err error
	str := func(key, v string) {
		if err != nil {
			return
		}
		out = append(out, '"')
		out = append(out, key...)
		out = append(out, '"', ':')
		out, err = AppendString(out, v)
	}
	num := func(key string, v int) {
		out = append(out, '"')
		out = append(out, key...)
		out = append(out, '"', ':')
		out = strconv.AppendInt(out, int64(v), 10)
	}
	out = append(out, '{')
	str("code", d.Code)
	if d.File != "" && d.Line > 0 && d.Column > 0 {
		out = append(out, ',')
		num("column", d.Column)
	}
	if d.File != "" {
		out = append(out, ',')
		str("file", d.File)
	}
	if d.Hint != "" {
		out = append(out, ',')
		str("hint", d.Hint)
	}
	if d.File != "" && d.Line > 0 {
		out = append(out, ',')
		num("line", d.Line)
	}
	out = append(out, ',')
	str("message", d.Message)
	if d.Pointer != "" {
		out = append(out, ',')
		str("pointer", d.Pointer)
	}
	out = append(out, ',')
	str("severity", sev)
	if err != nil {
		return dst, err
	}
	return append(out, '}'), nil
}

// AppendJSON appends the list as a JSON array of the diagnostics' objects, in
// the order given ("[]" when nil or empty). On an error it returns dst
// unchanged.
func (d Diagnostics) AppendJSON(dst []byte) ([]byte, error) {
	out := append(dst, '[')
	for i, x := range d {
		if i > 0 {
			out = append(out, ',')
		}
		var err error
		if out, err = x.AppendJSON(out); err != nil {
			return dst, fmt.Errorf("diagnostic %d: %w", i, err)
		}
	}
	return append(out, ']'), nil
}
