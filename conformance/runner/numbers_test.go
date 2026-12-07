package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

func TestConformanceNumberTypes(t *testing.T) {
	for _, tc := range []struct {
		method, field, want, got string
		equal                    bool
	}{
		{"echo_optional", "count", "7", "7.0", false},
		{"echo_scalars", "n", "7", "7e0", false},
		{"echo_collections", "counts", `{"f":7}`, `{"f":7.0}`, false},
		{"echo_collections", "counts", `{"f":7.0}`, `{"f":7}`, false},
		{"echo_collections", "counts", `{"f":7}`, `{"f":7}`, true},
		{"echo_scalars", "f", "7", "7.0", true},
		{"echo_scalars", "f", "1e18", "1000000000000000000", true},
		{"echo_scalars", "f", "1000000000000000001", "1000000000000000000", true},
	} {
		want := json.RawMessage(`{"` + tc.field + `":` + tc.want + `}`)
		got := json.RawMessage(`{"` + tc.field + `":` + tc.got + `}`)
		if resultEqual(tc.method, want, got) != tc.equal {
			t.Errorf("%s: compared %s and %s, want equal=%v", tc.method, want, got, tc.equal)
		}
	}
	if fieldEqual("async_echo", "delay_ms", json.RawMessage("1"), json.RawMessage("1e0")) {
		t.Error("async_echo accepted exponent notation for delay_ms")
	}
}

func TestRecordedCallAndDriverRespectIntegerType(t *testing.T) {
	v := peer.Vector{
		ID: "optional", Method: "echo_optional",
		Args:   map[string]json.RawMessage{"req": json.RawMessage(`"x"`), "count": json.RawMessage("7")},
		Expect: peer.Expectation{Outcome: "ok", Result: json.RawMessage(`{"req":"x","label":"default","tag":null,"count":7}`)},
	}
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	h.Set(wire.HeaderWireVersion, wire.Version)
	h.Set(wire.HeaderInterface, peer.InterfaceName)
	for _, count := range []string{"7", "7.0"} {
		result := `{"req":"x","label":"default","tag":null,"count":` + count + `}`
		req := peer.RecordedRequest{
			Method: http.MethodPost, Path: wire.PathPrefix + peer.InterfaceName + "/" + v.Method, Headers: h,
			RawBody: []byte(`{"args":{"req":"x","count":` + count + `}}`),
		}
		exchange := peer.RecordedExchange{
			ResponseStatus: http.StatusOK, ResponseHeaders: h,
			ResponseBody: []byte(`{"ok":true,"result":` + result + `}`),
		}
		out := peer.DriverOutcome{ID: v.ID, Outcome: "ok", Result: json.RawMessage(result)}
		for source, err := range map[string]error{
			"recorded request":  verifyRecordedCallRequest(&peer.VectorSuite{}, v, req),
			"recorded response": verifyRecordedServerResponse(v, exchange),
			"driver output":     assertOutcome(v, out),
		} {
			if (err == nil) != (count == "7") {
				t.Errorf("%s: count=%s, error=%v", source, count, err)
			}
		}
	}
}
