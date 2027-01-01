package fate

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The old decoder read yes and on as true, and the text says them as they are written. So
// every row that asks whether credentials are passed has to know them. Each file here has a
// row that answers otherwise when they are not.
func TestPassthroughInEachSpelling(t *testing.T) {
	const target = `
targets:
  dev:
    runtime: docker-compose
    creds_passthrough: @
`
	for _, c := range []struct {
		name, text string
		want       []string // with credentials passed
	}{
		{"the default profile", "name: shop" + target, []string{"aws-profile-default default-changed /targets/dev"}},
		{"who gets the grants", "name: shop" + target + "    aws_profile: me\n", []string{"aws-profile dropped /targets/dev/aws_profile"}},
		{"a backend that was checked", "name: shop" + target + "    aws_profile: me\n    backend: {}\n", []string{"aws-profile dropped /targets/dev/aws_profile"}},
		{"the only managed resource, a stream", "resources: {events: {type: stream, composition: cloud-managed}}" + target + "    aws_profile: me\n",
			[]string{"resource-stream not-carried /resources/events/type", "aws-profile dropped /targets/dev/aws_profile"}},
		{"the only managed resource, a model", "resources: {gpt: {type: llm, composition: cloud-managed}}" + target + "    aws_profile: me\n",
			[]string{"resource-llm not-carried /resources/gpt/type", "aws-profile dropped /targets/dev/aws_profile"}},
		{"the address of another database", `
entries: {api: {uses: [a]}}
resources:
  a: {type: db.sql, database: a, composition: cloud-managed, settings: {url: DATABASE_URL}}
  b: {type: db.sql, database: b, composition: cloud-managed}
` + target + "    aws_profile: me\n    entries: {api: container}\n",
			[]string{"shared-type-value default-changed /resources/a", "aws-profile dropped /targets/dev/aws_profile"}},
	} {
		with := func(word string) string { return strings.Replace(c.text, "@", word, 1) }
		as := checkShown(t, with("true"))
		for _, word := range []string{"true", "yes", "on"} {
			got := labels(fileOf(t, with(word)).findings())
			if sorted := slices.Sorted(slices.Values(got)); !slices.Equal(sorted, slices.Sorted(slices.Values(c.want))) {
				t.Errorf("%s, %s: %q, want %q", c.name, word, got, c.want)
			}
			if shown := checkShown(t, with(word)); !reflect.DeepEqual(shown, as) {
				t.Errorf("%s: with %s\n%+v\nand with true\n%+v", c.name, word, shown, as)
			}
		}
		if reflect.DeepEqual(checkShown(t, with("false")), as) {
			t.Errorf("%s: the file says the same where no credentials are passed", c.name)
		}
	}

	// The old parser itself, on a file that it takes.
	text := fixtureText(t, "values/stream-on-passthrough")
	for word, passed := range map[string]bool{"true": true, "yes": true, "on": true, "no": false} {
		plan := formerPlan(strings.Replace(text, "creds_passthrough: true", "creds_passthrough: "+word, 1))
		if plan == nil || plan.Targets["local"].CredsPassthrough != passed {
			t.Errorf("the old format did not read %s as %v", word, passed)
		}
	}
}
