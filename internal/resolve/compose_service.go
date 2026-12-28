package resolve

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
)

// serviceState is what the file shows of the service of an entry. There is one for
// each service: the first that holds, in this order.
type serviceState int

const (
	serviceFine      serviceState = iota
	serviceMissing                // the file lacks it
	serviceIncluded               // an included file could have it, and the entry is no singleton
	serviceUnlimited              // it is not shown to run once, and the entry is a singleton
)

// serviceVerdict is what is wrong with the service of an entry.
type serviceVerdict struct {
	state    serviceState
	absent   bool // the file does not show the service
	replicas composefile.Replicas
	remedy   []edit.Edit // for replicas, the change to the compose file
	act      string      // the same in words
	ports    []portVerdict
}

func (v serviceVerdict) fine() bool { return v.state == serviceFine && len(v.ports) == 0 }

// verdict judges the service of an entry.
func (c *check) verdict(entry string) serviceVerdict {
	if v, ok := c.compose.verdicts[entry]; ok {
		return v
	}
	triggers := c.d.Entries[entry].Triggers
	if !c.work.take(1 + len(triggers)) {
		return serviceVerdict{}
	}
	var v serviceVerdict
	singleton, decided := c.facts.entries[entry].Singleton.Get()
	service, there := c.compose.file.Service(entry)
	switch {
	case !there && !c.compose.included:
		v = serviceVerdict{state: serviceMissing, absent: true}
	case !decided && !there:
		// Whether one instance is the limit is a fault of its own.
		v = serviceVerdict{absent: true}
	case !there && singleton:
		v = serviceVerdict{state: serviceUnlimited, absent: true}
	case !there:
		v = serviceVerdict{state: serviceIncluded, absent: true}
	default:
		// None is no more than one.
		r := service.Replicas()
		if singleton && (r.State == composefile.ReplicasUnsettled || r.State == composefile.ReplicasOther && r.Count > 1) {
			v.state, v.replicas = serviceUnlimited, r
			v.remedy = oneReplica(service)
			v.act = tellOneReplica(service, v.remedy)
		}
		if n := httpTriggers(triggers); n > 0 {
			if !c.work.take(workOfPorts(service.PortCount(), n)) {
				return serviceVerdict{}
			}
			v.ports = portsOf(triggers, service)
		}
	}
	c.compose.verdicts[entry] = v
	return v
}

// containers returns the entries that a target runs as containers and whose
// service has something wrong, sorted.
func (c *check) containers(t *TargetFacts) []string {
	if t.entriesStated {
		return slices.DeleteFunc(slices.Clone(t.entryIDs), func(id string) bool {
			placement, _ := t.EntryPlacement(id).Get()
			return placement != definition.EntryContainer || c.verdict(id).fine()
		})
	}
	// Every entry is a container. The entries are looked at once for all targets.
	if !c.compose.searched {
		c.compose.searched = true
		for _, id := range t.entryIDs {
			if !c.verdict(id).fine() {
				c.compose.troubled = append(c.compose.troubled, id)
			}
		}
	}
	return c.compose.troubled
}

// servicesOfEntries: an entry that runs as a container has a service of its id,
// with the port it listens on and, for a singleton, one replica.
func servicesOfEntries(c *check, t *TargetFacts) {
	if !c.work.take(1 + len(t.entries)) {
		return
	}
	for _, id := range c.containers(t) {
		v := c.verdict(id)
		c.service(t, id, v, Subject{Kind: OfEntry, ID: id, Part: "service"}, key(at("entries", id)),
			c.words.the(OfEntry, id)+" runs as a container on "+c.words.the(OfTarget, t.id))
		for _, p := range v.ports {
			if c.work.exhausted() {
				return
			}
			c.port(t, id, p)
		}
	}
}

// servicesOfPeers: a peer is built from the service of the wagon's provider, also
// where the provider's own entry is not on the target. It needs that service to be
// there and nothing more: its replicas and ports are those of the entry.
func servicesOfPeers(c *check, t *TargetFacts) {
	if !c.work.take(1 + len(t.wagons)) {
		return
	}
	told := map[string]bool{}
	for _, wagon := range t.peers() {
		provider, ok := c.facts.wagons[wagon].Provider.Get()
		if !ok || told[provider] {
			continue
		}
		told[provider] = true // one service, one finding
		if placement, _ := t.EntryPlacement(provider).Get(); placement == definition.EntryContainer || !c.verdict(provider).absent {
			continue
		}
		v := serviceVerdict{state: serviceMissing}
		if c.compose.included {
			v.state = serviceIncluded
		}
		c.service(t, provider, v, Subject{Kind: OfWagon, ID: wagon, Part: "service"}, key(at("seams", wagon)),
			fmt.Sprintf("on %s, %s is served by a container built from the service of its provider, %s",
				c.words.the(OfTarget, t.id), c.words.the(OfWagon, wagon), c.words.the(OfEntry, provider)))
	}
}

const serviceRule = `the service of an entry in the compose file has the entry's id`

// reasons says why a service is not shown to run once.
var reasons = map[composefile.Reason]string{
	composefile.ReasonVariable:   "a variable decides how it runs",
	composefile.ReasonGlobal:     `its "deploy.mode" runs a task on every node`,
	composefile.ReasonMode:       `its "deploy.mode" is not one that Caravan knows`,
	composefile.ReasonBothStated: `"scale" and "deploy.replicas" are both stated, and not both are numbers`,
	composefile.ReasonExtends:    `it has "extends", and what that brings in could decide how many run`,
	composefile.ReasonInclude:    "the file includes another, which could state how many run",
}

// replicaCount is one of the two places where a service states how many run.
type replicaCount struct {
	key string
	composefile.Number
}

func replicaCounts(service composefile.Service) []replicaCount {
	return []replicaCount{{"deploy.replicas", service.DeployReplicas()}, {"scale", service.Scale()}}
}

// inService is the pointer of a key of a service, whose parts have dots between them.
func inService(service, key string) string {
	pointer := at("services", service)
	if key == "" {
		return pointer
	}
	return pointer + at(strings.Split(key, ".")...)
}

// serviceEdits makes edits of one service of the compose file. Where the service or its
// "deploy" has no value, or is not there, an edit before gives it an empty map.
type serviceEdits struct {
	name    string
	service composefile.Service
	edits   []edit.Edit
}

func (e *serviceEdits) set(key string, v any) {
	outer := ""
	if i := strings.LastIndexByte(key, '.'); i >= 0 {
		outer = key[:i]
	}
	if key != "" && !e.service.Part(outer).Map && !e.made(outer) {
		e.set(outer, map[string]any{})
	}
	e.edits = append(e.edits, edit.Edit{Action: edit.Set, Pointer: inService(e.name, key), Value: v})
}

func (e *serviceEdits) made(key string) bool {
	return slices.ContainsFunc(e.edits, func(one edit.Edit) bool { return one.Pointer == inService(e.name, key) })
}

// resetTakesAway ends a hint about a part of the compose file with the tag !reset. An
// author who does what is asked for there sees the finding again.
const resetTakesAway = "the tag !reset is at or around this and takes away what is written here, so a change here has no effect while the tag stays"

// inCompose gives an advice what to do in the compose file, as edits and in words. There
// is nothing to do, and the advice says why after its rule, where one of the edits would
// write at a part that is reset, or at text that is read in another place too. Of the
// two the first is told: no change there would mend anything.
func (c *check) inCompose(a advice, remedy []edit.Edit, act string) advice {
	reset, shared := false, false
	for _, e := range remedy {
		p := c.compose.file.PartAt(e.Pointer)
		reset, shared = reset || p.Reset, shared || p.Shared
	}
	switch {
	case reset:
		a.elsewhere = a.rule + "; in the compose file, " + resetTakesAway
	case shared:
		a.elsewhere = a.rule + "; in the compose file, " + display.EditReachesFurther
	default:
		a.remedy, a.elsewhere = remedy, act
	}
	return a
}

// oneReplica is the change to the compose file after which it shows that a service runs
// no more than one replica, whatever leaves that open or is against it now: a number for
// each variable and for each that is above one, and the mode where it is another one or
// could be.
//
// Where the service has another source, as composefile.Service.OtherSource says, that can
// bring in "scale", "deploy.replicas" and "deploy.mode", so the service states all three
// itself. The two counts are the same number, since Docker Compose refuses two that differ.
func oneReplica(service composefile.Service) []edit.Edit {
	mode := service.Mode()
	_, _, other := service.OtherSource()
	itself := func(key string) bool {
		p := service.Part(key)
		return p.There && !p.Shared && !p.Reset
	}

	// A count of none stays, and two numbers are the same one.
	number, stated := 1, false
	for _, n := range replicaCounts(service) {
		stated = stated || n.Stated
		if n.Settled {
			number = min(n.Value, 1)
		}
	}
	setMode := mode.Stated && mode.Text != "replicated" || other && !(mode.Stated && itself("deploy.mode"))

	to := serviceEdits{name: service.Name(), service: service}
	for _, n := range replicaCounts(service) {
		set := n.Stated && !(n.Settled && n.Value == number)
		if other {
			set = set || !n.Stated || !itself(n.key)
		} else if n.key == "deploy.replicas" {
			set = set || setMode && !stated
		}
		if set {
			to.set(n.key, json.Number(strconv.Itoa(number)))
		}
	}
	if setMode {
		to.set("deploy.mode", "replicated")
	}
	return to.edits
}

// writtenAt returns what edits write at a key of a service, and whether they do.
func writtenAt(edits []edit.Edit, service, key string) (any, bool) {
	i := slices.IndexFunc(edits, func(e edit.Edit) bool { return e.Pointer == inService(service, key) })
	if i < 0 {
		return nil, false
	}
	return edits[i].Value, true
}

// stating says in words which counts and which mode edits write at a service.
func stating(edits []edit.Edit, service string) string {
	var states []string
	for _, key := range []string{"scale", "deploy.replicas", "deploy.mode"} {
		v, written := writtenAt(edits, service, key)
		if mode, ok := v.(string); ok {
			states = append(states, fmt.Sprintf("%q as %q", key, mode))
		} else if written {
			states = append(states, fmt.Sprintf("%q as %v", key, v))
		}
	}
	return join(states, "and")
}

// tellOneReplica says in words what the edits of oneReplica do.
func tellOneReplica(service composefile.Service, edits []edit.Edit) string {
	const place = "in the compose file, "
	written := func(key string) (any, bool) { return writtenAt(edits, service.Name(), key) }
	if _, _, other := service.OtherSource(); other {
		return place + "state " + stating(edits, service.Name()) + " on the service itself"
	}
	shared := false // the number that a variable is to have is text of another place too
	for _, n := range replicaCounts(service) {
		_, changed := written(n.key)
		shared = shared || n.Settled && n.Shared && !changed
	}
	mode := service.Mode()
	replicas, _ := written("deploy.replicas")
	_, setMode := written("deploy.mode")

	var acts []string
	for _, n := range replicaCounts(service) {
		v, changed := written(n.key)
		switch {
		case !changed || !n.Stated:
		case n.Settled:
			acts = append(acts, fmt.Sprintf("state one replica in %q", n.key))
		case shared:
			acts = append(acts, fmt.Sprintf("write the same number as the other in place of the variable in %q", n.key))
		default:
			acts = append(acts, fmt.Sprintf("write the number %v in place of the variable in %q", v, n.key))
		}
	}
	if setMode {
		one := `state "deploy.mode" as "replicated"`
		if mode.Stated && !mode.Literal {
			one = `write "replicated" in place of the variable in "deploy.mode"`
		}
		if replicas != nil && !service.DeployReplicas().Stated {
			one += ", with one replica"
		}
		acts = append(acts, one)
	}
	return place + strings.Join(acts, ", and ")
}

// declaring is the change that gives the compose file a service, which the author
// writes.
func (c *check) declaring(entry string) []edit.Edit {
	var out []edit.Edit
	if !c.compose.file.ServicesPart().Map {
		out = append(out, edit.Edit{Action: edit.Set, Pointer: at("services"), Value: map[string]any{}})
	}
	return append(out, edit.Edit{Action: edit.Set, Pointer: at("services", entry), Choose: true})
}

// declaringOnce is the change that gives the compose file a service that runs one
// replica, whatever an included file states for the service of that name.
func (c *check) declaringOnce(entry string) []edit.Edit {
	to := serviceEdits{name: entry, edits: c.declaring(entry)}
	to.set("scale", json.Number("1"))
	to.set("deploy.replicas", json.Number("1"))
	to.set("deploy.mode", "replicated")
	return to.edits
}

// service raises the one finding about the service of an entry, if it has any. The
// need says what on the target needs the service.
func (c *check) service(t *TargetFacts, entry string, v serviceVerdict, about Subject, p part, need string) {
	switch v.state {
	case serviceMissing:
		c.raise(diag.ComposeServiceMissing, t.id, about, p,
			fmt.Sprintf("%s, and the compose file has no service of that id: %s", need, c.compose.names),
			c.inCompose(advice{rule: serviceRule}, c.declaring(entry), "declare a service of that id in the compose file"))
	case serviceIncluded:
		c.raise(diag.ComposeUndecided, t.id, about, p,
			fmt.Sprintf(`%s, and the compose file shows no service of that id: one of the files it includes could have it, and Caravan does not read those`, need),
			advice{rule: serviceRule + ", and Caravan checks one that is declared in this file"})
	case serviceUnlimited:
		// It stands where it was decided that the entry is a singleton.
		about = Subject{Kind: OfEntry, ID: entry, Part: "replicas"}
		p = value(c.facts.entries[entry].Singleton.Origin().Pointer)
		message, act, remedy := "the compose file does not show that its service runs one replica: "+reasons[v.replicas.Reason], v.act, v.remedy
		switch {
		case v.absent:
			message = "the compose file does not show its service, which one of the files it includes could have, so that a limit of one replica is not shown"
			remedy = c.declaringOnce(entry)
			act = "declare the service in this file, with " + stating(remedy, entry)
		case v.replicas.State == composefile.ReplicasOther:
			message = "its service in the compose file runs more than one replica"
			if !v.replicas.Shared {
				message = fmt.Sprintf("its service in the compose file runs %d replicas", v.replicas.Count)
			}
		}
		c.raise(diag.ComposeReplicas, t.id, about, p, need+", and "+message,
			c.inCompose(advice{rule: "two instances of an entry that is a singleton or uses a volume never run at once"}, remedy, act))
	}
}
