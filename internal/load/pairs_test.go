package load

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// pairsText is a valid definition with a scalar of every kind the format has.
// Each stands in angle brackets, in the order of pairsPlaces.
// The runtime of the target "local" is misspelled, away from all of them.
const pairsText = `caravan: "0.1"
name: <shop>
compose: <compose.yaml>
default_target: <local>
entries:
  api:
    path: <./api>
    language: <go>
    singleton: <true>
    uses: [<db>, { resource: files, access: <read> }]
    triggers:
      - http: { port: <8080> }
      - cron: { schedule: <0 5 * * *>, path: </nightly>, timezone: <Europe/Paris> }
      - queue: { from: <jobs>, batch: <5> }
  worker: {}
seams:
  Billing: { provider: <api>, callers: [<worker>], service_name: <billing> }
resources:
  db: { type: db.sql, version: <"16"> }
  jobs: { type: queue, retention: <4d>, max_message_bytes: <1000>, settings: { url: <JOBS_URL> } }
  files: { type: bucket, public_read: <false> }
  disk: { type: volume, size_gib: <10> }
  spare: { type: <kv> }
targets:
  local: { runtime: docker-compos, entries: { api: <container> } }
  other: { runtime: <docker-compose> }
`

var pairsPlaces = []string{
	"/name", "/compose", "/default_target",
	"/entries/api/path", "/entries/api/language", "/entries/api/singleton",
	"/entries/api/uses/0", "/entries/api/uses/1/access",
	"/entries/api/triggers/0/http/port",
	"/entries/api/triggers/1/cron/schedule", "/entries/api/triggers/1/cron/path", "/entries/api/triggers/1/cron/timezone",
	"/entries/api/triggers/2/queue/from", "/entries/api/triggers/2/queue/batch",
	"/seams/Billing/provider", "/seams/Billing/callers/0", "/seams/Billing/service_name",
	"/resources/db/version",
	"/resources/jobs/retention", "/resources/jobs/max_message_bytes", "/resources/jobs/settings/url",
	"/resources/files/public_read", "/resources/disk/size_gib", "/resources/spare/type",
	"/targets/local/entries/api", "/targets/other/runtime",
}

// pairs is a definition in which any two of the scalars can be made one text.
type pairs struct {
	between []string // the text around the scalars
	good    []string // a valid scalar for each place
}

func newPairs(t *testing.T) pairs {
	var p pairs
	rest := pairsText
	for {
		before, after, ok := strings.Cut(rest, "<")
		p.between = append(p.between, before)
		if !ok {
			break
		}
		var scalar string
		scalar, rest, _ = strings.Cut(after, ">")
		p.good = append(p.good, scalar)
	}
	if len(p.good) != len(pairsPlaces) {
		t.Fatalf("%d scalars, and %d places", len(p.good), len(pairsPlaces))
	}
	return p
}

// text writes the definition with other scalars at some places.
func (p pairs) text(other map[int]string) string {
	var b strings.Builder
	for i, before := range p.between {
		b.WriteString(before)
		if scalar, ok := other[i]; ok {
			b.WriteString(scalar)
		} else if i < len(p.good) {
			b.WriteString(p.good[i])
		}
	}
	return b.String()
}

var (
	rangeRule  = regexp.MustCompile(`^this place takes a whole number from (\d+) to \d+$`)
	valuesRule = regexp.MustCompile(`^(?:the values here are|the only value here is) ("[^"]*"|\w+)`)
	named      = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|\d+`)
)

// allowed returns a scalar that a rule allows: the first one it states, or for a
// form a valid one.
func allowed(rule, good string) string {
	for _, r := range []*regexp.Regexp{rangeRule, valuesRule} {
		if m := r.FindStringSubmatch(rule); m != nil {
			return m[1]
		}
	}
	return good
}

// TestPairsOfPlaces: any two scalars of a definition can be one text. Whatever it
// is, a hint at either place is a rule of that place, the same one for every wrong
// text, and a fault elsewhere keeps its fix. Writing at each place what its own
// rule allows, with no anchor, ends with a definition that loads.
func TestPairsOfPlaces(t *testing.T) {
	p := newPairs(t)
	const wrong, right = "docker-compos", "docker-compose"
	if _, found := Definition("", []byte(strings.Replace(p.text(nil), wrong+",", right+",", 1))); len(found) > 0 {
		t.Fatal(listed(found))
	}
	// Texts that are wrong at most places, or at all. Each pair takes one of them.
	others := []string{`"8080"`, `"true"`, "Go", "4 days", "0", "1.5", `""`}
	// The scalars of the text, and those of them that are words of the format, which
	// a rule may list.
	scalars, ofFormat := map[string]bool{}, []string{"container", "docker-compose", "kv", "read"}
	for _, x := range p.good {
		scalars[strings.Trim(x, `"`)] = true
	}
	rules := map[string]string{} // by place and code
	tried := map[string]map[string]bool{}
	count, texts, withRule, stated := 0, 0, 0, 0
	for i := range p.good {
		for j := i + 1; j < len(p.good); j++ {
			count++
			for _, x := range []string{p.good[i], p.good[j], others[(i+j)%len(others)]} {
				texts++
				text := p.text(map[int]string{i: "&x " + x, j: "*x"})
				_, found := Definition("", []byte(text))
				next := map[int]string{i: x, j: x}
				typos := 0
				for _, d := range found {
					rule, tied := withheld(t, d.Hint)
					at := slices.Index(pairsPlaces, d.Pointer)
					switch {
					case d.Pointer == typo.Pointer:
						typos++
						if d.Hint != typo.Hint {
							t.Errorf("the hint at a plain part is %q, in\n%s", d.Hint, text)
						}
						continue
					case at != i && at != j || !tied:
						t.Errorf("%s\nin\n%s", listed(found), text)
						continue
					}
					withRule++
					key := d.Pointer + " " + d.Code
					if before, ok := rules[key]; ok && before != rule {
						t.Errorf("the hint at %s goes by the text: %q, and for another %q", key, rule, before)
					}
					if rules[key] = rule; tried[key] == nil {
						tried[key] = map[string]bool{}
					}
					tried[key][x] = true
					for _, word := range named.FindAllString(rule, -1) {
						word = strings.Trim(word, `"`)
						if scalars[word] && !slices.Contains(ofFormat, word) || word == strings.Trim(x, `"`) && !(x == "0" && rule == unitRule) {
							t.Errorf("the hint at %s repeats %q of the text: %q", key, word, rule)
						}
					}
					if next[at] = allowed(rule, p.good[at]); next[at] != p.good[at] {
						stated++
					}
				}
				if typos != 1 {
					t.Errorf("%d findings at the plain part, in\n%s", typos, text)
				}
				text = strings.Replace(p.text(next), wrong+",", right+",", 1)
				if _, found := Definition("", []byte(text)); len(found) > 0 {
					t.Errorf("with each place written out: %s\nin\n%s", listed(found), text)
				}
			}
		}
	}
	single := 0
	for _, xs := range tried {
		if len(xs) == 1 {
			single++
		}
	}
	t.Logf("%d pairs of %d places: %d texts, %d findings at a shared text with %d rules, %d of them seen with one text only; %d values taken from a rule",
		count, len(p.good), texts, withRule, len(rules), single, stated)
	if withRule < 500 || len(rules) < 20 {
		t.Error("too few for a test")
	}
}
