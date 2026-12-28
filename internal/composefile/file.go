// Package composefile reads the bytes of a Docker Compose file into the facts that a
// definition is checked against: which services there are, which container ports each
// shows, how many replicas it runs, how it is built and what its environment names.
//
// It states what the bytes say and gives no verdict. It opens no file, an env_file
// included, expands no variable, reads no environment, and follows neither extends nor
// include. A value that the bytes leave open, such as a port that is a variable, is
// kept as not settled and is never guessed.
//
// # What is looked at
//
// Only what is kept is looked at, so a block such as x-anything can hold whatever it
// likes. For each service there is a list of all its keys, and a key that is there and
// not kept, such as healthcheck, is so told apart from one that is absent.
//
// Aliases and merge keys are followed, and the tags !reset and !override are read, in the
// order Docker Compose has. The tags go first: what has the tag !reset is not there, and a
// merge key can bring in the same key; what has the tag !override keeps its value, and a
// scalar with it is a text, whatever it looks like. Inside a part tagged !override no tag is
// applied, so a tag there is a finding. The files that testdata/resolved.txt records show all
// this.
//
// A part whose value is null states nothing, as if it were absent, but its key is in the
// list.
//
// # Findings
//
// Every finding has the code compose.syntax. A file with a finding is not returned, so
// that no rule draws a conclusion from a part of it. Messages and hints are fixed
// sentences. A pointer is made of the names of the format, the positions in lists and
// the names of services, and stops at a map whose keys are the author's own, such as
// environment. So nothing an environment entry holds is ever shown.
//
// # Limits
//
// A text may have 4 MiB, and lists and maps that are looked into 64 levels. Following
// aliases may come to 100,000 values, where each member of a map that is looked into
// and each item of such a list is one, and following merge keys to 100,000 steps.
// What is looked at of keys and scalars may come to 32 MiB. A scalar is looked at once
// however often it is used, and the keys of a map each time.
//
// At most 100 findings are returned, with pointers of 32 MiB together, and reading stops
// at the next one.
package composefile

import (
	"slices"

	"github.com/paulxiep/caravan/internal/load"
)

// Position is a line and a column, both from 1. The column counts UTF-8 bytes.
type Position = load.Position

// Place is where a part stands: its key, and its value. The two differ only where an
// alias stands for the value. The zero Place is none.
type Place = load.Place

// File is what a compose file states. It cannot be changed: what its methods return
// are copies.
type File struct {
	services []*service // in the order of the file
	byName   map[string]*service
	include  Place
	root     Part
	all      Part            // what is written at services
	reset    map[string]Part // the services that are reset, which are not among the others
}

// Service is one service of a compose file. The zero Service is none, and is what a
// question about a name that is not there returns.
type Service struct{ s *service }

type service struct {
	name        string
	shared      bool
	at          Place
	keys        []Key
	build       Build
	image       Scalar
	envFiles    []EnvFile
	environment []Entry
	ports       []Port
	mode        Scalar
	replicas    Number
	scale       Number
	extends     Place
	include     Place // of the file, since what it includes can have the service too
	parts       [len(partNames)]Part
}

// Services returns the services in the order of the file, those that a merge key brings
// in after the others.
func (f *File) Services() []Service {
	var out []Service
	for _, s := range f.services {
		out = append(out, Service{s})
	}
	return out
}

// Names returns the names of the services in the same order.
func (f *File) Names() []string {
	var out []string
	for _, s := range f.services {
		out = append(out, s.name)
	}
	return out
}

// Service returns the service of a name, and whether there is one. When there is none
// and the file has an include, the service may still be in another file.
func (f *File) Service(name string) (Service, bool) {
	s, ok := f.byName[name]
	return Service{s}, ok
}

// Include returns where the key include stands, and whether the file includes anything.
// An empty list includes nothing. What else stands there is not looked at.
func (f *File) Include() (Place, bool) { return f.include, f.include != Place{} }

// Name returns the name of the service.
func (s Service) Name() string { return s.fields().name }

// NameShared says that the text of the name is not that of this place alone, by the same
// rule as Port.Shared. No finding of this package shows it.
func (s Service) NameShared() bool { return s.fields().shared }

// At returns where the service stands.
func (s Service) At() Place { return s.fields().at }

// Keys returns every key the service has, kept or not, those of merge keys included.
func (s Service) Keys() []Key { return slices.Clone(s.fields().keys) }

// Key returns the key of a name, and whether the service has it.
func (s Service) Key(name string) (Key, bool) {
	for _, k := range s.fields().keys {
		if k.Name == name {
			return k, true
		}
	}
	return Key{}, false
}

// Build returns how the service is built.
func (s Service) Build() Build {
	b := s.fields().build
	b.AdditionalContexts, b.Args = slices.Clone(b.AdditionalContexts), slices.Clone(b.Args)
	return b
}

// Image returns the image of the service.
func (s Service) Image() Scalar { return s.fields().image }

// EnvFiles returns the files the service takes its environment from. None is opened.
func (s Service) EnvFiles() []EnvFile { return slices.Clone(s.fields().envFiles) }

// Environment returns the entries of the service's environment in the order they are
// written. In the form of a list one name may stand twice, and both are returned.
func (s Service) Environment() []Entry { return slices.Clone(s.fields().environment) }

// Extends returns where the key extends stands, and whether the service has it. What
// it brings in is not read.
func (s Service) Extends() (Place, bool) {
	at := s.fields().extends
	return at, at != Place{}
}

// OtherSource says whether something else than what is written at the service can state
// keys of it, with the reason and its place. That is what it extends, or a file that this
// one includes: Docker Compose merges a service that is there too with this one.
func (s Service) OtherSource() (Reason, Place, bool) {
	switch f := s.fields(); {
	case f.extends != Place{}:
		return ReasonExtends, f.extends, true
	case f.include != Place{}:
		return ReasonInclude, f.include, true
	}
	return ReasonNone, Place{}, false
}

// Mode returns deploy.mode.
func (s Service) Mode() Scalar { return s.fields().mode }

// DeployReplicas returns deploy.replicas as it is stated. See Replicas for what follows.
func (s Service) DeployReplicas() Number { return s.fields().replicas }

// Scale returns scale as it is stated. See Replicas for what follows.
func (s Service) Scale() Number { return s.fields().scale }

func (s Service) fields() *service {
	if s.s == nil {
		return &service{}
	}
	return s.s
}

// Key is a key of a service. Its value is not looked at for this.
type Key struct {
	Name string
	At   Position
}

// Scalar is a text of the file as it is written. The zero Scalar is one that is absent.
type Scalar struct {
	Text   string
	Stated bool
	// Literal says that the text holds no $, and so is the value. Otherwise the value
	// depends on what the variables in it stand for, or on how $$ is read.
	Literal bool
	Shared  bool // see Port.Shared
	At      Place
}

// Number is a count of the file. The zero Number is one that is absent.
type Number struct {
	Stated  bool
	Settled bool // a number is written, and not a variable
	Value   int  // 0 unless Settled
	Shared  bool // see Port.Shared
	At      Place
}

// BuildForm is the form a build has.
type BuildForm int

const (
	BuildAbsent  BuildForm = iota
	BuildContext           // build: ./path, which states the context alone
	BuildMap               // build: { context: ./path }
)

// Build is how a service is built.
type Build struct {
	Form               BuildForm
	At                 Place
	Context            Scalar
	Dockerfile         Scalar
	Target             Scalar
	AdditionalContexts []Context
	Args               []Arg
}

// Context is one of the additional contexts of a build.
type Context struct {
	Name  string // empty where the name itself holds a $, and Value is the whole item then
	Value Scalar
}

// Arg is an argument of a build. Its value is not kept.
type Arg struct {
	Name string // empty where the name itself holds a $
	At   Position
}

// EnvFile is a file that holds environment entries.
type EnvFile struct {
	Path     Scalar
	Required Required
}

// Required says whether a file has to be there.
type Required int

const (
	RequiredYes        Required = iota // stated, or not stated, which means the same
	RequiredNo                         // required: false
	RequiredNotSettled                 // a variable
)
