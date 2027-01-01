package fate

import (
	"reflect"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/edit"
)

// deciding are the places that advice for other places rests on: how a resource is
// provided, and which entry implements a wagon.
var deciding = []string{
	"/resources/*/composition", "/targets/*/default_composition", "/targets/*/composition/*", "/targets/*/composition/*/mode",
	"/seams/*/provider",
}

func decides(o revision) bool {
	return slices.ContainsFunc(o.edits, func(e edit.Edit) bool {
		return slices.ContainsFunc(deciding, func(place string) bool { return matches(place, e.Pointer) })
	})
}

// unsettled finds the offers that would be others once a place that they rest on is
// settled. The offers for those places are followed in a copy of the file, all at once,
// and the advice of every finding that can rest on one is asked for again there. Where such
// a place has several offers, there is a copy for each.
//
// What a target states for a resource can go as a whole with another key of it. Such a
// finding decides too, and rests itself on those that are about a deciding place.
func (m *meeting) unsettled() map[ref]reason {
	held := map[ref]reason{}
	settles, others := map[int]bool{}, map[int]bool{}
	for i := range m.told {
		if !slices.ContainsFunc(m.left[i], decides) {
			continue
		}
		at := m.hits[i].pointer()
		if section, _ := first(at); section != "targets" || slices.ContainsFunc(deciding, func(place string) bool { return matches(place, at) }) {
			settles[i] = true
		} else {
			others[i] = true
		}
	}
	if len(others) > 0 {
		m.resting(settles, func(i int) bool { return others[i] }, held)
		for i := range others {
			if _, waits := held[ref{i, m.left[i][0].number}]; !waits {
				settles[i] = true
			}
		}
	}
	m.resting(settles, func(i int) bool { return !settles[i] && !others[i] }, held)
	return held
}

// resting withholds the offers of some findings that would be others once the findings that
// settle something are followed.
func (m *meeting) resting(settles map[int]bool, some func(int) bool, held map[ref]reason) {
	copies := 0
	// by has the deciding findings by what they are about, and onTarget one that is about a
	// resource on some target, by the resource, or about all of them on one, by "".
	by, onTarget := map[string][]int{}, map[string]int{}
	for i := range m.told {
		if !settles[i] {
			continue
		}
		copies = max(copies, len(m.left[i]))
		h := m.hits[i]
		section, _ := first(h.pointer())
		by[thingKey(section, h.names)] = append(by[thingKey(section, h.names)], i)
		if section == "targets" {
			resource := ""
			if len(h.names) > 1 {
				resource = h.names[1]
			}
			if _, there := onTarget[resource]; !there {
				onTarget[resource] = i
			}
		}
	}
	if copies == 0 {
		return
	}

	rests := map[int][]dependency{}
	for i := range m.told {
		h := m.hits[i]
		if !some(i) || len(m.left[i]) == 0 || len(h.names) == 0 {
			continue
		}
		section, _ := first(h.pointer())
		deciders := by[thingKey(section, h.names)]
		switch {
		case section == "targets" && len(h.names) > 1:
			deciders = slices.Concat(deciders, by[thingKey(section, h.names[:1])], by[thingKey("resources", h.names[1:2])])
		case section == "resources":
			for _, resource := range []string{"", h.names[0]} {
				if d, there := onTarget[resource]; there {
					deciders = append(slices.Clip(deciders), d)
				}
			}
		}
		if !m.f.work.take(1 + len(deciders)) {
			return
		}
		for _, d := range deciders {
			if key := decidingKey(m.hits[d]); !slices.Contains(rests[i], key) {
				rests[i] = append(rests[i], key)
			}
		}
	}
	if len(rests) == 0 {
		return // no two findings meet, so the file is not copied
	}
	for k := range copies {
		after := m.after(k, settles)
		if m.f.work.out {
			return
		}
		for i := range m.told {
			if len(rests[i]) == 0 {
				continue
			}
			var now []revision
			h, there := again(after, m.hits[i])
			if there && h.row.when.met(after, h.place) {
				now = after.changeOf(h).offers
			}
			for _, o := range m.left[i] {
				if !m.f.work.take(1 + len(o.edits)) {
					return
				}
				if !there && !slices.ContainsFunc(o.edits, func(e edit.Edit) bool { return e.Action != edit.Remove }) {
					continue // it takes away what goes in any case
				}
				if !slices.ContainsFunc(now, func(other revision) bool { return reflect.DeepEqual(o.edits, other.edits) }) {
					held[ref{i, o.number}] = reason{kind: restsOn, on: rests[i]}
				}
			}
		}
	}
}

// thingKey is the key of a thing: its section with its names.
func thingKey(section string, names []string) string {
	return section + "\n" + strings.Join(names, "\n")
}

// decidingKey names the key that a deciding finding is about. An unknown key decides where it
// is all that a target states for a resource, and goes with that.
func decidingKey(h hit) dependency {
	section, _ := first(h.pointer())
	key := "composition"
	if h.row.at != "" && !strings.HasSuffix(h.row.at, "/*") {
		_, key = split(h.row.at)
	}
	return dependency{section, key}
}

// after returns the file with the offers for the deciding places followed: the one with a
// number, or the last where there are fewer. A value that the author chooses is empty.
func (m *meeting) after(number int, settles map[int]bool) *file {
	var edits []edit.Edit
	for i := range m.told {
		if !settles[i] {
			continue
		}
		offers := m.left[i]
		m.f.work.take(len(offers[min(number, len(offers)-1)].edits))
		for _, e := range offers[min(number, len(offers)-1)].edits {
			if e.Choose {
				e = e.With("")
			}
			edits = append(edits, e)
		}
	}
	if !m.f.work.take(workOfValue * sizeOf(m.f.tree)) {
		return m.f
	}
	for _, e := range edits {
		if m.f.thawed(e.Value); m.f.work.out { // Apply writes as many
			return m.f
		}
	}
	tree, fault := edit.Apply(m.f.tree, joined(edits)...)
	if fault != nil {
		tree = nil // then nothing is known to hold, and what rests on this is withheld
	}
	out := newFile(m.f.name, tree, m.f.places, m.f.work)
	out.plain, out.view, out.stated = m.f.plain, m.f.view, m.f.stated
	out.accepted, out.probes = m.f.accepted, m.f.probes
	if fault == nil && !slices.ContainsFunc(edits, writesCode) {
		out.codeKnown = m.f.code() // so that what is shared by wagons is the same there
	}
	return out
}

// writesCode says whether an edit changes which entries there are, or the path of one.
func writesCode(e edit.Edit) bool {
	return e.Pointer == "/entries" || matches("/entries/*", e.Pointer) || matches("/entries/*/path", e.Pointer)
}

// again returns a hit as its place is in another state of the file, if the place is there.
func again(f *file, h hit) (hit, bool) {
	in := f.tree
	if h.holder != "" {
		p, ok := f.placeAt(h.holder)
		if !ok {
			return h, false
		}
		in = p.value
	}
	h.in = in
	h.value, h.stated = memberOf(in, h.key)
	if !h.stated && h.row.about != aboutHolder || strings.HasSuffix(h.row.at, "/*") && !h.stated {
		return h, false
	}
	return h, true
}
