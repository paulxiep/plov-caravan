package resolve

import (
	"iter"
	"slices"
)

// List is a list that can be read and not changed. Many fixes of one call share a
// long one, such as the ids of all entries, and none can change it for the others
// or for the facts it came from. Its items are texts and other plain values.
type List[T any] struct{ items []T }

// listOf makes a list of some items. It holds them where they are, so nothing may
// write to them any more.
func listOf[T any](items ...T) List[T] { return List[T]{items} }

// All gives the items in their order.
func (l List[T]) All() iter.Seq[T] { return slices.Values(l.items) }

// Len returns how many there are.
func (l List[T]) Len() int { return len(l.items) }

// At returns the item at an index from 0, which must be below Len.
func (l List[T]) At(i int) T { return l.items[i] }
