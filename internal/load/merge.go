package load

import (
	"strconv"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/diag"
)

const mergeKey = "<<"

// member is a key of a map with its value, which is not read yet.
type member struct {
	key     string
	at      Position // of the key, in the map it is written in
	use     Position // of the alias or merge key that brought it from elsewhere, if any
	value   *yaml.Node
	tied    bool // the key is not plain
	own     bool // the key is written in this map itself, see Places.Own
	brought bool // a merge key brought it in
	refused bool // it is not part of the map, and only its value is still looked at
	// inline is a member written in this map or in its own merge key, and so read
	// nowhere else. It is looked at even when another member wins over it.
	inline bool
	// removed is a member whose value has the tag that takes it away. It is no part of the
	// map, and unlike a refused one it can be seen that it is written.
	removed bool
}

// members returns the members of a map, those its merge key brings in included.
// A key of the map itself wins over a merged one, and of two merged maps the
// earlier wins. A member that loses is returned as refused when it is written here,
// so that a fault in it does not pass without a word. That goes for all that a second
// merge key brings in.
//
// Where a tag takes values away, see ReadWritten, a member whose value has it wins over
// none: a merge key can bring in the same key, and both are returned then, the one that
// is taken away first. It is still returned once where a merged one of its key wins, so
// that a caller can say that it is written.
func (y *yamlReader) members(n *yaml.Node) []member {
	var out []member
	var merges []member // the merge keys, of which the first counts
	first := map[string]member{}
	for i := 0; i+1 < len(n.Content) && !y.stopped; i += 2 {
		k, m := n.Content[i], member{at: y.position(n.Content[i]), value: n.Content[i+1], inline: true}
		m.tied, m.own, m.removed = y.tiedKey(n, k, m.value), y.ownKey(k), y.removed(m.value)
		if y.merges(k) {
			if len(merges) > 0 {
				y.duplicate(mergeKey, true, m.at, merges[0].at, told(true, "", "a map has at most one key <<, and its value can be a list of maps"))
				m.refused = true
			}
			merges = append(merges, m)
			continue
		}
		var named bool
		if m.key, named, m.refused = y.key(n, k, m.at, m.tied); !named {
			continue
		}
		if before, repeated := first[m.key]; repeated && !m.refused {
			y.duplicate(m.key, m.own, m.at, before.at, told(m.tied || before.tied, removeOne, "a map has each key once"))
			m.refused = true
		}
		if !m.refused {
			first[m.key] = m
		}
		out = append(out, m)
	}
	for _, merge := range merges {
		for _, m := range y.merge(merge.value, merge.at) {
			before, stated := first[m.key]
			stated = stated && (!before.removed || m.removed)
			m.refused = m.refused || stated || merge.refused
			if !m.refused || m.inline {
				out = append(out, m)
			}
		}
	}
	return out
}

// merges says whether a key is the merge key: the two characters << written as the
// key itself, without quotes and without a tag. An anchor before them changes
// nothing. In quotes, in a block of text, or through an alias, << is a key like any
// other.
func (y *yamlReader) merges(k *yaml.Node) bool {
	return k.Kind == yaml.ScalarNode && y.implicit(k) == "!!merge"
}

// key returns the text of a key of a map. A key that is not a string is reported,
// and is named all the same when it has a text a pointer can hold. Where the key is
// an alias, a finding stands at the alias for a key that is no string, since the text
// it stands for may be right in its other uses, and at the text for a tag, since the
// tag is there.
func (y *yamlReader) key(n, k *yaml.Node, at Position, tied bool) (key string, named, refused bool) {
	own := y.ownKey(k)
	k = target(k)
	if k.Kind != yaml.ScalarNode {
		y.report(diag.DefinitionKeyNotString, at, "a list or a map stands here as a key", told(tied, aStringAsKey, keyRule))
		return "", false, true
	}
	y.pushKey(k.Value, own)
	defer y.pop()
	if !y.untagged(k, y.position(k), tied) {
		return k.Value, true, true
	}
	// An alias of a << is a text, as an alias of any other text is.
	if tag := y.implicit(k); tag != "!!str" && tag != "!!merge" {
		written := y.keyHere()
		hint := told(tied, inQuotes(written.String(), written.Shown()), keyRule)
		if !tied && k.Value == "" {
			hint = aStringAsKey // nothing is written that quotes could go around
		} else if !tied && writtenTwice(n, k) {
			hint = "a key is a string, and in quotes this one would be in the map twice"
		}
		y.report(diag.DefinitionKeyNotString, at, theKey(written, clip)+" is not a string", hint)
		return k.Value, true, true
	}
	return k.Value, true, false
}

const (
	keyRule      = "a key is a string"
	aStringAsKey = "write a string as the key"
)

// writtenTwice says whether another key of a map has the same text as one of them.
func writtenTwice(n, key *yaml.Node) bool {
	for i := 0; i < len(n.Content); i += 2 {
		if k := target(n.Content[i]); k != key && k.Kind == yaml.ScalarNode && k.Value == key.Value {
			return true
		}
	}
	return false
}

const putInQuotes = "put it in quotes"

// inQuotes returns the hint to put a text in quotes. It shows the text only when it
// may, and can show all of it, since an author may copy what is shown.
func inQuotes(s string, shown bool) string {
	if !shown || clip(s) != s {
		return putInQuotes
	}
	return putInQuotes + ": " + strconv.Quote(s)
}

// merge returns the members that the value of a merge key brings in, the value
// being a map or a list of maps. The key's position is at.
func (y *yamlReader) merge(value *yaml.Node, at Position) []member {
	list := target(value)
	if list.Kind != yaml.SequenceNode || y.tagged(list) {
		return y.source(value, at, map[string]bool{})
	}
	if value.Kind == yaml.AliasNode {
		defer y.enter(at)()
	}
	var out []member
	stated := map[string]bool{}
	for _, written := range list.Content {
		if y.stopped {
			break
		}
		out = append(out, y.source(written, y.position(written), stated)...)
	}
	return out
}

// source returns the members that one map of a merge key brings in, without those
// an earlier map has stated. In stated a key is true once a member has won it, and false
// while the only one is taken away by its tag. The map, or an alias of it, is written at
// a position.
func (y *yamlReader) source(written *yaml.Node, at Position, stated map[string]bool) []member {
	source, stands := target(written), at
	if written.Kind == yaml.AliasNode {
		stands = y.position(source)
		defer y.enter(at)()
	}
	if !y.step(at, 0) {
		return nil
	}
	if !y.mergeable(written, source, at, stands) {
		return nil
	}
	y.inside[source] = true
	before := y.tied
	y.tied = true
	members := y.members(source)
	y.tied = before
	delete(y.inside, source)
	var out []member
	for _, m := range members {
		if !y.step(at, len(m.key)) {
			break
		}
		if y.use != (Position{}) {
			m.use = y.use
		}
		m.inline = m.inline && written.Kind == yaml.MappingNode
		m.brought = true
		won, seen := stated[m.key]
		m.refused = m.refused || won || seen && m.removed
		if !m.refused {
			stated[m.key] = !m.removed
		}
		if !m.refused || m.inline {
			out = append(out, m)
		}
	}
	return out
}

// mergeable says whether a merge key can take in what is written for it, and
// reports why not. A tag comes first: what it stands before is not looked at.
func (y *yamlReader) mergeable(written, source *yaml.Node, at, stands Position) bool {
	y.push(mergeKey)
	defer y.pop()
	switch {
	case !y.untagged(source, stands, true):
		return false
	case source.Kind != yaml.MappingNode:
		y.report(diag.DefinitionMergeInvalid, at, "the value of << is not a map or a list of maps", told(true, "", "<< takes a map, an alias of one, or a list of these"))
		return false
	case y.inside[source]:
		y.cycle(written, at)
		return false
	}
	return true
}

// step counts one step of following a merge key and says whether reading may go
// on. Merged maps that merge others can take time without end and add no value,
// so the steps have the same limit as the values, and a count of their own. The
// length of the key looked at counts with the pointers.
func (y *yamlReader) step(at Position, length int) bool {
	y.merged++
	y.pointers += length
	y.push(mergeKey)
	switch {
	case y.merged > maxValues:
		y.tooMany(at)
	case y.pointers > maxPointers:
		y.tooLong(at)
	}
	y.pop()
	return !y.stopped
}

// target returns what a node stands for.
func target(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}
