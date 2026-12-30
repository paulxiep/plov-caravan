package fate

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/edit"
)

const (
	// mostAtOnePart is how many offers for one part are tried against each other.
	mostAtOnePart = 8
	// maxTrials is how many of the steps of a call the trials may take. So a file that is
	// not too large for the rows is not too large for these either.
	maxTrials = maxWork / 10
)

// inAnyOrder finds the offers that an author cannot follow before or after another one and
// come to the same. It is the net under the other checks, which know why two offers do not
// go together and say so. Here two are tried, in both orders, on what they touch.
//
// Only offers that write in one part can differ so: at one place, or one of them around the
// place of the other. Of two that do, the one that only takes something away stays, and
// otherwise the one of the earlier finding. The other one waits: it is there again at the
// next check, or the part it was about is gone.
func (m *meeting) inAnyOrder() map[ref]reason {
	held := map[ref]reason{}
	places := map[string]bool{}
	m.offers(func(_ ref, o *revision) {
		for _, e := range o.edits {
			places[e.Pointer] = true
		}
	})
	// What is written inside another place that is written goes with the outermost of them.
	outermost := func(pointer string) string {
		outer := pointer
		above(pointer, func(p string) bool {
			if places[p] {
				outer = p
			}
			return false
		})
		return outer
	}
	type touch struct {
		finding                 int
		several, writes, orders bool
	}
	parts, tried := map[string]touch{}, map[string]bool{}
	m.offers(func(r ref, o *revision) {
		writes := !takesAway(o)
		for _, e := range o.edits {
			part := outermost(e.Pointer)
			t, there := parts[part]
			if !there {
				t.finding = r.finding
			}
			t.several = t.several || t.finding != r.finding
			t.writes = t.writes || writes           // two that only take away come to one thing
			t.orders = t.orders || !m.addsToUses(e) // what is added to "uses" adds up
			if parts[part] = t; t.several && t.writes && t.orders {
				tried[part] = true
			}
		}
	})
	if len(tried) == 0 {
		return held
	}
	among := map[string][]turn{}
	m.offers(func(r ref, o *revision) {
		for _, e := range o.edits {
			part := outermost(e.Pointer)
			if !tried[part] {
				continue
			}
			turns := among[part]
			if n := len(turns); n == 0 || turns[n-1].ref != r {
				turns = append(turns, turn{ref: r, takes: takesAway(o)})
			}
			last := &turns[len(turns)-1]
			last.edits = append(last.edits, e)
			among[part] = turns
		}
	})
	share := maxTrials
	for _, part := range sortedKeys(tried) {
		if !m.f.work.take(1 + len(among[part])) {
			return held
		}
		m.settle(part, among[part], held, &share)
	}
	return held
}

// addsToUses says whether an edit adds to the list of what an entry uses. One that writes
// the list does so where there is none, and takes the place of anything else.
func (m *meeting) addsToUses(e edit.Edit) bool {
	if e.Action == edit.Remove || !usesOf(e.Pointer) {
		return false
	}
	_, there := m.f.placeAt(e.Pointer)
	return e.Action == edit.Add || !there
}

func takesAway(o *revision) bool {
	return !slices.ContainsFunc(o.edits, func(e edit.Edit) bool { return e.Action != edit.Remove })
}

// turn is what one offer does in one part of the file.
type turn struct {
	ref   ref
	takes bool // the offer only takes away
	edits []edit.Edit
	// size is how much its edits write and look at.
	size int
}

// settle withholds of the offers for one part those that depend on another one. share is
// what is left to the trials. A part that would take more is treated as one with too many
// offers: one of them stays, and nothing is tried.
func (m *meeting) settle(part string, turns []turn, held map[ref]reason, share *int) {
	t := trial{f: m.f, part: part}
	many := len(turns) > mostAtOnePart
	if !many {
		cost := 0
		for i := range turns {
			for k, e := range turns[i].edits {
				if e.Choose {
					e = e.With("")
				}
				e.Value = m.f.thawed(e.Value)
				turns[i].edits[k] = e
				turns[i].size += workOfValue + sizeOf(e.Value)
			}
			cost += turns[i].size
		}
		cost *= 2 * workOfValue * (len(turns) - 1) // two orders with each of the others
		if cost > *share {
			many = true
		} else if *share -= cost; !m.f.work.take(cost + t.look(turns)) {
			return
		}
	}

	var stay, write []*turn
	for i := range turns {
		if turns[i].takes {
			stay = append(stay, &turns[i])
		} else {
			write = append(write, &turns[i])
		}
	}
	for _, one := range write {
		first := slices.IndexFunc(stay, func(other *turn) bool {
			return one.ref.finding != other.ref.finding && (many || !t.commute(one, other))
		})
		if first >= 0 {
			held[one.ref] = reason{kind: needsTurn}
			m.before[one.ref] = stay[first].ref
		} else if !many || len(stay) == 0 || stay[0].ref.finding == one.ref.finding {
			stay = append(stay, one)
		}
	}
}

// trial follows offers in a copy of one part of a file. The copy holds what the edits
// touch and no more, so a trial costs what its offers write, however large the part is.
//
// In the copy a list is a map of its items by their numbers, so that an item that goes
// leaves the numbers of the others, which are those of the report. What is added has keys
// of its own.
type trial struct {
	f    *file
	part string
	// has counts the items of each list that is added to, by the pointer of the list and by
	// how an item is written.
	has map[string]map[string]int
}

// The keys of a copy that no key of a file is.
const (
	asBefore = "\x00rest" // what else the file has there is as it was
	isList   = "\x00list"
	added    = "\x00+"
)

// look counts the items of the lists that some turn adds to, once for all trials, and
// returns what that costs.
func (t *trial) look(turns []turn) int {
	cost := 0
	t.has = map[string]map[string]int{}
	for _, one := range turns {
		for _, e := range one.edits {
			if t.has[e.Pointer] != nil || e.Action != edit.Add {
				continue
			}
			p, _ := t.f.placeAt(e.Pointer)
			t.has[e.Pointer] = map[string]int{}
			for _, item := range listOf(p.value) {
				t.has[e.Pointer][asWritten(item)]++
			}
			cost += sizeOf(p.value)
		}
	}
	return cost
}

func usesOf(pointer string) bool { return matches("/entries/*/uses", pointer) }

func asWritten(item any) string {
	if text, ok := item.(string); ok {
		return "text " + text
	}
	return fmt.Sprintf("%#v", item)
}

// commute says whether two offers can be followed one after the other in both orders, and
// leave the same. It says no as well where the copy does not show it.
func (t *trial) commute(a, b *turn) bool {
	if !shows(a, b) || !shows(b, a) {
		return false
	}
	ab, first := t.inTurn(a, b)
	ba, second := t.inTurn(b, a)
	return first && second && reflect.DeepEqual(ab, ba)
}

// shows says whether a copy can stand for the file when one offer comes before another. It
// cannot where one writes a whole that the other has a part of: the numbers and the keys of
// the part are those of the report, and what is there then is another list or no map. For a
// list that is added to that is so where a part of it is written. And it holds the items of
// "uses" as a set, so it does not show one that is written twice.
func shows(one, other *turn) bool {
	writes := map[string]edit.Action{}
	for _, e := range one.edits {
		if e.Action != edit.Remove {
			writes[e.Pointer] = e.Action
		}
		if items := listOf(e.Value); usesOf(e.Pointer) && len(items) > 1 {
			seen := map[string]bool{}
			for _, item := range items {
				seen[asWritten(item)] = true
			}
			if len(seen) < len(items) {
				return false
			}
		}
	}
	return !slices.ContainsFunc(other.edits, func(e edit.Edit) bool {
		_, part := above(e.Pointer, func(p string) bool {
			action, is := writes[p]
			return is && (action == edit.Set || e.Action != edit.Remove)
		})
		return part
	})
}

// inTurn makes the edits of two offers in a new copy, each as an author reads it in the
// report. It says whether there was something left to do for each.
func (t *trial) inTurn(offers ...*turn) (map[string]any, bool) {
	box := map[string]any{}
	for _, o := range offers {
		for _, e := range o.edits {
			t.show(box, e.Pointer)
		}
	}
	gone := map[string]int{} // of the items that are counted, those taken out
	for _, o := range offers {
		for _, e := range o.edits {
			if !t.make(box, e, gone) {
				if o.takes {
					continue // it is done
				}
				return nil, false
			}
		}
	}
	return box, true
}

// tokens are the keys that lead from the copy to a place of the file.
func (t *trial) tokens(pointer string) []string {
	return append([]string{"part"}, strings.Split(pointer[len(t.part):], "/")[1:]...)
}

// show puts in the copy what the file has on the way to a place.
func (t *trial) show(box map[string]any, pointer string) {
	holder := t.part
	in, there := t.f.placeAt(holder)
	value := in.value
	for i, token := range t.tokens(pointer) {
		if i > 0 {
			value, there = memberOf(value, unescape.Replace(token))
		}
		if !there {
			return
		}
		if _, known := box[token]; !known {
			switch value.(type) {
			case map[string]any:
				box[token] = map[string]any{asBefore: true}
			case []any:
				box[token] = map[string]any{asBefore: true, isList: true}
			default:
				box[token] = value
			}
		}
		if box = mapOf(box[token]); box == nil {
			return
		}
	}
}

// make does one edit in the copy, and says whether it could be done.
func (t *trial) make(box map[string]any, e edit.Edit, gone map[string]int) bool {
	tokens := t.tokens(e.Pointer)
	last := tokens[len(tokens)-1]
	for _, token := range tokens[:len(tokens)-1] {
		if box = mapOf(box[token]); box == nil {
			return false
		}
	}
	now, there := box[last]
	list, _ := split(e.Pointer)
	switch {
	case e.Action == edit.Remove:
		if there && t.has[list] != nil {
			p, _ := t.f.placeAt(e.Pointer)
			gone[list+"\n"+asWritten(p.value)]++
		}
		delete(box, last)
		return there
	case e.Action == edit.Add:
		return t.add(mapOf(now), e.Pointer, []any{e.Value}, gone)
	case !there && box[isList] != nil:
		return false // the item is taken out
	}
	if items, isWhole := e.Value.([]any); isWhole && usesOf(e.Pointer) && mapOf(now)[isList] != nil {
		if _, before := t.f.placeAt(e.Pointer); !before {
			return t.add(mapOf(now), e.Pointer, items, gone) // another offer has begun the list
		}
	}
	box[last] = spread(e.Pointer, e.Value)
	return true
}

// add puts items into a list of the copy, of "uses" those that it lacks.
func (t *trial) add(list map[string]any, pointer string, items []any, gone map[string]int) bool {
	if list[isList] == nil {
		return false
	}
	isSet := usesOf(pointer)
	for _, item := range items {
		text := asWritten(item)
		if isSet && (list[added+text] != nil || list[asBefore] != nil && t.has[pointer][text] > gone[pointer+"\n"+text]) {
			continue
		}
		key := added + text
		if !isSet {
			count, _ := list[added].(int)
			list[added], key = count+1, added+decimal(count)
		}
		list[key] = spread(pointer+at("0"), item)
	}
	return true
}

// spread returns a value as the copy holds it. The items of "uses" are a set: their order
// has no meaning, since nothing reads it, and the rules refuse a repeated item.
func spread(pointer string, value any) any {
	switch value := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, member := range value {
			out[escape.Replace(key)] = spread(pointer+at(key), member)
		}
		return out
	case []any:
		out := map[string]any{isList: true}
		isSet := usesOf(pointer)
		for i, item := range value {
			key := decimal(i)
			if isSet {
				key = added + asWritten(item)
			}
			out[key] = spread(pointer+at(decimal(i)), item)
		}
		return out
	}
	return value
}
