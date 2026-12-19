package caravanrpc_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
	"github.com/paulxiep/caravan/rpc/go/internal/testfixture/conformance12"
)

type earlyBodyCounters struct {
	preRefusalReads atomic.Int64
	preRefusalBytes atomic.Int64
	postFlushReads  atomic.Int64
	postFlushBytes  atomic.Int64
	responseFlushed atomic.Bool
}

type trackingResponseWriter struct {
	http.ResponseWriter
	counters *earlyBodyCounters
}

func (w *trackingResponseWriter) WriteHeader(code int) {
	w.counters.responseFlushed.Store(true)
	w.ResponseWriter.WriteHeader(code)
}

func (w *trackingResponseWriter) Write(p []byte) (int, error) {
	w.counters.responseFlushed.Store(true)
	return w.ResponseWriter.Write(p)
}

func (w *trackingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

type trackingReadCloser struct {
	io.ReadCloser
	counters *earlyBodyCounters
}

func (r *trackingReadCloser) Read(p []byte) (int, error) {
	flushed := r.counters.responseFlushed.Load()
	n, err := r.ReadCloser.Read(p)
	if flushed {
		r.counters.postFlushReads.Add(1)
		r.counters.postFlushBytes.Add(int64(n))
	} else {
		r.counters.preRefusalReads.Add(1)
		r.counters.preRefusalBytes.Add(int64(n))
	}
	return n, err
}

type earlyTarget interface {
	http.Handler
	SetReady(bool)
	SetDraining(bool)
}

type mountedEarlyTarget struct {
	mounted *caravanrpc.Mounted
	handler http.Handler
}

func (m *mountedEarlyTarget) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.handler.ServeHTTP(w, r)
}
func (m *mountedEarlyTarget) SetReady(v bool)    { m.mounted.SetReady(v) }
func (m *mountedEarlyTarget) SetDraining(v bool) { m.mounted.SetDraining(v) }

type standaloneHoldImpl struct {
	conformanceNoopImpl
	heldEntered chan struct{}
	releaseHeld chan struct{}
}

func (s *standaloneHoldImpl) AsyncEcho(_ context.Context, args conformance12.AsyncEchoInput) (string, error) {
	if args.Text == "hold-drain" {
		select {
		case s.heldEntered <- struct{}{}:
		default:
		}
		<-s.releaseHeld
	}
	return args.Text, nil
}

type standaloneEarlyTarget struct {
	addr        string
	handle      *caravanrpc.ServingHandle
	impl        *standaloneHoldImpl
	releaseHold func()
}

func (s *standaloneEarlyTarget) ServeHTTP(http.ResponseWriter, *http.Request) {}
func (s *standaloneEarlyTarget) SetReady(bool)                                {}
func (s *standaloneEarlyTarget) SetDraining(v bool) {
	if !v {
		return
	}
	// Start a held RPC so the real standalone listener stays open in draining state.
	go func() {
		req, err := http.NewRequest(http.MethodPost, "http://"+s.addr+"/_caravan/rpc/Conformance/async_echo", strings.NewReader(`{"args":{"text":"hold-drain"}}`))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(wire.HeaderWireVersion, wire.Version)
		req.Header.Set(wire.HeaderInterface, "Conformance@1.2.0")
		req.Header.Set("Authorization", "Bearer valid-secret")
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	<-s.impl.heldEntered
	s.handle.Drain()
}

type instrumentedServer struct {
	addr        string
	target      earlyTarget
	counters    *earlyBodyCounters
	handlerDone chan struct{}
}

func newInstrumentedTargetServer(t *testing.T, mode string, maxBody int64) *instrumentedServer {
	return newInstrumentedTargetServerWithState(t, mode, maxBody, false)
}

func newInstrumentedTargetServerWithState(t *testing.T, mode string, maxBody int64, startNotReady bool) *instrumentedServer {
	t.Helper()
	counters := &earlyBodyCounters{}
	doneCh := make(chan struct{})
	var closeOnce sync.Once
	wrap := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/async_echo") || r.URL.Path == "/_caravan/health" {
				next.ServeHTTP(w, r)
				return
			}
			defer closeOnce.Do(func() { close(doneCh) })
			tw := &trackingResponseWriter{ResponseWriter: w, counters: counters}
			if r.Body != nil {
				r.Body = &trackingReadCloser{ReadCloser: r.Body, counters: counters}
			}
			next.ServeHTTP(tw, r)
		})
	}

	switch mode {
	case "standalone":
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_SHARED_SECRET":  "valid-secret",
			"CARAVAN_RPC_MAX_BODY_BYTES": strconv.FormatInt(maxBody, 10),
		}))
		impl := &standaloneHoldImpl{
			heldEntered: make(chan struct{}, 1),
			releaseHeld: make(chan struct{}),
		}
		if err := caravanrpc.ProvideOn[conformance12.ConformanceProvider](rt, conformance12.ConformanceWagon, impl); err != nil {
			t.Fatalf("ProvideOn: %v", err)
		}
		handleCh := make(chan *caravanrpc.ServingHandle, 1)
		releaseReady := make(chan struct{})
		readyDone := make(chan struct{})
		serveErrCh := make(chan error, 1)
		go func() {
			serveErrCh <- rt.Serve(
				caravanrpc.WithWagons(conformance12.ConformanceWagon),
				caravanrpc.WithHost("127.0.0.1"),
				caravanrpc.WithPort(0),
				caravanrpc.WithServeMaxBodyBytes(maxBody),
				caravanrpc.WithTestHandlerWrapper(wrap),
				caravanrpc.WithBeforeReady(func(h *caravanrpc.ServingHandle) error {
					handleCh <- h
					if startNotReady {
						<-releaseReady
					}
					close(readyDone)
					return nil
				}),
			)
		}()
		var handle *caravanrpc.ServingHandle
		select {
		case handle = <-handleCh:
		case err := <-serveErrCh:
			t.Fatalf("Serve failed before listening: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for standalone Serve to bind")
		}
		if !startNotReady {
			<-readyDone
			probeClient := &http.Client{
				Timeout:   500 * time.Millisecond,
				Transport: &http.Transport{DisableKeepAlives: true},
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				resp, err := probeClient.Get("http://" + handle.Address() + "/_caravan/health")
				if err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for standalone Serve to become ready")
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		var relOnce sync.Once
		releaseAll := func() {
			relOnce.Do(func() {
				close(impl.releaseHeld)
				if startNotReady {
					close(releaseReady)
				}
			})
		}
		t.Cleanup(func() {
			handle.Drain()
			releaseAll()
			select {
			case err := <-serveErrCh:
				if err != nil {
					t.Errorf("Serve cleanup error: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Errorf("Serve did not shut down cleanly")
			}
		})
		return &instrumentedServer{
			addr:        handle.Address(),
			target:      &standaloneEarlyTarget{addr: handle.Address(), handle: handle, impl: impl, releaseHold: releaseAll},
			counters:    counters,
			handlerDone: doneCh,
		}
	case "mount":
		rt := caravanrpc.NewRuntime(caravanrpc.WithSettings(map[string]string{
			"CARAVAN_RPC_SHARED_SECRET":  "valid-secret",
			"CARAVAN_RPC_MAX_BODY_BYTES": strconv.FormatInt(maxBody, 10),
		}))
		if err := caravanrpc.ProvideOn[conformance12.ConformanceProvider](rt, conformance12.ConformanceWagon, &conformanceNoopImpl{}); err != nil {
			t.Fatalf("ProvideOn: %v", err)
		}
		m, err := rt.Mount(conformance12.ConformanceWagon)
		if err != nil {
			t.Fatalf("Mount: %v", err)
		}
		if startNotReady {
			m.SetReady(false)
		}
		t.Cleanup(func() { _ = m.Close() })
		host := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/app/hello" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("hello-host"))
				return
			}
			http.NotFound(w, r)
		})
		target := &mountedEarlyTarget{mounted: m, handler: m.Wrap(host)}
		ts := httptest.NewServer(wrap(target))
		t.Cleanup(ts.Close)
		return &instrumentedServer{
			addr:        ts.Listener.Addr().String(),
			target:      target,
			counters:    counters,
			handlerDone: doneCh,
		}
	default:
		t.Fatalf("unknown target mode %q", mode)
		return nil
	}
}

func readRawHTTPResponse(t *testing.T, conn net.Conn, deadline time.Duration) (*http.Response, []byte) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(deadline)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("http.ReadResponse: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, body
}

func TestEarlyRefusalSteps1To6StandaloneAndMount(t *testing.T) {
	targetModes := []string{"standalone", "mount"}
	connModes := []struct {
		name   string
		header string
	}{
		{"keep-alive", ""},
		{"close", "Connection: close\r\n"},
	}

	type refusalCase struct {
		name       string
		setup      func(earlyTarget)
		method     string
		path       string
		wireVer    string
		authHdrs   []string
		ifaceHdr   string // empty omits header (bare)
		contentLen int
		wantStatus int
		wantCode   string
	}

	cases := []refusalCase{
		{
			name:       "step1-unsupported-version",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "99",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusBadRequest,
			wantCode:   wire.CodeUnsupportedVersion,
		},
		{
			name:       "step2-missing-auth",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   nil,
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusUnauthorized,
			wantCode:   wire.CodeUnauthenticated,
		},
		{
			name:       "step2-wrong-auth",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer wrong-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusUnauthorized,
			wantCode:   wire.CodeUnauthenticated,
		},
		{
			name:       "step2-repeated-auth-both-valid",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret", "Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusUnauthorized,
			wantCode:   wire.CodeUnauthenticated,
		},
		{
			name:       "step2-repeated-auth-valid-then-wrong",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret", "Bearer wrong-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusUnauthorized,
			wantCode:   wire.CodeUnauthenticated,
		},
		{
			name:       "step3-unavailable-starting",
			setup:      func(et earlyTarget) { et.SetReady(false) },
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   wire.CodeUnavailable,
		},
		{
			name:       "step3-unavailable-draining",
			setup:      func(et earlyTarget) { et.SetDraining(true) },
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   wire.CodeUnavailable,
		},
		{
			name:       "step4-unknown-interface",
			method:     "POST",
			path:       "/_caravan/rpc/Other/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Other@1.0.0",
			contentLen: 11,
			wantStatus: http.StatusNotFound,
			wantCode:   wire.CodeUnknownInterface,
		},
		{
			name:       "step4-method-not-allowed",
			method:     "GET",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusMethodNotAllowed,
			wantCode:   wire.CodeBadRequest,
		},
		{
			name:       "step4-unknown-method",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/missing",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.2.0",
			contentLen: 11,
			wantStatus: http.StatusNotFound,
			wantCode:   wire.CodeUnknownMethod,
		},
		{
			name:       "step5-interface-mismatch-1.3.0",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.3.0",
			contentLen: 11,
			wantStatus: http.StatusBadRequest,
			wantCode:   wire.CodeInterfaceMismatch,
		},
		{
			name:       "step5-interface-mismatch-2.0.0",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@2.0.0",
			contentLen: 11,
			wantStatus: http.StatusBadRequest,
			wantCode:   wire.CodeInterfaceMismatch,
		},
		{
			name:       "step5-interface-mismatch-bare",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "",
			contentLen: 11,
			wantStatus: http.StatusBadRequest,
			wantCode:   wire.CodeInterfaceMismatch,
		},
		{
			name:       "step6-known-length-payload-too-large",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			authHdrs:   []string{"Bearer valid-secret"},
			ifaceHdr:   "Conformance@1.1.0",
			contentLen: 2048,
			wantStatus: http.StatusRequestEntityTooLarge,
			wantCode:   wire.CodePayloadTooLarge,
		},
	}

	for _, tm := range targetModes {
		for _, cm := range connModes {
			for _, tc := range cases {
				t.Run(tm+"/"+cm.name+"/"+tc.name, func(t *testing.T) {
					srv := newInstrumentedTargetServerWithState(t, tm, 1024, tc.name == "step3-unavailable-starting")
					if tc.setup != nil {
						tc.setup(srv.target)
					}

					conn, err := net.DialTimeout("tcp", srv.addr, 2*time.Second)
					if err != nil {
						t.Fatalf("dial: %v", err)
					}
					defer conn.Close()

					var req strings.Builder
					fmt.Fprintf(&req, "%s %s HTTP/1.1\r\nHost: localhost\r\n", tc.method, tc.path)
					req.WriteString(cm.header)
					fmt.Fprintf(&req, "X-Caravan-Rpc-Version: %s\r\n", tc.wireVer)
					for _, a := range tc.authHdrs {
						fmt.Fprintf(&req, "Authorization: %s\r\n", a)
					}
					if tc.ifaceHdr != "" {
						fmt.Fprintf(&req, "X-Caravan-Rpc-Interface: %s\r\n", tc.ifaceHdr)
					}
					req.WriteString("Content-Type: application/json\r\n")
					fmt.Fprintf(&req, "Content-Length: %d\r\n\r\n", tc.contentLen)

					start := time.Now()
					if _, err := io.WriteString(conn, req.String()); err != nil {
						t.Fatalf("write headers: %v", err)
					}

					resp, body := readRawHTTPResponse(t, conn, 500*time.Millisecond)
					if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
						t.Fatalf("refusal took %v, want < 500ms", elapsed)
					}
					if resp.StatusCode != tc.wantStatus {
						t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, tc.wantStatus, string(body))
					}
					code, _, _, err := wire.ValidateErrorEnvelope(body)
					if err != nil {
						t.Fatalf("ValidateErrorEnvelope: %v (body=%s)", err, string(body))
					}
					if code != tc.wantCode {
						t.Fatalf("code = %q, want %q", code, tc.wantCode)
					}
					if reads := srv.counters.preRefusalReads.Load(); reads != 0 {
						t.Fatalf("preRefusalReads = %d, want 0", reads)
					}
					if b := srv.counters.preRefusalBytes.Load(); b != 0 {
						t.Fatalf("preRefusalBytes = %d, want 0", b)
					}
				})
			}

			// Expect: 100-continue on early refusal: no 100 Continue, 0 pre-refusal reads, 0 post-flush reads.
			t.Run(tm+"/"+cm.name+"/expect-100-continue-no-100-no-post-flush-reads", func(t *testing.T) {
				srv := newInstrumentedTargetServer(t, tm, 1024)
				conn, err := net.DialTimeout("tcp", srv.addr, 2*time.Second)
				if err != nil {
					t.Fatalf("dial: %v", err)
				}
				defer conn.Close()

				req := fmt.Sprintf(
					"POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: localhost\r\n%sX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer wrong-secret\r\nX-Caravan-Rpc-Interface: Conformance@1.2.0\r\nExpect: 100-continue\r\nContent-Type: application/json\r\nContent-Length: 1024\r\n\r\n",
					cm.header,
				)
				if _, err := io.WriteString(conn, req); err != nil {
					t.Fatalf("write headers: %v", err)
				}
				if err := conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
					t.Fatalf("SetReadDeadline: %v", err)
				}
				var rawBuf bytes.Buffer
				resp, err := http.ReadResponse(bufio.NewReader(io.TeeReader(conn, &rawBuf)), nil)
				if err != nil {
					t.Fatalf("ReadResponse: %v (raw=%q)", err, rawBuf.String())
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				if resp.StatusCode == http.StatusContinue || strings.Contains(rawBuf.String(), "100 Continue") {
					t.Fatalf("unexpected 100 Continue sent on early refusal:\n%s", rawBuf.String())
				}
				if resp.StatusCode != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401; body=%s", resp.StatusCode, string(body))
				}
				if code, _, _, err := wire.ValidateErrorEnvelope(body); err != nil || code != wire.CodeUnauthenticated {
					t.Fatalf("code=%q err=%v", code, err)
				}
				select {
				case <-srv.handlerDone:
				case <-time.After(500 * time.Millisecond):
					t.Fatal("handler did not finish promptly on Expect: 100-continue refusal")
				}
				if got := srv.counters.preRefusalReads.Load(); got != 0 {
					t.Fatalf("preRefusalReads = %d, want 0", got)
				}
				if got := srv.counters.postFlushReads.Load(); got != 0 {
					t.Fatalf("postFlushReads = %d, want 0", got)
				}
			})

			// Control: compatible Conformance@1.1.0 waits while body is withheld, then returns 200.
			t.Run(tm+"/"+cm.name+"/control-compatible-1.1.0-waits-then-succeeds", func(t *testing.T) {
				srv := newInstrumentedTargetServer(t, tm, 1024)
				conn, err := net.DialTimeout("tcp", srv.addr, 2*time.Second)
				if err != nil {
					t.Fatalf("dial: %v", err)
				}
				defer conn.Close()

				payload := `{"args":{}}`
				req := fmt.Sprintf(
					"POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: localhost\r\n%sX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer valid-secret\r\nX-Caravan-Rpc-Interface: Conformance@1.1.0\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n",
					cm.header, len(payload),
				)
				if _, err := io.WriteString(conn, req); err != nil {
					t.Fatalf("write headers: %v", err)
				}

				_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
				probe := make([]byte, 1)
				n, err := conn.Read(probe)
				if n > 0 {
					t.Fatalf("received %d premature bytes while body was withheld", n)
				}
				if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
					t.Fatalf("expected timeout during hold, got err=%v", err)
				}

				if _, err := io.WriteString(conn, payload); err != nil {
					t.Fatalf("write body: %v", err)
				}
				resp, body := readRawHTTPResponse(t, conn, 2*time.Second)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, string(body))
				}
				resRaw, err := wire.ValidateSuccessEnvelope(body)
				if err != nil {
					t.Fatalf("ValidateSuccessEnvelope: %v (body=%s)", err, string(body))
				}
				if string(bytes.TrimSpace(resRaw)) != "null" {
					t.Fatalf("result = %s, want null", string(resRaw))
				}
			})

			// Unknown-length / chunked oversized Step 6: bounded read <= maxBody + 1.
			t.Run(tm+"/"+cm.name+"/chunked-oversized-step6", func(t *testing.T) {
				const maxBody = 64
				srv := newInstrumentedTargetServer(t, tm, maxBody)
				conn, err := net.DialTimeout("tcp", srv.addr, 2*time.Second)
				if err != nil {
					t.Fatalf("dial: %v", err)
				}
				defer conn.Close()

				req := fmt.Sprintf(
					"POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: localhost\r\n%sX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer valid-secret\r\nX-Caravan-Rpc-Interface: Conformance@1.2.0\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n",
					cm.header,
				)
				if _, err := io.WriteString(conn, req); err != nil {
					t.Fatalf("write headers: %v", err)
				}
				chunk := strings.Repeat("a", 80)
				if _, err := fmt.Fprintf(conn, "%x\r\n%s\r\n", len(chunk), chunk); err != nil {
					t.Fatalf("write chunk: %v", err)
				}

				resp, body := readRawHTTPResponse(t, conn, 500*time.Millisecond)
				if resp.StatusCode != http.StatusRequestEntityTooLarge {
					t.Fatalf("status = %d, want 413; body=%s", resp.StatusCode, string(body))
				}
				if code, _, _, err := wire.ValidateErrorEnvelope(body); err != nil || code != wire.CodePayloadTooLarge {
					t.Fatalf("code=%q err=%v", code, err)
				}
				if got := srv.counters.preRefusalBytes.Load(); got > maxBody+1 {
					t.Fatalf("preRefusalBytes = %d, want <= %d", got, maxBody+1)
				}
			})
		}

		// 4 MiB streaming upload without Expect: 100-continue on Step 2 401: no TCP RST.
		t.Run(tm+"/streaming-4mib-no-rst", func(t *testing.T) {
			const payloadSize = 4 << 20
			srv := newInstrumentedTargetServer(t, tm, payloadSize)
			conn, err := net.DialTimeout("tcp", srv.addr, 2*time.Second)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()

			headers := fmt.Sprintf(
				"POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: localhost\r\nX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer wrong-token\r\nX-Caravan-Rpc-Interface: Conformance@1.2.0\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n",
				payloadSize,
			)
			if _, err := io.WriteString(conn, headers); err != nil {
				t.Fatalf("write headers: %v", err)
			}
			payload := bytes.Repeat([]byte("x"), payloadSize)
			if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatalf("SetWriteDeadline: %v", err)
			}
			if _, err := conn.Write(payload); err != nil {
				t.Fatalf("write 4 MiB body failed (possible TCP RST): %v", err)
			}

			resp, body := readRawHTTPResponse(t, conn, 2*time.Second)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body=%s", resp.StatusCode, string(body))
			}
			if code, _, _, err := wire.ValidateErrorEnvelope(body); err != nil || code != wire.CodeUnauthenticated {
				t.Fatalf("code=%q err=%v", code, err)
			}
			if got := srv.counters.preRefusalReads.Load(); got != 0 {
				t.Fatalf("preRefusalReads = %d, want 0", got)
			}
			if got := srv.counters.postFlushBytes.Load(); got == 0 {
				t.Fatalf("expected postFlushBytes > 0, got 0")
			}
		})
	}
}

func TestPostFlushDiscardBounds16MiBAnd2Seconds(t *testing.T) {
	t.Run("cap-at-16mib", func(t *testing.T) {
		const totalSize = 20 << 20 // 20 MiB > 16 MiB cap
		srv := newInstrumentedTargetServer(t, "mount", 1024)
		conn, err := net.DialTimeout("tcp", srv.addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()

		headers := fmt.Sprintf(
			"POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: localhost\r\nX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer wrong-token\r\nX-Caravan-Rpc-Interface: Conformance@1.2.0\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n",
			totalSize,
		)
		if _, err := io.WriteString(conn, headers); err != nil {
			t.Fatalf("write headers: %v", err)
		}

		// Stream 20 MiB in background; server should stop discarding at 16 MiB and close.
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			chunk := bytes.Repeat([]byte("y"), 64<<10)
			rem := totalSize
			for rem > 0 {
				n := len(chunk)
				if rem < n {
					n = rem
				}
				if _, err := conn.Write(chunk[:n]); err != nil {
					return
				}
				rem -= n
			}
		}()

		resp, body := readRawHTTPResponse(t, conn, 5*time.Second)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", resp.StatusCode, string(body))
		}
		select {
		case <-srv.handlerDone:
		case <-time.After(5 * time.Second):
			t.Fatal("handler did not finish after 16 MiB discard cap")
		}
		_ = conn.Close()
		<-writerDone

		if got := srv.counters.preRefusalReads.Load(); got != 0 {
			t.Fatalf("preRefusalReads = %d, want 0", got)
		}
		post := srv.counters.postFlushBytes.Load()
		if post == 0 || post > 16<<20 {
			t.Fatalf("postFlushBytes = %d, want in (0, %d]", post, 16<<20)
		}
	})

	t.Run("stalled-partial-body-times-out-around-2s", func(t *testing.T) {
		srv := newInstrumentedTargetServer(t, "mount", 1024)
		conn, err := net.DialTimeout("tcp", srv.addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()

		headers := "POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: localhost\r\nX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer wrong-token\r\nX-Caravan-Rpc-Interface: Conformance@1.2.0\r\nContent-Type: application/json\r\nContent-Length: 1024\r\n\r\n"
		start := time.Now()
		if _, err := io.WriteString(conn, headers); err != nil {
			t.Fatalf("write headers: %v", err)
		}

		resp, body := readRawHTTPResponse(t, conn, 500*time.Millisecond)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", resp.StatusCode, string(body))
		}
		if code, _, _, err := wire.ValidateErrorEnvelope(body); err != nil || code != wire.CodeUnauthenticated {
			t.Fatalf("code=%q err=%v", code, err)
		}

		// Send a small partial body, then stall without closing the socket.
		if _, err := io.WriteString(conn, "partial123"); err != nil {
			t.Fatalf("write partial body: %v", err)
		}

		select {
		case <-srv.handlerDone:
		case <-time.After(6 * time.Second):
			t.Fatal("handler did not time out post-flush discard within 6s")
		}
		elapsed := time.Since(start)
		if elapsed < 1500*time.Millisecond || elapsed >= 4500*time.Millisecond {
			t.Fatalf("stalled post-flush discard elapsed = %v, want in [1.5s, 4.5s)", elapsed)
		}
		if got := srv.counters.preRefusalReads.Load(); got != 0 {
			t.Fatalf("preRefusalReads = %d, want 0", got)
		}
	})
}
