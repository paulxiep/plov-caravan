package composefile

import "github.com/paulxiep/caravan/internal/load"

// memory holds what was made of the scalars of a file. Aliases can use one long text
// many thousand times, and looking through it for each use would take minutes.
type memory[T any] map[load.WrittenID]T

// recall returns what look makes of the text of a scalar, and calls it only the first
// time that the scalar is used. The bytes looked at have a limit, and past it the zero
// value is returned and nothing more is read.
func recall[T any](r *reader, m *memory[T], p load.WrittenPart, look func(text string) T) T {
	made, known := (*m)[p.ID()]
	if known {
		return made
	}
	if !p.Look() {
		r.collect(r.written)
		return made
	}
	if *m == nil {
		*m = memory[T]{}
	}
	made = look(p.Text())
	(*m)[p.ID()] = made
	return made
}
