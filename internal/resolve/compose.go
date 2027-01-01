package resolve

import (
	"fmt"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/diag"
)

// ComposeFile is the project's compose file as the caller read it.
type ComposeFile struct {
	Name string // for the findings about its text
	Data []byte
}

// composeRules read the compose file. They run for each selected target, and only
// when there is a file and it could be read.
var composeRules = []func(*check, *TargetFacts){
	servicesOfEntries,
	servicesOfPeers,
}

// compose is the compose file of one call, with what was found out about the
// services of entries. That does not depend on the target, so it is found out
// once.
type compose struct {
	file     *composefile.File
	included bool   // the file includes others, whose services it does not show
	names    string // the services of the file, to be told where one is missing

	verdicts map[string]serviceVerdict
	// troubled are the entries with something wrong, once a target without a map of
	// entries has asked for them.
	troubled []string
	searched bool
}

// readCompose reads the compose file, and passes on what is wrong with its text.
// The findings of the reader stand in that file and not in the definition.
func (c *check) readCompose() {
	if c.in.Compose == nil {
		return
	}
	file, found, stopped := composefile.Read(c.in.Compose.Name, c.in.Compose.Data)
	// The reader stops at its limit.
	c.stopped = c.stopped || stopped
	for i, d := range found {
		if !c.work.take(workOfFinding) {
			return
		}
		c.findings = append(c.findings, Finding{Code: diag.ComposeSyntax, Subject: Subject{Kind: OfCompose}, Pointer: d.Pointer, occurrence: i + 1, Diagnostic: d})
	}
	if file == nil {
		return
	}
	// Each service is looked at once, for the names that a finding about a missing one
	// tells.
	if !c.work.take(file.ServiceCount()) {
		return
	}
	_, included := file.Include()
	c.compose = &compose{file: file, included: included, verdicts: map[string]serviceVerdict{}}
	c.compose.names = namesOf(file.Services())
}

// namesOf lists the services of a file, unless they are too many to be of use. The
// name of one whose text stands in more than one place is not told.
func namesOf(services []composefile.Service) string {
	if len(services) == 0 {
		return "it has none"
	}
	var shown []string
	for _, s := range services {
		if !s.NameShared() {
			shown = append(shown, s.Name())
		}
	}
	if len(services) > maxListed || len(shown) == 0 {
		return fmt.Sprintf("it has %d", len(services))
	}
	if hidden := len(services) - len(shown); hidden > 0 {
		return fmt.Sprintf("it has %s, and %d more", list(shown, "and"), hidden)
	}
	return "it has " + list(shown, "and")
}

// composeRequired: a target whose containers come from the compose file has one.
func composeRequired(c *check, t *TargetFacts) {
	if c.in.Compose != nil || !c.work.take(1+len(t.entries)+len(t.wagons)) {
		return
	}
	var why string
	switch {
	case t.runtime == definition.RuntimeDockerCompose:
		why = "is made from a compose file"
	case c.placesContainer(t):
		why = "places something as a container, which is built from a service of the compose file"
	default:
		return
	}
	c.raise(diag.ComposeRequired, t.id, Subject{Kind: OfTarget, ID: t.id, Part: "compose"}, value(at("targets", t.id)),
		fmt.Sprintf("%s %s, and there is none", c.words.the(OfTarget, t.id), why),
		advice{rule: `each entry that runs as a container has a service of its own id in the compose file, which "compose" names`})
}

func (c *check) placesContainer(t *TargetFacts) bool {
	if !t.entriesStated && len(t.entryIDs) > 0 {
		return true
	}
	for id := range t.entries {
		if p, _ := t.EntryPlacement(id).Get(); p == definition.EntryContainer {
			return true
		}
	}
	for id := range t.wagons {
		if p, _ := t.WagonPlacement(id).Get(); p == definition.WagonContainer {
			return true
		}
	}
	return false
}
