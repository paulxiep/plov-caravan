// Package definition holds the Go types of a Caravan definition, version 0.1
// of the format: the file that says which processes a backend runs, what they
// use, and where they run.
//
// A program may build a Definition itself, or decode one from JSON with
// encoding/json. The published schema, schema/definition.json, says what a
// definition may hold, and a test keeps these types equal to it.
//
// # Absent and stated
//
// A member that may be left out is a pointer, a list or a map, and nil means
// that it is not stated. A stated zero, false or empty string is a pointer to
// that value, and a stated empty list or map is one that is not nil; each is
// written as it stands. new gives the pointers: new(8080), new(VariantMySQL).
// A member that must be stated is a plain value and is always written.
//
// # Wrong values
//
// Nothing in this package judges a definition. A value built wrongly, such as
// a Trigger with two kinds or a Runtime that does not exist, is written as it
// is, so that the schema refuses it and says where.
//
// Decoding refuses what these types cannot hold, whatever the decoder's own
// settings: a member they do not know and a null, both of which would
// otherwise vanish without a word. A member that must be stated and is not
// reads as the empty value of its type, which the schema refuses. As always
// with encoding/json, a member's name is matched without regard to case, the
// last of two equal members is kept, and an integer written with a fraction,
// such as 1.0, is refused.
package definition

// Version is the version of the format a definition is written in.
type Version string

// Version01 is version 0.1, the one these types describe.
const Version01 Version = "0.1"

// Definition is a whole definition.
//
// The entries, the resources and the secrets share one namespace: no two of
// them have the same id. An id is a lowercase letter, then lowercase letters,
// digits, underscores and hyphens, at most 63 characters. A path is relative
// to the definition's directory, which is written ".", and separates its
// components with "/".
type Definition struct {
	// Caravan is the version of the format, Version01.
	Caravan Version `json:"caravan"`
	// Name is the backend's name, an id of at most 40 characters. It prefixes
	// the names of what Caravan creates.
	Name string `json:"name"`
	// Compose is the path of the project's compose file. When nil, the file is
	// looked for beside the definition, under its usual names.
	Compose *string `json:"compose,omitzero"`
	// DefaultTarget is the id of the target used when none is named. When nil,
	// it is the sole target.
	DefaultTarget *string `json:"default_target,omitzero"`
	// OutputDir is the directory the command line writes its artifacts to.
	// When nil, it is caravan-out.
	OutputDir *string `json:"output_dir,omitzero"`
	// Entries are the processes the backend runs, by id. There is at least one.
	Entries map[string]Entry `json:"entries"`
	// Seams are the wagons, by interface name: an uppercase letter, then
	// letters and digits.
	Seams map[string]Wagon `json:"seams,omitzero"`
	// Resources are the databases, queues, buckets and other resources the
	// entries use, by id.
	Resources map[string]Resource `json:"resources,omitzero"`
	// Secrets are the secrets the entries receive, by id.
	Secrets map[string]Secret `json:"secrets,omitzero"`
	// Targets are the places the backend runs in, by id. There is at least one.
	Targets map[string]Target `json:"targets"`

	// Positions says where in its file each part of the definition stands. It
	// is empty for a definition built in Go, and it is never written.
	Positions Positions `json:"-"`
}

// Entry is a process the backend runs.
type Entry struct {
	// Path is the directory of the entry's code. Two entries with the same
	// path share their code. When nil, the entry shares its code with no other.
	Path *string `json:"path,omitzero"`
	// Language is the language the entry is written in, as a lowercase word
	// such as python or go. When nil, it is detected from the files in Path.
	Language *string `json:"language,omitzero"`
	// Uses are the resources and secrets the entry receives. When nil, it
	// receives none.
	Uses []Use `json:"uses,omitzero"`
	// Triggers are what starts work in the entry. When nil, nothing does but
	// the entry itself.
	Triggers []Trigger `json:"triggers,omitzero"`
	// Singleton says whether two instances of the entry must never run at
	// once. When nil, it is false, or true for an entry that uses a volume.
	Singleton *bool `json:"singleton,omitzero"`
}

// HTTPTrigger says that an entry serves HTTP requests.
type HTTPTrigger struct {
	// Port is the container port requests reach, 1 to 65535. When nil, it is
	// the sole container port of the entry's compose service.
	Port *int `json:"port,omitzero"`
}

// QueueTrigger says that an entry consumes a queue's messages.
type QueueTrigger struct {
	// From is the id of the queue.
	From string `json:"from"`
	// Batch is how many messages one delivery may hold, 1 to 100. When nil, it
	// is 1.
	Batch *int `json:"batch,omitzero"`
}

// CronTrigger says that an entry is called on a schedule.
type CronTrigger struct {
	// Schedule is when to call, as a cron expression of five fields.
	Schedule string `json:"schedule"`
	// Path is the URL path each call is posted to. It begins with "/".
	Path string `json:"path"`
	// Timezone is the IANA name of the time zone the schedule is read in. When
	// nil, it is UTC.
	Timezone *string `json:"timezone,omitzero"`
}

// Wagon is an interface that one entry implements and others call.
type Wagon struct {
	// Provider is the id of the entry that implements the wagon. When nil, it
	// is the sole entry; with several entries it must be stated.
	Provider *string `json:"provider,omitzero"`
	// Interface is the path of the file that describes the interface. It is
	// needed when a caller does not share the provider's code.
	Interface *string `json:"interface,omitzero"`
	// Callers are the ids of the entries that call the wagon. When nil, every
	// entry may call it; an empty list means that none does.
	Callers []string `json:"callers,omitzero"`
	// ServiceName is the name the serving side is reached under, as a DNS
	// label. When nil, it is the interface name in kebab case.
	ServiceName *string `json:"service_name,omitzero"`
	// FunctionStage is the build stage of the provider's image used where the
	// wagon is placed as a function. It has no default.
	FunctionStage *string `json:"function_stage,omitzero"`
}

// ResourceType is what a resource is.
type ResourceType string

// The types of resources.
const (
	ResourceSQL    ResourceType = "db.sql"
	ResourceQueue  ResourceType = "queue"
	ResourceBucket ResourceType = "bucket"
	ResourceCache  ResourceType = "cache"
	ResourceKV     ResourceType = "kv"
	ResourceSearch ResourceType = "search"
	ResourceVolume ResourceType = "volume"
)

// Variant is the local engine of a resource.
type Variant string

// The engines. The comment on each names the type of resource it provides.
const (
	VariantPostgres     Variant = "postgres"      // db.sql, its default
	VariantMySQL        Variant = "mysql"         // db.sql
	VariantRedisStreams Variant = "redis-streams" // queue, its default
	VariantRabbitMQ     Variant = "rabbitmq"      // queue
	VariantMinIO        Variant = "minio"         // bucket
	VariantRedis        Variant = "redis"         // cache
	VariantOpenSearch   Variant = "opensearch"    // search
)

// Composition is how a resource is provided.
type Composition string

// The compositions.
const (
	// CompositionLocal is a local engine that Caravan runs.
	CompositionLocal Composition = "oss-local"
	// CompositionManaged is the cloud provider's managed service.
	CompositionManaged Composition = "cloud-managed"
)

// Resource is a resource the entries use. Type says what it is, and several of
// the other members belong to one type only, as their comments say.
type Resource struct {
	// Type is what the resource is.
	Type ResourceType `json:"type"`
	// Variant is the local engine. When nil, it is the default of the
	// resource's type; a kv resource and a volume have none.
	Variant *Variant `json:"variant,omitzero"`
	// Composition is how the resource is provided. When nil, the target's
	// default applies.
	Composition *Composition `json:"composition,omitzero"`
	// Version is the engine's major version. When nil, Caravan chooses it.
	Version *string `json:"version,omitzero"`
	// Extensions are the extensions a SQL database needs.
	Extensions []string `json:"extensions,omitzero"`
	// Database is the name of a SQL database. When nil, it is the resource's
	// id.
	Database *string `json:"database,omitzero"`
	// Retention is how long a queue keeps a message: a whole number and one of
	// the units s, m, h and d, such as 4d. When nil, Caravan chooses it.
	Retention *string `json:"retention,omitzero"`
	// MaxMessageBytes is the largest message a queue takes, in bytes. When
	// nil, Caravan chooses it.
	MaxMessageBytes *int `json:"max_message_bytes,omitzero"`
	// PublicRead says whether anyone may read a bucket's objects. When nil, it
	// is false.
	PublicRead *bool `json:"public_read,omitzero"`
	// SizeGiB is the size of a volume, in GiB. A volume must state it.
	SizeGiB *int `json:"size_gib,omitzero"`
	// Settings are the names of the settings the resource's connection details
	// are delivered under, by detail. A detail not listed keeps its usual name.
	Settings map[string]string `json:"settings,omitzero"`
}

// SecretSource is where the value of a secret comes from.
type SecretSource string

// The sources of secrets.
const (
	// SecretFromEnv is the environment of the user.
	SecretFromEnv SecretSource = "env"
	// SecretFromStore is an existing entry of the cloud provider's secret store.
	SecretFromStore SecretSource = "store"
)

// Secret is a secret the entries receive.
type Secret struct {
	// From is where the value comes from. When nil, it is SecretFromEnv.
	From *SecretSource `json:"from,omitzero"`
	// Name is the setting the entries receive the value under. When nil, it is
	// the secret's id in upper snake case.
	Name *string `json:"name,omitzero"`
	// ID is the existing entry of the store. A secret that comes from the
	// store must state it.
	ID *string `json:"id,omitzero"`
}

// Runtime is the kind of a target.
type Runtime string

// The kinds of targets.
const (
	RuntimeDockerCompose Runtime = "docker-compose"
	RuntimeAWS           Runtime = "aws"
)

// EntryPlacement is where an entry runs.
type EntryPlacement string

// The placements of an entry.
const (
	// EntryContainer is a container Caravan starts.
	EntryContainer EntryPlacement = "container"
	// EntryExternal is a process someone else runs.
	EntryExternal EntryPlacement = "external"
)

// WagonPlacement is where the serving side of a wagon runs.
type WagonPlacement string

// The placements of a wagon.
const (
	// WagonInProcess is the process of its callers.
	WagonInProcess WagonPlacement = "inproc"
	// WagonContainer is a container Caravan starts.
	WagonContainer WagonPlacement = "container"
	// WagonFunction is a function Caravan starts.
	WagonFunction WagonPlacement = "function"
	// WagonExternal is a process someone else runs.
	WagonExternal WagonPlacement = "external"
)

// Target is a place the backend runs in.
type Target struct {
	// Runtime is the kind of target.
	Runtime Runtime `json:"runtime"`
	// Region is the cloud provider's region. It has no default.
	Region *string `json:"region,omitzero"`
	// DefaultComposition is how resources are provided on this target unless
	// they say otherwise. When nil, it is CompositionLocal.
	DefaultComposition *Composition `json:"default_composition,omitzero"`
	// Composition is how single resources are provided on this target, by
	// resource id. It overrides what the resource itself says.
	Composition map[string]CompositionOverride `json:"composition,omitzero"`
	// Entries is where each entry runs, by entry id. When nil, every entry is
	// a container; otherwise it lists every entry the target has.
	Entries map[string]EntryPlacement `json:"entries,omitzero"`
	// Seams is where the serving side of each wagon runs, by interface name. A
	// wagon not listed is WagonInProcess.
	Seams map[string]WagonPlacement `json:"seams,omitzero"`
	// CredsPassthrough says whether local containers receive the user's cloud
	// credentials, so that they can use managed resources. When nil, it is
	// false.
	CredsPassthrough *bool `json:"creds_passthrough,omitzero"`
	// Backend is where the state of the created infrastructure is kept. When
	// nil, it is a local file.
	Backend *Backend `json:"backend,omitzero"`
}

// Backend is a bucket that keeps the state of the created infrastructure, with
// a table that holds the lock on it.
type Backend struct {
	// Bucket is the bucket that holds the state.
	Bucket string `json:"bucket"`
	// LockTable is the table that holds the lock on the state.
	LockTable string `json:"lock_table"`
	// Region is the bucket's region. When nil, it is the target's.
	Region *string `json:"region,omitzero"`
	// Key is the state's key in the bucket. When nil, it is the backend's name
	// and the target's id, as <name>/<target>.tfstate.
	Key *string `json:"key,omitzero"`
}
