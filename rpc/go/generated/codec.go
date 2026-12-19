package generated

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/paulxiep/caravan/conformance/wire"
)

// MaxDepth is the maximum JSON container nesting depth permitted by Wire 2.
const MaxDepth = 256

// ErrTooDeep is returned when a value exceeds MaxDepth container nesting levels.
var ErrTooDeep = errors.New("value exceeds maximum nesting depth of 256")

// IsNull reports whether raw is the JSON literal null (ignoring surrounding JSON whitespace).
func IsNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// EncodeBool encodes a boolean to strict JSON.
func EncodeBool(v bool, _ int) (json.RawMessage, error) {
	if v {
		return json.RawMessage("true"), nil
	}
	return json.RawMessage("false"), nil
}

// DecodeBool decodes a strict JSON boolean (rejecting null, numbers, strings, etc.).
func DecodeBool(raw json.RawMessage, _ int) (bool, error) {
	trim := bytes.TrimSpace(raw)
	if bytes.Equal(trim, []byte("true")) {
		return true, nil
	}
	if bytes.Equal(trim, []byte("false")) {
		return false, nil
	}
	return false, fmt.Errorf("expected boolean, got %s", string(trim))
}

// EncodeInt encodes a safe integer within ±(2^53-1).
func EncodeInt(v int64, _ int) (json.RawMessage, error) {
	if v < wire.MinSafeInteger || v > wire.MaxSafeInteger {
		return nil, fmt.Errorf("integer %d out of safe range [%d, %d]", v, wire.MinSafeInteger, wire.MaxSafeInteger)
	}
	return json.RawMessage(strconv.FormatInt(v, 10)), nil
}

// DecodeInt decodes a strict safe JSON integer.
func DecodeInt(raw json.RawMessage, _ int) (int64, error) {
	return wire.ParseSafeInt(raw)
}

// EncodeFloat encodes a finite IEEE-754 float64.
func EncodeFloat(v float64, _ int) (json.RawMessage, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, errors.New("number must be a finite IEEE-754 float")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

// DecodeFloat decodes a strict finite JSON number.
func DecodeFloat(raw json.RawMessage, _ int) (float64, error) {
	return wire.ParseFiniteFloat(raw)
}

// EncodeString encodes a valid UTF-8 string.
func EncodeString(v string, _ int) (json.RawMessage, error) {
	if !utf8.ValidString(v) {
		return nil, errors.New("string is not valid UTF-8")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

// DecodeString decodes a strict JSON string containing valid UTF-8.
func DecodeString(raw json.RawMessage, _ int) (string, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 || trim[0] != '"' {
		return "", fmt.Errorf("expected string, got %s", string(trim))
	}
	if !utf8.Valid(trim) {
		return "", errors.New("string bytes are not valid UTF-8")
	}
	var s string
	if err := json.Unmarshal(trim, &s); err != nil {
		return "", fmt.Errorf("invalid string: %w", err)
	}
	if !utf8.ValidString(s) {
		return "", errors.New("decoded string is not valid UTF-8")
	}
	return s, nil
}

// EncodeBytes encodes raw bytes as strict standard padded RFC 4648 base64.
// A nil slice encodes as the empty base64 string "".
func EncodeBytes(v []byte, _ int) (json.RawMessage, error) {
	if len(v) == 0 {
		return json.RawMessage(`""`), nil
	}
	b, err := json.Marshal(wire.EncodeBytes(v))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

// DecodeBytes decodes a strict standard padded RFC 4648 base64 JSON string.
func DecodeBytes(raw json.RawMessage, depth int) ([]byte, error) {
	s, err := DecodeString(raw, depth)
	if err != nil {
		return nil, fmt.Errorf("bytes value must be a base64 string: %w", err)
	}
	decoded, err := wire.DecodeBytes(s)
	if err != nil {
		return nil, err
	}
	if decoded == nil {
		decoded = []byte{}
	}
	return decoded, nil
}

// EncodeEnum validates that v is one of allowed and encodes it as a JSON string.
func EncodeEnum[E ~string](v E, allowed []E) (json.RawMessage, error) {
	if !slices.Contains(allowed, v) {
		return nil, fmt.Errorf("unknown enum value %q", string(v))
	}
	return EncodeString(string(v), 0)
}

// DecodeEnum decodes a JSON string and validates membership in allowed.
func DecodeEnum[E ~string](raw json.RawMessage, allowed []E) (E, error) {
	s, err := DecodeString(raw, 0)
	if err != nil {
		var zero E
		return zero, err
	}
	v := E(s)
	if !slices.Contains(allowed, v) {
		var zero E
		return zero, fmt.Errorf("unknown enum value %q", s)
	}
	return v, nil
}

// NullableEncoder returns an encoder for *T wrapping enc.
func NullableEncoder[T any](enc func(T, int) (json.RawMessage, error)) func(*T, int) (json.RawMessage, error) {
	return func(v *T, depth int) (json.RawMessage, error) {
		return EncodeNullable(v, enc, depth)
	}
}

// NullableDecoder returns a decoder for *T wrapping dec.
func NullableDecoder[T any](dec func(json.RawMessage, int) (T, error)) func(json.RawMessage, int) (*T, error) {
	return func(raw json.RawMessage, depth int) (*T, error) {
		return DecodeNullable(raw, dec, depth)
	}
}

// SliceEncoder returns an encoder for []T wrapping enc.
func SliceEncoder[T any](enc func(T, int) (json.RawMessage, error)) func([]T, int) (json.RawMessage, error) {
	return func(s []T, depth int) (json.RawMessage, error) {
		return EncodeSlice(s, enc, depth)
	}
}

// SliceDecoder returns a decoder for []T wrapping dec.
func SliceDecoder[T any](dec func(json.RawMessage, int) (T, error)) func(json.RawMessage, int) ([]T, error) {
	return func(raw json.RawMessage, depth int) ([]T, error) {
		return DecodeSlice(raw, dec, depth)
	}
}

// MapEncoder returns an encoder for map[string]V wrapping enc.
func MapEncoder[V any](enc func(V, int) (json.RawMessage, error)) func(map[string]V, int) (json.RawMessage, error) {
	return func(m map[string]V, depth int) (json.RawMessage, error) {
		return EncodeMap(m, enc, depth)
	}
}

// MapDecoder returns a decoder for map[string]V wrapping dec.
func MapDecoder[V any](dec func(json.RawMessage, int) (V, error)) func(json.RawMessage, int) (map[string]V, error) {
	return func(raw json.RawMessage, depth int) (map[string]V, error) {
		return DecodeMap(raw, dec, depth)
	}
}

// EncodeNullable encodes a pointer value, emitting JSON null when v is nil.
func EncodeNullable[T any](v *T, enc func(T, int) (json.RawMessage, error), depth int) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage("null"), nil
	}
	return enc(*v, depth)
}

// DecodeNullable decodes a nullable JSON value, returning nil for JSON null.
func DecodeNullable[T any](raw json.RawMessage, dec func(json.RawMessage, int) (T, error), depth int) (*T, error) {
	if IsNull(raw) {
		return nil, nil
	}
	val, err := dec(raw, depth)
	if err != nil {
		return nil, err
	}
	return &val, nil
}

// EncodeSlice encodes a slice to a JSON array. A nil slice encodes as [].
func EncodeSlice[T any](s []T, enc func(T, int) (json.RawMessage, error), depth int) (json.RawMessage, error) {
	if depth >= MaxDepth {
		return nil, ErrTooDeep
	}
	if len(s) == 0 {
		return json.RawMessage("[]"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, elem := range s {
		if i > 0 {
			buf.WriteByte(',')
		}
		b, err := enc(elem, depth+1)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		buf.Write(b)
	}
	buf.WriteByte(']')
	return json.RawMessage(buf.Bytes()), nil
}

// DecodeSlice decodes a strict JSON array into a non-nil Go slice.
func DecodeSlice[T any](raw json.RawMessage, dec func(json.RawMessage, int) (T, error), depth int) ([]T, error) {
	if depth >= MaxDepth {
		return nil, ErrTooDeep
	}
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 || trim[0] != '[' {
		return nil, fmt.Errorf("expected array, got %s", string(trim))
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trim, &elems); err != nil {
		return nil, fmt.Errorf("invalid array: %w", err)
	}
	out := make([]T, len(elems))
	for i, elemRaw := range elems {
		val, err := dec(elemRaw, depth+1)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		out[i] = val
	}
	return out, nil
}

// EncodeMap encodes a string-keyed map to a JSON object with sorted keys.
// A nil map encodes as {}.
func EncodeMap[V any](m map[string]V, enc func(V, int) (json.RawMessage, error), depth int) (json.RawMessage, error) {
	if depth >= MaxDepth {
		return nil, ErrTooDeep
	}
	if len(m) == 0 {
		return json.RawMessage("{}"), nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		if !utf8.ValidString(k) {
			return nil, errors.New("map key is not valid UTF-8")
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := enc(m[k], depth+1)
		if err != nil {
			return nil, fmt.Errorf("[%q]: %w", k, err)
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return json.RawMessage(buf.Bytes()), nil
}

// DecodeObject decodes a strict JSON object (rejecting null and non-objects)
// into an exact-key map without touching Go struct reflection.
func DecodeObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 || trim[0] != '{' {
		return nil, fmt.Errorf("expected object, got %s", string(trim))
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trim, &fields); err != nil {
		return nil, fmt.Errorf("invalid object: %w", err)
	}
	if fields == nil {
		return nil, errors.New("expected object, got null")
	}
	return fields, nil
}

// DecodeMap decodes a strict JSON object into a non-nil Go map.
func DecodeMap[V any](raw json.RawMessage, dec func(json.RawMessage, int) (V, error), depth int) (map[string]V, error) {
	if depth >= MaxDepth {
		return nil, ErrTooDeep
	}
	fields, err := DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]V, len(fields))
	for k, vRaw := range fields {
		val, err := dec(vRaw, depth+1)
		if err != nil {
			return nil, fmt.Errorf("[%q]: %w", k, err)
		}
		out[k] = val
	}
	return out, nil
}

// StructField holds one encoded field of a closed struct in wire-name order.
type StructField struct {
	Name  string
	Value json.RawMessage
}

// EncodeStruct writes a closed struct's fields in the exact order given
// (callers pass fields sorted by wire name).
func EncodeStruct(fields []StructField, depth int) (json.RawMessage, error) {
	if depth >= MaxDepth {
		return nil, ErrTooDeep
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(f.Name)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(f.Value)
	}
	buf.WriteByte('}')
	return json.RawMessage(buf.Bytes()), nil
}

// CheckStructKeys verifies that every key in fields is in allowed (exact byte-for-byte match).
func CheckStructKeys(fields map[string]json.RawMessage, allowed map[string]struct{}) error {
	for k := range fields {
		if _, ok := allowed[k]; !ok {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

// CheckArgsKeys verifies that every argument key in args is in allowed.
// Unknown parameter names return *wire.BadArgumentError.
func CheckArgsKeys(args map[string]json.RawMessage, allowed map[string]struct{}) error {
	for k := range args {
		if _, ok := allowed[k]; !ok {
			return &wire.BadArgumentError{Message: fmt.Sprintf("unknown argument %q", k)}
		}
	}
	return nil
}

// DecodeRequiredArg extracts and decodes a required parameter from args.
func DecodeRequiredArg[T any](args map[string]json.RawMessage, name string, dec func(json.RawMessage, int) (T, error)) (T, error) {
	raw, ok := args[name]
	if !ok {
		var zero T
		return zero, &wire.BadArgumentError{Message: fmt.Sprintf("missing required argument %q", name)}
	}
	val, err := dec(raw, 2)
	if err != nil {
		var zero T
		return zero, &wire.BadArgumentError{Message: fmt.Sprintf("invalid argument %q: %v", name, err)}
	}
	return val, nil
}

// DecodeOptionalArg extracts and decodes an optional parameter from args.
// When omitted, a fresh per-call value is decoded from defaultJSON.
// When present as JSON null for a non-nullable T, dec rejects it with *wire.BadArgumentError.
func DecodeOptionalArg[T any](args map[string]json.RawMessage, name string, defaultJSON string, dec func(json.RawMessage, int) (T, error)) (T, error) {
	raw, ok := args[name]
	if !ok {
		val, err := dec(json.RawMessage(defaultJSON), 2)
		if err != nil {
			var zero T
			return zero, fmt.Errorf("decode default for %q: %w", name, err)
		}
		return val, nil
	}
	val, err := dec(raw, 2)
	if err != nil {
		var zero T
		return zero, &wire.BadArgumentError{Message: fmt.Sprintf("invalid argument %q: %v", name, err)}
	}
	return val, nil
}

// BadArgContractError constructs a client-side *wire.ContractError (Status 0,
// Code "bad-argument") when caller argument encoding fails before sending.
func BadArgContractError(param string, err error) error {
	return &wire.ContractError{
		Status:  0,
		Code:    wire.CodeBadArgument,
		Message: fmt.Sprintf("invalid argument %q: %v", param, err),
		Cause:   err,
	}
}

// Call invokes a typed RPC method with a non-void result over wire.Client.
func Call[R any](
	ctx context.Context,
	client *wire.Client,
	iface string,
	ifaceHeader string,
	method string,
	args map[string]any,
	decodeResult func(json.RawMessage, int) (R, error),
	mapErr func(*wire.RemoteError) error,
) (R, error) {
	var zero R
	var rawResult json.RawMessage
	err := client.Call(ctx, iface, ifaceHeader, method, args, &rawResult)
	if err != nil {
		if rem, ok := err.(*wire.RemoteError); ok && rem != nil {
			if mapErr != nil {
				return zero, mapErr(rem)
			}
			return zero, rem
		}
		return zero, err
	}
	res, err := decodeResult(rawResult, 1)
	if err != nil {
		return zero, &wire.TransportError{
			Status:  http.StatusOK,
			Message: fmt.Sprintf("decode %s.%s result: %v", iface, method, err),
			Cause:   err,
		}
	}
	return res, nil
}

// CallVoid invokes a typed void RPC method over wire.Client.
func CallVoid(
	ctx context.Context,
	client *wire.Client,
	iface string,
	ifaceHeader string,
	method string,
	args map[string]any,
	mapErr func(*wire.RemoteError) error,
) error {
	var rawResult json.RawMessage
	err := client.Call(ctx, iface, ifaceHeader, method, args, &rawResult)
	if err != nil {
		if rem, ok := err.(*wire.RemoteError); ok && rem != nil {
			if mapErr != nil {
				return mapErr(rem)
			}
			return rem
		}
		return err
	}
	if !IsNull(rawResult) {
		return &wire.TransportError{
			Status:  http.StatusOK,
			Message: fmt.Sprintf("decode %s.%s result: expected null for void method, got %s", iface, method, string(bytes.TrimSpace(rawResult))),
		}
	}
	return nil
}

// MapProviderError converts a provider method's returned error into either a
// logical *wire.ErrorBody (HTTP 200 ok:false) or an internal server error
// (HTTP 500 internal). Only declared errors (recognized by encodeDeclared) and
// *wire.RemoteError become logical errors; any other error becomes a 500
// internal (never accidentally mapped to 400 bad-argument).
func MapProviderError(err error, encodeDeclared func(error) (*wire.ErrorBody, bool, error)) (*wire.ErrorBody, error) {
	if err == nil {
		return nil, nil
	}
	rv := reflect.ValueOf(err)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Chan, reflect.Map, reflect.Slice:
		if rv.IsNil() {
			return nil, fmt.Errorf("provider returned typed-nil error (%T)", err)
		}
	}
	// A downstream call failure is internal here. Its cause can contain
	// an application error even when no logical reply was received.
	var auth *wire.AuthError
	var contract *wire.ContractError
	var transport *wire.TransportError
	if errors.As(err, &auth) || errors.As(err, &contract) || errors.As(err, &transport) {
		return nil, errors.New(safeErrorString(err))
	}
	if encodeDeclared != nil {
		if body, matched, encErr := encodeDeclared(err); matched {
			if encErr != nil {
				return nil, fmt.Errorf("encode declared error details: %v", encErr)
			}
			return body, nil
		}
	}
	var rem *wire.RemoteError
	if errors.As(err, &rem) {
		if rem == nil {
			return nil, errors.New("provider returned typed-nil *wire.RemoteError")
		}
		if rem.Code == "" {
			return nil, errors.New("provider returned *wire.RemoteError with empty Code")
		}
		return &wire.ErrorBody{
			Code:    rem.Code,
			Message: rem.Message,
			Details: rem.Details,
		}, nil
	}
	// Wrap as a fresh non-BadArgumentError so wire.Server always emits 500 internal.
	return nil, errors.New(safeErrorString(err))
}

// CallWithTimeout invokes a typed RPC method over wire.Client, clamping ctx to
// timeout when timeout > 0 (even when ctx already has a longer deadline).
func CallWithTimeout[R any](
	ctx context.Context,
	client *wire.Client,
	timeout time.Duration,
	iface string,
	ifaceHeader string,
	method string,
	args map[string]any,
	decodeResult func(json.RawMessage, int) (R, error),
	mapErr func(*wire.RemoteError) error,
) (R, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return Call(ctx, client, iface, ifaceHeader, method, args, decodeResult, mapErr)
}

// CallVoidWithTimeout invokes a typed void RPC method over wire.Client,
// clamping ctx to timeout when timeout > 0.
func CallVoidWithTimeout(
	ctx context.Context,
	client *wire.Client,
	timeout time.Duration,
	iface string,
	ifaceHeader string,
	method string,
	args map[string]any,
	mapErr func(*wire.RemoteError) error,
) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return CallVoid(ctx, client, iface, ifaceHeader, method, args, mapErr)
}

// DecodeDefault materializes a fresh copy of a parameter's JSON default value
// on every direct local call.
func DecodeDefault[T any](defaultJSON string, dec func(json.RawMessage, int) (T, error)) (T, error) {
	return dec(json.RawMessage(defaultJSON), 2)
}

// FunctionUnsupportedError returns the contract error emitted when a caller
// attempts to invoke a callee resolved to mode "function".
func FunctionUnsupportedError(iface, method string) error {
	return &wire.ContractError{
		Status:  0,
		Code:    "function-unsupported",
		Message: fmt.Sprintf("%s.%s: %s is configured with function mode, which requires platform request signing unsupported by the Go SDK", iface, method, iface),
	}
}

// NoProviderError returns the contract error emitted when a local call has no
// provider registered in the current process.
func NoProviderError(iface, method string) error {
	return &wire.ContractError{
		Status:  0,
		Code:    "no-provider",
		Message: fmt.Sprintf("%s.%s: no provider registered in this process for %s", iface, method, iface),
	}
}

// IsNilValue reports whether v is nil or a typed-nil reference value.
func IsNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func safeErrorString(err error) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprintf("error formatting %T panicked: %v", err, r)
		}
	}()
	return err.Error()
}
