package structure

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// advice is what a rule has to say of the way out of a problem where a hint may
// tell an edit. The words only describe what the place takes, if with an example.
// An edit an author could make as it is written goes in offers, never in the words,
// so that choose can put it to the schema before the author sees it.
type advice struct {
	words  string
	offers []offer // in the order of preference
}

func words(s string) advice { return advice{words: s} }

// offer is one or more ways out that serve alike. Each is tried on its own, and
// the hint tells those that the schema accepts.
type offer struct {
	ways []proposal
	// why stands after them, behind a colon. It states facts and tells the author
	// to do nothing, since nothing in it is tried.
	why string
	// listed says that the ways are the values the schema lists for the place. One
	// of them that is refused is right with another change, which the hint says.
	listed bool
}

func propose(ways ...proposal) offer { return offer{ways: ways} }

// proposal is one change to the value at the place of a finding, or to its key.
// It has no words of its own: fault.phrase makes them out of the change, so that
// a hint cannot tell of an edit that was not tried.
type proposal struct {
	action action
	value  any      // for setValue and addKey
	key    string   // for renameKey, addKey and moveKey, the key to write
	keys   []string // for splitItem, the keys to part
	guess  bool     // whether to ask if it is what the author meant
	// echoes says that what to write is made out of what is written now. Where that is
	// not shown, the hint tells the change without it, or not at all.
	echoes bool
	// instead is the hint where a renamed key fits its object and what it holds
	// does not. It says which name was likely meant, and not that the name is all
	// there is to change. Without it, such a proposal is refused.
	instead string
}

type action int

const (
	setValue  action = iota + 1
	addKey           // to the map at the place
	renameKey        // here and below, the place is that of the key
	removeKey
	moveKey   // out of an item of a list, into an item of its own
	splitItem // an item into one for each of its keys; the place is the item
)

// write proposes a value as it is.
func write(v any) proposal { return proposal{action: setValue, value: v} }

// rewrite proposes a value made out of the one that is there.
func rewrite(v any) proposal { return proposal{action: setValue, value: v, echoes: true} }

// shown writes a new value or key as a hint gives it. It fails when a hint cannot
// give it whole: when it is too long, since an author cannot write what is cut, or
// when it has a character with no spelling that both JSON and YAML read.
func shown(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		_, cut := clip(v)
		_, readable := spell(v)
		return quote(v), !cut && readable
	case []any:
		var items []string
		whole := true
		for _, item := range v {
			s, ok := shown(item)
			whole = whole && ok
			items = append(items, s)
		}
		return "[" + strings.Join(items, ", ") + "]", whole
	case map[string]any:
		return "{}", len(v) == 0
	}
	_, cut := clip(plain(v))
	return plain(v), !cut
}

// mute says whether a proposal repeats what may not be shown.
func (f fault) mute(p proposal) bool {
	if !p.echoes {
		return false
	}
	if p.action == setValue {
		return !f.valueShown()
	}
	_, ok := f.shows.key(f.place)
	return !ok
}

// phraseMute puts a change in words that do not repeat the text it is made out of, or
// returns "" where the change is in the text itself.
func (f fault) phraseMute(p proposal) string {
	_, wasText := f.value.(string)
	switch _, isText := p.value.(string); {
	case p.action != setValue || wasText && isText:
		return ""
	case isText:
		return "put it in quotes"
	case wasText && isScalar(p.value):
		return "write it without the quotes"
	}
	return "write it as the one item of a list"
}

// tellable says whether a hint can give what a proposal has the author write.
func (p proposal) tellable() bool {
	if _, ok := p.wrapsMap(); ok {
		return true
	}
	_, value := shown(p.value)
	_, key := shown(p.key)
	return value && key
}

// wrapsMap says whether the new value is a list of one map that is not empty,
// which a hint describes since it cannot repeat it.
func (p proposal) wrapsMap() (map[string]any, bool) {
	items, _ := p.value.([]any)
	if len(items) != 1 {
		return nil, false
	}
	m, ok := items[0].(map[string]any)
	return m, ok
}

// values returns the new values of proposals that differ in nothing else, as a
// choice.
func values(ways []proposal) (string, bool) {
	var out []string
	for _, p := range ways {
		if p.action != ways[0].action || p.action != setValue && p.action != addKey || p.key != ways[0].key {
			return "", false
		}
		s, _ := shown(p.value)
		out = append(out, s)
	}
	return join(out, "or"), true
}

// phrase puts proposals in words, as edits of the text at the finding's place.
func (f fault) phrase(ways []proposal) string {
	if choice, ok := values(ways); ok && len(ways) > 1 {
		if ways[0].action == addKey {
			return "add " + quote(ways[0].key) + ": " + choice
		}
		return "write " + choice
	}
	var out []string
	for _, p := range ways {
		out = append(out, f.phraseOne(p))
	}
	return strings.Join(out, ", or ")
}

func (f fault) phraseOne(p proposal) string {
	if f.mute(p) {
		return f.phraseMute(p)
	}
	value, _ := shown(p.value)
	switch p.action {
	case addKey:
		return "add " + quote(p.key) + ": " + value
	case renameKey:
		if p.guess {
			return "did you mean " + quote(p.key) + "?"
		}
		return "write " + quote(p.key)
	case removeKey:
		if holder, _ := valueAt(f.root, f.place[:len(f.place)-1]).(map[string]any); len(holder) == 1 {
			// With nothing written in its place, a map would hold no value at all.
			return "remove it and leave an empty map, {}"
		}
		return "remove it"
	case moveKey:
		return "give it an item of its own in the list" + f.renamed(p)
	case splitItem:
		return "give each of them an item of its own in the list"
	}
	if p.guess {
		return "did you mean " + value + "?"
	}
	switch v := p.value.(type) {
	case map[string]any:
		return "write " + value + " to leave it empty"
	case []any:
		if _, ok := p.wrapsMap(); ok {
			return "write it as the one item of a list"
		}
		return "write it as a list: " + value
	case string:
		if _, wasText := f.value.(string); !wasText && f.value != nil && plain(f.value) == v {
			return "put it in quotes: " + value
		}
	default:
		if f.value == plain(v) {
			return "write " + value + " without the quotes"
		}
	}
	return "write " + value
}

// renamed says under which key a moved one is to stand, where that is another.
func (f fault) renamed(p proposal) string {
	if p.key == f.place[len(f.place)-1] {
		return ""
	}
	return ", as " + quote(p.key)
}

// choose returns the hint for a finding, and what it proposes: the ways out that
// it tells, each of them accepted. It is the only way for a proposal to become a
// hint. It takes the first offer with a proposal that the schema accepts, and
// tells no other proposal of that offer.
func (f fault) choose(a advice) (string, []proposal) {
	for _, o := range a.offers {
		var made, not []proposal
		instead := ""
		for _, p := range o.ways {
			if f.mute(p) {
				if f.phraseMute(p) == "" {
					continue
				}
			} else if !p.tellable() {
				continue
			}
			switch f.try(p) {
			case accepted:
				made = append(made, p)
			case hidden:
				instead = cmp.Or(instead, p.instead)
			case refused:
				not = append(not, p)
			}
		}
		if len(made) > 0 {
			hint := f.phrase(made)
			if why := cmp.Or(o.why, needMore(o, not)); why != "" {
				hint += ": " + why
			}
			return hint, made
		}
		if instead != "" {
			return instead, nil
		}
	}
	return a.words, nil
}

// needMore says of the values left out of an offer why they are not in it. The
// place takes them, so what is refused is the value without another change.
func needMore(o offer, left []proposal) string {
	if !o.listed || len(left) == 0 {
		return ""
	}
	var names []string
	for _, p := range left {
		s, _ := shown(p.value)
		names = append(names, s)
	}
	if len(names) == 1 {
		return names[0] + " needs another change with it"
	}
	return join(names, "and") + " need another change with them"
}

// namesIn returns the names of all members a schema states by name.
func namesIn(doc any) []string {
	var out []string
	switch v := doc.(type) {
	case map[string]any:
		properties, _ := v["properties"].(map[string]any)
		out = slices.AppendSeq(out, maps.Keys(properties))
		for _, x := range v {
			out = append(out, namesIn(x)...)
		}
	case []any:
		for _, x := range v {
			out = append(out, namesIn(x)...)
		}
	}
	return set(out)
}

// kindsIn returns the names of all members that an alternative of a choice
// requires.
func (s *Schema) kindsIn(doc any) []string {
	var out []string
	switch v := doc.(type) {
	case map[string]any:
		choice, _ := v["oneOf"].([]any)
		for _, b := range choice {
			b, _ := b.(map[string]any)
			required, _ := s.merged(b)["required"].([]any)
			for _, name := range required {
				out = append(out, text(name))
			}
		}
		for _, x := range v {
			out = append(out, s.kindsIn(x)...)
		}
	case []any:
		for _, x := range v {
			out = append(out, s.kindsIn(x)...)
		}
	}
	return set(out)
}

// unquoted returns the whole number or the truth value a text spells.
func unquoted(s string) (any, bool) {
	if s == "true" || s == "false" {
		return s == "true", true
	}
	digits := strings.TrimPrefix(s, "-")
	if digits == "" || strings.Trim(digits, "0123456789") != "" || len(digits) > 1 && digits[0] == '0' {
		return nil, false
	}
	return json.Number(s), true
}
