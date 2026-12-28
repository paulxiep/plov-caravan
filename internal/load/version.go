package load

import (
	"encoding/json"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

// Version is the class of the version a definition states. A text refused for a
// fault elsewhere still has the class of its version, when that was read.
type Version int

const (
	// VersionUnknown is the class of a text refused without a version being read.
	VersionUnknown Version = iota
	// VersionAbsent is a map without the key caravan, and nothing else at fault.
	VersionAbsent
	// VersionCurrent is the version this Caravan reads.
	VersionCurrent
	// VersionOther is a string that is not that version.
	VersionOther
	// VersionNotString is a value that is not a string.
	VersionNotString
)

const (
	versionKey     = "caravan"
	currentVersion = "0.1"
)

// version classifies the version a tree states, and reports one that cannot be
// read. It runs before the value is checked in any other way, since what is
// right in a definition depends on its version.
func (r *reading) version(tree any, root *node) Version {
	object, _ := tree.(map[string]any)
	stated, ok := object[versionKey]
	switch {
	case !ok && len(r.found) > 0:
		return VersionUnknown // the key may be what was at fault
	case !ok:
		return VersionAbsent
	}
	at, tied := root.members[versionKey].Value, root.members[versionKey].tiedValue
	r.path, r.own = []string{versionKey}, []bool{true}
	switch s, isString := stated.(string); {
	case !isString:
		const rule = `the version is a string, and the one this Caravan reads is "` + currentVersion + `"`
		hint := rule
		// Quotes keep what the author wrote, and mend the fault only where that is the
		// version read. Any other value may stand for any version. The number has to be
		// written as the version is: the value of .1 is the same, and its text is not.
		if stated == json.Number(currentVersion) && !r.respelled {
			hint = inQuotes(currentVersion, true)
		}
		r.report(diag.DefinitionVersionNotString, at, "the version is not a string", told(tied, hint, rule))
		return VersionNotString
	case s != currentVersion:
		const reads = `the version it reads is "` + currentVersion + `"`
		message := "this Caravan does not read the version that the definition states"
		// Another version is the one value the reader repeats, since an author has to see
		// which one Caravan took it for.
		if text := display.Written(Places{root: root}.Own).Value(pointer(r.path), quote(s)); text.Shown() {
			message = "this Caravan does not read version " + text.String() + " of the definition"
		}
		r.report(diag.DefinitionUnsupportedVersion, at, message, told(tied, reads, reads))
		return VersionOther
	}
	return VersionCurrent
}
