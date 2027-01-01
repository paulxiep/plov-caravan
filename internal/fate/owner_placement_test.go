package fate

import (
	"strings"
	"testing"
)

// An entry is listed on a target by one rule, whatever runs the target: by what the entry
// would receive there.
func TestPlacementIsJudgedAlikeOnEveryTarget(t *testing.T) {
	targets := map[string]string{
		"prod": "targets: {prod: {runtime: fargate, region: eu-west-1, backend: {bucket: b, lock_table: l, key: k, region: r}, aws_profile: '', entries: {api: lambda}, seams: {W: container}}}\n",
		"dev":  "targets: {dev: {runtime: docker-compose, entries: {api: lambda}}}\n",
	}
	const wagon = "seams: {W: {impl: x, provider: api}}\n" // without it the old parser finds nothing to run
	for _, c := range []struct {
		name, file  string
		offers      int
		says, never []string
	}{
		{"settings that cannot be read", "entries: {api: {uses: [f]}}\nresources: {f: {type: cache, settings: 5}}\n", 0, []string{`the resource "f" ` + unreadHint}, []string{`write "container"`}},
		{"one name from two secrets", "entries: {api: {uses: [a, b]}}\nsecrets: {a: {from: env, name: SAME}, b: {from: env, name: SAME}}\n", 0, []string{`the entry "api"`, `the secret "a"`, `the secret "b"`}, []string{`write "container"`}},
		{"one name from a trigger and a secret", "entries: {api: {uses: [key], triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\nsecrets: {key: {from: env, name: QUEUE_URL}}\n", 0, []string{`the entry "api"`, `the resource "jobs"`, `the secret "key"`}, []string{`write "container"`}},
		{"two names", "entries: {api: {uses: [a, b]}}\nsecrets: {a: {from: env, name: ONE}, b: {from: env, name: TWO}}\n", 1, []string{`write "container"`}, []string{nameTwice, unreadHint}},
		{"what another entry gets cannot be read", "entries: {api: {}, web: {uses: [f]}}\nresources: {f: {type: cache, settings: 5}}\n", 1, []string{`write "container"`}, []string{unreadHint}},
		{"what another entry gets has one name", "entries: {api: {uses: [a]}, web: {uses: [a, b]}}\nsecrets: {a: {from: env, name: SAME}, b: {from: env, name: SAME}}\n", 1, []string{`write "container"`}, []string{nameTwice}},
	} {
		for target, written := range targets {
			text := "name: s\n" + c.file + wagon + written
			d := decision{"entry-lambda not-carried /targets/" + target + "/entries/api", c.offers, c.says, c.never}
			ruledSo(t, c.name+" on "+target, text, d)
			d.says = nil
			for _, words := range c.says {
				if !strings.HasPrefix(words, "the ") {
					d.says = append(d.says, words)
				}
			}
			saysAlike(t, c.name+" on "+target, text, d)
		}
	}
}
