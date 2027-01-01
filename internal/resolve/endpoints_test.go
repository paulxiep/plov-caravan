package resolve

import (
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/naming"
)

// Each detail that a local engine puts out has a value, and each secret one is marked as a
// constant, since the target delivers no other secret from here.
func TestLocalValues(t *testing.T) {
	for kind, rows := range modes {
		row := rows[modeLocal]
		for _, engine := range row.engines {
			for _, d := range row.details {
				v, ok := localValue("My_store", ResourceFacts{Type: kind, database: "shop"}, string(engine), d.detail)
				if ok != (d.from == fromOutput) || ok && v.value == "" {
					t.Errorf("%s of %s: %+v, %t", d.detail, engine, v, ok)
				}
				if naming.SecretDetail(string(kind), d.detail, string(engine)) && !v.constant {
					t.Errorf("%s of %s is secret and not marked", d.detail, engine)
				}
			}
		}
	}
	for _, c := range []struct {
		kind           definition.ResourceType
		engine, detail string
		want           localHeld
	}{
		{definition.ResourceSQL, "postgres", "url", localHeld{"postgresql://caravan:caravan@postgres:5432/shop", true}},
		{definition.ResourceSQL, "postgres", "database", localHeld{"shop", false}},
		{definition.ResourceBucket, "minio", "bucket", localHeld{"my-store", false}},
		{definition.ResourceQueue, "rabbitmq", "url", localHeld{"amqp://guest:guest@rabbitmq:5672", true}},
	} {
		if got, _ := localValue("My_store", ResourceFacts{Type: c.kind, database: "shop"}, c.engine, c.detail); got != c.want {
			t.Errorf("%s of %s: %+v", c.detail, c.engine, got)
		}
	}
}
