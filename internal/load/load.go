// Package load reads the text of a definition, YAML or JSON, into one value and
// one table of places. What comes after it sees only those two, so nothing else
// depends on which form the text had.
//
// Text that is valid JSON is read by a reader on encoding/json's tokens, and
// everything else by one on gopkg.in/yaml.v3's tree. Two readers are needed
// because the YAML library refuses some valid JSON, such as the escape \/ and an
// escaped surrogate pair, and reads what follows a closing brace without a word.
// The tests hold the two equal on every file both can read.
//
// Read stops at the value and its places. Definition goes on: it judges the value
// with the schema, gives each finding its position, and decodes the value into the
// types of package definition. It decodes the value that was judged and never the
// text again, since a decoder reads some texts otherwise than they were judged.
//
// The package works on bytes. It opens no file and reads no environment.
//
// # Places
//
// Each part of the value has a JSON Pointer, and a Place under it with two
// positions, Key and Value. Both count from 1, and a column counts UTF-8 bytes.
//
// Key is where the author wrote the part: for a member the start of its key, for
// an item of a list the start of the item, and for the whole value its first
// content. A finding about a key, such as an unknown or a repeated one, stands
// here.
//
// Value is where the author edits what the part holds. It equals Key, except
// where an alias stands for the value: then it is the start of the anchored
// text. A finding about a value, or about a member the value lacks, stands here.
//
// So a member brought in by a merge key has the position it has in the map it
// came from, and a value used through three aliases has three pointers that
// share one Value.
//
// # Findings
//
// A fault of the text itself, such as a syntax error, has no pointer, and stands
// at the character where the text goes wrong. The YAML library's message names
// another line for many errors: that of the list or map around the fault, or one
// counted from 0. So the position is the one its parser keeps, and where the list
// or map around it began on another line, the message says so in words. Something
// that is not finished, such as a text without its closing quote, stands where it
// begins, since the library notices it only much further on.
//
// Any other fault has the pointer and the position of its part. Reading goes on
// past a fault that leaves the rest of the text readable, and stops after
// maxFindings of them, at the next one. A definition of any version is a map, so a
// text that holds anything else is refused as a whole, whatever else is wrong inside it.
//
// What a finding may show of the text is decided in package display. A scalar that is
// refused is not repeated, whatever its place: such a text is read no further, so nothing
// that comes later could keep a password out of the finding. The pointer of a finding is
// the public one, which ends before the first key that may not be shown, while its
// position is still that of the part itself.
//
// A text that goes on after its one document is refused at the first thing there
// that is not a comment or the line "...", which may be a line "---". Where that one
// document is empty, as between two lines "---", the finding is about the line that
// ends it. Any of the documents may be the definition, so none is read as one: that
// finding is the only one, and the version is unknown.
//
// A member of a map written inside a merge key may lose to another member of the
// same name. A fault of the kinds this package finds is reported in it all the
// same, but the schema does not judge it, because the value does not have it.
//
// A hint tells an edit only when what the author wrote keeps its meaning and the
// fault is mended, as with quotes around a date. Where someone has to choose, such as
// which of two documents is the definition or which version is meant, it states what
// the format asks for and leaves the choice to the author.
//
// Where an anchor, an alias or a merge key is involved, an edit of one text may change
// other parts of the value, or leave an alias without what it refers to. A hint
// tells an edit only for a part that is plain, see Places.Plain. For any other it
// says what the format asks for and no more.
//
// A failure of the YAML library, and of this package itself, is no fault of the
// text. It has a code of its own, definition.internal, and no position.
//
// # Limits
//
// A text may have 4 MiB, and lists and maps 64 levels deep. A short text can
// stand for a large value, since an alias or a merge key brings in the same text
// again, so three more things are counted for the value as a whole, each use of a
// text anew: the values, up to 100,000; the bytes of their JSON Pointers, up to
// 32 MiB; and the bytes of the value written out as compact JSON, up to 8 MiB.
//
// A text past one of these three is refused with one finding, after which nothing
// more is read. Its pointer is that of the part at which the limit was passed. Its
// position is where the author reached that part: the outermost merge key or alias
// that led to it, an alias at its key or as an item, and the part itself when there
// is none. It is not the anchored text, which may be right by itself and stand far
// from the use that is too much.
package load

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

const (
	maxBytes  = 4 << 20 // the size of a text
	maxValues = 100_000 // values in a text, each use of an alias counted anew
	maxDepth  = 64      // lists and maps inside one another
	// maxPointers is what the JSON Pointers of all values may come to, in bytes.
	// Everything made from a tree writes such pointers out, for the positions of a
	// definition and for what the schema refuses, so a long key above many values
	// would take far more memory than the text. At the largest number of values
	// this leaves 335 bytes for each, and a pointer of ordinary names has some tens.
	maxPointers = 32 << 20
	// maxWritten is what the value may come to in bytes, written out as encoding/json
	// writes it, without spaces. In the tree the uses of an alias share one text, but
	// the typed definition and its digest are made by writing it out for each, so a
	// long string or key used many times would come to far more than the text. A text of
	// maxBytes that uses nothing twice is ordinarily below this. An escape such as
	// \u003c for < takes six bytes, so one of 1.4 MB that is made of little else can
	// come to more.
	maxWritten  = 8 << 20
	maxFindings = bound.Most // findings, of which reading stops at the next one
)

// Result is what a text holds.
type Result struct {
	// Tree is the value: map[string]any, []any, string, json.Number or bool,
	// and nil for a null inside it. At the root it is always a map. A number has
	// the digits the text gives it, but one written in hexadecimal, octal or
	// binary, or with underscores, has become a plain decimal one, and messages
	// about it show that. Tree is nil when the text was refused, and only then.
	Tree any
	// Places says where each part of Tree stands. It is empty when Tree is nil.
	Places Places
	// Version is the class of the version the text states.
	Version Version
}

// Read reads a text. The name goes into the findings and may be empty.
//
// It returns a tree or at least one error, never both. A text that states no
// version is read without complaint: whether it may do so is the caller's to say.
//
// There are at most maxFindings findings. Reading stops at the first one more, so
// the list then ends with less than it found, and a notice that says that there may
// be others, see bound.Bounded.
func Read(name string, data []byte) (Result, diag.Diagnostics) {
	r := &reading{}
	tree, root, ok := r.read(data)
	var res Result
	if ok {
		res.Version = r.version(tree, root)
	}
	if len(r.found) == 0 {
		res.Tree, res.Places = tree, Places{root: root}
		return res, nil
	}
	for i := range r.found {
		r.found[i].File = name
	}
	return res, bound.Cut(name, r.found, r.cut)
}

// reading is the state of one call of Read, which both readers share.
type reading struct {
	text     text
	found    diag.Diagnostics
	exact    []string // for each of them the exact pointer, by which they are told apart
	path     []string // the tokens of the exact pointer of the part being read
	own      []bool   // for each of them, whether it is its place's own text, see Places.Own
	length   int      // of that pointer, in bytes
	values   int
	pointers int  // what the pointers of the values come to
	written  int  // what the value comes to as JSON
	outside  bool // what is being read is no part of the value
	// respelled says that the version is a number and the tree has it otherwise than
	// it is written, such as 0.1 for .1. In JSON no number is.
	respelled bool
	use       Position // of the outermost alias or merge key being followed, if any
	stopped   bool     // nothing more can be read
	cut       bool     // reading stopped because of how much it had found
}

// read returns the value and its places. After a finding, what it returns lacks
// the parts at fault.
func (r *reading) read(data []byte) (any, *node, bool) {
	if len(data) > maxBytes {
		r.stop(diag.DefinitionTooLarge, Position{}, "the file is larger than 4 MiB", "make it smaller, or check that it is the right file")
		return nil, nil, false
	}
	r.text = newText(bytes.TrimPrefix(data, []byte(byteOrderMark)))
	if at, bad := r.text.invalidUTF8(); bad {
		r.stop(diag.DefinitionSyntax, r.text.position(at), "the file is not UTF-8 text here", "save the file as UTF-8")
		return nil, nil, false
	}
	var tree any
	var root *node
	var ok bool
	if json.Valid(r.text.data) {
		tree, root, ok = r.readJSON()
	} else {
		tree, root, ok = r.readYAML()
	}
	return tree, root, ok
}

// refuseRoot reports a value that is not a map, and so no definition of any
// version. What is inside it is not looked at, and nothing of it is repeated. A null
// is nothing at all.
func (r *reading) refuseRoot(v any, at Position) {
	what := ""
	switch v.(type) {
	case nil:
		r.empty()
		return
	case string:
		what = ", not a text"
	case bool:
		what = ", not a truth value"
	case json.Number:
		what = ", not a number"
	case []any:
		what = ", not a list"
	}
	r.stop(diag.DefinitionWrongType, at, "the definition must be a map"+what, "write it as a map, with each key and its value")
}

// empty reports a text with nothing in it.
func (r *reading) empty() {
	r.stop(diag.DefinitionEmpty, Position{}, "the file holds no definition",
		`a definition is a map that states its version under the key "`+versionKey+`", and the one this Caravan reads is "`+currentVersion+`"`)
}

// report adds a finding at the part being read. Its pointer is the public one. The
// position is that of the part itself, and what the pointers may come to is counted
// with the exact one.
func (r *reading) report(code diag.Code, at Position, message, hint string) {
	if r.stopped {
		return
	}
	d := diag.New(code, message)
	exact := pointer(r.path)
	d.Pointer, d.Line, d.Column, d.Hint = r.view().Pointer(exact), at.Line, at.Column, hint
	r.found, r.exact = append(r.found, d), append(r.exact, exact)
	r.pointers += r.length
	if len(r.found) > maxFindings || r.pointers > maxPointers {
		r.stopped, r.cut = true, true
	}
}

// stop reports a finding after which nothing more can be read.
func (r *reading) stop(code diag.Code, at Position, message, hint string) {
	before := r.cut
	r.report(code, at, message, hint)
	// The finding says itself why there is no more, unless it is one too many.
	r.stopped, r.cut = true, before || len(r.found) > maxFindings
}

// stopText is stop for a fault of the text itself, which has no pointer.
func (r *reading) stopText(code diag.Code, at Position, message, hint string) {
	r.path, r.own, r.length = nil, nil, 0
	r.stop(code, at, message, hint)
}

// count counts one more value and says whether reading may go on. The position
// is where the value is written.
func (r *reading) count(at Position) bool {
	r.values++
	r.pointers += r.length
	switch {
	case r.values > maxValues:
		r.tooMany(at)
	case r.pointers > maxPointers:
		r.tooLong(at)
	}
	return !r.stopped
}

// write counts bytes that the value takes in JSON, and says whether reading may go
// on. What is read and is no part of the value, such as a member that loses to
// another in a merge, is not counted here. The count of values and that of the steps
// taken to follow merge keys bound it.
func (r *reading) write(at Position, bytes int) bool {
	if r.outside {
		return !r.stopped
	}
	if r.written += bytes; r.written > maxWritten {
		r.tooLarge(at, "the value the file holds, written out as JSON with each use of an alias counted, comes to more than 8 MiB", "shorten the long texts, or use their aliases fewer times")
	}
	return !r.stopped
}

// writtenKey returns how many bytes JSON has for a key and the colon after it, and
// for the comma before it when there is one.
func writtenKey(key string, comma bool) int {
	n := len(`"":`) + writtenLength(key)
	if comma {
		n++
	}
	return n
}

// writtenScalar returns how many bytes JSON has for a scalar, and for a list or a
// map those of its two brackets.
func writtenScalar(v any) int {
	switch v := v.(type) {
	case string:
		return len(`""`) + writtenLength(v)
	case json.Number:
		return len(v)
	case bool:
		return len(strconv.FormatBool(v))
	case nil:
		return len("null")
	}
	return len("[]")
}

// atVersion says whether the part being read is the version of the definition.
func (r *reading) atVersion() bool {
	return len(r.path) == 1 && r.path[0] == versionKey && !r.outside
}

// told returns the hint of a finding. The edit is told only where it changes the
// part at fault and nothing else. For a part that is tied to others, the hint is the
// rule of the format, with the reason why there is no more.
//
// What is given as the edit is one that keeps what the author wrote, such as quotes
// around it, or that names every way out. Where there is no such edit, the rule is
// given as both.
func told(tied bool, edit, rule string) string {
	if !tied {
		return edit
	}
	return rule + "; " + display.EditReachesFurther
}

// writtenLength returns how many bytes encoding/json writes between the quotes of
// a string. It writes some characters as escapes, those of HTML among them.
func writtenLength(s string) int {
	n := len(s)
	for i := range len(s) {
		switch c := s[i]; {
		case c == '"' || c == '\\' || c >= '\b' && c <= '\r' && c != '\v':
			n++
		case c < 0x20 || c == '<' || c == '>' || c == '&':
			n += len(`\u003c`) - 1
		case c == 0xe2 && (strings.HasPrefix(s[i:], "\u2028") || strings.HasPrefix(s[i:], "\u2029")):
			n += len(`\u2028`) - 3
		}
	}
	return n
}

func (r *reading) tooLong(at Position) {
	r.tooLarge(at, "the keys of the file, each counted once for every value below it, come to more than 32 MiB", "shorten the long keys")
}

func (r *reading) tooMany(at Position) {
	r.tooLarge(at, "the file holds more than 100,000 values, with each use of an alias counted", "make the file smaller, or use its aliases fewer times")
}

// tooLarge reports that one of the three counts is past its limit. The text is at
// fault as a whole, so the finding stands where reading had come to: at the
// position given, or at the alias or merge key that led to it.
func (r *reading) tooLarge(at Position, message, hint string) {
	if r.use != (Position{}) {
		at = r.use
	}
	r.stop(diag.DefinitionTooLarge, at, message, hint)
}

// enter notes the alias or merge key through which reading goes to a text written
// elsewhere, until the function it returns is called. Inside such a text the
// outermost one stays. The zero Position is none, and changes nothing.
func (r *reading) enter(use Position) (leave func()) {
	before := r.use
	if before == (Position{}) {
		r.use = use
	}
	return func() { r.use = before }
}

// fits says whether a list or a map may stand at a depth, the outermost at 1.
func (r *reading) fits(depth int, at Position, tied bool) bool {
	if depth > maxDepth {
		r.stop(diag.DefinitionTooDeep, at, tooDeep, told(tied, fewerLevels, levelsRule))
	}
	return !r.stopped
}

const (
	tooDeep     = "lists and maps are nested more than 64 levels deep here"
	fewerLevels = "write what stands here with fewer levels"
	levelsRule  = "a file has at most 64 levels, those that an alias brings in included"
)

const removeOne = "remove one of the two"

// duplicate reports a key written before in the same map.
// own says whether it is that map's own text.
func (r *reading) duplicate(key string, own bool, at, first Position, hint string) {
	r.pushKey(key, own)
	r.report(diag.DefinitionDuplicateKey, at, theKey(r.keyHere(), quote)+" is already written on line "+strconv.Itoa(first.Line), hint)
	r.pop()
}

// push goes on to an item of a list, by its number, or to a merge key. Neither is a
// text that could be shared.
func (r *reading) push(token string) { r.pushKey(token, true) }

// pushKey goes on to a member, by its key, and whether that is the map's own text.
func (r *reading) pushKey(token string, own bool) {
	r.path = append(r.path, token)
	r.own = append(r.own, own)
	r.length += tokenLength(token)
}

// view decides what a finding at the part being read may show. The reader refuses a
// scalar without repeating it, so it answers for keys only.
func (r *reading) view() display.View {
	return display.Written(func(pointer string, onKey bool) bool {
		i := strings.Count(pointer, "/") - 1
		return onKey && i >= 0 && i < len(r.own) && r.own[i]
	})
}

// keyHere returns the key of the part being read, as far as a finding may show it.
func (r *reading) keyHere() display.Text { return r.view().Key(pointer(r.path)) }

// theKey names a key in a message, in a spelling given, where it may be shown.
func theKey(key display.Text, spelled func(string) string) string {
	if !key.Shown() {
		return "the key here"
	}
	return "the key " + spelled(key.String())
}

// tokenLength returns how many bytes a token adds to a pointer.
func tokenLength(token string) int {
	return 1 + len(token) + strings.Count(token, "~") + strings.Count(token, "/")
}

// pop undoes a push. The path is empty once a fault of the text stopped reading.
func (r *reading) pop() {
	if last := len(r.path) - 1; last >= 0 {
		r.length -= tokenLength(r.path[last])
		r.path = r.path[:last]
		r.own = r.own[:last]
	}
}

// quote returns a text of the author's for a message, cut when it is long.
func quote(s string) string { return strconv.Quote(clip(s)) }

func clip(s string) string {
	const most = 60
	n := 0
	for i := range s {
		if n == most {
			return s[:i] + "..."
		}
		n++
	}
	return s
}
