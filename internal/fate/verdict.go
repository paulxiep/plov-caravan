package fate

import (
	"cmp"

	"github.com/paulxiep/caravan/internal/edit"
)

// A verdict is what is decided of one finding, as data. It is whole: every conflict that
// speaks against an offer is there, and what is shown of them is chosen in say_*.go, which
// changes nothing of it. No sentence is made or read here.
//
// Of several reasons against one offer one counts. This is the order, the first one that
// holds:
//
//	 1  the file does not bear the offer: it writes into nothing, or takes out a trigger
//	    with several keys                                              intoNothing, severalKeys
//	 2  another offer writes the same place, or removes what it is in  writtenTwice, goesAway
//	 3  it depends on another offer at its place                       needsTurn
//	 4  another offer takes away what it names                         namesLost
//	 5  it would be another one once a place that it rests on is settled   restsOn
//	 6  the format does not take what it writes                        idNotTaken, notTaken
//	 7  who has which setting name:
//	    a  the target runs an entry with one name from two sources     runsTwice
//	    b  the target runs an entry that an answer can give one        runAwaits
//	    c  what has the name keeps it                                  nameHeld, hasFixedOwner
//	    d  what has the name is to leave it                            nameHeld, needsTogether
//	    e  another proposal asks for the name                          nameHeld, isContested
//	    f  the entry that it lists has one name from two sources       placesTwice
//	    g  another resource of the type had the same old name          nameHeld, sharesType
//	    h  something that the entry gets cannot be read                nameHeld, isUnread
//	    i  the answer to a question can bring the name                 nameHeld, awaitsAnswer
//
// The checks 1 to 6 run one after another, each on the offers that the ones before it left.
// So an offer has the first reason, and a finding one for each check that took an offer of
// it away.

// verdict is what is decided of one finding.
type verdict struct {
	// left are the numbers of the offers that stay, and amended has those of them that do
	// something else than the row said.
	left    []int
	amended map[int]amendment
	// asks says that the author has something to decide.
	asks bool
	// ruleOnly says that an edit may reach further than the finding, so that no more than the
	// rule of the format is said.
	ruleOnly bool
	reasons  []reason
	// wordsHeld says that a reason is against what the words ask for without an offer.
	wordsHeld bool
	// existing is what the file gives twice already of what the finding has a notice for. It
	// is no reason against an offer.
	existing []overlap
	// open is what the answer to the question of the finding can mean, where it asks for a
	// queue.
	open scope
}

// amendment is an offer that takes the whole of a part with it, since nothing would be left
// in it.
type amendment struct {
	edits []edit.Edit
	whole string // the pointer of the part
}

// reasonKind is why an offer is withheld.
type reasonKind uint8

const (
	intoNothing reasonKind = iota
	severalKeys
	writtenTwice
	goesAway
	needsTurn
	namesLost
	restsOn
	idNotTaken
	notTaken
	nameHeld
	placesTwice
	runsTwice
	runAwaits
	// turnIsHeld takes the place of needsTurn where the other offer is withheld as well, for
	// a reason that is told in its own finding.
	turnIsHeld
)

// reason is why an offer is withheld.
type reason struct {
	kind  reasonKind
	of    int          // the number of the offer, or ofWords
	on    []dependency // restsOn: the keys that are to be settled
	names *nameVerdict // nameHeld, and by has the proposal that it is of
	by    ref
	twice []overlap // placesTwice, runsTwice: what the target would run
}

// dependency is a key of a resource, a target or a wagon.
type dependency struct{ section, key string }

// isDependence says whether the reason is that something else has to be settled first.
func (r reason) isDependence() bool {
	switch r.kind {
	case severalKeys, needsTurn, restsOn, runAwaits:
		return true
	case nameHeld:
		return r.names.standing == awaitsAnswer
	}
	return false
}

// standing is how a proposal for a setting name stands. Of several a later one counts.
type standing uint8

const (
	// isSafe: nothing speaks against it.
	isSafe standing = iota
	// awaitsAnswer: what the author answers to a question can bring the name.
	awaitsAnswer
	// isUnread: something that an entry gets has names that cannot be read.
	isUnread
	// sharesType: the two are resources of one type that had one name between them.
	sharesType
	// isContested: two proposals would give the entry one name that nothing gives it now.
	isContested
	// needsTogether: another source gives the name now, and an offer takes it from there.
	needsTogether
	// hasFixedOwner: another source gives the name now, and no offer changes that.
	hasFixedOwner
)

// cell is a setting name of an entry. The name is "" where it is the type of two resources
// that is in question.
type cell struct{ entry, setting string }

func compareCells(a, b cell) int {
	return cmp.Or(cmp.Compare(a.entry, b.entry), cmp.Compare(a.setting, b.setting))
}

// conflict is one name that a proposal cannot give an entry.
type conflict struct {
	cell
	standing standing
	taker    source
	// owners are all that have the name, or would get it as well, sorted. All that would take
	// one name share them, so the taker can be among them.
	owners []source
	// via is nil where the taker reaches the entry now, or by the proposal itself. Otherwise it is
	// the first change that would bring it there.
	via *act
	// late says that the taker has the name only once another offer is made as well.
	late bool
}

// premise is what else has to be done before an offer brings a conflict about.
type premise uint8

const (
	// byItself: nothing, the offered edit alone does.
	byItself premise = iota
	// byComposition: another offer has to change a composition that decides before this one.
	byComposition
	// byRoute: another change has to bring the taker to the entry.
	byRoute
)

// premise says whether the offered edit alone brings a conflict about, and all that is explained
// goes by it: which reason decides, whether a group is worked out for it, and what is told and how.
func (c conflict) premise() premise {
	switch {
	case c.via != nil:
		return byRoute
	case c.late:
		return byComposition
	}
	return byItself
}

// tells says whether a conflict is one of those that decide, which are the ones that a hint tells of.
func (v *nameVerdict) tells(c conflict) bool {
	return c.standing == v.standing && c.premise() == v.decisive.premise()
}

// owner is the first of the owners.
func (c conflict) owner() source {
	first, _ := another(c.owners, c.taker)
	return first
}

// compareConflicts puts the decisive one of several with one standing first.
func compareConflicts(a, b conflict) int {
	return cmp.Or(compareCells(a.cell, b.cell), compareSources(a.taker, b.taker), cmp.Compare(a.premise(), b.premise()))
}

// act is what one change does: it adds a source to the "uses" of an entry, changes a composition so that
// a resource comes to be a local one, or gives a source another name.
type act struct {
	brings bool
	source source
	entry  string // "" unless it brings
	// composes says that it changes a composition, and the source is a detail of the resource.
	composes bool
}

// nameVerdict is how a proposal stands, with all that speaks against it. What needs another change as
// well counts only where the offered edit alone brings nothing about.
type nameVerdict struct {
	standing standing
	// conflicts are all that speak against it, sorted by entry and setting, and decisive is the
	// first of those that count and have the standing.
	conflicts []conflict
	decisive  conflict
	unread    unreadCause // isUnread
	awaits    question    // awaitsAnswer
	// viaAsked has those of the second changes that a finding asks for which is told as well.
	viaAsked map[act]bool
	// chain says what comes of it when all that has to change together is changed. It is there
	// for needsTogether where the taker reaches the entry, once it is asked for.
	chain *chain
	// partly says that the conflicts are not all: there are more things than are looked at, of whatever rank.
	// See merged.
	partly bool
}

// unreadCause is a thing whose names cannot be read, with what keeps them from it.
type unreadCause struct {
	thing thing
	by    unreadable
}

// question is something that a finding asks, of which an answer can bring something to an
// entry.
type question uint8

const (
	noQuestion question = iota
	whichEntry          // implements a wagon
	whichQueue          // a trigger is for
)

// ending is what comes of it when all that has to change together is changed. Of several
// ends that can be reached the last one counts.
type ending uint8

const (
	endsFree      ending = iota // each gets its name
	endsInRing                  // each gets the name that another one of them leaves
	endsUnknown                 // something cannot be read
	endsContested               // two of them ask for one name
	endsBlocked                 // something keeps a name that one of them is to get
	// endsOpen: what has to change together is not settled, and nothing is said of it but why.
	endsOpen
)

// whyOpen is why it is not settled what has to change together.
type whyOpen int

const (
	openNoSet   whyOpen = iota + 1 // no set of changes leads to itself
	openSeveral                    // more than one does
	openTooMany                    // more changes are in question than are tried: mostInQuestion
	openCutOff                     // roundLimit was reached, and nothing follows from what was found
	openBudget                     // the work for the groups ran out, and with it all that was found of any
)

// roundLimit is how many rounds are made for the bounds of a group in one part.
const roundLimit = 8

// chain is what comes of the changes that depend on each other when they are made, and no
// others.
type chain struct {
	end ending
	// open is why nothing is settled, for endsOpen, and then there is nothing else.
	open whyOpen
	// at is the first by entry and setting of endsContested and endsBlocked.
	at conflict
	// endsUnknown: the first thing that cannot be read.
	unread unreadCause
	// beside is there whatever the end is, but for endsOpen.
	beside *beside
	// moot are the names of the proposal's own conflicts that nothing it has a part in gives once
	// all is changed, sorted.
	moot []cell
	// rounds are the most that the bounds of the group took in one part: see decide_group.go.
	rounds int
}

// beside is a name that an entry gets from two sources if one more change is made as well,
// which is none of those that change together, and that neither they nor that one give it from
// both. The taker is the one that needs the change.
type beside struct {
	conflict
	does act
	// asked says that another finding asks for the change, and that it is told as well.
	asked bool
}

// overlap are the names of one entry that come from several sources in the file as it is, or
// will on a target.
type overlap struct {
	entry string
	// settings are the names, in sorted lists, and from has all that gives the entry a name.
	settings [][]string
	from     []*holdings
}
