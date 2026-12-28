package resolve

import (
	"strings"
	"testing"
)

func TestSchedulesAccepted(t *testing.T) {
	for _, schedule := range []string{
		"* * * * *",
		"0 9 * * *",
		"*/5 * * * *",
		"*/100 * * * *",
		"00 09 * * *",
		"0,15,30,45 8-18 * * *",
		"0-30/10,45 0-23/2 * * *",
		"5-5 9 * * *",
		"0 9 * * mon-fri",
		"0 9 * * MON,Wed,fri",
		"0 9 * * mon-5",
		"0 9 * * 5-7",
		"0 9 * * 0-7",
		"0 9 * JAN-mar,12 *",
		"0 9 */2 * *",
		"0 9 * * */2",
		"0 9 1 * mon",
		"0 9 1-7 * mon",
		"0 9 29 2 *",
		"0 9 31 1-4 *",
		"0 9 30 2 mon",
		"  0  9 * * * ",
	} {
		if fault, ok := checkSchedule(schedule); !ok || fault != (scheduleFault{}) {
			t.Errorf("%q is refused: %+v", schedule, fault)
		}
	}
}

func TestSchedulesRefused(t *testing.T) {
	const (
		fields = "exactly five fields"
		form   = " of the cron schedule is not in a form that is accepted"
		value  = " of the cron schedule has a value outside its range"
		down   = " of the cron schedule has a range that runs downward"
		step   = " of the cron schedule has a step of 0"
		noDay  = "names no day that exists"
		both   = "restricts both"
	)
	for schedule, want := range map[string]string{
		"":               fields,
		"0 9 * *":        fields,
		"0 0 9 * * *":    fields,
		"0 9 * * * 2027": fields,
		"@daily":         fields,
		"@every 5m":      fields,

		"@daily 9 * * *":               "minute field" + form,
		"? 9 * * *":                    "minute field" + form,
		"5/10 * * * *":                 "minute field" + form,
		"*,5 * * * *":                  "minute field" + form,
		"5,*/10 * * * *":               "minute field" + form,
		"*-5 * * * *":                  "minute field" + form,
		"*/ * * * *":                   "minute field" + form,
		"*/5/2 * * * *":                "minute field" + form,
		"0-30/5/2 * * * *":             "minute field" + form,
		"0-10-20 * * * *":              "minute field" + form,
		"-5 * * * *":                   "minute field" + form,
		"+5 * * * *":                   "minute field" + form,
		"1.5 * * * *":                  "minute field" + form,
		"1, * * * *":                   "minute field" + form,
		",1 * * * *":                   "minute field" + form,
		"1,,2 * * * *":                 "minute field" + form,
		"0\t9 * * * *":                 "minute field" + form,
		"\u0663 * * * *":               "minute field" + form,
		"0 9am * * *":                  "hour field" + form,
		"0 mon * * *":                  "hour field" + form,
		"0 9 ? * mon":                  "day of month field" + form,
		"0 9 L * *":                    "day of month field" + form,
		"0 9 15W * *":                  "day of month field" + form,
		"0 9 LW * *":                   "day of month field" + form,
		"0 9 * january *":              "month field" + form,
		"0 9 * mon *":                  "month field" + form,
		"0 9 * * 5L":                   "day of week field" + form,
		"0 9 * * mon#2":                "day of week field" + form,
		"0 9 * * monday":               "day of week field" + form,
		"0 9 * * ?":                    "day of week field" + form,
		"60 * * * *":                   "minute field" + value,
		"0-60 * * * *":                 "minute field" + value,
		"0 24 * * *":                   "hour field" + value,
		"0 9 0 * *":                    "day of month field" + value,
		"0 9 32 * *":                   "day of month field" + value,
		"0 9 * 0 *":                    "month field" + value,
		"0 9 * 13 *":                   "month field" + value,
		"0 9 * * 8":                    "day of week field" + value,
		"0 18446744073709551616 * * *": "hour field" + value,
		"30-10 * * * *":                "minute field" + down,
		"0 22-6 * * *":                 "hour field" + down,
		"0 9 * nov-feb *":              "month field" + down,
		"0 9 * * sat-sun":              "day of week field" + down,
		"*/0 * * * *":                  "minute field" + step,
		"0-30/0 * * * *":               "minute field" + step,
		"0 */00 * * *":                 "hour field" + step,

		"0 9 30 2 *":    noDay,
		"0 9 31 4,6 *":  noDay,
		"0 9 30-31 2 *": noDay,
		"0 9 */2 * mon": both,
		"0 9 */1 * mon": both,
		"0 9 1 * */2":   both,
		"0 9 */2 * */2": both,
		"0 9 30 2 */2":  both,
	} {
		fault, ok := checkSchedule(schedule)
		if ok {
			t.Errorf("%q is accepted", schedule)
			continue
		}
		if !strings.Contains(fault.Message, want) {
			t.Errorf("%q: %q, want %q", schedule, fault.Message, want)
		}
		if fault.Hint == "" {
			t.Errorf("%q has no hint", schedule)
		}
		if _, ok := normalSchedule(schedule); ok {
			t.Errorf("%q has times", schedule)
		}
	}
}

// Schedules in one group run at the same times, and in two groups at others.
func TestNormalSchedule(t *testing.T) {
	groups := [][]string{
		{"0 9 * * 0", "0 9 * * 7", "0 9 * * 0,7", "0 9 * * sun", "00 09 * * SUN", " 0  9 * * 7-7"},
		{"0 9 * * *", "0 9 1-31 * *", "0 9 */1 * *", "0 9 * 1-12 *", "0 9 * * 0-6", "0 9 * * 1-7", "0 9 * * */1", "0 9 1-31 * mon", "0 9 1 * 0-6"},
		{"0 9 1 * mon", "0 9 1,1 * 1"},
		{"0 9 * * mon", "0 9 * jan-dec 1-1"},
		{"0 9 * 2 mon", "0 9 30 2 mon", "0 9 30,31 feb 1"},
		{"0 9 * 2 *", "0 9 1-29 2 *", "0 9 1-31 2 mon"},
		{"0 9 1-28 2 *"},
		{"0 9 31 5 *", "0 9 31 4,5 *"},
		{"0 9 31 5 mon"},
		{"0 9 31 4,5 mon"},
		{"0 9 1 * *"},
		{"0,30 9 * * *", "*/30 9 * * *", "0-59/30 9 * * *", "30,0 9 * * *"},
		{"0 */2 * * *", "0 0-23/2 * * *"},
		{"0 9 * * */2", "0 9 * * 0,2,4,6", "0 9 * * 0-6/2"},
		{"0 9 * * 1,3,5,7", "0 9 * * 1-7/2"},
	}
	seen := map[scheduleTimes]string{}
	for _, group := range groups {
		first, ok := normalSchedule(group[0])
		if !ok {
			t.Fatalf("%q is refused", group[0])
		}
		if other, ok := seen[first]; ok {
			t.Errorf("%q and %q are one schedule", group[0], other)
		}
		seen[first] = group[0]
		for _, schedule := range group[1:] {
			if times, ok := normalSchedule(schedule); !ok || times != first {
				t.Errorf("%q and %q are two schedules: %+v, %+v (accepted: %v)", group[0], schedule, first, times, ok)
			}
		}
	}
}

// A fault's words are one of a fixed set, whatever text the schedule holds.
func TestScheduleFaultsRepeatNothing(t *testing.T) {
	const marker = "zqxmarker"
	for _, broken := range []string{"M", "M 9 * * *", "0 M * * *", "0 9 M * *", "0 9 * M *", "0 9 * * M", "0 9 * * 1-M", "*/M * * * *", "0-5/M * * * *"} {
		fault, ok := checkSchedule(strings.ReplaceAll(broken, "M", marker))
		if ok {
			t.Errorf("%q is accepted", broken)
		}
		if text := strings.ToLower(fault.Message + fault.Hint); strings.Contains(text, marker) {
			t.Errorf("%q: the words hold the marker: %+v", broken, fault)
		}
		if other, _ := checkSchedule(strings.ReplaceAll(broken, "M", "other")); other != fault {
			t.Errorf("%q: the words change with the text: %+v, %+v", broken, fault, other)
		}
	}
}

func FuzzSchedule(f *testing.F) {
	for _, s := range []string{"0 9 1 * mon", "0 9 30 2 *", "*/5 0-6/2 1,2 jan-mar *", "@daily", "? L W # -"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, schedule string) {
		fault, ok := checkSchedule(schedule)
		if ok != (fault == scheduleFault{}) {
			t.Fatalf("accepted %v with %+v", ok, fault)
		}
		times, _ := normalSchedule(schedule)
		if ok && (times.minutes == 0 || times.hours == 0 || times.months == 0 || times.days|times.weekdays == 0) {
			t.Fatalf("an accepted schedule never runs: %+v", times)
		}
	})
}
