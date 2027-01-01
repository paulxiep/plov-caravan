package resolve

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// relationCase is a fix with a lead about a wagon that a relation picks out. The fix
// leads to that finding, and to nothing it does not announce. With one more edit, which
// it does not tell of, it leads to the same finding about a wagon that the relation
// leaves out.
type relationCase struct {
	name, text, compose string
	fixed, chosen       string // the code that is mended, and the value the author chooses
	lead                Lead
	about               string // the wagon that the lead is about
	extra               edit.Edit
	other, on           string // the wagon that is left out, and the target
}

func setAt(pointer string, v any) edit.Edit {
	return edit.Edit{Action: edit.Set, Pointer: pointer, Value: v}
}

func takenOut(pointer string) edit.Edit { return edit.Edit{Action: edit.Remove, Pointer: pointer} }

// For the language that the entry a gets. It calls Y, which a caller without an SDK
// makes need its interface. It provides W and Z, and calls V, which needs its interface
// whatever the language is. It has nothing to do with X.
const languageText = head + "entries: {a: {path: here}, b: {path: other, language: kotlin}, c: {path: here, language: go}, d: {path: here, language: kotlin}}\n" +
	"seams: {V: {provider: b, callers: [a], interface: i}, W: {provider: a, callers: []}, X: {provider: b, callers: [b], interface: i}, Y: {provider: c, callers: [a]}, Z: {provider: a, callers: [d], interface: i}}\n" +
	"targets: {t: {" + onCompose + ", entries: {}, seams: {V: external, W: container}}}\n"

// For another path of the entry a, which shares one with b before the fix, and has the
// one of c after it. The wagons R and S have nothing to do with a.
const (
	pathEntries = "entries: {a: {path: gone, language: go}, b: {path: gone, language: go}, c: {path: here, language: go}, d: {path: here, language: go}, e: {path: other, language: go}}\n"
	// The wagon is called from outside its provider's code once a has another path.
	dividing = head + pathEntries + "seams: {R: {provider: c, callers: [d]}, S: {provider: c, callers: [d], interface: i}, "
	// The wagon is called from outside its provider's code until then.
	joining = head + pathEntries + "seams: {R: {provider: e, callers: [c], interface: i, service_name: x}, "
)

const longName = "Waaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func relationCases() []relationCase {
	const (
		missing  = "source.path-missing"
		apart    = "targets: {t: {" + onCompose + ", entries: {}, seams: {W: external, R: external}}}\n"
		within   = "targets: {t: {" + onCompose + ", entries: {}}}\n"
		services = "services: {b: {image: x}, c: {image: x}}\n"
	)
	placed := func(wagons string) string {
		return "targets: {t: {" + onCompose + ", entries: {}, seams: {" + wagons + "}}}\n"
	}
	path, language, name := leadsOf.Path, leadsOf.Language, leadsOf.ServiceName
	lead := func(table []Lead, id LeadID, code, part string) Lead {
		i := slices.IndexFunc(table, func(l Lead) bool { return l.ID == id && l.Code.String() == code && l.Part == part })
		if i < 0 {
			return Lead{}
		}
		return table[i]
	}
	needed := lead(language, CalledID, "definition.interface-required", "interface")
	divided := lead(path, DividedID, "definition.interface-required", "interface")
	outside := lead(path, DividedID, "definition.caller-outside-code-set", "callers")
	served := lead(path, JoinedID, "compose.service-missing", "service")
	named := lead(path, JoinedID, "definition.name-collision", "service_name")
	namesake := lead(path, JoinedNameID, "definition.name-collision", "service_name")
	left := lead(path, DividedNameID, "compose.undecided", "service_name")
	next := lead(path, DividedProviderID, "compose.service-missing", "service")
	written := lead(name, WrittenNameID, "definition.name-collision", "service_name")

	joined := func(wagon string) string {
		return joining + "W: {" + wagon + ", interface: i}}\n" + placed("R: container, W: container")
	}
	return []relationCase{
		{"a wagon that the entry has no part in", languageText, services, "definition.language-required", "kotlin", needed, "Y", takenOut("/seams/X/interface"), "X", ""},
		{"a wagon that the entry provides and does not call", languageText, services, "definition.language-required", "kotlin", needed, "Y", takenOut("/seams/Z/interface"), "Z", ""},
		{"a wagon that it calls, and that needed its interface before", languageText, services, "definition.language-required", "kotlin", needed, "Y", takenOut("/seams/V/interface"), "V", ""},

		{"the provider gets other code than a caller", dividing + "W: {provider: a, callers: [b]}}\n" + apart, services, missing, "here", divided, "W",
			setAt("/entries/d/path", "other"), "R", ""},
		{"a caller gets other code than the provider", dividing + "W: {provider: b, callers: [a]}}\n" + apart, services, missing, "here", divided, "W",
			setAt("/entries/d/path", "other"), "R", ""},
		{"the provider gets other code, in the callers' process", dividing + "W: {provider: a, callers: [b], interface: i}}\n" + within, services, missing, "here", outside, "W",
			setAt("/seams/S/callers", []any{"b"}), "S", "t"},
		{"a caller gets other code, in its process", dividing + "W: {provider: b, callers: [a], interface: i}}\n" + within, services, missing, "here", outside, "W",
			setAt("/seams/S/callers", []any{"b"}), "S", "t"},

		{"the provider gets the code of its caller", joined("provider: a, callers: [c]"), "services: {b: {image: x}}\n", missing, "here", served, "W",
			setAt("/entries/e/path", "here"), "R", "t"},
		{"a caller gets the code of the provider", joined("provider: d, callers: [a]"), "services: {b: {image: x}}\n", missing, "here", served, "W",
			setAt("/entries/e/path", "here"), "R", "t"},
		{"a service with the name of an earlier one", joining + "Q: {provider: c, callers: [], service_name: s}, W: {provider: a, callers: [c], interface: i, service_name: s}}\n" + placed("Q: container, R: container, W: container"),
			"services: {a: {image: x}, c: {image: x}, e: {image: x}, x: {image: x}}\n", missing, "here", named, "W",
			setAt("/entries/e/path", "here"), "R", "t"},
		{"a later service with the name", joining + "W: {provider: a, callers: [c], interface: i, service_name: s}, X: {provider: c, callers: [], service_name: s}, Y: {provider: c, callers: []}, Z: {provider: c, callers: []}}\n" +
			placed("W: container, X: container, Y: container, Z: container"), "services: {a: {image: x}, c: {image: x}}\n", missing, "here", namesake, "X",
			setAt("/seams/Z/service_name", "y"), "Z", "t"},
		{"a later service, once the name is left to it", dividing + "W: {provider: a, callers: [b], interface: i, service_name: s}, X: {provider: c, callers: [], service_name: s}, Y: {provider: c, callers: [], service_name: z}, Z: {provider: c, callers: []}}\n" +
			placed("W: container, X: container, Y: container, Z: container"), "include: [o.yaml]\nservices: {a: {image: x}, c: {image: x}}\n", missing, "here", left, "X",
			setAt("/seams/Y/service_name", "y"), "Z", "t"},
		{"a later wagon of the provider", dividing + "W: {provider: b, callers: [a], interface: i}, X: {provider: b, callers: []}, Y: {provider: c, callers: []}, Z: {provider: c, callers: []}}\n" +
			placed("W: container, X: container, Y: container, Z: container"), "services: {o: {image: x}}\n", missing, "here", next, "X",
			setAt("/targets/t/seams/Y", "external"), "Z", "t"},

		{"a name that the fix does not write", head + "entries: {c: {language: go}}\nseams: {" + longName + ": {}, X: {service_name: w}, Y: {}, Z: {}}\n" +
			placed(longName+": container, X: container, Y: container, Z: container"), alone, "definition.invalid-name", "w", written, "X",
			setAt("/seams/Z/service_name", "y"), "Z", "t"},
		{"the name that it writes, where the wagon has no service", head + "entries: {c: {language: go}}\nseams: {" + longName + ": {}, X: {service_name: w}, Y: {}}\n" +
			"targets: {t: {" + onCompose + ", seams: {" + longName + ": container, X: container}}, u: {" + onCompose + ", seams: {X: container, Y: container}}}\n", alone, "definition.invalid-name", "w", written, "X",
			setAt("/seams/Y/service_name", "w"), "Y", "u"},
	}
}

// fixOf returns the definition of a case and the fix with the value the author chooses.
func (c relationCase) fixOf(t *testing.T) (start, Finding, Fix) {
	t.Helper()
	in := inputCase{compose: c.compose, files: []string{"here/x", "other/x"}}.inputs()
	from, about, fixes := fixesOf(t, c.text, in, c.fixed)
	i := slices.IndexFunc(fixes, func(f Fix) bool { return f.Edits[0].Value == c.chosen })
	if i < 0 {
		t.Fatalf("the value %s is not tried", c.chosen)
	}
	return from, about, fixes[i]
}

// A fix leads to a finding about a wagon that its relation picks out, and says so. It
// is refused without the lead.
func TestLeadOfARelation(t *testing.T) {
	for _, c := range relationCases() {
		t.Run(c.name, func(t *testing.T) {
			from, about, fix := c.fixOf(t)
			i := slices.Index(fix.Leads.items, c.lead)
			if i < 0 {
				t.Fatalf("the fix has no lead %+v", c.lead)
			}
			var seen leadsSeen
			if err := from.follow(t, about, fix, &seen); err != nil {
				t.Fatal(err)
			}
			if seen.seen[&fix.Leads.items[i]] == nil {
				t.Errorf("the lead does not come true: %+v", c.lead)
			}
			quiet := fix
			quiet.Leads = listOf(slices.Delete(slices.Clone(fix.Leads.items), i, i+1)...)
			refusedFor(t, from.follow(t, about, quiet, nil), c.lead.Code.String(), "{wagon "+c.about+" "+c.lead.Part+"}")
		})
	}
}

// The same finding about a wagon that the relation leaves out is refused. That wagon is
// changed by an edit that the fix does not tell of.
func TestLeadOutsideARelation(t *testing.T) {
	for _, c := range relationCases() {
		t.Run(c.name, func(t *testing.T) {
			from, about, fix := c.fixOf(t)
			more := fix
			more.Edits = append(slices.Clone(fix.Edits), c.extra)
			refusedFor(t, from.followAnyEdits(t, about, more, nil), c.lead.Code.String(), "{wagon "+c.other+" "+c.lead.Part+"}", `target "`+c.on+`"`)
		})
	}
}

// related writes a definition with many wagons between entries that share paths, few of
// which are there, and with few names of services.
func (m making) related() string {
	entry := func() string {
		return members("path", m.one("gone", "gone", "here", "here", "other"), "language", m.one("", "go", "go", "go", "kotlin"), "uses", m.sometimes(20, "[k, l]"))
	}
	wagon := func() string {
		return members(
			"provider", m.one("a", "a", "b", "c", "d"),
			"callers", m.one("", "[]", "[a]", "[b]", "[c]", "[a, b]", "[a, c]", "[b, d]"),
			"interface", m.one("", "i", "i"),
			"service_name", m.one("", "", "w", "x", "redis"))
	}
	names := []string{"U", "V", longName, "X", "Y", "Z"}
	var wagons, targets []string
	for _, name := range names {
		wagons = append(wagons, name, wagon())
	}
	for _, target := range []string{"t", "u"} {
		var placed []string
		for _, name := range names {
			placed = append(placed, name, m.one("", "inproc", "container", "container", "container"))
		}
		targets = append(targets, target, "{"+onCompose+", entries: {}, seams: "+members(placed...)+"}")
	}
	return head + "entries: " + members("a", entry(), "b", entry(), "c", entry(), "d", entry()) + "\nresources: {q: {type: cache}}\n" + twoSecrets + "seams: " +
		members(wagons...) + "\ntargets: " + members(targets...) + "\n"
}

// In definitions made at random, a path, a language and a name of a service lead to
// nothing that a relation leaves out, and each lead with a relation comes true.
func TestRelationsOfAnyDefinition(t *testing.T) {
	relation := func(l Lead) bool { return l.ID >= CalledID }
	only := func(f Fix) bool { return slices.ContainsFunc(f.Leads.items, relation) }
	made, failed := 0, 0
	var leads leadsSeen
	for seed := range uint64(500) {
		m := making{rand.New(rand.NewPCG(seed, 2))}
		c := inputCase{text: m.related(), files: []string{"here/x", "other/go.mod"},
			compose: m.sometimes(50, "include: [o.yaml]\n") + "services: " + members("o", "{image: x}", "b", m.sometimes(50, "{image: x}"), "c", m.sometimes(50, "{image: x}"), "y", m.sometimes(20, "{image: x}")) + "\n"}
		followAll(t, startOf(t, c.text, c.inputs()), only, &leads, func(f Finding, one Fix, err error) {
			made++
			if err != nil {
				if failed++; failed <= 5 {
					t.Errorf("seed %d: %s\nthe fix %+v: %v\n%s%s", seed, f.Diagnostic.Text(), one.Edits, err, c.text, c.compose)
				}
			}
		})
	}
	t.Logf("%d fixes made, and %d failed", made, failed)
	for name, table := range map[string][]Lead{"Path": leadsOf.Path, "Language": leadsOf.Language, "ServiceName": leadsOf.ServiceName} {
		for i, l := range table {
			one := leads.seen[&table[i]]
			if !relation(l) {
				continue
			}
			// What leads to a refusal is the same for every kind of fix, and the definitions here
			// have few of the things that are refused. See TestEveryFixWorks.
			if one == nil && strings.HasPrefix(l.Code.String(), "target.") {
				continue
			}
			if one == nil {
				t.Errorf("no definition shows the lead of %s %+v", name, l)
				continue
			}
			t.Logf("%s, relation %d: %s about %q %d times", name, l.ID, l.Code, l.Part, one.times)
		}
	}
}
