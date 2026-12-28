package resolve

import (
	"reflect"

	"github.com/paulxiep/caravan/definition"
)

// The work of a call is counted in steps against a budget. A step is one look at one
// thing whose texts are no longer than an id may be: an item of a list, a member of a
// map, a wagon on a target. A look handles a bounded number of texts, each a bounded
// number of times, so what it takes grows with the longest of them. A call that has a
// longer text pays for every look in proportion to the longest, see carries. A rule
// counts its looks and need not know how long a text is.
//
// What a call asks of the outside is paid by what comes back, see listings.
//
// The definition itself is paid for once by its size, before a rule looks at it. The
// compose file is read once, by a reader that has limits of its own.

// maxWork is how many steps one call may take. A text that can be read holds at most
// 100,000 values, and looking at each of them a few times and refusing each once stays
// inside this. What does not is a definition in which many things meet many others,
// such as thousands of targets that each break a rule for thousands of wagons, or one
// in which many things meet a very long text.
const maxWork = 10_000_000

// workOfFinding is how many looks a finding counts for, and workOfEdit how many more
// each edit does that its fixes and its remedy consist of. They keep the findings of one
// call to a number that can be held.
//
// Measured on lists of thousands of findings, a finding with no edit holds 500 to 750
// bytes, one with one edit 500 to 1,600, and one with about ten edits 3,400 to 4,000.
// The most is with ids of 63 bytes. So the findings of a call hold 4 to 12 bytes for
// each step, which comes to about 100 MB for the whole budget. The one shape above that
// is a message that names seven ids of 63 bytes, with 14. A text can still have a fault
// with one edit in each of 90,000 values.
const (
	workOfFinding = 75
	workOfEdit    = 25
)

// workOf returns how many looks a finding with an advice counts for.
func workOf(a advice) int {
	edits := len(a.remedy)
	for _, f := range a.fixes {
		edits += len(f.Edits)
	}
	return workOfFinding + workOfEdit*edits
}

// lengthOfStep is how many bytes of a text one look covers. An id has at most 63.
const lengthOfStep = 64

// work counts the steps of one call against its budget.
type work struct {
	left int
	out  bool
	// unit is how many steps a look costs. Zero is one.
	unit int
}

// stepsOf returns how many steps it takes to look once at a text of a length.
func stepsOf(length int) int { return 1 + max(length-1, 0)/lengthOfStep }

// carries says that a look can handle a text of a length from now on.
func (w *work) carries(length int) { w.unit = max(w.unit, stepsOf(length)) }

// take counts looks, and says whether the call may go on. Once it may not, it may
// not any more.
func (w *work) take(looks int) bool {
	unit := max(w.unit, 1)
	if looks > w.left/unit {
		w.out = true
	}
	return w.pay(looks * unit)
}

// pay counts steps whatever a look costs, and answers as take does.
func (w *work) pay(steps int) bool {
	if w.out || steps > w.left {
		w.out = true
		return false
	}
	w.left -= steps
	return true
}

func (w *work) exhausted() bool { return w.out }

// texts is what a walk of a value finds of its texts.
type texts struct {
	longest int // of a text, in bytes
	steps   int // for a look at each item, and at each text by its own length
}

// textsOf looks at every key and every text of a definition. It goes by the types, so
// a member that is added to them is seen without a change here. The positions are no
// part of what a definition says.
func textsOf(d *definition.Definition) texts {
	var t texts
	t.walk(reflect.ValueOf(d))
	return t
}

var typeOfPositions = reflect.TypeFor[definition.Positions]()

func (t *texts) walk(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		t.longest = max(t.longest, v.Len())
		t.steps += stepsOf(v.Len())
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			t.walk(v.Elem())
		}
	case reflect.Struct:
		if v.Type() == typeOfPositions {
			return
		}
		for i := range v.NumField() {
			t.walk(v.Field(i))
		}
	case reflect.Slice, reflect.Array:
		t.steps += v.Len()
		for i := range v.Len() {
			t.walk(v.Index(i))
		}
	case reflect.Map:
		t.steps += v.Len()
		for m := v.MapRange(); m.Next(); {
			t.walk(m.Key())
			t.walk(m.Value())
		}
	}
}
