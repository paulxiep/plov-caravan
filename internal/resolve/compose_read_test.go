package resolve

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/diag"
)

// faultsOfCompose returns the findings of a call about the text of the compose file,
// and how many notices of a cut are among the others.
func faultsOfCompose(t *testing.T, got Result) (faults diag.Diagnostics, notices int) {
	t.Helper()
	for _, d := range got.Diagnostics {
		switch d.Code {
		case diag.ComposeSyntax.String():
			faults = append(faults, d)
		case diag.DefinitionFindingsCut.String():
			notices++
		default:
			t.Errorf("a finding that is not about the text of the compose file: %s", diag.Diagnostics{d}.Text())
		}
	}
	return faults, notices
}

// Each fault of the compose file is a finding of the call, also where two of them have
// one pointer and the same words: the reader does not show a key below "environment",
// so two values there differ in nothing but where they stand.
func TestEveryFaultOfTheComposeFileIsKept(t *testing.T) {
	d := loaded(t, head+"entries: {a: {}}\n"+local)
	for _, c := range []struct{ faults, kept, notices int }{{2, 2, 0}, {bound.Most, bound.Most, 0}, {bound.Most + 1, bound.Most - 1, 1}} {
		text := "services:\n  a:\n    image: x\n    environment:\n"
		for i := range c.faults {
			text += fmt.Sprintf("      KEY%d: []\n", i)
		}
		got := Check(d, Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte(text)}}, EveryTarget())
		faults, notices := faultsOfCompose(t, got)
		if len(faults) != c.kept || notices != c.notices {
			t.Errorf("%d faults: got %d of them and %d notices, want %d and %d", c.faults, len(faults), notices, c.kept, c.notices)
			continue
		}
		// The first is on line 5, and each of the others on the line after the one before.
		for i, f := range faults {
			if f.File != "compose.yaml" || f.Line != 5+i || f.Column != 7 || f.Pointer != "/services/a/environment" {
				t.Errorf("%d faults: number %d is at %s:%d:%d %s", c.faults, i+1, f.File, f.Line, f.Column, f.Pointer)
				break
			}
		}
		// A notice that the reader stopped gives no number of what is not shown.
		for _, n := range got.Diagnostics {
			if n.Code == diag.DefinitionFindingsCut.String() && strings.ContainsAny(n.Message, "0123456789") {
				t.Errorf("%d faults: the notice gives a number: %s", c.faults, n.Message)
			}
		}
	}
}

// What the reader of the compose file finds is what the call says about that file:
// as many findings, each at its place, in the order they are reported in.
func TestFaultsOfTheComposeFileAreTheReaders(t *testing.T) {
	d := loaded(t, head+"entries: {a: {}}\n"+local)
	for _, c := range []struct {
		name, text string
		// same says that the reader finds two faults that are equal in every member.
		faults int
		same   bool
	}{
		{"two values below one key", "services:\n  a:\n    image: x\n    environment:\n      A: []\n      B: []\n", 2, false},
		{"two arguments of a build", "services:\n  a:\n    image: x\n    build:\n      context: .\n      args:\n        - '=one'\n        - '=two'\n", 2, false},
		{"two arguments on one line", "services: {a: {image: x, build: {context: ., args: ['=one', '=two']}}}\n", 2, false},
		{"one text read at two places", "services:\n  a:\n    image: x\n    environment:\n      - &v []\n      - *v\n", 2, true},
		{"one text read at three places", "services:\n  a:\n    image: x\n    environment:\n      - &v []\n      - *v\n      - *v\n", 3, true},
		{"one text read in two services", "x-e: &e {K: []}\nservices:\n  a:\n    image: x\n    environment: *e\n  b:\n    image: x\n    environment: *e\n", 2, false},
		{"faults of two kinds at one place", "services:\n  a:\n    image: x\n    ports: [&p 'x:y:z', *p]\n    environment: [&v [], *v]\n", 4, false},
	} {
		in := Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte(c.text)}}
		_, read, stopped := composefile.Read(in.Compose.Name, in.Compose.Data)
		if len(read) != c.faults || stopped {
			t.Errorf("%s: the reader finds %d faults, and the case is about %d:\n%s", c.name, len(read), c.faults, read.Text())
			continue
		}
		if same := read[0] == read[1]; same != c.same {
			t.Errorf("%s: the first two faults of the reader are equal: %t, and the case wants %t", c.name, same, c.same)
		}
		got := Check(d, in, EveryTarget())
		faults, notices := faultsOfCompose(t, got)
		want := slices.Clone(read)
		want.Sort()
		if !slices.Equal(faults, want) || notices != 0 || len(got.Findings) != len(read) {
			t.Errorf("%s: got %d findings and %d notices:\n%s\nthe reader found:\n%s", c.name, len(got.Findings), notices, faults.Text(), want.Text())
		}
		// The same call gives the same list.
		if again := Check(d, in, EveryTarget()); !slices.Equal(again.Diagnostics, got.Diagnostics) {
			t.Errorf("%s: a second call gives another list", c.name)
		}
	}
}

// Two findings of a rule that are equal in every member stay one, whatever the
// reader's are.
func TestEqualFindingsOfARuleAreOne(t *testing.T) {
	f := Finding{Code: diag.ComposeSyntax, Subject: Subject{Kind: OfCompose}, Pointer: "/services/a/environment", Diagnostic: diag.New(diag.ComposeSyntax, "x")}
	first, second := f, f
	first.occurrence, second.occurrence = 1, 2
	if got := ordered([]Finding{f, f}); len(got) != 1 {
		t.Errorf("two equal findings of a rule are %d", len(got))
	}
	if got := ordered([]Finding{second, first}); len(got) != 2 || got[0].occurrence != 1 {
		t.Errorf("two findings of a reader are %d, the first with the place %d", len(got), got[0].occurrence)
	}
}

// Faults at one position, as the uses of one text are, stay in the order the reader
// made them in: the twelfth item of a list is not before the third.
func TestFaultsAtOnePositionKeepTheirOrder(t *testing.T) {
	d := loaded(t, head+"entries: {a: {}}\n"+local)
	text := "services:\n  a:\n    image: x\n    ports: [&p 'x:y:z'" + strings.Repeat(", *p", 11) + "]\n"
	got := Check(d, Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte(text)}}, EveryTarget())
	faults, _ := faultsOfCompose(t, got)
	if len(faults) != 12 || len(got.Findings) != 12 {
		t.Fatalf("got %d faults and %d findings:\n%s", len(faults), len(got.Findings), got.Diagnostics.Text())
	}
	for i, f := range faults {
		if want := fmt.Sprintf("/services/a/ports/%d", i); f.Pointer != want || got.Findings[i].Pointer != want || f.Line != faults[0].Line || f.Column != faults[0].Column {
			t.Errorf("number %d is %s at %d:%d, and as a finding %s, want %s at the first one's position", i+1, f.Pointer, f.Line, f.Column, got.Findings[i].Pointer, want)
		}
	}
}
