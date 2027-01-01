package diag

// Code is one entry of the catalog: a diagnostic code with its area, severity
// and one-line meaning. Its fields are unexported and the only values are the
// package variables below, so a code outside the catalog cannot be built by
// accident. The zero Code is not in the catalog; New gives it an empty code.
type Code struct {
	name     string
	area     string
	severity Severity
	meaning  string
	reserved bool
}

// String returns the code, "<area>.<name>".
func (c Code) String() string { return c.name }

// Area returns the part of the code before the dot.
func (c Code) Area() string { return c.area }

// Severity returns the severity every diagnostic of this code carries.
func (c Code) Severity() Severity { return c.severity }

// Meaning returns the one-line meaning of the code.
func (c Code) Meaning() string { return c.meaning }

// Reserved reports whether the code is retired: no diagnostic carries it any more,
// and it stays in the catalog so that its name is never given another meaning.
func (c Code) Reserved() bool { return c.reserved }

// entry makes the Code of a live code. It is called only as the value of a package
// variable, and nothing else writes a Code.
func entry(area, name string, s Severity, meaning string) Code {
	return Code{name: area + "." + name, area: area, severity: s, meaning: meaning}
}

// reserved marks an entry as retired. To retire a code, delete its variable and
// put reserved(entry(...)) in its place in the catalog list. With no name bound to
// it, no source can refer to the code by mistake, and New refuses it.
func reserved(c Code) Code {
	c.reserved = true
	return c
}

// The area "wagons": the wagon list.
var (
	WagonsOptionsInvalid         = entry("wagons", "options-invalid", SeverityError, "an invalid Dir or Exclude entry in the options (library only)")
	WagonsRootUnreadable         = entry("wagons", "root-unreadable", SeverityError, "a component of the starting directory is missing, a link, or not a directory, or the directory cannot be listed")
	WagonsPathUnreadable         = entry("wagons", "path-unreadable", SeverityError, "a directory cannot be listed, a source file cannot be read or is too large, or a name cannot be written as a portable path")
	WagonsSourceMalformed        = entry("wagons", "source-malformed", SeverityError, "a source file cannot be split into tokens")
	WagonsMarkerMalformed        = entry("wagons", "marker-malformed", SeverityError, "a marker repeats an argument, has an unknown or retired argument, or has a shape the SDK refuses")
	WagonsMarkerNotLiteral       = entry("wagons", "marker-not-literal", SeverityError, "a marker argument or pin cannot be established from literals")
	WagonsMarkerConflict         = entry("wagons", "marker-conflict", SeverityError, "two markers on one class or trait state different facts")
	WagonsNameInvalid            = entry("wagons", "name-invalid", SeverityError, "the interface name is not valid")
	WagonsDescriptionName        = entry("wagons", "description-name", SeverityError, "the description path is empty or absolute, does not end .interface.json, or has no name before it")
	WagonsDescriptionOutsideScan = entry("wagons", "description-outside-scan", SeverityError, "the description path leaves the root, passes through a link, or falls below an exclusion")
	WagonsDescriptionMissing     = entry("wagons", "description-missing", SeverityError, "there is no regular file at the description path")
	WagonsDescriptionUnreadable  = entry("wagons", "description-unreadable", SeverityError, "the description cannot be read or is too large")
	WagonsDescriptionInvalid     = entry("wagons", "description-invalid", SeverityError, "the description reader refuses the bytes")
	WagonsNameMismatch           = entry("wagons", "name-mismatch", SeverityError, "the description's name is not the marker's")
	WagonsGeneratedStale         = entry("wagons", "generated-stale", SeverityError, "a generated module was built from another version or other bytes of its description")
	WagonsMarkerNotListed        = entry("wagons", "marker-not-listed", SeverityWarning, "a marker is outside what the scan can list, so nothing is listed for it")
)

// The area "definition": reading a definition's text.
var (
	DefinitionSyntax            = entry("definition", "syntax", SeverityError, "the text is not well-formed YAML or JSON, or holds invalid UTF-8, a control character or half of a surrogate pair")
	DefinitionEmpty             = entry("definition", "empty", SeverityError, "the text holds no definition: it is empty, has comments only, or is a null")
	DefinitionMultipleDocuments = entry("definition", "multiple-documents", SeverityError, "the text holds more than one document, or text after its one document")
	DefinitionTooLarge          = entry("definition", "too-large", SeverityError, "the definition is too large: its text is over 4 MiB, it holds more than 100,000 values or merge steps once its aliases are followed, its pointers come to more than 32 MiB or its JSON to more than 8 MiB, 9 MiB for one built in Go, or checking it takes more work than is allowed")
	DefinitionTooDeep           = entry("definition", "too-deep", SeverityError, "values are nested more than 64 levels deep")
	DefinitionDuplicateKey      = entry("definition", "duplicate-key", SeverityError, "a key is written twice in one map")
	DefinitionKeyNotString      = entry("definition", "key-not-string", SeverityError, "a key is not a string")
	DefinitionUnsupportedValue  = entry("definition", "unsupported-value", SeverityError, "a value of a kind a definition does not hold: an unquoted date, a tagged value, an integer with a leading zero, or a number that is not finite, is too large or too close to zero, or has more than 1,000 digits")
	DefinitionAliasCycle        = entry("definition", "alias-cycle", SeverityError, "an alias refers to a value that contains it")
	DefinitionMergeInvalid      = entry("definition", "merge-invalid", SeverityError, "the value of a merge key is neither a map nor a list of maps")
)

// The area "definition": the version and the structure of a definition.
var (
	DefinitionVersionNotString   = entry("definition", "version-not-string", SeverityError, "the value of the key caravan is not a string, as when the version is written without quotes")
	DefinitionUnsupportedVersion = entry("definition", "unsupported-version", SeverityError, "the definition states a version this Caravan does not read")
	DefinitionUnknownKey         = entry("definition", "unknown-key", SeverityError, "a key the format does not have at that place")
	DefinitionInvalidName        = entry("definition", "invalid-name", SeverityError, "a name is not of the form a name takes")
	DefinitionMissingKey         = entry("definition", "missing-key", SeverityError, "a required key is absent")
	DefinitionWrongType          = entry("definition", "wrong-type", SeverityError, "a value is of another type than its key takes")
	DefinitionInvalidValue       = entry("definition", "invalid-value", SeverityError, "a value is not one its key takes, or is outside its range")
	DefinitionLaterVersion       = entry("definition", "later-version", SeverityError, "a key that belongs to a later version of the format")
	DefinitionReserved           = entry("definition", "reserved", SeverityError, "a key or a value the format reserves, which no version reads yet")
	DefinitionDeclined           = entry("definition", "declined", SeverityError, "a value Caravan does not support and does not plan to")
	DefinitionInternal           = entry("definition", "internal", SeverityError, "Caravan, or the library it reads YAML with, failed on a definition, which is not a fault of the file")
)

// The area "definition": the rules a definition must keep beyond its structure.
var (
	DefinitionDuplicateID          = entry("definition", "duplicate-id", SeverityError, "one id names two things: entries, resources and secrets share their ids")
	DefinitionUnknownReference     = entry("definition", "unknown-reference", SeverityError, "a reference names nothing the definition holds")
	DefinitionAccessNotAllowed     = entry("definition", "access-not-allowed", SeverityError, "an access that the type of the resource does not allow")
	DefinitionNotAQueue            = entry("definition", "not-a-queue", SeverityError, "a queue trigger takes its messages from a resource that is not a queue")
	DefinitionCronSchedule         = entry("definition", "cron-schedule", SeverityError, "a schedule is not five cron fields that the format accepts, or names no day")
	DefinitionCronTimezone         = entry("definition", "cron-timezone", SeverityError, "a time zone is not a known zone name")
	DefinitionPlacementNotLegal    = entry("definition", "placement-not-legal", SeverityError, "a placement that the kind of the target does not have")
	DefinitionTargetRequired       = entry("definition", "target-required", SeverityError, "the definition has several targets, no default, and none was chosen")
	DefinitionUnknownTarget        = entry("definition", "unknown-target", SeverityError, "the target that was chosen, or the default one, is not a target of the definition")
	DefinitionProviderRequired     = entry("definition", "provider-required", SeverityError, "a seam states no provider and the definition has more than one entry")
	DefinitionCallerOutsideCodeSet = entry("definition", "caller-outside-code-set", SeverityError, "a seam placed in process has a caller outside the code of its provider")
	DefinitionInterfaceRequired    = entry("definition", "interface-required", SeverityError, "a seam with a caller outside the code of its provider states no interface")
	DefinitionVariantNotLegal      = entry("definition", "variant-not-legal", SeverityError, "a variant that the type or the composition of the resource does not have")
	DefinitionKeyNotForType        = entry("definition", "key-not-for-type", SeverityError, "a key that belongs to another type of resource")
	DefinitionPassthroughInvalid   = entry("definition", "passthrough-invalid", SeverityError, "credentials are passed through on a target where nothing is managed")
	DefinitionRegionRequired       = entry("definition", "region-required", SeverityError, "a target that needs a region states none")
	DefinitionLanguageRequired     = entry("definition", "language-required", SeverityError, "the language of an entry is neither stated nor shown by its files")
	DefinitionDuplicateItem        = entry("definition", "duplicate-item", SeverityError, "a list holds one item twice")
	DefinitionLanguageNoSDK        = entry("definition", "language-no-sdk", SeverityWarning, "a side of a seam is written in a language that Caravan has no SDK for")
	DefinitionDuplicateTrigger     = entry("definition", "duplicate-trigger", SeverityError, "an entry has the same trigger twice")
	DefinitionKeyWithoutEffect     = entry("definition", "key-without-effect", SeverityError, "a key of the format that cannot act where it is written")
	DefinitionNameCollision        = entry("definition", "name-collision", SeverityError, "two services of one target would have one name")
	DefinitionFindingsCut          = entry("definition", "findings-cut", SeverityWarning, "more was found than one call returns")
	DefinitionVersionMissing       = entry("definition", "version-missing", SeverityError, "the definition does not state the version of the format it is written in")
	DefinitionInputInvalid         = entry("definition", "input-invalid", SeverityError, "a call was given no definition (library only)")
)

// The area "fate": what became of a key or a value of the format that a definition without a version is written in.
var (
	FateMoved          = entry("fate", "moved", SeverityError, "what a key stated is stated at another place in the format")
	FateRenamed        = entry("fate", "renamed", SeverityError, "a key has another name in the format")
	FateDropped        = entry("fate", "dropped", SeverityError, "a key is no longer part of the format")
	FateChanged        = entry("fate", "changed", SeverityError, "a key is kept and what it holds must change")
	FateValueRenamed   = entry("fate", "value-renamed", SeverityError, "a value has another name in the format")
	FateDefaultChanged = entry("fate", "default-changed", SeverityWarning, "the format does something else than before with what the definition states or leaves out")
	FateNotCarried     = entry("fate", "not-carried", SeverityError, "what a key or a value asked for is not part of the format")
	FateUnknownKey     = entry("fate", "unknown-key", SeverityError, "a key that the format does not have, and did not have before")
)

// The area "source": what the files of an entry show.
var (
	SourcePathMissing       = entry("source", "path-missing", SeverityError, "the path of an entry is not in the source tree")
	SourcePathUnreadable    = entry("source", "path-unreadable", SeverityError, "a path passes through a link, names a file where a directory is meant, or cannot be listed")
	SourceLanguageConflict  = entry("source", "language-conflict", SeverityError, "the stated language of an entry is not the one its files show")
	SourceLanguageAmbiguous = entry("source", "language-ambiguous", SeverityError, "the files of an entry show two languages and none is stated")
)

// The area "compose": the compose file a target is given.
var (
	ComposeRequired       = entry("compose", "required", SeverityError, "a target needs a compose file and none was given")
	ComposeSyntax         = entry("compose", "syntax", SeverityError, "the compose file is not well-formed, or uses a form that is not read")
	ComposeServiceMissing = entry("compose", "service-missing", SeverityError, "the compose file has no service that a target needs")
	ComposePort           = entry("compose", "port", SeverityError, "the http port of an entry is not a container port that its service shows")
	ComposeReplicas       = entry("compose", "replicas", SeverityError, "the service of an entry that runs as one instance is not shown to run as one")
	ComposeUndecided      = entry("compose", "undecided", SeverityWarning, "the compose file uses something that its bytes alone do not settle")
)

// The area "settings": the settings that a process is given.
var (
	SettingsCollision     = entry("settings", "collision", SeverityError, "two things that one process or one target has would go by one name, or a setting would take a name that has a meaning of its own")
	SettingsUnknownDetail = entry("settings", "unknown-detail", SeverityError, "a resource names a setting for a detail that its type does not have")
)

// The area "target": what a definition asks of a target that Caravan does not do there. Most of it is not supported yet,
// and the rest is what the kind of the target does not have.
var (
	TargetExternal            = entry("target", "external", SeverityError, "an entry or a seam is placed outside of what Caravan runs, which is not supported yet")
	TargetSecretStore         = entry("target", "secret-store", SeverityError, "a secret comes from a secret store, which is not supported yet")
	TargetSecretNotDelivered  = entry("target", "secret-not-delivered", SeverityError, "an entry uses a secret on a target that does not deliver secrets yet")
	TargetAccessLevel         = entry("target", "access-level", SeverityError, "an entry asks for an access to a resource, and access levels are not supported yet")
	TargetHTTPTrigger         = entry("target", "http-trigger", SeverityError, "an http trigger on a target that does not support one yet")
	TargetSingleton           = entry("target", "singleton", SeverityError, "an entry of which one instance may run, on a target that does not see to it yet")
	TargetVolume              = entry("target", "volume", SeverityError, "a volume, which is not supported yet")
	TargetCron                = entry("target", "cron", SeverityError, "a cron trigger, which is not supported yet")
	TargetKV                  = entry("target", "kv", SeverityError, "a kv resource, which is not supported yet")
	TargetQueueBatch          = entry("target", "queue-batch", SeverityError, "a queue trigger takes several messages at a time, which is not supported yet")
	TargetPythonProviderApart = entry("target", "python-provider-apart", SeverityError, "a seam with a Python provider is placed apart from its callers, which is not supported yet")
	TargetProviderApart       = entry("target", "provider-apart", SeverityError, "a seam is placed in a container, which is not supported yet for the language of its provider")
	TargetFunctionProvider    = entry("target", "function-provider", SeverityError, "a seam is placed as a function, and the SDK of its provider cannot run it as one")
	TargetAcrossCodeSets      = entry("target", "across-code-sets", SeverityError, "a seam that is placed apart has a caller with other code or states its interface, which is not supported yet")
	TargetProviderNoSDK       = entry("target", "provider-no-sdk", SeverityError, "a seam is placed apart, which is not supported yet for a provider in a language with no SDK")
	TargetFunctionCaller      = entry("target", "function-caller", SeverityError, "a seam is placed as a function, and the SDK of a caller cannot call one")
	TargetCallerNoSDK         = entry("target", "caller-no-sdk", SeverityError, "a seam is placed apart, which is not supported yet for a caller in a language with no SDK")
	TargetLocalEngine         = entry("target", "local-engine", SeverityError, "a resource has a local engine on a target that runs none")
	TargetNoEntry             = entry("target", "no-entry", SeverityError, "a target that needs an entry has none")
	TargetSelectorConflict    = entry("target", "selector-conflict", SeverityError, "one process uses two queues or two buckets that need different values of one setting")
	TargetResourceProperty    = entry("target", "resource-property", SeverityError, "a resource states a property that no target applies yet")
	TargetStateBackend        = entry("target", "state-backend-required", SeverityError, "a target states no backend, and keeping its state in a local file is not supported yet")
)

// The area "cli": the command itself.
var (
	CLICommandUnavailable = entry("cli", "command-unavailable", SeverityError, "a command that this build does not have")
	CLIFileUnreadable     = entry("cli", "file-unreadable", SeverityError, "a file that the command needs is not there, or cannot be read")
)

// catalog lists every code, the reserved ones included. The codes of an area stand
// together; those of "wagons" are in the order of its contract's table.
var catalog = []Code{
	WagonsOptionsInvalid,
	WagonsRootUnreadable,
	WagonsPathUnreadable,
	WagonsSourceMalformed,
	WagonsMarkerMalformed,
	WagonsMarkerNotLiteral,
	WagonsMarkerConflict,
	WagonsNameInvalid,
	WagonsDescriptionName,
	WagonsDescriptionOutsideScan,
	WagonsDescriptionMissing,
	WagonsDescriptionUnreadable,
	WagonsDescriptionInvalid,
	WagonsNameMismatch,
	WagonsGeneratedStale,
	WagonsMarkerNotListed,
	DefinitionSyntax,
	DefinitionEmpty,
	DefinitionMultipleDocuments,
	DefinitionTooLarge,
	DefinitionTooDeep,
	DefinitionDuplicateKey,
	DefinitionKeyNotString,
	DefinitionUnsupportedValue,
	DefinitionAliasCycle,
	DefinitionMergeInvalid,
	DefinitionVersionNotString,
	DefinitionUnsupportedVersion,
	DefinitionUnknownKey,
	DefinitionInvalidName,
	DefinitionMissingKey,
	DefinitionWrongType,
	DefinitionInvalidValue,
	DefinitionLaterVersion,
	DefinitionReserved,
	DefinitionDeclined,
	DefinitionInternal,
	DefinitionDuplicateID,
	DefinitionUnknownReference,
	DefinitionAccessNotAllowed,
	DefinitionNotAQueue,
	DefinitionCronSchedule,
	DefinitionCronTimezone,
	DefinitionPlacementNotLegal,
	DefinitionTargetRequired,
	DefinitionUnknownTarget,
	DefinitionProviderRequired,
	DefinitionCallerOutsideCodeSet,
	DefinitionInterfaceRequired,
	DefinitionVariantNotLegal,
	DefinitionKeyNotForType,
	DefinitionPassthroughInvalid,
	DefinitionRegionRequired,
	DefinitionLanguageRequired,
	DefinitionDuplicateItem,
	DefinitionLanguageNoSDK,
	DefinitionDuplicateTrigger,
	DefinitionKeyWithoutEffect,
	DefinitionNameCollision,
	DefinitionFindingsCut,
	DefinitionVersionMissing,
	DefinitionInputInvalid,
	FateMoved,
	FateRenamed,
	FateDropped,
	FateChanged,
	FateValueRenamed,
	FateDefaultChanged,
	FateNotCarried,
	FateUnknownKey,
	SourcePathMissing,
	SourcePathUnreadable,
	SourceLanguageConflict,
	SourceLanguageAmbiguous,
	ComposeRequired,
	ComposeSyntax,
	ComposeServiceMissing,
	ComposePort,
	ComposeReplicas,
	ComposeUndecided,
	SettingsCollision,
	SettingsUnknownDetail,
	TargetExternal,
	TargetSecretStore,
	TargetSecretNotDelivered,
	TargetAccessLevel,
	TargetHTTPTrigger,
	TargetSingleton,
	TargetVolume,
	TargetCron,
	TargetKV,
	TargetQueueBatch,
	TargetPythonProviderApart,
	TargetProviderApart,
	TargetFunctionProvider,
	TargetAcrossCodeSets,
	TargetProviderNoSDK,
	TargetFunctionCaller,
	TargetCallerNoSDK,
	TargetLocalEngine,
	TargetNoEntry,
	TargetSelectorConflict,
	TargetResourceProperty,
	TargetStateBackend,
	CLICommandUnavailable,
	CLIFileUnreadable,
}

// areas lists the areas a code can belong to. An area may hold no code yet.
var areas = []string{"wagons", "definition", "fate", "compose", "source", "settings", "target", "cli"}

// Codes returns a copy of the catalog, the reserved entries included.
func Codes() []Code { return append([]Code(nil), catalog...) }

// Areas returns a copy of the list of areas a code can belong to.
func Areas() []string { return append([]string(nil), areas...) }

// Lookup returns the catalog entry for a code string, a reserved one included.
func Lookup(code string) (found Code, ok bool) {
	for _, c := range catalog {
		if c.name == code {
			return c, true
		}
	}
	return found, false
}

// New builds a Diagnostic of a catalog code: Code and Severity come from the
// catalog. The caller sets File, Line, Column, Pointer and Hint as needed. A
// zero Code (not in the catalog) gives an empty Code and SeverityError, and so does
// a reserved one, however the caller came by it: a retired code is never emitted.
func New(c Code, message string) Diagnostic {
	if c.reserved {
		return Diagnostic{Severity: SeverityError, Message: message}
	}
	sev := c.severity
	if sev == 0 {
		sev = SeverityError
	}
	return Diagnostic{Severity: sev, Code: c.name, Message: message}
}
