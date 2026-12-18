package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

func strPtr(s string) *string { return &s }

func TestAssertOutcomeTriStateCode(t *testing.T) {
	vecEmpty := peer.Vector{
		ID:     "v-empty",
		Expect: peer.Expectation{Outcome: "error", Category: "auth", Status: 401, Code: strPtr("")},
	}
	if err := assertOutcome(vecEmpty, peer.DriverOutcome{
		ID: "v-empty", Outcome: "error", Category: "auth", Status: 401, Code: "", Message: "denied",
	}); err != nil {
		t.Fatalf("expected empty code match to pass, got %v", err)
	}
	if err := assertOutcome(vecEmpty, peer.DriverOutcome{
		ID: "v-empty", Outcome: "error", Category: "auth", Status: 401, Code: "unauthenticated", Message: "denied",
	}); err == nil {
		t.Fatal("expected invented code 'unauthenticated' to fail when expect.code is \"\"")
	}

	vecOmitted := peer.Vector{
		ID:     "v-omitted",
		Expect: peer.Expectation{Outcome: "error", Category: "auth", Status: 401, Code: nil},
	}
	if err := assertOutcome(vecOmitted, peer.DriverOutcome{
		ID: "v-omitted", Outcome: "error", Category: "auth", Status: 401, Code: "anything", Message: "denied",
	}); err != nil {
		t.Fatalf("expected omitted code expectation to skip code check, got %v", err)
	}

	vecWrongStatus := peer.Vector{
		ID:     "v-status",
		Expect: peer.Expectation{Outcome: "error", Category: "auth", Status: 401, Code: strPtr("")},
	}
	if err := assertOutcome(vecWrongStatus, peer.DriverOutcome{
		ID: "v-status", Outcome: "error", Category: "auth", Status: 403, Code: "", Message: "denied",
	}); err == nil {
		t.Fatal("expected wrong HTTP status to fail assertOutcome")
	}
}

func TestParseVectorSuiteRejectsNullCode(t *testing.T) {
	raw := []byte(`{
		"format": "build.caravanserai.rpc.vectors",
		"wireVersion": 2,
		"sharedToken": "tok",
		"maxBodyBytes": 65536,
		"vectors": [{
			"id": "bad-null-code",
			"description": "null code must be rejected",
			"kind": "call",
			"method": "ping",
			"args": {},
			"expect": {"outcome": "error", "category": "auth", "status": 401, "code": null}
		}]
	}`)
	if _, err := peer.ParseVectorSuite(raw); err == nil {
		t.Fatal("expected ParseVectorSuite to reject expect.code: null")
	}
}

func TestVerifyClientRunRejectsExtraRequestAndRedirectHit(t *testing.T) {
	suite := &peer.VectorSuite{
		Format:       "build.caravanserai.rpc.vectors",
		WireVersion:  2,
		SharedToken:  "tok",
		MaxBodyBytes: 65536,
	}
	call := resolvedCall{
		Vector: peer.Vector{
			ID:     "c1",
			Kind:   "call",
			Method: "ping",
			Args:   map[string]json.RawMessage{},
			Expect: peer.Expectation{Outcome: "error", Category: "transport", Status: 307, Code: strPtr("")},
		},
	}
	srv, err := peer.NewConformanceServer(wire.ServerConfig{AuthMode: wire.AuthBearer, SharedToken: "tok", MaxBodyBytes: 65536}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fp := peer.NewFaultPeer(srv, []peer.Vector{call.Vector})
	redirectRec := peer.NewRequestRecorder(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	ts := httptest.NewServer(fp)
	defer ts.Close()
	redirTS := httptest.NewServer(redirectRec)
	defer redirTS.Close()

	// Send 1 request to fp AND 1 request to redirect target -> must fail on redirect hit.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/_caravan/rpc/Conformance/ping", strings.NewReader(`{"args":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Caravan-Rpc-Version", "2")
	req.Header.Set("X-Caravan-Rpc-Interface", "Conformance")
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	r2, err := http.Get(redirTS.URL + "/target")
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()

	line := []byte(`{"id":"c1","outcome":"error","category":"transport","status":307,"code":"","message":"redirect"}` + "\n")
	if err := verifyClientRun(suite, []resolvedCall{call}, fp, redirectRec, line, peer.InterfaceName, nil, nil); err == nil || !strings.Contains(err.Error(), "redirect target") {
		t.Fatalf("expected redirect-target hit error, got %v", err)
	}

	// Reset redirectRec, send a 2nd request to fp -> must fail on extra request count.
	redirectRec.Reset()
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/_caravan/rpc/Conformance/ping", strings.NewReader(`{"args":{}}`))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if err := verifyClientRun(suite, []resolvedCall{call}, fp, redirectRec, line, peer.InterfaceName, nil, nil); err == nil || !strings.Contains(err.Error(), "expected 1") {
		t.Fatalf("expected extra-request error, got %v", err)
	}
}


func TestAssertOutcomeEmptyMessageFallbackCapAndSpaceCode(t *testing.T) {
	// Explicit empty expected message rejects a non-empty reason phrase.
	vecEmptyMsg := peer.Vector{
		ID:     "v-empty-msg",
		Expect: peer.Expectation{Outcome: "error", Category: "auth", Status: 401, Code: strPtr("Odd"), Message: strPtr("")},
	}
	if err := assertOutcome(vecEmptyMsg, peer.DriverOutcome{
		ID: "v-empty-msg", Outcome: "error", Category: "auth", Status: 401, Code: "Odd", Message: "",
	}); err != nil {
		t.Fatalf("expected empty message match to pass, got %v", err)
	}
	if err := assertOutcome(vecEmptyMsg, peer.DriverOutcome{
		ID: "v-empty-msg", Outcome: "error", Category: "auth", Status: 401, Code: "Odd", Message: "Unauthorized",
	}); err == nil {
		t.Fatalf("expected non-empty message to fail explicit empty expectation")
	}

	// Non-200 fallback diagnostic exceeding 512 characters fails.
	vecFallback := peer.Vector{
		ID:     "v-fallback",
		Expect: peer.Expectation{Outcome: "error", Category: "transport", Status: 503, Code: strPtr("")},
	}
	if err := assertOutcome(vecFallback, peer.DriverOutcome{
		ID: "v-fallback", Outcome: "error", Category: "transport", Status: 503, Code: "", Message: strings.Repeat("x", 512),
	}); err != nil {
		t.Fatalf("expected 512-char fallback to pass, got %v", err)
	}
	if err := assertOutcome(vecFallback, peer.DriverOutcome{
		ID: "v-fallback", Outcome: "error", Category: "transport", Status: 503, Code: "", Message: strings.Repeat("x", 513),
	}); err == nil {
		t.Fatalf("expected 513-char fallback to fail")
	}

	// Non-200 whitespace-only code is accepted by ValidateVectorSuite and matched exactly.
	suite := &peer.VectorSuite{
		Format:       "build.caravanserai.rpc.vectors",
		WireVersion:  2,
		SharedToken:  "tok",
		MaxBodyBytes: 65536,
		Vectors: []peer.Vector{
			{
				ID:          "v-space-code",
				Kind:        "call",
				Description: "whitespace code",
				Method:      "ping",
				Args:        map[string]json.RawMessage{},
				Expect:      peer.Expectation{Outcome: "error", Category: "auth", Status: 401, Code: strPtr(" "), Message: strPtr("m")},
			},
		},
	}
	if err := peer.ValidateVectorSuite(suite); err != nil {
		t.Fatalf("expected whitespace-only non-200 expect.code to be valid, got %v", err)
	}
}
