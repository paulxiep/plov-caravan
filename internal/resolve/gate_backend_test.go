package resolve

import "testing"

// Where the state of a target is kept, with what the target leaves out filled in.
func TestBackendInEffect(t *testing.T) {
	const (
		members  = "bucket: state, lock_table: locks"
		aws      = "runtime: aws, region: eu-west-1"
		hybrid   = onStated + ", creds_passthrough: true"
		resource = "entries: {web: {}}\nresources: {jobs: {type: queue, composition: cloud-managed}}\n"
	)
	for _, kind := range []struct{ name, target string }{{"plain Compose", onStated}, {"hybrid Compose", hybrid}, {"aws", aws}} {
		for _, c := range []struct {
			name, target, backend string
			want                  Backend
		}{
			{"neither", "cell", members, Backend{Bucket: "state", LockTable: "locks", Region: "eu-west-1", Key: "shop/cell.tfstate"}},
			{"neither, on a target of another name", "prod", members, Backend{Bucket: "state", LockTable: "locks", Region: "eu-west-1", Key: "shop/prod.tfstate"}},
			{"the region", "cell", members + ", region: us-west-2", Backend{Bucket: "state", LockTable: "locks", Region: "us-west-2", Key: "shop/cell.tfstate"}},
			{"the key", "cell", members + ", key: all/one.tfstate", Backend{Bucket: "state", LockTable: "locks", Region: "eu-west-1", Key: "all/one.tfstate"}},
			{"both", "cell", members + ", region: us-west-2, key: all/one.tfstate", Backend{Bucket: "state", LockTable: "locks", Region: "us-west-2", Key: "all/one.tfstate"}},
		} {
			t.Run(kind.name+", stating "+c.name, func(t *testing.T) {
				r := givenBy(t, resource+"targets: {"+c.target+": {"+kind.target+", backend: {"+c.backend+"}}}\n")
				facts, ok := r.Facts.Target(c.target)
				if !ok {
					t.Fatal("the target has no facts")
				}
				if got, ok := facts.Backend(); !ok || got != c.want {
					t.Errorf("the backend is %+v, known %v, and not %+v", got, ok, c.want)
				}
			})
		}
		t.Run(kind.name+", stating no backend", func(t *testing.T) {
			facts, _ := givenBy(t, resource+onOne(kind.target)).Facts.Target("t")
			if got, ok := facts.Backend(); ok || got != (Backend{}) {
				t.Errorf("the backend is %+v, known %v", got, ok)
			}
		})
	}
	// A region that the target owes is an error, and nothing is put in its place.
	facts, _ := givenBy(t, "entries: {web: {}}\n"+onOne(onPlain+", backend: {"+members+"}")).Facts.Target("t")
	if got, ok := facts.Backend(); ok {
		t.Errorf("with no region the backend is %+v", got)
	}
}
