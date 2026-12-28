package resolve

import (
	_ "embed"
	"strings"
	"sync"
)

// The names of the time zones, in two lists of one name a line, where a line
// that begins with # is a comment. The first is written by
// tools/verify/zone-list.sh from the IANA database in the Go toolchain that
// builds Caravan. The second is kept by hand: it holds the names that a later
// release of the database no longer has, so that a definition which states one
// stays good.
var (
	//go:embed zones/generated.txt
	generatedZones string
	//go:embed zones/retained.txt
	retainedZones string
)

// zoneNames holds each listed name under its lower-case spelling. No two names
// of the lists differ only in letter case, which a test holds them to.
var zoneNames = sync.OnceValue(func() map[string]string { return readZones(generatedZones, retainedZones) })

func readZones(lists ...string) map[string]string {
	names := map[string]string{}
	for _, list := range lists {
		for line := range strings.Lines(list) {
			if name := strings.TrimSpace(line); name != "" && name[0] != '#' {
				names[strings.ToLower(name)] = name
			}
		}
	}
	return names
}

// zoneKnown says whether a name is a time zone that a schedule may state. It
// reads a list compiled into the program, and nothing of the machine.
func zoneKnown(name string) bool {
	listed, ok := zoneSpelling(name)
	return ok && listed == name
}

// zoneSpelling returns the listed name that is spelled like name but for the
// case of its letters, and whether there is one.
func zoneSpelling(name string) (string, bool) {
	listed, ok := zoneNames()[strings.ToLower(name)]
	return listed, ok
}
