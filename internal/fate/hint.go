package fate

import (
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

// Hint is the answer of the rows for a key that the schema does not know, in a file that
// states its version. value is the whole value, pointer the JSON Pointer of the key,
// advise whether the hint may tell an edit, and plain the reader's answer for any other
// part a fix would touch (the part at a pointer, or its key, is written at that place and
// nowhere else). It returns the hint, and the key of the format that the written key
// stands for, if any: the same key whether advise is true or false. With no row for the
// key it returns "", "".
//
// Where advise is false the hint is the rule of the format alone, and the caller, who knows
// the reason, adds it. Where the key may be edited and another part that the fix would
// touch may not, the hint gives the reason itself.
//
// It answers in the same way for a value that the format no longer has, such as the
// placement "lambda", with the pointer of the value.
//
// The hint names no entry, resource or secret, since nothing here says whether their
// names may be shown. Beside that it is the hint of the same finding in a file that states
// no version: an edit that does not hold beside what the other findings of the value offer
// is not told there, and not here.
func Hint(value any, pointer string, advise bool, plain func(pointer string, onKey bool) bool) (hint, key string) {
	return HintsOf(value, plain).Hint(pointer, advise)
}

// Hints answers as Hint does for several parts of one value. The rows are run over the whole
// value once, when the first hint with an edit is asked for. The value must not change
// meanwhile, and one goroutine at a time may ask.
//
// An answer does not depend on what was asked before it. What comes of changes that depend on
// each other is worked out for all findings that the caller returns together, after all else that is
// decided. Where the budget does not reach for that, it is said that it is not settled, and where it
// does not reach for the rest, each of these answers is the rule alone. Where it is not known what
// is returned, each is worked out by itself, with what the whole value has left of the budget.
type Hints struct {
	file *file // for the row of one part
	work *work // of the run over the whole value

	// all is what is decided of the value, number has the findings by what they are about, and
	// left is what the budget was after that.
	all    *meeting
	number map[answer]int
	left   work
	// returned are the pointers of what the caller returns, or nil where that is not known. told
	// has the answers that are worked out. One without a file is the rule, past the budget.
	returned map[string]bool
	told     map[answer]counsel
}

// Returned says which findings the caller returns, by their pointers. What is said once
// holds for all answers from then on: those that were worked out before are dropped, so that each
// follows from the value and from what was known to be returned when it was asked for.
func (h *Hints) Returned(pointers []string) {
	if h.returned != nil || pointers == nil {
		return
	}
	h.returned = map[string]bool{}
	clear(h.told)
	for _, pointer := range pointers {
		h.returned[pointer] = true
	}
}

// answer is a finding of a row at a pointer.
type answer struct {
	row     *row
	pointer string
}

// HintsOf returns the answers for a value, with plain as Hint takes it.
func HintsOf(value any, plain func(pointer string, onKey bool) bool) *Hints {
	h := &Hints{work: newWork(maxWork)}
	h.file = h.over(value, plain, unlimited())
	return h
}

func (h *Hints) over(value any, plain func(pointer string, onKey bool) bool, w *work) *file {
	return &file{tree: value, stated: true, plain: plain, view: display.Written(func(string, bool) bool { return false }), work: w}
}

// advised returns the hint for what a row finds at a pointer, as the findings of the whole
// value have it together. Past the budget it is the rule, which no other finding changes.
func (h *Hints) advised(r *row, pointer string) string {
	h.decide()
	of := answer{r, pointer}
	number, there := h.number[of]
	if !there {
		return r.rule
	}
	c, known := h.told[of]
	switch {
	case known:
	case h.returned[pointer]:
		// The numbers are in one order, so that the work is the same in every run.
		var numbers []int
		for of, i := range h.number {
			if h.returned[of.pointer] {
				numbers = append(numbers, i)
			}
		}
		slices.Sort(numbers)
		h.tell(numbers, h.work)
		c = h.told[of]
	default:
		left := h.left
		h.tell([]int{number}, &left)
		c = h.told[of]
	}
	if c.f == nil {
		return r.rule
	}
	return h.on(unlimited(), c.hint)
}

// decide decides the findings of the whole value.
func (h *Hints) decide() {
	if h.all != nil {
		return
	}
	f := h.over(h.file.tree, h.file.plain, h.work)
	f.work.measure(f.tree)
	var hits []hit
	f.run(bound.Most, func(found hit) { hits = append(hits, found) })
	h.all, h.number, h.told = f.met(hits), map[answer]int{}, map[answer]counsel{}
	for i, found := range hits {
		if found.row.answers() {
			h.number[answer{found.row, found.exact()}] = i
		}
	}
	h.left = *h.work
}

// tell notes what is said of some findings that are told together: of each, or of none where
// that takes more than what is left of the budget.
func (h *Hints) tell(numbers []int, left *work) {
	h.on(left, func() string {
		counsels := h.all.counsels(numbers)
		for k, i := range numbers {
			of, c := h.all.hits[i], counsel{}
			if !left.out {
				c = counsels[k]
			}
			h.told[answer{of.row, of.exact()}] = c
		}
		return ""
	})
}

// on does something on another budget than that of the whole value.
func (h *Hints) on(w *work, do func() string) string {
	f := h.all.f
	before := f.work
	f.work = w
	defer func() { f.work = before }()
	return do()
}

// Hint is the function Hint for the part at a pointer.
func (h *Hints) Hint(pointer string, advise bool) (hint, key string) {
	if pointer == "" || pointer[0] != '/' {
		return "", ""
	}
	f := h.file
	p, ok := f.placeAt(pointer)
	if !ok {
		return "", ""
	}
	for _, r := range table {
		if !r.answers() || !matches(r.at, pointer) {
			continue
		}
		p.names = namesIn(r.at, pointer)
		if !r.when.met(f, p) {
			continue
		}
		if !advise {
			return r.rule, r.key
		}
		return h.advised(r, pointer), r.key
	}
	return "", ""
}

// answers says whether a row is about a key or a value that the format does not have. The
// others are about a key that it still has.
func (r *row) answers() bool {
	return r.pairs == nil && (r.about == aboutKey || r.about == aboutValue) &&
		r.code != diag.FateDefaultChanged && r.code != diag.FateChanged
}

// placeAt returns the part of the tree at a pointer, as the rows see it.
func (f *file) placeAt(pointer string) (place, bool) {
	p := place{in: f.tree}
	rest := pointer
	for {
		var token string
		token, rest = first(rest)
		member, ok := memberOf(p.in, unescape.Replace(token))
		if !ok {
			return place{}, false
		}
		p.key, p.value, p.stated = unescape.Replace(token), member, true
		if rest == "" {
			break
		}
		p.holder, p.in = p.holder+"/"+token, member
	}
	return p, true
}

// memberOf returns a member of a map, or an item of a list.
func memberOf(in any, key string) (any, bool) {
	if list, ok := in.([]any); ok {
		if i, ok := indexOf(key); ok && i < len(list) {
			return list[i], true
		}
		return nil, false
	}
	member, ok := mapOf(in)[key]
	return member, ok
}

// namesIn returns what each * of a place stands for in a pointer that matches it.
func namesIn(place, pointer string) []string {
	var names []string
	tokens := strings.Split(pointer, "/")
	for i, want := range strings.Split(place, "/") {
		if want == "*" {
			names = append(names, unescape.Replace(tokens[i]))
		}
	}
	return names
}
