package caravanrpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
)

var errStopSignal = errors.New("caravan-rpc: stop signal")

// MainContext is passed to main under Run / Runtime.Run.
// Under main+serve:, its Context is cancelled on the first stop signal. To make
// Run wait for main to finish after the server drains, call WaitForMain before
// blocking, or register a synchronous cancellation hook with OnCancel that calls
// WaitForMain.
type MainContext struct {
	context.Context
	wait atomic.Bool

	mu        sync.Mutex
	cancelled bool
	onCancel  []func()
}

// WaitForMain instructs Run to wait for main to return after the standalone
// server finishes draining following a stop signal.
func (m *MainContext) WaitForMain() {
	if m != nil {
		m.wait.Store(true)
	}
}

// OnCancel registers fn to run synchronously when the first stop signal cancels
// MainContext, before Run decides whether to exit after draining. Calling
// WaitForMain inside fn deterministically holds process exit until main returns,
// regardless of goroutine scheduling delays. If MainContext is already cancelled,
// fn runs immediately on the caller's goroutine. Under no role, MainContext is
// never cancelled by stop signals and OnCancel is a no-op.
func (m *MainContext) OnCancel(fn func()) {
	if m == nil || fn == nil {
		return
	}
	m.mu.Lock()
	if m.cancelled {
		m.mu.Unlock()
		fn()
		return
	}
	m.onCancel = append(m.onCancel, fn)
	m.mu.Unlock()
}

func (m *MainContext) triggerCancel(cancel context.CancelCauseFunc, cause error, stderr io.Writer, stopFailed *atomic.Bool) {
	m.mu.Lock()
	if m.cancelled {
		m.mu.Unlock()
		return
	}
	m.cancelled = true
	hooks := m.onCancel
	m.onCancel = nil
	m.mu.Unlock()

	cancel(cause)
	for _, fn := range hooks {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					if stderr != nil {
						_, _ = fmt.Fprintf(stderr, "caravan-rpc: main OnCancel panicked: %v\n", rec)
					}
					if stopFailed != nil {
						stopFailed.Store(true)
					}
				}
			}()
			fn()
		}()
	}
}

// RunOption configures Run or Runtime.Run.
type RunOption func(*runOptions)

type runOptions struct {
	beforeReady func(*ServingHandle) error
}

// WithRunBeforeReady installs a hook called after binding and before ready.
func WithRunBeforeReady(fn func(*ServingHandle) error) RunOption {
	return func(o *runOptions) {
		o.beforeReady = fn
	}
}

// Run executes the process role defined by CARAVAN_RPC_ROLE on DefaultRuntime.
func Run(main func(*MainContext) error, opts ...RunOption) error {
	return DefaultRuntime().Run(main, opts...)
}

// Run executes the process role defined by CARAVAN_RPC_ROLE on rt per
// wire/startup-v2.md §5 and §9.
func (rt *Runtime) Run(main func(*MainContext) error, opts ...RunOption) error {
	if rt == nil {
		return errors.New("caravanrpc: runtime must not be nil")
	}
	if main == nil {
		return errors.New("caravanrpc: main function must not be nil")
	}
	var cfg runOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	plan, err := prepareServing(rt, "role", nil, nil)
	if err != nil {
		var refusal *StartupRefusal
		if errors.As(err, &refusal) {
			return refusalExit(rt, refusal)
		}
		return err
	}

	// No role: no signal handlers, no socket, no exitFunc, no panic recovery.
	if len(plan.snapshot.Served) == 0 {
		return main(&MainContext{Context: context.Background()})
	}

	stopCtx, cancelStop := context.WithCancelCause(context.Background())
	defer cancelStop(nil)

	mc := &MainContext{Context: stopCtx}
	var (
		mu              sync.Mutex
		listener        *standaloneListener
		signalStopped   atomic.Bool
		stopFailed      atomic.Bool
		stoppedCh       = make(chan struct{})
		stoppedOnce     sync.Once
		cancelHooksDone = make(chan struct{})
		cancelOnce      sync.Once
	)

	removeSignals := installStopSignals(
		func() {
			signalStopped.Store(true)
			mu.Lock()
			l := listener
			mu.Unlock()
			if l != nil {
				l.Drain()
			}
			// Run OnCancel hooks off the signal-reader goroutine so a second
			// delivered stop signal still exits 130/143 immediately.
			go cancelOnce.Do(func() {
				defer close(cancelHooksDone)
				mc.triggerCancel(cancelStop, errStopSignal, rt.stderr, &stopFailed)
				stoppedOnce.Do(func() {
					close(stoppedCh)
				})
			})
		},
		func(signum int) {
			rt.exitFunc(128 + signum)
		},
	)
	defer removeSignals()

	l, err := openStandaloneListener(rt, plan, nil)
	if err != nil {
		return err
	}
	mu.Lock()
	listener = l
	alreadyStopped := signalStopped.Load()
	mu.Unlock()
	if alreadyStopped {
		l.Drain()
	}

	ready, err := becomeReady(l, cfg.beforeReady)
	if err != nil {
		return err
	}

	exitCode := 0
	if ready && plan.snapshot.Role.Kind == "main+serve" {
		exitCode = runMainBesideListener(rt, main, mc, l, &signalStopped, &stopFailed, stoppedCh, cancelHooksDone)
	} else {
		<-l.closedCh
	}

	_ = os.Stdout.Sync()
	_ = os.Stderr.Sync()
	rt.exitFunc(exitCode)
	return nil
}

func runMainBesideListener(
	rt *Runtime,
	main func(*MainContext) error,
	mc *MainContext,
	l *standaloneListener,
	signalStopped *atomic.Bool,
	stopFailed *atomic.Bool,
	stoppedCh <-chan struct{},
	cancelHooksDone <-chan struct{},
) int {
	mainDone := make(chan struct{})
	// Cancellation may wake main before an OnCancel hook calls WaitForMain.
	// Record the outcome now and apply the final wait decision after all hooks.
	var failedBeforeStop atomic.Bool
	recordFailure := func() {
		if signalStopped.Load() {
			stopFailed.Store(true)
		} else {
			failedBeforeStop.Store(true)
		}
	}

	go func() {
		defer close(mainDone)
		defer func() {
			if rec := recover(); rec != nil {
				_, _ = fmt.Fprintf(rt.stderr, "caravan-rpc: main panicked: %v\n", rec)
				recordFailure()
			}
		}()
		if err := main(mc); err != nil {
			if signalStopped.Load() && (errors.Is(err, context.Canceled) || errors.Is(err, errStopSignal)) {
				return
			}
			_, _ = fmt.Fprintf(rt.stderr, "caravan-rpc: main failed: %v\n", err)
			recordFailure()
		}
	}()

	select {
	case <-mainDone:
	case <-stoppedCh:
	}

	l.Drain()
	<-l.closedCh

	if signalStopped.Load() {
		<-cancelHooksDone
	}
	if mc.wait.Load() {
		<-mainDone
		if stopFailed.Load() {
			return 1
		}
	}

	if failedBeforeStop.Load() {
		return 1
	}
	return 0
}
