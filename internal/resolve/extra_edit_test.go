package resolve

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
)

// extraCase is a fix and one more edit, which alone brings a finding that the fix does
// not. A lead of the fix can describe that finding, since the edit makes what the lead is
// about on another thing.
type extraCase struct {
	name, text, compose string
	files               []string
	code                string // what is mended
	written             any    // the value that the fix writes, or nil for the first fix
	extra               edit.Edit
	brings              string // the identity of the finding of the extra edit
}

func extraCases() []extraCase {
	one := func(wagons string) string { return "targets: {t: {" + onCompose + wagons + "}}\n" }
	two := func(t, u string) string {
		return "targets: {t: {" + onCompose + ", entries: {}, seams: {" + t + "}}, u: {" + onCompose + ", entries: {}, seams: {" + u + "}}}\n"
	}
	both := "services: {a: {image: x}, b: {image: x}}\n"
	q := "resources: {q: {type: queue}}\n"
	add := func(pointer string, v any) edit.Edit {
		return edit.Edit{Action: edit.Add, Pointer: pointer, Value: v}
	}
	return []extraCase{
		{"use: a singleton, where the fix writes a queue and there is no volume", "entries: {a: {uses: [no]}}\n" + q + composeOnly, "services: {a: {image: x, scale: 2}}\n", nil,
			"definition.unknown-reference", "q", setAt("/entries/a/singleton", true), "compose.replicas t {entry a replicas}"},
		{"use: another item twice", "entries: {a: {uses: [no, {resource: q, access: consumer}]}}\n" + q + composeOnly, both, nil,
			"definition.unknown-reference", "q", add("/entries/a/uses", map[string]any{"resource": "q", "access": "consumer"}), "definition.duplicate-item  {entry a uses q}"},
		{"access: another item twice", "entries: {a: {uses: [{resource: q, access: read}, q]}}\n" + q + composeOnly, both, nil,
			"definition.access-not-allowed", nil, add("/entries/a/uses", "q"), "definition.duplicate-item  {entry a uses q}"},

		{"provider: the entry serves another wagon apart", "entries: {a: {language: go}, b: {}}\nseams: {W: {provider: no, callers: []}, X: {provider: b, callers: []}}\n" + one(", seams: {}"), both, nil,
			"definition.unknown-reference", "b", setAt("/targets/t/seams/X", "container"), "definition.language-required t {entry b language}"},
		{"caller: a listed entry serves another wagon apart, on a target where this one is not", "entries: {a: {path: a, language: go}, b: {path: a}}\nseams: {W: {provider: a, callers: [b, no]}, X: {provider: b, callers: []}}\n" + one(", seams: {}"), both, nil,
			"definition.unknown-reference", "a", setAt("/targets/t/seams/X", "container"), "definition.language-required t {entry b language}"},
		{"provider: two other wagons with one name, on a target where this one is not", "entries: {a: {language: go}}\nseams: {W: {provider: no, callers: [], service_name: s}, X: {callers: [], service_name: s}, Y: {callers: [], service_name: s}}\n" + one(", seams: {X: container}"), both, nil,
			"definition.unknown-reference", "a", setAt("/targets/t/seams/Y", "container"), "definition.name-collision t {wagon Y service_name}"},
		{"caller: two other wagons with one name, on a target where this one is not", "entries: {a: {language: go}}\nseams: {W: {callers: [no], service_name: s}, X: {callers: [], service_name: s}, Y: {callers: [], service_name: s}}\n" + one(", seams: {X: container}"), both, nil,
			"definition.unknown-reference", "a", setAt("/targets/t/seams/Y", "container"), "definition.name-collision t {wagon Y service_name}"},
		{"callers inside: two other wagons with one name, on a target where this one is not", "entries: {a: {path: a, language: go}, b: {path: b, language: go}}\nseams: {W: {provider: a, callers: [b], interface: i, service_name: s}, X: {provider: a, callers: [], service_name: s}, Y: {provider: a, callers: [], service_name: s}}\n" + one(", seams: {X: container}"), both, nil,
			"definition.caller-outside-code-set", nil, setAt("/targets/t/seams/Y", "container"), "definition.name-collision t {wagon Y service_name}"},
		{"other name: a wagon perhaps included, on a target where the renamed one is not", "entries: {a: {language: go}}\nseams: {W: {callers: [], service_name: s}, X: {callers: [], service_name: s}}\n" + two("W: container, X: container", ""), "include: [o.yaml]\n" + both, nil,
			"definition.name-collision", nil, setAt("/targets/u/seams/W", "container"), "compose.undecided u {wagon W service_name}"},
		{"variant: two wagons with the name, where the resource is managed", "entries: {a: {language: go}}\nresources: {q: {type: cache, variant: minio, composition: cloud-managed}}\nseams: {X: {callers: [], service_name: redis}, Y: {callers: [], service_name: redis}}\n" + one(", seams: {X: container}"), both, nil,
			"definition.variant-not-legal", "redis", setAt("/targets/t/seams/Y", "container"), "definition.name-collision t {wagon Y service_name}"},

		{"placement: in the callers' process, and another wagon apart", "entries: {a: {}}\nseams: {W: {callers: []}, X: {callers: []}}\n" + one(", seams: {W: function}"), both, nil,
			"definition.placement-not-legal", "inproc", setAt("/targets/t/seams/X", "container"), "definition.language-required t {entry a language}"},
		{"placement: an entry whose id is the placement", "entries: {a: {language: rust}, container: {}}\nseams: {W: {provider: a, callers: []}, X: {provider: container, callers: []}}\n" + one(", seams: {W: function}"), "services: {a: {image: x}, container: {image: x}}\n", nil,
			"definition.placement-not-legal", "container", setAt("/targets/t/seams/X", "container"), "definition.language-required t {entry container language}"},
		{"placement: an entry that is not on the target", "entries: {a: {language: rust}, b: {}}\nseams: {W: {provider: a, callers: [a]}, X: {provider: b, callers: []}}\n" + one(", entries: {a: container}, seams: {W: function}"), both, nil,
			"definition.placement-not-legal", "container", setAt("/targets/t/seams/X", "external"), "definition.language-required t {entry b language}"},

		{"entry renamed: it runs elsewhere, and another is a container", "entries: {a: {}, b: {}}\ntargets: {t: {runtime: aws, region: r, entries: {no: external}}}\n", "", nil,
			"definition.unknown-reference", nil, setAt("/targets/t/entries/b", "container"), "compose.required t {target t compose}"},
		{"entry renamed: it provides a wagon that is placed apart", "entries: {a: {}}\nseams: {W: {callers: []}}\n" + one(", entries: {no: external}, seams: {}"), both, nil,
			"definition.unknown-reference", nil, setAt("/targets/t/seams/W", "external"), "definition.language-required t {entry a language}"},
		{"wagon renamed: it runs elsewhere, and an entry is a container", "entries: {b: {language: go}}\nseams: {W: {}}\ntargets: {t: {runtime: aws, region: r, entries: {}, seams: {No: external}}}\n", "", nil,
			"definition.unknown-reference", nil, setAt("/targets/t/entries/b", "container"), "compose.required t {target t compose}"},
		{"resource renamed: credentials with nothing managed", "entries: {a: {}}\n" + q + "targets: {t: {" + onCompose + ", region: r, composition: {no: oss-local}}}\n", both, nil,
			"definition.unknown-reference", nil, setAt("/targets/t/creds_passthrough", true), "definition.passthrough-invalid t {target t creds_passthrough}"},
		{"resource renamed: two wagons with the name of an engine that it does not have", "entries: {a: {language: go}}\nresources: {q: {type: queue}}\nseams: {X: {callers: [], service_name: rabbitmq}, Y: {callers: [], service_name: rabbitmq}}\n" + one(", composition: {no: oss-local}, seams: {X: container}"), both, nil,
			"definition.unknown-reference", nil, setAt("/targets/t/seams/Y", "container"), "definition.name-collision t {wagon Y service_name}"},

		{"port: another trigger", "entries: {a: {triggers: [{http: {}}, {http: {port: 80}}]}}\n" + composeOnly, "services: {a: {image: x, expose: [80, 81, '${P}']}}\n", nil,
			"compose.port", json.Number("9000"), setAt("/entries/a/triggers/1/http/port", json.Number("9001")), "compose.undecided t {trigger a http}"},

		{"path: a wagon that the entry had no part in gets it as its provider", "entries: {a: {path: gone, language: go}, c: {path: here, language: go}, d: {path: here, language: go}}\nseams: {X: {provider: c, callers: [d]}}\n" + one(""), "services: {a: {image: x}, c: {image: x}, d: {image: x}}\n", []string{"here/x", "other/x"},
			"source.path-missing", "other", setAt("/seams/X/provider", "a"), "definition.interface-required  {wagon X interface}"},
		{"path: a wagon gets another provider, and the entry has no part in it any more", "entries: {a: {path: gone, language: go}, c: {path: here, language: go}}\nseams: {W: {provider: a, callers: [c], interface: i}}\n" + one(", entries: {}, seams: {W: container}"), "services: {a: {image: x}}\n", []string{"here/x", "other/x"},
			"source.path-missing", "other", setAt("/seams/W/provider", "c"), "compose.service-missing t {wagon W service}"},
		{"language: a language with no SDK for another entry", "entries: {a: {language: go}, b: {language: go}}\nseams: {W: {provider: a, callers: [b, no], interface: i}, X: {provider: b, callers: [], interface: i}}\n" + composeOnly, both, nil,
			"definition.unknown-reference", "a", setAt("/entries/b/language", "kotlin"), "definition.language-no-sdk  {entry b language}"},
		{"language: the entry comes to call a wagon of other code", "entries: {a: {}, c: {language: go}}\nseams: {W: {provider: a, callers: []}, Y: {provider: c, callers: []}}\n" + one(", seams: {W: external, Y: external}"), "services: {a: {image: x}, c: {image: x}}\n", nil,
			"definition.language-required", "kotlin", setAt("/seams/Y/callers", []any{"a"}), "definition.interface-required  {wagon Y interface}"},
		{"path: a later wagon gets a name of its own, where an earlier one keeps the shared one", "entries: {a: {path: gone, language: go}, b: {path: gone, language: go}, c: {path: here, language: go}}\n" +
			"seams: {U: {provider: c, callers: [], service_name: s}, W: {provider: b, callers: [a], interface: i, service_name: s}, X: {provider: c, callers: [], service_name: s}}\n" + one(", seams: {U: container, W: container, X: container}"), "include: [o.yaml]\nservices: {a: {image: x}, b: {image: x}, c: {image: x}}\n", []string{"here/x"},
			"source.path-missing", "here", setAt("/seams/X/service_name", "y"), "compose.undecided t {wagon X service_name}"},
		{"path: a later wagon gets another provider, where an earlier one keeps the shared one", "entries: {a: {path: gone, language: go}, b: {path: gone, language: go}, c: {path: here, language: go}}\n" +
			"seams: {U: {provider: b, callers: []}, W: {provider: b, callers: [a], interface: i}, X: {provider: b, callers: []}}\n" + one(", entries: {}, seams: {U: container, W: container, X: container}"), "services: {o: {image: x}}\n", []string{"here/x"},
			"source.path-missing", "here", setAt("/seams/X/provider", "c"), "compose.service-missing t {wagon X service}"},
		{"path: the later wagon collides with an earlier one all the same", "entries: {a: {path: gone, language: go}, c: {path: here, language: go}}\n" +
			"seams: {U: {provider: c, callers: [], service_name: s}, W: {provider: a, callers: [c], interface: i, service_name: s}, X: {provider: c, callers: [], service_name: s}}\n" + one(", seams: {U: container, W: container}"), "services: {a: {image: x}, c: {image: x}}\n", []string{"here/x"},
			"source.path-missing", "here", setAt("/targets/t/seams/X", "container"), "definition.name-collision t {wagon X service_name}"},
		{"service name: the later wagon collides with an earlier one all the same", "entries: {c: {language: go}}\nseams: {V: {callers: [], service_name: w}, " + longName + ": {callers: []}, X: {callers: [], service_name: w}}\n" +
			one(", seams: {V: container, "+longName+": container}"), alone, nil,
			"definition.invalid-name", "w", setAt("/targets/t/seams/X", "container"), "definition.name-collision t {wagon X service_name}"},
	}
}

// A fix with an edit that no fix makes is refused for that edit, whatever its leads say
// of the finding that the edit brings.
func TestExtraEditIsRefused(t *testing.T) {
	for _, c := range extraCases() {
		t.Run(c.name, func(t *testing.T) {
			from, about, fixes := fixesOf(t, head+c.text, inputCase{compose: c.compose, files: c.files}.inputs(), c.code)
			i := slices.IndexFunc(fixes, func(f Fix) bool { return c.written == nil || f.Edits[0].Value == c.written })
			if i < 0 {
				t.Fatalf("the value %v is not tried", c.written)
			}
			fix := fixes[i]
			if err := from.follow(t, about, fix, nil); err != nil {
				t.Fatalf("the control: %v", err)
			}
			brought := from.placesOf(t, c.brings, c.extra)
			for _, there := range []map[standing]bool{from.placesOf(t, c.brings), from.placesOf(t, c.brings, fix.Edits...)} {
				for at := range there {
					delete(brought, at)
				}
			}
			if len(brought) == 0 {
				t.Fatalf("the extra edit alone does not bring %s", c.brings)
			}
			more := fix
			more.Edits = append(slices.Clone(fix.Edits), c.extra)
			if err := from.follow(t, about, more, nil); err == nil || err.Error() != noFixMakes+c.extra.Pointer {
				t.Errorf("not refused for the extra edit: %v", err)
			}
		})
	}
}

// placesOf returns where the findings of an identity stand once some edits are made.
func (s start) placesOf(t *testing.T, id string, edits ...edit.Edit) map[standing]bool {
	t.Helper()
	tree, fault := edit.Apply(s.tree, edits...)
	if fault != nil {
		t.Fatalf("the edits cannot be made: %+v", *fault)
	}
	next, refused := load.Definition("caravan.yaml", asJSON(t, tree))
	if next.Definition == nil {
		t.Fatalf("the schema refuses the result: %s", refused.Text())
	}
	out := map[standing]bool{}
	for _, f := range Check(next.Definition, s.in, s.selected).Findings {
		if identity(f) == id {
			out[standingOf(f)] = true
		}
	}
	return out
}

// The fixes that the type allows, and those that it does not.
func TestShapeOfAFix(t *testing.T) {
	tree := treeOf(loaded(t, head+"entries: {a: {uses: [q, q, q]}, b: {}}\nresources: {q: {type: queue}}\ntargets: {t: {"+onCompose+", entries: {no: container, b: external}, composition: {no: {mode: oss-local}}}}\n"))
	remove, set := takenOut, setAt
	add := edit.Edit{Action: edit.Add, Pointer: "/entries/a/uses", Value: "q"}
	const no, a, uses, backend = "/targets/t/entries/no", "/targets/t/entries/a", "/entries/a/uses", "/targets/t/backend"
	whole, none := map[string]any{"mode": "oss-local"}, edit.Freeze(map[string]any{})
	for _, c := range []struct {
		name  string
		edits []edit.Edit
		wrong string // the pointer of the edit that no fix makes, or empty
	}{
		{"a part is taken out", []edit.Edit{remove(no)}, ""},
		{"a value is set", []edit.Edit{set(a, "container")}, ""},

		{"an item is added", []edit.Edit{add}, add.Pointer},
		{"two values are set", []edit.Edit{set(a, "container"), set("/entries/b/singleton", true)}, "/entries/b/singleton"},
		{"two parts are taken out", []edit.Edit{remove(no), remove("/targets/t/entries/b")}, "/targets/t/entries/b"},
		{"a value is set, and then a part taken out", []edit.Edit{set(a, "container"), remove(no)}, no},
		{"another name that the fix does not state", []edit.Edit{remove(no), set(a, "container")}, a},
	} {
		shaped(t, c.name, tree, Fix{Edits: c.edits}, c.wrong)
	}
	for _, c := range []struct {
		name  string
		edits []edit.Edit
		wrong string
	}{
		{"a member gets another name", []edit.Edit{remove(no), set(a, "container")}, ""},
		{"a member with parts gets another name", []edit.Edit{remove("/targets/t/composition/no"), set("/targets/t/composition/q", edit.Freeze(whole))}, ""},

		{"another name and another value", []edit.Edit{remove(no), set(a, "external")}, a},
		{"another name, in place of a member that is there", []edit.Edit{remove("/targets/t/entries/b"), set(no, "external")}, no},
		{"the same name", []edit.Edit{remove(no), set(no, "container")}, no},
		{"a member of another map", []edit.Edit{remove(no), set("/targets/t/seams/a", "container")}, "/targets/t/seams/a"},
		{"a part inside a member", []edit.Edit{remove(no), set(a+"/b", "container")}, a + "/b"},
		{"a member that is not there", []edit.Edit{remove("/targets/t/entries/c"), set(a, "container")}, a},
		{"a member of a map that is in no target", []edit.Edit{remove("/entries/b"), set("/entries/c", map[string]any{})}, "/entries/c"},
		{"another name, and one more value", []edit.Edit{remove(no), set(a, "container"), set("/entries/b/singleton", true)}, "/entries/b/singleton"},
	} {
		shaped(t, c.name, tree, Fix{Renames: true, Edits: c.edits}, c.wrong)
	}
	for _, c := range []struct {
		name  string
		edits []edit.Edit
		wrong string
	}{
		{"one change", []edit.Edit{remove(no)}, ""},
		{"two changes", []edit.Edit{set(a, "container"), set("/entries/b/singleton", true)}, ""},
		{"a part is taken out, and another one set", []edit.Edit{remove(no), set(a, "external")}, ""},
		{"a map is made, with two members", []edit.Edit{set(backend, none), set(backend+"/bucket", "b"), set(backend+"/lock_table", "l")}, ""},
		{"a map with members is made, with one more", []edit.Edit{set(backend, edit.Freeze(map[string]any{"bucket": "b"})), set(backend+"/lock_table", "l"), remove(no)}, ""},
		{"two items are taken out, the later one first", []edit.Edit{remove(uses + "/2"), remove(uses + "/0")}, ""},

		{"an item is added as well", []edit.Edit{remove(no), add}, add.Pointer},
		{"a value is set twice", []edit.Edit{set(a, "container"), set(a, "external")}, a},
		{"a part is taken out and set again", []edit.Edit{remove(no), set(no, "external")}, no},
		{"two items are taken out, the earlier one first", []edit.Edit{remove(uses + "/0"), remove(uses + "/2")}, uses + "/2"},
		{"a member that the map was made with", []edit.Edit{set(backend, edit.Freeze(map[string]any{"bucket": "b"})), set(backend+"/bucket", "c")}, backend + "/bucket"},
		{"a member of a map that was made before another change", []edit.Edit{set(backend, none), remove(no), set(backend+"/bucket", "b")}, backend + "/bucket"},
		{"a part inside a member of a map that is made", []edit.Edit{set(backend, none), set(backend+"/bucket/x", "b")}, backend + "/bucket/x"},
		{"a member is taken out of a map that is made", []edit.Edit{set(backend, none), remove(backend + "/bucket")}, backend + "/bucket"},
		{"a map in place of what was set in it", []edit.Edit{set("/targets/t/composition/no/variant", "redis"), set("/targets/t/composition/no", none)}, "/targets/t/composition/no"},
	} {
		shaped(t, c.name, tree, Fix{Class: Equal, Edits: c.edits}, c.wrong)
	}

	one, effect := []edit.Edit{set(a, "container")}, listOf(Effect{NotShown, OfResource, SameID, SameTarget})
	for _, c := range []struct {
		name string
		f    Fix
		want string
	}{
		{"no edits", Fix{}, "no edit"},
		{"half of another name", Fix{Renames: true, Edits: []edit.Edit{remove(no)}}, "no other name"},
		{"equal with an effect", Fix{Class: Equal, Edits: one, Effects: effect}, "1 effects"},
		{"nearest with none", Fix{Class: Nearest, Edits: one}, "0 effects"},
		{"nearest", Fix{Class: Nearest, Edits: one, Effects: effect}, ""},
		{"a rule's with an effect", Fix{Edits: one, Effects: effect}, ""},
		{"targets that no effect is on", Fix{Class: Nearest, Edits: one, Effects: effect, On: listOf("t")}, "lists 1 targets"},
		{"an effect on listed targets, and none listed", Fix{Class: Nearest, Edits: one, Effects: listOf(Effect{NotShown, OfResource, SameID, ListedTarget})}, "lists 0 targets"},
		{"a choice", Fix{Edits: one, Choices: listOf(Choice{What: "x"})}, ""},
		{"a choice for what is taken out", Fix{Edits: []edit.Edit{remove(no)}, Choices: listOf(Choice{What: "x"})}, "a choice for the edit 0"},
		{"a choice for an edit that is not there", Fix{Edits: one, Choices: listOf(Choice{Edit: 1})}, "a choice for the edit 1"},
		{"two choices for one edit", Fix{Edits: one, Choices: listOf(Choice{}, Choice{})}, "a choice for the edit 0"},
	} {
		if err := shapeOf(tree, c.f); c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// shaped checks that a fix is allowed, or that it is refused for the edit at a pointer.
func shaped(t *testing.T, name string, tree any, f Fix, wrong string) {
	t.Helper()
	if err := shapeOf(tree, f); wrong == "" && err != nil || wrong != "" && (err == nil || err.Error() != noFixMakes+wrong) {
		t.Errorf("%s: %v", name, err)
	}
}

// One edit can write a value that holds more than the part that the fix is about. It has
// the shape of a fix and is refused for what it changes.
func TestWideEditIsRefused(t *testing.T) {
	const (
		queue    = "resources: {q: {type: queue}}\n"
		services = "services: {a: {image: x, expose: [80, 81]}}\n"
	)
	for _, c := range []struct {
		name, text, code string
		written          any       // the value that the fix writes
		wide             edit.Edit // in place of the edit of the fix
		first, second    string    // the parts that it changes
	}{
		{"an entry with its language and one more key", "entries: {a: {}}\nseams: {W: {callers: []}}\ntargets: {t: {" + onCompose + ", seams: {W: container}}}\n", "definition.language-required", "kotlin",
			setAt("/entries/a", map[string]any{"language": "kotlin", "singleton": true}), "/entries/a/language", "/entries/a/singleton"},
		{"all wagons, one of them without its interface", "entries: {a: {}}\nseams: {W: {provider: no, callers: []}, X: {callers: [], interface: i}}\n" + composeOnly, "definition.unknown-reference", "a",
			setAt("/seams", map[string]any{"W": map[string]any{"provider": "a", "callers": []any{}}, "X": map[string]any{"callers": []any{}}}), "/seams/W", "/seams/X"},
		{"a list with an item set and one more", "entries: {a: {uses: [no]}}\n" + queue + composeOnly, "definition.unknown-reference", "q",
			setAt("/entries/a/uses", []any{"q", map[string]any{"resource": "q", "access": "consumer"}}), "/entries/a/uses/0", "/entries/a/uses/1"},
		{"a list with two items changed", "entries: {a: {triggers: [{queue: {from: no}}, {http: {port: 80}}]}}\n" + queue + composeOnly, "definition.unknown-reference", "q",
			setAt("/entries/a/triggers", []any{map[string]any{"queue": map[string]any{"from": "q"}}, map[string]any{"http": map[string]any{"port": json.Number("81")}}}), "/entries/a/triggers/0", "/entries/a/triggers/1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			from, about, fixes := fixesOf(t, head+c.text, inputCase{compose: services}.inputs(), c.code)
			i := slices.IndexFunc(fixes, func(f Fix) bool { return f.Edits[0].Value == c.written })
			if i < 0 {
				t.Fatalf("the value %v is not tried", c.written)
			}
			if err := from.follow(t, about, fixes[i], nil); err != nil {
				t.Fatalf("the control: %v", err)
			}
			wide := fixes[i]
			wide.Edits = []edit.Edit{c.wide}
			if err := from.follow(t, about, wide, nil); err == nil || err.Error() != "the fix changes more than one part: "+c.first+", "+c.second {
				t.Errorf("not refused for the two parts: %v", err)
			}
		})
	}
}

// Each way in which a fix changes a definition is a change of one part.
func TestPartThatAFixChanges(t *testing.T) {
	for _, c := range []struct{ name, text, code, part string }{
		{"a member is added", "entries: {a: {}}\nseams: {W: {callers: []}}\ntargets: {t: {" + onCompose + ", seams: {W: container}}}\n", "definition.language-required", "/entries/a/language"},
		{"a member is taken out", "entries: {a: {uses: [v], singleton: false}}\nresources: {v: {type: volume, size_gib: 1}}\n" + composeOnly, "definition.key-without-effect", "/entries/a/singleton"},
		{"a scalar is replaced", "entries: {a: {}}\nseams: {W: {provider: no, callers: []}}\n" + composeOnly, "definition.unknown-reference", "/seams/W/provider"},
		{"a map is replaced by a scalar", "entries: {a: {uses: [{resource: s, access: read}]}}\nsecrets: {s: {}}\n" + composeOnly, "definition.access-not-allowed", "/entries/a/uses/0"},
		{"an item is taken out", "entries: {a: {uses: [q, q]}}\nresources: {q: {type: queue}}\n" + composeOnly, "definition.duplicate-item", "/entries/a/uses"},
		{"callers are taken out", "entries: {a: {path: a}, b: {path: b}, c: {path: a}, d: {path: d}}\nseams: {W: {provider: a, callers: [b, a, d, c], interface: i}}\n" + composeOnly, "definition.caller-outside-code-set", "/seams/W/callers"},
		{"a member gets another name", "entries: {a: {}}\ntargets: {t: {" + onCompose + ", entries: {no: external}}}\n", "definition.unknown-reference", "/targets/t/entries/a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := inputCase{compose: "services: {a: {image: x}, b: {image: x}, c: {image: x}, d: {image: x}}\n"}.inputs()
			from, about, fixes := fixesOf(t, head+c.text, in, c.code)
			if err := from.follow(t, about, fixes[0], nil); err != nil {
				t.Error(err)
			}
			tree, fault := edit.Apply(from.tree, fixes[0].Edits...)
			if fault != nil {
				t.Fatalf("it cannot be made: %+v", *fault)
			}
			if part, err := changedPart(from.tree, tree); err != nil || part != c.part {
				t.Errorf("it changes %q, not %q: %v", part, c.part, err)
			}
		})
	}
}

// What two trees can differ in beside one part.
func TestMoreThanOnePart(t *testing.T) {
	type m = map[string]any
	type l = []any
	const several = "the fix changes more than one part: "
	for _, c := range []struct {
		name          string
		before, after any
		want          string
	}{
		{"nothing", m{"a": l{"x"}}, m{"a": l{"x"}}, "the fix changes nothing"},
		{"two members far apart", m{"a": m{"b": "x"}, "c": m{"d": "x"}}, m{"a": m{"b": "y"}, "c": m{"d": "y"}}, several + "/a, /c"},
		{"another name and another value", m{"a": "x"}, m{"b": "y"}, several + "/a, /b"},
		{"another name in another map", m{"p": m{"a": "x"}, "q": m{}}, m{"p": m{}, "q": m{"a": "x"}}, several + "/p, /q"},
		{"two new members", m{}, m{"a/b": "x", "c": "x"}, several + "/a~1b, /c"},
		{"an item more", m{"a": l{"x"}}, m{"a": l{"x", "y"}}, several + "/a/1"},
		{"an item out and another changed", l{"x", "y", "z"}, l{"x", "w"}, several + "/1, /2"},
		{"items in another order", l{"x", "y"}, l{"y", "x"}, several + "/0, /1"},
		{"three items", l{"x", "y", "z"}, l{"1", "2", "3"}, several + "/0, /1, /2"},
	} {
		if part, err := changedPart(c.before, c.after); err == nil || err.Error() != c.want {
			t.Errorf("%s: %q, %v", c.name, part, err)
		}
	}
}
