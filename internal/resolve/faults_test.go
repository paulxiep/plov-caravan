package resolve

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// collisionsOf returns the findings about names of settings of a definition that nothing else
// is wrong with than some refusals.
func collisionsOf(t *testing.T, text string, refused ...string) (Result, []Finding) {
	t.Helper()
	r := whatElse(t, every(t, loaded(t, text)), refused...)
	for _, f := range r.Findings {
		if f.Code != diag.SettingsCollision {
			t.Errorf("not expected: %s", f.Diagnostic.Text())
		}
	}
	return r, r.Findings
}

// A finding about the region of a bucket stands at the name that the bucket states for it, or
// else at the bucket, and asks for another one there. A region that the target gives all it
// runs has its name from no bucket.
func TestCollisionsOfARegion(t *testing.T) {
	const local = "targets: {t: {runtime: docker-compose}}\n"
	for _, c := range []struct {
		name, text, at, writes string
		refused                []string
	}{
		{"the name of the selector", "entries: {a: {uses: [b]}}\nresources: {b: {type: bucket, settings: {region: CARAVAN_BLOB_BACKEND}}}\n" + local,
			"/resources/b/settings/region", "/resources/b/settings/region", nil},
		{"the name of the only queue", "entries: {a: {uses: [b, q]}}\nresources: {b: {type: bucket, settings: {region: QUEUE_URL}}, q: {type: queue}}\n" + local,
			"/resources/b/settings/region", "/resources/b/settings/region", nil},
		{"the name of a secret that states it", "entries: {a: {uses: [b, k]}}\nresources: {b: {type: bucket, settings: {region: WHERE}}}\nsecrets: {k: {name: WHERE}}\n" + local,
			"/secrets/k/name", "/secrets/k/name", []string{"target.secret-not-delivered /entries/a/uses/1@t"}},
		{"a name that a cloud target gives by the bucket", "entries: {a: {uses: [b, aws_region]}}\nresources: {b: {type: bucket}}\nsecrets: {aws_region: {}}\ntargets: {t: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, default_composition: cloud-managed}}\n",
			"/secrets/aws_region", "/secrets/aws_region/name", nil},
		{"the region of the target", "entries: {a: {uses: [b, q, k]}}\nresources: {b: {type: bucket, settings: {region: WHERE}}, q: {type: queue, settings: {url: AWS_REGION}}, k: {type: cache}}\ntargets: {t: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true, default_composition: cloud-managed}}\n",
			"/resources/q/settings/url", "/resources/q/settings/url", nil},
		{"two buckets that no one edit takes the name from", "entries: {a: {uses: [b, c]}}\nresources: {b: {type: bucket, settings: {region: CARAVAN_BLOB_BACKEND}}, c: {type: bucket, settings: {region: CARAVAN_BLOB_BACKEND}}}\n" + local,
			"/resources/b/settings/region", "", nil},
		{"two buckets, and a queue that has the name without stating it", "entries: {a: {uses: [b, c, q]}}\nresources: {b: {type: bucket, settings: {region: QUEUE_URL}}, c: {type: bucket, settings: {region: QUEUE_URL}}, q: {type: queue}}\n" + local,
			"/resources/q", "/resources/q/settings", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, found := collisionsOf(t, head+c.text, c.refused...)
			if len(found) != 1 || found[0].Pointer != c.at {
				t.Fatalf("got %+v, want one at %s", found, c.at)
			}
			writes := ""
			for _, f := range found[0].Fixes {
				writes += f.Edits[0].Pointer
			}
			if writes != c.writes {
				t.Errorf("the fix writes at %q, want %q", writes, c.writes)
			}
		})
	}
}

// What cannot be provided hides no finding about another thing: that the region or a key of a
// local bucket has the name of something else.
func TestWhatIsLackingHidesNoCollision(t *testing.T) {
	for _, c := range []struct{ secret, target string }{
		{"AWS_REGION", "runtime: docker-compose, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true, composition: {q: cloud-managed}"},
		{"AWS_ACCESS_KEY_ID", "runtime: docker-compose"},
	} {
		for _, beside := range []string{"", ", k", ", v", ", k, v"} {
			r, found := collisionsOf(t, head+"entries: {a: {uses: [b, s"+beside+"]}}\nsecrets: {s: {name: "+c.secret+"}}\n"+
				"resources: {b: {type: bucket}, q: {type: queue}, k: {type: kv}, v: {type: volume, size_gib: 1}}\ntargets: {t: {"+c.target+"}}\n",
				"target.secret-not-delivered /entries/a/uses/1@t", "target.kv /resources/k/type@t", "target.volume /resources/v/type@t")
			if len(found) != 1 || len(r.lacks["t"]) == 0 {
				t.Errorf("%s with %q: %d findings, and it lacks %v", c.secret, beside, len(found), r.lacks["t"])
			}
		}
	}
	// A resource that is managed keeps the keys away, whether or not it can be provided.
	if _, found := collisionsOf(t, head+"entries: {a: {uses: [b, s, k]}}\nsecrets: {s: {name: AWS_ACCESS_KEY_ID}}\n"+
		"resources: {b: {type: bucket}, k: {type: kv, composition: cloud-managed}}\ntargets: {t: {runtime: docker-compose}}\n",
		"target.secret-not-delivered /entries/a/uses/1@t", "target.kv /resources/k/type@t"); len(found) != 0 {
		t.Errorf("a name that nothing else has is refused: %s", found[0].Diagnostic.Text())
	}
}

// A bucket that gets an engine it can have is a bucket of the local engine, and can have the
// name of another one there. The fix that gives it the engine says so.
func TestEngineOfABucketLeadsToItsName(t *testing.T) {
	for name, text := range map[string]string{
		"the later one":   "resources: {b_c: {type: bucket}, b-c: {type: bucket, variant: redis}}\ntargets: {t: {runtime: docker-compose}}\n",
		"the earlier one": "resources: {b_c: {type: bucket, variant: redis}, b-c: {type: bucket}}\ntargets: {t: {runtime: docker-compose}}\n",
		"on one target":   "resources: {b_c: {type: bucket}, b-c: {type: bucket}}\ntargets: {t: {runtime: docker-compose, composition: {b_c: {variant: redis}}}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			made := 0
			in := inputCase{compose: alone}.inputs()
			followAll(t, startOf(t, head+"entries: {a: {}}\n"+text, in), anyFix, &leadsSeen{}, func(f Finding, one Fix, err error) {
				if made++; err != nil {
					t.Errorf("%s, %+v: %v", f.Code, one.Edits, err)
				}
			})
			if made == 0 {
				t.Error("there is no fix to follow")
			}
		})
	}
}

// The name that a secret states is told by no finding, and neither is one that stands for it.
func TestCollisionsTellNoNameOfASecret(t *testing.T) {
	const local, name = "targets: {t: {runtime: docker-compose}}\n", "PRIVATE_NAME"
	refused := map[string][]string{
		"two secrets":          {"target.secret-not-delivered /entries/a/uses/0@t", "target.secret-not-delivered /entries/a/uses/1@t"},
		"a secret and a queue": {"target.secret-not-delivered /entries/a/uses/0@t"},
	}
	const anchored = "caravan: \"0.1\"\nname: shop\nsecrets: {k: {name: &x PRIVATE_NAME}}\n"
	for what, text := range map[string]string{
		"two secrets":                     head + "entries: {a: {uses: [k, l]}}\nsecrets: {k: {name: PRIVATE_NAME}, l: {name: PRIVATE_NAME}}\n" + local,
		"a secret and a queue":            head + "entries: {a: {uses: [k, q]}}\nresources: {q: {type: queue, settings: {url: PRIVATE_NAME}}}\nsecrets: {k: {name: PRIVATE_NAME}}\n" + local,
		"two queues, by an alias":         anchored + "entries: {a: {uses: [q, r]}}\nresources: {q: {type: queue, settings: {url: *x}}, r: {type: queue, settings: {url: *x}}}\n" + local,
		"a queue and a region, by one":    anchored + "entries: {a: {uses: [q, b]}}\nresources: {q: {type: queue, settings: {url: *x}}, b: {type: bucket, settings: {region: *x}}}\n" + local,
		"two details of a bucket, by one": anchored + "entries: {a: {uses: [b]}}\nresources: {b: {type: bucket, settings: {region: *x, bucket: *x}}}\n" + local,
	} {
		t.Run(what, func(t *testing.T) {
			d := loaded(t, text)
			changed := *d
			changed.Name = "other"
			for view, r := range map[string]Result{"as loaded": every(t, d), "changed": every(t, &changed)} {
				r = whatElse(t, r, refused[what]...)
				shown, err := json.Marshal(r.Diagnostics)
				if err != nil || len(r.Findings) != 1 || r.Findings[0].Code != diag.SettingsCollision {
					t.Fatalf("%s: %v, %s", view, err, r.Diagnostics.Text())
				}
				if strings.Contains(string(shown), name) {
					t.Errorf("%s, the name is told: %s", view, shown)
				}
			}
		})
	}
}

// Two wagons with the same words meet in an entry that calls the one because it lists it and
// the other because every entry does, whichever comes first.
func TestWagonsAlikeThatEveryEntryCalls(t *testing.T) {
	for _, c := range []struct {
		name, first, second string
		meet                bool
	}{
		{"the earlier one", "", ", callers: [b]", true},
		{"the later one", ", callers: [b]", "", true},
		{"both", "", "", true},
		{"neither", ", callers: [a]", ", callers: [b]", false},
	} {
		_, found := collisionsOf(t, head+"entries: {a: {path: x, language: go}, b: {path: x, language: go}, c: {path: x, language: go}}\n"+
			"seams: {HTTPClient: {provider: a"+c.first+"}, HttpClient: {provider: c"+c.second+"}}\ntargets: {t: {runtime: docker-compose}}\n")
		if meet := len(found) == 1; meet != c.meet || len(found) > 1 {
			t.Errorf("%s: %d findings", c.name, len(found))
		}
	}
}

// Where a rule finds what an entry may do, or how many messages it takes, not settled, there is
// no result to compare or to show.
func TestNoResultOfWhatIsNotSettled(t *testing.T) {
	const cloud = "resources: {q: {type: queue}}\ntargets: {t: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, default_composition: cloud-managed}}\n"
	for _, c := range []struct {
		name, entry string
		built       bool
	}{
		{"an access that a queue does not have", "uses: [{resource: q, access: read}]", false},
		{"one that it has", "uses: [{resource: q, access: producer}]", true},
		{"two sizes of a batch", "triggers: [{queue: {from: q, batch: 2}}, {queue: {from: q, batch: 3}}]", false},
		{"one size", "triggers: [{queue: {from: q, batch: 2}}]", true},
	} {
		r := every(t, loaded(t, head+"entries: {a: {"+c.entry+"}}\n"+cloud))
		if built := r.built["t"] != nil; built != c.built {
			t.Errorf("%s: a result is built: %v", c.name, built)
		}
	}
}

// A finding stands at a name that is written before one that is made from an id, whichever
// comes first in their order.
func TestCollisionStandsAtAWrittenName(t *testing.T) {
	_, found := collisionsOf(t, head+"entries: {a: {uses: [q, qu]}}\nresources: {q: {type: queue, settings: {url: QU}}}\nsecrets: {qu: {}}\ntargets: {t: {runtime: docker-compose}}\n", "target.secret-not-delivered /entries/a/uses/1@t")
	if len(found) != 1 || found[0].Pointer != "/resources/q/settings/url" {
		t.Errorf("got %+v", found)
	}
}

// The entry of another code set that provides a wagon answers under its own address, however
// the wagon is said to be placed.
func TestProviderOfAnotherCodeSetIsReachedAtItsEntry(t *testing.T) {
	for _, placement := range []string{"container", "function", "external"} {
		r := every(t, loaded(t, head+"entries: {a: {path: a, language: go}, c: {path: c, language: go}}\nseams: {W: {provider: a, callers: [c], interface: i}}\n"+
			"targets: {t: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: "+placement+"}}}\n"))
		for _, u := range builtOf(t, r, "t").Units {
			if u.Name != "c" {
				continue
			}
			if got := pictureOf(u); got != "CARAVAN_RPC_PEERS map[W:{http a}]" {
				t.Errorf("%s: %s", placement, got)
			}
		}
	}
}

// What was not looked at to its end could hold an error about the whole definition.
func TestACallThatStoppedMakesNoResultUsable(t *testing.T) {
	r := Result{built: map[string]*Resolved{"t": {Target: "t"}}}
	for _, stopped := range []bool{false, true} {
		r.refused = refusedBy(nil, stopped)
		if _, ok := r.Resolved("t"); ok == stopped {
			t.Errorf("the call stopped: %v, and the result can be used: %v", stopped, ok)
		}
	}
}
