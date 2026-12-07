package wire

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestResponseValueValidation(t *testing.T) {
	badResult := []byte(`{"ok":true,"result":{"readings":[1e999]}}`)
	badDetails := []byte(`{"ok":false,"error":{"code":"Range","message":"range","details":{"readings":[1e999]}}}`)
	if _, err := ValidateSuccessEnvelope(badResult); err == nil {
		t.Error("accepted out-of-range result")
	}
	if _, _, _, err := ValidateErrorEnvelope(badDetails); err == nil {
		t.Error("accepted out-of-range error details")
	}

	var raw json.RawMessage
	for _, tc := range []struct {
		name string
		body []byte
		out  any
	}{
		{"discarded result", badResult, nil},
		{"raw result", badResult, &raw},
		{"error details", badDetails, nil},
		{"invalid UTF-8", []byte("{\"ok\":true,\"result\":\"\xff\"}"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := parseOKResponse(tc.body, tc.out)
			var transport *TransportError
			if !errors.As(err, &transport) || transport.Status != http.StatusOK {
				t.Fatalf("expected transport error with HTTP 200, got %v", err)
			}
		})
	}

	const result = `[1.000e18,9007199254740991]`
	if err := parseOKResponse([]byte(`{"ok":true,"result":`+result+`}`), &raw); err != nil || string(raw) != result {
		t.Fatalf("expected original finite number tokens, got %s, %v", raw, err)
	}
}
