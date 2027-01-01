package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type settingsTable struct {
	Format        string `json:"format"`
	SchemaVersion string `json:"schemaVersion"`
	Description   string `json:"description"`
	Types         map[string]struct {
		Main    string `json:"main"`
		Details []struct {
			Name          string   `json:"name"`
			Setting       string   `json:"setting"`
			Secret        *bool    `json:"secret"`
			Engines       []string `json:"engines"`
			SecretEngines []string `json:"secretEngines"`
		} `json:"details"`
		Selector struct {
			Setting string            `json:"setting"`
			Values  map[string]string `json:"values"`
		} `json:"selector"`
	} `json:"types"`
}

func parseSettings(t *testing.T) settingsTable {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(Settings()))
	dec.DisallowUnknownFields()
	var table settingsTable
	if err := dec.Decode(&table); err != nil {
		t.Fatal(err)
	}
	return table
}

func TestSettingsIsACopy(t *testing.T) {
	Settings()[0] = 'x'
	if got := Settings()[0]; got != '{' {
		t.Errorf("a caller changed the embedded table: it begins with %q", got)
	}
}

func TestSettingsIdentity(t *testing.T) {
	if table := parseSettings(t); table.Format != SettingsFormat || table.SchemaVersion != SettingsVersion {
		t.Errorf("the table is %s %s", table.Format, table.SchemaVersion)
	}
}

// TestSettingsContent compares the table with one written out from its description: per
// type the main detail, each detail with its name, and when it is secret.
func TestSettingsContent(t *testing.T) {
	want := `bucket main bucket
  bucket S3_BUCKET
  endpoint S3_ENDPOINT_URL
  region AWS_REGION
  access_key_id AWS_ACCESS_KEY_ID, for minio
  secret_access_key AWS_SECRET_ACCESS_KEY, for minio, secret
  selector CARAVAN_BLOB_BACKEND minio=local-fs s3=s3
cache main url
  url REDIS_URL, secret
db.sql main url
  url DATABASE_URL, secret
  host DATABASE_HOST
  port DATABASE_PORT
  database DATABASE_NAME
  user DATABASE_USER
  password DATABASE_PASSWORD, secret
kv main url
  url KV_URL, secret
queue main url
  url QUEUE_URL, secret for rabbitmq redis-streams
  selector CARAVAN_QUEUE_BACKEND rabbitmq=rabbitmq redis-streams=redis-streams sqs=sqs
search main url
  url OPENSEARCH_URL
volume main 
`
	var b strings.Builder
	table := parseSettings(t)
	for _, name := range slices.Sorted(maps.Keys(table.Types)) {
		kind := table.Types[name]
		fmt.Fprintf(&b, "%s main %s\n", name, kind.Main)
		for _, d := range kind.Details {
			if d.Secret == nil {
				t.Fatalf("%s.%s does not say whether it is secret", name, d.Name)
			}
			fmt.Fprintf(&b, "  %s %s", d.Name, d.Setting)
			if d.Engines != nil {
				fmt.Fprintf(&b, ", for %s", strings.Join(d.Engines, " "))
			}
			if *d.Secret {
				b.WriteString(", secret")
			}
			if d.SecretEngines != nil {
				fmt.Fprintf(&b, " for %s", strings.Join(d.SecretEngines, " "))
			}
			b.WriteString("\n")
		}
		if kind.Selector.Setting != "" {
			fmt.Fprintf(&b, "  selector %s", kind.Selector.Setting)
			for _, engine := range slices.Sorted(maps.Keys(kind.Selector.Values)) {
				fmt.Fprintf(&b, " %s=%s", engine, kind.Selector.Values[engine])
			}
			b.WriteString("\n")
		}
	}
	if b.String() != want {
		t.Errorf("the table holds\n%s\nwant\n%s", b.String(), want)
	}
}

// TestSettingsFitTheDefinition: the table has the types of a definition, and nothing in it
// that a definition could not state.
func TestSettingsFitTheDefinition(t *testing.T) {
	root, table := parse(t), parseSettings(t)
	var types []string
	resource := at(t, root, "$defs", "resource", "properties")
	for _, v := range at(t, resource, "type")["enum"].([]any) {
		types = append(types, v.(string))
	}
	slices.Sort(types)
	if got := slices.Sorted(maps.Keys(table.Types)); !slices.Equal(got, types) {
		t.Errorf("the table has the types %q, and a definition %q", got, types)
	}
	setting := regexp.MustCompile(at(t, root, "$defs", "setting")["pattern"].(string))
	var detail *regexp.Regexp
	for pattern := range at(t, resource, "settings", "patternProperties") {
		detail = regexp.MustCompile(pattern)
	}
	// What the cloud provider manages is no variant of a definition.
	engines := []string{"s3", "sqs"}
	for _, v := range at(t, root, "$defs", "variant")["enum"].([]any) {
		engines = append(engines, v.(string))
	}
	seen := map[string]string{}
	one := func(name, where string) {
		if !setting.MatchString(name) {
			t.Errorf("%s: %q is no setting name", where, name)
		}
		if other, there := seen[name]; there {
			t.Errorf("%s and %s have one name, %s", where, other, name)
		}
		seen[name] = where
	}
	known := func(where string, names []string) {
		for _, name := range names {
			if !slices.Contains(engines, name) {
				t.Errorf("%s: no engine is called %q", where, name)
			}
		}
	}
	for name, kind := range table.Types {
		main := kind.Main == "" && len(kind.Details) == 0
		for _, d := range kind.Details {
			where := name + "." + d.Name
			main = main || d.Name == kind.Main
			if !detail.MatchString(d.Name) {
				t.Errorf("%s: a definition cannot name this detail", where)
			}
			if d.SecretEngines != nil && !*d.Secret {
				t.Errorf("%s is secret for some engines and says that it is not", where)
			}
			one(d.Setting, where)
			known(where, d.Engines)
			known(where, d.SecretEngines)
		}
		if !main {
			t.Errorf("%s has no detail %q", name, kind.Main)
		}
		if kind.Selector.Setting != "" {
			one(kind.Selector.Setting, name+"'s selector")
			known(name+"'s selector", slices.Collect(maps.Keys(kind.Selector.Values)))
		}
	}
}
