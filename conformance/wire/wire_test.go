package wire_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
)

func newTestServer(t *testing.T, cfg wire.ServerConfig) (*wire.Server, *httptest.Server) {
	t.Helper()
	srv, err := wire.NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.RegisterInterface(wire.InterfaceSpec{
		Name: "Billing",
		Methods: map[string]wire.MethodFunc{
			"ping": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				if len(args) != 0 {
					return nil, nil, &wire.BadArgumentError{Message: "unexpected argument"}
				}
				return nil, nil, nil
			},
			"echo_num": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				f, err := wire.ParseFiniteFloat(args["f"])
				if err != nil {
					return nil, nil, &wire.BadArgumentError{Message: err.Error()}
				}
				n, err := wire.ParseSafeInt(args["n"])
				if err != nil {
					return nil, nil, &wire.BadArgumentError{Message: err.Error()}
				}
				return map[string]any{"f": f, "n": n}, nil, nil
			},
			"echo_trace": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				tc, _ := wire.TraceContextFrom(ctx)
				return map[string]string{
					"traceparent": tc.Traceparent,
					"tracestate":  tc.Tracestate,
				}, nil, nil
			},
			"fail": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				return nil, &wire.ErrorBody{
					Code:    "CardDeclined",
					Message: "insufficient funds",
					Details: json.RawMessage(`{"retryable":false}`),
				}, nil
			},
			"boom": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				panic("unexpected panic")
			},
			"slow": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				select {
				case <-time.After(300 * time.Millisecond):
					return "done", nil, nil
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				}
			},
		},
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, ts
}

func doRaw(t *testing.T, method, url string, headers map[string]string, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, string(raw)
}

func TestUnknownAuthModeRejectedAndFailsClosed(t *testing.T) {
	if _, err := wire.NewServer(wire.ServerConfig{AuthMode: wire.AuthMode(99)}); err == nil {
		t.Fatalf("expected NewServer to reject unknown AuthMode(99)")
	}
	// Even a zero-value Server struct fails closed (AuthBearer with empty token -> 401).
	var zeroSrv wire.Server
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/_caravan/rpc/Billing/ping", strings.NewReader(`{"args":{}}`))
	req.Header.Set(wire.HeaderWireVersion, wire.Version)
	zeroSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected zero-value Server to fail closed with 401, got %d", rec.Code)
	}
}

func TestEightStepPrecedenceAndAuthUnknownInterface(t *testing.T) {
	srv, ts := newTestServer(t, wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  "shared-secret",
		MaxBodyBytes: 128,
	})
	bigBody := `{"args":{"pad":"` + strings.Repeat("x", 256) + `"}}`

	// Step 1 beats Step 2 (no auth), Step 4 (unknown iface), and Step 6 (oversized body).
	resp, body := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Unknown/nope", map[string]string{
		"Content-Type":         "application/json",
		wire.HeaderWireVersion: "1",
		wire.HeaderInterface:   "Unknown@9.9.9",
	}, bigBody)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, wire.CodeUnsupportedVersion) {
		t.Fatalf("Step 1 failed: status=%d body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get(wire.HeaderWireVersion) != wire.Version {
		t.Fatalf("missing response wire version header")
	}

	// Step 2: invalid credentials yield identical 401 on known and unknown interfaces (body unread).
	rKnown, bKnown := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Billing",
		wire.HeaderAuthorization: "Bearer wrong",
	}, bigBody)
	rUnknown, bUnknown := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Unknown/ping", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Unknown",
		wire.HeaderAuthorization: "Bearer wrong",
	}, bigBody)
	if rKnown.StatusCode != http.StatusUnauthorized || rUnknown.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for both known (%d) and unknown (%d)", rKnown.StatusCode, rUnknown.StatusCode)
	}
	if bKnown != bUnknown {
		t.Fatalf("401 response differed between known and unknown interface:\nknown:   %s\nunknown: %s", bKnown, bUnknown)
	}

	// Step 2 -> Step 4: valid shared token on ready server reaches 404 unknown-interface.
	rValidUnknown, bValidUnknown := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Unknown/ping", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Unknown",
		wire.HeaderAuthorization: "Bearer shared-secret",
	}, bigBody)
	if rValidUnknown.StatusCode != http.StatusNotFound || !strings.Contains(bValidUnknown, wire.CodeUnknownInterface) {
		t.Fatalf("expected 404 unknown-interface for valid shared token, got %d %s", rValidUnknown.StatusCode, bValidUnknown)
	}

	// Step 3: draining server answers 503 unavailable without interface names, before Step 4 and Step 6.
	srv.SetDraining(true)
	rDrain, bDrain := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Billing",
		wire.HeaderAuthorization: "Bearer shared-secret",
	}, bigBody)
	if rDrain.StatusCode != http.StatusServiceUnavailable || !strings.Contains(bDrain, wire.CodeUnavailable) {
		t.Fatalf("expected 503 unavailable while draining, got %d %s", rDrain.StatusCode, bDrain)
	}
	if strings.Contains(bDrain, "Billing") {
		t.Fatalf("503 body leaked interface name: %s", bDrain)
	}
	rHealthDrain, bHealthDrain := doRaw(t, http.MethodGet, ts.URL+wire.HealthPath, nil, "")
	if rHealthDrain.StatusCode != http.StatusServiceUnavailable || strings.Contains(bHealthDrain, "Billing") {
		t.Fatalf("expected 503 health without names, got %d %s", rHealthDrain.StatusCode, bHealthDrain)
	}
	srv.SetDraining(false)

	// Step 4 beats Step 5 and Step 6.
	rMethod, bMethod := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/missing", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Billing@1.0.0",
		wire.HeaderAuthorization: "Bearer shared-secret",
	}, bigBody)
	if rMethod.StatusCode != http.StatusNotFound || !strings.Contains(bMethod, wire.CodeUnknownMethod) {
		t.Fatalf("expected 404 unknown-method, got %d %s", rMethod.StatusCode, bMethod)
	}

	// Step 5 beats Step 6.
	rIface, bIface := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Billing@1.0.0",
		wire.HeaderAuthorization: "Bearer shared-secret",
	}, bigBody)
	if rIface.StatusCode != http.StatusBadRequest || !strings.Contains(bIface, wire.CodeInterfaceMismatch) {
		t.Fatalf("expected 400 interface-mismatch, got %d %s", rIface.StatusCode, bIface)
	}

	// Step 6: oversized body -> 413 payload-too-large.
	r413, b413 := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Billing",
		wire.HeaderAuthorization: "Bearer shared-secret",
	}, bigBody)
	if r413.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(b413, wire.CodePayloadTooLarge) {
		t.Fatalf("expected 413 payload-too-large, got %d %s", r413.StatusCode, b413)
	}

	// Step 6: Wire 1 kwargs rejected as 400 bad-request.
	rBadReq, bBadReq := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Billing",
		wire.HeaderAuthorization: "Bearer shared-secret",
	}, `{"args":{},"kwargs":{}}`)
	if rBadReq.StatusCode != http.StatusBadRequest || !strings.Contains(bBadReq, wire.CodeBadRequest) {
		t.Fatalf("expected 400 bad-request for kwargs, got %d %s", rBadReq.StatusCode, bBadReq)
	}

	// Step 7: finite number accepted in both decimal (1000000000000000000) and scientific (1e18) spellings.
	for _, bodyNum := range []string{
		`{"args":{"f":1000000000000000000,"n":1}}`,
		`{"args":{"f":1e18,"n":1}}`,
	} {
		rNum, bNum := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/echo_num", map[string]string{
			"Content-Type":           "application/json",
			wire.HeaderWireVersion:   wire.Version,
			wire.HeaderInterface:     "Billing",
			wire.HeaderAuthorization: "Bearer shared-secret",
		}, bodyNum)
		if rNum.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for finite number %s, got %d %s", bodyNum, rNum.StatusCode, bNum)
		}
	}

	// Step 7: declared integer outside ±(2^53-1) rejected as 400 bad-argument.
	rBadArg, bBadArg := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/echo_num", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Billing",
		wire.HeaderAuthorization: "Bearer shared-secret",
	}, `{"args":{"f":1.0,"n":9007199254740992}}`)
	if rBadArg.StatusCode != http.StatusBadRequest || !strings.Contains(bBadArg, wire.CodeBadArgument) {
		t.Fatalf("expected 400 bad-argument for unsafe int, got %d %s", rBadArg.StatusCode, bBadArg)
	}
}

func TestDescribedInterfaceMinorVersionRule(t *testing.T) {
	srv, err := wire.NewServer(wire.ServerConfig{AuthMode: wire.AuthNone})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.RegisterInterface(wire.InterfaceSpec{
		Name:    "Billing",
		Version: "1.2.0",
		Methods: map[string]wire.MethodFunc{
			"ping": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				return "ok", nil, nil
			},
		},
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	r1, _ := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":         "application/json",
		wire.HeaderWireVersion: wire.Version,
		wire.HeaderInterface:   "Billing@1.1.0",
	}, `{"args":{}}`)
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("expected 1.1.0 accepted by 1.2.0, got %d", r1.StatusCode)
	}

	r2, b2 := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":         "application/json",
		wire.HeaderWireVersion: wire.Version,
		wire.HeaderInterface:   "Billing@1.3.0",
	}, `{"args":{}}`)
	if r2.StatusCode != http.StatusBadRequest || !strings.Contains(b2, "1.2.0") {
		t.Fatalf("expected 400 interface-mismatch naming 1.2.0, got %d %s", r2.StatusCode, b2)
	}

	r3, b3 := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
		"Content-Type":         "application/json",
		wire.HeaderWireVersion: wire.Version,
		wire.HeaderInterface:   "Billing",
	}, `{"args":{}}`)
	if r3.StatusCode != http.StatusBadRequest || !strings.Contains(b3, wire.CodeInterfaceMismatch) {
		t.Fatalf("expected 400 interface-mismatch for bare header, got %d %s", r3.StatusCode, b3)
	}

	for _, version := range []string{"01.1.0", "1.01.0", "1.1.00", "+1.1.0", "1.1.+0", "1.1.1\u0662"} {
		resp, body := doRaw(t, http.MethodPost, ts.URL+"/_caravan/rpc/Billing/ping", map[string]string{
			"Content-Type":         "application/json",
			wire.HeaderWireVersion: wire.Version,
			wire.HeaderInterface:   "Billing@" + version,
		}, `{"args":{}}`)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, wire.CodeInterfaceMismatch) {
			t.Errorf("version %q: got %d %s, want 400 interface-mismatch", version, resp.StatusCode, body)
		}
	}
}

func TestStrictBase64Bytes(t *testing.T) {
	raw := []byte{0xff, 0x00, 0xfe, 0x80}
	enc := wire.EncodeBytes(raw)
	if enc != "/wD+gA==" {
		t.Fatalf("unexpected base64: %q", enc)
	}
	dec, err := wire.DecodeBytes(enc)
	if err != nil || !bytes.Equal(dec, raw) {
		t.Fatalf("decode failed: %v %x", err, dec)
	}
	for _, bad := range []string{"aGVsbG8", "-_8=", "aGVs\nbG8=", "aGVs bG8="} {
		if _, err := wire.DecodeBytes(bad); err == nil {
			t.Fatalf("expected DecodeBytes(%q) to fail", bad)
		}
	}
	var b wire.Bytes
	if err := json.Unmarshal([]byte(" null "), &b); err == nil {
		t.Fatalf("expected padded null to fail wire.Bytes.UnmarshalJSON")
	}
}

func TestClientTypedErrorsTraceTimeoutMalformedAndNoRedirect(t *testing.T) {
	_, ts := newTestServer(t, wire.ServerConfig{
		AuthMode:    wire.AuthBearer,
		SharedToken: "tok",
	})
	client := wire.NewClient(wire.ClientConfig{BaseURL: ts.URL, Token: "tok", Timeout: 2 * time.Second})

	ctx := wire.WithTraceContext(context.Background(), wire.TraceContext{
		Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		Tracestate:  "congo=t61rcWkgMzE",
	})
	var got map[string]string
	if err := client.Call(ctx, "Billing", "", "echo_trace", nil, &got); err != nil {
		t.Fatalf("echo_trace failed: %v", err)
	}
	if got["traceparent"] != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" || got["tracestate"] != "congo=t61rcWkgMzE" {
		t.Fatalf("unexpected trace echo: %+v", got)
	}

	// Logical error preserves code, message, and details.
	err := client.Call(context.Background(), "Billing", "", "fail", nil, nil)
	var rem *wire.RemoteError
	if !errors.As(err, &rem) || rem.Code != "CardDeclined" || rem.Message != "insufficient funds" || !strings.Contains(string(rem.Details), `"retryable":false`) {
		t.Fatalf("expected RemoteError with code/message/details, got %#v", err)
	}

	// Server panic -> 500 internal -> *TransportError.
	err = client.Call(context.Background(), "Billing", "", "boom", nil, nil)
	var tr *wire.TransportError
	if !errors.As(err, &tr) || tr.Status != http.StatusInternalServerError {
		t.Fatalf("expected TransportError 500, got %#v", err)
	}

	// Client timeout -> *TransportError.
	shortClient := wire.NewClient(wire.ClientConfig{BaseURL: ts.URL, Token: "tok", Timeout: 60 * time.Millisecond})
	err = shortClient.Call(context.Background(), "Billing", "", "slow", nil, nil)
	if !errors.As(err, &tr) {
		t.Fatalf("expected TransportError on timeout, got %#v", err)
	}

	// Malformed 200 envelopes must surface as *TransportError, never *RemoteError.
	malformedBodies := []string{
		`{"ok":null,"error":{"code":"X","message":"Y"}}`,
		`{"ok":false,"error":{"code":"X"}}`,
		`{"ok":false,"error":{"code":"X","message":null}}`,
		`{"ok":true}`,
		`{"ok":"false","error":{"code":"X","message":"Y"}}`,
	}
	for _, bad := range malformedBodies {
		badTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(bad))
		}))
		c := wire.NewClient(wire.ClientConfig{BaseURL: badTS.URL})
		err := c.Call(context.Background(), "Billing", "", "ping", nil, nil)
		badTS.Close()
		if !errors.As(err, &tr) {
			t.Fatalf("malformed 200 %s: expected TransportError, got %T (%v)", bad, err, err)
		}
	}

	// Redirect (307 and 308) must NOT be followed: exactly 1 outbound request and TransportError.
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		var hits atomic.Int32
		redirTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Location", "/_caravan/rpc/Billing/ping")
			w.WriteHeader(status)
		}))
		c := wire.NewClient(wire.ClientConfig{BaseURL: redirTS.URL})
		err := c.Call(context.Background(), "Billing", "", "ping", nil, nil)
		redirTS.Close()
		if hits.Load() != 1 {
			t.Fatalf("status %d: expected exactly 1 outbound request (no redirect replay), got %d", status, hits.Load())
		}
		if !errors.As(err, &tr) || tr.Status != status {
			t.Fatalf("status %d: expected TransportError with status %d, got %#v", status, status, err)
		}
	}
}
