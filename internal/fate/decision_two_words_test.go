package fate

import (
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// A bucket has its key only where Caravan runs the engine for it. That a target or the bucket says
// "by-id" is taken out of a file, and of these words the first that is there decides: what the target
// states for the bucket, what the bucket states, and the default of the target. So a bucket with two of
// them has its key only once both are gone, and neither of the two changes gives it alone.
//
// The files here have one target.

// decWordRow is the row that finds a word.
func decWordRow(pointer string) string {
	switch {
	case strings.HasPrefix(pointer, "/resources/"):
		return "resource-by-id"
	case strings.HasSuffix(pointer, "/default_composition"):
		return "default-by-id"
	}
	return "override-by-id"
}

// decWordsOf are the places where a file says "by-id".
func decWordsOf(tree any) (out []string) {
	root := mapOf(tree)
	for id, r := range mapOf(root["resources"]) {
		if textOf(mapOf(r)["composition"]) == "by-id" {
			out = append(out, "/resources/"+id+"/composition")
		}
	}
	for target, one := range mapOf(root["targets"]) {
		if textOf(mapOf(one)["default_composition"]) == "by-id" {
			out = append(out, "/targets/"+target+"/default_composition")
		}
		for id, word := range mapOf(mapOf(one)["composition"]) {
			if textOf(word) == "by-id" {
				out = append(out, "/targets/"+target+"/composition/"+id)
			}
		}
	}
	slices.Sort(out)
	return out
}

// decWordsFor are the words about a resource in the order in which they decide, each with its place.
func decWordsFor(tree any, id string) (out [][2]string) {
	root := mapOf(tree)
	add := func(pointer string, word any) {
		if word != nil {
			out = append(out, [2]string{pointer, textOf(word)})
		}
	}
	for target, one := range mapOf(root["targets"]) {
		add("/targets/"+target+"/composition/"+id, mapOf(mapOf(one)["composition"])[id])
		add("/resources/"+id+"/composition", mapOf(mapOf(root["resources"])[id])["composition"])
		add("/targets/"+target+"/default_composition", mapOf(one)["default_composition"])
	}
	return out
}

// decOrigins says who gives what in a tree, without the names that a resource has not where it is.
func decOrigins(t testing.TB, tree any) map[string]map[string][]origin {
	t.Helper()
	out := originsOf(t, tree)
	root := mapOf(tree)
	of := map[origin]bool{}
	for id, r := range mapOf(root["resources"]) {
		words := decWordsFor(tree, id)
		if len(words) == 0 || words[0][1] == "oss-local" {
			continue
		}
		if len(mapOf(root["targets"])) != 1 {
			t.Fatal("a file with such words has one target here")
		}
		for _, n := range (naming.Resource{ID: id, Type: textOf(mapOf(r)["type"])}).Names() {
			of[origin{"resources", id, n.Detail}] = len(n.Engines) > 0
		}
	}
	for _, names := range out {
		for setting, from := range names {
			if names[setting] = slices.DeleteFunc(from, func(o origin) bool { return of[o] }); len(names[setting]) == 0 {
				delete(names, setting)
			}
		}
	}
	return out
}

// withoutWords is the file with all of the words gone.
func (h *handFile) withoutWords() any {
	var edits []edit.Edit
	for _, pointer := range decWordsOf(h.tree) {
		edits = append(edits, remove(pointer))
	}
	if len(edits) == 0 {
		return h.tree
	}
	tree, fault := edit.Apply(h.tree, edits...)
	if fault != nil {
		h.t.Fatal(*fault)
	}
	return tree
}

// wordsOver are the changes that have to be made, all of them, for a resource to be Caravan's own. It
// is not so where a word comes to decide that stays and says otherwise.
func (h *handFile) wordsOver(id string) (all handSet, can bool) {
	for _, word := range decWordsFor(h.tree, id) {
		if word[1] != "by-id" {
			return all, word[1] == "oss-local"
		}
		all |= 1 << h.numberOf(word[0])
	}
	return all, true
}

// decWordsFile makes a file in which buckets with such words and secrets have a few names among them.
func decWordsFile(r *rand.Rand) string {
	names := []string{"P", "Q", "R", "S", "T"}[:3+r.Intn(3)]
	name := func() string { return names[r.Intn(len(names))] }
	buckets, secrets := []string{"f", "g", "h"}[:1+r.Intn(3)], []string{"a", "b", "c", "d", "e"}[:2+r.Intn(4)]
	word := func() string {
		return []string{"by-id", "by-id", "by-id", "by-id", "oss-local", "cloud-managed"}[r.Intn(6)]
	}
	var b strings.Builder
	b.WriteString("name: s\nentries:\n")
	entries := []string{"api", "cron", "web"}[:1+r.Intn(3)]
	for i, entry := range entries {
		var uses []string
		for _, id := range slices.Concat(buckets, secrets) {
			if r.Intn(100) < 65 {
				uses = append(uses, id)
			}
		}
		fmt.Fprintf(&b, "  %s: {path: p%d, uses: [%s]}\n", entry, i, strings.Join(uses, ", "))
	}
	b.WriteString("secrets:\n")
	for _, id := range secrets {
		fmt.Fprintf(&b, "  %s: {from: env, name: %s", id, name())
		if r.Intn(5) > 0 {
			fmt.Fprintf(&b, ", path: %s", name())
		}
		b.WriteString("}\n")
	}
	b.WriteString("resources:\n")
	var over []string
	for _, id := range buckets {
		fmt.Fprintf(&b, "  %s: {type: bucket, settings: {bucket: %s_B, endpoint: %s_E, region: %s_R, access_key_id: %s, secret_access_key: %s_S}", id, id, id, id, name(), id)
		if r.Intn(4) == 0 {
			fmt.Fprintf(&b, ", composition: %s", word())
		}
		b.WriteString("}\n")
		if r.Intn(2) == 0 {
			over = append(over, id+": "+word())
		}
	}
	if r.Intn(3) == 0 {
		fmt.Fprintf(&b, "seams: {W: {impl: x, path: p0, uses: [%s]}}\n", strings.Join(slices.Compact([]string{buckets[0], secrets[0], secrets[len(secrets)-1]}), ", "))
	}
	tail := strings.TrimSuffix(placedAlike(entries), "}}\n")
	if r.Intn(5) > 0 {
		tail += ", default_composition: by-id"
	}
	if len(over) > 0 {
		tail += ", composition: {" + strings.Join(over, ", ") + "}"
	}
	return b.String() + tail + "}}\n"
}

// decUnsafe says what comes of the changes that are offered, any of them together: a name that an entry
// has from two, one of which did not give it before.
func (h *handFile) decUnsafe() (wrong string, sets int) {
	offered := handSet(0)
	for i := range h.changes {
		if h.shows(h.found, i) {
			offered |= 1 << i
		}
	}
	before := h.counted(0)
	for x := offered; x != 0; x = (x - 1) & offered {
		sets++
		for entry, names := range h.counted(x) {
			for setting, from := range names {
				if len(from) > 1 && slices.ContainsFunc(from, func(o origin) bool { return !slices.Contains(before[entry][setting], o) }) {
					wrong = fmt.Sprintf("after %q the entry %q has %s from %v", h.said(x), entry, setting, from)
				}
			}
		}
	}
	return wrong, sets
}

// decOffered are the words of a file whose removal is offered.
func (h *handFile) decOffered(s step) (out []string) {
	for i, c := range h.changes {
		if h.isWord(i) && h.shows(s, i) {
			out = append(out, c.finding)
		}
	}
	slices.Sort(out)
	return out
}

// decInReverse is the same file with all that it declares, and each list in it, the other way round.
func decInReverse(text string) string {
	var out, under []string
	flush := func() {
		slices.Reverse(under)
		out, under = append(out, under...), nil
	}
	list := regexp.MustCompile(`(uses: \[|composition: \{)([^\]}]*)`)
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		line = list.ReplaceAllStringFunc(line, func(one string) string {
			at := strings.IndexAny(one, "[{") + 1
			all := strings.Split(one[at:], ", ")
			slices.Reverse(all)
			return one[:at] + strings.Join(all, ", ")
		})
		if strings.HasPrefix(line, "  ") {
			under = append(under, line)
			continue
		}
		flush()
		out = append(out, line)
	}
	flush()
	return strings.Join(out, "\n") + "\n"
}

// decOnCondition is how a sentence says that more than the offered edit has to come true for what it tells,
// or for which resources it is so.
var decOnCondition = regexp.MustCompile(`\b(if|unless|where|when|once|until|may|can|check|each resource that)\b`)

// decClaimsWrong says what the hint of a removal states of its effect that this edit alone does not have.
func (h *handFile) decClaimsWrong(change int, hint string) string {
	alone, over := false, false
	at := h.changes[change].finding[strings.LastIndex(h.changes[change].finding, " ")+1:]
	for id := range mapOf(mapOf(h.tree)["resources"]) {
		words := decWordsFor(h.tree, id)
		if of, can := h.wordsOver(id); can && of == 1<<change {
			alone = true
		}
		if len(words) > 0 && words[0][0] != at && slices.ContainsFunc(words, func(w [2]string) bool { return w[0] == at }) {
			over = true
		}
	}
	for _, sentence := range strings.Split(hint, "; ") {
		switch {
		case decOnCondition.MatchString(sentence):
		case strings.Contains(sentence, "Caravan provides") && !alone:
			return "that Caravan provides the resource is said, and it does not after this edit"
		case strings.Contains(sentence, "default of the target then applies") && over:
			return "that the default applies is said, and another word decides before it"
		}
	}
	return ""
}

// TestDecisionOfTwoWords holds such files to the editor and the count.
func TestDecisionOfTwoWords(t *testing.T) {
	r, h, accepted := rand.New(rand.NewSource(113)), newHeldOutcomes(), 0
	twice, needed, sets := 0, 0, 0
	var effects, order, claims wrongs
	for range filesOfDecisions / 2 {
		text := decWordsFile(r)
		if formerPlan(text) == nil {
			continue
		}
		accepted++
		hand := h.look(t, r, text, func(*handFile) string { return "words" })
		wrong, tried := hand.decUnsafe()
		if sets += tried; wrong != "" {
			effects.add(text+"# "+wrong, "changes that are offered give a name twice")
		}
		offered, back := hand.decOffered(hand.found), decInReverse(text)
		if now := hand.decOffered(checked(t, back)); !slices.Equal(offered, now) {
			order.add(fmt.Sprintf("%s\n# offered %q, and the other way round %q", text, offered, now), "the order of declaration decides which removal is offered")
		}
		for i, c := range hand.changes {
			if !hand.isWord(i) {
				continue
			}
			hint := told(t, hand.found, c.finding).hint()
			if wrong := hand.decClaimsWrong(i, hint); wrong != "" {
				claims.add(fmt.Sprintf("%s\n# %s: %s", text, c.finding, hint), "%s", wrong)
			}
		}
		for i := range hand.changes {
			if as, via := hand.stands(i); as != needsTogether || via {
				continue
			}
			o := hand.outcome(i)
			if o.end == endsUnsettled {
				continue
			}
			if o.beside != nil && slices.ContainsFunc(hand.all, func(d delivered) bool {
				return d.nameIn == o.beside.nameIn && d.source == o.beside.taker && d.names.has(o.beside.change) && d.names&o.group != 0
			}) {
				twice++
			}
			for _, d := range hand.all {
				if d.names&^o.group != 0 && !d.holds(o.group) && strings.HasPrefix(d.source.section, "resources") {
					needed++
					break
				}
			}
		}
	}
	h.report(t)
	t.Run("what is offered gives no name twice", effects.report)
	t.Run("the order of declaration does not decide", order.report)
	t.Run("a removal states no effect that it does not have", claims.report)
	t.Logf("%d sets of what is offered are made; where another word of several is held than the count has: %v", sets, h.held)
	t.Logf("the old parser accepts %d of %d files; beside %d groups is a pair that needs one of the group as well; %d have a key that they do not give", accepted, filesOfDecisions/2, twice, needed)
	if filesOfDecisions > 1000 && (twice == 0 || needed == 0 || h.way("words").nothingLeft == 0) {
		t.Error("too few to show anything")
	}
}

func (h *handFile) isWord(change int) bool {
	return strings.Contains(h.changes[change].finding, "-by-id ")
}

// lastWord is the one of some words that decides last, a default before all others.
func (h *handFile) lastWord(words handSet) int {
	last := -1
	for i := range h.changes {
		if !words.has(i) || !h.isWord(i) {
			continue
		}
		rank := func(c int) int {
			return slices.Index([]string{"override-by-id", "resource-by-id", "default-by-id"}, strings.Fields(h.changes[c].finding)[0])
		}
		if last < 0 || rank(i) > rank(last) {
			last = i
		}
	}
	return last
}

// words are those of some changes that take out a word, in the order in which the words decide.
func (f *decFile) words(of []int) (out []int) {
	for _, row := range []string{"override-by-id", "resource-by-id", "default-by-id"} {
		for _, c := range of {
			if last := f.changes[c][strings.LastIndex(f.changes[c], "/"):]; strings.Contains(f.changes[c], "composition") && last != "/path" && last != "/uses" && decWordRow(f.changes[c]) == row {
				out = append(out, c)
			}
		}
	}
	return out
}

const decTheDefault = "/targets/dev/default_composition"

// decKeyOf is a bucket whose key has a name of its own, and all other details too.
func decKeyOf(id, key string) string {
	return fmt.Sprintf("  %s: {type: bucket, settings: {bucket: %[1]s_B, endpoint: %[1]s_E, region: %[1]s_R, access_key_id: %s, secret_access_key: %[1]s_S}}\n", id, key)
}

// decTwoWords is a file with one entry and one target, which has a default and says something of some resources.
func decTwoWords(uses, secrets, resources, byDefault, of string) string {
	text := "name: s\nentries: {api: {path: a, uses: [" + uses + "]}}\nsecrets:\n" + secrets + "resources:\n" + resources +
		"targets: {dev: {runtime: docker-compose, entries: {api: container}, default_composition: " + byDefault
	if of != "" {
		text += ", composition: {" + of + "}"
	}
	return text + "}}\n"
}

// TestDecisionRemovalAlone: of two removals neither has the effect that both have, and none says so. A
// default that is taken out from over two resources tells of both.
func TestDecisionRemovalAlone(t *testing.T) {
	resource := strings.Replace(decKeyOf("f", "Q"), "}}", "}, composition: by-id}", 1)
	text := "name: s\nentries: {api: {path: a, uses: [f, b]}}\nsecrets:\n  b: {from: env, name: R, path: Q}\nresources:\n" + resource +
		"targets: {dev: {runtime: docker-compose, entries: {api: container}, composition: {f: by-id}}}\n"
	s := checked(t, text)
	hand := changesByHand(t, s)
	for i, c := range hand.changes {
		if !hand.isWord(i) || !hand.shows(s, i) {
			continue
		}
		hint := told(t, s, c.finding).hint()
		if len(hand.counted(1 << i)["api"]["Q"]) > 0 {
			t.Fatal("the file is not one where it takes both")
		}
		if wrong := hand.decClaimsWrong(i, hint); wrong != "" {
			t.Errorf("%s: %s: %s", c.finding, wrong, hint)
		}
	}
	for _, uses := range []string{"f, g, p, q", "g, f, q, p"} {
		text := decTwoWords(uses, "  p: {from: env, name: P}\n  q: {from: env, name: Q}\n", decKeyOf("f", "P")+decKeyOf("g", "Q"), "by-id", "")
		hint := told(t, checked(t, text), decTheDefaultFinding).hint()
		f, g := decHasAll(hint, `the resource "f"`, `the secret "p"`), decHasAll(hint, `the resource "g"`, `the secret "q"`)
		if !(f && g) && !((f || g) && strings.Contains(hint, moreNames)) {
			t.Errorf("uses [%s], not both conflicts are told: %s", uses, hint)
		}
	}
}

const decTheDefaultFinding = "default-by-id not-carried /targets/dev/default_composition"

// decHasAll says whether a text has all of some words, in whatever order.
func decHasAll(text string, words ...string) bool {
	return !slices.ContainsFunc(words, func(one string) bool { return !strings.Contains(text, one) })
}
