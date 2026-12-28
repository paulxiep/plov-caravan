package resolve

import (
	"fmt"
	"math/bits"
	"strings"
)

// scheduleFault says why a cron schedule is refused. Its words are fixed: they
// state the rule that the schedule breaks and repeat nothing of the schedule.
type scheduleFault struct{ Message, Hint string }

// checkSchedule judges a cron schedule. It returns true when the schedule is
// accepted, and otherwise what is wrong with it.
func checkSchedule(schedule string) (scheduleFault, bool) {
	_, fault := readSchedule(schedule)
	if fault != nil {
		return *fault, false
	}
	return scheduleFault{}, true
}

// scheduleTimes is when an accepted schedule runs, in its normal form: two
// schedules that run at the same times have equal ones, however they are
// written. In each set, bit n stands for the value n.
//
// A day of one of the months runs when it is in days or its day of the week is
// in weekdays. For a schedule that runs every day, days is full and weekdays is
// empty.
type scheduleTimes struct {
	minutes  uint64
	hours    uint64
	days     uint64
	months   uint64
	weekdays uint64
}

// normalSchedule returns when a schedule runs, and whether it is accepted.
func normalSchedule(schedule string) (scheduleTimes, bool) {
	times, fault := readSchedule(schedule)
	return times, fault == nil
}

// The five fields, in their order.
const (
	minuteField = iota
	hourField
	dayField
	monthField
	weekdayField
	fieldCount
)

// cronField is what one field of a schedule takes.
type cronField struct {
	name      string
	low, high int
	names     []string // of the values from low on, in lower case
}

var cronFields = [fieldCount]cronField{
	minuteField:  {name: "minute", low: 0, high: 59},
	hourField:    {name: "hour", low: 0, high: 23},
	dayField:     {name: "day of month", low: 1, high: 31},
	monthField:   {name: "month", low: 1, high: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
	weekdayField: {name: "day of week", low: 0, high: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
}

// takes says which values the field has.
func (f cronField) takes() string {
	s := fmt.Sprintf("the numbers from %d to %d", f.low, f.high)
	if n := len(f.names); n > 0 {
		s += fmt.Sprintf(" and the names from %s to %s", f.names[0], f.names[n-1])
	}
	return s
}

// monthDays is the number of days each month can have, February in a leap year.
var monthDays = [13]int{1: 31, 2: 29, 3: 31, 4: 30, 5: 31, 6: 30, 7: 31, 8: 31, 9: 30, 10: 31, 11: 30, 12: 31}

// everyDay is the set of the days from 1 to 31.
const everyDay uint64 = 1<<32 - 2

// everyWeekday is the set of the days of the week, from 0, Sunday, to 6.
const everyWeekday uint64 = 1<<7 - 1

func readSchedule(schedule string) (scheduleTimes, *scheduleFault) {
	texts := strings.FieldsFunc(schedule, func(r rune) bool { return r == ' ' })
	if len(texts) != fieldCount {
		return scheduleTimes{}, &scheduleFault{
			Message: "a cron schedule has exactly five fields, separated by spaces",
			Hint: "write the minute, the hour, the day of the month, the month and the day of the week; " +
				"there is no field for seconds or for years, and no short form that begins with @",
		}
	}
	var sets [fieldCount]uint64
	for i, f := range cronFields {
		set, problem := f.read(texts[i])
		if problem != fieldOK {
			return scheduleTimes{}, f.fault(problem)
		}
		sets[i] = set
	}

	days, weekdays := sets[dayField], sets[weekdayField]
	if weekdays&(1<<7) != 0 { // 7 is Sunday too
		weekdays = weekdays&everyWeekday | 1
	}
	anyDay, anyWeekday := texts[dayField] == "*", texts[weekdayField] == "*"
	switch {
	case anyDay && anyWeekday:
		weekdays = 0
	case anyDay:
		days = 0
	case anyWeekday:
		weekdays = 0
	case texts[dayField][0] == '*' || texts[weekdayField][0] == '*':
		return scheduleTimes{}, &scheduleFault{
			Message: "a cron schedule that restricts both the day of the month and the day of the week cannot step through all the days of either",
			Hint:    "list the days instead of writing a step, since schedulers disagree on whether such a step restricts the days",
		}
	}
	times := scheduleTimes{
		minutes: sets[minuteField], hours: sets[hourField],
		days: days, months: sets[monthField], weekdays: weekdays,
	}.normal()
	if times.days == 0 && times.weekdays == 0 {
		return scheduleTimes{}, &scheduleFault{
			Message: "the cron schedule names no day that exists: none of its months has any of its days",
			Hint:    "choose a day that one of the months has",
		}
	}
	return times, nil
}

// normal takes out what does not change when the schedule runs: days that none
// of the months has, months that have none of the days, and one of the two ways
// to say every day.
func (t scheduleTimes) normal() scheduleTimes {
	longest := 0
	for m := 1; m <= 12; m++ {
		if t.months&(1<<m) != 0 {
			longest = max(longest, monthDays[m])
		}
	}
	existing := uint64(1)<<(longest+1) - 2 // the days from 1 to longest
	t.days &= existing
	if t.days == existing || t.weekdays == everyWeekday {
		t.days, t.weekdays = everyDay, 0
	}
	if t.weekdays == 0 && t.days != 0 {
		first := bits.TrailingZeros64(t.days)
		for m := 1; m <= 12; m++ {
			if monthDays[m] < first {
				t.months &^= 1 << m
			}
		}
	}
	return t
}

// fieldProblem is what is wrong with a field.
type fieldProblem uint8

const (
	fieldOK    fieldProblem = iota
	fieldForm               // not one of the forms a field has
	fieldRange              // a number the field does not have
	fieldDown               // a range that runs downward
	fieldStep               // a step of 0
)

func (f cronField) fault(problem fieldProblem) *scheduleFault {
	switch problem {
	case fieldRange:
		return &scheduleFault{
			Message: fmt.Sprintf("the %s field of the cron schedule has a value outside its range", f.name),
			Hint:    "it takes " + f.takes(),
		}
	case fieldDown:
		hint := "write the lower value of a range first, or two ranges with a comma between them"
		if f.high == 7 {
			hint += "; at the end of a range, Sunday is 7"
		}
		return &scheduleFault{
			Message: fmt.Sprintf("the %s field of the cron schedule has a range that runs downward", f.name),
			Hint:    hint,
		}
	case fieldStep:
		return &scheduleFault{
			Message: fmt.Sprintf("the %s field of the cron schedule has a step of 0", f.name),
			Hint:    "a step is a whole number from 1",
		}
	default:
		return &scheduleFault{
			Message: fmt.Sprintf("the %s field of the cron schedule is not in a form that is accepted", f.name),
			Hint: "it is * alone, */n, or a list of values and ranges with commas between them, where a range is a-b or a-b/n; it takes " +
				f.takes() + ", and none of ?, L, W and #",
		}
	}
}

// read returns the set of the values that a field's text names.
//
//	field = "*" | "*/" number | item { "," item }
//	item  = value | value "-" value [ "/" number ]
//	value = number | name
func (f cronField) read(text string) (uint64, fieldProblem) {
	if text == "*" {
		return f.set(f.low, f.high, 1), fieldOK
	}
	if after, ok := strings.CutPrefix(text, "*/"); ok {
		step, problem := readStep(after)
		if problem != fieldOK {
			return 0, problem
		}
		high := f.high
		if high == 7 {
			high = 6 // the days of the week are seven, and 7 is another name of 0
		}
		return f.set(f.low, high, step), fieldOK
	}
	var out uint64
	for item := range strings.SplitSeq(text, ",") {
		ends, stepText, stepped := strings.Cut(item, "/")
		lowText, highText, ranged := strings.Cut(ends, "-")
		if stepped && !ranged {
			return 0, fieldForm
		}
		low, problem := f.value(lowText)
		if problem != fieldOK {
			return 0, problem
		}
		high, step := low, 1
		if ranged {
			if high, problem = f.value(highText); problem != fieldOK {
				return 0, problem
			}
			if high < low {
				return 0, fieldDown
			}
		}
		if stepped {
			if step, problem = readStep(stepText); problem != fieldOK {
				return 0, problem
			}
		}
		out |= f.set(low, high, step)
	}
	return out, fieldOK
}

// set returns the values from low to high, a step apart.
func (f cronField) set(low, high, step int) uint64 {
	var out uint64
	for n := low; n <= high; n += step {
		out |= 1 << n
	}
	return out
}

// value reads a number or a name of the field.
func (f cronField) value(text string) (int, fieldProblem) {
	lower := strings.ToLower(text)
	for i, name := range f.names {
		if lower == name {
			return f.low + i, fieldOK
		}
	}
	n, ok := readNumber(text)
	switch {
	case !ok:
		return 0, fieldForm
	case n < f.low || n > f.high:
		return 0, fieldRange
	default:
		return n, fieldOK
	}
}

func readStep(text string) (int, fieldProblem) {
	n, ok := readNumber(text)
	switch {
	case !ok:
		return 0, fieldForm
	case n == 0:
		return 0, fieldStep
	default:
		return n, fieldOK
	}
}

// largeNumber is above every number a field or a useful step has.
const largeNumber = 1000

// readNumber reads digits. A number above largeNumber is read as that one.
func readNumber(text string) (int, bool) {
	n := 0
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return 0, false
		}
		n = min(n*10+int(text[i]-'0'), largeNumber)
	}
	return n, text != ""
}
