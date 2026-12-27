package load

import (
	"bytes"
	"fmt"
	"sort"
	"unicode/utf8"
)

const byteOrderMark = "\ufeff"

// blockSize is the distance between two entries of text.runes.
const blockSize = 128

// text is the bytes of a file without a leading byte-order mark, with what is
// needed to turn an offset into a position and back.
type text struct {
	data  []byte
	lines []int // the offset at which each line starts
	// runes holds the number of code points that start before each multiple of
	// blockSize. With it a column far into a long line is found without counting
	// from the start of the line, which for many values on one line is slow.
	runes []int
}

func newText(data []byte) text {
	t := text{data: data, lines: []int{0}}
	n := 0
	for i, b := range data {
		if i%blockSize == 0 {
			t.runes = append(t.runes, n)
		}
		if utf8.RuneStart(b) {
			n++
		}
		if b == '\n' {
			t.lines = append(t.lines, i+1)
		}
	}
	return t
}

// position returns the line and the column, in bytes, of an offset.
func (t text) position(offset int) Position {
	line := sort.SearchInts(t.lines, offset+1)
	return Position{Line: line, Column: offset - t.lines[line-1] + 1}
}

// offset returns the offset of a line and a column in code points, as the YAML
// library gives them. A place past the end of the text is the end.
func (t text) offset(line, column int) int {
	if line > len(t.lines) {
		return len(t.data)
	}
	start := t.lines[max(line, 1)-1]
	return t.after(t.runesBefore(start) + column - 1)
}

// runesBefore returns the number of code points that start before an offset.
func (t text) runesBefore(offset int) int {
	block := offset / blockSize
	if block >= len(t.runes) { // the end of a text of whole blocks, or of none
		if block = len(t.runes) - 1; block < 0 {
			return 0
		}
	}
	n := t.runes[block]
	for _, b := range t.data[block*blockSize : offset] {
		if utf8.RuneStart(b) {
			n++
		}
	}
	return n
}

// after returns the offset at which the code point stands that n others precede.
func (t text) after(n int) int {
	// The last block that n or fewer code points precede.
	block := sort.SearchInts(t.runes, n+1) - 1
	if block < 0 {
		return 0
	}
	seen := t.runes[block]
	for i := block * blockSize; i < len(t.data); i++ {
		if !utf8.RuneStart(t.data[i]) {
			continue
		}
		if seen == n {
			return i
		}
		seen++
	}
	return len(t.data)
}

// invalidUTF8 returns the offset of the first byte that is not UTF-8.
func (t text) invalidUTF8() (int, bool) {
	for i := 0; i < len(t.data); {
		c, n := utf8.DecodeRune(t.data[i:])
		if c == utf8.RuneError && n == 1 {
			return i, true
		}
		i += n
	}
	return 0, false
}

// unreadable returns the first character that may not stand in a YAML file as
// itself, with a message and a hint. Some are control characters. The others are
// line breaks to the YAML library and not to an editor: after one of them the
// library's line numbers would no longer be the author's.
func (t text) unreadable() (offset int, message, hint string, found bool) {
	const escape = "remove it, or write it as an escape in double quotes: "
	for i := 0; i < len(t.data); {
		c, n := utf8.DecodeRune(t.data[i:])
		switch {
		case c == '\t' || c == '\n' || c >= 0x20 && c < 0x7f:
		case c == '\r':
			if !bytes.HasPrefix(t.data[i+1:], []byte("\n")) {
				return i, "a carriage return stands here with no line feed after it", "end the line with a line feed, or write the character as \\r in double quotes", true
			}
		case c == 0x85 || c == 0x2028 || c == 0x2029:
			return i, fmt.Sprintf("the line separator U+%04X stands here", c), escape + fmt.Sprintf(`"\u%04x"`, c), true
		case c < 0xa0:
			return i, fmt.Sprintf("the control character U+%04X stands here", c), escape + fmt.Sprintf(`"\u%04x"`, c), true
		case c == 0xfeff:
			return i, "a byte-order mark stands here, which most editors do not show", escape + `"\ufeff"`, true
		case c == 0xfffe || c == 0xffff:
			return i, fmt.Sprintf("U+%04X stands here, which is not a character", c), escape + fmt.Sprintf(`"\u%04x"`, c), true
		}
		i += n
	}
	return 0, "", "", false
}
