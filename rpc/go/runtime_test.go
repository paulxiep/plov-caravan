package caravanrpc_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"github.com/paulxiep/caravan/rpc/go/generated"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture/conformance12"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture/empty"
)

type stubDescriptor struct {
	name       string
	version    string
	digest     string
	callerOnly bool
}

var _ generated.DescriptorMeta = stubDescriptor{}

func (s stubDescriptor) InterfaceName() string    { return s.name }
func (s stubDescriptor) InterfaceVersion() string { return s.version }
func (s stubDescriptor) InterfaceDigest() string  { return s.digest }
func (s stubDescriptor) IsCallerOnly() bool       { return s.callerOnly }

func TestProvideOnClientOnNilReplacementAndCollisions(t *testing.T) {
	t.Run("inferred-and-explicit-type-args-and-live-replacement", func(t *testing.T) {
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_AUTH": "none",
		}))

		var impl1Calls, impl2Calls atomic.Int64
		impl1 := &billingImpl{
			chargeFn: func(_ context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
				impl1Calls.Add(1)
				return testfixture.Receipt{Amount: args.Amount, Kind: testfixture.KindCard, Label: "impl1"}, nil
			},
		}
		impl2 := &billingImpl{
			chargeFn: func(_ context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
				impl2Calls.Add(1)
				return testfixture.Receipt{Amount: args.Amount, Kind: testfixture.KindWire, Label: "impl2"}, nil
			},
		}

		// Inferred type arguments.
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, impl1); err != nil {
			t.Fatalf("ProvideOn inferred: %v", err)
		}
		cInferred, err := caravanrpc.ClientOn(rt, testfixture.BillingWagon)
		if err != nil {
			t.Fatalf("ClientOn inferred: %v", err)
		}
		// Explicit type arguments.
		cExplicit, err := caravanrpc.ClientOn[testfixture.Billing](rt, testfixture.BillingWagon)
		if err != nil {
			t.Fatalf("ClientOn explicit: %v", err)
		}

		// Mount for HTTP calls as well.
		mounted, err := rt.Mount(testfixture.BillingWagon)
		if err != nil {
			t.Fatalf("Mount: %v", err)
		}
		defer mounted.Close()
		ts := httptest.NewServer(mounted)
		defer ts.Close()
		httpClient, err := caravanrpc.DialHTTP(testfixture.BillingWagon, ts.URL)
		if err != nil {
			t.Fatalf("DialHTTP: %v", err)
		}

		ctx := context.Background()
		rec, err := cInferred.Charge(ctx, testfixture.ChargeArgs{Amount: 10})
		if err != nil || rec.Label != "impl1" {
			t.Fatalf("local before replace: rec=%+v err=%v", rec, err)
		}
		rec, err = httpClient.Charge(ctx, testfixture.ChargeArgs{Amount: 11})
		if err != nil || rec.Label != "impl1" {
			t.Fatalf("http before replace: rec=%+v err=%v", rec, err)
		}
		if impl1Calls.Load() != 2 || impl2Calls.Load() != 0 {
			t.Fatalf("calls before replace: impl1=%d impl2=%d", impl1Calls.Load(), impl2Calls.Load())
		}

		// Replace provider live with explicit type argument.
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, impl2); err != nil {
			t.Fatalf("ProvideOn replacement: %v", err)
		}
		rec, err = cExplicit.Charge(ctx, testfixture.ChargeArgs{Amount: 20})
		if err != nil || rec.Label != "impl2" {
			t.Fatalf("local after replace: rec=%+v err=%v", rec, err)
		}
		rec, err = httpClient.Charge(ctx, testfixture.ChargeArgs{Amount: 21})
		if err != nil || rec.Label != "impl2" {
			t.Fatalf("http after replace: rec=%+v err=%v", rec, err)
		}
		if impl1Calls.Load() != 2 || impl2Calls.Load() != 2 {
			t.Fatalf("calls after replace: impl1=%d impl2=%d", impl1Calls.Load(), impl2Calls.Load())
		}
	})

	t.Run("untyped-and-typed-nil-refused-without-panic", func(t *testing.T) {
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{}))

		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, nil); err == nil {
			t.Fatal("expected error for untyped nil provider")
		}
		var typedNil *billingImpl
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, typedNil); err == nil {
			t.Fatal("expected error for typed-nil pointer provider")
		}
	})

	t.Run("suffix-collision-refused", func(t *testing.T) {
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{}))
		_ = rt.Register(stubDescriptor{name: "HTTPClient", version: "1.0.0", digest: "sha256:aaa"})
		_ = rt.Register(stubDescriptor{name: "HttpClient", version: "1.0.0", digest: "sha256:bbb"})

		_, err := caravanrpc.ClientOn(rt, testfixture.BillingWagon)
		var ref *caravanrpc.StartupRefusal
		if !errors.As(err, &ref) || ref.Code != caravanrpc.RefusalSettingCollision {
			t.Fatalf("expected StartupRefusal(%s), got %T (%v)", caravanrpc.RefusalSettingCollision, err, err)
		}
	})

	t.Run("default-runtime-detects-duplicate-billing-packages", func(t *testing.T) {
		// Package caravanrpc_test imports both internal/testfixture and
		// internal/testfixture/caller, each pinning a "Billing" descriptor.
		_, err := caravanrpc.Client(testfixture.BillingWagon)
		var ref *caravanrpc.StartupRefusal
		if !errors.As(err, &ref) || ref.Code != caravanrpc.RefusalSettingCollision {
			t.Fatalf("DefaultRuntime duplicate Billing: got %T (%v), want StartupRefusal(%s)", err, err, caravanrpc.RefusalSettingCollision)
		}
		foundBilling := false
		for _, n := range ref.Names {
			if n == "Billing" {
				foundBilling = true
				break
			}
		}
		if !foundBilling {
			t.Fatalf("expected Billing in refusal names, got %v (line=%q)", ref.Names, ref.Line)
		}
	})
}

func TestSavedMethodValueAcrossTwoMounts(t *testing.T) {
	var remoteHits, localHits atomic.Int64
	remoteImpl := &billingImpl{
		chargeFn: func(_ context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
			remoteHits.Add(1)
			return testfixture.Receipt{Amount: args.Amount, Kind: testfixture.KindCard, Label: "remote"}, nil
		},
	}
	remoteHandler, err := caravanrpc.NewHTTPHandler[testfixture.BillingProvider](testfixture.BillingWagon, remoteImpl, caravanrpc.WithAuthNone())
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	remoteTS := httptest.NewServer(remoteHandler)
	defer remoteTS.Close()

	rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
		"CARAVAN_RPC_PEER_BILLING": remoteTS.URL,
		"CARAVAN_RPC_AUTH":         "none",
	}))
	localImpl := &billingImpl{
		chargeFn: func(_ context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
			localHits.Add(1)
			return testfixture.Receipt{Amount: args.Amount, Kind: testfixture.KindWire, Label: "local"}, nil
		},
	}
	if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, localImpl); err != nil {
		t.Fatalf("ProvideOn: %v", err)
	}

	client, err := caravanrpc.ClientOn(rt, testfixture.BillingWagon)
	if err != nil {
		t.Fatalf("ClientOn: %v", err)
	}
	charge := client.Charge
	ctx := context.Background()

	// 1. Before any mount: remote HTTP.
	rec, err := charge(ctx, testfixture.ChargeArgs{Amount: 1})
	if err != nil || rec.Label != "remote" || remoteHits.Load() != 1 || localHits.Load() != 0 {
		t.Fatalf("before mount: rec=%+v err=%v remote=%d local=%d", rec, err, remoteHits.Load(), localHits.Load())
	}

	// 2. Mount 1 open: switches to local (0 new HTTP hits).
	m1, err := rt.Mount(testfixture.BillingWagon)
	if err != nil {
		t.Fatalf("Mount 1: %v", err)
	}
	rec, err = charge(ctx, testfixture.ChargeArgs{Amount: 2})
	if err != nil || rec.Label != "local" || remoteHits.Load() != 1 || localHits.Load() != 1 {
		t.Fatalf("mount 1 open: rec=%+v err=%v remote=%d local=%d", rec, err, remoteHits.Load(), localHits.Load())
	}

	// 3. Mount 2 open: still local (0 new HTTP hits).
	m2, err := rt.Mount(testfixture.BillingWagon)
	if err != nil {
		t.Fatalf("Mount 2: %v", err)
	}
	rec, err = charge(ctx, testfixture.ChargeArgs{Amount: 3})
	if err != nil || rec.Label != "local" || remoteHits.Load() != 1 || localHits.Load() != 2 {
		t.Fatalf("mount 2 open: rec=%+v err=%v remote=%d local=%d", rec, err, remoteHits.Load(), localHits.Load())
	}

	// 4. Mount 1 closed while Mount 2 stays open: STILL local.
	if err := m1.Close(); err != nil {
		t.Fatalf("m1.Close: %v", err)
	}
	rec, err = charge(ctx, testfixture.ChargeArgs{Amount: 4})
	if err != nil || rec.Label != "local" || remoteHits.Load() != 1 || localHits.Load() != 3 {
		t.Fatalf("after m1.Close: rec=%+v err=%v remote=%d local=%d", rec, err, remoteHits.Load(), localHits.Load())
	}

	// 5. Mount 2 closed: restores remote HTTP.
	if err := m2.Close(); err != nil {
		t.Fatalf("m2.Close: %v", err)
	}
	rec, err = charge(ctx, testfixture.ChargeArgs{Amount: 5})
	if err != nil || rec.Label != "remote" || remoteHits.Load() != 2 || localHits.Load() != 3 {
		t.Fatalf("after m2.Close: rec=%+v err=%v remote=%d local=%d", rec, err, remoteHits.Load(), localHits.Load())
	}
}

func TestDirectLocalCallsPassThroughFreshDefaultsAndExactError(t *testing.T) {
	rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{}))
	sentinel := errors.New("exact-local-error")

	var returnSentinel bool
	impl := &billingImpl{
		chargeFn: func(_ context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
			if returnSentinel {
				return testfixture.Receipt{}, sentinel
			}
			if len(args.Tags) > 0 {
				args.Tags[0] = "mutated-" + args.Tags[0]
			}
			return testfixture.Receipt{
				Amount: args.Amount,
				Kind:   testfixture.KindCard,
				Label:  args.Currency,
			}, nil
		},
	}
	if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, impl); err != nil {
		t.Fatalf("ProvideOn: %v", err)
	}
	client, err := caravanrpc.ClientOn(rt, testfixture.BillingWagon)
	if err != nil {
		t.Fatalf("ClientOn: %v", err)
	}
	ctx := context.Background()

	// 1. Caller slice passed directly (in-process mutation visible to caller).
	callerTags := []string{"orig"}
	if _, err := client.Charge(ctx, testfixture.ChargeArgs{
		Amount: 100,
		Tags:   caravanrpc.Some(callerTags),
	}); err != nil {
		t.Fatalf("Charge direct slice: %v", err)
	}
	if callerTags[0] != "mutated-orig" {
		t.Fatalf("expected direct in-process slice pass-through, got %v", callerTags)
	}

	// 2. Fresh per-call defaults: mutating default slice on call 1 leaves call 2 clean.
	var seenDefaults []string
	impl.chargeFn = func(_ context.Context, args testfixture.ChargeInput) (testfixture.Receipt, error) {
		if returnSentinel {
			return testfixture.Receipt{}, sentinel
		}
		seenDefaults = append(seenDefaults, args.Tags[0])
		args.Tags[0] = "corrupted"
		return testfixture.Receipt{Amount: args.Amount, Kind: testfixture.KindCard, Label: args.Currency}, nil
	}
	for i := 0; i < 2; i++ {
		if _, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: 1}); err != nil {
			t.Fatalf("default call %d: %v", i, err)
		}
	}
	if !reflect.DeepEqual(seenDefaults, []string{"default", "default"}) {
		t.Fatalf("fresh defaults = %v, want [default default]", seenDefaults)
	}

	// 3. Exact error pointer returned on direct local call.
	returnSentinel = true
	_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
	if err != sentinel {
		t.Fatalf("local error = %T (%v), want exact sentinel pointer", err, err)
	}
}

func TestFunctionAndLambdaModesRefuseBeforeIO(t *testing.T) {
	for _, mode := range []string{"function", "lambda"} {
		t.Run(mode, func(t *testing.T) {
			var httpHits, localHits atomic.Int64
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				httpHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer ts.Close()

			urlKey := "url"
			if mode == "lambda" {
				urlKey = "function_url"
			}
			peers := fmt.Sprintf(`{"Billing":{"mode":%q,%q:%q}}`, mode, urlKey, ts.URL)
			rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
				"CARAVAN_RPC_PEERS": peers,
			}))
			_ = caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, &billingImpl{
				pingFn: func(context.Context) error {
					localHits.Add(1)
					return nil
				},
			})

			client, err := caravanrpc.ClientOn(rt, testfixture.BillingWagon)
			if err != nil {
				t.Fatalf("ClientOn(%s): %v", mode, err)
			}
			err = client.Ping(context.Background())
			var ce *caravanrpc.ContractError
			if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != "function-unsupported" {
				t.Fatalf("Ping(%s) = %T (%v), want *ContractError{Status:0, Code:function-unsupported}", mode, err, err)
			}
			if httpHits.Load() != 0 || localHits.Load() != 0 {
				t.Fatalf("expected 0 I/O and 0 local calls, got http=%d local=%d", httpHits.Load(), localHits.Load())
			}
		})
	}
}

func TestTracesDeadlinesClampingCancellationAndCodecs(t *testing.T) {
	t.Run("traces-local-and-http", func(t *testing.T) {
		tc := caravanrpc.TraceContext{
			Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			Tracestate:  "congo=t61rcWkgMzE",
		}
		var seenTC caravanrpc.TraceContext
		var seenOK bool
		impl := &billingImpl{
			pingFn: func(ctx context.Context) error {
				seenTC, seenOK = caravanrpc.TraceContextFrom(ctx)
				return nil
			},
		}

		// Local trace propagation.
		rtLocal := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{}))
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rtLocal, testfixture.BillingWagon, impl); err != nil {
			t.Fatal(err)
		}
		cLocal, err := caravanrpc.ClientOn(rtLocal, testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		if err := cLocal.Ping(caravanrpc.WithTraceContext(context.Background(), tc)); err != nil {
			t.Fatalf("local Ping: %v", err)
		}
		if !seenOK || seenTC != tc {
			t.Fatalf("local trace = (%+v, %v), want (%+v, true)", seenTC, seenOK, tc)
		}

		// HTTP trace propagation via Mount + ClientOn.
		seenTC = caravanrpc.TraceContext{}
		seenOK = false
		rtSrv := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rtSrv, testfixture.BillingWagon, impl); err != nil {
			t.Fatal(err)
		}
		m, err := rtSrv.Mount(testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		ts := httptest.NewServer(m)
		defer ts.Close()

		rtCli := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_PEER_BILLING": ts.URL,
		}))
		cHTTP, err := caravanrpc.ClientOn(rtCli, testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		if err := cHTTP.Ping(caravanrpc.WithTraceContext(context.Background(), tc)); err != nil {
			t.Fatalf("http Ping: %v", err)
		}
		if !seenOK || seenTC != tc {
			t.Fatalf("http trace = (%+v, %v), want (%+v, true)", seenTC, seenOK, tc)
		}
	})

	t.Run("deadline-clamping-explicit-and-table-timeout", func(t *testing.T) {
		slowImpl := &billingImpl{
			pingFn: func(ctx context.Context) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(5 * time.Second):
					return nil
				}
			},
		}
		rtSrv := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rtSrv, testfixture.BillingWagon, slowImpl); err != nil {
			t.Fatal(err)
		}
		m, err := rtSrv.Mount(testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		ts := httptest.NewServer(m)
		defer ts.Close()

		// 1. Explicit WithClientTimeout(100ms) clamps a 60s caller context deadline.
		rtExplicit := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_PEER_BILLING": ts.URL,
		}))
		cExplicit, err := caravanrpc.ClientOn(rtExplicit, testfixture.BillingWagon, caravanrpc.WithClientTimeout(100*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		longCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		start := time.Now()
		err = cExplicit.Ping(longCtx)
		elapsed := time.Since(start)
		if err == nil || elapsed > 2*time.Second {
			t.Fatalf("explicit timeout clamping: err=%v elapsed=%v", err, elapsed)
		}

		// 2. Table timeout_ms: 100 clamps a 60s caller context deadline.
		rtTable := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_PEERS": fmt.Sprintf(`{"Billing":{"mode":"http","url":%q,"timeout_ms":100}}`, ts.URL),
		}))
		cTable, err := caravanrpc.ClientOn(rtTable, testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		start = time.Now()
		err = cTable.Ping(longCtx)
		elapsed = time.Since(start)
		if err == nil || elapsed > 2*time.Second {
			t.Fatalf("table timeout_ms clamping: err=%v elapsed=%v", err, elapsed)
		}
	})

	t.Run("cancellation-propagates-to-provider", func(t *testing.T) {
		started := make(chan struct{}, 2)
		canceled := make(chan struct{}, 2)
		impl := &billingImpl{
			pingFn: func(ctx context.Context) error {
				started <- struct{}{}
				<-ctx.Done()
				canceled <- struct{}{}
				return ctx.Err()
			},
		}

		rtSrv := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rtSrv, testfixture.BillingWagon, impl); err != nil {
			t.Fatal(err)
		}
		m, err := rtSrv.Mount(testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		ts := httptest.NewServer(m)
		defer ts.Close()

		rtCli := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_PEER_BILLING": ts.URL,
		}))
		c, err := caravanrpc.ClientOn(rtCli, testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			errCh <- c.Ping(ctx)
		}()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("provider never started")
		}
		cancel()
		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("cancellation did not propagate to provider ctx.Done()")
		}
		if err := <-errCh; err == nil {
			t.Fatal("expected error after cancellation")
		}
	})

	t.Run("strict-codecs-and-recursive-depth", func(t *testing.T) {
		impl := &billingImpl{}
		rtSrv := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rtSrv, testfixture.BillingWagon, impl); err != nil {
			t.Fatal(err)
		}
		m, err := rtSrv.Mount(testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		ts := httptest.NewServer(m)
		defer ts.Close()

		rtCli := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_PEER_BILLING": ts.URL,
		}))
		client, err := caravanrpc.ClientOn(rtCli, testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()

		// Safe ints.
		if _, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: wire.MaxSafeInteger}); err != nil {
			t.Fatalf("MaxSafeInteger failed: %v", err)
		}
		if _, err := client.Charge(ctx, testfixture.ChargeArgs{Amount: wire.MaxSafeInteger + 1}); err == nil {
			t.Fatal("expected MaxSafeInteger+1 to fail")
		}

		// Invalid UTF-8 string rejected client-side.
		if _, err := client.Charge(ctx, testfixture.ChargeArgs{
			Amount:   1,
			Currency: caravanrpc.Some("bad\xffutf8"),
		}); err == nil {
			t.Fatal("expected invalid UTF-8 string to fail")
		}

		// Non-finite float rejected on provider encode -> 500.
		impl.chargeFn = func(context.Context, testfixture.ChargeInput) (testfixture.Receipt, error) {
			return testfixture.Receipt{Amount: 1, Kind: testfixture.KindCard, Label: "x", Rate: math.Inf(-1)}, nil
		}
		_, err = client.Charge(ctx, testfixture.ChargeArgs{Amount: 1})
		var te *caravanrpc.TransportError
		if !errors.As(err, &te) || te.Status != http.StatusInternalServerError {
			t.Fatalf("non-finite float: got %T (%v), want 500 TransportError", err, err)
		}
		impl.chargeFn = nil

		// Unpadded base64 rejected by server (400 bad-argument) on Conformance.echo_bytes.
		rtConf := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		if err := caravanrpc.ProvideOn[conformance12.ConformanceProvider](rtConf, conformance12.ConformanceWagon, &conformanceNoopImpl{}); err != nil {
			t.Fatal(err)
		}
		mConf, err := rtConf.Mount(conformance12.ConformanceWagon)
		if err != nil {
			t.Fatal(err)
		}
		defer mConf.Close()
		tsConf := httptest.NewServer(mConf)
		defer tsConf.Close()
		req, _ := http.NewRequest(http.MethodPost, tsConf.URL+"/_caravan/rpc/Conformance/echo_bytes", strings.NewReader(`{"args":{"data":"YQ"}}`)) // unpadded "a"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(wire.HeaderWireVersion, wire.Version)
		req.Header.Set(wire.HeaderInterface, "Conformance@1.2.0")
		resp, err := tsConf.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("unpadded base64 status = %d, want 400", resp.StatusCode)
		}

		// Recursive Walk(Node) at depth 256 (254 nodes + 2 envelope levels) passes,
		// depth 257 (255 nodes + 2 envelope levels) fails.
		makeChain := func(n int) testfixture.Node {
			cur := testfixture.Node{Value: int64(n)}
			for i := n - 1; i >= 1; i-- {
				cp := cur
				cur = testfixture.Node{Value: int64(i), Next: &cp}
			}
			return cur
		}
		if _, err := client.Walk(ctx, testfixture.WalkArgs{Node: makeChain(254)}); err != nil {
			t.Fatalf("depth 256 (254 nodes): %v", err)
		}
		_, err = client.Walk(ctx, testfixture.WalkArgs{Node: makeChain(255)})
		var ce *caravanrpc.ContractError
		if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != wire.CodeBadArgument {
			t.Fatalf("depth 257 (255 nodes): got %T (%v), want client bad-argument", err, err)
		}
	})
}

type conformanceNoopImpl struct{}

func (conformanceNoopImpl) AsyncEcho(_ context.Context, in conformance12.AsyncEchoInput) (string, error) {
	return in.Text, nil
}
func (conformanceNoopImpl) EchoBytes(_ context.Context, in conformance12.EchoBytesInput) ([]byte, error) {
	return in.Data, nil
}
func (conformanceNoopImpl) EchoCollections(_ context.Context, in conformance12.EchoCollectionsInput) (conformance12.EchoCollections, error) {
	return conformance12.EchoCollections{Items: in.Items, Counts: in.Counts, Mode: in.Mode, Record: in.Record}, nil
}
func (conformanceNoopImpl) EchoOptional(_ context.Context, in conformance12.EchoOptionalInput) (conformance12.EchoOptional, error) {
	return conformance12.EchoOptional{Req: in.Req, Label: in.Label, Tag: in.Tag, Count: in.Count}, nil
}
func (conformanceNoopImpl) EchoScalars(_ context.Context, in conformance12.EchoScalarsInput) (conformance12.EchoScalars, error) {
	return conformance12.EchoScalars{S: in.S, N: in.N, F: in.F, Flag: in.Flag, Maybe: in.Maybe}, nil
}
func (conformanceNoopImpl) EchoTrace(_ context.Context, _ conformance12.EchoTraceInput) (conformance12.TraceReport, error) {
	return conformance12.TraceReport{}, nil
}
func (conformanceNoopImpl) FailLogical(_ context.Context, in conformance12.FailLogicalInput) (string, error) {
	return "", &caravanrpc.RemoteError{Code: in.Code, Message: in.Message}
}
func (conformanceNoopImpl) Ping(context.Context) error { return nil }

func TestShadowedSharedSecretReturns401OnUnknownInterface(t *testing.T) {
	rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
		"CARAVAN_RPC_TOKEN_BILLING": "bill-secret",
		"CARAVAN_RPC_SHARED_SECRET": "shared-secret",
	}))
	if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, &billingImpl{}); err != nil {
		t.Fatal(err)
	}
	m, err := rt.Mount(testfixture.BillingWagon)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ts := httptest.NewServer(m)
	defer ts.Close()

	doPing := func(path, ifaceHdr, token string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(`{"args":{}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(wire.HeaderWireVersion, wire.Version)
		req.Header.Set(wire.HeaderInterface, ifaceHdr)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("Do %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusOK {
			return resp.StatusCode, ""
		}
		code, _, _, _ := wire.ValidateErrorEnvelope(body)
		return resp.StatusCode, code
	}

	// Billing's own token works on Billing.
	if st, _ := doPing("/_caravan/rpc/Billing/ping", "Billing@1.0.0", "bill-secret"); st != http.StatusOK {
		t.Fatalf("Billing with bill-secret status = %d, want 200", st)
	}
	// Shadowed shared secret on Unknown must return 401 unauthenticated (NOT 404).
	if st, code := doPing("/_caravan/rpc/Unknown/ping", "Unknown@1.0.0", "shared-secret"); st != http.StatusUnauthorized || code != wire.CodeUnauthenticated {
		t.Fatalf("Unknown with shadowed shared-secret = (%d, %q), want (401, unauthenticated)", st, code)
	}
	// Billing's per-interface token on Unknown must also return 401 unauthenticated.
	if st, code := doPing("/_caravan/rpc/Unknown/ping", "Unknown@1.0.0", "bill-secret"); st != http.StatusUnauthorized || code != wire.CodeUnauthenticated {
		t.Fatalf("Unknown with bill-secret = (%d, %q), want (401, unauthenticated)", st, code)
	}
}

func TestMountWrapPassThroughDrainCloseAndContentLength(t *testing.T) {
	rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
		"CARAVAN_RPC_AUTH": "none",
	}))
	if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, &billingImpl{}); err != nil {
		t.Fatal(err)
	}
	m, err := rt.Mount(testfixture.BillingWagon)
	if err != nil {
		t.Fatal(err)
	}

	if !m.Matches("/_caravan/rpc/Billing/ping") || !m.Matches("/_caravan/unknown") || m.Matches("/app/hello") {
		t.Fatalf("unexpected Matches results")
	}

	var hostSawBody string
	hostHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hostSawBody = string(b)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("host:" + hostSawBody))
	})
	wrapped := m.Wrap(hostHandler)

	// 1. Non-/_caravan/ pass-through: host receives body untouched.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/app/hello", strings.NewReader("untouched-payload"))
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || hostSawBody != "untouched-payload" || rec.Body.String() != "host:untouched-payload" {
		t.Fatalf("host pass-through: code=%d body=%q hostSaw=%q", rec.Code, rec.Body.String(), hostSawBody)
	}

	// 2. /_caravan/unknown -> 404 unknown-interface.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/_caravan/unknown", strings.NewReader(`{}`))
	req.Header.Set(wire.HeaderWireVersion, wire.Version)
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/_caravan/unknown status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
	if code, _, _, err := wire.ValidateErrorEnvelope(rec.Body.Bytes()); err != nil || code != wire.CodeUnknownInterface {
		t.Fatalf("/_caravan/unknown envelope: code=%q err=%v", code, err)
	}

	// 3. Repeated agreeing vs conflicting Content-Length headers on in-memory httptest calls.
	makePingReq := func(cls []string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/_caravan/rpc/Billing/ping", strings.NewReader(`{"args":{}}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(wire.HeaderWireVersion, wire.Version)
		r.Header.Set(wire.HeaderInterface, "Billing@1.0.0")
		r.Header["Content-Length"] = cls
		return r
	}
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, makePingReq([]string{"11", "11"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("agreeing Content-Length status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, makePingReq([]string{"11", "12"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("conflicting Content-Length status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	if code, _, _, err := wire.ValidateErrorEnvelope(rec.Body.Bytes()); err != nil || code != wire.CodeBadRequest {
		t.Fatalf("conflicting Content-Length envelope: code=%q err=%v", code, err)
	}

	// 4. SetDraining(true) / SetDraining(false) reversible vs permanent Close().
	m.SetDraining(true)
	if !m.Draining() {
		t.Fatal("expected Draining() == true")
	}
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_caravan/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining health = %d, want 503", rec.Code)
	}

	m.SetDraining(false)
	if m.Draining() {
		t.Fatal("expected Draining() == false after SetDraining(false)")
	}
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_caravan/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("undrained health = %d, want 200", rec.Code)
	}

	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	m.SetDraining(false)
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_caravan/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("closed health after SetDraining(false) = %d, want 503", rec.Code)
	}
}

func TestCallerDescriptorCompileTimeRefusals(t *testing.T) {
	rpcGoAbs, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("abs rpc/go: %v", err)
	}
	wireAbs, err := filepath.Abs(filepath.Join("..", "..", "conformance", "wire"))
	if err != nil {
		t.Fatalf("abs wire: %v", err)
	}
	callerSrc, err := os.ReadFile(filepath.Join("internal", "testfixture", "caller", "billing.caravan.go"))
	if err != nil {
		t.Fatalf("read caller billing.caravan.go: %v", err)
	}

	cases := []struct {
		name string
		body string
	}{
		{
			name: "Provide",
			body: `_ = caravanrpc.Provide(caller.BillingCaller, nil)`,
		},
		{
			name: "Serve-WithWagons",
			body: `_ = caravanrpc.Serve(caravanrpc.WithWagons(caller.BillingCaller))`,
		},
		{
			name: "Mount",
			body: `_, _ = caravanrpc.Mount(caller.BillingCaller)`,
		},
		{
			name: "NewHTTPHandler",
			body: `_, _ = caravanrpc.NewHTTPHandler(caller.BillingCaller, nil)`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			goMod := fmt.Sprintf(
				"module example.com/callerrefusal\n\ngo 1.26\n\nrequire (\n\tgithub.com/paulxiep/caravan/conformance/wire v0.0.0\n\tgithub.com/paulxiep/caravan/rpc/go v0.0.0\n)\n\nreplace (\n\tgithub.com/paulxiep/caravan/conformance/wire => %s\n\tgithub.com/paulxiep/caravan/rpc/go => %s\n)\n",
				filepath.ToSlash(wireAbs), filepath.ToSlash(rpcGoAbs),
			)
			if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte(goMod), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(tmpDir, "c"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tmpDir, "c", "billing.caravan.go"), callerSrc, 0o644); err != nil {
				t.Fatal(err)
			}
			mainSrc := fmt.Sprintf(`package main

import (
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"example.com/callerrefusal/c"
)

func main() {
	%s
}
`, tc.body)
			if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(mainSrc), 0o644); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("go", "build", ".")
			cmd.Dir = tmpDir
			cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("%s unexpectedly compiled with caller.BillingCaller", tc.name)
			}
			if !bytes.Contains(out, []byte("does not implement")) && !bytes.Contains(out, []byte("Provider")) && !bytes.Contains(out, []byte("Servable")) {
				t.Fatalf("%s compile error did not report interface mismatch:\n%s", tc.name, string(out))
			}
		})
	}
}

func startRuntimeTestEndpoint(t *testing.T, rt *caravanrpc.Runtime, standalone bool) string {
	t.Helper()
	if !standalone {
		m, err := rt.Mount(testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		ts := httptest.NewServer(m)
		t.Cleanup(ts.Close)
		return ts.URL
	}
	ready := make(chan *caravanrpc.ServingHandle, 1)
	end := make(chan error, 1)
	go func() {
		end <- rt.Serve(
			caravanrpc.WithWagons(testfixture.BillingWagon),
			caravanrpc.WithHost("127.0.0.1"),
			caravanrpc.WithPort(0),
			caravanrpc.WithBeforeReady(func(h *caravanrpc.ServingHandle) error {
				ready <- h
				return nil
			}),
		)
	}()
	var h *caravanrpc.ServingHandle
	select {
	case h = <-ready:
	case err := <-end:
		t.Fatalf("Serve exited prematurely: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for Serve listener")
	}
	t.Cleanup(func() {
		h.Drain()
		select {
		case err := <-end:
			if err != nil {
				t.Errorf("Serve cleanup error: %v", err)
			}
		case <-time.After(4 * time.Second):
			t.Errorf("Serve did not drain cleanly")
		}
	})
	base := "http://" + h.Address()
	waitHealthStatus(t, base, http.StatusOK, 3*time.Second)
	return base
}

func sendBillingPingWithExtraHeader(t *testing.T, base, field, extra string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/_caravan/rpc/Billing/ping", strings.NewReader(`{"args":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.HeaderWireVersion, wire.Version)
	req.Header.Set(wire.HeaderInterface, "Billing@1.0.0")
	req.Header.Set("Content-Type", "application/json")
	if field != "" {
		req.Header.Add(field, extra)
	}
	hc := http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestRepeatedConflictingRequestHeadersRefused(t *testing.T) {
	for _, standalone := range []bool{false, true} {
		t.Run(fmt.Sprintf("standalone=%t", standalone), func(t *testing.T) {
			var calls atomic.Int32
			rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
				"CARAVAN_RPC_AUTH": "none",
			}))
			if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, &billingImpl{
				pingFn: func(context.Context) error { calls.Add(1); return nil },
			}); err != nil {
				t.Fatal(err)
			}
			base := startRuntimeTestEndpoint(t, rt, standalone)

			// Positive control: single valid headers succeed.
			if st, b := sendBillingPingWithExtraHeader(t, base, "", ""); st != http.StatusOK || calls.Load() != 1 {
				t.Fatalf("positive control: status=%d body=%s calls=%d", st, b, calls.Load())
			}

			for _, tc := range []struct {
				field string
				value string
				code  string
			}{
				{wire.HeaderWireVersion, "3", wire.CodeUnsupportedVersion},
				{wire.HeaderWireVersion, "2", wire.CodeUnsupportedVersion},
				{wire.HeaderInterface, "Other@1.0.0", wire.CodeInterfaceMismatch},
				{wire.HeaderInterface, "Billing@1.0.0", wire.CodeInterfaceMismatch},
				{"Content-Type", "text/plain", wire.CodeBadRequest},
				{"Content-Type", "application/json", wire.CodeBadRequest},
			} {
				before := calls.Load()
				st, b := sendBillingPingWithExtraHeader(t, base, tc.field, tc.value)
				if st != http.StatusBadRequest || !strings.Contains(b, tc.code) || calls.Load() != before {
					t.Errorf("%s (+%q): HTTP %d %s, new calls=%d; want 400 %s with 0 calls", tc.field, tc.value, st, b, calls.Load()-before, tc.code)
				}
			}
		})
	}

	// Host request headers must not be mutated in place when mounted.
	t.Run("mount-does-not-mutate-caller-header", func(t *testing.T) {
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, &billingImpl{}); err != nil {
			t.Fatal(err)
		}
		m, err := rt.Mount(testfixture.BillingWagon)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()

		req := httptest.NewRequest(http.MethodPost, "/_caravan/rpc/Billing/ping", strings.NewReader(`{"args":{}}`))
		req.Header.Add(wire.HeaderWireVersion, "2")
		req.Header.Add(wire.HeaderWireVersion, "3")
		req.Header.Set(wire.HeaderInterface, "Billing@1.0.0")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if got := req.Header.Values(wire.HeaderWireVersion); len(got) != 2 || got[0] != "2" || got[1] != "3" {
			t.Fatalf("caller request header was mutated: %v", got)
		}
	})
}

func TestLargeMaxBodyBytesDoesNotOverflow(t *testing.T) {
	for _, limit := range []string{"4194304", "9223372036854775806", "9223372036854775807", "9223372036854775808"} {
		t.Run(limit, func(t *testing.T) {
			rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
				"CARAVAN_RPC_AUTH":           "none",
				"CARAVAN_RPC_MAX_BODY_BYTES": limit,
			}))
			if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, testfixture.BillingWagon, &billingImpl{}); err != nil {
				t.Fatal(err)
			}
			for _, standalone := range []bool{false, true} {
				base := startRuntimeTestEndpoint(t, rt, standalone)
				if st, b := sendBillingPingWithExtraHeader(t, base, "", ""); st != http.StatusOK {
					t.Errorf("standalone=%t limit=%s: HTTP %d %s, want 200", standalone, limit, st, b)
				}
			}
		})
	}
}

func TestBootTimeDescriptorValidationCheck14(t *testing.T) {
	t.Run("served-spec-name-mismatch-and-check13-precedence", func(t *testing.T) {
		for _, invalidToken := range []bool{false, true} {
			t.Run(fmt.Sprintf("invalidToken=%t", invalidToken), func(t *testing.T) {
				env := map[string]string{"CARAVAN_RPC_AUTH": "none"}
				want := caravanrpc.RefusalTypeUnsupported
				if invalidToken {
					env = map[string]string{"CARAVAN_RPC_SHARED_SECRET": "bad value"}
					want = caravanrpc.RefusalTokenInvalid
				}
				rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(env))
				w := *testfixture.BillingWagon
				w.Name = "Ledger" // BuildSpec still binds "Billing"
				if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, &w, &billingImpl{}); err != nil {
					t.Fatal(err)
				}
				m, err := rt.Mount(&w)
				if m != nil {
					_ = m.Close()
					t.Fatal("expected Mount to fail for mismatched descriptor")
				}
				var ref *caravanrpc.StartupRefusal
				if !errors.As(err, &ref) || ref.Code != want {
					t.Fatalf("Mount err = %v, want StartupRefusal(%s)", err, want)
				}
			})
		}
	})

	t.Run("served-nil-buildspec-refused-without-panic", func(t *testing.T) {
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		w := *testfixture.BillingWagon
		w.BuildSpec = nil
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, &w, &billingImpl{}); err != nil {
			t.Fatal(err)
		}
		m, err := rt.Mount(&w)
		if m != nil {
			_ = m.Close()
			t.Fatal("expected Mount to refuse nil BuildSpec")
		}
		var ref *caravanrpc.StartupRefusal
		if !errors.As(err, &ref) || ref.Code != caravanrpc.RefusalTypeUnsupported {
			t.Fatalf("Mount err = %v, want StartupRefusal(%s)", err, caravanrpc.RefusalTypeUnsupported)
		}
	})

	t.Run("split-callee-nil-client-factory-refused-before-main", func(t *testing.T) {
		var stderr strings.Builder
		exitCode, ran := -1, false
		rt := caravanrpc.NewRuntime(
			caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_PEER_BILLING": "http://127.0.0.1:1"}),
			caravanrpc.WithStderr(&stderr),
			caravanrpc.WithExitFunc(func(n int) { exitCode = n }),
		)
		w := *testfixture.BillingWagon
		w.NewDynamicClient = nil
		if err := rt.Register(&w); err != nil {
			t.Fatal(err)
		}
		err := rt.Run(func(*caravanrpc.MainContext) error { ran = true; return nil })
		var ref *caravanrpc.StartupRefusal
		if !errors.As(err, &ref) || ref.Code != caravanrpc.RefusalTypeUnsupported || ran || exitCode != 2 || stderr.String() != "caravan-rpc: refused: type-unsupported: Billing\n" {
			t.Fatalf("boot: err=%v, exit=%d, main=%t, stderr=%q", err, exitCode, ran, stderr.String())
		}
	})

	t.Run("served-nil-methods-map-refused", func(t *testing.T) {
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
		w := *testfixture.BillingWagon
		w.BuildSpec = func(testfixture.BillingProvider) wire.InterfaceSpec {
			return wire.InterfaceSpec{Name: "Billing", Version: "1.0.0", Methods: nil}
		}
		if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, &w, &billingImpl{}); err != nil {
			t.Fatal(err)
		}
		m, err := rt.Mount(&w)
		if m != nil {
			_ = m.Close()
			t.Fatal("expected Mount to refuse nil Methods map")
		}
		var ref *caravanrpc.StartupRefusal
		if !errors.As(err, &ref) || ref.Code != caravanrpc.RefusalTypeUnsupported {
			t.Fatalf("Mount err = %v, want StartupRefusal(%s)", err, caravanrpc.RefusalTypeUnsupported)
		}
	})

	t.Run("served-version-component-above-2-pow-53-minus-1", func(t *testing.T) {
		for _, v := range []string{"1.0.9007199254740991", "1.0.9007199254740992"} {
			t.Run(v, func(t *testing.T) {
				w := *testfixture.BillingWagon
				w.Version = v
				w.BuildSpec = func(impl testfixture.BillingProvider) wire.InterfaceSpec {
					spec := testfixture.BillingWagon.BuildSpec(impl)
					spec.Version = v
					return spec
				}
				rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}))
				if err := caravanrpc.ProvideOn[testfixture.BillingProvider](rt, &w, &billingImpl{}); err != nil {
					t.Fatal(err)
				}
				m, err := rt.Mount(&w)
				if m != nil {
					defer m.Close()
				}
				if v == "1.0.9007199254740992" {
					var ref *caravanrpc.StartupRefusal
					if !errors.As(err, &ref) || ref.Code != caravanrpc.RefusalTypeUnsupported || m != nil {
						t.Fatalf("expected type-unsupported before mounting, got m=%v err=%v", m, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, "/_caravan/rpc/Billing/ping", strings.NewReader(`{"args":{}}`))
				req.Header.Set(wire.HeaderWireVersion, wire.Version)
				req.Header.Set(wire.HeaderInterface, "Billing@1.0.0")
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				m.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("mounted descriptor unusable: %d %s", rec.Code, rec.Body.String())
				}
			})
		}
	})
}

func TestEmptyMethodsWagonServedAndMounted(t *testing.T) {
	check := func(h http.Handler) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/_caravan/rpc/Sample/ping", nil)
		req.Header.Set(wire.HeaderWireVersion, wire.Version)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), wire.CodeUnknownMethod) {
			t.Fatalf("want 404 %s for registered Sample with no methods, got %d %s", wire.CodeUnknownMethod, rec.Code, rec.Body.String())
		}
	}

	impl := struct{}{}
	h, err := caravanrpc.NewHTTPHandler[empty.SampleProvider](empty.SampleWagon, impl, caravanrpc.WithAuthNone())
	if err != nil {
		t.Fatal(err)
	}
	check(h)

	for _, path := range []string{"mount", "serve"} {
		t.Run(path, func(t *testing.T) {
			exitCode := -1
			rt := caravanrpc.NewRuntime(
				caravanrpc.WithSettings(map[string]string{"CARAVAN_RPC_AUTH": "none"}),
				caravanrpc.WithExitFunc(func(n int) { exitCode = n }),
			)
			if err := caravanrpc.ProvideOn[empty.SampleProvider](rt, empty.SampleWagon, impl); err != nil {
				t.Fatal(err)
			}
			if path == "mount" {
				m, err := rt.Mount(empty.SampleWagon)
				if err != nil {
					t.Fatal(err)
				}
				defer m.Close()
				check(m)
				return
			}
			bound := false
			err := rt.Serve(
				caravanrpc.WithWagons(empty.SampleWagon),
				caravanrpc.WithHost("127.0.0.1"),
				caravanrpc.WithPort(0),
				caravanrpc.WithBeforeReady(func(h *caravanrpc.ServingHandle) error {
					bound = true
					h.Drain()
					return nil
				}),
			)
			if err != nil || !bound || exitCode != -1 {
				t.Fatalf("serve: bound=%t exit=%d err=%v", bound, exitCode, err)
			}
		})
	}
}
