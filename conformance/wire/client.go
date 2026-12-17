package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// ClientConfig configures a Wire 2 HTTP client.
type ClientConfig struct {
	BaseURL    string
	Token      string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// Client invokes Wire 2 RPC methods with zero automatic retries and zero automatic redirects.
type Client struct {
	baseURL    string
	token      string
	timeout    time.Duration
	httpClient *http.Client
}

func disableRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// NewClient creates a Wire 2 client with a 30s default timeout when Timeout <= 0
// and automatic HTTP redirect following disabled so POST RPCs can never replay.
func NewClient(cfg ClientConfig) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultClientTimeout
	}
	var hc http.Client
	if cfg.HTTPClient != nil {
		hc = *cfg.HTTPClient
	}
	hc.CheckRedirect = disableRedirect
	return &Client{
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		token:      cfg.Token,
		timeout:    timeout,
		httpClient: &hc,
	}
}

// Call invokes POST {base}/_caravan/rpc/{iface}/{method} with named arguments.
// If ifaceHeader is empty, iface is sent bare. resultOut may be nil to discard
// the result or a pointer to decode the JSON result into (including *json.RawMessage).
// encoding/json does that decoding: in a struct it takes a name in another
// letter case for a field's. To keep such names apart, as the wire does, pass a
// *json.RawMessage or a pointer to a map.
//
// Arguments that the rules of wire/wire-v2.md §3 do not allow (text that is
// not valid UTF-8, a name given twice, more than 256 levels) are refused with
// a *ContractError of status 0 and code bad-argument, and nothing is sent.
// So is a struct type with two fields for one name, of which encoding/json
// loses one or both in silence. Nothing is repaired, but what a MarshalJSON or
// MarshalText did to its own text before it returned it cannot be seen. Such a
// method that panics makes Call panic. Whether an integer is in the safe range of its
// declared type is for the caller to check: that type is not known here.
func (c *Client) Call(
	ctx context.Context,
	iface string,
	ifaceHeader string,
	method string,
	args map[string]any,
	resultOut any,
) error {
	if args == nil {
		args = map[string]any{}
	}
	if ifaceHeader == "" {
		ifaceHeader = iface
	}
	bodyBytes, err := encodeMessage(map[string]any{"args": args}, 2)
	if err != nil {
		return &ContractError{Status: 0, Code: CodeBadArgument, Message: fmt.Sprintf("marshal args: %v", err)}
	}

	callCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		callCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	url := fmt.Sprintf("%s%s%s/%s", c.baseURL, PathPrefix, iface, method)
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return &TransportError{Message: "build request", Cause: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderWireVersion, Version)
	req.Header.Set(HeaderInterface, ifaceHeader)
	if c.token != "" {
		req.Header.Set(HeaderAuthorization, "Bearer "+c.token)
	}
	if tc, ok := TraceContextFrom(ctx); ok {
		if tc.Traceparent != "" {
			req.Header.Set(HeaderTraceparent, tc.Traceparent)
		}
		if tc.Tracestate != "" {
			req.Header.Set(HeaderTracestate, tc.Tracestate)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &TransportError{Message: "http request failed", Cause: err}
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return &TransportError{Status: resp.StatusCode, Message: "read response body", Cause: err}
	}

	if resp.StatusCode == http.StatusOK {
		if err := ValidateResponseHeaders(resp.Header); err != nil {
			return &TransportError{Status: http.StatusOK, Message: err.Error()}
		}
		return parseOKResponse(respBody, resultOut)
	}

	code, msg := parseErrorEnvelope(respBody)
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return &AuthError{Status: resp.StatusCode, Code: code, Message: msg}
	case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge:
		return &ContractError{Status: resp.StatusCode, Code: code, Message: msg}
	default:
		return &TransportError{Status: resp.StatusCode, Code: code, Message: msg}
	}
}

// ValidateResponseHeaders verifies the required Wire 2 response headers.
func ValidateResponseHeaders(h http.Header) error {
	if h.Get(HeaderWireVersion) != Version {
		return fmt.Errorf("missing or invalid %s header (got %q)", HeaderWireVersion, h.Get(HeaderWireVersion))
	}
	ct := h.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		return fmt.Errorf("missing or invalid Content-Type header (got %q)", ct)
	}
	return nil
}

// ValidateReadyHealthEnvelope verifies the exact {"ok": true} health body.
func ValidateReadyHealthEnvelope(raw []byte) error {
	top, err := decodeStrictObject(raw)
	if err != nil {
		return fmt.Errorf("health body: %w", err)
	}
	if len(top) != 1 {
		return errors.New(`ready health body must contain only {"ok": true}`)
	}
	okRaw, hasOK := top["ok"]
	if !hasOK || !bytes.Equal(bytes.TrimSpace(okRaw), []byte("true")) {
		return errors.New(`ready health body must be {"ok": true}`)
	}
	return nil
}

// ValidateSuccessEnvelope verifies a strict {"ok": true, "result": <value>} body
// and returns the raw JSON result token.
func ValidateSuccessEnvelope(raw []byte) (json.RawMessage, error) {
	top, err := decodeStrictObject(raw)
	if err != nil {
		return nil, err
	}
	okRaw, hasOK := top["ok"]
	if !hasOK || !bytes.Equal(bytes.TrimSpace(okRaw), []byte("true")) {
		return nil, errors.New(`success envelope must have boolean "ok": true`)
	}
	if len(top) != 2 {
		return nil, errors.New(`success envelope must contain only "ok" and "result"`)
	}
	resRaw, hasRes := top["result"]
	if !hasRes {
		return nil, errors.New(`success envelope missing "result" field`)
	}
	return resRaw, nil
}

// ValidateErrorEnvelope verifies a strict {"ok": false, "error": {"code": ..., "message": ..., "details"?: ...}} body.
func ValidateErrorEnvelope(raw []byte) (string, string, json.RawMessage, error) {
	top, err := decodeStrictObject(raw)
	if err != nil {
		return "", "", nil, err
	}
	okRaw, hasOK := top["ok"]
	if !hasOK || !bytes.Equal(bytes.TrimSpace(okRaw), []byte("false")) {
		return "", "", nil, errors.New(`error envelope must have boolean "ok": false`)
	}
	if len(top) != 2 {
		return "", "", nil, errors.New(`error envelope must contain only "ok" and "error"`)
	}
	errRaw, hasErr := top["error"]
	if !hasErr {
		return "", "", nil, errors.New(`error envelope missing "error" field`)
	}
	return parseStrictErrorBody(errRaw)
}

func decodeStrictObject(raw []byte) (map[string]json.RawMessage, error) {
	if err := ValidateValueJSON(raw); err != nil {
		return nil, err
	}
	return decodeObjectFields(raw)
}

func decodeObjectFields(raw []byte) (map[string]json.RawMessage, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("malformed JSON object: %w", err)
	}
	if top == nil {
		return nil, errors.New("expected JSON object, got null")
	}
	return top, nil
}

func parseStrictErrorBody(raw json.RawMessage) (string, string, json.RawMessage, error) {
	fields, err := decodeObjectFields(raw)
	if err != nil {
		return "", "", nil, fmt.Errorf("error field: %w", err)
	}
	for k := range fields {
		if k != "code" && k != "message" && k != "details" {
			return "", "", nil, fmt.Errorf("error object contains unknown field %q", k)
		}
	}
	codeRaw, hasCode := fields["code"]
	if !hasCode {
		return "", "", nil, errors.New(`error object missing "code"`)
	}
	codeTrim := bytes.TrimSpace(codeRaw)
	if len(codeTrim) == 0 || codeTrim[0] != '"' {
		return "", "", nil, errors.New(`error.code must be a string`)
	}
	var code string
	if err := json.Unmarshal(codeTrim, &code); err != nil || code == "" {
		return "", "", nil, errors.New(`error.code must be a non-empty string`)
	}

	msgRaw, hasMsg := fields["message"]
	if !hasMsg {
		return "", "", nil, errors.New(`error object missing "message"`)
	}
	msgTrim := bytes.TrimSpace(msgRaw)
	if len(msgTrim) == 0 || msgTrim[0] != '"' {
		return "", "", nil, errors.New(`error.message must be a string`)
	}
	var msg string
	if err := json.Unmarshal(msgTrim, &msg); err != nil {
		return "", "", nil, errors.New(`error.message must be a valid string`)
	}

	var details json.RawMessage
	if d, ok := fields["details"]; ok {
		details = append(json.RawMessage(nil), bytes.TrimSpace(d)...)
	}
	return code, msg, details, nil
}

func parseOKResponse(raw []byte, resultOut any) error {
	top, err := decodeStrictObject(raw)
	if err != nil {
		return &TransportError{Status: http.StatusOK, Message: err.Error()}
	}
	okRaw, hasOK := top["ok"]
	if !hasOK {
		return &TransportError{Status: http.StatusOK, Message: `200 response missing "ok" field`}
	}
	okTrim := bytes.TrimSpace(okRaw)
	switch {
	case bytes.Equal(okTrim, []byte("true")):
		if len(top) != 2 {
			return &TransportError{Status: http.StatusOK, Message: `200 ok:true response must contain only "ok" and "result"`}
		}
		resRaw, hasResult := top["result"]
		if !hasResult {
			return &TransportError{Status: http.StatusOK, Message: `200 ok:true response missing "result" field`}
		}
		if resultOut != nil {
			if rawPtr, isRaw := resultOut.(*json.RawMessage); isRaw {
				*rawPtr = append((*rawPtr)[:0], bytes.TrimSpace(resRaw)...)
				return nil
			}
			if err := json.Unmarshal(resRaw, resultOut); err != nil {
				return &TransportError{Status: http.StatusOK, Message: "failed to decode result", Cause: err}
			}
		}
		return nil

	case bytes.Equal(okTrim, []byte("false")):
		if len(top) != 2 {
			return &TransportError{Status: http.StatusOK, Message: `200 ok:false response must contain only "ok" and "error"`}
		}
		errRaw, hasErr := top["error"]
		if !hasErr {
			return &TransportError{Status: http.StatusOK, Message: `200 ok:false response missing "error" field`}
		}
		code, msg, details, err := parseStrictErrorBody(errRaw)
		if err != nil {
			return &TransportError{Status: http.StatusOK, Message: err.Error()}
		}
		return &RemoteError{
			Code:    code,
			Message: msg,
			Details: details,
		}

	default:
		return &TransportError{Status: http.StatusOK, Message: `200 response "ok" field must be boolean true or false`}
	}
}

// parseErrorEnvelope reads the body of a status other than 200, which alone
// decides the category. A body that is no error envelope is kept whole as the
// message, or dropped when it is not text.
func parseErrorEnvelope(raw []byte) (string, string) {
	if code, msg, _, err := ValidateErrorEnvelope(raw); err == nil {
		return code, msg
	}
	if !utf8.Valid(raw) {
		return "", ""
	}
	return "", strings.TrimSpace(string(raw))
}
