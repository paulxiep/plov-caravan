package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"github.com/paulxiep/caravan/rpc/go/generated"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture/conformance12"
)

type stubDesc struct {
	name string
}

func (s stubDesc) InterfaceName() string    { return s.name }
func (s stubDesc) InterfaceVersion() string { return "1.0.0" }
func (s stubDesc) InterfaceDigest() string  { return "sha256:stub-" + s.name }
func (s stubDesc) IsCallerOnly() bool       { return false }

var _ generated.DescriptorMeta = stubDesc{}

var outMu sync.Mutex

func emit(ev map[string]any) {
	outMu.Lock()
	defer outMu.Unlock()
	b, _ := json.Marshal(ev)
	fmt.Println(string(b))
}

type controlChans struct {
	releaseReady chan struct{}
	releaseHeld  chan struct{}
	mainCmd      chan string
	mainDone     chan struct{}
}

func startControlReader() *controlChans {
	cc := &controlChans{
		releaseReady: make(chan struct{}),
		releaseHeld:  make(chan struct{}),
		mainCmd:      make(chan string, 4),
		mainDone:     make(chan struct{}),
	}
	go func() {
		var readyOnce, heldOnce, doneOnce sync.Once
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch line {
			case "release-ready":
				readyOnce.Do(func() { close(cc.releaseReady) })
			case "release-held":
				heldOnce.Do(func() { close(cc.releaseHeld) })
			case "main-done":
				doneOnce.Do(func() { close(cc.mainDone) })
			case "main-return", "main-error", "main-panic":
				cc.mainCmd <- line
			}
		}
	}()
	return cc
}

type billingSvc struct{}

func (billingSvc) Charge(_ context.Context, in testfixture.ChargeInput) (testfixture.Receipt, error) {
	return testfixture.Receipt{Amount: in.Amount, Kind: testfixture.KindCard, Label: in.Currency, Rate: 1.0}, nil
}
func (billingSvc) Ping(context.Context) error { return nil }
func (billingSvc) Walk(_ context.Context, in testfixture.WalkInput) (testfixture.Node, error) {
	return in.Node, nil
}

type conformanceSvc struct {
	cc *controlChans
}

func (c conformanceSvc) AsyncEcho(ctx context.Context, in conformance12.AsyncEchoInput) (string, error) {
	if in.Text == "hold" {
		emit(map[string]any{"event": "held-entered"})
		select {
		case <-c.cc.releaseHeld:
			return "held-ok", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return in.Text, nil
}
func (conformanceSvc) EchoBytes(_ context.Context, in conformance12.EchoBytesInput) ([]byte, error) {
	return in.Data, nil
}
func (conformanceSvc) EchoCollections(_ context.Context, in conformance12.EchoCollectionsInput) (conformance12.EchoCollections, error) {
	return conformance12.EchoCollections{Items: in.Items, Counts: in.Counts, Mode: in.Mode, Record: in.Record}, nil
}
func (conformanceSvc) EchoOptional(_ context.Context, in conformance12.EchoOptionalInput) (conformance12.EchoOptional, error) {
	return conformance12.EchoOptional{Req: in.Req, Label: in.Label, Tag: in.Tag, Count: in.Count}, nil
}
func (conformanceSvc) EchoScalars(_ context.Context, in conformance12.EchoScalarsInput) (conformance12.EchoScalars, error) {
	return conformance12.EchoScalars{S: in.S, N: in.N, F: in.F, Flag: in.Flag, Maybe: in.Maybe}, nil
}
func (conformanceSvc) EchoTrace(_ context.Context, _ conformance12.EchoTraceInput) (conformance12.TraceReport, error) {
	return conformance12.TraceReport{}, nil
}
func (conformanceSvc) FailLogical(_ context.Context, in conformance12.FailLogicalInput) (string, error) {
	return "", &caravanrpc.RemoteError{Code: in.Code, Message: in.Message}
}
func (conformanceSvc) Ping(context.Context) error { return nil }

func main() {
	mode := flag.String("mode", "", "test mode")
	mainBehavior := flag.String("main-behavior", "wait-cmd", "main behavior for run-lifecycle")
	autoReady := flag.Bool("auto-ready", false, "do not block in before-ready")
	flag.Parse()

	cc := startControlReader()

	switch *mode {
	case "sequence-1":
		// sequence-client-environment-provide-serve:
		// 1. Register a valid Search caller descriptor so both Billing and Search are known, then Client() snapshots env.
		searchCaller := &generated.Caller[testfixture.Billing]{
			Name:             "Search",
			Version:          "1.0.0",
			Digest:           testfixture.BillingWagon.Digest,
			NewClient:        testfixture.BillingWagon.NewClient,
			NewDynamicClient: testfixture.BillingWagon.NewDynamicClient,
		}
		_ = caravanrpc.DefaultRuntime().Register(searchCaller)
		if _, err := caravanrpc.Client(testfixture.BillingWagon); err != nil {
			fmt.Fprintf(os.Stderr, "unexpected Client error: %v\n", err)
			os.Exit(1)
		}
		// 2. Mutate real OS environment after first Client().
		_ = os.Setenv("CARAVAN_RPC_AUTH", "none")
		_ = os.Setenv("CARAVAN_RPC_TOKEN_BILLING", "")
		_ = os.Setenv("CARAVAN_RPC_PEER_SEARCH", "")
		_ = os.Setenv("CARAVAN_RPC_SHARED_SECRET", "second")
		_ = os.Setenv("PORT", "9100")
		// 3. Late Provide(Billing).
		if err := caravanrpc.Provide[testfixture.BillingProvider](testfixture.BillingWagon, billingSvc{}); err != nil {
			fmt.Fprintf(os.Stderr, "unexpected Provide error: %v\n", err)
			os.Exit(1)
		}
		// 4. Serve using original snapshotted settings.
		err := caravanrpc.Serve(caravanrpc.WithBeforeReady(func(h *caravanrpc.ServingHandle) error {
			emit(map[string]any{"event": "listening", "address": h.Address(), "port": h.Port()})
			if !*autoReady {
				<-cc.releaseReady
			}
			return nil
		}))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Serve error: %v\n", err)
			os.Exit(1)
		}

	case "sequence-2":
		// sequence-late-colliding-wagon-refused-at-serve:
		_ = caravanrpc.DefaultRuntime().Register(stubDesc{name: "HTTPClient"})
		if _, err := caravanrpc.Client(testfixture.BillingWagon); err != nil {
			fmt.Fprintf(os.Stderr, "unexpected Client error: %v\n", err)
			os.Exit(1)
		}
		_ = caravanrpc.DefaultRuntime().Register(stubDesc{name: "HttpClient"})
		if err := caravanrpc.Serve(); err != nil {
			fmt.Fprintf(os.Stderr, "Serve returned error: %v\n", err)
			os.Exit(1)
		}

	case "env-check":
		if err := caravanrpc.Provide[testfixture.BillingProvider](testfixture.BillingWagon, billingSvc{}); err != nil {
			fmt.Fprintf(os.Stderr, "Provide error: %v\n", err)
			os.Exit(1)
		}
		err := caravanrpc.Serve(caravanrpc.WithBeforeReady(func(h *caravanrpc.ServingHandle) error {
			emit(map[string]any{"event": "listening", "address": h.Address(), "port": h.Port()})
			h.Drain()
			return nil
		}))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Serve error: %v\n", err)
			os.Exit(1)
		}

	case "serve-lifecycle":
		if err := caravanrpc.Provide[conformance12.ConformanceProvider](conformance12.ConformanceWagon, conformanceSvc{cc: cc}); err != nil {
			fmt.Fprintf(os.Stderr, "Provide error: %v\n", err)
			os.Exit(1)
		}
		err := caravanrpc.Serve(caravanrpc.WithBeforeReady(func(h *caravanrpc.ServingHandle) error {
			emit(map[string]any{"event": "listening", "address": h.Address(), "port": h.Port()})
			if !*autoReady {
				<-cc.releaseReady
			}
			emit(map[string]any{"event": "ready"})
			return nil
		}))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Serve error: %v\n", err)
			os.Exit(1)
		}

	case "run-lifecycle":
		if err := caravanrpc.Provide[conformance12.ConformanceProvider](conformance12.ConformanceWagon, conformanceSvc{cc: cc}); err != nil {
			fmt.Fprintf(os.Stderr, "Provide error: %v\n", err)
			os.Exit(1)
		}
		err := caravanrpc.Run(func(ctx *caravanrpc.MainContext) error {
			switch *mainBehavior {
			case "wait-for-main":
				ctx.WaitForMain()
				emit(map[string]any{"event": "main-entered"})
				<-ctx.Done()
				emit(map[string]any{"event": "main-got-done"})
				<-cc.mainDone
				emit(map[string]any{"event": "main-exiting"})
				return nil
			case "wait-for-main-after-cancel":
				// Register OnCancel before blocking; even with a 40ms delay inside the
				// cancellation callback, Run deterministically waits for OnCancel and
				// then for main to finish cleanup before exiting 0.
				ctx.OnCancel(func() {
					time.Sleep(40 * time.Millisecond)
					ctx.WaitForMain()
				})
				emit(map[string]any{"event": "main-entered"})
				<-ctx.Done()
				emit(map[string]any{"event": "main-got-done"})
				<-cc.mainDone
				emit(map[string]any{"event": "main-exiting"})
				return nil
			case "slow-on-cancel":
				ctx.OnCancel(func() {
					emit(map[string]any{"event": "on-cancel-entered"})
					time.Sleep(5 * time.Second)
					ctx.WaitForMain()
				})
				emit(map[string]any{"event": "main-entered"})
				<-ctx.Done()
				<-cc.mainDone
				return nil
			case "oncancel-early-error", "oncancel-late-error", "oncancel-early-panic", "oncancel-late-panic", "oncancel-late-ok":
				optedIn := make(chan struct{})
				ctx.OnCancel(func() {
					if strings.HasPrefix(*mainBehavior, "oncancel-late-") {
						time.Sleep(80 * time.Millisecond)
					}
					ctx.WaitForMain()
					fmt.Fprintln(os.Stderr, "opted-in")
					close(optedIn)
				})
				emit(map[string]any{"event": "main-entered"})
				<-ctx.Done()
				if strings.HasPrefix(*mainBehavior, "oncancel-early-") {
					<-optedIn
				}
				if strings.HasSuffix(*mainBehavior, "-panic") {
					panic("cleanup-boom")
				}
				if strings.HasSuffix(*mainBehavior, "-ok") {
					return nil
				}
				return errors.New("cleanup-boom")
			case "oncancel-hook-panic":
				ctx.OnCancel(func() {
					panic("hook-boom")
				})
				ctx.OnCancel(func() {
					time.Sleep(40 * time.Millisecond)
					ctx.WaitForMain()
					fmt.Fprintln(os.Stderr, "opted-in")
				})
				emit(map[string]any{"event": "main-entered"})
				<-ctx.Done()
				return nil
			case "no-wait-for-main":
				emit(map[string]any{"event": "main-entered"})
				select {}
			default:
				emit(map[string]any{"event": "main-entered"})
				cmd := <-cc.mainCmd
				switch cmd {
				case "main-return":
					return nil
				case "main-error":
					return errors.New("main-boom")
				case "main-panic":
					panic("main-panic-boom")
				}
				return nil
			}
		}, caravanrpc.WithRunBeforeReady(func(h *caravanrpc.ServingHandle) error {
			emit(map[string]any{"event": "listening", "address": h.Address(), "port": h.Port()})
			if !*autoReady {
				<-cc.releaseReady
			}
			emit(map[string]any{"event": "ready"})
			return nil
		}))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Run error: %v\n", err)
			os.Exit(1)
		}

	case "run-no-role-error":
		sentinel := errors.New("no-role-sentinel-error")
		err := caravanrpc.Run(func(*caravanrpc.MainContext) error {
			return sentinel
		})
		if err != sentinel {
			fmt.Fprintf(os.Stderr, "expected exact sentinel error, got %v\n", err)
			os.Exit(1)
		}
		emit(map[string]any{"event": "returned-error", "msg": err.Error()})

	case "run-no-role-panic":
		var recovered any
		func() {
			defer func() {
				recovered = recover()
			}()
			_ = caravanrpc.Run(func(*caravanrpc.MainContext) error {
				panic("no-role-panic-value")
			})
		}()
		if recovered != "no-role-panic-value" {
			fmt.Fprintf(os.Stderr, "expected recovered panic, got %v\n", recovered)
			os.Exit(1)
		}
		emit(map[string]any{"event": "recovered-panic", "val": recovered})

	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		os.Exit(1)
	}
}
