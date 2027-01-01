package fate

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/compiler"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
)

// These tests make files of the old format at random and take those that its own parser
// accepts, so that no shape of it depends on someone having thought of it.

// formerPlan is what the old parser makes of a text, or nil where it refuses it.
func formerPlan(text string) *compiler.Plan {
	raw, err := compiler.LexBytes("caravan.yaml", []byte(text))
	if err != nil {
		return nil
	}
	doc, found, err := compiler.Parse(raw)
	if err != nil {
		return nil
	}
	if doc != nil {
		doc = compiler.Normalize(doc, found)
	}
	for _, d := range found.Items() {
		if d.Severity == compiler.SeverityError {
			return nil
		}
	}
	return doc
}

// The texts that a finding may not repeat: values, and a key that no format has.
const (
	markedValue = "ZMARK"
	markedKey   = "ZKEY"
)

type (
	object = map[string]any
	list   = []any
)

// maker makes files. Everything about one is drawn from its source of numbers.
type maker struct{ *rand.Rand }

func (m maker) chance(p float64) bool     { return m.Float64() < p }
func (m maker) word(of ...string) string  { return of[m.Intn(len(of))] }
func (m maker) value(of ...any) any       { return of[m.Intn(len(of))] }
func (m maker) mode() string              { return m.word("oss-local", "cloud-managed", "by-id") }
func (m maker) engine(kind string) string { return m.word(enginesAt[kind]...) }

func (m maker) some(p float64, of []string) list {
	out := list{}
	for _, one := range of {
		if m.chance(p) {
			out = append(out, one)
		}
	}
	return out
}

// put gives a map a member some of the time.
func (m maker) put(p float64, in object, key string, value func() any) {
	if v := value(); m.chance(p) {
		in[key] = v
	}
}

// enginesAt has what "kind" could say of each type, the empty text among it.
var enginesAt = map[string][]string{
	"queue": {"redis-streams", "rabbitmq", ""}, "db.sql": {"postgres", ""}, "bucket": {"minio", ""}, "cache": {"redis", ""},
	"search": {"opensearch", ""}, "kv": {""}, "stream": {""}, "llm": {""}, "": {""},
}

// things are what one file has.
type things struct {
	entries, resources, secrets, wagons []string
	types                               map[string]string
}

func (m maker) file() object {
	n := things{types: map[string]string{}}
	n.entries = []string{m.word("api", "api", "api", "api", "api", "api", "api", "Api"), "web", "worker"}[:1+m.Intn(3)]
	n.resources = []string{"a", "b", "c", "d", "e"}[:m.Intn(6)]
	n.secrets = []string{"key", "s-two", m.word("s3", "s3", "s3", "TOK")}[:m.Intn(4)]
	n.wagons = []string{"Render", "Embed", "LLMx"}[:m.Intn(4)]
	if m.chance(0.05) { // the old format let a secret have the id of something else
		n.secrets = append(slices.Clone(n.secrets), m.word(append(slices.Clone(n.entries), n.resources...)...))
	}
	return m.with(n, []string{"dev", "prod", "both"}[:1+m.Intn(3)])
}

// with makes a file with things of these names.
func (m maker) with(n things, targets []string) object {
	types := []string{"queue", "db.sql", "bucket", "cache", "kv", "stream", "search", "llm"}
	if m.chance(0.5) {
		types = []string{"queue", "db.sql", "stream"}
	}
	for _, id := range n.resources {
		n.types[id] = m.word(types...)
	}

	out := object{"name": "shop", "entries": object{}, "targets": object{}}
	section := func(name string, ids []string, one func(id string) object) {
		all := object{}
		for _, id := range ids {
			all[id] = one(id)
		}
		if len(all) > 0 || m.chance(0.1) {
			out[name] = all
		}
	}
	section("entries", n.entries, func(string) object { return m.entry(n) })
	section("resources", n.resources, func(id string) object { return m.resource(n.types[id]) })
	section("secrets", n.secrets, func(string) object { return m.secret() })
	section("seams", n.wagons, func(string) object { return m.wagon(n) })
	section("targets", targets, func(string) object { return m.target(n) })
	m.put(0.1, out, markedKey, func() any { return markedValue })
	return out
}

func (m maker) entry(n things) object {
	out := object{}
	m.put(0.8, out, "path", func() any { return m.word("a", "./a", "b", "a/") })
	m.put(0.2, out, "dockerfile", func() any { return m.value(markedValue, "", "D") })
	m.put(0.1, out, "runtime_target", func() any { return markedValue })
	m.put(0.1, out, "env_file", func() any { return m.value(markedValue, nil) })
	m.put(0.8, out, "uses", func() any {
		uses := m.some(0.5, append(slices.Clone(n.resources), n.secrets...))
		if len(uses) > 0 && m.chance(0.03) {
			uses = append(uses, uses[0])
		}
		return uses
	})
	m.put(0.6, out, "triggers", func() any {
		all := list{}
		for range m.Intn(4) {
			one := object{}
			for range 1 + m.Intn(5)/4 {
				kind, value := m.trigger(n)
				one[kind] = value
			}
			all = append(all, one)
		}
		return all
	})
	m.put(0.1, out, markedKey, func() any { return markedValue })
	return out
}

func (m maker) trigger(n things) (kind string, value object) {
	value = object{}
	switch kind = m.word("http", "queue", "cron", "stream"); kind {
	case "http":
		m.put(0.6, value, "port", func() any {
			return m.value(json.Number("80"), json.Number("80"), json.Number("81"), json.Number("81"), json.Number("8.0e1"), json.Number("0"))
		})
		m.put(0.2, value, "path", func() any { return "/" + markedValue })
		m.put(0.2, value, "public", func() any { return true })
	case "cron":
		m.put(0.9, value, "schedule", func() any { return m.word("* * * * *", "* * * * *", "* * * * *", "0 0 * * *", "@daily") })
		m.put(0.3, value, "timezone", func() any { return "UTC" })
		m.put(0.4, value, "path", func() any { return "/tick" })
	default:
		if len(n.resources) == 0 {
			return "http", value
		}
		m.put(0.95, value, "from", func() any { return m.word(n.resources...) })
	}
	return kind, value
}

func (m maker) resource(kind string) object {
	out := object{"type": kind}
	m.put(0.4, out, "composition", func() any { return m.mode() })
	m.put(0.4, out, "kind", func() any { return m.engine(kind) })
	m.put(0.2, out, "user", func() any { return markedValue })
	m.put(0.2, out, "password", func() any { return m.value(markedValue, json.Number("42")) })
	m.put(0.3, out, "dbname", func() any { return m.value(markedValue, "", nil, json.Number("42"), true, "caravan", "a\nb") })
	m.put(0.1, out, markedKey, func() any { return m.value(markedValue, object{"x": markedValue}) })
	if kind == "db.sql" {
		m.put(0.2, out, "database", func() any { return m.word(markedValue, "caravan") })
	}
	if len(enginesAt[kind]) > 1 {
		m.put(0.15, out, "variant", func() any { return enginesAt[kind][0] })
	}
	if details := deliveries[kind]; len(details) > 0 {
		m.put(0.2, out, "settings", func() any {
			return object{details[0].detail: m.word("DATABASE_URL", "QUEUE_URL", markedValue, "API_KEY")}
		})
	}
	return out
}

func (m maker) secret() object {
	out := object{"from": m.word("env", "env", "store", markedValue)}
	m.put(0.7, out, "path", func() any {
		return m.value("API_KEY", markedValue, "DATABASE_URL", "zmark/key", "", nil, json.Number("42"))
	})
	m.put(0.15, out, "name", func() any { return m.word("API_KEY", markedValue+"NAME") })
	if out["from"] != "env" {
		m.put(0.3, out, "id", func() any { return m.word(markedValue+"id", "zmark/key") })
	}
	return out
}

func (m maker) wagon(n things) object {
	out := object{}
	m.put(0.6, out, "path", func() any { return m.value("a", "b", "./a", "c", "", nil) })
	m.put(0.3, out, "dockerfile", func() any { return m.value("D", markedValue, "") })
	m.put(0.5, out, "uses", func() any { return m.some(0.5, append(slices.Clone(n.resources), n.secrets...)) })
	m.put(0.95, out, "impl", func() any { return markedValue })
	m.put(0.2, out, "env_file", func() any { return markedValue })
	m.put(0.3, out, "image_target", func() any { return m.value(markedValue, "", nil, json.Number("5")) })
	m.put(0.1, out, "function_stage", func() any { return m.word(markedValue, "z") })
	m.put(0.1, out, "provider", func() any { return m.word(n.entries...) })
	m.put(0.1, out, "callers", func() any { return m.some(0.5, n.entries) })
	return out
}

func (m maker) target(n things) object {
	out := object{"runtime": m.word(compose, compose, compose, fargate)}
	cloud := out["runtime"] == fargate
	if !cloud && m.chance(0.25) {
		out["creds_passthrough"], cloud = true, true
	}
	often := func(p float64) float64 {
		if cloud {
			return 1 // what the old format asked for
		}
		return p
	}
	m.put(often(0.3), out, "region", func() any { return "eu-west-1" })
	m.put(often(0.3), out, "backend", func() any {
		backend := object{}
		m.put(often(0.6), backend, "bucket", func() any { return markedValue })
		m.put(often(0.6), backend, "lock_table", func() any { return markedValue })
		m.put(0.4, backend, "region", func() any { return markedValue })
		m.put(0.4, backend, "key", func() any { return markedValue })
		return backend
	})
	m.put(0.6, out, "default_composition", func() any { return m.word("oss-local", "cloud-managed", "by-id", "cloud-managed") })
	m.put(0.3, out, "aws_profile", func() any { return m.value(markedValue, "", nil) })
	m.put(0.1, out, m.word("vpc", markedKey, "cloud_map_namespace"), func() any { return markedValue })
	placed := func(key string, ids []string, words ...string) {
		m.put(0.7, out, key, func() any {
			all := object{}
			for _, id := range ids {
				m.put(0.7, all, id, func() any { return m.word(words...) })
			}
			return all
		})
	}
	placed("entries", n.entries, "container", "container", "lambda", "batch")
	placed("seams", n.wagons, "container", "inproc", "lambda")
	m.put(0.7, out, "composition", func() any {
		all := object{}
		for _, id := range n.resources {
			kind := n.types[id]
			m.put(0.25, all, id, func() any { return m.mode() })
			m.put(0.35, all, id, func() any {
				one := object{}
				m.put(0.5, one, "mode", func() any { return m.mode() })
				m.put(0.7, one, "kind", func() any { return m.engine(kind) })
				m.put(0.1, one, markedKey, func() any { return markedValue })
				if len(enginesAt[kind]) > 1 {
					m.put(0.15, one, "variant", func() any { return enginesAt[kind][0] })
				}
				return one
			})
		}
		return all
	})
	return out
}

// crowded makes a file in which more meets: ids that a secret shares with a resource or an
// entry, many wagons, up to four targets that list a part of the entries, triggers with
// several keys, and "settings" that hold nothing or some of the names, and in some files what
// is no name.
func (m maker) crowded() object {
	of := func(most int, all ...string) []string {
		m.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		all = all[:min(m.Intn(most+1), len(all))]
		slices.Sort(all)
		return all
	}
	names := []string{"a", "b", "c", "d", "e", "f"}
	n := things{types: map[string]string{}, entries: of(3, "web", "worker", "job", "x-y"), resources: of(6, slices.Clone(names)...), secrets: of(4, "key", "s-two", "s3", "database-url")}
	n.entries = append(n.entries, "api")
	if m.chance(0.3) {
		n.entries = append(n.entries, "a")
	}
	if m.chance(0.25) {
		n.secrets = append(n.secrets, m.word(names...))
	}
	if m.chance(0.15) {
		n.secrets = append(n.secrets, m.word(n.entries...))
	}
	n.wagons = of(3, "Render", "Embed", "LLMx")
	many := m.chance(0.25)
	if many {
		n.wagons = nil
		for i := range 9 + m.Intn(5) {
			n.wagons = append(n.wagons, "W"+decimal(i))
		}
	}
	out := m.with(n, []string{"dev", "prod", "both", "t4"}[:1+m.Intn(4)])
	used := func() any {
		uses := m.some(0.45, append(slices.Clone(n.resources), n.secrets...))
		m.Shuffle(len(uses), func(i, j int) { uses[i], uses[j] = uses[j], uses[i] })
		return uses
	}
	for _, id := range sortedKeys(mapOf(out["entries"])) {
		entry := mapOf(mapOf(out["entries"])[id])
		m.put(0.8, entry, "uses", used)
		m.put(0.5, entry, "triggers", func() any {
			all := list{}
			for range 1 + m.Intn(4) {
				one := object{}
				for range 1 + m.Intn(3) {
					kind, value := m.trigger(n)
					one[kind] = value
				}
				all = append(all, one)
			}
			return all
		})
	}
	unread := m.chance(0.3) // while one name cannot be read, no offer about names is made
	for _, id := range sortedKeys(mapOf(out["resources"])) {
		if details := deliveries[n.types[id]]; len(details) > 0 {
			m.put(0.3, mapOf(mapOf(out["resources"])[id]), "settings", func() any {
				names := object{}
				for _, d := range details {
					m.put(0.5, names, d.detail, func() any {
						if unread && m.chance(0.3) {
							return m.value(nil, "")
						}
						return m.word("DATABASE_URL", "QUEUE_URL", d.name, "API_KEY")
					})
				}
				if unread && m.chance(0.2) {
					return json.Number("5")
				}
				return m.value(names, names, names, nil)
			})
		}
	}
	for _, id := range sortedKeys(mapOf(out["seams"])) {
		wagon := mapOf(mapOf(out["seams"])[id])
		m.put(0.7, wagon, "uses", used)
		if many && m.chance(0.8) {
			wagon["path"] = "a"
		}
	}
	for _, id := range sortedKeys(mapOf(out["targets"])) {
		target := mapOf(mapOf(out["targets"])[id])
		m.put(0.3, target, "entries", func() any {
			placed := object{}
			for _, entry := range n.entries {
				m.put(0.6, placed, entry, func() any { return m.word("lambda", "batch", "container") })
			}
			return placed
		})
		m.put(0.3, target, "creds_passthrough", func() any { return m.value("yes", true) })
	}
	return out
}

// kindsInOrder returns the keys of a trigger in an order of their own.
func (m maker) kindsInOrder() []string {
	order := slices.Clone(kinds)
	m.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	return order
}

// accepted makes a file that the old parser accepts, of the usual ones or of the crowded
// ones, whose triggers have their keys in an order of their own.
func (m maker) accepted(t testing.TB, crowded bool) (text string, order []string) {
	t.Helper()
	for range 1000 {
		if crowded {
			order = m.kindsInOrder()
			text = textInOrder(t, m.crowded(), order)
		} else {
			text = textOfTree(t, m.file())
		}
		if formerPlan(text) != nil {
			return text, order
		}
	}
	t.Fatal("the old parser accepts none of a thousand files")
	return "", nil
}

// hole takes a part of a file out, or leaves nothing in it.
func (m maker) hole(in object) {
	var holders []func(int)
	var walk func(v any)
	walk = func(v any) {
		o := mapOf(v)
		for _, key := range sortedKeys(o) {
			holders = append(holders, func(how int) {
				switch how {
				case 0, 1, 2:
					delete(o, key)
				case 3:
					o[key] = object{}
				case 4:
					o[key] = ""
				case 5:
					o[key] = nil
				}
			})
			walk(o[key])
		}
		for _, item := range listOf(v) {
			walk(item)
		}
	}
	walk(in)
	holders[m.Intn(len(holders))](m.Intn(6))
}

// textIn writes a file in one of the forms of YAML: as JSON, or in blocks with comments and
// an anchor here and there. The old parser takes no alias where the format has a part, and
// skips a merge key, so neither is made.
func (m maker) textIn(t testing.TB, tree object) string {
	if m.chance(0.5) {
		return textOfTree(t, tree)
	}
	var b strings.Builder
	anchors := 0
	var write func(v any, indent string)
	write = func(v any, indent string) {
		if m.chance(0.05) {
			anchors++
			fmt.Fprintf(&b, " &x%d", anchors)
		}
		switch v := v.(type) {
		case object:
			if len(v) == 0 {
				b.WriteString(" {}\n")
				return
			}
			b.WriteString("\n")
			keys := sortedKeys(v)
			m.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
			for _, key := range keys {
				if m.chance(0.05) {
					b.WriteString(indent + "# " + markedValue + "\n")
				}
				b.WriteString(indent + key + ":")
				write(v[key], indent+"  ")
			}
		case list:
			if len(v) == 0 {
				b.WriteString(" []\n")
				return
			}
			b.WriteString("\n")
			for _, item := range v {
				b.WriteString(indent + "-")
				write(item, indent+"  ")
			}
		case nil:
			b.WriteString(m.word("", " ~", " null") + "\n")
		default:
			b.WriteString(" " + textOfTree(t, v) + "\n")
		}
	}
	write(tree, "")
	return strings.TrimPrefix(b.String(), "\n")
}

// wrongs collects what is wrong, each kind of it with the smallest file that shows it.
type wrongs struct {
	count map[string]int
	least map[string]string
	met   counts // how many files end with a finding of each class
}

func (w *wrongs) add(text, format string, args ...any) {
	what := fmt.Sprintf(format, args...)
	if w.count == nil {
		w.count, w.least = map[string]int{}, map[string]string{}
	}
	if w.count[what]++; w.count[what] == 1 || len(text) < len(w.least[what]) {
		w.least[what] = text
	}
}

func (w *wrongs) report(t *testing.T) {
	kinds := sortedKeys(w.count)
	slices.SortStableFunc(kinds, func(a, b string) int { return cmp.Compare(w.count[b], w.count[a]) })
	for _, what := range kinds[:min(len(kinds), 25)] {
		t.Errorf("%d times: %s, as in\n%s", w.count[what], what, w.least[what])
	}
}

// TestFilesOfTheOldFormat follows the advice for many files that the old parser accepts.
func TestFilesOfTheOldFormat(t *testing.T) {
	t.Parallel() // after the tests that measure
	const files = filesOfTheOldFormat
	m := maker{rand.New(rand.NewSource(1))}
	w := wrongs{met: counts{}}
	accepted, whole, refused := 0, 0, 0
	for range files {
		tree := m.file()
		for range max(0, m.Intn(5)-2) {
			m.hole(tree)
		}
		text := m.textIn(t, tree)
		plan := formerPlan(text)
		if plan == nil {
			refused++
			continue
		}
		if _, found := load.Read("caravan.yaml", []byte(text)); len(found) > 0 {
			w.add(text, "the text does not read: %s", found[0].Message)
			continue
		}
		accepted++
		before := checked(t, text)
		looks(&w, before, text)
		compared(t, &w, text)
		if again := checked(t, text); !slices.Equal(hintsOf(before), hintsOf(again)) {
			w.add(text, "a second check says something else")
		}
		for i, c := range before.told {
			for k := range c.offers {
				if _, fault := edit.Apply(before.tree, before.edits(t, i, k)...); fault != nil {
					w.add(text, "offer %d of %s does not apply: %v", k, before.found[i].row.id, fault.Reason)
				}
			}
		}
		// An anchor holds the advice back until it is gone, so the way to the end starts without.
		plain := checked(t, textOfTree(t, before.tree))
		for number := range 2 {
			if migrated(t, &w, plain, text, number, plan) {
				whole++
			}
		}
	}
	t.Logf("%d files that the old parser accepts, %d that it does not, %d migrations\n%s", accepted, refused, whole, w.met)
	if accepted < files*5/12 || whole < files*5/12 {
		t.Error("too few to show anything")
	}
	w.report(t)
}

func hintsOf(s step) []string {
	var out []string
	for i, f := range s.found {
		out = append(out, label(f)+" "+f.diagnostic.Message+" "+s.told[i].hint())
	}
	return out
}

// looks holds each finding to what a finding shows.
func looks(w *wrongs, s step, text string) {
	for i, f := range s.found {
		id, hint := f.row.id, s.told[i].hint()
		if all := strings.ToLower(f.diagnostic.Message + hint + strings.ReplaceAll(f.diagnostic.Pointer, markedKey, "")); strings.Contains(all, "zmark") || strings.Contains(all, "zkey") {
			w.add(text, "%s repeats a text of the file", id)
		}
		if hint == "" || strings.Contains(f.diagnostic.Message+hint, "{}\"") || strings.Contains(hint, "  ") || strings.Contains(hint, "%!") {
			w.add(text, "%s has the hint %q", id, hint)
		}
		if f.diagnostic.Line == 0 {
			w.add(text, "%s has no position", id)
		}
		if f.diagnostic.Pointer != "" {
			if _, there := (&file{tree: s.tree}).placeAt(f.diagnostic.Pointer); !there {
				w.add(text, "%s has a pointer to nothing", id)
			}
		}
	}
}

// migrated follows one offer of each finding to the end, and says whether that is a file of
// this version.
func migrated(t *testing.T, w *wrongs, before step, text string, number int, plan *compiler.Plan) bool {
	way, ends := before.toTheEnd(t, number)
	last := way[len(way)-1]
	if !ends {
		w.add(text, "there is no end to the advice")
		return false
	}
	open := false
	for i, f := range last.found {
		if f.diagnostic.Severity == diag.SeverityError {
			if open = true; !last.told[i].asks {
				w.add(text, "%s asks for nothing and offers nothing", f.row.id)
			}
		}
	}
	if open {
		return false
	}
	known, left, loads := judged(t, text, way)
	for _, line := range left {
		w.add(text, "no finding is left, and it finds %s", line)
	}
	if number == 0 {
		w.met.add(known)
	}
	if !loads {
		return false
	}
	means(w, before, last, text, number, plan)
	acts(t, w, before, last, text)
	return true
}

// means holds how each resource is provided on each target, and by which engine, to what
// the old format made of the file.
func means(w *wrongs, before, last step, text string, number int, plan *compiler.Plan) {
	f := &file{tree: last.tree, work: unlimited()}
	for id := range plan.Targets {
		target := f.target(id)
		if target == nil {
			continue
		}
		for name, was := range compiler.Resolve(plan, id, &compiler.Diagnostics{}).ResolvedResources {
			if f.section("resources")[name] == nil || string(was.Composition) == byID {
				continue // it is gone, or something else provides it, as the findings say
			}
			is := f.compositionOn(target, name)
			if is != string(was.Composition) {
				w.add(text, "a resource that was %s on a target is %s", was.Composition, is)
			}
			engine := cmp.Or(textOf(mapOf(mapOf(target["composition"])[name])["variant"]), textOf(f.resource(name)["variant"]), string(compiler.DefaultVariantFor(was.Type)))
			// The last offer is the one that keeps what the old key says. A "variant" that was
			// there already, and that nothing read, holds from now on.
			_, there := (&file{tree: before.tree}).placeAt("/targets" + at(id) + "/composition" + at(name) + "/variant")
			_, own := (&file{tree: before.tree}).placeAt("/resources" + at(name) + "/variant")
			if number == 1 && is == local && engine != string(was.Variant) && !there && !own {
				w.add(text, "a resource with the engine %s has %s", was.Variant, engine)
			}
		}
	}
}

// acts holds the triggers of each entry to those that the old format read of the same text:
// what acted still does, unless a finding said that the format has no such thing, and
// nothing else has begun to.
func acts(t testing.TB, w *wrongs, before, last step, text string) {
	t.Helper()
	plan := formerPlan(textOfTree(t, before.tree)) // the order of the keys is that of this text
	if plan == nil {
		return
	}
	for id, entry := range plan.Entries {
		was, is, asked := map[string]bool{}, map[string]bool{}, false
		for _, trigger := range entry.Triggers {
			switch kind := string(trigger.Kind); {
			case kind == "queue" && before.f.typeOf(trigger.Queue.From) != "queue":
				asked = true // which queue it is for
			case kind != "stream":
				was[kind] = true
			}
		}
		for _, trigger := range listOf(mapOf(mapOf(mapOf(last.tree)["entries"])[id])["triggers"]) {
			for _, kind := range kindsOf(mapOf(trigger)) {
				is[kind] = true
			}
		}
		for _, kind := range kinds {
			if was[kind] && !is[kind] {
				w.add(text, "a trigger for %s that acted is gone", kind)
			}
			if is[kind] && !was[kind] && !(kind == "queue" && asked) {
				w.add(text, "a trigger for %s acts that did not", kind)
			}
		}
	}
}

// compared holds each hint of a file that states its version to the finding of the same
// file without it. Neither names anything that is written, as a hint does not.
func compared(t testing.TB, w *wrongs, text string) (count int) {
	t.Helper()
	r := read(t, text)
	hints := HintsOf(versioned(t, r.Tree), r.Places.Plain)
	f := newFile("", r.Tree, r.Places, newWork(maxWork))
	f.view = hints.file.view
	var hits []hit
	f.run(100, func(h hit) { hits = append(hits, h) })
	// Which key of a trigger was written first is not known where a hint is asked for.
	if slices.ContainsFunc(hits, func(h hit) bool { return h.row.id == "trigger-keys" }) {
		return 0
	}
	// The two are told together with the same others: what is found of a key that the format
	// still has is not found in a file that states its version.
	var returned []int
	pointers := []string{}
	for i, h := range hits {
		if h.row != &unknownKey && h.row.answers() { // another part of the reading answers for a key that no row knows
			returned, pointers = append(returned, i), append(pointers, h.exact())
		}
	}
	hints.Returned(pointers)
	for k, c := range f.met(hits).counsels(returned) {
		h := hits[returned[k]]
		count++
		if got, key := hints.Hint(h.exact(), true); got != c.hint() || key != h.row.key {
			w.add(text, "the hint for %s is %q, and the finding says %q", h.row.id, got, c.hint())
		}
	}
	return count
}

// TestHintsAreTheFindings: the hint in a file that states its version is the advice of the
// finding in the same file without it, whatever else is in the file.
func TestHintsAreTheFindings(t *testing.T) {
	var w wrongs
	count := 0
	for _, file := range oldFiles(t) {
		count += compared(t, &w, file.text)
	}
	t.Logf("%d hints", count)
	if count < 250/oneIn {
		t.Error("too few to show anything")
	}
	w.report(t)
}

// large returns a file with many of each thing.
func (m maker) large(count int) object {
	ids := func(prefix string, count int) []string {
		out := make([]string, count)
		for i := range out {
			out[i] = prefix + decimal(i)
		}
		return out
	}
	return m.with(things{entries: ids("e", count), resources: ids("r", count), secrets: ids("s", count), wagons: ids("W", count), types: map[string]string{}}, ids("t", 5))
}
