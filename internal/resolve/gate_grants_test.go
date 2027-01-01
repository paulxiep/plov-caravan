package resolve

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/definition"
)

// allowed is what one unit may do with one resource, in the words of the cloud provider.
type allowed struct {
	resource string
	kind     definition.ResourceType
	actions  []string
}

// actionsOf has the actions of each access. The first compiler wrote these lists itself.
var actionsOf = map[definition.ResourceType]map[definition.Access][]string{
	definition.ResourceBucket: {
		definition.AccessReadWrite: {"s3:DeleteObject", "s3:GetObject", "s3:ListBucket", "s3:PutObject"},
	},
	definition.ResourceQueue: {
		definition.AccessProducer: {"sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:SendMessage"},
		definition.AccessConsumer: {"sqs:ChangeMessageVisibility", "sqs:DeleteMessage", "sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:ReceiveMessage"},
	},
}

// allowedBy writes the grants of a result as lists of actions: for each unit that has
// any, one for each resource, sorted. It is nil when no unit has one.
func allowedBy(r Resolved) map[string][]allowed {
	kinds := map[string]definition.ResourceType{}
	for _, d := range r.Resources {
		kinds[d.Name] = d.Type
	}
	var out map[string][]allowed
	for _, u := range r.Units {
		actions := map[string]map[string]bool{}
		for _, g := range u.Grants {
			if actions[g.Resource] == nil {
				actions[g.Resource] = map[string]bool{}
			}
			for _, a := range actionsOf[kinds[g.Resource]][g.Access] {
				actions[g.Resource][a] = true
			}
		}
		for _, id := range slices.Sorted(maps.Keys(actions)) {
			if out == nil {
				out = map[string][]allowed{}
			}
			out[u.Name] = append(out[u.Name], allowed{id, kinds[id], slices.Sorted(maps.Keys(actions[id]))})
		}
	}
	return out
}

func TestGrantsAsEarlier(t *testing.T) {
	var (
		bucketActions   = []string{"s3:DeleteObject", "s3:GetObject", "s3:ListBucket", "s3:PutObject"}
		producerActions = []string{"sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:SendMessage"}
		consumerActions = []string{"sqs:ChangeMessageVisibility", "sqs:DeleteMessage", "sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:ReceiveMessage"}
		bothActions     = []string{"sqs:ChangeMessageVisibility", "sqs:DeleteMessage", "sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:ReceiveMessage", "sqs:SendMessage"}
	)
	const (
		writer     = "entries: {writer: {uses: [blobs]}}\nresources: {blobs: {type: bucket}}\n"
		reader     = "entries: {reader: {triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\n"
		output     = "entries: {output: {uses: [jobs], triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\n"
		sender     = "entries: {output: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\n"
		processing = "entries: {processing: {uses: [invoice_blobs, invoice_db, invoice_queue], triggers: [{queue: {from: invoice_queue}}]}}\n" +
			"resources: {invoice_blobs: {type: bucket}, invoice_db: {type: db.sql}, invoice_queue: {type: queue}}\n"
	)
	for _, c := range []struct {
		name, text, unit string
		grants           []string
		want             map[string][]allowed
	}{
		{
			"a bucket that is used", writer + onOne(onAWS+onManaged), "writer",
			[]string{"blobs read-write"}, map[string][]allowed{"writer": {{"blobs", "bucket", bucketActions}}},
		},
		{
			"a queue that is waited for", reader + onOne(onAWS+onManaged), "reader",
			[]string{"jobs consumer"}, map[string][]allowed{"reader": {{"jobs", "queue", consumerActions}}},
		},
		{
			"a queue that is used and waited for", output + onOne(onAWS+onManaged), "output",
			[]string{"jobs consumer", "jobs producer"}, map[string][]allowed{"output": {{"jobs", "queue", bothActions}}},
		},
		{
			"a queue that is used", sender + onOne(onAWS+onManaged), "output",
			[]string{"jobs producer"}, map[string][]allowed{"output": {{"jobs", "queue", producerActions}}},
		},
		{"a local bucket", writer + onOne(onPlain), "writer", nil, nil},
		{"a bucket that is supplied", writer + onOne(onPlain+onManaged), "writer", nil, nil},
		{
			"a managed bucket on Compose", writer + onOne(onHybrid+onManaged), "writer",
			[]string{"blobs read-write"}, map[string][]allowed{"writer": {{"blobs", "bucket", bucketActions}}},
		},
		{
			// A database is reached by its address and password.
			"several resources", processing + onOne(onAWS+onManaged), "processing",
			[]string{"invoice_blobs read-write", "invoice_queue consumer", "invoice_queue producer"},
			map[string][]allowed{"processing": {{"invoice_blobs", "bucket", bucketActions}, {"invoice_queue", "queue", bothActions}}},
		},
		{
			"several resources, the bucket local", processing + onOne(onHybrid+onManaged+", composition: {invoice_blobs: oss-local}"), "processing",
			[]string{"invoice_queue consumer", "invoice_queue producer"},
			map[string][]allowed{"processing": {{"invoice_queue", "queue", bothActions}}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := gateBuilt(t, givenBy(t, c.text), "t")
			same(t, gateGrants(gateUnit(t, r, c.unit)), c.grants)
			if got := allowedBy(r); !reflect.DeepEqual(got, c.want) {
				t.Errorf("the actions are %+v\nand not %+v", got, c.want)
			}
		})
	}
	// A definition has an entry, so the case of none is one of the comparison alone.
	if got := allowedBy(Resolved{}); got != nil {
		t.Errorf("with no unit the actions are %+v", got)
	}
}
