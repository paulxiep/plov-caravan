package resolve

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// onBoth writes two targets of one kind that differ in one thing.
func onBoth(kind, one, other string) string {
	return "targets: {first: {" + kind + one + "}, second: {" + kind + other + "}}\n"
}

func statesOf(one, other string) map[string]string {
	return map[string]string{"first": one, "second": other}
}

// What is refused may have a result all the same, which no caller is given. The second
// target has what is supported, where there is such a thing.
func TestRefusedResults(t *testing.T) {
	const first, second = refusedOn("first"), refusedOn("second")
	wagon := func(language, one, other string) string {
		return "entries: {web: {path: app, language: " + language + ", uses: [jobs]}}\nseams: {Billing: {}}\nresources: {jobs: {type: queue}}\n" +
			onBoth(onPlain, ", seams: {Billing: "+one+"}", ", seams: {Billing: "+other+"}")
	}
	secret := func(from string) string {
		return "entries: {web: {}}\nsecrets: {token: " + from + "}\n" + onBoth(onPlain, "", "")
	}
	cases := []refusedCase{
		{name: "a wagon served elsewhere", text: wagon("rust", "external", "container"), want: []string{first.wagon("external")}, states: statesOf("built", "usable")},
		{
			name:   "an entry with a queue that runs elsewhere",
			text:   "entries: {web: {triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\n" + onBoth(onAWS+onManaged, ", entries: {web: external}", ", entries: {web: container}"),
			want:   []string{first.externalEntry("web")},
			states: statesOf("built", "usable"),
		},
		{name: "a wagon of a Python provider", text: wagon("python", "container", "inproc"), want: []string{first.wagon("python-provider-apart")}, states: statesOf("built", "usable")},
		{name: "a secret in a store", text: secret(inStore), want: []string{first.store("token"), second.store("token")}, states: statesOf("built", "built")},
		{name: "the same secret in the environment", text: secret(inEnv), states: statesOf("usable", "usable")},
	}
	for _, c := range slices.Clone(cases) {
		// An error of the whole definition leaves no target that can be used.
		c.name += ", with an error of the definition"
		c.text = "default_target: nowhere\n" + c.text
		c.want = append(slices.Clone(c.want), wrote("definition.unknown-target", "", OfDefinition, "", "default_target", "/default_target"))
		c.states = statesOf("built", "built")
		cases = append(cases, c)
	}
	judgeRefused(t, cases)
}

// A wagon that Python provides is refused where it is placed apart, and each such target
// has a result all the same.
func TestRefusedMigratedDefinitions(t *testing.T) {
	split := func(target, wagon string) string {
		return wrote("target.python-provider-apart", target, OfWagon, wagon, "placement", "/targets/"+target+"/seams/"+wagon)
	}
	one, two := string(fileOf(t, migratedDir, "invoice-parse-bootstrap.yaml")), string(fileOf(t, migratedDir, "invoice-parse-two-seams.yaml"))
	for _, c := range []struct {
		name, text string
		want       []string
		states     map[string]string
		// apart has the wagons of each target that have an address of their own.
		apart map[string][]string
	}{
		{
			name:   "one wagon",
			text:   one,
			want:   []string{split("dev-bootstrap", "LLMExtraction"), split("dev-rabbitmq-flip", "LLMExtraction")},
			states: map[string]string{"dev-bootstrap": "built", "dev-rabbitmq-flip": "built", "dev-inproc": "usable"},
			apart:  map[string][]string{"dev-bootstrap": {"llm-extractor"}, "dev-rabbitmq-flip": {"llm-extractor"}, "dev-inproc": nil},
		},
		{
			name:   "two wagons",
			text:   two,
			want:   []string{split("dev-bootstrap-twoseams", "LLMExtraction"), split("dev-bootstrap-twoseams", "OCRText"), split("dev-split-llm", "LLMExtraction")},
			states: map[string]string{"dev-bootstrap-twoseams": "built", "dev-split-llm": "built"},
			apart:  map[string][]string{"dev-bootstrap-twoseams": {"llm-extractor", "ocr-text"}, "dev-split-llm": {"llm-extractor"}},
		},
		{
			name:   "two wagons, both within the entry",
			text:   strings.NewReplacer("LLMExtraction: container", "LLMExtraction: inproc", "OCRText: container", "OCRText: inproc").Replace(two),
			states: map[string]string{"dev-bootstrap-twoseams": "usable", "dev-split-llm": "usable"},
			apart:  map[string][]string{"dev-bootstrap-twoseams": nil, "dev-split-llm": nil},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := Check(loaded(t, c.text), Inputs{
				Compose: &ComposeFile{Name: "compose.yaml", Data: fileOf(t, migratedDir, "compose.yaml")},
				Source:  os.DirFS(migratedDir),
			}, EveryTarget())
			refusedCase{want: c.want, states: c.states}.judge(t, r)
			for target, want := range c.apart {
				var got []string
				for _, u := range gateBuilt(t, r, target).Units {
					if u.Seam == "" {
						continue
					}
					got = append(got, u.Name)
					for _, setting := range gateSettings(u) {
						if strings.HasPrefix(setting, "CARAVAN_RPC_PEERS = ") && !strings.Contains(setting, "@"+u.Name) {
							t.Errorf("%s has no address in %q", u.Name, setting)
						}
					}
				}
				same(t, got, want)
			}
		})
	}
}

// generated is a definition as a program writes one, with everything of its own external.
const generated = `caravan: "0.1"
name: p-7k2m9q
entries:
  web: {path: ., language: typescript, uses: [db]}
  billing: {path: services/billing, language: python, uses: [db]}
  task_delivery: {uses: [{resource: orders, access: producer}, {resource: orders, access: consumer}]}
seams:
  Ledger: {provider: billing, callers: [billing]}
resources:
  db: {type: db.sql, variant: postgres, version: "16"}
  orders: {type: queue}
targets:
  c1:
    runtime: aws
    default_composition: cloud-managed
    entries: {web: external, billing: external, task_delivery: external}
    seams: {Ledger: inproc}
`

func TestRefusedGeneratedDefinition(t *testing.T) {
	const c1 = refusedOn("c1")
	others := []string{
		wrote("definition.region-required", "c1", OfTarget, "c1", "region", "/targets/c1"),
		c1.externalEntry("web"), c1.externalEntry("billing"), c1.externalEntry("task_delivery"),
		c1.property("db", "version"),
		c1.backend(),
	}
	look := func(text string, access ...string) {
		t.Helper()
		sameTold(t, Check(loaded(t, text), Inputs{}, EveryTarget()).Findings, slices.Concat(others, access))
	}
	look(generated, c1.access("task_delivery", 0, "orders producer"), c1.access("task_delivery", 1, "orders consumer"))
	// The queue named alone in place of the first item, or before it. What is said of the
	// second item is about the same thing, wherever it stands in the list.
	const item = "{resource: orders, access: producer}"
	look(strings.Replace(generated, item, "orders", 1), c1.access("task_delivery", 1, "orders consumer"))
	look(strings.Replace(generated, item+", ", "", 1), c1.access("task_delivery", 0, "orders consumer"))
}
