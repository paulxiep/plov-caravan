package resolve

import (
	"reflect"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/definition"
)

const givenListed = "entries: {web: {path: app, language: go}, worker: {path: app, language: go, uses: [sessions], triggers: [{queue: {from: jobs}}]}}\n" +
	"resources: {jobs: {type: queue}, sessions: {type: cache}}\n"

func givenResources(r *Resolved) []string {
	out := []string{}
	for _, d := range r.Resources {
		out = append(out, d.Name+" "+string(d.Type)+" "+d.Variant+" "+string(d.Composition))
	}
	return out
}

func givenSeams(r *Resolved) []string {
	out := []string{}
	for _, s := range r.Seams {
		line := s.Interface + " of " + s.Provider + " " + s.Placement + " for"
		for _, caller := range s.Callers {
			line += " " + caller
		}
		out = append(out, line)
	}
	return out
}

// An entry that a map leaves out is no unit of the target. What only it uses is still
// described, and a wagon that it provides is still served, with its settings and grants.
func TestGivenEntryLeftOut(t *testing.T) {
	resources := []string{"jobs queue sqs cloud-managed", "sessions cache redis cloud-managed"}
	ofWorker := []string{
		"CARAVAN_QUEUE_BACKEND literal sqs | selector queue", "QUEUE_URL output jobs.url | detail jobs.url",
		"REDIS_URL* output sessions.url | detail sessions.url",
	}
	peers := "CARAVAN_RPC_PEERS peers Extract:http@extract | peers"

	t.Run("no wagon", func(t *testing.T) {
		r := givenOf(t, givenListed+"targets: {cloud: {"+givenCloud+", entries: {web: container}}}\n")
		givenFindings(t, r)
		got := givenBuilt(t, r, "cloud")
		same(t, givenUnits(got), []string{"web entry container"})
		givenSettings(t, givenUnit(t, got, "web"))
		same(t, givenGrants(givenUnit(t, got, "web")), nil)
		same(t, givenResources(got), resources)
		same(t, givenDeliveries(got), nil)
	})
	t.Run("both listed", func(t *testing.T) {
		r := givenOf(t, givenListed+"targets: {cloud: {"+givenCloud+", entries: {web: container, worker: container}}}\n")
		givenFindings(t, r)
		got := givenBuilt(t, r, "cloud")
		same(t, givenUnits(got), []string{"web entry container", "worker entry container"})
		givenSettings(t, givenUnit(t, got, "worker"), ofWorker...)
		same(t, givenGrants(givenUnit(t, got, "worker")), []string{"jobs consumer"})
		same(t, givenResources(got), resources)
		same(t, givenDeliveries(got), []string{"jobs worker 1 target"})
	})
	t.Run("its wagon placed apart", func(t *testing.T) {
		r := givenOf(t, givenListed+"seams: {Extract: {provider: worker}}\ntargets: {cloud: {"+givenCloud+", entries: {web: container}, seams: {Extract: container}}}\n")
		givenFindings(t, r)
		got := givenBuilt(t, r, "cloud")
		same(t, givenUnits(got), []string{"extract serving-side container", "web entry container"})
		side := givenUnit(t, got, "extract")
		// The provider calls the wagon, too, as every entry does where no callers are stated.
		givenSettings(t, side, slices.Concat(ofWorker, []string{peers})...)
		same(t, givenGrants(side), []string{"jobs consumer"})
		if side.Role != "serve:Extract" || side.Seam != "Extract" || side.CodeSet == nil || *side.CodeSet != "app" {
			t.Errorf("the serving side is %+v", side)
		}
		givenSettings(t, givenUnit(t, got, "web"), peers)
		// A serving side is no entry that a queue calls.
		same(t, givenDeliveries(got), nil)
		same(t, givenSeams(got), []string{"Extract of worker container for web"})
	})
	t.Run("both listed, callers by default", func(t *testing.T) {
		r := givenOf(t, givenListed+"seams: {Extract: {provider: worker}}\ntargets: {cloud: {"+givenCloud+", entries: {web: container, worker: container}, seams: {Extract: container}}}\n")
		givenFindings(t, r)
		same(t, givenSeams(givenBuilt(t, r, "cloud")), []string{"Extract of worker container for web worker"})
	})
}

// A definition of two entries gets a map that lists one of them, and moves to the cloud
// provider. Whichever is done first, the listed entry is a unit and the other is none.
func TestGivenMapAndRuntimeInEitherOrder(t *testing.T) {
	edits := []func(*definition.Target){
		func(t *definition.Target) {
			t.Runtime, t.Region = definition.RuntimeAWS, new("eu-west-1")
			t.DefaultComposition = new(definition.CompositionManaged)
			t.Backend = &definition.Backend{Bucket: "state", LockTable: "locks"}
		},
		func(t *definition.Target) {
			t.Entries = map[string]definition.EntryPlacement{"web": definition.EntryContainer}
		},
	}
	var results []*Resolved
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		d := loaded(t, head+givenListed+givenLocal)
		for _, i := range order {
			target := d.Targets["local"]
			edits[i](&target)
			d.Targets["local"] = target
		}
		r := every(t, d)
		givenFindings(t, r)
		got := givenBuilt(t, r, "local")
		same(t, givenUnits(got), []string{"web entry container"})
		results = append(results, got)
	}
	if !reflect.DeepEqual(results[0], results[1]) {
		t.Errorf("the two orders give\n%+v\n%+v", results[0], results[1])
	}
}
