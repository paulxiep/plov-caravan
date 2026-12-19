package wire

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulxiep/caravan/conformance/wire/description"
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
// So does a result or an error that the rules of wire/wire-v2.md §3 do not
// allow (text that is not valid UTF-8, a name given twice, more than 256
// levels), a struct type with two fields for one name, of which encoding/json
// loses one or both in silence, and a MarshalJSON or MarshalText that panics;
// ServerConfig.ErrorLog then gets a report. Nothing is repaired, but what such a
// method did to its own text before it returned it cannot be seen. Whether an
// integer is in the safe range of its declared type is for the method to check:
// that type is not known here.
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
	// ErrorLog receives a report of each answer that could not be encoded
	// and went out as 500 internal. Nil means the standard logger of package
	// log.
	ErrorLog *log.Logger
}

// Server serves Wire 2 RPC calls and /_caravan/health across one or more interfaces.
type Server struct {
	authMode     AuthMode
	sharedToken  string
	maxBodyBytes int64
	errorLog     *log.Logger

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
		errorLog:     cfg.ErrorLog,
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
	s.answerEarlyError(w, r, http.StatusNotFound, CodeUnknownInterface, "unknown rpc endpoint")
}

func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.answerEarlyError(w, r, http.StatusMethodNotAllowed, CodeBadRequest, "health endpoint requires GET")
		return
	}
	if !s.IsReady() {
		s.answerEarlyError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "server is unavailable")
		return
	}
	s.answer(w, r, http.StatusOK, map[string]any{"ok": true})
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
		s.answerEarlyError(w, r, http.StatusBadRequest, CodeUnsupportedVersion,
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
		vals := r.Header.Values(HeaderAuthorization)
		authHeader := ""
		if len(vals) == 1 {
			authHeader = vals[0]
		}
		if !checkBearerToken(authHeader, expectedToken, hasExpected) {
			s.answerEarlyError(w, r, http.StatusUnauthorized, CodeUnauthenticated, "missing or invalid bearer token")
			return
		}
	default:
		s.answerEarlyError(w, r, http.StatusUnauthorized, CodeUnauthenticated, "invalid authentication mode")
		return
	}

	// Step 3: Readiness / drain (body unread; no interface or method names in body).
	if !s.IsReady() {
		s.answerEarlyError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "server is unavailable")
		return
	}

	// Step 4: Interface and method lookup (body unread).
	if !validRoute || ifaceSpec == nil {
		s.answerEarlyError(w, r, http.StatusNotFound, CodeUnknownInterface, "unknown interface")
		return
	}
	if r.Method != http.MethodPost {
		s.answerEarlyError(w, r, http.StatusMethodNotAllowed, CodeBadRequest, "rpc endpoint requires POST")
		return
	}
	handler, ok := ifaceSpec.Methods[methodName]
	if !ok {
		s.answerEarlyError(w, r, http.StatusNotFound, CodeUnknownMethod, "unknown method")
		return
	}

	// Step 5: Interface version header (body unread).
	if err := checkInterfaceHeader(r.Header.Get(HeaderInterface), ifaceSpec.Name, ifaceSpec.Version); err != nil {
		s.answerEarlyError(w, r, http.StatusBadRequest, CodeInterfaceMismatch, err.Error())
		return
	}

	// Step 6: Bounded body read (413) and envelope syntax (400 bad-request).
	if r.ContentLength > s.maxBodyBytes {
		s.answerEarlyError(w, r, http.StatusRequestEntityTooLarge, CodePayloadTooLarge,
			fmt.Sprintf("request body exceeds limit of %d bytes", s.maxBodyBytes))
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, s.maxBodyBytes+1))
	if err != nil {
		s.answerEarlyError(w, r, http.StatusBadRequest, CodeBadRequest, "failed to read request body")
		return
	}
	if int64(len(rawBody)) > s.maxBodyBytes {
		s.answerEarlyError(w, r, http.StatusRequestEntityTooLarge, CodePayloadTooLarge,
			fmt.Sprintf("request body exceeds limit of %d bytes", s.maxBodyBytes))
		return
	}

	ct := r.Header.Get("Content-Type")
	if !IsJSONContentType(ct) {
		s.answerError(w, r, http.StatusBadRequest, CodeBadRequest, "Content-Type must be application/json")
		return
	}

	// Step 6 (envelope), and of Step 7 what holds for any argument: whole
	// characters, each name once, finite numbers.
	args, err := DecodeEnvelopeArgs(rawBody)
	if err != nil {
		var badArg *BadArgumentError
		if errors.As(err, &badArg) {
			s.answerError(w, r, http.StatusBadRequest, CodeBadArgument, badArg.Message)
			return
		}
		s.answerError(w, r, http.StatusBadRequest, CodeBadRequest, err.Error())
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
			s.answerError(w, r, http.StatusBadRequest, CodeBadArgument, badArg.Message)
			return
		}
		s.answerError(w, r, http.StatusInternalServerError, CodeInternal, "internal server error")
		return
	}
	if logicalErr != nil {
		if logicalErr.Code == "" {
			s.answerError(w, r, http.StatusInternalServerError, CodeInternal, "logical error code must not be empty")
			return
		}
		s.answer(w, r, http.StatusOK, map[string]any{
			"ok":    false,
			"error": logicalErr,
		})
		return
	}
	s.answer(w, r, http.StatusOK, map[string]any{
		"ok":     true,
		"result": result,
	})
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

// checkInterfaceHeader is Step 5. A bare provider (no version) serves only
// the bare name. A described provider serves "<Interface>@<M.n.p>" of the
// same name and major with a minor not above its own; every refusal names
// the provider's identity exactly once, as a token, and none repeats the
// caller's header as a token of its own (a valid caller version alone may
// appear).
func checkInterfaceHeader(header, ifaceName, providerVersion string) error {
	if providerVersion == "" {
		return checkBareInterfaceHeader(header, ifaceName)
	}
	identity := ifaceName + "@" + providerVersion
	message := describedRefusal(header, ifaceName, providerVersion, identity)
	if message == "" {
		return nil
	}
	return errors.New(withoutEcho(message, header, identity))
}

// checkBareInterfaceHeader is Step 5 for a provider with no version: it
// serves only the bare name, in its long-standing wording.
func checkBareInterfaceHeader(header, ifaceName string) error {
	if header == "" {
		return fmt.Errorf("missing %s header", HeaderInterface)
	}
	if header != ifaceName {
		return fmt.Errorf("expected %s: %s", HeaderInterface, ifaceName)
	}
	return nil
}

// describedRefusal is the refusal sentence of a described provider for
// header, or "" when the header is served.
func describedRefusal(header, ifaceName, providerVersion, identity string) string {
	if header == "" {
		return fmt.Sprintf("missing %s header; provider serves %s", HeaderInterface, identity)
	}
	provider, err := description.ParseVersion(providerVersion)
	if err != nil {
		return fmt.Sprintf("provider version is not M.n.p; provider serves %s", identity)
	}
	callerIface, callerVer, hasAt := strings.Cut(header, "@")
	if !hasAt || callerIface != ifaceName {
		return fmt.Sprintf("interface mismatch: provider serves %s", identity)
	}
	caller, err := description.ParseVersion(callerVer)
	if err != nil {
		return fmt.Sprintf("caller version is not M.n.p; provider serves %s", identity)
	}
	if !provider.Serves(caller) {
		return fmt.Sprintf("incompatible caller version %s; provider serves %s", caller, identity)
	}
	return ""
}

// inIdentity reports whether b can belong to an identity: a letter, a digit,
// "@", ".", "_", "-" or "+".
func inIdentity(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
		b == '@' || b == '.' || b == '_' || b == '-' || b == '+'
}

// tokenAt is the offset of the first occurrence of tok in text that is a
// token of its own (bounded on both sides by the ends of text or a character
// outside inIdentity), or -1.
func tokenAt(text, tok string) int {
	for start := 0; tok != "" && start < len(text); {
		j := strings.Index(text[start:], tok)
		if j < 0 {
			break
		}
		at := start + j
		end := at + len(tok)
		if (at == 0 || !inIdentity(text[at-1])) && (end == len(text) || !inIdentity(text[end])) {
			return at
		}
		start = at + 1
	}
	return -1
}

// withoutEcho is message, unless it repeats the caller's header as a token of
// its own. named is what the answer must name (the provider's identity); it is
// taken out before looking, so a header that contains it is not mistaken for
// an echo. A message whose prose happens to spell the header (a header
// "serves", say) gives way to named alone.
func withoutEcho(message, header, named string) string {
	if header == "" {
		return message
	}
	rest := message
	if at := tokenAt(message, named); at >= 0 {
		rest = message[:at] + " " + message[at+len(named):]
	}
	if tokenAt(rest, header) >= 0 {
		return named
	}
	return message
}

func (s *Server) answerError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	s.answer(w, r, status, map[string]any{
		"ok": false,
		"error": ErrorBody{
			Code:    code,
			Message: message,
		},
	})
}

// answerEarlyError writes a refusal before r.Body has reached EOF, flushes it
// immediately with Connection: close so keep-alive clients receive the refusal
// without waiting on a withheld body, and then best-effort discards bounded
// incoming body bytes (unless Expect: 100-continue was sent) so a streaming
// uploader does not hit a premature TCP RST.
func (s *Server) answerEarlyError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	raw, err := encodeSafely(map[string]any{
		"ok": false,
		"error": ErrorBody{
			Code:    code,
			Message: message,
		},
	})
	if err != nil {
		logf := log.Printf
		if s.errorLog != nil {
			logf = s.errorLog.Printf
		}
		logf("caravan rpc: %q: the answer cannot be encoded, sending 500 internal: %v", r.URL.Path, err)
		status = http.StatusInternalServerError
		raw = []byte(`{"ok":false,"error":{"code":"internal","message":"failed to encode the answer"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(HeaderWireVersion, Version)
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	_, _ = w.Write(raw)

	rc := http.NewResponseController(w)
	_ = rc.Flush()

	if r.Body != nil && r.Body != http.NoBody && (r.ContentLength > 0 || len(r.TransferEncoding) > 0) && !hasExpect100Continue(r) {
		if err := rc.SetReadDeadline(time.Now().Add(2 * time.Second)); err == nil {
			_, _ = io.CopyN(io.Discard, r.Body, 16<<20)
		}
	}
}

func hasExpect100Continue(r *http.Request) bool {
	for _, v := range r.Header.Values("Expect") {
		for _, part := range strings.Split(v, ",") {
			if asciiEqualFold(trimOWS(part), "100-continue") {
				return true
			}
		}
	}
	return false
}

// answer sends one whole message. A message that cannot be encoded is reported
// and goes out as a complete 500 internal instead.
func (s *Server) answer(w http.ResponseWriter, r *http.Request, status int, message map[string]any) {
	raw, err := encodeSafely(message)
	if err != nil {
		logf := log.Printf
		if s.errorLog != nil {
			logf = s.errorLog.Printf
		}
		logf("caravan rpc: %q: the answer cannot be encoded, sending 500 internal: %v", r.URL.Path, err)
		status = http.StatusInternalServerError
		raw = []byte(`{"ok":false,"error":{"code":"internal","message":"failed to encode the answer"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(HeaderWireVersion, Version)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// encodeSafely is encodeMessage for an answer, whose result may have a
// method that panics.
func encodeSafely(message map[string]any) (raw []byte, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("encoding panic: %v", rec)
		}
	}()
	return encodeMessage(message, 1)
}
