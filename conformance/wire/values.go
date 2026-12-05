package wire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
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

// ValidateValueJSON verifies that raw is a single valid UTF-8 JSON value whose
// numbers are all finite IEEE-754 floats.
func ValidateValueJSON(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing tokens after JSON value")
	}
	return walkValidateValue(v)
}

func walkValidateValue(v any) error {
	switch x := v.(type) {
	case nil, bool, string:
		return nil
	case json.Number:
		return ValidateFiniteNumber(x)
	case []any:
		for _, item := range x {
			if err := walkValidateValue(item); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for _, val := range x {
			if err := walkValidateValue(val); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported JSON value type %T", v)
	}
}

// DecodeEnvelopeArgs validates the Wire 2 request envelope `{"args": {...}}`
// and returns the raw JSON value per named argument. Returns errBadRequest for
// envelope syntax violations (Step 6) and *BadArgumentError for out-of-range
// integers inside args (Step 7).
func DecodeEnvelopeArgs(raw []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(raw) {
		return nil, errEnvelope("request body must be valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var top map[string]json.RawMessage
	if err := dec.Decode(&top); err != nil {
		return nil, errEnvelope("request body must be a JSON object")
	}
	if top == nil {
		return nil, errEnvelope("request body must be a JSON object, not null")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errEnvelope("unexpected trailing tokens after request JSON object")
	}
	if len(top) != 1 {
		return nil, errEnvelope(`request envelope must contain only the "args" key`)
	}
	argsRaw, ok := top["args"]
	if !ok {
		return nil, errEnvelope(`request envelope missing required "args" key`)
	}
	argsTrim := bytes.TrimSpace(argsRaw)
	if len(argsTrim) == 0 || argsTrim[0] != '{' {
		return nil, errEnvelope(`"args" must be a JSON object`)
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(argsTrim, &args); err != nil {
		return nil, errEnvelope(`"args" must be a valid JSON object`)
	}
	for k, v := range args {
		if err := ValidateValueJSON(v); err != nil {
			return nil, &BadArgumentError{Message: fmt.Sprintf("argument %q: %v", k, err)}
		}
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
