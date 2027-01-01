package resolve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
)

// choices are values an author could give at a pointer where a fix leaves the choice
// open and lists none. Each is what the words of the fix ask for.
func choices(in Inputs, f Fix, pointer string) []any {
	tokens := strings.Split(pointer, "/")[1:]
	switch tokens[len(tokens)-1] {
	case "interface":
		return []any{"wagons/w.json"}
	case "language":
		return []any{"python", "kotlin"}
	case "schedule":
		return []any{"0 9 * * 1"}
	case "settings", "name":
		// A map gives a name to the detail that the words of the fix put in quotes.
		if _, detail, ok := strings.Cut(f.Choice.What, `"`); ok {
			detail, _, _ = strings.Cut(detail, `"`)
			return []any{map[string]any{detail: "ANOTHER_NAME"}}
		}
		return []any{"ANOTHER_NAME"}
	case "service_name":
		if strings.Contains(f.Choice.What, "no other service") {
			return []any{"another-name"}
		}
		return []any{"another-name", "w", "redis"}
	case "path":
		return directories(in.Source)
	case "port":
		if tokens[0] == "entries" {
			return servicePort(in.Compose, unescape.Replace(tokens[1]))
		}
	}
	if len(tokens) == 4 && tokens[2] == "settings" {
		return []any{"ANOTHER_NAME"}
	}
	return nil
}

// directories returns the paths of all directories of a tree. One that cannot be listed
// is a directory as well.
func directories(source fs.FS) []any {
	var out []any
	if source == nil {
		return nil
	}
	_ = fs.WalkDir(source, ".", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return fs.SkipDir
		case d.IsDir():
			out = append(out, path)
		}
		return nil
	})
	return out
}

// servicePort returns ports for a trigger of an entry, as a definition states them: the
// first that the compose file shows of the entry's service, and one that it does not
// show where a variable, "extends" or an included file leaves open which ports the service has.
func servicePort(file *ComposeFile, entry string) []any {
	if file == nil {
		return nil
	}
	read, _, _ := composefile.Read(file.Name, file.Data)
	if read == nil {
		return nil
	}
	service, _ := read.Service(entry)
	var out []any
	for _, p := range service.Ports() {
		if p.Settled {
			out = append(out, json.Number(fmt.Sprint(p.From)))
			break
		}
	}
	if _, _, open := service.PortsOpen(); open {
		for n := 9000; ; n++ {
			if !service.Shows(n) {
				out = append(out, json.Number(fmt.Sprint(n)))
				break
			}
		}
	}
	return out
}

// tried returns a fix with each value the author could choose, for a definition that is
// checked with some inputs.
func tried(t *testing.T, in Inputs, f Fix) []Fix {
	t.Helper()
	i := slices.IndexFunc(f.Edits, func(e edit.Edit) bool { return e.Choose })
	if i < 0 {
		return []Fix{f}
	}
	var values []any
	for v := range f.Choice.IDs.All() {
		values = append(values, v)
	}
	for v := range f.Choice.Examples.All() {
		values = append(values, v)
	}
	if len(values) == 0 {
		values = choices(in, f, f.Edits[i].Pointer)
	}
	if len(values) == 0 {
		t.Errorf("the test has no value for %s", f.Edits[i].Pointer)
	}
	var out []Fix
	for _, v := range values {
		g := f
		g.Edits = slices.Clone(f.Edits)
		g.Edits[i] = f.Edits[i].With(v)
		out = append(out, g)
	}
	return out
}

func identity(f Finding) string { return fmt.Sprint(f.Code, " ", f.Target, " ", f.Subject) }

// standing is what a finding is about, with the exact place it stands at.
type standing struct {
	identity, pointer string
	onKey             bool
}

func standingOf(f Finding) standing { return standing{identity(f), f.Pointer, f.OnKey} }

// moves returns where the places of a tree are after some edits, and false for a place
// that is taken out. It covers what an edit does to the places it does not write:
//
//   - an item taken out of a list moves each item after it, and all that is inside, one
//     up;
//   - a member taken out, and set at once with the same value under another name of the
//     same map, moves with all that is inside;
//   - what is inside any other member or item that is taken out has no place any more.
//
// A value that is set or added leaves every place as it is. That of a finding inside a
// value that is replaced is then the place of the same name in the new value.
func moves(tree any, edits []edit.Edit) func(pointer string) (string, bool) {
	type move struct {
		list, item string // what is taken out, and the list it is taken from, if it is one
		index      int
		to         string // the new name, or empty
	}
	var all []move
	for i, e := range edits {
		if e.Action == edit.Remove {
			slash := strings.LastIndexByte(e.Pointer, '/')
			parent, removed := valueAt(tree, e.Pointer[:slash]), valueAt(tree, e.Pointer)
			m := move{item: e.Pointer}
			if _, ok := parent.([]any); ok {
				m.list = e.Pointer[:slash]
				m.index, _ = strconv.Atoi(e.Pointer[slash+1:])
			} else if i+1 < len(edits) {
				next := edits[i+1]
				there := strings.LastIndexByte(next.Pointer, '/')
				written, _ := edit.Apply(nil, edit.Edit{Action: edit.Set, Value: next.Value})
				if next.Action == edit.Set && next.Pointer[:max(there, 0)] == e.Pointer[:slash] && reflect.DeepEqual(written, removed) {
					m.to = next.Pointer
				}
			}
			all = append(all, m)
		}
		if i+1 < len(edits) {
			tree, _ = edit.Apply(tree, e)
		}
	}
	return func(pointer string) (string, bool) {
		for _, m := range all {
			inside, ok := strings.CutPrefix(pointer, m.item)
			switch {
			case ok && (inside == "" || inside[0] == '/'):
				if m.to == "" {
					return "", false
				}
				pointer = m.to + inside
			case m.list != "" && strings.HasPrefix(pointer, m.list+"/"):
				index, below, deeper := strings.Cut(pointer[len(m.list)+1:], "/")
				if n, _ := strconv.Atoi(index); n > m.index {
					pointer = item(m.list, n-1)
					if deeper {
						pointer += "/" + below
					}
				}
			}
		}
		return pointer, true
	}
}

// valueAt returns the value at a pointer of a tree, or nil where there is none.
func valueAt(tree any, pointer string) any {
	for _, token := range strings.Split(pointer, "/")[1:] {
		switch held := tree.(type) {
		case map[string]any:
			tree = held[unescape.Replace(token)]
		case []any:
			n, err := strconv.Atoi(token)
			if err != nil || n < 0 || n >= len(held) {
				return nil
			}
			tree = held[n]
		default:
			return nil
		}
	}
	return tree
}

// unescape reads a token of a pointer.
var unescape = strings.NewReplacer("~1", "/", "~0", "~")

// idWritten returns the id that a fix writes: the new name of a member, or an id that the
// author chooses from those there are. It is empty where the fix writes anything else. A
// placement is no id, though an entry can have the same word as its id.
func idWritten(f Fix) string {
	switch {
	case len(f.Edits) > 1 && renames(f.Edits[0], f.Edits[1]):
		pointer := f.Edits[1].Pointer
		return unescape.Replace(pointer[strings.LastIndexByte(pointer, '/')+1:])
	case f.Choice.IDs.Len() > 0:
		return textWritten(f)
	}
	return ""
}

// textWritten returns the text that the first edit of a fix sets, or nothing.
func textWritten(f Fix) string {
	if len(f.Edits) == 0 || f.Edits[0].Action != edit.Set {
		return ""
	}
	text, _ := f.Edits[0].Value.(string)
	return text
}

// renames says whether two edits take a member out of a map of a target, and set another
// one in that map.
func renames(first, second edit.Edit) bool {
	from, to := strings.Split(first.Pointer, "/"), strings.Split(second.Pointer, "/")
	return first.Action == edit.Remove && second.Action == edit.Set && len(from) == 5 && len(to) == 5 && from[1] == "targets" &&
		slices.Contains([]string{"entries", "seams", "composition"}, from[3]) && slices.Equal(from[:4], to[:4]) && from[4] != to[4]
}

// noFixMakes begins what a fix with an edit too many is refused with. The pointer of the
// edit follows.
const noFixMakes = "the fix has an edit that no fix makes: "

// shapeOf checks that the edits are those that a fix consists of, as Fix.Edits says: one
// that takes a part out, one that sets a value, or the two that give a member of a map
// another name, which no other member has, and leave its value as it was.
func shapeOf(tree any, edits []edit.Edit) error {
	if len(edits) == 0 {
		return errors.New("the fix has no edit")
	}
	if action := edits[0].Action; action != edit.Remove && action != edit.Set {
		return errors.New(noFixMakes + edits[0].Pointer)
	}
	rest := edits[1:]
	if len(rest) > 0 && renames(edits[0], rest[0]) {
		slash := strings.LastIndexByte(edits[0].Pointer, '/')
		members, _ := valueAt(tree, edits[0].Pointer[:slash]).(map[string]any)
		was, there := members[unescape.Replace(edits[0].Pointer[slash+1:])]
		_, taken := members[unescape.Replace(rest[0].Pointer[slash+1:])]
		value, _ := edit.Apply(nil, edit.Edit{Action: edit.Set, Value: rest[0].Value})
		if there && !taken && reflect.DeepEqual(was, value) {
			rest = rest[1:]
		}
	}
	if len(rest) > 0 {
		return errors.New(noFixMakes + rest[0].Pointer)
	}
	return nil
}

// change is what a definition says before a fix and after it.
type change struct{ before, after *Facts }

// relates says whether the wagon that a new finding is about is one that a relation picks
// out. What the fix takes away is read before it, and what it makes true after it. Where
// a relation is about the difference, both are read: a wagon that stood as it does now
// has nothing new from the fix.
func (c change) relates(relation LeadID, about Finding, f Fix, g Finding) bool {
	own, wagon := about.Subject.ID, g.Subject.ID
	earlier := func(holds func(id string) bool) bool {
		for id := range c.after.Wagons() {
			if id < wagon && holds(id) {
				return true
			}
		}
		return false
	}
	switch relation {
	case CalledID:
		was, _ := c.before.Wagon(wagon)
		needed, known := was.NeedsInterface.Get()
		is, _ := c.after.Wagon(wagon)
		callers, _ := is.Callers.Get()
		entry, _ := c.after.Entry(own)
		return known && !needed && entry.withoutSDK() && slices.Contains(callers.ids, own)
	case DividedID:
		return within(c.before, wagon) && divides(c.after, own, wagon)
	case JoinedID:
		return divides(c.before, own, wagon) && within(c.after, wagon)
	case JoinedNameID:
		return earlier(func(id string) bool {
			return c.relates(JoinedID, about, f, aboutWagon(id)) && serves(c.after, g.Target, id) && sameName(c.after, id, wagon)
		})
	case DividedNameID:
		return earlier(func(id string) bool {
			return c.relates(DividedID, about, f, aboutWagon(id)) && serves(c.before, g.Target, id) && sameName(c.before, id, wagon)
		})
	case DividedProviderID:
		return earlier(func(id string) bool {
			one, _ := c.before.Wagon(id)
			other, _ := c.before.Wagon(wagon)
			return c.relates(DividedID, about, f, aboutWagon(id)) && serves(c.before, g.Target, id) &&
				one.Provider.known && other.Provider.known && one.Provider.value == other.Provider.value
		})
	case WrittenNameID:
		is, _ := c.after.Wagon(wagon)
		name, known := is.ServiceName.Get()
		return known && name == textWritten(f) && own < wagon && serves(c.after, g.Target, own)
	case ChangedID:
		name, _ := strings.CutPrefix(g.Subject.Part, "setting ")
		return !slices.Equal(deliveredTo(c.before, g, name), deliveredTo(c.after, g, name))
	case AlikeID:
		one, other := suffixOf, localBucket
		if g.Subject.Kind == OfResource {
			one = other
		}
		return wagon != own && one(wagon) == one(own) || slices.ContainsFunc(slices.Concat(c.after.wagonIDs, c.after.resourceIDs), func(id string) bool {
			return id < wagon && one(id) == one(wagon) && (id == own || id == idWritten(f) || wagon == own || wagon == idWritten(f))
		})
	}
	return false
}

// deliveredTo returns what the unit that a finding is about gets on its target under a
// name.
func deliveredTo(f *Facts, about Finding, name string) []delivered {
	t, ok := f.Target(about.Target)
	if !ok {
		return nil
	}
	var out []delivered
	for _, u := range planOf(t, &work{left: maxWork}).units {
		if u.about("").Kind != about.Subject.Kind || u.about("").ID != about.Subject.ID {
			continue
		}
		for _, s := range u.Settings {
			if s.Name == name {
				out = append(out, s.of)
			}
		}
	}
	return out
}

func aboutWagon(id string) Finding { return Finding{Subject: Subject{Kind: OfWagon, ID: id}} }

// within says whether all callers of a wagon are known to have its provider's code.
func within(f *Facts, wagon string) bool {
	w, _ := f.Wagon(wagon)
	relation, _ := w.Relation.Get()
	return relation == Within
}

// divides says whether a wagon is called from outside its provider's code, with an entry
// as its provider or as one of the callers outside.
func divides(f *Facts, entry, wagon string) bool {
	w, _ := f.Wagon(wagon)
	relation, _ := w.Relation.Get()
	return relation == Across && (w.Provider.value == entry || slices.Contains(slices.Collect(f.OutsideCallers(wagon)), entry))
}

// serves says whether a target has something of its own that serves a wagon.
func serves(f *Facts, target, wagon string) bool {
	t, ok := f.Target(target)
	if !ok {
		return false
	}
	serving, _ := t.Serving(wagon).Get()
	return serving.Side == DerivedSide
}

// sameName says whether the services of two wagons have one name.
func sameName(f *Facts, one, other string) bool {
	a, _ := f.Wagon(one)
	b, _ := f.Wagon(other)
	return a.ServiceName.known && b.ServiceName.known && a.ServiceName.value == b.ServiceName.value
}

// announces says whether a lead of a fix for one finding is of another finding: of its
// code, its subject and its target. The facts are those from before the fix and after it.
func (l Lead) announces(about Finding, f Fix, g Finding, facts change) bool {
	if l.Target == WrittenTarget {
		return g.Target != "" && g.Target == idWritten(f)
	}
	if l.Code != g.Code || l.Kind != "" && l.Kind != g.Subject.Kind {
		return false
	}
	part := l.Part
	switch {
	case part == "":
		part = about.Subject.Part
	case l.ID == ChangedID && strings.HasPrefix(g.Subject.Part, part):
		part = g.Subject.Part
	case strings.HasSuffix(part, " "):
		part += idWritten(f)
	}
	var id bool
	switch l.ID {
	case SameID:
		id = g.Subject.ID == about.Subject.ID
	case WrittenID:
		id = g.Subject.ID == idWritten(f)
	case TargetID:
		id = g.Subject.ID == about.Target
	case ReachedID:
		id = g.Subject.ID == idWritten(f) || slices.Contains(f.Reaches.of(l.Kind).items, g.Subject.ID)
	default:
		id = facts.relates(l.ID, about, f, g)
	}
	if part != g.Subject.Part || !id || g.Subject.ID == "" {
		return false
	}
	switch l.Target {
	case NoTarget:
		return g.Target == ""
	case SameTarget:
		return g.Target != "" && g.Target == about.Target
	case AnyTarget:
		return g.Target != ""
	}
	return false
}

// start is a definition whose fixes are followed, with what a call found in it.
type start struct {
	d        *definition.Definition
	tree     any
	in       Inputs
	selected Selection
	facts    *Facts
	found    []Finding
}

func startOf(t *testing.T, text string, in Inputs) start {
	t.Helper()
	return startWith(t, text, in, EveryTarget())
}

func startWith(t *testing.T, text string, in Inputs, selected Selection) start {
	t.Helper()
	d := loaded(t, text)
	r := Check(d, in, selected)
	return start{d, treeOf(d), in, selected, r.Facts, r.Findings}
}

// after counts findings by where they stand once some edits are made. The findings of
// the compose file stand in that file, which no edit of a definition changes.
func after(found []Finding, moved func(string) (string, bool)) map[standing]int {
	out := map[standing]int{}
	for _, f := range found {
		at, stays := standingOf(f), true
		if f.Subject.Kind != OfCompose {
			at.pointer, stays = moved(f.Pointer)
		}
		if stays {
			out[at]++
		}
	}
	return out
}

// changedPart returns the pointer of the one part in which two trees differ, and fails
// where they differ in more. It walks down from the root for as long as exactly one member
// of two maps differs, or exactly one item of two lists of one length. The walk ends at
//
//   - a member that was not there and is now;
//   - a member that is gone;
//   - a member that has another name in the same map, with an equal value. The part is
//     then the new name;
//   - a value in place of another, where the two are not both maps or both lists;
//   - a list from which items were taken out, with the others as they were.
//
// Maps that differ in more members, and lists that differ in any other way, are more than
// one part.
func changedPart(before, after any) (string, error) {
	pointer := ""
	for {
		var changed []string // the places in which the two values differ
		switch was := before.(type) {
		case map[string]any:
			is, ok := after.(map[string]any)
			if !ok {
				return pointer, nil
			}
			all := maps.Clone(was)
			maps.Copy(all, is)
			var keys, gone, came []string
			for _, key := range sortedKeys(all) {
				a, had := was[key]
				b, has := is[key]
				if had && has && reflect.DeepEqual(a, b) {
					continue
				}
				keys, changed = append(keys, key), append(changed, pointer+at(key))
				if !has {
					gone = append(gone, key)
				} else if !had {
					came = append(came, key)
				}
			}
			switch {
			case len(keys) == 1 && len(gone)+len(came) == 1:
				return changed[0], nil
			case len(keys) == 1:
				pointer, before, after = changed[0], was[keys[0]], is[keys[0]]
				continue
			case len(keys) == 2 && len(gone) == 1 && len(came) == 1 && reflect.DeepEqual(was[gone[0]], is[came[0]]):
				return pointer + at(came[0]), nil
			}
		case []any:
			is, ok := after.([]any)
			if !ok || len(is) < len(was) && takenFrom(was, is) {
				return pointer, nil
			}
			index := 0
			for i := range max(len(was), len(is)) {
				if i >= len(was) || i >= len(is) || !reflect.DeepEqual(was[i], is[i]) {
					index, changed = i, append(changed, item(pointer, i))
				}
			}
			if len(changed) == 1 && len(was) == len(is) {
				pointer, before, after = changed[0], was[index], is[index]
				continue
			}
		default:
			if !reflect.DeepEqual(before, after) {
				return pointer, nil
			}
		}
		if len(changed) == 0 {
			return "", errors.New("the fix changes nothing")
		}
		return "", errors.New("the fix changes more than one part: " + strings.Join(changed, ", "))
	}
}

// takenFrom says whether a list has only items of another one, in the same order.
func takenFrom(list, some []any) bool {
	for _, one := range list {
		if len(some) > 0 && reflect.DeepEqual(one, some[0]) {
			some = some[1:]
		}
	}
	return len(some) == 0
}

// follow checks that a fix consists of what a fix can, that it changes one part, and then
// what it leads to. A lead speaks of what the one write of the fix can do. With another
// change beside it, that change could make what a lead describes on some other thing.
func (s start) follow(t *testing.T, about Finding, f Fix, seen *leadsSeen) error {
	t.Helper()
	if err := shapeOf(s.tree, f.Edits); err != nil {
		return err
	}
	// An edit that cannot be made is refused below.
	if tree, fault := edit.Apply(s.tree, f.Edits...); fault == nil {
		if _, err := changedPart(s.tree, tree); err != nil {
			return err
		}
	}
	return s.followAnyEdits(t, about, f, seen)
}

// followAnyEdits is follow for a fix with any edits, whatever they change. It is only for
// the tests about leads, which bring about with one more edit what a lead leaves out.
//
// It makes the fix in a definition, and checks the result from its structure on, with
// the same targets selected. The finding must be gone from its place, and each new one
// announced for its subject and its target. A finding is new where none about the same
// thing stood at the place before. One that is there because the fix selects a target
// must be one that the target had. Those that are announced are counted in seen, unless
// it is nil.
func (s start) followAnyEdits(t *testing.T, about Finding, f Fix, seen *leadsSeen) error {
	t.Helper()
	tree, fault := edit.Apply(s.tree, f.Edits...)
	if fault != nil {
		return fmt.Errorf("it cannot be made: %+v", *fault)
	}
	next, refused := load.Definition("caravan.yaml", asJSON(t, tree))
	if next.Definition == nil {
		return fmt.Errorf("the schema refuses the result: %s", refused.Text())
	}
	if !slices.ContainsFunc(s.found, func(g Finding) bool { return standingOf(g) == standingOf(about) }) {
		return errors.New("the finding was not there before")
	}
	moved := moves(s.tree, f.Edits)
	before := after(s.found, moved)
	own := standingOf(about)
	own.pointer, _ = moved(about.Pointer)
	r := Check(next.Definition, s.in, s.selected)
	found, facts := r.Findings, change{s.facts, r.Facts}
	now := map[standing]int{}
	for _, g := range found {
		now[standingOf(g)]++
	}
	var shown map[standing]int // what the target that the fix selects had before
	for _, g := range found {
		at := standingOf(g)
		if at == own && now[at] >= before[at] {
			return fmt.Errorf("the finding is still there: %s", g.Diagnostic.Text())
		}
		if now[at] <= before[at] {
			continue
		}
		i := slices.IndexFunc(f.Leads.items, func(l Lead) bool { return l.announces(about, f, g, facts) })
		if i >= 0 && f.Leads.At(i).Target == WrittenTarget {
			if shown == nil {
				shown = after(Check(s.d, s.in, OneTarget(g.Target)).Findings, moved)
			}
			if now[at] > shown[at] {
				i = -1
			}
		}
		if i < 0 {
			return fmt.Errorf("it leads to what it does not announce, about %v on the target %q at %s: %s", g.Subject, g.Target, g.Pointer, g.Diagnostic.Text())
		}
		seen.count(about, f, i, g)
	}
	// A fix that selects a target changes what such a call checks, and nothing about the
	// targets it does not select. So with every target checked, a new finding must be
	// one that another lead announces.
	if selects(f) && !s.selected.every {
		first, last := Check(s.d, s.in, EveryTarget()), Check(next.Definition, s.in, EveryTarget())
		was, all := after(first.Findings, moved), last.Findings
		facts := change{first.Facts, last.Facts}
		stands := map[standing]int{}
		for _, g := range all {
			stands[standingOf(g)]++
		}
		for _, g := range all {
			at := standingOf(g)
			if stands[at] > was[at] && !slices.ContainsFunc(f.Leads.items, func(l Lead) bool { return l.Target != WrittenTarget && l.announces(about, f, g, facts) }) {
				return fmt.Errorf("with every target checked, it leads to what it does not announce, about %v on the target %q at %s: %s", g.Subject, g.Target, g.Pointer, g.Diagnostic.Text())
			}
		}
	}
	return nil
}

func follow(t *testing.T, text string, in Inputs, about Finding, f Fix) error {
	t.Helper()
	return startOf(t, text, in).follow(t, about, f, nil)
}

// selects says whether a fix changes which target a call checks that names none. Such a
// call checks the default target, or the only one there is.
func selects(f Fix) bool {
	return slices.ContainsFunc(f.Edits, func(e edit.Edit) bool {
		return e.Pointer == "/default_target" || e.Pointer == "/targets" ||
			strings.HasPrefix(e.Pointer, "/targets/") && strings.Count(e.Pointer, "/") == 2
	})
}

// followAll makes each fix of what a call finds, with each value an author could choose.
// One that changes what a call selects says so in its leads.
func followAll(t *testing.T, from start, only func(Fix) bool, leads *leadsSeen, done func(Finding, Fix, error)) {
	t.Helper()
	for _, f := range from.found {
		for _, fix := range f.Fixes {
			if !only(fix) {
				continue
			}
			for _, one := range tried(t, from.in, fix) {
				err := from.follow(t, f, one, leads)
				says := slices.ContainsFunc(fix.Leads.items, func(l Lead) bool { return l.Target == WrittenTarget })
				if err == nil && says != selects(one) {
					err = fmt.Errorf("it selects a target: %t, and says so: %t", !says, says)
				}
				done(f, one, err)
			}
		}
	}
}

func anyFix(Fix) bool { return true }

// leadsSeen counts the leads that came true.
type leadsSeen struct {
	mu   sync.Mutex
	seen map[*Lead]*leadSeen
}

// leadSeen is how often a lead came true, and how often it did for a thing that only
// ReachedID allows and on a target that only AnyTarget allows. A relation picks out no thing
// that a narrower id allows.
type leadSeen struct{ times, things, targets int }

func (s *leadsSeen) count(about Finding, f Fix, i int, g Finding) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[*Lead]*leadSeen{}
	}
	one := s.seen[&f.Leads.items[i]]
	if one == nil {
		one = &leadSeen{}
		s.seen[&f.Leads.items[i]] = one
	}
	one.times++
	if g.Subject.ID != about.Subject.ID && g.Subject.ID != idWritten(f) {
		one.things++
	}
	if g.Target != about.Target {
		one.targets++
	}
}

// report returns the leads that came true, with how often, and those that did not. One
// that is wider than what was seen of it did not.
func (s *leadsSeen) report() (seen, unseen []string) {
	tables := reflect.ValueOf(leadsOf)
	declared := map[*Lead]bool{}
	for i := range tables.NumField() {
		table := tables.Field(i).Interface().([]Lead)
		for j := range table {
			l := &table[j]
			declared[l] = true
			name := fmt.Sprintf("%s: %s about %s %q", tables.Type().Field(i).Name, l.Code, l.Kind, l.Part)
			if l.Target == WrittenTarget {
				name = tables.Type().Field(i).Name + ": what the target has that is selected"
			}
			one := s.seen[l]
			switch {
			case one == nil:
				unseen = append(unseen, name)
				continue
			case l.ID == ReachedID && one.things == 0:
				unseen = append(unseen, name+" of another id")
			case l.Target == AnyTarget && one.targets == 0:
				unseen = append(unseen, name+" on another target")
			}
			seen = append(seen, fmt.Sprintf("%s: %d", name, one.times))
		}
	}
	for l := range s.seen {
		if !declared[l] {
			unseen = append(unseen, fmt.Sprintf("a lead of no table: %+v", *l))
		}
	}
	return seen, unseen
}

// Each fix of every case mends what it is for, and leads to nothing that it does not
// announce, for a call that checks every target and for one that names none. Each lead of
// every kind of fix comes true in one of the cases.
func TestEveryFixWorks(t *testing.T) {
	cases := slices.Concat(allCases(t), corpusCases(t), leadCases)
	made, total := map[string]int{}, 0
	var leads leadsSeen
	for _, c := range cases {
		for _, selected := range []Selection{EveryTarget(), OneTarget("")} {
			followAll(t, startWith(t, c.text, c.inputs(), selected), anyFix, &leads, func(f Finding, one Fix, err error) {
				total++
				made[f.Code.String()]++
				if err != nil {
					t.Errorf("%s, %+v: %s\nthe fix %+v: %v", c.name, selected, f.Diagnostic.Text(), one.Edits, err)
				}
			})
		}
	}
	t.Logf("%d fixes made, by code: %v", total, made)
	if len(made) < 20 {
		t.Errorf("fixes of only %d codes were made", len(made))
	}
	seen, unseen := leads.report()
	t.Logf("%d leads came true:\n%s", len(seen), strings.Join(seen, "\n"))
	for _, one := range unseen {
		t.Errorf("no case shows the lead %s", one)
	}
}

// The test above fails for a fix that mends nothing, and for one that leads to a
// finding it keeps quiet about.
func TestFollowFails(t *testing.T) {
	text := head + "entries: {a: {path: a}, b: {path: b}}\nseams: {W: {provider: x}}\n" + local
	d := loaded(t, text)
	in := Inputs{Compose: composeFor(d)}
	r := Check(d, in, EveryTarget())
	if len(r.Findings) != 1 || len(r.Findings[0].Fixes) != 1 {
		t.Fatalf("got %s", r.Diagnostics.Text())
	}
	about, fix := r.Findings[0], tried(t, in, r.Findings[0].Fixes[0])[0]
	if err := follow(t, text, in, about, fix); err != nil {
		t.Errorf("the control: %v", err)
	}
	quiet := fix
	quiet.Leads = List[Lead]{}
	if err := follow(t, text, in, about, quiet); err == nil || !strings.Contains(err.Error(), "does not announce") {
		t.Errorf("a fix that announces nothing: %v", err)
	}
	wrong := fix
	wrong.Edits = []edit.Edit{{Action: edit.Set, Pointer: "/seams/W/provider", Value: "nobody"}}
	if err := follow(t, text, in, about, wrong); err == nil || !strings.Contains(err.Error(), "still there") {
		t.Errorf("a provider that is no entry: %v", err)
	}
}
