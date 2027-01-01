package fate

import (
	"slices"
	"strings"
)

// The hint of a finding is made here, from its row and from what was decided of it.

const dependence = "what to do here depends on "

func dependsOn(what string) string {
	return dependence + what + ", which is reported as well: settle that first, and check the definition again"
}

// ofKind has the words of the reasons that are the same each time.
var ofKind = map[reasonKind]string{
	intoNothing:  "what this would write into holds nothing: settle that first",
	severalKeys:  dependsOn("a trigger with several keys"),
	writtenTwice: "another finding asks for something else at the same place: decide what it is to hold",
	goesAway:     "another finding removes the part that this is in: settle that first",
	needsTurn:    dependence + "another change at this place, which is reported as well: make that one first, and check the definition again",
	turnIsHeld:   dependence + "another change at this place, which is reported as well and has something to settle itself: settle that first, and check the definition again",
	namesLost:    "another finding removes what this would name: settle that first",
	idNotTaken:   "this names something by an id that the format does not take: correct the id first, and check the definition again",
	notTaken:     "what the old format read does not have the form that the format takes: decide what is to stand there",
	runAwaits:    dependsOn(fromOfATrigger),
}

var ofSection = map[string]string{"resources": "resource", "targets": "target", "seams": "wagon"}

func (f *file) sayReason(why reason, l limits) string {
	switch why.kind {
	case restsOn:
		var keys []string
		for _, d := range why.on {
			keys = append(keys, quote(d.key)+" of the "+ofSection[d.section])
		}
		return dependsOn(join(keys, "and"))
	case nameHeld:
		if why.of == ofWords {
			if names := f.sayNames(why.names, l); names != "" {
				return "with its old name back, " + names
			}
			return ""
		}
		return f.sayNames(why.names, l)
	case placesTwice:
		t := f.tellTwice(why.twice, l)
		return t.told(t.wanting) + t.rule() + t.asking(whoReadsIt)
	case runsTwice:
		return f.sayTwice(why.twice, l)
	}
	return ofKind[why.kind]
}

// say returns the hint of a hit: why offers are not there, what the row says of those that
// are, and last what is known of the file as it is. The row is asked again for its phrases,
// so that no words are kept, or made, for a finding that is not shown.
func (f *file) say(h hit, v verdict, l limits) (hint string) {
	if v.ruleOnly {
		return withReason(h.row.rule)
	}
	f.work.uncounted(func() { hint = f.tellAll(h, v, l) })
	return hint
}

func (f *file) tellAll(h hit, v verdict, l limits) string {
	a := h.row.advise(f, h)
	before, after := a.before.String(), a.after.String()
	var told []string
	for _, why := range v.reasons {
		if words := f.sayReason(why, l); words != "" && !slices.Contains(told, words) {
			told = append(told, words)
		}
	}
	var offers []string
	for _, number := range v.left {
		words := a.offers[number].words.String()
		if to, there := v.amended[number]; there {
			words += ", and with it " + wholeOf(to.whole) + ", in which nothing else is left"
		}
		offers = append(offers, words)
	}
	if v.open.one || v.open.two {
		after += a.open.String()
	}
	switch {
	case v.wordsHeld:
		after = ""
	case len(v.reasons) > 0 && len(offers) == 0:
		before, after = h.row.rule, "" // the rule of the format says the rest
	}
	return strings.Join(append(told, before+strings.Join(offers, ", or ")+after+f.sayNotice(a.notice, v.existing, l)), "; ")
}

func (f *file) sayNotice(n *notice, found []overlap, l limits) string {
	switch {
	case n == nil:
		return ""
	case len(found) == 0:
		return n.otherwise.String()
	}
	return n.found.String() + f.sayTwice(found, l) + n.end.String()
}

func wholeOf(pointer string) string {
	if strings.HasPrefix(pointer, "/targets/") {
		return "all that the target states for the resource"
	}
	return "the trigger"
}
