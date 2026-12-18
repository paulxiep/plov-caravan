package wire_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
)

type bodyCounters struct {
	preRefusalReads atomic.Int64
	preRefusalBytes atomic.Int64
	postFlushReads  atomic.Int64
	postFlushBytes  atomic.Int64
	responseFlushed atomic.Bool
}

type trackingResponseWriter struct {
	http.ResponseWriter
	counters *bodyCounters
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
	counters *bodyCounters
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

func newInstrumentedConformanceServer(t *testing.T, maxBody int64) (*httptest.Server, *wire.Server, *bodyCounters) {
	t.Helper()
	srv, err := wire.NewServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  "valid-secret",
		MaxBodyBytes: maxBody,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.RegisterInterface(wire.InterfaceSpec{
		Name:    "Conformance",
		Version: "1.2.0",
		Methods: map[string]wire.MethodFunc{
			"ping": func(_ context.Context, _ map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				return nil, nil, nil
			},
		},
	})
	counters := &bodyCounters{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := &trackingResponseWriter{ResponseWriter: w, counters: counters}
		if r.Body != nil {
			r.Body = &trackingReadCloser{ReadCloser: r.Body, counters: counters}
		}
		srv.ServeHTTP(tw, r)
	})
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts, srv, counters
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

func TestRepeatedAuthorizationHeadersRefused(t *testing.T) {
	cases := []struct {
		name    string
		headers []string
	}{
		{"two-valid", []string{"Bearer valid-secret", "Bearer valid-secret"}},
		{"valid-then-invalid", []string{"Bearer valid-secret", "Bearer wrong"}},
		{"invalid-then-valid", []string{"Bearer wrong", "Bearer valid-secret"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts, _, counters := newInstrumentedConformanceServer(t, 1024)
			conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), 2*time.Second)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()

			var req strings.Builder
			req.WriteString("POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\n")
			req.WriteString("Host: localhost\r\n")
			req.WriteString("X-Caravan-Rpc-Version: 2\r\n")
			req.WriteString("X-Caravan-Rpc-Interface: Conformance@1.2.0\r\n")
			for _, h := range tc.headers {
				fmt.Fprintf(&req, "Authorization: %s\r\n", h)
			}
			req.WriteString("Content-Type: application/json\r\n")
			req.WriteString("Content-Length: 11\r\n")
			req.WriteString("\r\n")
			// Body withheld intentionally to confirm 0 pre-refusal reads.

			if _, err := io.WriteString(conn, req.String()); err != nil {
				t.Fatalf("write request: %v", err)
			}

			resp, body := readRawHTTPResponse(t, conn, 500*time.Millisecond)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body=%s", resp.StatusCode, string(body))
			}
			code, _, _, err := wire.ValidateErrorEnvelope(body)
			if err != nil {
				t.Fatalf("ValidateErrorEnvelope: %v (body=%s)", err, string(body))
			}
			if code != wire.CodeUnauthenticated {
				t.Fatalf("code = %q, want %q", code, wire.CodeUnauthenticated)
			}
			if got := counters.preRefusalReads.Load(); got != 0 {
				t.Fatalf("pre-refusal body reads = %d, want 0", got)
			}
		})
	}
}

func TestEarlyRefusalWithheldBody(t *testing.T) {
	connModes := []struct {
		name   string
		header string
	}{
		{"keep-alive", ""},
		{"close", "Connection: close\r\n"},
	}

	refusalCases := []struct {
		name       string
		setup      func(*wire.Server)
		method     string
		path       string
		wireVer    string
		auth       string
		ifaceHdr   string
		contentLen int
		wantStatus int
		wantCode   string
	}{
		{
			name:       "step1-unsupported-version",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "99",
			auth:       "Bearer valid-secret",
			ifaceHdr:   "Conformance@1.1.0",
			contentLen: 11,
			wantStatus: http.StatusBadRequest,
			wantCode:   wire.CodeUnsupportedVersion,
		},
		{
			name:       "step2-unauthenticated",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			auth:       "Bearer wrong-secret",
			ifaceHdr:   "Conformance@1.1.0",
			contentLen: 11,
			wantStatus: http.StatusUnauthorized,
			wantCode:   wire.CodeUnauthenticated,
		},
		{
			name:       "step3-unavailable",
			setup:      func(s *wire.Server) { s.SetReady(false) },
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			auth:       "Bearer valid-secret",
			ifaceHdr:   "Conformance@1.1.0",
			contentLen: 11,
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   wire.CodeUnavailable,
		},
		{
			name:       "step4-unknown-interface",
			method:     "POST",
			path:       "/_caravan/rpc/Other/ping",
			wireVer:    "2",
			auth:       "Bearer valid-secret",
			ifaceHdr:   "Other@1.0.0",
			contentLen: 11,
			wantStatus: http.StatusNotFound,
			wantCode:   wire.CodeUnknownInterface,
		},
		{
			name:       "step4-unknown-method",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/missing",
			wireVer:    "2",
			auth:       "Bearer valid-secret",
			ifaceHdr:   "Conformance@1.1.0",
			contentLen: 11,
			wantStatus: http.StatusNotFound,
			wantCode:   wire.CodeUnknownMethod,
		},
		{
			name:       "step5-interface-mismatch",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			auth:       "Bearer valid-secret",
			ifaceHdr:   "Conformance@1.3.0",
			contentLen: 11,
			wantStatus: http.StatusBadRequest,
			wantCode:   wire.CodeInterfaceMismatch,
		},
		{
			name:       "step6-known-length-payload-too-large",
			method:     "POST",
			path:       "/_caravan/rpc/Conformance/ping",
			wireVer:    "2",
			auth:       "Bearer valid-secret",
			ifaceHdr:   "Conformance@1.1.0",
			contentLen: 2048, // exceeds maxBody=1024
			wantStatus: http.StatusRequestEntityTooLarge,
			wantCode:   wire.CodePayloadTooLarge,
		},
	}

	for _, cm := range connModes {
		for _, tc := range refusalCases {
			t.Run(cm.name+"/"+tc.name, func(t *testing.T) {
				ts, srv, counters := newInstrumentedConformanceServer(t, 1024)
				if tc.setup != nil {
					tc.setup(srv)
				}
				conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), 2*time.Second)
				if err != nil {
					t.Fatalf("dial: %v", err)
				}
				defer conn.Close()

				req := fmt.Sprintf(
					"%s %s HTTP/1.1\r\nHost: localhost\r\n%sX-Caravan-Rpc-Version: %s\r\nAuthorization: %s\r\nX-Caravan-Rpc-Interface: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n",
					tc.method, tc.path, cm.header, tc.wireVer, tc.auth, tc.ifaceHdr, tc.contentLen,
				)
				start := time.Now()
				if _, err := io.WriteString(conn, req); err != nil {
					t.Fatalf("write headers: %v", err)
				}

				resp, body := readRawHTTPResponse(t, conn, 500*time.Millisecond)
				elapsed := time.Since(start)
				if elapsed >= 500*time.Millisecond {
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
				if got := counters.preRefusalReads.Load(); got != 0 {
					t.Fatalf("pre-refusal body reads = %d, want 0", got)
				}
			})
		}

		// Control: compatible Conformance@1.1.0 waits while body is withheld
		// (0 response bytes during 150ms hold) and returns 200 once body is sent.
		t.Run(cm.name+"/control-compatible-waits-then-succeeds", func(t *testing.T) {
			ts, _, _ := newInstrumentedConformanceServer(t, 1024)
			conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), 2*time.Second)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()

			bodyPayload := `{"args":{}}`
			req := fmt.Sprintf(
				"POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: localhost\r\n%sX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer valid-secret\r\nX-Caravan-Rpc-Interface: Conformance@1.1.0\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n",
				cm.header, len(bodyPayload),
			)
			if _, err := io.WriteString(conn, req); err != nil {
				t.Fatalf("write headers: %v", err)
			}

			// Verify 0 response bytes arrive during 150ms hold.
			_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
			probe := make([]byte, 1)
			n, err := conn.Read(probe)
			if n > 0 {
				t.Fatalf("received %d premature bytes while body was withheld", n)
			}
			if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
				t.Fatalf("expected timeout during hold, got err=%v", err)
			}

			// Now send the body and expect 200 {"ok":true,"result":null}.
			if _, err := io.WriteString(conn, bodyPayload); err != nil {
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
	}
}

func TestChunkedOversizedStep6BoundedRead(t *testing.T) {
	const maxBody = 64
	connModes := []struct {
		name   string
		header string
	}{
		{"keep-alive", ""},
		{"close", "Connection: close\r\n"},
	}

	for _, cm := range connModes {
		t.Run(cm.name, func(t *testing.T) {
			ts, _, counters := newInstrumentedConformanceServer(t, maxBody)
			conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), 2*time.Second)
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
			// Send 80 bytes in a single chunk (exceeds maxBody=64), withhold terminating 0-chunk.
			chunk := strings.Repeat("a", 80)
			if _, err := fmt.Fprintf(conn, "%x\r\n%s\r\n", len(chunk), chunk); err != nil {
				t.Fatalf("write chunk: %v", err)
			}

			resp, body := readRawHTTPResponse(t, conn, 500*time.Millisecond)
			if resp.StatusCode != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413; body=%s", resp.StatusCode, string(body))
			}
			code, _, _, err := wire.ValidateErrorEnvelope(body)
			if err != nil {
				t.Fatalf("ValidateErrorEnvelope: %v", err)
			}
			if code != wire.CodePayloadTooLarge {
				t.Fatalf("code = %q, want %q", code, wire.CodePayloadTooLarge)
			}
			if got := counters.preRefusalBytes.Load(); got > maxBody+1 {
				t.Fatalf("pre-refusal bytes read = %d, want <= %d", got, maxBody+1)
			}
		})
	}
}

func TestStreamingUpload4MiBRefusedWithoutRST(t *testing.T) {
	ts, _, counters := newInstrumentedConformanceServer(t, 4<<20)
	const payloadSize = 4 << 20

	// Use a raw TCP client that writes the entire 4 MiB body without Expect: 100-continue
	// and then reads the complete 401 response without hitting TCP RST on write.
	conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), 2*time.Second)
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
		t.Fatalf("write full 4 MiB body failed (possible TCP RST): %v", err)
	}

	resp, body := readRawHTTPResponse(t, conn, 2*time.Second)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body=%s", resp.StatusCode, string(body))
	}
	code, _, _, err := wire.ValidateErrorEnvelope(body)
	if err != nil {
		t.Fatalf("ValidateErrorEnvelope: %v", err)
	}
	if code != wire.CodeUnauthenticated {
		t.Fatalf("code = %q, want %q", code, wire.CodeUnauthenticated)
	}
	if got := counters.preRefusalReads.Load(); got != 0 {
		t.Fatalf("pre-refusal reads = %d, want 0", got)
	}
	if got := counters.postFlushBytes.Load(); got == 0 {
		t.Fatalf("expected post-flush discard to drain streaming body, got 0 bytes")
	}
}
