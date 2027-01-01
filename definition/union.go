package definition

import "encoding/json"

// A union is a struct with a field for each of its forms. A field with a JSON
// name is a form written as an object with that one member; a field without
// one is a form written as the field's own value. The test that compares these
// types with the schema reads the forms from the fields.

// Access is what an entry may do with a resource.
type Access string

// The accesses. The comment on each names the types of resources that allow it.
const (
	AccessRead      Access = "read"       // bucket, search
	AccessReadWrite Access = "read-write" // bucket, search
	AccessProducer  Access = "producer"   // queue
	AccessConsumer  Access = "consumer"   // queue
	AccessMount     Access = "mount"      // volume
)

// Use is a resource or a secret that an entry receives. It has one of two
// forms, so exactly one of the fields is set.
type Use struct {
	// ID is the id of a resource or a secret, for the form that is only an id.
	// A bucket and a search engine then give AccessReadWrite, a queue
	// AccessProducer and a volume AccessMount.
	ID string
	// Grant is a resource together with the access the entry needs.
	Grant *Grant
}

// Grant is a resource together with the access an entry needs.
type Grant struct {
	// Resource is the id of the resource.
	Resource string `json:"resource"`
	// Access is what the entry may do with the resource. Which accesses are
	// legal depends on the resource's type.
	Access Access `json:"access"`
}

// MarshalJSON writes the form that is set. A Use with neither is written as an
// empty id, and one with both as an object with a member too many, id; the
// schema refuses the two.
func (u Use) MarshalJSON() ([]byte, error) {
	switch {
	case u.Grant == nil:
		return json.Marshal(u.ID)
	case u.ID == "":
		return json.Marshal(u.Grant)
	}
	return json.Marshal(struct {
		ID string `json:"id"`
		Grant
	}{u.ID, *u.Grant})
}

// UnmarshalJSON reads either form and keeps which one was written.
func (u *Use) UnmarshalJSON(data []byte) error {
	var v Use
	var err error
	if isObject(data) {
		err = decode(data, &v.Grant)
	} else {
		err = decode(data, &v.ID)
	}
	if err != nil {
		return err
	}
	*u = v
	return nil
}

// Trigger is one thing that starts work in an entry. Exactly one of the fields
// is set, and it says which kind of trigger this is.
type Trigger struct {
	// HTTP says that the entry serves HTTP requests.
	HTTP *HTTPTrigger `json:"http,omitzero"`
	// Queue says that the entry consumes a queue's messages.
	Queue *QueueTrigger `json:"queue,omitzero"`
	// Cron says that the entry is called on a schedule.
	Cron *CronTrigger `json:"cron,omitzero"`
}

// MarshalJSON writes an object with a member for each kind that is set. The
// schema refuses one with none and one with several.
func (t Trigger) MarshalJSON() ([]byte, error) {
	type trigger Trigger // without this method
	return json.Marshal(trigger(t))
}

// UnmarshalJSON reads every kind the object has, one or not.
func (t *Trigger) UnmarshalJSON(data []byte) error {
	type trigger Trigger // without this method
	var v trigger
	if err := decode(data, &v); err != nil {
		return err
	}
	*t = Trigger(v)
	return nil
}

// CompositionOverride is how one resource is provided on one target. It has
// one of two forms, so exactly one of the fields is set.
type CompositionOverride struct {
	// Composition is how the resource is provided, for the form that is only
	// that.
	Composition Composition
	// Detail states a composition, an engine or both.
	Detail *OverrideDetail
}

// OverrideDetail is the form of a CompositionOverride that can name an engine.
// At least one of its members is stated.
type OverrideDetail struct {
	// Mode is how the resource is provided. When nil, it is what holds without
	// the override.
	Mode *Composition `json:"mode,omitzero"`
	// Variant is the local engine. When nil, it is the resource's own.
	Variant *Variant `json:"variant,omitzero"`
}

// MarshalJSON writes the form that is set. An override with neither is written
// as an empty composition, and one with both as an object with a member too
// many, composition; the schema refuses the two.
func (o CompositionOverride) MarshalJSON() ([]byte, error) {
	switch {
	case o.Detail == nil:
		return json.Marshal(o.Composition)
	case o.Composition == "":
		return json.Marshal(o.Detail)
	}
	return json.Marshal(struct {
		Composition Composition `json:"composition"`
		OverrideDetail
	}{o.Composition, *o.Detail})
}

// UnmarshalJSON reads either form and keeps which one was written.
func (o *CompositionOverride) UnmarshalJSON(data []byte) error {
	var v CompositionOverride
	var err error
	if isObject(data) {
		err = decode(data, &v.Detail)
	} else {
		err = decode(data, &v.Composition)
	}
	if err != nil {
		return err
	}
	*o = v
	return nil
}
