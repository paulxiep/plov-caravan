package fate

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// Files in which many details, secrets and entries share few names, so that they meet often.

// oldNames are the plain names of the types, and customNames are others.
var (
	oldNames    = []string{"DATABASE_URL", "REDIS_URL", "QUEUE_URL", "S3_BUCKET", "AWS_REGION", "KV_URL"}
	customNames = []string{"LEFT", "RIGHT", "CARAVAN_QUEUE_BACKEND"}
)

func (m maker) sharedName() string {
	if m.chance(0.7) {
		return m.word(oldNames...)
	}
	return m.word(customNames...)
}

// manyOrigins makes such a file. A detail that only a local engine has is stated on a target
// that has one, since elsewhere it gives no name.
func (m maker) manyOrigins() object {
	compose := m.chance(0.5)
	entries, resources, secrets, placed := object{}, object{}, object{}, object{}
	things, queues := []string{}, []string{}
	kinds := []string{"db.sql", "queue", "bucket", "cache", "kv", "search"}
	m.Shuffle(len(kinds), func(i, j int) { kinds[i], kinds[j] = kinds[j], kinds[i] })
	kinds = kinds[:1+m.Intn(3)]
	for _, id := range []string{"a", "b", "c", "d", "e"}[:2+m.Intn(4)] {
		kind := m.word(kinds...)
		r := object{"type": kind}
		var details []string
		for _, n := range (naming.Resource{ID: id, Type: kind}).Names() {
			if len(n.Engines) == 0 || compose {
				details = append(details, n.Detail)
			}
		}
		if len(details) > 0 && m.chance(0.6) {
			settings := object{}
			m.Shuffle(len(details), func(i, j int) { details[i], details[j] = details[j], details[i] })
			for _, detail := range details[:min(len(details), 1+m.Intn(3))] {
				settings[detail] = m.sharedName()
			}
			r["settings"] = settings
		}
		if kind == "queue" {
			queues = append(queues, id)
		}
		resources[id] = r
		things = append(things, id)
	}
	for _, id := range []string{"key", "tok", "redis-url", "a-url"}[:m.Intn(5)] {
		s := object{"from": "env"}
		m.put(0.4, s, "name", func() any { return m.sharedName() })
		m.put(0.4, s, "path", func() any { return m.sharedName() })
		secrets[id] = s
		things = append(things, id)
	}
	for _, id := range []string{"api", "web", "job", "cron"}[:2+m.Intn(3)] {
		uses, triggers := list{}, list{}
		for _, thing := range things {
			if m.chance(0.5) {
				uses = append(uses, thing)
			}
		}
		for range m.Intn(3) {
			from := m.word(things...)
			if len(queues) > 0 && m.chance(0.7) {
				from = m.word(queues...)
			}
			triggers = append(triggers, object{"queue": object{"from": from}})
		}
		entries[id] = object{"uses": uses, "triggers": triggers}
		if len(placed) == 0 || m.chance(0.8) {
			placed[id] = "container"
		}
	}
	target := object{"runtime": "docker-compose", "entries": placed}
	if !compose {
		target = object{"runtime": "fargate", "region": "eu-west-1", "aws_profile": "", "entries": placed,
			"backend": object{"bucket": "b", "lock_table": "l", "key": "k", "region": "r"}}
		m.put(0.5, target, "default_composition", func() any { return "cloud-managed" })
	}
	return object{"name": "s", "entries": entries, "resources": resources, "secrets": secrets, "targets": object{"prod": target}}
}

// mixed says which parts of what a hint tells do not fit one name of the entries they name.
// What a part tells as a fact are all things that give one name. What it tells to give a name
// already gives one name to each of the entries.
func mixed(parts []saidGroup, all map[string]map[string][]origin) (wrong []string) {
	for _, p := range parts {
		if len(p.entries) == 0 && p.fact {
			wrong = append(wrong, "a part names no entry")
		}
		together := map[string][]string{} // what gives each name to one of the entries or another
		for _, entry := range p.entries {
			for setting, from := range all[entry] {
				together[setting] = append(together[setting], thingsOf(from)...)
			}
		}
		hasOwners := func(things []string) bool {
			return !slices.ContainsFunc(p.owners, func(one string) bool { return !slices.Contains(things, one) })
		}
		for _, entry := range p.entries {
			fits := false
			for _, from := range all[entry] {
				things := thingsOf(from)
				fits = fits || p.fact && countOf(from) > 1 && slices.Equal(things, p.things) || !p.fact && hasOwners(things)
			}
			switch {
			case fits || !p.fact && len(p.owners) == 0:
			case p.fact:
				wrong = append(wrong, "a part tells as one name what is no group of the file")
			case slices.ContainsFunc(sortedKeys(together), func(setting string) bool { return hasOwners(together[setting]) }):
				wrong = append(wrong, "a part of a proposal names entries together that have the name from different things")
			default:
				wrong = append(wrong, "a part of a proposal names as owners of one name what gives several")
			}
		}
	}
	slices.Sort(wrong)
	return slices.Compact(wrong)
}

// missing says which names that some entries get twice no part tells of.
func missing(parts []saidGroup, all map[string]map[string][]origin, entries []string) (wrong []string) {
	several := severalOf(all)
	for _, entry := range entries {
		for _, setting := range sortedKeys(several[entry]) {
			things := thingsOf(several[entry][setting])
			if !slices.ContainsFunc(parts, func(p saidGroup) bool {
				return p.fact && slices.Contains(p.entries, entry) && slices.Equal(p.things, things)
			}) {
				wrong = append(wrong, "a name that an entry gets twice is not told of")
			}
		}
	}
	return slices.Compact(wrong)
}

// TestOriginSearch follows each offer of many files alone, and all offers of a report
// together. By a count that shares nothing with the code under test, no entry has a name from
// several origins afterwards that it had from one or none. An offer with an open value is the
// author's to answer, and is left out of both.
func TestOriginSearch(t *testing.T) {
	t.Parallel() // after the tests that measure
	const seed = 41
	m := maker{rand.New(rand.NewSource(seed))}
	var w wrongs
	accepted, alone, atOnce, twoDetails, severalThings, sentences, withGroups := 0, 0, 0, 0, 0, 0, 0
	for range filesOfOrigins {
		text := textOfTree(t, m.manyOrigins())
		if formerPlan(text) == nil {
			continue
		}
		accepted++
		s := checked(t, text)
		before := originsOf(t, s.tree)
		for _, r := range mapOf(mapOf(s.tree)["resources"]) {
			if len(mapOf(mapOf(r)["settings"])) > 1 {
				twoDetails++
				break
			}
		}
		for _, e := range mapOf(mapOf(s.tree)["entries"]) {
			if len(listOf(mapOf(e)["uses"]))+len(listOf(mapOf(e)["triggers"])) > 1 {
				severalThings++
			}
		}
		if len(severalOf(before)) > 0 {
			withGroups++
		}
		free := make([][][]edit.Edit, len(s.found)) // the offers that leave nothing open, by the finding
		for i, f := range s.found {
			for k, o := range s.told[i].offers {
				if slices.ContainsFunc(o.edits, func(e edit.Edit) bool { return e.Choose }) {
					continue
				}
				edits := s.edits(t, i, k)
				free[i] = append(free[i], edits)
				alone++
				for _, worse := range worsened(before, originsOf(t, s.next(t, edits).tree)) {
					w.add(text, "an offer of %s alone gives a name from %s", f.row.id, ofOneThing(worse))
				}
			}
			hint := s.told[i].hint()
			if !strings.Contains(hint, nameTwice) {
				continue
			}
			sentences++
			parts := groupsIn(hint)
			for _, wrong := range mixed(parts, before) {
				w.add(text, "%s: %s", f.row.id, wrong)
			}
			if f.row.id == "runtime-fargate" && !strings.Contains(hint, moreNames) {
				for _, wrong := range missing(parts, before, sortedKeys(mapOf(mapOf(mapOf(mapOf(s.tree)["targets"])["prod"])["entries"]))) {
					w.add(text, "%s: %s", f.row.id, wrong)
				}
			}
		}
		for number := range 2 {
			var all []edit.Edit
			for _, offers := range free {
				if len(offers) > 0 {
					all = append(all, offers[min(number, len(offers)-1)]...)
				}
			}
			if len(all) == 0 {
				continue
			}
			atOnce++
			for _, worse := range worsened(before, originsOf(t, s.next(t, joined(all)).tree)) {
				w.add(text, "the offers of one report together give a name from %s", ofOneThing(worse))
			}
		}
	}
	t.Logf("%d files made, %d accepted; %d offers alone, %d reports at once; %d files with a resource that states two details, %d entries with several things, %d files with a name twice, %d sentences about a name",
		filesOfOrigins, accepted, alone, atOnce, twoDetails, severalThings, withGroups, sentences)
	if accepted < filesOfOrigins/2 || alone < accepted/2 || atOnce < accepted/4 || twoDetails < accepted/4 || severalThings < accepted || sentences < accepted/4 {
		t.Error("too few to show anything")
	}
	w.report(t)
}

// ofOneThing says of a line of worsened whether two details of one resource give the name.
func ofOneThing(worse string) string {
	seen := map[string]bool{}
	_, from, _ := strings.Cut(worse, "[")
	for _, one := range strings.Split(from, "{") {
		if parts := strings.Fields(one); len(parts) > 1 && parts[0] == "resources" {
			if seen[parts[1]] {
				return "two details of one resource"
			}
			seen[parts[1]] = true
		}
	}
	return fmt.Sprintf("%d origins", strings.Count(from, "{"))
}
