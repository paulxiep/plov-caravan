package resolve

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
)

const reversibleDir = "testdata/results/reversible"

// reversibleStep is what one step of the example gives: the bytes of the result, and the result.
type reversibleStep struct {
	bytes  string
	result Resolved
}

// reversibleStepOf resolves the one target of a definition, which must have no finding, and fails
// when that changes the definition.
func reversibleStepOf(t *testing.T, d *definition.Definition, in Inputs) reversibleStep {
	t.Helper()
	before := givenBytes(t, d)
	r := Check(d, in, OneTarget(""))
	same(t, told(r.Findings), nil)
	got, ok := r.Resolved("local")
	if !ok {
		t.Fatal("the target has no result that can be used")
	}
	if givenBytes(t, d) != before {
		t.Error("the call has changed the definition")
	}
	return reversibleStep{givenBytes(t, got), got}
}

func reversibleInputs(t *testing.T) Inputs {
	t.Helper()
	in := inputCase{files: []string{"app/Cargo.toml"}}.inputs()
	in.Compose = &ComposeFile{Name: "compose.yaml", Data: fileOf(t, reversibleDir, "compose.yaml")}
	return in
}

func reversibleFile(t *testing.T, name string) *definition.Definition {
	t.Helper()
	return loaded(t, string(fileOf(t, reversibleDir, name+".yaml")))
}

// givenCopy returns a result that shares nothing with the first as far as the changes below
// go: they replace members of units, settings, resources and wagons.
func givenCopy(r Resolved) Resolved {
	r.Units = slices.Clone(r.Units)
	for i := range r.Units {
		r.Units[i].Settings = slices.Clone(r.Units[i].Settings)
	}
	r.Resources, r.Seams = slices.Clone(r.Resources), slices.Clone(r.Seams)
	return r
}

func gateNamed(t *testing.T, r Resolved, unit, name string) *Setting {
	t.Helper()
	for i := range r.Units {
		for j := range r.Units[i].Settings {
			if s := &r.Units[i].Settings[j]; r.Units[i].Name == unit && s.Name == name {
				return s
			}
		}
	}
	t.Fatalf("%s has no setting %s", unit, name)
	return nil
}

// reversedPlacement undoes in a result the three things that placing the wagon in a container
// may change.
func reversedPlacement(t *testing.T, r Resolved) Resolved {
	t.Helper()
	r = givenCopy(r)
	gateUnit(t, r, "billing")
	r.Units = slices.DeleteFunc(r.Units, func(u Unit) bool { return u.Name == "billing" })
	if len(r.Seams) != 1 || r.Seams[0].Placement != "container" {
		t.Fatalf("the wagons are %+v", r.Seams)
	}
	r.Seams[0].Placement = "inproc"
	peers := gateNamed(t, r, "web", "CARAVAN_RPC_PEERS")
	if got := givenSource(peers.From); got != "peers Billing:http@billing" {
		t.Errorf("the caller reaches the wagon by %s", got)
	}
	peers.From = Source{Peers: map[string]Peer{"Billing": {Mode: "inproc"}}}
	return r
}

// reversedEngine undoes the two published things that the other engine may change.
func reversedEngine(t *testing.T, r Resolved) Resolved {
	t.Helper()
	r = givenCopy(r)
	for i := range r.Resources {
		if r.Resources[i].Name == "jobs" {
			if r.Resources[i].Variant != "rabbitmq" {
				t.Errorf("the engine is %s", r.Resources[i].Variant)
			}
			r.Resources[i].Variant = "redis-streams"
		}
	}
	selector := gateNamed(t, r, "web", "CARAVAN_QUEUE_BACKEND")
	if got := givenSource(selector.From); got != "literal rabbitmq" {
		t.Errorf("the selector is %s", got)
	}
	selector.From = Source{Literal: new("redis-streams")}
	return r
}

// The definition that every step edits, loaded from a file of its own for each step.
func TestReversibleFromFiles(t *testing.T) {
	in := reversibleInputs(t)
	// The files differ in the one value that a step edits.
	first := treeOf(reversibleFile(t, "inproc"))
	same(t, differences("", first, treeOf(reversibleFile(t, "container"))), []string{"changed /targets/local/seams/Billing"})
	same(t, differences("", first, treeOf(reversibleFile(t, "rabbitmq"))), []string{"changed /resources/jobs/variant"})

	one := reversibleStepOf(t, reversibleFile(t, "inproc"), in)
	two := reversibleStepOf(t, reversibleFile(t, "container"), in)
	three := reversibleStepOf(t, reversibleFile(t, "inproc"), in)
	four := reversibleStepOf(t, reversibleFile(t, "rabbitmq"), in)

	t.Run("1", func(t *testing.T) {
		if len(one.result.Units) != 1 {
			t.Errorf("there are %d units", len(one.result.Units))
		}
		web := gateUnit(t, one.result, "web")
		same(t, []string{givenAbout(web)}, []string{`web: entry, seam "", container, code app, role ""`})
		same(t, gateSettings(web), []string{
			"CARAVAN_QUEUE_BACKEND = literal redis-streams",
			"CARAVAN_RPC_PEERS = peers Billing:inproc",
			"QUEUE_URL secret = output jobs.url: redis://redis:6379",
		})
		same(t, gateGrants(web), nil)
	})
	t.Run("2", func(t *testing.T) {
		billing := gateUnit(t, two.result, "billing")
		same(t, []string{givenAbout(billing)}, []string{`billing: serving-side, seam "Billing", container, code app, role "serve:Billing"`})
		// The provider calls the wagon itself, and so its code does in the serving side.
		web := []string{
			"CARAVAN_QUEUE_BACKEND = literal redis-streams",
			"CARAVAN_RPC_PEERS = peers Billing:http@billing",
			"QUEUE_URL secret = output jobs.url: redis://redis:6379",
		}
		same(t, gateSettings(billing), web)
		same(t, gateSettings(gateUnit(t, two.result, "web")), web)
		if two.bytes == one.bytes {
			t.Error("nothing differs from the first step")
		}
		if got := givenBytes(t, reversedPlacement(t, two.result)); got != one.bytes {
			t.Errorf("more than three things differ: without them the result is\n%s\nand was\n%s", got, one.bytes)
		}
	})
	t.Run("3", func(t *testing.T) {
		if three.bytes != one.bytes {
			t.Errorf("the result is\n%s\nand was\n%s", three.bytes, one.bytes)
		}
	})
	t.Run("4", func(t *testing.T) {
		if got := givenBytes(t, reversedEngine(t, four.result)); got != one.bytes {
			t.Errorf("more differs than the engine and the selector: without them the result is\n%s\nand was\n%s", got, one.bytes)
		}
		// The address is not published, and its source stays.
		same(t, gateSettings(gateUnit(t, four.result, "web")), []string{
			"CARAVAN_QUEUE_BACKEND = literal rabbitmq",
			"CARAVAN_RPC_PEERS = peers Billing:inproc",
			"QUEUE_URL secret = output jobs.url: amqp://guest:guest@rabbitmq:5672",
		})
	})
}

// The same four steps on one value that is changed in place, one that was loaded and one
// that was built in Go. Each gives the bytes that the files give, and leaves the results
// and the picture of the definition of every step before it as they were.
func TestReversibleOnOneValue(t *testing.T) {
	in := reversibleInputs(t)
	var want []string
	for _, name := range []string{"inproc", "container", "inproc", "rabbitmq"} {
		want = append(want, reversibleStepOf(t, reversibleFile(t, name), in).bytes)
	}
	for _, c := range []struct {
		name string
		d    *definition.Definition
	}{{"loaded", reversibleFile(t, "inproc")}, {"built", builtFrom(reversibleFile(t, "inproc"))}} {
		t.Run(c.name, func(t *testing.T) {
			place := func(p definition.WagonPlacement) func() {
				return func() { c.d.Targets["local"].Seams["Billing"] = p }
			}
			var steps []reversibleStep
			var wholes []string
			for i, edit := range []func(){
				func() {}, place(definition.WagonContainer), place(definition.WagonInProcess),
				func() { *c.d.Resources["jobs"].Variant = definition.VariantRabbitMQ },
			} {
				edit()
				got := reversibleStepOf(t, c.d, in)
				if got.bytes != want[i] {
					t.Errorf("step %d gives\n%s\nand its file\n%s", i+1, got.bytes, want[i])
				}
				steps, wholes = append(steps, got), append(wholes, givenWhole(t, got.result))
				for j, earlier := range steps {
					if givenBytes(t, earlier.result) != want[j] || givenWhole(t, earlier.result) != wholes[j] {
						t.Errorf("step %d has changed the result of step %d", i+1, j+1)
					}
				}
			}
		})
	}
}

// The same change of a placement where the unit has grants, a secret and managed
// resources too. The serving side gets what its provider gets.
func TestReversibleWithGrants(t *testing.T) {
	text := func(placement string) string {
		return `entries: {web: {path: app, language: rust, uses: [jobs, files, api_key]}}
seams: {Billing: {provider: web}}
resources: {jobs: {type: queue}, files: {type: bucket}}
secrets: {api_key: {name: PARTNER_TOKEN}}
targets: {t: {` + onHybrid + onManaged + `, seams: {Billing: ` + placement + `}}}
`
	}
	one := gateBuilt(t, givenBy(t, text("inproc")), "t")
	two := gateBuilt(t, givenBy(t, text("container")), "t")
	three := gateBuilt(t, givenBy(t, text("inproc")), "t")
	settings := func(peers string) []string {
		return []string{
			"AWS_REGION = literal eu-west-1",
			"CARAVAN_BLOB_BACKEND = literal s3",
			"CARAVAN_QUEUE_BACKEND = literal sqs",
			"CARAVAN_RPC_PEERS = peers " + peers,
			"PARTNER_TOKEN secret = secret api_key",
			"QUEUE_URL = output jobs.url",
			"S3_BUCKET = output files.bucket",
		}
	}
	grants := []string{"files read-write", "jobs producer"}
	same(t, gateSettings(gateUnit(t, one, "web")), settings("Billing:inproc"))
	same(t, gateGrants(gateUnit(t, one, "web")), grants)
	for _, unit := range []string{"web", "billing"} {
		same(t, gateSettings(gateUnit(t, two, unit)), settings("Billing:http@billing"))
		same(t, gateGrants(gateUnit(t, two, unit)), grants)
	}

	// A serving side with a secret is one more that reads it, which follows from the unit.
	readers := func(r Resolved) string {
		if len(r.Secrets) != 1 {
			t.Fatalf("the secrets are %+v", r.Secrets)
		}
		return strings.Join(slices.Sorted(slices.Values(r.Secrets[0].Readers)), " ")
	}
	if a, b := readers(one), readers(two); a != "web" || b != "billing web" {
		t.Errorf("the secret is read by %q, and with the serving side by %q", a, b)
	}
	back := reversedPlacement(t, two)
	back.Secrets = one.Secrets
	if got, want := givenBytes(t, back), givenBytes(t, one); got != want {
		t.Errorf("more differs: without the serving side the result is\n%s\nand was\n%s", got, want)
	}
	if got, want := givenBytes(t, three), givenBytes(t, one); got != want {
		t.Errorf("back in process the result is\n%s\nand was\n%s", got, want)
	}
}
