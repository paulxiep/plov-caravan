// Package wire implements the Caravan RPC Wire 2 protocol (build.caravanserai.rpc)
// using only the Go standard library so both the conformance kit and Go SDKs can
// import it directly without compiler dependencies.
package wire

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	ProtocolIdentity            = "build.caravanserai.rpc"
	Version                     = "2"
	PathPrefix                  = "/_caravan/rpc/"
	HealthPath                  = "/_caravan/health"
	HeaderWireVersion           = "X-Caravan-Rpc-Version"
	HeaderInterface             = "X-Caravan-Rpc-Interface"
	HeaderAuthorization         = "Authorization"
	HeaderTraceparent           = "traceparent"
	HeaderTracestate            = "tracestate"
	DefaultMaxRequestBody       = 4 << 20 // 4 MiB
	DefaultClientTimeout        = 30 * time.Second
	MaxSafeInteger        int64 = 9007199254740991
	MinSafeInteger        int64 = -9007199254740991
)

// Wire error codes defined by build.caravanserai.rpc version 2.
const (
	CodeUnsupportedVersion = "unsupported-version"
	CodeInterfaceMismatch  = "interface-mismatch"
	CodeBadRequest         = "bad-request"
	CodeBadArgument        = "bad-argument"
	CodeUnauthenticated    = "unauthenticated"
	CodeUnknownInterface   = "unknown-interface"
	CodeUnknownMethod      = "unknown-method"
	CodePayloadTooLarge    = "payload-too-large"
	CodeInternal           = "internal"
	CodeUnavailable        = "unavailable"
)

// ErrorBody is the JSON error object carried on both logical (200 ok:false)
// and wire (4xx/5xx) error responses.
type ErrorBody struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Details json.RawMessage `json:"details,omitempty"`
}

// BadArgumentError may be returned by a MethodFunc to produce HTTP 400 bad-argument.
type BadArgumentError struct {
	Message string
}

func (e *BadArgumentError) Error() string {
	return e.Message
}

// RemoteError represents a logical method failure (HTTP 200 with ok:false).
type RemoteError struct {
	Code    string
	Message string
	Details json.RawMessage
}

func (e *RemoteError) Error() string {
	return fmt.Sprintf("rpc remote error (%s): %s", e.Code, e.Message)
}

// ContractError represents a wire/interface contract failure (HTTP 400, 404, 413).
type ContractError struct {
	Status  int
	Code    string
	Message string
	Cause   error
}

func (e *ContractError) Error() string {
	return fmt.Sprintf("rpc contract error (HTTP %d %s): %s", e.Status, e.Code, e.Message)
}

func (e *ContractError) Unwrap() error {
	return e.Cause
}

// AuthError represents an authentication failure (HTTP 401 unauthenticated).
type AuthError struct {
	Status  int
	Code    string
	Message string
	Cause   error
}

func (e *AuthError) Error() string {
	return fmt.Sprintf("rpc auth error (HTTP %d %s): %s", e.Status, e.Code, e.Message)
}

func (e *AuthError) Unwrap() error {
	return e.Cause
}

// TransportError represents a network, timeout, 5xx, or malformed-envelope failure.
type TransportError struct {
	Status  int
	Code    string
	Message string
	Cause   error
}

func (e *TransportError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("rpc transport error (HTTP %d %s): %s", e.Status, e.Code, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("rpc transport error: %s: %v", e.Message, e.Cause)
	}
	return fmt.Sprintf("rpc transport error: %s", e.Message)
}

func (e *TransportError) Unwrap() error {
	return e.Cause
}
