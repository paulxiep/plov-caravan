package resolve

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// mostLinks is more fixes, each of what the one before led to, than any thing needs.
const mostLinks = 8

// link is a definition on the way of a chain, with the finding that the next fix is for.
type link struct {
	tree  string
	about standing
}

// chained makes a fix and then, for as long as a fix leads to something, each fix of what
// it led to. It fails where a definition comes back with the same finding, and where a fix
// undoes the one before it, whatever that one is for. It returns how many fixes it made
// after the first.
func (s start) chained(t *testing.T, about Finding, f Fix) (int, error) {
	t.Helper()
	return s.branches(t, about, f, nil)
}

func (s start) branches(t *testing.T, about Finding, f Fix, way []link) (int, error) {
	t.Helper()
	here := link{string(asJSON(t, s.tree)), standingOf(about)}
	for _, l := range way {
		if l == here {
			return 0, fmt.Errorf("the fixes lead back to where they began: %s", about.Diagnostic.Text())
		}
	}
	if way = append(way[:len(way):len(way)], here); len(way) > mostLinks {
		return 0, errors.New("the fixes lead on and on")
	}
	next, err := s.made(t, f)
	if err != nil {
		return 0, err
	}
	moved := moves(s.tree, f)
	before, now := after(s.found, moved), map[standing]int{}
	for _, g := range next.found {
		now[standingOf(g)]++
	}
	steps := 0
	for _, g := range next.found {
		for _, fix := range g.Fixes {
			for _, one := range tried(t, next.in, fix) {
				if tree, fault := edit.Apply(next.tree, one.Edits...); fault == nil && undoes(s.tree, next.tree, tree, f.Edits) {
					return steps, fmt.Errorf("the fix %+v undoes %+v: %s", one.Edits, f.Edits, g.Diagnostic.Text())
				}
				if at := standingOf(g); now[at] <= before[at] {
					continue // it was there before
				}
				if err := next.follow(t, g, one, nil); err != nil {
					return steps, fmt.Errorf("after %+v, the fix %+v: %w", f.Edits, one.Edits, err)
				}
				more, err := next.branches(t, g, one, way)
				if steps += 1 + more; err != nil {
					return steps, err
				}
			}
		}
	}
	return steps, nil
}

// undoes says whether a part that the first edits changed is as it was before them. An
// item of a list is looked at with its list, since the others move.
func undoes(before, between, after any, first []edit.Edit) bool {
	for _, e := range first {
		pointer := e.Pointer
		if i := strings.LastIndexByte(pointer, '/'); i > 0 {
			if _, err := strconv.Atoi(pointer[i+1:]); err == nil {
				pointer = pointer[:i]
			}
		}
		was, is, then := partOf(before, pointer), partOf(between, pointer), partOf(after, pointer)
		if !reflect.DeepEqual(was, is) && reflect.DeepEqual(was, then) {
			return true
		}
	}
	return false
}

// partOf returns what a tree has at a pointer, and a value that no tree has where there is
// nothing.
func partOf(tree any, pointer string) any {
	for _, token := range strings.Split(pointer, "/")[1:] {
		token = strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
		switch in := tree.(type) {
		case map[string]any:
			value, ok := in[token]
			if !ok {
				return struct{}{}
			}
			tree = value
		case []any:
			i, err := strconv.Atoi(token)
			if err != nil || i >= len(in) {
				return struct{}{}
			}
			tree = in[i]
		default:
			return struct{}{}
		}
	}
	return tree
}

// A fix that gives back what the one before took away is found, and so is a pair of fixes
// that lead to each other.
func TestFollowedFixesThatTurnBack(t *testing.T) {
	const pointer = "/seams/Billing/interface"
	text := calledOn("kt: {path: app, language: kotlin}", "{provider: web, interface: billing, callers: [kt]}", onApart)
	from := startOf(t, head+text, Inputs{Compose: composeFor(loaded(t, head+text))})
	// Nothing finds the interface at fault here, so the test does.
	about := Finding{Subject: Subject{OfWagon, "Billing", "interface"}, Pointer: pointer}
	from.found = append(from.found, about)
	_, err := from.chained(t, about, Fix{Edits: []edit.Edit{{Action: edit.Remove, Pointer: pointer}}})
	if err != nil {
		t.Fatalf("another text in place of the first is no return: %v", err)
	}
	next, err := from.made(t, Fix{Edits: []edit.Edit{{Action: edit.Remove, Pointer: pointer}}})
	if err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string]bool{"billing": true, "other": false} {
		tree, fault := edit.Apply(next.tree, edit.Edit{Action: edit.Set, Pointer: pointer, Value: value})
		if fault != nil {
			t.Fatal(*fault)
		}
		if got := undoes(from.tree, next.tree, tree, []edit.Edit{{Action: edit.Remove, Pointer: pointer}}); got != want {
			t.Errorf("%s in its place undoes it: %t", value, got)
		}
	}
	way := []link{{string(asJSON(t, from.tree)), standingOf(about)}}
	if _, err := from.branches(t, about, Fix{}, way); err == nil || !strings.Contains(err.Error(), "where they began") {
		t.Errorf("a definition that comes back is not found: %v", err)
	}
}
