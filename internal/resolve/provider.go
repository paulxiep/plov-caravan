package resolve

import "github.com/paulxiep/caravan/definition"

// providerOf is the one rule for which entry implements a wagon: the entry named
// in provider, or else the sole entry. No other code decides it. It is not known
// where the one that is stated is no entry, and where none is stated and there is
// not exactly one entry. The origin tells the two apart.
func providerOf(d *definition.Definition, wagon string) Fact[string] {
	from := Origin{Pointer: at("seams", wagon, "provider")}
	if stated := d.Seams[wagon].Provider; stated != nil {
		from.Stated = true
		if _, ok := d.Entries[*stated]; !ok {
			return notKnown[string](from)
		}
		return known(*stated, from)
	}
	if len(d.Entries) != 1 {
		return notKnown[string](from)
	}
	var sole string
	for sole = range d.Entries {
	}
	return known(sole, from)
}
