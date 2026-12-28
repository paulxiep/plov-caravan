package load

import (
	"bytes"
	"errors"
	"io"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/diag"
)

// This file lets another reader use the layer below Read: a YAML text as its author
// wrote it, with aliases and merge keys followed, positions found and work counted.
// That layer has no opinion on what the text is for. A reader of a compose file has
// rules of its own on tags, dates and numbers, so a part here is given with its tag
// and its kind, and nothing is refused for them.
//
// What the layer finds at fault is given as a kind and a position only. Its messages
// are written for a definition and may show the text, so they stay here.
//
// Only what a caller asks for is looked at. A part whose members nobody asks for can
// hold anything.

// Written is one YAML text while it is being read.
type Written struct {
	y      *yamlReader
	kinds  map[*yaml.Node]WrittenKind // of the scalars asked about
	looked int
}

// maxLooked is how many bytes of keys and scalars may be looked at, those of an alias
// counted again each time they have to be. A caller remembers what it made of a scalar,
// see WrittenPart.ID, so only the keys of a map that is used many times come to this much.
const maxLooked = 32 << 20

// FaultKind says what is wrong at a place.
type FaultKind int

const (
	FaultText           FaultKind = iota // the text is not well-formed YAML
	FaultEmpty                           // the text holds nothing
	FaultMoreDocuments                   // the text goes on after its one document
	FaultTooLarge                        // the text or what was read of it is past a limit
	FaultTooDeep                         // lists and maps are nested too deep
	FaultRepeatedKey                     // a key is written twice in one map
	FaultKeyNotText                      // a key is not a string
	FaultTag                             // a key, or the value of a merge key, has a tag
	FaultMerge                           // the value of a merge key is not a map or a list of maps
	FaultCycle                           // a value contains itself
	FaultLibraryFailure                  // the YAML library failed, which is no fault of the text
)

// faultKinds gives the kind of each code the layer reports. Any other code is a fault
// of the text.
var faultKinds = map[string]FaultKind{
	diag.DefinitionEmpty.String():             FaultEmpty,
	diag.DefinitionMultipleDocuments.String(): FaultMoreDocuments,
	diag.DefinitionTooLarge.String():          FaultTooLarge,
	diag.DefinitionTooDeep.String():           FaultTooDeep,
	diag.DefinitionDuplicateKey.String():      FaultRepeatedKey,
	diag.DefinitionKeyNotString.String():      FaultKeyNotText,
	diag.DefinitionUnsupportedValue.String():  FaultTag,
	diag.DefinitionMergeInvalid.String():      FaultMerge,
	diag.DefinitionAliasCycle.String():        FaultCycle,
	diag.DefinitionInternal.String():          FaultLibraryFailure,
}

// Fault is something wrong at a position. The zero position is none.
type Fault struct {
	Kind FaultKind
	At   Position
}

// ReadWritten starts to read a text as YAML, one in the form of JSON too. It returns
// false when the text as a whole cannot be read, and Faults then says why.
//
// A caller can name a tag that takes away the value it stands at, or TagNone. A member of
// a map whose value has that tag, itself or through an alias, then wins over no other: a
// merge key brings in the same key all the same, from the first map that has it without
// the tag. Such a member is still given, with its tag, unless another wins over it, and an
// item always.
func ReadWritten(data []byte, removes WrittenTag) (*Written, WrittenPart, bool) {
	r := &reading{}
	w := &Written{y: &yamlReader{reading: r}, kinds: map[*yaml.Node]WrittenKind{}}
	root, ok := r.writtenRoot(data)
	if !ok {
		return w, WrittenPart{}, false
	}
	w.y = r.newYAMLReader(root)
	w.y.removes = removes
	at := r.position(root)
	if !w.y.count(at) {
		return w, WrittenPart{}, false
	}
	return w, w.part(root, at, Position{}, nil), true
}

// writtenRoot returns the root of the one document of a text. It makes the checks
// that Read makes before it looks at a value.
func (r *reading) writtenRoot(data []byte) (*yaml.Node, bool) {
	if len(data) > maxBytes {
		r.stop(diag.DefinitionTooLarge, Position{}, "", "")
		return nil, false
	}
	r.text = newText(bytes.TrimPrefix(data, []byte(byteOrderMark)))
	if at, bad := r.text.invalidUTF8(); bad {
		r.stop(diag.DefinitionSyntax, r.text.position(at), "", "")
		return nil, false
	}
	if at, _, _, found := r.text.unreadable(); found {
		r.stop(diag.DefinitionSyntax, r.text.position(at), "", "")
		return nil, false
	}
	if at, _, found := r.text.otherYAML(); found {
		r.stop(diag.DefinitionSyntax, r.text.position(at), "", "")
		return nil, false
	}
	if at, found := afterJSON(r.text.data); found {
		r.moreText(r.text.position(at))
		return nil, false
	}
	documents := newDecoder(r.text.data)
	document, err := decode(documents)
	switch {
	case errors.Is(err, io.EOF) || err == nil && len(document.Content) == 0:
		r.empty()
		return nil, false
	case err != nil:
		r.syntax(documents, err)
		return nil, false
	}
	root := document.Content[0]
	second, err := decode(documents)
	switch {
	case err == nil:
		r.moreDocuments(root, r.position(second))
	case errors.As(err, new(*libraryFailure)):
		r.syntax(documents, err)
	case !errors.Is(err, io.EOF):
		r.moreDocuments(root, r.afterDocument(root, documents))
	}
	return root, len(r.found) == 0
}

// Faults returns what was found at fault since it was last called.
func (w *Written) Faults() []Fault {
	var out []Fault
	for _, d := range w.y.found {
		out = append(out, Fault{Kind: faultKinds[d.Code], At: Position{Line: d.Line, Column: d.Column}})
	}
	w.y.found = nil
	return out
}

// Looked returns how many bytes of keys and scalars have been looked at.
func (w *Written) Looked() int { return w.looked }

// Stopped says that a limit was passed, so that nothing more can be read.
func (w *Written) Stopped() bool { return w.y.stopped }

// WrittenPart is one value of a text. An alias has been followed, once.
type WrittenPart struct {
	w       *Written
	written *yaml.Node // what stands at the place, which may be an alias
	node    *yaml.Node // what it stands for
	place   Place
	use     Position     // of the outermost alias or merge key that led here, if any
	above   *WrittenPart // the list or map it was reached through
	depth   int
	shared  bool // its text is not that of this place alone, see Places.Own
}

// WrittenMember is a member of a map.
type WrittenMember struct {
	Name string
	// Shared says that the text of the name is not that of its place alone, by the same
	// rule as WrittenPart.Shared: it has an anchor or is an alias, or its map is shared,
	// or a merge key brought it in.
	Shared bool
	Part   WrittenPart
}

func (w *Written) part(n *yaml.Node, key, use Position, above *WrittenPart) WrittenPart {
	p := WrittenPart{w: w, written: n, node: n, place: Place{Key: key, Value: key}, use: use, above: above, depth: 1}
	if above != nil {
		p.depth = above.depth + 1
	}
	p.shared = above != nil && above.shared || n.Kind == yaml.AliasNode || n.Anchor != ""
	if n.Kind == yaml.AliasNode {
		p.node = n.Alias
		p.place.Value = w.y.position(p.node)
		if use == (Position{}) {
			p.use = key
		}
	}
	return p
}

// Place returns where the value stands.
func (p WrittenPart) Place() Place { return p.place }

// Shared says that the text of the value is not that of its place alone, see Places.Own:
// it is an alias or has an anchor, or it is inside a value that has one, was reached
// through an alias or was brought in by a merge key.
func (p WrittenPart) Shared() bool { return p.shared }

// WrittenID tells one written scalar, list or map from every other. All aliases of one
// have its ID.
type WrittenID struct{ node *yaml.Node }

// ID returns the ID of what is written for the value, by which a caller can remember
// what it made of a text that is used many times.
func (p WrittenPart) ID() WrittenID { return WrittenID{p.node} }

// Look counts the text of a scalar as looked at once more, and says whether it may be.
func (p WrittenPart) Look() bool { return p.look(len(p.node.Value)) }

func (p WrittenPart) look(bytes int) bool {
	y := p.w.y
	if p.w.looked += bytes; p.w.looked > maxLooked && !y.stopped {
		defer y.enter(p.use)()
		y.tooLong(p.place.Key)
	}
	return !y.stopped
}

// Members returns the members of a map in the order they are written, and after them
// those its merge key brings in and the map does not state. A key is there twice where a
// member of it has the tag that takes values away, see ReadWritten, and a merge key brings
// in another: first the one with the tag, and then the one that counts. A member at fault
// is left
// out. For anything but a map it returns none.
//
// Every member counts as a value, whether or not it is looked at.
func (p WrittenPart) Members() []WrittenMember {
	y := p.w.y
	if p.node.Kind != yaml.MappingNode || !p.open() {
		return nil
	}
	defer y.enter(p.use)()
	// A merge key may not bring in a map that it stands inside.
	for q := &p; q != nil; q = q.above {
		y.inside[q.node] = true
	}
	defer clear(y.inside)
	keys := 0
	for i := 0; i < len(p.node.Content); i += 2 {
		keys += len(target(p.node.Content[i]).Value)
	}
	if !p.look(keys) {
		return nil
	}
	var out []WrittenMember
	for _, m := range y.members(p.node) {
		if m.refused {
			continue
		}
		use := p.use
		if use == (Position{}) {
			use = m.use
		}
		leave := y.enter(use)
		counted := y.count(m.at)
		leave()
		if !counted {
			break
		}
		part := p.w.part(m.value, m.at, use, &p)
		part.shared = part.shared || m.brought
		shared := p.shared || m.brought || y.shared(m.at)
		out = append(out, WrittenMember{Name: m.key, Shared: shared, Part: part})
	}
	return out
}

// shared says whether the key at a position has an anchor or is an alias. No key
// without quotes begins with the character of either.
func (y *yamlReader) shared(at Position) bool {
	offset := y.text.lines[at.Line-1] + at.Column - 1
	return offset < len(y.text.data) && (y.text.data[offset] == '&' || y.text.data[offset] == '*')
}

// Items returns the items of a list in their order. For anything but a list it
// returns none. Every item counts as a value.
func (p WrittenPart) Items() []WrittenPart {
	y := p.w.y
	if p.node.Kind != yaml.SequenceNode || !p.open() {
		return nil
	}
	defer y.enter(p.use)()
	var out []WrittenPart
	for _, n := range p.node.Content {
		at := y.position(n)
		if !y.count(at) {
			break
		}
		out = append(out, p.w.part(n, at, p.use, &p))
	}
	return out
}

// open says whether a list or a map may be looked into, and reports why not.
func (p WrittenPart) open() bool {
	if p.w.y.stopped {
		return false
	}
	for q := p.above; q != nil; q = q.above {
		if q.node == p.node {
			p.w.y.cycle(p.written, p.place.Key)
			return false
		}
	}
	return p.w.y.fits(p.depth, p.place.Value, true)
}

// WrittenKind is the kind of a value, by the way it is written and whatever its tag.
type WrittenKind int

const (
	WrittenText WrittenKind = iota // in quotes, in a block, or like no other kind
	WrittenInteger
	WrittenFloat
	WrittenBool
	WrittenNull
	WrittenDate
	WrittenList
	WrittenMap
)

var writtenKinds = map[string]WrittenKind{
	"!!int": WrittenInteger, "!!float": WrittenFloat, "!!bool": WrittenBool,
	"!!null": WrittenNull, "!!timestamp": WrittenDate,
}

// Kind returns the kind of the value. The tag of a scalar does not count: what is
// asked is how the same text would be read without it.
func (p WrittenPart) Kind() WrittenKind {
	switch p.node.Kind {
	case yaml.MappingNode:
		return WrittenMap
	case yaml.SequenceNode:
		return WrittenList
	}
	if kind, known := p.w.kinds[p.node]; known {
		return kind
	}
	p.Look()
	plain := yaml.Node{Kind: yaml.ScalarNode, Value: p.node.Value, Style: p.node.Style &^ yaml.TaggedStyle}
	kind := writtenKinds[plain.ShortTag()]
	p.w.kinds[p.node] = kind
	return kind
}

// Text returns the text of a scalar as it is written, without its quotes. For a list
// or a map it is empty.
func (p WrittenPart) Text() string { return p.node.Value }

// Integer returns the plain decimal form of a scalar whose kind is WrittenInteger. It
// returns false for one such as 010, which is 8 to one reader of YAML and 10 to another.
func (p WrittenPart) Integer() (string, bool) {
	digits, no := integer(p.node.Value)
	return digits, no == refusal{}
}

// WrittenTag is the tag of a value, as far as a compose file gives tags a meaning.
type WrittenTag int

const (
	TagNone WrittenTag = iota
	TagReset
	TagOverride
	TagOther
)

// Tag returns the tag of the value.
func (p WrittenPart) Tag() WrittenTag { return p.w.y.tag(p.node) }

// Inside says whether the value stands inside one with a tag, by the way it was reached:
// what is behind an alias is inside all that the alias is inside.
func (p WrittenPart) Inside(tag WrittenTag) bool {
	for q := p.above; q != nil; q = q.above {
		if q.Tag() == tag {
			return true
		}
	}
	return false
}

// removed says whether a value, an alias of one followed, has the tag that takes it away.
func (y *yamlReader) removed(n *yaml.Node) bool {
	return y.removes != TagNone && y.tag(target(n)) == y.removes
}

func (y *yamlReader) tag(n *yaml.Node) WrittenTag {
	if !y.tagged(n) {
		return TagNone
	}
	known := []string{TagReset: "!reset", TagOverride: "!override"}
	if i := slices.Index(known, n.Tag); i > 0 {
		return WrittenTag(i)
	}
	return TagOther
}
