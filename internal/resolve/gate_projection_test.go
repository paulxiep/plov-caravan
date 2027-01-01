package resolve

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// earlierResult is what the compiler before the format had a version made of the first
// real definition, for the target dev-inproc. It is only read here.
const earlierResult = "../compiler/testdata/invoice-parse-bootstrap.dev-inproc.spec.json"

// addedSettings are the settings that processing gets now and did not get then.
var addedSettings = map[string]string{
	"DATABASE_HOST":         "postgres",
	"DATABASE_PORT":         "5432",
	"DATABASE_NAME":         "caravan",
	"DATABASE_USER":         "caravan",
	"DATABASE_PASSWORD":     "caravan",
	"S3_BUCKET":             "invoice-blobs",
	"CARAVAN_QUEUE_BACKEND": "redis-streams",
}

// earlierLayout writes a result in the layout of that compiler, with the value of every
// setting, secret ones too.
func earlierLayout(t *testing.T, r Resolved) map[string]any {
	t.Helper()
	const peersSetting = "CARAVAN_RPC_PEERS"
	env, tables, settings := map[string]any{}, map[string]any{}, map[string]any{}
	all := map[string]any{}
	for _, u := range r.Units {
		own := map[string]any{}
		for _, s := range u.Settings {
			_, twice := own[s.Name]
			switch {
			case twice:
				t.Fatalf("%s has %s twice", u.Name, s.Name)
			case s.Name == peersSetting:
				table := map[string]any{}
				for wagon, p := range s.From.Peers {
					peer := map[string]any{"mode": p.Mode}
					if p.Address != "" {
						peer["url"] = p.Address
					}
					table[wagon], all[wagon] = peer, peer
				}
				env[u.Name], tables[u.Name] = map[string]any{peersSetting: givenBytes(t, table)}, table
			case s.value != nil:
				own[s.Name] = *s.value
			case s.From.Literal != nil:
				own[s.Name] = *s.From.Literal
			default:
				t.Fatalf("the value of %s is not known: %s", s.Name, gateSetting(s))
			}
		}
		if len(own) > 0 {
			settings[u.Name] = own
		}
	}
	resources := map[string]any{}
	for _, d := range r.Resources {
		resources[d.Name] = map[string]any{"name": d.Name, "type": d.Type, "composition": d.Composition, "variant": d.Variant}
	}
	out := map[string]any{
		"target": r.Target, "env_vars": env, "peers_json": givenBytes(t, all), "peer_tables": tables,
		"resolved_resources": resources, "resource_env_vars": settings,
	}
	grants := map[string]any{}
	for _, u := range r.Units {
		if len(u.Grants) > 0 {
			grants[u.Name] = u.Grants
		}
	}
	if len(grants) > 0 {
		out["iam_grants"] = grants
	}
	// Written and read again, so that both sides have the types of JSON.
	return parsed(t, []byte(givenBytes(t, out)))
}

func parsed(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// projectionFaults says where a result in the earlier layout is not the earlier result
// with exactly the added settings.
func projectionFaults(earlier, now map[string]any, added map[string]string) []string {
	want := maps.Clone(earlier)
	delete(want, "plan")
	const at = "/resource_env_vars/processing/"
	units, _ := now["resource_env_vars"].(map[string]any)
	settings, _ := units["processing"].(map[string]any)
	var out []string
	found := differences("", want, now)
	for _, name := range slices.Sorted(maps.Keys(added)) {
		i := slices.Index(found, "added "+at+name)
		if i < 0 {
			out = append(out, "not added "+at+name)
			continue
		}
		found = slices.Delete(found, i, i+1)
		if settings[name] != added[name] {
			out = append(out, "another value "+at+name)
		}
	}
	slices.Sort(found)
	return append(out, found...)
}

func TestProjectionOntoEarlierResult(t *testing.T) {
	data, err := os.ReadFile(earlierResult)
	if err != nil {
		t.Fatal(err)
	}
	earlier := parsed(t, data)
	if _, ok := earlier["plan"]; !ok || len(earlier) != 7 {
		t.Fatalf("the earlier result has the keys %q", slices.Sorted(maps.Keys(earlier)))
	}
	d := loaded(t, string(fileOf(t, migratedDir, "invoice-parse-bootstrap.yaml")))
	r := Check(d, Inputs{
		Compose: &ComposeFile{Name: "compose.yaml", Data: fileOf(t, migratedDir, "compose.yaml")},
		Source:  os.DirFS(migratedDir),
	}, OneTarget("dev-inproc"))
	result, ok := r.Resolved("dev-inproc")
	if !ok {
		t.Fatalf("the target has no result that can be used: %q", told(r.Findings))
	}
	now := func() map[string]any { return earlierLayout(t, result) }
	if faults := projectionFaults(earlier, now(), addedSettings); len(faults) > 0 {
		t.Errorf("the result is not the earlier one with %d settings added:\n%s", len(addedSettings), strings.Join(faults, "\n"))
	}

	// The controls: one more change of any kind is found, and alone.
	processing := func(tree map[string]any) map[string]any {
		units, _ := tree["resource_env_vars"].(map[string]any)
		settings, _ := units["processing"].(map[string]any)
		if settings == nil {
			t.Fatal("processing has no settings")
		}
		return settings
	}
	const at = "/resource_env_vars/processing/"
	for name := range processing(now()) {
		changed, want := now(), "changed "+at+name
		processing(changed)[name] = "another"
		if _, ok := addedSettings[name]; ok {
			want = "another value " + at + name
		}
		same(t, projectionFaults(earlier, changed, addedSettings), []string{want})

		changed, want = now(), "removed "+at+name
		delete(processing(changed), name)
		if _, ok := addedSettings[name]; ok {
			want = "not added " + at + name
		}
		same(t, projectionFaults(earlier, changed, addedSettings), []string{want})
	}
	for _, c := range []struct {
		name string
		edit func(map[string]any)
		want string
	}{
		{"an eighth setting", func(m map[string]any) { processing(m)["DATABASE_SCHEMA"] = "public" }, "added " + at + "DATABASE_SCHEMA"},
		{"grants", func(m map[string]any) { m["iam_grants"] = map[string]any{} }, "added /iam_grants"},
		{"another peer table", func(m map[string]any) { m["peers_json"] = "{}" }, "changed /peers_json"},
		{"another engine", func(m map[string]any) {
			m["resolved_resources"].(map[string]any)["invoice_queue"].(map[string]any)["variant"] = "rabbitmq"
		}, "changed /resolved_resources/invoice_queue/variant"},
		{"another target", func(m map[string]any) { m["target"] = "dev" }, "changed /target"},
	} {
		changed := now()
		c.edit(changed)
		t.Run(c.name, func(t *testing.T) { same(t, projectionFaults(earlier, changed, addedSettings), []string{c.want}) })
	}
}
