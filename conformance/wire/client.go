package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	httpClient http.Client
}

type noRedirectTransport struct {
	base http.RoundTripper
}

func (t noRedirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	hasLocation := false
	for k := range resp.Header {
		if asciiEqualFold(k, "Location") {
			hasLocation = true
			break
		}
	}
	if resp.Body != nil && !hasLocation {
		return resp, nil
	}
	cp := *resp
	if cp.Body == nil {
		cp.Body = http.NoBody
	}
	if hasLocation && cp.Header != nil {
		hdr := cp.Header.Clone()
		for k := range hdr {
			if asciiEqualFold(k, "Location") {
				delete(hdr, k)
			}
		}
		cp.Header = hdr
	}
	return &cp, nil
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
	baseTransport := hc.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}
	hc.Transport = noRedirectTransport{base: baseTransport}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		token:      cfg.Token,
		timeout:    timeout,
		httpClient: hc,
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
	if c.httpClient.Timeout > 0 {
		var cancelClient context.CancelFunc
		callCtx, cancelClient = context.WithTimeout(callCtx, c.httpClient.Timeout)
		defer cancelClient()
	}

	url := fmt.Sprintf("%s%s%s/%s", c.baseURL, PathPrefix, iface, method)
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, url, io.NopCloser(bytes.NewReader(bodyBytes)))
	if err != nil {
		return &TransportError{Message: "build request", Cause: err}
	}
	req.ContentLength = int64(len(bodyBytes))
	req.GetBody = nil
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
	if resp.Body != nil {
		defer resp.Body.Close()
	}

	var respBody []byte
	var readErr error
	if resp.Body != nil {
		respBody, readErr = io.ReadAll(resp.Body)
	}
	if resp.StatusCode == http.StatusOK {
		if readErr != nil {
			if callCtx.Err() != nil {
				return &TransportError{Status: 0, Message: "read response body", Cause: readErr}
			}
			return &TransportError{Status: resp.StatusCode, Message: "read response body", Cause: readErr}
		}
		if err := ValidateResponseHeaders(resp.Header); err != nil {
			return &TransportError{Status: http.StatusOK, Message: err.Error()}
		}
		return parseOKResponse(respBody, resultOut)
	}

	if readErr != nil && callCtx.Err() != nil {
		return &TransportError{Status: 0, Message: "read response body", Cause: readErr}
	}

	var code, msg string
	if readErr != nil {
		msg = capDiagnosticRunes(fmt.Sprintf("read response body: %v", readErr))
	} else if ValidateResponseHeaders(resp.Header) == nil {
		code, msg = parseErrorEnvelope(respBody)
	} else {
		msg = sanitizePlainTextMessage(respBody)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return &AuthError{Status: resp.StatusCode, Code: code, Message: msg, Cause: readErr}
	case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge:
		return &ContractError{Status: resp.StatusCode, Code: code, Message: msg, Cause: readErr}
	default:
		return &TransportError{Status: resp.StatusCode, Code: code, Message: msg, Cause: readErr}
	}
}

func trimOWS(s string) string {
	return strings.Trim(s, " \t")
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca := a[i]
		cb := b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func isHTTPTokenByte(b byte) bool {
	if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

// IsJSONContentType reports whether raw is an RFC 9110 application/json
// Content-Type header value with optional non-repeating token/quoted-string
// parameters and no whitespace around '='.
func IsJSONContentType(raw string) bool {
	raw = trimOWS(raw)
	mediaType := raw
	rest := ""
	if semi := strings.IndexByte(raw, ';'); semi >= 0 {
		mediaType = raw[:semi]
		rest = raw[semi:]
	}
	if !asciiEqualFold(trimOWS(mediaType), "application/json") {
		return false
	}
	var seen []string
	for len(rest) > 0 {
		if rest[0] != ';' {
			return false
		}
		rest = strings.TrimLeft(rest[1:], " \t")
		eq := strings.IndexByte(rest, '=')
		if eq <= 0 {
			return false
		}
		name := rest[:eq]
		for i := 0; i < len(name); i++ {
			if !isHTTPTokenByte(name[i]) {
				return false
			}
		}
		for _, prev := range seen {
			if asciiEqualFold(prev, name) {
				return false
			}
		}
		seen = append(seen, name)
		val := rest[eq+1:]
		if len(val) == 0 {
			return false
		}
		if val[0] == '"' {
			i := 1
			closed := false
			for i < len(val) {
				b := val[i]
				if b == '"' {
					i++
					closed = true
					break
				}
				if b == '\\' {
					i++
					if i >= len(val) {
						return false
					}
					b = val[i]
				}
				if (b < ' ' && b != '\t') || b == 0x7f {
					return false
				}
				i++
			}
			if !closed {
				return false
			}
			rest = strings.TrimLeft(val[i:], " \t")
		} else {
			i := 0
			for i < len(val) && isHTTPTokenByte(val[i]) {
				i++
			}
			if i == 0 {
				return false
			}
			rest = strings.TrimLeft(val[i:], " \t")
		}
	}
	return true
}

// ValidateResponseHeaders verifies the required Wire 2 response headers.
func ValidateResponseHeaders(h http.Header) error {
	verVals := h.Values(HeaderWireVersion)
	if len(verVals) != 1 || trimOWS(verVals[0]) != Version {
		return fmt.Errorf("missing or invalid %s header (got %q)", HeaderWireVersion, h.Get(HeaderWireVersion))
	}
	ctVals := h.Values("Content-Type")
	if len(ctVals) != 1 || !IsJSONContentType(ctVals[0]) {
		return fmt.Errorf("missing or invalid Content-Type header (got %q)", h.Get("Content-Type"))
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

const maxPlainTextRunes = 512

func capDiagnosticRunes(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxPlainTextRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxPlainTextRunes])
}

func sanitizePlainTextMessage(raw []byte) string {
	if !utf8.Valid(raw) {
		return ""
	}
	return capDiagnosticRunes(string(raw))
}

// parseErrorEnvelope reads the body of a status other than 200, which alone
// decides the category. A body that is no error envelope gives no code and
// keeps the beginning of its UTF-8 text as the message, or nothing when it is
// not valid UTF-8.
func parseErrorEnvelope(raw []byte) (string, string) {
	if code, msg, _, err := ValidateErrorEnvelope(raw); err == nil {
		return code, msg
	}
	return "", sanitizePlainTextMessage(raw)
}
