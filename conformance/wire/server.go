package wire

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// AuthMode controls Step 2 bearer authentication behavior on a Server.
type AuthMode int

const (
	AuthBearer AuthMode = iota
	AuthNone
	AuthProvider
)

// ValidateAuthMode rejects any AuthMode outside the three specified modes.
func ValidateAuthMode(mode AuthMode) error {
	switch mode {
	case AuthBearer, AuthNone, AuthProvider:
		return nil
	default:
		return fmt.Errorf("unknown wire AuthMode %d", int(mode))
	}
}

// MethodFunc handles one Wire 2 RPC method invocation after Steps 1–7 succeed.
// Returning (*BadArgumentError) maps to HTTP 400 bad-argument.
// Returning a non-nil *ErrorBody maps to HTTP 200 {"ok": false, "error": ...}.
// Returning any other non-nil error maps to HTTP 500 internal.
type MethodFunc func(ctx context.Context, args map[string]json.RawMessage) (any, *ErrorBody, error)

// InterfaceSpec describes one registered interface on a multi-interface Server.
type InterfaceSpec struct {
	Name    string
	Version string // empty when undescribed; "M.n.p" when described
	Token   string // optional per-interface bearer token overriding ServerConfig.SharedToken
	Methods map[string]MethodFunc
}

// ServerConfig configures a Wire 2 HTTP server.
type ServerConfig struct {
	AuthMode     AuthMode
	SharedToken  string
	MaxBodyBytes int64
}

// Server serves Wire 2 RPC calls and /_caravan/health across one or more interfaces.
type Server struct {
	authMode     AuthMode
	sharedToken  string
	maxBodyBytes int64

	mu         sync.RWMutex
	interfaces map[string]*InterfaceSpec

	ready    atomic.Bool
	draining atomic.Bool
}

var dummyTokenDigest = sha256.Sum256([]byte("caravan-rpc-wire-v2-dummy-token-placeholder"))

// NewServer creates a ready Wire 2 server, rejecting unknown AuthMode values.
func NewServer(cfg ServerConfig) (*Server, error) {
	if err := ValidateAuthMode(cfg.AuthMode); err != nil {
		return nil, err
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxRequestBody
	}
	s := &Server{
		authMode:     cfg.AuthMode,
		sharedToken:  cfg.SharedToken,
		maxBodyBytes: maxBody,
		interfaces:   make(map[string]*InterfaceSpec),
	}
	s.ready.Store(true)
	return s, nil
}

// RegisterInterface registers (or replaces) an interface on the server.
func (s *Server) RegisterInterface(spec InterfaceSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := spec
	copied.Methods = make(map[string]MethodFunc, len(spec.Methods))
	for k, v := range spec.Methods {
		copied.Methods[k] = v
	}
	s.interfaces[spec.Name] = &copied
}

// SetReady sets whether the server is ready to accept calls.
func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

// IsReady reports whether the server is ready and not draining.
func (s *Server) IsReady() bool {
	return s.ready.Load() && !s.draining.Load()
}

// SetDraining sets whether the server is draining (answering 503 unavailable).
func (s *Server) SetDraining(draining bool) {
	s.draining.Store(draining)
}

// IsDraining reports whether the server is currently draining.
func (s *Server) IsDraining() bool {
	return s.draining.Load()
}

// ServeHTTP dispatches /_caravan/health and /_caravan/rpc/{Interface}/{method}.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == HealthPath {
		s.serveHealth(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, PathPrefix) {
		s.serveRPC(w, r)
		return
	}
	writeWireError(w, http.StatusNotFound, CodeUnknownInterface, "unknown rpc endpoint")
}

func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeWireError(w, http.StatusMethodNotAllowed, CodeBadRequest, "health endpoint requires GET")
		return
	}
	if !s.IsReady() {
		writeWireError(w, http.StatusServiceUnavailable, CodeUnavailable, "server is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) serveRPC(w http.ResponseWriter, r *http.Request) {
	// Parse /{Interface}/{method} without leaking names before Step 2.
	tail := strings.TrimPrefix(r.URL.Path, PathPrefix)
	parts := strings.Split(tail, "/")
	var ifaceName, methodName string
	validRoute := len(parts) == 2 && parts[0] != "" && parts[1] != ""
	if validRoute {
		ifaceName = parts[0]
		methodName = parts[1]
	}

	// Step 1: Wire version (body unread).
	if r.Header.Get(HeaderWireVersion) != Version {
		writeWireError(w, http.StatusBadRequest, CodeUnsupportedVersion,
			fmt.Sprintf("expected %s: %s", HeaderWireVersion, Version))
		return
	}

	// Look up interface spec internally ONLY to select expected token for Step 2.
	s.mu.RLock()
	var ifaceSpec *InterfaceSpec
	if validRoute {
		ifaceSpec = s.interfaces[ifaceName]
	}
	s.mu.RUnlock()

	// Step 2: Authentication (body unread). Only AuthNone and AuthProvider skip
	// bearer auth; any unknown AuthMode fails closed.
	switch s.authMode {
	case AuthNone, AuthProvider:
		// Skipped by explicit mode.
	case AuthBearer:
		expectedToken := ""
		hasExpected := false
		if ifaceSpec != nil && ifaceSpec.Token != "" {
			expectedToken = ifaceSpec.Token
			hasExpected = true
		} else if s.sharedToken != "" {
			expectedToken = s.sharedToken
			hasExpected = true
		}
		if !checkBearerToken(r.Header.Get(HeaderAuthorization), expectedToken, hasExpected) {
			writeWireError(w, http.StatusUnauthorized, CodeUnauthenticated, "missing or invalid bearer token")
			return
		}
	default:
		writeWireError(w, http.StatusUnauthorized, CodeUnauthenticated, "invalid authentication mode")
		return
	}

	// Step 3: Readiness / drain (body unread; no interface or method names in body).
	if !s.IsReady() {
		writeWireError(w, http.StatusServiceUnavailable, CodeUnavailable, "server is unavailable")
		return
	}

	// Step 4: Interface and method lookup (body unread).
	if !validRoute || ifaceSpec == nil {
		writeWireError(w, http.StatusNotFound, CodeUnknownInterface, "unknown interface")
		return
	}
	if r.Method != http.MethodPost {
		writeWireError(w, http.StatusMethodNotAllowed, CodeBadRequest, "rpc endpoint requires POST")
		return
	}
	handler, ok := ifaceSpec.Methods[methodName]
	if !ok {
		writeWireError(w, http.StatusNotFound, CodeUnknownMethod, "unknown method")
		return
	}

	// Step 5: Interface version header (body unread).
	if err := checkInterfaceHeader(r.Header.Get(HeaderInterface), ifaceSpec.Name, ifaceSpec.Version); err != nil {
		writeWireError(w, http.StatusBadRequest, CodeInterfaceMismatch, err.Error())
		return
	}

	// Step 6: Bounded body read (413) and envelope syntax (400 bad-request).
	if r.ContentLength > s.maxBodyBytes {
		writeWireError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge,
			fmt.Sprintf("request body exceeds limit of %d bytes", s.maxBodyBytes))
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, s.maxBodyBytes+1))
	if err != nil {
		writeWireError(w, http.StatusBadRequest, CodeBadRequest, "failed to read request body")
		return
	}
	if int64(len(rawBody)) > s.maxBodyBytes {
		writeWireError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge,
			fmt.Sprintf("request body exceeds limit of %d bytes", s.maxBodyBytes))
		return
	}

	ct := r.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		writeWireError(w, http.StatusBadRequest, CodeBadRequest, "Content-Type must be application/json")
		return
	}

	// Step 6 (envelope) + Step 7 (safe integer validation inside args).
	args, err := DecodeEnvelopeArgs(rawBody)
	if err != nil {
		var badArg *BadArgumentError
		if errors.As(err, &badArg) {
			writeWireError(w, http.StatusBadRequest, CodeBadArgument, badArg.Message)
			return
		}
		writeWireError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
		return
	}

	// Step 8: Bind W3C trace context and invoke the method.
	ctx := r.Context()
	tp := r.Header.Get(HeaderTraceparent)
	ts := r.Header.Get(HeaderTracestate)
	if tp != "" || ts != "" {
		ctx = WithTraceContext(ctx, TraceContext{Traceparent: tp, Tracestate: ts})
	}

	result, logicalErr, callErr := invokeSafely(ctx, handler, args)
	if callErr != nil {
		var badArg *BadArgumentError
		if errors.As(callErr, &badArg) {
			writeWireError(w, http.StatusBadRequest, CodeBadArgument, badArg.Message)
			return
		}
		writeWireError(w, http.StatusInternalServerError, CodeInternal, "internal server error")
		return
	}
	if logicalErr != nil {
		if logicalErr.Code == "" {
			writeWireError(w, http.StatusInternalServerError, CodeInternal, "logical error code must not be empty")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": logicalErr,
		})
		return
	}
	payload, err := json.Marshal(map[string]any{
		"ok":     true,
		"result": result,
	})
	if err != nil {
		writeWireError(w, http.StatusInternalServerError, CodeInternal, "failed to encode result")
		return
	}
	writeRawJSON(w, http.StatusOK, payload)
}

func invokeSafely(ctx context.Context, fn MethodFunc, args map[string]json.RawMessage) (res any, logical *ErrorBody, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			res = nil
			logical = nil
			err = fmt.Errorf("handler panic: %v", rec)
		}
	}()
	return fn(ctx, args)
}

func checkBearerToken(authHeader, expected string, hasExpected bool) bool {
	const prefix = "Bearer "
	provided := ""
	hasProvided := false
	if strings.HasPrefix(authHeader, prefix) {
		provided = authHeader[len(prefix):]
		hasProvided = len(provided) > 0
	}
	providedDigest := sha256.Sum256([]byte(provided))
	expectedDigest := dummyTokenDigest
	if hasExpected {
		expectedDigest = sha256.Sum256([]byte(expected))
	}
	eq := subtle.ConstantTimeCompare(providedDigest[:], expectedDigest[:]) == 1
	return hasProvided && hasExpected && eq
}

func checkInterfaceHeader(header, ifaceName, providerVersion string) error {
	if header == "" {
		return fmt.Errorf("missing %s header", HeaderInterface)
	}
	if providerVersion == "" {
		if header != ifaceName {
			return fmt.Errorf("expected %s: %s", HeaderInterface, ifaceName)
		}
		return nil
	}
	callerIface, callerVer, hasAt := strings.Cut(header, "@")
	if !hasAt || callerIface != ifaceName {
		return fmt.Errorf("interface mismatch: provider serves %s@%s", ifaceName, providerVersion)
	}
	pMaj, pMin, _, err := parseSemver(providerVersion)
	if err != nil {
		return fmt.Errorf("invalid provider version %q", providerVersion)
	}
	cMaj, cMin, _, err := parseSemver(callerVer)
	if err != nil {
		return fmt.Errorf("invalid caller version %q; provider serves %s@%s", callerVer, ifaceName, providerVersion)
	}
	if cMaj != pMaj || cMin > pMin {
		return fmt.Errorf("incompatible caller version %s; provider serves %s@%s", callerVer, ifaceName, providerVersion)
	}
	return nil
}

func parseSemver(v string) (int, int, int, error) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return 0, 0, 0, errors.New("expected M.n.p")
	}
	var components [3]int
	for i, part := range parts {
		if part == "" || part[0] < '0' || part[0] > '9' || (len(part) > 1 && part[0] == '0') {
			return 0, 0, 0, errors.New("invalid version component")
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return 0, 0, 0, errors.New("invalid version component")
		}
		components[i] = n
	}
	return components[0], components[1], components[2], nil
}

func writeWireError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"ok": false,
		"error": ErrorBody{
			Code:    code,
			Message: message,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		raw = []byte(`{"ok":false,"error":{"code":"internal","message":"failed to marshal response"}}`)
		status = http.StatusInternalServerError
	}
	writeRawJSON(w, status, raw)
}

func writeRawJSON(w http.ResponseWriter, status int, raw []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(HeaderWireVersion, Version)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
