package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/naming"
)

// An edit that gives a resource the plain names of its type is one for all that use it, and not each of
// them is given each detail. Who gets a name by it, and who does not, is told here.

// outcomeOfName is what stating the old name of a detail brings an entry, by the zones that it is
// on. In those that are in neither set it does not get the detail, or another bucket gives it the
// region under that name. No edit is offered where an entry has two of a type, so who has it from
// there is never told.
type outcomeOfName struct {
	gets zoneSet // it gets the name by that, and not without
	has  zoneSet // the target gives it the region under that name either way; nil where none does
}

func (f *file) broughtTo(on zoneSet, entry, id string, d delivery) outcomeOfName {
	o := outcomeOfName{gets: f.deliveredIn(on, entry, id, d.detail)}
	if d.name != naming.RegionSetting {
		return o
	}
	plain := f.plainRegionOf(entry)
	if plain.any != nil {
		o.gets = o.gets.without(plain.any)
	}
	if plain.own != nil {
		if own := both(plain.own, on); own.any() {
			o.has = own
		}
	}
	return o
}

// lacks returns the zones of those that an entry is on where it does not get the detail.
func (o outcomeOfName) lacks(on zoneSet) zoneSet {
	out := on.without(o.gets)
	if o.has != nil {
		out = out.without(o.has)
	}
	return out
}

// shares are the first entries of each outcome that a name has: who gets it by such an edit, who
// does not, and who has the region without it, from the target or from whoever runs the compose
// file. Each outcome is noted by itself, however many entries another one has, and more of them are
// kept than are listed, so that it shows where there are too many to list.
type shares struct {
	gets, lacks, ofTarget, ofCaller []string
	// first is the first name, by number, that has had the same outcomes for each entry so far, and
	// last the outcome for the entry that was looked at last.
	first int
	last  outcomeOfName
}

func (s *shares) note(entry string, on zoneSet, o outcomeOfName, regional zoneSet) {
	s.last = o
	if o.gets.any() {
		s.gets = keep(s.gets, entry)
	}
	for i, w := range on {
		if w &^= o.gets[i]; o.has != nil {
			w &^= o.has[i]
		}
		if w != 0 {
			s.lacks = keep(s.lacks, entry)
			break
		}
	}
	if o.has == nil {
		return
	}
	if o.has.meets(regional) {
		s.ofTarget = keep(s.ofTarget, entry)
	}
	if o.has.without(regional).any() {
		s.ofCaller = keep(s.ofCaller, entry)
	}
}

// stillAlike parts the names that had the same outcomes until the last entry. It goes backwards, so
// that those before a name are still as they were.
func stillAlike(who []shares) {
	for i := len(who) - 1; i > 0; i-- {
		one := &who[i]
		one.first = slices.IndexFunc(who[:i+1], func(s shares) bool {
			return s.first == one.first && slices.Equal(s.last.gets, one.last.gets) && slices.Equal(s.last.has, one.last.has)
		})
	}
}

// sayGains says that of the old names of a resource, or nothing where each entry gets each of
// them wherever it runs.
func (f *file) sayGains(id string) string {
	l := f.lost(id)
	var firsts []int
	names := map[int][]string{}
	for i, d := range l.names {
		if s := l.who[i]; len(s.lacks)+len(s.ofTarget)+len(s.ofCaller) == 0 {
			continue
		}
		first := slices.IndexFunc(l.who, func(s shares) bool { return s.first == l.who[i].first })
		if names[first] == nil {
			firsts = append(firsts, first)
		}
		names[first] = append(names[first], d.name)
	}
	said := ""
	for _, first := range firsts {
		s, names := l.who[first], names[first]
		// who names the entries of one outcome, each with its targets.
		who := func(entries []string, in func(o outcomeOfName, on zoneSet) zoneSet) string {
			return f.whoever(entries, func(entry string) zoneSet {
				on := f.zonesWith(entry)
				return in(f.broughtTo(on, entry, id, l.names[first]), on)
			})
		}
		goes, none := " goes to ", " not get it either way"
		if len(names) > 1 {
			goes, none = " go to ", " get none of them either way"
		}
		said += "; " + quoted(names, "and") + goes + who(s.gets, func(o outcomeOfName, _ zoneSet) zoneSet { return o.gets })
		if len(s.lacks) > 0 {
			does := ""
			if len(names) == 1 {
				does = " does"
				if len(s.lacks) > 1 {
					does = " do"
				}
			} else if len(s.lacks) == 1 {
				none = " gets none of them either way"
			}
			said += ", while " + who(s.lacks, outcomeOfName.lacks) + does + none
		}
		regional := f.zones().regional
		for _, has := range []struct {
			who  []string
			in   func(o outcomeOfName, on zoneSet) zoneSet
			what string
		}{
			{s.ofTarget, func(o outcomeOfName, _ zoneSet) zoneSet { return both(o.has, regional) }, "the region of the target"},
			{s.ofCaller, func(o outcomeOfName, _ zoneSet) zoneSet { return o.has.without(regional) }, "the region from whoever runs the compose file"},
		} {
			if len(has.who) == 0 {
				continue
			}
			does := " has "
			if len(has.who) > 1 {
				does = " have "
			}
			said += ", while " + who(has.who, has.in) + does + has.what + " under that name either way"
		}
	}
	return said
}

// whoever names entries, with the targets of some zones that each is on where the file has several
// targets.
func (f *file) whoever(entries []string, in func(entry string) zoneSet) string {
	if len(entries) > maxListed {
		return "some entries"
	}
	var who []string
	for _, entry := range entries {
		one := f.the("entries", entry)
		if len(f.section("targets")) > 1 {
			one += " on " + f.theTargets(f.targetsWith(entry, in(entry)))
		}
		who = append(who, one)
	}
	return join(who, "and")
}

// theTargets names targets, or says that there are some, where they are many or one is withheld.
func (f *file) theTargets(on []string) string {
	slices.Sort(on)
	switch names := f.list(maxListed, "targets", on); {
	case names == "":
		return "some targets"
	case len(on) == 1:
		return "the target " + names
	default:
		return "the targets " + names
	}
}
