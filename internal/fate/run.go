package fate

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

// matches says whether a pointer is one that a place names.
func matches(place, pointer string) bool {
	for {
		if place == "" || pointer == "" {
			return place == pointer
		}
		var want, token string
		want, place = first(place)
		token, pointer = first(pointer)
		if want != "*" && want != token {
			return false
		}
	}
}

// first cuts the first token, without the "/" before it, off a pointer.
func first(pointer string) (token, rest string) {
	if i := strings.IndexByte(pointer[1:], '/'); i >= 0 {
		return pointer[1 : i+1], pointer[i+1:]
	}
	return pointer[1:], ""
}

// rowsAt has the rows of each level, and knownAt the keys that a level has or had.
var rowsAt, knownAt = func() (map[string][]*row, map[string]map[string]bool) {
	rows, known := map[string][]*row{}, map[string]map[string]bool{}
	for _, l := range levels {
		known[l.at] = map[string]bool{}
		for _, key := range l.keeps {
			known[l.at][key] = true
		}
	}
	for _, r := range table {
		level, key := split(r.at)
		if r.pairs == nil {
			rows[level] = append(rows[level], r)
		}
		if r.about == aboutKey {
			known[level][key] = true
		}
	}
	return rows, known
}()

// holders visits every map and list at a level, in a fixed order, until the work is used
// up.
func (f *file) holders(level string, visit func(holder string, in any, names []string)) {
	var walk func(rest, holder string, in any, names []string)
	walk = func(rest, holder string, in any, names []string) {
		if rest == "" {
			visit(holder, in, names)
			return
		}
		var key string
		key, rest = first(rest)
		if key != "*" {
			if member, ok := mapOf(in)[key]; ok {
				walk(rest, holder+"/"+key, member, names)
			}
			return
		}
		f.members(in, func(key string, member any) { walk(rest, holder+at(key), member, append(slices.Clip(names), key)) })
	}
	walk(level, "", f.tree, nil)
}

// members visits the members of a map by their keys, or the items of a list.
func (f *file) members(in any, visit func(key string, member any)) {
	switch in := in.(type) {
	case map[string]any:
		if !f.work.take(len(in)) {
			return
		}
		for _, key := range sortedKeys(in) {
			if f.work.out {
				return
			}
			visit(key, in[key])
		}
	case []any:
		if !f.work.take(len(in)) {
			return
		}
		for i, item := range in {
			if f.work.out {
				return
			}
			visit(strconv.Itoa(i), item)
		}
	}
}

// run runs every row once over the file, and gives each hit to found. A row for pairs
// stops after the first most hits, which are the first in the public order. run says
// whether one did.
func (f *file) run(most int, found func(hit)) (stopped bool) {
	raise := func(h hit) {
		if f.work.take(workOfFinding) {
			found(h)
		}
	}
	for _, l := range levels {
		f.holders(l.at, func(holder string, in any, names []string) {
			if f.unread(l.at, names) {
				return
			}
			for _, r := range rowsAt[l.at] {
				if !f.unread(r.at, names) {
					f.try(r, holder, in, names, raise)
				}
			}
			if !l.free {
				f.unknown(l, holder, in, names, raise)
			}
		})
	}
	for _, r := range table {
		if r.pairs != nil && f.runPairs(r, most, raise) {
			stopped = true
		}
	}
	return stopped
}

// try runs one row at one holder.
func (f *file) try(r *row, holder string, in any, names []string, raise func(hit)) {
	_, key := split(r.at)
	check := func(p place) {
		if f.work.take(1) && r.when.met(f, p) {
			raise(hit{row: r, place: p})
		}
	}
	if key == "*" {
		f.members(in, func(key string, member any) {
			check(place{holder: holder, in: in, names: append(slices.Clip(names), key), key: key, value: member, stated: true})
		})
		return
	}
	object := mapOf(in)
	value, stated := object[key]
	if object != nil && (stated || r.about == aboutHolder) {
		check(place{holder: holder, in: in, names: names, key: key, value: value, stated: stated})
	}
}

// unknown finds the keys of a map that neither format has. A trigger that is refused as a
// whole has none.
func (f *file) unknown(l level, holder string, in any, names []string, raise func(hit)) {
	object, known := mapOf(in), knownAt[l.at]
	if object == nil || l.at == "/entries/*/triggers/*" && slices.Equal(kindsOf(object), []string{"stream"}) {
		return
	}
	f.members(object, func(key string, member any) {
		if !known[key] {
			raise(hit{row: &unknownKey, place: place{holder: holder, in: in, names: names, key: key, value: member, stated: true}})
		}
	})
}

// unknownKey is the row for a key that neither format has, at any level.
var unknownKey = row{
	id: "unknown-key", about: aboutKey, code: diag.FateUnknownKey,
	message: "this key is not one of the format, and nothing acted on it before",
	rule:    "a key that the format does not have is refused",
	advise: func(f *file, h hit) advice {
		if h.holder == "" && strings.EqualFold(h.key, "caravan") {
			return do(offering("remove it", remove(h.pointer())).and(`: the key for the version is "caravan", in lowercase letters`))
		}
		a := do(removing(h.place, "remove it", phraseOf("this key")))
		for _, l := range levels {
			if !l.free && matches(l.at, h.holder) {
				a.after = with(", or correct it if another key is meant: this place takes {}", asQuoted("and", l.keeps...))
				break
			}
		}
		return a
	},
}

// position is where the finding of a hit stands.
func (f *file) position(h hit) load.Position {
	part, _ := f.places.At(h.exact())
	if h.row.about == aboutKey {
		return part.Key
	}
	return part.Value
}

// diagnostic is the finding of a hit without its hint, which has no part in the order.
func (f *file) diagnostic(h hit) diag.Diagnostic {
	message := h.row.message
	switch {
	case h.row.pairs != nil:
		message = strings.Replace(message, "{}", f.the("entries", h.entry), 1)
	case h.row.named != nil:
		message = strings.Replace(message, "{}", h.row.named(f, h.place), 1)
	}
	d := diag.New(h.row.code, message)
	at := f.position(h)
	d.File, d.Line, d.Column, d.Pointer = f.name, at.Line, at.Column, f.public(h)
	return d
}

// finding is a diagnostic with the row and the exact place it is from. Only the diagnostic
// is for showing.
type finding struct {
	hit
	diagnostic diag.Diagnostic
}

// findings returns what every row finds, in the public order.
func (f *file) findings() []finding {
	var out []finding
	f.run(all, func(h hit) { out = append(out, finding{h, f.diagnostic(h)}) })
	slices.SortStableFunc(out, func(a, b finding) int {
		return publicly(a.diagnostic, a.hit, b.diagnostic, b.hit)
	})
	return out
}

// publicly is the order in which an author reads two findings.
func publicly(a diag.Diagnostic, at hit, b diag.Diagnostic, than hit) int {
	return cmp.Or(diag.Order(a, b), cmp.Compare(at.exact(), than.exact()))
}

func comparePositions(a, b load.Position) int {
	return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
}
