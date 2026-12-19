package caravanrpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
)

// ServingHandle is passed to BeforeReady hooks once a standalone listener has
// bound its socket and before it becomes ready (wire/startup-v2.md §9.1).
type ServingHandle struct {
	listener *standaloneListener
}

// Address returns "<configuredHost>:<boundPort>", preserving the configured
// host (for example "0.0.0.0:54321" or "[::1]:54321").
func (h *ServingHandle) Address() string {
	return fmt.Sprintf("%s:%d", h.listener.configuredHost, h.listener.boundPort)
}

// Port returns the actual TCP port bound by the listener.
func (h *ServingHandle) Port() int {
	return h.listener.boundPort
}

// Draining reports whether the listener has begun draining.
func (h *ServingHandle) Draining() bool {
	return h.listener.Draining()
}

// Drain begins draining the listener: /_caravan/health and new RPC requests
// answer 503 unavailable while in-flight calls complete, then the listener closes.
func (h *ServingHandle) Drain() {
	h.listener.Drain()
}

// ServeOption configures standalone serving via Serve or Runtime.Serve.
type ServeOption func(*serveOptions)

type serveOptions struct {
	wagons       []Servable
	port         *int
	host         *string
	maxBodyBytes *int64
	beforeReady  func(*ServingHandle) error
	testWrap     func(http.Handler) http.Handler
}

// WithWagons selects the Servable descriptors to serve in code.
func WithWagons(wagons ...Servable) ServeOption {
	return func(o *serveOptions) {
		o.wagons = append(o.wagons, wagons...)
	}
}

// WithPort overrides the listen port (0..65535; 0 picks an ephemeral port).
func WithPort(port int) ServeOption {
	return func(o *serveOptions) {
		p := port
		o.port = &p
	}
}

// WithHost overrides the listen host. Bare IPv6 literals are bracketed automatically.
func WithHost(host string) ServeOption {
	return func(o *serveOptions) {
		h := host
		o.host = &h
	}
}

// WithServeMaxBodyBytes overrides the maximum request body size in bytes (> 0).
func WithServeMaxBodyBytes(n int64) ServeOption {
	return func(o *serveOptions) {
		v := n
		o.maxBodyBytes = &v
	}
}

// WithBeforeReady installs a hook called after binding and before ready.
func WithBeforeReady(fn func(*ServingHandle) error) ServeOption {
	return func(o *serveOptions) {
		o.beforeReady = fn
	}
}

type standaloneListener struct {
	configuredHost string
	boundPort      int
	wireServer     *wire.Server
	httpServer     *http.Server
	release        func()

	mu              sync.Mutex
	draining        bool
	held            int
	stoppingCh      chan struct{}
	stoppingClosed  bool
	readyToShutdown chan struct{}
	shutdownOnce    sync.Once
	serveDone       chan struct{}
	closedCh        chan struct{}
}

func openStandaloneListener(rt *Runtime, plan *servingPlan, testWrap func(http.Handler) http.Handler) (*standaloneListener, error) {
	if plan.snapshot.Bind == nil {
		return nil, errors.New("caravanrpc: no bind address resolved for standalone listener")
	}
	bind := plan.snapshot.Bind
	dialHost := unbracketHost(bind.Host)
	ln, err := net.Listen("tcp", net.JoinHostPort(dialHost, strconv.Itoa(bind.Port)))
	if err != nil {
		return nil, err
	}

	boundPort := bind.Port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		boundPort = tcpAddr.Port
	}

	// Start in "starting" state (503 unavailable) until becomeReady flips it.
	plan.server.SetReady(false)
	plan.server.SetDraining(false)

	l := &standaloneListener{
		configuredHost:  bind.Host,
		boundPort:       boundPort,
		wireServer:      plan.server,
		release:         plan.own(),
		stoppingCh:      make(chan struct{}),
		readyToShutdown: make(chan struct{}),
		serveDone:       make(chan struct{}),
		closedCh:        make(chan struct{}),
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		holds := !l.draining
		if holds {
			l.held++
		}
		l.mu.Unlock()
		if holds {
			defer func() {
				l.mu.Lock()
				l.held--
				shouldSignal := l.draining && l.held == 0
				l.mu.Unlock()
				if shouldSignal {
					l.signalReadyToShutdown()
				}
			}()
		}
		req, ok := normalizeWireRequest(w, r)
		if !ok {
			return
		}
		l.wireServer.ServeHTTP(w, req)
	})

	var rootHandler http.Handler = handler
	if testWrap != nil {
		rootHandler = testWrap(handler)
	}

	l.httpServer = &http.Server{
		Handler:           rootHandler,
		ReadHeaderTimeout: 60 * time.Second,
		ErrorLog:          rt.errorLog,
	}

	go func() {
		defer close(l.serveDone)
		_ = l.httpServer.Serve(ln)
	}()

	// Dedicated lifecycle goroutine performs HTTP server shutdown so ServeHTTP
	// never deadlocks calling Shutdown synchronously.
	go func() {
		defer close(l.closedCh)
		<-l.readyToShutdown
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := l.httpServer.Shutdown(ctx); err != nil {
			_ = l.httpServer.Close()
		}
		<-l.serveDone
		if l.release != nil {
			l.release()
		}
	}()

	return l, nil
}

func (l *standaloneListener) signalReadyToShutdown() {
	l.shutdownOnce.Do(func() {
		close(l.readyToShutdown)
	})
}

func (l *standaloneListener) Draining() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.draining
}

func (l *standaloneListener) setReady() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.draining {
		l.wireServer.SetReady(true)
	}
}

func (l *standaloneListener) Drain() {
	l.mu.Lock()
	if l.draining {
		l.mu.Unlock()
		return
	}
	l.draining = true
	l.wireServer.SetDraining(true)
	l.httpServer.SetKeepAlivesEnabled(false)
	if !l.stoppingClosed {
		l.stoppingClosed = true
		close(l.stoppingCh)
	}
	shouldSignal := l.held == 0
	l.mu.Unlock()

	if shouldSignal {
		l.signalReadyToShutdown()
	}
}

func becomeReady(l *standaloneListener, beforeReady func(*ServingHandle) error) (bool, error) {
	if l.Draining() {
		return false, nil
	}
	if beforeReady != nil {
		handle := &ServingHandle{listener: l}
		errCh := make(chan error, 1)
		go func() {
			errCh <- beforeReady(handle)
		}()
		select {
		case err := <-errCh:
			if err != nil {
				if l.Draining() {
					return false, nil
				}
				l.Drain()
				<-l.closedCh
				return false, err
			}
		case <-l.stoppingCh:
			return false, nil
		}
	}
	l.setReady()
	return !l.Draining(), nil
}

func signalNumber(sig os.Signal) int {
	switch sig {
	case syscall.SIGINT:
		return 2
	case syscall.SIGTERM:
		return 15
	default:
		if s, ok := sig.(syscall.Signal); ok {
			return int(s)
		}
		return 0
	}
}

func installStopSignals(onFirst func(), onSecond func(signum int)) func() {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	done := make(chan struct{})
	var stopOnce sync.Once

	go func() {
		delivered := 0
		for {
			select {
			case <-done:
				return
			case sig := <-ch:
				delivered++
				if delivered == 1 {
					if onFirst != nil {
						onFirst()
					}
				} else {
					if onSecond != nil {
						onSecond(signalNumber(sig))
					}
					return
				}
			}
		}
	}()

	return func() {
		stopOnce.Do(func() {
			signal.Stop(ch)
			close(done)
		})
	}
}

func refusalExit(rt *Runtime, refusal *StartupRefusal) error {
	_, _ = fmt.Fprintln(rt.stderr, refusal.Line)
	rt.exitFunc(2)
	return refusal
}

// Serve runs a standalone Caravan Wire 2 HTTP server on DefaultRuntime.
func Serve(opts ...ServeOption) error {
	return DefaultRuntime().Serve(opts...)
}

// Serve runs a standalone Caravan Wire 2 HTTP server on rt until drained by a
// stop signal or ServingHandle.Drain. On start-up refusal it writes the single
// refusal line to stderr and invokes exitFunc(2) before opening any socket.
func (rt *Runtime) Serve(opts ...ServeOption) error {
	if rt == nil {
		return errors.New("caravanrpc: runtime must not be nil")
	}
	var cfg serveOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.port != nil && (*cfg.port < 0 || *cfg.port > 65535) {
		return errors.New("caravanrpc: serve port must be in 0..65535")
	}
	var explicitHost *string
	if cfg.host != nil {
		bracketed := bracketHost(*cfg.host)
		if _, _, ok := parseBindAddress(bracketed + ":1"); !ok {
			return errors.New("caravanrpc: serve host must be a valid hostname or IP address")
		}
		explicitHost = &bracketed
	}
	if cfg.maxBodyBytes != nil && *cfg.maxBodyBytes <= 0 {
		return errors.New("caravanrpc: serve maxBodyBytes must be positive")
	}

	explicitServe := &ExplicitServe{
		Port:         cfg.port,
		Host:         explicitHost,
		MaxBodyBytes: cfg.maxBodyBytes,
	}
	plan, err := prepareServing(rt, "serve", cfg.wagons, explicitServe)
	if err != nil {
		var refusal *StartupRefusal
		if errors.As(err, &refusal) {
			return refusalExit(rt, refusal)
		}
		return err
	}

	var (
		mu       sync.Mutex
		listener *standaloneListener
		signaled bool
	)
	removeSignals := installStopSignals(
		func() {
			mu.Lock()
			signaled = true
			l := listener
			mu.Unlock()
			if l != nil {
				l.Drain()
			}
		},
		func(signum int) {
			rt.exitFunc(128 + signum)
		},
	)
	defer removeSignals()

	l, err := openStandaloneListener(rt, plan, cfg.testWrap)
	if err != nil {
		return err
	}
	mu.Lock()
	listener = l
	alreadySignaled := signaled
	mu.Unlock()
	if alreadySignaled {
		l.Drain()
	}

	if _, err := becomeReady(l, cfg.beforeReady); err != nil {
		return err
	}
	<-l.closedCh
	return nil
}
