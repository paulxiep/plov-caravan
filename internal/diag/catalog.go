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
	DefinitionTooLarge          = entry("definition", "too-large", SeverityError, "the text is larger than 4 MiB, or holds more than 100,000 values or merges once its aliases are followed")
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
