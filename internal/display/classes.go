package display

// class says what of the text written at a place of a definition may be shown.
// The keys the format names are not in question: they are the format's own words.
type class int

const (
	// open places show their value and, in a map of names, their name.
	open class = iota + 1
	// nameOnly is a place whose name is shown and nothing at it or below it: a
	// secret has an id, by which the rest of the definition speaks of it.
	nameOnly
	// closed places show nothing of what is written there.
	closed
)

// classes has one row for each place the schema describes. A place is a JSON
// Pointer in which * stands for a name the author chose and # for the number of an
// item of a list. A test holds the rows to the schema, so that a place added to
// the format is given its class here before anything is said of it.
//
// What the format does not know has no row. A value there is never shown. Its key
// is shown where the nearest place above that has a row is open.
var classes = []struct {
	place string
	class class
}{
	{"", open},
	{"/caravan", open},
	{"/compose", open},
	{"/default_target", open},
	{"/entries", open},
	{"/entries/*", open},
	{"/entries/*/language", open},
	{"/entries/*/path", open},
	{"/entries/*/singleton", open},
	{"/entries/*/triggers", open},
	{"/entries/*/triggers/#", open},
	{"/entries/*/triggers/#/cron", open},
	{"/entries/*/triggers/#/cron/path", open},
	{"/entries/*/triggers/#/cron/schedule", open},
	{"/entries/*/triggers/#/cron/timezone", open},
	{"/entries/*/triggers/#/http", open},
	{"/entries/*/triggers/#/http/port", open},
	{"/entries/*/triggers/#/queue", open},
	{"/entries/*/triggers/#/queue/batch", open},
	{"/entries/*/triggers/#/queue/from", open},
	{"/entries/*/uses", open},
	{"/entries/*/uses/#", open},
	{"/entries/*/uses/#/access", open},
	{"/entries/*/uses/#/resource", open},
	{"/name", open},
	{"/output_dir", open},
	{"/resources", open},
	{"/resources/*", open},
	{"/resources/*/composition", open},
	{"/resources/*/database", open},
	{"/resources/*/extensions", open},
	{"/resources/*/extensions/#", open},
	{"/resources/*/max_message_bytes", open},
	{"/resources/*/public_read", open},
	{"/resources/*/retention", open},
	{"/resources/*/settings", open},
	{"/resources/*/settings/*", open},
	{"/resources/*/size_gib", open},
	{"/resources/*/type", open},
	{"/resources/*/variant", open},
	{"/resources/*/version", open},
	{"/seams", open},
	{"/seams/*", open},
	{"/seams/*/callers", open},
	{"/seams/*/callers/#", open},
	{"/seams/*/function_stage", open},
	{"/seams/*/interface", open},
	{"/seams/*/provider", open},
	{"/seams/*/service_name", open},
	{"/secrets", closed},
	{"/secrets/*", nameOnly},
	{"/secrets/*/from", closed},
	{"/secrets/*/id", closed},
	{"/secrets/*/name", closed},
	{"/targets", open},
	{"/targets/*", open},
	{"/targets/*/backend", open},
	{"/targets/*/backend/bucket", open},
	{"/targets/*/backend/key", open},
	{"/targets/*/backend/lock_table", open},
	{"/targets/*/backend/region", open},
	{"/targets/*/composition", open},
	{"/targets/*/composition/*", open},
	{"/targets/*/composition/*/mode", open},
	{"/targets/*/composition/*/variant", open},
	{"/targets/*/creds_passthrough", open},
	{"/targets/*/default_composition", open},
	{"/targets/*/entries", open},
	{"/targets/*/entries/*", open},
	{"/targets/*/region", open},
	{"/targets/*/runtime", open},
	{"/targets/*/seams", open},
	{"/targets/*/seams/*", open},
}

// place is a place of the format with the places directly below it.
type place struct {
	class class
	named map[string]*place // by the keys the format names
	name  *place            // under any name the author chose
	item  *place            // an item of a list
}

// root is the tree the rows make. It is not changed once made.
var root = tree()

func tree() *place {
	top := &place{}
	for _, row := range classes {
		at := top
		for rest := row.place; rest != ""; {
			var token string
			token, rest = first(rest)
			at = at.child(token)
		}
		at.class = row.class
	}
	return top
}

// child returns the place a token of a row leads to, and makes it when it is new.
func (p *place) child(token string) *place {
	next := &p.name
	switch token {
	case "*":
	case "#":
		next = &p.item
	default:
		if p.named == nil {
			p.named = map[string]*place{}
		}
		if p.named[token] == nil {
			p.named[token] = &place{}
		}
		return p.named[token]
	}
	if *next == nil {
		*next = &place{}
	}
	return *next
}
