package load

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/measure"
)

// jsonReader reads a text known to be valid JSON.
type jsonReader struct {
	*reading
	tokens *json.Decoder
}

func (r *reading) readJSON() (any, *node, bool) {
	j := jsonReader{reading: r, tokens: json.NewDecoder(bytes.NewReader(r.text.data))}
	j.tokens.UseNumber()
	if start := skip(r.text.data, 0, " \t\r\n"); r.text.data[start] != '{' {
		var root any
		if err := j.tokens.Decode(&root); err != nil { // not on valid JSON
			root = false
		}
		r.refuseRoot(root, r.text.position(start))
		return nil, nil, false
	}
	return j.value(Position{}, 1)
}

// next returns the next token and its position. It returns false when reading
// must stop.
func (j jsonReader) next() (json.Token, Position, bool) {
	start := skip(j.text.data, int(j.tokens.InputOffset()), " \t\r\n,:")
	at := j.text.position(start)
	token, err := j.tokens.Token()
	if err != nil { // not on valid JSON
		// The package json quotes the character it stopped at, so its error is not passed on.
		j.stopText(diag.DefinitionSyntax, at, "the file is not valid JSON", "")
		return nil, at, false
	}
	if _, ok := token.(string); ok {
		if lone := loneSurrogate(j.text.data[start:j.tokens.InputOffset()]); lone >= 0 {
			j.stopText(diag.DefinitionSyntax, j.text.position(start+lone), "the escape here is one half of a surrogate pair, which is not a character", `an escape from \ud800 to \udbff stands directly before one from \udc00 to \udfff, and the two are one character`)
			return nil, at, false
		}
	}
	return token, at, true
}

// skip returns the first offset, from one on, whose byte is not in a set.
func skip(data []byte, from int, set string) int {
	for from < len(data) && strings.IndexByte(set, data[from]) >= 0 {
		from++
	}
	return from
}

// value reads one value. A value that no key introduces stands at its own start,
// and the caller gives no key.
func (j jsonReader) value(key Position, depth int) (any, *node, bool) {
	token, at, ok := j.next()
	if key == (Position{}) {
		key = at
	}
	if !ok || !j.count(key) {
		return nil, nil, false
	}
	n := &node{Place: Place{Key: key, Value: key}}
	switch token := token.(type) {
	case json.Delim:
		if !j.fits(depth, key, false) || !j.write(key, writtenScalar(token)) {
			return nil, nil, false
		}
		var v any
		if token == '{' {
			v = j.object(n, depth)
		} else {
			v = j.list(n, depth)
		}
		_, _, ok = j.next() // the closing brace or bracket
		return v, n, ok
	case json.Number:
		if no := refuseNumber(token.String()); no != (refusal{}) {
			j.report(diag.DefinitionUnsupportedValue, key, no.message, no.hint)
			return nil, nil, false
		}
	}
	return token, n, j.write(key, writtenScalar(token))
}

func (j jsonReader) object(n *node, depth int) map[string]any {
	object := map[string]any{}
	n.members = map[string]*node{}
	first := map[string]Position{}
	for !j.stopped && j.tokens.More() {
		token, at, ok := j.next()
		if !ok {
			break
		}
		key, _ := token.(string)
		before, repeated := first[key]
		if repeated {
			j.duplicate(key, true, at, before, removeOne)
		} else {
			first[key] = at
		}
		j.push(key)
		j.write(at, measure.Key(key, len(first) > 1))
		v, member, ok := j.value(at, depth+1)
		j.pop()
		if ok && !repeated {
			object[key], n.members[key] = v, member
		}
	}
	return object
}

func (j jsonReader) list(n *node, depth int) []any {
	list := []any{}
	for i := 0; !j.stopped && j.tokens.More(); i++ {
		j.push(strconv.Itoa(i))
		if i > 0 {
			j.written++ // the comma, of which the item takes notice with its own bytes
		}
		v, item, ok := j.value(Position{}, depth+1)
		j.pop()
		if ok {
			list, n.items = append(list, v), append(n.items, item)
		}
	}
	return list
}

// loneSurrogate returns the offset, in the text of a JSON string, of an escape
// that is one half of a surrogate pair without the other, or -1. encoding/json
// would replace it with U+FFFD and say nothing.
func loneSurrogate(s []byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			continue
		}
		unit := codeUnit(s[i:])
		switch {
		case unit < 0: // an escape of two characters
			i++
		case unit >= 0xdc00 && unit < 0xe000:
			return i
		case unit >= 0xd800 && unit < 0xdc00:
			if low := codeUnit(s[i+6:]); low < 0xdc00 || low >= 0xe000 {
				return i
			}
			i += 11
		default:
			i += 5
		}
	}
	return -1
}

// codeUnit returns the value of a \u escape that s starts with, or -1.
func codeUnit(s []byte) int {
	if len(s) < 6 || s[0] != '\\' || s[1] != 'u' {
		return -1
	}
	n, err := strconv.ParseUint(string(s[2:6]), 16, 32)
	if err != nil {
		return -1
	}
	return int(n)
}

// looksLikeJSON says whether a text begins as a JSON object or list does.
func looksLikeJSON(data []byte) bool {
	start := skip(data, 0, " \t\r\n")
	return start < len(data) && (data[start] == '{' || data[start] == '[')
}

// skipComments returns the first offset, from one on, that is not in a space, a
// line break or a comment of YAML.
func skipComments(data []byte, from int) int {
	at := skip(data, from, " \t\r\n")
	for at < len(data) && data[at] == '#' {
		end := bytes.IndexByte(data[at:], '\n')
		if end < 0 {
			return len(data)
		}
		at = skip(data, at+end, " \t\r\n")
	}
	return at
}

// afterJSON returns the offset of what follows a JSON object or list at the start
// of a text, when that cannot be a part of a YAML file. The YAML library would
// say only that it expected something else, without a position.
func afterJSON(data []byte) (int, bool) {
	if !looksLikeJSON(data) {
		return 0, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	var value json.RawMessage
	if d.Decode(&value) != nil {
		return 0, false
	}
	at := skipComments(data, int(d.InputOffset()))
	if at == len(data) || bytes.HasPrefix(data[at:], []byte("...")) {
		return 0, false
	}
	return at, true
}
