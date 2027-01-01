package edit

// Frozen is a map or a list of a tree that nothing can change. Many edits can have
// the same one as their value: Apply writes a copy of it.
type Frozen struct{ value any }

// Freeze returns a value for an edit that nothing can change. It is a copy of a map
// or a list, and a scalar as it is. A map or a list that holds something no tree can
// hold gives a value that Apply refuses.
func Freeze(value any) any {
	switch value.(type) {
	case map[string]any, []any:
		copied, ok := clone(value)
		if !ok {
			copied = refused{}
		}
		return Frozen{copied}
	}
	return value
}

// refused is a value that no tree can hold.
type refused struct{}

// Copy returns the map or the list. The caller may change what it gets.
func (f Frozen) Copy() any {
	copied, _ := clone(f.value)
	return copied
}
