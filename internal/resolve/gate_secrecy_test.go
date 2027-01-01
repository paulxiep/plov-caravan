package resolve

import (
	"maps"
	"slices"
	"testing"
)

// openSecrets returns the settings of a result that are secret and have a literal source,
// as "unit name".
func openSecrets(r Resolved) []string {
	var out []string
	for _, u := range r.Units {
		for _, s := range u.Settings {
			if s.Secret && s.From.Literal != nil {
				out = append(out, u.Name+" "+s.Name)
			}
		}
	}
	return out
}

// sourcesOf says how many members of a source are set.
func sourcesOf(s Source) int {
	n := 0
	for _, set := range []bool{s.Output != "", s.Literal != nil, s.Peers != nil, s.Secret != "", s.Caller} {
		if set {
			n++
		}
	}
	return n
}

// In no result of the corpus, whether it can be used or not, is the value of a secret
// setting written as a literal, and each setting has one source.
func TestNoSecretIsLiteral(t *testing.T) {
	results, settings, secret := 0, 0, 0
	walk := func(name string, r Result) {
		for _, target := range slices.Sorted(maps.Keys(r.built)) {
			built := r.built[target]
			if built == nil {
				continue
			}
			results++
			if open := openSecrets(*built); len(open) > 0 {
				t.Errorf("%s, %s: secret, and literal: %q", name, target, open)
			}
			for _, u := range built.Units {
				for _, s := range u.Settings {
					settings++
					if s.Secret {
						secret++
					}
					if n := sourcesOf(s.From); n != 1 {
						t.Errorf("%s, %s: %s of %s has %d sources", name, target, s.Name, u.Name, n)
					}
				}
			}
		}
	}
	cases := corpusCases(t)
	for _, c := range cases {
		walk(c.name, Check(loaded(t, c.text), c.inputs(), EveryTarget()))
	}
	t.Logf("%d cases, %d results, %d settings, %d of them secret", len(cases), results, settings, secret)
	if results < 200 || secret < 100 {
		t.Errorf("the corpus shows too little: %d results with %d secret settings", results, secret)
	}

	// Every type that has a secret detail, local and managed, and a secret.
	text := `entries: {web: {uses: [jobs, files, orders, sessions, api_key]}}
resources: {jobs: {type: queue}, files: {type: bucket}, orders: {type: db.sql}, sessions: {type: cache}}
secrets: {api_key: {}}
targets: {plain: {` + onPlain + `}, supplied: {` + onPlain + onManaged + `}, hybrid: {` + onHybrid + onManaged + `}, cloud: {` + onAWS + onManaged + `}}
`
	r := givenBy(t, text)
	walk("each type", r)
	for target, want := range map[string][]string{
		"plain":    {"API_KEY", "AWS_SECRET_ACCESS_KEY", "DATABASE_PASSWORD", "DATABASE_URL", "QUEUE_URL", "REDIS_URL"},
		"supplied": {"API_KEY", "DATABASE_PASSWORD", "DATABASE_URL", "REDIS_URL"},
		"hybrid":   {"API_KEY", "DATABASE_PASSWORD", "DATABASE_URL", "REDIS_URL"},
		"cloud":    {"API_KEY", "DATABASE_PASSWORD", "DATABASE_URL", "REDIS_URL"},
	} {
		var got []string
		for _, s := range gateUnit(t, gateBuilt(t, r, target), "web").Settings {
			if s.Secret {
				got = append(got, s.Name)
			}
		}
		same(t, got, want)
	}

	// The control: one secret setting of such a result, made a literal.
	changed := givenCopy(gateBuilt(t, r, "plain"))
	same(t, openSecrets(changed), nil)
	gateNamed(t, changed, "web", "QUEUE_URL").From = Source{Literal: new("redis://redis:6379")}
	same(t, openSecrets(changed), []string{"web QUEUE_URL"})
}
