package fate

import "slices"

// What was decided of the setting names is told here. How many names, sources and entries a
// hint lists is chosen here as well, and nothing that was decided rests on it.

// limits are how much a hint tells.
type limits struct {
	groups int // the names, each with what gives it
	listed int // the entries that share one, and the sources of it
}

var shown = limits{groups: mostTold, listed: maxListed}

// telling is what a hint tells of several names.
type telling struct {
	f *file
	limits
	groups []group
	// further says that there are more names than those of the groups, and partly that there can be more
	// than is told: something was not looked at, or takes another offer as well.
	further bool
	partly  bool
	// visits are how many conflicts were looked at.
	visits int
}

// group is one setting name of an entry with what gives it. Entries that get a name from the
// very same sources share one.
type group struct {
	cells   []cell // the names, one of each entry
	entries []string
	// takers would give the name, and owners give it now. Where no source is before another
	// one, all of them are takers. Both are sorted.
	takers, owners []source
	// via is the second change that it needs, if any, and asked says that another finding asks for
	// that.
	via   act
	asked bool
	// late are the resources that have the name only once their composition has changed as well.
	late []source
}

// among puts sources into sorted ones, as far as a hint lists them, and one more.
func (t *telling) among(sorted []source, more ...source) []source {
	for _, s := range more {
		i, there := slices.BinarySearchFunc(sorted, s, compareSources)
		if !there && len(sorted) <= t.listed {
			sorted = slices.Insert(sorted, i, s)
		}
	}
	return sorted
}

// add puts a group in. Entries of which all is the same share one, but for those that need a
// second change, which is one of the entry.
func (t *telling) add(g group) {
	i := slices.IndexFunc(t.groups, func(have group) bool { return t.same(have, g) })
	switch {
	case i >= 0:
		if have := &t.groups[i]; len(have.entries) <= t.listed {
			have.entries = append(have.entries, g.entries...)
			have.cells = append(have.cells, g.cells...)
		}
	case len(t.groups) == t.limits.groups:
		if len(g.late) > 0 || t.hasName(g.cells[0]) {
			t.partly = true
		} else {
			t.further = true
		}
	default:
		t.groups = append(t.groups, g)
	}
}

// hasName says whether one of the groups is about a name.
func (t *telling) hasName(name cell) bool {
	return slices.ContainsFunc(t.groups, func(g group) bool { return slices.Contains(g.cells, name) })
}

// same says whether two groups have the same sources and no entry in common. Of a long list
// that is not known.
func (t *telling) same(a, b group) bool {
	return slices.Equal(a.late, b.late) && a.via == (act{}) && b.via == (act{}) && max(len(a.takers), len(a.owners)) <= t.listed && slices.Equal(a.takers, b.takers) && slices.Equal(a.owners, b.owners) &&
		!slices.ContainsFunc(b.entries, func(entry string) bool { return slices.Contains(a.entries, entry) })
}

// tellConflicts tells those of a verdict that decide. What a group takes back itself is left out,
// also where nothing else is there. What there is besides at another name is said to be there, and not what
// it is: that it does not decide, or that it takes one more change, of a composition or of what an entry
// uses. Of a name that is told, that is said only of a change of a composition.
func (f *file) tellConflicts(v *nameVerdict, l limits) *telling {
	t := &telling{f: f, limits: l, partly: v.partly}
	for from := 0; from < len(v.conflicts); {
		at, moot := v.conflicts[from].cell, v.chain != nil && v.chain.isMoot(v.conflicts[from].cell)
		// What needs different changes is told apart, as far as there is room for it.
		var apart [][]conflict
		room, more := max(1, l.groups-len(t.groups)), false
		composed, omitted := false, false // a change of a composition is needed here, or anything is there, and not told
		for ; from < len(v.conflicts) && v.conflicts[from].cell == at; from++ {
			t.visits++
			c := v.conflicts[from]
			if moot || !v.tells(c) {
				composed = composed || !moot && c.premise() == byComposition
				omitted = omitted || !moot && !(c.premise() == byRoute && v.chain.saysBeside(at))
				continue
			}
			i := slices.IndexFunc(apart, func(of []conflict) bool { return of[0].isVia(c.via) && of[0].late == c.late })
			switch {
			case i >= 0:
				apart[i] = append(apart[i], c)
			case len(apart) < room:
				apart = append(apart, []conflict{c})
			default:
				more = true // of a name that is told
			}
		}
		if t.further {
			break
		}
		for _, of := range apart {
			t.add(t.grouped(v, of))
		}
		t.partly = t.partly || more || composed || omitted && len(apart) == 0
	}
	return t
}

// saysBeside says whether what a name takes besides is told after the group, so that it is not left out.
func (c *chain) saysBeside(at cell) bool {
	return c != nil && c.beside != nil && c.beside.cell == at
}

func (c *chain) isMoot(at cell) bool {
	_, moot := slices.BinarySearchFunc(c.moot, at, compareCells)
	return moot
}

// isVia says whether a conflict needs that second change, or none where there is none.
func (c conflict) isVia(via *act) bool {
	return c.via == nil && via == nil || c.via != nil && via != nil && *c.via == *via
}

// grouped makes a group of conflicts about one name that all need the same.
func (t *telling) grouped(v *nameVerdict, of []conflict) group {
	g := group{cells: []cell{of[0].cell}, entries: []string{of[0].entry}}
	if via := of[0].via; via != nil {
		g.via, g.asked = *via, v.viaAsked[*via]
	}
	for _, c := range of {
		g.takers = t.among(g.takers, c.taker)
		if c.late {
			g.late = t.among(g.late, c.taker.whole())
		}
	}
	for _, c := range of {
		// The taker can be among the sources, so one more is looked at.
		for _, s := range c.owners[:min(len(c.owners), t.listed+2)] {
			if v.standing <= isContested {
				g.takers = t.among(g.takers, s)
			} else if s != c.taker {
				g.owners = t.among(g.owners, s)
			}
		}
	}
	return g
}

// tellTwice tells what entries get twice as the file is.
func (f *file) tellTwice(all []overlap, l limits) *telling {
	t := &telling{f: f, limits: l}
	for _, d := range all {
		var settings []string
		for _, names := range d.settings {
			settings = append(settings, names[:min(len(names), l.groups+1)]...)
		}
		slices.Sort(settings)
		for _, setting := range slices.Compact(settings) {
			g := group{cells: []cell{{d.entry, setting}}, entries: []string{d.entry}}
			for _, h := range d.from {
				from := h.by[setting]
				g.takers = t.among(g.takers, from[:min(len(from), l.listed+1)]...)
			}
			t.add(g)
		}
	}
	return t
}

func (s source) words(f *file) string {
	if s.section == "selector" {
		return "Caravan, which says there what engine " + quote(s.detail) + " has"
	}
	return f.the(s.section, s.id)
}

// saidUnread asks for what keeps the names of a thing from being read, and names the place
// that is wrong and no other.
func (f *file) saidUnread(u unreadCause) string {
	const first = ": correct it first, and check the definition again"
	t := u.thing
	switch u.by {
	case byType:
		return `the "type" of ` + f.the(t.section, t.id) + ` is not one of the format, so that its setting names are not known` + first
	case byTarget:
		return f.the("targets", f.provided().over[t.id].unreadOn) + ` states a "composition" that is not one of the format, and setting names follow from it` + first
	}
	return f.the(t.section, t.id) + " does not say its setting names in a form that can be read" + first
}

const (
	oneSource = ", and an entry can have a name from one source only"
	itsOwn    = ", and each needs a name of its own"

	whoReadsIt = "decide which of them the code reads under that name"
	whoChanges = "decide which of these bindings changes"

	notSettled = "; Caravan could not determine which changes belong together, so decide which of these bindings keeps the name, then check the definition again"

	moreThanTold   = "there can be more than is told here"
	notAllTold     = ", and " + moreThanTold
	theChanges     = "the changes of composition"
	notAllLookedAt = "there can be more in its way than Caravan looks at, so check the definition again"

	usesOfAWagon   = `"uses" of a wagon`
	fromOfATrigger = `"from" of a queue trigger`
)

var asksWhich = map[question]string{whichEntry: usesOfAWagon, whichQueue: fromOfATrigger}

// sayNames says why a proposal for a name cannot be made, and ends in what the author has to
// say before it can be. What decides goes first, and the names it is about come after it.
func (f *file) sayNames(v *nameVerdict, l limits) string {
	switch v.standing {
	case awaitsAnswer:
		return dependsOn(asksWhich[v.awaits])
	case isUnread:
		return f.saidUnread(v.unread)
	}
	t := f.tellConflicts(v, l)
	switch v.standing {
	case sharesType:
		return t.told(t.ofOneType) + oneSource + t.asking(whichOfTheType)
	case needsTogether:
		if v.chain != nil && v.chain.end == endsOpen {
			return t.told(t.getsNow) + notSettled
		}
		if len(t.groups) == 0 {
			said := f.sayOthers(v.chain)
			// What was not looked at is one thing, and what is known and not told another.
			rest := ""
			if v.partly {
				rest = notAllLookedAt
			} else if t.partly {
				rest = moreThanTold
			}
			if said != "" && rest != "" {
				said += "; "
			}
			return said + rest
		}
		end, after := f.sayEnd(v.chain, "to change together what follows")
		if beside := f.sayBeside(v.chain); beside != "" {
			return end + after + t.told(t.changing) + ", and " + beside
		}
		return end + after + t.told(t.changing)
	case hasFixedOwner:
		return t.told(t.taking) + t.rule() + t.asking(whoChanges)
	}
	return t.told(t.wanting) + t.rule() + t.asking(whoReadsIt)
}

// sayOthers says what comes of a change where none of the names that it asks for itself is given by
// it in the end, so that there are none to be changed with it. That can be nothing.
func (f *file) sayOthers(c *chain) string {
	end, _ := f.sayEnd(c, "to make this change and all that it calls for")
	beside := f.sayBeside(c)
	if end != "" && beside != "" {
		return end + "; " + beside
	}
	return end + beside
}

// sayEnd says why it is not enough to change what depends on each other, or nothing where it is,
// and what stands between that and the names.
func (f *file) sayEnd(c *chain, all string) (said, after string) {
	if c == nil {
		return "", ""
	}
	entry := func() string { return f.the("entries", c.at.entry) }
	switch c.end {
	case endsBlocked:
		return all + " is not enough, since " + entry() + " would then get a name from " + c.at.taker.words(f) + " that " + c.at.owner().words(f) + " keeps, so " + whoChanges, ": "
	case endsContested:
		return all + " is not enough, since " + entry() + " would then get one name " + fromBoth(f, c.at) + ", so " + whoReadsIt, ": "
	case endsUnknown:
		return all + " is not known to be enough, since " + f.saidUnread(c.unread), "; "
	}
	return "", ""
}

// sayBeside says which other change gives a name twice together with those that change
// together, or nothing. It holds only if that is made too, and so it is said after them.
func (f *file) sayBeside(c *chain) string {
	if c == nil || c.beside == nil {
		return ""
	}
	b := c.beside
	said := "if " + f.sayAct(b.does, b.asked, " as well") + f.the("entries", b.entry)
	if b.standing == hasFixedOwner {
		return said + " gets a name from " + b.taker.words(f) + " that " + b.owner().words(f) + " keeps, so " + whoChanges
	}
	return said + " gets one name " + fromBoth(f, b.conflict) + ", so " + whoReadsIt
}

// sayAct says what one change does, as the condition of what follows.
func (f *file) sayAct(a act, asked bool, also string) string {
	said := a.source.words(f)
	switch {
	case a.brings:
		said += ` is added to "uses" of ` + f.the("entries", a.entry)
	case a.composes:
		said = f.sayLocal([]source{a.source.whole()}) + " through a change of composition"
	default:
		said += " gets another name"
	}
	said += also
	if asked {
		said += ", which another finding asks for"
	}
	return said + ", "
}

// sayLocal says that resources come to be on the local engine, which gives their details names. By how
// many changes is not known here.
func (f *file) sayLocal(resources []source) string {
	come := " comes to use "
	if len(resources) > 1 {
		come = " come to use "
	}
	return allOf(f, resources, "", "and") + come + quote(local)
}

func fromBoth(f *file, c conflict) string {
	return allOf(f, []source{c.taker, c.owner()}, "from ", "and")
}

// sayTwice says of what a file gives already, or will on a target, that it cannot stay.
func (f *file) sayTwice(all []overlap, l limits) string {
	t := f.tellTwice(all, l)
	return t.told(t.getting) + oneSource + t.asking("one of them has to state another name")
}

// told tells the groups one after another, each complete in itself.
func (t *telling) told(say func(group) string) string {
	said := ""
	for i, g := range t.groups {
		if i > 0 {
			said += ", and besides that "
		}
		switch {
		case len(g.late) > 0 && g.via != (act{}):
			said += "if " + t.f.sayLocal(g.late) + " through " + theChanges + " and " + t.f.sayAct(g.via, g.asked, "")
		case len(g.late) > 0:
			said += "if " + t.f.sayLocal(g.late) + " through " + theChanges + ", "
		case g.via != (act{}):
			said += "if " + t.f.sayAct(g.via, g.asked, "")
		}
		said += say(g)
	}
	if t.further {
		said += ", and more names come twice in the same way"
	} else if t.partly {
		said += notAllTold
	}
	return said
}

// rule is the rule of the format, where the groups do not all say it of the details of one
// resource.
func (t *telling) rule() string {
	if slices.ContainsFunc(t.groups, func(g group) bool { return len(t.apart(g)) == 0 }) {
		return oneSource
	}
	return ""
}

// asking says what to do about one name, or about each of several.
func (t *telling) asking(what string) string {
	if t.further || slices.ContainsFunc(t.groups, func(g group) bool { return g.cells[0] != t.groups[0].cells[0] }) {
		return ": for each of these names, " + what
	}
	return ": " + what
}

// getting says which entries would get one name, and from which sources.
func (t *telling) getting(g group) string {
	return t.named(g) + " would get one setting name " + allOf(t.f, t.all(g), "from ", "and")
}

func (t *telling) wanting(g group) string { return t.getting(g) + t.own(g) }

func (t *telling) ofOneType(g group) string {
	return t.named(g) + " would get settings of " + allOf(t.f, t.all(g), "", "and") + ", which are of one type"
}

// taking says what gives the name now. Where that is a detail of the resource that would give
// it as well, the two are named together.
func (t *telling) taking(g group) string {
	ofTakers := func(s source) bool {
		return slices.ContainsFunc(g.takers, func(taker source) bool { return taker.thing() == s.thing() })
	}
	others := slices.DeleteFunc(slices.Clone(g.owners), ofTakers)
	if len(others) == 0 {
		return t.wanting(g)
	}
	it := "it already gets"
	if len(g.entries) > 1 {
		it = "each of them already gets"
	}
	said := t.named(g) + " would get one setting name " + allOf(t.f, g.takers, "from ", "and") + ", and " + it + " that name from " + allOf(t.f, others, "", "or")
	if len(others) < len(g.owners) {
		shared := slices.DeleteFunc(t.apart(g), func(s source) bool { return !ofTakers(s) })
		said += ", which " + allOf(t.f, shared, "", "and") + " would share"
	}
	return said + t.own(g)
}

// getsNow says what has a name now that a change would give as well.
func (t *telling) getsNow(g group) string {
	gets := " gets"
	if len(g.entries) > 1 {
		gets = " get"
	}
	return t.named(g) + gets + " a name that this change would give it from " + allOf(t.f, g.owners, "", "or") + " now"
}

func (t *telling) changing(g group) string {
	return t.getsNow(g) + ", which is to get another name itself: the names of " + allOf(t.f, t.all(g), "", "and") + " have to be changed together, by hand" + t.own(g)
}

func (t *telling) all(g group) []source { return t.among(slices.Clone(g.takers), g.owners...) }

// apart are the details of each resource of which several are there.
func (t *telling) apart(g group) []source {
	all := t.all(g)
	return slices.DeleteFunc(slices.Clone(all), func(s source) bool {
		return s.section != "resources" || !slices.ContainsFunc(all, func(other source) bool { return other != s && other.thing() == s.thing() })
	})
}

func (t *telling) own(g group) string {
	if len(t.apart(g)) > 0 {
		return itsOwn
	}
	return ""
}

// named names the entries. Of more than are listed, or where one is withheld, it is the first
// one, which is where what decides was found.
func (t *telling) named(g group) string {
	if len(g.entries) == 1 {
		return t.f.the("entries", g.entries[0])
	}
	if names := t.f.list(t.listed, "entries", g.entries); names != "" {
		return "the entries " + names
	}
	if first := t.f.list(t.listed, "entries", g.entries[:1]); first != "" {
		return "the entry " + first + " and more entries"
	}
	return "some entries"
}

// allOf names some sources, each after the same words, and several details of one resource
// as one.
func allOf(f *file, sources []source, before, conjunction string) string {
	details := map[thing][]string{}
	for _, s := range sources {
		if s.section == "resources" && !slices.Contains(details[s.thing()], s.detail) {
			details[s.thing()] = append(details[s.thing()], s.detail)
		}
	}
	var out []string
	for _, s := range sources {
		words := s.words(f)
		if of := details[s.thing()]; len(of) > 1 {
			if of[0] != s.detail {
				continue
			}
			words = "the details " + quoted(slices.Sorted(slices.Values(of)), "and") + " of " + words
		}
		out = append(out, before+words)
	}
	slices.Sort(out)
	return join(out, conjunction)
}
