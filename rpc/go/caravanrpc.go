// Package caravanrpc is the Go SDK for Caravan Wire 2 RPC interfaces.
//
// Generated Go bindings are produced by `caravan-gen-go` from committed
// `.interface.json` descriptions. Callers dial a remote HTTP provider with
// DialHTTP; providers expose an implementation over HTTP with NewHTTPHandler.
package caravanrpc

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"reflect"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/rpc/go/generated"
)

// Version of this module.
const Version = "0.0.1"

// Caller describes a generated Caravan interface that can be called over Wire 2.
// Both provider-mode Wagon descriptors and --caller-mode Caller descriptors
// satisfy this interface.
type Caller[C any] interface {
	ClientType() C
	InterfaceName() string
	InterfaceVersion() string
	InterfaceDigest() string
	NewWireClient(c *wire.Client) C
	NewRuntimeClient(d generated.Dispatcher) C
}

// Servable describes a generated provider-capable Wagon descriptor that can be
// served by Serve or mounted by Mount. Caller-only descriptors generated with
// --caller do not implement Servable.
type Servable interface {
	InterfaceName() string
	InterfaceVersion() string
	InterfaceDigest() string
	CanServeCaravan()
}

// Provider describes a generated Caravan interface that can be implemented and
// served over Wire 2. Only provider-mode Wagon descriptors satisfy this
// interface; --caller-mode descriptors do not.
type Provider[P any] interface {
	ProviderType() P
	InterfaceName() string
	InterfaceVersion() string
	InterfaceDigest() string
	BuildInterfaceSpec(impl P) wire.InterfaceSpec
}

// Optional argument wrapper aliases re-exported from rpc/go/generated.
type (
	Opt[T any]     = generated.Opt[T]
	OptNull[T any] = generated.OptNull[T]
)

// Some returns an Opt carrying v.
func Some[T any](v T) Opt[T] { return generated.Some(v) }

// Null returns an OptNull explicitly set to JSON null.
func Null[T any]() OptNull[T] { return generated.Null[T]() }

// Value returns an OptNull explicitly set to v.
func Value[T any](v T) OptNull[T] { return generated.Value(v) }

// Wire 2 error and trace context aliases.
type (
	RemoteError    = wire.RemoteError
	ContractError  = wire.ContractError
	AuthError      = wire.AuthError
	TransportError = wire.TransportError
	TraceContext   = wire.TraceContext
)

// WithTraceContext returns a child context carrying tc.
func WithTraceContext(ctx context.Context, tc TraceContext) context.Context {
	return wire.WithTraceContext(ctx, tc)
}

// TraceContextFrom retrieves the ambient TraceContext from ctx, if present.
func TraceContextFrom(ctx context.Context) (TraceContext, bool) {
	return wire.TraceContextFrom(ctx)
}

// DialOption configures a client created by DialHTTP.
type DialOption func(*wire.ClientConfig)

// WithBearerToken configures the bearer token sent in the Authorization header.
func WithBearerToken(token string) DialOption {
	return func(cfg *wire.ClientConfig) {
		cfg.Token = token
	}
}

// WithTimeout configures the per-call timeout when the caller context has no deadline.
func WithTimeout(d time.Duration) DialOption {
	return func(cfg *wire.ClientConfig) {
		cfg.Timeout = d
	}
}

// WithHTTPClient configures the underlying *http.Client used for Wire 2 calls.
// Automatic redirect following is always disabled by the Wire 2 client.
func WithHTTPClient(hc *http.Client) DialOption {
	return func(cfg *wire.ClientConfig) {
		cfg.HTTPClient = hc
	}
}

// DialHTTP constructs a typed Wire 2 HTTP client for c pointing at baseURL.
func DialHTTP[C any](c Caller[C], baseURL string, opts ...DialOption) (C, error) {
	var zero C
	if isNilValue(c) {
		return zero, errors.New("caravanrpc: caller descriptor must not be nil")
	}
	if baseURL == "" {
		return zero, errors.New("caravanrpc: baseURL must not be empty")
	}
	cfg := wire.ClientConfig{
		BaseURL: baseURL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	wc := wire.NewClient(cfg)
	if cfg.Timeout > 0 {
		timeout := cfg.Timeout
		return c.NewRuntimeClient(func() generated.Dispatch {
			return generated.Dispatch{
				Mode:       generated.DispatchHTTP,
				WireClient: wc,
				Timeout:    timeout,
			}
		}), nil
	}
	return c.NewWireClient(wc), nil
}

// HandlerOption configures an http.Handler created by NewHTTPHandler.
type HandlerOption func(*wire.ServerConfig)

// WithAuthBearer configures Wire 2 Step 2 bearer authentication with token.
func WithAuthBearer(token string) HandlerOption {
	return func(cfg *wire.ServerConfig) {
		cfg.AuthMode = wire.AuthBearer
		cfg.SharedToken = token
	}
}

// WithAuthNone disables Wire 2 Step 2 bearer authentication.
func WithAuthNone() HandlerOption {
	return func(cfg *wire.ServerConfig) {
		cfg.AuthMode = wire.AuthNone
		cfg.SharedToken = ""
	}
}

// WithMaxBodyBytes configures the maximum accepted request body size in bytes.
func WithMaxBodyBytes(n int64) HandlerOption {
	return func(cfg *wire.ServerConfig) {
		cfg.MaxBodyBytes = n
	}
}

// WithErrorLog configures the logger used when a response fails to encode.
func WithErrorLog(l *log.Logger) HandlerOption {
	return func(cfg *wire.ServerConfig) {
		cfg.ErrorLog = l
	}
}

// NewHTTPHandler creates a Wire 2 http.Handler serving impl for provider w.
// By default, authentication fails closed to bearer mode (wire.AuthBearer);
// pass WithAuthBearer(token) or WithAuthNone() to configure authentication.
func NewHTTPHandler[P any](w Provider[P], impl P, opts ...HandlerOption) (http.Handler, error) {
	if isNilValue(w) {
		return nil, errors.New("caravanrpc: provider descriptor must not be nil")
	}
	if isNilValue(impl) {
		return nil, errors.New("caravanrpc: provider implementation must not be nil")
	}
	if sb, ok := any(w).(interface{ HasSpecBuilder() bool }); ok && !sb.HasSpecBuilder() {
		return nil, errors.New("caravanrpc: provider descriptor has no spec builder")
	}
	cfg := wire.ServerConfig{
		AuthMode: wire.AuthBearer,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	cfg.MaxBodyBytes = clampWireMaxBodyBytes(cfg.MaxBodyBytes)
	srv, err := wire.NewServer(cfg)
	if err != nil {
		return nil, err
	}
	srv.RegisterInterface(wrapSpecWithErrorLog(w.BuildInterfaceSpec(impl), cfg.ErrorLog))
	return &normalizedWireHandler{srv: srv}, nil
}

type normalizedWireHandler struct {
	srv *wire.Server
}

func (h *normalizedWireHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	req, ok := normalizeWireRequest(w, r)
	if !ok {
		return
	}
	h.srv.ServeHTTP(w, req)
}

func (h *normalizedWireHandler) SetReady(ready bool)       { h.srv.SetReady(ready) }
func (h *normalizedWireHandler) IsReady() bool             { return h.srv.IsReady() }
func (h *normalizedWireHandler) SetDraining(draining bool) { h.srv.SetDraining(draining) }
func (h *normalizedWireHandler) IsDraining() bool          { return h.srv.IsDraining() }

// wrapSpecWithErrorLog reports each internal provider failure (ordinary error,
// panic, typed-nil error, or result/details encoding error) once to errLog
// (or the standard log package when nil) with interface and method context,
// while leaving 400 bad-argument refusals and 200 logical errors unlogged.
func wrapSpecWithErrorLog(spec wire.InterfaceSpec, errLog *log.Logger) wire.InterfaceSpec {
	logf := log.Printf
	if errLog != nil {
		logf = errLog.Printf
	}
	wrapped := spec
	wrapped.Methods = make(map[string]wire.MethodFunc, len(spec.Methods))
	for methodName, fn := range spec.Methods {
		mName := methodName
		mFn := fn
		wrapped.Methods[mName] = func(ctx context.Context, args map[string]json.RawMessage) (res any, logicalErr *wire.ErrorBody, callErr error) {
			defer func() {
				if rec := recover(); rec != nil {
					logf("caravanrpc: %s.%s panicked: %v", spec.Name, mName, rec)
					res = nil
					logicalErr = nil
					callErr = errors.New("provider panic")
				}
			}()
			res, logicalErr, callErr = mFn(ctx, args)
			if callErr != nil {
				var badArg *wire.BadArgumentError
				if !errors.As(callErr, &badArg) {
					logf("caravanrpc: %s.%s internal error: %v", spec.Name, mName, callErr)
				}
				return res, logicalErr, callErr
			}
			if logicalErr != nil && logicalErr.Code == "" {
				logf("caravanrpc: %s.%s internal error: empty logical error code", spec.Name, mName)
				return nil, nil, errors.New("empty logical error code")
			}
			return res, logicalErr, nil
		}
	}
	return wrapped
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}
