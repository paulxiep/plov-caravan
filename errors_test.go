package caravan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestErrorKindOrder(t *testing.T) {
	for i, k := range []ErrorKind{
		ErrInvalid, ErrUnsupportedVersion, ErrUnknownTarget, ErrCannotHonor,
		ErrLocked, ErrStalePlan, ErrRunner, ErrPartialApply,
	} {
		if int(k) != i+1 {
			t.Errorf("kind #%d has value %d, want %d", i+1, int(k), i+1)
		}
		if strings.HasPrefix(k.String(), "ErrorKind(") {
			t.Errorf("kind %d has no name", int(k))
		}
	}
}

func TestErrorKindString(t *testing.T) {
	for _, tc := range []struct {
		k    ErrorKind
		want string
	}{
		{ErrInvalid, "invalid input"},
		{ErrPartialApply, "partially applied"},
		{0, "ErrorKind(0)"},
		{9, "ErrorKind(9)"},
		{-3, "ErrorKind(-3)"},
	} {
		if got := tc.k.String(); got != tc.want {
			t.Errorf("ErrorKind(%d).String() = %q, want %q", int(tc.k), got, tc.want)
		}
	}
}

// TestErrorKindFormats checks the exact text, since package fmt turns a panic in
// String into text of its own.
func TestErrorKindFormats(t *testing.T) {
	for _, tc := range []struct {
		k             ErrorKind
		text, decimal string
	}{
		{ErrInvalid, "invalid input", "1"},
		{0, "ErrorKind(0)", "0"},
		{9, "ErrorKind(9)", "9"},
		{-1, "ErrorKind(-1)", "-1"},
		{math.MaxInt, fmt.Sprintf("ErrorKind(%d)", math.MaxInt), strconv.Itoa(math.MaxInt)},
		{math.MinInt, fmt.Sprintf("ErrorKind(%d)", math.MinInt), strconv.Itoa(math.MinInt)},
	} {
		got := []string{tc.k.String(), fmt.Sprintf("%v", tc.k), fmt.Sprintf("%s", tc.k), fmt.Sprintf("%q", tc.k), fmt.Sprintf("%d", tc.k)}
		want := []string{tc.text, tc.text, tc.text, strconv.Quote(tc.text), tc.decimal}
		if !slices.Equal(got, want) {
			t.Errorf("ErrorKind(%s): String, %%v, %%s, %%q, %%d = %q, want %q", tc.decimal, got, want)
		}
		if got, err := json.Marshal(tc.k); err != nil || string(got) != tc.decimal {
			t.Errorf("ErrorKind(%s): json.Marshal = %s, %v; want the number", tc.decimal, got, err)
		}
	}
}

func TestErrorMessage(t *testing.T) {
	diags := Diagnostics{{Severity: SeverityError, Code: "wagons.options-invalid", Message: "bad dir"}, {Severity: SeverityError, Message: "x"}}
	var nilErr *Error
	for _, tc := range []struct {
		name string
		e    *Error
		want string
	}{
		{"nil receiver", nilErr, "caravan: <nil>"},
		{"zero value", &Error{}, "caravan: ErrorKind(0)"},
		{"unknown kind", &Error{Kind: 42, Op: "load"}, "caravan load: ErrorKind(42)"},
		{"diagnostics", &Error{Kind: ErrInvalid, Op: "wagons", Diagnostics: diags}, "caravan wagons: invalid input: 2 diagnostics, first: bad dir [wagons.options-invalid]"},
		{"one diagnostic", &Error{Kind: ErrInvalid, Op: "wagons", Diagnostics: diags[:1]}, "caravan wagons: invalid input: bad dir [wagons.options-invalid]"},
		{"empty diagnostics", &Error{Kind: ErrInvalid, Op: "wagons", Diagnostics: Diagnostics{}}, "caravan wagons: invalid input"},
		{"cause", &Error{Kind: ErrRunner, Op: "plan", Err: io.EOF}, "caravan plan: runner failed: EOF"},
	} {
		if got := tc.e.Error(); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestErrorUnwrap(t *testing.T) {
	var nilErr *Error
	if nilErr.Unwrap() != nil {
		t.Error("nil receiver unwraps to non-nil")
	}
	if (&Error{Kind: ErrInvalid}).Unwrap() != nil {
		t.Error("nil Err unwraps to non-nil")
	}
	var err error = &Error{Kind: ErrRunner, Err: io.ErrUnexpectedEOF}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Error("errors.Is does not reach Err")
	}
	var as *Error
	if !errors.As(err, &as) || as.Kind != ErrRunner {
		t.Error("errors.As does not find the Error")
	}
}
