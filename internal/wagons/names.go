package wagons

import (
	"fmt"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// nameFault returns the message of a declaration's wagons.name-invalid about
// the marker's own name, or "" for none. The own name is checked for its
// length; without a description it is the row's name and must also pass the
// language's check. A marker that states no name takes its
// description's, whose length is checked once the description is read.
func nameFault(lang source.Language, name string, described bool) string {
	if m := lengthFault(name); m != "" {
		return m
	}
	if !described && !lang.ValidName(name) {
		return fmt.Sprintf("the name %s is not a valid interface name", source.Quote(name))
	}
	return ""
}

// lengthFault returns the message of a wagons.name-invalid for a name longer
// than an interface name may be, or "" for none. The description reader sets
// no limit on a description's name, so the scan applies this one to it too.
func lengthFault(name string) string {
	if utf8.RuneCountInString(name) > source.MaxNameLength {
		return fmt.Sprintf("the interface name is longer than %d characters", source.MaxNameLength)
	}
	return ""
}

// mismatch returns the message of a declaration's wagons.name-mismatch, or ""
// when the marker states no name of its own or states the description's. An
// empty name is a stated one.
func mismatch(decl source.Declaration, described string) string {
	if decl.Unnamed || decl.Name == described {
		return ""
	}
	return fmt.Sprintf("the marker declares %s and its description names %s", source.Quote(decl.Name), source.Quote(described))
}
