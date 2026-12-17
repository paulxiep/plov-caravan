package wire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Bytes is a byte slice that marshals and unmarshals strictly as RFC 4648 §4
// standard base64 with '=' padding and no whitespace.
type Bytes []byte

// EncodeBytes encodes raw bytes as standard padded base64.
func EncodeBytes(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}

// DecodeBytes decodes a strict standard padded base64 string (no whitespace,
// no URL-safe alphabet, no missing padding, zeroed pad bits).
func DecodeBytes(s string) ([]byte, error) {
	if strings.ContainsAny(s, " \t\r\n") {
		return nil, errors.New("base64 value must not contain whitespace")
	}
	if len(s)%4 != 0 {
		return nil, errors.New("base64 value must be padded to a multiple of 4 characters")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("invalid standard padded base64: %w", err)
	}
	return decoded, nil
}

func (b Bytes) MarshalJSON() ([]byte, error) {
	if b == nil {
		return json.Marshal("")
	}
	return json.Marshal(EncodeBytes(b))
}

func (b *Bytes) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("bytes value must be a base64 string, not null")
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("bytes value must be a base64 string: %w", err)
	}
	decoded, err := DecodeBytes(s)
	if err != nil {
		return err
	}
	*b = Bytes(decoded)
	return nil
}

// ValidateFiniteNumber checks that a json.Number parses as a finite IEEE-754
// float64 regardless of lexical spelling (decimal or scientific notation).
// Safe-integer bounds ±(2^53-1) are enforced on declared integer fields by ParseSafeInt.
func ValidateFiniteNumber(n json.Number) error {
	s := n.String()
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
		return fmt.Errorf("number %q is not a finite IEEE-754 float", s)
	}
	return nil
}

// ValidateValueJSON verifies that raw is one JSON text as wire/wire-v2.md §3
// defines it: valid UTF-8, every name given once in its object, no half of a
// surrogate pair, at most 256 arrays and objects open at once, and every
// number a finite IEEE-754 float. It is for text that this package has not
// read itself: a whole message, or a value that a caller keeps as raw JSON.
// Depth counts from raw, so a value that fits alone may be too deep inside an
// envelope.
func ValidateValueJSON(raw []byte) error {
	return checkMessage(raw).first()
}

// DecodeEnvelopeArgs validates the Wire 2 request envelope `{"args": {...}}`
// under the rules of wire/wire-v2.md §3 and returns the raw JSON value per
// named argument. A request that is not JSON, nests too deep or is no request
// envelope yields an error for Step 6 (bad-request); a fault inside the
// arguments of a valid envelope yields a *BadArgumentError (Step 7).
func DecodeEnvelopeArgs(raw []byte) (map[string]json.RawMessage, error) {
	faults := checkMessage(raw)
	if faults.syntax != nil {
		return nil, errEnvelope("request body must be a JSON object: " + faults.syntax.Error())
	}
	if faults.envelope != nil {
		return nil, errEnvelope("request envelope: " + faults.envelope.Error())
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return nil, errEnvelope("request body must be a JSON object")
	}
	if len(top) != 1 {
		return nil, errEnvelope(`request envelope must contain only the "args" key`)
	}
	argsRaw, ok := top["args"]
	if !ok {
		return nil, errEnvelope(`request envelope missing required "args" key`)
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(argsRaw, &args); err != nil || args == nil {
		return nil, errEnvelope(`"args" must be a JSON object`)
	}
	if faults.inner != nil {
		return nil, &BadArgumentError{Message: faults.inner.Error()}
	}
	return args, nil
}

type envelopeSyntaxError struct {
	msg string
}

func (e *envelopeSyntaxError) Error() string { return e.msg }

func errEnvelope(msg string) error {
	return &envelopeSyntaxError{msg: msg}
}

// ParseSafeInt decodes a strict JSON integer (rejecting booleans, strings,
// floats like 1.5, and integers outside ±(2^53-1)).
func ParseSafeInt(raw json.RawMessage) (int64, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 {
		return 0, errors.New("empty integer value")
	}
	if trim[0] == '"' || trim[0] == 't' || trim[0] == 'f' || trim[0] == 'n' || trim[0] == '{' || trim[0] == '[' {
		return 0, fmt.Errorf("expected integer, got %s", string(trim))
	}
	s := string(trim)
	if strings.ContainsAny(s, ".eE") {
		return 0, fmt.Errorf("expected integer, got non-integer number %s", s)
	}
	iv, err := strconv.ParseInt(s, 10, 64)
	if err != nil || iv < MinSafeInteger || iv > MaxSafeInteger {
		return 0, fmt.Errorf("integer %s out of safe range [%d, %d]", s, MinSafeInteger, MaxSafeInteger)
	}
	return iv, nil
}

// ParseFiniteFloat decodes a strict finite JSON number (accepting both decimal
// and scientific notation, rejecting null, booleans, strings, objects, arrays,
// and non-finite overflow).
func ParseFiniteFloat(raw json.RawMessage) (float64, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 {
		return 0, errors.New("empty number value")
	}
	if trim[0] == '"' || trim[0] == 't' || trim[0] == 'f' || trim[0] == 'n' || trim[0] == '{' || trim[0] == '[' {
		return 0, fmt.Errorf("expected number, got %s", string(trim))
	}
	fv, err := strconv.ParseFloat(string(trim), 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
		return 0, fmt.Errorf("number %s is not a finite IEEE-754 float", string(trim))
	}
	return fv, nil
}
