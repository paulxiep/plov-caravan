package fate

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// class is something that this version finds in a file by itself, once the file states the
// version. No row speaks of it: the old format took it, and what judges it is the schema or
// a rule. The advice for the old format cannot be at fault for it, so none of it may stand
// where a finding stood or where an offer wrote.
type class struct {
	codes string // without the family, with spaces between
	at    string // the shapes of the place, in the same way
	holds func(value any, stated bool) bool
	why   string
}

// classes is the whole list. What is left after a migration and is of none of these is a
// fault of the advice.
var classes = []class{
	{"missing-key invalid-value wrong-type", "/entries /targets", lacking, "no entry or no target"},
	{"invalid-name", "/entries/* /seams/* /resources/* /secrets/* /targets/*", anything, "an id of another form"},
	{"invalid-name", "/entries/*/uses/* /entries/*/triggers/*/queue/from /seams/*/provider /seams/*/callers/* /targets/*/entries/* /targets/*/seams/* /targets/*/composition/*", something, "a name of something with such an id"},
	{"duplicate-id", "/secrets/*", anything, "a secret with the id of an entry or a resource"},
	{"duplicate-item", "/entries/*/uses/*", something, "a name twice in uses"},
	{"missing-key", "/entries/*/triggers/*/cron/schedule", absent, "a cron trigger without a schedule"},
	{"missing-key", "/entries/*/triggers/*/queue/from", absent, "a queue trigger that names nothing"},
	{"missing-key", "/secrets/*/id", absent, "a secret from a store that names no entry of it"},
	{"invalid-value", "/targets/*/composition/*", bare, "an override that states nothing"},
	{"invalid-value invalid-name wrong-type", "kept /resources/*/settings/*", bare, "a kept key that holds nothing"},
	{"invalid-value invalid-name wrong-type cron-schedule cron-timezone", "kept /resources/*/settings/*", something, "a kept value that is not a legal one"},
	{"key-without-effect", "/seams/*/function_stage /secrets/*/id", something, "a new key that cannot act"},
	{"interface-required caller-outside-code-set", "/seams/*/provider /seams/*/callers", something, "a new key that makes a caller of an entry elsewhere"},
	{"variant-not-legal", "/resources/*/variant /targets/*/composition/*/variant", something, "a new key with an engine that does not fit"},
	{"unknown-reference", "/seams/*/provider /seams/*/callers/*", something, "a new key that names no entry"},
	{"key-not-for-type", "/resources/*/*", something, "a new key of another type"},
	{"missing-key access-not-allowed", "/entries/*/uses/*/access", anything, "a new form of an item of uses"},
}

// refusals are what Caravan does not do yet on a target, by where that stands. The old format
// took each of them. Where the file had it before, no advice is at fault for it. Where the
// advice stood or wrote there, it has to have said so.
var refusals = []class{
	{"target.kv target.volume", "/resources/*/type", something, "a type of resource"},
	{"target.resource-property", "/resources/*/* /targets/*/composition/*/variant", something, "a property or an engine of a resource"},
	{"target.local-engine", "/resources/* /resources/*/composition /targets/*/default_composition /targets/*/composition/* /targets/*/composition/*/mode", something, "a local engine in the cloud"},
	{"target.secret-store", "/secrets/*/from", something, "a secret from a store"},
	{"target.secret-not-delivered", "/entries/*/uses/*", something, "a secret of a target that delivers none"},
	{"target.access-level", "/entries/*/uses/*/access", something, "an access"},
	{"target.cron target.http-trigger", "/entries/*/triggers/*/*", anything, "a trigger"},
	{"target.queue-batch", "/entries/*/triggers/*/queue/batch", something, "several messages at a time"},
	{"target.singleton", "/entries/*/singleton", something, "a singleton"},
	{"target.selector-conflict", "/entries/*", anything, "two engines for one process"},
	{"target.state-backend-required", "/targets/*", something, "a target without a backend"},
	{"target.no-entry", "/targets/*/entries", bare, "a target without an entry"},
	{"target.external", "/targets/*/entries/* /targets/*/seams/*", something, "what someone else runs"},
	{"target.across-code-sets", "/targets/*/seams/* /seams/*/interface", something, "a wagon that is called from outside"},
	{"target.python-provider-apart target.provider-apart target.function-provider target.provider-no-sdk target.function-caller target.caller-no-sdk", "/targets/*/seams/*", something, "a language that cannot do it"},
}

// unsupported is what an advice says of a thing that Caravan does not do yet, by the code of
// the refusal where that is not the usual text.
var unsupported = map[string]string{"target.local-engine": "runs no local engine"}

// refusedRightly says of a refusal that is left whether the file had it before, or else
// whether the advice that wrote it said so itself. What another advice on the way said does not
// count.
func refusedRightly(way []step, d diag.Diagnostic, tree any) bool {
	if !slices.ContainsFunc(refusals, func(c class) bool { return c.has(d, d.Pointer, tree) }) {
		return false
	}
	writer, place := wrote(way, d.Pointer)
	if writer == 0 || hadBefore(way, d) {
		return true
	}
	return saysOf(way, d.Code, writer, place)
}

// saysOf says whether the offer with which a step wrote a place says itself that something is
// not supported yet.
func saysOf(way []step, code string, writer int, place string) bool {
	says := unsupported[code]
	if says == "" {
		says = "not supported yet"
	}
	return slices.ContainsFunc(way[writer-1].told, func(c counsel) bool {
		return slices.ContainsFunc(c.offers, func(o offer) bool {
			return slices.ContainsFunc(o.edits, func(e edit.Edit) bool { return within(place, e.Pointer) || within(e.Pointer, place) })
		}) && strings.Contains(c.hint(), says)
	})
}

// toldOfAll says of a refusal that is left whether the step that brought it onto its target said
// so, also where no offer wrote what is refused: an entry that a target lists from now on brings
// all that it asks for. Where the file before a step loads, the findings of the two are compared.
// Where it does not, and in any case, an entry that a target did not have is looked for in its map.
func toldOfAll(t testing.TB, way []step, f resolve.Finding, last resolve.Result) bool {
	t.Helper()
	entry, listed := f.Subject.ID, ""
	if f.Subject.Kind == resolve.OfEntry || f.Subject.Kind == resolve.OfTrigger {
		listed = at("targets", f.Target, "entries", entry)
	}
	now, loads := last, true
	for i := len(way) - 1; i > 0; i-- {
		if listed != "" {
			_, was := (&file{tree: way[i-1].tree}).placeAt(listed)
			_, is := (&file{tree: way[i].tree}).placeAt(listed)
			if _, stated := (&file{tree: way[i-1].tree}).placeAt(at("targets", f.Target, "entries")); stated && is && !was && !saysOf(way, f.Code.String(), i, listed) {
				return false
			}
		}
		if !loads {
			continue
		}
		before, all := resultOf(t, way[i-1])
		if loads = all; !loads {
			continue
		}
		if timesOf(before, f) < timesOf(now, f) && !slices.ContainsFunc(way[i].by, func(e edit.Edit) bool { return saysOf(way, f.Code.String(), i, e.Pointer) }) {
			return false
		}
		now = before
	}
	return true
}

// resultOf checks the file of a step, where it loads once it states the version.
func resultOf(t testing.TB, s step) (resolve.Result, bool) {
	t.Helper()
	loaded, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, s.tree))))
	if len(found) > 0 || loaded.Definition == nil {
		return resolve.Result{}, false
	}
	return resolve.Check(loaded.Definition, resolve.Inputs{}, resolve.EveryTarget()), true
}

// timesOf counts the findings of a result that are of the same thing as another one. A trigger
// counts for its entry, since its number can change.
func timesOf(r resolve.Result, like resolve.Finding) int {
	n := 0
	for _, f := range r.Findings {
		if f.Code == like.Code && f.Target == like.Target && f.Subject.Kind == like.Subject.Kind && f.Subject.ID == like.Subject.ID &&
			(f.Subject.Part == like.Subject.Part || f.Subject.Kind == resolve.OfTrigger) {
			n++
		}
	}
	return n
}

// within says whether a place is another one or a part of it.
func within(place, whole string) bool { return strings.HasPrefix(place+"/", whole+"/") }

// wrote returns the number of the last step that wrote a place of the last file, or what it is
// in, with the place as that step had it. It is 0 where no offer on the way wrote it.
func wrote(way []step, place string) (int, string) {
	for i := len(way) - 1; i > 0; i-- {
		was, written := back(way[i-1].tree, way[i], place, false)
		if written {
			return i, place
		}
		place = was
	}
	return 0, place
}

// hadBefore says whether the advice wrote only what the file said in other words: a wagon that
// was a function still is, and a secret that a wagon used is used by its provider.
func hadBefore(way []step, d diag.Diagnostic) bool {
	first, last := &file{tree: way[0].tree}, &file{tree: way[len(way)-1].tree}
	switch {
	case matches("/targets/*/seams/*", d.Pointer):
		was, stated := first.placeAt(d.Pointer)
		is, _ := last.placeAt(d.Pointer)
		return stated && (was.value == is.value || was.value == "lambda" && is.value == "function")
	case matches("/entries/*/uses/*", d.Pointer):
		use, _ := last.placeAt(d.Pointer)
		for _, wagon := range mapOf(mapOf(first.tree)["seams"]) {
			if slices.ContainsFunc(listOf(mapOf(wagon)["uses"]), func(one any) bool { return reflect.DeepEqual(one, use.value) }) {
				return true
			}
		}
	}
	return false
}

// mistakes are what the old format refused as well, so that no file that it took has one.
// The cases of the rows have some.
var mistakes = []class{
	{"unknown-reference unknown-target", "/entries/*/uses/* /targets/*/composition/* /targets/*/entries/* /targets/*/seams/*", anything, "a name of nothing"},
	{"wrong-type", "/entries /seams /resources/* /targets/* /targets/*/entries /targets/*/composition /targets/*/backend", something, "a value of another kind"},
	{"invalid-value wrong-type", "/entries/* /entries/*/triggers/*", bare, "an entry or a trigger that holds nothing"},
	{"missing-key", "/targets/*/runtime /targets/*/backend/bucket /targets/*/backend/lock_table", absent, "a target without what it needs"},
	{"passthrough-invalid", "/targets/*/creds_passthrough", something, "credentials that are passed for nothing"},
	{"variant-not-legal invalid-value", "/resources/*/variant /targets/*/composition/*/variant", something, "an engine of another type"},
}

func anything(any, bool) bool        { return true }
func absent(_ any, stated bool) bool { return !stated }
func bare(v any, stated bool) bool {
	return stated && (isEmpty(v) || mapOf(v) != nil && len(mapOf(v)) == 0)
}
func lacking(v any, stated bool) bool   { return !stated || bare(v, stated) }
func something(v any, stated bool) bool { return stated && !bare(v, stated) }

func (c class) has(d diag.Diagnostic, place string, tree any) bool {
	p, stated := (&file{tree: tree}).placeAt(place)
	return slices.Contains(strings.Fields(c.codes), strings.TrimPrefix(d.Code, "definition.")) && c.holds(p.value, stated) &&
		slices.ContainsFunc(strings.Fields(c.at), func(at string) bool {
			if at == "kept" {
				return slices.ContainsFunc(levels, func(l level) bool { return matches(l.at, p.holder) && slices.Contains(l.keeps, p.key) })
			}
			return matches(at, place)
		})
}

// aboutWhat is the place that a finding is about: the key that is not there, the key that
// makes a caller of an entry elsewhere, or what the pointer names.
func aboutWhat(d diag.Diagnostic, tree any) string {
	switch d.Code {
	case diag.DefinitionMissingKey.String():
		_, key, _ := strings.Cut(d.Message, `"`)
		key, _, _ = strings.Cut(key, `"`)
		return d.Pointer + at(key)
	case diag.DefinitionInterfaceRequired.String(), diag.DefinitionCallerOutsideCodeSet.String():
		p, _ := (&file{tree: tree}).placeAt(d.Pointer)
		if wagon := mapOf(p.value); wagon["callers"] != nil {
			return d.Pointer + "/callers"
		} else if wagon != nil {
			return d.Pointer + "/provider"
		}
	}
	return d.Pointer
}

// shapeOf is a place with * for each name of the author's and each number of an item.
func shapeOf(place string) string {
	tokens := strings.Split(place, "/")
	for i, token := range tokens {
		if _, isIndex := indexOf(token); isIndex || i == 2 || i == 4 && slices.Contains([]string{"composition", "entries", "seams", "settings"}, tokens[3]) {
			tokens[i] = "*"
		}
	}
	return strings.Join(tokens, "/")
}

// judged returns what the schema, or else the rules, find in the end of a migration once it
// states the version: the classes, by their numbers in the table, and what is wrong.
func judged(t testing.TB, text string, way []step) (known map[int]bool, wrong []string, loads bool) {
	t.Helper()
	last := way[len(way)-1]
	loaded, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, last.tree))))
	loads = len(found) == 0
	var result resolve.Result
	if loads {
		result = resolve.Check(loaded.Definition, resolve.Inputs{}, resolve.EveryTarget())
		found = result.Diagnostics
	}
	known = map[int]bool{}
	for _, d := range found {
		if d.Severity != diag.SeverityError || loads && (besides(d) || announced(way, d)) {
			continue
		}
		place := aboutWhat(d, last.tree)
		of := func(c class) bool { return c.has(d, place, last.tree) }
		what := d.Code + " at " + shapeOf(place)
		i := slices.IndexFunc(classes, of)
		switch {
		case i >= 0 && !touched(way, place, d.Code):
			known[i] = true
		case refusedRightly(way, d, last.tree) && toldOfAll(t, way, resolvedOf(result.Findings, d), result):
		case slices.ContainsFunc(mistakes, of) && formerPlan(text) == nil:
		case d.Code == diag.SettingsCollision.String() && metBefore(originsOf(t, way[0].tree), result.Facts, subjectOf(result.Findings, d)):
		case i >= 0:
			wrong = append(wrong, what+": the advice stood or wrote there, and left "+classes[i].why)
		default:
			wrong = append(wrong, what+": nothing told of it")
		}
	}
	return known, wrong, loads
}

// metBefore says whether the entry that has one name twice in the end had that name twice in the
// file as it was. The old format took such a file, and gave the entry one of the two. That the
// advice gives no name twice which was not is for the tests of its orders, and holds here too.
func metBefore(first map[string]map[string][]origin, facts *resolve.Facts, about resolve.Subject) bool {
	setting, isSetting := strings.CutPrefix(about.Part, "setting ")
	entry := about.ID
	switch {
	case !isSetting:
		return false
	case about.Kind == resolve.OfWagon && facts != nil:
		// What serves a wagon apart runs the code of its provider, and gets what that does.
		wagon, _ := facts.Wagon(about.ID)
		provider, known := wagon.Provider.Get()
		if !known {
			return false
		}
		entry = provider
	case about.Kind != resolve.OfEntry:
		return false
	}
	return countOf(first[entry][setting]) > 1
}

// subjectOf returns what a diagnostic is about, and nothing where no finding of the call has it.
func subjectOf(found []resolve.Finding, d diag.Diagnostic) resolve.Subject {
	return resolvedOf(found, d).Subject
}

func resolvedOf(found []resolve.Finding, d diag.Diagnostic) resolve.Finding {
	i := slices.IndexFunc(found, func(f resolve.Finding) bool { return reflect.DeepEqual(f.Diagnostic, d) })
	if i < 0 {
		return resolve.Finding{}
	}
	return found[i]
}

// announced says whether a hint on the way told of what a rule asks for.
func announced(way []step, d diag.Diagnostic) bool {
	key := speaksOf[d.Code]
	return key != "" && slices.ContainsFunc(way, func(s step) bool {
		for i, f := range s.found {
			if strings.Contains(s.told[i].hint(), quote(key)) &&
				(f.row.id == "resource-stream" || f.row.id == "resource-llm" || strings.HasPrefix(d.Pointer+"/", "/seams/"+f.names[0]+"/")) {
				return true
			}
		}
		return false
	})
}

// underIDs are the places whose key is an id.
var underIDs = []string{"/*/*", "/targets/*/entries/*", "/targets/*/seams/*", "/targets/*/composition/*"}

// touched says whether a place of the last file is one that a finding on the way stood at
// or that an offer wrote. It goes back from file to file, since the number of an item
// changes when one before it goes.
func touched(way []step, place, code string) bool {
	p, _ := (&file{tree: way[len(way)-1].tree}).placeAt(place)
	if (code == diag.DefinitionInvalidName.String() || code == diag.DefinitionDuplicateID.String()) && slices.ContainsFunc(underIDs, func(at string) bool { return matches(at, place) }) {
		// It is about the id, and a row or an offer for what stands under one has not written
		// the id.
		_, there := (&file{tree: way[0].tree}).placeAt(place)
		return !there
	}
	empty := mapOf(p.value) != nil
	for i, s := range slices.Backward(way) {
		if slices.ContainsFunc(s.found, func(f finding) bool { return f.pointer() == place }) {
			return true
		}
		if i == 0 {
			break
		}
		was, written := back(way[i-1].tree, s, place, empty)
		if written {
			return true
		}
		place = was
	}
	return false
}

// back returns where a place of a file was in the file before it, or says that the edits
// between them wrote it. An empty map is written by what took a member out of it. What an
// edit moved as it stood is where it was: a trigger that gets an item of its own.
func back(tree any, after step, place string, empty bool) (was string, written bool) {
	edits := after.by
	at, holder := "", tree
	for token := range strings.SplitSeq(strings.TrimPrefix(place, "/"), "/") {
		if slices.ContainsFunc(edits, func(e edit.Edit) bool { return e.Action == edit.Add && e.Pointer == at && len(listOf(holder)) == 0 }) {
			return "", true
		}
		if items := listOf(holder); items != nil {
			left, number := -1, -1
			want, _ := indexOf(token)
			for i := range items {
				if !slices.ContainsFunc(edits, func(e edit.Edit) bool { return e.Action == edit.Remove && e.Pointer == at+"/"+decimal(i) }) {
					if left++; left == want {
						number = i
						break
					}
				}
			}
			if number < 0 {
				return movedFrom(tree, after, place)
			}
			token = decimal(number)
		}
		at += "/" + token
		if slices.ContainsFunc(edits, func(e edit.Edit) bool { return e.Pointer == at && e.Action != edit.Add }) {
			return "", true
		}
		p, _ := (&file{tree: tree}).placeAt(at)
		holder = p.value
	}
	return at, empty && slices.ContainsFunc(edits, func(e edit.Edit) bool {
		over, _ := split(e.Pointer)
		return over == at && e.Action == edit.Remove
	})
}

// counts has how many files show each class, by its number in the table.
type counts map[int]int

func (c counts) add(known map[int]bool) {
	for i := range known {
		c[i]++
	}
}

func (c counts) String() string {
	var b strings.Builder
	for i, class := range classes {
		fmt.Fprintf(&b, "%6d  %s: %s at %s\n", c[i], class.why, class.codes, class.at)
	}
	return b.String()
}

// around returns a value inside the maps and lists that lead to it.
func around(keys []string, value any) any {
	for _, key := range slices.Backward(keys) {
		if _, isIndex := indexOf(key); isIndex {
			value = []any{value}
		} else {
			value = map[string]any{key: value}
		}
	}
	return value
}

// movedFrom returns where a part of a trigger that the edits added was, if they took the
// same out of another trigger.
func movedFrom(tree any, after step, place string) (was string, written bool) {
	tokens := strings.Split(place, "/")
	if len(tokens) < 6 || !matches("/entries/*/triggers/*/*", strings.Join(tokens[:6], "/")) {
		return "", true
	}
	moved, kind := strings.Join(tokens[:6], "/"), tokens[5]
	p, _ := (&file{tree: after.tree}).placeAt(moved)
	for _, e := range after.by {
		from, there := (&file{tree: tree}).placeAt(e.Pointer)
		if there && e.Action == edit.Remove && from.key == kind && reflect.DeepEqual(from.value, p.value) {
			return e.Pointer + strings.TrimPrefix(place, moved), false
		}
	}
	return "", true
}
