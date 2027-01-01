package composefile

import (
	"strconv"
	"strings"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

// maxFindings is the most findings that are returned. Reading stops at the next one.
const maxFindings = bound.Most

// problem is something a finding is about.
type problem int

const (
	badYAML problem = iota
	nothing
	moreDocuments
	tooLarge
	tooDeep
	repeatedKey
	keyNotText
	keyTag
	badMerge
	cycle
	failed
	otherTag
	tagInOverride
	wantsMap
	wantsList
	wantsText
	wantsTextOrMap
	wantsTextOrList
	wantsMapOrList
	badPort
	badHost
	hostRangeDown
	unequalRanges
	noTarget
	badCount
	badMode
	twoCounts
	badAssignment
	noName
	badRequired
	noPath
)

// words holds the message and the hint of each problem. They are fixed: a compose file
// may hold secrets, so no finding repeats anything of it.
var words = map[problem]struct{ message, hint string }{
	badYAML:         {"the compose file is not well-formed YAML", "check the file from this place on, or a little before it: a quote or a bracket that is not closed is noticed only later"},
	nothing:         {"the compose file holds nothing", "a compose file is a map that has its services under the key services"},
	moreDocuments:   {"the compose file goes on after the end of its one document", "keep the services in this file as a single document"},
	tooLarge:        {"the compose file is larger than 4 MiB, or comes to more than 100,000 values or merges, or 32 MiB of keys, once its aliases are followed", "make the file smaller, or its keys shorter, or use its aliases fewer times"},
	tooDeep:         {"lists and maps are nested more than 64 levels deep in the compose file", "write what stands here with fewer levels"},
	repeatedKey:     {"a key is written twice in one map", "a map has each key once"},
	keyNotText:      {"a key is not a string", "a key is a string, and one that looks like a number, a date, true, false or null is in quotes"},
	keyTag:          {"a key, or what a merge key brings in, has a YAML tag", "keys and the values of << are written without a tag, the word that starts with !"},
	badMerge:        {"the value of << is not a map or a list of maps", "<< takes a map, an alias of one, or a list of these"},
	cycle:           {"the value here contains itself", "an alias stands for a value that is complete without it"},
	failed:          {"Caravan failed to read the compose file, which is a fault in Caravan and not in the file", "report it, with the file if you can share it and it holds no secrets"},
	otherTag:        {"a value here has a YAML tag that is not read", "the tags that are read in a compose file are !reset and !override"},
	tagInOverride:   {"a value here has a YAML tag, and is inside a part with the tag !override", "Docker Compose applies no tag inside a part tagged !override, and reads what is written there: remove the tag here, or take the !override off"},
	wantsMap:        {"what stands here is not a map", "this place takes a map"},
	wantsList:       {"what stands here is not a list", "this place takes a list"},
	wantsText:       {"what stands here is not a text", "this place takes a text, and one that looks like a number, a date, true or false is in quotes"},
	wantsTextOrMap:  {"what stands here is neither a text nor a map", "this place takes a text or a map"},
	wantsTextOrList: {"what stands here is neither a text nor a list", "this place takes a text or a list"},
	wantsMapOrList:  {"what stands here is neither a map nor a list", "this place takes a map, or a list of items NAME=value"},
	badPort:         {"what stands here is not a container port", "a container port is a number from 1 to 65535 in decimal digits with no zero before them, or in the short form a range such as 3000-3005, and its protocol is tcp, udp or sctp"},
	badHost:         {"what stands before the container port is not an address and a port of the host", "the short form is [ADDRESS:][PORT]:CONTAINER, where the address is an IP address, in brackets or not, and the port a number or a range"},
	hostRangeDown:   {"the range of ports of the host here goes down", "a range is written from its lower port to its higher one, such as 8080-8082"},
	unequalRanges:   {"the range of the host and that of the container are not equally wide", "a range of container ports takes a range of as many ports of the host, or none: 8080-8081:80-81, or 80-81 alone"},
	noTarget:        {"the port here states no container port", "a port written as a map has its container port under the key target"},
	badCount:        {"what stands here is not a number of replicas", "a number of replicas is 0 or more, in decimal digits with no zero before them"},
	badMode:         {"what stands here is not a deploy mode", "a deploy mode is a word such as replicated or global"},
	twoCounts:       {"scale and deploy.replicas state two different numbers", "keep one of the two, or state the same number in both"},
	badAssignment:   {"an item of the list here has no = with a value after its name", "an item is written NAME=value"},
	noName:          {"an item here has no name", "a name stands before the value"},
	badRequired:     {"what stands here is neither true nor false", "required is true or false"},
	noPath:          {"the environment file here has no path", "an environment file written as a map has its path under the key path"},
}

// faults gives the problem of each fault of the layer below.
var faults = map[load.FaultKind]problem{
	load.FaultText:           badYAML,
	load.FaultEmpty:          nothing,
	load.FaultMoreDocuments:  moreDocuments,
	load.FaultTooLarge:       tooLarge,
	load.FaultTooDeep:        tooDeep,
	load.FaultRepeatedKey:    repeatedKey,
	load.FaultKeyNotText:     keyNotText,
	load.FaultTag:            keyTag,
	load.FaultMerge:          badMerge,
	load.FaultCycle:          cycle,
	load.FaultLibraryFailure: failed,
}

// maxPointers is what the pointers of all findings may come to, in bytes. The name of a
// service can be as long as the file. The layer below has the same limit.
const maxPointers = 32 << 20

// report adds a finding at the part being read. The first one beyond maxFindings, or
// whose pointer would take them past maxPointers, is not kept, and ends the reading.
func (r *reader) report(what problem, at Position) {
	if r.stopped {
		return
	}
	length := 0
	for _, token := range r.path {
		length += len("/") + len(token)
	}
	if len(r.found) == maxFindings || r.pointers+length > maxPointers {
		r.stopped, r.cut = true, true
		return
	}
	d := diag.New(diag.ComposeSyntax, words[what].message)
	d.Hint, d.Line, d.Column = words[what].hint, at.Line, at.Column
	if len(r.path) > 0 {
		d.Pointer = "/" + strings.Join(r.path, "/")
	}
	r.found = append(r.found, d)
	r.pointers += length
}

// goesOn holds the faults after which the layer below reads on. When it stopped at one
// of them, that was because of how much it had found, and no fault says so.
var goesOn = map[load.FaultKind]bool{
	load.FaultRepeatedKey: true, load.FaultKeyNotText: true, load.FaultTag: true,
	load.FaultMerge: true, load.FaultCycle: true,
}

// collect turns what the layer below found since the last time into findings. Only
// their kinds and positions come from there.
func (r *reader) collect(w *load.Written) {
	found := w.Faults()
	for _, f := range found {
		r.report(faults[f.Kind], f.At)
	}
	if w.Stopped() && !r.stopped {
		r.stopped = true
		r.cut = len(found) > 0 && goesOn[found[len(found)-1].Kind]
	}
}

var escapeToken = strings.NewReplacer("~", "~0", "/", "~1")

// at reads something one token further down.
func (r *reader) at(token string, read func()) {
	if r.unnamed {
		read()
		return
	}
	r.path = append(r.path, escapeToken.Replace(token))
	read()
	r.path = r.path[:len(r.path)-1]
}

// atName reads what stands under a name the author chose. A name whose text may be that
// of a value elsewhere is not shown, and the pointer stops before it.
func (r *reader) atName(m load.WrittenMember, read func()) {
	if !m.Shared {
		r.at(m.Name, read)
		return
	}
	r.unnamed = true
	read()
	r.unnamed = false
}

func (r *reader) atItem(i int, read func()) { r.at(strconv.Itoa(i), read) }
