package resolve

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"regexp"
	"testing"

	"github.com/paulxiep/caravan/schema"
)

// Which of the names that settings have by default the two SDKs with resource adapters read
// by themselves. The others are for the author's own code.
var givenReadBySDKs = map[string]struct{ python, rust bool }{
	"S3_BUCKET":             {true, true},
	"S3_ENDPOINT_URL":       {true, true},
	"AWS_REGION":            {true, true},
	"AWS_ACCESS_KEY_ID":     {true, true},
	"AWS_SECRET_ACCESS_KEY": {true, true},
	"CARAVAN_BLOB_BACKEND":  {true, true},
	"QUEUE_URL":             {true, true},
	// Both SDKs tell the engine of a queue from its address.
	"CARAVAN_QUEUE_BACKEND": {false, false},
	"DATABASE_URL":          {false, false},
	"DATABASE_HOST":         {false, false},
	"DATABASE_PORT":         {false, false},
	"DATABASE_NAME":         {false, false},
	"DATABASE_USER":         {false, false},
	"DATABASE_PASSWORD":     {false, false},
	"REDIS_URL":             {false, false},
	"KV_URL":                {false, false},
	"OPENSEARCH_URL":        {false, false},
}

// givenSettingsRead returns the names that the sources below a directory read from the
// environment.
func givenSettingsRead(t *testing.T, dir, extension string, read *regexp.Regexp) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	tree := os.DirFS(dir)
	err := fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path.Ext(name) != extension {
			return err
		}
		data, err := fs.ReadFile(tree, name)
		for _, found := range read.FindAllSubmatch(data, -1) {
			names[string(found[1])] = true
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestGivenNamesThatSDKsRead(t *testing.T) {
	var table struct {
		Types map[string]struct {
			Details []struct {
				Setting string `json:"setting"`
			} `json:"details"`
			Selector struct {
				Setting string `json:"setting"`
			} `json:"selector"`
		} `json:"types"`
	}
	if err := json.Unmarshal(schema.Settings(), &table); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, of := range table.Types {
		for _, d := range of.Details {
			names = append(names, d.Setting)
		}
		if of.Selector.Setting != "" {
			names = append(names, of.Selector.Setting)
		}
	}
	same(t, names, sortedKeys(givenReadBySDKs))

	python := givenSettingsRead(t, "../../rpc/python/src/caravan_rpc", ".py", regexp.MustCompile(`os\.(?:environ\.get\(|environ\[|getenv\()\s*["']([A-Z0-9_]+)["']`))
	rust := givenSettingsRead(t, "../../rpc/rust/caravan-rpc/src", ".rs", regexp.MustCompile(`env::var(?:_os)?\(\s*"([A-Z0-9_]+)"`))
	for name, want := range givenReadBySDKs {
		if python[name] != want.python {
			t.Errorf("the Python SDK reads %s: %v, and not %v", name, python[name], want.python)
		}
		if rust[name] != want.rust {
			t.Errorf("the Rust SDK reads %s: %v, and not %v", name, rust[name], want.rust)
		}
	}
}
