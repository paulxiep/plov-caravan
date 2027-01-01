package resolve

import (
	"slices"
	"testing"
)

// Which wagon settings a unit gets: one setting, with an entry for each wagon that it calls.
func TestGivenWagonSettings(t *testing.T) {
	const (
		one      = "entries: {web: {path: app, language: go}}\nseams: {Inner: {}, Outer: {}}\n"
		apart    = "entries: {web: {path: web, language: go}, billing: {path: billing, language: go}, batch: {path: batch, language: go}}\nseams: {Pay: {provider: billing, interface: pay.json, callers: [web, batch]}}\n"
		together = "entries: {web: {path: app, language: go}, worker: {path: app, language: go}}\nseams: {Front: {provider: web, callers: [worker]}, Back: {provider: worker, callers: [web]}}\n"
	)
	for _, c := range []struct {
		name, text, target string
		units              map[string][]string // the settings of every unit
		seams              []string
	}{
		{"two wagons in process", one + givenLocal, "local", map[string][]string{
			"web": {"CARAVAN_RPC_PEERS peers Inner:inproc Outer:inproc | peers"},
		}, []string{"Inner of web inproc for web", "Outer of web inproc for web"}},
		{"one in process, one in a container", one + "targets: {local: {runtime: docker-compose, seams: {Outer: container}}}\n", "local", map[string][]string{
			"web":   {"CARAVAN_RPC_PEERS peers Inner:inproc Outer:http@outer | peers"},
			"outer": {"CARAVAN_RPC_PEERS peers Inner:inproc Outer:http@outer | peers"},
		}, []string{"Inner of web inproc for web", "Outer of web container for web"}},
		{"one in process, one as a function", one + "targets: {cloud: {" + givenCloud + ", seams: {Outer: function}}}\n", "cloud", map[string][]string{
			"web":   {"CARAVAN_RPC_PEERS peers Inner:inproc Outer:function@outer | peers"},
			"outer": {"CARAVAN_RPC_PEERS peers Inner:inproc Outer:function@outer | peers"},
		}, []string{"Inner of web inproc for web", "Outer of web function for web"}},
		{"a wagon that nothing calls", "entries: {web: {path: app, language: go}}\nseams: {Outer: {callers: []}}\ntargets: {local: {runtime: docker-compose, seams: {Outer: container}}}\n", "local", map[string][]string{
			"web": nil, "outer": nil,
		}, []string{"Outer of web container for"}},

		{"served by the provider's own entry", apart + "targets: {local: {runtime: docker-compose, seams: {Pay: container}}}\n", "local", map[string][]string{
			"web": {"CARAVAN_RPC_PEERS peers Pay:http@billing | peers"}, "batch": {"CARAVAN_RPC_PEERS peers Pay:http@billing | peers"}, "billing": nil,
		}, []string{"Pay of billing container for batch web"}},
		{"a caller off the target", apart + "targets: {local: {runtime: docker-compose, entries: {web: container, billing: container}, seams: {Pay: container}}}\n", "local", map[string][]string{
			"web": {"CARAVAN_RPC_PEERS peers Pay:http@billing | peers"}, "billing": nil,
		}, []string{"Pay of billing container for web"}},

		{"a provider off the target calls another wagon", together + "targets: {local: {runtime: docker-compose, entries: {web: container}, seams: {Front: container, Back: container}}}\n", "local", map[string][]string{
			"web":   {"CARAVAN_RPC_PEERS peers Back:http@back | peers"},
			"front": {"CARAVAN_RPC_PEERS peers Back:http@back | peers"},
			"back":  {"CARAVAN_RPC_PEERS peers Front:http@front | peers"},
		}, []string{"Back of worker container for web", "Front of web container for"}},
		{"the same with the other wagon in process", together + "targets: {local: {runtime: docker-compose, entries: {web: container}, seams: {Back: container}}}\n", "local", map[string][]string{
			"web":  {"CARAVAN_RPC_PEERS peers Back:http@back | peers"},
			"back": {"CARAVAN_RPC_PEERS peers Front:inproc | peers"},
		}, []string{"Back of worker container for web", "Front of web inproc for"}},

		{"no map of entries, and an entry with the code of a wagon", "entries: {web: {path: app, language: go}, worker: {path: app, language: go}, other: {path: other, language: go}}\n" +
			"seams: {Extract: {provider: worker, callers: [web, worker]}}\n" + givenLocal, "local", map[string][]string{
			"web": {"CARAVAN_RPC_PEERS peers Extract:inproc | peers"}, "worker": {"CARAVAN_RPC_PEERS peers Extract:inproc | peers"}, "other": nil,
		}, []string{"Extract of worker inproc for web worker"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, c.text)
			givenFindings(t, r)
			got := givenBuilt(t, r, c.target)
			if len(got.Units) != len(c.units) {
				t.Errorf("the units are %q", givenUnits(got))
			}
			for name, settings := range c.units {
				givenSettings(t, givenUnit(t, got, name), settings...)
			}
			for i := range got.Seams {
				// In whichever order the callers are, they are the same ones.
				got.Seams[i].Callers = slices.Sorted(slices.Values(got.Seams[i].Callers))
			}
			same(t, givenSeams(got), c.seams)
		})
	}
}

// A wagon that callers with other code reach at its provider's entry has nothing to serve it
// where that entry is not on the target.
func TestGivenWagonWithNobodyToServeIt(t *testing.T) {
	r := givenOf(t, "entries: {web: {path: web, language: go}, billing: {path: billing, language: go}}\n"+
		"seams: {Pay: {provider: billing, interface: pay.json, callers: [web]}}\n"+
		"targets: {local: {runtime: docker-compose, entries: {web: container}, seams: {Pay: container}}, all: {runtime: docker-compose, seams: {Pay: container}}}\n")
	if r.built["local"] != nil {
		t.Error("a result was built")
	}
	givenUsable(t, r, "local", false)
	lacks := r.lacks["local"]
	if len(lacks) != 1 || lacks[0].what != lacksServingUnit || lacks[0].about.Kind != OfWagon || lacks[0].about.ID != "Pay" {
		t.Errorf("the target lacks %v", lacks)
	}
	same(t, givenUnits(givenBuilt(t, r, "all")), []string{"billing entry container", "web entry container"})
	if len(r.lacks["all"]) != 0 {
		t.Errorf("the target that has the provider lacks %v", r.lacks["all"])
	}
}

// One name is one unit on every kind of target, whether or not the serving side is a
// service of a compose file.
func TestGivenNamesOfUnits(t *testing.T) {
	for _, c := range []struct{ kind, placement string }{
		{"runtime: docker-compose", "container"}, {"runtime: docker-compose", "external"},
		{givenCloud, "container"}, {givenCloud, "external"}, {givenCloud, "function"},
	} {
		check := func(wagon, more string) Result {
			return givenOf(t, "entries: {billing: {path: app, language: go}}\nseams: {"+wagon+": {callers: []"+more+"}}\n"+
				"targets: {t: {"+c.kind+", seams: {"+wagon+": "+c.placement+"}}}\n")
		}
		collides := func(wagon, more, at string) {
			t.Run(c.kind+", "+c.placement+", "+wagon+more, func(t *testing.T) {
				r := check(wagon, more)
				givenFindings(t, r, givenFinding{code: givenNameCollision, target: "t", about: []Subject{{Kind: OfWagon, ID: wagon}}, at: []string{at}})
				same(t, givenUnits(givenBuilt(t, r, "t")), []string{"billing entry container", "billing serving-side " + c.placement})
				givenUsable(t, r, "t", false)
			})
		}
		collides("Billing", "", "/seams/Billing")
		collides("Payments", ", service_name: billing", "/seams/Payments/service_name")
		for wagon, more := range map[string]string{"Billing": ", service_name: billing-side", "BillingSide": ""} {
			t.Run(c.kind+", "+c.placement+", "+wagon+more, func(t *testing.T) {
				r := check(wagon, more)
				givenFindings(t, r)
				same(t, givenUnits(givenBuilt(t, r, "t")), []string{"billing entry container", "billing-side serving-side " + c.placement})
			})
		}
	}
	// In process there is no serving side to have the name.
	r := givenOf(t, "entries: {billing: {path: app, language: go}}\nseams: {Billing: {}}\n"+givenLocal)
	givenFindings(t, r)
	same(t, givenUnits(givenBuilt(t, r, "local")), []string{"billing entry container"})
}

// A wagon that its provider's entry serves adds no unit, so it takes no name.
func TestGivenWagonServedByEntryTakesNoName(t *testing.T) {
	for _, kind := range []string{"runtime: docker-compose", givenCloud} {
		r := givenOf(t, "entries: {web: {path: web, language: go}, billing: {path: billing, language: go}, pay: {path: pay, language: go}}\n"+
			"seams: {Pay: {provider: billing, interface: pay.json, callers: [web]}}\ntargets: {t: {"+kind+", seams: {Pay: container}}}\n")
		givenFindings(t, r)
		same(t, givenUnits(givenBuilt(t, r, "t")), []string{"billing entry container", "pay entry container", "web entry container"})
	}
}
