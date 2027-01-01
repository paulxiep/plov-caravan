package resolve

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/paulxiep/caravan/internal/load"
)

// The definitions here are not made at random. Each is a choice of one level for every
// factor below, and together they hold each pair of levels that can stand in one
// definition. All have one shape, in which everything refers to something else:
//
//   - the entry api provides the wagon Billing, uses the resource main and has the
//     triggers;
//   - the entry twin has the code of api, and the entry far has other code;
//   - the target one is the one that the factors are about.

// factor is something that is chosen.
type factor int

const (
	sweepKind factor = iota
	sweepEntries
	sweepPlacement
	sweepProvider
	sweepCaller
	sweepCallers
	sweepInterface
	sweepStage
	sweepType
	sweepDecides
	sweepVariant
	sweepUse
	sweepTrigger
	sweepSingleton
	sweepProperty
	sweepSecret
	sweepBackend
	sweepSpare
	sweepSecond
	sweepBroken
	sweepFactors // how many there are
)

// notStated is the level of a key that is left out.
const notStated = "unstated"

// sweepLevels are the factors with their levels.
var sweepLevels = [sweepFactors]struct {
	name   string
	levels []string
}{
	sweepKind: {"kind of target", []string{"compose", "passthrough", "aws"}},
	// "left out" is a map without api, and with the others.
	sweepEntries:   {"entries of the target", []string{notStated, "container", "external", "left out", "empty"}},
	sweepPlacement: {"placement", []string{notStated, "inproc", "container", "function", "external"}},
	sweepProvider:  {"language of the provider", []string{"python", "rust", "typescript", "javascript", "go", "java", "scala", "kotlin", notStated}},
	sweepCaller:    {"language of the others", []string{"python", "rust", "typescript", "javascript", "go", "java", "scala", "kotlin", notStated}},
	// "every" has no list, and no entry with other code. "every, far" has no list, and one.
	sweepCallers:   {"callers", []string{"every", "every, far", "api", "twin", "far", "twin, far", "none"}},
	sweepInterface: {"interface", []string{notStated, "stated"}},
	sweepStage:     {"function_stage", []string{notStated, "stated"}},
	sweepType:      {"type", []string{"db.sql", "queue", "bucket", "cache", "kv", "search", "volume"}},
	// What decides how main is provided on the target: a default, its own key, or the
	// override of the target as a text or as an object.
	sweepDecides: {"composition", []string{notStated, "default local", "default managed", "resource local", "resource managed",
		"text local", "text managed", "object local", "object managed"}},
	// The first engine of the type or the other one, on the resource or in the override.
	sweepVariant: {"variant", []string{notStated, "resource first", "resource other", "override first", "override other",
		"override first over other", "override other over other"}},
	// "alone" names main by its id. "twice" does so, and names it with an access as well.
	sweepUse:       {"use", []string{"none", "alone", "read", "read-write", "producer", "consumer", "mount", "twice"}},
	sweepTrigger:   {"trigger", []string{"none", "http", "queue", "queue of 1", "queue of 10", "cron"}},
	sweepSingleton: {"singleton", []string{notStated, "false", "true"}},
	sweepProperty: {"property", []string{"none", "version", "extensions", "retention", "max_message_bytes", "retention and max_message_bytes",
		"public_read", "public_read false"}},
	sweepSecret:  {"secret", []string{"none", "env unused", "env used", "env used by two", "store unused", "store used"}},
	sweepBackend: {"backend", []string{notStated, "stated"}},
	// A second resource of the type, which api uses by its id.
	sweepSpare:  {"second resource", []string{"none", "alike", "other variant", "other mode"}},
	sweepSecond: {"second target", []string{"none", "same kind", "other kind"}},
	sweepBroken: {"broken rule", []string{"none", "no region", "unknown provider", "unknown caller", "illegal variant", "repeated use"}},
}

// sweepApart are two sets of levels that never stand in one definition.
type sweepApart struct {
	one    factor
	these  []string
	other  factor
	those  []string
	reason string
}

// but returns the levels of a factor without some.
func (f factor) but(without ...string) []string {
	return slices.DeleteFunc(slices.Clone(sweepLevels[f].levels), func(l string) bool { return slices.Contains(without, l) })
}

var sweepExclusions = []sweepApart{
	{sweepDecides, []string{"text local", "text managed"}, sweepVariant, []string{"override first", "override other", "override first over other", "override other over other"},
		"an override that is a text has no place for an engine"},
	{sweepVariant, []string{"resource first", "override first"}, sweepType, []string{"kv", "volume"},
		"the type has no engine to name"},
	{sweepVariant, []string{"resource other", "override other", "override first over other", "override other over other"}, sweepType, sweepType.but("db.sql", "queue"),
		"the type has no other engine"},
	{sweepSpare, []string{"other variant"}, sweepType, sweepType.but("db.sql", "queue"),
		"the type has no other engine for the second resource"},
	{sweepProperty, []string{"version"}, sweepType, sweepType.but("db.sql", "cache", "search"), "the key is for other types"},
	{sweepProperty, []string{"extensions"}, sweepType, sweepType.but("db.sql"), "the key is for another type"},
	{sweepProperty, []string{"retention", "max_message_bytes", "retention and max_message_bytes"}, sweepType, sweepType.but("queue"), "the key is for another type"},
	{sweepProperty, []string{"public_read", "public_read false"}, sweepType, sweepType.but("bucket"), "the key is for another type"},
	{sweepUse, []string{"twice"}, sweepType, []string{"db.sql", "cache", "kv"}, "the type has no access to name beside the id"},
	{sweepCallers, []string{"api", "none"}, sweepCaller, sweepCaller.but(notStated),
		"no other entry calls the wagon, so its language would say nothing"},
	{sweepBroken, []string{"unknown caller"}, sweepCallers, []string{"every", "every, far", "none"}, "there is no list of callers to name it in"},
	{sweepBroken, []string{"illegal variant"}, sweepVariant, sweepVariant.but(notStated), "the place of the variant is taken"},
	{sweepBroken, []string{"repeated use"}, sweepUse, []string{"none"}, "there is no item to repeat"},
	// These follow from two others: no type has both.
	{sweepVariant, []string{"resource other", "override other", "override first over other", "override other over other"}, sweepProperty, []string{"public_read", "public_read false"},
		"the key is for a bucket, which has no other engine"},
	{sweepSpare, []string{"other variant"}, sweepProperty, []string{"public_read", "public_read false"}, "the key is for a bucket, which has no other engine"},
	{sweepUse, []string{"twice"}, sweepProperty, []string{"extensions"}, "the key is for a database, which has no access to name"},
}

// sweepCase has the index of the level of each factor, or -1 while none is chosen.
type sweepCase [sweepFactors]int

func (c sweepCase) at(f factor) string {
	if c[f] < 0 {
		return ""
	}
	return sweepLevels[f].levels[c[f]]
}

// is says whether a factor has one of some levels. It has none while it is not chosen.
func (c sweepCase) is(f factor, levels ...string) bool {
	return c[f] >= 0 && slices.Contains(levels, c.at(f))
}

func (c sweepCase) String() string {
	var out []string
	for f := range sweepFactors {
		out = append(out, sweepLevels[f].name+": "+c.at(f))
	}
	return strings.Join(out, "; ")
}

// sweepHush is something that keeps what a pair of levels does from being seen: a part is
// not on the target, or a fact is not known. A pair counts as reached only in a
// definition that has no hush but those that the pair itself brings.
type sweepHush struct {
	name  string
	holds func(sweepCase) bool
}

var sweepHushes = []sweepHush{
	{"api is not on the target", func(c sweepCase) bool { return c.is(sweepEntries, "left out", "empty") }},
	{"the wagon runs in its callers", func(c sweepCase) bool { return c.is(sweepPlacement, notStated, "inproc") }},
	{"the kind has no such placement", func(c sweepCase) bool {
		return c.is(sweepPlacement, "function") && c.is(sweepKind, "compose", "passthrough")
	}},
	{"the language of the provider is not known", func(c sweepCase) bool { return c.is(sweepProvider, notStated) }},
	{"the language of a caller is not known", func(c sweepCase) bool {
		return c.is(sweepCaller, notStated) && c.is(sweepCallers, sweepCallers.but("api", "none")...)
	}},
	{"the provider is not known", func(c sweepCase) bool { return c.is(sweepBroken, "unknown provider") }},
	{"the callers are not known", func(c sweepCase) bool { return c.is(sweepBroken, "unknown caller") }},
	{"the variant is not known", func(c sweepCase) bool { return c.is(sweepBroken, "illegal variant") }},
	{"the variant cannot act", func(c sweepCase) bool {
		return c.is(sweepType, "queue", "bucket") && strings.HasSuffix(c.at(sweepDecides), "managed") && strings.HasPrefix(c.at(sweepVariant), "override")
	}},
}

// hushes returns which of them hold, as bits.
func (c sweepCase) hushes() int {
	out := 0
	for i, h := range sweepHushes {
		if h.holds(c) {
			out |= 1 << i
		}
	}
	return out
}

// sweepPair is a level of one factor and one of a later factor.
type sweepPair struct {
	f, g factor
	i, j int
}

func (p sweepPair) String() string {
	return fmt.Sprintf("%s %q with %s %q", sweepLevels[p.f].name, sweepLevels[p.f].levels[p.i], sweepLevels[p.g].name, sweepLevels[p.g].levels[p.j])
}

// alone is the case in which nothing but the pair is chosen.
func (p sweepPair) alone() sweepCase {
	c := sweepNothing()
	c[p.f], c[p.g] = p.i, p.j
	return c
}

func sweepNothing() sweepCase {
	var c sweepCase
	for f := range c {
		c[f] = -1
	}
	return c
}

// sweepBarred has the pairs that are excluded, by the exclusion.
func sweepBarred(t *testing.T) map[sweepPair]int {
	t.Helper()
	out := map[sweepPair]int{}
	for n, x := range sweepExclusions {
		for _, a := range x.these {
			for _, b := range x.those {
				p := sweepPair{x.one, x.other, slices.Index(sweepLevels[x.one].levels, a), slices.Index(sweepLevels[x.other].levels, b)}
				if p.f > p.g {
					p = sweepPair{p.g, p.f, p.j, p.i}
				}
				if p.i < 0 || p.j < 0 {
					t.Fatalf("the exclusion %q names a level that is not there", x.reason)
				}
				if _, twice := out[p]; twice {
					t.Errorf("%v is excluded twice", p)
				}
				out[p] = n
			}
		}
	}
	return out
}

// sweepPairs gives every pair of levels of two factors.
func sweepPairs(yield func(sweepPair) bool) {
	for f := range sweepFactors {
		for g := f + 1; g < sweepFactors; g++ {
			for i := range sweepLevels[f].levels {
				for j := range sweepLevels[g].levels {
					if !yield(sweepPair{f, g, i, j}) {
						return
					}
				}
			}
		}
	}
}

// reached gives the pairs that a case reaches: it has both levels, and no hush that the
// pair does not bring.
func (c sweepCase) reached(yield func(sweepPair) bool) {
	hushed := c.hushes()
	for f := range sweepFactors {
		for g := f + 1; g < sweepFactors; g++ {
			p := sweepPair{f, g, c[f], c[g]}
			if hushed&^p.alone().hushes() == 0 && !yield(p) {
				return
			}
		}
	}
}

// sweepWish is a set of levels that one definition is to have together for each of some
// kinds of targets, where the pairs alone bring it about for none.
type sweepWish struct {
	name   string
	kinds  []string
	levels map[factor]string
}

// Every row speaks in some definition that the pairs alone make. What they do not make is one
// in which none speaks.
var sweepWishes = []sweepWish{
	{"nothing to refuse", []string{"compose", "passthrough", "aws"}, map[factor]string{
		sweepEntries: notStated, sweepPlacement: "container", sweepProvider: "rust", sweepCaller: "python", sweepCallers: "every", sweepInterface: notStated,
		sweepStage: notStated, sweepType: "search", sweepDecides: "default managed", sweepVariant: notStated, sweepUse: "alone", sweepTrigger: "queue",
		sweepSingleton: "false", sweepProperty: "none", sweepSecret: "env unused", sweepBackend: "stated", sweepSpare: "none", sweepSecond: "none"}},
}

// begin is a definition that has the levels of a wish, before the others are chosen.
func (w sweepWish) begin(kind string) sweepCase {
	c := sweepNothing()
	c[sweepKind] = slices.Index(sweepLevels[sweepKind].levels, kind)
	c[sweepBroken] = 0
	for f, level := range w.levels {
		c[f] = slices.Index(sweepLevels[f].levels, level)
	}
	return c
}

// sweepMaker makes the definitions. It takes a pair that none has yet, and gives each
// other factor the level that adds most pairs.
type sweepMaker struct {
	*rand.Rand
	barred map[sweepPair]int
	left   map[sweepPair]bool
}

// fits says whether a level can stand beside those that are chosen, and brings no hush
// that is not allowed.
func (m sweepMaker) fits(c sweepCase, f factor, level, allowed int) bool {
	for g := range sweepFactors {
		if c[g] < 0 || g == f {
			continue
		}
		p := sweepPair{f, g, level, c[g]}
		if f > g {
			p = sweepPair{g, f, c[g], level}
		}
		if _, no := m.barred[p]; no {
			return false
		}
	}
	c[f] = level
	return c.hushes()&^allowed == 0
}

// sweepPlain are the factors whose first level asks for nothing. Where no level reaches
// anything more, they keep it, so that fewer things are said of one definition.
var sweepPlain = []factor{sweepStage, sweepVariant, sweepTrigger, sweepSingleton, sweepProperty, sweepSecret, sweepSpare, sweepBroken}

// filled chooses the factors that are left, and returns false where one has no level
// that fits.
func (m sweepMaker) filled(c sweepCase, allowed int) (sweepCase, bool) {
	for _, n := range m.Perm(int(sweepFactors)) {
		f := factor(n)
		if c[f] >= 0 {
			continue
		}
		levels := m.Perm(len(sweepLevels[f].levels))
		if slices.Contains(sweepPlain, f) {
			slices.Sort(levels)
		}
		best, most := -1, -1
		for _, level := range levels {
			if !m.fits(c, f, level, allowed) {
				continue
			}
			gain := 0
			for g := range sweepFactors {
				if c[g] < 0 {
					continue
				}
				p := sweepPair{f, g, level, c[g]}
				if f > g {
					p = sweepPair{g, f, c[g], level}
				}
				if m.left[p] {
					gain++
				}
			}
			if gain > most {
				best, most = level, gain
			}
		}
		if best < 0 {
			return c, false
		}
		c[f] = best
	}
	return c, true
}

// best returns the case that reaches most of what is left, of several that begin with
// some levels.
func (m sweepMaker) best(begin sweepCase, tries int) (sweepCase, bool) {
	allowed := begin.hushes()
	var best sweepCase
	most := -1
	for range tries {
		c, ok := m.filled(begin, allowed)
		if !ok {
			continue
		}
		gain := 0
		for p := range c.reached {
			if m.left[p] {
				gain++
			}
		}
		if gain > most {
			best, most = c, gain
		}
	}
	return best, most >= 0
}

// sweepCases makes the definitions: for every pair that is not excluded, and then for each
// wish.
func sweepCases(t *testing.T, seed uint64, barred map[sweepPair]int, wishes []sweepWish) []sweepCase {
	t.Helper()
	m := sweepMaker{rand.New(rand.NewPCG(seed, 2)), barred, map[sweepPair]bool{}}
	var order []sweepPair
	for p := range sweepPairs {
		if _, no := barred[p]; !no {
			m.left[p] = true
			order = append(order, p)
		}
	}
	m.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	var out []sweepCase
	add := func(c sweepCase) {
		out = append(out, c)
		for p := range c.reached {
			delete(m.left, p)
		}
	}
	for _, p := range order {
		if !m.left[p] {
			continue
		}
		c, ok := m.best(p.alone(), 20)
		if !ok {
			t.Fatalf("no definition has %v", p)
		}
		add(c)
	}
	for _, w := range wishes {
		for _, kind := range w.kinds {
			c, ok := m.best(w.begin(kind), 20)
			if !ok {
				t.Fatalf("no definition is as wished: %s on %s", w.name, kind)
			}
			if !slices.Contains(out, c) {
				add(c)
			}
		}
	}
	return out
}

// sweepWitness looks for a definition that has a pair, without what makes the others: it
// walks over the factors in their order, and goes back where none of the levels fits.
func sweepWitness(barred map[sweepPair]int, p sweepPair) bool {
	allowed := p.alone().hushes()
	var walk func(c sweepCase, f factor) bool
	walk = func(c sweepCase, f factor) bool {
		if f == sweepFactors {
			return true
		}
		levels := []int{c[f]}
		if c[f] < 0 {
			levels = levels[:0]
			for i := range sweepLevels[f].levels {
				levels = append(levels, i)
			}
		}
		for _, i := range levels {
			next := c
			next[f] = i
			fits := next.hushes()&^allowed == 0
			for q := range barred {
				fits = fits && !(next[q.f] == q.i && next[q.g] == q.j)
			}
			if fits && walk(next, f+1) {
				return true
			}
		}
		return false
	}
	return walk(p.alone(), 0)
}

// The engines of a type that has two, and the accesses that a type has for
// "twice". A queue that is named alone lets an entry send, and not receive, so the two of it
// are not alike.
var (
	sweepEngines  = map[string][2]string{"db.sql": {"postgres", "mysql"}, "queue": {"redis-streams", "rabbitmq"}, "bucket": {"minio"}, "cache": {"redis"}, "search": {"opensearch"}}
	sweepAccesses = map[string][]string{"queue": {"producer", "consumer"}, "bucket": {"read-write"}, "search": {"read-write"}, "volume": {"mount"}}
)

// stated returns a text unless a factor leaves the key out.
func (c sweepCase) stated(f factor, text string) string {
	if c.is(f, notStated, "none") {
		return ""
	}
	return text
}

// onResource and inOverride return the engine that each of the two places names.
func (c sweepCase) onResource() string {
	engines := sweepEngines[c.at(sweepType)]
	switch c.at(sweepVariant) {
	case "resource first":
		return engines[0]
	case "resource other", "override first over other", "override other over other":
		return engines[1]
	}
	if c.is(sweepBroken, "illegal variant") {
		if c.is(sweepType, "db.sql") {
			return "minio"
		}
		return "postgres"
	}
	return ""
}

func (c sweepCase) inOverride() string {
	engines := sweepEngines[c.at(sweepType)]
	switch c.at(sweepVariant) {
	case "override first", "override first over other":
		return engines[0]
	case "override other", "override other over other":
		return engines[1]
	}
	return ""
}

// composition writes how a resource is provided where one of some levels decides it.
func (c sweepCase) composition(by string) string {
	switch c.at(sweepDecides) {
	case by + " local":
		return "oss-local"
	case by + " managed":
		return "cloud-managed"
	}
	return ""
}

func (c sweepCase) hasFar() bool { return !c.is(sweepCallers, "every") }

// across says whether the wagon has a caller with other code.
func (c sweepCase) across() bool { return c.is(sweepCallers, "every, far", "far", "twin, far") }

func (c sweepCase) text() string {
	list := func(items ...string) string {
		items = slices.DeleteFunc(items, func(s string) bool { return s == "" })
		if len(items) == 0 {
			return ""
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	kind, queue := c.at(sweepType), "main"
	if kind != "queue" {
		queue = "jobs"
	}

	uses := map[string][]string{
		"none": nil, "alone": {"main"}, "twice": {"main"},
	}[c.at(sweepUse)]
	if c.is(sweepUse, "twice") {
		for _, access := range sweepAccesses[kind] {
			uses = append(uses, "{resource: main, access: "+access+"}")
		}
	}
	if !c.is(sweepUse, "none", "alone", "twice") {
		uses = []string{"{resource: main, access: " + c.at(sweepUse) + "}"}
	}
	if c.is(sweepBroken, "repeated use") {
		uses = append(uses, uses[len(uses)-1])
	}
	secret, both := "", ""
	if c.is(sweepSecret, "env used", "env used by two", "store used") {
		secret = "token"
	}
	if c.is(sweepSecret, "env used by two") {
		both = "token"
	}
	trigger := map[string]string{
		"http": "{http: {}}", "queue": "{queue: {from: " + queue + "}}", "queue of 1": "{queue: {from: " + queue + ", batch: 1}}",
		"queue of 10": "{queue: {from: " + queue + ", batch: 10}}", "cron": "{cron: {schedule: '0 9 * * 1', path: /daily}}",
	}[c.at(sweepTrigger)]
	spare := ""
	if !c.is(sweepSpare, "none") {
		spare = "spare"
	}
	entries := members(
		"api", members("path", "api", "language", c.stated(sweepProvider, c.at(sweepProvider)), "singleton", c.stated(sweepSingleton, c.at(sweepSingleton)),
			"triggers", list(trigger), "uses", list(append(uses, spare, secret)...)),
		"twin", members("path", "./api", "language", c.stated(sweepCaller, c.at(sweepCaller)), "uses", list(both)))
	if c.hasFar() {
		entries = strings.TrimSuffix(entries, "}") + ", far: " + members("path", "far", "language", c.stated(sweepCaller, c.at(sweepCaller))) + "}"
	}

	properties := map[string]string{"version": `version: "16"`, "extensions": "extensions: [vector]", "retention": "retention: 4d", "max_message_bytes": "max_message_bytes: 1024",
		"retention and max_message_bytes": "retention: 4d, max_message_bytes: 1024", "public_read": "public_read: true", "public_read false": "public_read: false"}
	property := properties[c.at(sweepProperty)]
	if property != "" {
		property = ", " + property
	}
	size := ""
	if kind == "volume" {
		size = "1"
	}
	first := c.sweepTargets()[0]
	resources := []string{"main", strings.TrimSuffix(members("type", kind, "size_gib", size, "composition", c.composition("resource"), "variant", c.onResource()), "}") + property + "}"}
	if spare != "" {
		resources = append(resources, "spare", members("type", kind, "size_gib", size, "composition", first.spare.composition, "variant", first.spare.variant))
	}
	if queue == "jobs" && c.is(sweepTrigger, "queue", "queue of 1", "queue of 10") {
		resources = append(resources, "jobs", "{type: queue, composition: cloud-managed}")
	}
	if c.is(sweepKind, "passthrough") {
		// Credentials are passed only where something is managed.
		resources = append(resources, "ground", "{type: cache, composition: cloud-managed}")
	}
	secrets := map[string]string{"env": "{}", "store": "{from: store, id: shop/token}"}[strings.Split(c.at(sweepSecret), " ")[0]]

	provider := "api"
	if c.is(sweepBroken, "unknown provider") {
		provider = "ghost"
	}
	callers := ""
	if !strings.HasPrefix(c.at(sweepCallers), "every") {
		callers = "[" + strings.TrimPrefix(c.at(sweepCallers), "none") + "]"
	}
	if c.is(sweepBroken, "unknown caller") {
		callers = strings.TrimSuffix(callers, "]") + ", ghost]"
	}
	wagon := members("provider", provider, "callers", callers, "interface", c.stated(sweepInterface, "billing.json"), "function_stage", c.stated(sweepStage, "function"))

	runtime := func(t sweepTarget) string {
		if t.kind == "aws" {
			return "aws"
		}
		return "docker-compose"
	}
	const backend, region = "{bucket: state, lock_table: locks}", "eu-west-1"
	entryMap := ""
	switch c.at(sweepEntries) {
	case "empty":
		entryMap = "{}"
	case "container", "external", "left out":
		api, far := c.at(sweepEntries), ""
		if api == "left out" {
			api = ""
		}
		if c.hasFar() {
			far = "container"
		}
		entryMap = members("api", api, "twin", "container", "far", far)
	}
	override := c.composition("text")
	if mode, variant := c.composition("object"), c.inOverride(); mode+variant != "" {
		override = members("mode", mode, "variant", variant)
	}
	if override != "" {
		override = "{main: " + override + "}"
	}
	placement := c.stated(sweepPlacement, "{Billing: "+c.at(sweepPlacement)+"}")
	passes, where := "", region
	if first.kind == "passthrough" {
		passes = "true"
	}
	if c.is(sweepBroken, "no region") {
		where = ""
	}
	targets := []string{"one", members("runtime", runtime(first), "region", where, "creds_passthrough", passes, "backend", c.stated(sweepBackend, backend),
		"default_composition", c.composition("default"), "entries", entryMap, "seams", placement, "composition", override)}
	if all := c.sweepTargets(); len(all) > 1 {
		second := all[1]
		managed, apart := "", ""
		if second.kind == "aws" {
			managed = "cloud-managed"
		}
		if second.placement != notStated {
			apart = "{Billing: " + second.placement + "}"
		}
		targets = append(targets, "two", members("runtime", runtime(second), "region", region, "backend", backend, "default_composition", managed, "seams", apart))
	}
	out := head + "entries: " + entries + "\nresources: " + members(resources...) + "\n"
	if secrets != "" {
		out += "secrets: {token: " + secrets + "}\n"
	}
	return out + "seams: {Billing: " + wagon + "}\ntargets: " + members(targets...) + "\n"
}

// sweepResource is how a resource is provided on a target: with its engine, which is empty
// for a type that has none.
type sweepResource struct{ composition, variant string }

// selector tells the engine that a process is told. A managed one has no local engine.
func (r sweepResource) selector() string {
	if r.composition == "cloud-managed" {
		return "managed"
	}
	return r.variant
}

// sweepTarget is a target as the levels give it.
type sweepTarget struct {
	id, kind, entries, placement string
	backend                      bool
	main, spare                  sweepResource
}

// sweepTargets returns the targets of a definition. The second one has nothing of its own to
// refuse but what the definition brings: every entry is there, and the wagon runs in its
// callers wherever it can.
func (c sweepCase) sweepTargets() []sweepTarget {
	engines := sweepEngines[c.at(sweepType)]
	first := func(all ...string) string {
		for _, one := range all {
			if one != "" {
				return one
			}
		}
		return ""
	}
	one := sweepTarget{id: "one", kind: c.at(sweepKind), entries: c.at(sweepEntries), placement: c.at(sweepPlacement), backend: c.is(sweepBackend, "stated")}
	one.main = sweepResource{
		first(c.composition("text"), c.composition("object"), c.composition("resource"), c.composition("default"), "oss-local"),
		first(c.inOverride(), c.onResource(), engines[0]),
	}
	one.spare = one.main
	if c.is(sweepBroken, "illegal variant") {
		one.spare.variant = engines[0]
	}
	switch c.at(sweepSpare) {
	case "other variant":
		one.spare.variant = engines[0]
		if one.main.variant == engines[0] {
			one.spare.variant = engines[1]
		}
	case "other mode":
		one.spare.composition = "oss-local"
		if one.main.composition == "oss-local" {
			one.spare.composition = "cloud-managed"
		}
	}
	if c.is(sweepSecond, "none") {
		return []sweepTarget{one}
	}
	two := sweepTarget{id: "two", kind: "compose", entries: notStated, placement: notStated, backend: true}
	if c.is(sweepKind, "aws") == c.is(sweepSecond, "same kind") {
		two.kind = "aws"
	}
	if c.across() && !c.is(sweepBroken, "unknown provider", "unknown caller") {
		two.placement = "container"
	}
	byDefault := "oss-local"
	if two.kind == "aws" {
		byDefault = "cloud-managed"
	}
	two.main = sweepResource{first(c.composition("resource"), byDefault), first(c.onResource(), engines[0])}
	two.spare = one.spare // it states both itself
	return []sweepTarget{one, two}
}

// sweepOnce is what one look at a definition gives, as bytes.
func sweepOnce(t *testing.T, r Result) string {
	t.Helper()
	return string(asJSON(t, r.built)) + r.Diagnostics.Text() + strings.Join(told(r.Findings), "\n")
}

// floorOfRules is how many codes of the rules are to be found.
const floorOfRules = 9

// usable says whether a caller is given the result of every target.
func (c sweepCase) usable(r Result) bool {
	return !slices.ContainsFunc(c.sweepTargets(), func(t sweepTarget) bool {
		_, ok := r.Resolved(t.id)
		return !ok
	})
}

// How many pairs of levels there are. A change of the factors or of what is excluded changes
// them, and is to be seen.
const (
	pairsFeasible = 5678
	pairsExcluded = 117
)

// TestFollowedSweep goes over planned definitions. They hold every pair of levels that can
// stand together, each is accepted by the schema, and a second look at one gives the same
// bytes. Each fix that is offered is made once.
func TestFollowedSweep(t *testing.T) {
	barred := sweepBarred(t)

	// The pairs are counted from the tables alone, and each is shown to be possible by a
	// search of its own.
	total := 0
	for f := range sweepFactors {
		for g := f + 1; g < sweepFactors; g++ {
			total += len(sweepLevels[f].levels) * len(sweepLevels[g].levels)
		}
	}
	feasible := map[sweepPair]bool{}
	for p := range sweepPairs {
		if _, no := barred[p]; no {
			continue
		}
		if !sweepWitness(barred, p) {
			t.Errorf("%v is not excluded, and no definition can have it", p)
			continue
		}
		feasible[p] = true
	}
	if len(feasible) != pairsFeasible || len(barred) != pairsExcluded {
		t.Errorf("%d pairs are possible and %d are excluded, and not %d and %d", len(feasible), len(barred), pairsFeasible, pairsExcluded)
	}
	if len(feasible) != total-len(barred) {
		t.Errorf("%d pairs are possible, and %d of %d are not excluded", len(feasible), total-len(barred), total)
	}

	sweepRun(t, feasible, total, barred, sweepCases(t, 1, barred, sweepWishes))
}

func sweepRun(t *testing.T, feasible map[sweepPair]bool, total int, barred map[sweepPair]int, cases []sweepCase) {
	reached := map[sweepPair]bool{}
	for _, c := range cases {
		for p := range c.reached {
			reached[p] = true
		}
	}
	for p := range sweepPairs {
		if feasible[p] && !reached[p] {
			t.Errorf("no definition has %v", p)
		}
		if reached[p] && !feasible[p] {
			t.Errorf("a definition has %v, which is excluded", p)
		}
	}

	var mu sync.Mutex
	var wait sync.WaitGroup
	var leads leadsSeen
	targets, built, made, later, failed := 0, 0, 0, 0, map[string]bool{}
	rows, clean := map[string]int{}, map[string]int{}
	codes, fixed := map[string]int{}, map[string]int{}
	texts := map[string]bool{}
	one := func(n int, c sweepCase) {
		text := c.text()
		defer func() {
			if fault := recover(); fault != nil {
				t.Errorf("definition %d panics: %v\n%s", n, fault, text)
			}
		}()
		got, found := load.Definition("caravan.yaml", []byte(text))
		if got.Definition == nil || len(found) > 0 {
			t.Errorf("the structure of definition %d has findings: %s\n%s", n, found.Text(), text)
			return
		}
		in := Inputs{Compose: composeFor(got.Definition)}
		r := Check(got.Definition, in, EveryTarget())
		if sweepOnce(t, r) != sweepOnce(t, Check(loaded(t, text), in, EveryTarget())) {
			t.Errorf("definition %d gives other bytes the second time\n%s", n, text)
		}
		mu.Lock()
		texts[text] = true
		targets += len(got.Definition.Targets)
		built += len(r.built)
		for _, f := range r.Findings {
			codes[f.Code.String()]++
		}
		for row := range refusedRows(c, r.Findings) {
			rows[row]++
		}
		if c.usable(r) {
			clean[c.at(sweepKind)]++
		}
		mu.Unlock()
		from := startOf(t, text, in)
		followAll(t, from, anyFix, &leads, func(f Finding, one Fix, err error) {
			steps := 0
			if err == nil {
				steps, err = from.chained(t, f, one)
			}
			mu.Lock()
			defer mu.Unlock()
			made++
			later += steps
			fixed[f.Code.String()]++
			if err != nil && !failed[f.Code.String()+codeIn(err.Error())] {
				failed[f.Code.String()+codeIn(err.Error())] = true
				t.Errorf("definition %d: %s\nthe fix %+v: %v\n%s", n, f.Diagnostic.Text(), one.Edits, err, text)
			}
		})
	}
	const shards = 4
	for shard := range shards {
		wait.Go(func() {
			for n := shard; n < len(cases); n += shards {
				one(n, cases[n])
			}
		})
	}
	wait.Wait()
	if len(texts) != len(cases) {
		t.Errorf("%d definitions have %d texts", len(cases), len(texts))
	}

	t.Logf("%d definitions; %d pairs, %d excluded by %d rules, %d feasible, %d reached", len(cases), total, len(barred), len(sweepExclusions), len(feasible), len(reached))
	t.Logf("%d targets, %d with a built result; definitions with every target usable: %v", targets, built, clean)
	t.Logf("findings by code: %v", codes)
	t.Logf("%d fixes made, and %d of what they led to, by code: %v", made, later, fixed)
	for _, kind := range sweepLevels[sweepKind].levels {
		if clean[kind] == 0 {
			t.Errorf("no definition for %s has only targets that can be used", kind)
		}
	}
	rules := slices.DeleteFunc(sortedKeys(codes), isRefusal)
	if len(rules) < floorOfRules {
		t.Errorf("only %d rules are broken, and not %d: %v", len(rules), floorOfRules, rules)
	}
	t.Logf("definitions in which each row speaks: %v", rows)
	for _, row := range sweepRows() {
		if rows[row] == 0 {
			t.Errorf("no definition is refused by: %s", row)
		}
		delete(rows, row)
	}
	if len(rows) > 0 {
		t.Errorf("refused by what is no row: %v", rows)
	}
}
