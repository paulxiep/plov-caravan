package resolve

import (
	"encoding/json"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
)

// The words of a hint about a port, and what each thing it offers comes to.
func TestHintsOfPorts(t *testing.T) {
	const addThis = `add the port that the trigger states to "expose" of the service, in the compose file`
	const orFile = ", or " + addThis
	const own = `state "port" as the port the code listens on`
	const among = `state "port" as the one of the service's ports that the code listens on`
	const amongOthers = ", or state it as another of the service's ports, where the code listens on that one"
	const another = ", or state it as the port the code listens on, where that is another"
	const inFile = `state the port the code listens on under "expose" of the service, in the compose file`
	const none, nine = "{}", "{port: 9}"
	for _, c := range []struct {
		http, service, hint string
		choice              string // a port of the service, for the author's choice
		leads               string // the finding that the choice can lead to
	}{
		{none, "expose: [80, 81]", `state "port" as 80 or 81`, "", ""},
		{none, "expose: [80, 81, 82]", `state "port" as 80, 81 or 82`, "", ""},
		{none, "expose: ['80-91']", among, "85", ""},
		{none, "expose: [80, '90-101']", among, "80", ""},
		{none, "expose: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11]", among, "11", ""},
		{none, "expose: &shared [80, 81]", among, "81", ""},
		{none, "expose: [80, *s ]", `state "port" as 80` + amongOthers, "4444", ""},
		{none, "expose: [80, 81, *s ]", `state "port" as 80 or 81` + amongOthers, "4444", ""},
		{none, "expose: [80, 81, 4444, *s ]", `state "port" as 80 or 81` + amongOthers, "4444", ""},
		{none, "expose: [80, 81, '${P}']", `state "port" as 80 or 81` + another, "80", "compose.undecided /entries/a/triggers/0/http/port@t"},
		{none, "expose: [80, 81], extends: b", `state "port" as 80 or 81` + another, "80", "compose.undecided /entries/a/triggers/0/http/port@t"},
		{none, "expose: ['80-91', '${P}']", own, "85", "compose.undecided /entries/a/triggers/0/http/port@t"},
		{none, "expose: ['80-91'], extends: b", own, "85", "compose.undecided /entries/a/triggers/0/http/port@t"},
		{none, "", inFile, "", ""},
		{nine, "", addThis, "", ""},
		{nine, "expose: [80]", "write 80" + orFile, "", ""},
		{nine, "expose: [80, 81]", "write 80 or 81" + orFile, "", ""},
		{nine, "expose: [80, *s ]", "write 80" + orFile, "", ""},
		{nine, "expose: ['80-91']", addThis, "", ""},
	} {
		t.Run(c.http+" "+c.service, func(t *testing.T) {
			text := head + "entries: {a: {triggers: [{http: " + c.http + "}]}}\ntargets: {t: {runtime: docker-compose}}\n"
			in := inputCase{compose: "x-s: &s 4444\nservices: {b: {image: x}, a: {image: x, " + c.service + "}}\n"}.inputs()
			r := Check(loaded(t, text), in, EveryTarget())
			if len(r.Findings) != 1 || r.Findings[0].Code.String() != "compose.port" || r.Findings[0].Diagnostic.Hint != c.hint {
				t.Fatalf("got  %s\nwant %s", r.Diagnostics.Text(), c.hint)
			}
			chosen := false
			for _, fix := range r.Findings[0].Fixes {
				if fix.Edits[0].Choose {
					chosen = true
					if c.leads == "" {
						// The words ask for a port of the service. Another one is refused where it is stated.
						other := fix
						other.Edits = []edit.Edit{fix.Edits[0].With(json.Number("9999"))}
						if err := follow(t, text, in, r.Findings[0], other); err == nil || !strings.Contains(err.Error(), "does not announce") || !strings.Contains(err.Error(), "the service does not have it") || !strings.Contains(fix.choice(0).What, "the service's ports") {
							t.Errorf("9999, for %s: %v", fix.choice(0).What, err)
						}
					}
					fix.Edits = []edit.Edit{fix.Edits[0].With(json.Number(c.choice))}
					if c.leads != "" {
						// A number that the file does not show.
						other := fix
						other.Edits = []edit.Edit{fix.Edits[0].With(json.Number("9"))}
						if err := follow(t, text, in, r.Findings[0], other); err != nil {
							t.Errorf("9: %v", err)
						}
						d := loaded(t, strings.Replace(text, "http: {}", "http: {port: 9}", 1))
						same(t, told(Check(d, in, EveryTarget()).Findings), []string{c.leads})
					}
				}
				if err := follow(t, text, in, r.Findings[0], fix); err != nil {
					t.Errorf("%+v: %v", fix.Edits, err)
				}
			}
			if chosen != (c.choice != "") {
				t.Errorf("the author chooses: %v", chosen)
			}
		})
	}
}

// At text of the definition that is read in more than one place, neither a listed port
// nor one of the author's choice is an edit of this trigger alone.
func TestHintsOfPortsAtSharedText(t *testing.T) {
	for _, service := range []string{"expose: [80, 81]", "expose: ['80-91']"} {
		r := composeText(t, "entries: {a: {triggers: [{http: &h {}}]}, b: {triggers: [{http: *h }]}}\n", "", "services: {a: {image: x, "+service+"}, b: {image: x, expose: [80]}}\n")
		if len(r.Findings) != 1 || len(r.Findings[0].Fixes) > 0 || !strings.HasSuffix(r.Diagnostics[0].Hint, "; "+display.EditReachesFurther) {
			t.Errorf("%s: got %s", service, r.Diagnostics.Text())
		}
	}
}

// Another "http" trigger that states the port already is refused before the fix as well,
// so a port leads to no second trigger that was not there.
func TestPortOfASecondTrigger(t *testing.T) {
	text := head + "entries: {a: {triggers: [{http: {port: 80}}, {http: {}}]}}\ntargets: {t: {runtime: docker-compose}}\n"
	in := inputCase{compose: "services: {a: {image: x, expose: [80, 81]}}\n"}.inputs()
	found := Check(loaded(t, text), in, EveryTarget()).Findings
	same(t, told(found), []string{"compose.port /entries/a/triggers/1/http@t", "duplicate-trigger /entries/a/triggers/1"})
	for _, f := range found {
		if f.Code.String() == "compose.port" {
			for _, fix := range f.Fixes {
				if err := follow(t, text, in, f, fix); err != nil {
					t.Errorf("%+v: %v", fix.Edits, err)
				}
			}
		}
	}
}

// The set answers as a look at every range does.
func TestPortSet(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	for range 500 {
		var ranges []portRange
		want := map[int]bool{}
		for range r.IntN(12) {
			from := 1 + r.IntN(60)
			to := from + r.IntN(1+r.IntN(8))
			ranges = append(ranges, portRange{from, to})
			for n := from; n <= to; n++ {
				want[n] = true
			}
		}
		given := fmt.Sprint(ranges)
		set := setOf(ranges)
		if set.count() != len(want) {
			t.Fatalf("%s comes to %d numbers, not %d", given, set.count(), len(want))
		}
		for n := range 75 {
			if set.holds(n) != want[n] {
				t.Fatalf("%s holds %d: %v", given, n, set.holds(n))
			}
		}
	}
}

// manyPorts is a definition with some "http" triggers of one entry, and a compose file
// whose service has some ports.
func manyPorts(t *testing.T, trigger string, triggers int, port func(int) string, ports int) (*definition.Definition, Inputs) {
	t.Helper()
	var list strings.Builder
	for i := range ports {
		list.WriteString(port(i) + ",")
	}
	d := loaded(t, head+"entries: {a: {triggers: ["+strings.Repeat("{http: "+trigger+"},", triggers)+"]}}\ntargets: {t: {runtime: docker-compose}}\n")
	return d, inputCase{compose: "services: {a: {image: x, expose: [" + list.String() + "]}}\n"}.inputs()
}

var portShapes = map[string]func(int) string{
	"one number": func(int) string { return "80" },
	"numbers":    func(i int) string { return fmt.Sprint(20000 - 2*i) },
	"ranges":     func(i int) string { return fmt.Sprintf("'%d-%d'", 50000-4*i, 50002-4*i) },
}

// What the ports of a service cost grows with the ports and with the triggers, and not
// with the two multiplied.
func TestWorkOfPorts(t *testing.T) {
	for shape, port := range portShapes {
		for _, trigger := range []string{"{port: 80}", "{port: 9}", "{}"} {
			allocated := map[[2]int]int{}
			for _, size := range [][2]int{{1, 1000}, {100, 1000}, {400, 1000}, {1, 4000}, {400, 4000}} {
				triggers, ports := size[0], size[1]
				d, in := manyPorts(t, trigger, triggers, port, ports)
				c := &check{d: d, in: in, work: &work{left: maxWork}, words: wordsFor(d)}
				c.facts = deriveFacts(d, nil, c.work)
				c.readCompose()

				before := c.work.left
				c.verdict("a")
				steps := before - c.work.left
				if least, most := ports+triggers, 2*ports*bits.Len(uint(ports))+20*triggers; steps < least || steps > most {
					t.Errorf("%s, %s, %d triggers and %d ports: %d steps, not %d to %d", shape, trigger, triggers, ports, steps, least, most)
				}

				service, _ := c.compose.file.Service("a")
				bytes := leastAllocated(d.Entries["a"].Triggers, service)
				allocated[size] = bytes
				if most := 100*ports + 200*triggers + 2000; bytes > most {
					t.Errorf("%s, %s, %d triggers and %d ports: %d bytes, more than %d", shape, trigger, triggers, ports, bytes, most)
				}
			}
			t.Logf("%s, %s: bytes by triggers and ports %v", shape, trigger, allocated)
			// What the triggers add is the same beside four times the ports.
			few, many := allocated[[2]int{400, 1000}]-allocated[[2]int{1, 1000}], allocated[[2]int{400, 4000}]-allocated[[2]int{1, 4000}]
			if many > few+4000 {
				t.Errorf("%s, %s: 399 triggers more take %d bytes beside 1000 ports, and %d beside 4000", shape, trigger, few, many)
			}
		}
	}
}

// leastAllocated returns the bytes that judging ports allocates. Something else can
// allocate meanwhile, so it is the least of a few runs.
func leastAllocated(triggers []definition.Trigger, service composefile.Service) int {
	least := -1
	for range 5 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_ = portsOf(triggers, service)
		runtime.ReadMemStats(&after)
		if n := int(after.TotalAlloc - before.TotalAlloc); least < 0 || n < least {
			least = n
		}
	}
	return least
}

// A budget that is one step short gives the one finding and no facts, and one that is
// enough gives a verdict for every trigger.
func TestBudgetOfPorts(t *testing.T) {
	rest := map[int]int{}
	for shape, port := range portShapes {
		for _, size := range [][2]int{{1, 1000}, {100, 1000}, {400, 1000}, {400, 4000}} {
			triggers, ports := size[0], size[1]
			d, in := manyPorts(t, "{port: 9}", triggers, port, ports)
			enough := sort.Search(maxWork, func(budget int) bool { return checkWithin(d, in, EveryTarget(), budget).Facts != nil })
			least := workOfPorts(ports, triggers)
			if enough < least {
				t.Errorf("%s, %v: %d steps are enough, and the ports alone take %d", shape, size, enough, least)
			}
			verdicts, edits := 0, 0
			for _, f := range checkWithin(d, in, EveryTarget(), enough).Findings {
				if f.Code.String() == "compose.port" {
					verdicts++
				}
				edits += len(f.remedy)
				for _, fix := range f.Fixes {
					edits += len(fix.Edits)
				}
			}
			// The rest is for the triggers and their findings, whatever the ports are, once
			// the edits of the hints are taken off: some ports can be listed, and some not.
			besides := enough - least - workOfEdit*edits
			if was, ok := rest[triggers]; ok && was != besides {
				t.Errorf("%s, %v: %d steps besides those for the ports and the edits, and %d beside others", shape, size, besides, was)
			}
			rest[triggers] = besides
			if verdicts != triggers {
				t.Errorf("%s, %v: %d verdicts", shape, size, verdicts)
			}
			tooLarge(t, checkWithin(d, in, EveryTarget(), enough-1))
		}
	}
	// Every port is the one stated, so that no finding uses up the budget.
	d, in := manyPorts(t, "{port: 80}", 400, portShapes["one number"], 1000)
	tooLarge(t, checkWithin(d, in, EveryTarget(), workOfPorts(1000, 400)-1))
}

// A wagon placed as a container on an "aws" target, whose provider is not on the target
// and has no service in the compose file. Where the build of such a container comes from
// is not settled in this version, so nothing asks for the service. This holds what is
// checked today.
func TestProviderWithoutAServiceOnAWS(t *testing.T) {
	text := head + "entries: {a: {language: rust}, b: {}}\nseams: {W: {provider: a, callers: []}}\n" +
		"targets: {cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, entries: {b: container}, seams: {W: container}}}\n"
	in := inputCase{compose: "services: {b: {image: x}, unrelated: {image: x}}\n"}.inputs()
	same(t, told(Check(loaded(t, text), in, EveryTarget()).Findings), nil)
	// Without any compose file one is asked for.
	same(t, told(Check(loaded(t, text), Inputs{}, EveryTarget()).Findings), []string{"compose.required /targets/cloud@cloud"})
}

// What the rules hold of the ports of a service is what the questions of the file's own
// reader say, for services with ports of every kind made at random.
func TestPortsShownAgreeWithTheFile(t *testing.T) {
	const files, each = 40, 100
	r := rand.New(rand.NewPCG(2, 2))
	number := func() int { return 1 + r.IntN(40) }
	port := func(form string) string {
		from := number()
		to := from + 1 + r.IntN(6)
		protocol := []string{"", "", "/udp", "/sctp"}[r.IntN(4)]
		switch r.IntN(12) {
		case 0:
			return "'${P}'"
		case 1:
			return "*one "
		case 2:
			return "*some "
		case 3, 4, 5:
			return fmt.Sprintf("'%d-%d%s'", from, to, protocol)
		case 6, 7:
			if form == "ports" {
				return fmt.Sprintf("{target: %d, protocol: udp}", from)
			}
		case 8, 9:
			if form == "ports" {
				return fmt.Sprintf("'8000:%d%s'", from, protocol)
			}
		}
		return fmt.Sprintf("'%d%s'", from, protocol)
	}
	list := func(form string) string {
		if r.IntN(3) == 0 {
			return ""
		}
		var items []string
		for range r.IntN(4) {
			items = append(items, port(form))
		}
		if len(items) > 0 && r.IntN(3) == 0 {
			items = append(items, items[r.IntN(len(items))])
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	seen, numbers := map[string]int{}, 0
	for i := range files {
		text := "x-one: &one 7\nx-some: &some '20-23'\nservices:\n"
		if i%4 == 0 {
			text = "include: [o.yaml]\n" + text
		}
		for i := range each {
			extends := ""
			if r.IntN(6) == 0 {
				extends = "other"
			}
			text += fmt.Sprintf("  s%d: %s\n", i, members("image", "x", "extends", extends, "ports", list("ports"), "expose", list("expose")))
		}
		file, found, _ := composefile.Read("compose.yaml", []byte(text))
		if file == nil {
			t.Fatalf("%s\n%s", found.Text(), text)
		}
		for _, service := range file.Services() {
			shown := portsShown(service)
			ports := service.Ports()

			reason, _, open := service.PortsOpen()
			if shown.open != reason || open != (shown.open != composefile.ReasonNone) {
				t.Errorf("%+v: open for %v, and the file says %v", ports, shown.open, reason)
			}
			some := false
			for _, p := range ports {
				for _, n := range []int{p.From - 1, p.From, p.From + 1, p.To - 1, p.To, p.To + 1} {
					numbers++
					want := service.Shows(n)
					some = some || want
					if shown.holds(n) != want {
						t.Errorf("%+v: holds %d: %v, and the file says %v", ports, n, !want, want)
					}
				}
			}
			only, one := service.OnlyPort()
			if shown.has != some || shown.several != (some && !one) || (shown.has && !shown.several) != one {
				t.Errorf("%+v: any %v and several %v, and the file says %v and one alone %v", ports, shown.has, shown.several, some, one)
			}
			if set := append(append(portSet{}, shown.own...), shown.shared...); one && (set[0] != portRange{only, only} || set[len(set)-1] != set[0]) {
				t.Errorf("%+v: %v, and the file says %d alone", ports, set, only)
			}

			kind := "none"
			if one {
				kind = "one"
			} else if some {
				kind = "several"
			}
			seen[kind+[]string{"", ", a variable", ", extends", ", include"}[map[composefile.Reason]int{composefile.ReasonVariable: 1, composefile.ReasonExtends: 2, composefile.ReasonInclude: 3}[reason]]]++
			if len(shown.shared) > 0 {
				seen["with shared text"]++
			}
		}
	}
	t.Logf("%d services and %d numbers: %v", files*each, numbers, seen)
	for _, kind := range []string{"none", "one", "several", "none, a variable", "one, a variable", "several, a variable", "none, extends", "one, extends", "several, extends", "none, include", "one, include", "several, include", "with shared text"} {
		if seen[kind] < 20 {
			t.Errorf("%s: only %d", kind, seen[kind])
		}
	}
}
