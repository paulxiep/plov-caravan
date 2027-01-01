package fate

import (
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
)

// row is one case of the old format: where it stands, when it matters, and what became
// of it. A row finds nothing by itself, and rows do not know of each other.
type row struct {
	// id names the row and does not change when its words do.
	id string
	// at is the place, as a JSON Pointer in which * stands for any one name or index.
	at    string
	about about
	// when is what must hold besides the place.
	when condition
	code diag.Code
	// message is what is wrong or different. A {} in it stands for what named returns.
	message string
	named   func(*file, place) string
	// rule is what the format asks of the place. It is the whole hint where an edit may
	// reach further than the place, so it names no edit.
	rule string
	// key is the key of the format that the old key stands for, if any.
	key string
	// advise says what to do about one finding of the row.
	advise func(*file, hit) advice
	// pairs is set in a row that can give a finding for every pair of a target and an
	// entry.
	pairs *pairs
}

// about says what at a place a finding is about, and so where it stands.
type about uint8

const (
	// aboutKey is the key written at the place.
	aboutKey about = iota
	// aboutValue is the value there: a word that the format no longer takes.
	aboutValue
	// aboutItem is an item of a list as a whole.
	aboutItem
	// aboutHolder is the map that lacks the key of the place, or has it empty.
	aboutHolder
)

// condition is a named condition. The zero one always holds.
type condition struct {
	name  string
	holds func(*file, place) bool
}

func (c condition) met(f *file, p place) bool { return c.holds == nil || c.holds(f, p) }

// place is one part of a file that a row looks at.
type place struct {
	holder string   // the pointer of the map or the list that the part is in
	in     any      // that map or list
	names  []string // what each * of the row's place stands for
	key    string
	value  any
	stated bool // the holder has the key
}

func (p place) pointer() string { return p.holder + at(p.key) }

func (p place) object() map[string]any { return mapOf(p.in) }

// sibling returns another member of the same map.
func (p place) sibling(key string) (any, bool) {
	v, ok := p.object()[key]
	return v, ok
}

// hit is a place at which a row fires. Its diagnostic and its advice are made from it.
type hit struct {
	row *row
	place
	// entry is the entry of the pair, in a row with pairs.
	entry string
}

// exact is the pointer of what the hit is about.
func (h hit) exact() string {
	if h.row.about == aboutHolder {
		return h.holder
	}
	return h.pointer()
}

// level is a map or a list of the format in which rows stand, with the keys that this
// version of the format has there.
type level struct {
	at    string
	keeps []string
	// free says that the keys are names of the author's, or the numbers of items, so
	// that none is unknown.
	free bool
}

var levels = []level{
	{at: "", keeps: []string{"caravan", "compose", "default_target", "entries", "name", "output_dir", "resources", "seams", "secrets", "targets"}},
	{at: "/entries/*", keeps: []string{"language", "path", "singleton", "triggers", "uses"}},
	{at: "/entries/*/triggers", free: true},
	{at: "/entries/*/triggers/*", keeps: []string{"cron", "http", "queue"}},
	{at: "/entries/*/triggers/*/http", keeps: []string{"port"}},
	{at: "/entries/*/triggers/*/queue", keeps: []string{"batch", "from"}},
	{at: "/entries/*/triggers/*/cron", keeps: []string{"path", "schedule", "timezone"}},
	{at: "/seams/*", keeps: []string{"callers", "function_stage", "interface", "provider", "service_name"}},
	{at: "/resources", free: true},
	{at: "/resources/*", keeps: []string{"composition", "database", "extensions", "max_message_bytes", "public_read", "retention", "settings", "size_gib", "type", "variant", "version"}},
	{at: "/secrets/*", keeps: []string{"from", "id", "name"}},
	{at: "/targets", free: true},
	{at: "/targets/*", keeps: []string{"backend", "composition", "creds_passthrough", "default_composition", "entries", "region", "runtime", "seams"}},
	{at: "/targets/*/backend", keeps: []string{"bucket", "key", "lock_table", "region"}},
	{at: "/targets/*/entries", free: true},
	{at: "/targets/*/seams", free: true},
	{at: "/targets/*/composition", free: true},
	{at: "/targets/*/composition/*", keeps: []string{"mode", "variant"}},
}

// table lists every row, in the order in which the format is read. The row for a key
// that is unknown at any level is unknownKey, which runs after all of them.
var table = concat(entryRows, triggerRows, wagonRows, resourceRows, sharedRows, secretRows, targetRows, besideRows, placementRows)

func concat(parts ...[]row) []*row {
	var out []*row
	for _, part := range parts {
		for i := range part {
			out = append(out, &part[i])
		}
	}
	return out
}

// split cuts the last token off a place.
func split(at string) (level, key string) {
	i := strings.LastIndexByte(at, '/')
	return at[:i], at[i+1:]
}

// Row is what the reference of the format says of one row. Its ID is stable, and the
// words are those that a finding has.
type Row struct {
	ID string
	// Place is where the key or the value stands, with * for any one name or index. It is
	// empty for the row that covers unknown keys everywhere.
	Place string
	// Absent says that the row is about the key being left out or empty.
	Absent bool
	// When is the condition in words, or empty.
	When string
	Code diag.Code
	// Message is the message of a finding, in which {} stands for a name or a list of
	// keys of the file.
	Message string
	// Rule is what the format asks of the place.
	Rule string
	// Becomes is the key that the old key stands for, or empty.
	Becomes string
}

// Rows returns every row, in a fixed order. The caller may change what it gets.
func Rows() []Row {
	var out []Row
	for _, r := range append(append([]*row(nil), table...), &unknownKey) {
		out = append(out, Row{ID: r.id, Place: r.at, Absent: r.about == aboutHolder, When: r.when.name, Code: r.code, Message: r.message, Rule: r.rule, Becomes: r.key})
	}
	return out
}
