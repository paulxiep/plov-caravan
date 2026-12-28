package composefile

import (
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

// readWritten starts the reading. A test puts a function that fails in its place, and
// must not be a parallel one, since others read with it.
var readWritten = load.ReadWritten

// Read reads the bytes of a compose file. The name goes into the findings and may be
// empty; no file is opened.
//
// It returns a file or at least one finding, never both, and at most 100 findings.
// stopped says that there was more to find than is returned: reading was given up at the
// first fault beyond those 100, or earlier where the faults lie under very long keys. How
// many more there are is not known, and it is for the caller to say so. A finding that
// ends the reading by itself, such as one about a limit, does not set it.
func Read(name string, data []byte) (file *File, found diag.Diagnostics, stopped bool) {
	r := &reader{}
	defer func() {
		if recover() != nil {
			// What was raised may hold a text of the file, so nothing is said of it.
			*r = reader{}
			r.report(failed, Position{})
			file = nil
		}
		if len(r.found) > 0 {
			file = nil
		}
		for i := range r.found {
			r.found[i].File = name
		}
		r.found.Sort()
		found, stopped = r.found, r.cut
	}()
	return r.read(data), nil, false
}

// read reads the bytes. What it returns is good only when there are no findings.
func (r *reader) read(data []byte) *File {
	written, root, ok := readWritten(data, load.TagReset)
	r.written = written
	r.collect(written)
	if !ok {
		return nil
	}
	return r.file(root)
}

// reader is the state of one call of Read.
type reader struct {
	written *load.Written
	found   diag.Diagnostics
	path    []string // the tokens of the pointer of the part being read, escaped
	// unnamed says that the pointer goes no further, since a name on the way is not shown.
	unnamed bool
	stopped bool // nothing more is read
	cut     bool // that is because of how much was found

	pointers int // what the pointers of the findings come to, in bytes
	// What was made of each scalar, so that one used many times is looked at once.
	entries     memory[Entry]
	itemEntries memory[Entry]
	assignments memory[assignment]
	literals    memory[bool]
	holdings    memory[holding]
	numbers     memory[Number]
	shortPorts  [2]memory[shortPort] // by PortSource
}

// standing is what the tag of a part makes of it.
type standing int

const (
	present    standing = iota
	takenAway           // it has the tag !reset
	unreadable          // it has a tag that is not read
	sealed              // it has a tag, and is inside a part with the tag !override
)

// standingOf decides for every part that is looked at whether it is there. Only it and kindOf
// ask for a tag.
//
// Docker Compose goes by the tags first, and after that by the merge keys. What has the tag
// !reset is taken out of its map or list, so that a merge key can bring in the same key; the
// layer below does that, see load.ReadWritten. What has the tag !override keeps its value,
// and no tag is applied inside it: a !reset there takes nothing away, unless it is in a map
// defined elsewhere, where it has been applied already. What would be read there is hardly
// ever what was meant, so a tag there is a finding.
func standingOf(p load.WrittenPart) standing {
	switch tag := p.Tag(); {
	case tag == load.TagNone:
		return present
	case p.Inside(load.TagOverride):
		return sealed
	case tag == load.TagReset:
		return takenAway
	case tag == load.TagOther:
		return unreadable
	}
	return present
}

// kindOf returns the kind of a part. Nothing else in this package asks for it.
//
// To Docker Compose a scalar with the tag !override is a text, whatever it looks like: with
// "extends: !override null" a service extends the one named null. So it states something
// also where it is written as nothing. Where a number is wanted, the text is read as any other.
func kindOf(p load.WrittenPart) load.WrittenKind {
	kind := p.Kind()
	if kind != load.WrittenMap && kind != load.WrittenList && p.Tag() == load.TagOverride {
		return load.WrittenText
	}
	return kind
}

// kept says whether a part is there. A tag that is not read, or that stands where none is
// applied, is reported.
func (r *reader) kept(p load.WrittenPart) bool {
	switch standingOf(p) {
	case takenAway:
		return false
	case unreadable:
		r.report(otherTag, p.Place().Value)
		return false
	}
	return r.applied(p)
}

// applied says whether a part has no tag where none is applied, and reports one that has.
func (r *reader) applied(p load.WrittenPart) bool {
	if standingOf(p) == sealed {
		r.report(tagInOverride, p.Place().Value)
		return false
	}
	return true
}

// states says whether a part is there and has a value.
func (r *reader) states(p load.WrittenPart) bool {
	return r.kept(p) && kindOf(p) != load.WrittenNull
}

// members reads the members of a map that are not taken away, each in its turn. What is at
// fault in the map itself is reported at the map. The others are given to gone, when it is
// not nil. Where a merge key brings in the same key, gone gets the one that is taken away
// before read gets the other.
func (r *reader) members(p load.WrittenPart, read func(load.WrittenMember), gone func(name string, was Part)) {
	members := p.Members()
	r.collect(r.written)
	for _, m := range members {
		if r.stopped {
			return
		}
		if standingOf(m.Part) != takenAway {
			read(m)
		} else if gone != nil {
			gone(m.Name, Part{There: true, Reset: true, Shared: m.Part.Shared()})
		}
	}
}

// items reads the items of a list that are not reset, each at its own pointer. An item
// with no value is given like any other.
func (r *reader) items(p load.WrittenPart, read func(load.WrittenPart)) {
	items := p.Items()
	r.collect(r.written)
	for i, item := range items {
		if r.stopped {
			return
		}
		r.atItem(i, func() {
			if r.kept(item) {
				read(item)
			}
		})
	}
}

// field reads a part at its key, when it states anything.
func (r *reader) field(m load.WrittenMember, read func(load.WrittenPart)) {
	r.at(m.Name, func() {
		if r.states(m.Part) {
			read(m.Part)
		}
	})
}

func (r *reader) file(root load.WrittenPart) *File {
	f := &File{byName: map[string]*service{}}
	switch {
	case !r.states(root):
		if len(r.found) == 0 {
			r.report(nothing, root.Place().Value)
		}
	case kindOf(root) != load.WrittenMap:
		r.report(wantsMap, root.Place().Value)
	}
	if len(r.found) > 0 {
		return f
	}
	f.root = partOf(root)
	r.members(root, func(m load.WrittenMember) {
		switch m.Name {
		case "include":
			r.field(m, func(p load.WrittenPart) {
				if kindOf(p) != load.WrittenList || len(p.Items()) > 0 {
					f.include = p.Place()
				}
				r.collect(r.written)
			})
		case "services":
			if !f.all.Reset {
				f.all = partOf(m.Part)
			}
			r.field(m, func(p load.WrittenPart) { r.services(f, p) })
		}
	}, func(name string, was Part) {
		if name == "services" {
			f.all = was
		}
	})
	// The key include can stand after the services.
	for _, s := range f.services {
		s.include = f.include
	}
	return f
}

func (r *reader) services(f *File, p load.WrittenPart) {
	if kindOf(p) != load.WrittenMap {
		r.report(wantsMap, p.Place().Value)
		return
	}
	r.members(p, func(m load.WrittenMember) {
		s := &service{name: m.Name, shared: m.Shared, at: m.Part.Place()}
		r.atName(m, func() { r.service(s, m.Part) })
		f.services = append(f.services, s)
		f.byName[s.name] = s
	}, func(name string, was Part) {
		if f.reset == nil {
			f.reset = map[string]Part{}
		}
		f.reset[name] = was
	})
}

// fields says how each key of a service that is kept is read.
var fields = map[string]func(*reader, *service, load.WrittenPart){
	"build":       func(r *reader, s *service, p load.WrittenPart) { s.build = r.build(p) },
	"image":       func(r *reader, s *service, p load.WrittenPart) { s.image = r.text(p) },
	"env_file":    func(r *reader, s *service, p load.WrittenPart) { s.envFiles = r.envFiles(p) },
	"environment": func(r *reader, s *service, p load.WrittenPart) { s.environment = r.environment(p) },
	"deploy":      func(r *reader, s *service, p load.WrittenPart) { r.deploy(s, p) },
	"scale":       func(r *reader, s *service, p load.WrittenPart) { s.scale = r.number(p, badCount) },
	"extends":     func(_ *reader, s *service, p load.WrittenPart) { s.extends = p.Place() },
	"ports": func(r *reader, s *service, p load.WrittenPart) {
		s.ports = append(r.ports(p, FromPorts), s.ports...)
	},
	"expose": func(r *reader, s *service, p load.WrittenPart) {
		s.ports = append(s.ports, r.ports(p, FromExpose)...)
	},
}

func (r *reader) service(s *service, p load.WrittenPart) {
	s.keep("", p)
	if !r.states(p) {
		return
	}
	if kindOf(p) != load.WrittenMap {
		r.report(wantsMap, p.Place().Value)
		return
	}
	r.members(p, func(m load.WrittenMember) {
		s.keep(m.Name, m.Part)
		s.keys = append(s.keys, Key{Name: m.Name, At: m.Part.Place().Key})
		if read, kept := fields[m.Name]; kept {
			r.field(m, func(p load.WrittenPart) { read(r, s, p) })
		} else {
			// The name of the key may be the author's own, so the finding is at the service.
			r.applied(m.Part)
		}
	}, s.gone)
	if s.scale.Settled && s.replicas.Settled && s.scale.Value != s.replicas.Value {
		r.at("scale", func() { r.report(twoCounts, s.scale.At.Value) })
	}
}

func (r *reader) build(p load.WrittenPart) Build {
	b := Build{At: p.Place()}
	switch kindOf(p) {
	case load.WrittenText:
		b.Form, b.Context = BuildContext, r.text(p)
	case load.WrittenMap:
		b.Form = BuildMap
		r.members(p, func(m load.WrittenMember) {
			switch m.Name {
			case "context":
				r.field(m, func(p load.WrittenPart) { b.Context = r.text(p) })
			case "dockerfile":
				r.field(m, func(p load.WrittenPart) { b.Dockerfile = r.text(p) })
			case "target":
				r.field(m, func(p load.WrittenPart) { b.Target = r.text(p) })
			case "additional_contexts":
				r.field(m, func(p load.WrittenPart) { b.AdditionalContexts = r.contexts(p) })
			case "args":
				r.field(m, func(p load.WrittenPart) { b.Args = r.args(p) })
			}
		}, nil)
	default:
		r.report(wantsTextOrMap, p.Place().Value)
	}
	return b
}

// pairs reads a map whose keys are the author's own, or a list of items NAME=value. No
// finding inside has a pointer below it.
func (r *reader) pairs(p load.WrittenPart, member func(load.WrittenMember), item func(load.WrittenPart)) {
	switch kindOf(p) {
	case load.WrittenMap:
		r.members(p, func(m load.WrittenMember) {
			if m.Name == "" {
				r.report(noName, m.Part.Place().Key)
				return
			}
			if r.applied(m.Part) {
				member(m)
			}
		}, nil)
	case load.WrittenList:
		items := p.Items()
		r.collect(r.written)
		for _, i := range items {
			switch at := i.Place(); {
			case r.stopped:
				return
			case !r.kept(i):
			case kindOf(i) != load.WrittenText:
				r.report(wantsText, at.Value)
			case i.Text() == "" || i.Text()[0] == '=':
				r.report(noName, at.Value)
			default:
				item(i)
			}
		}
	default:
		r.report(wantsMapOrList, p.Place().Value)
	}
}

func (r *reader) contexts(p load.WrittenPart) []Context {
	var out []Context
	r.pairs(p, func(m load.WrittenMember) {
		if value := r.text(m.Part); value.Stated {
			out = append(out, Context{m.Name, value})
		}
	}, func(p load.WrittenPart) {
		a := recall(r, &r.assignments, p, assign)
		value := Scalar{Text: a.value, Stated: true, Literal: a.literal, Shared: p.Shared(), At: p.Place()}
		switch {
		case !a.known:
			value.Text, value.Literal = p.Text(), false
			out = append(out, Context{"", value})
		case !a.assigned:
			r.report(badAssignment, p.Place().Value)
		default:
			out = append(out, Context{a.name, value})
		}
	})
	return out
}

// args reads the names of the arguments. Their values are not looked at.
func (r *reader) args(p load.WrittenPart) []Arg {
	var out []Arg
	r.pairs(p, func(m load.WrittenMember) {
		out = append(out, Arg{m.Name, m.Part.Place().Key})
	}, func(p load.WrittenPart) {
		a := recall(r, &r.assignments, p, assign)
		if !a.known {
			a.name = ""
		}
		out = append(out, Arg{a.name, p.Place().Key})
	})
	return out
}

var entryKinds = map[load.WrittenKind]Kind{
	load.WrittenText: KindText, load.WrittenInteger: KindInteger, load.WrittenFloat: KindFloat,
	load.WrittenBool: KindBool, load.WrittenDate: KindDate,
}

func (r *reader) environment(p load.WrittenPart) []Entry {
	var out []Entry
	add := func(e Entry, at Place) {
		e.At = at
		out = append(out, e)
	}
	r.pairs(p, func(m load.WrittenMember) {
		if !r.kept(m.Part) {
			return
		}
		at := m.Part.Place()
		if kindOf(m.Part) == load.WrittenNull {
			add(Entry{Name: m.Name, Kind: KindNull, Form: Bare}, at)
			return
		}
		kind, ok := entryKinds[kindOf(m.Part)]
		if !ok {
			r.report(wantsText, at.Value)
			return
		}
		e := recall(r, &r.entries, m.Part, valueEntry)
		e.Name, e.Kind = m.Name, kind
		add(e, at)
	}, func(p load.WrittenPart) {
		add(recall(r, &r.itemEntries, p, itemEntry), p.Place())
	})
	return out
}

func (r *reader) envFiles(p load.WrittenPart) []EnvFile {
	var out []EnvFile
	switch kindOf(p) {
	case load.WrittenText:
		return []EnvFile{{Path: r.text(p)}}
	case load.WrittenList:
		r.items(p, func(item load.WrittenPart) {
			switch kindOf(item) {
			case load.WrittenText:
				out = append(out, EnvFile{Path: r.text(item)})
			case load.WrittenMap:
				if e, ok := r.envFile(item); ok {
					out = append(out, e)
				}
			default:
				r.report(wantsTextOrMap, item.Place().Value)
			}
		})
	default:
		r.report(wantsTextOrList, p.Place().Value)
	}
	return out
}

func (r *reader) envFile(p load.WrittenPart) (EnvFile, bool) {
	var e EnvFile
	wrong := len(r.found)
	r.members(p, func(m load.WrittenMember) {
		switch m.Name {
		case "path":
			r.field(m, func(p load.WrittenPart) { e.Path = r.text(p) })
		case "required":
			r.field(m, func(p load.WrittenPart) { e.Required = r.required(p) })
		}
	}, nil)
	if len(r.found) > wrong {
		return e, false
	}
	if !e.Path.Stated {
		r.report(noPath, p.Place().Value)
	}
	return e, e.Path.Stated
}

func (r *reader) required(p load.WrittenPart) Required {
	kind, text := kindOf(p), p.Text()
	switch {
	case kind != load.WrittenBool && kind != load.WrittenText:
	case strings.EqualFold(text, "true"):
		return RequiredYes
	case strings.EqualFold(text, "false"):
		return RequiredNo
	case r.holds(p) == hasVariable:
		return RequiredNotSettled
	}
	r.report(badRequired, p.Place().Value)
	return RequiredNotSettled
}

func (r *reader) deploy(s *service, p load.WrittenPart) {
	if kindOf(p) != load.WrittenMap {
		r.report(wantsMap, p.Place().Value)
		return
	}
	r.members(p, func(m load.WrittenMember) {
		s.keep("deploy."+m.Name, m.Part)
		switch m.Name {
		case "mode":
			r.field(m, func(p load.WrittenPart) {
				s.mode = r.text(p)
				if s.mode.Stated && (s.mode.Text == "" || r.holds(p) == notReadable) {
					r.report(badMode, p.Place().Value)
				}
			})
		case "replicas":
			r.field(m, func(p load.WrittenPart) { s.replicas = r.number(p, badCount) })
		}
	}, func(name string, was Part) { s.gone("deploy."+name, was) })
}

// text reads a value that is a text.
func (r *reader) text(p load.WrittenPart) Scalar {
	if !r.states(p) {
		return Scalar{}
	}
	if kindOf(p) != load.WrittenText {
		r.report(wantsText, p.Place().Value)
		return Scalar{}
	}
	literal := recall(r, &r.literals, p, func(text string) bool { return !strings.Contains(text, "$") })
	return Scalar{Text: p.Text(), Stated: true, Literal: literal, Shared: p.Shared(), At: p.Place()}
}

// holds says what a scalar holds.
func (r *reader) holds(p load.WrittenPart) holding { return recall(r, &r.holdings, p, holds) }

// number reads a value that is a whole number of 0 or more, in quotes or not, or a
// variable. Anything else is the problem given.
func (r *reader) number(p load.WrittenPart, wrong problem) Number {
	if !r.states(p) {
		return Number{}
	}
	n := Number{}
	if kind := kindOf(p); kind == load.WrittenInteger || kind == load.WrittenText {
		n = recall(r, &r.numbers, p, func(text string) Number {
			ok := true
			if kind == load.WrittenInteger {
				text, ok = p.Integer()
			} else if holds(text) == hasVariable {
				return Number{Stated: true}
			}
			value, plain := decimal(text)
			if !ok || !plain {
				return Number{}
			}
			return Number{Stated: true, Settled: true, Value: value}
		})
	}
	if !n.Stated {
		r.report(wrong, p.Place().Value)
		return n
	}
	n.Shared, n.At = p.Shared(), p.Place()
	return n
}
