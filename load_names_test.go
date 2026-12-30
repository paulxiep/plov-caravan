package caravan_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
)

// The tests here hold the public call to what it says of small files in which the setting
// names of two things meet, or in which a name is empty.

const (
	namesHead = "name: s\nentries: {api: {uses: [first, second]}}\n"
	namesTail = "targets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"
	cachesOf  = "name: s\nentries: {api: {uses: [c,d,key]}}\n"
	version   = "caravan: '0.1'\n"

	emptyNames = namesHead + "secrets: {first: {from: env, name: '', path: LEFT}, second: {from: env, name: '', path: RIGHT}}\n" + namesTail
)

// refusedNames loads a text that must give no value.
func refusedNames(t *testing.T, text string) caravan.Diagnostics {
	t.Helper()
	d, ds := loadText(text)
	if d != nil {
		t.Errorf("it gives a definition, diagnostics %+v", ds)
	}
	return ds
}

// hintAt returns the hint of the one finding with a code and a pointer.
func hintAt(t *testing.T, ds caravan.Diagnostics, code, pointer string) string {
	t.Helper()
	var hints []string
	for _, d := range ds {
		if d.Code == code && d.Pointer == pointer {
			hints = append(hints, d.Hint)
		}
	}
	if len(hints) != 1 {
		t.Fatalf("%d findings %s at %s, want one, of %+v", len(hints), code, pointer, ds)
	}
	return hints[0]
}

// loadsSilently requires a value and nothing said of it.
func loadsSilently(t *testing.T, text string) {
	t.Helper()
	if d, ds := loadText(text); d == nil || len(ds) != 0 {
		t.Errorf("a definition: %t, diagnostics %+v of\n%s", d != nil, ds, text)
	}
}

// TestLoadNamesOfSecretsRenamedInEitherOrder: two secrets with names of their own are each
// offered the new key, and following both by hand, in either order, ends in a definition.
func TestLoadNamesOfSecretsRenamedInEitherOrder(t *testing.T) {
	const text = namesHead + "secrets: {first: {from: env, path: LEFT}, second: {from: env, path: RIGHT}}\n" + namesTail
	written := map[string]string{"first": "LEFT", "second": "RIGHT"}
	for _, order := range [][]string{{"first", "second"}, {"second", "first"}} {
		current := text
		for done := range order {
			ds := refusedNames(t, current)
			if len(ds) != 1+len(order)-done {
				t.Errorf("%q after %d: diagnostics %+v", order, done, ds)
			}
			for _, id := range order[done:] {
				if hint := hintAt(t, ds, "fate.renamed", "/secrets/"+id+"/path"); hint != `rename "path" to "name"` {
					t.Errorf("%q after %d: the hint of %q is %q", order, done, id, hint)
				}
			}
			id := order[done]
			current = strings.Replace(current, "path: "+written[id], "name: "+written[id], 1)
		}
		loadsSilently(t, version+current)
	}
}

// TestLoadNamesOfAnotherSecretAreNotToBeStated: a secret has the old name of the type of
// two caches, so no hint says to state that name for a cache, and each says who has it.
func TestLoadNamesOfAnotherSecretAreNotToBeStated(t *testing.T) {
	ds := refusedNames(t, cachesOf+"resources: {c: {type: cache}, d: {type: cache}}\nsecrets: {key: {from: env, name: REDIS_URL}}\n"+namesTail)
	for _, d := range ds {
		if strings.Contains(d.Hint, "state the name in") {
			t.Errorf("the hint at %q says to state the name: %q", d.Pointer, d.Hint)
		}
	}
	for _, id := range []string{"c", "d"} {
		hint := hintAt(t, ds, "fate.default-changed", "/resources/"+id)
		for _, want := range []string{"already gets that name from", `the secret "key"`} {
			if !strings.Contains(hint, want) {
				t.Errorf("the hint of %q does not contain %q: %q", id, want, hint)
			}
		}
	}
}

// TestLoadNamesStatedTwiceInTheNewFormat: a file of this format in which a cache and a
// secret state one name loads. This call reads the structure alone; a doubled name is for a
// later layer to refuse.
func TestLoadNamesStatedTwiceInTheNewFormat(t *testing.T) {
	loadsSilently(t, version+cachesOf+"resources: {c: {type: cache, settings: {url: REDIS_URL}}, d: {type: cache}}\nsecrets: {key: {from: env, name: REDIS_URL}}\n"+namesTail)
}

// TestLoadNamesEmptyAreNotToBeKept: an empty name beside a path is not a name to keep, and
// each secret is told to write under the new key what the old one says.
func TestLoadNamesEmptyAreNotToBeKept(t *testing.T) {
	ds := refusedNames(t, emptyNames)
	for _, d := range ds {
		if strings.Contains(d.Hint, `to keep "name"`) {
			t.Errorf("the hint at %q says to keep the empty name: %q", d.Pointer, d.Hint)
		}
	}
	for _, id := range []string{"first", "second"} {
		hint := hintAt(t, ds, "fate.renamed", "/secrets/"+id+"/path")
		if want := `write under "name" what "path" says`; !strings.Contains(hint, want) {
			t.Errorf("the hint of %q does not contain %q: %q", id, want, hint)
		}
	}
}

// TestLoadNamesEmptyInTheNewFormat: the same secrets in a file of this format. The empty
// names are refused, and no hint of "path" says to keep one.
func TestLoadNamesEmptyInTheNewFormat(t *testing.T) {
	ds := refusedNames(t, version+emptyNames)
	want := []string{
		"definition.invalid-name\t/secrets/first/name", "definition.unknown-key\t/secrets/first",
		"definition.invalid-name\t/secrets/second/name", "definition.unknown-key\t/secrets/second",
	}
	if got := asListed(ds); !sameLines(got, want) {
		t.Errorf("diagnostics %q, want %q", got, want)
	}
	for _, id := range []string{"first", "second"} {
		if hint := hintAt(t, ds, "definition.unknown-key", "/secrets/"+id); strings.Contains(hint, `to keep "name"`) {
			t.Errorf("the hint of %q says to keep the empty name: %q", id, hint)
		}
	}
}

// TestLoadNamesEmptyAlone: empty names with nothing beside them are refused by the schema.
func TestLoadNamesEmptyAlone(t *testing.T) {
	ds := refusedNames(t, version+namesHead+"secrets: {first: {from: env, name: ''}, second: {from: env, name: ''}}\n"+namesTail)
	want := []string{"definition.invalid-name\t/secrets/first/name", "definition.invalid-name\t/secrets/second/name"}
	if got := asListed(ds); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("diagnostics %q, want %q", got, want)
	}
}
