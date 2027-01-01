package definition

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// UnmarshalJSON reads a definition. It refuses a member the types do not know
// and a null, wherever they stand. It replaces the whole value, so Positions
// is empty afterwards.
func (d *Definition) UnmarshalJSON(data []byte) error {
	type definition Definition // without this method
	var v definition
	if err := decode(data, &v); err != nil {
		return err
	}
	*d = Definition(v)
	return nil
}

var errNull = errors.New("a definition holds no null: leave the member out instead")

// decode reads data, which is one JSON value, into v. encoding/json does not
// hand a decoder's settings to an UnmarshalJSON method, so each such method
// here goes through decode to refuse what would otherwise be dropped.
func decode(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if token == nil {
			return errNull
		}
	}
	dec = json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// isObject says whether a JSON value is an object.
func isObject(data []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{"))
}
