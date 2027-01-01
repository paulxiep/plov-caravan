package resolve

import (
	"fmt"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/naming"
)

// One resource on each kind of target: its mode, its engine and its selector, or what the
// target lacks for it.
func TestProvisionOf(t *testing.T) {
	const (
		plain  = "runtime: docker-compose"
		hybrid = "runtime: docker-compose, backend: {bucket: b, lock_table: l}, region: r, creds_passthrough: true"
		cloud  = "runtime: aws, backend: {bucket: b, lock_table: l}, region: r"
	)
	for _, c := range []struct{ resource, target, want string }{
		{"type: bucket", plain, "local minio local-fs"},
		{"type: bucket, composition: cloud-managed", plain, "supplied s3 s3"},
		{"type: bucket, composition: cloud-managed", hybrid, "provisioned s3 s3"},
		{"type: bucket, variant: minio, composition: cloud-managed", cloud, "provisioned s3 s3"},
		{"type: bucket", cloud, "lacks [1]"},
		{"type: queue", plain, "local redis-streams redis-streams"},
		{"type: queue, variant: rabbitmq", hybrid, "local rabbitmq rabbitmq"},
		{"type: queue, variant: rabbitmq, composition: cloud-managed", plain, "supplied sqs sqs"},
		{"type: queue", plain + ", default_composition: cloud-managed", "supplied sqs sqs"},
		{"type: queue", cloud + ", composition: {r: cloud-managed}", "provisioned sqs sqs"},
		{"type: queue", cloud, "lacks [1]"},
		{"type: db.sql", plain, "local postgres"},
		{"type: db.sql, composition: cloud-managed", plain, "supplied postgres"},
		{"type: db.sql, composition: cloud-managed", cloud, "provisioned postgres"},
		{"type: db.sql, variant: mysql", plain, "lacks [3]"},
		{"type: db.sql, variant: mysql", plain + ", composition: {r: {variant: postgres}}", "local postgres"},
		{"type: db.sql", plain + ", composition: {r: {variant: mysql}}", "lacks [3]"},
		{"type: db.sql, variant: mysql", cloud, "lacks [1 3]"},
		{"type: cache, composition: cloud-managed", plain, "supplied redis"},
		{"type: search, composition: cloud-managed", hybrid, "provisioned opensearch"},
		{"type: kv", plain, "lacks [2]"},
		{"type: volume, size_gib: 1", cloud, "lacks [2]"},
		{"type: queue, variant: postgres", plain, "lacks []"}, // not legal, so not settled
	} {
		d := loaded(t, head+"entries: {a: {}}\nresources: {r: {"+c.resource+"}}\ntargets: {t: {"+c.target+"}}\n")
		target, _ := every(t, d).Facts.Target("t")
		p, lacks := target.provisionOf("r")
		got := fmt.Sprint([]string{"", "local", "provisioned", "supplied"}[p.mode], " ", p.engine)
		if p.selector != nil {
			got += " " + *p.selector
		}
		if p.mode == 0 {
			got = fmt.Sprint("lacks ", lacks)
		}
		if got != c.want {
			t.Errorf("{%s} on {%s}: %s, want %s", c.resource, c.target, got, c.want)
		}
	}
}

// The table and the names of the settings speak of the same details and engines.
func TestModesAgreeWithNames(t *testing.T) {
	for kind, rows := range modes {
		var known []string
		for _, n := range (naming.Resource{ID: "r", Type: string(kind)}).Names() {
			known = append(known, n.Detail)
		}
		if len(rows) != 3 {
			t.Errorf("%s has %d modes", kind, len(rows))
		}
		for m, row := range rows {
			if (row.managed == "") != (len(row.engines) > 0) {
				t.Errorf("%s in mode %d has no engine, or two ways to have one", kind, m)
			}
			for _, d := range row.details {
				if !slices.Contains(known, d.detail) {
					t.Errorf("%s in mode %d delivers %s, which has no name", kind, m, d.detail)
				}
			}
			for _, engine := range append(slices.Clone(row.engines), definition.Variant(row.managed)) {
				if _, ok := naming.SelectorValue(string(kind), string(engine)); engine != "" && ok != (naming.Selector(string(kind)) != "") {
					t.Errorf("%s has a selector and no value for %s", kind, engine)
				}
			}
		}
	}
}
