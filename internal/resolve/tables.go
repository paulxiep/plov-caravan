package resolve

import (
	"slices"
	"strings"

	"github.com/paulxiep/caravan/definition"
)

// What each type of resource, and each kind of target, has.

// types are the types of resources, in the order in which they are told.
var types = []definition.ResourceType{
	definition.ResourceSQL, definition.ResourceQueue, definition.ResourceBucket, definition.ResourceCache,
	definition.ResourceKV, definition.ResourceSearch, definition.ResourceVolume,
}

// variants are the engines of a type. The first is its default. A type that is
// not here has none to name.
var variants = map[definition.ResourceType][]definition.Variant{
	definition.ResourceSQL:    {definition.VariantPostgres, definition.VariantMySQL},
	definition.ResourceQueue:  {definition.VariantRedisStreams, definition.VariantRabbitMQ},
	definition.ResourceBucket: {definition.VariantMinIO},
	definition.ResourceCache:  {definition.VariantRedis},
	definition.ResourceSearch: {definition.VariantOpenSearch},
}

// localEngineOnly has the types whose variant names the local engine alone: the
// managed service is one and the same, whatever the variant says.
var localEngineOnly = map[definition.ResourceType]bool{
	definition.ResourceQueue:  true,
	definition.ResourceBucket: true,
}

// accesses are what an entry may do with a resource of a type. A type that is not
// here takes no access, and nor does a secret.
var accesses = map[definition.ResourceType][]definition.Access{
	definition.ResourceBucket: {definition.AccessRead, definition.AccessReadWrite},
	definition.ResourceSearch: {definition.AccessRead, definition.AccessReadWrite},
	definition.ResourceQueue:  {definition.AccessProducer, definition.AccessConsumer},
	definition.ResourceVolume: {definition.AccessMount},
}

// typedKey is a key of a resource that belongs to some types only.
type typedKey struct {
	key    string
	types  []definition.ResourceType
	stated func(definition.Resource) bool
}

var typedKeys = []typedKey{
	{"database", []definition.ResourceType{definition.ResourceSQL}, func(r definition.Resource) bool { return r.Database != nil }},
	{"extensions", []definition.ResourceType{definition.ResourceSQL}, func(r definition.Resource) bool { return r.Extensions != nil }},
	{"version", []definition.ResourceType{definition.ResourceSQL, definition.ResourceCache, definition.ResourceSearch}, func(r definition.Resource) bool { return r.Version != nil }},
	{"retention", []definition.ResourceType{definition.ResourceQueue}, func(r definition.Resource) bool { return r.Retention != nil }},
	{"max_message_bytes", []definition.ResourceType{definition.ResourceQueue}, func(r definition.Resource) bool { return r.MaxMessageBytes != nil }},
	{"public_read", []definition.ResourceType{definition.ResourceBucket}, func(r definition.Resource) bool { return r.PublicRead != nil }},
	{"size_gib", []definition.ResourceType{definition.ResourceVolume}, func(r definition.Resource) bool { return r.SizeGiB != nil }},
}

// placements are where a kind of target can place an entry and a wagon.
var placements = map[definition.Runtime]struct {
	entries []definition.EntryPlacement
	wagons  []definition.WagonPlacement
}{
	definition.RuntimeDockerCompose: {
		[]definition.EntryPlacement{definition.EntryContainer, definition.EntryExternal},
		[]definition.WagonPlacement{definition.WagonInProcess, definition.WagonContainer, definition.WagonExternal},
	},
	definition.RuntimeAWS: {
		[]definition.EntryPlacement{definition.EntryContainer, definition.EntryExternal},
		[]definition.WagonPlacement{definition.WagonInProcess, definition.WagonContainer, definition.WagonFunction, definition.WagonExternal},
	},
}

// byType tells a table of the types in words: "a" and "b" for "queue"; "c" for
// "bucket"; none for "kv".
func byType[T ~string](table map[definition.ResourceType][]T) string {
	var parts []string
	var none []definition.ResourceType
	for _, t := range types {
		if len(table[t]) == 0 {
			none = append(none, t)
			continue
		}
		parts = append(parts, list(table[t], "and")+" for "+quote(string(t)))
	}
	if len(none) > 0 {
		parts = append(parts, "none for "+list(none, "and"))
	}
	return strings.Join(parts, "; ")
}

func variantLegal(t definition.ResourceType, v definition.Variant) bool {
	return slices.Contains(variants[t], v)
}
