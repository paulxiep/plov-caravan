package consumer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	caravanrpc "github.com/paulxiep/caravan/rpc/go"

	"example.org/gosdkconsumer/orders"
	"example.org/gosdkconsumer/probe"
)

type billingImpl struct {
	calls        atomic.Int64
	lastCurrency atomic.Value
}

func (b *billingImpl) Charge(_ context.Context, in orders.ChargeInput) (orders.Receipt, error) {
	b.calls.Add(1)
	b.lastCurrency.Store(in.Currency)
	if in.CustomerId == "declined" {
		return orders.Receipt{}, &orders.CardDeclined{
			Message: "card declined",
			Details: orders.Decline{Reason: "insufficient_funds"},
		}
	}
	return orders.Receipt{
		Id:          "rcpt_" + in.CustomerId,
		AmountCents: in.AmountCents,
	}, nil
}

func (b *billingImpl) Refund(_ context.Context, in orders.RefundInput) error {
	if in.ReceiptId == "missing" {
		return &orders.NotFound{Message: "receipt not found"}
	}
	return nil
}

type probeImpl struct{}

func (p *probeImpl) Check(_ context.Context, in probe.CheckInput) (string, error) {
	switch in.Mode {
	case "oops":
		return "", &probe.Oops{Message: "declared oops", Details: "string detail"}
	case "wrong-details":
		return "", &caravanrpc.RemoteError{Code: "Oops", Message: "bad details type", Details: json.RawMessage(`123`)}
	default:
		return "ok:" + in.Mode, nil
	}
}

func (p *probeImpl) Other(_ context.Context) (string, error) {
	return "", &caravanrpc.RemoteError{Code: "Oops", Message: "unlisted oops", Details: json.RawMessage(`"still a string"`)}
}

func TestBillingLoopbackAndChargeArgsTable(t *testing.T) {
	const token = "consumer-test-token"
	impl := &billingImpl{}
	handler, err := caravanrpc.NewHTTPHandler[orders.BillingProvider](orders.BillingWagon, impl, caravanrpc.WithAuthBearer(token))
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()

	client, err := caravanrpc.DialHTTP(orders.BillingWagon, srv.URL, caravanrpc.WithBearerToken(token))
	if err != nil {
		t.Fatalf("DialHTTP: %v", err)
	}

	ctx := context.Background()

	// Row 1: Currency unset -> provider receives default "EUR".
	rcpt, err := client.Charge(ctx, orders.ChargeArgs{
		CustomerId:  "c1",
		AmountCents: 1000,
	})
	if err != nil {
		t.Fatalf("Charge(unset): %v", err)
	}
	if rcpt.Id != "rcpt_c1" || rcpt.AmountCents != 1000 {
		t.Fatalf("unexpected receipt: %+v", rcpt)
	}
	if got := impl.lastCurrency.Load().(string); got != "EUR" {
		t.Fatalf("unset currency = %q, want EUR", got)
	}

	// Row 2: Currency Some("") -> provider receives "".
	if _, err := client.Charge(ctx, orders.ChargeArgs{
		CustomerId:  "c2",
		AmountCents: 2000,
		Currency:    caravanrpc.Some(""),
	}); err != nil {
		t.Fatalf("Charge(Some empty): %v", err)
	}
	if got := impl.lastCurrency.Load().(string); got != "" {
		t.Fatalf("Some(\"\") currency = %q, want empty", got)
	}

	// Row 3: Currency Some("USD") -> provider receives "USD".
	if _, err := client.Charge(ctx, orders.ChargeArgs{
		CustomerId:  "c3",
		AmountCents: 3000,
		Currency:    caravanrpc.Some("USD"),
	}); err != nil {
		t.Fatalf("Charge(Some USD): %v", err)
	}
	if got := impl.lastCurrency.Load().(string); got != "USD" {
		t.Fatalf("Some(\"USD\") currency = %q, want USD", got)
	}

	// Row 4: Raw JSON "currency": null -> HTTP 400 bad-argument and 0 provider executions.
	callsBefore := impl.calls.Load()
	rawBody := []byte(`{"args":{"customer_id":"c4","amount_cents":4000,"currency":null}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/_caravan/rpc/Billing/charge", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Caravan-Rpc-Version", "2")
	req.Header.Set("X-Caravan-Rpc-Interface", "Billing@2.0.0")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("Do raw request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("raw null currency status = %d, want 400", resp.StatusCode)
	}
	var env struct {
		OK    bool `json:"ok"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode 400 response: %v", err)
	}
	if env.OK || env.Error.Code != "bad-argument" {
		t.Fatalf("raw null currency envelope = %+v, want bad-argument", env)
	}
	if impl.calls.Load() != callsBefore {
		t.Fatalf("provider executed on null currency: calls %d -> %d", callsBefore, impl.calls.Load())
	}

	// Declared errors: *orders.CardDeclined and *orders.NotFound.
	_, err = client.Charge(ctx, orders.ChargeArgs{CustomerId: "declined", AmountCents: 500})
	var declined *orders.CardDeclined
	if !errors.As(err, &declined) || declined.Details.Reason != "insufficient_funds" {
		t.Fatalf("Charge(declined) err = %T (%v), want *orders.CardDeclined", err, err)
	}
	err = client.Refund(ctx, orders.RefundArgs{ReceiptId: "missing"})
	var notFound *orders.NotFound
	if !errors.As(err, &notFound) {
		t.Fatalf("Refund(missing) err = %T (%v), want *orders.NotFound", err, err)
	}
}

func TestAuditCallerDialAndAuthErrorWithoutWireHeaders(t *testing.T) {
	// Return a bare HTTP 401 without Wire 2 response headers.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	auditClient, err := caravanrpc.DialHTTP(orders.AuditCaller, srv.URL)
	if err != nil {
		t.Fatalf("DialHTTP(AuditCaller): %v", err)
	}
	err = auditClient.Record(context.Background(), orders.RecordArgs{Event: "login"})
	var authErr *caravanrpc.AuthError
	if !errors.As(err, &authErr) {
		t.Fatalf("bare 401 err = %T (%v), want *caravanrpc.AuthError", err, err)
	}
	if authErr.Status != http.StatusUnauthorized || authErr.Code != "" {
		t.Fatalf("AuthError = %+v, want Status=401 Code=\"\"", authErr)
	}
}

func TestProbeStringDetailsThreeCases(t *testing.T) {
	handler, err := caravanrpc.NewHTTPHandler[probe.ProbeProvider](probe.ProbeWagon, &probeImpl{}, caravanrpc.WithAuthNone())
	if err != nil {
		t.Fatalf("NewHTTPHandler(probe): %v", err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()

	client, err := caravanrpc.DialHTTP(probe.ProbeWagon, srv.URL)
	if err != nil {
		t.Fatalf("DialHTTP(probe): %v", err)
	}
	ctx := context.Background()

	// Case 1: Listed error with string details -> *probe.Oops.
	_, err = client.Check(ctx, probe.CheckArgs{Mode: "oops"})
	var oops *probe.Oops
	if !errors.As(err, &oops) || oops.Details != "string detail" {
		t.Fatalf("Check(oops) = %T (%v), want *probe.Oops with string detail", err, err)
	}

	// Case 2: Listed error with non-string details -> *caravanrpc.RemoteError (not *probe.Oops).
	_, err = client.Check(ctx, probe.CheckArgs{Mode: "wrong-details"})
	var oops2 *probe.Oops
	if errors.As(err, &oops2) {
		t.Fatalf("Check(wrong-details) unexpectedly decoded as *probe.Oops: %+v", oops2)
	}
	var rem2 *caravanrpc.RemoteError
	if !errors.As(err, &rem2) || rem2.Code != "Oops" {
		t.Fatalf("Check(wrong-details) = %T (%v), want *caravanrpc.RemoteError", err, err)
	}

	// Case 3: Unlisted error on other() with string details -> *caravanrpc.RemoteError (not *probe.Oops).
	_, err = client.Other(ctx)
	var oops3 *probe.Oops
	if errors.As(err, &oops3) {
		t.Fatalf("Other() unexpectedly decoded unlisted error as *probe.Oops: %+v", oops3)
	}
	var rem3 *caravanrpc.RemoteError
	if !errors.As(err, &rem3) || rem3.Code != "Oops" {
		t.Fatalf("Other() = %T (%v), want *caravanrpc.RemoteError", err, err)
	}
}
