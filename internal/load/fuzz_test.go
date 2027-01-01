package load

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func FuzzDefinition(f *testing.F) {
	files := fixtures(f)
	for _, name := range names(files) {
		f.Add(files[name])
	}
	accepted := corpus(f, "schema/accept")
	for _, name := range names(accepted) {
		f.Add(accepted[name])
	}
	f.Fuzz(func(t *testing.T, data []byte) { loadTwice(t, data) })
}

// TestMutations reads changed fixtures, the same ones in every run, so that an
// ordinary test run also looks at texts nobody wrote.
func TestMutations(t *testing.T) {
	t.Parallel()
	const perFile = 50
	pieces := []string{"&a ", "*a", "<<: ", "!!str ", "---\n", "...\n", "{", "}", "[", "]", ": ", ", ", "\n", "\r", "\t", "  ", "- ", "? ", "# ", "\"", "'", "\\", "|", ">", "%YAML 1.1\n", "\x00", "\xff", "é", "\ufeff", "1e400", "010", "caravan", "by-id", "resources:\n", "null"}
	files := fixtures(t)
	random := rand.New(rand.NewPCG(1, 2))
	for _, name := range names(files) {
		original := files[name]
		for range perFile {
			data := slices.Clone(original)
			for range 1 + random.IntN(4) {
				at := random.IntN(len(data) + 1)
				switch random.IntN(3) {
				case 0: // remove a few bytes
					data = slices.Delete(data, at, min(at+1+random.IntN(8), len(data)))
				case 1: // put a piece in
					data = slices.Insert(data, at, []byte(pieces[random.IntN(len(pieces))])...)
				case 2: // repeat a part somewhere else
					part := slices.Clone(data[at:min(at+1+random.IntN(24), len(data))])
					data = slices.Insert(data, random.IntN(len(data)+1), part...)
				}
			}
			func() {
				defer func() {
					if p := recover(); p != nil || t.Failed() {
						t.Fatalf("%s changed to %q: %v", name, data, p)
					}
				}()
				loadTwice(t, data)
			}()
		}
	}
}
