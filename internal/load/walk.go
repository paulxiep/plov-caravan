package load

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/measure"
)

// yamlReader makes a value from the YAML library's tree. The tree has aliases and
// merge keys as they were written, so following them, and stopping when that
// would never end, is done here.
type yamlReader struct {
	*reading
	inside map[*yaml.Node]bool // the lists and maps being read
	cycles map[*yaml.Node]bool // the aliases already reported as cycles
	merged int                 // steps taken to follow merge keys
	tags   map[*yaml.Node]bool // the values with the tag "!", which the tree does not show
	marks  marks
	// scalars has what became of each scalar that can be read again, and converted how
	// many were looked at.
	scalars   map[*yaml.Node]scalar
	converted int
	// tied says that the value being read has an anchor, is reached through an alias or
	// came by a merge key, or is inside one that is. Nothing in it is plain then.
	tied bool
	// removes is the tag that takes away the value it stands at, for a reader of a compose
	// file. For a definition there is none.
	removes WrittenTag
}

func (r *reading) newYAMLReader(root *yaml.Node) *yamlReader {
	return &yamlReader{reading: r, inside: map[*yaml.Node]bool{}, cycles: map[*yaml.Node]bool{}, tags: r.bareTags(root), marks: marked(root), scalars: map[*yaml.Node]scalar{}}
}

// marks says what is written at the nodes of a tree. Nodes are told apart as they
// were written, and not by their texts or their positions: a map and its first key
// start at one place.
type marks struct {
	holds  map[*yaml.Node]bool // an anchor, an alias or a merge key is on the node or inside it
	merges map[*yaml.Node]bool // the map has a merge key of its own
}

// marked looks at each node of a tree once. A << that stands as a key without quotes
// counts as a merge key whatever tag it has, since it is one when the tag is removed.
func marked(root *yaml.Node) marks {
	m := marks{map[*yaml.Node]bool{}, map[*yaml.Node]bool{}}
	var look func(*yaml.Node) bool
	look = func(n *yaml.Node) bool {
		holds := n.Kind == yaml.AliasNode || n.Anchor != ""
		for i, c := range n.Content {
			if look(c) {
				holds = true
			}
			if n.Kind == yaml.MappingNode && i%2 == 0 && c.Kind == yaml.ScalarNode && c.Value == mergeKey && c.Style&^yaml.TaggedStyle == 0 {
				holds, m.merges[n] = true, true
			}
		}
		if holds {
			m.holds[n] = true
		}
		return holds
	}
	look(root)
	return m
}

// tiedKey says whether a key of a map is not plain.
func (y *yamlReader) tiedKey(n, key, value *yaml.Node) bool {
	return y.tied || y.marks.merges[n] || y.marks.holds[key] || y.marks.holds[value]
}

// value reads one value. The key is the position of what introduces it.
func (y *yamlReader) value(n *yaml.Node, key Position, depth int) (any, *node, bool) {
	at := Place{Key: key, Value: key}
	written := n
	place := &node{tiedValue: y.tied || y.marks.holds[n], sharedValue: y.tied || !writtenHere(n)}
	place.tiedKey = place.tiedValue
	defer func(before bool) { y.tied = before }(y.tied)
	y.tied = y.tied || n.Kind == yaml.AliasNode || n.Anchor != ""
	if n.Kind == yaml.AliasNode {
		defer y.enter(key)()
		n = n.Alias
		at.Value = y.position(n)
	}
	place.Place = at
	if !y.count(at.Key) || !y.untagged(n, at.Value, place.tiedValue) {
		return nil, nil, false
	}
	if n.Kind == yaml.ScalarNode {
		s := y.scalar(n)
		if no := s.no; no != (refusal{}) {
			y.report(diag.DefinitionUnsupportedValue, at.Value, no.message, told(place.tiedValue, no.hint, no.rule))
			return nil, nil, false
		}
		if number, ok := s.value.(json.Number); ok && y.atVersion() {
			y.respelled = number.String() != n.Value
		}
		return s.value, place, y.write(at.Key, s.written)
	}
	if y.inside[n] {
		y.cycle(written, at.Key)
		return nil, nil, false
	}
	if !y.fits(depth, at.Value, place.tiedValue) || !y.write(at.Key, len("{}")) {
		return nil, nil, false
	}
	y.inside[n] = true
	defer delete(y.inside, n)
	if n.Kind == yaml.SequenceNode {
		return y.list(n, place, depth), place, true
	}
	return y.object(n, place, depth), place, true
}

func (y *yamlReader) list(n *yaml.Node, place *node, depth int) []any {
	list := []any{}
	for i, item := range n.Content {
		if y.stopped {
			break
		}
		y.push(strconv.Itoa(i))
		if i > 0 && !y.outside {
			y.written++ // the comma, of which the item takes notice with its own bytes
		}
		v, inside, ok := y.value(item, y.position(item), depth+1)
		y.pop()
		if ok {
			list, place.items = append(list, v), append(place.items, inside)
		}
	}
	return list
}

func (y *yamlReader) object(n *yaml.Node, place *node, depth int) map[string]any {
	object := map[string]any{}
	place.members = map[string]*node{}
	tied, outside, first := y.tied, y.outside, true
	for _, m := range y.members(n) {
		if y.stopped {
			break
		}
		y.pushKey(m.key, m.own)
		leave := y.enter(m.use)
		y.tied, y.outside = tied || m.brought, outside || m.refused
		if !m.refused {
			y.write(m.at, measure.Key(m.key, !first))
			first = false
		}
		v, inside, ok := y.value(m.value, m.at, depth+1)
		leave()
		y.pop()
		if ok && !m.refused {
			inside.tiedKey, inside.sharedKey = inside.tiedKey || m.tied, !m.own
			object[m.key], place.members[m.key] = v, inside
		}
	}
	y.tied, y.outside = tied, outside
	return object
}

// writtenHere says whether what stands at a node is written there, and is neither an
// alias nor what an anchor names.
func writtenHere(n *yaml.Node) bool { return n.Kind != yaml.AliasNode && n.Anchor == "" }

// ownKey says whether a key of the map being read is that map's own text. It asks less
// than tiedKey: neither a merge key beside it nor an alias in its value matters.
func (y *yamlReader) ownKey(key *yaml.Node) bool { return !y.tied && writtenHere(key) }

// cycle reports an alias of a value that contains the alias, once however many
// times the value is used.
func (y *yamlReader) cycle(written *yaml.Node, at Position) {
	if y.cycles[written] || written.Kind != yaml.AliasNode && len(y.cycles) > 0 {
		return
	}
	y.cycles[written] = true
	message := "the value here contains itself"
	if written.Kind == yaml.AliasNode {
		message = "the alias here stands inside the value it refers to"
	}
	y.report(diag.DefinitionAliasCycle, at, message, told(true, "", "an alias stands for a value that is complete without it"))
}

// untagged says whether a value has no tag of its own, and reports one that has.
func (y *yamlReader) untagged(n *yaml.Node, at Position, tied bool) bool {
	if !y.tagged(n) {
		return true
	}
	// Without its tag a value may be another one: !!str 80 is a text, and 80 a number.
	const rule = "keys and values are written without a tag, the word that starts with !"
	y.report(diag.DefinitionUnsupportedValue, at, "a value may not have a YAML tag", told(tied, rule, rule))
	return false
}

// tagged says whether a value has a tag.
func (y *yamlReader) tagged(n *yaml.Node) bool {
	return n.Style&yaml.TaggedStyle != 0 || y.tags[n]
}

// bareTags returns the nodes with the tag "!", also written "!<!>". The library
// marks every node with any other tag, and drops this one without a trace, so it
// is looked for in the text, where the node starts or after its anchor.
//
// A tag stands before one node only, and several can start at one place: a map
// and its first key, or a value left empty and what comes after it. The tag is
// that of the last of them. A map with a tag of its own starts at the tag, and its
// first key after it.
func (r *reading) bareTags(root *yaml.Node) map[*yaml.Node]bool {
	if bytes.IndexByte(r.text.data, '!') < 0 {
		return nil
	}
	last := map[int]*yaml.Node{}     // by the offset of a "!", the last node to start there
	anchored := map[int]*yaml.Node{} // by the offset of a "!", the node whose anchor it follows
	var look func(*yaml.Node)
	look = func(n *yaml.Node) {
		data, at := r.text.data, r.text.offset(n.Line, n.Column)
		starts := last
		if n.Anchor != "" && n.Kind != yaml.AliasNode && at < len(data) && data[at] == '&' {
			at = skipComments(data, at+1+len(n.Anchor))
			starts = anchored
		}
		if at < len(data) && data[at] == '!' {
			starts[at] = n
		}
		for _, c := range n.Content {
			look(c)
		}
	}
	look(root)
	tags := map[*yaml.Node]bool{}
	for _, n := range last {
		tags[n] = true
	}
	for at, n := range anchored {
		if last[at] == nil {
			tags[n] = true
		}
	}
	return tags
}

// implicit returns the tag the YAML library gives a scalar by the way its text is
// written, and "" for a scalar with a tag of its own. The library's own answer
// does not tell the two apart: it calls the key "!!merge x" a merge key, and "! <<"
// as well. So nothing here asks the library, and a tag the author wrote decides
// nothing but that it is refused.
func (y *yamlReader) implicit(n *yaml.Node) string {
	if y.tagged(n) {
		return ""
	}
	return n.ShortTag()
}

// scalar returns the value of a scalar. What has an anchor or is inside such a value can
// be read many times over, and a text can be long, so it is looked at once. The uses are
// counted as values, each of them, whatever becomes of them.
func (y *yamlReader) scalar(n *yaml.Node) scalar {
	if s, ok := y.scalars[n]; ok {
		return s
	}
	v, no := y.convert(n)
	y.converted++
	s := scalar{value: v, no: no}
	if no == (refusal{}) {
		s.written = writtenScalar(v)
	}
	if y.tied {
		y.scalars[n] = s
	}
	return s
}

// scalar is what became of a scalar of the text.
type scalar struct {
	value   any
	no      refusal
	written int // see writtenScalar
}

// convert makes a value from a scalar. The library says which kind it is, by the
// rules a compose file is read with; the value is made from the text, so that a
// number keeps its digits.
func (y *yamlReader) convert(n *yaml.Node) (any, refusal) {
	var number string
	var no refusal
	switch y.implicit(n) {
	case "!!null":
		return nil, no
	case "!!bool":
		return strings.EqualFold(n.Value, "true"), no
	case "!!timestamp":
		return nil, refusal{"a date stands here without quotes", putInQuotes, "a date is written as text, in quotes"}
	case "!!int":
		number, no = integer(n.Value)
	case "!!float":
		number, no = float(n.Value)
	default:
		// The library takes a number too large for it to be text.
		if n.Style != 0 || !tooLarge(n.Value) {
			return n.Value, no
		}
		number, no = float(n.Value)
	}
	if no == (refusal{}) {
		no = refuseNumber(number)
	}
	if no != (refusal{}) {
		return nil, no
	}
	return json.Number(number), no
}
