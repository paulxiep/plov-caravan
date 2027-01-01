package resolve

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
)

// Fix is one way to mend a finding, as data. The words of a hint are made from
// it, so what a hint says to do is what the edits do. It is not tried when a
// definition is checked: a test applies every kind of fix there is.
//
// What several fixes share cannot be written to, neither the lists nor a value that
// has parts. The edits are a fix's own.
type Fix struct {
	// Edits are the changes, in order. They write one part: one edit takes it out or
	// sets it, or two give a member of a map of a target a name that no other member
	// has, and leave its value as it was. In one that has Choose set, the author
	// chooses the value.
	Edits []edit.Edit
	// Choice says what the author chooses from.
	Choice Choice
	// Leads are the findings that may be there after the fix and were not before.
	// None other may be.
	Leads List[Lead]
	// Reaches are other things that the fix has an effect on, for the leads that say so.
	Reaches Reach
}

// Choice is what the value of an edit is chosen from.
type Choice struct {
	// What names the value, as "the id of an entry".
	What string
	// Kind and IDs are what the ids that can stand there are the ids of. There are
	// none where any text of the right form can stand.
	Kind Kind
	IDs  List[string]
	// Examples are values that can stand there whatever the definition holds.
	Examples List[string]
	// Told is the whole advice, for a value whose form is explained elsewhere.
	Told string
}

// advice is what a hint is made from. The rule holds wherever it is read, and
// names no replacement, no example and nothing to do. The fixes are told in its
// place where there are any whose edits change only the parts they name.
type advice struct {
	rule  string
	fixes []Fix
	// before and after are fixed words around the fixes, whichever are left.
	before, after string
	// between is what says how to choose, around the fixes when all are left. When some
	// are not, partly stands before the others.
	between struct{ before, after string }
	partly  string
	// whole says that the hint is about the definition as a whole or about the call, so
	// no part of the definition is edited for it and its rule stands alone.
	whole bool
	// elsewhere is what to do in another file than the definition. It is told where
	// there is no fix, and only for a part whose text is its own.
	elsewhere string
	// remedy is what elsewhere says to do, as edits of the compose file.
	remedy []edit.Edit
}

// hint returns the words of an advice about a part, and the fixes and the remedy they
// tell. At a part that shares its text there may be none, and the hint says why.
func (w words) hint(p part, a advice) (string, []Fix, []edit.Edit) {
	fixes := slices.DeleteFunc(slices.Clone(a.fixes), func(f Fix) bool { return !w.safe(f) })
	if len(fixes) > 0 {
		before, after := a.partly, ""
		if len(fixes) == len(a.fixes) {
			before, after = a.between.before, a.between.after
		}
		return a.before + before + w.say(p, fixes) + after + a.after, fixes, a.remedy
	}
	if len(a.fixes) > 0 || !a.whole && w.plain != nil && !w.plain(p.pointer, p.onKey) {
		return a.rule + "; " + display.EditReachesFurther, nil, nil
	}
	if a.elsewhere != "" {
		return a.elsewhere, nil, a.remedy
	}
	return a.rule, nil, nil
}

// safe says whether each part that a fix writes is plain.
func (w words) safe(f Fix) bool {
	if w.plain == nil {
		return true
	}
	return !slices.ContainsFunc(edit.Touches(w.tree(), f.Edits...), func(t edit.Touch) bool { return !w.plain(t.Pointer, t.OnKey) })
}

// removing is the fix that takes a member or an item out.
func removing(pointer string, leads ...Lead) []Fix {
	return []Fix{{Edits: []edit.Edit{{Action: edit.Remove, Pointer: pointer}}, Leads: listOf(leads...)}}
}

// setting is a fix for each value that can be written at a pointer.
func setting[T ~string](pointer string, values []T, leads ...Lead) []Fix {
	var out []Fix
	for _, v := range values {
		out = append(out, settingValue(pointer, string(v), leads...))
	}
	return out
}

func settingValue(pointer string, v any, leads ...Lead) Fix {
	return Fix{Edits: []edit.Edit{{Action: edit.Set, Pointer: pointer, Value: edit.Freeze(v)}}, Leads: listOf(leads...)}
}

// choosing is the fix that writes a value of the author's choice at a pointer.
func choosing(pointer string, from Choice, leads ...Lead) []Fix {
	return []Fix{{Edits: []edit.Edit{{Action: edit.Set, Pointer: pointer, Choose: true}}, Choice: from, Leads: listOf(leads...)}}
}

// choosingID is the fix that writes one of some ids. With none there is no fix.
func choosingID(pointer, what string, kind Kind, ids []string, leads ...Lead) []Fix {
	if len(ids) == 0 {
		return nil
	}
	return choosing(pointer, Choice{What: what, Kind: kind, IDs: listOf(ids...)}, leads...)
}

// renaming is a fix for each id that a member of a map can have in place of its
// own. The value stays.
func renaming(pointer string, ids []string, v any, leads ...Lead) []Fix {
	parent := pointer[:strings.LastIndexByte(pointer, '/')]
	v = edit.Freeze(v) // once, for all of them
	var out []Fix
	for _, id := range ids {
		out = append(out, Fix{Leads: listOf(leads...), Edits: []edit.Edit{
			{Action: edit.Remove, Pointer: pointer},
			{Action: edit.Set, Pointer: parent + at(id), Value: v},
		}})
	}
	return out
}

// phrase is a piece of advice: words, values to choose from, and words.
type phrase struct {
	head   string
	values []string
	tail   string
}

// say tells what the fixes of a finding about a part do. Fixes that differ in the
// value alone are told together.
func (w words) say(about part, fixes []Fix) string {
	var phrases []phrase
	for _, f := range fixes {
		p := w.phrase(about, f)
		i := slices.IndexFunc(phrases, func(q phrase) bool { return q.head == p.head && q.tail == p.tail })
		if i < 0 {
			phrases = append(phrases, p)
			continue
		}
		phrases[i].values = append(phrases[i].values, p.values...)
	}
	var told []string
	for _, p := range phrases {
		told = append(told, p.head+join(p.values, "or")+p.tail)
	}
	return strings.Join(told, ", or ")
}

func (w words) phrase(about part, f Fix) phrase {
	last := f.Edits[len(f.Edits)-1]
	here := last.Pointer == about.pointer
	tokens := strings.Split(last.Pointer, "/")[1:]
	name := tokens[len(tokens)-1]
	switch {
	case len(f.Edits) > 1: // a member that gets another name
		kind := kindOfSection(tokens[2])
		if t := w.view.Key(at(nouns[kind].section, name)); t.Shown() {
			return phrase{"write ", []string{quote(t.String())}, " in its place"}
		}
		return phrase{head: "write the id of " + nouns[kind].a + " in its place"}
	case last.Action == edit.Remove:
		return phrase{head: "remove " + w.removed(about, last.Pointer, tokens)}
	case f.Choice.Told != "":
		return phrase{head: f.Choice.Told}
	case last.Choose:
		what := f.Choice.What + w.among(f.Choice.Kind, f.Choice.IDs.items)
		if f.Choice.Examples.Len() > 0 {
			what += ", such as " + list(f.Choice.Examples.items, "or")
		}
		if here {
			return phrase{head: "write " + what}
		}
		if len(tokens) == 4 && tokens[2] == "settings" {
			return phrase{head: "add " + quote(name) + ` to "settings" with ` + what}
		}
		return phrase{head: "add " + quote(name) + " with " + what}
	}
	switch v := last.Value.(type) {
	case edit.Frozen: // the callers that stay
		return phrase{head: "list in " + quote(name) + " only entries that share the provider's code, which takes the wagon from its other callers on every target"}
	case json.Number:
		return phrase{w.writing(here, name), []string{v.String()}, ""}
	case string:
		if len(tokens) == 4 && tokens[2] == "uses" {
			return phrase{head: "name it alone, with no access"}
		}
		return phrase{w.writing(here, name), []string{quote(v)}, ""}
	}
	return phrase{head: "change " + quote(name)}
}

func (w words) writing(here bool, name string) string {
	if here {
		return "write "
	}
	return "state " + quote(name) + " as "
}

// removed names what a fix takes out.
func (w words) removed(about part, pointer string, tokens []string) string {
	last := len(tokens) - 1
	if n, err := strconv.Atoi(tokens[last]); err == nil {
		if tokens[last-1] == "triggers" {
			return "trigger " + strconv.Itoa(n+1)
		}
		return "item " + strconv.Itoa(n+1)
	}
	if len(tokens) == 4 && tokens[0] == "targets" { // a member with a name of the author's
		if tokens[2] == "composition" && pointer != about.pointer {
			return "what this target states of the resource"
		}
		return w.keyOr(pointer, "this key")
	}
	if len(tokens) == 4 && tokens[0] == "resources" && tokens[2] == "settings" {
		return w.keyOr(pointer, "this key")
	}
	return quote(tokens[last])
}

// kindOfSection returns what the keys of a map of a target name.
func kindOfSection(section string) Kind {
	switch section {
	case "entries":
		return OfEntry
	case "seams":
		return OfWagon
	}
	return OfResource
}

// treeOf returns a value as the tree that edits are made in.
func treeOf(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var tree any
	if dec.Decode(&tree) != nil {
		return nil
	}
	return tree
}
