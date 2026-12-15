package python

import (
	"bytes"
	"strings"
)

// encoding finds the encoding a file declares, as Python does: "coding", a
// colon or an equals sign, and a name, in a comment that stands alone on the
// first line, or on the second when the first holds nothing but whitespace
// and a comment. It returns the name and the offset of the comment, or "".
func encoding(src []byte) (string, int) {
	at := 0
	if bytes.HasPrefix(src, bom) {
		at = len(bom)
	}
	for range 2 {
		end := len(src)
		if n := bytes.IndexAny(src[at:], "\r\n"); n >= 0 {
			end = at + n
		}
		hash := at
		for hash < end && (src[hash] == ' ' || src[hash] == '\t' || src[hash] == '\f') {
			hash++
		}
		if hash < end && src[hash] != '#' {
			return "", 0
		}
		if nm := codingIn(src[hash:end]); nm != "" {
			return nm, hash
		}
		at = end
		if at < len(src) && src[at] == '\r' {
			at++
		}
		if at < len(src) && src[at] == '\n' {
			at++
		}
	}
	return "", 0
}

// codingIn returns the encoding a comment names, or "".
func codingIn(comment []byte) string {
	const key = "coding"
	for {
		i := bytes.Index(comment, []byte(key))
		if i < 0 {
			return ""
		}
		comment = comment[i+len(key):]
		if len(comment) == 0 || (comment[0] != ':' && comment[0] != '=') {
			continue
		}
		value := bytes.TrimLeft(comment[1:], " \t")
		n := 0
		for n < len(value) && encodingByte(value[n]) {
			n++
		}
		if n > 0 {
			return string(value[:n])
		}
	}
}

func encodingByte(c byte) bool {
	return isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'z') || c == '-' || c == '_' || c == '.'
}

// readAsUTF8 reports whether a file that declares the encoding nm is read as
// the UTF-8 it is: by one of Python's names for UTF-8, or as ASCII, which is
// UTF-8 wherever Python accepts the file.
func readAsUTF8(nm string) bool {
	nm = strings.ReplaceAll(strings.ToLower(nm), "_", "-")
	switch nm {
	case "utf-8", "utf8", "u8", "utf", "cp65001", "ascii", "us-ascii":
		return true
	}
	return strings.HasPrefix(nm, "utf-8-")
}
