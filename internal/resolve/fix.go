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
	// Class says how what is there after the fix stands to what was asked for.
	Class Class
	// Renames says that there are two edits, which give a member of a map of a target a
	// name that no other member has, and leave its value as it was.
	Renames bool
	// Staying says which callers the fix leaves a wagon, where it writes its callers, and
	// Nobody that there is none of them.
	Staying Staying
	Nobody  bool
	// Unread says that none of the callers that it leaves needs the interface that the wagon
	// states.
	Unread bool
	// Edits are the changes, in order. Each takes a part out or sets one, and each is a
	// change of its own, except in a fix that Renames. None writes or moves what another
	// one wrote, but one can add a member to a map that an earlier one makes. The fix of a
	// rule changes one part. In an edit that has Choose set, the author chooses the value.
	Edits []edit.Edit
	// Choices say what the author chooses from. There is one for each edit that has Choose
	// set, in the order of the edits.
	Choices List[Choice]
	// Leads are the findings that may be there after the fix and were not before.
	// None other may be.
	Leads List[Lead]
	// Effects are what the fix changes in the results of the targets. One that is Equal has
	// none. One that is Nearest has all of them, and so does any other that has one.
	Effects List[Effect]
	// On are the targets of the effects that are on ListedTarget. An edit of a part that all
	// targets read can leave one result as it was and change another, and the class is then
	// that of all of them together: it is Nearest as soon as one result changes.
	On List[string]
	// Reaches are other things that the fix has an effect on, for the leads that say so.
	Reaches Reach
}

// Class says how what is there after a fix stands to what was asked for.
type Class uint8

const (
	// Mending is the fix of a rule: what was written had no meaning to keep.
	Mending Class = iota
	// Equal leaves every result as it was.
	Equal
	// Nearest leaves the nearest to what was asked for that there is. Its effects say what
	// is different.
	Nearest
)

// Choice is what the value of an edit is chosen from.
type Choice struct {
	// Edit is the index of the edit.
	Edit int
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

// choice returns what the value of an edit is chosen from. It is empty for an edit whose
// value is not open.
func (f Fix) choice(i int) Choice {
	for c := range f.Choices.All() {
		if c.Edit == i {
			return c
		}
	}
	return Choice{}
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
	return []Fix{{Edits: []edit.Edit{{Action: edit.Set, Pointer: pointer, Choose: true}}, Choices: listOf(from), Leads: listOf(leads...)}}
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
		out = append(out, Fix{Renames: true, Leads: listOf(leads...), Edits: []edit.Edit{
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
	var p phrase
	switch {
	case f.Renames:
		p = w.renamed(f.Edits[1].Pointer)
	case len(f.Edits) == 1:
		p = w.change(about, f, 0)
	default:
		p.head = w.changes(about, f)
	}
	for e := range f.Effects.All() {
		p.tail += w.effect(f, e)
	}
	if f.Unread && f.Class == Nearest {
		p.tail += `; then remove its "interface" as well`
	}
	return p
}

// renamed tells of a member that gets another name.
func (w words) renamed(pointer string) phrase {
	tokens := strings.Split(pointer, "/")[1:]
	kind := kindOfSection(tokens[2])
	if t := w.view.Key(at(nouns[kind].section, tokens[3])); t.Shown() {
		return phrase{"write ", []string{quote(t.String())}, " in its place"}
	}
	return phrase{head: "write the id of " + nouns[kind].a + " in its place"}
}

// changes tells each change of a fix that has several. A member that is added to a map
// which the fix makes is told with the map, as "state a \"backend\" with a \"bucket\"", and not the
// map where the member is a resource: to say what the target gives the resource is enough.
func (w words) changes(about part, f Fix) string {
	var told []string
	for i := 0; i < len(f.Edits); i++ {
		e, n := f.Edits[i], i
		var with []string
		if _, _, ok := composed(e.Pointer); !ok && lastOf(e.Pointer) == "composition" {
			continue
		}
		for i+1 < len(f.Edits) && strings.HasPrefix(f.Edits[i+1].Pointer, e.Pointer+"/") {
			i++
			with = append(with, w.valueOf(f.Edits[i], f.choice(i)))
		}
		if len(with) > 0 {
			told = append(told, "state a "+quote(lastOf(e.Pointer))+" with "+parts(with))
			continue
		}
		p := w.change(about, f, n)
		told = append(told, p.head+join(p.values, "or")+p.tail)
	}
	return join(told, "and")
}

// lastOf returns the last token of a pointer.
func lastOf(pointer string) string { return pointer[strings.LastIndexByte(pointer, '/')+1:] }

// valueOf tells the value that an edit sets, or what it is chosen from.
func (w words) valueOf(e edit.Edit, from Choice) string {
	if text, ok := scalar(e.Value); ok && !e.Choose {
		return text
	}
	what := from.What + w.among(from.Kind, from.IDs.items)
	if from.Examples.Len() > 0 {
		what += ", such as " + list(from.Examples.items, "or")
	}
	return what
}

// scalar writes a value that has no parts, and says whether it is one.
func scalar(value any) (string, bool) {
	switch v := value.(type) {
	case json.Number:
		return v.String(), true
	case string:
		return quote(v), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

// parts puts what a map is given together. Where examples follow one of them, a comma ends it.
func parts(of []string) string {
	if strings.Contains(strings.Join(of[:len(of)-1], ""), ",") {
		return strings.Join(of[:len(of)-1], ", ") + ", and " + of[len(of)-1]
	}
	return join(of, "and")
}

// effect is what an effect adds to what a fix says. It is empty for one that has no words,
// and for most of those of a refusal, which are told once for all its fixes.
func (w words) effect(f Fix, e Effect) string {
	switch {
	case e.What == CallersOfWagon && f.Staying != 0:
		text := ", which takes the wagon from its other callers" + w.where(f, e)
		if f.Nobody {
			text += " and leaves it none"
		}
		return text
	case e == sideComes && f.Class == Nearest:
		return "; where it is placed apart, a process made for it then serves it, and no longer the provider's own"
	}
	return ""
}

// where tells the targets of an effect. It is empty for the one that the message names.
func (w words) where(f Fix, e Effect) string {
	switch e.Target {
	case AnyTarget:
		return " on every target that has them"
	case ListedTarget:
		return w.onTargets(f.On)
	}
	return ""
}

// onTargets names some targets, as where something is so.
func (w words) onTargets(ids List[string]) string {
	var shown []string
	for id := range ids.All() {
		if t := w.view.Key(at("targets", id)); t.Shown() && len(shown) < maxNamed {
			shown = append(shown, t.String())
		}
	}
	return " on " + several(OfTarget, shown, ids.Len())
}

// change tells one edit.
func (w words) change(about part, f Fix, i int) phrase {
	e, from := f.Edits[i], f.choice(i)
	here := e.Pointer == about.pointer
	tokens := strings.Split(e.Pointer, "/")[1:]
	name := w.member(tokens)
	switch {
	case e.Action == edit.Remove && len(tokens) == 5 && tokens[2] == "composition":
		return phrase{head: "remove " + quote(tokens[4]) + " there"}
	case e.Action == edit.Remove:
		return phrase{head: "remove " + w.removed(about, e.Pointer, tokens)}
	case from.Told != "":
		return phrase{head: from.Told}
	case e.Choose:
		what := w.valueOf(e, from)
		if here {
			return phrase{head: "write " + what}
		}
		if len(tokens) == 4 && tokens[2] == "settings" {
			return phrase{head: "add " + name + ` to "settings" with ` + what}
		}
		return phrase{head: "add " + name + " with " + what}
	}
	text, ok := scalar(e.Value)
	if resource, member, ok := composed(e.Pointer); ok && !here {
		return w.composing(resource, member, e)
	}
	switch {
	case ok && len(tokens) == 4 && tokens[2] == "uses":
		return phrase{head: "name it alone, with no access"}
	case ok:
		return phrase{w.writing(here, name), []string{text}, ""}
	case lastOf(e.Pointer) == "callers":
		return phrase{head: "list in " + name + " only " + whoStays[f.Staying]}
	}
	return phrase{head: "change " + name}
}

// whoStays names the callers that a fix leaves a wagon.
var whoStays = map[Staying]string{
	ProvidersCode:    "entries that share the provider's code",
	CallingFunctions: "entries in a language whose SDK can call a function",
	WithSDK:          "entries in a language that has an SDK",
}

// composed says of a pointer into "composition" of a target which resource it is about, and
// which member of what the target states of it, if it is one of those.
func composed(pointer string) (resource, member string, ok bool) {
	tokens := strings.Split(pointer, "/")[1:]
	if len(tokens) < 4 || tokens[0] != "targets" || tokens[2] != "composition" {
		return "", "", false
	}
	if len(tokens) > 4 {
		member = tokens[4]
	}
	return tokens[3], member, true
}

// composing tells what an edit says of a resource on a target.
func (w words) composing(resource, member string, e edit.Edit) phrase {
	how, variant := e.Value, any(nil)
	if member == "variant" {
		how, variant = nil, e.Value
	}
	if frozen, ok := e.Value.(edit.Frozen); ok {
		detail, _ := frozen.Copy().(map[string]any)
		how, variant = detail["mode"], detail["variant"]
	}
	var what []string
	if text, ok := scalar(how); ok {
		what = append(what, "the composition "+text)
	}
	if text, ok := scalar(variant); ok {
		what = append(what, "the variant "+text)
	}
	return phrase{head: "give " + w.keyOr("/resources/"+resource, "the resource") + " " + join(what, "and") + ` in "composition" of the target`}
}

// member names the member that an edit writes. In three maps of a target it is an id of
// the definition, which can be one that is withheld.
func (w words) member(tokens []string) string {
	last := tokens[len(tokens)-1]
	if len(tokens) == 4 && tokens[0] == "targets" && slices.Contains([]string{"entries", "seams", "composition"}, tokens[2]) {
		return w.keyOr("/"+nouns[kindOfSection(tokens[2])].section+"/"+last, "the key")
	}
	return quote(last)
}

func (w words) writing(here bool, name string) string {
	if here {
		return "write "
	}
	return "state " + name + " as "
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
