package resolve

import (
	"fmt"
	"testing"

	"github.com/paulxiep/caravan/definition"
)

// A unit is bound to a resource once, by an item of "uses", by a queue trigger, or by both.
// It is granted what it asks for where the queue asks who comes, and a local one does not.
func TestGivenBindingsOfQueue(t *testing.T) {
	const queue = "resources: {jobs: {type: queue}}\n"
	settings := []string{"QUEUE_URL* output jobs.url | detail jobs.url", "CARAVAN_QUEUE_BACKEND literal redis-streams | selector queue"}
	for _, c := range []struct {
		name, entry string
		settings    []string
		grants      []string
		deliveries  []string
	}{
		{"nothing", "", nil, nil, nil},
		{"uses alone", "uses: [jobs]", settings, []string{"jobs producer"}, nil},
		{"a trigger alone", "triggers: [{queue: {from: jobs}}]", settings, []string{"jobs consumer"}, []string{"jobs web 1 target"}},
		{"a trigger with a batch", "triggers: [{queue: {from: jobs, batch: 10}}]", settings, []string{"jobs consumer"}, []string{"jobs web 10 target"}},
		{"both", "uses: [jobs], triggers: [{queue: {from: jobs}}]", settings, []string{"jobs consumer", "jobs producer"}, []string{"jobs web 1 target"}},
		{"both, and the item asks for what the trigger gives", "uses: [{resource: jobs, access: consumer}], triggers: [{queue: {from: jobs}}]",
			settings, []string{"jobs consumer"}, []string{"jobs web 1 target"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, "entries: {web: {"+c.entry+"}}\n"+queue+givenLocal)
			givenFindings(t, r)
			got := givenBuilt(t, r, "local")
			u := givenUnit(t, got, "web")
			givenSettings(t, u, c.settings...)
			same(t, givenGrants(u), nil)
			same(t, givenDeliveries(got), c.deliveries)

			r = givenOf(t, "entries: {web: {"+c.entry+"}}\n"+queue+"targets: {cloud: {"+givenCloud+"}}\n")
			givenFindings(t, r)
			got = givenBuilt(t, r, "cloud")
			same(t, givenGrants(givenUnit(t, got, "web")), c.grants)
			same(t, givenDeliveries(got), c.deliveries)
		})
	}
}

func givenDeliveries(r *Resolved) []string {
	out := []string{}
	for _, d := range r.Deliveries {
		out = append(out, fmt.Sprintf("%s %s %d %s", d.Queue, d.Unit, d.Batch, d.By))
	}
	return out
}

// Whoever runs the target creates what is supplied, so a unit is granted nothing on it. It
// has the settings and the delivery all the same.
func TestGivenBindingsOfSuppliedQueue(t *testing.T) {
	r := givenOf(t, "entries: {web: {uses: [jobs], triggers: [{queue: {from: jobs}}]}}\n"+givenOneQueue+givenLocal)
	givenFindings(t, r)
	got := givenBuilt(t, r, "local")
	u := givenUnit(t, got, "web")
	givenSettings(t, u, givenSuppliedQueue...)
	same(t, givenGrants(u), nil)
	same(t, givenDeliveries(got), []string{"jobs web 1 target"})
}

// A volume that is named alone is mounted. Nothing provides one yet, so no result shows it.
func TestGivenVolumeBindsAsMount(t *testing.T) {
	r := givenOf(t, "entries: {web: {uses: [disk]}}\nresources: {disk: {type: volume, size_gib: 1}}\n"+givenLocal)
	if r.built["local"] != nil {
		t.Fatal("a result was built, so look at the grant there")
	}
	if got := accessAlone[definition.ResourceVolume]; got != definition.AccessMount {
		t.Errorf("a volume named alone gives %q", got)
	}
}

// Nothing provides a volume, so a target with one has no result, and what it lacks is said
// of the volume. The entry beside it changes nothing of that.
func TestGivenVolumeHasNoResult(t *testing.T) {
	const entry = "entries: {web: {uses: [disk]}}\n"
	r := givenOf(t, entry+"resources: {disk: {type: volume, size_gib: 1}}\n"+givenLocal)
	if r.built["local"] != nil {
		t.Error("a result was built")
	}
	givenUsable(t, r, "local", false)
	lacks := r.lacks["local"]
	if len(lacks) != 1 || lacks[0].what != lacksType || lacks[0].about.Kind != OfResource || lacks[0].about.ID != "disk" {
		t.Errorf("the target lacks %v", lacks)
	}
	control := givenOf(t, entry+"resources: {disk: {type: cache}}\n"+givenLocal)
	givenUsable(t, control, "local", true)
	if len(control.lacks["local"]) != 0 {
		t.Errorf("a target that has a result lacks %v", control.lacks["local"])
	}
}

// A process has one selector for a type, so it cannot be told two engines. That is said
// once for an entry and a type, however many resources differ.
func TestGivenEnginesThatDifferAreSaidOnce(t *testing.T) {
	r := givenOf(t, "entries: {web: {uses: [a, b, c, d]}}\nresources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}, c: {type: queue}, d: {type: queue, variant: rabbitmq}}\n"+givenLocal)
	if lacks := r.lacks["local"]; r.built["local"] != nil || len(lacks) != 1 || lacks[0].what != lacksOneSelector {
		t.Errorf("the target lacks %v", lacks)
	}
}
