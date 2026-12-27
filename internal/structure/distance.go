package structure

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"
)

// nearest returns the word of known that written was likely meant to be, or ""
// when none is close enough.
//
// The distance counts the letters added, left out or replaced, and the pairs of
// neighbours swapped. Letter case does not count, nor does "-" for "_". A word is
// close enough at a distance of a third of its length, at least 1 and at most 3.
// Of the words at the smallest distance, one in preferred comes first, and then
// the first in byte order.
func nearest(written string, known, preferred []string) string {
	best, at := "", 0
	for _, k := range known {
		limit := min(max(utf8.RuneCountInString(k)/3, 1), 3)
		// The first test spares a very long key the count, which takes time in
		// proportion to its length.
		if len(written) > utf8.UTFMax*(len(k)+limit) {
			continue
		}
		d := distance(fold(written), fold(k))
		if d > limit {
			continue
		}
		if best == "" || cmp.Or(
			cmp.Compare(d, at),
			-compareBool(slices.Contains(preferred, k), slices.Contains(preferred, best)),
			cmp.Compare(k, best),
		) < 0 {
			best, at = k, d
		}
	}
	return best
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func fold(s string) []rune {
	return []rune(strings.ReplaceAll(strings.ToLower(s), "-", "_"))
}

// distance is the edit distance of a and b in which a swap of two neighbours is
// one edit, and no letter is edited twice.
func distance(a, b []rune) int {
	// Three rows of the table: those of i-2, i-1 and i letters of a.
	var before []int
	last := make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row := make([]int, len(b)+1)
		row[0] = i
		for j := 1; j <= len(b); j++ {
			replaced := last[j-1]
			if a[i-1] != b[j-1] {
				replaced++
			}
			row[j] = min(last[j]+1, row[j-1]+1, replaced)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				row[j] = min(row[j], before[j-2]+1)
			}
		}
		before, last = last, row
	}
	return last[len(b)]
}

// slip returns the listed value that written is a slip of, or "". A wrong guess
// between values can change what a definition means, so this is narrower than
// nearest: the two differ in letter case, or in "-" for "_", or else in one edit
// and the value has five letters or more. Where two values are as near, none is
// returned.
func slip(written string, listed []string) string {
	found := ""
	for _, v := range listed {
		if len(written) > utf8.UTFMax*(len(v)+1) {
			continue
		}
		d := distance(fold(written), fold(v))
		if d == 0 {
			return v
		}
		if d > 1 || utf8.RuneCountInString(v) < 5 {
			continue
		}
		if found != "" {
			return ""
		}
		found = v
	}
	return found
}
