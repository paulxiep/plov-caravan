package load

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestWrittenLibraryFailures puts a YAML library that fails in place of the real one,
// with a message that has text of the file in it. Nothing that ReadWritten returns may
// have that text, and what is wrong is still told by its kind.
//
// The control is the library's own error: the text is in it, so passing it on would show it.
func TestWrittenLibraryFailures(t *testing.T) {
	const marker = "hunter2"
	const text = "password: " + marker + "\n"
	library := newDecoder
	t.Cleanup(func() { newDecoder = library })

	works := func(n *yaml.Node) error { return yaml.Unmarshal([]byte("a: 1"), n) }
	fails := func(*yaml.Node) error { return errors.New("yaml: line 1: cannot read " + marker) }
	panics := func(*yaml.Node) error { panic("impossible: " + marker) }
	panicsWithError := func(*yaml.Node) error { panic(fmt.Errorf("impossible: %s", marker)) }
	for name, c := range map[string]struct {
		outcomes documents
		kind     FaultKind
	}{
		"an error":                          {documents{fails}, FaultText},
		"a panic":                           {documents{panics}, FaultLibraryFailure},
		"a panic with an error":             {documents{panicsWithError}, FaultLibraryFailure},
		"an error after the document":       {documents{works, fails}, FaultMoreDocuments},
		"a panic after the document":        {documents{works, panics}, FaultLibraryFailure},
		"a panic with an error, after that": {documents{works, panicsWithError}, FaultLibraryFailure},
	} {
		t.Run(name, func(t *testing.T) {
			newDecoder = func(data []byte) decoder {
				if string(data) != text {
					t.Errorf("the library is given %q", data)
				}
				d := slices.Clone(c.outcomes)
				return &d
			}
			w, part, ok := ReadWritten([]byte(text), TagNone)
			if ok || part != (WrittenPart{}) {
				t.Errorf("a part is returned: %+v", part)
			}
			for _, d := range w.y.found {
				if strings.Contains(d.Message+d.Hint, marker) {
					t.Errorf("the layer below keeps the marker: %+v", d)
				}
			}
			last := documents{c.outcomes[len(c.outcomes)-1]}
			if _, err := decode(&last); err == nil || !strings.Contains(err.Error(), marker) {
				t.Errorf("the control: the error is %v", err)
			}
			faults := w.Faults()
			if len(faults) != 1 || faults[0].Kind != c.kind {
				t.Errorf("faults %+v, want one of the kind %d", faults, c.kind)
			}
			if said := fmt.Sprintf("%#v %+v", faults, faults); strings.Contains(said, marker) {
				t.Errorf("the marker is in %s", said)
			}
			if again := w.Faults(); len(again) > 0 || len(w.y.found) > 0 {
				t.Errorf("after that there are the faults %+v", again)
			}
		})
	}

	// With the library itself the text is read, and is where a caller asks for it.
	newDecoder = library
	w, part, ok := ReadWritten([]byte(text), TagNone)
	if members := part.Members(); !ok || len(w.Faults()) > 0 || len(members) != 1 || members[0].Part.Text() != marker {
		t.Errorf("read %t, members %+v", ok, members)
	}
}
