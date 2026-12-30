package fate

import "math"

// The work of a call is counted in steps against a budget, as resolve counts the work of
// its rules. A step is one look at one thing whose text is no longer than an id may be. A
// file with a longer text pays for every look in proportion to the longest.
//
// Every loop counts what it looks at, and what is made is counted by its size. So the
// time and the memory of a call are bounded by the budget, whatever the file is, and the
// count is the same in every run. Words are not counted: they are made after the last
// decision, for the findings that are shown. A fact that several findings share is worked
// out once and not for each of them, or a file of a usual size would use the budget up.

// maxWork is how many steps one call may take. A text that can be read holds at most
// 100,000 values. Looking at each of them once for every row of its level, and finding
// something at each, stays inside this.
const maxWork = 10_000_000

const (
	// lengthOfID is how many bytes of a text one look covers, and lengthOfStep how many of
	// the rest one more step covers.
	lengthOfID   = 64
	lengthOfStep = 16

	// workOfFinding is how many looks a finding counts for: its position is looked up and
	// its message is made.
	workOfFinding = 10
	// workOfValue is how many looks a value counts for that is copied into an edit or out
	// of one.
	workOfValue = 4
)

type work struct {
	left int
	unit int // how many steps a look costs
	out  bool
}

func newWork(budget int) *work { return &work{left: budget, unit: 1} }

func unlimited() *work { return newWork(math.MaxInt) }

func stepsOf(length int) int { return 1 + (max(length-lengthOfID, 0)+lengthOfStep-1)/lengthOfStep }

// take counts looks, and says whether the call may go on. Once it may not, it may not any
// more.
func (w *work) take(looks int) bool {
	if w.out || looks > w.left/w.unit {
		w.out = true
		return false
	}
	w.left -= looks * w.unit
	return true
}

// spend takes steps that were counted before, whatever a look costs.
func (w *work) spend(steps int) bool {
	if w.out || steps > w.left {
		w.out = true
		return false
	}
	w.left -= steps
	return true
}

// uncounted does something without counting it: what is told is bounded by how many findings
// are shown, and is made after the last decision.
func (w *work) uncounted(do func()) {
	left, unit := w.left, w.unit
	w.left, w.unit = math.MaxInt, 1
	do()
	w.left, w.unit = left, unit
}

// measure looks once at every text of a tree, and settles what a look costs from then on.
func (w *work) measure(tree any) {
	longest, steps := 0, 0
	text := func(s string) { longest, steps = max(longest, len(s)), steps+stepsOf(len(s)) }
	var walk func(v any)
	walk = func(v any) {
		steps++
		switch v := v.(type) {
		case string:
			text(v)
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for key, member := range v {
				text(key)
				walk(member)
			}
		}
	}
	walk(tree)
	w.take(steps)
	w.unit = stepsOf(longest)
}

// sizeOf is how many values a value holds, itself among them.
func sizeOf(v any) int {
	n := 1
	for _, member := range mapOf(v) {
		n += sizeOf(member)
	}
	for _, item := range listOf(v) {
		n += sizeOf(item)
	}
	return n
}
