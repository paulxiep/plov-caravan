package resolve

import (
	"strings"

	"github.com/paulxiep/caravan/definition"
)

// engineRegion is the fixed region of the local bucket engine.
const engineRegion = "us-east-1"

// localHeld is what a detail of a local resource holds.
type localHeld struct {
	value string
	// constant says that it is, or has in it, a credential that the engine always has. It
	// opens nothing but an engine on the machine of whoever runs it, so the target can
	// hand it on as it is, though the setting is a secret one.
	constant bool
}

// localValues are the fixed values of each engine, by the detail.
var localValues = map[definition.Variant]map[string]localHeld{
	definition.VariantPostgres: {
		"host": {value: "postgres"}, "port": {value: "5432"},
		"user": {"caravan", true}, "password": {"caravan", true},
	},
	definition.VariantRedis:        {"url": {"redis://redis:6379", true}},
	definition.VariantRedisStreams: {"url": {"redis://redis:6379", true}},
	definition.VariantRabbitMQ:     {"url": {"amqp://guest:guest@rabbitmq:5672", true}},
	definition.VariantOpenSearch:   {"url": {value: "http://opensearch:9200"}},
	definition.VariantMinIO: {
		"endpoint":      {value: "http://minio:9000"},
		"access_key_id": {"minioadmin", true}, "secret_access_key": {"minioadmin", true},
	},
}

// localValue returns what a detail of a local resource holds.
func localValue(resource string, r ResourceFacts, engine, detail string) (localHeld, bool) {
	switch {
	case r.Type == definition.ResourceBucket && detail == "bucket":
		return localHeld{value: localBucket(resource)}, true
	case r.Type == definition.ResourceSQL && detail == "database":
		return localHeld{value: r.database}, true
	case r.Type == definition.ResourceSQL && detail == "url":
		return localHeld{"postgresql://caravan:caravan@postgres:5432/" + r.database, true}, true
	}
	v, ok := localValues[definition.Variant(engine)][detail]
	return v, ok
}

// localBucket is the name of a bucket of the local engine. A bucket has no "_" in its name.
func localBucket(resource string) string {
	return strings.ReplaceAll(strings.ToLower(resource), "_", "-")
}
