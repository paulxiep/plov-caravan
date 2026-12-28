package display

import (
	"slices"
	"strings"
	"testing"
)

// notOwn is evidence that says no for some parts: "key " before a pointer stands
// for the key there, and a pointer alone for the scalar.
func notOwn(parts ...string) Evidence {
	return func(pointer string, onKey bool) bool {
		if onKey {
			pointer = "key " + pointer
		}
		return !slices.Contains(parts, pointer)
	}
}

func TestPointer(t *testing.T) {
	for _, tc := range []struct {
		pointer                 string
		written, built, changed string
	}{
		{"", "", "", ""},
		{"/name", "/name", "/name", "/name"},
		{"/entries/api/triggers/0/http/port", "/entries/api/triggers/0/http/port", "/entries/api/triggers/0/http/port", "/entries"},
		{"/entries/a~1b~0/path", "/entries/a~1b~0/path", "/entries/a~1b~0/path", "/entries"},
		// A key the format does not know is shown, and what is below it as well.
		{"/colour", "/colour", "/colour", ""},
		{"/colour/dark/0", "/colour/dark/0", "/colour/dark/0", ""},
		{"/entries/api/dockerfile", "/entries/api/dockerfile", "/entries/api/dockerfile", "/entries"},
		{"/entries/api/path/x", "/entries/api/path/x", "/entries/api/path/x", "/entries"},
		// Below a secret only the format's own keys are.
		{"/secrets", "/secrets", "/secrets", "/secrets"},
		{"/secrets/stripe", "/secrets/stripe", "/secrets/stripe", "/secrets"},
		{"/secrets/Not An Id", "/secrets/Not An Id", "/secrets/Not An Id", "/secrets"},
		{"/secrets/stripe/name", "/secrets/stripe/name", "/secrets/stripe/name", "/secrets"},
		{"/secrets/stripe/path", "/secrets/stripe", "/secrets/stripe", "/secrets"},
		{"/secrets/stripe/path/name", "/secrets/stripe", "/secrets/stripe", "/secrets"},
		{"/secrets/stripe/name/x", "/secrets/stripe/name", "/secrets/stripe/name", "/secrets"},
		{"/secrets/stripe/0", "/secrets/stripe", "/secrets/stripe", "/secrets"},
	} {
		for name, got := range map[string][2]string{
			"written": {Written(notOwn()).Pointer(tc.pointer), tc.written},
			"built":   {Built().Pointer(tc.pointer), tc.built},
			"changed": {Changed().Pointer(tc.pointer), tc.changed},
			// Without evidence there is no more than of a changed value.
			"no evidence": {Written(nil).Pointer(tc.pointer), tc.changed},
			"zero":        {View{}.Pointer(tc.pointer), tc.changed},
		} {
			if got[0] != got[1] {
				t.Errorf("%s: %q becomes %q, want %q", name, tc.pointer, got[0], got[1])
			}
		}
	}
}

// TestPointerOfSharedKeys: the first written key that is not the place's own ends
// the pointer. A key the format names does not, wherever it was written.
func TestPointerOfSharedKeys(t *testing.T) {
	const at = "/entries/api/triggers/0/http/old"
	for _, tc := range []struct{ shared, want string }{
		{"key /entries", at},
		{"key /entries/api", "/entries"},
		{"key /entries/api/triggers", at},
		// Evidence that says no for the key says that it is one, and no number of an item.
		{"key /entries/api/triggers/0", "/entries/api/triggers"},
		{"key /entries/api/triggers/0/http", at},
		{"key " + at, "/entries/api/triggers/0/http"},
		{"/entries/api", at},
	} {
		if got := Written(notOwn(tc.shared)).Pointer(at); got != tc.want {
			t.Errorf("without %q: %q, want %q", tc.shared, got, tc.want)
		}
	}
}

func TestKey(t *testing.T) {
	for _, tc := range []struct {
		pointer, key             string
		own, shared, bld, change bool
	}{
		{"/entries", "entries", true, true, true, true},
		{"/entries/api", "api", true, false, true, false},
		{"/entries/a~1b~0", "a/b~", true, false, true, false},
		{"/entries/api/path", "path", true, true, true, true},
		{"/entries/api/triggers/3", "3", true, false, true, false},
		{"/entries/api/uses/4711", "4711", true, false, true, false},
		{"/seams/Billing/callers/4929123456789012", "4929123456789012", true, false, true, false},
		{"/entries/api/triggers/x", "x", true, false, true, false},
		{"/entries/api/triggers/01", "01", true, false, true, false},
		{"/entries/api/dockerfile", "dockerfile", true, false, true, false},
		{"/secrets/stripe", "stripe", true, false, true, false},
		{"/secrets/stripe/from", "from", true, true, true, true},
		{"/secrets/stripe/path", "", false, false, false, false},
		{"/secrets/stripe/path/from", "", false, false, false, false},
		{"/secrets/stripe/from/env", "", false, false, false, false},
		{"", "", false, false, false, false},
	} {
		no := func(string, bool) bool { return false }
		for name, c := range map[string]struct {
			view View
			want bool
		}{
			"own": {Written(notOwn()), tc.own}, "shared": {Written(no), tc.shared},
			"built": {Built(), tc.bld}, "changed": {Changed(), tc.change},
		} {
			got := c.view.Key(tc.pointer)
			if got.Shown() != c.want || got.Shown() && got.String() != tc.key || !got.Shown() && got != (Text{}) {
				t.Errorf("%s: the key at %q is %+v, want %t", name, tc.pointer, got, c.want)
			}
		}
	}
}

func TestValue(t *testing.T) {
	for _, tc := range []struct {
		pointer string
		open    bool
	}{
		{"", true}, {"/name", true}, {"/caravan", true}, {"/entries/api", true}, {"/entries/api/uses/0", true},
		{"/resources/db/settings/url", true}, {"/targets/a/region", true},
		{"/secrets", false}, {"/secrets/stripe", false}, {"/secrets/stripe/from", false}, {"/secrets/stripe/id", false},
		{"/secrets/stripe/name", false}, {"/secrets/stripe/path", false}, {"/secrets/stripe/path/x/0", false},
		// A key the format does not know, or a value deeper than the format goes.
		{"/password", false}, {"/entries/api/environment/KEY", false}, {"/name/x", false}, {"/entries/api/uses/x", false},
	} {
		for name, c := range map[string]struct {
			view View
			want bool
		}{
			"own": {Written(notOwn()), tc.open}, "shared": {Written(notOwn(tc.pointer)), false},
			"no evidence": {Written(nil), false}, "built": {Built(), tc.open}, "changed": {Changed(), false},
		} {
			got := c.view.Value(tc.pointer, `"text"`)
			if got.Shown() != c.want || (got.String() == `"text"`) != c.want || strings.Contains(got.String(), "text") != c.want {
				t.Errorf("%s: the value at %q is %+v, want %t", name, tc.pointer, got, c.want)
			}
		}
	}
}

// TestWithheldTextIsGone: a Text that is withheld does not hold what it withholds,
// so that no way of printing it can tell.
func TestWithheldTextIsGone(t *testing.T) {
	v := Written(notOwn())
	for _, got := range []Text{v.Key("/secrets/stripe/hunter2"), v.Value("/secrets/stripe/from", "hunter2")} {
		if got != (Text{}) {
			t.Errorf("%+v", got)
		}
	}
}
