package resolve

import (
	"io/fs"
	"iter"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/naming"
)

// Origin says where a fact was decided.
type Origin struct {
	// Pointer is the exact place of the key that decided it, or the place where
	// that key would be written when a default did.
	Pointer string
	// Stated says that the key is there.
	Stated bool
}

// Fact is something that follows from a definition. It is not known when the
// definition breaks the rule that would settle it. That rule has a finding of its
// own, and what reads the fact then says nothing.
type Fact[T any] struct {
	value  T
	origin Origin
	known  bool
}

func known[T any](v T, from Origin) Fact[T] { return Fact[T]{value: v, origin: from, known: true} }

func notKnown[T any](from Origin) Fact[T] { return Fact[T]{origin: from} }

// Get returns the value, and whether it is known.
func (f Fact[T]) Get() (T, bool) { return f.value, f.known }

// Origin returns where the fact was decided. It is there also when the value is
// not known.
func (f Fact[T]) Origin() Origin { return f.origin }

// CodeSet is the identity of some code. Entries that share one run the same code,
// and one can call a wagon of the other without leaving its process.
type CodeSet struct {
	path  string // cleaned, or empty for an entry that states none
	entry string // the entry whose own the code is, when it states no path
}

func codeSetOf(id string, e definition.Entry) CodeSet {
	if e.Path == nil {
		return CodeSet{entry: id}
	}
	return CodeSet{path: path.Clean(*e.Path)}
}

// Path returns the cleaned path of the code, and false for the code of an entry
// that states none.
func (s CodeSet) Path() (string, bool) { return s.path, s.entry == "" }

// InTree says whether the code has a path inside the project's tree. Only such a
// path may be opened. One that leaves the tree, such as "../billing", tells code
// sets apart and nothing more.
func (s CodeSet) InTree() bool {
	p, ok := s.Path()
	return ok && p != ".." && !strings.HasPrefix(p, "../")
}

// Callers are the entries that call a wagon: those it lists, or every entry.
type Callers struct {
	every bool
	ids   []string // in the order of the list, or sorted when they are every entry
}

// All gives the callers.
func (c Callers) All() iter.Seq[string] { return slices.Values(c.ids) }

// Len returns how many there are.
func (c Callers) Len() int { return len(c.ids) }

// Every says that the wagon lists no callers, so that every entry is one.
func (c Callers) Every() bool { return c.every }

// Relation says how a wagon's callers stand to the code of its provider. It is
// the same on every target, since it is read from the callers the wagon declares.
type Relation int

const (
	// Within says that no caller is outside the provider's code set. A wagon that
	// nothing calls is within.
	Within Relation = iota + 1
	// Across says that at least one caller is outside it.
	Across
)

// EntryFacts are the facts of an entry.
type EntryFacts struct {
	// Code is the code set.
	Code Fact[CodeSet]
	// Singleton says whether two instances must never run at once. What decides it
	// is the key singleton, or the use of a volume.
	Singleton Fact[bool]
	// Language is the language of the code: the one stated, or else the one that the
	// files at its path show. Origin says which of the two.
	Language Fact[string]

	lacks  languageLack // why Language is not known
	source sourceFacts
	ties   ties
}

// withoutSDK says whether the entry is written in a language that has no SDK. Such
// a language is always a stated one, since each that files can show has an SDK.
func (e EntryFacts) withoutSDK() bool {
	language, ok := e.Language.Get()
	return ok && !hasSDK(language)
}

// WagonFacts are the facts of a wagon that hold on every target.
type WagonFacts struct {
	// Provider is the entry that implements the wagon.
	Provider Fact[string]
	// Callers are the entries that call it.
	Callers Fact[Callers]
	// ServiceName is the name its serving side is reached under.
	ServiceName Fact[string]
	// Relation says whether all callers share the provider's code. It is decided
	// by the callers.
	Relation Fact[Relation]
	// Outside is how many callers do not. It is 0 when Relation is not known.
	Outside int
	// WithoutSDK is how many callers are written in a language with no SDK. It is 0
	// when Relation is not known.
	WithoutSDK int
	// WithoutLanguage is how many callers have a language that is not known. With any,
	// NeedsInterface can be false and the wagon need its interface all the same. It is 0 when
	// Relation is not known.
	WithoutLanguage int
	// NeedsInterface says that the wagon must state its interface: a caller is
	// outside the provider's code, or is written in a language with no SDK. It is
	// decided by the callers.
	NeedsInterface Fact[bool]
}

// ResourceFacts are the facts of a resource that hold on every target.
type ResourceFacts struct {
	// Type is what the resource is.
	Type definition.ResourceType

	composition definition.Composition // empty when not stated
	variant     definition.Variant     // empty when not stated
	database    string                 // the name of a SQL database: the one stated, or the id
	names       []detailName           // of its details, in the order of the table
}

// detailName is the setting name of one detail of a resource.
type detailName struct {
	detail, setting string
	stated          bool
}

// name returns the setting name of a detail that the type has.
func (r ResourceFacts) name(detail string) detailName {
	i := slices.IndexFunc(r.names, func(n detailName) bool { return n.detail == detail })
	if i < 0 {
		return detailName{}
	}
	return r.names[i]
}

// secretFacts are the facts of a secret.
type secretFacts struct {
	setting string // the name that it is delivered under
	stated  bool
	from    definition.SecretSource
	id      string // of the entry of a store, or empty
}

// Facts are what follows from a definition, derived once. They hold copies of
// what they need, and nothing changes them.
type Facts struct {
	entryIDs, wagonIDs, resourceIDs, secretIDs, targetIDs []string // sorted

	entries   map[string]EntryFacts
	wagons    map[string]WagonFacts
	resources map[string]ResourceFacts
	secrets   map[string]secretFacts
	targets   map[string]*TargetFacts // the selected ones

	across []string // the wagons whose Relation is Across, sorted

	// calls has the wagons that list an entry as a caller, by the entry, and calledByAll
	// those that every entry calls. Both are sorted.
	calls       map[string][]string
	calledByAll []string
	// alikeBuckets are the buckets whose name in the local engine is the same as that of
	// another one, by the name. Each list is sorted.
	alikeBuckets map[string][]string

	codeSets   map[CodeSet][]string           // the entries of each, sorted
	withoutSDK []string                       // the entries in a language with no SDK, sorted
	unspoken   []string                       // the entries whose language nothing says, sorted
	languages  int                            // how many entries have a language that is known
	stated     map[definition.Composition]int // how many resources state each, "" for none
}

// Entries gives the ids of the entries, sorted.
func (f *Facts) Entries() iter.Seq[string] { return slices.Values(f.entryIDs) }

// Wagons gives the names of the wagons, sorted.
func (f *Facts) Wagons() iter.Seq[string] { return slices.Values(f.wagonIDs) }

// Resources gives the ids of the resources, sorted.
func (f *Facts) Resources() iter.Seq[string] { return slices.Values(f.resourceIDs) }

// Entry returns the facts of an entry, and whether there is one of that id.
func (f *Facts) Entry(id string) (EntryFacts, bool) { e, ok := f.entries[id]; return e, ok }

// Wagon returns the facts of a wagon, and whether there is one of that name.
func (f *Facts) Wagon(id string) (WagonFacts, bool) { w, ok := f.wagons[id]; return w, ok }

// Resource returns the facts of a resource, and whether there is one of that id.
func (f *Facts) Resource(id string) (ResourceFacts, bool) { r, ok := f.resources[id]; return r, ok }

// Target returns the facts of a target, and whether it is one of the selected.
// The facts are those that all others read, too. They are read through their methods, and
// nothing is assigned through the pointer.
func (f *Facts) Target(id string) (*TargetFacts, bool) { t, ok := f.targets[id]; return t, ok }

// OutsideCallers gives the callers of a wagon that are outside its provider's
// code. It gives none where that is not known.
func (f *Facts) OutsideCallers(wagon string) iter.Seq[string] {
	return func(yield func(string) bool) {
		w := f.wagons[wagon]
		if w.Outside == 0 {
			return
		}
		home := f.entries[w.Provider.value].Code.value
		for id := range w.Callers.value.All() {
			if f.entries[id].Code.value != home && !yield(id) {
				return
			}
		}
	}
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// deriveFacts derives what holds on every target. The rules say what is wrong
// where a fact is not known.
func deriveFacts(d *definition.Definition, source fs.FS, w *work) *Facts {
	f := &Facts{
		entries: map[string]EntryFacts{}, wagons: map[string]WagonFacts{}, resources: map[string]ResourceFacts{},
		targets: map[string]*TargetFacts{}, secrets: map[string]secretFacts{}, calls: map[string][]string{},
		codeSets: map[CodeSet][]string{}, stated: map[definition.Composition]int{},
	}
	if !w.take(len(d.Entries) + len(d.Seams) + len(d.Resources) + len(d.Secrets) + len(d.Targets)) {
		return f
	}
	f.entryIDs, f.wagonIDs, f.resourceIDs = sortedKeys(d.Entries), sortedKeys(d.Seams), sortedKeys(d.Resources)
	f.secretIDs, f.targetIDs = sortedKeys(d.Secrets), sortedKeys(d.Targets)

	f.nameSettings(d, w)
	for _, id := range f.resourceIDs {
		r := d.Resources[id]
		facts := f.resources[id]
		if r.Composition != nil {
			facts.composition = *r.Composition
		}
		if r.Variant != nil {
			facts.variant = *r.Variant
		}
		f.resources[id] = facts
		f.stated[facts.composition]++
	}
	read := map[CodeSet]sourceFacts{} // the tree is looked at once for a path
	files := listingsOf(source, w)
	for _, id := range f.entryIDs {
		e := d.Entries[id]
		if !w.take(1 + len(e.Uses) + len(e.Triggers)) {
			return f
		}
		code := codeSetOf(id, e)
		f.codeSets[code] = append(f.codeSets[code], id)
		found, ok := read[code]
		if !ok && code.InTree() {
			found = readSource(files.wayTo(code.path), code.path)
			read[code] = found
		}
		facts := EntryFacts{
			Code:      known(code, Origin{at("entries", id, "path"), e.Path != nil}),
			Singleton: singletonOf(d, id),
			source:    found,
			ties:      tiesOf(d, e),
		}
		facts.Language, facts.lacks = languageOf(id, e, found)
		if facts.lacks == languageKnown {
			f.languages++
		}
		if facts.withoutSDK() {
			f.withoutSDK = append(f.withoutSDK, id)
		}
		if facts.lacks == languageUnspoken {
			f.unspoken = append(f.unspoken, id)
		}
		f.entries[id] = facts
	}
	for _, id := range f.wagonIDs {
		if !w.take(len(d.Seams[id].Callers)) {
			return f
		}
		f.wagons[id] = f.wagonFacts(d, id)
		if relation, _ := f.wagons[id].Relation.Get(); relation == Across {
			f.across = append(f.across, id)
		}
		if callers, _ := f.wagons[id].Callers.Get(); callers.every {
			f.calledByAll = append(f.calledByAll, id)
		} else {
			for _, caller := range callers.ids {
				f.calls[caller] = append(f.calls[caller], id)
			}
		}
	}
	return f
}

// workOfNames is how many looks the names of a resource count for: its type has a few
// details, and each gets a name of its own.
const workOfNames = 8

// nameSettings gives each detail of a resource, and each secret, the setting name it is
// delivered under, and finds the buckets that one local engine could not tell apart.
func (f *Facts) nameSettings(d *definition.Definition, w *work) {
	if !w.take(workOfNames*len(f.resourceIDs) + len(f.secretIDs)) {
		return
	}
	alike := map[definition.ResourceType]int{}
	for _, r := range d.Resources {
		alike[r.Type]++
	}
	buckets := map[string][]string{}
	for _, id := range f.resourceIDs {
		r := d.Resources[id]
		facts := ResourceFacts{Type: r.Type}
		if r.Type == definition.ResourceSQL {
			facts.database = id
			if r.Database != nil {
				facts.database = *r.Database
			}
		}
		if r.Type == definition.ResourceBucket {
			name := localBucket(id)
			buckets[name] = append(buckets[name], id)
		}
		named := naming.Resource{ID: id, Type: string(r.Type), Sole: alike[r.Type] == 1, Stated: r.Settings}
		for _, n := range named.Names() {
			_, stated := r.Settings[n.Detail]
			facts.names = append(facts.names, detailName{n.Detail, n.Setting, stated})
		}
		f.resources[id] = facts
	}
	maps.DeleteFunc(buckets, func(_ string, ids []string) bool { return len(ids) < 2 })
	f.alikeBuckets = buckets
	for _, id := range f.secretIDs {
		s := d.Secrets[id]
		facts := secretFacts{from: definition.SecretFromEnv, stated: s.Name != nil}
		stated := ""
		if s.Name != nil {
			stated = *s.Name
		}
		facts.setting = naming.Secret(id, stated)
		if s.From != nil {
			facts.from = *s.From
		}
		if s.ID != nil {
			facts.id = *s.ID
		}
		f.secrets[id] = facts
	}
}

// singletonOf says whether an entry is a singleton: it says so, or it uses a
// volume. One that uses a volume and says that it is not breaks a rule.
func singletonOf(d *definition.Definition, id string) Fact[bool] {
	e := d.Entries[id]
	from := Origin{at("entries", id, "singleton"), e.Singleton != nil}
	volume := volumeUsed(d, e)
	switch {
	case e.Singleton != nil && !*e.Singleton && volume >= 0:
		return notKnown[bool](from)
	case e.Singleton != nil:
		return known(*e.Singleton, from)
	case volume >= 0:
		return known(true, Origin{item(at("entries", id, "uses"), volume), true})
	}
	return known(false, from)
}

// volumeUsed returns the index of the first item of uses that is a volume, or -1.
func volumeUsed(d *definition.Definition, e definition.Entry) int {
	return slices.IndexFunc(e.Uses, func(u definition.Use) bool {
		r, ok := d.Resources[usedID(u)]
		return ok && r.Type == definition.ResourceVolume
	})
}

// usedID returns the id an item of uses names, in either form.
func usedID(u definition.Use) string {
	if u.Grant != nil {
		return u.Grant.Resource
	}
	return u.ID
}

func (f *Facts) wagonFacts(d *definition.Definition, id string) WagonFacts {
	wagon := d.Seams[id]
	var w WagonFacts
	w.Provider = providerOf(d, id)
	w.Callers = f.callersOf(id, wagon)
	w.ServiceName = serviceNameOf(id, wagon)

	from := w.Callers.origin
	provider, ok := w.Provider.Get()
	callers, listed := w.Callers.Get()
	if !ok || !listed {
		w.Relation, w.NeedsInterface = notKnown[Relation](from), notKnown[bool](from)
		return w
	}
	home := f.entries[provider].Code.value
	if callers.every {
		w.Outside = len(f.entryIDs) - len(f.codeSets[home])
		w.WithoutSDK = len(f.withoutSDK)
		w.WithoutLanguage = len(f.entryIDs) - f.languages
	} else {
		for _, caller := range callers.ids {
			if f.entries[caller].withoutSDK() {
				w.WithoutSDK++
			}
			if f.entries[caller].lacks != languageKnown {
				w.WithoutLanguage++
			}
			if f.entries[caller].Code.value != home {
				w.Outside++
			}
		}
	}
	relation := Within
	if w.Outside > 0 {
		relation = Across
	}
	w.Relation, w.NeedsInterface = known(relation, from), known(relation == Across || w.WithoutSDK > 0, from)
	return w
}

// callersOf returns the entries that call a wagon. With no list every entry does,
// and a list that is empty means that none does. A list with a name that is no
// entry settles nothing. One that repeats an entry holds it once.
func (f *Facts) callersOf(id string, wagon definition.Wagon) Fact[Callers] {
	from := Origin{at("seams", id, "callers"), wagon.Callers != nil}
	if wagon.Callers == nil {
		return known(Callers{every: true, ids: f.entryIDs}, from)
	}
	seen := map[string]bool{}
	var ids []string
	for _, caller := range wagon.Callers {
		if _, ok := f.entries[caller]; !ok {
			return notKnown[Callers](from)
		}
		if !seen[caller] {
			seen[caller] = true
			ids = append(ids, caller)
		}
	}
	return known(Callers{ids: ids}, from)
}

// maxServiceName is how long a DNS label may be.
const maxServiceName = 63

func serviceNameOf(id string, wagon definition.Wagon) Fact[string] {
	from := Origin{at("seams", id, "service_name"), wagon.ServiceName != nil}
	if wagon.ServiceName != nil {
		return known(*wagon.ServiceName, from)
	}
	name := kebab(id)
	if len(name) > maxServiceName {
		return notKnown[string](from)
	}
	return known(name, from)
}

// kebab writes the name of an interface in lowercase words joined by "-". A word
// begins at an uppercase letter that follows a lowercase one or a digit, and at
// the last of several uppercase letters when a lowercase one follows:
// HTTPRequest is http-request.
func kebab(name string) string {
	lower := func(c byte) bool { return c >= 'a' && c <= 'z' }
	upper := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	var b strings.Builder
	for i := range len(name) {
		c := name[i]
		if !upper(c) {
			b.WriteByte(c)
			continue
		}
		if i > 0 && (!upper(name[i-1]) || i+1 < len(name) && lower(name[i+1])) {
			b.WriteByte('-')
		}
		b.WriteByte(c - 'A' + 'a')
	}
	return b.String()
}
