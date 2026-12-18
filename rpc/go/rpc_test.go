package caravanrpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"github.com/paulxiep/caravan/rpc/go/generated"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture/caller"
)

type billingImpl struct {
	chargeCalls atomic.Int64
	chargeFn    func(ctx context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error)
	walkFn      func(ctx context.Context, args testfixture.WalkInput) (testfixture.Node, error)
	pingFn      func(ctx context.Context) error
}

func (b *billingImpl) Charge(ctx context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
	b.chargeCalls.Add(1)
	if b.chargeFn != nil {
		return b.chargeFn(ctx, args)
	}
	return testfixture.Receipt{
		Amount:  args.Amount,
		Kind:    testfixture.KindCard,
		Label:   args.Currency,
		Note:    args.Memo,
		Payload: nil,
		Rate:    1.25,
	}, nil
}

func (b *billingImpl) Walk(ctx context.Context, args testfixture.WalkInput) (testfixture.Node, error) {
	if b.walkFn != nil {
		return b.walkFn(ctx, args)
	}
	return args.Node, nil
}

func (b *billingImpl) Ping(ctx context.Context) error {
	if b.pingFn != nil {
		return b.pingFn(ctx)
	}
	return nil
}

func startBillingServer(t *testing.T, impl *billingImpl, opts ...caravanrpc.HandlerOption) (*httptest.Server, testfixture.Billing) {
	t.Helper()
	h, err := caravanrpc.NewHTTPHandler[testfixture.BillingProvider](testfixture.BillingWagon, impl, opts...)
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	client, err := caravanrpc.DialHTTP(testfixture.BillingWagon, ts.URL)
	if err != nil {
		t.Fatalf("DialHTTP: %v", err)
	}
	return ts, client
}

func TestChargeArgsFourRowTableAndFreshDefaultCopy(t *testing.T) {
	impl := &billingImpl{}
	var lastCurrency string
	impl.chargeFn = func(_ context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
		lastCurrency = args.Currency
		// Mutate defaulted slice to verify next call gets a fresh copy.
		if len(args.Tags) > 0 {
			if args.Tags[0] != "default" {
				return testfixture.Receipt{}, fmt.Errorf("default slice was mutated: %v", args.Tags)
			}
			args.Tags[0] = "mutated-by-provider"
		}
		return testfixture.Receipt{
			Amount:  args.Amount,
			Kind:    testfixture.KindCard,
			Label:   args.Currency,
			Note:    args.Memo,
			Payload: nil,
			Rate:    1.0,
		}, nil
	}

	ts, client := startBillingServer(t, impl, caravanrpc.WithAuthNone())
	ctx := context.Background()

	// Row 1: unset -> "EUR"
	rec, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: 100})
	if err != nil {
		t.Fatalf("row 1 unset: %v", err)
	}
	if rec.Label != "EUR" || lastCurrency != "EUR" {
		t.Fatalf("row 1 currency = %q, want EUR", rec.Label)
	}

	// Row 2: Some("") -> "" (also verifies fresh default copy of tags!)
	rec, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 100, Currency: caravanrpc.Some("")})
	if err != nil {
		t.Fatalf("row 2 Some(\"\"): %v", err)
	}
	if rec.Label != "" || lastCurrency != "" {
		t.Fatalf("row 2 currency = %q, want empty string", rec.Label)
	}

	// Row 3: Some("USD") -> "USD"
	rec, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 100, Currency: caravanrpc.Some("USD")})
	if err != nil {
		t.Fatalf("row 3 Some(\"USD\"): %v", err)
	}
	if rec.Label != "USD" || lastCurrency != "USD" {
		t.Fatalf("row 3 currency = %q, want USD", rec.Label)
	}

	// Row 4: raw "currency": null -> 400 bad-argument + 0 additional provider calls.
	beforeCalls := impl.chargeCalls.Load()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/_caravan/rpc/Billing/charge", bytes.NewBufferString(`{"args":{"amount":100,"currency":null}}`))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(wire.HeaderWireVersion, wire.Version)
	req.Header.Set(wire.HeaderInterface, "Billing@1.0.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("row 4 status = %d, want 400; body=%s", resp.StatusCode, string(body))
	}
	code, _, _, err := wire.ValidateErrorEnvelope(body)
	if err != nil || code != wire.CodeBadArgument {
		t.Fatalf("row 4 code = %q (err=%v), want bad-argument", code, err)
	}
	if afterCalls := impl.chargeCalls.Load(); afterCalls != beforeCalls {
		t.Fatalf("row 4 provider calls = %d, want 0 new calls", afterCalls-beforeCalls)
	}
}

func TestDeclaredErrorsAndFallbacks(t *testing.T) {
	var nextErr error
	impl := &billingImpl{
		chargeFn: func(_ context.Context, _ testfixture.ChargeInput) (testfixture.Receipt, error) {
			return testfixture.Receipt{}, nextErr
		},
	}
	_, client := startBillingServer(t, impl, caravanrpc.WithAuthNone())
	ctx := context.Background()

	// 1. String details (matching) -> *testfixture.ReasonText
	nextErr = &testfixture.ReasonText{Message: "bad card", Details: "expired"}
	_, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var rt *testfixture.ReasonText
	if !errors.As(err, &rt) || rt.Message != "bad card" || rt.Details != "expired" {
		t.Fatalf("string details match: got %T (%v), want *ReasonText", err, err)
	}

	// 2. String details (missing/null) -> generic *RemoteError
	nextErr = &caravanrpc.RemoteError{Code: "ReasonText", Message: "missing details"}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var rem *caravanrpc.RemoteError
	if !errors.As(err, &rem) || rem.Code != "ReasonText" || rem.Message != "missing details" {
		t.Fatalf("string details missing: got %T (%v), want *RemoteError", err, err)
	}

	// 3. String details (wrong type 123) -> generic *RemoteError preserving raw Details
	nextErr = &caravanrpc.RemoteError{Code: "ReasonText", Message: "wrong details", Details: json.RawMessage(`123`)}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	rem = nil
	if !errors.As(err, &rem) || rem.Code != "ReasonText" || string(rem.Details) != "123" {
		t.Fatalf("string details wrong type: got %T (%v), want *RemoteError with details=123", err, err)
	}

	// 4. int64 details -> *testfixture.ReasonCode
	nextErr = &testfixture.ReasonCode{Message: "code err", Details: 42}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var rc *testfixture.ReasonCode
	if !errors.As(err, &rc) || rc.Details != 42 {
		t.Fatalf("int64 details: got %T (%v), want *ReasonCode(42)", err, err)
	}

	// 5. []int64 details -> *testfixture.ReasonList
	nextErr = &testfixture.ReasonList{Message: "list err", Details: []int64{1, 2, 3}}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var rl *testfixture.ReasonList
	if !errors.As(err, &rl) || !reflect.DeepEqual(rl.Details, []int64{1, 2, 3}) {
		t.Fatalf("[]int64 details: got %T (%v), want *ReasonList([1 2 3])", err, err)
	}

	// 6. Struct details -> *testfixture.Declined
	nextErr = &testfixture.Declined{Message: "declined", Details: testfixture.DeclinedInfo{Reason: "cvv", Retryable: true}}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var dec *testfixture.Declined
	if !errors.As(err, &dec) || dec.Details.Reason != "cvv" || !dec.Details.Retryable {
		t.Fatalf("struct details: got %T (%v), want *Declined", err, err)
	}

	// 7. No-details error -> *testfixture.LimitHit; with unexpected details -> generic *RemoteError
	nextErr = &testfixture.LimitHit{Message: "slow down"}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var lh *testfixture.LimitHit
	if !errors.As(err, &lh) || lh.Message != "slow down" {
		t.Fatalf("no-details error: got %T (%v), want *LimitHit", err, err)
	}
	nextErr = &caravanrpc.RemoteError{Code: "LimitHit", Message: "extra", Details: json.RawMessage(`{"x":1}`)}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	rem = nil
	if !errors.As(err, &rem) || rem.Code != "LimitHit" || string(rem.Details) != `{"x":1}` {
		t.Fatalf("no-details error with details: got %T (%v), want *RemoteError", err, err)
	}

	// 8. Unlisted error code -> generic *RemoteError
	nextErr = &caravanrpc.RemoteError{Code: "Unlisted", Message: "other"}
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	rem = nil
	if !errors.As(err, &rem) || rem.Code != "Unlisted" {
		t.Fatalf("unlisted error: got %T (%v), want *RemoteError", err, err)
	}

	// 9. Undeclared Go error -> 500 internal (*TransportError), NEVER a declared error
	nextErr = errors.New("db connection dropped")
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var te *caravanrpc.TransportError
	if !errors.As(err, &te) || te.Status != http.StatusInternalServerError {
		t.Fatalf("undeclared error: got %T (%v), want *TransportError(500)", err, err)
	}

	// 9b. Typed-nil declared error pointer -> 500 internal (*TransportError), never panics.
	var typedNilDecl *testfixture.LimitHit
	nextErr = typedNilDecl
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	te = nil
	if !errors.As(err, &te) || te.Status != http.StatusInternalServerError {
		t.Fatalf("typed-nil declared error: got %T (%v), want *TransportError(500)", err, err)
	}

	// 10. Non-200 HTTP response carrying a declared error code NEVER becomes a declared error.
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"LimitHit","message":"fake 400"}}`))
	}))
	defer fake.Close()
	fakeClient, err := caravanrpc.DialHTTP(testfixture.BillingWagon, fake.URL)
	if err != nil {
		t.Fatalf("DialHTTP fake: %v", err)
	}
	_, err = fakeClient.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var ce *caravanrpc.ContractError
	if !errors.As(err, &ce) || ce.Status != http.StatusBadRequest {
		t.Fatalf("non-200 LimitHit: got %T (%v), want *ContractError(400)", err, err)
	}
	if errors.As(err, &lh) {
		t.Fatalf("non-200 must never become declared *LimitHit")
	}
}

func TestExactCaseStructKeysAndRequiredNullableVsOmittable(t *testing.T) {
	ctx := context.Background()

	serveRaw := func(body string) testfixture.Billing {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(ts.Close)
		c, err := caravanrpc.DialHTTP(testfixture.BillingWagon, ts.URL)
		if err != nil {
			t.Fatalf("DialHTTP: %v", err)
		}
		return c
	}

	// Exact-case rejection: "LABEL" != "label".
	c := serveRaw(`{"ok":true,"result":{"amount":1,"kind":"card","LABEL":"EUR","note":null,"payload":"","rate":1.0}}`)
	if _, err := c.Charge(ctx, testfixture.ChargeArgs{Amount: 1}); err == nil {
		t.Fatal("expected error for wrong-case field LABEL")
	}

	// Required-nullable "note" absent -> rejected.
	c = serveRaw(`{"ok":true,"result":{"amount":1,"kind":"card","label":"EUR","payload":"","rate":1.0}}`)
	if _, err := c.Charge(ctx, testfixture.ChargeArgs{Amount: 1}); err == nil {
		t.Fatal("expected error when required-nullable field 'note' is absent")
	}

	// Required-nullable "note": null and omittable "extra" absent -> accepted (both nil).
	c = serveRaw(`{"ok":true,"result":{"amount":1,"kind":"card","label":"EUR","note":null,"payload":"","rate":1.0}}`)
	rec, err := c.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	if err != nil {
		t.Fatalf("valid receipt with note=null and extra absent: %v", err)
	}
	if rec.Note != nil || rec.Extra != nil {
		t.Fatalf("expected Note=nil Extra=nil, got Note=%v Extra=%v", rec.Note, rec.Extra)
	}

	// Omittable "extra": null -> accepted (nil).
	c = serveRaw(`{"ok":true,"result":{"amount":1,"extra":null,"kind":"card","label":"EUR","note":null,"payload":"","rate":1.0}}`)
	rec, err = c.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	if err != nil || rec.Extra != nil {
		t.Fatalf("omittable extra=null: rec=%+v err=%v", rec, err)
	}
}

func TestSafeIntsFiniteFloatsBase64AndRecursiveDepth(t *testing.T) {
	impl := &billingImpl{}
	_, client := startBillingServer(t, impl, caravanrpc.WithAuthNone())
	ctx := context.Background()

	// Safe int bounds: ±(2^53-1) succeed, ±2^53 fail client-side before sending.
	for _, okVal := range []int64{wire.MinSafeInteger, wire.MaxSafeInteger} {
		rec, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: okVal})
		if err != nil || rec.Amount != okVal {
			t.Fatalf("safe int %d: rec=%+v err=%v", okVal, rec, err)
		}
	}
	for _, badVal := range []int64{wire.MinSafeInteger - 1, wire.MaxSafeInteger + 1} {
		_, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: badVal})
		var ce *caravanrpc.ContractError
		if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != wire.CodeBadArgument {
			t.Fatalf("unsafe int %d: got %T (%v), want client ContractError bad-argument", badVal, err, err)
		}
	}

	// Finite floats: NaN/Inf returned by provider fails encoding -> 500 internal.
	impl.chargeFn = func(_ context.Context, _ testfixture.ChargeInput) (testfixture.Receipt, error) {
		return testfixture.Receipt{Amount: 1, Kind: testfixture.KindCard, Label: "EUR", Rate: math.NaN()}, nil
	}
	_, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	var te *caravanrpc.TransportError
	if !errors.As(err, &te) || te.Status != http.StatusInternalServerError {
		t.Fatalf("NaN float: got %T (%v), want 500 TransportError", err, err)
	}

	// Nil []byte encodes as "" and round-trips as non-nil empty []byte.
	impl.chargeFn = func(_ context.Context, _ testfixture.ChargeInput) (testfixture.Receipt, error) {
		return testfixture.Receipt{Amount: 1, Kind: testfixture.KindWire, Label: "ok", Payload: nil, Rate: 2.5}, nil
	}
	rec, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	if err != nil {
		t.Fatalf("nil bytes round-trip: %v", err)
	}
	if rec.Payload == nil || len(rec.Payload) != 0 {
		t.Fatalf("expected non-nil empty []byte, got %#v", rec.Payload)
	}

	// Recursive Node depth: request envelope {"args":{"node": ...}} adds 2 levels.
	// So 254 nested Node objects = total wire depth 256 (accepted);
	// 255 nested Node objects = total wire depth 257 (refused client-side before HTTP I/O).
	makeChain := func(depth int) testfixture.Node {
		n := testfixture.Node{Value: int64(depth)}
		for i := depth - 1; i >= 1; i-- {
			cp := n
			n = testfixture.Node{Value: int64(i), Next: &cp}
		}
		return n
	}

	got254, err := client.Walk(ctx, testfixture.WalkArgs{Node: makeChain(254)})
	if err != nil || got254.Value != 1 {
		t.Fatalf("depth 256 total (254 nodes): err=%v", err)
	}
	_, err = client.Walk(ctx, testfixture.WalkArgs{Node: makeChain(255)})
	var ce *caravanrpc.ContractError
	if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != wire.CodeBadArgument {
		t.Fatalf("depth 257 total (255 nodes): got %T (%v), want client *ContractError{Status:0, Code:bad-argument}", err, err)
	}
}

func TestNilRefusalFailClosedAuthAndCallerCompileRefusal(t *testing.T) {
	// Untyped nil impl refused.
	if _, err := caravanrpc.NewHTTPHandler[testfixture.BillingProvider](testfixture.BillingWagon, nil); err == nil {
		t.Fatal("expected error for untyped nil impl")
	}
	// Typed-nil pointer impl refused without panicking.
	var typedNil *billingImpl
	if _, err := caravanrpc.NewHTTPHandler[testfixture.BillingProvider](testfixture.BillingWagon, typedNil); err == nil {
		t.Fatal("expected error for typed-nil pointer impl")
	}
	// Default auth fails closed to AuthBearer (401 without token).
	impl := &billingImpl{}
	ts, client := startBillingServer(t, impl) // no WithAuthNone!
	err := client.Ping(context.Background())
	var ae *caravanrpc.AuthError
	if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized {
		t.Fatalf("default auth without token: got %T (%v), want 401 AuthError", err, err)
	}
	_ = ts

	// Caller-only descriptor works with DialHTTP.
	tsOpen, _ := startBillingServer(t, impl, caravanrpc.WithAuthNone())
	callerClient, err := caravanrpc.DialHTTP(caller.BillingCaller, tsOpen.URL)
	if err != nil {
		t.Fatalf("DialHTTP(caller.BillingCaller): %v", err)
	}
	if err := callerClient.Ping(context.Background()); err != nil {
		t.Fatalf("callerClient.Ping: %v", err)
	}

	// Compile-time refusal of --caller descriptor in NewHTTPHandler.
	rpcGoAbs, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	wireAbs, err := filepath.Abs(filepath.Join("..", "..", "conformance", "wire"))
	if err != nil {
		t.Fatalf("abs wire: %v", err)
	}
	tmpDir := t.TempDir()
	goMod := fmt.Sprintf(
		"module example.com/callerrefusal\n\ngo 1.26\n\nrequire (\n\tgithub.com/paulxiep/caravan/conformance/wire v0.0.0\n\tgithub.com/paulxiep/caravan/rpc/go v0.0.0\n)\n\nreplace (\n\tgithub.com/paulxiep/caravan/conformance/wire => %s\n\tgithub.com/paulxiep/caravan/rpc/go => %s\n)\n",
		filepath.ToSlash(wireAbs), filepath.ToSlash(rpcGoAbs),
	)
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	// Copy caller.caravan.go into tmpDir/c/ so it is importable (not internal).
	callerSrc, err := os.ReadFile(filepath.Join("internal", "testfixture", "caller", "billing.caravan.go"))
	if err != nil {
		t.Fatalf("read caller billing.caravan.go: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "c", "billing.caravan.go"), callerSrc, 0o644); err != nil {
		t.Fatal(err)
	}
	badMain := `package main

import (
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"example.com/callerrefusal/c"
)

func main() {
	_, _ = caravanrpc.NewHTTPHandler(caller.BillingCaller, nil)
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(badMain), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", ".")
	cmd.Dir = tmpDir
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected compile error passing --caller descriptor to NewHTTPHandler, but build succeeded")
	}
	if !bytes.Contains(out, []byte("Provider")) {
		t.Fatalf("expected Provider interface mismatch in compile error, got:\n%s", string(out))
	}
}

type errWrappingRemoteBody struct{}

func (errWrappingRemoteBody) Read([]byte) (int, error) {
	return 0, fmt.Errorf("body read failed: %w", &caravanrpc.RemoteError{Code: "LimitHit", Message: "inner cause"})
}
func (errWrappingRemoteBody) Close() error { return nil }

type fixedStatusBodyErrTransport int

func (s fixedStatusBodyErrTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: int(s), Header: make(http.Header), Body: errWrappingRemoteBody{}}, nil
}

func TestBodyReadFailureWrappingRemoteErrorNeverBecomesDeclaredError(t *testing.T) {
	for _, status := range []int{401, 400, 503, 200} {
		c, err := caravanrpc.DialHTTP(
			testfixture.BillingWagon,
			"http://example.invalid",
			caravanrpc.WithHTTPClient(&http.Client{Transport: fixedStatusBodyErrTransport(status)}),
		)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Charge(context.Background(), testfixture.ChargeArgs{Amount: 1})
		var ok bool
		switch v := err.(type) {
		case *caravanrpc.AuthError:
			ok = status == 401 && v.Status == status && v.Code == ""
		case *caravanrpc.ContractError:
			ok = status == 400 && v.Status == status && v.Code == ""
		case *caravanrpc.TransportError:
			ok = (status == 503 || status == 200) && v.Status == status && v.Code == ""
		}
		if !ok {
			t.Errorf("HTTP %d read failure returned %T (%v)", status, err, err)
		}
		wc := wire.NewClient(wire.ClientConfig{
			BaseURL:    "http://example.invalid",
			HTTPClient: &http.Client{Transport: fixedStatusBodyErrTransport(status)},
		})
		called := false
		_ = generated.CallVoid(context.Background(), wc, "Billing", "Billing@1.0.0", "ping", map[string]any{}, func(r *wire.RemoteError) error {
			called = true
			return r
		})
		if called {
			t.Errorf("HTTP %d read failure invoked void declared-error mapper", status)
		}
	}
}

func TestProviderInternalFailuresLogOnceToErrorLog(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(c testfixture.Billing) error
		svc  *billingImpl
	}{
		{
			name: "ordinary-error",
			svc:  &billingImpl{pingFn: func(context.Context) error { return errors.New("boom") }},
			call: func(c testfixture.Billing) error { return c.Ping(context.Background()) },
		},
		{
			name: "panic",
			svc:  &billingImpl{pingFn: func(context.Context) error { panic("boom-panic") }},
			call: func(c testfixture.Billing) error { return c.Ping(context.Background()) },
		},
		{
			name: "typed-nil-remote",
			svc: &billingImpl{pingFn: func(context.Context) error {
				var rem *caravanrpc.RemoteError
				return rem
			}},
			call: func(c testfixture.Billing) error { return c.Ping(context.Background()) },
		},
		{
			name: "unencodable-result",
			svc: &billingImpl{chargeFn: func(context.Context, testfixture.ChargeInput) (testfixture.Receipt, error) {
				return testfixture.Receipt{Kind: testfixture.KindCard, Rate: math.Inf(1)}, nil
			}},
			call: func(c testfixture.Billing) error {
				_, err := c.Charge(context.Background(), testfixture.ChargeArgs{Amount: 1})
				return err
			},
		},
		{
			name: "unencodable-details",
			svc: &billingImpl{chargeFn: func(context.Context, testfixture.ChargeInput) (testfixture.Receipt, error) {
				return testfixture.Receipt{}, &testfixture.ReasonCode{Message: "bad", Details: 1 << 53}
			}},
			call: func(c testfixture.Billing) error {
				_, err := c.Charge(context.Background(), testfixture.ChargeArgs{Amount: 1})
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			_, c := startBillingServer(t, tc.svc, caravanrpc.WithAuthNone(), caravanrpc.WithErrorLog(log.New(&buf, "", 0)))
			err := tc.call(c)
			var te *caravanrpc.TransportError
			if !errors.As(err, &te) || te.Status != 500 || te.Code != "internal" {
				t.Fatalf("err = %T (%v), want 500 internal", err, err)
			}
			lines := bytes.Count(buf.Bytes(), []byte{'\n'})
			if lines != 1 {
				t.Fatalf("expected exactly 1 ErrorLog line for %s, got %d:\n%s", tc.name, lines, buf.String())
			}
		})
	}
}

func TestDirectAdapterTypedNilErrorDoesNotPanic(t *testing.T) {
	var d *testfixture.LimitHit
	var r *caravanrpc.RemoteError
	for _, errVal := range []error{d, r} {
		t.Run(fmt.Sprintf("%T", errVal), func(t *testing.T) {
			defer func() {
				if rec := recover(); rec != nil {
					t.Fatalf("adapter panicked on typed-nil %T: %v", errVal, rec)
				}
			}()
			svc := &billingImpl{pingFn: func(context.Context) error { return errVal }}
			method := testfixture.BillingWagon.BuildInterfaceSpec(svc).Methods["ping"]
			_, body, err := method(context.Background(), nil)
			if body != nil || err == nil {
				t.Fatalf("got body=%v err=%v, want nil body and internal error", body, err)
			}
		})
	}
}

func TestForwardedDownstreamFailureBecomesInternalAndLogsOnce(t *testing.T) {
	for _, status := range []int{401, 400, 503, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			downstream, err := caravanrpc.DialHTTP(testfixture.BillingWagon, "http://example.invalid",
				caravanrpc.WithHTTPClient(&http.Client{Transport: fixedStatusBodyErrTransport(status)}))
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			impl := &billingImpl{chargeFn: func(ctx context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
				return downstream.Charge(ctx, testfixture.ChargeArgs{Amount: args.Amount})
			}}
			_, c := startBillingServer(t, impl, caravanrpc.WithAuthNone(), caravanrpc.WithErrorLog(log.New(&buf, "", 0)))
			_, err = c.Charge(context.Background(), testfixture.ChargeArgs{Amount: 1})
			if te, ok := err.(*caravanrpc.TransportError); !ok || te.Status != 500 || te.Code != "internal" {
				t.Errorf("forwarded HTTP %d body-read failure returned %T (%v), want 500 internal", status, err, err)
			}
			if strings.Count(buf.String(), "Billing.charge") != 1 {
				t.Errorf("provider log = %q, want one failure report", buf.String())
			}
		})
	}
}

func TestProviderErrorLoggingEdgeCases(t *testing.T) {
	var logical *testfixture.LimitHit
	var remote *caravanrpc.RemoteError
	for _, tc := range []struct {
		name     string
		err      error
		internal bool
	}{
		{"empty-code", &caravanrpc.RemoteError{Message: "empty"}, true},
		{"wrapped-nil-declared", fmt.Errorf("outer: %w", logical), true},
		{"wrapped-nil-remote", fmt.Errorf("outer: %w", remote), true},
		{"valid-logical", &caravanrpc.RemoteError{Code: "Denied", Message: "no"}, false},
		{"valid-declared", &testfixture.LimitHit{Message: "limit"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			impl := &billingImpl{chargeFn: func(context.Context, testfixture.ChargeInput) (testfixture.Receipt, error) {
				return testfixture.Receipt{}, tc.err
			}}
			_, c := startBillingServer(t, impl, caravanrpc.WithAuthNone(), caravanrpc.WithErrorLog(log.New(&buf, "", 0)))
			_, err := c.Charge(context.Background(), testfixture.ChargeArgs{Amount: 1})
			var te *caravanrpc.TransportError
			if tc.internal {
				if !errors.As(err, &te) || te.Status != 500 || te.Code != "internal" || strings.Count(buf.String(), "Billing.charge") != 1 {
					t.Errorf("err=%T %v log=%q", err, err, buf.String())
				}
			} else if err == nil || errors.As(err, &te) || buf.Len() != 0 {
				t.Errorf("err=%T %v log=%q", err, err, buf.String())
			}
		})
	}
}

func TestBadArgumentRefusalDoesNotLogToErrorLog(t *testing.T) {
	var buf bytes.Buffer
	impl := &billingImpl{}
	ts, _ := startBillingServer(t, impl, caravanrpc.WithAuthNone(), caravanrpc.WithErrorLog(log.New(&buf, "", 0)))
	req, err := http.NewRequest("POST", ts.URL+"/_caravan/rpc/Billing/charge", strings.NewReader(`{"args":{"amount":1,"currency":null}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Caravan-Rpc-Version", "2")
	req.Header.Set("X-Caravan-Rpc-Interface", "Billing@1.0.0")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 || impl.chargeCalls.Load() != 0 || buf.Len() != 0 {
		t.Errorf("status=%d calls=%d log=%q", resp.StatusCode, impl.chargeCalls.Load(), buf.String())
	}
}
