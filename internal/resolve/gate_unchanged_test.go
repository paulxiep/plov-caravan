package resolve

import (
	"reflect"
	"testing"

	"github.com/paulxiep/caravan/definition"
)

// everythingAtOnce has something of all that a result holds, on two targets.
const everythingAtOnce = `entries:
  web: {path: app, language: rust, uses: [orders, jobs, files, api_key]}
  worker: {path: app, language: rust, uses: [{resource: files, access: read}], triggers: [{queue: {from: jobs, batch: 5}}]}
seams:
  Billing: {provider: web, callers: [worker], service_name: accounts}
resources:
  orders: {type: db.sql, variant: postgres, database: books}
  jobs: {type: queue, variant: redis-streams, settings: {url: INBOX}}
  files: {type: bucket, composition: cloud-managed}
  sessions: {type: cache}
secrets:
  api_key: {from: env, name: PARTNER_TOKEN}
targets:
  first: {runtime: docker-compose, region: eu-west-1, entries: {web: container, worker: container}, seams: {Billing: container}, composition: {jobs: {mode: oss-local}}}
  second: {runtime: aws, backend: {bucket: b, lock_table: l}, region: eu-west-1, default_composition: cloud-managed, seams: {Billing: inproc}}
`

// changeIn gives an entry in a map what a function makes of it, in place.
func changeIn[V any](m map[string]V, id string, change func(*V)) {
	v := m[id]
	change(&v)
	m[id] = v
}

// What a call returned stays as it was, whatever becomes of the definition, in place or
// through a pointer, and however often it is checked again.
func TestResultStaysAsItWas(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*definition.Definition)
	}{
		{"an engine, through its pointer", func(d *definition.Definition) { *d.Resources["jobs"].Variant = definition.VariantRabbitMQ }},
		{"the name of a database, through its pointer", func(d *definition.Definition) { *d.Resources["orders"].Database = "papers" }},
		{"a composition, through its pointer", func(d *definition.Definition) { *d.Resources["files"].Composition = definition.CompositionLocal }},
		{"the name of a setting", func(d *definition.Definition) { d.Resources["jobs"].Settings["url"] = "OUTBOX" }},
		{"the name of a secret, through its pointer", func(d *definition.Definition) { *d.Secrets["api_key"].Name = "OTHER_TOKEN" }},
		{"the path of an entry, through its pointer", func(d *definition.Definition) { *d.Entries["web"].Path, *d.Entries["worker"].Path = "src", "src" }},
		{"an item of a list", func(d *definition.Definition) { d.Entries["web"].Uses[0].ID = "sessions" }},
		{"an access, through its pointer", func(d *definition.Definition) { d.Entries["worker"].Uses[0].Grant.Access = definition.AccessReadWrite }},
		{"a batch, through two pointers", func(d *definition.Definition) { *d.Entries["worker"].Triggers[0].Queue.Batch = 9 }},
		{"a caller in a list", func(d *definition.Definition) { d.Seams["Billing"].Callers[0] = "web" }},
		{"the name of a service, through its pointer", func(d *definition.Definition) { *d.Seams["Billing"].ServiceName = "ledger" }},
		{"a placement", func(d *definition.Definition) { d.Targets["first"].Seams["Billing"] = definition.WagonInProcess }},
		{"an entry of a target", func(d *definition.Definition) { delete(d.Targets["first"].Entries, "worker") }},
		{"the default of a target", func(d *definition.Definition) {
			changeIn(d.Targets, "second", func(t *definition.Target) { t.DefaultComposition = nil })
		}},
		{"everything", func(d *definition.Definition) { overwritten(reflect.ValueOf(d).Elem()) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := loaded(t, head+everythingAtOnce)
			in := Inputs{Compose: composeFor(d)}
			r := Check(d, in, EveryTarget())
			first, second := gateBuilt(t, r, "first"), gateBuilt(t, r, "second")
			before := givenEach(t, r)
			if again := givenEach(t, Check(d, in, EveryTarget())); again != before {
				t.Fatalf("a second call gives\n%s\nand the first gave\n%s", again, before)
			}
			c.change(d)
			later := givenEach(t, Check(d, in, EveryTarget()))
			if later == before {
				t.Error("the change does not show in a later result, so this proves nothing")
			}
			if now := givenEach(t, r); now != before {
				t.Errorf("the result was\n%s\nand is\n%s", before, now)
			}
			if now := "first: " + givenWhole(t, first) + "second: " + givenWhole(t, second); now != before {
				t.Errorf("what was taken from it was\n%s\nand is\n%s", before, now)
			}
		})
	}
}

// What is returned for a target is the caller's own: writing to all of it changes neither
// what is returned next nor what another holds.
func TestReturnedResultIsTheCallersOwn(t *testing.T) {
	// Nothing here is refused by any target: the parts that could be have a test above.
	d := loaded(t, head+`entries:
  web: {path: app, language: rust, uses: [orders, jobs, files], triggers: [{queue: {from: jobs}}]}
seams: {Billing: {callers: [web]}}
resources: {orders: {type: db.sql}, jobs: {type: queue}, files: {type: bucket}}
secrets: {api_key: {}}
targets: {t: {runtime: docker-compose, seams: {Billing: container}}}
`)
	r := every(t, d)
	take := func() Resolved {
		t.Helper()
		got, ok := r.Resolved("t")
		if !ok {
			t.Fatalf("the target has no result that can be used: %q", told(r.Findings))
		}
		return got
	}
	held, mine := take(), take()
	want, facts := givenWhole(t, held), pictureOfFacts(r.Facts)
	overwritten(reflect.ValueOf(&mine).Elem())
	if givenWhole(t, mine) == want {
		t.Fatal("nothing was written")
	}
	for name, got := range map[string]string{"another copy": givenWhole(t, held), "what is returned next": givenWhole(t, take()), "what was built": givenWhole(t, gateBuilt(t, r, "t"))} {
		if got != want {
			t.Errorf("%s was\n%s\nand is\n%s", name, want, got)
		}
	}
	if pictureOfFacts(r.Facts) != facts {
		t.Error("the facts have changed")
	}
}
