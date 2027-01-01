package fate

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// fixture is one file of testdata/fate, by its directory and its name without the ending.
type fixture struct{ name, text string }

func fixtures(t testing.TB) []fixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(corpusRoot, "*", "*.yaml"))
	if err != nil || len(paths) < fewestFiles {
		t.Fatalf("%d fixtures, %v", len(paths), err)
	}
	var out []fixture
	for _, path := range paths {
		short, err := filepath.Rel(corpusRoot, strings.TrimSuffix(path, ".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fixture{filepath.ToSlash(short), fixtureText(t, filepath.ToSlash(short))})
	}
	return out
}

func fixtureText(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(corpusRoot, filepath.FromSlash(name)+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestEveryRowHasAFixture: a row that only a case in the code fires has no file that shows
// it with its list.
func TestEveryRowHasAFixture(t *testing.T) {
	fired := map[string]bool{}
	for _, file := range someOf(fixtures(t)) {
		for _, f := range fileOf(t, file.text).findings() {
			fired[f.row.id] = true
		}
	}
	var missing []string
	for _, r := range Rows() {
		if !fired[r.ID] {
			missing = append(missing, r.ID)
		}
	}
	if tooManyLack(len(missing), len(Rows())) {
		t.Errorf("no fixture fires the rows %q", missing)
	}
}

var (
	anyQuoted  = regexp.MustCompile(`"[^"]*"`)
	manyQuoted = regexp.MustCompile(`Q(, Q)* and Q`)
	listedOnes = regexp.MustCompile(` \(Q\)`)
)

// branchOf is the branch of a row that a finding is from: the row with its message and its
// own advice, both without the names and the keys in them. What other findings of the file
// make of the advice is no part of it.
func branchOf(file *file, f finding) string {
	words := f.diagnostic.Message + "\n    " + alone(file, f.hit)
	if file.changeOf(f.hit).further {
		words = f.diagnostic.Message + "\n    the rule alone"
	}
	words = anyQuoted.ReplaceAllString(words, "Q")
	words = manyQuoted.ReplaceAllString(words, "Q")
	return f.row.id + "\n    " + listedOnes.ReplaceAllString(words, "")
}

// TestEveryBranchHasAFixture: whatever a row says in one of the cases in the code, it says
// in a fixture too. A branch is what branchOf says, so a row whose advice has a new form
// needs a fixture for it. The words with which an offer is withheld, because of what other
// findings offer, belong to no row and are not counted.
func TestEveryBranchHasAFixture(t *testing.T) {
	shown, asked := map[string]bool{}, map[string]string{}
	for _, file := range fixtures(t) {
		read := fileOf(t, file.text)
		for _, f := range read.findings() {
			shown[branchOf(read, f)] = true
		}
	}
	for _, c := range cases {
		read := fileOf(t, c.text)
		for _, f := range read.findings() {
			asked[branchOf(read, f)] = c.name
		}
	}
	for _, branch := range sortedKeys(asked) {
		if !shown[branch] {
			t.Errorf("no fixture has this branch, which the case %q has:\n%s", asked[branch], branch)
		}
	}
	t.Logf("%d branches in the cases, %d in the fixtures", len(asked), len(shown))
	if len(shown) < 80 {
		t.Error("too few to show anything")
	}
}

// alternatives are the ways in which the condition of a row can hold where the row says the
// same in each, or nearly so, and the ones that ask the author to decide. They are written
// from what the old format is said to have done, and each names its fixture.
var alternatives = []struct{ row, when, fixture string }{
	{"wagon-path", "one entry of several has the path", "seams/path-held-by-one"},
	{"wagon-path", "several entries have the path", "seams/path-held-by-several"},
	{"wagon-path", "no entry has the path", "seams/path-held-by-none"},
	{"wagon-path", "the only entry has the path", "seams/path-sole-entry"},
	{"wagon-path", "the path is spelled in another way", "seams/path-equal-only-when-cleaned"},
	{"wagon-path", "the entry with the path has a refused id", "seams/path-held-by-a-refused-id"},
	{"wagon-path", "the provider that has the path is stated", "seams/path-beside-its-provider"},
	{"wagon-path", "another provider is stated", "seams/path-beside-another-provider"},
	{"wagon-path", "the callers are stated", "seams/path-with-callers"},
	{"wagon-provider", "no path, and several entries", "seams/path-absent-several-entries"},
	{"wagon-dockerfile", "the provider has the same one", "seams/dockerfile-equal-to-the-providers"},
	{"wagon-dockerfile", "the provider has another one", "seams/dockerfile-other-than-the-providers"},
	{"wagon-dockerfile", "the provider states none", "seams/dockerfile"},
	{"wagon-uses", "the provider uses all of it", "seams/uses-held-by-provider"},
	{"wagon-uses", "the provider lacks some", "seams/uses-lacked-by-provider"},
	{"wagon-image-target", "a cloud target places the wagon as a function", "keys/renamed-image-target"},
	{"wagon-image-target-elsewhere", "no target does", "keys/dropped-image-target"},

	{"http-repeated", "the two state the same", "triggers/two-http-equal"},
	{"http-repeated", "the two differ by path alone", "triggers/two-http-other-paths"},
	{"http-repeated-otherwise", "the two have other ports", "triggers/two-http-other-ports"},
	{"http-repeated-otherwise", "several that do not agree", "triggers/several-http-that-disagree"},
	{"queue-repeated", "the two state the same", "triggers/two-queue-on-one-queue"},
	{"queue-repeated-otherwise", "the two have other batches", "triggers/two-queue-on-one-queue-other-batch"},
	{"queue-repeated-otherwise", "several that do not agree", "triggers/several-queue-that-disagree"},
	{"trigger-keys", "http is written first, in blocks", "triggers/two-keys-block-http-first"},
	{"trigger-keys", "queue is written first, in blocks", "triggers/two-keys-block-queue-first"},
	{"trigger-keys", "http is written first, in a flow map", "triggers/two-keys-flow-http-first"},
	{"trigger-keys", "queue is written first, in a flow map", "triggers/two-keys-flow-queue-first"},
	{"trigger-keys", "http is written first, in JSON", "triggers/two-keys-json-http-first"},
	{"trigger-keys", "queue is written first, in JSON", "triggers/two-keys-json-queue-first"},
	{"trigger-keys", "a merge brings one of the keys", "triggers/two-keys-one-merged"},
	{"queue-from", "it names a bucket", "triggers/queue-from-a-bucket"},
	{"queue-from", "it names nothing", "triggers/queue-from-not-declared"},

	{"database-name", "text", "dbname/text"},
	{"database-name", "the empty text", "dbname/empty-text"},
	{"database-name", "nothing after the key", "dbname/null-bare"},
	{"database-name", "the word null", "dbname/null-word"},
	{"database-name", "a tilde", "dbname/null-tilde"},
	{"database-name", "a number", "dbname/number"},
	{"database-name", "a truth value", "dbname/truth-value"},
	{"database-name", "beside the same database", "dbname/beside-equal-database"},
	{"database-name", "beside another database", "dbname/beside-other-database"},
	{"database-name", "beside a database that is a number", "dbname/beside-number-database"},
	{"database-name", "a name beside a database that is a number", "dbname/text-beside-number-database"},
	{"database-name", "a number beside a database", "dbname/number-beside-text-database"},
	{"database-name-default", "the key is left out", "dbname/absent"},
	{"database-name-default", "the key holds the empty text", "dbname/empty-text"},
	{"database-name-null", "nothing after the key", "dbname/null-bare"},
	{"database-name-null", "the word null", "dbname/null-word"},
	{"database-name-null", "a tilde", "dbname/null-tilde"},

	{"secret-path-environment", "the form of a setting name", "secrets/path-env"},
	{"secret-path-environment", "another form", "secrets/path-env-not-a-setting-name"},
	{"secret-path-environment", "beside the same name", "secrets/path-env-beside-equal-name"},
	{"secret-path-environment", "beside another name", "secrets/path-env-beside-other-name"},
	{"secret-path-store", "text", "secrets/path-store"},
	{"secret-path-store", "a number", "secrets/path-store-number"},
	{"secret-path-store", "beside the same id", "secrets/path-store-beside-equal-id"},
	{"secret-path-store", "beside another id", "secrets/path-store-beside-other-id"},
	{"secret-name-default", "from is env", "secrets/default-name-on-fargate"},
	{"secret-name-default", "from is left out", "secrets/default-name-without-from"},
	{"secret-name-default", "the path is empty", "secrets/default-name-with-an-empty-path"},

	{"aws-profile-default", "the target is fargate", "values/fargate"},
	{"aws-profile-default", "credentials are passed, as true", "keys/default-aws-profile-passthrough-true"},
	{"aws-profile-default", "credentials are passed, as yes", "keys/default-aws-profile-passthrough-yes"},
	{"aws-profile-default", "credentials are passed, as on", "keys/default-aws-profile-passthrough-on"},
	{"aws-profile-default", "the key is written and empty", "keys/dropped-aws-profile-empty-passthrough"},
	{"backend-lacks", "bucket is left out", "backend/no-bucket"},
	{"backend-lacks", "lock_table is left out", "backend/no-lock-table"},
	{"backend-lacks", "both are left out", "backend/empty"},
	{"backend-lacks-region", "the target has no region", "backend/no-target-region"},
	{"backend-defaults", "region is left out", "backend/no-region"},
	{"backend-defaults", "key is left out", "backend/no-key"},
	{"backend-defaults", "both are left out", "backend/no-region-no-key"},

	{"override-kind-managed", "a queue, by the mode beside it", "overrides/queue-managed-by-mode"},
	{"override-kind-managed", "a queue, by the resource", "overrides/queue-managed-by-resource"},
	{"override-kind-managed", "a queue, by the default of the target", "overrides/queue-managed-by-default"},
	{"override-kind-managed", "a bucket, by the mode beside it", "overrides/bucket-managed-by-mode"},
	{"override-kind-managed", "a bucket, by the resource", "overrides/bucket-managed-by-resource"},
	{"override-kind-managed", "a bucket, by the default of the target", "overrides/bucket-managed-by-default"},
	{"override-kind", "a queue that is local by the mode beside it", "overrides/queue-local-by-mode"},
	{"override-kind", "a queue that is local by the resource", "overrides/queue-local-by-resource"},
	{"override-kind", "a queue that is local by the default", "overrides/queue-local-by-default"},
	{"override-kind", "a bucket that is local by the mode beside it", "overrides/bucket-local-by-mode"},
	{"override-kind", "a bucket that is local by the resource", "overrides/bucket-local-by-resource"},
	{"override-kind", "a bucket that is local by the default", "overrides/bucket-local-by-default"},
	{"override-kind", "a database that is managed", "overrides/database-managed"},

	{"entry-lambda", "on fargate, beside an entry that runs", "values/entry-lambda-fargate"},
	{"entry-lambda", "on aws, beside an entry that runs", "values/entry-lambda-aws"},
	{"entry-lambda", "on docker-compose", "values/entry-lambda-compose"},
	{"entry-lambda", "the only entry of the map", "entries/fargate-only-lambda"},
	{"entry-batch", "on fargate, beside an entry that runs", "values/entry-batch-fargate"},
	{"entry-batch", "on aws, beside an entry that runs", "values/entry-batch-aws"},
	{"entry-batch", "on docker-compose", "values/entry-batch-compose"},
	{"entry-batch", "the only entry of the map", "entries/fargate-only-batch"},
	{"entry-left-out", "it uses a database", "entries/compose-left-out-db"},
	{"entry-left-out", "it uses a queue", "entries/compose-left-out-queue"},
	{"entry-left-out", "it uses a bucket", "entries/compose-left-out-bucket"},
	{"entry-left-out", "it uses a cache", "entries/compose-left-out-cache"},
	{"entry-left-out", "it uses a search index", "entries/compose-left-out-search"},
	{"entries-default-compose", "it has the path of a wagon", "entries/compose-no-map-seam-path"},
	{"entries-default-compose", "it has that path in another spelling", "entries/compose-no-map-seam-path-uncleaned"},
	{"entries-default-compose", "it is the only one, beside a wagon with no path", "entries/compose-no-map-sole-entry"},
	{"entries-default-fargate", "the map is left out", "entries/fargate-no-map"},
	{"bucket-region", "the target states no region", "beside/queue-no-region"},
	{"bucket-region", "the target states another region", "beside/queue-other-region"},
	{"bucket-region", "the target has a backend and no region", "beside/queue-no-region-backend-with-region"},
	{"bucket-region", "a trigger alone names the queue", "beside/queue-of-a-trigger"},
	{"bucket-region", "the target has no map", "beside/no-map"},
	{"bucket-region", "the target states how the queue is provided", "beside/managed-by-target"},
	{"bucket-keys", "beside a queue", "beside/queue-same-region"},
	{"bucket-keys", "beside a queue, with credentials", "beside/queue-passthrough"},
	{"bucket-keys", "beside a queue that a trigger names", "beside/queue-of-a-trigger"},
	{"bucket-keys", "beside a database", "beside/database"},
	{"bucket-keys", "beside a database, with credentials", "beside/database-passthrough"},
	{"wagon-lambda", "on a cloud target", "values/seam-lambda-fargate"},
	{"wagon-lambda", "on docker-compose", "values/seam-lambda-compose"},

	{"resource-stream", "nothing else is managed where credentials are passed", "values/stream-on-passthrough"},
	{"resource-llm", "nothing else is managed where credentials are passed", "values/model-on-passthrough"},
	{"shared-type-name", "two databases", "settings/two-databases-one-used"},
	{"shared-type-name", "two queues", "settings/two-queues-one-used"},
	{"shared-type-name", "two buckets", "settings/two-buckets-one-used"},
	{"shared-type-name", "two caches", "settings/two-caches-one-used"},
	{"shared-type-name", "two search indexes", "settings/two-searches-one-used"},
	{"shared-type-name", "one entry uses both", "settings/two-databases-one-entry"},
	{"shared-type-value", "the last by name is another one", "settings/two-managed-databases-not-last"},
}

// TestEveryAlternativeHasAFixture: a condition with an "or" in it is shown with each side.
// A row without a condition of its own, or with one side, is held by the tests above.
func TestEveryAlternativeHasAFixture(t *testing.T) {
	for _, a := range alternatives {
		found := fileOf(t, fixtureText(t, a.fixture)).findings()
		if !slices.ContainsFunc(found, func(f finding) bool { return f.row.id == a.row }) {
			t.Errorf("%s, %s: %s has %q", a.row, a.when, a.fixture, labels(found))
		}
	}
}
