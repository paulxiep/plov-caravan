package resolve

import (
	"fmt"
	"strings"
	"testing"
)

// pictureOf writes the settings of a unit: each name with its source, "!" for a secret.
func pictureOf(u Unit) string {
	var out []string
	for _, s := range u.Settings {
		from := s.From.Output
		switch {
		case s.From.Literal != nil:
			from = "=" + *s.From.Literal
		case s.From.Secret != "":
			from = "secret " + s.From.Secret
		case s.From.Caller:
			from = "caller"
		case s.From.Peers != nil:
			from = fmt.Sprint(s.From.Peers)
		}
		if s.Secret {
			from = "!" + from
		}
		out = append(out, s.Name+" "+from)
	}
	return strings.Join(out, ", ")
}

func TestSettingsOfAUnit(t *testing.T) {
	const (
		plain  = "runtime: docker-compose"
		stated = plain + ", region: eu"
		hybrid = stated + ", creds_passthrough: true"
		cloud  = "runtime: aws, backend: {bucket: b, lock_table: l}, region: eu, default_composition: cloud-managed"
		local  = "b: {type: bucket}"
		queue  = "q: {type: queue, composition: cloud-managed}"
		blob   = "CARAVAN_BLOB_BACKEND =local-fs, "
		sqs    = "CARAVAN_QUEUE_BACKEND =sqs, "
		keys   = "AWS_ACCESS_KEY_ID b.access_key_id, AWS_REGION =us-east-1, AWS_SECRET_ACCESS_KEY !b.secret_access_key, "
		there  = "S3_BUCKET b.bucket, S3_ENDPOINT_URL b.endpoint"
	)
	for _, c := range []struct{ name, uses, resources, target, want string }{
		{"nothing", "", local, hybrid, ""},
		{"a local bucket", "b", local, plain, keys + blob + there},
		{"a local bucket, with a region stated", "b", local, stated, keys + blob + there},
		{"a local bucket beside a supplied queue", "b, q", local + ", " + queue, plain, "AWS_REGION caller, " + blob + sqs + "QUEUE_URL caller, " + there},
		{"the same with a region stated", "b, q", local + ", " + queue, stated, "AWS_REGION =eu, " + blob + sqs + "QUEUE_URL caller, " + there},
		{"the same with the credentials", "b, q", local + ", " + queue, hybrid, "AWS_REGION =eu, " + blob + sqs + "QUEUE_URL q.url, " + there},
		{"a region with a name of its own", "b, q", "b: {type: bucket, settings: {region: B}}, " + queue, plain, "AWS_REGION caller, B =us-east-1, " + blob + sqs + "QUEUE_URL caller, " + there},
		{"the same with the credentials", "b, q", "b: {type: bucket, settings: {region: B}}, " + queue, hybrid, "AWS_REGION =eu, B =eu, " + blob + sqs + "QUEUE_URL q.url, " + there},
		{"a local bucket beside another supplied thing", "b, c", local + ", c: {type: cache, composition: cloud-managed}", plain, "AWS_REGION =us-east-1, " + blob + "REDIS_URL !caller, " + there},
		{"two local buckets, one name for the region", "b, c", "b: {type: bucket, settings: {region: R, access_key_id: I, secret_access_key: K}}, c: {type: bucket, settings: {region: R}}", plain,
			"B_BUCKET b.bucket, B_ENDPOINT b.endpoint, CARAVAN_BLOB_BACKEND =local-fs, C_ACCESS_KEY_ID c.access_key_id, C_BUCKET c.bucket, C_ENDPOINT c.endpoint, C_SECRET_ACCESS_KEY !c.secret_access_key, I b.access_key_id, K !b.secret_access_key, R =us-east-1"},
		{"a supplied bucket", "b", "b: {type: bucket, composition: cloud-managed}", stated, "CARAVAN_BLOB_BACKEND =s3, S3_BUCKET caller"},
		{"a bucket in the cloud", "b", local, cloud, "AWS_REGION =eu, CARAVAN_BLOB_BACKEND =s3, S3_BUCKET b.bucket"},
		{"a queue in the cloud", "q", queue, cloud, sqs + "QUEUE_URL q.url"},
		{"a secret with the credentials", "s", queue, hybrid, "AWS_REGION =eu, S !secret s"},
		{"a database", "d", "d: {type: db.sql, settings: {user: WHO}}", cloud,
			"DATABASE_HOST d.host, DATABASE_NAME d.database, DATABASE_PASSWORD !d.password, DATABASE_PORT d.port, DATABASE_URL !d.url, WHO d.user"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := every(t, loaded(t, head+"entries: {a: {uses: ["+c.uses+"]}, other: {uses: ["+strings.SplitN(c.resources, ":", 2)[0]+", q]}}\nresources: {"+withQueue(c.resources)+"}\nsecrets: {s: {}}\ntargets: {t: {"+c.target+"}}\n"))
			if got := pictureOf(builtOf(t, r, "t").Units[0]); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

// withQueue adds a managed queue for another entry, so that a target that hands on
// credentials has something to hand them on for.
func withQueue(resources string) string {
	if strings.Contains(resources, "q: ") {
		return resources
	}
	return resources + ", q: {type: queue, composition: cloud-managed}"
}

func TestPeersOfUnits(t *testing.T) {
	text := head + "entries: {a: {language: go}, b: {path: b, language: go}, c: {}}\nseams: {" +
		"In: {provider: a, callers: [a]}, Apart: {provider: a, callers: [a]}, Off: {provider: a, callers: [a]}, Across: {provider: b, callers: [a], interface: i}}\n" +
		"targets: {cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {Apart: function, Off: external, Across: container}}, " +
		"left: {runtime: docker-compose, entries: {b: container}, seams: {Apart: container, Off: external, Across: container}}}\n"
	r := every(t, loaded(t, text))
	units := map[string]string{}
	for _, target := range []string{"cloud", "left"} {
		for _, u := range builtOf(t, r, target).Units {
			units[target+" "+u.Name] = u.Role + " " + pictureOf(u)
		}
	}
	peers := "CARAVAN_RPC_PEERS map[Across:{http b} Apart:{%s apart} In:{inproc } Off:{http off}]"
	cloud, left := fmt.Sprintf(peers, "function"), fmt.Sprintf(peers, "http")
	for unit, want := range map[string]string{
		"cloud a": " " + cloud, "cloud b": " ", "cloud c": " ", "cloud apart": "serve:Apart " + cloud, "cloud off": "serve:Off " + cloud,
		"left b": " ", "left apart": "serve:Apart " + left, "left off": "serve:Off " + left,
	} {
		if units[unit] != want {
			t.Errorf("%s\ngot  %q\nwant %q", unit, units[unit], want)
		}
		delete(units, unit)
	}
	if len(units) != 0 {
		t.Errorf("there are more units: %v", units)
	}
}

// What one unit gets twice under one name is a collision by what it delivers, and not by
// how its source reads.
func TestOneNameTwoThings(t *testing.T) {
	const two = "resources: {q: {type: queue, composition: cloud-managed, settings: {url: INBOX}}, r: {type: queue, composition: cloud-managed, settings: {url: INBOX}}}\n"
	for _, c := range []struct {
		entries string
		want    int
	}{
		{"a: {uses: [q, r]}", 1}, {"a: {uses: [r, q]}", 1}, {"a: {uses: [q]}, b: {uses: [r]}", 0},
		{"a: {uses: [q], triggers: [{queue: {from: q}}]}", 0}, {"a: {uses: [q], triggers: [{queue: {from: r}}]}", 1},
	} {
		r := every(t, loaded(t, head+"entries: {"+c.entries+"}\n"+two+local))
		if len(r.Findings) != c.want {
			t.Errorf("%s: %s", c.entries, r.Diagnostics.Text())
		}
		if _, usable := r.Resolved("local"); usable == (c.want > 0) || r.built["local"] == nil {
			t.Errorf("%s: usable %t, built %t", c.entries, usable, r.built["local"] != nil)
		}
		if selectors := strings.Count(pictureOf(r.built["local"].Units[0]), "BACKEND"); selectors != 1 {
			t.Errorf("%s: %d selectors", c.entries, selectors)
		}
	}
}
