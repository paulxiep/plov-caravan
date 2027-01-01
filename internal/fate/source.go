package fate

import "github.com/paulxiep/caravan/internal/structure"

// KeyHint returns the source of hints for the keys and the words of the format from
// before there was a version, in a definition that states one. It serves one definition.
func KeyHint() structure.KeyHint {
	var hints *Hints
	return func(asked structure.Asked) (hint, key string) {
		if hints == nil {
			hints = HintsOf(asked.Value, asked.Plain)
		}
		hints.Returned(asked.Returned)
		return hints.Hint(asked.Pointer, asked.Advise)
	}
}
