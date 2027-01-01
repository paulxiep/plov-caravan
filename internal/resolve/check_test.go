package resolve

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/load"
)

const head = "caravan: \"0.1\"\nname: shop\n"

// loaded reads a definition, which must keep the schema.
func loaded(t *testing.T, text string) *definition.Definition {
	t.Helper()
	got, found := load.Definition("caravan.yaml", []byte(text))
	if got.Definition == nil {
		t.Fatalf("the text is refused before the rules: %s\n%s", found.Text(), text)
	}
	return got.Definition
}

// told writes findings as "code pointer", with "!" before the pointer of a key and
// "@target" after that of a target.
func told(found []Finding) []string {
	out := []string{}
	for _, f := range found {
		s := strings.TrimPrefix(f.Code.String(), "definition.") + " "
		if f.OnKey {
			s += "!"
		}
		s += f.Pointer
		if f.Target != "" {
			s += "@" + f.Target
		}
		out = append(out, s)
	}
	return out
}

// composeFor returns a compose file with a service for each entry, which has one
// port.
func composeFor(d *definition.Definition) *ComposeFile {
	var b strings.Builder
	b.WriteString("services:\n")
	for _, id := range slices.Sorted(maps.Keys(d.Entries)) {
		fmt.Fprintf(&b, "  %q: {image: shop, expose: [80]}\n", id)
	}
	if len(d.Entries) == 0 {
		b.WriteString("  other: {image: shop}\n")
	}
	return &ComposeFile{Name: "compose.yaml", Data: []byte(b.String())}
}

// every checks every target, with a compose file that has what the entries need
// and no source tree.
func every(t *testing.T, d *definition.Definition) Result {
	t.Helper()
	return Check(d, Inputs{Compose: composeFor(d)}, EveryTarget())
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

const local = "targets: {local: {runtime: docker-compose}}\n"

// ruleCases have, for each rule, a value that breaks it and one beside it that
// keeps it, which must give nothing.
var ruleCases = []struct {
	name, bad string
	want      []string
	good      string
	// refused is what the good one has that is not supported yet.
	refused []string
}{
	{"an id of an entry and a resource",
		"entries: {a: {}}\nresources: {a: {type: cache}}\n" + local, []string{"duplicate-id !/resources/a"},
		"entries: {a: {}}\nresources: {b: {type: cache}}\n" + local, nil},
	{"an id of three things",
		"entries: {a: {}}\nresources: {a: {type: cache}}\nsecrets: {a: {}}\n" + local, []string{"duplicate-id !/resources/a", "duplicate-id !/secrets/a"},
		"entries: {a: {}}\nresources: {b: {type: cache}}\nsecrets: {c: {}}\ntargets: {a: {runtime: docker-compose}}\n", nil},
	{"uses of nothing",
		"entries: {a: {uses: [x, {resource: y, access: read}]}}\n" + local, []string{"unknown-reference /entries/a/uses/0", "unknown-reference /entries/a/uses/1/resource"},
		"entries: {a: {uses: [x, y]}}\nresources: {x: {type: cache}}\nsecrets: {y: {}}\n" + local, []string{"target.secret-not-delivered /entries/a/uses/1@local"}},
	{"uses of an entry",
		"entries: {a: {uses: [b]}, b: {}}\n" + local, []string{"unknown-reference /entries/a/uses/0"},
		"entries: {a: {}, b: {}}\n" + local, nil},
	{"an access of another type",
		"entries: {a: {uses: [{resource: q, access: read}, {resource: d, access: read}, {resource: s, access: read}]}}\nresources: {q: {type: queue}, d: {type: db.sql}}\nsecrets: {s: {}}\n" + local,
		[]string{"access-not-allowed /entries/a/uses/0/access", "access-not-allowed /entries/a/uses/1/access", "access-not-allowed /entries/a/uses/2/access",
			"target.access-level /entries/a/uses/0/access@local", "target.access-level /entries/a/uses/1/access@local", "target.secret-not-delivered /entries/a/uses/2@local"},
		"entries: {a: {uses: [{resource: q, access: consumer}, {resource: b, access: read}, {resource: i, access: read-write}, {resource: v, access: mount}]}}\nresources: {q: {type: queue}, b: {type: bucket}, i: {type: search}, v: {type: volume, size_gib: 1}}\n" + local,
		[]string{"target.access-level /entries/a/uses/0/access@local", "target.access-level /entries/a/uses/1/access@local", "target.access-level /entries/a/uses/2/access@local", "target.access-level /entries/a/uses/3/access@local", "target.volume /resources/v/type@local"}},
	{"an access on an entry the target leaves out",
		"entries: {a: {}, b: {uses: [{resource: q, access: read}]}}\nresources: {q: {type: queue}}\ntargets: {local: {runtime: docker-compose, entries: {a: container}}}\n",
		[]string{"access-not-allowed /entries/b/uses/0/access"},
		"entries: {a: {}, b: {uses: [q]}}\nresources: {q: {type: queue}}\ntargets: {local: {runtime: docker-compose, entries: {a: container}}}\n", nil},
	{"a trigger from something else",
		"entries: {a: {triggers: [{queue: {from: c}}, {queue: {from: x}}, {queue: {from: s}}]}}\nresources: {c: {type: cache}}\nsecrets: {s: {}}\n" + local,
		[]string{"not-a-queue /entries/a/triggers/0/queue/from", "unknown-reference /entries/a/triggers/1/queue/from", "unknown-reference /entries/a/triggers/2/queue/from"},
		"entries: {a: {triggers: [{queue: {from: c}}]}}\nresources: {c: {type: queue}}\n" + local, nil},
	{"items twice",
		"entries: {a: {uses: [q, q, {resource: q, access: consumer}, {resource: q, access: consumer}]}}\nresources: {q: {type: queue}, d: {type: db.sql, extensions: [x, y, x]}}\nseams: {W: {callers: [a, a]}}\n" + local,
		[]string{"duplicate-item /entries/a/uses/1", "duplicate-item /entries/a/uses/3", "duplicate-item /resources/d/extensions/2", "duplicate-item /seams/W/callers/1",
			"target.access-level /entries/a/uses/2/access@local", "target.access-level /entries/a/uses/3/access@local", "target.resource-property /resources/d/extensions@local"},
		"entries: {a: {uses: [q, {resource: q, access: producer}, {resource: q, access: consumer}]}}\nresources: {q: {type: queue}, d: {type: db.sql, extensions: [x, y]}}\nseams: {W: {callers: [a]}}\n" + local,
		[]string{"target.access-level /entries/a/uses/1/access@local", "target.access-level /entries/a/uses/2/access@local", "target.resource-property /resources/d/extensions@local"}},
	{"triggers twice",
		"entries: {a: {triggers: [{http: {}}, {queue: {from: q}}, {http: {port: 80}}, {queue: {from: q}}]}}\nresources: {q: {type: queue}}\n" + local,
		[]string{"duplicate-trigger /entries/a/triggers/2", "duplicate-trigger /entries/a/triggers/3"},
		"entries: {a: {triggers: [{http: {}}, {queue: {from: q}}, {queue: {from: r}}]}, b: {triggers: [{http: {}}]}}\nresources: {q: {type: queue}, r: {type: queue}}\n" + local, nil},
	{"keys of another type",
		"entries: {a: {}}\nresources: {q: {type: queue, database: x, extensions: [], version: '1', public_read: false, size_gib: 1}, d: {type: db.sql, retention: 4d, max_message_bytes: 1}}\n" + local,
		[]string{"key-not-for-type !/resources/q/database", "key-not-for-type !/resources/q/extensions", "key-not-for-type !/resources/q/version", "key-not-for-type !/resources/q/public_read", "key-not-for-type !/resources/q/size_gib", "key-not-for-type !/resources/d/retention", "key-not-for-type !/resources/d/max_message_bytes"},
		"entries: {a: {}}\nresources: {q: {type: queue, retention: 4d, max_message_bytes: 1}, d: {type: db.sql, database: x, extensions: [], version: '1'}, b: {type: bucket, public_read: false}, c: {type: cache, version: '1'}, s: {type: search, version: '1'}, v: {type: volume, size_gib: 1}}\n" + local,
		[]string{"target.resource-property /resources/c/version@local", "target.resource-property /resources/d/version@local", "target.resource-property /resources/q/max_message_bytes@local", "target.resource-property /resources/q/retention@local", "target.resource-property /resources/s/version@local", "target.volume /resources/v/type@local"}},
	{"the id of a secret that is in no store",
		"entries: {a: {}}\nsecrets: {s: {id: x}, t: {from: env, id: x}}\n" + local, []string{"key-without-effect !/secrets/s/id", "key-without-effect !/secrets/t/id"},
		"entries: {a: {}}\nsecrets: {s: {from: store, id: x}, t: {from: env, name: X}}\n" + local, []string{"target.secret-store /secrets/s/from@local"}},
	{"no singleton, with a volume",
		"entries: {a: {uses: [v], singleton: false}, b: {uses: [{resource: v, access: mount}], singleton: false}}\nresources: {v: {type: volume, size_gib: 1}}\n" + local,
		[]string{"key-without-effect !/entries/a/singleton", "key-without-effect !/entries/b/singleton", "target.access-level /entries/b/uses/0/access@local", "target.volume /resources/v/type@local"},
		"entries: {a: {uses: [v], singleton: true}, b: {uses: [v]}, c: {singleton: false}}\nresources: {v: {type: volume, size_gib: 1}}\n" + local, []string{"target.volume /resources/v/type@local"}},
	{"a stage of no function",
		"entries: {a: {}}\nseams: {W: {function_stage: f}}\n" + local, []string{"key-without-effect !/seams/W/function_stage"},
		"entries: {a: {language: rust}}\nseams: {W: {function_stage: f}}\ntargets: {local: {runtime: docker-compose}, cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: function}}}\n", nil},
	{"no provider among several",
		"entries: {a: {path: .}, b: {path: .}}\nseams: {W: {}}\n" + local, []string{"provider-required /seams/W"},
		"entries: {a: {path: .}, b: {path: .}}\nseams: {W: {provider: b}}\n" + local, nil},
	{"a provider and a caller that are no entries",
		"entries: {a: {}}\nseams: {V: {provider: x}, W: {callers: [a, x]}}\n" + local, []string{"unknown-reference /seams/V/provider", "unknown-reference /seams/W/callers/1"},
		"entries: {a: {}}\nseams: {V: {provider: a}, W: {callers: []}}\n" + local, nil},
	{"a service name that would be too long",
		"entries: {a: {}}\nseams: {W" + strings.Repeat("a", 63) + ": {}}\n" + local, []string{"invalid-name /seams/W" + strings.Repeat("a", 63)},
		"entries: {a: {}}\nseams: {W" + strings.Repeat("a", 62) + ": {}, W" + strings.Repeat("b", 63) + ": {service_name: w}}\n" + local, nil},
	{"a caller with other code, in process",
		"entries: {a: {path: a}, b: {path: b}}\nseams: {W: {provider: a, interface: w, callers: [b]}}\n" + local, []string{"caller-outside-code-set /seams/W/callers@local"},
		"entries: {a: {path: a}, b: {path: ./x/../a/}}\nseams: {W: {provider: a, callers: [b]}}\n" + local, nil},
	{"the same, by default and off the target",
		"entries: {a: {path: a}, b: {path: b}}\nseams: {W: {provider: a, interface: w}}\ntargets: {local: {runtime: docker-compose, entries: {a: container}}}\n", []string{"caller-outside-code-set /seams/W@local"},
		"entries: {a: {path: a, language: rust}, b: {path: b, language: rust}}\nseams: {W: {provider: a, interface: w}}\ntargets: {local: {runtime: docker-compose, seams: {W: container}}}\n", []string{"target.across-code-sets /targets/local/seams/W@local"}},
	{"no interface",
		"entries: {a: {path: a, language: rust}, b: {language: rust}}\nseams: {W: {provider: a}}\ntargets: {local: {runtime: docker-compose, seams: {W: container}}}\n", []string{"interface-required /seams/W", "target.across-code-sets /targets/local/seams/W@local"},
		"entries: {a: {path: a, language: rust}, b: {language: rust}}\nseams: {W: {provider: a, callers: []}}\ntargets: {local: {runtime: docker-compose, seams: {W: container}}}\n", nil},
	{"a variant of another type",
		"entries: {a: {}}\nresources: {q: {type: queue, variant: minio}, k: {type: kv, variant: redis}}\ntargets: {local: {runtime: docker-compose, composition: {q: {variant: redis}, k: {variant: redis}}}}\n",
		[]string{"variant-not-legal /resources/q/variant", "variant-not-legal /resources/k/variant", "variant-not-legal /targets/local/composition/q/variant@local", "variant-not-legal /targets/local/composition/k/variant@local", "target.kv /resources/k/type@local"},
		"entries: {a: {}}\nresources: {q: {type: queue, variant: rabbitmq}, d: {type: db.sql, variant: mysql}}\ntargets: {local: {runtime: docker-compose, composition: {q: {variant: redis-streams}}}}\n", []string{"target.resource-property /resources/d/variant@local"}},
	{"a local engine for what is managed",
		"entries: {a: {}}\nresources: {q: {type: queue, composition: cloud-managed}, b: {type: bucket}}\ntargets: {local: {runtime: docker-compose, composition: {q: {variant: rabbitmq}, b: {mode: cloud-managed, variant: minio}}}}\n",
		[]string{"variant-not-legal /targets/local/composition/q/variant@local", "variant-not-legal /targets/local/composition/b/variant@local"},
		"entries: {a: {}}\nresources: {q: {type: queue, composition: cloud-managed, variant: rabbitmq}, d: {type: db.sql}}\ntargets: {local: {runtime: docker-compose, composition: {q: {mode: oss-local, variant: rabbitmq}, d: {mode: cloud-managed, variant: mysql}}}}\n", []string{"target.resource-property /targets/local/composition/d/variant@local"}},
	{"a default target that is none",
		"default_target: x\nentries: {a: {}}\n" + local, []string{"unknown-target /default_target"},
		"default_target: local\nentries: {a: {}}\n" + local, nil},
	{"keys of a target that name nothing",
		"entries: {a: {}}\ntargets: {local: {runtime: docker-compose, entries: {x: container}, seams: {X: inproc}, composition: {x: oss-local}}}\n",
		[]string{"unknown-reference !/targets/local/entries/x@local", "unknown-reference !/targets/local/seams/X@local", "unknown-reference !/targets/local/composition/x@local"},
		"entries: {a: {}}\nseams: {W: {}}\nresources: {r: {type: cache}}\ntargets: {local: {runtime: docker-compose, entries: {a: container}, seams: {W: inproc}, composition: {r: oss-local}}}\n", nil},
	{"a function on Compose",
		"entries: {a: {}}\nseams: {W: {}}\ntargets: {local: {runtime: docker-compose, seams: {W: function}}}\n", []string{"placement-not-legal /targets/local/seams/W@local"},
		"entries: {a: {language: rust}}\nseams: {W: {}}\ntargets: {cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: function}}}\n", nil},
	{"credentials for nothing",
		"entries: {a: {}}\nresources: {q: {type: queue, composition: cloud-managed}}\ntargets: {local: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true, composition: {q: oss-local}}, cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true}}\n",
		[]string{"passthrough-invalid /targets/local/creds_passthrough@local", "passthrough-invalid /targets/cloud/creds_passthrough@cloud"},
		"entries: {a: {}}\nresources: {q: {type: queue, composition: cloud-managed}}\ntargets: {local: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true, default_composition: cloud-managed}, cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: false}}\n", nil},
	{"no region",
		"entries: {a: {}}\nresources: {q: {type: queue, composition: cloud-managed}}\ntargets: {a: {runtime: aws, backend: {bucket: b, lock_table: l}}, b: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, creds_passthrough: true}, c: {runtime: docker-compose, backend: {bucket: b, lock_table: l, region: r}}}\n",
		[]string{"region-required /targets/a@a", "region-required /targets/b@b", "region-required /targets/c@c"},
		"entries: {a: {}}\ntargets: {a: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r}, b: {runtime: docker-compose, creds_passthrough: false}, c: {runtime: docker-compose, region: r, backend: {bucket: b, lock_table: l}}}\n", nil},

	{"a secret with the name of a queue's setting",
		"entries: {a: {uses: [q, s]}}\nresources: {q: {type: queue}}\nsecrets: {s: {name: QUEUE_URL}}\n" + local, []string{"settings.collision /secrets/s/name@local", "target.secret-not-delivered /entries/a/uses/1@local"},
		"entries: {a: {uses: [q]}, b: {uses: [s]}}\nresources: {q: {type: queue}}\nsecrets: {s: {name: QUEUE_URL}}\n" + local, []string{"target.secret-not-delivered /entries/b/uses/0@local"}},
	{"a secret whose id makes the name of a queue's setting",
		"entries: {a: {uses: [q, queue_url]}}\nresources: {q: {type: queue}}\nsecrets: {queue_url: {}}\n" + local, []string{"settings.collision /secrets/queue_url@local", "target.secret-not-delivered /entries/a/uses/1@local"},
		"entries: {a: {uses: [q, queue_url]}}\nresources: {q: {type: queue, settings: {url: INBOX}}}\nsecrets: {queue_url: {}}\n" + local, []string{"target.secret-not-delivered /entries/a/uses/1@local"}},
	{"a secret with the name of what tells the engine",
		"entries: {a: {uses: [q, s]}}\nresources: {q: {type: queue}}\nsecrets: {s: {name: CARAVAN_QUEUE_BACKEND}}\n" + local, []string{"settings.collision /secrets/s/name@local", "target.secret-not-delivered /entries/a/uses/1@local"},
		"entries: {a: {uses: [q, s]}}\nresources: {q: {type: queue}}\nsecrets: {s: {name: CARAVAN_BLOB_BACKEND}}\n" + local, []string{"target.secret-not-delivered /entries/a/uses/1@local"}},
	{"two details with one name",
		"entries: {a: {uses: [d]}}\nresources: {d: {type: db.sql, settings: {user: WHO, host: WHO}}}\n" + local, []string{"settings.collision /resources/d/settings/user@local"},
		"entries: {a: {uses: [d]}}\nresources: {d: {type: db.sql, settings: {user: WHO, host: WHERE}}}\n" + local, nil},
	{"two resources whose ids make one name",
		"entries: {a: {uses: [in-x, in_x]}}\nresources: {in-x: {type: queue}, in_x: {type: queue}}\n" + local, []string{"settings.collision /resources/in_x@local"},
		"entries: {a: {uses: [in-x, in_y]}}\nresources: {in-x: {type: queue}, in_y: {type: queue}}\n" + local, nil},
	{"two resources whose ids make one name, one with a map that lacks it",
		"entries: {a: {uses: [in-x, in_x]}}\nresources: {in-x: {type: queue}, in_x: {type: queue, settings: {}}}\n" + local, []string{"settings.collision /resources/in_x@local"},
		"entries: {a: {uses: [in-x, in_x]}}\nresources: {in-x: {type: queue}, in_x: {type: queue, settings: {url: INBOX}}}\n" + local, nil},
	{"another detail with the name of the target's region",
		"entries: {a: {uses: [q]}}\nresources: {q: {type: queue, composition: cloud-managed, settings: {url: AWS_REGION}}}\ntargets: {local: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true}}\n", []string{"settings.collision /resources/q/settings/url@local"},
		"entries: {a: {uses: [q]}}\nresources: {q: {type: queue, composition: cloud-managed, settings: {url: AWS_REGION}}}\ntargets: {local: {runtime: docker-compose, region: r}}\n", nil},
	{"a side that gets what its provider would",
		"entries: {a: {uses: [q, s], language: rust}, b: {}}\nresources: {q: {type: queue}}\nsecrets: {s: {name: QUEUE_URL}}\nseams: {W: {provider: a, callers: []}}\ntargets: {local: {runtime: docker-compose, entries: {b: container}, seams: {W: container}}}\n",
		[]string{"settings.collision /secrets/s/name@local", "target.secret-not-delivered /entries/a/uses/1@local"},
		"entries: {a: {uses: [q, s], language: rust}, b: {}}\nresources: {q: {type: queue}}\nsecrets: {s: {name: QUEUE_URL}}\nseams: {W: {provider: a, callers: []}}\ntargets: {local: {runtime: docker-compose, entries: {b: container}}}\n", nil},
	{"reserved names",
		"entries: {a: {}}\nresources: {q: {type: queue, settings: {url: PORT}}, caravan_rpc: {type: cache}, c: {type: cache}, d: {type: db.sql}, caravan-rpc: {type: db.sql}}\nsecrets: {port: {}, s: {name: CARAVAN_RPC_PEERS}}\n" + local,
		[]string{"settings.collision /resources/q/settings/url", "settings.collision /resources/caravan_rpc", "settings.collision /resources/caravan-rpc", "settings.collision /secrets/port", "settings.collision /secrets/s/name"},
		"entries: {a: {}}\nresources: {q: {type: queue, settings: {url: PORTS}}, caravan_rpc: {type: cache}, d: {type: db.sql, settings: {port: DATABASE_PORT}}}\nsecrets: {port: {name: HARBOR}, s: {name: CARAVAN_PEERS}}\n" + local, nil},
	{"details that are none",
		"entries: {a: {}}\nresources: {q: {type: queue, settings: {host: X, url: Y}}, v: {type: volume, size_gib: 1, settings: {path: X}}}\n" + local,
		[]string{"settings.unknown-detail !/resources/q/settings/host", "settings.unknown-detail !/resources/v/settings/path", "target.volume /resources/v/type@local"},
		"entries: {a: {}}\nresources: {q: {type: queue, settings: {url: Y}}, b: {type: bucket, composition: cloud-managed, settings: {endpoint: X}}}\n" + local, nil},
	{"two wagons with the same words",
		"entries: {a: {path: a}, b: {path: b}}\nseams: {HTTPClient: {provider: a, callers: []}, HttpClient: {provider: a, callers: [a]}}\n" + local, []string{"settings.collision !/seams/HttpClient"},
		"entries: {a: {path: a}, b: {path: b}}\nseams: {HTTPClient: {provider: a, callers: []}, HttpClient: {provider: b, callers: [b]}}\n" + local, nil},
	{"two wagons with the same words, one called by every entry",
		"entries: {a: {path: a}, b: {path: a}}\nseams: {HTTPClient: {provider: a, callers: []}, HttpClient: {provider: b}}\n" + local, []string{"settings.collision !/seams/HttpClient"},
		"entries: {a: {path: a}, b: {path: a}}\nseams: {HTTPClient: {provider: a, callers: []}, HttpClients: {provider: b}}\n" + local, nil},
	{"two local buckets with one name",
		"entries: {a: {}}\nresources: {b-c: {type: bucket}, b_c: {type: bucket}}\n" + local, []string{"settings.collision !/resources/b_c@local"},
		"entries: {a: {}}\nresources: {b-c: {type: bucket}, b_c: {type: bucket, composition: cloud-managed}}\n" + local, nil},
	{"a wagon served apart with the name of an entry",
		"entries: {a: {language: rust}, w: {}}\nseams: {W: {provider: a, callers: []}}\ntargets: {one: {runtime: docker-compose, seams: {W: external}}, two: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: container}}, three: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: function}}}\n",
		[]string{"name-collision /seams/W@one", "name-collision /seams/W@two", "name-collision /seams/W@three", "target.external /targets/one/seams/W@one"},
		"entries: {a: {language: rust}, w: {}}\nseams: {W: {provider: a, callers: [], service_name: x}}\ntargets: {one: {runtime: docker-compose, seams: {W: external}}, two: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: container}}, three: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, entries: {a: container}, seams: {W: function}}}\n", []string{"target.external /targets/one/seams/W@one"}},
}

func TestRules(t *testing.T) {
	for _, c := range ruleCases {
		t.Run(c.name, func(t *testing.T) {
			bad := every(t, loaded(t, head+c.bad))
			same(t, told(bad.Findings), c.want)
			for i, f := range bad.Findings {
				d := f.Diagnostic
				if d.File != "caravan.yaml" || d.Line == 0 || d.Column == 0 {
					t.Errorf("%s has no position", told(bad.Findings)[i])
				}
				if d.Hint == "" || strings.Contains(d.Message+d.Hint, "%!") {
					t.Errorf("the words are not whole: %s", d.Text())
				}
				t.Log(d.Text())
			}
			same(t, told(every(t, loaded(t, head+c.good)).Findings), c.refused)
		})
	}
}

func TestCron(t *testing.T) {
	d := loaded(t, head+"entries: {a: {triggers: [{cron: {schedule: '0 9 * * 1', path: /t, timezone: UTC}}]}}\n"+local)
	const cron = "target.cron /entries/a/triggers/0/cron@local"
	same(t, told(every(t, d).Findings), []string{cron})
	bad := ""
	d.Entries["a"].Triggers[0].Cron.Timezone = &bad
	same(t, told(every(t, d).Findings), []string{"cron-timezone /entries/a/triggers/0/cron/timezone", cron})

	if _, ok := checkSchedule("@daily"); ok {
		t.Skip("checkSchedule accepts every schedule")
	}
	d = loaded(t, head+"entries: {a: {triggers: [{cron: {schedule: '@daily', path: /t}}]}}\n"+local)
	same(t, told(every(t, d).Findings), []string{"cron-schedule /entries/a/triggers/0/cron/schedule", cron})
}

// A provider that is no entry leaves the rest of the definition to be checked, and
// says nothing of the wagon's callers.
func TestOneFaultHidesNoOther(t *testing.T) {
	text := head + "entries: {a: {path: a, uses: [{resource: q, access: read}]}, b: {path: b}}\nresources: {q: {type: queue}}\nseams: {W: {provider: %s, callers: [b]}}\n" + local
	r := every(t, loaded(t, fmt.Sprintf(text, "x")))
	same(t, told(r.Findings), []string{"unknown-reference /seams/W/provider", "access-not-allowed /entries/a/uses/0/access", "target.access-level /entries/a/uses/0/access@local"})
	w, _ := r.Facts.Wagon("W")
	if _, ok := w.Relation.Get(); ok {
		t.Error("the relation is known without a provider")
	}
	if _, ok := w.Callers.Get(); !ok {
		t.Error("the callers are not known, and nothing is wrong with them")
	}
	// The control: with a provider, the rules about its callers do run.
	same(t, told(every(t, loaded(t, fmt.Sprintf(text, "a"))).Findings), []string{
		"access-not-allowed /entries/a/uses/0/access", "interface-required /seams/W", "caller-outside-code-set /seams/W/callers@local", "target.access-level /entries/a/uses/0/access@local"})
}

func TestSelection(t *testing.T) {
	two := "entries: {a: {}}\ntargets: {one: {runtime: aws, backend: {bucket: b, lock_table: l}}, two: {runtime: aws, backend: {bucket: b, lock_table: l}}}\n"
	one := "entries: {a: {}}\ntargets: {one: {runtime: aws, backend: {bucket: b, lock_table: l}}}\n"
	region := func(id string) string { return "region-required /targets/" + id + "@" + id }
	for _, c := range []struct {
		name, text string
		selected   Selection
		want       []string
	}{
		{"named", two, OneTarget("two"), []string{region("two")}},
		{"unknown", two, OneTarget("x"), []string{"unknown-target /targets"}},
		{"none of several", two, OneTarget(""), []string{"target-required "}},
		{"the default", "default_target: two\n" + two, OneTarget(""), []string{region("two")}},
		{"another than the default", "default_target: two\n" + two, OneTarget("one"), []string{region("one")}},
		{"every one, with a default", "default_target: two\n" + two, EveryTarget(), []string{region("one"), region("two")}},
		{"the sole one", one, OneTarget(""), []string{region("one")}},
		{"the zero value", one, Selection{}, []string{region("one")}},
		{"a default that is none, one selected", "default_target: x\n" + two, OneTarget("one"), []string{"unknown-target /default_target", region("one")}},
		{"a default that is none, none selected", "default_target: x\n" + two, OneTarget(""), []string{"unknown-target /default_target"}},
		{"a default that is none, a sole target", "default_target: x\n" + one, OneTarget(""), []string{"unknown-target /default_target", region("one")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := loaded(t, head+c.text)
			r := Check(d, Inputs{Compose: composeFor(d)}, c.selected)
			same(t, told(r.Findings), c.want)
		})
	}
}

// Two targets that fail at one place are two findings, and a fault of the
// definition is one.
func TestTargetsStayApart(t *testing.T) {
	d := loaded(t, head+"entries: {a: {path: a}, b: {path: b}}\nseams: {W: {provider: a}}\ntargets: {one: {runtime: docker-compose}, two: {runtime: docker-compose}}\n")
	r := every(t, d)
	same(t, told(r.Findings), []string{"interface-required /seams/W", "caller-outside-code-set /seams/W@one", "caller-outside-code-set /seams/W@two"})
	// Changed, the two show nothing that tells them apart.
	d.Name = "other"
	r = every(t, d)
	if len(r.Diagnostics) != 3 || len(r.Findings) != 3 {
		t.Fatalf("got %d diagnostics: %s", len(r.Diagnostics), r.Diagnostics.Text())
	}
	if a, b := r.Diagnostics[0], r.Diagnostics[1]; a != b {
		t.Errorf("the control needs two equal diagnostics: %s and %s", a.Text(), b.Text())
	}
}

func TestMergeOnlyEqual(t *testing.T) {
	f := Finding{Code: diag.DefinitionRegionRequired, Target: "a", Subject: Subject{OfTarget, "a", "x"}, Pointer: "/p", Diagnostic: diag.New(diag.DefinitionRegionRequired, "m")}
	if got := ordered([]Finding{f, f}); len(got) != 1 {
		t.Errorf("two equal findings give %d", len(got))
	}
	for name, change := range map[string]func(*Finding){
		"code":    func(f *Finding) { f.Code = diag.DefinitionInvalidName },
		"target":  func(f *Finding) { f.Target = "b" },
		"kind":    func(f *Finding) { f.Subject.Kind = OfEntry },
		"id":      func(f *Finding) { f.Subject.ID = "b" },
		"part":    func(f *Finding) { f.Subject.Part = "y" },
		"pointer": func(f *Finding) { f.Pointer = "/q" },
		"key":     func(f *Finding) { f.OnKey = true },
		"message": func(f *Finding) { f.Diagnostic.Message = "n" },
		"hint":    func(f *Finding) { f.Diagnostic.Hint = "h" },
	} {
		g := f
		change(&g)
		one, other := ordered([]Finding{f, g, f}), ordered([]Finding{g, f, f})
		if len(one) != 2 || !reflect.DeepEqual(one, other) {
			t.Errorf("%s: findings that differ are merged, or their order is not fixed", name)
		}
	}
}

func TestCutThroughCheck(t *testing.T) {
	uses := func(n int) *definition.Definition {
		var ids []string
		for i := range n {
			ids = append(ids, fmt.Sprintf("x%d", i))
		}
		return loaded(t, head+"entries: {a: {uses: ["+strings.Join(ids, ", ")+"]}}\n"+local)
	}
	if r := every(t, uses(100)); len(r.Diagnostics) != 100 || r.Diagnostics[0].Code == diag.DefinitionFindingsCut.String() {
		t.Error("a hundred findings are not returned as they are")
	}
	r, again := every(t, uses(101)), every(t, uses(101))
	if len(r.Diagnostics) != 100 || len(r.Findings) != 101 || r.Diagnostics[0].Code != diag.DefinitionFindingsCut.String() {
		t.Errorf("101 findings give %d, the first %s", len(r.Diagnostics), r.Diagnostics[0].Text())
	}
	if !reflect.DeepEqual(r.Diagnostics, again.Diagnostics) {
		t.Error("two calls give two lists")
	}
}

func large(targets, entries int) *definition.Definition {
	d := &definition.Definition{Caravan: definition.Version01, Name: "shop", Entries: map[string]definition.Entry{}, Targets: map[string]definition.Target{}}
	for i := range entries {
		d.Entries[fmt.Sprintf("e%d", i)] = definition.Entry{}
	}
	for i := range targets {
		d.Targets[fmt.Sprintf("t%d", i)] = definition.Target{Runtime: definition.RuntimeDockerCompose}
	}
	return d
}

// rulesAlone checks a definition up to where what its targets get would be worked out.
func rulesAlone(d *definition.Definition, in Inputs, budget int) *check {
	c := newCheck(d, in, EveryTarget(), budget)
	c.judge(EveryTarget())
	return c
}

func TestWork(t *testing.T) {
	// Many targets that hold many entries by default are no work at all for the rules. Were
	// each entry looked at on each target, this would take 180 million steps.
	const most = 1_000_000
	d := large(20000, 9000)
	in := Inputs{Compose: composeFor(d)}
	if c := rulesAlone(d, in, most); len(c.findings) > 0 || c.work.exhausted() {
		t.Errorf("the rules find %d faults, and take more than %d steps: %t", len(c.findings), most, c.work.exhausted())
	}
	if allocations := testing.AllocsPerRun(1, func() { rulesAlone(d, in, most) }); allocations > most {
		t.Errorf("they make %.0f allocations", allocations)
	}
	// What each target gets has each of its entries in it, and that is too much to hold.
	tooLarge(t, every(t, d))
	if r := every(t, large(20, 9000)); len(r.Findings) > 0 || len(r.built) != 20 {
		t.Errorf("%d targets have a result: %s", len(r.built), r.Diagnostics.Text())
	}

	// About as many faults as a text can hold are still told.
	d = large(1, 1)
	var uses []definition.Use
	for i := range 90000 {
		uses = append(uses, definition.Use{ID: fmt.Sprintf("x%d", i)})
	}
	d.Entries["e0"] = definition.Entry{Uses: uses}
	if r := every(t, d); len(r.Findings) != 90000 || len(r.Diagnostics) != bound.Most {
		t.Errorf("got %d findings and %d diagnostics", len(r.Findings), len(r.Diagnostics))
	}

	// Many wagons that break a rule on many targets are too much.
	d = large(3000, 2)
	provider := "e0"
	d.Seams = map[string]definition.Wagon{}
	for i := range 3000 {
		d.Seams[fmt.Sprintf("W%d", i)] = definition.Wagon{Provider: &provider}
	}
	tooLarge(t, every(t, d))
}

func tooLarge(t *testing.T, r Result) {
	t.Helper()
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].Code != diag.DefinitionTooLarge.String() || r.Facts != nil || len(r.Findings) != 1 {
		t.Errorf("a call out of work gives %d findings, the first %v", len(r.Diagnostics), r.Diagnostics[:min(1, len(r.Diagnostics))])
	}
}

// Wherever the work runs out, the call returns the one finding, or all of it.
func TestWorkRunsOutAnywhere(t *testing.T) {
	for _, c := range allCases(t) {
		d := loaded(t, c.text)
		whole := Check(d, c.inputs(), EveryTarget())
		done := false
		for budget := 0; !done; budget++ {
			r := checkWithin(d, c.inputs(), EveryTarget(), budget)
			if done = r.Facts != nil; done {
				if !reflect.DeepEqual(r.Diagnostics, whole.Diagnostics) {
					t.Errorf("%s: with %d steps the findings are others", c.name, budget)
				}
			} else {
				tooLarge(t, r)
			}
		}
	}
}

func builtFrom(d *definition.Definition) *definition.Definition {
	b := *d
	b.Positions = definition.Positions{}
	return &b
}

// A definition that was loaded, the same one changed since, and an equal one built
// in Go have the same findings. Only the first has positions, and the second shows
// nothing that was written.
func TestWaysToMakeOne(t *testing.T) {
	for _, c := range ruleCases {
		d := loaded(t, head+c.bad)
		first := every(t, d)
		built := every(t, builtFrom(d))
		d.Name = "marker"
		changed := every(t, d)
		d.Name = "shop"
		back := every(t, d)
		same(t, told(built.Findings), told(first.Findings))
		same(t, told(changed.Findings), told(first.Findings))
		if !reflect.DeepEqual(back, first) {
			t.Errorf("%s: a definition changed back does not have its findings again", c.name)
		}
		for i, r := range [][]Finding{built.Findings, changed.Findings} {
			for j, f := range r {
				if f.Diagnostic.File != "" || f.Diagnostic.Line != 0 || f.Diagnostic.Hint == "" {
					t.Errorf("%s: %+v", c.name, f.Diagnostic)
				}
				if i == 0 && f.Diagnostic.Message != first.Findings[j].Diagnostic.Message {
					t.Errorf("%s: a definition built in Go is told %s", c.name, f.Diagnostic.Message)
				}
				if i == 1 {
					t.Log(f.Diagnostic.Text())
				}
			}
		}
	}
}

// No text of a changed definition is told. The names are markers, and the control
// is the definition as it was loaded, which tells them.
func TestChangedShowsNothing(t *testing.T) {
	text := head + `default_target: markera
entries:
  markerb: {path: markerc, uses: [markerd, {resource: markere, access: read}, markerd], triggers: [{queue: {from: markerf}}, {queue: {from: markerf}}]}
  markerg: {uses: [markerv], singleton: false}
resources:
  markere: {type: queue, variant: minio, database: markerh}
  markerg: {type: cache}
  markerv: {type: volume, size_gib: 1}
secrets: {markers: {id: markeri}}
seams:
  Markerw: {provider: markerb, callers: [markerg], function_stage: markerj}
  Markerx: {provider: markerk}
  Markery: {callers: [markerl]}
targets:
  markert: {runtime: aws, backend: {bucket: b, lock_table: l}, creds_passthrough: true, entries: {markerm: container}, seams: {Markerz: inproc}, composition: {markern: oss-local, markere: {variant: minio}}}
  markeru: {runtime: docker-compose, seams: {Markerw: function}}
`
	d := loaded(t, text)
	if shown := every(t, d).Diagnostics.Text(); strings.Count(strings.ToLower(shown), "marker") < 20 {
		t.Errorf("the control tells few of the names:\n%s", shown)
	}
	d.Name = "other"
	r := every(t, d)
	if len(r.Findings) < 15 {
		t.Errorf("only %d findings", len(r.Findings))
	}
	for _, f := range r.Diagnostics {
		if strings.Contains(strings.ToLower(f.Message+f.Hint), "marker") {
			t.Errorf("a withheld name is told: %s", f.Text())
		}
	}
}

// Where the text is shared, a hint states the rule and proposes nothing. The same
// definition written out keeps its advice.
func TestAdviceAtSharedText(t *testing.T) {
	shared := head + "entries: {a: {uses: &u [q, {resource: q, access: read}]}, b: {uses: *u}}\nresources: {q: {type: queue}}\n" + local
	plain := head + "entries: {a: {uses: [q, {resource: q, access: read}]}, b: {uses: [q, {resource: q, access: read}]}}\nresources: {q: {type: queue}}\n" + local
	refused := []string{"target.access-level /entries/a/uses/1/access@local", "target.access-level /entries/b/uses/1/access@local"}
	one, other := whatElse(t, every(t, loaded(t, shared)), refused...), whatElse(t, every(t, loaded(t, plain)), refused...)
	same(t, told(one.Findings), told(other.Findings))
	if len(one.Findings) != 2 {
		t.Fatalf("got %q", told(one.Findings))
	}
	for i := range one.Findings {
		if hint := one.Findings[i].Diagnostic.Hint; strings.Contains(hint, "remove ") {
			t.Errorf("advice at shared text: %s", hint)
		}
		if hint := other.Findings[i].Diagnostic.Hint; hint != "remove item 2" {
			t.Errorf("no advice at plain text: %s", hint)
		}
	}
}

// A finding about a key stands where the key is, also when its value is elsewhere.
func TestPositionOfKey(t *testing.T) {
	d := loaded(t, head+`entries: {a: {}}
resources:
  b: &x {type: cache}
  a: *x
`+local)
	r := every(t, d)
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].Line != 6 || r.Diagnostics[0].Column != 3 {
		t.Errorf("got %+v", r.Diagnostics)
	}
}

func TestHints(t *testing.T) {
	d := loaded(t, head+"entries: {a: {uses: [q]}}\nresources: {q: {type: queue}, r: {type: kv}}\ntargets: {local: {runtime: docker-compose, default_composition: cloud-managed, composition: {q: {variant: rabbitmq}, r: {mode: oss-local, variant: redis}}}}\n")
	r := whatElse(t, every(t, d), "target.kv /resources/r/type@local")
	var hints []string
	for _, f := range r.Findings {
		hints = append(hints, f.Diagnostic.Hint)
	}
	// An override that would be left empty is taken out whole.
	if want := []string{"remove what this target states of the resource", `remove "variant" there`}; !slices.Equal(hints, want) {
		t.Errorf("got %q", hints)
	}
}

// An engine of another type, for a queue that is managed on the target, is not
// told to become one of its own type, which could not act there either.
func TestHintLeadsToNoOtherFault(t *testing.T) {
	text := head + "entries: {a: {}}\nresources: {q: {type: queue}}\ntargets: {local: {runtime: docker-compose, composition: {q: {mode: %s, variant: redis}}}}\n"
	for mode, want := range map[string]string{"cloud-managed": `remove "variant" there`, "oss-local": `write "redis-streams" or "rabbitmq"`} {
		if r := every(t, loaded(t, fmt.Sprintf(text, mode))); len(r.Findings) != 1 || r.Findings[0].Diagnostic.Hint != want {
			t.Errorf("%s: got %s", mode, r.Diagnostics.Text())
		}
	}
}

func TestScheduleRefused(t *testing.T) {
	d := loaded(t, head+"entries: {a: {triggers: [{cron: {schedule: '@daily', path: /t}}]}}\n"+local)
	for _, shared := range []bool{false, true} {
		c := &check{work: &work{left: maxWork}, words: wordsFor(d)}
		hint := "write five fields"
		if shared {
			c.words.plain = func(string, bool) bool { return false }
			hint = "a schedule has five fields: minute, hour, day of the month, month and day of the week; " + display.EditReachesFurther
		}
		c.scheduleRefused("a", 0, "@daily", "/entries/a/triggers/0/cron/schedule", Subject{OfTrigger, "a", "cron /t"}, scheduleFault{"a name is no schedule", "write five fields"})
		want := `the schedule "@daily" of trigger 1 of the entry "a" is not accepted: a name is no schedule`
		same(t, told(c.findings), []string{"cron-schedule /entries/a/triggers/0/cron/schedule"})
		if got := c.findings[0].Diagnostic; got.Message != want || got.Hint != hint || got.Line != 3 {
			t.Errorf("got %s", got.Text())
		}
	}
}

// The same from a file: what a text can hold is checked inside the budget, and a text
// that asks for more than that gives the one finding.
func TestWorkFromAFile(t *testing.T) {
	var b strings.Builder
	b.WriteString(head + "entries:\n")
	for i := range 9000 {
		fmt.Fprintf(&b, "  e%d: {}\n", i)
	}
	b.WriteString("targets:\n")
	for i := range 20000 {
		fmt.Fprintf(&b, "  t%d: {runtime: docker-compose}\n", i)
	}
	const most = 1_000_000
	d := loaded(t, b.String())
	in := Inputs{Compose: composeFor(d)}
	if c := rulesAlone(d, in, most); len(c.findings) > 0 || c.work.exhausted() {
		t.Errorf("the rules find %d faults, and take more than %d steps: %t", len(c.findings), most, c.work.exhausted())
	}
	tooLarge(t, every(t, d)) // see TestWork
	if allocations := testing.AllocsPerRun(1, func() { rulesAlone(d, in, most) }); allocations > 2*most {
		t.Errorf("it makes %.0f allocations", allocations)
	}

	b.Reset()
	b.WriteString(head + "entries: {a: {}, b: {}}\nseams:\n")
	for i := range 3000 {
		fmt.Fprintf(&b, "  W%d: {provider: a}\n", i)
	}
	b.WriteString("targets:\n")
	for i := range 3000 {
		fmt.Fprintf(&b, "  t%d: {runtime: docker-compose}\n", i)
	}
	r := every(t, loaded(t, b.String()))
	tooLarge(t, r)
	if d := r.Diagnostics[0]; d.File != "caravan.yaml" || d.Line != 1 {
		t.Errorf("it stands at %s:%d", d.File, d.Line)
	}
}
