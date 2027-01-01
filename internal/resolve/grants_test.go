package resolve

import (
	"fmt"
	"testing"
)

const thingsToUse = "resources: {q: {type: queue}, b: {type: bucket}, d: {type: db.sql}, v: {type: volume, size_gib: 1}}\nsecrets: {s: {}}\n"

func TestTies(t *testing.T) {
	for _, c := range []struct{ entry, want string }{
		{"", "{resources:[] secrets:[] messages:[] unsettled:false unclear:false}"},
		{"uses: [v, d, b, q, s]", "{resources:[{resource:b access:[read-write]} {resource:d access:[]} {resource:q access:[producer]} {resource:v access:[mount]}] secrets:[s] messages:[] unsettled:false unclear:false}"},
		{"triggers: [{queue: {from: q}}]", "{resources:[{resource:q access:[consumer]}] secrets:[] messages:[{queue:q batch:1}] unsettled:false unclear:false}"},
		{"uses: [q], triggers: [{queue: {from: q, batch: 5}}]", "{resources:[{resource:q access:[consumer producer]}] secrets:[] messages:[{queue:q batch:5}] unsettled:false unclear:false}"},
		{"uses: [{resource: b, access: read}, {resource: b, access: read}]", "{resources:[{resource:b access:[read]}] secrets:[] messages:[] unsettled:false unclear:false}"},
		{"uses: [{resource: b, access: read}, b]", "{resources:[{resource:b access:[read-write]}] secrets:[] messages:[] unsettled:false unclear:false}"},
		{"uses: [no]", "{resources:[] secrets:[] messages:[] unsettled:true unclear:false}"},
		{"triggers: [{queue: {from: b}}]", "{resources:[] secrets:[] messages:[] unsettled:true unclear:false}"},
		{"uses: [{resource: q, access: read}]", "{resources:[{resource:q access:[]}] secrets:[] messages:[] unsettled:false unclear:true}"},
		{"triggers: [{queue: {from: q}}, {queue: {from: q, batch: 1}}]", "{resources:[{resource:q access:[consumer]}] secrets:[] messages:[{queue:q batch:1}] unsettled:false unclear:false}"},
		{"triggers: [{queue: {from: q}}, {queue: {from: q, batch: 2}}]", "{resources:[{resource:q access:[consumer]}] secrets:[] messages:[{queue:q batch:1}] unsettled:false unclear:true}"},
	} {
		d := loaded(t, head+"entries: {a: {"+c.entry+"}}\n"+thingsToUse+local)
		if got := fmt.Sprintf("%+v", tiesOf(d, d.Entries["a"])); got != c.want {
			t.Errorf("{%s}\ngot  %s\nwant %s", c.entry, got, c.want)
		}
	}
}

// A grant is for what Caravan creates at the cloud provider, and for nothing else.
func TestGrants(t *testing.T) {
	text := head + "entries: {a: {uses: [b, d], triggers: [{queue: {from: q}}]}}\nresources: {q: {type: queue}, b: {type: bucket}, d: {type: db.sql}}\ntargets: {" +
		"plain: {runtime: docker-compose}, supplied: {runtime: docker-compose, default_composition: cloud-managed}, " +
		"hybrid: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true, composition: {b: cloud-managed}}, cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, default_composition: cloud-managed}}\n"
	r := every(t, loaded(t, text))
	for target, want := range map[string]string{
		"plain": "[]", "supplied": "[]", "hybrid": "[{b read-write}]", "cloud": "[{b read-write} {q consumer}]",
	} {
		if got := fmt.Sprint(resolvedOf(t, r, target).Units[0].Grants); got != want {
			t.Errorf("%s grants %s, want %s", target, got, want)
		}
	}
}
