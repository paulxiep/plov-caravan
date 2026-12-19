package godriver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	godriver "github.com/paulxiep/caravan/conformance/drivers/go"
	"github.com/paulxiep/caravan/conformance/drivers/go/callers/v1_1_0"
	"github.com/paulxiep/caravan/conformance/drivers/go/callers/v1_2_0"
	"github.com/paulxiep/caravan/conformance/drivers/go/callers/v1_3_0"
	"github.com/paulxiep/caravan/conformance/drivers/go/provider"
	"github.com/paulxiep/caravan/conformance/wire"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

type conformanceImpl struct{}

func (conformanceImpl) AsyncEcho(_ context.Context, args provider.AsyncEchoInput) (string, error) {
	return args.Text, nil
}

func (conformanceImpl) EchoBytes(_ context.Context, args provider.EchoBytesInput) ([]byte, error) {
	return args.Data, nil
}

func (conformanceImpl) EchoCollections(_ context.Context, args provider.EchoCollectionsInput) (provider.EchoCollections, error) {
	return provider.EchoCollections{
		Counts: args.Counts,
		Items:  args.Items,
		Mode:   args.Mode,
		Record: args.Record,
	}, nil
}

func (conformanceImpl) EchoOptional(_ context.Context, args provider.EchoOptionalInput) (provider.EchoOptional, error) {
	return provider.EchoOptional{
		Count: args.Count,
		Label: args.Label,
		Req:   args.Req,
		Tag:   args.Tag,
	}, nil
}

func (conformanceImpl) EchoScalars(_ context.Context, args provider.EchoScalarsInput) (provider.EchoScalars, error) {
	return provider.EchoScalars{
		F:     args.F,
		Flag:  args.Flag,
		Maybe: args.Maybe,
		N:     args.N,
		S:     args.S,
	}, nil
}

func (conformanceImpl) EchoTrace(ctx context.Context, _ provider.EchoTraceInput) (provider.TraceReport, error) {
	tc, _ := caravanrpc.TraceContextFrom(ctx)
	return provider.TraceReport{
		Forwarded:   nil,
		Traceparent: tc.Traceparent,
		Tracestate:  tc.Tracestate,
	}, nil
}

func (conformanceImpl) FailLogical(_ context.Context, args provider.FailLogicalInput) (string, error) {
	switch args.Code {
	case "CardDeclined":
		if args.WithDetails {
			return "", &provider.CardDeclined{
				Message: args.Message,
				Details: provider.CardDeclinedDetails{Field: "cvv", Retryable: false},
			}
		}
		return "", &caravanrpc.RemoteError{Code: args.Code, Message: args.Message}
	case "LimitExceeded":
		return "", &provider.LimitExceeded{Message: args.Message}
	default:
		return "", &caravanrpc.RemoteError{Code: args.Code, Message: args.Message}
	}
}

func (conformanceImpl) Ping(_ context.Context) error {
	return nil
}

func TestGeneratedConformanceBindingsLoopback(t *testing.T) {
	const token = "conformance-secret-token"
	h, err := caravanrpc.NewHTTPHandler[provider.ConformanceProvider](
		provider.ConformanceWagon,
		conformanceImpl{},
		caravanrpc.WithAuthBearer(token),
	)
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	ctx := context.Background()

	// 1. Same-version caller (1.2.0 -> 1.2.0 provider) exercises all methods & errors.
	c12, err := caravanrpc.DialHTTP(v1_2_0.ConformanceCaller, ts.URL, caravanrpc.WithBearerToken(token))
	if err != nil {
		t.Fatalf("DialHTTP v1_2_0: %v", err)
	}
	if err := c12.Ping(ctx); err != nil {
		t.Fatalf("v1_2_0.Ping: %v", err)
	}
	if got, err := c12.AsyncEcho(ctx, v1_2_0.AsyncEchoArgs{Text: "hello"}); err != nil || got != "hello" {
		t.Fatalf("v1_2_0.AsyncEcho: got=%q err=%v", got, err)
	}
	if got, err := c12.EchoBytes(ctx, v1_2_0.EchoBytesArgs{Data: []byte{0xde, 0xad, 0xbe, 0xef}}); err != nil || !bytes.Equal(got, []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("v1_2_0.EchoBytes: got=%x err=%v", got, err)
	}
	maybe := "opt-val"
	if got, err := c12.EchoScalars(ctx, v1_2_0.EchoScalarsArgs{S: "abc", N: 42, F: 3.5, Flag: true, Maybe: &maybe}); err != nil || got.S != "abc" || got.N != 42 || got.F != 3.5 || !got.Flag || got.Maybe == nil || *got.Maybe != "opt-val" {
		t.Fatalf("v1_2_0.EchoScalars: got=%+v err=%v", got, err)
	}
	if got, err := c12.EchoOptional(ctx, v1_2_0.EchoOptionalArgs{Req: "r"}); err != nil || got.Req != "r" || got.Label != "default" || got.Tag != nil || got.Count != 7 {
		t.Fatalf("v1_2_0.EchoOptional defaults: got=%+v err=%v", got, err)
	}
	if got, err := c12.EchoCollections(ctx, v1_2_0.EchoCollectionsArgs{
		Items:  []string{"a", "b"},
		Counts: map[string]int64{"k": 9},
		Mode:   v1_2_0.ModeSafe,
		Record: v1_2_0.BinaryRecord{Name: "rec", Payload: []byte("hi")},
	}); err != nil || !reflect.DeepEqual(got.Items, []string{"a", "b"}) || got.Counts["k"] != 9 || got.Mode != v1_2_0.ModeSafe || got.Record.Name != "rec" {
		t.Fatalf("v1_2_0.EchoCollections: got=%+v err=%v", got, err)
	}

	traceCtx := caravanrpc.WithTraceContext(ctx, caravanrpc.TraceContext{
		Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		Tracestate:  "congo=t61rcWkgMzE",
	})
	if tr, err := c12.EchoTrace(traceCtx, v1_2_0.EchoTraceArgs{}); err != nil || tr.Traceparent != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" || tr.Tracestate != "congo=t61rcWkgMzE" {
		t.Fatalf("v1_2_0.EchoTrace: got=%+v err=%v", tr, err)
	}

	_, err = c12.FailLogical(ctx, v1_2_0.FailLogicalArgs{
		Code:        "CardDeclined",
		Message:     "bad cvv",
		WithDetails: caravanrpc.Some(true),
	})
	var cd *v1_2_0.CardDeclined
	if !errors.As(err, &cd) || cd.Message != "bad cvv" || cd.Details.Field != "cvv" || cd.Details.Retryable {
		t.Fatalf("v1_2_0.FailLogical CardDeclined: got %T (%v)", err, err)
	}

	_, err = c12.FailLogical(ctx, v1_2_0.FailLogicalArgs{
		Code:    "LimitExceeded",
		Message: "rate limit",
	})
	var le *v1_2_0.LimitExceeded
	if !errors.As(err, &le) || le.Message != "rate limit" {
		t.Fatalf("v1_2_0.FailLogical LimitExceeded: got %T (%v)", err, err)
	}

	// 2. Older minor caller (1.1.0 -> 1.2.0 provider) is compatible.
	c11, err := caravanrpc.DialHTTP(v1_1_0.ConformanceCaller, ts.URL, caravanrpc.WithBearerToken(token))
	if err != nil {
		t.Fatalf("DialHTTP v1_1_0: %v", err)
	}
	if err := c11.Ping(ctx); err != nil {
		t.Fatalf("v1_1_0.Ping: %v", err)
	}
	if got, err := c11.EchoOptional(ctx, v1_1_0.EchoOptionalArgs{Req: "compat"}); err != nil || got.Req != "compat" || got.Label != "default" || got.Count != 7 {
		t.Fatalf("v1_1_0.EchoOptional: got=%+v err=%v", got, err)
	}

	// 3. Newer minor caller (1.3.0 -> 1.2.0 provider) is refused at Step 5.
	c13, err := caravanrpc.DialHTTP(v1_3_0.ConformanceCaller, ts.URL, caravanrpc.WithBearerToken(token))
	if err != nil {
		t.Fatalf("DialHTTP v1_3_0: %v", err)
	}
	err = c13.Ping(ctx)
	var ce *caravanrpc.ContractError
	if !errors.As(err, &ce) || ce.Status != http.StatusBadRequest || ce.Code != wire.CodeInterfaceMismatch {
		t.Fatalf("v1_3_0.Ping: got %T (%v), want 400 interface-mismatch ContractError", err, err)
	}

	// 4. Wrong bearer token -> 401 AuthError.
	cBadAuth, err := caravanrpc.DialHTTP(v1_2_0.ConformanceCaller, ts.URL, caravanrpc.WithBearerToken("wrong"))
	if err != nil {
		t.Fatalf("DialHTTP wrong auth: %v", err)
	}
	err = cBadAuth.Ping(ctx)
	var ae *caravanrpc.AuthError
	if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized {
		t.Fatalf("wrong auth Ping: got %T (%v), want 401 AuthError", err, err)
	}
}

func TestGoDriverService(t *testing.T) {
	const token = "conformance-service-token"

	downstreamHandler, err := caravanrpc.NewHTTPHandler[provider.ConformanceProvider](
		provider.ConformanceWagon,
		godriver.NewService(nil),
		caravanrpc.WithAuthBearer(token),
	)
	if err != nil {
		t.Fatalf("downstream NewHTTPHandler: %v", err)
	}
	downstream := httptest.NewServer(downstreamHandler)
	defer downstream.Close()

	upstreamHandler, err := caravanrpc.NewHTTPHandler[provider.ConformanceProvider](
		provider.ConformanceWagon,
		godriver.NewService(nil),
		caravanrpc.WithAuthBearer(token),
	)
	if err != nil {
		t.Fatalf("upstream NewHTTPHandler: %v", err)
	}
	upstream := httptest.NewServer(upstreamHandler)
	defer upstream.Close()

	t.Setenv("CARAVAN_CONFORMANCE_DOWNSTREAM_URL", downstream.URL)
	t.Setenv("CARAVAN_RPC_SHARED_SECRET", token)

	c, err := caravanrpc.ClientOn(
		caravanrpc.NewRuntime(),
		v1_2_0.ConformanceCaller,
		caravanrpc.WithClientURL(upstream.URL),
		caravanrpc.WithClientToken(token),
	)
	if err != nil {
		t.Fatalf("ClientOn: %v", err)
	}

	ctx := context.Background()

	// 1. FailLogical: CardDeclined with details -> declared *v1_2_0.CardDeclined{Field: "amount", Retryable: false}.
	_, err = c.FailLogical(ctx, v1_2_0.FailLogicalArgs{
		Code:        "CardDeclined",
		Message:     "insufficient funds",
		WithDetails: caravanrpc.Some(true),
	})
	var cd *v1_2_0.CardDeclined
	if !errors.As(err, &cd) || cd.Message != "insufficient funds" || cd.Details.Field != "amount" || cd.Details.Retryable {
		t.Fatalf("CardDeclined+details: got %T (%v)", err, err)
	}

	// 2. FailLogical: LimitExceeded without details -> declared *v1_2_0.LimitExceeded.
	_, err = c.FailLogical(ctx, v1_2_0.FailLogicalArgs{
		Code:    "LimitExceeded",
		Message: "quota reached",
	})
	var le *v1_2_0.LimitExceeded
	if !errors.As(err, &le) || le.Message != "quota reached" {
		t.Fatalf("LimitExceeded without details: got %T (%v)", err, err)
	}

	// 3. FailLogical: undeclared code with details -> generic *caravanrpc.RemoteError with details.
	_, err = c.FailLogical(ctx, v1_2_0.FailLogicalArgs{
		Code:        "CustomFailure",
		Message:     "custom with details",
		WithDetails: caravanrpc.Some(true),
	})
	var rem *caravanrpc.RemoteError
	if !errors.As(err, &rem) || rem.Code != "CustomFailure" || rem.Message != "custom with details" {
		t.Fatalf("CustomFailure+details: got %T (%v)", err, err)
	}
	var det struct {
		Field     string `json:"field"`
		Retryable bool   `json:"retryable"`
	}
	if err := json.Unmarshal(rem.Details, &det); err != nil || det.Field != "amount" || det.Retryable {
		t.Fatalf("CustomFailure+details payload: raw=%s err=%v", string(rem.Details), err)
	}

	// 4. FailLogical: CardDeclined without details -> generic *caravanrpc.RemoteError without details.
	_, err = c.FailLogical(ctx, v1_2_0.FailLogicalArgs{
		Code:    "CardDeclined",
		Message: "no details",
	})
	var rem2 *caravanrpc.RemoteError
	if !errors.As(err, &rem2) || rem2.Code != "CardDeclined" || rem2.Message != "no details" || len(rem2.Details) != 0 {
		t.Fatalf("CardDeclined without details: got %T (%v)", err, err)
	}

	// 5. EchoTrace 2-hop forwarding.
	traceCtx := caravanrpc.WithTraceContext(ctx, caravanrpc.TraceContext{
		Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		Tracestate:  "congo=t61rcWkgMzE",
	})
	report, err := c.EchoTrace(traceCtx, v1_2_0.EchoTraceArgs{
		Forward: caravanrpc.Some(true),
		Text:    caravanrpc.Some("hop2"),
	})
	if err != nil {
		t.Fatalf("EchoTrace 2-hop: %v", err)
	}
	if report.Traceparent != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" || report.Tracestate != "congo=t61rcWkgMzE" {
		t.Fatalf("EchoTrace outer trace mismatch: %+v", report)
	}
	if report.Forwarded == nil || report.Forwarded.Traceparent != report.Traceparent || report.Forwarded.Tracestate != report.Tracestate || report.Forwarded.Text != "hop2" {
		t.Fatalf("EchoTrace forwarded mismatch: %+v", report.Forwarded)
	}
}
